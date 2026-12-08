package dissy

import "fmt"

// Input records external input to the Party's single root application. It
// appends to the ordinary input stream and wakes the Scheduler; it does not
// activate the root. An activation already running finishes before this input
// becomes visible. With Persist attached, acceptance is initially volatile:
// callers should wait for a persisted application output before acknowledging
// durable work. Repeated calls append repeated inputs, even with the same MID.
//
// Invalid IDs, unencodable values, or input before attaching a library are programming
// violations. Recovery and operational failures are returned as errors.
func (party *Party) Input(mid ID, body any) error {
	mustValidID("input", mid)
	encoded := encodeBody(body)
	party.domain.actions.RLock()
	admitted := false
	defer func() {
		party.domain.actions.RUnlock()
		if party.Failure() != nil {
			party.domain.finishFailure()
		}
		if admitted {
			party.notify()
		}
	}()
	if err := party.domain.operational(); err != nil {
		return err
	}
	root := party.actor(BaseSID)
	if root == nil {
		panic(Violation{Message: "Party input requires a root application"})
	}
	root.mu.Lock()
	defer root.mu.Unlock()
	// A Step may have failed while this input waited for its frozen view to
	// finish. Never append new ingress to an execution whose failure gate closed.
	if err := party.domain.operational(); err != nil {
		return err
	}
	start := len(root.history)
	event := Event{Kind: EventInput, From: Endpoint{Party: party.Me()}, To: root.endpoint, MID: mid, Body: encoded}
	if err := receiveInput(root, event); err != nil {
		return fmt.Errorf("input to %s: %w", root.endpoint, err)
	}
	admitted = true
	if err := party.journal(journalBatch{Actors: []actorJournal{{
		Endpoint: root.endpoint, Protocol: root.protocol, From: start,
		Records: cloneEvents(root.history[start:]),
	}}}); err != nil {
		party.domain.requestFailure(err)
		return err
	}
	return nil
}
