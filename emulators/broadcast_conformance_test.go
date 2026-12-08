package emulators_test

import (
	"slices"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/emulators"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/protocols/buffered"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

type broadcastCaller struct {
	dissy.Ports
	started dissy.Once
}

func (caller *broadcastCaller) Activate(schedule *dissy.Schedule) {
	if caller.started.First() {
		schedule.Type("broadcast", "Broadcast")
	}
	for _, mid := range []dissy.ID{"sendall", "unrelated", "config"} {
		for body := range util.Inputs[dissy.Body](caller.Inputs, mid) {
			schedule.Input("broadcast", mid, body)
		}
	}
	for arrival := range util.Outputs[dissy.Body](caller.Outputs, "broadcast", "arrivals") {
		schedule.Output("arrivals", arrival)
	}
}

func TestBroadcastRetainsPublicationsUntilSenderAndRecipientConfigure(t *testing.T) {
	ids := []dissy.ID{"P1", "P2", "P3"}
	config := broadcast.Config{Parties: ids}
	for _, implementation := range []string{"concrete", "emulated"} {
		t.Run(implementation, func(t *testing.T) {
			transport := dissy.NewInMemoryTransport()
			t.Cleanup(func() { _ = transport.Close() })
			scheduler := dissy.NewFIFOScheduler()
			parties := make(map[dissy.ID]*dissy.Party)
			binding := dissy.NewEmulator(func() dissy.Emulator { return &emulators.Broadcast{} })
			for _, id := range ids {
				library := dissy.NewLibrary()
				library.Register[broadcastCaller]("base")
				if implementation == "emulated" {
					library.RegisterEmulator("Broadcast", binding)
				} else {
					library.Register[broadcast.PlainBroadcast]("Broadcast")
					library.Register[buffered.BufferedChannel]()
				}
				party := dissy.NewParty(id, library)
				party.SetTransport(transport)
				scheduler.Attach(party)
				parties[id] = party
			}
			input := func(id, mid dissy.ID, body any) {
				t.Helper()
				if err := parties[id].Input(mid, body); err != nil {
					t.Fatal(err)
				}
				if err := parties[id].Step("/base"); err != nil {
					t.Fatal(err)
				}
			}
			check := func(recipients ...dissy.ID) {
				t.Helper()
				if err := scheduler.RunUntilIdle(); err != nil {
					t.Fatal(err)
				}
				for _, id := range ids {
					if slices.Contains(recipients, id) {
						for range 2 {
							arrival, ok := parties[id].NextAs[broadcast.Arrival[string]]("arrivals")
							if !ok || arrival.Sender != "P1" || arrival.Body != "early" {
								t.Fatalf("%s received %+v, %v; want a publication from P1", id, arrival, ok)
							}
						}
					}
					if extra, ok := parties[id].Next("arrivals"); ok {
						t.Fatalf("unexpected extra arrival at %s: %s", id, extra)
					}
				}
			}

			// P2 is ready, but P1 has only supplied two equal publications.
			input("P2", "config", config)
			input("P1", "sendall", "early")
			input("P1", "unrelated", "ignored")
			input("P1", "sendall", "early")
			check()
			input("P1", "config", config)
			check("P1", "P2")

			input("P3", "config", config)
			if implementation == "emulated" {
				// The arrows to P3 must retain the two original source beads,
				// even though those inputs arrived before P1's config.
				history := parties["P1"].History("/base/broadcast")
				var indices []int
				for i, event := range history {
					if event.Kind == dissy.EventInput && event.MID == "sendall" {
						indices = append(indices, i)
					}
				}
				menu := scheduler.EmulatorDecisions()
				if len(menu) != 2 || len(indices) != 2 {
					t.Fatalf("two publications expected; menu %+v, input indices %v", menu, indices)
				}
				for i, decision := range menu {
					if decision.From.Party != "P1" || decision.To.Party != "P3" ||
						decision.InputIndex != indices[i] || decision.MID != util.ToID(i+1) {
						t.Fatalf("wrong source or publication number for entry %d: %+v", i, decision)
					}
				}
			}
			check("P3")
		})
	}
}
