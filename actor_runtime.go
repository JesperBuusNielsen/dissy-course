package dissy

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
)

// Violation is a fail-fast protocol programming error.
type Violation struct {
	Message string
}

// Error reports the protocol rule that the activation violated.
func (violation Violation) Error() string { return violation.Message }

// actorRuntime holds the framework's state for one (session, party) endpoint. The
// Party constructs it from its Library and routes ingress to it. An ordinary actor
// runs its own protocol machine. An emulated endpoint keeps the same local ports
// and history while its joint Emulator chooses outputs.
type actorRuntime struct {
	// Held throughout a step so admission and observers see a complete actor
	// update.
	mu sync.Mutex
	// The local (SID, party) address, fixed when the parent first constructs
	// the actor. The root is constructed at party setup.
	endpoint Endpoint
	// The library entry naming the implementation at this endpoint. Recovery
	// uses the same name to reconstruct its state.
	protocol ID
	library  *Library
	// Private protocol instance stepped by the party. A passive endpoint
	// instead refers to its joint emulator in the next field.
	stateMachine StateMachine
	emulator     *EmulatorBinding

	// Ingress, activations and their records in production order. Persist
	// checkpoints prefixes of this history.
	history []Event
	// Defaulting reads add local annotations for the diagram. They are kept
	// outside the durable protocol history.
	decodingWarnings []DecodingWarning
	// Self-listens are matched during local egress. Transport owns remote
	// listens.
	openListens map[MessageKey]bodyCodec
	// The one-shot message-key rule applies across the actor's entire lifetime.
	everSent     map[MessageKey]struct{}
	everListened map[MessageKey]struct{}
	// Types assigned by the parent can exist before a child's first input
	// constructs it.
	childTypes map[ID]ID
	// These three stores back the protocol's Ports. The party appends admitted
	// peer messages, parent inputs and child outputs respectively.
	messages *messageStore
	inputs   *inputStore
	outputs  *outputStore
	// The Party's external read API exposes this store at the base endpoint.
	rootOutputs *rootOutputStore
	// Ingress or a productive activation can make the actor runnable. Family
	// exclusion and lifecycle checks still apply before Step.
	stepable bool
	// A failed activation closes the party's failure gate. The diagram retains
	// the state for inspection.
	failed bool
	// Set by the actor's Terminate effect. Its existing remote sends may still
	// be owed after it stops taking steps.
	terminated bool
	// An ancestor can retire this Actor while its activation is finishing.
	// Only the scheduling gate changes concurrently; its private state is left alone.
	retired atomic.Bool
}

// newActorRuntime binds the endpoint’s port stores to a fresh machine, or sets up
// the passive endpoint of the registered joint emulator.
func newActorRuntime(endpoint Endpoint, protocol ID, library *Library) (*actorRuntime, error) {
	emulator := library.emulator(protocol)
	var machine StateMachine
	if emulator == nil {
		var err error
		machine, err = library.newStateMachine(protocol)
		if err != nil {
			return nil, err
		}
	}
	messages := &messageStore{values: make(map[localMessageKey]storedMessage)}
	inputs := &inputStore{
		values: make(map[ID][]storedValue),
		next:   make(map[ID]int),
	}
	outputs := &outputStore{
		values: make(map[localOutputKey][]storedValue),
		next:   make(map[localOutputKey]int),
	}
	if emulator == nil {
		bindable, ok := machine.(bindableStateMachine)
		if !ok {
			return nil, fmt.Errorf("protocol %q must embed dissy.Ports", protocol)
		}
		if err := bindable.bindFramework(machineContext{
			me:       endpoint.Party,
			messages: messages,
			inputs:   inputs,
			outputs:  outputs,
		}); err != nil {
			return nil, fmt.Errorf("bind protocol %q: %w", protocol, err)
		}
	}
	actor := &actorRuntime{
		endpoint:     endpoint,
		protocol:     protocol,
		library:      library,
		stateMachine: machine,
		emulator:     emulator,
		openListens:  make(map[MessageKey]bodyCodec),
		everSent:     make(map[MessageKey]struct{}),
		everListened: make(map[MessageKey]struct{}),
		childTypes:   make(map[ID]ID),
		messages:     messages,
		inputs:       inputs,
		outputs:      outputs,
		rootOutputs:  &rootOutputStore{values: make(map[ID][]rootOutput), next: make(map[ID]int)},
	}
	warn := func(_ ID, read, typeName string, err error) {
		actor.warnDecoding(len(actor.history), read, typeName, err, false)
	}
	messages.warn, inputs.warn, outputs.warn = warn, warn, warn
	return actor, nil
}

// finishTermination closes local listens and stops future steps. The Party retains
// the history and its children continue independently.
func (actor *actorRuntime) finishTermination() {
	actor.terminated = true
	actor.stepable = false
	clear(actor.openListens)
	actor.stateMachine = nil
}

// stopped is the local activation gate shared by termination and subtree
// retirement.
func (actor *actorRuntime) stopped() bool {
	return actor.terminated || actor.retired.Load()
}

// receiveSelf consumes a local listen without creating a Scheduler choice.
// Remote matching and duplicate handling belong entirely to Transport.
// The caller holds the Actor lock for the complete egress operation.
func (actor *actorRuntime) receiveSelf(message Event) error {
	if message.Kind != EventSend || message.From != actor.endpoint ||
		message.To != actor.endpoint || !message.MID.Valid() || actor.failed || actor.terminated {
		return fmt.Errorf("invalid self-send at %s", actor.endpoint)
	}
	key := message.messageKey()
	codec, open := actor.openListens[key]
	if !open {
		return fmt.Errorf("self-message %s has no open listen", key)
	}
	incoming, err := matchSelf(message, codec)
	if err != nil {
		return fmt.Errorf("self-message %s does not match its listen: %w", key, err)
	}
	delete(actor.openListens, key)
	actor.admitCanonical(incoming.message)
	return nil
}

// admitCanonical is the one live Messages/history/readiness update, shared by
// immediate self-send and scheduler-selected remote Receive. Its caller holds
// the Actor lock and has checked the address, uniqueness, and listen type.
func (actor *actorRuntime) admitCanonical(message Event) int {
	receivedAt := len(actor.history) + 1
	key := localMessageKey{from: message.From.Party, mid: message.MID}
	actor.messages.add(key, storedMessage{
		body:       cloneBody(message.Body),
		receivedAt: receivedAt,
	})
	actor.history = append(actor.history, Event{
		Kind: EventReceive,
		From: message.From,
		To:   message.To,
		MID:  message.MID,
		Body: cloneBody(message.Body),
	})
	actor.stepable = true
	return receivedAt
}

// canonicalizeEffects orders the copy used by Party egress, keeping equal-priority
// effects stable. The original record sequence remains available to replay.
func canonicalizeEffects(effects []Event) {
	slices.SortStableFunc(effects, func(left, right Event) int {
		for _, order := range []int{
			cmp.Compare(effectOrder(left.Kind), effectOrder(right.Kind)),
			cmp.Compare(left.Kind, right.Kind),
			cmp.Compare(left.From.SID, right.From.SID),
			cmp.Compare(left.From.Party, right.From.Party),
			cmp.Compare(left.To.SID, right.To.SID),
			cmp.Compare(left.To.Party, right.To.Party),
			cmp.Compare(left.MID, right.MID),
			cmp.Compare(left.CID, right.CID),
		} {
			if order != 0 {
				return order
			}
		}
		// Repeated values on one local stream have semantic FIFO order. A stable
		// sort must preserve their production order even when their Go encoding
		// types differ. Other effects retain deterministic tie-breakers.
		if left.Kind == EventInput || left.Kind == EventOutput {
			return 0
		}
		return cmp.Or(
			cmp.Compare(left.Protocol, right.Protocol),
			bytes.Compare(left.Body, right.Body),
		)
	})
}

// effectOrder gives dependent operations their execution order within one
// activation, including creation of a child's type before its input.
func effectOrder(kind EventKind) int {
	switch kind {
	case EventType:
		return 0
	case EventListen:
		return 1
	case EventInput:
		return 2
	case EventOutput:
		return 3
	case EventSend:
		return 4
	case EventRetire:
		return 5
	case EventTerminate:
		return 6
	default:
		return 7
	}
}

// activationResult is the complete report from the Actor. Choice records and
// silent activations are retained even though only effects influence readiness.
type activationResult struct {
	records []Event
	effects []Event
	// Admission codecs remain local to the actor's runtime and transport
	// handoff. They never enter event histories or travel with a message.
	listens map[MessageKey]bodyCodec
}

// activate invokes this endpoint's protocol once and returns the records and
// effects for Party egress. Party.Step holds the actor lock through both stages.
// DISSYF SNIPPET ActorActivate BEGIN
func (actor *actorRuntime) activate() activationResult {
	schedule := newSchedule(actor)
	defer func() {
		schedule.close()
		if failure := recover(); failure != nil {
			actor.failed = true
			actor.stepable = false
			panic(failure)
		}
	}()
	actor.stateMachine.Activate(schedule)
	schedule.close()
	return activationResult{
		records: cloneEvents(schedule.records()),
		effects: cloneEvents(schedule.effects()),
		listens: schedule.state.activationListen,
	}
}

// DISSYF SNIPPET ActorActivate END
