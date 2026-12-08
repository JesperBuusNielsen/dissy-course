package dissy

import "fmt"

// prepareStep reserves the Actor against other steps of itself or its direct
// family and checks readiness under its lock. Rejection is not a Party failure.
func (party *Party) prepareStep(sid SID) (*actorRuntime, *stepCompletion, error) {
	endpoint := Endpoint{SID: sid, Party: party.Me()}
	party.domain.actions.RLock()
	if err := party.domain.operational(); err != nil {
		party.domain.actions.RUnlock()
		return nil, nil, err
	}
	if !party.wired() {
		party.domain.actions.RUnlock()
		return nil, nil, fmt.Errorf("party %q has no transport: %w", party.Me(), ErrActionUnavailable)
	}
	actor := party.actor(sid)
	if actor == nil {
		party.domain.actions.RUnlock()
		return nil, nil, fmt.Errorf("unknown actor %s: %w", endpoint, ErrActionUnavailable)
	}
	step, err := party.beginStep(endpoint)
	if err != nil {
		party.domain.actions.RUnlock()
		return nil, nil, err
	}
	actor.mu.Lock()
	if actor.emulator != nil || actor.failed || actor.stopped() || !actor.stepable {
		party.releaseStep(actor, nil)
		party.notify()
		return nil, nil, fmt.Errorf("actor %s is not stepable: %w", endpoint, ErrActionUnavailable)
	}
	return actor, step, nil
}

// finishStep receives the final error and panic from Step's deferred closure.
// After prepareStep succeeds, any error means the activation could have changed
// protocol state. Close the failure gate before unlocking, then propagate panic.
func (party *Party) finishStep(actor *actorRuntime, unlockFamily func(), err error, failure any) {
	var fatal error
	if failure != nil {
		fatal = fmt.Errorf("activation of %s panicked: %v", actor.endpoint, failure)
	} else if err != nil {
		fatal = fmt.Errorf("activation of %s failed: %w", actor.endpoint, err)
	}
	if fatal != nil {
		party.domain.requestFailure(fatal)
	}
	if unlockFamily != nil {
		unlockFamily()
	}
	party.releaseStep(actor, fatal)
	if fatal != nil {
		party.domain.finishFailure()
	}
	if fatal == nil {
		party.refreshEmulators()
	}
	party.notify()
	if failure != nil {
		panic(failure)
	}
}

// releaseStep unlocks the actor and publishes its completion before releasing the
// Party's action barrier.
func (party *Party) releaseStep(actor *actorRuntime, err error) {
	actor.mu.Unlock()
	party.endStep(actor.endpoint, err)
	party.domain.actions.RUnlock()
}
