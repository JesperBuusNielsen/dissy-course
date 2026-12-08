// Command multisession admits both requests before stepping either receiver,
// then admits replies in reverse session order to illustrate independent SIDs.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/examples"
)

// run exercises deliberately interleaved requests in two distinct sessions.
func run(output io.Writer) error {
	parties := examples.ConstructMultisessionParties()

	transport := dissy.NewInMemoryTransport()
	scheduler := dissy.NewScheduler()
	for _, party := range parties {
		party.SetTransport(transport)
		scheduler.Attach(party)
	}
	step := func(party *dissy.Party, sid dissy.SID) error {
		return scheduler.Execute(dissy.Action{Kind: dissy.ActionStep, Party: party.Me(), SID: sid})
	}
	deliver := func(party *dissy.Party, reverse bool) error {
		keys := party.Receivable()
		if reverse {
			slices.Reverse(keys)
		}
		for _, key := range keys {
			fmt.Fprintf(output, "deliver %s\n", key)
			if err := scheduler.Execute(dissy.Action{Kind: dissy.ActionReceive, Party: party.Me(), SID: key.SID, Message: key}); err != nil {
				return err
			}
		}
		return nil
	}
	sessions := []dissy.ID{"session1", "session2"}
	root := dissy.BaseSID
	// Each parent types and starts its two local children, then takes the
	// required post-effect activation and becomes quiescent.
	for _, party := range parties {
		if err := step(party, root); err != nil {
			return err
		}
	}
	for _, party := range parties {
		if err := step(party, root); err != nil {
			return err
		}
	}

	// Each receiver opens its listen before the corresponding sender sends.
	// A second, silent activation makes every child quiescent before delivery.
	for _, session := range sessions {
		for _, party := range []*dissy.Party{parties[1], parties[0]} {
			if err := step(party, root.Child(session)); err != nil {
				return err
			}
		}
	}
	for _, session := range sessions {
		for _, party := range []*dissy.Party{parties[1], parties[0]} {
			if err := step(party, root.Child(session)); err != nil {
				return err
			}
		}
	}

	// Deliver both requests before either receiving child is activated. This is
	// the deliberately nasty asynchronous choice the example is meant to show.
	if err := deliver(parties[1], false); err != nil {
		return err
	}
	for _, session := range sessions {
		if err := step(parties[1], root.Child(session)); err != nil {
			return err
		}
	}

	// Deliver the replies in the opposite session order.
	if err := deliver(parties[0], true); err != nil {
		return err
	}
	for _, session := range sessions {
		if err := step(parties[0], root.Child(session)); err != nil {
			return err
		}
	}
	for _, party := range parties {
		if err := step(party, root); err != nil {
			return err
		}
	}
	if actions := scheduler.Actions(); len(actions) != 0 {
		return fmt.Errorf("execution still offers actions: %v", actions)
	}
	for _, party := range parties {
		for _, session := range sessions {
			for _, event := range party.History(root) {
				if event.Kind != dissy.EventOutput || event.From.SID != root.Child(session) || event.MID != "result" {
					continue
				}
				var value string
				if err := json.Unmarshal(event.Body, &value); err != nil {
					return err
				}
				fmt.Fprintf(output, "%s %s result: %s\n", party.Me(), root.Child(session), value)
			}
		}
	}
	return nil
}

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
