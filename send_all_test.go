package dissy

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

type sendAllMachine struct {
	Ports
	parties  []ID
	listen   bool
	schedule *Schedule
}

func (machine *sendAllMachine) Activate(schedule *Schedule) {
	machine.schedule = schedule
	if machine.listen {
		schedule.ListenAs[string](machine.Me(), "message")
	}
	schedule.SendAll(machine.parties, "message", "hello")
}

func TestSendAllRecordsListOrderAndHandsOffToSelf(t *testing.T) {
	targets := []ID{"P3", "P1", "P2"}
	machine := &sendAllMachine{parties: targets, listen: true}
	library := NewLibrary()
	library.RegisterFactory("base", func() *sendAllMachine { return machine })
	party := NewParty("P1", library)
	party.SetTransport(NewInMemoryTransport())
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	var sent []ID
	for _, event := range party.History("/base") {
		if event.Kind == EventSend {
			sent = append(sent, event.To.Party)
		}
	}
	if !slices.Equal(sent, targets) {
		t.Fatalf("Send call order = %v, want %v", sent, targets)
	}
	if body, ok := machine.Messages.GetAs[string]("P1", "message"); !ok || body != "hello" {
		t.Fatalf("self handoff = %q, %v", body, ok)
	}
	if len(party.Outgoing()) != 2 {
		t.Fatalf("remote outgoing = %v, want two messages", party.Outgoing())
	}
	// Even an empty fan-out must not make an expired Schedule usable.
	if err := setupError(func() { machine.schedule.SendAll([]ID{}, "later", "hello") }); err == nil {
		t.Fatal("expired SendAll did not panic")
	}
}

func TestSendAllUsesOrdinarySendValidationWithoutPublishingPrefix(t *testing.T) {
	for _, test := range []struct {
		name    string
		parties []ID
		want    string
	}{
		{"self without listen", []ID{"P2", "P1"}, "without an earlier listen"},
		{"duplicate receiver", []ID{"P2", "P2"}, "more than once"},
		{"invalid receiver", []ID{"P2", "not-valid"}, "invalid receiver"},
	} {
		t.Run(test.name, func(t *testing.T) {
			library := NewLibrary()
			library.RegisterFactory("base", func() *sendAllMachine {
				return &sendAllMachine{parties: test.parties}
			})
			party := NewParty("P1", library)
			party.SetTransport(NewInMemoryTransport())
			var failure any
			func() {
				defer func() { failure = recover() }()
				_ = party.Step("/base")
			}()
			if failure == nil || !strings.Contains(fmt.Sprint(failure), test.want) {
				t.Fatalf("panic = %v, want %q", failure, test.want)
			}
			if len(party.History("/base")) != 0 || len(party.Outgoing()) != 0 || party.Failure() == nil {
				t.Fatal("invalid fan-out published a prefix or left the Party operational")
			}
		})
	}
}
