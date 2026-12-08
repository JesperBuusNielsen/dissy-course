// Package util contains small helpers for teaching protocols.
package util

import (
	"fmt"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// MessageFromAtLeast finds a body received under mid from at least threshold
// distinct listed parties. It scans in list order, so ties are deterministic.
// Bodies are compared byte for byte after the framework's JSON normalization;
// they are never decoded or semantically compared. Reads do not consume them.
func MessageFromAtLeast(messages dissy.Messages, parties []dissy.ID, mid dissy.ID, threshold int) (dissy.Body, bool) {
	if threshold <= 0 {
		panic(fmt.Errorf("message threshold must be positive, got %d", threshold))
	}
	counts := make(map[string]int)
	seen := make(map[dissy.ID]bool)
	for _, party := range parties {
		if seen[party] {
			continue
		}
		seen[party] = true
		message, ok := messages.Get(party, mid)
		if !ok {
			continue
		}
		key := string(message) // A Go map key for the exact bytes, not JSON encoding.
		counts[key]++
		if counts[key] >= threshold {
			return message, true
		}
	}
	return nil, false
}
