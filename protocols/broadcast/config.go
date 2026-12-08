package broadcast

import (
	"fmt"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/buffered"
)

// Config is the broadcast setup shared with Causal. Every participant must use
// the same fixed party list. Window configures the underlying receive windows;
// zero selects BufferedChannel's default. It does not impose a send order.
type Config struct {
	// Fixed membership in the order used to visit peers, including this party.
	Parties []dissy.ID `json:"parties"`
	// Receive window supplied separately to each peer’s channel.
	Window int `json:"window,omitempty"`
}

// Check validates this party's membership, unique participant names and the
// receive window supplied to its channels.
func (config Config) Check(me dissy.ID) {
	buffered.Config{Peer: me, Window: config.Window}.Check()
	seen := make(map[dissy.ID]bool)
	for _, party := range config.Parties {
		if !party.Valid() || seen[party] {
			panic(dissy.Violation{Message: "broadcast participants must be distinct valid party IDs"})
		}
		seen[party] = true
	}
	if !seen[me] {
		panic(dissy.Violation{Message: "broadcast participants must include the local party"})
	}
}

// ChannelID names the same child at both endpoints of a bidirectional channel.
// The length prefix avoids collisions even when IDs contain the separator.
func ChannelID(left, right dissy.ID) dissy.ID {
	if right < left {
		left, right = right, left
	}
	return dissy.ID(fmt.Sprintf("C%dX%s%s", len(left), left, right))
}
