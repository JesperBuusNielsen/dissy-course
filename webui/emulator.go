package webui

import (
	"bytes"
	"encoding/json"
	"net/http"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// Emulator observations are separate from transport messages. Arrows connect a
// durable local Input to a chosen local Output; neither is a network event.
type EmulatorDecisionView struct {
	dissy.EmulatorDecision
	// Pretty is a display label computed from the port's configured body
	// printer.
	Pretty string `json:"pretty,omitempty"`
}

// EmulatorDeliveryView connects a selected menu entry with an actual output at
// a local actor port. One selection can produce outputs at several endpoints.
type EmulatorDeliveryView struct {
	Decision EmulatorDecisionView `json:"decision"`
	// Endpoint is the local emulator port where this output was scheduled.
	Endpoint dissy.Endpoint `json:"endpoint"`
	// OutputIndex identifies the corresponding event in this port's history.
	OutputIndex int `json:"outputIndex"`
	// OutputMID is the MID assigned by the emulator to this local output. Its
	// selected menu entry has its own identity.
	OutputMID dissy.ID `json:"outputMID"`
	// OutputBody holds the value from the actual output, which the emulator
	// computes from its state and the scheduler's choice.
	OutputBody dissy.Body `json:"outputBody"`
	// Admitted means the corresponding output is present at OutputIndex in the
	// endpoint’s observed history.
	Admitted bool `json:"admitted"`
}

// decisionRequest identifies the menu entry the student selected. Order
// distinguishes successive appearances of an entry; Body carries an optional
// supplied value.
type decisionRequest struct {
	Revision uint64          `json:"revision"`
	SID      dissy.SID       `json:"sid"`
	Decision string          `json:"decision"`
	Order    uint64          `json:"order"`
	Body     json.RawMessage `json:"body,omitempty"`
}

// postDecision forwards the selected entry and its value to the scheduler. The
// emulator interprets the choice and decides which ports receive outputs.
func (server *Server) postDecision(response http.ResponseWriter, request *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	var action decisionRequest
	if err := decodeJSON(response, request, &action); err != nil {
		writeJSON(response, http.StatusBadRequest, errorResponse{Error: err.Error(), Snapshot: server.snapshotLocked()})
		return
	}
	if !server.acceptRevision(response, action.Revision) || !server.acceptAction(response) {
		return
	}
	err := server.runAction(func() error {
		return server.scheduler.Execute(dissy.Action{
			Kind: dissy.ActionDecision, SID: action.SID,
			Decision: action.Decision, Order: action.Order, Value: string(action.Body),
		})
	})
	server.finishAction(response, err)
}

// observeEmulators reads the scheduler’s published menus and deliveries and
// locates their output events in the observed histories.
func (server *Server) observeEmulators(snapshot *Snapshot) {
	snapshot.EmulatorDecisions = []EmulatorDecisionView{}
	snapshot.EmulatorDeliveries = []EmulatorDeliveryView{}
	for _, decision := range server.scheduler.EmulatorDecisions() {
		if snapshot.Failure != "" || snapshot.Breakdown != "" {
			continue
		}
		snapshot.EmulatorDecisions = append(snapshot.EmulatorDecisions, EmulatorDecisionView{EmulatorDecision: decision})
	}
	for _, delivery := range server.scheduler.EmulatorDeliveries() {
		view := EmulatorDeliveryView{
			Decision:    EmulatorDecisionView{EmulatorDecision: delivery.Decision},
			Endpoint:    delivery.Endpoint,
			OutputIndex: delivery.OutputIndex, OutputMID: delivery.OutputMID, OutputBody: delivery.OutputBody,
		}
		for _, actor := range snapshot.Actors {
			if actor.Endpoint != delivery.Endpoint {
				continue
			}
			for _, item := range actor.History {
				if item.Index == delivery.OutputIndex && item.Event.Kind == dissy.EventOutput &&
					item.Event.From == actor.Endpoint && item.Event.MID == delivery.OutputMID && sameJSONBody(item.Event.Body, delivery.OutputBody) {
					view.Admitted = true
					break
				}
			}
		}
		snapshot.EmulatorDeliveries = append(snapshot.EmulatorDeliveries, view)
	}
}

// sameJSONBody compares the recorded JSON spellings after removing
// insignificant whitespace introduced by storage.
func sameJSONBody(left, right dissy.Body) bool {
	// Persistence may indent a RawMessage without changing its contents.
	var a, b bytes.Buffer
	return json.Compact(&a, left) == nil && json.Compact(&b, right) == nil && bytes.Equal(a.Bytes(), b.Bytes())
}

// decorateEmulators attaches labels using the relevant local port’s display
// rules after the raw emulator observations have been recorded.
func (server *Server) decorateEmulators(snapshot *Snapshot) {
	protocols := make(map[dissy.Endpoint]dissy.ID, len(snapshot.Actors))
	inputs := make(map[eventOccurrence]dissy.Event)
	for _, actor := range snapshot.Actors {
		protocols[actor.Endpoint] = actor.Protocol
		for _, item := range actor.History {
			if item.Event.Kind == dissy.EventInput && item.Event.To == actor.Endpoint {
				inputs[eventOccurrence{Endpoint: actor.Endpoint, Index: item.Index}] = item.Event
			}
		}
	}
	decorate := func(decision *EmulatorDecisionView, endpoint dissy.Endpoint, outputMID dissy.ID, outputBody dissy.Body) {
		if input, ok := inputs[eventOccurrence{Endpoint: decision.From, Index: decision.InputIndex}]; ok {
			// Apply the source port's local display contract to this choice body.
			// The temporary copy is never inserted into an Actor's history.
			input.Body = decision.Body
			decision.Pretty = server.prettyBody(input, protocols)
		}
		if decision.Pretty == "" && endpoint.SID.Valid() && endpoint.Party.Valid() {
			decision.Pretty = server.prettyPort(endpoint, dissy.EventOutput, outputMID, outputBody, protocols)
		}
	}
	for index := range snapshot.EmulatorDecisions {
		decision := &snapshot.EmulatorDecisions[index]
		decorate(decision, decision.To, decision.MID, decision.Body)
	}
	for index := range snapshot.EmulatorDeliveries {
		delivery := &snapshot.EmulatorDeliveries[index]
		decorate(&delivery.Decision, delivery.Endpoint, delivery.OutputMID, delivery.OutputBody)
	}
}
