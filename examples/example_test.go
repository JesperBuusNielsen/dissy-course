package examples

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// testExecution collects inspections only for assertions in these tests.
// Example construction itself returns ordinary Parties, without a runner.
type testExecution struct {
	parties   []*dissy.Party
	scheduler *dissy.Scheduler
}

func TestConstructorsPrepareBaseApplications(t *testing.T) {
	for _, test := range []struct {
		name      string
		construct func() []*dissy.Party
		count     int
	}{
		{name: "fifo", construct: ConstructFIFOParties, count: 2},
		{name: "notfifo", construct: ConstructNotFIFOParties, count: 2},
		{name: "fifo messages", construct: ConstructFIFOMessageParties, count: 2},
		{name: "windowed FIFO", construct: ConstructWindowedFIFOParties, count: 2},
		{name: "notfifo messages", construct: ConstructNotFIFOMessageParties, count: 2},
		{name: "causal delivery", construct: ConstructCausalDeliveryParties, count: 3},
		{name: "bracha", construct: ConstructBrachaParties, count: 4},
		{name: "bracha puzzle", construct: ConstructBrachaPuzzleParties, count: 4},
		{name: "bracha32", construct: ConstructBracha32Parties, count: 3},
		{name: "bracha33", construct: ConstructBracha33Parties, count: 3},
		{name: "svup", construct: ConstructSVUPParties, count: 4},
		{name: "aba", construct: ConstructABAParties, count: 4},
		{name: "multisession", construct: ConstructMultisessionParties, count: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			parties := test.construct()
			if len(parties) != test.count {
				t.Fatalf("constructed %d Parties, want %d", len(parties), test.count)
			}
			for _, party := range parties {
				want := dissy.Endpoint{SID: "/base", Party: party.Me()}
				if endpoints := party.Endpoints(); len(endpoints) != 1 || endpoints[0] != want {
					t.Fatalf("%s Actors = %v, want only %v", party.Me(), endpoints, want)
				}
				if protocol, ok := party.Protocol("/base"); !ok || protocol != "base" {
					t.Fatalf("%s base protocol = %q, %v; want base, true", party.Me(), protocol, ok)
				}
				if history := party.History("/base"); len(history) != 0 {
					t.Fatalf("%s base activated during construction: %v", party.Me(), history)
				}
			}
		})
	}
}

func connectTestParties(t *testing.T, parties []*dissy.Party) *testExecution {
	t.Helper()
	run := &testExecution{parties: parties, scheduler: dissy.NewScheduler()}
	transport := dissy.NewInMemoryTransport()
	for _, party := range parties {
		party.SetTransport(transport)
		run.scheduler.Attach(party)
	}
	return run
}

func (run *testExecution) party(id dissy.ID) *dissy.Party {
	for _, party := range run.parties {
		if party.Me() == id {
			return party
		}
	}
	panic(fmt.Sprintf("test party %q is missing", id))
}

func (run *testExecution) Step(endpoint dissy.Endpoint) error {
	return run.scheduler.Execute(dissy.Action{Kind: dissy.ActionStep, Party: endpoint.Party, SID: endpoint.SID})
}
func (run *testExecution) Deliver(key dissy.MessageKey) error {
	return run.scheduler.Execute(dissy.Action{Kind: dissy.ActionReceive, Party: key.To, SID: key.SID, Message: key})
}
func (run *testExecution) Instruct(endpoint dissy.Endpoint, instruction dissy.SendInstruction) error {
	return run.party(endpoint.Party).Instruct(endpoint.SID, instruction)
}
func (run *testExecution) Terminated(endpoint dissy.Endpoint) bool {
	return run.party(endpoint.Party).Terminated(endpoint.SID)
}
func (run *testExecution) Stepable(endpoint dissy.Endpoint) bool {
	return run.party(endpoint.Party).Stepable(endpoint.SID)
}
func (run *testExecution) Protocol(endpoint dissy.Endpoint) (dissy.ID, bool) {
	return run.party(endpoint.Party).Protocol(endpoint.SID)
}
func (run *testExecution) Endpoints() []dissy.Endpoint {
	var result []dissy.Endpoint
	for _, party := range run.parties {
		result = append(result, party.Endpoints()...)
	}
	return result
}
func (run *testExecution) Deliverable() []dissy.MessageKey {
	var result []dissy.MessageKey
	for _, party := range run.parties {
		result = append(result, party.Receivable()...)
	}
	slices.SortFunc(result, func(a, b dissy.MessageKey) int { return cmp.Compare(a.String(), b.String()) })
	return result
}
func (run *testExecution) OpenListens() []dissy.MessageKey {
	var result []dissy.MessageKey
	for _, party := range run.parties {
		result = append(result, party.OpenListens()...)
	}
	return result
}
func (run *testExecution) Outgoing() []dissy.Event {
	var result []dissy.Event
	for _, party := range run.parties {
		result = append(result, party.Outgoing()...)
	}
	return result
}
func randomExecution(t *testing.T, run *testExecution, seed int64, limit int) {
	t.Helper()
	random := rand.New(rand.NewSource(seed))
	for count := 0; count < limit; count++ {
		actions := run.scheduler.Actions()
		if len(actions) == 0 {
			return
		}
		if err := run.scheduler.Execute(actions[random.Intn(len(actions))]); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatalf("execution exceeded %d actions", limit)
}

func outputString(t *testing.T, party *dissy.Party, child dissy.ID, mid dissy.ID) string {
	t.Helper()
	for _, event := range party.History("/base") {
		if event.Kind == dissy.EventOutput && event.From.SID == dissy.BaseSID.Child(child) && event.MID == mid {
			var value string
			if err := json.Unmarshal(event.Body, &value); err != nil {
				t.Fatal(err)
			}
			return value
		}
	}
	t.Fatalf("%s has no %s output from %s", party.Me(), mid, child)
	return ""
}

func mustDemoStep(t *testing.T, run *testExecution, endpoint dissy.Endpoint) {
	t.Helper()
	if err := run.Step(endpoint); err != nil {
		t.Fatal(err)
	}
}
