package dissy

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

type rootStreamMachine struct {
	Ports
	step int
}

func (machine *rootStreamMachine) Activate(schedule *Schedule) {
	switch machine.step {
	case 0:
		schedule.Output("items", map[string]int{"value": 1})
		schedule.Output("items", "second")
	case 1:
		schedule.Output("items", true)
		schedule.Terminate()
	}
	machine.step++
}

func rootStreamParty(t *testing.T, directory string) *Party {
	t.Helper()
	library := NewLibrary()
	library.Register[rootStreamMachine]("base")
	party := NewParty("P1", library)

	party.SetTransport(NewInMemoryTransport())
	if directory != "" {
		persist, err := NewPersist(directory)
		if err != nil {
			t.Fatal(err)
		}
		if err := party.SetPersist(persist); err != nil {
			t.Fatal(err)
		}
	}
	return party
}

func TestPartyOutputsCloneBodiesAndShareOnlyDefaultCursor(t *testing.T) {
	party := NewParty("P1")
	party.SetTransport(NewInMemoryTransport())
	opaque, typed := party.Stream("items"), party.StreamAs[any]("items")
	if _, ok := party.Get("items"); ok {
		t.Fatal("output exists before root")
	}
	if _, ok := party.Next("items"); ok {
		t.Fatal("Next exists before root")
	}
	if _, ok := opaque.Next(); ok {
		t.Fatal("stream exists before root")
	}
	library := NewLibrary()
	library.Register[rootStreamMachine]("base")
	party.SetLibrary(library)
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	body, ok := party.Get("items")
	if !ok || string(body) != `{"value":1}` {
		t.Fatalf("Get = %s, %v", body, ok)
	}
	body[0] = '!'
	first, ok := party.GetAs[map[string]int]("items")
	if !ok || first["value"] != 1 {
		t.Fatalf("GetAs = %v, %v", first, ok)
	}
	first["value"] = 99
	if first, ok := party.NextAs[map[string]int]("items"); !ok || first["value"] != 1 {
		t.Fatalf("NextAs = %v, %v", first, ok)
	}
	for range 2 {
		if second, ok := party.GetAs[string]("items"); !ok || second != "second" {
			t.Fatalf("Get did not peek at the next unread output: %q, %v", second, ok)
		}
	}
	if second, ok := party.Next("items"); !ok || string(second) != `"second"` {
		t.Fatalf("shared Next = %s, %v", second, ok)
	}
	if _, ok := party.Next("items"); ok {
		t.Fatal("Next advanced beyond end")
	}
	streamFirst, ok := opaque.Next()
	if !ok || string(streamFirst) != `{"value":1}` {
		t.Fatalf("independent Stream = %s, %v", streamFirst, ok)
	}
	streamFirst[0] = '!'
	if first, ok := typed.Next(); !ok || !reflect.DeepEqual(first, map[string]any{"value": float64(1)}) {
		t.Fatalf("independent typed stream = %v, %v", first, ok)
	}
	if _, ok := party.Get("items"); ok {
		t.Fatal("an independent read reset the exhausted default cursor")
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if third, ok := party.GetAs[bool]("items"); !ok || !third {
		t.Fatalf("Get did not observe the newly appended output: %v, %v", third, ok)
	}
	if third, ok := party.NextAs[bool]("items"); !ok || !third {
		t.Fatalf("later NextAs = %v, %v", third, ok)
	}
	if _, ok := party.Next("items"); ok {
		t.Fatal("unexpected fourth output")
	}
	if second, ok := typed.Next(); !ok || second != "second" {
		t.Fatalf("stream second = %v, %v", second, ok)
	}
	if third, ok := typed.Next(); !ok || third != true {
		t.Fatalf("stream third = %v, %v", third, ok)
	}
	if _, ok := party.Get("items"); ok {
		t.Fatal("Get returned an already consumed output after termination")
	}
	if !party.Terminated("/base") {
		t.Fatal("root did not terminate")
	}
	if len(party.Outgoing()) != 0 || len(party.Incoming()) != 0 {
		t.Fatal("root output entered Transport")
	}
}

func TestRootOutputsReplayWithoutPersistingExternalReadCursors(t *testing.T) {
	directory := t.TempDir()
	party := rootStreamParty(t, directory)
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, ok := party.Next("items"); ok {
		t.Fatal("unpersisted output is available")
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if _, ok := party.Next("items"); !ok {
		t.Fatal("persisted output is unavailable")
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if value, ok := party.NextAs[string]("items"); !ok || value != "second" {
		t.Fatal("default read cursor did not advance")
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}

	restored := rootStreamParty(t, directory)
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(party.History("/base"), restored.History("/base"), equalEvents) {
		t.Fatal("root history changed on replay")
	}
	if !restored.Terminated("/base") {
		t.Fatal("root termination was not restored")
	}
	if first, ok := restored.GetAs[map[string]int]("items"); !ok || first["value"] != 1 {
		t.Fatalf("restored Get should peek at the reset cursor: %v, %v", first, ok)
	}
	if first, ok := restored.NextAs[map[string]int]("items"); !ok || first["value"] != 1 {
		t.Fatalf("restored cursor should start at first output: %v, %v", first, ok)
	}
	if second, ok := restored.NextAs[string]("items"); !ok || second != "second" {
		t.Fatalf("replayed second = %v, %v", second, ok)
	}
	if third, ok := restored.NextAs[bool]("items"); !ok || !third {
		t.Fatalf("replayed third = %v, %v", third, ok)
	}
	if _, ok := restored.Next("items"); ok {
		t.Fatal("replay duplicated root outputs")
	}
}

func TestPartyOutputsExposeOnlyThePersistedPrefix(t *testing.T) {
	party := rootStreamParty(t, t.TempDir())
	opaque, typed := party.Stream("items"), party.StreamAs[any]("items")
	assertUnavailable := func() {
		t.Helper()
		if _, ok := party.Get("items"); ok {
			t.Fatal("Get exposed an unpersisted or already consumed output")
		}
		if _, ok := party.GetAs[any]("items"); ok {
			t.Fatal("GetAs exposed an unpersisted or already consumed output")
		}
		if _, available, decoded := party.GetAsQ[any]("items"); available || decoded {
			t.Fatal("GetAsQ exposed an unpersisted or already consumed output")
		}
		if _, available := party.GetAsZ[any]("items"); available {
			t.Fatal("GetAsZ exposed an unpersisted or already consumed output")
		}
		if _, ok := party.Next("items"); ok {
			t.Fatal("Next exposed an unpersisted output")
		}
		if _, ok := party.NextAs[any]("items"); ok {
			t.Fatal("NextAs exposed an unpersisted output")
		}
		if _, ok := opaque.Next(); ok {
			t.Fatal("Stream exposed an unpersisted output")
		}
		if _, ok := typed.Next(); ok {
			t.Fatal("StreamAs exposed an unpersisted output")
		}
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, ok := party.Get("items"); ok {
		t.Fatal("Get exposed an unpersisted output")
	}
	if _, ok := party.GetAs[any]("items"); ok {
		t.Fatal("GetAs exposed an unpersisted output")
	}
	assertUnavailable()
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`{"value":1}`, `"second"`} {
		for name, read := range map[string]func() (Body, bool){"Next": func() (Body, bool) { return party.Next("items") }, "Stream": opaque.Next} {
			if got, ok := read(); !ok || string(got) != want {
				t.Fatalf("%s skipped an output while awaiting persistence: %s, %v; want %s", name, got, ok, want)
			}
		}
	}
	if got, ok := typed.Next(); !ok || !reflect.DeepEqual(got, map[string]any{"value": float64(1)}) {
		t.Fatalf("typed stream skipped its first output: %v, %v", got, ok)
	}
	if got, ok := typed.Next(); !ok || got != "second" {
		t.Fatalf("typed stream second output = %v, %v", got, ok)
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	assertUnavailable()
	if first, ok := party.StreamAs[map[string]int]("items").Next(); !ok || first["value"] != 1 {
		t.Fatal("a volatile suffix hid the prefix from a fresh independent cursor")
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got, ok := party.GetAs[bool]("items"); !ok || !got {
			t.Fatalf("Get did not peek at the newly persisted output: %v, %v", got, ok)
		}
	}
	if got, ok := party.NextAs[bool]("items"); !ok || !got {
		t.Fatal("default cursor skipped the newly persisted output")
	}
	if got, ok := opaque.Next(); !ok || string(got) != "true" {
		t.Fatal("opaque stream skipped the newly persisted output")
	}
	if got, ok := typed.Next(); !ok || got != true {
		t.Fatal("typed stream skipped the newly persisted output")
	}
	assertUnavailable()
}

func TestPartyOutputCursorWaitsAcrossCrashAndReplay(t *testing.T) {
	party := rootStreamParty(t, t.TempDir())
	stream := party.StreamAs[any]("items")
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, ok := stream.Next(); !ok {
			t.Fatal("persisted prefix missing")
		}
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, ok := stream.Next(); ok {
		t.Fatal("stream exposed volatile suffix")
	}
	if err := party.Crash(); err != nil {
		t.Fatal(err)
	}
	if _, ok := stream.Next(); ok {
		t.Fatal("stream read during replay")
	}
	finishIncrementalReplay(t, party)
	if _, ok := stream.Next(); ok {
		t.Fatal("replay resurrected a volatile output")
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, ok := stream.Next(); ok {
		t.Fatal("resumed output appeared before persistence")
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if got, ok := stream.Next(); !ok || got != true {
		t.Fatalf("stream lost its place across recovery: %v, %v", got, ok)
	}
}

func TestFailedSnapshotDoesNotReleasePartyOutputs(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(directory, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	party := rootStreamParty(t, directory)
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	// A background writer failure closes the Party gate and leaves its durable
	// frontier unchanged. The frontier assertion checks the output gate itself.
	if _, err := party.persist.Snapshot(); err == nil {
		t.Fatal("snapshot unexpectedly succeeded")
	}
	if party.persist.durable(Endpoint{SID: "/base", Party: party.Me()}, 1) {
		t.Fatal("failed write advanced durability")
	}
	if _, ok := party.Get("items"); ok {
		t.Fatal("failed snapshot released output")
	}
	if _, ok := party.Next("items"); ok {
		t.Fatal("failed snapshot advanced default cursor")
	}
}

func TestPartyOutputsDoNotExposeFailedEgress(t *testing.T) {
	party := rootStreamParty(t, "")
	stream := party.StreamAs[any]("items")
	if err := party.transport.Close(); err != nil {
		t.Fatal(err)
	}
	// Root outputs materialize before the final Transport publication rejects
	// this action. The failed prefix stays inspectable only as diagnostic history.
	if err := party.Step("/base"); err == nil || party.Failure() == nil {
		t.Fatal("closed Transport did not fail the action")
	}
	if len(party.History("/base")) != 3 {
		t.Fatal("test did not reach output materialization")
	}
	if _, ok := party.Get("items"); ok {
		t.Fatal("Get exposed failed egress")
	}
	if _, ok := party.Next("items"); ok {
		t.Fatal("Next exposed failed egress")
	}
	if _, ok := stream.Next(); ok {
		t.Fatal("Stream exposed failed egress")
	}
}

type concurrentRootOutput struct {
	Ports
	started chan struct{}
	release chan struct{}
	count   int
}

func (machine *concurrentRootOutput) Activate(schedule *Schedule) {
	machine.count++
	schedule.Output("items", machine.count)
	if machine.count == 1 {
		close(machine.started)
		<-machine.release
	}
	if machine.count == 100 {
		schedule.Terminate()
	}
}

func TestPartyOutputStreamsObserveCompletedActionsDuringExecution(t *testing.T) {
	machine := &concurrentRootOutput{started: make(chan struct{}), release: make(chan struct{})}
	library := NewLibrary()
	library.RegisterFactory("base", func() *concurrentRootOutput { return machine })
	party := NewParty("P1", library)

	party.SetTransport(NewInMemoryTransport())
	scheduler := NewFIFOScheduler()
	scheduler.Attach(party)
	stream := party.StreamAs[int]("items")
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go func() { done <- scheduler.RunUntilIdle(ctx) }()
	<-machine.started
	read := make(chan int, 1)
	go func() { value, _ := stream.Next(); read <- value }()
	select {
	case value := <-read:
		close(machine.release)
		t.Fatalf("read unfinished activation output %d", value)
	case <-time.After(20 * time.Millisecond):
	}
	close(machine.release)
	if value := <-read; value != 1 {
		t.Fatalf("first completed output = %d", value)
	}
	// Read the same default cursor alongside independent Stream reads while
	// the automatic scheduler continues producing outputs.
	for {
		_, _ = party.NextAs[int]("items")
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			for want := 2; want <= 100; want++ {
				if value, ok := stream.Next(); !ok || value != want {
					t.Fatalf("stream = %d, %v; want %d", value, ok, want)
				}
			}
			return
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		default:
		}
	}
}
