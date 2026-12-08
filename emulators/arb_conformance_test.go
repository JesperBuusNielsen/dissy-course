package emulators

import (
	"slices"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
)

// Use the same caller and input commands as the ARB tests, with the concrete
// protocol at honest parties and a manually controlled corrupt sender.
func startConcreteBracha(t *testing.T) *arbRun {
	t.Helper()
	transport := dissy.NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	run := &arbRun{parties: make(map[dissy.ID]*dissy.Party), scheduler: dissy.NewFIFOScheduler()}
	for _, id := range arbParties() {
		library := dissy.NewLibrary()
		registerARBDriver(library)
		if id == "P1" {
			library.RegisterFactory("Bracha4", dissy.NewManualStateMachine)
		} else {
			library.Register[bracha.Bracha4]()
		}
		party := dissy.NewParty(id)
		party.SetCorrupted(id == "P1")
		party.SetLibrary(library)
		party.SetTransport(transport)
		run.scheduler.Attach(party)
		run.parties[id] = party
	}
	return run
}

func TestARBMatchesBracha4WithOneHonestCallerStillUnconfigured(t *testing.T) {
	const sid dissy.SID = "/base/arb"
	const blue = `"blue"`
	real := startConcreteBracha(t)
	ideal := startARB(t, arbParties(), registerARBDriver, newARB, "P1")
	for _, run := range []*arbRun{real, ideal} {
		run.configure(t, "P1", "P2", "P3")
	}
	drainReal := func() {
		t.Helper()
		if err := real.scheduler.RunUntilIdle(); err != nil {
			t.Fatal(err)
		}
	}
	send := func(to, mid dissy.ID) {
		t.Helper()
		if err := real.parties["P1"].Instruct(sid, dissy.SendInstruction{To: to, MID: mid, Body: "blue"}); err != nil {
			t.Fatal(err)
		}
		drainReal()
	}
	checkOutputs := func(recipients ...dissy.ID) {
		t.Helper()
		for _, run := range []*arbRun{real, ideal} {
			for _, id := range []dissy.ID{"P2", "P3", "P4"} {
				var got []string
				for _, event := range run.parties[id].History("/base") {
					if event.Kind == dissy.EventOutput && event.From.SID == sid && event.MID == "msg" {
						got = append(got, string(event.Body))
					}
				}
				var want []string
				if slices.Contains(recipients, id) {
					want = []string{blue}
				}
				if !slices.Equal(got, want) {
					t.Fatalf("caller %s received %v, want %v", id, got, want)
				}
			}
		}
	}

	// Both honest callers send READY. Only P3 gets the third READY, from P1.
	drainReal()
	for _, mid := range []dissy.ID{"msg", "echo"} {
		send("P2", mid)
		send("P3", mid)
	}
	send("P3", "ready")
	ideal.deliver(t, "P3", blue)
	checkOutputs("P3")
	if actions := real.scheduler.Actions(); len(actions) != 0 {
		t.Fatalf("concrete work remains at the claimed stall: %v", actions)
	}
	menu := ideal.scheduler.EmulatorDecisions()
	if len(menu) != 1 || menu[0].ID != "P2" || menu[0].Arbitrary || string(menu[0].Body) != blue || len(menu[0].OwedTo) != 0 {
		t.Fatalf("want a fixed, optional delivery of blue to P2: %+v", menu)
	}

	// Once configured, P4 receives the two honest READYs and relays blue.
	// The corrupt sender takes no further action.
	real.configure(t, "P4")
	ideal.configure(t, "P4")
	menu = ideal.scheduler.EmulatorDecisions()
	if len(menu) != 2 {
		t.Fatalf("want outstanding requirements for P2 and P4: %+v", menu)
	}
	for _, choice := range menu {
		to := dissy.ID(choice.ID)
		if (to != "P2" && to != "P4") || !slices.Equal(choice.OwedTo, []dissy.ID{to}) || choice.Arbitrary || string(choice.Body) != blue {
			t.Fatalf("want a requirement to deliver the fixed blue: %+v", choice)
		}
	}
	drainReal()
	ideal.deliver(t, "P2", "")
	ideal.deliver(t, "P4", "")
	checkOutputs("P2", "P3", "P4")
}
