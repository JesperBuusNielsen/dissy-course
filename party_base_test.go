package dissy

import (
	"context"
	"slices"
	"strings"
	"testing"
)

type preparedBaseMachine struct {
	Ports
	activations int
}

func (machine *preparedBaseMachine) Activate(schedule *Schedule) {
	machine.activations++
	schedule.Output("result", true)
	schedule.Terminate()
}

func TestPartyLibraryPreparesBaseWithoutActivating(t *testing.T) {
	for _, constructor := range []bool{false, true} {
		name := "SetLibrary"
		if constructor {
			name = "NewParty"
		}
		t.Run(name, func(t *testing.T) {
			var machine *preparedBaseMachine
			library := NewLibrary()
			library.Register[schedulerSilentMachine]("Other")
			library.RegisterFactory("base", func() *preparedBaseMachine {
				machine = &preparedBaseMachine{}
				return machine
			})
			var party *Party
			if constructor {
				party = NewParty("P1", library)
			} else {
				party = NewParty("P1")
				if endpoints := party.Endpoints(); len(endpoints) != 0 {
					t.Fatalf("unconfigured Party has Actors: %v", endpoints)
				}
				party.SetLibrary(library)
			}
			root := Endpoint{SID: "/base", Party: "P1"}
			if endpoints := party.Endpoints(); !slices.Equal(endpoints, []Endpoint{root}) {
				t.Fatalf("prepared endpoints = %v, want %v", endpoints, []Endpoint{root})
			}
			if protocol, ok := party.Protocol(root.SID); !ok || protocol != "base" {
				t.Fatalf("base protocol = %q, %v", protocol, ok)
			}
			if machine == nil || machine.activations != 0 {
				t.Fatalf("library attachment should construct but not activate base: %+v", machine)
			}
			if _, ok := party.Get("result"); ok || party.Stepable(root.SID) {
				t.Fatal("unwired base exposed output or became stepable")
			}
			scheduler := NewFIFOScheduler()
			party.SetScheduler(scheduler)
			party.SetTransport(NewInMemoryTransport())
			if machine.activations != 0 || !party.Stepable(root.SID) {
				t.Fatal("wiring should enable the prepared base without activating it")
			}
			if acted, err := scheduler.Advance(); !acted || err != nil {
				t.Fatalf("first scheduler action = %v, %v", acted, err)
			}
			if result, ok := party.GetAs[bool]("result"); !ok || !result || machine.activations != 1 {
				t.Fatalf("base result = %v, %v after %d activations", result, ok, machine.activations)
			}
			if !party.Terminated(root.SID) {
				t.Fatal("base termination was not materialized")
			}
		})
	}
}

func TestPartyBaseCanBeSnapshottedBeforeActivationAndRestoredWithTLS(t *testing.T) {
	directory := t.TempDir()
	material := newTestTLSMaterial(t, "P1")
	library := NewLibrary()
	library.Register[preparedBaseMachine]("base")
	party, _ := preparedBaseQUICParty(t, library, directory, material)
	root := Endpoint{SID: "/base", Party: "P1"}
	cut, err := party.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if frontier, exists := cut.Frontiers[root]; !exists || frontier != 0 {
		t.Fatalf("unactivated base missing from durable cut: %+v", cut)
	}
	if _, ok := party.Get("result"); ok {
		t.Fatal("Snapshot activated the prepared base")
	}

	// Recovery uses exactly the same assembly path and Library. Its initially
	// prepared /base must be replaced by the validated recovered execution.
	restored, scheduler := preparedBaseQUICParty(t, library, directory, material)
	if restoredCut, err := restored.Restore(); err != nil || restoredCut.Generation != cut.Generation {
		t.Fatalf("restore unactivated base = %+v, %v", restoredCut, err)
	}
	if !restored.Stepable(root.SID) {
		t.Fatal("recovered unactivated base is not ready for its first action")
	}
	if _, ok := restored.Get("result"); ok {
		t.Fatal("recovery activated a base with no recorded activation")
	}
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if result, ok := restored.GetAs[bool]("result"); !ok || !result {
		t.Fatalf("recovered base result = %v, %v", result, ok)
	}
	completed, err := restored.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if completed.Generation <= cut.Generation || completed.Frontiers[root] == 0 {
		t.Fatalf("completed base did not advance durable cut: %+v", completed)
	}

	replayed, _ := preparedBaseQUICParty(t, library, directory, material)
	if _, err := replayed.Restore(); err != nil {
		t.Fatal(err)
	}
	if result, ok := replayed.GetAs[bool]("result"); !ok || !result {
		t.Fatalf("replayed result = %v, %v", result, ok)
	}
	if result, ok := replayed.NextAs[bool]("result"); !ok || !result {
		t.Fatalf("replayed output stream = %v, %v", result, ok)
	}
	if _, ok := replayed.Next("result"); ok {
		t.Fatal("automatic base preparation duplicated a replayed output")
	}
	if endpoints := replayed.Endpoints(); !slices.Equal(endpoints, []Endpoint{root}) || !replayed.Terminated(root.SID) {
		t.Fatalf("replayed base endpoints = %v, terminated=%v", endpoints, replayed.Terminated(root.SID))
	}
}

func preparedBaseQUICParty(t *testing.T, library *Library, directory string, material testTLSMaterial) (*Party, *Scheduler) {
	t.Helper()
	party := NewParty("P1", library)

	transport, err := NewQUICTransport(QUICConfig{
		Me:            "P1",
		ListenAddress: "127.0.0.1:0",
		Credentials:   TLSCredentials{Certificate: material.identities["P1"]},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = transport.Close() })
	party.SetTransport(transport)
	persist, err := NewPersist(directory)
	if err != nil {
		t.Fatal(err)
	}
	if err := party.SetPersist(persist); err != nil {
		t.Fatal(err)
	}
	scheduler := NewScheduler()
	party.SetScheduler(scheduler)
	return party, scheduler
}

func TestPartyBaseRejectsPersistAttachmentAfterActivation(t *testing.T) {
	library := NewLibrary()
	library.Register[preparedBaseMachine]("base")
	party := NewParty("P1", library)

	party.SetTransport(NewInMemoryTransport())
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	persist, err := NewPersist(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := party.SetPersist(persist); err == nil {
		t.Fatal("accepted persistence after the base application activated")
	}
	if result, ok := party.GetAs[bool]("result"); !ok || !result || party.Failure() != nil {
		t.Fatalf("rejected setup changed completed base: result=%v, %v, failure=%v", result, ok, party.Failure())
	}
}

func TestPartyRequiresBaseOnLibraryAttachment(t *testing.T) {
	for _, path := range []string{"NewParty", "SetLibrary"} {
		t.Run(path, func(t *testing.T) {
			library := NewLibrary()
			library.Register[preparedBaseMachine]("Other")
			party := NewParty("P1")
			err := setupError(func() {
				if path == "NewParty" {
					NewParty("P1", library)
				} else {
					party.SetLibrary(library)
				}
			})
			if err == nil || !strings.Contains(err.Error(), "base") {
				t.Fatalf("missing base: panic = %v, want an error naming base", err)
			}
			// A rejected library can still be completed and attached elsewhere.
			library.Register[preparedBaseMachine]("base")
			other := NewParty("P2", library)
			if endpoints := other.Endpoints(); !slices.Equal(endpoints, []Endpoint{{SID: "/base", Party: "P2"}}) {
				t.Fatalf("completed library started %v", endpoints)
			}
			if path == "SetLibrary" {
				if endpoints := party.Endpoints(); len(endpoints) != 0 {
					t.Fatalf("rejected library created actors: %v", endpoints)
				}
				replacement := NewLibrary()
				replacement.Register[preparedBaseMachine]("base")
				party.SetLibrary(replacement)
				if !party.Exists("/base") {
					t.Fatal("valid replacement did not prepare base")
				}
			}
		})
	}
}
