package dissy

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCrashDuringCheckpointKeepsPublishedActionAndDropsLaterAction(t *testing.T) {
	party := rootStreamParty(t, t.TempDir())
	t.Cleanup(func() { _ = party.persist.Close() })
	initial, err := party.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	want := party.History("/base")
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	party.persist.beforeCheckpoint = func() { close(entered); <-release }
	if err := party.RequestSnapshot(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("checkpoint did not reach writer")
	}
	party.domain.checkpointMu.Lock()
	oldRequest := party.domain.checkpoint
	party.domain.checkpointMu.Unlock()
	// This complete action is after the marker. Its outputs must disappear
	// even if an interrupted writer could have appended some of its bytes.
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	crashed := make(chan error, 1)
	go func() { crashed <- party.Crash() }()
	select {
	case <-oldRequest.done:
		if !errors.Is(oldRequest.err, ErrActionUnavailable) {
			t.Fatalf("old request: %v", oldRequest.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("crash did not invalidate old request")
	}
	select {
	case err := <-crashed:
		t.Fatalf("crash raced disk publication: %v", err)
	default:
	}
	unblock()
	select {
	case err := <-crashed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("crash stuck")
	}
	finishIncrementalReplay(t, party)
	if got := party.History("/base"); !eventsEqual(got, want) {
		t.Fatalf("recovered wrong prefix: %v", got)
	}
	if party.Persisted().Generation <= initial.Generation {
		t.Fatal("lost in-flight committed checkpoint")
	}
	if party.Failure() != nil || party.PersistencePending() {
		t.Fatalf("stale completion damaged recovered Party: %v", party.Failure())
	}
	stream := party.Stream("items")
	for range 2 {
		if _, ok := stream.Next(); !ok {
			t.Fatal("lost committed output")
		}
	}
	if _, ok := stream.Next(); ok {
		t.Fatal("recovered a later uncommitted output")
	}
}

type panicOnPersistentInput struct{}

func (*panicOnPersistentInput) GetMenu(view *EmulatorView) EmulatorMenu {
	if len(view.NewInputs) != 0 {
		panic("bad emulator input")
	}
	return nil
}

func (*panicOnPersistentInput) Activate(EmulatorChoice, Schedules) { panic("no choices offered") }

func TestBackgroundPersistenceReportsEmulatorPanic(t *testing.T) {
	library := NewLibrary()
	library.RegisterFactory("base", func() *emulatorTestApplication {
		return &emulatorTestApplication{sessions: []ID{"joint"}}
	})
	library.RegisterEmulator("Joint", NewEmulator(func() Emulator { return &panicOnPersistentInput{} }))
	party := NewParty("P1", library)
	party.SetTransport(NewInMemoryTransport())
	persist, err := NewPersist(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = persist.Close() })
	if err := party.SetPersist(persist); err != nil {
		t.Fatal(err)
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := party.Snapshot(); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "bad emulator input") {
			t.Fatalf("checkpoint error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("background panic stranded checkpoint")
	}
	if party.Failure() == nil || party.PersistencePending() {
		t.Fatal("emulator failure did not reach Party boundary")
	}
}
