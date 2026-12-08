package dissy

import "fmt"

// A Party checkpoint includes the Steps running when it was requested. Later
// Steps keep running too; the marker includes any that journal before it.
type partyCheckpoint struct {
	done   chan struct{}
	cancel chan struct{}
	cut    Snapshot
	err    error
}

// RequestSnapshot requests background persistence and returns immediately.
// Repeated requests while one is pending share that checkpoint.
func (party *Party) RequestSnapshot() error {
	_, _, err := party.domain.requestSnapshot(party.persist)
	return err
}

// PersistencePending includes both disk work and the notification that releases
// its durable sends, receipts, outputs, and emulator inputs.
func (party *Party) PersistencePending() bool {
	party.domain.checkpointMu.Lock()
	defer party.domain.checkpointMu.Unlock()
	return party.domain.checkpoint != nil
}

// Snapshot is a blocking convenience for drivers. Waiting here does not hold
// the Party action barrier: scheduling and journaling continue during disk I/O.
func (party *Party) Snapshot() (Snapshot, error) {
	return party.domain.snapshot(party.persist)
}

// snapshot waits for a checkpoint covering the caller's work, requesting a fresh
// cut if it first had to join an older request.
func (domain *failureDomain) snapshot(persist *Persist) (Snapshot, error) {
	for {
		checkpoint, started, err := domain.requestSnapshot(persist)
		if err != nil {
			return Snapshot{}, err
		}
		<-checkpoint.done
		if checkpoint.err != nil {
			return Snapshot{}, checkpoint.err
		}
		// An older pending request may not cover work before this call. Once
		// it finishes, request our own cut (a clean checkpoint is inexpensive).
		if started {
			return checkpoint.cut, nil
		}
	}
}

// requestSnapshot joins a current checkpoint or starts one. The new checkpoint
// waits for steps already admitted at request time before placing its marker.
func (domain *failureDomain) requestSnapshot(persist *Persist) (*partyCheckpoint, bool, error) {
	domain.actions.RLock()
	defer domain.actions.RUnlock()
	if err := domain.operational(); err != nil {
		return nil, false, err
	}
	if persist == nil {
		return nil, false, fmt.Errorf("snapshot storage is not configured")
	}
	domain.checkpointMu.Lock()
	defer domain.checkpointMu.Unlock()
	if domain.checkpoint != nil {
		return domain.checkpoint, false, nil
	}
	checkpoint := &partyCheckpoint{done: make(chan struct{}), cancel: make(chan struct{})}
	domain.checkpoint = checkpoint
	var cohort []<-chan struct{}
	for _, party := range domain.persistenceParties() {
		party.activeMu.Lock()
		for _, step := range party.active {
			cohort = append(cohort, step.done)
		}
		party.activeMu.Unlock()
	}
	if len(cohort) == 0 {
		// Place the marker before returning: subsequent scheduler actions go
		// after this cut even if the disk writer has not reached it yet.
		written := persist.requestSnapshot()
		go domain.completeCheckpoint(checkpoint, written)
	} else {
		go func() {
			for _, done := range cohort {
				select {
				case <-done:
				case <-checkpoint.cancel:
					return
				}
			}
			domain.actions.RLock()
			domain.checkpointMu.Lock()
			if domain.checkpoint != checkpoint {
				domain.checkpointMu.Unlock()
				domain.actions.RUnlock()
				return
			}
			var written *persistCheckpoint
			if err := domain.operational(); err != nil {
				written = &persistCheckpoint{done: make(chan struct{}), err: err}
				close(written.done)
			} else {
				written = persist.requestSnapshot()
			}
			domain.checkpointMu.Unlock()
			domain.actions.RUnlock()
			domain.completeCheckpoint(checkpoint, written)
		}()
	}
	return checkpoint, true, nil
}

// completeCheckpoint releases the effects covered by a successful write, refreshes
// emulator inputs and wakes waiting drivers.
func (domain *failureDomain) completeCheckpoint(checkpoint *partyCheckpoint, written *persistCheckpoint) {
	<-written.done
	completionErr := written.err
	// Refreshing persistent emulator inputs invokes student code. The caller
	// has already returned, so a failure must reach its Party/browser boundary
	// through this result rather than escape an unobserved background goroutine.
	defer func() {
		if failure := recover(); failure != nil {
			completionErr = fmt.Errorf("persistence completion panicked: %v", failure)
		}
		// Crash/Restore may have canceled this completion while it refreshed the
		// emulator. A stale result must not fail or notify a new incarnation.
		domain.actions.RLock()
		domain.checkpointMu.Lock()
		current := domain.checkpoint == checkpoint
		if current {
			if completionErr != nil {
				domain.requestFailure(completionErr)
			}
			checkpoint.cut, checkpoint.err = written.cut, completionErr
			domain.notifyPersistence()
			domain.checkpoint = nil
			close(checkpoint.done)
		}
		domain.checkpointMu.Unlock()
		domain.actions.RUnlock()
		if current && completionErr != nil {
			domain.finishFailure()
		}
	}()
	current := func() bool {
		// The disk worker never takes this barrier. An emulator may hold it
		// while waiting for its own synchronous persistence request.
		domain.actions.RLock()
		defer domain.actions.RUnlock()
		domain.checkpointMu.Lock()
		current := domain.checkpoint == checkpoint
		domain.checkpointMu.Unlock()
		if !current {
			return false
		}
		if completionErr == nil {
			completionErr = domain.operational()
		}
		if completionErr == nil {
			domain.releaseDurability(written.cut)
		}
		return true
	}()
	if !current {
		completionErr = nil
		return
	}
	if completionErr == nil {
		for _, party := range domain.persistenceParties() {
			party.refreshEmulators()
		}
	}
}

// Caller holds the exclusive action barrier. Old requests, including those
// still waiting for their Step cohort, must never affect the recovered Party.
func (domain *failureDomain) cancelCheckpoint() {
	domain.checkpointMu.Lock()
	defer domain.checkpointMu.Unlock()
	if checkpoint := domain.checkpoint; checkpoint != nil {
		checkpoint.err = fmt.Errorf("%w: checkpoint canceled by recovery", ErrActionUnavailable)
		close(checkpoint.cancel)
		close(checkpoint.done)
		domain.checkpoint = nil
	}
}

// Emulator deliveries intentionally hold the action barrier until their output
// is durable. Keep this stronger temporary rule on the same append pipeline.
func (domain *failureDomain) snapshotLocked(persist *Persist) (Snapshot, error) {
	if err := domain.operational(); err != nil {
		return Snapshot{}, err
	}
	if persist == nil {
		return Snapshot{}, fmt.Errorf("snapshot storage is not configured")
	}
	cut, err := persist.Snapshot()
	if err != nil {
		domain.requestFailure(err)
		domain.finishFailureLocked()
		return Snapshot{}, err
	}
	domain.releaseDurability(cut)
	return cut, nil
}

// persistenceParties snapshots the group sharing this checkpoint's failure and
// recovery boundary.
func (domain *failureDomain) persistenceParties() []*Party {
	domain.mu.RLock()
	defer domain.mu.RUnlock()
	return append([]*Party(nil), domain.parties...)
}

// notifyPersistence wakes the attached parties so their drivers can observe the
// published cut or failure.
func (domain *failureDomain) notifyPersistence() {
	for _, party := range domain.persistenceParties() {
		party.notify()
	}
}

// releaseDurability applies durable retirement first, then lets transport discharge
// receipts and retry sends covered by the same cut.
func (domain *failureDomain) releaseDurability(snapshot Snapshot) {
	// Retirements in this cut suppress transport work before the same cut can
	// release newly durable Sends or ACKs. Late step completion cannot revive it.
	for _, party := range domain.persistenceParties() {
		party.releaseRetirements(snapshot.Frontiers)
	}
	seen := make(map[*transportRuntime]bool)
	for _, party := range domain.persistenceParties() {
		if party.transport == nil {
			continue
		}
		transport := party.transport.transportRuntime()
		if seen[transport] {
			continue
		}
		seen[transport] = true
		for endpoint, frontier := range snapshot.Frontiers {
			transport.receiveDurable(endpoint, frontier)
		}
		transport.wake()
	}
	domain.notifyPersistence()
}
