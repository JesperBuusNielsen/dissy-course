package dissy_test

import (
	"slices"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

type instructedReceiver struct {
	dissy.Ports
	listened dissy.Once
}

func (machine *instructedReceiver) Activate(schedule *dissy.Schedule) {
	if machine.listened.First() {
		schedule.ListenAs[string]("P3", "ready")
	}
}

func TestManualStateMachineRecordsInstructionAndUsesOrdinarySendPath(t *testing.T) {
	world := dissy.NewTestParties()
	receiverLibrary := dissy.NewLibrary()
	receiverLibrary.Register[instructedReceiver]("base")
	if err := world.AddParty("P1", receiverLibrary); err != nil {
		t.Fatal(err)
	}
	manualLibrary := dissy.NewLibrary()
	manualLibrary.RegisterFactory("base", dissy.NewManualStateMachine)
	if _, err := world.AddConfiguredParty(dissy.PartyConfig{
		Me:        "P3",
		Transport: dissy.TransportInMemory,
		Corrupted: true,
	}, manualLibrary, nil); err != nil {
		t.Fatal(err)
	}

	receiver := dissy.Endpoint{Party: "P1", SID: dissy.BaseSID}
	manual := dissy.Endpoint{Party: "P3", SID: dissy.BaseSID}
	if !world.Controlled(manual) || !world.Corrupted("P3") || world.Controlled(receiver) || world.Corrupted("P1") {
		t.Fatal("static corruption or manual-control status is incorrect")
	}

	mustStep(t, world, receiver)
	mustStep(t, world, receiver)

	instruction := dissy.SendInstruction{To: "P1", MID: "ready", Body: "hello"}
	if err := world.Instruct(manual, instruction); err != nil {
		t.Fatal(err)
	}
	if err := world.Instruct(manual, instruction); err == nil {
		t.Fatal("a second pending instruction was accepted")
	}
	if !world.Stepable(manual) {
		t.Fatal("instruction did not make the manual Actor stepable")
	}

	mustStep(t, world, manual)
	wantKinds := []dissy.EventKind{dissy.EventInstruction, dissy.EventActivate, dissy.EventSend}
	history := world.History(manual)
	if got := eventKinds(history); !slices.Equal(got, wantKinds) {
		t.Fatalf("manual history kinds = %v, want %v", got, wantKinds)
	}
	if got := history[0]; got.From != manual || got.To != receiver || got.MID != "ready" || bodyAs[string](t, got.Body) != "hello" {
		t.Fatalf("recorded instruction = %+v", got)
	}
	key := dissy.MessageKey{SID: manual.SID, From: "P3", To: "P1", MID: "ready"}
	if got := world.Deliverable(); len(got) != 1 || got[0] != key {
		t.Fatalf("manual send deliverable = %v, want %v", got, key)
	}

	if err := world.Deliver(key); err != nil {
		t.Fatal(err)
	}
	mustStep(t, world, receiver)

	if err := world.Instruct(receiver, instruction); err == nil {
		t.Fatal("instruction to an honest party was accepted")
	}
}

func eventKinds(events []dissy.Event) []dissy.EventKind {
	kinds := make([]dissy.EventKind, len(events))
	for index, event := range events {
		kinds[index] = event.Kind
	}
	return kinds
}
