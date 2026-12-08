package examples

import (
	"strconv"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

func TestFIFODemoDeliversTransactionsInOrder(t *testing.T) {
	parties := ConstructFIFOParties()

	run := connectTestParties(t, parties)

	root := func(party dissy.ID) dissy.Endpoint {
		return dissy.Endpoint{SID: "/base", Party: party}
	}
	channel := func(party dissy.ID) dissy.Endpoint {
		return dissy.Endpoint{SID: "/base/fifo", Party: party}
	}

	// The applications create and configure the two lazy FIFO Actors.
	mustDemoStep(t, run, root("P1"))
	mustDemoStep(t, run, root("P2"))
	for endpoint, want := range map[dissy.Endpoint]dissy.ID{
		channel("P1"): "FIFOS",
		channel("P2"): "FIFOR",
	} {
		got, ok := run.Protocol(endpoint)
		if !ok || got != want {
			t.Fatalf("protocol at %s = %q, %v; want %q, true", endpoint, got, ok, want)
		}
	}

	mustDemoStep(t, run, channel("P1"))
	mustDemoStep(t, run, channel("P2"))

	// FIFOS drains the visible application stream in one finite activation;
	// FIFOR initially opens only the first slot of its one-message window.
	outgoing := run.Outgoing()
	if len(outgoing) != 4 {
		t.Fatalf("FIFOS outgoing count = %d, want 4", len(outgoing))
	}
	seenMIDs := make(map[dissy.ID]bool, len(outgoing))
	for index, event := range outgoing {
		if event.Kind != dissy.EventSend || event.From != channel("P1") || event.To != channel("P2") {
			t.Fatalf("outgoing[%d] = %+v, want FIFOS P1 -> FIFOR P2 send", index, event)
		}
		seenMIDs[event.MID] = true
	}
	for sequence := 1; sequence <= 4; sequence++ {
		mid := dissy.ID(strconv.Itoa(sequence))
		if !seenMIDs[mid] {
			t.Fatalf("FIFOS outgoing messages do not contain MID %q: %v", mid, outgoing)
		}
	}
	wantFirstListen := dissy.MessageKey{SID: "/base/fifo", From: "P1", To: "P2", MID: "1"}
	if listens := run.OpenListens(); len(listens) != 1 || listens[0] != wantFirstListen {
		t.Fatalf("FIFOR initial listens = %v, want [%v]", listens, wantFirstListen)
	}

	for sequence := 1; sequence <= 4; sequence++ {
		want := dissy.MessageKey{
			SID:  "/base/fifo",
			From: "P1",
			To:   "P2",
			MID:  dissy.ID(strconv.Itoa(sequence)),
		}
		deliverable := run.Deliverable()
		if len(deliverable) != 1 || deliverable[0] != want {
			t.Fatalf("before item %d, deliverable = %v, want [%v]", sequence, deliverable, want)
		}
		if err := run.Deliver(want); err != nil {
			t.Fatal(err)
		}
		mustDemoStep(t, run, channel("P2"))
	}

	// All four child outputs can arrive before the parent takes one fixed ingress
	// cut. Its typed cursor then drains that whole visible prefix in one step.
	if _, ok := run.party("P2").GetAs[bool]("result"); ok {
		t.Fatal("receiver application published a result before consuming the outputs")
	}
	mustDemoStep(t, run, root("P2"))
	if result, ok := run.party("P2").GetAs[bool]("result"); !ok || !result {
		t.Fatalf("receiver result = %v, %v; want true, true", result, ok)
	}
	if !run.Terminated(root("P2")) {
		t.Fatal("receiver application did not terminate after publishing its result")
	}
}

type scriptedFIFOReceiver struct {
	dissy.Ports
	transactions []transaction
	sent         int
}

func (machine *scriptedFIFOReceiver) Activate(schedule *dissy.Schedule) {
	end := len(machine.transactions)
	if machine.sent == 0 {
		end--
	}
	for machine.sent < end {
		schedule.Output("incoming", machine.transactions[machine.sent])
		machine.sent++
	}
	if machine.sent == len(machine.transactions) {
		schedule.Terminate()
	}
}

func TestFIFOApplicationChecksAllFourOutputs(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func([]transaction)
		want   bool
	}{
		{name: "correct", want: true},
		{name: "wrong order", change: func(values []transaction) { values[0], values[1] = values[1], values[0] }},
		{name: "wrong account", change: func(values []transaction) { values[2].ToAccount = "Carol" }},
		{name: "wrong final amount", change: func(values []transaction) { values[3].Amount = 5 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			values := make([]transaction, 4)
			for index := range values {
				values[index] = transaction{FromAccount: "Alice", ToAccount: "Bob", Amount: index + 1}
			}
			if test.change != nil {
				test.change(values)
			}
			library := dissy.NewLibrary()
			library.Register[fifoApplication]("base")
			library.RegisterFactory("FIFOR", func() *scriptedFIFOReceiver {
				return &scriptedFIFOReceiver{transactions: values}
			})
			party := dissy.NewParty("P2")

			party.SetLibrary(library)
			run := connectTestParties(t, []*dissy.Party{party})
			root := dissy.Endpoint{SID: "/base", Party: "P2"}
			child := dissy.Endpoint{SID: "/base/fifo", Party: "P2"}
			mustDemoStep(t, run, root)
			mustDemoStep(t, run, child)
			mustDemoStep(t, run, root)
			if _, ok := party.GetAs[bool]("result"); ok {
				t.Fatal("receiver published a result after only three outputs")
			}
			mustDemoStep(t, run, child)
			mustDemoStep(t, run, root)
			if result, ok := party.GetAs[bool]("result"); !ok || result != test.want {
				t.Fatalf("result = %v, %v; want %v, true", result, ok, test.want)
			}
			if _, ok := party.NextAs[bool]("result"); !ok {
				t.Fatal("receiver published no result")
			}
			if _, ok := party.NextAs[bool]("result"); ok {
				t.Fatal("receiver published more than one result")
			}
			if !party.Terminated("/base") {
				t.Fatal("receiver did not terminate after publishing its result")
			}
		})
	}
}
