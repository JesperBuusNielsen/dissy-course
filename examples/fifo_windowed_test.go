package examples

import (
	"fmt"
	"slices"
	"strconv"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

func TestWindowedFIFOExampleOrdersOneHundredReversedWindowArrivals(t *testing.T) {
	run := connectTestParties(t, ConstructWindowedFIFOParties())
	root := func(party dissy.ID) dissy.Endpoint { return dissy.Endpoint{SID: "/base", Party: party} }
	channel := func(party dissy.ID) dissy.Endpoint { return dissy.Endpoint{SID: "/base/fifo", Party: party} }
	for _, party := range []dissy.ID{"P1", "P2"} {
		mustDemoStep(t, run, root(party))
		mustDemoStep(t, run, channel(party))
	}
	if sent := len(run.Outgoing()); sent != WindowedFIFOMessageCount {
		t.Fatalf("sender published %d messages, want %d", sent, WindowedFIFOMessageCount)
	}
	delivered := 0
	for delivered < WindowedFIFOMessageCount {
		batch := run.Deliverable()
		if len(batch) == 0 {
			t.Fatalf("receiver stalled after %d deliveries", delivered)
		}
		number := func(key dissy.MessageKey) int {
			value, err := strconv.Atoi(string(key.MID))
			if err != nil {
				t.Fatalf("unexpected message number: %s", key.MID)
			}
			return value
		}
		slices.SortFunc(batch, func(a, b dissy.MessageKey) int { return number(b) - number(a) })
		for _, key := range batch {
			if err := run.Deliver(key); err != nil {
				t.Fatal(err)
			}
			mustDemoStep(t, run, channel("P2"))
		}
		delivered += len(batch)
		mustDemoStep(t, run, root("P2"))
		result, complete := run.party("P2").GetAs[bool]("result")
		if delivered < WindowedFIFOMessageCount && complete {
			t.Fatal("application reported completion before all messages arrived")
		}
		if delivered == WindowedFIFOMessageCount && (!complete || !result) {
			t.Fatalf("final result = %v, %v; want true, true", result, complete)
		}
	}
	for number := 1; number <= WindowedFIFOMessageCount; number++ {
		body, ok := run.party("P2").NextAs[string]("incoming")
		if !ok || body != fmt.Sprintf("m%d", number) {
			t.Fatalf("output %d = %q, %v", number, body, ok)
		}
	}
	if _, ok := run.party("P2").NextAs[string]("incoming"); ok {
		t.Fatal("application relayed an extra message")
	}
	if !run.party("P2").Terminated("/base") {
		t.Fatal("completed application did not terminate")
	}
}

type windowedOutputFixture struct {
	dissy.Ports
	values []string
}

func (machine *windowedOutputFixture) Activate(schedule *dissy.Schedule) {
	for _, value := range machine.values {
		schedule.Output("incoming", value)
	}
	schedule.Terminate()
}

func TestWindowedFIFOApplicationRejectsIncorrectOrIncompleteOutputs(t *testing.T) {
	for _, test := range []struct {
		name     string
		count    int
		modify   func([]string)
		complete bool
	}{
		{"wrong order", WindowedFIFOMessageCount, func(values []string) { values[0], values[1] = values[1], values[0] }, true},
		{"wrong final message", WindowedFIFOMessageCount, func(values []string) { values[len(values)-1] = "wrong" }, true},
		{"missing final message", WindowedFIFOMessageCount - 1, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			values := make([]string, test.count)
			for index := range values {
				values[index] = fmt.Sprintf("m%d", index+1)
			}
			if test.modify != nil {
				test.modify(values)
			}
			library := dissy.NewLibrary()
			library.Register[windowedFIFOApplication]("base")
			library.RegisterFactory("FIFOR", func() *windowedOutputFixture { return &windowedOutputFixture{values: values} })
			party := dissy.NewParty("P2", library)
			run := connectTestParties(t, []*dissy.Party{party})
			root := dissy.Endpoint{SID: "/base", Party: "P2"}
			mustDemoStep(t, run, root)
			mustDemoStep(t, run, dissy.Endpoint{SID: "/base/fifo", Party: "P2"})
			mustDemoStep(t, run, root)
			result, complete := party.GetAs[bool]("result")
			if result || complete != test.complete {
				t.Fatalf("result = %v, %v; want false, %v", result, complete, test.complete)
			}
		})
	}
}
