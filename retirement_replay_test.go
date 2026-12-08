package dissy

import (
	"errors"
	"testing"
)

type retirementReplayParent struct {
	Ports
	phase int
}

func (machine *retirementReplayParent) Activate(schedule *Schedule) {
	switch machine.phase {
	case 0:
		schedule.Type("child", "RetirementReplayChild")
		schedule.Input("child", "start", true)
	case 1:
		value, available := machine.Outputs.GetAs[int]("child", "result")
		if !available {
			return
		}
		schedule.Retire("child")
		schedule.Output("result", value)
	case 2:
		// Later local I/O is recorded but cannot restart a retired child.
		schedule.Input("child", "late", 99)
		schedule.Output("after", true)
	}
	machine.phase++
}

type retirementReplayChild struct {
	Ports
	started     Once
	activations *int
	choices     *int
}

func (machine *retirementReplayChild) Activate(schedule *Schedule) {
	*machine.activations++
	if !machine.started.First() {
		return
	}
	value := schedule.Choice("value", func() int { *machine.choices++; return 13 })
	schedule.Type("leaf", "RetirementReplayLeaf")
	schedule.Input("leaf", "start", true)
	schedule.Send("P2", "childMessage", value)
	schedule.Listen("P2", "childReply")
	schedule.Output("result", value)
}

type retirementReplayLeaf struct {
	Ports
	started     Once
	activations *int
}

func (machine *retirementReplayLeaf) Activate(schedule *Schedule) {
	*machine.activations++
	if machine.started.First() {
		schedule.Send("P2", "leafMessage", "hello")
		schedule.Listen("P2", "leafReply")
	}
}

func retirementReplayLibrary(childActivations, leafActivations, choices *int) *Library {
	library := NewLibrary()
	library.Register[retirementReplayParent]("base")
	library.RegisterFactory("RetirementReplayChild", func() *retirementReplayChild {
		return &retirementReplayChild{activations: childActivations, choices: choices}
	})
	library.RegisterFactory("RetirementReplayLeaf", func() *retirementReplayLeaf {
		return &retirementReplayLeaf{activations: leafActivations}
	})
	return library
}

func retirementReplayParty(t *testing.T, directory string, library *Library) *Party {
	t.Helper()
	party := NewParty("P1", library)
	party.SetTransport(NewInMemoryTransport())
	persist, err := NewPersist(directory)
	if err != nil {
		t.Fatal(err)
	}
	if err := party.SetPersist(persist); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := persist.Close(); err != nil {
			t.Error(err)
		}
	})
	return party
}

func retirementReplayStep(t *testing.T, party *Party, sid SID) {
	t.Helper()
	if err := party.Step(sid); err != nil {
		t.Fatal(err)
	}
}

func retirementReplaySnapshot(t *testing.T, party *Party) {
	t.Helper()
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
}

func TestDurableRetirementKeepsHistoryButDoesNotResumeSubtreeTraffic(t *testing.T) {
	for _, incremental := range []bool{true, false} {
		name := "Restore"
		if incremental {
			name = "CrashReplay"
		}
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			childActivations, leafActivations, choices := 0, 0, 0
			library := retirementReplayLibrary(&childActivations, &leafActivations, &choices)
			party := retirementReplayParty(t, directory, library)
			for _, sid := range []SID{"/base", "/base/child", "/base/child/leaf"} {
				retirementReplayStep(t, party, sid)
			}
			retirementReplaySnapshot(t, party)
			if len(party.Unacknowledged()) != 2 {
				t.Fatal("fixture did not create the two durable outgoing obligations")
			}
			retirementReplayStep(t, party, "/base")
			retirementReplayStep(t, party, "/base")
			retirementReplaySnapshot(t, party)
			histories := make(map[SID][]Event)
			for _, endpoint := range party.Endpoints() {
				histories[endpoint.SID] = party.History(endpoint.SID)
			}

			if incremental {
				if err := party.Crash(); err != nil {
					t.Fatal(err)
				}
				if party.Recovery() == nil {
					t.Fatal("durable retired history was not offered for reconstruction")
				}
				// This check precedes every replayed activation, including the
				// parent's Retire: saved retirement already gates old sends.
				if len(party.Unacknowledged()) != 0 || len(party.Outgoing()) != 0 {
					t.Fatal("retired sends resumed while Actors were still replaying")
				}
				finishIncrementalReplay(t, party)
			} else {
				if err := party.persist.Close(); err != nil {
					t.Fatal(err)
				}
				party = retirementReplayParty(t, directory, library)
				if _, err := party.Restore(); err != nil {
					t.Fatal(err)
				}
			}
			if childActivations != 2 || leafActivations != 2 || choices != 1 {
				t.Fatalf("retired replay: child=%d leaf=%d Choice generator=%d, want 2,2,1", childActivations, leafActivations, choices)
			}
			for sid, expected := range histories {
				if !eventsEqual(party.History(sid), expected) {
					t.Fatalf("retained history changed at %s", sid)
				}
			}
			for _, sid := range []SID{"/base/child", "/base/child/leaf"} {
				if !party.Retired(sid) || party.Stepable(sid) {
					t.Fatalf("recovery reactivated retired Actor %s", sid)
				}
				if err := party.Step(sid); !errors.Is(err, ErrActionUnavailable) {
					t.Fatalf("stepping retired %s returned %v", sid, err)
				}
			}
			if len(party.Unacknowledged()) != 0 || len(party.OpenListens()) != 0 {
				t.Fatal("recovery reinstated retired transport state")
			}
			if value, ok := party.GetAs[int]("result"); !ok || value != 13 {
				t.Fatal("surviving parent did not recover its recorded child output")
			}
		})
	}
}

func TestVolatileRetirementDisappearsOnCrash(t *testing.T) {
	childActivations, leafActivations, choices := 0, 0, 0
	party := retirementReplayParty(t, t.TempDir(), retirementReplayLibrary(&childActivations, &leafActivations, &choices))
	for _, sid := range []SID{"/base", "/base/child", "/base/child/leaf"} {
		retirementReplayStep(t, party, sid)
	}
	retirementReplaySnapshot(t, party)
	retirementReplayStep(t, party, "/base")
	if !party.Retired("/base/child/leaf") {
		t.Fatal("live retirement did not cover descendants")
	}
	if len(party.Unacknowledged()) != 2 {
		t.Fatal("volatile retirement released send obligations before persistence")
	}
	if err := party.Crash(); err != nil {
		t.Fatal(err)
	}
	if party.Retired("/base/child") || party.Retired("/base/child/leaf") {
		t.Fatal("volatile retirement survived rollback")
	}
	if len(party.Unacknowledged()) != 2 {
		t.Fatal("rollback did not restore pre-retirement send obligations")
	}
	finishIncrementalReplay(t, party)
	if !party.Stepable("/base/child") || !party.Stepable("/base/child/leaf") {
		t.Fatal("pre-retirement actors did not become executable again")
	}
	if _, available := party.Get("result"); available {
		t.Fatal("volatile parent output survived rollback")
	}
	retirementReplayStep(t, party, "/base")
	retirementReplaySnapshot(t, party)
	if !party.Retired("/base/child") || len(party.Unacknowledged()) != 0 {
		t.Fatal("replayed parent could not durably retire its subtree again")
	}
}
