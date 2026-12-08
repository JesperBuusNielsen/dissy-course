package webui

import (
	"bytes"
	"encoding/json"
	"io"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// BodyScope names a local display contract. Protocol is the port owner's
// library name: the child for Input/Output, or the local endpoint for Send and
// Receive. An empty MID matches every MID. Ancestor optionally restricts the
// contract to descendants of an actor with that library name.
//
// These names configure this browser only; no Go type or printer is placed in
// a protocol Event, journal, or transport packet.
type BodyScope struct {
	// Protocol selects the library type that owns the port.
	Protocol dissy.ID
	// Kind distinguishes a local input or output from a network send, receive,
	// or manual instruction.
	Kind dissy.EventKind
	// MID optionally restricts the printer to a particular message ID on that
	// port.
	MID dissy.ID
	// Ancestor optionally selects ports contained inside a named parent
	// protocol, at any depth.
	Ancestor dissy.ID
}

// PrettyPrinter supplies a compact label. An empty result declines formatting
// (for example, when a decoded value lacks required fields).
type PrettyPrinter interface {
	// Pretty returns the compact label to display for this local port value.
	Pretty() string
}

// bodyPrinter couples a particular port’s display convention with its local
// decoder and label formatter.
type bodyPrinter struct {
	scope BodyScope
	print func(dissy.Body) string
}

// RegisterPretty uses a type's printer for this explicitly configured port.
// Type information remains local to the browser server. Register before serving
// the example; registration is retained when the execution is reset.
func (server *Server) RegisterPretty[T PrettyPrinter](scope BodyScope) {
	server.RegisterBodyPrinter(scope, func(value T) string { return value.Pretty() })
}

// RegisterBodyPrinter also supports envelopes whose displayed label comes from
// a typed body inside them. Invalid JSON or a failing printer leaves the normal
// MID/JSON fallback available; presentation never changes protocol execution.
func (server *Server) RegisterBodyPrinter[T any](scope BodyScope, print func(T) string) {
	if !scope.Protocol.Valid() || print == nil {
		panic("webui: a body printer requires a protocol and printer")
	}
	switch scope.Kind {
	case dissy.EventInput, dissy.EventOutput, dissy.EventSend, dissy.EventReceive, dissy.EventInstruction:
	default:
		panic("webui: a body printer requires an input, output, send, receive, or instruction scope")
	}
	if scope.MID != "" && !scope.MID.Valid() || scope.Ancestor != "" && !scope.Ancestor.Valid() {
		panic("webui: invalid body printer scope")
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	server.bodyPrinters = append(server.bodyPrinters, bodyPrinter{scope, func(body dissy.Body) (label string) {
		defer func() {
			if recover() != nil {
				label = ""
			}
		}()
		// The registered contract selects the type; the JSON is never inspected
		// to guess one. Reject unknown fields rather than hiding unrelated data.
		decoder := json.NewDecoder(bytes.NewReader(bytes.Clone(body)))
		decoder.DisallowUnknownFields()
		var value T
		if decoder.Decode(&value) != nil {
			return ""
		}
		var trailing any
		if decoder.Decode(&trailing) != io.EOF {
			return ""
		}
		return print(value)
	}})
}

// decorateBodies operates on the detached browser view, after the Game has
// observed ordinary histories. It does not modify Event or Event.Body.
func (server *Server) decorateBodies(snapshot *Snapshot) {
	if len(server.bodyPrinters) == 0 {
		return
	}
	protocols := make(map[dissy.Endpoint]dissy.ID, len(snapshot.Actors))
	for _, actor := range snapshot.Actors {
		protocols[actor.Endpoint] = actor.Protocol
	}
	for actorIndex := range snapshot.Actors {
		for eventIndex := range snapshot.Actors[actorIndex].History {
			item := &snapshot.Actors[actorIndex].History[eventIndex]
			item.Pretty = server.prettyBody(item.Event, protocols)
		}
	}
	snapshot.OutgoingPretty = make([]string, len(snapshot.Outgoing))
	for index, event := range snapshot.Outgoing {
		snapshot.OutgoingPretty[index] = server.prettyBody(event, protocols)
	}
}

// prettyBody selects the printer by the protocol that owns the event’s port. An
// input or receive belongs to its destination.
func (server *Server) prettyBody(event dissy.Event, protocols map[dissy.Endpoint]dissy.ID) string {
	owner := event.From
	if event.Kind == dissy.EventInput || event.Kind == dissy.EventReceive {
		owner = event.To
	}
	return server.prettyPort(owner, event.Kind, event.MID, event.Body, protocols)
}

// prettyPort also formats a proposed emulator output without inventing an Event
// in either endpoint's history. The same explicit display contract applies.
func (server *Server) prettyPort(owner dissy.Endpoint, kind dissy.EventKind, mid dissy.ID, body dissy.Body, protocols map[dissy.Endpoint]dissy.ID) string {
	for _, printer := range server.bodyPrinters {
		scope := printer.scope
		if scope.Kind != kind || scope.Protocol != protocols[owner] || scope.MID != "" && scope.MID != mid {
			continue
		}
		if scope.Ancestor != "" {
			found := false
			for parent, ok := owner.Parent(); ok; parent, ok = parent.Parent() {
				if protocols[parent] == scope.Ancestor {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if pretty := printer.print(body); pretty != "" {
			return pretty
		}
	}
	return ""
}
