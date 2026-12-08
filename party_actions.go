package dissy

import (
	"fmt"
	"slices"
)

// DISSYF NAMEDPATH MENU

// Actions describes this Party's currently legal scheduling choices. The same
// Receive boundary is used whether Transport is in-memory or uses TLS.
func (party *Party) Actions() []Action {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	if party.recovery != nil && party.Failure() == nil {
		return party.replayActions()
	}
	if party.domain.operational() != nil || !party.wired() {
		return nil
	}
	var actions []Action
	for _, actor := range party.actorSnapshot() {
		if party.stepable(actor.endpoint.SID) {
			actions = append(actions, Action{Kind: ActionStep, Party: party.Me(), SID: actor.endpoint.SID})
		}
	}
	for _, key := range party.receivable() {
		actions = append(actions, Action{Kind: ActionReceive, Party: party.Me(), SID: key.SID, Message: key})
	}
	if party.persist != nil && !party.PersistencePending() && party.persist.Dirty() {
		actions = append(actions, Action{Kind: ActionSnapshot, Party: party.Me()})
	}
	slices.SortFunc(actions, compareActions)
	return actions
}

// Execute revalidates a scheduler choice and delegates the complete operation
// to Party Control. Merely listing an action never performs it.
func (party *Party) Execute(action Action) error {
	if action.Party != party.Me() {
		return fmt.Errorf("%w: action is for party %q, not %q", ErrActionUnavailable, action.Party, party.Me())
	}
	if action.Decision != "" || action.Order != 0 || action.Value != "" {
		return fmt.Errorf("%w: a Party action cannot select a joint decision", ErrActionUnavailable)
	}
	switch action.Kind {
	case ActionCrash:
		if action.SID != "" || action.Message != (MessageKey{}) {
			return fmt.Errorf("%w: malformed Crash action", ErrActionUnavailable)
		}
		return party.Crash()
	case ActionReplay:
		if !action.SID.Valid() || action.Message != (MessageKey{}) {
			return fmt.Errorf("%w: malformed Replay action", ErrActionUnavailable)
		}
		return party.Replay(action.SID)
	case ActionStep:
		if !action.SID.Valid() || action.Message != (MessageKey{}) {
			return fmt.Errorf("%w: malformed Step action", ErrActionUnavailable)
		}
		return party.Step(action.SID)
	case ActionReceive:
		if action.SID != action.Message.SID {
			return fmt.Errorf("%w: Receive SID does not match its message", ErrActionUnavailable)
		}
		return party.Receive(action.Message)
	case ActionSnapshot:
		if action.SID != "" || action.Message != (MessageKey{}) || party.persist == nil || !party.persist.Dirty() {
			return fmt.Errorf("%w: no pending Snapshot for party %q", ErrActionUnavailable, party.Me())
		}
		return party.RequestSnapshot()
	default:
		return fmt.Errorf("%w: unknown action kind %q", ErrActionUnavailable, action.Kind)
	}
}

// Receive admits one remote message from [Party.Incoming] to the receiving
// actor's history and [Messages] port. Transport has already matched its Listen
// and checked the body. The scheduler chooses when to admit the message and,
// separately, when [Party.Step] runs the actor so its protocol can read it.
func (party *Party) Receive(key MessageKey) (err error) {
	party.domain.actions.RLock()
	defer func() {
		party.domain.actions.RUnlock()
		if party.Failure() != nil {
			party.domain.finishFailure()
		}
		party.notify()
	}()
	if err := party.domain.operational(); err != nil {
		return err
	}
	if !key.valid() || key.To != party.Me() || key.From == key.To {
		return fmt.Errorf("%w: invalid remote Receive key %s for party %q", ErrActionUnavailable, key, party.Me())
	}
	actor := party.actor(key.SID)
	if actor == nil {
		return fmt.Errorf("%w: no Actor at (%s,%s)", ErrActionUnavailable, key.SID, party.Me())
	}
	party.activeMu.Lock()
	if _, active := party.active[actor.endpoint]; active {
		party.activeMu.Unlock()
		return fmt.Errorf("%w: Actor %s is active", ErrActionUnavailable, actor.endpoint)
	}
	// Acquire the ingress lock before another Step may mark this Actor active.
	// A Step starting afterward waits and includes this Receive in its cut.
	actor.mu.Lock()
	party.activeMu.Unlock()
	defer actor.mu.Unlock()
	if actor.failed || actor.stopped() {
		return fmt.Errorf("%w: Actor %s cannot receive", ErrActionUnavailable, actor.endpoint)
	}
	message, exists := party.takeIncomingMessage(key)
	if !exists {
		return fmt.Errorf("%w: message %s is not pending", ErrActionUnavailable, key)
	}
	if message.messageKey() != key || message.To != actor.endpoint {
		err := fmt.Errorf("matched incoming message %s has an inconsistent destination", key)
		party.domain.requestFailure(err)
		return err
	}
	localKey := localMessageKey{from: key.From, mid: key.MID}
	if _, duplicate := actor.messages.values[localKey]; duplicate {
		err := fmt.Errorf("Transport supplied already admitted message %s", key)
		party.domain.requestFailure(err)
		return err
	}
	start := len(actor.history)
	receivedAt := actor.admitCanonical(message)
	if err := party.journal(journalBatch{Actors: []actorJournal{{
		Endpoint: actor.endpoint,
		Protocol: actor.protocol,
		From:     start,
		Records:  cloneEvents(actor.history[start:]),
	}}}); err != nil {
		party.domain.requestFailure(err)
		return err
	}
	party.transport.transportRuntime().admitted(key, receivedAt)
	return nil
}

// cancelIncoming withdraws one pending candidate when Transport closes the
// corresponding delivery.
func (party *Party) cancelIncoming(key MessageKey) {
	party.mu.Lock()
	if bucket := party.incoming[key.SID]; bucket != nil {
		delete(bucket, key)
		if len(bucket) == 0 {
			delete(party.incoming, key.SID)
		}
	}
	party.mu.Unlock()
	party.notify()
}

// cancelIncomingActor clears pending admissions to the stopped local endpoint.
func (party *Party) cancelIncomingActor(endpoint Endpoint) {
	if endpoint.Party != party.Me() {
		return
	}
	party.mu.Lock()
	delete(party.incoming, endpoint.SID)
	party.mu.Unlock()
	party.notify()
}
