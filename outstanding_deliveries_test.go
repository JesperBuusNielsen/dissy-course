package dissy

import (
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"
)

type deliveryTestString string

var deliveryDecodeCount atomic.Int64

func (value *deliveryTestString) UnmarshalJSON(body []byte) error {
	deliveryDecodeCount.Add(1)
	return json.Unmarshal(body, (*string)(value))
}

type deliveryTestMachine struct {
	Ports
	started Once
}

func (machine *deliveryTestMachine) Activate(schedule *Schedule) {
	if !machine.started.First() {
		return
	}
	if machine.Me() == "P1" {
		schedule.Send("P2", "good", "value")
		schedule.Send("P2", "bad", 7)
		schedule.Send("P2", "noListen", "value")
		return
	}
	schedule.ListenAs[deliveryTestString]("P1", "good")
	schedule.ListenAs[deliveryTestString]("P1", "bad")
}

func TestOutstandingDeliveriesFollowListenMatchAndReceive(t *testing.T) {
	transport := NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	newParty := func(id ID) *Party {
		t.Helper()
		library := NewLibrary()
		library.RegisterFactory("base", func() *deliveryTestMachine { return &deliveryTestMachine{} })
		party := NewParty(id, library)
		party.SetTransport(transport)
		persist, err := NewPersist(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = persist.Close() })
		if err := party.SetPersist(persist); err != nil {
			t.Fatal(err)
		}
		return party
	}
	sender, receiver := newParty("P1"), newParty("P2")
	bad := MessageKey{SID: "/base", From: "P1", To: "P2", MID: "bad"}
	good := MessageKey{SID: "/base", From: "P1", To: "P2", MID: "good"}
	check := func(want ...MessageKey) {
		t.Helper()
		if got := receiver.OutstandingDeliveries(); !slices.Equal(got, want) {
			t.Fatalf("outstanding deliveries = %v, want %v", got, want)
		}
	}

	if err := sender.Step("/base"); err != nil {
		t.Fatal(err)
	}
	check()
	if err := receiver.Step("/base"); err != nil {
		t.Fatal(err)
	}
	before := deliveryDecodeCount.Load()
	check(bad, good) // Send publication still awaits a checkpoint.
	if len(receiver.Receivable()) != 0 || deliveryDecodeCount.Load() != before {
		t.Fatal("observing a tentative send decoded its body or made it receivable")
	}
	if got := sender.OutstandingDeliveries(); len(got) != 0 {
		t.Fatalf("sender saw deliveries addressed to another party: %v", got)
	}
	if _, err := sender.Snapshot(); err != nil {
		t.Fatal(err)
	}
	check(good)
	if !slices.Contains(receiver.OpenListens(), bad) || !slices.Contains(receiver.Receivable(), good) {
		t.Fatal("matcher must retain the rejected listen and offer the accepted message")
	}
	after := deliveryDecodeCount.Load()
	if after < before+2 {
		t.Fatal("matcher did not check both bodies")
	}
	copyOfKeys := receiver.OutstandingDeliveries()
	copyOfKeys[0].MID = "mutated"
	check(good)
	if deliveryDecodeCount.Load() != after {
		t.Fatal("observing deliveries repeated a user decoder")
	}
	if err := receiver.Receive(good); err != nil {
		t.Fatal(err)
	}
	check() // Delivery is complete even while its durable ACK is outstanding.
	if !slices.Contains(sender.Unacknowledged(), good) {
		t.Fatal("expected the send to await receiver persistence")
	}
	if _, err := receiver.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(sender.Unacknowledged(), good) {
		t.Fatal("published receive did not acknowledge the send")
	}
}
