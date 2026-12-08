// Package dissy runs the asynchronous protocols used in the DISSY course.
// Each [Party] has a [Library] of protocol implementations. The entry named
// "base" supplies its root actor at /base. Each child has its own local state
// and session path. Actors at different parties can use the same path to
// participate in the same protocol instance.
//
// A protocol implements [StateMachine] by embedding [Ports] and writing
// Activate. It reads messages, inputs from its parent and outputs from its
// children. It records effects through the [Schedule] passed to that call.
// [Party.Step] applies the effects together. Parent and child communicate
// within the party, while remote sends and listens go to [Transport].
//
// To follow a peer message, start at [Schedule.Send] and [Schedule.Listen].
// The transport matches the two and queues a candidate at the receiving party.
// The [Scheduler] can select [Party.Receive] to admit it. A later activation
// reads its body through [Messages.Get]. A browser exercise and an automatic
// run can choose different orders using the same operations.
package dissy

import (
	"fmt"
	"sync"
)

// Party owns the Actors of one cryptographic party and their local routing.
// Transport delivers matched candidates to Incoming; Scheduler chooses when
// to admit them or step an Actor. Neither operation depends on transport mode.
type Party struct {
	// Protects Party wiring, the local actor tree and the buffer of matched
	// remote messages. Each actor has its own execution lock.
	mu sync.RWMutex
	me ID
	// A Party-wide choice fixed before library attachment.
	corrupted bool
	library   *Library
	// The local endpoint for each session, including the base application.
	actors      map[SID]*actorRuntime
	retirements map[SID]retirement // guarded by mu; includes not-yet-constructed children
	// Messages Transport has matched. They become visible through the actor's
	// Messages port only when Receive admits them.
	incoming  map[SID]map[MessageKey]Event
	transport Transport
	persist   *Persist
	scheduler *Scheduler
	// Coordinates failures, recovery and checkpoint cuts for this execution.
	domain   *failureDomain
	activeMu sync.Mutex
	// Steps admitted through the local concurrency gate. Each completion
	// includes the transport handoff.
	active    map[Endpoint]*stepCompletion
	recovery  *partyReplay // guarded by domain.actions
	changedMu sync.Mutex
	changed   chan struct{} // allocated only while external observers are waiting
}

// NewParty creates an unwired Party. Attach its Transport and Scheduler before
// starting execution.
// Invalid setup, including failure to construct the base machine, panics.
func NewParty(me ID, libraries ...*Library) *Party {
	party, err := newParty(me, libraries...)
	panicOnError(err)
	return party
}

// newParty validates the optional Library and passes setup errors back to the
// public constructor.
func newParty(me ID, libraries ...*Library) (*Party, error) {
	if len(libraries) > 1 {
		return nil, fmt.Errorf("party %q accepts at most one library", me)
	}
	party, err := newPartyInDomain(me, &failureDomain{})
	if err != nil {
		return nil, err
	}
	if len(libraries) == 1 {
		if err := party.setLibrary(libraries[0]); err != nil {
			return nil, err
		}
	}
	return party, nil
}

// newPartyInDomain allocates an empty actor tree and joins the failure domain. The
// ordinary constructor gives each Party its own domain.
func newPartyInDomain(me ID, domain *failureDomain) (*Party, error) {
	if !me.Valid() {
		return nil, fmt.Errorf("invalid party ID %q", me)
	}
	party := &Party{
		me:          me,
		actors:      make(map[SID]*actorRuntime),
		retirements: make(map[SID]retirement),
		incoming:    make(map[SID]map[MessageKey]Event),
		domain:      domain,
		active:      make(map[Endpoint]*stepCompletion),
	}
	domain.attach(party)
	return party, nil
}

// SetLibrary attaches and freezes an externally assembled library. The required "base"
// entry constructs the sole root application at /base. Its first
// activation remains a Scheduler choice, after execution components are wired.
// Invalid setup panics with the validation error.
func (party *Party) SetLibrary(library *Library) {
	panicOnError(party.setLibrary(library))
}

// setLibrary claims the protocol registry, attaches its shared emulator bindings
// and constructs the base actor before execution.
func (party *Party) setLibrary(library *Library) (err error) {
	if library == nil {
		return fmt.Errorf("party %q has a nil library", party.Me())
	}
	party.domain.actions.Lock()
	defer func() {
		failure := recover()
		if failure != nil {
			err = fmt.Errorf("prepare base for party %q panicked: %v", party.Me(), failure)
			party.domain.requestFailure(err)
		}
		if party.Failure() != nil {
			party.domain.finishFailureLocked()
		}
		party.domain.actions.Unlock()
		party.notify()
		if failure != nil {
			panic(failure)
		}
	}()
	if err := party.domain.operational(); err != nil {
		return err
	}
	party.mu.Lock()
	if party.library != nil || len(party.actors) != 0 {
		party.mu.Unlock()
		return fmt.Errorf("party %q already has a library or Actors", party.Me())
	}
	if err := library.claim(party.Me()); err != nil {
		party.mu.Unlock()
		return err
	}
	party.library = library
	party.mu.Unlock()
	for _, emulator := range library.emulatorBindings() {
		emulator.attach(party)
	}
	return party.prepareBase()
}

// prepareBase runs with the action barrier held, before the first activation.
func (party *Party) prepareBase() error {
	endpoint := Endpoint{SID: BaseSID, Party: party.Me()}
	base, err := newActorRuntime(endpoint, "base", party.library)
	if err != nil {
		return fmt.Errorf("prepare %s: %w", endpoint, err)
	}
	base.stepable = true
	party.mu.Lock()
	party.actors[BaseSID] = base
	party.mu.Unlock()
	if err := party.journal(journalBatch{Actors: []actorJournal{{Endpoint: endpoint, Protocol: "base"}}}); err != nil {
		party.domain.requestFailure(err)
		return err
	}
	return nil
}

// SetCorrupted selects static corruption before constructing any Actors.
// The library decides which protocols use manually controlled machines.
// Changing corruption after setup is a programming error and panics.
func (party *Party) SetCorrupted(corrupted bool) {
	panicOnError(party.setCorrupted(corrupted))
}

// setCorrupted fixes the local party's corruption flag while its protocol instances
// and persistent identity have yet to be constructed.
func (party *Party) setCorrupted(corrupted bool) error {
	party.domain.actions.Lock()
	defer party.domain.actions.Unlock()
	party.mu.Lock()
	defer party.mu.Unlock()
	if len(party.actors) != 0 || party.persist != nil {
		return fmt.Errorf("set corruption before starting party %q", party.Me())
	}
	party.corrupted = corrupted
	return nil
}

// SetScheduler establishes the Party's single scheduling authority. A shared
// Scheduler is useful for a browser; independent ones work with the same Party.
// Invalid or conflicting attachment panics.
func (party *Party) SetScheduler(scheduler *Scheduler) {
	panicOnError(party.setScheduler(scheduler))
}

// setScheduler associates this Party with a single scheduler and registers the
// reverse association.
func (party *Party) setScheduler(scheduler *Scheduler) error {
	if scheduler == nil {
		return fmt.Errorf("nil scheduler")
	}
	party.mu.Lock()
	defer party.mu.Unlock()
	if party.scheduler != nil && party.scheduler != scheduler {
		return fmt.Errorf("party %q already has a scheduler", party.Me())
	}
	if err := scheduler.register(party); err != nil {
		return err
	}
	party.scheduler = scheduler
	scheduler.Notify()
	return nil
}

// DISSYF NAMEDPATH NOTIFY

// notify wakes the scheduler and current external observers so each can recheck its
// own condition. A wakeup carries no protocol data.
func (party *Party) notify() {
	party.changedMu.Lock()
	if party.changed != nil {
		close(party.changed)
		party.changed = nil
	}
	party.changedMu.Unlock()
	party.mu.RLock()
	scheduler := party.scheduler
	party.mu.RUnlock()
	if scheduler != nil {
		scheduler.Notify()
	}
}

// Changed returns a notification channel for external observers. Obtain it
// before inspecting outputs or Failure, then wait on it if no result is ready.
// Any Party activity, persistence publication, or failure may close the channel;
// inspect again and obtain a fresh channel for the next wait. Notifications do
// not themselves mean that an output is available or durable.
func (party *Party) Changed() <-chan struct{} {
	party.changedMu.Lock()
	defer party.changedMu.Unlock()
	if party.changed == nil {
		party.changed = make(chan struct{})
	}
	return party.changed
}

// SetTransport attaches the Party's transport. Invalid attachment panics.
func (party *Party) SetTransport(transport Transport) {
	party.domain.actions.Lock()
	defer party.domain.actions.Unlock()
	panicOnError(party.setTransport(transport))
}

// setTransport binds the Transport's callbacks for incoming messages, durability
// and failure to this Party.
func (party *Party) setTransport(transport Transport) error {
	if transport == nil || transport.transportRuntime() == nil {
		return fmt.Errorf("nil transport")
	}
	party.mu.Lock()
	if party.transport != nil {
		party.mu.Unlock()
		return fmt.Errorf("party %q already has a transport", party.Me())
	}
	party.transport = transport
	party.mu.Unlock()
	err := transport.transportRuntime().attachParty(party.Me(), transportSink{
		queue: func(incoming transportIngress) bool {
			return party.queueIncoming(incoming.message)
		},
		cancel: party.cancelIncoming,
		durable: func(endpoint Endpoint, position int) bool {
			p := party.persistence()
			return p == nil || p.durable(endpoint, position)
		},
		persistent:          func() bool { return party.persistence() != nil },
		operational:         party.domain.operational,
		outboundOperational: party.domain.Failure,
		recordACK:           party.recordACK,
		fail:                func(err error) { party.domain.requestFailure(err); go party.domain.finishFailure() },
	})
	if err != nil {
		party.mu.Lock()
		party.transport = nil
		party.mu.Unlock()
	}
	party.notify()
	return err
}

// wired checks the components required to execute an actor step.
func (party *Party) wired() bool {
	party.mu.RLock()
	defer party.mu.RUnlock()
	return party.transport != nil
}

// SetPersist attaches the durable-record owner before execution. An automatically
// prepared base is allowed and its creation is journaled here. During execution
// the writer appends completed actions in the background. A checkpoint
// publishes the prefixes that can release externally visible effects.
func (party *Party) SetPersist(persist *Persist) error {
	party.domain.actions.Lock()
	defer party.domain.actions.Unlock()
	return party.setPersist(persist)
}

// setPersist attaches the journal to an unstarted execution and records the
// prepared root when present.
func (party *Party) setPersist(persist *Persist) error {
	if err := party.domain.operational(); err != nil {
		return err
	}
	if persist == nil {
		return fmt.Errorf("nil persistence")
	}
	// Transport startup queries persistence through a Party callback while
	// holding its own lock. Never acquire that lock while holding party.mu.
	party.mu.RLock()
	transport := party.transport
	party.mu.RUnlock()
	if transport == nil {
		return fmt.Errorf("attach persistence after transport and before starting party %q", party.Me())
	}
	mode := transport.transportRuntime().modeFor(party.Me())
	if !party.onlyPreparedBase() {
		return fmt.Errorf("attach persistence before executing party %q", party.Me())
	}
	party.mu.Lock()
	defer party.mu.Unlock()
	if party.transport != transport || party.persist != nil {
		return fmt.Errorf("attach persistence after transport and before starting party %q", party.Me())
	}
	if err := persist.registerParty(snapshotPartyRef{Party: party.Me(), Transport: mode, Corrupted: party.corrupted}, party.domain); err != nil {
		return err
	}
	if root := party.actors[BaseSID]; root != nil {
		if err := persist.Journal(journalBatch{Actors: []actorJournal{{Endpoint: root.endpoint, Protocol: root.protocol}}}); err != nil {
			return err
		}
	}
	party.persist = persist
	return nil
}

// The caller holds the actions barrier. An automatically prepared base has
// no executed history and can still be wired for persistence or replaced by replay.
func (party *Party) onlyPreparedBase() bool {
	actors := party.actorSnapshot()
	return len(actors) == 0 || len(actors) == 1 && actors[0].endpoint.SID == BaseSID && actors[0].protocol == "base" && len(actors[0].history) == 0
}

// recordACK stages sender-side acknowledgement knowledge with Persist, then signals
// that the Party can checkpoint it.
func (party *Party) recordACK(key MessageKey) error {
	if persist := party.persistence(); persist != nil {
		if err := persist.RecordACK(key); err != nil {
			return err
		}
	}
	party.notify()
	return nil
}

// persistence reads the optional storage attachment under the Party's wiring lock.
func (party *Party) persistence() *Persist {
	party.mu.RLock()
	defer party.mu.RUnlock()
	return party.persist
}

// Failure returns the error that stopped this execution, or nil while the failure
// domain has recorded none.
func (party *Party) Failure() error {
	return party.domain.Failure()
}

// Me returns the name under which this live Party executes all of its Actors.
func (party *Party) Me() ID {
	if party == nil {
		return ""
	}
	return party.me
}

// actor finds the instance at a SID in this Party's local tree. The same SID at
// another Party identifies a different actor.
func (party *Party) actor(sid SID) *actorRuntime {
	if party == nil {
		return nil
	}
	party.mu.RLock()
	defer party.mu.RUnlock()
	return party.actors[sid]
}

// addActor installs a single local actor if its session is free, applying any
// existing subtree retirement.
func (party *Party) addActor(actor *actorRuntime) bool {
	if party == nil || actor == nil {
		return false
	}
	party.mu.Lock()
	defer party.mu.Unlock()
	if party.actors[actor.endpoint.SID] != nil {
		return false
	}
	party.actors[actor.endpoint.SID] = actor
	actor.retired.Store(party.isRetiredLocked(actor.endpoint.SID))
	return true
}

// addActorsBatch publishes a complete set of newly prepared Actors under one
// Party-registry lock. Each Actor is fully initialized before this call, so an
// observer sees either none of the batch or all of it, never a prefix.
func (party *Party) addActorsBatch(actors map[Endpoint]*actorRuntime) error {
	if party == nil {
		return fmt.Errorf("cannot add Actors to a nil Party")
	}
	party.mu.Lock()
	defer party.mu.Unlock()
	for endpoint, actor := range actors {
		if actor == nil {
			return fmt.Errorf("cannot add nil Actor at %s", endpoint)
		}
		if endpoint != actor.endpoint || endpoint.Party != party.Me() {
			return fmt.Errorf("Actor %s does not belong to party %q", actor.endpoint, party.Me())
		}
		if party.actors[endpoint.SID] != nil {
			return fmt.Errorf("actor %s already exists", endpoint)
		}
	}
	for endpoint, actor := range actors {
		actor.retired.Store(party.isRetiredLocked(endpoint.SID))
		party.actors[endpoint.SID] = actor
	}
	return nil
}

// actorSnapshot copies the tree's actor references while holding its lock, so
// enumeration can proceed without keeping the tree locked.
func (party *Party) actorSnapshot() []*actorRuntime {
	if party == nil {
		return nil
	}
	party.mu.RLock()
	defer party.mu.RUnlock()
	actors := make([]*actorRuntime, 0, len(party.actors))
	for _, actor := range party.actors {
		actors = append(actors, actor)
	}
	return actors
}

// queueIncoming stores one canonical, matched message from Transport. The map
// is deliberately order-free between distinct keys. ACKs never enter it. The
// accepted ingress is recorded later, when the Scheduler selects Receive.
func (party *Party) queueIncoming(message Event) bool {
	if party == nil {
		return false
	}
	message = cloneEvent(message)
	sid := message.To.SID
	key := message.messageKey()
	party.mu.Lock()
	defer func() { party.mu.Unlock(); party.notify() }()
	if party.isRetiredLocked(sid) {
		return false
	}
	if party.incoming[sid] == nil {
		party.incoming[sid] = make(map[MessageKey]Event)
	}
	if _, pending := party.incoming[sid][key]; pending {
		return false
	}
	party.incoming[sid][key] = message
	return true
}

// takeIncomingMessage removes one matched candidate when the selected Receive
// admits it to the actor.
func (party *Party) takeIncomingMessage(key MessageKey) (Event, bool) {
	if party == nil {
		return Event{}, false
	}
	party.mu.Lock()
	defer party.mu.Unlock()
	bucket := party.incoming[key.SID]
	incoming, exists := bucket[key]
	if !exists {
		return Event{}, false
	}
	delete(bucket, key)
	if len(bucket) == 0 {
		delete(party.incoming, key.SID)
	}
	return incoming, true
}
