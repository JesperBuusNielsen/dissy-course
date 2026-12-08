package emulators_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/emulators"
	"github.com/JesperBuusNielsen/dissy-course/protocols/broadcast"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

type broadcastApplication struct {
	dissy.Ports
	started dissy.Once
}

func (machine *broadcastApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		for _, child := range []dissy.ID{"first", "second"} {
			schedule.Type(child, "Broadcast")
			schedule.Input(child, "config", broadcast.Config{Parties: []dissy.ID{"P1", "P2"}})
			if machine.Me() == "P1" {
				schedule.Input(child, "sendall", string(child)+"A")
				schedule.Input(child, "sendall", string(child)+"B")
			}
		}
	}
	for _, child := range []dissy.ID{"first", "second"} {
		for arrival := range util.Outputs[broadcast.Arrival[string]](machine.Outputs, child, "arrivals") {
			schedule.Output(child, arrival)
		}
	}
}

type repeatedBroadcastMenu struct {
	emulators.Broadcast
	t *testing.T
}

func (service *repeatedBroadcastMenu) GetMenu(view *dissy.EmulatorView) dissy.EmulatorMenu {
	first := service.Broadcast.GetMenu(view)
	second := service.Broadcast.GetMenu(view)
	if !reflect.DeepEqual(first, second) {
		service.t.Fatalf("rebuilding the same broadcast menu changed its deliveries: %v then %v", first, second)
	}
	return second
}

func TestBroadcastWaitsForRecipientConfigAndKeepsSessionsIndependent(t *testing.T) {
	binding := dissy.NewEmulator(func() dissy.Emulator { return &repeatedBroadcastMenu{t: t} })
	transport := dissy.NewInMemoryTransport()
	scheduler := dissy.NewFIFOScheduler()
	parties := make(map[dissy.ID]*dissy.Party)
	for _, id := range []dissy.ID{"P1", "P2"} {
		library := dissy.NewLibrary()
		library.Register[broadcastApplication]("base")
		library.RegisterEmulator("Broadcast", binding)
		party := dissy.NewParty(id, library)
		party.SetTransport(transport)
		scheduler.Attach(party)
		parties[id] = party
	}
	if err := parties["P1"].Step("/base"); err != nil {
		t.Fatal(err)
	}
	decisions := scheduler.EmulatorDecisions()
	if len(decisions) != 4 {
		t.Fatalf("before P2 configuration: %d decisions, want four self-deliveries", len(decisions))
	}
	for _, decision := range decisions {
		if !slices.Equal(decision.OwedTo, []dissy.ID{"P1"}) || decision.To.Party != "P1" {
			t.Fatal("offered a delivery before recipient configuration")
		}
	}
	if err := parties["P2"].Step("/base"); err != nil {
		t.Fatal(err)
	}
	// Both publications become independently eligible. Select the second first
	// in only one session; the other session must retain its own FIFO choices.
	var reverse dissy.EmulatorDecision
	for _, decision := range scheduler.EmulatorDecisions() {
		if decision.To.Party == "P2" && decision.SID == "/base/first" && string(decision.Body) == `"firstB"` {
			reverse = decision
		}
	}
	if reverse.ID == "" {
		t.Fatal("late-configured recipient never received its pending publication choice")
	}
	if err := scheduler.Execute(reverse.Action()); err != nil {
		t.Fatal(err)
	}
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	for mid, want := range map[dissy.ID][]string{
		"first": {"firstB", "firstA"}, "second": {"secondA", "secondB"},
	} {
		for _, body := range want {
			got, ok := parties["P2"].NextAs[broadcast.Arrival[string]](mid)
			if !ok || got.Sender != "P1" || got.Body != body {
				t.Fatalf("%s output = %+v, %v; want P1/%s", mid, got, ok, body)
			}
		}
		if _, ok := parties["P2"].Next(mid); ok {
			t.Fatalf("session %s output too many publications", mid)
		}
	}
}
