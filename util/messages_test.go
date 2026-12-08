package util_test

import (
	"context"
	"fmt"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

type source struct {
	dissy.Ports
	body any
}

func (machine *source) Activate(schedule *dissy.Schedule) {
	schedule.Send("Observer", "vote", machine.body)
	schedule.Terminate()
}

type observer struct {
	dissy.Ports
	started dissy.Once
}

func (machine *observer) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		for _, party := range []dissy.ID{"P1", "P2", "P3", "P4", "P5", "P6", "P7", "P8", "P9", "P10"} {
			schedule.Listen(party, "vote")
		}
	}
}

func TestMessageFromAtLeastCountsDistinctPartiesAndReadsWithoutConsuming(t *testing.T) {
	transport, scheduler := dissy.NewInMemoryTransport(), dissy.NewFIFOScheduler()
	for index, body := range []any{"A", "B", "A", "B", 42,
		dissy.Body(`{ "a": 1, "b": 2 }`), dissy.Body(`{"a":1,"b":2}`),
		dissy.Body(`{"b":2,"a":1}`), dissy.Body(`1`), dissy.Body(`1.0`),
	} {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *source { return &source{body: body} })
		party := dissy.NewParty(dissy.ID(fmt.Sprintf("P%d", index+1)), library)
		party.SetTransport(transport)
		scheduler.Attach(party)
	}
	machine := &observer{}
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() *observer { return machine })
	party := dissy.NewParty("Observer", library)
	party.SetTransport(transport)
	scheduler.Attach(party)
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name      string
		parties   []dissy.ID
		mid       dissy.ID
		threshold int
		want      string
		found     bool
	}{
		{"threshold", []dissy.ID{"P1", "P2", "P3", "P4"}, "vote", 2, `"A"`, true},
		{"list order resolves ties", []dissy.ID{"P2", "P4", "P1", "P3"}, "vote", 2, `"B"`, true},
		{"not enough agreement", []dissy.ID{"P1", "P2", "P3", "P4"}, "vote", 3, "", false},
		{"duplicates count once", []dissy.ID{"P1", "P1"}, "vote", 2, "", false},
		{"missing message", []dissy.ID{"P1", "P2"}, "absent", 1, "", false},
		{"empty list", nil, "vote", 1, "", false},
		{"number", []dissy.ID{"P5"}, "vote", 1, "42", true},
		{"opaque object", []dissy.ID{"P6", "P7"}, "vote", 2, `{"a":1,"b":2}`, true},
		{"object order is distinct", []dissy.ID{"P6", "P8"}, "vote", 2, "", false},
		{"number spelling is distinct", []dissy.ID{"P9", "P10"}, "vote", 2, "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			for range 2 {
				got, found := util.MessageFromAtLeast(machine.Messages, test.parties, test.mid, test.threshold)
				if string(got) != test.want || found != test.found {
					t.Fatalf("got (%q, %v), want (%q, %v)", got, found, test.want, test.found)
				}
			}
		})
	}
}

func TestMessageFromAtLeastRejectsNonpositiveThreshold(t *testing.T) {
	for _, threshold := range []int{0, -1} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("accepted threshold %d", threshold)
				}
			}()
			util.MessageFromAtLeast(dissy.Messages{}, nil, "vote", threshold)
		}()
	}
}
