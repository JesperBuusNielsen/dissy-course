package dissy

import (
	"errors"
	"slices"
	"testing"
)

// Inputs to this test service select its menu, so changes pass through the
// ordinary Party action boundary rather than mutating a live emulator by hand.
type menuApplication struct {
	Ports
	started Once
}

func (machine *menuApplication) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.Type("joint", "Joint")
		schedule.Input("joint", "config", true)
	}
	for {
		body, ok := machine.Inputs.Next("menu")
		if !ok {
			return
		}
		schedule.Input("joint", "menu", body)
	}
}

type menuEmulator struct {
	ready bool
	mode  string
}

func (machine *menuEmulator) GetMenu(view *EmulatorView) EmulatorMenu {
	for _, input := range view.NewInputs {
		if input.Endpoint.Party == "P2" && input.MID == "config" {
			machine.ready = true
		}
		if input.MID == "menu" {
			machine.mode = Unmar[string](input.Body)
		}
	}
	if machine.mode == "breakdown" {
		view.Breakdown("test assumption")
		return nil
	}
	if !machine.ready || machine.mode == "hidden" {
		return nil
	}
	decision := EmulatorDecision{ID: "delivery", Kind: DeliverFromTo,
		From:       Endpoint{SID: view.SID, Party: "P1"},
		To:         Endpoint{SID: view.SID, Party: "P2"},
		InputIndex: -1, MID: "msg", Body: Body("null"), Arbitrary: true}
	var menu EmulatorMenu
	if machine.mode == "fixed" {
		decision.Arbitrary = false
		decision.Body = Body(`{"value":1}`)
		menu.Require(decision, "P2")
	} else {
		menu.Offer(decision)
	}
	return menu
}

func (machine *menuEmulator) Activate(choice EmulatorChoice, schedule Schedules) {
	schedule["P2"].Output("msg", choice.Value)
	machine.mode = "hidden"
}

func menuTestParties(t *testing.T) ([]*Party, *Scheduler) {
	t.Helper()
	binding := NewEmulator(func() Emulator { return &menuEmulator{} })
	transport := NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	scheduler := NewScheduler()
	var parties []*Party
	for _, id := range []ID{"P1", "P2"} {
		library := NewLibrary()
		library.Register[menuApplication]("base")
		library.RegisterEmulator("Joint", binding)
		party := NewParty(id, library)
		party.SetTransport(transport)
		scheduler.Attach(party)
		testEmulatorStep(t, party)
		parties = append(parties, party)
	}
	return parties, scheduler
}

func setTestMenu(t *testing.T, party *Party, mode string) {
	t.Helper()
	if err := party.Input("menu", mode); err != nil {
		t.Fatal(err)
	}
	testEmulatorStep(t, party)
}

func TestEmulatorMenuReplacesChoicesAndRejectsChangedStaleActions(t *testing.T) {
	parties, scheduler := menuTestParties(t)
	original := testEmulatorDecision(t, scheduler, "P2")
	setTestMenu(t, parties[0], "unchanged")
	if got := testEmulatorDecision(t, scheduler, "P2"); got != original {
		t.Fatal("recomputed unchanged offer lost its identity")
	}
	setTestMenu(t, parties[0], "hidden")
	if len(scheduler.EmulatorDecisions()) != 0 {
		t.Fatal("omitted offer remained open")
	}
	if err := scheduler.Execute(original); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("withdrawn decision: %v", err)
	}
	setTestMenu(t, parties[0], "unchanged")
	if got := testEmulatorDecision(t, scheduler, "P2"); got != original {
		t.Fatal("identical reoffer needlessly changed identity")
	}
	setTestMenu(t, parties[0], "fixed")
	current := scheduler.EmulatorDecisions()[0]
	if len(current.OwedTo) == 0 || current.Arbitrary || current.Protocol != "Joint" {
		t.Fatalf("required fixed menu: %+v", current)
	}
	if err := scheduler.Execute(original); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("changed decision accepted stale click: %v", err)
	}
	action := testEmulatorDecision(t, scheduler, "P2")
	action.Value = `2`
	if err := scheduler.Execute(action); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("fixed decision accepted substitution: %v", err)
	}
	if parties[1].Failure() != nil {
		t.Fatal("invalid user selection failed the run")
	}
	action.Value = ""
	if err := scheduler.Execute(action); err != nil {
		t.Fatal(err)
	}
}

func TestEmulatorArbitraryChoiceKeepsOpaqueJSONAndSelectedTrace(t *testing.T) {
	for _, value := range []string{`1`, `null`, `{"x":[true,"value"]}`, `"hello"`, `not JSON`} {
		t.Run(value, func(t *testing.T) {
			parties, scheduler := menuTestParties(t)
			action := testEmulatorDecision(t, scheduler, "P2")
			action.Value = value
			if err := scheduler.Execute(action); err != nil {
				t.Fatal(err)
			}
			trace := scheduler.EmulatorDeliveries()
			want := value
			if value == "not JSON" {
				want = "null"
			}
			if len(trace) != 1 || string(trace[0].OutputBody) != want || string(trace[0].Decision.Body) != want {
				t.Fatalf("selection changed JSON body: %+v", trace)
			}
			if trace[0].Decision.InputIndex != -1 || len(parties[0].Outgoing()) != 0 {
				t.Fatal("virtual source invented a message")
			}
			if len(scheduler.EmulatorDecisions()) != 0 {
				t.Fatal("consumed offer remains selectable")
			}
		})
	}
}

func TestEmulatorValueAsZDiscardsPartialDecoding(t *testing.T) {
	choice := &EmulatorChoice{
		Value: Body(`{"A":7,"B":"wrong"}`),
	}
	type pair struct{ A, B int }
	if got := choice.ValueAsZ[pair](); got != (pair{}) {
		t.Fatalf("partial decoding escaped instead of zero: %+v", got)
	}
}

func TestOpaqueChoiceAllowsZeroOrSeveralOutputs(t *testing.T) {
	for _, count := range []int{0, 3} {
		selected := false
		probe := emulatorStreamProbe{
			getMenu: func(*EmulatorView) EmulatorMenu {
				if selected {
					return nil
				}
				return EmulatorMenu{{ID: "advance", OwedTo: []ID{"P1", "P2"}}}
			},
			selectChoice: func(choice EmulatorChoice, schedule Schedules) {
				selected = true
				for i, receiver := range []ID{"P2", "P1", "P2"}[:count] {
					schedule[receiver].Output("result", i)
				}
			},
		}
		p1, p2, scheduler := streamProbeParties(t, false, probe)
		testEmulatorStep(t, p1)
		testEmulatorStep(t, p2)
		action := scheduler.EmulatorDecisions()[0].Action()
		if err := scheduler.Execute(action); err != nil {
			t.Fatal(err)
		}
		outputs := scheduler.EmulatorDeliveries()
		if !selected || len(outputs) != count || len(scheduler.EmulatorDecisions()) != 0 {
			t.Fatalf("selected=%t, deliveries=%v", selected, outputs)
		}
		for i, output := range outputs {
			if output.Endpoint.Party != []ID{"P2", "P1", "P2"}[i] || Unmar[int](output.OutputBody) != i {
				t.Fatalf("output %d: %+v", i, output)
			}
		}
	}
}

func TestEmulatorScheduleRejectsActorEffects(t *testing.T) {
	generated := false
	probe := emulatorStreamProbe{
		getMenu: (&menuEmulator{}).GetMenu,
		selectChoice: func(_ EmulatorChoice, schedule Schedules) {
			schedule["P1"].Output("msg", 1)
			schedule["P2"].Choice("coin", func() int {
				generated = true
				return 0
			})
		},
	}
	_, receiver, scheduler := streamProbeParties(t, false, probe)
	testEmulatorStep(t, receiver)
	err := setupError(func() { _ = scheduler.Execute(testEmulatorDecision(t, scheduler, "P2")) })
	var violation Violation
	if !errors.As(err, &violation) || generated {
		t.Fatalf("emulator's actor Choice generated=%t, violation=%v", generated, err)
	}
	if testEmulatorOutputCount(receiver, "/base/joint") != 0 {
		t.Fatal("invalid activation committed its earlier output")
	}
}

func TestEmulatorBreakdownFreezesExecutionWithoutErasingTrace(t *testing.T) {
	parties, scheduler := menuTestParties(t)
	if err := scheduler.Execute(testEmulatorDecision(t, scheduler, "P2")); err != nil {
		t.Fatal(err)
	}
	// An unrelated Party is part of the same displayed execution.
	library := NewLibrary()
	library.Register[menuApplication]("base")
	other := NewParty("P3", library)
	other.SetTransport(parties[0].transport)
	scheduler.Attach(other)
	setTestMenu(t, parties[0], "breakdown")
	var cause *EmulatorBreakdown
	if !errors.As(parties[0].Failure(), &cause) || scheduler.Breakdown() == "" {
		t.Fatal("Breakdown lost its distinct cause")
	}
	if len(scheduler.Actions()) != 0 {
		t.Fatal("Breakdown left executable actions")
	}
	if err := scheduler.Execute(Action{Kind: ActionStep, Party: "P3", SID: "/base"}); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("unrelated Party progressed after Breakdown: %v", err)
	}
	if len(scheduler.EmulatorDeliveries()) != 1 || testEmulatorOutputCount(parties[1], "/base/joint") != 1 {
		t.Fatal("Breakdown erased the existing output trace")
	}
}

type breakdownMessageMachine struct {
	Ports
	started Once
}

func (machine *breakdownMessageMachine) Activate(schedule *Schedule) {
	if !machine.started.First() {
		return
	}
	if machine.Me() == "Q1" {
		schedule.Send("Q2", "pending", 1)
	} else {
		schedule.Listen("Q1", "pending")
	}
}

func TestEmulatorBreakdownPreventsAdmissionOfAnUnrelatedMessage(t *testing.T) {
	parties, scheduler := menuTestParties(t)
	transport := NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	var receiver *Party
	for _, id := range []ID{"Q2", "Q1"} {
		library := NewLibrary()
		library.Register[breakdownMessageMachine]("base")
		party := NewParty(id, library)
		party.SetTransport(transport)
		scheduler.Attach(party)
		testEmulatorStep(t, party)
		if id == "Q2" {
			receiver = party
		}
	}
	receive := Action{Kind: ActionReceive, Party: "Q2", SID: "/base",
		Message: MessageKey{SID: "/base", From: "Q1", To: "Q2", MID: "pending"}}
	if !slices.Contains(scheduler.Actions(), receive) {
		t.Fatal("expected a pending message eligible for admission")
	}
	if err := parties[0].Input("menu", "breakdown"); err != nil {
		t.Fatal(err)
	}
	if err := scheduler.Execute(Action{Kind: ActionStep, Party: "P1", SID: "/base"}); err != nil {
		t.Fatal(err)
	}
	if err := scheduler.Execute(receive); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("admission after Breakdown: %v", err)
	}
	if countEventKind(receiver.History("/base"), EventReceive) != 0 {
		t.Fatal("Breakdown admitted an unrelated message")
	}
}

func TestJointOutputWaitsForReplayingParty(t *testing.T) {
	selections := 0
	probe := emulatorStreamProbe{
		getMenu: func(view *EmulatorView) EmulatorMenu {
			if _, ready := view.Inputs["P2"].Get("config"); ready && selections == 0 {
				return EmulatorMenu{{ID: "publish"}}
			}
			return nil
		},
		selectChoice: func(_ EmulatorChoice, schedule Schedules) {
			selections++
			schedule["P2"].Output("msg", 1)
			schedule["P1"].Output("msg", 2)
			schedule["P2"].Output("msg", 3)
		},
	}
	p1, p2, scheduler := streamProbeParties(t, true, probe)
	for _, p := range []*Party{p1, p2} {
		testEmulatorStep(t, p)
		testEmulatorPersist(t, p)
	}
	action := scheduler.EmulatorDecisions()[0].Action()
	// Exercise the receiving boundary in isolation. Interactive and scripted
	// runs reject Crash when an emulator is registered.
	p2.domain.actions.Lock()
	err := p2.beginReplay()
	p2.domain.actions.Unlock()
	if err != nil || p2.Recovery() == nil {
		t.Fatalf("enter replay: %v", err)
	}
	if err := scheduler.Execute(action); err != nil {
		t.Fatal(err)
	}
	if got := scheduler.EmulatorDeliveries(); len(got) != 1 || got[0].Endpoint.Party != "P1" {
		t.Fatalf("while P2 replays, delivered %+v", got)
	}
	if err := scheduler.Execute(action); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("joint choice was still open: %v", err)
	}
	testEmulatorReplay(t, p2)
	for range 2 {
		p2.refreshEmulators()
	}
	history := p2.History("/base")
	var values []int
	for _, event := range history {
		if event.Kind == EventOutput && event.From.SID == "/base/joint" && event.MID == "msg" {
			values = append(values, Unmar[int](event.Body))
		}
	}
	if selections != 1 || !slices.Equal(values, []int{1, 3}) ||
		len(scheduler.EmulatorDeliveries()) != 3 || p2.Persisted().Frontiers[Endpoint{SID: "/base", Party: "P2"}] != len(history) {
		t.Fatalf("after recovery: %d selections, P2 values %v, trace %+v", selections, values, scheduler.EmulatorDeliveries())
	}
}

type typedEmulatorPort struct {
	Ports
	started Once
}

func (app *typedEmulatorPort) Activate(schedule *Schedule) {
	if app.started.First() {
		schedule.Type("joint", "Joint")
		if app.Me() == "P1" {
			schedule.Input("joint", "start", true)
		}
	}
}
func TestEmulatorCanOutputToTypedPortWithoutConfiguration(t *testing.T) {
	chosen := false
	binding := NewEmulator(func() Emulator {
		return emulatorStreamProbe{
			getMenu: func(view *EmulatorView) EmulatorMenu {
				if chosen {
					return nil
				}
				return EmulatorMenu{{ID: "independent"}}
			},
			selectChoice: func(_ EmulatorChoice, schedules Schedules) {
				chosen = true
				schedules["P2"].Output("msg", "hello")
			},
		}
	})
	transport := NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	scheduler := NewScheduler()
	setup := func(id ID) *Party {
		lib := NewLibrary()
		lib.Register[typedEmulatorPort]("base")
		lib.RegisterEmulator("Joint", binding)
		p := NewParty(id, lib)
		p.SetTransport(transport)
		scheduler.Attach(p)
		return p
	}
	p1, p2 := setup("P1"), setup("P2")
	testEmulatorStep(t, p1)
	if err := scheduler.Execute(scheduler.EmulatorDecisions()[0].Action()); err != nil {
		t.Fatal(err)
	}
	if p2.Emulated("/base/joint") {
		t.Fatal("output created an undeclared child")
	}
	testEmulatorStep(t, p2)
	if got := p2.History("/base/joint"); len(got) != 1 || got[0].Kind != EventOutput ||
		Unmar[string](got[0].Body) != "hello" {
		t.Fatalf("first event on P2's passive port: %+v", got)
	}
}

func TestDiagramCannotRedirectOrInvalidateChoice(t *testing.T) {
	selected := false
	probe := emulatorStreamProbe{
		getMenu: func(view *EmulatorView) EmulatorMenu {
			if selected {
				return nil
			}
			entry := EmulatorDecision{ID: "show", Body: Body("1")}
			if _, draw := view.Inputs["P2"].Get("config"); draw {
				p := Endpoint{Party: "P2", SID: view.SID}
				entry.Kind, entry.From, entry.To, entry.MID = DeliverFromTo, p, p, "annotation"
				entry.InputIndex = view.InputIndex("P2", "config")
			}
			return EmulatorMenu{entry}
		},
		selectChoice: func(choice EmulatorChoice, schedule Schedules) {
			selected = true
			schedule["P1"].Output("actual", choice.Value)
		},
	}
	p1, p2, scheduler := streamProbeParties(t, false, probe)
	testEmulatorStep(t, p1)
	before := scheduler.EmulatorDecisions()[0]
	testEmulatorStep(t, p2)
	after := scheduler.EmulatorDecisions()[0]
	if after.To.Party != "P2" || before.Action() != after.Action() {
		t.Fatalf("adding a diagram changed the choice: %+v -> %+v", before, after)
	}
	if err := scheduler.Execute(before.Action()); err != nil {
		t.Fatal(err)
	}
	deliveries := scheduler.EmulatorDeliveries()
	if len(deliveries) != 1 || deliveries[0].Endpoint.Party != "P1" || deliveries[0].OutputMID != "actual" ||
		testEmulatorOutputCount(p1, "/base/joint") != 1 || testEmulatorOutputCount(p2, "/base/joint") != 0 {
		t.Fatalf("diagram redirected output: %+v", deliveries)
	}
}

func TestRequirementRecipientsAreASetIndependentOfTheDiagram(t *testing.T) {
	var mode string
	chosen := false
	probe := emulatorStreamProbe{
		getMenu: func(view *EmulatorView) EmulatorMenu {
			if chosen {
				return nil
			}
			for value, ok := view.Inputs["P1"].NextAs[string]("menu"); ok; value, ok = view.Inputs["P1"].NextAs[string]("menu") {
				mode = value
			}
			entry := EmulatorDecision{ID: "report", Kind: DeliverFromTo,
				From: Endpoint{Party: "P2", SID: view.SID}, To: Endpoint{Party: "P1", SID: view.SID}, InputIndex: -1}
			var menu EmulatorMenu
			switch mode {
			case "reverse":
				menu.Require(entry, "P1", "P2")
			case "one":
				menu.Require(entry, "P2")
			default:
				menu.Require(entry, "P2", "P1", "P2")
			}
			return menu
		},
		selectChoice: func(_ EmulatorChoice, schedules Schedules) {
			chosen = true
			schedules["P2"].Output("msg", "done")
		},
	}
	p1, p2, scheduler := streamProbeParties(t, false, probe)
	testEmulatorStep(t, p1)
	testEmulatorStep(t, p2)
	initial := scheduler.EmulatorDecisions()[0]
	if !slices.Equal(initial.OwedTo, []ID{"P1", "P2"}) {
		t.Fatalf("requirement recipient set = %v", initial.OwedTo)
	}
	initial.OwedTo[0] = "changed"
	if !slices.Equal(scheduler.EmulatorDecisions()[0].OwedTo, []ID{"P1", "P2"}) {
		t.Fatal("reading the recipient list changed the run")
	}
	setTestMenu(t, p1, "reverse")
	if got := scheduler.EmulatorDecisions()[0].Action(); got != initial.Action() {
		t.Fatal("reordering the same recipients changed the selection")
	}
	setTestMenu(t, p1, "one")
	current := scheduler.EmulatorDecisions()[0]
	if !slices.Equal(current.OwedTo, []ID{"P2"}) || current.To.Party != "P1" {
		t.Fatalf("owed to %v, drawn to %s", current.OwedTo, current.To)
	}
	if err := scheduler.Execute(initial.Action()); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("accepted obsolete obligation: %v", err)
	}
	if err := scheduler.Execute(current.Action()); err != nil {
		t.Fatal(err)
	}
	if got := scheduler.EmulatorDeliveries(); len(got) != 1 || got[0].Endpoint.Party != "P2" {
		t.Fatalf("actual deliveries = %+v", got)
	}
}
