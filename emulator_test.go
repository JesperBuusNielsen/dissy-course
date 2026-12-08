package dissy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
)

type emulatorTestApplication struct {
	Ports
	phase    int
	sender   bool
	second   bool
	sessions []ID
}

func (machine *emulatorTestApplication) Activate(schedule *Schedule) {
	if machine.phase == 0 {
		for _, sid := range machine.sessions {
			schedule.Type(sid, "Joint")
			schedule.Input(sid, "config", "ready")
			if machine.sender {
				schedule.Input(sid, "publish", "first")
			}
		}
	} else if machine.phase == 1 && machine.sender && machine.second {
		for _, sid := range machine.sessions {
			schedule.Input(sid, "publish", "second")
		}
	}
	machine.phase++
	for _, sid := range machine.sessions {
		for {
			body, ok := machine.Outputs.Next(sid, "arrivals")
			if !ok {
				break
			}
			schedule.Output("result", body)
		}
	}
}

type emulatorTestMachine struct {
	inputs     []EmulatorInput
	offered    map[string]string
	recipients map[string]ID
	done       map[string]bool
	selected   *[]string
	next       int
}

func (machine *emulatorTestMachine) GetMenu(view *EmulatorView) EmulatorMenu {
	if machine.offered == nil {
		machine.offered = map[string]string{}
		machine.recipients = map[string]ID{}
		machine.done = map[string]bool{}
	}
	for _, party := range []ID{"P1", "P2"} {
		inputs := view.Inputs[party]
		for {
			index := view.InputIndex(party, "publish")
			body, ok := inputs.Next("publish")
			if !ok {
				break
			}
			machine.inputs = append(machine.inputs, EmulatorInput{
				Endpoint: Endpoint{SID: view.SID, Party: party}, MID: "publish", Index: index, Body: body,
			})
		}
	}
	var menu EmulatorMenu
	for _, input := range machine.inputs {
		for _, receiver := range []ID{"P2", "P1"} {
			key := fmt.Sprintf("%s:%d:%s", input.Endpoint, input.Index, receiver)
			id := machine.offered[key]
			_, ready := view.Inputs[receiver].Get("config")
			if !ready || machine.done[id] {
				continue
			}
			// Lexical order intentionally opposes generation order.
			if id == "" {
				id = fmt.Sprintf("choice%03d%s", 999-machine.next, receiver)
				machine.next++
				machine.offered[key] = id
				machine.recipients[id] = receiver
			}
			menu.Require(EmulatorDecision{ID: id, Kind: DeliverFromTo, From: input.Endpoint,
				To: Endpoint{SID: view.SID, Party: receiver}, InputIndex: input.Index, MID: "m", Body: input.Body}, receiver)
		}
	}
	return menu
}

func (machine *emulatorTestMachine) Activate(choice EmulatorChoice, schedule Schedules) {
	machine.done[choice.ID] = true
	if machine.selected != nil {
		*machine.selected = append(*machine.selected, choice.ID)
	}
	receiver := machine.recipients[choice.ID]
	schedule[receiver].Output("arrivals", choice.Value)
}

func emulatorTestParties(t *testing.T, persistent, second bool, sessions ...ID) ([]*Party, *Scheduler, *[]string) {
	t.Helper()
	if len(sessions) == 0 {
		sessions = []ID{"joint"}
	}
	selected := []string{}
	binding := NewEmulator(func() Emulator { return &emulatorTestMachine{selected: &selected} })
	transport := NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	scheduler := NewFIFOScheduler()
	var parties []*Party
	for _, id := range []ID{"P1", "P2"} {
		library := NewLibrary()
		library.RegisterFactory("base", func() *emulatorTestApplication {
			return &emulatorTestApplication{sender: id == "P1", second: second, sessions: sessions}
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
			if _, err := party.Snapshot(); err != nil {
				t.Fatal(err)
			}
		}
		parties = append(parties, party)
	}
	return parties, scheduler, &selected
}

func testEmulatorStep(t *testing.T, party *Party) {
	t.Helper()
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
}
func testEmulatorPersist(t *testing.T, party *Party) {
	t.Helper()
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
}
func testEmulatorReplay(t *testing.T, party *Party) {
	t.Helper()
	for party.Recovery() != nil {
		actions := party.Actions()
		if len(actions) == 0 {
			t.Fatal("recovery has no action")
		}
		if err := party.Execute(actions[0]); err != nil {
			t.Fatal(err)
		}
	}
}
func testEmulatorDecision(t *testing.T, scheduler *Scheduler, receiver ID) Action {
	t.Helper()
	for _, decision := range scheduler.EmulatorDecisions() {
		if decision.To.Party == receiver {
			return decision.Action()
		}
	}
	t.Fatalf("no emulator decision for %s", receiver)
	return Action{}
}
func testEmulatorOutputCount(party *Party, sid SID) int {
	count := 0
	for _, event := range party.History(sid) {
		if event.Kind == EventOutput && event.From.SID == sid {
			count++
		}
	}
	return count
}

func TestEmulatorOnlySeesDurableInputsAndConfiguredRecipients(t *testing.T) {
	parties, scheduler, _ := emulatorTestParties(t, true, false)
	testEmulatorStep(t, parties[0])
	testEmulatorStep(t, parties[1])
	if got := scheduler.EmulatorDecisions(); len(got) != 0 {
		t.Fatalf("volatile input offered %v", got)
	}
	testEmulatorPersist(t, parties[0])
	if got := scheduler.EmulatorDecisions(); len(got) != 1 || got[0].To.Party != "P1" {
		t.Fatalf("unready receiver offered: %v", got)
	}
	testEmulatorPersist(t, parties[1])
	if got := scheduler.EmulatorDecisions(); len(got) != 2 {
		t.Fatalf("want both configured recipients, got %v", got)
	}
	for _, party := range parties {
		if !party.Emulated("/base/joint") || party.Stepable("/base/joint") {
			t.Fatal("emulator endpoint should be passive")
		}
		if err := party.Step("/base/joint"); !errors.Is(err, ErrActionUnavailable) {
			t.Fatalf("passive Step: %v", err)
		}
	}
	decision := testEmulatorDecision(t, scheduler, "P2")
	if err := scheduler.Execute(decision); err != nil {
		t.Fatal(err)
	}
	if err := scheduler.Execute(decision); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("stale decision returned %v", err)
	}
	if testEmulatorOutputCount(parties[1], "/base/joint") != 1 {
		t.Fatal("missing local output")
	}
	if len(parties[0].Outgoing()) != 0 || len(parties[1].Incoming()) != 0 {
		t.Fatal("emulator must not fabricate network traffic")
	}
}

func TestEmulatorSelectedOutputIsDurableBeforeParentRuns(t *testing.T) {
	parties, scheduler, selected := emulatorTestParties(t, true, false)
	for _, party := range parties {
		testEmulatorStep(t, party)
		testEmulatorPersist(t, party)
	}
	action := testEmulatorDecision(t, scheduler, "P2")
	if err := scheduler.Execute(action); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range parties[1].Endpoints() {
		if frontier := parties[1].Persisted().Frontiers[endpoint]; frontier != len(parties[1].History(endpoint.SID)) {
			t.Fatalf("delivery did not persist the complete recipient cut at %s: %d", endpoint, frontier)
		}
	}
	if _, exists := parties[1].Get("result"); exists {
		t.Fatal("delivery secretly activated its parent")
	}
	testEmulatorStep(t, parties[1])
	if _, ok := parties[1].Get("result"); ok {
		t.Fatal("root output was exposed before persistence")
	}
	if frontier := parties[1].Persisted().Frontiers[Endpoint{SID: "/base", Party: "P2"}]; frontier >= len(parties[1].History("/base")) {
		t.Fatal("ordinary parent computation should still be volatile until its next snapshot")
	}
	testEmulatorPersist(t, parties[1])
	if value, ok := parties[1].GetAs[string]("result"); !ok || value != "first" {
		t.Fatalf("persisted root output %q %v", value, ok)
	}
	if len(*selected) != 1 || testEmulatorOutputCount(parties[1], "/base/joint") != 1 {
		t.Fatal("persisting the parent duplicated the selection or its output")
	}
	if err := scheduler.Execute(action); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("persisting the parent reopened a consumed choice: %v", err)
	}
}

func TestEmulatorFIFOUsesGenerationOrderAndSessionsAreIndependent(t *testing.T) {
	parties, scheduler, selected := emulatorTestParties(t, false, false, "left", "right")
	for _, party := range parties {
		testEmulatorStep(t, party)
	}
	decisions := scheduler.EmulatorDecisions()
	if len(decisions) != 4 {
		t.Fatalf("want four independent deliveries, got %d", len(decisions))
	}
	want := make([]string, 0, len(decisions))
	for _, decision := range decisions {
		want = append(want, decision.ID)
	}
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*selected, want) {
		t.Fatalf("FIFO selected %v, generated %v", *selected, want)
	}
	for _, party := range parties {
		for _, sid := range []SID{"/base/left", "/base/right"} {
			if testEmulatorOutputCount(party, sid) != 1 {
				t.Fatal("session output not independent")
			}
		}
	}
	// Observation owns its bytes; consumers cannot mutate the service.
	deliveries := scheduler.EmulatorDeliveries()
	deliveries[0].Decision.Body[0] = 'X'
	deliveries[0].OutputBody[0] = 'X'
	if !validBody(scheduler.EmulatorDeliveries()[0].OutputBody) {
		t.Fatal("observation aliases emulator state")
	}
}

func TestEmulatorConcurrentPartyStepsAndPersistence(t *testing.T) {
	parties, scheduler, _ := emulatorTestParties(t, true, false)
	var wait sync.WaitGroup
	for _, party := range parties {
		wait.Go(func() { testEmulatorStep(t, party); testEmulatorPersist(t, party) })
	}
	wait.Wait()
	if len(scheduler.EmulatorDecisions()) != 2 {
		t.Fatal("concurrent complete cuts lost input")
	}
}

func TestEmulatorFullRestoreRejectsMissingJointState(t *testing.T) {
	parties, scheduler, _ := emulatorTestParties(t, true, false)
	for _, party := range parties {
		testEmulatorStep(t, party)
		testEmulatorPersist(t, party)
	}
	if err := scheduler.Execute(testEmulatorDecision(t, scheduler, "P2")); err != nil {
		t.Fatal(err)
	}
	testEmulatorPersist(t, parties[1])
	old := parties[1]
	library := NewLibrary()
	library.RegisterFactory("base", func() *emulatorTestApplication { return &emulatorTestApplication{sessions: []ID{"joint"}} })
	library.RegisterEmulator("Joint", NewEmulator(func() Emulator { return &emulatorTestMachine{} }))
	fresh := NewParty("P2", library)
	transport := NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	fresh.SetTransport(transport)
	persist, err := NewPersist(old.persist.store.directory)
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.SetPersist(persist); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.Restore(); err == nil {
		t.Fatal("full Restore silently forgot selected emulator decisions")
	}
}

func TestEmulatorFailedParticipantCannotPretendToExecuteDecision(t *testing.T) {
	parties, scheduler, _ := emulatorTestParties(t, false, false)
	for _, party := range parties {
		testEmulatorStep(t, party)
	}
	action := testEmulatorDecision(t, scheduler, "P2")
	parties[0].domain.requestFailure(fmt.Errorf("test failure"))
	parties[0].domain.finishFailure()
	if err := scheduler.Execute(action); err == nil {
		t.Fatal("failed joint session claimed to select a decision")
	}
	if len(scheduler.EmulatorDecisions()) != 0 {
		t.Fatal("failed joint session still offers decisions")
	}
}
