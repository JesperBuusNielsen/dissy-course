package dissy

import (
	"fmt"
	"maps"
	"slices"
)

// Step checks readiness, activates one Actor, prepares and applies its effects,
// stages the journal entry, then hands its messaging batch to Transport.
// No incoming message is implicitly admitted by this call.
// DISSYF SNIPPET PartyStep BEGIN
func (party *Party) Step(sid SID) (err error) {
	actor, completion, err := party.prepareStep(sid)
	if err != nil {
		return err
	}
	var unlockFamily func()
	defer func() {
		party.finishStep(actor, unlockFamily, err, recover())
	}()

	result := actor.activate()
	effects := cloneEvents(result.effects)
	canonicalizeEffects(effects)
	family, unlock := party.lockLocalTargets(actor.endpoint, effects)
	unlockFamily = unlock
	action, messaging, err := party.applyEffects(actor, result, effects, family)
	if err != nil {
		return err
	}
	action.completion = completion
	if err := party.journal(action); err != nil {
		return err
	}
	return party.publishMessaging(actor.endpoint, messaging)
}

// DISSYF SNIPPET PartyStep END

// journalAppends gathers the history suffix of each actor touched by one step, in
// stable endpoint order, for a single persistence batch.
func journalAppends(actors map[Endpoint]*actorRuntime, starts map[Endpoint]int) journalBatch {
	endpoints := slices.Collect(maps.Keys(actors))
	slices.SortFunc(endpoints, compareEndpoints)
	batch := journalBatch{}
	for _, endpoint := range endpoints {
		actor, start := actors[endpoint], starts[endpoint]
		batch.Actors = append(batch.Actors, actorJournal{Endpoint: endpoint, Protocol: actor.protocol, From: start, Records: cloneEvents(actor.history[start:])})
	}
	return batch
}

// journal forwards the batch to the optional persistence owner. An in-memory
// execution without Persist proceeds directly.
func (party *Party) journal(batch journalBatch) error {
	if party.persist == nil {
		return nil
	}
	return party.persist.Journal(batch)
}

// Instruct is recorded external ingress for an explicitly corrupted machine.
// It does not activate the Actor; the browser may combine Instruct and Step.
func (party *Party) Instruct(sid SID, instruction SendInstruction) error {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	if err := party.domain.operational(); err != nil {
		return err
	}
	endpoint := Endpoint{SID: sid, Party: party.Me()}
	if !party.corrupted {
		return fmt.Errorf("party %q is not statically corrupted", party.Me())
	}
	actor := party.actor(sid)
	if actor == nil {
		return fmt.Errorf("unknown actor %s", endpoint)
	}
	actor.mu.Lock()
	defer actor.mu.Unlock()
	if actor.failed || actor.stopped() {
		return fmt.Errorf("actor %s cannot accept instructions", endpoint)
	}
	machine, controlled := actor.stateMachine.(instructedStateMachine)
	if !controlled {
		return fmt.Errorf("actor %s is not manually controlled", endpoint)
	}
	if !instruction.To.Valid() || !instruction.MID.Valid() {
		return fmt.Errorf("invalid instruction address")
	}
	if err := machine.acceptInstruction(instruction); err != nil {
		return fmt.Errorf("instruct %s: %w", endpoint, err)
	}
	start := len(actor.history)
	actor.history = append(actor.history, Event{Kind: EventInstruction, From: endpoint, To: Endpoint{SID: sid, Party: instruction.To}, MID: instruction.MID, Body: encodeBody(instruction.Body)})
	actor.stepable = true
	if err := party.journal(journalBatch{Actors: []actorJournal{{Endpoint: endpoint, Protocol: actor.protocol, From: start, Records: cloneEvents(actor.history[start:])}}}); err != nil {
		party.domain.requestFailure(err)
		go party.domain.finishFailure()
		return err
	}
	party.notify()
	return nil
}
