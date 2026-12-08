// Package clocked provides vector clocks for tracking causal histories.
package clocked

import (
	"maps"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// Clock represents a prefix of each party's publications. Contexts belong to
// one session and are honestly formed by joining stamps from that session.
// Missing components mean zero. These operations impose no delivery policy.
// Merge takes componentwise maxima, Tick records one publication by its sender,
// and Clone detaches a stamp from the mutable clock before it travels with a
// message.
// DISSYF SNIPPET VCOperations BEGIN
type Clock map[dissy.ID]int

func (clock *Clock) Merge(other Clock) {
	if *clock == nil {
		*clock = make(Clock)
	}
	for party, count := range other {
		(*clock)[party] = max((*clock)[party], count)
	}
}

func (clock *Clock) Tick(party dissy.ID) {
	if *clock == nil {
		*clock = make(Clock)
	}
	(*clock)[party]++
}

func (clock Clock) Clone() Clock {
	return maps.Clone(clock)
}

// DISSYF SNIPPET VCOperations END
