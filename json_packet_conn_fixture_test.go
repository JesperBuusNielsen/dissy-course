package dissy

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

const packetWriteTimeout = 5 * time.Second

// jsonPacketConn carries newline-framed packets in the TCP and TLS-over-TCP tests.
type jsonPacketConn struct {
	conn   net.Conn
	peer   ID
	reader *bufio.Reader
}

func newJSONPacketConn(conn net.Conn, peer ID, reader *bufio.Reader) *jsonPacketConn {
	if reader == nil {
		reader = bufio.NewReader(conn)
	}
	return &jsonPacketConn{conn: conn, peer: peer, reader: reader}
}

func (connection *jsonPacketConn) Peer() ID { return connection.peer }

func (connection *jsonPacketConn) SendPacket(packet Packet) error {
	if connection == nil || connection.conn == nil {
		return fmt.Errorf("send packet on nil connection")
	}
	frame, err := json.Marshal(packet)
	if err != nil {
		return fmt.Errorf("encode packet: %w", err)
	}
	frame = append(frame, '\n')
	if len(frame) > maximumJSONFrameSize {
		return fmt.Errorf("JSON frame exceeds %d bytes", maximumJSONFrameSize)
	}
	if err := connection.conn.SetWriteDeadline(time.Now().Add(packetWriteTimeout)); err != nil {
		return fmt.Errorf("set packet write deadline: %w", err)
	}
	for len(frame) > 0 {
		written, err := connection.conn.Write(frame)
		if err != nil {
			return fmt.Errorf("send packet: %w", err)
		}
		if written == 0 {
			return fmt.Errorf("send packet: %w", io.ErrShortWrite)
		}
		frame = frame[written:]
	}
	if err := connection.conn.SetWriteDeadline(time.Time{}); err != nil {
		return fmt.Errorf("clear packet write deadline: %w", err)
	}
	return nil
}

func (connection *jsonPacketConn) ReceivePacket() (Packet, error) {
	if connection == nil || connection.conn == nil {
		return Packet{}, fmt.Errorf("receive packet on nil connection")
	}
	frame, err := readJSONFrame(connection.reader)
	if err != nil {
		return Packet{}, err
	}
	var packet Packet
	if err := decodeExactJSON(frame, &packet); err != nil {
		return Packet{}, fmt.Errorf("decode packet: %w", err)
	}
	return packet, nil
}

func (connection *jsonPacketConn) Close() error {
	if connection == nil || connection.conn == nil {
		return nil
	}
	return connection.conn.Close()
}

func readJSONFrame(reader *bufio.Reader) ([]byte, error) {
	var frame []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		if len(frame)+len(fragment) > maximumJSONFrameSize {
			return nil, fmt.Errorf("JSON frame exceeds %d bytes", maximumJSONFrameSize)
		}
		frame = append(frame, fragment...)
		switch {
		case err == nil:
			return frame, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(frame) > 0:
			return nil, io.ErrUnexpectedEOF
		default:
			return nil, err
		}
	}
}
