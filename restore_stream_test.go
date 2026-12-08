package dissy

import "testing"

func TestSurvivingParentReplaysFromItsOwnRecordedChildOutputs(t *testing.T) {
	childActivations, leafActivations, choices := 0, 0, 0
	party := NewParty("P1", retirementReplayLibrary(&childActivations, &leafActivations, &choices))
	party.SetTransport(NewInMemoryTransport())
	for _, sid := range []SID{"/base", "/base/child", "/base", "/base"} {
		retirementReplayStep(t, party, sid)
	}
	history := party.History("/base")

	library := NewLibrary()
	library.Register[retirementReplayParent]("base")
	library.RegisterFactory("RetirementReplayChild", func() *retirementReplayChild {
		t.Fatal("parent replay constructed its retired child")
		return nil
	})
	parent, err := newActorRuntime(Endpoint{SID: "/base", Party: "P1"}, "base", library)
	if err != nil {
		t.Fatal(err)
	}
	parent.stepable = true
	// This tests the surviving Actor alone. Full Restore still retains and
	// replays all saved histories; skipping retired histories is not enabled.
	if err := replayActor(parent, history, TransportInMemory, newTransportState()); err != nil {
		t.Fatal(err)
	}
	if !eventsEqual(parent.history, history) {
		t.Fatal("parent replay did not reproduce its retained history")
	}
	values := parent.rootOutputs.values["result"]
	if len(values) != 1 || Unmar[int](values[0].body) != 13 {
		t.Fatal("parent could not recover the child result from its own ingress")
	}
	if childActivations != 1 || choices != 1 {
		t.Fatal("parent replay reran the child or regenerated its choice")
	}
}
