package dissy

import "fmt"

// StateMachine is deliberately small. Protocol implementations embed Ports
// and implement Activate.
// DISSYF SNIPPET StateMachine BEGIN
type StateMachine interface {
	Activate(*Schedule)
	frameworkStateMachine()
}

// DISSYF SNIPPET StateMachine END

// Schedule is an activation-local capability issued by the framework. Its
// fields are private so protocol code can use one but cannot construct a valid
// one. A Schedule expires when Activate returns, including when Activate
// panics.
//
// Schedule is deliberately a concrete type. Go 1.27 permits the generic
// methods used for typed message boundaries below.
type Schedule struct {
	state *scheduleState
}

// scheduleState belongs to one activation. It consults the actor's previously
// committed names and accumulates this call's new names, records and effects until
// Party.Step can apply them.
type scheduleState struct {
	// Allows recording during Activate. Terminate or return from the activation
	// expires this capability.
	active          bool
	endpoint        Endpoint
	emulatorOutputs *[]Event // Shared by all local output ports during one joint activation.
	library         *Library
	// These lifetime keys and child types belong to the actor. Scheduling
	// consults them to catch repeats across activations.
	everSent     map[MessageKey]struct{}
	everListened map[MessageKey]struct{}
	childTypes   map[ID]ID
	// Used to check local self-send and Listen effects against this actor's
	// existing admissions.
	messages    *messageStore
	openListens map[MessageKey]bodyCodec
	// The following maps reserve keys issued in the current call before the
	// party applies any effects.
	activationSent   map[MessageKey]struct{}
	activationListen map[MessageKey]bodyCodec
	activationTypes  map[ID]ID
	// Choice names are unique within this activation. A later activation may
	// use the same local name.
	activationChoices map[ID]struct{}
	// The activation history includes both outward effects and internal Choice
	// results.
	records []Event
	// Only these records need routing to a child, parent, peer, or the actor
	// runtime itself.
	effects []Event
	// During replay the schedule reads choices from the saved trace and
	// compares the actor's effects as it reproduces them.
	replaying     bool
	replayRecords []Event
	// Index of the next record expected from the protocol in this activation.
	replayIndex int
}

// newSchedule publishes newly admitted message keys to the actor's Messages
// iterator and starts a fresh effect list for this activation.
func newSchedule(actor *actorRuntime) *Schedule {
	actor.messages.beginActivation()
	return &Schedule{state: &scheduleState{
		active:            true,
		endpoint:          actor.endpoint,
		library:           actor.library,
		everSent:          actor.everSent,
		everListened:      actor.everListened,
		childTypes:        actor.childTypes,
		messages:          actor.messages,
		openListens:       actor.openListens,
		activationSent:    make(map[MessageKey]struct{}),
		activationListen:  make(map[MessageKey]bodyCodec),
		activationTypes:   make(map[ID]ID),
		activationChoices: make(map[ID]struct{}),
	}}
}

// newReplaySchedule gives the same protocol code a Schedule backed by the records
// of its original activation.
func newReplaySchedule(actor *actorRuntime, records []Event) *Schedule {
	schedule := newSchedule(actor)
	schedule.state.replaying = true
	schedule.state.replayRecords = records
	return schedule
}

// Choice resolves one activation-local source of nondeterminism. On an
// original execution, generate is called exactly once and its result is
// journaled as canonical JSON. During replay, generate is not called; the
// recorded value is decoded and returned instead. The generator must have no
// externally observable side effects.
func (schedule *Schedule) Choice[T any](cid ID, generate func() T) T {
	state := schedule.requireActor()
	mustValidID("choice", cid)
	if generate == nil {
		state.violate(fmt.Sprintf("choice %q has a nil generator", cid))
	}
	if _, duplicate := state.activationChoices[cid]; duplicate {
		state.violate(fmt.Sprintf("choice %q was made more than once in one activation", cid))
	}
	state.activationChoices[cid] = struct{}{}

	if state.replaying {
		event := state.nextReplayRecord()
		if event.Kind != EventChoice || event.From != state.endpoint || event.To != state.endpoint ||
			event.CID != cid || !validBody(event.Body) {
			state.violate(fmt.Sprintf("choice %q does not match replay record %+v", cid, event))
		}
		codec := codecFor[T]()
		normalized, err := codec.normalize(event.Body)
		if err != nil || !equalBodies(normalized, event.Body) {
			state.violate(fmt.Sprintf("choice %q has an invalid recorded value: %v", cid, err))
		}
		state.appendRecord(event)
		return decodeBody[T](event.Body)
	}

	body := encodeBody(generate())
	event := Event{
		Kind: EventChoice,
		From: state.endpoint,
		To:   state.endpoint,
		CID:  cid,
		Body: body,
	}
	state.appendRecord(event)
	// First execution deliberately observes the same JSON-round-tripped value
	// that recovery will observe, not the generator's original Go object.
	return decodeBody[T](body)
}

// Send emits one same-session protocol message to another party. Ordinary Go
// values are encoded as JSON immediately; a Body is validated and normalized
// without adding another JSON layer.
func (schedule *Schedule) Send[T any](to ID, mid ID, body T) {
	state := schedule.requireActor()
	mustValidID("receiver", to)
	mustValidID("message", mid)
	encodedBody := encodeBody(body)
	key := MessageKey{SID: state.endpoint.SID, From: state.endpoint.Party, To: to, MID: mid}
	if to == state.endpoint.Party {
		codec, open := state.openListens[key]
		if declared, declaredNow := state.activationListen[key]; declaredNow {
			codec, open = declared, true
		}
		if !open {
			state.violate(fmt.Sprintf("self-message %s was sent without an earlier listen", key))
		}
		if _, err := codec.normalize(encodedBody); err != nil {
			state.violate(fmt.Sprintf("self-message %s is rejected by its listen: %v", key, err))
		}
	}
	claimUniqueEffect(
		state.everSent,
		state.activationSent,
		key,
		fmt.Sprintf("message %s was sent more than once", key),
	)
	state.appendEffect(Event{
		Kind: EventSend,
		From: state.endpoint,
		To:   Endpoint{SID: state.endpoint.SID, Party: to},
		MID:  key.MID,
		Body: encodedBody,
	})
}

// SendAll emits an ordinary Send for each party, in the supplied list order.
// Self is included when listed and requires an earlier self-listen. All usual
// Send checks apply, including rejection of duplicate receivers for one MID.
// This orders the Send calls/history, not asynchronous remote delivery.
func (schedule *Schedule) SendAll[T any](parties []ID, mid ID, body T) {
	schedule.requireActor()
	for _, party := range parties {
		schedule.Send(party, mid, body)
	}
}

// Listen opens one untyped, one-shot receive port for an exact sender and MID.
// It accepts any valid JSON body. Self-sends follow the same rule and require
// this declaration before Send.
func (schedule *Schedule) Listen(from ID, mid ID) {
	schedule.listen(from, mid, rawJSONCodec())
}

// ListenAs opens one typed, one-shot receive port. An arriving body is admitted
// only if it can be decoded as T. Protocols that merely forward an opaque body
// should use Listen instead.
func (schedule *Schedule) ListenAs[T any](from ID, mid ID) {
	schedule.listen(from, mid, codecFor[T]())
}

// listen registers the one-use sender/MID pair together with the local admission
// check chosen by Listen or ListenAs.
func (schedule *Schedule) listen(from ID, mid ID, codec bodyCodec) {
	state := schedule.requireActor()
	mustValidID("sender", from)
	mustValidID("message", mid)
	key := MessageKey{SID: state.endpoint.SID, From: from, To: state.endpoint.Party, MID: mid}
	if _, exists := state.everListened[key]; exists {
		state.violate(fmt.Sprintf("message %s was listened for more than once", key))
	}
	if _, exists := state.activationListen[key]; exists {
		state.violate(fmt.Sprintf("message %s was listened for more than once", key))
	}
	state.activationListen[key] = codec
	state.appendEffect(Event{
		Kind: EventListen,
		From: Endpoint{SID: state.endpoint.SID, Party: from},
		To:   state.endpoint,
		MID:  key.MID,
	})
}

// Type declares the protocol of one local child session. It validates the
// party's library but does not construct the child state machine.
func (schedule *Schedule) Type(child, protocol ID) {
	state := schedule.requireActor()
	mustValidID("child", child)
	mustValidID("protocol", protocol)
	if _, exists := state.childTypes[child]; exists {
		state.violate(fmt.Sprintf("child %s/%s was typed more than once", state.endpoint.SID, child))
	}
	if _, exists := state.activationTypes[child]; exists {
		state.violate(fmt.Sprintf("child %s/%s was typed more than once", state.endpoint.SID, child))
	}
	if !state.library.has(protocol) {
		state.violate(fmt.Sprintf("protocol %q is not registered for party %q", protocol, state.endpoint.Party))
	}
	state.activationTypes[child] = protocol
	state.appendEffect(Event{
		Kind:     EventType,
		From:     state.endpoint,
		To:       state.endpoint.Child(child),
		Protocol: protocol,
	})
}

// Input sends one local input to a typed child. Routing occurs after the
// activation returns; it never calls the child's Activate method automatically.
func (schedule *Schedule) Input[T any](child, mid ID, body T) {
	state := schedule.requireActor()
	mustValidID("child", child)
	mustValidID("input", mid)
	to := state.endpoint.Child(child)
	state.appendEffect(Event{
		Kind: EventInput,
		From: state.endpoint,
		To:   to,
		MID:  mid,
		Body: encodeBody(body),
	})
}

// Output sends one local output to the parent session, or from a root
// application to its Party. Routing occurs after the activation returns; it
// never activates a recipient automatically.
func (schedule *Schedule) Output[T any](mid ID, body T) {
	state := schedule.requireActive()
	mustValidID("output", mid)
	parent, exists := state.endpoint.Parent()
	if !exists {
		parent = Endpoint{Party: state.endpoint.Party}
	}
	state.appendEffect(Event{
		Kind: EventOutput,
		From: state.endpoint,
		To:   parent,
		MID:  mid,
		Body: encodeBody(body),
	})
}

// Retire stops a typed child's local subtree. Activations already in progress
// finish their atomic effects, but no further activation starts there. Once
// this action is persistent, Transport may forget the subtree's outstanding
// sends and receipt/ACK state. Already issued messages can still arrive.
// Repeating retirement is harmless; it never makes the child name reusable.
func (schedule *Schedule) Retire(child ID) {
	state := schedule.requireActor()
	mustValidID("child", child)
	_, typed := state.childTypes[child]
	_, declared := state.activationTypes[child]
	if !typed && !declared {
		state.violate(fmt.Sprintf("retirement targets untyped child %s", state.endpoint.Child(child)))
	}
	state.appendEffect(Event{Kind: EventRetire, From: state.endpoint, To: state.endpoint.Child(child)})
}

// Terminate permanently ends this Actor after the current Step. It must be the
// activation's final scheduling action.
// Framework-owned effects produced before it are still materialized.
func (schedule *Schedule) Terminate() {
	state := schedule.requireActor()
	state.appendEffect(Event{
		Kind: EventTerminate,
		From: state.endpoint,
		To:   state.endpoint,
	})
	state.active = false
}

// violate reports a protocol programming error to the party executing this
// activation.
func (state *scheduleState) violate(message string) {
	panic(Violation{Message: message})
}

// appendEffect keeps actor effects in issue order. During a joint activation all
// participants' output ports append to one shared sequence.
func (state *scheduleState) appendEffect(event Event) {
	if state.emulatorOutputs != nil {
		*state.emulatorOutputs = append(*state.emulatorOutputs, event)
		return
	}
	state.appendRecord(event)
	state.effects = append(state.effects, event)
}

// appendRecord checks each reproduced record against the saved activation during
// replay and takes a private copy for history.
func (state *scheduleState) appendRecord(event Event) {
	if state.replaying {
		expected := state.nextReplayRecord()
		if !equalEvents(event, expected) {
			state.violate(fmt.Sprintf("activation record is %+v, history records %+v", event, expected))
		}
		state.replayIndex++
	}
	state.records = append(state.records, cloneEvent(event))
}

// nextReplayRecord peeks at the saved effect or choice expected next from the
// replaying protocol.
func (state *scheduleState) nextReplayRecord() Event {
	if state.replayIndex >= len(state.replayRecords) {
		state.violate("activation produced a record missing from history")
	}
	return cloneEvent(state.replayRecords[state.replayIndex])
}

// claimUniqueEffect rejects reuse of a key both within this activation and across
// earlier committed activations.
func claimUniqueEffect[K comparable](committed, activation map[K]struct{}, key K, message string) {
	if _, exists := committed[key]; exists {
		panic(Violation{Message: message})
	}
	if _, exists := activation[key]; exists {
		panic(Violation{Message: message})
	}
	activation[key] = struct{}{}
}

// requireActive enforces the lifetime of the Schedule handed to Activate.
func (schedule *Schedule) requireActive() *scheduleState {
	if schedule == nil || schedule.state == nil || !schedule.state.active {
		panic(Violation{Message: "Schedule used outside its activation"})
	}
	return schedule.state
}

// requireActor checks that protocol-only operations are used from an ordinary
// actor. Emulator schedules expose local Output at each participant.
func (schedule *Schedule) requireActor() *scheduleState {
	state := schedule.requireActive()
	if state.emulatorOutputs != nil {
		state.violate("an emulator delivery may only schedule Output")
	}
	return state
}

// close revokes the activation's Schedule before control returns to the party.
func (schedule *Schedule) close() {
	if schedule != nil && schedule.state != nil {
		schedule.state.active = false
	}
}

// effects returns the ordered work that the party must apply after Activate
// returns.
func (schedule *Schedule) effects() []Event { return schedule.state.effects }

// records returns the activation trace, including Choice results needed for
// deterministic replay.
func (schedule *Schedule) records() []Event { return schedule.state.records }

// localMessageKey identifies a received message inside one actor. The actor already
// fixes its own party and SID.
type localMessageKey struct {
	from ID
	mid  ID
}

// storedMessage keeps the message body and its position in the receiver's history.
type storedMessage struct {
	body       Body
	receivedAt int
}

// messageStore supports both lookup by sender and MID and iteration over newly
// received messages. It publishes the next batch of iterator keys at the activation
// boundary.
type messageStore struct {
	values map[localMessageKey]storedMessage
	// Keys admitted since the last activation. beginActivation sorts this batch
	// so protocols cannot use transport arrival order to break ties.
	pending []localMessageKey
	// Previously published batches in iteration order. The shared unread cursor
	// indexes this sequence.
	ordered []localMessageKey
	next    int
	warn    decodeWarningSink
}

// storedValue owns the opaque body of one entry in a local input or output stream.
type storedValue struct {
	body Body
}

// streamStore keeps an append-only sequence and one shared default read position
// for each input or output key.
type streamStore[K comparable] struct {
	// Append-only values partitioned by caller-visible stream key.
	values map[K][]storedValue
	// The default cursor shared by Get and Next. Each separately created Stream
	// has its own cursor.
	next map[K]int
	warn decodeWarningSink
}

// inputStore groups a caller's inputs by MID at the receiving actor.
type inputStore = streamStore[ID]

// localOutputKey selects an output stream at a parent by naming the child and the
// output MID.
type localOutputKey struct {
	child ID
	mid   ID
}

// outputStore keeps separate streams so two children can use the same output MID.
type outputStore = streamStore[localOutputKey]

// Messages exposes received messages and a shared unread-message cursor.
type Messages struct {
	store *messageStore
}

// Get returns an independent copy of one received JSON body.
func (messages Messages) Get(from ID, mid ID) (Body, bool) {
	mustValidID("sender", from)
	mustValidID("message", mid)
	if messages.store == nil {
		return nil, false
	}
	message, ok := messages.store.values[localMessageKey{from: from, mid: mid}]
	if !ok {
		return nil, false
	}
	return mustNormalizeBody(message.body), true
}

// GetAs returns one received message decoded as T. ListenAs controls admission;
// reading is a separate interpretation of the stored JSON value.
func (messages Messages) GetAs[T any](from ID, mid ID) (T, bool) {
	body, ok := messages.Get(from, mid)
	if !ok {
		var zero T
		return zero, false
	}
	return decodeBody[T](body), true
}

// Inputs exposes the append-only input streams delivered by the parent session.
type Inputs struct {
	store *inputStore
}

// Get peeks at the next unread JSON value on an input stream without advancing
// its default cursor. The returned body is an independent copy.
func (inputs Inputs) Get(mid ID) (Body, bool) {
	mustValidID("input", mid)
	if inputs.store == nil {
		return nil, false
	}
	values := inputs.store.values[mid]
	index := inputs.store.next[mid]
	if index >= len(values) {
		return nil, false
	}
	return mustNormalizeBody(values[index].body), true
}

// GetAs strictly decodes the next unread input with this MID while leaving its
// cursor in place.
func (inputs Inputs) GetAs[T any](mid ID) (T, bool) {
	body, ok := inputs.Get(mid)
	if !ok {
		var zero T
		return zero, false
	}
	return decodeBody[T](body), true
}

// Next returns the next value on one input stream using that stream's shared
// default cursor. Calls through copied Inputs values advance the same cursor.
// Use Stream when an independent cursor is required.
func (inputs Inputs) Next(mid ID) (Body, bool) {
	mustValidID("input", mid)
	if inputs.store == nil || inputs.store.next == nil {
		return nil, false
	}
	return nextStoredValue(inputs.store.values, inputs.store.next, mid)
}

// NextAs returns the next value from the same default cursor as Next, decoded
// as T.
func (inputs Inputs) NextAs[T any](mid ID) (T, bool) {
	body, ok := inputs.Next(mid)
	if !ok {
		var zero T
		return zero, false
	}
	return decodeBody[T](body), true
}

// Stream returns an independent, storable cursor over one opaque JSON input
// stream. Values appended after the cursor is created become available to
// later Next calls. The cursor belongs to protocol state and is reconstructed
// by replay.
func (inputs Inputs) Stream(mid ID) *Stream[Body] {
	mustValidID("input", mid)
	return newStream[Body](func() []storedValue {
		if inputs.store == nil {
			return nil
		}
		return inputs.store.values[mid]
	})
}

// StreamAs starts an independent cursor at the first input with this MID and
// strictly decodes each value as T.
func (inputs Inputs) StreamAs[T any](mid ID) *Stream[T] {
	mustValidID("input", mid)
	return newStream[T](func() []storedValue {
		if inputs.store == nil {
			return nil
		}
		return inputs.store.values[mid]
	})
}

// Outputs exposes append-only streams delivered by child sessions.
type Outputs struct {
	store *outputStore
}

// Get peeks at the next unread JSON value on a child output stream without
// advancing its default cursor. The returned body is an independent copy.
func (outputs Outputs) Get(child, mid ID) (Body, bool) {
	mustValidID("child", child)
	mustValidID("output", mid)
	if outputs.store == nil {
		return nil, false
	}
	key := localOutputKey{child: child, mid: mid}
	values := outputs.store.values[key]
	index := outputs.store.next[key]
	if index >= len(values) {
		return nil, false
	}
	return mustNormalizeBody(values[index].body), true
}

// GetAs strictly decodes the next unread output of this child and MID without
// advancing the shared cursor.
func (outputs Outputs) GetAs[T any](child, mid ID) (T, bool) {
	body, ok := outputs.Get(child, mid)
	if !ok {
		var zero T
		return zero, false
	}
	return decodeBody[T](body), true
}

// Next returns the next value on one child-output stream using that stream's
// shared default cursor. Calls through copied Outputs values advance the same
// cursor. Use Stream when an independent cursor is required.
func (outputs Outputs) Next(child, mid ID) (Body, bool) {
	mustValidID("child", child)
	mustValidID("output", mid)
	if outputs.store == nil || outputs.store.next == nil {
		return nil, false
	}
	key := localOutputKey{child: child, mid: mid}
	return nextStoredValue(outputs.store.values, outputs.store.next, key)
}

// NextAs returns the next value from the same default cursor as Next, decoded
// as T.
func (outputs Outputs) NextAs[T any](child, mid ID) (T, bool) {
	body, ok := outputs.Next(child, mid)
	if !ok {
		var zero T
		return zero, false
	}
	return decodeBody[T](body), true
}

// Stream returns an independent, storable cursor over one opaque JSON output
// stream.
func (outputs Outputs) Stream(child, mid ID) *Stream[Body] {
	mustValidID("child", child)
	mustValidID("output", mid)
	key := localOutputKey{child: child, mid: mid}
	return newStream[Body](func() []storedValue {
		if outputs.store == nil {
			return nil
		}
		return outputs.store.values[key]
	})
}

// StreamAs starts an independent typed cursor at the first output of this child and
// MID.
func (outputs Outputs) StreamAs[T any](child, mid ID) *Stream[T] {
	mustValidID("child", child)
	mustValidID("output", mid)
	key := localOutputKey{child: child, mid: mid}
	return newStream[T](func() []storedValue {
		if outputs.store == nil {
			return nil
		}
		return outputs.store.values[key]
	})
}

// nextStoredValue implements the shared consuming cursor for both local input and
// output streams.
func nextStoredValue[K comparable](values map[K][]storedValue, next map[K]int, key K) (Body, bool) {
	stream := values[key]
	index := next[key]
	if index >= len(stream) {
		return nil, false
	}
	next[key] = index + 1
	return mustNormalizeBody(stream[index].body), true
}

// Stream is a JSON-decoding cursor over an append-only local input or output
// stream. It may be retained in StateMachine state and used across
// activations. Stream[Body] exposes opaque JSON; other instantiations decode
// each value as T. A cursor is not safe for concurrent use. Protocol cursors
// are used only during Activate; Party cursors can be read while Actors run.
type Stream[T any] struct {
	read func(int) (Body, bool)
	next int
}

// newStream gives a reader its own cursor over a growing stream so later appends
// remain visible.
func newStream[T any](values func() []storedValue) *Stream[T] {
	return &Stream[T]{read: func(index int) (Body, bool) {
		stream := values()
		if index >= len(stream) {
			return nil, false
		}
		return cloneBody(stream[index].body), true
	}}
}

// Next returns the next value currently available on the stream.
func (stream *Stream[T]) Next() (T, bool) {
	if stream == nil || stream.read == nil {
		var zero T
		return zero, false
	}
	body, ok := stream.read(stream.next)
	if !ok {
		var zero T
		return zero, false
	}
	stream.next++
	return decodeBody[T](body), true
}

// Ports is the protocol-facing embedded facet of a runtime Actor. Embed it by
// value in a StateMachine implementation to access Me, Messages, Inputs, and
// Outputs. The framework binds it when the runtime Actor is created and keeps
// scheduling, history, ingress, and egress state private.
type Ports struct {
	// Remote and self messages admitted to this actor, addressed by sender and
	// MID.
	Messages Messages
	// Inputs supplied by this actor's parent, or by the external caller at
	// base.
	Inputs Inputs
	// Outputs received from this actor's children, addressed by child name and
	// MID.
	Outputs Outputs
	me      ID
	bound   bool
}

// frameworkStateMachine marks protocol types that embed the framework's Ports.
func (*Ports) frameworkStateMachine() {}

// Me returns the party name bound to this actor, also used as the sender identity
// of its messages.
func (ports *Ports) Me() ID {
	if !ports.bound {
		panic("Ports.Me called before the framework bound the StateMachine")
	}
	return ports.me
}

// bindFramework connects a fresh protocol instance to its runtime-owned ports and
// rejects accidental reuse of the same instance.
func (ports *Ports) bindFramework(context machineContext) error {
	if ports.bound {
		return fmt.Errorf("StateMachine was returned by a factory more than once")
	}
	ports.me = context.me
	ports.Messages = Messages{store: context.messages}
	ports.Inputs = Inputs{store: context.inputs}
	ports.Outputs = Outputs{store: context.outputs}
	ports.bound = true
	return nil
}

// bindableStateMachine is the framework side of embedded Ports, used during actor
// creation.
type bindableStateMachine interface {
	StateMachine
	bindFramework(machineContext) error
}

// machineContext supplies the new actor with its party identity and its three local
// views of ingress.
type machineContext struct {
	me       ID
	messages *messageStore
	inputs   *inputStore
	outputs  *outputStore
}
