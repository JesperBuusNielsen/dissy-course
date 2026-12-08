package broadcast

import (
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

func TestChannelIDsAreSymmetricAndDoNotCollide(t *testing.T) {
	ids := []dissy.ID{"P1", "P12", "P2", "P", "12", "2P", "X", "1X", "C1XX"}
	seen := make(map[dissy.ID][2]dissy.ID)
	for i, left := range ids {
		for _, right := range ids[i:] {
			id := ChannelID(left, right)
			if !id.Valid() || id != ChannelID(right, left) {
				t.Fatalf("invalid or asymmetric channel ID for %s and %s: %s", left, right, id)
			}
			if previous, ok := seen[id]; ok {
				t.Fatalf("channel ID collision between %v and (%s,%s)", previous, left, right)
			}
			seen[id] = [2]dissy.ID{left, right}
		}
	}
}

func TestBroadcastRejectsInvalidParticipantSetup(t *testing.T) {
	for _, config := range []Config{
		{}, {Parties: []dissy.ID{"P2"}}, {Parties: []dissy.ID{"P1", "P1"}},
		{Parties: []dissy.ID{"P1", "bad-id"}}, {Parties: []dissy.ID{"P1"}, Window: -1},
	} {
		func() {
			defer func() {
				if _, ok := recover().(dissy.Violation); !ok {
					t.Errorf("config %+v did not report a programming violation", config)
				}
			}()
			config.Check("P1")
		}()
	}
}
