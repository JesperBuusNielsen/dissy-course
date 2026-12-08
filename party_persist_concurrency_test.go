package dissy

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

func checkpointAwait[T any](t *testing.T, channel <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-channel:
		return value
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func checkpointParty(t *testing.T, library *Library, directory string) *Party {
	t.Helper()
	party := NewParty("P1", library)
	party.SetTransport(NewInMemoryTransport())
	persist, err := NewPersist(directory)
	if err != nil {
		t.Fatal(err)
	}
	if err := party.SetPersist(persist); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = persist.Close() })
	return party
}

type checkpointGateMachine struct {
	Ports
	entered chan<- struct{}
	release <-chan struct{}
	fail    bool
	body    string
}

func (machine *checkpointGateMachine) Activate(schedule *Schedule) {
	if machine.entered != nil {
		select {
		case machine.entered <- struct{}{}:
		default:
		}
		<-machine.release
	}
	if machine.fail {
		panic(Violation{Message: "checkpoint cohort failed"})
	}
	schedule.Output("items", machine.body)
	schedule.Terminate()
}

func TestCheckpointReportsFailureOfItsRunningStep(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	library := NewLibrary()
	library.RegisterFactory("base", func() *checkpointGateMachine {
		return &checkpointGateMachine{entered: entered, release: release, fail: true}
	})
	party := checkpointParty(t, library, t.TempDir())
	// Release the actor before cleanup drains the persistence owner.
	t.Cleanup(unblock)
	initial, err := party.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	stepped := make(chan error, 1)
	go func() {
		defer func() {
			if failure := recover(); failure != nil {
				stepped <- fmt.Errorf("%v", failure)
			}
		}()
		stepped <- party.Step("/base")
	}()
	checkpointAwait(t, entered, "running actor")
	checkpoint, started, err := party.domain.requestSnapshot(party.persist)
	if err != nil || !started {
		t.Fatalf("request checkpoint = %v, %v", started, err)
	}
	unblock()
	if err := checkpointAwait(t, stepped, "failed Step"); err == nil {
		t.Fatal("Step unexpectedly succeeded")
	}
	checkpointAwait(t, checkpoint.done, "failed cohort checkpoint")
	if checkpoint.err == nil {
		t.Fatal("checkpoint reported success after a captured Step failed")
	}
	if got := party.Persisted(); got.Generation != initial.Generation || !equalFrontiers(got.Frontiers, initial.Frontiers) {
		t.Fatalf("failed cohort advanced durable cut: got %+v, initial %+v", got, initial)
	}
}

type checkpointPayment struct {
	Ports
	first Once
}

func (machine *checkpointPayment) Activate(schedule *Schedule) {
	if machine.first.First() {
		schedule.Output("ready", true)
		return
	}
	schedule.Send("P2", "payment", 1)
	schedule.Output("sent", true)
}

// Stop at the call to Transport, after Step has staged its journal entry. This
// gives the test a precise place to insert a marker and reject the handoff.
type checkpointHandoffTransport struct {
	Transport
	onHandoff func()
}

func (transport *checkpointHandoffTransport) transportRuntime() *transportRuntime {
	if transport.onHandoff != nil {
		handoff := transport.onHandoff
		transport.onHandoff = nil
		handoff()
	}
	return transport.Transport.transportRuntime()
}

func TestCheckpointCannotCommitRejectedHandoff(t *testing.T) {
	dir := t.TempDir()
	library := NewLibrary()
	library.Register[checkpointPayment]("base")
	transport := &checkpointHandoffTransport{Transport: NewInMemoryTransport()}
	party := NewParty("P1", library)
	party.SetTransport(transport)
	persist, err := NewPersist(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := party.SetPersist(persist); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = persist.Close() })
	if err := party.Step(BaseSID); err != nil {
		t.Fatal(err)
	}

	// Both markers use the same queue as a Party checkpoint after its initial
	// cohort completes. The first includes the successful "ready" step only.
	writing, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	t.Cleanup(resume)
	persist.beforeCheckpoint = sync.OnceFunc(func() {
		close(writing)
		<-release
	})
	before := persist.requestSnapshot()
	checkpointAwait(t, writing, "writer at the earlier marker")
	var during *persistCheckpoint
	transport.onHandoff = func() {
		during = persist.requestSnapshot()
		if err := transport.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := party.Step(BaseSID); err == nil {
		t.Fatal("step succeeded after its transport closed")
	}
	resume()
	checkpointAwait(t, before.done, "checkpoint before rejected step")
	checkpointAwait(t, during.done, "checkpoint including rejected step")
	if before.err != nil || during.err == nil {
		t.Fatalf("checkpoint before handoff: %v; checkpoint including it: %v", before.err, during.err)
	}
	if _, err := party.Restore(); err == nil {
		t.Fatal("a failed Party resumed")
	}
	_ = persist.Close()

	restored := checkpointParty(t, library, dir)
	cut, err := restored.Restore()
	if err != nil {
		t.Fatal(err)
	}
	if cut.Generation != before.cut.Generation || !equalFrontiers(cut.Frontiers, before.cut.Frontiers) {
		t.Fatalf("recovered %+v, want the earlier complete cut %+v", cut, before.cut)
	}
	if ok, present := restored.GetAs[bool]("ready"); !present || !ok {
		t.Fatal("recovery lost the earlier successful step")
	}
	if _, present := restored.Get("sent"); present || len(restored.Outgoing()) != 0 {
		t.Fatal("recovery exposed the output or send from the failed handoff")
	}
}

type checkpointParent struct {
	Ports
	started bool
}

func (machine *checkpointParent) Activate(schedule *Schedule) {
	if !machine.started {
		machine.started = true
		schedule.Type("c", "C")
		schedule.Input("c", "start", true)
		schedule.Type("d", "D")
		schedule.Input("d", "start", true)
		return
	}
	schedule.Output("later", true)
	schedule.Terminate()
}

func TestCheckpointKeepsWholeInterleavedActionsAndAllowsLaterSteps(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var actorOnce sync.Once
	unblockActor := func() { actorOnce.Do(func() { close(release) }) }
	library := NewLibrary()
	library.Register[checkpointParent]("base")
	library.RegisterFactory("C", func() *checkpointGateMachine {
		return &checkpointGateMachine{entered: entered, release: release, body: "C"}
	})
	library.RegisterFactory("D", func() *checkpointGateMachine {
		return &checkpointGateMachine{body: "D"}
	})
	directory := t.TempDir()
	party := checkpointParty(t, library, directory)
	t.Cleanup(unblockActor)
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}

	writeEntered, writeRelease := make(chan struct{}, 1), make(chan struct{})
	var writeOnce sync.Once
	unblockWriter := func() { writeOnce.Do(func() { close(writeRelease) }) }
	t.Cleanup(unblockWriter)
	party.persist.beforeCheckpoint = func() {
		writeEntered <- struct{}{}
		<-writeRelease
	}
	stepped := make(chan error, 1)
	go func() { stepped <- party.Step("/base/c") }()
	checkpointAwait(t, entered, "C activation")
	checkpoint, started, err := party.domain.requestSnapshot(party.persist)
	if err != nil || !started {
		t.Fatalf("request checkpoint = %v, %v", started, err)
	}
	// D was not running at the request. Its output nevertheless precedes C's
	// in the shared parent log, so the checkpoint must include all of D too.
	if err := party.Step("/base/d"); err != nil {
		t.Fatal(err)
	}
	unblockActor()
	if err := checkpointAwait(t, stepped, "C completion"); err != nil {
		t.Fatal(err)
	}
	checkpointAwait(t, writeEntered, "checkpoint disk write")
	expected := make(map[SID][]Event)
	for _, sid := range []SID{"/base", "/base/c", "/base/d"} {
		expected[sid] = party.History(sid)
	}
	var outputs []string
	for _, event := range expected["/base"] {
		if event.Kind == EventOutput {
			outputs = append(outputs, string(event.Body))
		}
	}
	if !slices.Equal(outputs, []string{`"D"`, `"C"`}) {
		t.Fatalf("parent output ingress = %v, want D then C", outputs)
	}
	// Disk is blocked, but the next parent action can finish. Its output must
	// remain outside this checkpoint, even if its append reaches disk later.
	later := make(chan error, 1)
	go func() { later <- party.Step("/base") }()
	if err := checkpointAwait(t, later, "Step during checkpoint I/O"); err != nil {
		t.Fatal(err)
	}
	if _, ok := party.Get("later"); ok {
		t.Fatal("later root output escaped before persistence")
	}
	unblockWriter()
	checkpointAwait(t, checkpoint.done, "checkpoint completion")
	if checkpoint.err != nil {
		t.Fatal(checkpoint.err)
	}
	for sid, history := range expected {
		endpoint := Endpoint{SID: sid, Party: "P1"}
		if got := checkpoint.cut.Frontiers[endpoint]; got != len(history) {
			t.Fatalf("frontier for %s = %d, want %d", sid, got, len(history))
		}
	}
	if _, ok := party.Get("later"); ok {
		t.Fatal("checkpoint released an output from after its marker")
	}
	if err := party.persist.Close(); err != nil {
		t.Fatal(err)
	}
	restored := checkpointParty(t, library, directory)
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	for sid, history := range expected {
		if !slices.EqualFunc(restored.History(sid), history, equalEvents) {
			t.Fatalf("restored %s lost or retained part of an atomic action", sid)
		}
	}
	if _, ok := restored.Get("later"); ok {
		t.Fatal("recovery retained an output beyond the published marker")
	}
}
