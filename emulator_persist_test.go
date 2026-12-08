package dissy

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The selected emulator's recipient also has an unrelated input, Send, Receive,
// and root Output awaiting persistence. Delivery must publish one complete cut.
type emulatorCutApplication struct {
	Ports
	phase int
}

func (machine *emulatorCutApplication) Activate(schedule *Schedule) {
	peer := ID("P2")
	if machine.Me() == "P2" {
		peer = "P1"
	}
	switch machine.phase {
	case 0:
		schedule.Type("selected", "First")
		schedule.Input("selected", "config", "ready")
		if machine.Me() == "P1" {
			schedule.Input("selected", "publish", "first")
		}
		schedule.Type("sibling", "Second")
		schedule.Input("sibling", "config", "ready")
		schedule.Listen(peer, "normal")
	case 1:
		if machine.Me() == "P2" {
			schedule.Input("sibling", "publish", "fresh")
			schedule.Output("unrelated", "root result")
		}
		schedule.Send(peer, "normal", "ordinary transport")
	}
	machine.phase++
}

func TestEmulatorDeliveryPersistsWholeCutAndRefreshesOtherServices(t *testing.T) {
	for _, sameBinding := range []bool{false, true} {
		name := "other binding"
		if sameBinding {
			name = "same binding, other SID"
		}
		t.Run(name, func(t *testing.T) {
			first := NewEmulator(func() Emulator { return &emulatorTestMachine{} })
			second := first
			if !sameBinding {
				second = NewEmulator(func() Emulator { return &emulatorTestMachine{} })
			}
			transport := NewInMemoryTransport()
			t.Cleanup(func() { _ = transport.Close() })
			scheduler := NewScheduler()
			var parties []*Party
			for _, id := range []ID{"P1", "P2"} {
				library := NewLibrary()
				library.Register[emulatorCutApplication]("base")
				library.RegisterEmulator("First", first)
				library.RegisterEmulator("Second", second)
				party := NewParty(id, library)
				party.SetTransport(transport)
				scheduler.Attach(party)
				persist, err := NewPersist(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				if err := party.SetPersist(persist); err != nil {
					t.Fatal(err)
				}
				testEmulatorStep(t, party)
				testEmulatorPersist(t, party)
				parties = append(parties, party)
			}
			sender, receiver := parties[0], parties[1]
			forward := MessageKey{SID: "/base", From: "P1", To: "P2", MID: "normal"}
			reverse := MessageKey{SID: "/base", From: "P2", To: "P1", MID: "normal"}
			testEmulatorStep(t, sender)
			testEmulatorPersist(t, sender)
			if err := receiver.Receive(forward); err != nil {
				t.Fatal(err)
			}
			testEmulatorStep(t, receiver)
			if !slices.Contains(sender.Unacknowledged(), forward) {
				t.Fatal("volatile Receive was acknowledged before emulator delivery")
			}
			if len(sender.Incoming()) != 0 {
				t.Fatal("volatile Send escaped before emulator delivery")
			}
			for _, decision := range scheduler.EmulatorDecisions() {
				if decision.From.SID == "/base/sibling" {
					t.Fatal("volatile sibling input reached its emulator")
				}
			}
			previous := receiver.Persisted().Generation
			if err := scheduler.Execute(testEmulatorDecision(t, scheduler, "P2")); err != nil {
				t.Fatal(err)
			}
			cut := receiver.Persisted()
			if cut.Generation <= previous {
				t.Fatal("emulator output did not publish a new cut")
			}
			for _, endpoint := range receiver.Endpoints() {
				if cut.Frontiers[endpoint] != len(receiver.History(endpoint.SID)) {
					t.Fatalf("incomplete cut at %s", endpoint)
				}
			}
			count := 0
			for _, decision := range scheduler.EmulatorDecisions() {
				if decision.From.SID == "/base/sibling" {
					count++
				}
			}
			if count != 2 {
				t.Fatalf("newly durable sibling input was not fed before Execute returned: %d decisions", count)
			}
			if slices.Contains(sender.Unacknowledged(), forward) {
				t.Fatal("eager snapshot skipped ordinary Receive acknowledgements")
			}
			if incoming := sender.Incoming(); len(incoming) != 1 || incoming[0].messageKey() != reverse {
				t.Fatalf("eager snapshot did not release ordinary Send: %v", incoming)
			}
			if value, ok := receiver.GetAs[string]("unrelated"); !ok || value != "root result" {
				t.Fatal("complete cut lost unrelated root output")
			}
			if testEmulatorOutputCount(receiver, "/base/selected") != 1 {
				t.Fatal("expected one selected emulator output")
			}
		})
	}
}

func TestEmulatorDeliverySnapshotFailureIsTerminal(t *testing.T) {
	parties, scheduler, selected := emulatorTestParties(t, true, false)
	for _, party := range parties {
		testEmulatorStep(t, party)
		testEmulatorPersist(t, party)
	}
	receiver := parties[1]
	action := testEmulatorDecision(t, scheduler, "P2")
	before := receiver.Persisted()
	// A regular file cannot be used as a snapshot directory. This induces a
	// deterministic disk failure without relying on filesystem permissions.
	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocked, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	receiver.persist.store.directory = blocked
	if err := scheduler.Execute(action); err == nil {
		t.Fatal("delivery hid its persistence failure")
	}
	if len(*selected) != 1 {
		t.Fatal("test did not reach the selected emulator activation")
	}
	if receiver.Failure() == nil {
		t.Fatal("failed persistence left recipient operational")
	}
	if after := receiver.Persisted(); after.Generation != before.Generation || !equalFrontiers(after.Frontiers, before.Frontiers) {
		t.Fatal("failed snapshot released durability")
	}
	if len(scheduler.EmulatorDecisions()) != 0 {
		t.Fatal("failed joint execution still offers choices")
	}
	if err := receiver.Step("/base"); err == nil {
		t.Fatal("parent ran after emulator output could not be persisted")
	}
	if err := scheduler.Execute(action); err == nil {
		t.Fatal("failed selected activation was retried")
	}
	if len(*selected) != 1 {
		t.Fatal("failure reactivated the emulator")
	}
}
