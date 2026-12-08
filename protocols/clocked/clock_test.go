package clocked

import (
	"maps"
	"math/rand"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// The explicit histories below are a test oracle, not runtime clock metadata.
// Joining honestly formed histories and adding the next local publication
// must preserve Expand(VC) = history, even when chosen contexts omit old sends.
func TestClockExpansionMatchesDeclaredHistories(t *testing.T) {
	type occurrence struct {
		party dissy.ID
		n     int
	}
	type history map[occurrence]bool
	parties := []dissy.ID{"P1", "P2", "P3"}
	clocks := make(map[dissy.ID]Clock)
	histories := make(map[dissy.ID]history)
	counts := make(map[dissy.ID]int)
	var stamps []Clock
	var pasts []history
	random := rand.New(rand.NewSource(42))
	for step := range 200 {
		party := parties[random.Intn(len(parties))]
		clock := clocks[party]
		past := histories[party]
		if past == nil {
			past = make(history)
		}
		var context Clock
		for range random.Intn(3) {
			if len(stamps) == 0 {
				break
			}
			selected := random.Intn(len(stamps))
			context.Merge(stamps[selected])
			maps.Copy(past, pasts[selected])
		}
		clock.Merge(context)
		clock.Tick(party)
		counts[party]++
		past[occurrence{party, counts[party]}] = true

		expanded := make(history)
		for sender, count := range clock {
			for n := 1; n <= count; n++ {
				expanded[occurrence{sender, n}] = true
			}
		}
		if !maps.Equal(expanded, past) {
			t.Fatalf("publication %d at %s: Expand(%v) != explicit history %v", step, party, clock, past)
		}
		clocks[party], histories[party] = clock, past
		stamps = append(stamps, clock.Clone())
		pasts = append(pasts, maps.Clone(past))
		// Changing the next publication must not change this earlier stamp.
		clock.Tick(party)
		if stamps[len(stamps)-1][party] != counts[party] {
			t.Fatal("a publication stamp shares mutable clock state")
		}
		clock[party]--
	}
}
