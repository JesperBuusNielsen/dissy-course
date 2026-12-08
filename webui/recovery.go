package webui

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// recoveryStorage owns only writers created by the browser. Draining them
// before removing their files also makes reset safe during a background write.
type recoveryStorage struct {
	directory string
	writers   []*dissy.Persist
}

// close drains this run’s owned persistence writers before deleting their
// temporary directory.
func (storage *recoveryStorage) close() error {
	if storage == nil {
		return nil
	}
	var err error
	for _, writer := range storage.writers {
		err = errors.Join(err, writer.Close())
	}
	return errors.Join(err, os.RemoveAll(storage.directory))
}

// createExecution assembles the parties, attaches optional persistence, and
// runs the example setup before the explorer serves a first view.
func createExecution(factory func() ([]*dissy.Party, *dissy.Scheduler, error), recovery bool, setup ...ExecutionSetup) (parties []*dissy.Party, scheduler *dissy.Scheduler, storage *recoveryStorage, err error) {
	// Setup errors and programmer panics fail construction, including on reset.
	// Do not leak the temporary writers of a partially prepared execution.
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("execution setup panicked: %v", failure)
		}
		if err != nil {
			_ = storage.close()
		}
	}()
	parties, scheduler, err = createParties(factory)
	if err != nil {
		return
	}
	if recovery {
		storage, err = attachRecovery(parties)
		if err != nil {
			return
		}
	}
	for _, prepare := range setup {
		if prepare != nil {
			if err = prepare(parties, scheduler); err != nil {
				return
			}
		}
	}
	return
}

// attachRecovery supplies temporary stores to parties that need them and
// checkpoints their starting configuration.
func attachRecovery(parties []*dissy.Party) (*recoveryStorage, error) {
	directory, err := os.MkdirTemp("", "dissy-browser-recovery-")
	if err != nil {
		return nil, fmt.Errorf("create browser persistence: %w", err)
	}
	storage := &recoveryStorage{directory: directory}
	for _, party := range parties {
		if !party.PersistenceEnabled() {
			persist, setupErr := dissy.NewPersist(filepath.Join(directory, string(party.Me())))
			if setupErr == nil {
				storage.writers = append(storage.writers, persist)
				setupErr = party.SetPersist(persist)
			}
			if setupErr != nil {
				_ = storage.close()
				return nil, fmt.Errorf("prepare party %s persistence: %w", party.Me(), setupErr)
			}
		}
		// Keep the initial root and configuration available even when a student
		// crashes before the first protocol activation has been persisted.
		if _, err := party.Snapshot(); err != nil {
			_ = storage.close()
			return nil, fmt.Errorf("persist party %s setup: %w", party.Me(), err)
		}
	}
	return storage, nil
}

// Close removes the temporary persistence owned by NewRecovery. Call it after
// the HTTP server has stopped. Factory-supplied persistence remains untouched.
func (server *Server) Close() error {
	server.mu.Lock()
	var lectureDone <-chan struct{}
	if lecture := server.lecture; lecture != nil {
		lecture.running = false
		if !lecture.closed {
			lecture.closed = true
			close(lecture.stop)
		}
		lectureDone = lecture.done
	}
	if server.persistenceStop != nil {
		select {
		case <-server.persistenceStop:
		default:
			close(server.persistenceStop)
		}
	}
	done := server.persistenceDone
	server.mu.Unlock()
	if lectureDone != nil {
		<-lectureDone
	}
	if done != nil {
		<-done
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	err := server.storage.close()
	server.storage = nil
	return err
}

// postCrash routes the crash button through the party action controls.
func (server *Server) postCrash(response http.ResponseWriter, request *http.Request) {
	server.partyAction(response, request, dissy.ActionCrash)
}

// postPersist routes the manual checkpoint button to the party’s Snapshot
// action.
func (server *Server) postPersist(response http.ResponseWriter, request *http.Request) {
	server.partyAction(response, request, dissy.ActionSnapshot)
}

// partyAction validates the run mode and view revision, then asks the scheduler
// to perform one machine-wide recovery action.
func (server *Server) partyAction(response http.ResponseWriter, request *http.Request, kind dissy.ActionKind) {
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.challenge != nil {
		writeJSON(response, http.StatusForbidden, errorResponse{Error: "this challenge uses automatic persistence without crash controls", Snapshot: server.snapshotLocked()})
		return
	}
	var action partyRequest
	if err := decodeJSON(response, request, &action); err != nil {
		writeJSON(response, http.StatusBadRequest, errorResponse{Error: err.Error(), Snapshot: server.snapshotLocked()})
		return
	}
	if !server.acceptRevision(response, action.Revision) || !server.acceptAction(response) {
		return
	}
	if kind == dissy.ActionCrash && server.scheduler.UsesEmulators() {
		writeJSON(response, http.StatusUnprocessableEntity, errorResponse{Error: "simulated crashes are disabled in runs with emulators", Snapshot: server.snapshotLocked()})
		return
	}
	if !server.recoveryEnabled || !server.manualPersistence {
		writeJSON(response, http.StatusUnprocessableEntity, errorResponse{Error: "enable manual persistence first", Snapshot: server.snapshotLocked()})
		return
	}
	err := server.runAction(func() error {
		return server.scheduler.Execute(dissy.Action{Kind: kind, Party: action.Party})
	})
	server.finishAction(response, err)
}

// postRecovery switches an eligible explorer between automatic and
// student-controlled checkpointing.
func (server *Server) postRecovery(response http.ResponseWriter, request *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.challenge != nil {
		writeJSON(response, http.StatusForbidden, errorResponse{Error: "this challenge uses automatic persistence without crash controls", Snapshot: server.snapshotLocked()})
		return
	}
	var action recoveryRequest
	if err := decodeJSON(response, request, &action); err != nil {
		writeJSON(response, http.StatusBadRequest, errorResponse{Error: err.Error(), Snapshot: server.snapshotLocked()})
		return
	}
	if !server.acceptRevision(response, action.Revision) || !server.acceptAction(response) {
		return
	}
	if !server.recoveryEnabled {
		writeJSON(response, http.StatusUnprocessableEntity, errorResponse{Error: "this explorer has no persistence attached", Snapshot: server.snapshotLocked()})
		return
	}
	server.manualPersistence = action.Manual
	server.finishAction(response, nil)
}

// Request currently dirty cuts without waiting for disk. A completed Receive
// may dirty a sender's ACK ledger later; the persistence pump requests that cut
// on its next pass, without stepping actors or selecting a delivery.
func (server *Server) autoPersist() error {
	for _, action := range server.scheduler.Actions() {
		if action.Kind == dissy.ActionSnapshot {
			if err := server.scheduler.Execute(action); err != nil && !errors.Is(err, dissy.ErrActionUnavailable) {
				return err
			}
		}
	}
	return nil
}

// persistencePendingLocked includes checkpoints in progress and dirty cuts that
// the automatic driver still needs to request.
func (server *Server) persistencePendingLocked() bool {
	for _, party := range server.parties {
		if party.PersistencePending() {
			return true
		}
	}
	if server.recoveryEnabled && !server.manualPersistence && server.failure == "" && server.scheduler.Breakdown() == "" {
		for _, action := range server.scheduler.Actions() {
			if action.Kind == dissy.ActionSnapshot {
				return true
			}
		}
	}
	return false
}

// wakePersistenceLocked signals the background driver to recheck work; multiple
// notifications can share one wakeup.
func (server *Server) wakePersistenceLocked() {
	if server.persistenceWake == nil {
		return
	}
	select {
	case server.persistenceWake <- struct{}{}:
	default:
	}
}

// The pump runs only while requested writes or their automatic persistence
// consequences remain. Observation stays read-only, and HTTP actions do not
// wait for fsync. Party notifications continue to wake the normal scheduler.
func (server *Server) runPersistence() {
	defer close(server.persistenceDone)
	for {
		select {
		case <-server.persistenceStop:
			return
		case <-server.persistenceWake:
		}
		for {
			select {
			case <-server.persistenceStop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			server.mu.Lock()
			server.observeFailureLocked()
			if server.failure == "" && server.scheduler.Breakdown() == "" && !server.manualPersistence {
				if err := server.runAction(server.autoPersist); err != nil && server.scheduler.Breakdown() == "" {
					server.failure = err.Error()
				}
			}
			pending := server.persistencePendingLocked()
			server.mu.Unlock()
			if !pending {
				break
			}
		}
	}
}
