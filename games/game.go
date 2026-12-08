// Package games checks learning activities against read-only observations of
// a teaching execution. It does not run protocols or depend on HTTP or Persist.
package games

import dissy "github.com/JesperBuusNielsen/dissy-course"

// View describes one completed action boundary. Histories and endpoint lists
// are detached copies. Inspectors can revisit the same boundary without
// stepping actors or consuming their inputs.
type View interface {
	// Endpoints lists the actor and emulator endpoints visible in this execution.
	Endpoints() []dissy.Endpoint
	// Corrupted reports the corruption status of the whole party.
	Corrupted(dissy.ID) bool
	// History returns the recorded events at one local endpoint.
	History(dissy.Endpoint) []dissy.Event
	// Quiescent checks this session and its descendants for enabled honest
	// steps, deliverable messages to honest parties, and requirements to them.
	Quiescent(root dissy.SID) bool
	// Failure returns a diagnostic when the execution has failed, or an empty string.
	Failure() string
}

// TimelineView optionally relates actors' histories at completed observation
// boundaries. Positions match History element-for-element; equal positions
// belong to the same observed boundary, not an order within that boundary.
// These positions are neither physical time nor protocol or persistence data.
// A nil position list means that this history cannot currently be compared
// (for example, while its actor is replaying). Inspectors must fail closed.
type TimelineView interface {
	View
	// HistoryPositions gives the observation boundary for each event at this endpoint.
	HistoryPositions(dissy.Endpoint) []uint64
	// Emulated reports whether a joint emulator serves this local endpoint.
	Emulated(dissy.Endpoint) bool
}

// IdleView distinguishes actor idleness from quiescence: deliveries may remain
// on offer even though no actor can currently take another local step.
type IdleView interface {
	View
	// ActorsIdle reports whether the honest actors in this subtree have exhausted
	// their local steps.
	ActorsIdle(root dissy.SID) bool
}

// Game is optional in an interactive run. Checks are pure: the same view must
// give the same answer, including after browser refreshes. Reset supplies a
// fresh execution, without recovering or reusing protocol state.
type Game interface {
	// Explanation gives the activity instructions to the student.
	Explanation() string
	// DidIWin checks the observed run and returns feedback the student can act on.
	DidIWin(View) (bool, string)
}

// Milestone describes one observable part of an activity's objective.
type Milestone struct {
	// Description of the observation that the student is aiming for.
	Label string `json:"label"`
	// Whether the checker can find that observation in the supplied execution.
	Complete bool `json:"complete"`
}

// Progress is optional. Like Game checks, progress reads the view without
// changing the execution or retaining state between observations.
type Progress interface {
	// Progress computes the activity milestones at this observation boundary.
	Progress(View) []Milestone
}

// Check inspects a run and returns whether the activity is complete, together
// with feedback. It can be paired with instructions from the book catalogue.
type Check func(View) (bool, string)
