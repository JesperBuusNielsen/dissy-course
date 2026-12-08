package dissy

import (
	"fmt"
	"slices"
)

// The same completion tells a checkpoint when its captured activation finished
// and tells the journal writer whether the step's transport handoff succeeded.
type stepCompletion struct {
	done chan struct{}
	err  error // set before done closes
}

// beginStep reserves the endpoint for a complete activation and handoff, rejecting
// concurrent steps at the same actor or its direct family.
func (party *Party) beginStep(endpoint Endpoint) (*stepCompletion, error) {
	party.activeMu.Lock()
	defer party.activeMu.Unlock()
	other, blocked := party.activeStepConflictLocked(endpoint)
	if !blocked {
		step := &stepCompletion{done: make(chan struct{})}
		party.active[endpoint] = step
		return step, nil
	}
	if other == endpoint {
		return nil, fmt.Errorf("actor %s is already stepping: %w", endpoint, ErrActionUnavailable)
	}
	return nil, fmt.Errorf("actor %s cannot step while directly related actor %s is stepping: %w", endpoint, other, ErrActionUnavailable)
}

// endStep publishes the handoff outcome to checkpoint waiters and releases the
// family exclusion.
func (party *Party) endStep(endpoint Endpoint, err error) {
	party.activeMu.Lock()
	step := party.active[endpoint]
	step.err = err
	close(step.done)
	delete(party.active, endpoint)
	party.activeMu.Unlock()
}

// activeStepConflictLocked identifies the active endpoint that would conflict with
// stepping this actor. Call with activeMu held.
func (party *Party) activeStepConflictLocked(endpoint Endpoint) (Endpoint, bool) {
	if _, active := party.active[endpoint]; active {
		return endpoint, true
	}
	for other := range party.active {
		if directlyRelated(endpoint, other) {
			return other, true
		}
	}
	return Endpoint{}, false
}

// lockLocalTargets locks the existing parent and children touched by local Input or
// Output, in endpoint order, until egress is complete.
func (party *Party) lockLocalTargets(source Endpoint, effects []Event) (map[Endpoint]*actorRuntime, func()) {
	unique := make(map[Endpoint]*actorRuntime)
	for _, effect := range effects {
		if effect.Kind != EventInput && effect.Kind != EventOutput {
			continue
		}
		if effect.To == source {
			continue
		}
		if actor := party.actor(effect.To.SID); actor != nil {
			unique[effect.To] = actor
		}
	}
	endpoints := make([]Endpoint, 0, len(unique))
	for endpoint := range unique {
		endpoints = append(endpoints, endpoint)
	}
	slices.SortFunc(endpoints, compareEndpoints)
	for _, endpoint := range endpoints {
		unique[endpoint].mu.Lock()
	}
	return unique, func() {
		for index := len(endpoints) - 1; index >= 0; index-- {
			unique[endpoints[index]].mu.Unlock()
		}
	}
}

// directlyRelated identifies a parent and its immediate child at the same Party.
// Two siblings may step concurrently.
func directlyRelated(left, right Endpoint) bool {
	if left.Party != right.Party || left == right {
		return false
	}
	if parent, ok := left.Parent(); ok && parent == right {
		return true
	}
	parent, ok := right.Parent()
	return ok && parent == left
}
