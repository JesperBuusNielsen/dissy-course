package dissy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
)

// ActionKind names a choice offered by Party Control, independently of how
// messages reached that Party. A private Schedule.Choice is not a scheduler
// action: it is resolved inside one atomic activation.
type ActionKind string

const (
	ActionStep     ActionKind = "step"
	ActionReceive  ActionKind = "receive"
	ActionSnapshot ActionKind = "snapshot"
	ActionReplay   ActionKind = "replay"
	ActionDecision ActionKind = "decision"
	// Crash is explicitly selected by a teaching driver, never by an automatic policy.
	ActionCrash ActionKind = "crash"
)

// Action identifies one currently legal operation at a Party. Step uses SID,
// Receive uses Message (and its SID), and Snapshot addresses the whole Party.
// Actions are descriptions, not capabilities: Party.Execute checks legality
// again when the selected operation starts.
type Action struct {
	Kind    ActionKind `json:"kind"`
	Party   ID         `json:"party,omitempty"`
	SID     SID        `json:"sid,omitempty"`
	Message MessageKey `json:"message,omitempty"`
	// The opaque emulator menu ID selected in SID.
	Decision string `json:"decision,omitempty"`
	// Execute matches Decision and Order against the current menu. A change to
	// this entry's value, value policy or obligations gives it a new Order.
	Order uint64 `json:"order,omitempty"`
	// Value is an optional JSON body for an arbitrary emulator choice. Empty
	// selects its advertised default. Other action kinds cannot carry a value.
	Value string `json:"value,omitempty"`
}

// ErrActionUnavailable means that a scheduler choice is no longer legal. A
// fresh action listing may offer different choices; this is not a Party failure.
var ErrActionUnavailable = errors.New("scheduler action is no longer available")

// Scheduler chooses among the actions offered by its attached Parties. It
// contains no transport or persistence implementation: those components wake
// Party Control, which makes any new choices visible here.
//
// One Scheduler may serve several Parties, or each Party may have its own.
// Run and RunUntilIdle drive its automatic policy. An interactive driver can
// instead use Actions and Execute without starting an automatic loop.
type Scheduler struct {
	mu      sync.Mutex
	parties map[ID]*Party
	changed chan struct{}
	running bool

	// Selection and execution share a lock, so an interactive Execute cannot
	// take an action between the automatic policy's listing and selection.
	dispatch sync.Mutex
	lastSlot actionSlot
	hasSlot  bool
	fifo     bool
	// Continuously enabled actions retain their queue position until selected
	// or withdrawn.
	queue []Action
}

// actionSlot groups legal actions by party and kind for the default scheduler's
// rotation.
type actionSlot struct {
	party ID
	kind  ActionKind
}

// NewScheduler creates the automatic driver. It rotates between parties and action
// kinds and preserves the place of continuously enabled actions within each group.
func NewScheduler() *Scheduler {
	return &Scheduler{
		parties: make(map[ID]*Party),
		changed: make(chan struct{}, 1),
	}
}

// NewFIFOScheduler chooses actions in the order they are first observed as
// legal. Simultaneously observed emulator choices use generation order. A completed
// action that remains legal rejoins the tail on the next scan. This policy
// never exposes arrival order inside the Party's order-free Incoming buffer.
func NewFIFOScheduler() *Scheduler {
	scheduler := NewScheduler()
	scheduler.fifo = true
	return scheduler
}

// Attach associates a Party with this Scheduler. The Party enforces that it
// has at most one scheduler; attaching the same pair again is harmless.
// Invalid or conflicting attachment panics.
func (scheduler *Scheduler) Attach(party *Party) {
	if scheduler == nil {
		panic(fmt.Errorf("nil scheduler"))
	}
	if party == nil {
		panic(fmt.Errorf("cannot attach a nil party"))
	}
	party.SetScheduler(scheduler)
}

// register is called by Party.SetScheduler. It does not call mutable Party
// operations while holding the Scheduler lock.
func (scheduler *Scheduler) register(party *Party) error {
	if scheduler == nil || party == nil {
		return fmt.Errorf("cannot register a nil scheduler or party")
	}
	id := party.Me()
	if !id.Valid() {
		return fmt.Errorf("invalid scheduler party ID %q", id)
	}
	scheduler.mu.Lock()
	if existing := scheduler.parties[id]; existing != nil && existing != party {
		scheduler.mu.Unlock()
		return fmt.Errorf("scheduler already has a different party named %q", id)
	}
	scheduler.parties[id] = party
	scheduler.mu.Unlock()
	scheduler.Notify()
	return nil
}

// Notify coalesces wake-ups without blocking a Party or network receiver.
// A notification arriving after an empty action scan remains buffered until
// Run waits, closing the usual inspect-then-sleep lost-wake race.
func (scheduler *Scheduler) Notify() {
	if scheduler == nil {
		return
	}
	select {
	case scheduler.changed <- struct{}{}:
	default:
	}
}

// partyList takes a snapshot in party-name order so collecting legal actions is
// reproducible.
func (scheduler *Scheduler) partyList() []*Party {
	scheduler.mu.Lock()
	parties := make([]*Party, 0, len(scheduler.parties))
	for _, party := range scheduler.parties {
		parties = append(parties, party)
	}
	scheduler.mu.Unlock()
	slices.SortFunc(parties, func(left, right *Party) int {
		return cmp.Compare(left.Me(), right.Me())
	})
	return parties
}

// Actions returns a stable, sorted snapshot of the attached Parties' choices.
// An empty listing may still have persistence in flight; it does not mean that
// a distributed execution has terminated.
func (scheduler *Scheduler) Actions() []Action {
	if scheduler == nil {
		return nil
	}
	if scheduler.Breakdown() != "" {
		return nil
	}
	var actions []Action
	for _, party := range scheduler.partyList() {
		actions = append(actions, party.Actions()...)
	}
	for _, decision := range scheduler.EmulatorDecisions() {
		actions = append(actions, decision.Action())
	}
	slices.SortFunc(actions, compareActions)
	return actions
}

// Execute performs one explicitly selected Party action. It is also the
// interactive scheduling boundary used by a browser or a test script.
func (scheduler *Scheduler) Execute(action Action) error {
	if scheduler == nil {
		return fmt.Errorf("nil scheduler")
	}
	scheduler.dispatch.Lock()
	defer scheduler.dispatch.Unlock()
	scheduler.observeActions(scheduler.Actions())
	return scheduler.execute(action)
}

// DISSYF NAMEDPATH DOTHIS

// execute routes a choice to its owning party or joint emulator under the dispatch
// lock, then updates the scheduling policy.
func (scheduler *Scheduler) execute(action Action) error {
	if reason := scheduler.Breakdown(); reason != "" {
		return fmt.Errorf("%w: %s", ErrActionUnavailable, reason)
	}
	if action.Kind == ActionDecision {
		if err := scheduler.executeEmulatorDecision(action); err != nil {
			return err
		}
	} else {
		scheduler.mu.Lock()
		party := scheduler.parties[action.Party]
		scheduler.mu.Unlock()
		if party == nil {
			return fmt.Errorf("%w: party %q is not attached to this scheduler", ErrActionUnavailable, action.Party)
		}
		if err := party.Execute(action); err != nil {
			return err
		}
	}
	scheduler.completed(action)
	return nil
}

// Advance executes one automatic choice, returning false when currently idle.
// RunUntilIdle drains current work; Run also waits for later network ingress.
// Unexpected panics propagate after the Party fails.
func (scheduler *Scheduler) Advance() (bool, error) {
	if scheduler == nil {
		return false, fmt.Errorf("nil scheduler")
	}
	scheduler.dispatch.Lock()
	defer scheduler.dispatch.Unlock()
	return scheduler.advance()
}

// Run keeps choosing actions until cancellation or a Party failure. With no
// legal actions it waits for a coalesced notification instead of polling.
// Snapshot choices participate in the same fair policy as Step and Receive;
// a continuously productive Actor cannot starve persistence.
// With no context it uses context.Background(); at most one non-nil context is allowed.
func (scheduler *Scheduler) Run(contexts ...context.Context) error {
	return scheduler.run(contexts, true)
}

// RunUntilIdle drains available actions and waits for pending persistence and
// the work it enables. Later external input may make an idle Party runnable
// again. Only one automatic loop may run at a time. Unexpected panics propagate
// after the Party fails.
// With no context it uses context.Background(); at most one non-nil context is allowed.
func (scheduler *Scheduler) RunUntilIdle(contexts ...context.Context) error {
	return scheduler.run(contexts, false)
}

// run drives the same one-action loop for both server operation and finite
// classroom runs. An outstanding checkpoint can still make work visible.
func (scheduler *Scheduler) run(contexts []context.Context, waitWhenIdle bool) error {
	if scheduler == nil {
		return fmt.Errorf("nil scheduler")
	}
	if len(contexts) > 1 {
		return fmt.Errorf("expected at most one scheduler context, got %d", len(contexts))
	}
	ctx := context.Background()
	if len(contexts) == 1 {
		ctx = contexts[0]
	}
	if ctx == nil {
		return fmt.Errorf("nil scheduler context")
	}
	scheduler.mu.Lock()
	if scheduler.running {
		scheduler.mu.Unlock()
		return fmt.Errorf("scheduler is already running")
	}
	scheduler.running = true
	scheduler.mu.Unlock()
	defer func() {
		scheduler.mu.Lock()
		scheduler.running = false
		scheduler.mu.Unlock()
	}()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		acted, err := scheduler.Advance()
		if err != nil {
			if errors.Is(err, ErrActionUnavailable) {
				continue
			}
			return err
		}
		if acted {
			continue
		}
		if !waitWhenIdle && !scheduler.persistencePending() {
			// Completion may have made work available after Advance's scan.
			// Its notification must be consumed before declaring the run idle.
			select {
			case <-scheduler.changed:
				continue
			default:
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-scheduler.changed:
		}
	}
}

// persistencePending tells the driver whether an in-progress checkpoint may still
// release work in this run.
func (scheduler *Scheduler) persistencePending() bool {
	for _, party := range scheduler.partyList() {
		if party.PersistencePending() {
			return true
		}
	}
	return false
}

// advance chooses and executes one legal action, reporting whether any work was
// available.
func (scheduler *Scheduler) advance() (acted bool, err error) {
	// A DISSY programming violation has already failed its Party. Report it to
	// the runner; unexpected panics must retain their ordinary Go behavior.
	defer func() {
		if failure := recover(); failure != nil {
			if violation, ok := failure.(Violation); ok {
				err = fmt.Errorf("scheduler action failed: %w", violation)
			} else {
				panic(failure)
			}
		}
	}()
	for _, party := range scheduler.partyList() {
		if err := party.Failure(); err != nil {
			return false, fmt.Errorf("party %q failed: %w", party.Me(), err)
		}
	}
	actions := scheduler.Actions()
	if len(actions) == 0 {
		scheduler.queue = nil
		return false, nil
	}
	action := scheduler.choose(actions)
	return true, scheduler.execute(action)
}

// slot selects the party and kind used to rotate the automatic driver's turns.
func (action Action) slot() actionSlot {
	return actionSlot{party: action.Party, kind: action.Kind}
}

// completed removes the selected action from its current queue position so a
// still-enabled action can rejoin at the back.
func (scheduler *Scheduler) completed(action Action) {
	scheduler.lastSlot, scheduler.hasSlot = action.slot(), true
	action.Value = "" // A supplied value selects the same menu entry.
	scheduler.queue = slices.DeleteFunc(scheduler.queue, func(waiting Action) bool { return waiting == action })
}

// Retain each continuously available action's place. A completed or withdrawn
// action that appears again joins behind actions that have been waiting.
func (scheduler *Scheduler) observeActions(actions []Action) {
	fresh := make(map[Action]bool, len(actions))
	for _, action := range actions {
		fresh[action] = true
	}
	scheduler.queue = slices.DeleteFunc(scheduler.queue, func(waiting Action) bool {
		available := fresh[waiting]
		delete(fresh, waiting)
		return !available
	})

	// For actions first observed together, keep ordinary actions in their
	// stable order, followed by emulator choices in generation order.
	var decisions []Action
	for _, action := range actions {
		if fresh[action] {
			if action.Kind == ActionDecision {
				decisions = append(decisions, action)
			} else {
				scheduler.queue = append(scheduler.queue, action)
			}
		}
	}
	scheduler.queue = append(scheduler.queue, decisions...)
}

// FIFO takes the oldest waiting action. The default policy rotates slots so
// computation cannot starve persistence, then takes the oldest in that slot
// so a succession of newly enabled actors cannot starve an older sibling.
func (scheduler *Scheduler) choose(actions []Action) Action {
	scheduler.observeActions(actions)
	if scheduler.fifo {
		return scheduler.queue[0]
	}
	slot := actions[0].slot()
	if scheduler.hasSlot {
		for _, action := range actions {
			if compareActionSlots(action.slot(), scheduler.lastSlot) > 0 {
				slot = action.slot()
				break
			}
		}
	}
	for _, action := range scheduler.queue {
		if action.slot() == slot {
			return action
		}
	}
	panic("selected slot has no queued action")
}

// compareActions establishes a stable enumeration for simultaneous choices exposed
// to a driver.
func compareActions(left, right Action) int {
	if order := compareActionSlots(
		actionSlot{party: left.Party, kind: left.Kind},
		actionSlot{party: right.Party, kind: right.Kind},
	); order != 0 {
		return order
	}
	if left.Kind == ActionDecision && right.Kind == ActionDecision {
		if order := cmp.Compare(left.Order, right.Order); order != 0 {
			return order
		}
	}
	if order := cmp.Compare(left.SID, right.SID); order != 0 {
		return order
	}
	if order := compareMessageKeys(left.Message, right.Message); order != 0 {
		return order
	}
	return cmp.Compare(left.Decision, right.Decision)
}

// compareActionSlots orders parties and action kinds for the default scheduler's
// rotation.
func compareActionSlots(left, right actionSlot) int {
	if order := cmp.Compare(left.party, right.party); order != 0 {
		return order
	}
	return cmp.Compare(actionKindOrder(left.kind), actionKindOrder(right.kind))
}

// actionKindOrder gives each kind a stable position within a party's scheduling
// rotation.
func actionKindOrder(kind ActionKind) int {
	switch kind {
	case ActionStep:
		return 0
	case ActionReceive:
		return 1
	case ActionSnapshot:
		return 2
	default:
		return 3
	}
}
