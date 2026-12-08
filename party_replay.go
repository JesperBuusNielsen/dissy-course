package dissy

import (
	"fmt"
	"slices"
)

// ReplayActor separates the durable trace from the prefix reconstructed so far.
// Position is a history-event count, not a browser coordinate or a clock.
type ReplayActor struct {
	Endpoint Endpoint
	Protocol ID
	History  []Event
	Position int
}

// RecoveryView is the teaching driver's view of every local actor's progress
// through its durable history.
type RecoveryView struct {
	Actors []ReplayActor
}

// Recovery returns a detached observation, or nil during ordinary execution.
func (party *Party) Recovery() *RecoveryView {
	party.domain.actions.RLock()
	defer party.domain.actions.RUnlock()
	if party.recovery == nil {
		return nil
	}
	view := &RecoveryView{}
	for _, saved := range party.recovery.image.actors {
		actor := party.recovery.actors[saved.Endpoint]
		view.Actors = append(view.Actors, ReplayActor{
			Endpoint: saved.Endpoint, Protocol: saved.Protocol,
			History: cloneEvents(saved.History), Position: len(actor.history),
		})
	}
	slices.SortFunc(view.Actors, func(a, b ReplayActor) int { return compareEndpoints(a.Endpoint, b.Endpoint) })
	return view
}

// PersistenceEnabled reports whether the launcher has attached a durable store to
// this party.
func (party *Party) PersistenceEnabled() bool { return party.persistence() != nil }

// UsesEmulators reports whether any participant is configured to run emulators.
// Check the registrations even before a parent first starts an emulated child.
func (scheduler *Scheduler) UsesEmulators() bool {
	for _, party := range scheduler.partyList() {
		if party.usesEmulators() {
			return true
		}
	}
	return false
}

// usesEmulators checks registrations so the crash controls can select the teaching
// model before a child starts.
func (party *Party) usesEmulators() bool {
	party.mu.RLock()
	defer party.mu.RUnlock()
	// A Party's attached library is frozen.
	return party.library != nil && len(party.library.emulators) != 0
}

// Persisted reports the published cut without writing anything to disk.
func (party *Party) Persisted() Snapshot {
	persist := party.persistence()
	if persist == nil {
		return Snapshot{}
	}
	persist.mu.Lock()
	defer persist.mu.Unlock()
	return persist.snapshotLocked()
}

// Crash models a benign process loss between complete Party actions. It keeps
// the Party's wiring but replaces every Actor with a fresh instance and drops
// volatile transport state. Replay must catch up before new work is admitted.
// Programming failures cannot be recovered this way. TLS uses process restart
// followed by Restore. This explicit action is for INMEM teaching runs with
// ordinary protocols. Simulated crashes and joint emulation are separate models.
func (party *Party) Crash() (err error) {
	party.domain.actions.Lock()
	defer func() {
		if failure := recover(); failure != nil {
			err = party.failReplay(fmt.Errorf("crash reconstruction panicked: %v", failure))
		}
		party.domain.actions.Unlock()
		if err == nil {
			party.refreshEmulators()
		}
		party.notify()
	}()
	if failure := party.Failure(); failure != nil {
		return fmt.Errorf("cannot recover a failed protocol: %w", failure)
	}
	party.mu.RLock()
	scheduler := party.scheduler
	party.mu.RUnlock()
	if party.usesEmulators() || scheduler != nil && scheduler.UsesEmulators() {
		return fmt.Errorf("%w: simulated crashes are disabled in runs with emulators", ErrActionUnavailable)
	}
	if party.persist == nil || party.transport == nil || party.transport.transportRuntime().mode != TransportInMemory {
		return fmt.Errorf("%w: Crash requires INMEM and persistence", ErrActionUnavailable)
	}
	party.domain.mu.RLock()
	independent := len(party.domain.parties) == 1
	party.domain.mu.RUnlock()
	if !independent {
		return fmt.Errorf("%w: Crash requires an independent Party", ErrActionUnavailable)
	}
	if party.Persisted().Generation == 0 {
		return fmt.Errorf("%w: persist the initial Party setup before crashing", ErrActionUnavailable)
	}
	return party.beginReplay()
}

// beginReplay installs the replay state for an admitted process loss. The
// caller holds the Party action barrier throughout reconstruction.
func (party *Party) beginReplay() error {
	party.domain.cancelCheckpoint()
	party.setRecovering(true)
	transport := party.transport.transportRuntime()
	transport.crashParty(party.Me())
	replay, err := loadPartyReplay(party.persist, map[ID]*Party{party.Me(): party})
	if err != nil {
		return party.failReplay(err)
	}
	sends, err := replay.durableOutgoing(party.Me())
	if err != nil {
		return party.failReplay(err)
	}
	party.persist.discardVolatile(replay.image, replay.cut, replay.acknowledged)
	party.mu.Lock()
	clear(party.actors)
	clear(party.incoming)
	for endpoint, actor := range replay.actors {
		party.actors[endpoint.SID] = actor
	}
	party.mu.Unlock()
	party.restoreRetirements(replay.retirements[party.Me()])
	party.recovery = replay
	replay.restoreTransportRetirements(party)
	if err := transport.restoreOutgoing(party.Me(), sends, replay.acknowledged); err != nil {
		return party.failReplay(err)
	}
	transport.resumeMatching()
	return party.finishReplayIfComplete()
}

// Replay reconstructs one logged ingress or one complete activation. The
// activation calls the actual StateMachine against its recorded frozen view;
// recorded Choices are reused and reproduced effects are checked. Replay
// produces no new traffic; Transport can already resend the durable log's Sends.
func (party *Party) Replay(sid SID) (err error) {
	party.domain.actions.Lock()
	defer func() {
		if failure := recover(); failure != nil {
			err = party.failReplay(fmt.Errorf("replay panicked: %v", failure))
		}
		party.domain.actions.Unlock()
		if err == nil {
			party.refreshEmulators()
		}
		party.notify()
	}()
	if failure := party.Failure(); failure != nil {
		return failure
	}
	if party.recovery == nil {
		return fmt.Errorf("%w: party is not recovering", ErrActionUnavailable)
	}
	for _, saved := range party.recovery.image.actors {
		if saved.Endpoint.SID != sid {
			continue
		}
		actor := party.recovery.actors[saved.Endpoint]
		if len(actor.history) >= len(saved.History) {
			break
		}
		if err := replayActorNext(actor, saved.History, TransportInMemory, party.recovery.transport); err != nil {
			return party.failReplay(fmt.Errorf("replay %s: %w", saved.Endpoint, err))
		}
		return party.finishReplayIfComplete()
	}
	return fmt.Errorf("%w: no remaining replay at %s", ErrActionUnavailable, sid)
}

// Caller holds the action barrier; ordinary scheduling is blocked throughout
// recovery, even for Actors whose individual trace has already caught up.
func (party *Party) replayActions() []Action {
	var actions []Action
	for _, saved := range party.recovery.image.actors {
		if len(party.recovery.actors[saved.Endpoint].history) < len(saved.History) {
			actions = append(actions, Action{Kind: ActionReplay, Party: party.Me(), SID: saved.Endpoint.SID})
		}
	}
	slices.SortFunc(actions, compareActions)
	return actions
}

// finishReplayIfComplete makes the reconstructed state live once every actor has
// replayed its whole prefix.
func (party *Party) finishReplayIfComplete() error {
	if len(party.replayActions()) != 0 {
		return nil
	}
	if err := party.recovery.install(party.persist, map[ID]*Party{party.Me(): party}); err != nil {
		return party.failReplay(err)
	}
	party.recovery = nil
	party.setRecovering(false)
	party.transport.transportRuntime().resumeMatching()
	return nil
}

// setRecovering closes or opens admission of new ordinary actions at the party's
// failure-domain barrier.
func (party *Party) setRecovering(recovering bool) {
	party.domain.mu.Lock()
	party.domain.recovering = recovering
	party.domain.mu.Unlock()
}

// failReplay stops the party with the reconstruction error as its failure cause.
func (party *Party) failReplay(err error) error {
	err = fmt.Errorf("recover party %q: %w", party.Me(), err)
	party.domain.requestFailure(err)
	party.domain.finishFailureLocked()
	return err
}
