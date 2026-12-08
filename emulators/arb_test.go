package emulators

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

type arbCommand struct {
	MID  dissy.ID
	Body dissy.Body
}

// A test can supply inputs to a single ARB endpoint at a time, on any MID.
type arbTestDriver struct {
	dissy.Ports
	started dissy.Once
}

func (machine *arbTestDriver) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("arb", "Bracha4")
	}
	for command := range util.Inputs[arbCommand](machine.Inputs, "input") {
		schedule.Input("arb", command.MID, command.Body)
	}
}

type arbRun struct {
	parties   map[dissy.ID]*dissy.Party
	scheduler *dissy.Scheduler
}

func startARB(t *testing.T, ids []dissy.ID, registerBase func(*dissy.Library), factory func() dissy.Emulator, corrupt ...dissy.ID) *arbRun {
	t.Helper()
	binding := dissy.NewEmulator(factory)
	transport := dissy.NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	run := &arbRun{parties: make(map[dissy.ID]*dissy.Party), scheduler: dissy.NewFIFOScheduler()}
	for _, id := range ids {
		library := dissy.NewLibrary()
		registerBase(library)
		library.RegisterEmulator("Bracha4", binding)
		party := dissy.NewParty(id)
		party.SetCorrupted(slices.Contains(corrupt, id))
		party.SetLibrary(library)
		party.SetTransport(transport)
		run.scheduler.Attach(party)
		run.parties[id] = party
	}
	return run
}

func registerARBDriver(library *dissy.Library) { library.Register[arbTestDriver]("base") }
func newARB() dissy.Emulator                   { return &ARB{} }

func (run *arbRun) input(t *testing.T, id, mid dissy.ID, json string) {
	t.Helper()
	party := run.parties[id]
	if err := party.Input("input", arbCommand{mid, dissy.Body(json)}); err != nil {
		t.Fatal(err)
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
}

func (run *arbRun) configure(t *testing.T, ids ...dissy.ID) {
	t.Helper()
	for _, id := range ids {
		run.input(t, id, "sender", `"P1"`)
	}
}

func (run *arbRun) deliver(t *testing.T, receiver dissy.ID, value string) {
	t.Helper()
	for _, choice := range run.scheduler.EmulatorDecisions() {
		if choice.To.Party == receiver {
			action := choice.Action()
			action.Value = value
			err := run.scheduler.Execute(action)
			if err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no delivery for %s", receiver)
}

func TestARBArrivalReadinessAndOpaqueValidity(t *testing.T) {
	run := startARB(t, arbParties(), registerARBDriver, newARB)
	run.configure(t, "P2")
	const message = `{"value":[1,false,null]}`
	// Our emulator also retains a message supplied before the sender configures.
	// A caller following the broadcast interface configures the sender first.
	run.input(t, "P1", "msg", message)
	if menu := run.scheduler.EmulatorDecisions(); len(menu) != 0 {
		t.Fatalf("unconfigured sender generated output: %v", menu)
	}
	run.configure(t, "P1")
	menu := run.scheduler.EmulatorDecisions()
	if len(menu) != 2 {
		t.Fatalf("want two configured endpoints, got %v", menu)
	}
	source := menu[0].InputIndex
	history := run.parties["P1"].History("/base/arb")
	if source < 0 || source >= len(history) || history[source].Kind != dissy.EventInput ||
		history[source].MID != "msg" || string(history[source].Body) != message {
		t.Fatalf("source index %d does not identify the original message", source)
	}

	// A later activation observes both original first inputs even after a delivery.
	run.deliver(t, "P2", "")
	run.input(t, "P1", "msg", "null")
	run.input(t, "P1", "sender", `"P4"`)
	run.configure(t, "P3")
	menu = run.scheduler.EmulatorDecisions()
	if len(menu) != 2 {
		t.Fatalf("want remaining recipients P1 and P3, got %v", menu)
	}
	for _, choice := range menu {
		if (choice.To.Party != "P1" && choice.To.Party != "P3") || len(choice.OwedTo) != 0 ||
			choice.Arbitrary || choice.InputIndex != source || string(choice.Body) != message {
			t.Fatalf("want a fixed offer of the original publication until P4 configures: %+v", choice)
		}
	}
	run.configure(t, "P4")
	menu = run.scheduler.EmulatorDecisions()
	if len(menu) != 3 {
		t.Fatalf("want requirements for P1, P3 and P4: %v", menu)
	}
	for _, choice := range menu {
		if choice.To.Party == "P2" || !slices.Equal(choice.OwedTo, []dissy.ID{choice.To.Party}) ||
			choice.Arbitrary || choice.InputIndex != source || string(choice.Body) != message {
			t.Fatalf("all honest recipients have configured; want the undelivered original: %+v", choice)
		}
	}
}

func TestARBCorruptSenderAgreementPrecedesTerminationRequirement(t *testing.T) {
	run := startARB(t, arbParties(), registerARBDriver, newARB, "P1")
	run.input(t, "P1", "sender", `"P4"`)
	run.input(t, "P1", "msg", `"irrelevant"`)
	if menu := run.scheduler.EmulatorDecisions(); len(menu) != 0 {
		t.Fatalf("corrupt inputs generated choices: %v", menu)
	}

	run.configure(t, "P2", "P3")
	menu := run.scheduler.EmulatorDecisions()
	if len(menu) != 2 {
		t.Fatalf("want two offers to configured honest recipients: %v", menu)
	}
	for _, choice := range menu {
		if len(choice.OwedTo) != 0 || !choice.Arbitrary || choice.InputIndex != -1 ||
			(choice.To.Party != "P2" && choice.To.Party != "P3") {
			t.Fatalf("wrong first-delivery offer: %+v", choice)
		}
	}

	run.deliver(t, "P3", "null")
	menu = run.scheduler.EmulatorDecisions()
	if len(menu) != 1 || menu[0].To.Party != "P2" || len(menu[0].OwedTo) != 0 ||
		menu[0].Arbitrary || string(menu[0].Body) != "null" {
		t.Fatalf("P3's output fixes the value, but P4 has yet to configure: %v", menu)
	}
	run.configure(t, "P4")
	menu = run.scheduler.EmulatorDecisions()
	if len(menu) != 2 {
		t.Fatalf("after P4 configures, want outstanding requirements for P2 and P4: %v", menu)
	}
	for _, choice := range menu {
		if !slices.Equal(choice.OwedTo, []dissy.ID{choice.To.Party}) || choice.Arbitrary || string(choice.Body) != "null" ||
			(choice.To.Party != "P2" && choice.To.Party != "P4") {
			t.Fatalf("new configuration lost the fixed JSON null: %+v", choice)
		}
	}
	run.deliver(t, "P2", "")
	run.deliver(t, "P4", "")
	if menu := run.scheduler.EmulatorDecisions(); len(menu) != 0 {
		t.Fatalf("deliveries remain after every honest recipient received an output: %v", menu)
	}
	for _, party := range arbParties() {
		body, count := arbOutput(run.parties[party], "/base/arb")
		if party == "P1" && count != 0 || party != "P1" && (count != 1 || string(body) != "null") {
			t.Fatalf("unexpected output at %s: %s (%d outputs)", party, body, count)
		}
	}
}

type repeatARBMenu struct {
	ARB
	t *testing.T
}

func (probe *repeatARBMenu) GetMenu(view *dissy.EmulatorView) dissy.EmulatorMenu {
	first := probe.ARB.GetMenu(view)
	state := ARB{sender: probe.sender, message: slices.Clone(probe.message), outputGiven: maps.Clone(probe.outputGiven)}
	second := probe.ARB.GetMenu(view)
	if !reflect.DeepEqual(first, second) || !reflect.DeepEqual(state, probe.ARB) {
		probe.t.Fatal("a repeated GetMenu on the same inputs changed the menu or ARB state")
	}
	return second
}

func TestARBMenuIsIdempotent(t *testing.T) {
	for _, corrupt := range []dissy.ID{"P1", "P3"} {
		t.Run(string(corrupt), func(t *testing.T) {
			run := startARB(t, arbParties(), registerARBDriver, func() dissy.Emulator {
				return &repeatARBMenu{t: t}
			}, corrupt)
			run.configure(t, "P1", "P2")
			run.input(t, "P1", "msg", "0")
			run.deliver(t, "P2", "")
			run.configure(t, "P4")
		})
	}
}

// A headless scheduler can run ARB without any arrow information.
type headlessARB struct{ ARB }

func (arb *headlessARB) GetMenu(view *dissy.EmulatorView) dissy.EmulatorMenu {
	menu := arb.ARB.GetMenu(view)
	for i, entry := range menu {
		menu[i] = dissy.EmulatorDecision{
			ID: entry.ID, Body: entry.Body, Arbitrary: entry.Arbitrary, OwedTo: entry.OwedTo,
		}
	}
	return menu
}

func TestARBChoosesItsOwnOutputPartyWithoutArrows(t *testing.T) {
	run := startARB(t, arbParties(), registerARBDriver, func() dissy.Emulator { return &headlessARB{} }, "P1")
	run.configure(t, "P2")
	menu := run.scheduler.EmulatorDecisions()
	if len(menu) != 1 || !menu[0].Arbitrary {
		t.Fatalf("want one offer to the configured honest party: %v", menu)
	}
	action := menu[0].Action()
	action.Value = "null"
	if err := run.scheduler.Execute(action); err != nil {
		t.Fatal(err)
	}
	run.configure(t, "P3")
	menu = run.scheduler.EmulatorDecisions()
	if len(menu) != 1 || len(menu[0].OwedTo) != 0 || menu[0].Arbitrary || string(menu[0].Body) != "null" {
		t.Fatalf("after P3 configures, want one fixed offer for P3 while P4 is unconfigured: %v", menu)
	}
	if err := run.scheduler.Execute(menu[0].Action()); err != nil {
		t.Fatal(err)
	}
	for _, party := range []dissy.ID{"P2", "P3"} {
		if body, count := arbOutput(run.parties[party], "/base/arb"); count != 1 || string(body) != "null" {
			t.Fatalf("want one JSON null output at %s, got %s (%d outputs)", party, body, count)
		}
	}
	run.configure(t, "P4")
	menu = run.scheduler.EmulatorDecisions()
	if len(menu) != 1 || !slices.Equal(menu[0].OwedTo, []dissy.ID{"P4"}) {
		t.Fatalf("P4 is owed delivery even though the corrupt P1 never configured: %v", menu)
	}
}

func TestARBConfigurationCanPrecedeSenderAttachment(t *testing.T) {
	run := startARB(t, []dissy.ID{"P2"}, registerARBDriver, newARB)
	run.configure(t, "P2")
	if reason := run.scheduler.Breakdown(); reason != "" {
		t.Fatalf("an absent party was counted as corrupt: %s", reason)
	}
	if menu := run.scheduler.EmulatorDecisions(); len(menu) != 0 {
		t.Fatalf("an absent sender generated an offer: %v", menu)
	}
}

func TestARBUnattachedParticipantCannotCompleteConfiguration(t *testing.T) {
	run := startARB(t, []dissy.ID{"P1", "P2", "P3"}, registerARBDriver, newARB)
	run.configure(t, "P1", "P2", "P3")
	run.input(t, "P1", "msg", "7")
	menu := run.scheduler.EmulatorDecisions()
	if len(menu) != 3 {
		t.Fatalf("want offers to the three configured parties: %v", menu)
	}
	for _, choice := range menu {
		if len(choice.OwedTo) != 0 || choice.Arbitrary || string(choice.Body) != "7" {
			t.Fatalf("P4 has yet to join; want a fixed offer: %+v", choice)
		}
	}
}

func TestARBOnlyHonestInputsCanViolateConfiguration(t *testing.T) {
	run := startARB(t, append(arbParties(), "P9"), registerARBDriver, newARB, "P9")
	run.input(t, "P9", "sender", "false")
	run.configure(t, "P1")
	run.input(t, "P1", "msg", "7")
	menu := run.scheduler.EmulatorDecisions()
	if run.scheduler.Breakdown() != "" || len(menu) != 1 || len(menu[0].OwedTo) != 0 || menu[0].To.Party != "P1" {
		t.Fatalf("input outside the honest interface changed the broadcast: %s %v", run.scheduler.Breakdown(), menu)
	}
}

func TestARBBreakdownAssumptionsAndFirstInputs(t *testing.T) {
	for _, test := range []struct {
		name         string
		party, mid   dissy.ID
		body, reason string
		corrupt      []dissy.ID
	}{
		{"different honest senders", "P3", "sender", `"P2"`, "different ARB senders", nil},
		{"malformed honest sender", "P3", "sender", "42", "invalid ARB sender", nil},
		{"unknown honest sender", "P3", "sender", `"P9"`, "invalid ARB sender", nil},
		{"unknown participant", "P9", "unused", "0", "fixed parties", nil},
		{"two corrupt participants", "P3", "sender", `"P1"`, "at most one corrupt", []dissy.ID{"P1", "P2"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			run := startARB(t, append(arbParties(), "P9"), registerARBDriver, newARB, test.corrupt...)
			if len(test.corrupt) == 0 {
				run.configure(t, "P1")
			}
			run.input(t, test.party, test.mid, test.body)
			if reason := run.scheduler.Breakdown(); !strings.Contains(reason, test.reason) {
				t.Fatalf("want Breakdown for %q, got %q", test.reason, reason)
			}
		})
	}
	run := startARB(t, arbParties(), registerARBDriver, newARB, "P3")
	run.configure(t, "P1", "P2")
	run.input(t, "P1", "msg", "1")
	run.input(t, "P3", "sender", "false")
	menu := run.scheduler.EmulatorDecisions()
	if len(menu) != 2 {
		t.Fatalf("want two configured honest recipients: %v", menu)
	}
	for _, choice := range menu {
		if len(choice.OwedTo) != 0 || choice.Arbitrary || string(choice.Body) != "1" ||
			(choice.To.Party != "P1" && choice.To.Party != "P2") {
			t.Fatalf("corrupt recipient configuration affected honest-sender broadcast: %+v", choice)
		}
	}
}

type arbTestApplication struct {
	dissy.Ports
	started dissy.Once
	sender  dissy.ID
}

func (machine *arbTestApplication) Activate(schedule *dissy.Schedule) {
	if !machine.started.First() {
		return
	}
	for _, child := range []dissy.ID{"first", "second"} {
		schedule.Type(child, "Bracha4")
		schedule.Input(child, "sender", machine.sender)
		if machine.Me() == "P1" {
			schedule.Input(child, "msg", string(child))
		}
	}
}

func arbRuntime(t *testing.T, corrupt bool) (map[dissy.ID]*dissy.Party, *dissy.Scheduler) {
	t.Helper()
	var corruptParties []dissy.ID
	if corrupt {
		corruptParties = []dissy.ID{"P1"}
	}
	run := startARB(t, arbParties(), func(library *dissy.Library) {
		library.RegisterFactory("base", func() *arbTestApplication { return &arbTestApplication{sender: "P1"} })
	}, newARB, corruptParties...)
	return run.parties, run.scheduler
}

func TestARBRuntimeHonestSessionsStayIndependent(t *testing.T) {
	parties, scheduler := arbRuntime(t, false)
	if err := parties["P1"].Step("/base"); err != nil {
		t.Fatal(err)
	}
	if len(scheduler.EmulatorDecisions()) != 2 {
		t.Fatal("only the configured sender should have two self-deliveries")
	}
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, party := range parties {
		for _, child := range []dissy.ID{"first", "second"} {
			body, count := arbOutput(party, dissy.SID("/base/"+child))
			if count != 1 || dissy.Unmar[string](body) != string(child) {
				t.Fatalf("%s/%s: %s (%d outputs)", party.Me(), child, body, count)
			}
		}
	}
}

func TestARBRuntimeArbitraryNumericSelectionCommitsOnlyItsSession(t *testing.T) {
	parties, scheduler := arbRuntime(t, true)
	for _, id := range arbParties() {
		if err := parties[id].Step("/base"); err != nil {
			t.Fatal(err)
		}
	}
	var chosen dissy.EmulatorDecision
	for _, decision := range scheduler.EmulatorDecisions() {
		if decision.To.Party == "P2" && decision.SID == "/base/first" {
			chosen = decision
		}
	}
	if chosen.ID == "" || !chosen.Arbitrary || len(chosen.OwedTo) != 0 {
		t.Fatalf("missing arbitrary offer: %+v", chosen)
	}
	action := chosen.Action()
	action.Value = "1"
	if err := scheduler.Execute(action); err != nil {
		t.Fatal(err)
	}
	for _, decision := range scheduler.EmulatorDecisions() {
		if strings.HasSuffix(string(decision.SID), "/first") {
			if len(decision.OwedTo) == 0 || decision.To.Party == "P1" || decision.Arbitrary || string(decision.Body) != "1" {
				t.Fatalf("first session did not commit numeric 1: %+v", decision)
			}
		} else if len(decision.OwedTo) != 0 || !decision.Arbitrary {
			t.Fatalf("independent second session committed: %+v", decision)
		}
	}
	if body, count := arbOutput(parties["P2"], "/base/first"); count != 1 || string(body) != "1" {
		t.Fatalf("selected bit became a string or duplicate: %s (%d)", body, count)
	}
}

func arbOutput(party *dissy.Party, sid dissy.SID) (dissy.Body, int) {
	var body dissy.Body
	count := 0
	for _, event := range party.History(sid) {
		if event.Kind == dissy.EventOutput && event.From.SID == sid {
			body = event.Body
			count++
		}
	}
	return body, count
}
