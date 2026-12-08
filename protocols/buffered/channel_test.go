package buffered_test

import (
	"context"
	"slices"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/buffered"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

type application struct {
	dissy.Ports
	started dissy.Once
	config  buffered.Config
	values  []dissy.Body
}

func (machine *application) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("channel", "BufferedChannel")
		schedule.Input("channel", "config", machine.config)
		for _, body := range machine.values {
			schedule.Input("channel", "outgoing", body)
		}
	}
	for body, ok := machine.Outputs.Next("channel", "arrivals"); ok; body, ok = machine.Outputs.Next("channel", "arrivals") {
		schedule.Output("arrivals", body)
	}
}

func party(id, peer dissy.ID, window int, values []dissy.Body) *dissy.Party {
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() *application {
		return &application{config: buffered.Config{Peer: peer, Window: window}, values: values}
	})
	library.Register[buffered.BufferedChannel]()
	return dissy.NewParty(id, library)
}

func connect(parties ...*dissy.Party) *dissy.Scheduler {
	scheduler := dissy.NewScheduler()
	transport := dissy.NewInMemoryTransport()
	for _, party := range parties {
		party.SetTransport(transport)
		scheduler.Attach(party)
	}
	return scheduler
}

func step(t *testing.T, scheduler *dissy.Scheduler, party dissy.ID, sid dissy.SID) {
	t.Helper()
	if err := scheduler.Execute(dissy.Action{Kind: dissy.ActionStep, Party: party, SID: sid}); err != nil {
		t.Fatal(err)
	}
}

func TestBufferedChannelReordersAndRefillsBeforeEarlierMessagesArrive(t *testing.T) {
	values := []dissy.Body{[]byte(`"first"`), []byte(`{"second":2}`), []byte(`null`), []byte(`[4,true]`)}
	sender := party("P1", "P2", 3, values)
	receiver := party("P2", "P1", 3, nil)
	scheduler := connect(sender, receiver)
	for _, id := range []dissy.ID{"P1", "P2"} {
		step(t, scheduler, id, "/base")
		step(t, scheduler, id, "/base/channel")
	}
	key := func(n int) dissy.MessageKey {
		return dissy.MessageKey{SID: "/base/channel", From: "P1", To: "P2", MID: util.ToID(n)}
	}
	if slices.Contains(receiver.Receivable(), key(4)) {
		t.Fatal("message 4 was admitted outside the initial window")
	}
	for _, n := range []int{3, 4, 2, 1} {
		if err := scheduler.Execute(dissy.Action{Kind: dissy.ActionReceive, Party: "P2", SID: "/base/channel", Message: key(n)}); err != nil {
			t.Fatal(err)
		}
		step(t, scheduler, "P2", "/base/channel")
		step(t, scheduler, "P2", "/base")
		body, ok := receiver.Next("arrivals")
		if !ok || string(body) != string(values[n-1]) {
			t.Fatalf("arrival %d = %s, %v; want %s", n, body, ok, values[n-1])
		}
		if got := len(receiver.OpenListens()); got != 3 {
			t.Fatalf("open listens = %d, want 3", got)
		}
	}
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := receiver.Next("arrivals"); ok {
		t.Fatal("repeated an output without new ingress")
	}
}

func TestBufferedChannelLoopbackHandlesMoreThanOneWindow(t *testing.T) {
	for _, window := range []int{1, 3, 0} {
		values := make([]dissy.Body, 27)
		for n := range values {
			values[n] = []byte(util.ToID(n + 1))
		}
		self := party("P1", "P1", window, values)
		scheduler := connect(self)
		if err := scheduler.RunUntilIdle(context.Background()); err != nil {
			t.Fatal(err)
		}
		var got []int
		for n, ok := self.NextAs[int]("arrivals"); ok; n, ok = self.NextAs[int]("arrivals") {
			got = append(got, n)
		}
		slices.Sort(got)
		if len(got) != len(values) {
			t.Fatalf("window %d delivered %d of %d bodies", window, len(got), len(values))
		}
		for n, value := range got {
			if value != n+1 {
				t.Fatalf("loopback duplicated or lost a value: %v", got)
			}
		}
	}
}
