package dissy

import (
	"fmt"
	"maps"
)

// applyEffects prepares new children and walks the ordered effects once.
// The caller holds the Actor and family locks through the final handoff.
// History retains production order, including Choice records; applying effects
// preserves self-listen/send and stream order, and leaves termination last.
func (party *Party) applyEffects(actor *actorRuntime, result activationResult, effects []Event, family map[Endpoint]*actorRuntime) (journalBatch, []transportEffect, error) {
	children, err := party.prepareLocalEffects(actor, effects, family)
	if err != nil {
		actor.failed, actor.stepable = true, false
		if violation, ok := err.(Violation); ok {
			panic(violation)
		}
		return journalBatch{}, nil, fmt.Errorf("materialize effects from %s: %w", actor.endpoint, err)
	}

	// Capture every append position before changing any history. A parent's
	// Input and the child's ingress belong to the same completed operation.
	affected := maps.Clone(family)
	affected[actor.endpoint] = actor
	maps.Copy(affected, children)
	starts := make(map[Endpoint]int, len(affected))
	for endpoint, target := range affected {
		starts[endpoint] = len(target.history)
	}
	historyStart := len(actor.history)
	actor.history = append(actor.history, Event{Kind: EventActivate})
	actor.history = append(actor.history, result.records...)
	actor.stepable = len(effects) > 0
	var messaging []transportEffect
	for _, effect := range effects {
		var outgoing *transportEffect
		var err error
		switch effect.Kind {
		case EventType, EventTerminate:
			outgoing = party.applySelfUpdate(actor, effect)
		case EventRetire:
			party.retireSubtree(actor.endpoint, effect.To, historyStart+1+len(result.records))
		case EventInput, EventOutput:
			if effect.isPartyOutput() {
				actor.appendRootOutput(effect, historyStart+1+len(result.records))
			} else if target := affected[effect.To]; target != nil {
				err = applyFamilyUpdate(affected[effect.To], effect)
			}
		case EventListen, EventSend:
			outgoing, err = applyMessaging(actor, effect, result, historyStart)
		default:
			err = fmt.Errorf("unsupported effect kind %q", effect.Kind)
		}
		if err != nil {
			return journalBatch{}, nil, err
		}
		if outgoing != nil {
			messaging = append(messaging, *outgoing)
		}
	}
	if err := party.addActorsBatch(children); err != nil {
		return journalBatch{}, nil, err
	}
	return journalAppends(affected, starts), messaging, nil
}

// applySelfUpdate records a child type or stops the producing actor. Termination
// also tells Transport to withdraw this actor's listens.
func (party *Party) applySelfUpdate(actor *actorRuntime, effect Event) *transportEffect {
	switch effect.Kind {
	case EventType:
		actor.childTypes[effect.To.SID.LocalID()] = effect.Protocol
	case EventTerminate:
		actor.finishTermination()
		party.cancelIncomingActor(actor.endpoint)
		return &transportEffect{event: effect}
	}
	return nil
}

// applyFamilyUpdate routes Input to the child’s input stream or Output to the
// parent's child-output stream under the recipient's lock.
func applyFamilyUpdate(target *actorRuntime, effect Event) error {
	if effect.Kind == EventInput {
		return receiveInput(target, effect)
	}
	return receiveOutput(target, effect)
}

// applyMessaging handles both Send and Listen. Self-messages are admitted
// immediately; a non-nil result is collected for the final transport handoff.
func applyMessaging(actor *actorRuntime, effect Event, result activationResult, historyStart int) (*transportEffect, error) {
	key := effect.messageKey()
	if effect.Kind == EventListen {
		actor.everListened[key] = struct{}{}
		codec := result.listens[key]
		if key.From == key.To {
			actor.openListens[key] = codec
			return nil, nil
		}
		return &transportEffect{event: effect, codec: codec}, nil
	}
	actor.everSent[key] = struct{}{}
	if key.From == key.To {
		return nil, actor.receiveSelf(effect)
	}
	// Durability refers to the Send's position in production-order history,
	// not its position among the reordered effects.
	durableAt := historyStart + 2
	for index, record := range result.records {
		if record.Kind == EventSend && record.messageKey() == key {
			durableAt += index
			break
		}
	}
	return &transportEffect{event: effect, durableAt: durableAt}, nil
}

// publishMessaging exposes the complete Send/Listen/Terminate batch to
// Transport at once. TLS still gates sends on Snapshot durability afterward.
func (party *Party) publishMessaging(endpoint Endpoint, effects []transportEffect) error {
	transport := party.transport.transportRuntime()
	if party.isRetired(endpoint.SID) {
		var remaining []transportEffect
		for _, effect := range effects {
			if effect.event.Kind != EventListen {
				remaining = append(remaining, effect)
			}
		}
		effects = remaining
	}
	if err := transport.publishBatch(endpoint, effects); err != nil {
		return err
	}
	// Retirement may have raced the publication of a finishing descendant.
	if party.isRetired(endpoint.SID) {
		transport.cancelActor(endpoint)
	}
	if party.persist == nil {
		// Only this source's complete action is now durable. An unrelated
		// finishing Step must not release a parent's still-pending retirement.
		party.releaseRetirements(map[Endpoint]int{endpoint: len(party.actor(endpoint.SID).history)})
	}
	return nil
}

// prepareLocalEffects resolves child types and constructs the children needed by
// this batch before it changes the family histories.
func (party *Party) prepareLocalEffects(parent *actorRuntime, effects []Event, targets map[Endpoint]*actorRuntime) (map[Endpoint]*actorRuntime, error) {
	childTypes := maps.Clone(parent.childTypes)
	for _, effect := range effects {
		if effect.Kind == EventType {
			childTypes[effect.To.SID.LocalID()] = effect.Protocol
		}
	}

	prepared := make(map[Endpoint]*actorRuntime)
	for _, effect := range effects {
		switch effect.Kind {
		case EventInput:
			childID := effect.To.SID.LocalID()
			protocol, typed := childTypes[childID]
			if !typed {
				return nil, Violation{Message: fmt.Sprintf("input %q targets untyped child %s", effect.MID, effect.To)}
			}
			child := targets[effect.To]
			if child == nil {
				child = prepared[effect.To]
			}
			if child == nil {
				if party.isRetired(effect.To.SID) {
					// A late Input may be recorded, but cannot construct or revive
					// a retired child (including one that was only ever typed).
					continue
				}
				var err error
				child, err = newActorRuntime(effect.To, protocol, parent.library)
				if err != nil {
					return nil, fmt.Errorf("create child %s: %w", effect.To, err)
				}
				prepared[effect.To] = child
			}
			if child.failed {
				return nil, fmt.Errorf("child %s has failed", effect.To)
			}
		case EventOutput:
			if effect.isPartyOutput() {
				continue
			}
			parentActor := targets[effect.To]
			if parentActor == nil {
				return nil, fmt.Errorf("unknown parent %s", effect.To)
			}
			if parentActor.failed {
				return nil, fmt.Errorf("parent %s has failed", effect.To)
			}
		}
	}
	return prepared, nil
}

// Root outputs are already recorded as effects in the producer's history.
// There is no second ingress record or extra activation at the Party boundary.
func (actor *actorRuntime) appendRootOutput(event Event, durableAt int) {
	values := actor.rootOutputs.values[event.MID]
	actor.rootOutputs.values[event.MID] = append(values, rootOutput{body: cloneBody(event.Body), durableAt: durableAt})
}

// receiveInput appends the parent's value to the child's input stream and records
// the ingress. A stopped child stays stopped.
func receiveInput(child *actorRuntime, event Event) error {
	if child == nil {
		return fmt.Errorf("unknown child actor %s", event.To)
	}
	if child.failed {
		return fmt.Errorf("child actor %s has failed", event.To)
	}
	values := child.inputs.values[event.MID]
	child.inputs.values[event.MID] = append(values, storedValue{body: cloneBody(event.Body)})
	child.history = append(child.history, cloneEvent(event))
	child.stepable = child.emulator == nil && !child.stopped()
	return nil
}

// receiveOutput records the child's output in the parent and appends it to the
// stream keyed by child and MID.
func receiveOutput(parent *actorRuntime, event Event) error {
	if parent == nil {
		return fmt.Errorf("unknown parent actor %s", event.To)
	}
	if parent.failed {
		return fmt.Errorf("parent actor %s has failed", event.To)
	}
	key := localOutputKey{child: event.From.SID.LocalID(), mid: event.MID}
	values := parent.outputs.values[key]
	parent.outputs.values[key] = append(values, storedValue{body: cloneBody(event.Body)})
	parent.history = append(parent.history, cloneEvent(event))
	parent.stepable = !parent.stopped()
	return nil
}
