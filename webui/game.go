package webui

import (
	"slices"
	"strings"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/games"
)

// GameStatus reports the exercise checker’s assessment of the current run,
// including any milestones the student has reached.
type GameStatus struct {
	Explanation string `json:"explanation"`
	// Won is the result of the exercise's completion check on this execution.
	Won bool `json:"won"`
	// Feedback explains what the checker observed or why the exercise cannot be
	// evaluated.
	Feedback string `json:"feedback"`
	// Progress lists the optional intermediate milestones reported by the
	// game's checker.
	Progress []games.Milestone `json:"progress,omitempty"`
}

// ChallengeInfo supplies the presentation of a certificate-bearing activity.
// It does not authorize a certificate: the host must check GameResult itself.
// Challenge runs keep automatic persistence and expose no crash controls.
type ChallengeInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// StartURL opens the page for a fresh attempt. Resetting an attempt cannot
	// grant a second issuance.
	StartURL string `json:"startURL"`
	// CertificateURL points to this run's issuance page when the portal has
	// enabled certificates.
	CertificateURL string `json:"certificateURL,omitempty"`
	ShowBase       bool   `json:"showBase"`
	Verbose        bool   `json:"verbose"`
	AutoStep       bool   `json:"autoStep"`
	GlobalTime     bool   `json:"globalTime"`
	FoldEmulators  bool   `json:"foldEmulators"`
}

// SetChallenge configures a fresh explorer before it is served. Ordinary
// explorers have no challenge metadata and retain their existing controls.
func (server *Server) SetChallenge(info ChallengeInfo) {
	server.mu.Lock()
	defer server.mu.Unlock()
	server.challenge = &info
	server.manualPersistence = false
	server.wakePersistenceLocked()
}

// GameResult evaluates the same read-only observation shown in the browser.
// The returned value is detached; nil means that no game was attached.
func (server *Server) GameResult() *GameStatus {
	server.mu.Lock()
	defer server.mu.Unlock()
	return server.snapshotLocked().Game
}

// SetGame optionally adds an activity to this explorer. It does not change
// scheduler policy or attach anything to a Party. Pass nil for ordinary play.
// A Game must inspect only the supplied View; reset replaces the whole run.
func (server *Server) SetGame(game games.Game) {
	server.mu.Lock()
	defer server.mu.Unlock()
	explanation := ""
	if game != nil {
		explanation = game.Explanation()
	}
	server.game, server.gameExplanation = game, explanation
}

// snapshotGameView reuses the browser's completed observation, including hidden
// base actors. Its methods return copies, never live Party/Scheduler objects.
type snapshotGameView struct{ snapshot Snapshot }

var _ games.TimelineView = snapshotGameView{}
var _ games.IdleView = snapshotGameView{}

// Endpoints lists the observed actor endpoints, including those hidden by the
// current display settings.
func (view snapshotGameView) Endpoints() []dissy.Endpoint {
	result := make([]dissy.Endpoint, 0, len(view.snapshot.Actors))
	for _, actor := range view.snapshot.Actors {
		result = append(result, actor.Endpoint)
	}
	return result
}

// Corrupted reports the fixed corruption status of the whole party.
func (view snapshotGameView) Corrupted(party dissy.ID) bool {
	for _, p := range view.snapshot.Parties {
		if p.ID == party {
			return p.Corrupted
		}
	}
	return false
}

// History returns the endpoint’s recorded events and copies their bodies for
// the exercise checker.
func (view snapshotGameView) History(endpoint dissy.Endpoint) []dissy.Event {
	for _, actor := range view.snapshot.Actors {
		if actor.Endpoint != endpoint {
			continue
		}
		result := make([]dissy.Event, len(actor.History))
		for index, item := range actor.History {
			result[index] = item.Event
			result[index].Body = slices.Clone(item.Event.Body)
		}
		return result
	}
	return nil
}

// HistoryPositions pairs each history entry with the observation point used by
// timeline exercises. During replay those positions are unavailable.
func (view snapshotGameView) HistoryPositions(endpoint dissy.Endpoint) []uint64 {
	for _, actor := range view.snapshot.Actors {
		if actor.Endpoint != endpoint {
			continue
		}
		if actor.Replaying {
			return nil
		}
		// Each position describes the same event as History at that index,
		// including any Choice recorded during the activation.
		result := make([]uint64, len(actor.History))
		for index, item := range actor.History {
			result[index] = item.SeenAt
		}
		return result
	}
	return nil
}

// Emulated reports whether a joint emulator implements the endpoint’s local
// port.
func (view snapshotGameView) Emulated(endpoint dissy.Endpoint) bool {
	for _, actor := range view.snapshot.Actors {
		if actor.Endpoint == endpoint {
			return actor.Emulated
		}
	}
	return false
}

// Failure returns the execution error recorded by the explorer, if any.
func (view snapshotGameView) Failure() string { return view.snapshot.Failure }

// Quiescent checks whether honest work in the specified protocol and its
// descendants has run out.
func (view snapshotGameView) Quiescent(root dissy.SID) bool {
	return root.Valid() && view.noHonestWork(root)
}

// ActorsIdle checks whether the honest actors in the subtree can take another
// step. A delivery can still be outstanding.
func (view snapshotGameView) ActorsIdle(root dissy.SID) bool {
	return root.Valid() && view.honestActorsIdle(root)
}

// An empty root is used privately for the whole-run toolbar only.
func inScope(sid, root dissy.SID) bool {
	return root == "" || sid == root || strings.HasPrefix(string(sid), string(root)+"/")
}

// honestActorsIdle requires a running execution and checks the honest actors
// in this session subtree for a pending step or replay.
func (view snapshotGameView) honestActorsIdle(root dissy.SID) bool {
	if view.snapshot.Failure != "" || view.snapshot.Breakdown != "" {
		return false
	}
	for _, actor := range view.snapshot.Actors {
		if inScope(actor.Endpoint.SID, root) && !actor.Corrupted && (actor.Stepable || actor.Replaying || actor.Failed) {
			return false
		}
	}
	return true
}

// noHonestWork checks the subtree’s runnable honest actors, pending menu
// refreshes, and deliveries or emulator requirements owed to honest recipients.
func (view snapshotGameView) noHonestWork(root dissy.SID) bool {
	if !view.honestActorsIdle(root) {
		return false
	}
	// Evaluate a property against menus that have seen the recorded inputs
	// in this protocol. A pending checkpoint in another session is irrelevant.
	for _, sid := range view.snapshot.pendingMenus {
		if inScope(sid, root) {
			return false
		}
	}
	for _, message := range view.snapshot.outstandingDeliveries {
		if inScope(message.SID, root) && !view.Corrupted(message.To) {
			return false
		}
	}
	for _, choice := range view.snapshot.EmulatorDecisions {
		if inScope(choice.SID, root) {
			for _, recipient := range choice.OwedTo {
				if !view.Corrupted(recipient) {
					return false
				}
			}
		}
	}
	return true
}
