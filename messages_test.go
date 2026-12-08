package dissy

import (
	"iter"
	"reflect"
	"slices"
	"testing"
)

type iteratorKey struct {
	From ID
	MID  ID
}

func iteratorKeys(sequence iter.Seq2[ID, ID]) []iteratorKey {
	var keys []iteratorKey
	for from, mid := range sequence {
		keys = append(keys, iteratorKey{from, mid})
	}
	return keys
}

type iteratorReport struct {
	All    []iteratorKey
	Unread []iteratorKey
	Bodies []string
}

type iteratorReceiver struct {
	Ports
	started Once
	limit   int
}

func (machine *iteratorReceiver) Activate(schedule *Schedule) {
	if machine.started.First() {
		for _, key := range []iteratorKey{{"P1", "2"}, {"P1", "10"}, {"P1", "1"}, {"P2", "1"}} {
			schedule.ListenAs[string](key.From, key.MID)
		}
		return
	}
	// Listing or reading messages must not consume the unread cursor.
	report := iteratorReport{All: iteratorKeys(machine.Messages.All())}
	for from, mid := range machine.Messages.All() {
		body, _ := machine.Messages.Get(from, mid)
		body[0] = '!' // A caller-owned Body cannot mutate the stored value.
	}
	copyOfMessages := machine.Messages
	for from, mid := range copyOfMessages.Unread() {
		report.Unread = append(report.Unread, iteratorKey{from, mid})
		body, _ := machine.Messages.GetAs[string](from, mid)
		report.Bodies = append(report.Bodies, body)
		if len(report.Unread) == machine.limit {
			break
		}
	}
	schedule.Output("report", report)
}

type iteratorSender struct {
	Ports
	started Once
}

func (machine *iteratorSender) Activate(schedule *Schedule) {
	if !machine.started.First() {
		return
	}
	mids := []ID{"1"}
	if machine.Me() == "P1" {
		mids = []ID{"1", "2", "10"}
	}
	for _, mid := range mids {
		schedule.Send("P3", mid, string(machine.Me())+":"+string(mid))
	}
}

func TestMessageIteratorsSortAtActivationAndRetainUnreadAcrossBatches(t *testing.T) {
	firstBatch := []iteratorKey{{"P1", "10"}, {"P1", "2"}, {"P2", "1"}}
	for _, reverse := range []bool{false, true} {
		name := "forward receives"
		if reverse {
			name = "reverse receives"
		}
		t.Run(name, func(t *testing.T) {
			transport := NewInMemoryTransport()
			scheduler := NewScheduler()
			machine := &iteratorReceiver{limit: 1}
			receiver := untilIdleParty(t, "P3", scheduler, transport, machine)
			p1 := untilIdleParty(t, "P1", scheduler, transport, &iteratorSender{})
			p2 := untilIdleParty(t, "P2", scheduler, transport, &iteratorSender{})
			step := func(party *Party) {
				t.Helper()
				if err := party.Step("/base"); err != nil {
					t.Fatal(err)
				}
			}
			step(receiver)
			step(p1)
			step(p2)
			if keys := iteratorKeys(machine.Messages.All()); len(keys) != 0 {
				t.Fatalf("iterator exposed messages still in Party.Incoming: %v", keys)
			}
			admit := func(key iteratorKey) {
				t.Helper()
				if err := receiver.Receive(MessageKey{SID: "/base", From: key.From, To: "P3", MID: key.MID}); err != nil {
					t.Fatal(err)
				}
			}
			order := slices.Clone(firstBatch)
			if reverse {
				slices.Reverse(order)
			}
			for _, key := range order {
				admit(key)
			}
			if keys := iteratorKeys(machine.Messages.All()); len(keys) != 0 {
				t.Fatalf("Receive published an unsorted partial activation batch: %v", keys)
			}
			step(receiver)
			check := func(want iteratorReport) {
				t.Helper()
				got, ok := receiver.NextAs[iteratorReport]("report")
				if !ok || !reflect.DeepEqual(got, want) {
					t.Fatalf("report = %+v, %v; want %+v", got, ok, want)
				}
			}
			check(iteratorReport{All: firstBatch, Unread: firstBatch[:1], Bodies: []string{"P1:10"}})

			// This smaller key belongs after the old prefix, including its unread tail.
			admit(iteratorKey{"P1", "1"})
			if got := iteratorKeys(machine.Messages.All()); !slices.Equal(got, firstBatch) {
				t.Fatalf("published prefix changed between activations: %v", got)
			}
			all := append(slices.Clone(firstBatch), iteratorKey{"P1", "1"})
			step(receiver)
			check(iteratorReport{All: all, Unread: firstBatch[1:2], Bodies: []string{"P1:2"}})
			step(receiver)
			check(iteratorReport{All: all, Unread: firstBatch[2:], Bodies: []string{"P2:1"}})
			step(receiver)
			check(iteratorReport{All: all, Unread: all[3:], Bodies: []string{"P1:1"}})
			step(receiver)
			check(iteratorReport{All: all})
		})
	}
}

type iteratorSelfMachine struct {
	Ports
	round int
}

func (machine *iteratorSelfMachine) Activate(schedule *Schedule) {
	if machine.round == 0 {
		for _, mid := range []ID{"a", "b", "c"} {
			schedule.Listen(machine.Me(), mid)
		}
		schedule.Send(machine.Me(), "c", "third")
		schedule.Send(machine.Me(), "b", "second")
	} else if machine.round == 1 {
		schedule.Send(machine.Me(), "a", "first")
	}
	all := iteratorKeys(machine.Messages.All())
	for _, mid := range machine.Messages.Unread() {
		schedule.Output("seen", mid)
		break
	}
	schedule.Output("all", all)
	machine.round++
}

func TestMessageIteratorsReplayConsumedCursorAndPendingSelfBatchWithTLS(t *testing.T) {
	directory := t.TempDir()
	material := newTestTLSMaterial(t, "P1")
	library := NewLibrary()
	library.Register[iteratorSelfMachine]("base")
	party, _ := preparedBaseQUICParty(t, library, directory, material)
	for range 2 {
		if err := party.Step("/base"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	// b was consumed; c is unread; a was self-sent after the second ingress cut.
	restored, _ := preparedBaseQUICParty(t, library, directory, material)
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := restored.Step("/base"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := restored.Snapshot(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []ID{"b", "c", "a"} {
		if got, ok := restored.NextAs[ID]("seen"); !ok || got != want {
			t.Fatalf("seen = %q, %v; want %q", got, ok, want)
		}
	}
	if _, ok := restored.Next("seen"); ok {
		t.Fatal("replay duplicated a consumed message")
	}
	for _, want := range [][]iteratorKey{
		nil,
		{{"P1", "b"}, {"P1", "c"}},
		{{"P1", "b"}, {"P1", "c"}, {"P1", "a"}},
	} {
		if got, ok := restored.NextAs[[]iteratorKey]("all"); !ok || !slices.Equal(got, want) {
			t.Fatalf("All = %v, %v; want %v", got, ok, want)
		}
	}
}

func TestMessageIteratorsZeroValueAndSharedCursor(t *testing.T) {
	var messages Messages
	if len(iteratorKeys(messages.All())) != 0 || len(iteratorKeys(messages.Unread())) != 0 {
		t.Fatal("zero Messages was not empty")
	}
	// A sequence can be reused, and copies of Messages share consumption.
	store := &messageStore{ordered: []localMessageKey{{from: "P1", mid: "a"}, {from: "P2", mid: "b"}}}
	messages = Messages{store: store}
	unread := messages.Unread()
	for range unread {
		break
	}
	copyOfMessages := messages
	if got := iteratorKeys(copyOfMessages.Unread()); !slices.Equal(got, []iteratorKey{{"P2", "b"}}) {
		t.Fatalf("copy did not retain the cursor: %v", got)
	}
	if len(iteratorKeys(unread)) != 0 || len(iteratorKeys(messages.All())) != 2 {
		t.Fatal("reused Unread repeated messages or consumed the All view")
	}
}
