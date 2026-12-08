package dissy

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"time"
)

// PacketKind distinguishes protocol messages from transport acknowledgements.
// ACKs never enter a state machine and are never themselves acknowledged.
type PacketKind string

const (
	PacketMessage PacketKind = "message"
	PacketACK     PacketKind = "ack"
)

// Packet is the untrusted JSON-shaped object crossing the network boundary.
// Body remains raw until ArrivalFrom validates it against the receiver's
// Listen admission codec. ACKs must not carry a body.
type Packet struct {
	// A data packet carries one protocol message. An ACK identifies the
	// accepted message with the return direction.
	Kind PacketKind `json:"kind"`
	// The sender and receiver participate at the same session path.
	SID SID `json:"sid"`
	// The receiving transport compares these two names with the authenticated
	// peer and its own local identity.
	From ID `json:"from"`
	To   ID `json:"to"`
	// Message label chosen by the sending actor. Retries and their ACK retain
	// this label.
	MID ID `json:"mid"`
	// Opaque JSON for a message. The receiver's Listen selects its local
	// admission codec. ACKs carry no body.
	Body json.RawMessage `json:"body,omitempty"`
}

// PacketKey identifies one entry in a transport queue. Kind is part of the
// key because an ACK can otherwise collide with a protocol message travelling
// in the opposite direction with the same SID and MID.
type PacketKey struct {
	// Separates the ACK queue entry from the message travelling in the same
	// direction with the same addressing fields.
	Kind PacketKind `json:"kind"`
	SID  SID        `json:"sid"`
	// Direction of the packet itself. Looking up the original send for an ACK
	// reverses From and To.
	From ID `json:"from"`
	To   ID `json:"to"`
	MID  ID `json:"mid"`
}

// outgoingPacket tracks one transport obligation and its current attempt. durableAt
// is the local history prefix that must be published before the first handoff.
type outgoingPacket struct {
	packet      Packet
	durableAt   int
	attempts    uint64
	nextAttempt time.Time
	inFlight    bool
}

// String displays the packet direction and distinguishes data from a transport ACK.
func (key PacketKey) String() string {
	return fmt.Sprintf("%s %s:%s,%s->%s", key.Kind, key.SID, key.MID, key.From, key.To)
}

// valid checks the kind, session and remote endpoints of a packet before dispatch.
func (key PacketKey) valid() bool {
	return (key.Kind == PacketMessage || key.Kind == PacketACK) &&
		key.messageKey().valid() && key.From != key.To
}

// messageKey projects the protocol addressing fields from this transport key,
// preserving the packet's direction.
func (key PacketKey) messageKey() MessageKey {
	return MessageKey{SID: key.SID, From: key.From, To: key.To, MID: key.MID}
}

// comparePacketKeys gives the transport a stable tie breaker when several sends or
// ACKs are eligible.
func comparePacketKeys(left, right PacketKey) int {
	return cmp.Or(
		cmp.Compare(left.Kind, right.Kind),
		compareMessageKeys(left.messageKey(), right.messageKey()),
	)
}

// Key identifies the packet independently of its body and retry attempt.
func (packet Packet) Key() PacketKey {
	return PacketKey{
		Kind: packet.Kind,
		SID:  packet.SID,
		From: packet.From,
		To:   packet.To,
		MID:  packet.MID,
	}
}

// messageKey obtains the logical addressing fields used by the listen matcher.
func (packet Packet) messageKey() MessageKey { return packet.Key().messageKey() }

// NewMessagePacket constructs the wire representation of one protocol message.
// It is exported for transport labs and adversarial-ingress tests; protocol
// code sends messages through Schedule.Send instead.
func NewMessagePacket[T any](sid SID, from, to, mid ID, body T) Packet {
	return Packet{
		Kind: PacketMessage,
		SID:  sid,
		From: from,
		To:   to,
		MID:  mid,
		Body: encodeBody(body),
	}
}

// newMessagePacket converts the actor's recorded Send effect into the packet
// retained by Transport for retries.
func newMessagePacket(event Event) Packet {
	return Packet{
		Kind: PacketMessage,
		SID:  event.From.SID,
		From: event.From.Party,
		To:   event.To.Party,
		MID:  event.MID,
		Body: cloneBody(event.Body),
	}
}

// newACKPacket builds a bodyless acknowledgement travelling back to the original
// sender.
func newACKPacket(message Packet) Packet { return message.messageKey().ackPacket() }

// ackPacket reverses the endpoints so the ACK settles exactly this session and MID
// at the sender.
func (message MessageKey) ackPacket() Packet {
	return Packet{
		Kind: PacketACK,
		SID:  message.SID,
		From: message.To,
		To:   message.From,
		MID:  message.MID,
	}
}

// validHeader checks the packet identity before inspecting any message body.
func (packet Packet) validHeader() bool { return packet.Key().valid() }

// messageBody checks that a message packet holds valid JSON and detaches the bytes
// for local admission.
func (packet Packet) messageBody() (json.RawMessage, bool) {
	if packet.Kind != PacketMessage || !packet.validHeader() {
		return nil, false
	}
	if !json.Valid(packet.Body) {
		return nil, false
	}
	return cloneBody(packet.Body), true
}

// validACK enforces the header and empty-body rules before an ACK can settle a
// send.
func (packet Packet) validACK() bool {
	return packet.Kind == PacketACK && packet.validHeader() && len(bytes.TrimSpace(packet.Body)) == 0
}

// event combines the packet header with a checked body to describe the remote send
// to the local matcher.
func (packet Packet) event(body json.RawMessage) Event {
	return Event{
		Kind: EventSend,
		From: Endpoint{SID: packet.SID, Party: packet.From},
		To:   Endpoint{SID: packet.SID, Party: packet.To},
		MID:  packet.MID,
		Body: cloneBody(body),
	}
}

// packetNetwork is the single unreliable handoff used by both messages and
// ACKs. It deliberately returns no information about delivery.
type packetNetwork interface {
	send(Packet)
}
