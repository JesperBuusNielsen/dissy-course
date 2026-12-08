package util

import (
	"crypto/rand"
	"fmt"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// NowUTC records the local wall clock in UTC through Choice. Replay returns
// that recorded time; this does not promise clock accuracy or monotonicity.
// The default choice ID is "nowUTC". Supply a distinct ID for each additional
// call in the same activation; IDs may be reused in later activations.
func NowUTC(schedule *dissy.Schedule, cid ...dissy.ID) time.Time {
	return schedule.Choice(choiceID("nowUTC", cid), func() time.Time {
		return time.Now().UTC()
	})
}

// RandomBit records an unbiased local bit from crypto/rand through Choice.
// The result and recorded value are numeric 0 or 1. Replay reuses the recorded
// bit without drawing again. This is a local coin, not a shared protocol coin.
// The default choice ID is "randomBit"; additional calls in the same activation
// need distinct IDs, in the same namespace as ordinary Choice calls.
func RandomBit(schedule *dissy.Schedule, cid ...dissy.ID) Bit {
	return schedule.Choice(choiceID("randomBit", cid), func() Bit {
		var value [1]byte
		if _, err := rand.Read(value[:]); err != nil {
			panic(err)
		}
		return Bit(value[0] & 1)
	})
}

// choiceID resolves the optional name shared by the NowUTC and RandomBit
// helpers so each choice can be identified in this activation's history.
func choiceID(fallback dissy.ID, ids []dissy.ID) dissy.ID {
	if len(ids) > 1 {
		panic(dissy.Violation{Message: fmt.Sprintf("%s accepts at most one choice ID", fallback)})
	}
	if len(ids) == 1 {
		return ids[0]
	}
	return fallback
}
