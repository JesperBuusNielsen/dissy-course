package dissy

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	quic "github.com/quic-go/quic-go"
)

const maximumQUICHeaderSize = 16 << 10

const (
	quicStreamNoReply quic.StreamErrorCode = iota + 1
	quicStreamRejected
	quicStreamAlreadyReceived
	quicStreamInvalid
	quicStreamRetired
)

// The bounded header is decoded before any body is read. Its length prefix
// prevents a JSON decoder from reading ahead into an unwanted body.
type quicPacketHeader struct {
	PacketKey
	BodyLength int `json:"bodyLength"`
}

// encodeQUICHeader includes the length prefix; an ACK has no body.
func encodeQUICHeader(packet Packet) ([]byte, error) {
	if err := validateOutgoingPacket(packet); err != nil {
		return nil, err
	}
	header, err := json.Marshal(quicPacketHeader{PacketKey: packet.Key(), BodyLength: len(packet.Body)})
	if err != nil {
		return nil, err
	}
	if len(header) > maximumQUICHeaderSize || len(header)+4+len(packet.Body) > maximumJSONFrameSize {
		return nil, fmt.Errorf("QUIC packet exceeds framing limits")
	}
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(header)))
	return append(length[:], header...), nil
}

// writeQUICPacket sends the complete length-prefixed header and opaque body on one
// stream.
func writeQUICPacket(writer io.Writer, packet Packet) error {
	header, err := encodeQUICHeader(packet)
	if err != nil {
		return err
	}
	for _, part := range [][]byte{header, packet.Body} {
		for len(part) > 0 {
			written, err := writer.Write(part)
			if err != nil {
				return err
			}
			if written == 0 {
				return io.ErrShortWrite
			}
			part = part[written:]
		}
	}
	return nil
}

// readQUICHeader validates the bounded header and announced body size before the
// receiving transport decides whether to read the body.
func readQUICHeader(reader io.Reader) (Packet, int, error) {
	var length [4]byte
	if _, err := io.ReadFull(reader, length[:]); err != nil {
		return Packet{}, 0, err
	}
	size := binary.BigEndian.Uint32(length[:])
	if size == 0 || size > maximumQUICHeaderSize {
		return Packet{}, 0, fmt.Errorf("invalid QUIC header length %d", size)
	}
	encoded := make([]byte, int(size))
	if _, err := io.ReadFull(reader, encoded); err != nil {
		return Packet{}, 0, err
	}
	var header quicPacketHeader
	if err := decodeExactJSON(encoded, &header); err != nil {
		return Packet{}, 0, fmt.Errorf("decode QUIC header: %w", err)
	}
	if !header.PacketKey.valid() || header.BodyLength < 0 || header.BodyLength > maximumJSONFrameSize-int(size)-4 ||
		(header.Kind == PacketACK && header.BodyLength != 0) ||
		(header.Kind == PacketMessage && header.BodyLength == 0) {
		return Packet{}, 0, fmt.Errorf("invalid QUIC packet header")
	}
	return Packet{
		Kind: header.Kind, SID: header.SID, From: header.From, To: header.To, MID: header.MID,
	}, header.BodyLength, nil
}

// readQUICBody reads exactly the advertised length, checks end of stream and
// validates the resulting packet.
func readQUICBody(reader io.Reader, packet Packet, length int) (Packet, error) {
	if length != 0 {
		packet.Body = make(Body, length)
		if _, err := io.ReadFull(reader, packet.Body); err != nil {
			return Packet{}, err
		}
	}
	var extra [1]byte
	if _, err := io.ReadFull(reader, extra[:]); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("extra bytes after QUIC packet")
		}
		return Packet{}, err
	}
	if err := validateOutgoingPacket(packet); err != nil {
		return Packet{}, err
	}
	return packet, nil
}

// readQUICPacket reads both parts on paths that expect a complete packet.
func readQUICPacket(reader io.Reader) (Packet, error) {
	packet, length, err := readQUICHeader(reader)
	if err != nil {
		return Packet{}, err
	}
	return readQUICBody(reader, packet, length)
}

// decodeExactJSON accepts one JSON value with recognized header fields so trailing
// values cannot supply additional metadata.
func decodeExactJSON(frame []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(frame))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("expected exactly one JSON value")
	}
	return nil
}
