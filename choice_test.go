package dissy

import "testing"

const (
	choiceCID ID = "coin"
	choiceMID ID = "chosen"
)

type choiceValue struct {
	Number int `json:"number"`
	Hidden int `json:"-"`
}

type choiceMachine struct {
	Ports
	started  Once
	generate func() choiceValue
	Chosen   choiceValue
	reverse  bool
}

func (machine *choiceMachine) Activate(schedule *Schedule) {
	if !machine.started.First() {
		return
	}
	if machine.reverse {
		schedule.ListenAs[choiceValue](machine.Me(), choiceMID)
		schedule.Send(machine.Me(), choiceMID, choiceValue{Number: 7})
		machine.Chosen = schedule.Choice(choiceCID, machine.generate)
		return
	}
	machine.Chosen = schedule.Choice(choiceCID, machine.generate)
	schedule.ListenAs[choiceValue](machine.Me(), choiceMID)
	schedule.Send(machine.Me(), choiceMID, machine.Chosen)
}

func TestChoiceJournalsCanonicalValueAndReplayDoesNotGenerate(t *testing.T) {
	directory := t.TempDir()
	generated := 0
	generate := func() choiceValue {
		generated++
		return choiceValue{Number: 7, Hidden: 99}
	}
	world, endpoint := worldWithChoiceMachine(t, directory, func() StateMachine { return &choiceMachine{generate: generate} })
	machine := world.actor(endpoint).stateMachine.(*choiceMachine)
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}
	if generated != 1 {
		t.Fatalf("generator calls = %d, want 1", generated)
	}
	if machine.Chosen != (choiceValue{Number: 7}) {
		t.Fatalf("first execution observed %+v, want JSON-round-tripped value", machine.Chosen)
	}
	history := world.History(endpoint)
	assertChoiceHistory(t, history)
	mustSnapshotForTest(t, world)

	replayCalls := 0
	replayGenerator := func() choiceValue {
		replayCalls++
		return choiceValue{Number: 999, Hidden: 999}
	}
	restored, _ := worldWithChoiceMachine(t, directory, func() StateMachine { return &choiceMachine{generate: replayGenerator} })
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	if replayCalls != 0 {
		t.Fatalf("replay called the generator %d times", replayCalls)
	}
	restoredMachine := restored.actor(endpoint).stateMachine.(*choiceMachine)
	if restoredMachine.Chosen != (choiceValue{Number: 7}) {
		t.Fatalf("replay observed %+v, want recorded value", restoredMachine.Chosen)
	}
	if !eventsEqual(restored.History(endpoint), history) {
		t.Fatalf("replayed history differs: %+v", restored.History(endpoint))
	}
}

type choiceOnlyMachine struct {
	Ports
	Value int
}

func (machine *choiceOnlyMachine) Activate(schedule *Schedule) {
	machine.Value = schedule.Choice(choiceCID, func() int { return 4 })
}

func TestChoiceIsARecordButNotAnEffect(t *testing.T) {
	world, endpoint := worldWithChoiceMachine(t, "", func() StateMachine { return &choiceOnlyMachine{} })
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}
	if world.Stepable(endpoint) {
		t.Fatal("an activation containing only Choice remained stepable")
	}
	history := world.History(endpoint)
	if len(history) != 2 || history[0].Kind != EventActivate || history[1].Kind != EventChoice {
		t.Fatalf("choice-only history = %+v", history)
	}
}

type duplicateChoiceMachine struct{ Ports }

func (*duplicateChoiceMachine) Activate(schedule *Schedule) {
	_ = schedule.Choice(choiceCID, func() bool { return false })
	_ = schedule.Choice(choiceCID, func() bool { return true })
}

func TestChoiceIDIsUniqueWithinAnActivation(t *testing.T) {
	world, endpoint := worldWithChoiceMachine(t, "", func() StateMachine { return &duplicateChoiceMachine{} })
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate choice ID did not panic")
		}
		if world.Failure() == nil {
			t.Fatal("duplicate choice ID did not fail the World")
		}
		if history := world.History(endpoint); len(history) != 0 {
			t.Fatalf("failed activation committed partial choice history: %+v", history)
		}
	}()
	_ = world.Step(endpoint)
}

type repeatedChoiceMachine struct {
	Ports
	activations int
}

func (machine *repeatedChoiceMachine) Activate(schedule *Schedule) {
	machine.activations++
	_ = schedule.Choice(choiceCID, func() int { return machine.activations })
	if machine.activations == 1 {
		schedule.ListenAs[string]("party2", "wake")
	}
}

func TestChoiceIDMayBeReusedInALaterActivation(t *testing.T) {
	world, endpoint := worldWithChoiceMachine(t, "", func() StateMachine { return &repeatedChoiceMachine{} })
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}
	if got := countEventKind(world.History(endpoint), EventChoice); got != 2 {
		t.Fatalf("choice records = %d, want 2", got)
	}
}

func TestReplayRejectsChoiceReorderedWithAnEffect(t *testing.T) {
	directory := t.TempDir()
	generate := func() choiceValue { return choiceValue{Number: 7} }
	world, endpoint := worldWithChoiceMachine(t, directory, func() StateMachine { return &choiceMachine{generate: generate} })
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}
	mustSnapshotForTest(t, world)

	restored, _ := worldWithChoiceMachine(t, directory, func() StateMachine {
		return &choiceMachine{generate: generate, reverse: true}
	})
	if _, err := restored.Restore(); err == nil {
		t.Fatal("replay accepted Choice reordered with Send")
	}
	if restored.Failure() == nil {
		t.Fatal("choice replay mismatch did not fail the World")
	}
}

type noChoiceMachine struct{ Ports }

func (*noChoiceMachine) Activate(*Schedule) {}

func TestReplayRejectsMissingChoice(t *testing.T) {
	directory := t.TempDir()
	world, endpoint := worldWithChoiceMachine(t, directory, func() StateMachine { return &choiceOnlyMachine{} })
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}
	mustSnapshotForTest(t, world)

	restored, _ := worldWithChoiceMachine(t, directory, func() StateMachine { return &noChoiceMachine{} })
	if _, err := restored.Restore(); err == nil {
		t.Fatal("replay accepted a missing Choice call")
	}
	if restored.Failure() == nil {
		t.Fatal("missing Choice did not fail the World")
	}
}

type stringChoiceMachine struct{ Ports }

func (*stringChoiceMachine) Activate(schedule *Schedule) {
	_ = schedule.Choice(choiceCID, func() string { return "four" })
}

func TestReplayRejectsUndecodableChoiceValue(t *testing.T) {
	directory := t.TempDir()
	world, endpoint := worldWithChoiceMachine(t, directory, func() StateMachine { return &choiceOnlyMachine{} })
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}
	mustSnapshotForTest(t, world)

	restored, _ := worldWithChoiceMachine(t, directory, func() StateMachine { return &stringChoiceMachine{} })
	if _, err := restored.Restore(); err == nil {
		t.Fatal("replay decoded a numeric Choice value as a string")
	}
	if restored.Failure() == nil {
		t.Fatal("undecodable Choice value did not fail the World")
	}
}

func assertChoiceHistory(t *testing.T, history []Event) {
	t.Helper()
	want := []EventKind{EventActivate, EventChoice, EventListen, EventSend, EventReceive}
	if len(history) != len(want) {
		t.Fatalf("history length = %d, want %d: %+v", len(history), len(want), history)
	}
	for index, kind := range want {
		if history[index].Kind != kind {
			t.Fatalf("history[%d] kind = %q, want %q", index, history[index].Kind, kind)
		}
	}
	choice := history[1]
	if choice.CID != choiceCID || choice.From != choice.To || choice.From.Party != networkParty1 ||
		decodeBody[choiceValue](choice.Body) != (choiceValue{Number: 7}) {
		t.Fatalf("choice record = %+v", choice)
	}
}

func worldWithChoiceMachine(t *testing.T, directory string, factory Factory) (*TestParties, Endpoint) {
	t.Helper()
	world := NewTestParties()
	if directory != "" {
		world = NewTestParties(withFixtureStorage(directory))
	}
	library := NewLibrary()
	library.RegisterFactory("base", factory)
	if err := world.AddParty(networkParty1, library); err != nil {
		t.Fatal(err)
	}
	return world, Endpoint{SID: BaseSID, Party: networkParty1}
}
