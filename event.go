package dissy

import (
	"cmp"
	"encoding/json"
	"fmt"
)

// EventKind identifies what happened at an actor endpoint. A history can contain
// admitted input, a protocol activation, its choices and its effects.
type EventKind string

const (
	EventActivate    EventKind = "activate"
	EventChoice      EventKind = "choice"
	EventInstruction EventKind = "instruction"
	EventReceive     EventKind = "receive"
	EventSend        EventKind = "send"
	EventListen      EventKind = "listen"
	EventType        EventKind = "type"
	EventInput       EventKind = "input"
	EventOutput      EventKind = "output"
	EventTerminate   EventKind = "terminate"
	EventRetire      EventKind = "retire"
)

// Event is the structured form kept in histories and queues. Choice records
// use CID rather than MID and remain in histories only. Protocol is populated
// only for Type events. Go types and Listen validators stay in runtime state;
// replay reconstructs them by rerunning Activate. Fields irrelevant to a
// particular Kind are left empty.
// A root Output addresses its Party with an empty To.SID; it has no receiving Actor.
// External root Input uses an empty From.SID belonging to that same Party.
type Event struct {
	Kind EventKind `json:"kind"`
	From Endpoint  `json:"from,omitzero"`
	To   Endpoint  `json:"to,omitzero"`
	// Labels the local stream or peer message for kinds which carry a MID.
	MID ID `json:"mid,omitempty"`
	// Identifies the Choice within the activation that made it.
	CID      ID   `json:"cid,omitempty"`
	Body     Body `json:"body,omitempty"`
	Protocol ID   `json:"protocol,omitempty"`
}

// cloneEvent detaches the body so observers and journal batches cannot modify an
// actor's history.
func cloneEvent(event Event) Event {
	event.Body = cloneBody(event.Body)
	return event
}

// isPartyOutput distinguishes a root output visible to the external caller from a
// child output intended for its local parent.
func (event Event) isPartyOutput() bool {
	if event.Kind != EventOutput || !event.From.valid() || event.To != (Endpoint{Party: event.From.Party}) {
		return false
	}
	_, hasParent := event.From.Parent()
	return !hasParent
}

// cloneEvents gives a history reader an independent copy of the complete sequence.
func cloneEvents(events []Event) []Event {
	cloned := make([]Event, len(events))
	for index, event := range events {
		cloned[index] = cloneEvent(event)
	}
	return cloned
}

// equalEvents compares a reproduced activation record with the recorded one,
// including endpoints, labels and opaque value.
func equalEvents(left, right Event) bool {
	return left.Kind == right.Kind &&
		left.From == right.From &&
		left.To == right.To &&
		left.MID == right.MID &&
		left.CID == right.CID &&
		equalBodies(left.Body, right.Body) &&
		left.Protocol == right.Protocol
}

// validBody checks that a stored event body contains one JSON value.
func validBody(body json.RawMessage) bool {
	return len(body) > 0 && json.Valid(body)
}

// MessageKey is the framework-wide identity of a message.
type MessageKey struct {
	SID  SID `json:"sid"`
	From ID  `json:"from"`
	To   ID  `json:"to"`
	MID  ID  `json:"mid"`
}

// String displays the session, MID and direction of one peer message.
func (k MessageKey) String() string {
	return fmt.Sprintf("%s:%s,%s->%s", k.SID, k.MID, k.From, k.To)
}

// valid checks the full message identity, including both party names.
func (k MessageKey) valid() bool {
	return k.SID.Valid() && k.From.Valid() && k.To.Valid() && k.MID.Valid()
}

// receiver locates the actor to which the party may admit this message.
func (k MessageKey) receiver() Endpoint {
	return Endpoint{SID: k.SID, Party: k.To}
}

// compareMessageKeys supplies a deterministic view of an otherwise unordered
// collection of messages.
func compareMessageKeys(left, right MessageKey) int {
	return cmp.Or(
		cmp.Compare(left.SID, right.SID),
		cmp.Compare(left.MID, right.MID),
		cmp.Compare(left.From, right.From),
		cmp.Compare(left.To, right.To),
	)
}

// compareEndpoints orders actors reproducibly for observations and storage.
func compareEndpoints(left, right Endpoint) int {
	return cmp.Or(
		cmp.Compare(left.Party, right.Party),
		cmp.Compare(left.SID, right.SID),
	)
}

// messageKey extracts the shared identifier that relates a Send to the
// corresponding receive.
func (e Event) messageKey() MessageKey {
	if e.From.SID != e.To.SID {
		panic(fmt.Sprintf("event %q does not identify a same-session message", e.Kind))
	}
	return MessageKey{SID: e.From.SID, From: e.From.Party, To: e.To.Party, MID: e.MID}
}
