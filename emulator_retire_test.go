package dissy

import (
	"testing"
)

type retireEmulatorApplication struct {
	Ports
	started         Once
	retired         bool
	terminateParent bool
	lateInput       bool
}

func (machine *retireEmulatorApplication) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.Type("joint", "Joint")
		schedule.Input("joint", "config", "ready")
		if machine.Me() == "P1" {
			schedule.Input("joint", "publish", "first")
			schedule.Input("joint", "publish", "second")
		} else if machine.terminateParent {
			schedule.Terminate()
		}
		return
	}
	if machine.Me() == "P2" && !machine.retired {
		schedule.Retire("joint")
		machine.retired = true
		if machine.lateInput {
			schedule.Input("joint", "publish", "after retirement")
		}
	}
}

func retireEmulatorParties(t *testing.T, persistent, terminateParent, lateInput bool) ([]*Party, *Scheduler) {
	t.Helper()
	binding := NewEmulator(func() Emulator { return &emulatorTestMachine{} })
	transport := NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	scheduler := NewFIFOScheduler()
	var parties []*Party
	for _, id := range []ID{"P1", "P2"} {
		library := NewLibrary()
		library.RegisterFactory("base", func() *retireEmulatorApplication {
			return &retireEmulatorApplication{terminateParent: terminateParent, lateInput: lateInput}
		})
		library.RegisterEmulator("Joint", binding)
		party := NewParty(id, library)
		party.SetTransport(transport)
		scheduler.Attach(party)
		if persistent {
			persist, err := NewPersist(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := party.SetPersist(persist); err != nil {
				t.Fatal(err)
			}
		}
		testEmulatorStep(t, party)
		if persistent {
			testEmulatorPersist(t, party)
		}
		parties = append(parties, party)
	}
	return parties, scheduler
}

func TestEmulatorRetirementOnlyWithdrawsLocalOutputs(t *testing.T) {
	parties, scheduler := retireEmulatorParties(t, false, false, true)
	if err := scheduler.Execute(testEmulatorDecision(t, scheduler, "P2")); err != nil {
		t.Fatal(err)
	}
	// This test emulator keeps offering the entry. Retirement concerns outputs
	// at the local port, not the scheduler's right to select an opaque choice.
	choice := testEmulatorDecision(t, scheduler, "P2")
	testEmulatorStep(t, parties[1])
	if err := scheduler.Execute(choice); err != nil {
		t.Fatal(err)
	}
	if !parties[1].Retired("/base/joint") || testEmulatorOutputCount(parties[1], "/base/joint") != 1 {
		t.Fatal("retirement should retain the earlier output and suppress the later output")
	}
	// Inputs still reach the joint machine. This includes a publication from
	// the retired local endpoint, but only the other recipient can receive it.
	for range 3 {
		if err := scheduler.Execute(testEmulatorDecision(t, scheduler, "P1")); err != nil {
			t.Fatal(err)
		}
	}
	if testEmulatorOutputCount(parties[0], "/base/joint") != 3 {
		t.Fatal("retiring P2 stopped the joint session's work for P1")
	}
}

func TestEmulatorOutputToTerminatedParentRemainsLegal(t *testing.T) {
	parties, scheduler := retireEmulatorParties(t, false, true, false)
	for range 2 {
		if err := scheduler.Execute(testEmulatorDecision(t, scheduler, "P2")); err != nil {
			t.Fatal(err)
		}
	}
	parent := parties[1]
	if !parent.Terminated("/base") || parent.Stepable("/base") || parent.Failure() != nil {
		t.Fatal("child output revived or failed its terminated parent")
	}
	if testEmulatorOutputCount(parent, "/base/joint") != 2 {
		t.Fatal("terminated parent suppressed its live child's outputs")
	}
	count := 0
	for _, event := range parent.History("/base") {
		if event.Kind == EventOutput && event.From.SID == "/base/joint" {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("terminated parent recorded %d child outputs, want 2", count)
	}
}
