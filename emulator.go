package dissy

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
)

// Emulator is one joint state machine per session. GetMenu may learn from the
// durable inputs. On the same cut without a selection it must be idempotent.
// Activate interprets a selected choice and may output at any participant.
type Emulator interface {
	// GetMenu returns the currently possible choices. On the same durable
	// inputs and honesty information, asking twice without taking a choice must
	// give the same menu.
	GetMenu(*EmulatorView) EmulatorMenu
	// Activate receives the selected ID and supplied value. The emulator can
	// schedule ordinary local outputs through any participant's port.
	Activate(EmulatorChoice, Schedules)
}

// Schedules provides the ordinary local Output operation at each party.
type Schedules map[ID]*Schedule

// DecisionKind describes how a teaching diagram depicts an emulator menu entry. The
// emulator interprets the opaque choice ID in Activate.
type DecisionKind string

const DeliverFromTo DecisionKind = "deliverFromTo"

// EmulatorInput describes one newly durable input. Index identifies its zero-based
// position in the local endpoint's history; repeated equal bodies stay distinct.
type EmulatorInput struct {
	Endpoint Endpoint `json:"endpoint"`
	MID      ID       `json:"mid"`
	Index    int      `json:"index"`
	Body     Body     `json:"body"`
}

// EmulatorDecision separates an offered scheduling choice from its diagram.
// GetMenu supplies the complete current menu. Repeating an unchanged
// decision preserves its identity and order; changing it invalidates old clicks.
// InputIndex -1 gives a diagram-only source, without inventing a protocol input.
type EmulatorDecision struct {
	// The emulator's name for this choice, unique within the current session
	// menu.
	ID  string `json:"id"`
	SID SID    `json:"sid"` // Set by the joint session.
	// Diagram convention for this entry. Its arrow endpoints and MID are
	// display information.
	Kind DecisionKind `json:"kind"`
	From Endpoint     `json:"from"`
	To   Endpoint     `json:"to"`
	// An optional history position anchors the source of a diagram arrow.
	InputIndex int `json:"inputIndex"`
	MID        ID  `json:"mid"`
	// A fixed choice value, or the default supplied for an arbitrary-value
	// choice.
	Body   Body `json:"body"`
	OwedTo []ID `json:"owedTo,omitempty"` // Participants owed this choice for liveness.
	// Whether the scheduler can supply another value when selecting this entry.
	Arbitrary bool `json:"arbitrary"`
	Protocol  ID   `json:"protocol"`
	// Generation assigned by the framework. Together with the ID it lets
	// Execute reject a stale choice.
	Order uint64 `json:"order"`
}

// EmulatorDelivery connects a selected choice to one local Output actually
// produced by Activate. Its endpoint and history position let a diagram locate
// the output. When persistence is enabled, the party publishes this local cut
// before the parent can take another step.
type EmulatorDelivery struct {
	Endpoint Endpoint         `json:"endpoint"` // Where Activate actually scheduled Output.
	Decision EmulatorDecision `json:"decision"`
	// Position of the actual output in the producing endpoint's history.
	OutputIndex int  `json:"outputIndex"`
	OutputMID   ID   `json:"outputMID"`
	OutputBody  Body `json:"outputBody"`
}

// EmulatorView presents the joint session's current durable cut. Read
// Inputs[party] like an ordinary actor's Inputs. Default cursors and independent
// Streams belong to this emulator session and persist across its activations.
// Use all ports and their saved cursors only while the emulator is executing.
type EmulatorView struct {
	SID    SID
	Inputs map[ID]Inputs
	// NewInputs lists the inputs newly admitted to GetMenu. Reading
	// the notification does not advance any stream cursor.
	NewInputs []EmulatorInput
	Honest    map[ID]bool // One entry for each attached participant.
	state     *emulatorActivationState
}

// Action selects this entry in its joint session. Diagram labels are optional.
func (decision EmulatorDecision) Action() Action {
	return Action{Kind: ActionDecision, SID: decision.SID, Decision: decision.ID, Order: decision.Order}
}

// EmulatorChoice contains the emulator's opaque entry ID and the selected value.
type EmulatorChoice struct {
	ID    string
	Value Body
}

// emulatorActivationState keeps a menu call's lifetime, input locations and any
// assumption failure reported by the emulator.
type emulatorActivationState struct {
	open      bool
	inputs    map[ID]*emulatorPartyInputs
	breakdown string
}

// EmulatorMenu lists the available scheduler choices in a deterministic order.
type EmulatorMenu []EmulatorDecision

// Offer adds an optional choice to the menu.
func (menu *EmulatorMenu) Offer(decision EmulatorDecision) {
	decision.OwedTo = nil
	*menu = append(*menu, decision)
}

// Require names the participants owed this choice while it remains on the menu.
// These names describe liveness. Activate independently chooses its actual outputs.
func (menu *EmulatorMenu) Require(decision EmulatorDecision, to ID, others ...ID) {
	decision.OwedTo = append([]ID{to}, others...)
	*menu = append(*menu, decision)
}

// ValueAsZ interprets the selected value as T, substituting a fresh zero when
// decoding fails. Ill-typed adversarial data is a choice, not a failed run;
// the emulator defines the meaning of that zero just as it does any other value.
func (choice *EmulatorChoice) ValueAsZ[T any]() T {
	return UnmarZ[T](choice.Value)
}

// Breakdown stops the execution because this emulator's assumptions no longer
// hold. It is neither normal termination nor a counterexample to liveness.
func (view *EmulatorView) Breakdown(reason string) {
	view.checkOpen()
	if reason == "" {
		panic(Violation{Message: "emulator Breakdown requires a reason"})
	}
	view.state.breakdown = reason
}

// EmulatorBreakdown records which joint session declared that the assumptions of
// its functionality no longer hold.
type EmulatorBreakdown struct {
	SID    SID
	Reason string
}

// Error identifies the session and includes the reason supplied by its emulator.
func (failure *EmulatorBreakdown) Error() string {
	return fmt.Sprintf("emulator %s: assumptions violated: %s", failure.SID, failure.Reason)
}

// checkOpen limits operations on this view to the GetMenu call that received it.
func (view *EmulatorView) checkOpen() {
	if view == nil || view.state == nil || !view.state.open {
		panic(Violation{Message: "emulator activation has expired"})
	}
}

// EmulatorBinding is shared by the participating Libraries. Its factory creates
// independent joint machines for distinct SIDs; it is not a runtime owner for
// Parties, transport, persistence, or scheduling. Create a fresh binding on reset.
type EmulatorBinding struct {
	mu       sync.Mutex
	factory  func() Emulator
	parties  map[ID]*Party
	sessions map[SID]*emulatorSession
	// Actual Outputs wait here in issue order until the addressed local ports
	// can accept them.
	pending []emulatorOutput
	// Readers can inspect the published menus and deliveries without calling
	// protocol code or advancing the emulator.
	view atomic.Pointer[emulatorObservation]
}

// emulatorOutput pairs a selected choice with one local Output actually scheduled
// during its activation.
type emulatorOutput struct {
	decision EmulatorDecision
	event    Event
}

// emulatorSession owns one joint machine and the durable input streams at every
// participating party for its SID.
type emulatorSession struct {
	protocol ID
	machine  Emulator
	// For each passive endpoint, the length of the history prefix already
	// examined for inputs.
	seen   map[Endpoint]int
	inputs map[ID]*emulatorPartyInputs
	// The previous decisions let the binding preserve a choice's scheduling
	// identity across unchanged menus.
	known  map[string]EmulatorDecision
	honest map[ID]bool
	// The full menu returned by the emulator for the current cut.
	open []EmulatorDecision
	// The observation trace records actual outputs so the diagram can locate
	// them in a recipient's history.
	deliveries []EmulatorDelivery
}

// emulatorObservation is an immutable snapshot for schedulers and diagrams reading
// the binding without entering its joint machine.
type emulatorObservation struct {
	decisions      []EmulatorDecision
	deliveries     []EmulatorDelivery
	inputFrontiers map[Endpoint]int
}

var emulatorDecisionSequence atomic.Uint64

// NewEmulator creates a binding to share among participants in one run. Its factory
// supplies independent machines for distinct session IDs.
func NewEmulator(factory func() Emulator) *EmulatorBinding {
	if factory == nil {
		panic(fmt.Errorf("nil emulator factory"))
	}
	binding := &EmulatorBinding{factory: factory, parties: make(map[ID]*Party), sessions: make(map[SID]*emulatorSession)}
	binding.view.Store(&emulatorObservation{})
	return binding
}

// RegisterEmulator installs a joint implementation for a named child protocol.
// Parents continue to use their ordinary child Input and Output ports.
func (library *Library) RegisterEmulator(protocol ID, binding *EmulatorBinding) {
	if library == nil {
		panic(fmt.Errorf("nil library"))
	}
	library.mu.Lock()
	defer library.mu.Unlock()
	if library.frozen || !protocol.Valid() || protocol == "base" || binding == nil {
		panic(fmt.Errorf("invalid emulator registration %q (requires an unfrozen Library and a child protocol)", protocol))
	}
	if library.factories[protocol] != nil || library.emulators[protocol] != nil {
		panic(fmt.Errorf("protocol %q is already registered", protocol))
	}
	library.emulators[protocol] = binding
}

// emulator resolves a protocol name while a party constructs the local child
// endpoint.
func (library *Library) emulator(protocol ID) *EmulatorBinding {
	if library == nil {
		return nil
	}
	library.mu.RLock()
	defer library.mu.RUnlock()
	return library.emulators[protocol]
}

// emulatorBindings lists each joint binding once in reproducible protocol-name
// order.
func (library *Library) emulatorBindings() []*EmulatorBinding {
	if library == nil {
		return nil
	}
	library.mu.RLock()
	defer library.mu.RUnlock()
	var result []*EmulatorBinding
	protocols := make([]ID, 0, len(library.emulators))
	for protocol := range library.emulators {
		protocols = append(protocols, protocol)
	}
	slices.Sort(protocols)
	for _, protocol := range protocols {
		binding := library.emulators[protocol]
		if !slices.Contains(result, binding) {
			result = append(result, binding)
		}
	}
	return result
}

// emulatorBindings obtains the joint bindings of this party's attached library.
func (party *Party) emulatorBindings() []*EmulatorBinding {
	party.mu.RLock()
	lib := party.library
	party.mu.RUnlock()
	return lib.emulatorBindings()
}

// attach registers the local party whose session endpoints will contribute inputs
// to the joint machine.
func (binding *EmulatorBinding) attach(party *Party) {
	binding.mu.Lock()
	defer binding.mu.Unlock()
	if previous := binding.parties[party.Me()]; previous != nil && previous != party {
		panic(fmt.Errorf("emulator already belongs to another Party named %q", party.Me()))
	}
	binding.parties[party.Me()] = party
}

// Emulated identifies a passive endpoint. It has a history but no local Step.
func (party *Party) Emulated(sid SID) bool {
	actor := party.actor(sid)
	return actor != nil && actor.emulator != nil
}

// EmulatorInputFrontier counts the local history events examined while admitting
// durable inputs to the emulator's published menu. It is zero if this endpoint
// has no published frontier.
func (party *Party) EmulatorInputFrontier(sid SID) int {
	actor := party.actor(sid)
	if actor == nil || actor.emulator == nil {
		return 0
	}
	return actor.emulator.view.Load().inputFrontiers[actor.endpoint]
}

// refreshEmulators runs only after releasing a complete local action's locks.
// Each binding serializes its own joint computation, then takes a consistent
// local cut at every participant. Observation never acquires the binding lock.
func (party *Party) refreshEmulators() {
	// Normally the domain contains only this Party. Include every member for
	// shared checkpoints, and never acquire two binding locks at once.
	party.domain.mu.RLock()
	parties := slices.Clone(party.domain.parties)
	party.domain.mu.RUnlock()
	slices.SortFunc(parties, func(a, b *Party) int { return cmp.Compare(a.Me(), b.Me()) })
	var bindings []*EmulatorBinding
	for _, member := range parties {
		for _, binding := range member.emulatorBindings() {
			if !slices.Contains(bindings, binding) {
				bindings = append(bindings, binding)
			}
		}
	}
	for _, binding := range bindings {
		if err := binding.update(nil); err != nil {
			var breakdown *EmulatorBreakdown
			if errors.As(err, &breakdown) {
				continue // The typed cause has already stopped its participants.
			}
			panic(Violation{Message: err.Error()})
		}
	}
}

// lockParties takes participant action barriers in party-name order to examine a
// consistent cut.
func (binding *EmulatorBinding) lockParties() ([]*Party, func()) {
	parties := make([]*Party, 0, len(binding.parties))
	for _, party := range binding.parties {
		parties = append(parties, party)
	}
	slices.SortFunc(parties, func(a, b *Party) int { return cmp.Compare(a.Me(), b.Me()) })
	var domains []*failureDomain
	for _, party := range parties {
		if !slices.Contains(domains, party.domain) {
			party.domain.actions.Lock()
			domains = append(domains, party.domain)
		}
	}
	return parties, func() {
		for i := len(domains) - 1; i >= 0; i-- {
			domains[i].actions.Unlock()
		}
		for _, party := range parties {
			party.notify()
		}
	}
}

// update advances one binding and refreshes other bindings whose inputs became
// durable as a result.
func (binding *EmulatorBinding) update(selected *Action) error {
	var persisted []*Party
	if err := binding.advance(selected, &persisted); err != nil {
		return err
	}
	// A recipient cut can also publish inputs for other emulator bindings.
	// Refresh those bindings only after releasing this binding and its parties.
	for _, party := range persisted {
		party.refreshEmulators()
	}
	return nil
}

// advance admits each newly durable endpoint input once, refreshes the session
// menus and, if requested, invokes the joint machine on a currently offered choice.
func (binding *EmulatorBinding) advance(selected *Action, persisted *[]*Party) (err error) {
	binding.mu.Lock()
	defer binding.mu.Unlock()
	parties, unlock := binding.lockParties()
	defer unlock()
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("emulator activation failed: %v", failure)
			for _, party := range parties {
				party.domain.requestFailure(err)
				party.domain.finishFailureLocked()
			}
			binding.view.Store(&emulatorObservation{})
			panic(failure)
		}
		if err != nil && !errors.Is(err, ErrActionUnavailable) {
			for _, party := range parties {
				party.domain.requestFailure(err)
				party.domain.finishFailureLocked()
			}
			var breakdown *EmulatorBreakdown
			if errors.As(err, &breakdown) {
				binding.publishObservation() // Keep the already selected trace visible.
			} else {
				binding.view.Store(&emulatorObservation{})
			}
		} else {
			binding.publishObservation()
		}
	}()
	for _, party := range parties {
		if party.Failure() != nil {
			return fmt.Errorf("emulator participant %q failed: %w", party.Me(), party.Failure())
		}
		if party.transport != nil && party.transport.transportRuntime().modeFor(party.Me()) != TransportInMemory {
			return fmt.Errorf("emulators require INMEM execution")
		}
	}
	if err := binding.releaseOutputs(persisted); err != nil {
		return err
	}
	fresh := make(map[SID][]EmulatorInput)
	for _, party := range parties {
		if party.recovery != nil {
			continue
		}
		actors := party.actorSnapshot()
		slices.SortFunc(actors, func(a, b *actorRuntime) int { return cmp.Compare(a.endpoint.SID, b.endpoint.SID) })
		for _, actor := range actors {
			if actor.emulator != binding {
				continue
			}
			session := binding.sessions[actor.endpoint.SID]
			if session == nil {
				machine := binding.factory()
				if machine == nil {
					return fmt.Errorf("emulator factory returned nil")
				}
				session = &emulatorSession{machine: machine, protocol: actor.protocol, seen: make(map[Endpoint]int), inputs: make(map[ID]*emulatorPartyInputs), known: make(map[string]EmulatorDecision)}
				binding.sessions[actor.endpoint.SID] = session
			}
			frontier := len(actor.history)
			if party.persist != nil {
				frontier = party.Persisted().Frontiers[actor.endpoint]
			}
			for index := session.seen[actor.endpoint]; index < frontier; index++ {
				event := actor.history[index]
				if event.Kind != EventInput {
					continue
				}
				input := EmulatorInput{Endpoint: actor.endpoint, MID: event.MID, Index: index, Body: cloneBody(event.Body)}
				session.partyInputs(party, actor.endpoint.SID).append(input)
				fresh[actor.endpoint.SID] = append(fresh[actor.endpoint.SID], input)
			}
			session.seen[actor.endpoint] = max(session.seen[actor.endpoint], frontier)
		}
	}
	sids := make([]SID, 0, len(binding.sessions))
	for sid := range binding.sessions {
		sids = append(sids, sid)
	}
	slices.Sort(sids)
	honest := binding.honestParties()
	for _, sid := range sids {
		session := binding.sessions[sid]
		if len(fresh[sid]) != 0 || !maps.Equal(session.honest, honest) {
			session.honest = honest
			if err := binding.refreshMenu(sid, session, fresh[sid]); err != nil {
				return err
			}
		}
	}
	if selected != nil {
		session := binding.sessions[selected.SID]
		index := -1
		if session != nil {
			index = slices.IndexFunc(session.open, func(d EmulatorDecision) bool {
				return d.ID == selected.Decision && d.Order == selected.Order
			})
		}
		if index < 0 {
			return fmt.Errorf("%w: emulator decision is no longer open", ErrActionUnavailable)
		}
		decision := session.open[index]
		if selected.Value != "" {
			if !decision.Arbitrary {
				return fmt.Errorf("%w: this decision has a fixed body", ErrActionUnavailable)
			}
			body, err := normalizeJSON(Body(selected.Value))
			if err != nil {
				body = Body("null") // Every value choice completes, even malformed JSON.
			}
			decision.Body = body
		}
		binding.activate(session, decision)
		if err := binding.releaseOutputs(persisted); err != nil {
			return err
		}
		return binding.refreshMenu(selected.SID, session, nil)
	}
	return nil
}

// honestParties reports the participants' party-wide corruption status to the joint
// machine.
func (binding *EmulatorBinding) honestParties() map[ID]bool {
	result := make(map[ID]bool, len(binding.parties))
	for id, party := range binding.parties {
		result[id] = !party.Corrupted()
	}
	return result
}

// newView presents persistent per-party stream cursors plus a separate notification
// containing just the newly durable inputs.
func (binding *EmulatorBinding) newView(sid SID, session *emulatorSession, inputs []EmulatorInput) *EmulatorView {
	view := &EmulatorView{
		SID: sid, Inputs: make(map[ID]Inputs, len(binding.parties)), Honest: maps.Clone(session.honest),
		state: &emulatorActivationState{open: true, inputs: session.inputs},
	}
	for id, party := range binding.parties {
		view.Inputs[id] = session.partyInputs(party, sid).ports
	}
	for _, input := range inputs {
		input.Body = cloneBody(input.Body)
		view.NewInputs = append(view.NewInputs, input)
	}
	return view
}

// refreshMenu asks the emulator to enumerate its own choices, checks their IDs and
// preserves scheduling order for unchanged entries.
func (binding *EmulatorBinding) refreshMenu(sid SID, session *emulatorSession, inputs []EmulatorInput) error {
	view := binding.newView(sid, session, inputs)
	defer func() { view.state.open = false }()
	options := session.machine.GetMenu(view)
	if view.state.breakdown != "" {
		return &EmulatorBreakdown{SID: sid, Reason: view.state.breakdown}
	}
	menu := make([]EmulatorDecision, 0, len(options))
	seen := make(map[string]bool)
	for _, decision := range options {
		if decision.ID == "" || seen[decision.ID] {
			return fmt.Errorf("empty or duplicate emulator decision ID %q", decision.ID)
		}
		seen[decision.ID] = true
		decision.SID = sid
		decision.Protocol = session.protocol
		decision.OwedTo = slices.Clone(decision.OwedTo)
		slices.Sort(decision.OwedTo)
		decision.OwedTo = slices.Compact(decision.OwedTo)
		for _, party := range decision.OwedTo {
			if binding.parties[party] == nil {
				return fmt.Errorf("emulator requirement %q is owed to unknown party %q", decision.ID, party)
			}
		}
		if decision.Body != nil {
			decision.Body = mustNormalizeBody(decision.Body)
		} else {
			decision.Body = Body("null")
		}
		if previous, exists := session.known[decision.ID]; exists && sameDecision(previous, decision) {
			decision.Order = previous.Order
		} else {
			decision.Order = emulatorDecisionSequence.Add(1)
		}
		session.known[decision.ID] = cloneDecision(decision)
		menu = append(menu, cloneDecision(decision))
	}
	session.open = menu
	return nil
}

// activate passes the opaque selection to the machine with one Output port per
// party. The machine chooses the recipients of its actual outputs.
func (binding *EmulatorBinding) activate(session *emulatorSession, decision EmulatorDecision) {
	var outputs []Event
	schedules := make(Schedules, len(binding.parties))
	for id := range binding.parties {
		port := &Schedule{state: &scheduleState{
			active: true, endpoint: Endpoint{Party: id, SID: decision.SID}, emulatorOutputs: &outputs,
		}}
		schedules[id] = port
		defer port.close()
	}
	session.machine.Activate(EmulatorChoice{ID: decision.ID, Value: cloneBody(decision.Body)}, schedules)
	for _, event := range outputs {
		binding.pending = append(binding.pending, emulatorOutput{decision, event})
	}
}

// sameDecision tests whether a menu entry still offers the same choice with the
// same liveness obligations. Diagram coordinates have no bearing on the decision.
func sameDecision(a, b EmulatorDecision) bool {
	return a.ID == b.ID && slices.Equal(a.OwedTo, b.OwedTo) && a.Arbitrary == b.Arbitrary && equalBodies(a.Body, b.Body)
}

// releaseOutputs routes what Activate actually produced. An endpoint can be
// recovering, or its parent may not have typed the session yet. Keep its
// outputs in order in the surviving joint binding until its port is available.
func (binding *EmulatorBinding) releaseOutputs(persisted *[]*Party) error {
	waiting := binding.pending[:0]
	var dirty []*Party
	for _, output := range binding.pending {
		event := output.event
		party := binding.parties[event.From.Party]
		if party.recovery != nil {
			waiting = append(waiting, output)
			continue
		}
		if party.isRetired(event.From.SID) {
			continue
		}
		parent := party.actor(event.To.SID)
		if parent == nil || parent.library.emulator(parent.childTypes[event.From.SID.LocalID()]) != binding {
			waiting = append(waiting, output)
			continue
		}
		if party.actor(event.From.SID) == nil {
			// A passive port can first see output. Type still only declares
			// the child; materialize its history on its first actual I/O.
			port, err := newActorRuntime(event.From, parent.childTypes[event.From.SID.LocalID()], parent.library)
			if err != nil {
				return err
			}
			party.addActor(port)
		}
		position, err := party.recordEmulatorOutput(event)
		if err != nil {
			return err
		}
		session := binding.sessions[event.From.SID]
		session.deliveries = append(session.deliveries, EmulatorDelivery{
			Decision: output.decision, Endpoint: event.From, OutputIndex: position, OutputMID: event.MID, OutputBody: event.Body,
		})
		if party.persist != nil && !slices.Contains(dirty, party) {
			dirty = append(dirty, party)
		}
	}
	clear(binding.pending[len(waiting):])
	binding.pending = waiting
	// Persist each complete local cut before its parent can take a step.
	for _, party := range dirty {
		if _, err := party.domain.snapshotLocked(party.persist); err != nil {
			return err
		}
		if !slices.Contains(*persisted, party) {
			*persisted = append(*persisted, party)
		}
	}
	return nil
}

// recordEmulatorOutput journals both ends of the local Output atomically.
// Its caller holds the Party's action barrier through the subsequent snapshot.
func (party *Party) recordEmulatorOutput(event Event) (int, error) {
	actor := party.actor(event.From.SID)
	parent := party.actor(event.To.SID)
	actor.mu.Lock()
	defer actor.mu.Unlock()
	parent.mu.Lock()
	defer parent.mu.Unlock()
	position := len(actor.history)
	parentStart := len(parent.history)
	actor.history = append(actor.history, cloneEvent(event))
	if err := receiveOutput(parent, event); err != nil {
		return 0, err
	}
	if err := party.journal(journalAppends(map[Endpoint]*actorRuntime{actor.endpoint: actor, parent.endpoint: parent}, map[Endpoint]int{actor.endpoint: position, parent.endpoint: parentStart})); err != nil {
		return 0, err
	}
	return position, nil
}

// cloneDecision detaches value bytes and obligation recipients before sharing a
// menu entry with observers.
func cloneDecision(decision EmulatorDecision) EmulatorDecision {
	decision.OwedTo = slices.Clone(decision.OwedTo)
	decision.Body = cloneBody(decision.Body)
	return decision
}

// publishObservation publishes a snapshot of menus, actual deliveries and durable
// input positions for all sessions in this binding.
func (binding *EmulatorBinding) publishObservation() {
	view := &emulatorObservation{inputFrontiers: make(map[Endpoint]int)}
	for _, session := range binding.sessions {
		maps.Copy(view.inputFrontiers, session.seen)
		for _, decision := range session.open {
			view.decisions = append(view.decisions, cloneDecision(decision))
		}
		for _, delivery := range session.deliveries {
			delivery.Decision = cloneDecision(delivery.Decision)
			delivery.OutputBody = cloneBody(delivery.OutputBody)
			view.deliveries = append(view.deliveries, delivery)
		}
	}
	slices.SortFunc(view.decisions, func(a, b EmulatorDecision) int { return cmp.Compare(a.Order, b.Order) })
	slices.SortStableFunc(view.deliveries, func(a, b EmulatorDelivery) int { return cmp.Compare(a.Decision.Order, b.Decision.Order) })
	binding.view.Store(view)
}

// executeEmulatorDecision routes the selected session and decision to its owning
// binding, which checks that the choice is still current.
func (scheduler *Scheduler) executeEmulatorDecision(action Action) error {
	if action.Party != "" || action.Message != (MessageKey{}) {
		return fmt.Errorf("%w: a joint choice addresses a session", ErrActionUnavailable)
	}
	for _, binding := range scheduler.emulatorBindings() {
		for _, decision := range binding.view.Load().decisions {
			if decision.SID == action.SID && decision.ID == action.Decision && decision.Order == action.Order {
				return binding.update(&action)
			}
		}
	}
	return fmt.Errorf("%w: emulator decision is no longer open", ErrActionUnavailable)
}

// emulatorBindings visits a joint binding once even when several attached parties
// share it.
func (scheduler *Scheduler) emulatorBindings() []*EmulatorBinding {
	var bindings []*EmulatorBinding
	for _, party := range scheduler.partyList() {
		for _, binding := range party.emulatorBindings() {
			if !slices.Contains(bindings, binding) {
				bindings = append(bindings, binding)
			}
		}
	}
	return bindings
}

// EmulatorDecisions returns the open choices in generation order for an interactive
// driver inspecting this run.
func (scheduler *Scheduler) EmulatorDecisions() []EmulatorDecision {
	if scheduler.Breakdown() != "" {
		return nil
	}
	var decisions []EmulatorDecision
	for _, binding := range scheduler.emulatorBindings() {
		for _, decision := range binding.view.Load().decisions {
			decisions = append(decisions, cloneDecision(decision))
		}
	}
	slices.SortFunc(decisions, func(a, b EmulatorDecision) int { return cmp.Compare(a.Order, b.Order) })
	return decisions
}

// Breakdown reports a failed emulator assumption anywhere in this execution.
// The Scheduler stops all attached Parties, including unrelated sessions.
func (scheduler *Scheduler) Breakdown() string {
	for _, party := range scheduler.partyList() {
		var breakdown *EmulatorBreakdown
		if errors.As(party.Failure(), &breakdown) {
			return breakdown.Error()
		}
	}
	return ""
}

// EmulatorDeliveries returns the actual endpoint outputs produced by selected
// choices for drawing the execution.
func (scheduler *Scheduler) EmulatorDeliveries() []EmulatorDelivery {
	var deliveries []EmulatorDelivery
	for _, binding := range scheduler.emulatorBindings() {
		for _, delivery := range binding.view.Load().deliveries {
			delivery.Decision = cloneDecision(delivery.Decision)
			delivery.OutputBody = cloneBody(delivery.OutputBody)
			deliveries = append(deliveries, delivery)
		}
	}
	slices.SortStableFunc(deliveries, func(a, b EmulatorDelivery) int { return cmp.Compare(a.Decision.Order, b.Decision.Order) })
	return deliveries
}
