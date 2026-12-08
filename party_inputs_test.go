package dissy

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type rootInputEcho struct{ Ports }

func (machine *rootInputEcho) Activate(schedule *Schedule) {
	for body, ok := machine.Inputs.Next("requests"); ok; body, ok = machine.Inputs.Next("requests") {
		schedule.Output("replies", body)
	}
}

func inputTestParty(t *testing.T, directory string) *Party {
	t.Helper()
	library := NewLibrary()
	library.Register[rootInputEcho]("base")
	party := NewParty("P1", library)
	party.SetTransport(NewInMemoryTransport())
	if directory != "" {
		persist, err := NewPersist(directory)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = persist.Close() })
		if err := party.SetPersist(persist); err != nil {
			t.Fatal(err)
		}
	}
	return party
}

func TestPartyInputRecordsOpaqueFIFOWithoutActivating(t *testing.T) {
	party := inputTestParty(t, "")
	body := Body(` { "hello" : [1,2] } `)
	changed := party.Changed()
	if err := party.Input("requests", body); err != nil {
		t.Fatal(err)
	}
	body[3] = '!'
	assertPartyChanged(t, changed)
	if err := party.Input("requests", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := party.Get("replies"); ok {
		t.Fatal("Input activated the application")
	}
	history := party.History("/base")
	if len(history) != 2 {
		t.Fatalf("input history = %v", history)
	}
	for _, event := range history {
		if event.Kind != EventInput || event.From != (Endpoint{Party: "P1"}) || event.To != (Endpoint{SID: "/base", Party: "P1"}) {
			t.Fatalf("unexpected root ingress: %+v", event)
		}
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`{"hello":[1,2]}`, `false`} {
		if got, ok := party.Next("replies"); !ok || string(got) != want {
			t.Fatalf("reply = %s, %v; want %s", got, ok, want)
		}
	}
}

func TestPartyInputRestoresPendingWorkAndDropsVolatileIngress(t *testing.T) {
	directory := t.TempDir()
	party := inputTestParty(t, directory)
	if err := party.Input("requests", "already processed"); err != nil {
		t.Fatal(err)
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, ok := party.Get("replies"); ok {
		t.Fatal("unpersisted reply was exposed")
	}
	if err := party.Input("requests", "durable pending input"); err != nil {
		t.Fatal(err)
	}
	changed := party.Changed()
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	assertPartyChanged(t, changed)
	wantHistory := party.History("/base")
	if err := party.Input("requests", "volatile input"); err != nil {
		t.Fatal(err)
	}
	if err := party.persist.Close(); err != nil {
		t.Fatal(err)
	}

	restored := inputTestParty(t, directory)
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	if got := restored.History("/base"); !eventsEqual(got, wantHistory) {
		t.Fatalf("restored history = %v; want %v", got, wantHistory)
	}
	if got, ok := restored.NextAs[string]("replies"); !ok || got != "already processed" {
		t.Fatalf("restored reply = %q, %v", got, ok)
	}
	if err := restored.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, ok := restored.Next("replies"); ok {
		t.Fatal("new replay-derived reply appeared before persistence")
	}
	if _, err := restored.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if got, ok := restored.NextAs[string]("replies"); !ok || got != "durable pending input" {
		t.Fatalf("resumed pending input = %q, %v", got, ok)
	}
	if _, ok := restored.Next("replies"); ok {
		t.Fatal("volatile ingress survived or processed ingress was replayed twice")
	}
}

func TestRootInputReplayRequiresItsOwnPartyBoundary(t *testing.T) {
	for _, source := range []Endpoint{
		{},
		{Party: "P2"},
		{SID: "/other", Party: "P1"},
		{SID: "/base/child", Party: "P1"},
	} {
		party := inputTestParty(t, "")
		root := party.actor("/base")
		event := Event{Kind: EventInput, From: source, To: root.endpoint, MID: "requests", Body: encodeBody("value")}
		if err := replayInput(root, event); err == nil {
			t.Fatalf("accepted external root input from %+v", source)
		}
		if len(root.inputs.values) != 0 {
			t.Fatal("rejected root input modified its stream")
		}
	}
}

func TestPartyInputWaitsForRecoveryAndNotifiesOnCompletion(t *testing.T) {
	party := inputTestParty(t, t.TempDir())
	if err := party.Input("requests", "before crash"); err != nil {
		t.Fatal(err)
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if err := party.Crash(); err != nil {
		t.Fatal(err)
	}
	changed := party.Changed()
	if err := party.Input("requests", "too soon"); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("Input during replay = %v", err)
	}
	select {
	case <-changed:
		t.Fatal("unavailable input signalled a change and could make a retry waiter spin")
	default:
	}
	finishIncrementalReplay(t, party)
	assertPartyChanged(t, changed)
	if err := party.Input("requests", "after recovery"); err != nil {
		t.Fatal(err)
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"before crash", "after recovery"} {
		if got, ok := party.NextAs[string]("replies"); !ok || got != want {
			t.Fatalf("reply = %q, %v; want %q", got, ok, want)
		}
	}
}

type blockingRootInput struct {
	Ports
	entered chan struct{}
	release chan struct{}
	blocked bool
}

func (machine *blockingRootInput) Activate(schedule *Schedule) {
	var seen []int
	if value, ok := machine.Inputs.NextAs[int]("requests"); ok {
		seen = append(seen, value)
	}
	if !machine.blocked {
		machine.blocked = true
		close(machine.entered)
		<-machine.release
	}
	for value, ok := machine.Inputs.NextAs[int]("requests"); ok; value, ok = machine.Inputs.NextAs[int]("requests") {
		seen = append(seen, value)
	}
	schedule.Output("replies", seen)
}

func TestPartyInputCannotEnterAnActiveFrozenView(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	library := NewLibrary()
	library.RegisterFactory("base", func() *blockingRootInput {
		return &blockingRootInput{entered: entered, release: release}
	})
	party := NewParty("P1", library)
	party.SetTransport(NewInMemoryTransport())
	if err := party.Input("requests", 1); err != nil {
		t.Fatal(err)
	}
	stepDone := make(chan error, 1)
	go func() { stepDone <- party.Step("/base") }()
	assertPartyChanged(t, entered)
	inputStarted, inputDone := make(chan struct{}), make(chan error, 1)
	go func() {
		close(inputStarted)
		inputDone <- party.Input("requests", 2)
	}()
	<-inputStarted
	select {
	case err := <-inputDone:
		t.Fatalf("Input entered an active root: %v", err)
	default:
	}
	close(release)
	for _, done := range []<-chan error{stepDone, inputDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("root input or activation did not finish")
		}
	}
	if got, ok := party.NextAs[[]int]("replies"); !ok || !reflect.DeepEqual(got, []int{1}) {
		t.Fatalf("active view = %v, %v", got, ok)
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if got, ok := party.NextAs[[]int]("replies"); !ok || !reflect.DeepEqual(got, []int{2}) {
		t.Fatalf("next view = %v, %v", got, ok)
	}
}

func TestPartyInputWakesRunningSchedulerAndAllObservers(t *testing.T) {
	party := inputTestParty(t, t.TempDir())
	scheduler := NewScheduler()
	scheduler.Attach(party)
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	watchers := []<-chan struct{}{party.Changed(), party.Changed()}
	if err := party.Input("requests", "wake up"); err != nil {
		t.Fatal(err)
	}
	for _, changed := range watchers {
		assertPartyChanged(t, changed)
	}
	for {
		changed := party.Changed()
		if got, ok := party.GetAs[string]("replies"); ok {
			if got != "wake up" {
				t.Fatalf("reply = %q", got)
			}
			break
		}
		assertPartyChanged(t, changed)
	}
}

func assertPartyChanged(t *testing.T, changed <-chan struct{}) {
	t.Helper()
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("Party notification did not arrive")
	}
}
