// Package webui exposes assembled in-memory Parties through a small HTTP
// interface and serves the browser timeline used to choose scheduler actions.
package webui

import (
	"cmp"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"sync"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/games"
)

//go:embed assets/*
var assetFiles embed.FS

// Server hosts one interactive execution. A page click selects an action on its
// scheduler. The server reads the resulting party histories and returns a
// [Snapshot] for the browser to draw. Reset calls the example factory to create
// fresh parties and a fresh scheduler.
type Server struct {
	// mu serializes browser actions, snapshot construction, and the explorer’s
	// background drivers. The parties retain their own execution locks.
	mu sync.Mutex
	// factory and setup rebuild the same example when the user requests a fresh
	// execution.
	factory   func() ([]*dissy.Party, *dissy.Scheduler, error)
	setup     []ExecutionSetup
	parties   []*dissy.Party
	byID      map[dissy.ID]*dissy.Party
	failure   string
	scheduler *dissy.Scheduler
	runID     string
	// revision identifies the state presented to the browser. A click must
	// carry the current revision so it cannot act on an obsolete menu.
	revision uint64
	// position numbers observation points within a run. Several history records
	// produced by one click can share a position.
	position uint64
	// seenAt remembers the first observation of each surviving actor history
	// entry. Crash can remove the volatile tail of a history.
	seenAt            map[eventOccurrence]uint64
	handler           http.Handler
	game              games.Game
	gameExplanation   string
	challenge         *ChallengeInfo
	viewDefaults      *ViewDefaults
	recoveryEnabled   bool
	manualPersistence bool
	// storage owns temporary checkpoint files for browser recovery
	// demonstrations.
	storage *recoveryStorage
	// The persistence driver wakes to request snapshots of dirty parties. Close
	// signals stop and waits for done before removing temporary files.
	persistenceWake chan struct{}
	persistenceStop chan struct{}
	persistenceDone chan struct{}
	bodyPrinters    []bodyPrinter
	lecture         *lecturePlayback
}

// eventOccurrence identifies an actor history entry by its endpoint and local
// index. Two actors can have an entry at the same index.
type eventOccurrence struct {
	Endpoint dissy.Endpoint
	Index    int
}

// TimelineEvent adds display information to one framework event. The explorer
// can present a label or decoding warning alongside the original recorded body.
type TimelineEvent struct {
	// Index is the zero-based position in this actor’s history.
	Index int `json:"index"`
	// SeenAt is the observation point at which the explorer first saw this
	// entry. Different actors can acquire entries at the same observation
	// point.
	SeenAt uint64      `json:"seenAt"`
	Event  dissy.Event `json:"event"`
	// Pretty is an optional presentation of Event.Body from a registered
	// port-specific printer.
	Pretty string `json:"pretty,omitempty"`
	// Warnings records decoder diagnostics attached to this history index by
	// the local runtime.
	Warnings []dissy.DecodingWarning `json:"warnings,omitempty"`
}

// ActorView is the browser’s view of a single protocol instance at one party.
// Its flags describe the controls and history for that endpoint.
type ActorView struct {
	// Endpoint names the party and session whose local history this timeline
	// displays.
	Endpoint dissy.Endpoint `json:"endpoint"`
	// Protocol is the library type implementing this endpoint.
	Protocol dissy.ID `json:"protocol"`
	// Emulated marks a local port served by a joint emulator for the session.
	Emulated bool `json:"emulated"`
	// Controlled says the explorer can instruct this actor at its corrupt party.
	Controlled bool `json:"controlled"`
	// Corrupted applies to the whole party. Controlled identifies the
	// individual actor that can accept instructions here.
	Corrupted bool `json:"corrupted"`
	// Stepable means the scheduler can advance this actor, by replaying a saved
	// step when the party is recovering.
	Stepable bool `json:"stepable"`
	Failed   bool `json:"failed"`
	// Terminated stops this actor's activations. Its children can continue.
	Terminated bool `json:"terminated"`
	// Retired marks an endpoint in a subtree retired by its parent.
	Retired bool            `json:"retired"`
	History []TimelineEvent `json:"history"`
	// Persisted counts the durable prefix of History. ReplayPosition counts how
	// much of the saved history this actor has reconstructed.
	Persisted int  `json:"persisted"`
	Replaying bool `json:"replaying"`
	// ReplayPosition is the number of entries consumed from the saved history
	// while rebuilding this actor.
	ReplayPosition int `json:"replayPosition"`
}

// PartyView groups the machine-wide state shared by all actor timelines at one
// party.
type PartyView struct {
	Corrupted bool     `json:"corrupted"`
	ID        dissy.ID `json:"id"`
	// Dirty means the scheduler currently offers a checkpoint. Persisting means
	// an earlier checkpoint request is still in progress.
	Dirty      bool `json:"dirty"`
	Persisting bool `json:"persisting"`
	Replaying  bool `json:"replaying"`
}

// Snapshot is one observation of the interactive execution. The timeline and
// the game checker read the same histories. A subsequent HTTP action goes back
// through the scheduler and checks the view revision.
type Snapshot struct {
	// RecoveryEnabled means this run has checkpoint support. CrashEnabled
	// controls whether the browser can request a crash.
	RecoveryEnabled bool `json:"recoveryEnabled"`
	// CrashEnabled permits the browser crash control only in a recovery run
	// that supports it. Challenges and emulated runs exclude it.
	CrashEnabled bool `json:"crashEnabled"`
	// ManualPersistence gives the student the checkpoint button in place of the
	// explorer's automatic persistence driver.
	ManualPersistence bool `json:"manualPersistence"`
	// PersistencePending reports a checkpoint in progress or work waiting for
	// the automatic checkpoint driver.
	PersistencePending bool        `json:"persistencePending"`
	Parties            []PartyView `json:"parties"`
	// RunID changes when Reset creates another execution. Revision orders views
	// within the server, and Position locates observations within this run.
	RunID    string      `json:"runID"`
	Revision uint64      `json:"revision"`
	Position uint64      `json:"position"`
	Actors   []ActorView `json:"actors"`
	// Outgoing contains the transport sends drawn on timelines. Deliverable
	// lists the matched messages that a student can currently admit with
	// Receive.
	Outgoing []dissy.Event `json:"outgoing"`
	// OutgoingPretty has the same indexing as Outgoing when a body printer has
	// supplied display labels.
	OutgoingPretty []string `json:"outgoingPretty,omitempty"`
	// Unacknowledged lists sends for which the sender still awaits a transport
	// acknowledgement.
	Unacknowledged []dissy.MessageKey `json:"unacknowledged"`
	// OpenListens lists receiver-side listens. A deliverable message needs a
	// matching send.
	OpenListens []dissy.MessageKey `json:"openListens"`
	Deliverable []dissy.MessageKey `json:"deliverable"`
	// Quiescent is the whole-run toolbar status. An exercise checks honest work
	// in its own session subtree separately.
	Quiescent bool `json:"quiescent"`
	// Failure records a stopped execution's error for display in the explorer.
	Failure string `json:"failure,omitempty"`
	// Breakdown is the reason supplied when an emulator declares its
	// assumptions violated.
	Breakdown       string                 `json:"breakdown,omitempty"`
	Game            *GameStatus            `json:"game,omitempty"`
	Challenge       *ChallengeInfo         `json:"challenge,omitempty"`
	ViewDefaults    *ViewDefaults          `json:"viewDefaults,omitempty"`
	LecturePlayback *LecturePlaybackStatus `json:"lecturePlayback,omitempty"`
	// EmulatorDecisions lists the entries published by the current emulator
	// menus.
	EmulatorDecisions []EmulatorDecisionView `json:"emulatorDecisions"`
	// EmulatorDeliveries links earlier selected entries to the outputs the
	// emulator actually scheduled.
	EmulatorDeliveries []EmulatorDeliveryView `json:"emulatorDeliveries"`

	outstandingDeliveries []dissy.MessageKey // Transport observation for protocol-property checks.
	pendingMenus          []dissy.SID        // Emulated sessions whose menus have yet to see a recorded input.
}

// partyRequest names the machine selected for a recovery control and the
// revision at which the student saw it.
type partyRequest struct {
	Revision uint64   `json:"revision"`
	Party    dissy.ID `json:"party"`
}

// recoveryRequest changes the explorer’s checkpoint controls for this revision.
type recoveryRequest struct {
	Revision uint64 `json:"revision"`
	Manual   bool   `json:"manual"`
}

// revisionRequest guards an action such as Reset that applies to the whole
// view.
type revisionRequest struct {
	Revision uint64 `json:"revision"`
}

// stepRequest names the actor whose play button the student clicked.
type stepRequest struct {
	Revision uint64         `json:"revision"`
	Endpoint dissy.Endpoint `json:"endpoint"`
}

// deliverRequest identifies the matched message to admit to its receiver.
type deliverRequest struct {
	Revision uint64           `json:"revision"`
	Message  dissy.MessageKey `json:"message"`
}

// instructRequest supplies the instruction for a manually controlled actor.
type instructRequest struct {
	Revision    uint64                `json:"revision"`
	Endpoint    dissy.Endpoint        `json:"endpoint"`
	Instruction dissy.SendInstruction `json:"instruction"`
}

// errorResponse includes the current snapshot so the browser can redraw its
// controls after a rejected action.
type errorResponse struct {
	Error    string   `json:"error"`
	Snapshot Snapshot `json:"snapshot"`
}

// ExecutionSetup prepares a teaching execution after any persistence is attached,
// before it is exposed to the browser. It runs again on reset. Ordinary examples
// need no setup; a puzzle may use it to fix its initial state.
type ExecutionSetup func([]*dissy.Party, *dissy.Scheduler) error

// New serves Parties already attached to the supplied interactive Scheduler and
// INMEM Transport. The factory assembles a fresh execution initially and on reset;
// use NewRecovery to also expose deliberate crash and replay teaching controls.
func New(factory func() ([]*dissy.Party, *dissy.Scheduler, error), setup ...ExecutionSetup) (*Server, error) {
	return newServer(factory, false, setup...)
}

// NewRecovery attaches independent temporary persistence to each Party before
// execution. Recovery controls initially stay hidden and completed actions are
// persisted automatically. The browser toggle enables manual persistence.
// Close releases the temporary storage owned by this server.
func NewRecovery(factory func() ([]*dissy.Party, *dissy.Scheduler, error), setup ...ExecutionSetup) (*Server, error) {
	return newServer(factory, true, setup...)
}

// newServer creates the first execution, records its initial observation, and
// mounts the action handlers and browser assets.
func newServer(factory func() ([]*dissy.Party, *dissy.Scheduler, error), recovery bool, setup ...ExecutionSetup) (*Server, error) {
	parties, scheduler, storage, err := createExecution(factory, recovery, setup...)
	if err != nil {
		return nil, fmt.Errorf("create initial execution: %w", err)
	}
	runID, err := newRunID()
	if err != nil {
		_ = storage.close()
		return nil, err
	}
	staticFiles, err := fs.Sub(assetFiles, "assets")
	if err != nil {
		_ = storage.close()
		return nil, fmt.Errorf("load web assets: %w", err)
	}

	server := &Server{
		factory:         factory,
		setup:           slices.Clone(setup),
		recoveryEnabled: recovery,
		storage:         storage,
		parties:         parties,
		byID:            indexParties(parties),
		scheduler:       scheduler,
		runID:           runID,
		seenAt:          make(map[eventOccurrence]uint64),
	}
	server.observeLocked()
	if recovery {
		server.persistenceWake = make(chan struct{}, 1)
		server.persistenceStop = make(chan struct{})
		server.persistenceDone = make(chan struct{})
		go server.runPersistence()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/heartbeat", func(response http.ResponseWriter, _ *http.Request) {
		// A hosting portal can renew an idle run without observing or advancing
		// its execution. This also makes the same browser work standalone.
		response.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/snapshot", server.getSnapshot)
	mux.HandleFunc("POST /api/step", server.postStep)
	mux.HandleFunc("POST /api/deliver", server.postDeliver)
	mux.HandleFunc("POST /api/decision", server.postDecision)
	mux.HandleFunc("POST /api/instruct", server.postInstruct)
	mux.HandleFunc("POST /api/reset", server.postReset)
	mux.HandleFunc("POST /api/crash", server.postCrash)
	mux.HandleFunc("POST /api/persist", server.postPersist)
	mux.HandleFunc("POST /api/recovery", server.postRecovery)
	staticHandler := http.FileServer(http.FS(staticFiles))
	mux.Handle("/", http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet && request.URL.Path == "/" {
			server.startLecture()
		}
		staticHandler.ServeHTTP(response, request)
	}))
	server.handler = mux
	return server, nil
}

// Handler serves this execution’s timeline and HTTP controls. The learning
// portal mounts it under the URL for one run.
func (server *Server) Handler() http.Handler { return server.handler }

// getSnapshot observes the current execution for a browser refresh.
func (server *Server) getSnapshot(response http.ResponseWriter, _ *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	writeJSON(response, http.StatusOK, server.snapshotLocked())
}

// postStep handles a click on one actor’s play button and returns the view
// after the scheduler runs its step.
func (server *Server) postStep(response http.ResponseWriter, request *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	var action stepRequest
	if err := decodeJSON(response, request, &action); err != nil {
		writeJSON(response, http.StatusBadRequest, errorResponse{Error: err.Error(), Snapshot: server.snapshotLocked()})
		return
	}
	if !server.acceptRevision(response, action.Revision) || !server.acceptAction(response) {
		return
	}
	err := server.runAction(func() error { return server.step(action.Endpoint) })
	server.finishAction(response, err)
}

// postDeliver asks the scheduler to admit exactly the selected message. The
// receiver’s next activation is a separate scheduling choice.
func (server *Server) postDeliver(response http.ResponseWriter, request *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	var action deliverRequest
	if err := decodeJSON(response, request, &action); err != nil {
		writeJSON(response, http.StatusBadRequest, errorResponse{Error: err.Error(), Snapshot: server.snapshotLocked()})
		return
	}
	if !server.acceptRevision(response, action.Revision) || !server.acceptAction(response) {
		return
	}
	err := server.runAction(func() error {
		return server.scheduler.Execute(dissy.Action{Kind: dissy.ActionReceive, Party: action.Message.To, SID: action.Message.SID, Message: action.Message})
	})
	server.finishAction(response, err)
}

// postInstruct passes the student’s instruction to the selected party, then
// steps the instructed actor.
func (server *Server) postInstruct(response http.ResponseWriter, request *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	var action instructRequest
	if err := decodeJSON(response, request, &action); err != nil {
		writeJSON(response, http.StatusBadRequest, errorResponse{Error: err.Error(), Snapshot: server.snapshotLocked()})
		return
	}
	if !server.acceptRevision(response, action.Revision) || !server.acceptAction(response) {
		return
	}
	err := server.runAction(func() error {
		party := server.byID[action.Endpoint.Party]
		if party == nil {
			return fmt.Errorf("unknown party %q", action.Endpoint.Party)
		}
		if err := party.Instruct(action.Endpoint.SID, action.Instruction); err != nil {
			return err
		}
		return server.step(action.Endpoint)
	})
	server.finishAction(response, err)
}

// postReset builds a fresh example and discards the old run’s viewer positions
// and temporary storage. A certificate attempt has its own restart flow.
func (server *Server) postReset(response http.ResponseWriter, request *http.Request) {
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.challenge != nil {
		writeJSON(response, http.StatusForbidden, errorResponse{Error: "start a fresh challenge to reset this attempt", Snapshot: server.snapshotLocked()})
		return
	}
	var action revisionRequest
	if err := decodeJSON(response, request, &action); err != nil {
		writeJSON(response, http.StatusBadRequest, errorResponse{Error: err.Error(), Snapshot: server.snapshotLocked()})
		return
	}
	if !server.acceptRevision(response, action.Revision) {
		return
	}
	parties, scheduler, storage, err := createExecution(server.factory, server.recoveryEnabled, server.setup...)
	if err != nil {
		writeJSON(response, http.StatusInternalServerError, errorResponse{Error: err.Error(), Snapshot: server.snapshotLocked()})
		return
	}
	runID, err := newRunID()
	if err != nil {
		_ = storage.close()
		writeJSON(response, http.StatusInternalServerError, errorResponse{Error: err.Error(), Snapshot: server.snapshotLocked()})
		return
	}
	_ = server.storage.close()
	server.storage = storage
	server.parties = parties
	server.byID = indexParties(parties)
	server.failure = ""
	server.scheduler = scheduler
	server.runID = runID
	server.seenAt = make(map[eventOccurrence]uint64)
	server.revision++
	server.position = 0
	server.observeLocked()
	server.restartLectureLocked()
	writeJSON(response, http.StatusOK, server.snapshotLocked())
}

// createParties checks the example factory’s result and orders the parties by
// ID for a stable display.
func createParties(factory func() ([]*dissy.Party, *dissy.Scheduler, error)) (parties []*dissy.Party, scheduler *dissy.Scheduler, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("example setup panicked: %v", failure)
		}
	}()
	if factory == nil {
		return nil, nil, fmt.Errorf("nil example factory")
	}
	parties, scheduler, err = factory()
	if err != nil {
		return nil, nil, err
	}
	if scheduler == nil {
		return nil, nil, fmt.Errorf("example factory returned nil scheduler")
	}
	seen := make(map[dissy.ID]bool)
	for _, party := range parties {
		if party == nil {
			return nil, nil, fmt.Errorf("example factory returned nil party")
		}
		if seen[party.Me()] {
			return nil, nil, fmt.Errorf("example factory returned duplicate party %q", party.Me())
		}
		seen[party.Me()] = true
	}
	parties = slices.Clone(parties)
	slices.SortFunc(parties, func(left, right *dissy.Party) int { return cmp.Compare(left.Me(), right.Me()) })
	return parties, scheduler, nil
}

// indexParties maps the party ID in a browser action to the corresponding
// runtime.
func indexParties(parties []*dissy.Party) map[dissy.ID]*dissy.Party {
	result := make(map[dissy.ID]*dissy.Party, len(parties))
	for _, party := range parties {
		result[party.Me()] = party
	}
	return result
}

// step asks the scheduler for one activation, or one replay step while the
// selected party is recovering.
func (server *Server) step(endpoint dissy.Endpoint) error {
	kind := dissy.ActionStep
	if party := server.byID[endpoint.Party]; party != nil && party.Recovery() != nil {
		kind = dissy.ActionReplay
	}
	return server.scheduler.Execute(dissy.Action{Kind: kind, Party: endpoint.Party, SID: endpoint.SID})
}

// acceptRevision sends the current snapshot back if the student clicked a
// control from an older view.
func (server *Server) acceptRevision(response http.ResponseWriter, revision uint64) bool {
	if revision == server.revision {
		return true
	}
	writeJSON(response, http.StatusConflict, errorResponse{
		Error:    fmt.Sprintf("stale view: requested revision %d, current revision is %d", revision, server.revision),
		Snapshot: server.snapshotLocked(),
	})
	return false
}

// acceptAction checks the execution’s terminal failure and breakdown state
// before accepting another step or delivery.
func (server *Server) acceptAction(response http.ResponseWriter) bool {
	server.observeFailureLocked()
	reason := server.failure
	if breakdown := server.scheduler.Breakdown(); breakdown != "" {
		reason = breakdown
	}
	if reason == "" {
		return true
	}
	writeJSON(response, http.StatusUnprocessableEntity, errorResponse{
		Error:    "execution stopped: " + reason,
		Snapshot: server.snapshotLocked(),
	})
	return false
}

// finishAction completes the observation for a click and sends the updated
// snapshot with its HTTP outcome.
func (server *Server) finishAction(response http.ResponseWriter, actionError error) {
	actionError = server.completeActionLocked(actionError)
	snapshot := server.snapshotLocked()
	if actionError != nil {
		writeJSON(response, http.StatusUnprocessableEntity, errorResponse{Error: actionError.Error(), Snapshot: snapshot})
		return
	}
	writeJSON(response, http.StatusOK, snapshot)
}

// completeActionLocked is shared by browser clicks and launcher-owned lecture
// playback, so both retain the same persistence and observed-history boundaries.
func (server *Server) completeActionLocked(actionError error) error {
	if actionError == nil && server.scheduler.Breakdown() == "" && server.recoveryEnabled && !server.manualPersistence {
		actionError = server.runAction(server.autoPersist)
	}
	server.wakePersistenceLocked()
	server.revision++
	server.position++
	server.observeLocked()
	return actionError
}

// observeFailureLocked remembers the first party failure seen by the explorer.
// Emulator breakdown has a separate status in the view.
func (server *Server) observeFailureLocked() {
	if server.failure != "" {
		return
	}
	for _, party := range server.parties {
		if err := party.Failure(); err != nil {
			var breakdown *dissy.EmulatorBreakdown
			if errors.As(err, &breakdown) {
				continue
			}
			server.failure = fmt.Sprintf("party %s: %v", party.Me(), err)
			return
		}
	}
}

// displayedActors retains the durable log while actual actor state is rebuilt.
func displayedActors(party *dissy.Party) []dissy.ReplayActor {
	if recovery := party.Recovery(); recovery != nil {
		return recovery.Actors
	}
	result := make([]dissy.ReplayActor, 0)
	for _, endpoint := range party.Endpoints() {
		protocol, _ := party.Protocol(endpoint.SID)
		history := party.History(endpoint.SID)
		result = append(result, dissy.ReplayActor{Endpoint: endpoint, Protocol: protocol, History: history, Position: len(history)})
	}
	return result
}

// observeLocked assigns a position to newly observed entries and removes
// positions for entries lost in a crash.
func (server *Server) observeLocked() {
	server.observeFailureLocked()
	present := make(map[eventOccurrence]bool)
	for _, party := range server.parties {
		for _, actor := range displayedActors(party) {
			for index := range actor.History {
				occurrence := eventOccurrence{Endpoint: actor.Endpoint, Index: index}
				present[occurrence] = true
				if _, exists := server.seenAt[occurrence]; !exists {
					server.seenAt[occurrence] = server.position
				}
			}
		}
	}
	// A crash removes volatile identities. A later new event at that same history
	// index must acquire its own observation time, rather than inherit lost work.
	for occurrence := range server.seenAt {
		if !present[occurrence] {
			delete(server.seenAt, occurrence)
		}
	}
}

// snapshotLocked reads party histories, durable frontiers, and current
// scheduler choices to build the view shared by the timeline and the activity
// checker.
func (server *Server) snapshotLocked() Snapshot {
	server.observeLocked()
	breakdown := server.scheduler.Breakdown()
	stopped := server.failure != "" || breakdown != ""
	result := Snapshot{
		ViewDefaults: cloneViewDefaults(server.viewDefaults),
		RunID:        server.runID, Revision: server.revision, Position: server.position,
		RecoveryEnabled: server.recoveryEnabled, ManualPersistence: server.manualPersistence,
		CrashEnabled:       server.recoveryEnabled && server.challenge == nil && !server.scheduler.UsesEmulators(),
		PersistencePending: server.persistencePendingLocked(),
		Parties:            []PartyView{},
		Failure:            server.failure, Breakdown: breakdown,
		Actors: []ActorView{}, Outgoing: []dissy.Event{},
		Unacknowledged: []dissy.MessageKey{}, OpenListens: []dissy.MessageKey{}, Deliverable: []dissy.MessageKey{},
	}
	if server.lecture != nil {
		result.LecturePlayback = &LecturePlaybackStatus{Running: server.lecture.running && !stopped}
	}
	if server.challenge != nil {
		info := *server.challenge
		result.Challenge = &info
	}
	replaying := false
	legal := server.scheduler.Actions()
	outgoing := make(map[dissy.MessageKey]dissy.Event)
	listens := make(map[dissy.MessageKey]bool)
	for _, party := range server.parties {
		recovering := party.Recovery() != nil
		replaying = replaying || recovering
		dirty := false
		replayable := make(map[dissy.SID]bool)
		for _, action := range legal {
			if action.Party != party.Me() {
				continue
			}
			if action.Kind == dissy.ActionSnapshot {
				dirty = true
			}
			if action.Kind == dissy.ActionReplay {
				replayable[action.SID] = true
			}
		}
		result.Parties = append(result.Parties, PartyView{ID: party.Me(), Corrupted: party.Corrupted(), Dirty: dirty, Persisting: party.PersistencePending(), Replaying: recovering})
		frontiers := party.Persisted().Frontiers
		for _, displayed := range displayedActors(party) {
			endpoint, protocol, history := displayed.Endpoint, displayed.Protocol, displayed.History
			warnings := make(map[int][]dissy.DecodingWarning)
			for _, warning := range party.DecodingWarnings(endpoint.SID) {
				warnings[warning.HistoryIndex] = append(warnings[warning.HistoryIndex], warning)
			}
			events := make([]TimelineEvent, 0, len(history))
			for index, event := range history {
				// Choice records are local history too. Preserve their original
				// occurrence indices alongside effects for display and replay.
				events = append(events, TimelineEvent{
					Index:    index,
					SeenAt:   server.seenAt[eventOccurrence{Endpoint: endpoint, Index: index}],
					Event:    event,
					Warnings: warnings[index],
				})
			}
			actor := ActorView{
				Endpoint: endpoint, Protocol: protocol,
				Emulated:   party.Emulated(endpoint.SID),
				Controlled: party.Controlled(endpoint.SID), Corrupted: party.Corrupted(),
				Stepable: !stopped && party.Stepable(endpoint.SID),
				Failed:   party.Failed(endpoint.SID), Terminated: party.Terminated(endpoint.SID),
				Retired: party.Retired(endpoint.SID),
				History: events, Persisted: frontiers[endpoint],
				Replaying: recovering, ReplayPosition: displayed.Position,
			}
			if recovering {
				actor.Stepable = !stopped && replayable[endpoint.SID]
				actor.Terminated = false
			}
			if actor.Emulated {
				// Read the endpoint history first, then its published input
				// frontier. Read the menus themselves after all endpoints.
				frontier := party.EmulatorInputFrontier(endpoint.SID)
				for index := frontier; index < len(history); index++ {
					if history[index].Kind == dissy.EventInput {
						result.pendingMenus = append(result.pendingMenus, endpoint.SID)
						break
					}
				}
			}
			result.Actors = append(result.Actors, actor)

		}
		for _, event := range party.Outgoing() {
			key := dissy.MessageKey{SID: event.From.SID, From: event.From.Party, To: event.To.Party, MID: event.MID}
			outgoing[key] = event
		}
		result.Unacknowledged = append(result.Unacknowledged, party.Unacknowledged()...)
		for _, key := range party.OpenListens() {
			listens[key] = true
		}
		if !stopped {
			result.Deliverable = append(result.Deliverable, party.Receivable()...)
			result.outstandingDeliveries = append(result.outstandingDeliveries, party.OutstandingDeliveries()...)
		}
	}
	for _, event := range outgoing {
		result.Outgoing = append(result.Outgoing, event)
	}
	for key := range listens {
		result.OpenListens = append(result.OpenListens, key)
	}
	slices.SortFunc(result.Outgoing, func(left, right dissy.Event) int {
		return compareMessages(
			dissy.MessageKey{SID: left.From.SID, MID: left.MID, From: left.From.Party, To: left.To.Party},
			dissy.MessageKey{SID: right.From.SID, MID: right.MID, From: right.From.Party, To: right.To.Party},
		)
	})
	slices.SortFunc(result.OpenListens, compareMessages)
	slices.SortFunc(result.Unacknowledged, compareMessages)
	slices.SortFunc(result.Deliverable, compareMessages)
	server.observeEmulators(&result)
	// This is the whole-run status shown in the explorer toolbar. Every
	// protocol property below names the SID it inspects independently.
	view := snapshotGameView{result}
	result.Quiescent = view.noHonestWork("") && !replaying && !result.PersistencePending
	if server.game != nil {
		result.Game = &GameStatus{Explanation: server.gameExplanation}
		if result.Breakdown != "" {
			result.Game.Feedback = "The emulator's assumptions were violated. This run cannot establish a protocol counterexample. Reset to start again."
		} else if server.failure != "" {
			result.Game.Feedback = "Execution stopped. Reset to start a fresh run."
		} else if replaying {
			result.Game.Feedback = "Recovery is in progress. Replay the persisted history before evaluating the activity."
		} else if err := server.runAction(func() error {
			view := snapshotGameView{result}
			result.Game.Won, result.Game.Feedback = server.game.DidIWin(view)
			if progress, ok := server.game.(games.Progress); ok {
				result.Game.Progress = slices.Clone(progress.Progress(view))
			}
			return nil
		}); err != nil {
			// A faulty checker stops the exercise at the same outer failure
			// boundary as other teaching code. The next snapshot skips it.
			return server.snapshotLocked()
		}
	}
	server.decorateBodies(&result)
	server.decorateEmulators(&result)
	return result
}

// compareMessages gives browser lists a stable display order across sessions,
// senders, and recipients.
func compareMessages(left, right dissy.MessageKey) int {
	return cmp.Or(cmp.Compare(left.SID, right.SID), cmp.Compare(left.MID, right.MID),
		cmp.Compare(left.From, right.From), cmp.Compare(left.To, right.To))
}

// newRunID gives the browser a fresh identifier when the example is created or
// reset.
func newRunID() (string, error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", fmt.Errorf("create browser run identity: %w", err)
	}
	return hex.EncodeToString(token[:]), nil
}

// runAction catches a panic at the explorer boundary, records the execution’s
// failure, and returns it to the HTTP caller.
func (server *Server) runAction(action func() error) (err error) {
	defer func() {
		if failure := recover(); failure != nil {
			server.observeFailureLocked()
			if breakdown := server.scheduler.Breakdown(); breakdown != "" {
				err = fmt.Errorf("%s", breakdown)
				return
			}
			if server.failure == "" {
				server.failure = fmt.Sprintf("execution panicked: %v", failure)
			}
			err = fmt.Errorf("%s", server.failure)
		}
	}()
	return action()
}

// decodeJSON reads one size-bounded browser command and rejects unknown fields
// or trailing values.
func decodeJSON(response http.ResponseWriter, request *http.Request, target any) error {
	request.Body = http.MaxBytesReader(response, request.Body, 1<<20)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode request: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("decode request: expected one JSON value")
	}
	return nil
}

// writeJSON returns a fresh action result or snapshot with caching disabled.
func writeJSON(response http.ResponseWriter, status int, value any) {
	response.Header().Set("Content-Type", "application/json")
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(value)
}
