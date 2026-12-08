package clocked

import (
	"fmt"
	"slices"
	"strings"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// Pretty displays a clock without its zero components, in party-name order.
// It is presentation only; JSON encoding and clock operations are unchanged.
func (clock Clock) Pretty() string {
	parties := make([]dissy.ID, 0, len(clock))
	for party, count := range clock {
		if !party.Valid() || count < 0 {
			return ""
		}
		if count != 0 {
			parties = append(parties, party)
		}
	}
	slices.Sort(parties)
	entries := make([]string, 0, len(parties))
	for _, party := range parties {
		entries = append(entries, fmt.Sprintf("%s:%d", party, clock[party]))
	}
	return "(" + strings.Join(entries, ", ") + ")"
}
