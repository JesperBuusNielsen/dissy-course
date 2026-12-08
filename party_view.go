package dissy

import "slices"

// Outgoing shows this Party's remote Sends, including matched candidates still
// awaiting Receive. It is a diagram view, not a delivery or acknowledgement API.
func (party *Party) Outgoing() []Event {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	party.mu.RLock()
	transport := party.transport
	party.mu.RUnlock()
	if transport == nil {
		return nil
	}
	return transport.transportRuntime().outgoingEvents(party.Me())
}

// OutstandingDeliveries lists deliveries still owed to this party in a closed
// INMEM exercise. It includes a Send with a matching Listen while sender
// persistence is pending, and a matched message awaiting Receive.
// A body the Listen rejected, an unmatched Send, and an ACK still in flight
// are outside this observation. Packet transports cannot observe that global
// cut and return no entries. Reading the list never runs a decoder.
func (party *Party) OutstandingDeliveries() []MessageKey {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	party.mu.RLock()
	transport := party.transport
	party.mu.RUnlock()
	if transport == nil {
		return nil
	}
	return transport.transportRuntime().outstandingDeliveries(party.Me())
}

// Unacknowledged lists this Party's outstanding remote Sends for observation.
// It includes messages already received but not yet acknowledged, unlike
// Outgoing. Without persistence, INMEM settles a Send immediately on Receive.
// Self-sends have no transport acknowledgement and are never included. The view
// reflects current sender knowledge, which a crash can lose before persistence;
// it does not promise that the receiver has or has not persisted a message.
func (party *Party) Unacknowledged() []MessageKey {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	party.mu.RLock()
	transport := party.transport
	party.mu.RUnlock()
	if transport == nil {
		return nil
	}
	return transport.transportRuntime().unacknowledgedKeys(party.Me())
}

// OpenListens shows this Party's receive anchors: open listens and matched
// candidates awaiting admission. Transport alone decides whether a packet matches.
func (party *Party) OpenListens() []MessageKey {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	keys := make(map[MessageKey]bool)
	party.mu.RLock()
	transport := party.transport
	for _, bucket := range party.incoming {
		for key := range bucket {
			keys[key] = true
		}
	}
	party.mu.RUnlock()
	if transport != nil {
		for _, key := range transport.transportRuntime().openListenKeys(party.Me()) {
			keys[key] = true
		}
	}
	for _, actor := range party.actorSnapshot() {
		actor.mu.Lock()
		for key := range actor.openListens {
			keys[key] = true
		}
		actor.mu.Unlock()
	}
	result := make([]MessageKey, 0, len(keys))
	for key := range keys {
		if !party.isRetired(key.SID) {
			result = append(result, key)
		}
	}
	slices.SortFunc(result, compareMessageKeys)
	return result
}

// Endpoints lists this Party's constructed Actors in SID order. A Type alone
// does not create an Actor and therefore does not add an endpoint here.
func (party *Party) Endpoints() []Endpoint {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	actors := party.actorSnapshot()
	endpoints := make([]Endpoint, 0, len(actors))
	for _, actor := range actors {
		endpoints = append(endpoints, actor.endpoint)
	}
	slices.SortFunc(endpoints, compareEndpoints)
	return endpoints
}

// Protocol looks up the library name of the actor that this party has constructed
// at sid.
func (party *Party) Protocol(sid SID) (ID, bool) {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	actor := party.actor(sid)
	if actor == nil {
		return "", false
	}
	return actor.protocol, true
}

// Exists reports whether this party has constructed the local endpoint, including a
// stopped endpoint whose history it retains.
func (party *Party) Exists(sid SID) bool {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	return party.actor(sid) != nil
}

// History is a detached copy of an Actor's append-only semantic records.
func (party *Party) History(sid SID) []Event {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	actor := party.actor(sid)
	if actor == nil {
		return nil
	}
	actor.mu.Lock()
	defer actor.mu.Unlock()
	return cloneEvents(actor.history)
}

// Stepable tells a scheduler whether the party can presently admit one activation
// of this local actor.
func (party *Party) Stepable(sid SID) bool {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	return party.domain.operational() == nil && party.wired() && party.stepable(sid)
}

// stepable checks the actor and its family for conflicts while the caller holds the
// party action barrier.
func (party *Party) stepable(sid SID) bool {
	actor := party.actor(sid)
	if actor == nil {
		return false
	}
	party.activeMu.Lock()
	defer party.activeMu.Unlock()
	if _, blocked := party.activeStepConflictLocked(actor.endpoint); blocked {
		return false
	}
	actor.mu.Lock()
	defer actor.mu.Unlock()
	return actor.emulator == nil && actor.stepable && !actor.failed && !actor.stopped()
}

// Controlled reports whether a teaching driver can currently give this actor a
// manual instruction under party-wide corruption.
func (party *Party) Controlled(sid SID) bool {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	if !party.corrupted || party.domain.operational() != nil {
		return false
	}
	actor := party.actor(sid)
	if actor == nil {
		return false
	}
	actor.mu.Lock()
	defer actor.mu.Unlock()
	if actor.failed || actor.stopped() || actor.stateMachine == nil {
		return false
	}
	_, controlled := actor.stateMachine.(instructedStateMachine)
	return controlled
}

// Corrupted returns the corruption status of the entire party, shared by every
// session on it.
func (party *Party) Corrupted() bool {
	party.mu.RLock()
	defer party.mu.RUnlock()
	return party.corrupted
}

// Terminated reports whether the actor at sid has recorded termination. The party
// tracks retirement separately.
func (party *Party) Terminated(sid SID) bool {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	actor := party.actor(sid)
	if actor == nil {
		return false
	}
	actor.mu.Lock()
	defer actor.mu.Unlock()
	return actor.terminated
}

// Failed reports a recorded actor failure, for example when inspecting the history
// of a failed exercise.
func (party *Party) Failed(sid SID) bool {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	actor := party.actor(sid)
	if actor == nil {
		return false
	}
	actor.mu.Lock()
	defer actor.mu.Unlock()
	return actor.failed
}

// Incoming lists matched messages still waiting for the Scheduler to admit
// them to Actors. This is a sorted copy of an order-free buffer, not a FIFO.
func (party *Party) Incoming() []Event {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	party.mu.RLock()
	var incoming []Event
	for _, bucket := range party.incoming {
		for _, candidate := range bucket {
			incoming = append(incoming, cloneEvent(candidate))
		}
	}
	party.mu.RUnlock()
	slices.SortFunc(incoming, func(left, right Event) int {
		return compareMessageKeys(left.messageKey(), right.messageKey())
	})
	return incoming
}

// Receivable lists the matched messages whose destination Actors are at rest.
// A pending message can be present while its Actor is active, without changing
// that activation's fixed view of Messages.
func (party *Party) Receivable() []MessageKey {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	if party.domain.operational() != nil {
		return nil
	}
	return party.receivable()
}

// receivable takes a sorted snapshot of matched keys whose local actors can
// currently admit a Receive.
func (party *Party) receivable() []MessageKey {
	party.mu.RLock()
	var candidates []MessageKey
	for _, bucket := range party.incoming {
		for key := range bucket {
			candidates = append(candidates, key)
		}
	}
	party.mu.RUnlock()
	var keys []MessageKey
	party.activeMu.Lock()
	defer party.activeMu.Unlock()
	for _, key := range candidates {
		actor := party.actor(key.SID)
		if actor == nil {
			continue
		}
		if _, active := party.active[actor.endpoint]; active {
			continue
		}
		actor.mu.Lock()
		eligible := !actor.failed && !actor.stopped()
		actor.mu.Unlock()
		if eligible {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, compareMessageKeys)
	return keys
}
