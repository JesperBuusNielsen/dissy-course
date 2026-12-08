package dissy

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestPartyConstructsBeforeChoosingExecutionComponents(t *testing.T) {
	party := NewParty("P1")

	if endpoints := party.Endpoints(); len(endpoints) != 0 {
		t.Fatalf("actors before library attachment: %v", endpoints)
	}
	library := NewLibrary()
	library.Register[schedulerSilentMachine]("base")
	party.SetCorrupted(true)
	party.SetLibrary(library)
	if !party.Exists("/base") || !party.Corrupted() {
		t.Fatal("construction lost root or corruption setting")
	}
	if party.Stepable("/base") || len(party.Actions()) != 0 {
		t.Fatal("unwired Party offered execution")
	}
	if err := party.Step("/base"); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("unwired Step = %v", err)
	}
	if party.Failure() != nil {
		t.Fatal("unwired action poisoned Party")
	}
	if err := setupError(func() { party.SetLibrary(NewLibrary()) }); err == nil {
		t.Fatal("replaced a live library")
	}
	if err := setupError(func() { party.SetCorrupted(false) }); err == nil {
		t.Fatal("changed corruption after root construction")
	}
	party.SetTransport(NewInMemoryTransport())
	scheduler := NewFIFOScheduler()
	party.SetScheduler(scheduler)
	if acted, err := scheduler.Advance(); err != nil || !acted {
		t.Fatalf("first action = %v, %v", acted, err)
	}
	if acted, err := scheduler.Advance(); err != nil || acted {
		t.Fatalf("idle action = %v, %v", acted, err)
	}
}

type setupTraceMachine struct {
	Ports
	trace      *[]ID
	steps      int
	panicValue any
	violate    bool
}

func (machine *setupTraceMachine) Activate(schedule *Schedule) {
	if machine.panicValue != nil {
		panic(machine.panicValue)
	}
	if machine.violate {
		schedule.Listen(machine.Me(), "duplicate")
		schedule.Listen(machine.Me(), "duplicate")
	}
	*machine.trace = append(*machine.trace, machine.Me())
	machine.steps++
	if machine.steps <= 3 {
		schedule.Send("Remote", ID(fmt.Sprintf("m%d", machine.steps)), machine.steps)
	}
}

func setupTraceParty(t *testing.T, id ID, scheduler *Scheduler, transport Transport, machine *setupTraceMachine) *Party {
	t.Helper()
	library := NewLibrary()
	library.RegisterFactory("base", func() *setupTraceMachine { return machine })
	party := NewParty(id)

	party.SetLibrary(library)
	party.SetTransport(transport)
	party.SetScheduler(scheduler)
	return party
}

func TestFIFOSchedulerKeepsWaitingActionsAheadOfNewAndProductiveActors(t *testing.T) {
	scheduler, transport := NewFIFOScheduler(), NewInMemoryTransport()
	var trace []ID
	setupTraceParty(t, "P1", scheduler, transport, &setupTraceMachine{trace: &trace})
	setupTraceParty(t, "P2", scheduler, transport, &setupTraceMachine{trace: &trace})
	if _, err := scheduler.Advance(); err != nil {
		t.Fatal(err)
	}
	setupTraceParty(t, "P0", scheduler, transport, &setupTraceMachine{trace: &trace})
	for range 3 {
		if _, err := scheduler.Advance(); err != nil {
			t.Fatal(err)
		}
	}
	if want := []ID{"P1", "P2", "P0", "P1"}; !slices.Equal(trace, want) {
		t.Fatalf("activation order %v, want %v", trace, want)
	}
	for range 20 {
		acted, err := scheduler.Advance()
		if err != nil {
			t.Fatal(err)
		}
		if !acted {
			break
		}
	}
	if len(trace) != 12 {
		t.Fatalf("completed %d activations, want 4 for each Party", len(trace))
	}
}

func TestUnexpectedPanicPropagatesAfterPartyStops(t *testing.T) {
	scheduler, transport := NewFIFOScheduler(), NewInMemoryTransport()
	panicValue := errors.New("unexpected bug")
	party := setupTraceParty(t, "P1", scheduler, transport, &setupTraceMachine{panicValue: panicValue})
	var trace []ID
	other := setupTraceParty(t, "P2", scheduler, transport, &setupTraceMachine{trace: &trace})
	var recovered any
	func() { defer func() { recovered = recover() }(); _, _ = scheduler.Advance() }()
	if recovered != panicValue {
		t.Fatalf("propagated %v, want original panic", recovered)
	}
	if party.Failure() == nil || party.Stepable("/base") {
		t.Fatal("panicking Party stayed live")
	}
	if other.Failure() != nil || !other.Stepable("/base") {
		t.Fatal("Party failure introduced a shared failure domain")
	}
	// The teaching runner stops as a whole even though Parties are independent.
	if _, err := scheduler.Advance(); err == nil {
		t.Fatal("automatic runner continued a failed exercise")
	}
	if err := transport.Start(); err != nil {
		t.Fatalf("Party failure closed shared INMEM transport: %v", err)
	}
}

func TestDISSYViolationStopsPartyAndReturnsToAutomaticRunner(t *testing.T) {
	scheduler := NewFIFOScheduler()
	party := setupTraceParty(t, "P1", scheduler, NewInMemoryTransport(), &setupTraceMachine{violate: true})
	_, err := scheduler.Advance()
	var violation Violation
	if !errors.As(err, &violation) {
		t.Fatalf("automatic runner error = %v, want DISSY Violation", err)
	}
	if party.Failure() == nil || len(party.Actions()) != 0 {
		t.Fatal("violating Party can still run")
	}
}
