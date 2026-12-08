package dissy

import (
	"errors"
	"slices"
	"sync"
	"testing"
)

type retireRoot struct {
	Ports
	phase int
}

func (machine *retireRoot) Activate(schedule *Schedule) {
	switch machine.phase {
	case 0:
		schedule.Type("child", "child")
		schedule.Input("child", "start", true)
		schedule.Type("unused", "unused")
		schedule.Type("other", "other")
		schedule.Input("other", "start", true)
	case 1:
		schedule.Retire("child")
		schedule.Retire("unused")
	case 2:
		schedule.Input("child", "late", true)
		schedule.Input("unused", "late", true)
		schedule.Retire("child")
		schedule.Output("done", true)
		schedule.Terminate()
	}
	machine.phase++
}

type retireChild struct {
	Ports
	started bool
}

func (machine *retireChild) Activate(schedule *Schedule) {
	if machine.started {
		return
	}
	machine.started = true
	schedule.Type("grandchild", "grandchild")
	schedule.Input("grandchild", "start", true)
	schedule.Listen("P2", "in")
	schedule.Send("P2", "out", "child send")
}

type retireWorker struct {
	Ports
	entered chan<- struct{}
	release <-chan struct{}
}

func (machine *retireWorker) Activate(schedule *Schedule) {
	if machine.entered != nil {
		machine.entered <- struct{}{}
		<-machine.release
	}
	schedule.Type("late", "unused")
	schedule.Input("late", "start", true)
	schedule.Listen("P2", "in")
	schedule.Send("P2", "out", "grandchild send")
	schedule.Output("result", "completed activation")
	schedule.Terminate()
}

type retireIndependent struct{ Ports }

func (machine *retireIndependent) Activate(schedule *Schedule) {
	schedule.Send("P2", "out", "unrelated send")
	schedule.Output("result", true)
	schedule.Terminate()
}

func retirementLibrary(entered chan<- struct{}, release <-chan struct{}) *Library {
	library := NewLibrary()
	library.Register[retireRoot]("base")
	library.Register[retireChild]("child")
	library.Register[retireIndependent]("other")
	library.RegisterFactory("grandchild", func() *retireWorker {
		return &retireWorker{entered: entered, release: release}
	})
	library.RegisterFactory("unused", func() *retireIndependent {
		panic("retired child was constructed")
	})
	return library
}

func retireStep(t *testing.T, party *Party, sid SID) {
	t.Helper()
	if err := party.Step(sid); err != nil {
		t.Fatal(err)
	}
}

func TestRetireStopsSubtreeKeepsHistoryAndNeverRecreatesChild(t *testing.T) {
	party := NewParty("P1", retirementLibrary(nil, nil))
	party.SetTransport(NewInMemoryTransport())
	retireStep(t, party, "/base")
	retireStep(t, party, "/base/child")
	before := party.History("/base/child")
	if len(party.Unacknowledged()) != 1 {
		t.Fatal("child did not create an outstanding send")
	}
	retireStep(t, party, "/base")
	for _, sid := range []SID{"/base/child", "/base/child/grandchild", "/base/unused"} {
		if !party.Retired(sid) || party.Stepable(sid) {
			t.Fatalf("retired subtree is runnable: %s", sid)
		}
		if err := party.Step(sid); !errors.Is(err, ErrActionUnavailable) {
			t.Fatalf("Step(%s) = %v", sid, err)
		}
	}
	if len(party.OpenListens()) != 0 || len(party.Unacknowledged()) != 0 {
		t.Fatal("durable retirement retained transport obligations")
	}
	if !eventsEqual(before, party.History("/base/child")) {
		t.Fatal("retirement changed retained child history")
	}
	retireStep(t, party, "/base") // late inputs and repeated retirement remain legal
	if party.Exists("/base/unused") || party.Stepable("/base/child") {
		t.Fatal("late input created or revived a retired actor")
	}
	if !party.Stepable("/base/other") || party.Retired("/base/other") {
		t.Fatal("retirement affected an unrelated child")
	}
	retireStep(t, party, "/base/other") // Output to a terminated parent is legal
	if party.Stepable("/base") || party.Failure() != nil || len(party.Unacknowledged()) != 1 {
		t.Fatal("unrelated actor/output/send did not survive retirement")
	}
	if history := party.History("/base"); history[len(history)-1].Kind != EventOutput {
		t.Fatal("terminated parent did not retain its child's output")
	}
}

func TestRetireLetsRunningGrandchildFinishWithoutRevivingSubtree(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	party := NewParty("P1", retirementLibrary(entered, release))
	party.SetTransport(NewInMemoryTransport())
	retireStep(t, party, "/base")
	retireStep(t, party, "/base/child")
	finished := make(chan error, 1)
	go func() { finished <- party.Step("/base/child/grandchild") }()
	checkpointAwait(t, entered, "grandchild activation")
	retired := make(chan error, 1)
	go func() { retired <- party.Step("/base") }()
	if err := checkpointAwait(t, retired, "ancestor retirement while grandchild runs"); err != nil {
		t.Fatal(err)
	}
	unblock()
	if err := checkpointAwait(t, finished, "grandchild atomic egress"); err != nil {
		t.Fatal(err)
	}
	var kinds []EventKind
	for _, event := range party.History("/base/child/grandchild") {
		kinds = append(kinds, event.Kind)
	}
	want := []EventKind{EventInput, EventActivate, EventType, EventInput, EventListen, EventSend, EventOutput, EventTerminate}
	if !slices.Equal(kinds, want) {
		t.Fatalf("finishing grandchild history = %v, want complete egress %v", kinds, want)
	}
	if history := party.History("/base/child"); history[len(history)-1].Kind != EventOutput {
		t.Fatal("retirement cut off the running grandchild's Output")
	}
	if party.Exists("/base/child/grandchild/late") || len(party.Unacknowledged()) != 0 || len(party.OpenListens()) != 0 {
		t.Fatal("finishing grandchild revived a child, send, or listen")
	}
	if party.Stepable("/base/child") || party.Stepable("/base/child/grandchild") || party.Failure() != nil {
		t.Fatal("retired subtree became runnable or failed")
	}
}

func TestRetiredSIDPrefixHasComponentBoundary(t *testing.T) {
	party := NewParty("P1")
	party.restoreRetirements([]SID{"/base/a"})
	if !party.Retired("/base/a/child") || party.Retired("/base/ab") || party.Retired("/base") {
		t.Fatal("retirement crossed a SID component boundary")
	}
}

func TestRetireCoversDescendantBeingConstructed(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	library := NewLibrary()
	library.Register[retireRoot]("base")
	library.Register[retireChild]("child")
	library.Register[retireWorker]("grandchild")
	library.Register[retireIndependent]("other")
	library.RegisterFactory("unused", func() *retireIndependent {
		entered <- struct{}{}
		<-release
		return &retireIndependent{}
	})
	party := NewParty("P1", library)
	party.SetTransport(NewInMemoryTransport())
	retireStep(t, party, "/base")
	retireStep(t, party, "/base/child")
	finished := make(chan error, 1)
	go func() { finished <- party.Step("/base/child/grandchild") }()
	checkpointAwait(t, entered, "descendant factory after its initial retirement check")
	retired := make(chan error, 1)
	go func() { retired <- party.Step("/base") }()
	if err := checkpointAwait(t, retired, "retirement during descendant construction"); err != nil {
		t.Fatal(err)
	}
	unblock()
	if err := checkpointAwait(t, finished, "descendant registry insertion"); err != nil {
		t.Fatal(err)
	}
	sid := SID("/base/child/grandchild/late")
	if !party.Exists(sid) || !party.Retired(sid) || party.Stepable(sid) {
		t.Fatal("descendant constructed across retirement did not inherit it")
	}
	if err := party.Step(sid); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("new retired descendant Step = %v", err)
	}
}
