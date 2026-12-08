package dissy_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

const (
	actorConcurrencyTimeout         = 3 * time.Second
	actorFamilyExclusionObservation = 150 * time.Millisecond
)

var (
	actorConcurrencyParty1 = dissy.MustID("actorparty1")
	actorConcurrencyParty2 = dissy.MustID("actorparty2")
	actorConcurrencyLeft   = dissy.MustID("actorleft")
	actorConcurrencyRight  = dissy.MustID("actorright")
	actorConcurrencyStart  = dissy.MustID("actorstart")
	actorConcurrencyValue  = dissy.MustID("actorvalue")
	actorConcurrencyFirst  = dissy.MustID("actorfirst")
	actorConcurrencySecond = dissy.MustID("actorsecond")
	actorConcurrencyMsg    = dissy.MustID("actormessage")
)

func actorConcurrencyAwait[T any](t *testing.T, channel <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-channel:
		return value
	case <-time.After(actorConcurrencyTimeout):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func actorConcurrencyRequireStep(t *testing.T, channel <-chan error, what string) {
	t.Helper()
	if err := actorConcurrencyAwait(t, channel, what); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

type actorConcurrencyBlocker struct {
	dissy.Ports
	entered chan<- struct{}
	release <-chan struct{}
}

func (actor *actorConcurrencyBlocker) Activate(*dissy.Schedule) {
	actor.entered <- struct{}{}
	<-actor.release
}

func TestUnrelatedActorsCanActivateConcurrently(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseActors := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseActors)

	library.Register[actorConcurrencyParent]("base")
	library.Register[actorGrandchildParent]("ConcurrentLeft")
	library.Register[actorGrandchildParent]("ConcurrentRight")
	library.RegisterFactory("ConcurrentGrandchild", func() dissy.StateMachine {
		return &actorConcurrencyBlocker{entered: entered, release: release}
	})
	if err := world.AddParty(actorConcurrencyParty1, library); err != nil {
		t.Fatal(err)
	}
	root := dissy.Endpoint{Party: actorConcurrencyParty1, SID: dissy.BaseSID}
	mustStep(t, world, root)
	left, right := root.Child(actorConcurrencyLeft), root.Child(actorConcurrencyRight)
	mustStep(t, world, left)
	mustStep(t, world, right)
	first := left.Child(actorConcurrencyRight)
	second := right.Child(actorConcurrencyRight)

	done := make(chan error, 2)
	go func() { done <- world.Step(first) }()
	go func() { done <- world.Step(second) }()

	actorConcurrencyAwait(t, entered, "the first Actor to enter Activate")
	actorConcurrencyAwait(t, entered, "the unrelated Actor to overlap in Activate")
	releaseActors()
	actorConcurrencyRequireStep(t, done, "first concurrent Step")
	actorConcurrencyRequireStep(t, done, "second concurrent Step")
}

type actorConcurrencyParent struct {
	dissy.Ports
	started bool
}

func (actor *actorConcurrencyParent) Activate(schedule *dissy.Schedule) {
	if actor.started {
		return
	}
	actor.started = true
	schedule.Type(actorConcurrencyLeft, dissy.MustID("ConcurrentLeft"))
	schedule.Input(actorConcurrencyLeft, actorConcurrencyStart, "left")
	schedule.Type(actorConcurrencyRight, dissy.MustID("ConcurrentRight"))
	schedule.Input(actorConcurrencyRight, actorConcurrencyStart, "right")
}

type actorConcurrencyOutputChild struct {
	dissy.Ports
	entered chan<- struct{}
	release <-chan struct{}
	value   string
}

func (actor *actorConcurrencyOutputChild) Activate(schedule *dissy.Schedule) {
	actor.entered <- struct{}{}
	<-actor.release
	schedule.Output(actorConcurrencyValue, actor.value)
}

func TestSiblingActorsCanOverlapAndBothOutputsSurvive(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	leftProtocol := dissy.MustID("ConcurrentLeft")
	rightProtocol := dissy.MustID("ConcurrentRight")
	parent := &actorConcurrencyParent{}
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseActors := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseActors)

	library.RegisterFactory("base", func() dissy.StateMachine { return parent })
	library.RegisterFactory(leftProtocol, func() dissy.StateMachine {
		return &actorConcurrencyOutputChild{entered: entered, release: release, value: "left"}
	})
	library.RegisterFactory(rightProtocol, func() dissy.StateMachine {
		return &actorConcurrencyOutputChild{entered: entered, release: release, value: "right"}
	})
	if err := world.AddParty(actorConcurrencyParty1, library); err != nil {
		t.Fatal(err)
	}
	root := dissy.Endpoint{Party: actorConcurrencyParty1, SID: dissy.BaseSID}
	if err := world.Step(root); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 2)
	go func() { done <- world.Step(root.Child(actorConcurrencyLeft)) }()
	go func() { done <- world.Step(root.Child(actorConcurrencyRight)) }()

	actorConcurrencyAwait(t, entered, "the first sibling Actor to enter Activate")
	actorConcurrencyAwait(t, entered, "the second sibling Actor to overlap in Activate")
	releaseActors()
	actorConcurrencyRequireStep(t, done, "first sibling Step")
	actorConcurrencyRequireStep(t, done, "second sibling Step")

	if value, ok := parent.Outputs.GetAs[string](actorConcurrencyLeft, actorConcurrencyValue); !ok || value != "left" {
		t.Fatalf("left child output = %q, %v; want %q, true", value, ok, "left")
	}
	if value, ok := parent.Outputs.GetAs[string](actorConcurrencyRight, actorConcurrencyValue); !ok || value != "right" {
		t.Fatalf("right child output = %q, %v; want %q, true", value, ok, "right")
	}
}

type actorGrandparent struct {
	dissy.Ports
	started bool
	entered chan<- struct{}
	release <-chan struct{}
}

func (actor *actorGrandparent) Activate(schedule *dissy.Schedule) {
	if !actor.started {
		actor.started = true
		schedule.Type(actorConcurrencyLeft, dissy.MustID("GrandchildParent"))
		schedule.Input(actorConcurrencyLeft, actorConcurrencyStart, "child")
		return
	}
	actor.entered <- struct{}{}
	<-actor.release
}

type actorGrandchildParent struct {
	dissy.Ports
	started bool
}

func (actor *actorGrandchildParent) Activate(schedule *dissy.Schedule) {
	if actor.started {
		return
	}
	actor.started = true
	schedule.Type(actorConcurrencyRight, dissy.MustID("ConcurrentGrandchild"))
	schedule.Input(actorConcurrencyRight, actorConcurrencyStart, "grandchild")
}

func TestGrandparentAndGrandchildActorsCanOverlap(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	parentProtocol := dissy.MustID("GrandchildParent")
	grandchildProtocol := dissy.MustID("ConcurrentGrandchild")
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseActors := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseActors)

	library.RegisterFactory("base", func() dissy.StateMachine {
		return &actorGrandparent{entered: entered, release: release}
	})
	library.RegisterFactory(parentProtocol, func() dissy.StateMachine {
		return &actorGrandchildParent{}
	})
	library.RegisterFactory(grandchildProtocol, func() dissy.StateMachine {
		return &actorConcurrencyBlocker{entered: entered, release: release}
	})
	if err := world.AddParty(actorConcurrencyParty1, library); err != nil {
		t.Fatal(err)
	}
	grandparent := dissy.Endpoint{Party: actorConcurrencyParty1, SID: dissy.BaseSID}
	if err := world.Step(grandparent); err != nil {
		t.Fatal(err)
	}
	parent := grandparent.Child(actorConcurrencyLeft)
	if err := world.Step(parent); err != nil {
		t.Fatal(err)
	}
	grandchild := parent.Child(actorConcurrencyRight)

	done := make(chan error, 2)
	go func() { done <- world.Step(grandparent) }()
	go func() { done <- world.Step(grandchild) }()
	actorConcurrencyAwait(t, entered, "the grandparent Actor to enter Activate")
	actorConcurrencyAwait(t, entered, "the grandchild Actor to overlap in Activate")
	releaseActors()
	actorConcurrencyRequireStep(t, done, "grandparent Step")
	actorConcurrencyRequireStep(t, done, "grandchild Step")
}

type actorFamilyProbe struct {
	parentActive  atomic.Bool
	parentEntered chan struct{}
	parentRelease chan struct{}
	childEntered  chan struct{}
	childRelease  chan struct{}
	overlapped    chan struct{}
}

type actorFamilyParent struct {
	dissy.Ports
	started bool
	probe   *actorFamilyProbe
}

func (actor *actorFamilyParent) Activate(schedule *dissy.Schedule) {
	if !actor.started {
		actor.started = true
		schedule.Type(actorConcurrencyLeft, dissy.MustID("FamilyChild"))
		schedule.Input(actorConcurrencyLeft, actorConcurrencyStart, "start")
		return
	}

	actor.probe.parentActive.Store(true)
	defer actor.probe.parentActive.Store(false)
	actor.probe.parentEntered <- struct{}{}
	<-actor.probe.parentRelease
}

type actorFamilyChild struct {
	dissy.Ports
	probe *actorFamilyProbe
}

func (actor *actorFamilyChild) Activate(*dissy.Schedule) {
	if actor.probe.parentActive.Load() {
		actor.probe.overlapped <- struct{}{}
	}
	actor.probe.childEntered <- struct{}{}
	<-actor.probe.childRelease
}

func TestDirectParentAndChildStepsNeverOverlap(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	childProtocol := dissy.MustID("FamilyChild")
	probe := &actorFamilyProbe{
		parentEntered: make(chan struct{}, 1),
		parentRelease: make(chan struct{}),
		childEntered:  make(chan struct{}, 1),
		childRelease:  make(chan struct{}),
		overlapped:    make(chan struct{}, 1),
	}
	var releaseParentOnce sync.Once
	var releaseChildOnce sync.Once
	releaseParent := func() { releaseParentOnce.Do(func() { close(probe.parentRelease) }) }
	releaseChild := func() { releaseChildOnce.Do(func() { close(probe.childRelease) }) }
	t.Cleanup(releaseParent)
	t.Cleanup(releaseChild)

	library.RegisterFactory("base", func() dissy.StateMachine {
		return &actorFamilyParent{probe: probe}
	})
	library.RegisterFactory(childProtocol, func() dissy.StateMachine {
		return &actorFamilyChild{probe: probe}
	})
	if err := world.AddParty(actorConcurrencyParty1, library); err != nil {
		t.Fatal(err)
	}
	parent := dissy.Endpoint{Party: actorConcurrencyParty1, SID: dissy.BaseSID}
	if err := world.Step(parent); err != nil {
		t.Fatal(err)
	}
	child := parent.Child(actorConcurrencyLeft)

	parentDone := make(chan error, 1)
	go func() { parentDone <- world.Step(parent) }()
	actorConcurrencyAwait(t, probe.parentEntered, "the parent Actor to enter Activate")
	if world.Stepable(parent) {
		releaseParent()
		actorConcurrencyRequireStep(t, parentDone, "active parent Step cleanup")
		t.Fatal("Stepable advertised an Actor that was already stepping")
	}
	if world.Stepable(child) {
		releaseParent()
		actorConcurrencyRequireStep(t, parentDone, "direct-family Step cleanup")
		t.Fatal("Stepable advertised a direct child while its parent was stepping")
	}

	childDone := make(chan error, 1)
	childCallStarted := make(chan struct{})
	go func() {
		close(childCallStarted)
		childDone <- world.Step(child)
	}()
	actorConcurrencyAwait(t, childCallStarted, "the child Step call to start")

	select {
	case <-probe.childEntered:
		releaseChild()
		releaseParent()
		actorConcurrencyRequireStep(t, childDone, "overlapping child Step cleanup")
		actorConcurrencyRequireStep(t, parentDone, "overlapping parent Step cleanup")
		t.Fatal("a direct child entered Activate while its parent was active")
	case err := <-childDone:
		if err == nil {
			releaseParent()
			actorConcurrencyRequireStep(t, parentDone, "parent Step after child returned")
			t.Fatal("child Step returned successfully without entering Activate")
		}
		// Immediate rejection is a valid family-exclusion policy.
		releaseParent()
		actorConcurrencyRequireStep(t, parentDone, "parent Step after rejected child Step")
	case <-time.After(actorFamilyExclusionObservation):
		// Waiting until the active parent finishes is also a valid policy.
		releaseParent()
		actorConcurrencyRequireStep(t, parentDone, "parent Step before waiting child resumes")
		select {
		case <-probe.childEntered:
			releaseChild()
			actorConcurrencyRequireStep(t, childDone, "child Step after parent finished")
		case err := <-childDone:
			if err == nil {
				t.Fatal("child Step returned successfully without entering Activate")
			}
		case <-time.After(actorConcurrencyTimeout):
			t.Fatal("child Step neither resumed nor rejected after its parent finished")
		}
	}

	select {
	case <-probe.overlapped:
		t.Fatal("parent and direct child observed overlapping Activate calls")
	default:
	}
}

type actorBatchSender struct {
	dissy.Ports
	scheduled chan<- struct{}
	release   <-chan struct{}
}

func (actor *actorBatchSender) Activate(schedule *dissy.Schedule) {
	schedule.Send(actorConcurrencyParty2, actorConcurrencyFirst, "first")
	schedule.Send(dissy.MustID("actorparty3"), actorConcurrencySecond, "second")
	actor.scheduled <- struct{}{}
	<-actor.release
}

func TestActivationSendBatchIsPublishedOnlyAfterActivateReturns(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	scheduled := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseActor := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseActor)

	library.RegisterFactory("base", func() dissy.StateMachine {
		return &actorBatchSender{scheduled: scheduled, release: release}
	})
	if err := world.AddParty(actorConcurrencyParty1, library); err != nil {
		t.Fatal(err)
	}
	sender := dissy.Endpoint{Party: actorConcurrencyParty1, SID: dissy.BaseSID}

	stepDone := make(chan error, 1)
	go func() { stepDone <- world.Step(sender) }()
	actorConcurrencyAwait(t, scheduled, "both Sends to be scheduled inside Activate")

	viewDone := make(chan []dissy.Event, 1)
	go func() { viewDone <- world.Outgoing() }()
	var before []dissy.Event
	select {
	case before = <-viewDone:
	case <-time.After(actorConcurrencyTimeout):
		releaseActor()
		actorConcurrencyRequireStep(t, stepDone, "blocked send-batch Step cleanup")
		t.Fatal("Outgoing blocked while an Actor was active")
	}
	if len(before) != 0 {
		releaseActor()
		actorConcurrencyRequireStep(t, stepDone, "premature send-batch Step cleanup")
		t.Fatalf("Outgoing exposed a partial active-activation batch: %+v", before)
	}

	releaseActor()
	actorConcurrencyRequireStep(t, stepDone, "send-batch Step")
	after := world.Outgoing()
	if len(after) != 2 {
		t.Fatalf("Outgoing contains %d Sends after Activate returned, want 2: %+v", len(after), after)
	}
	want := map[dissy.MessageKey]bool{
		{SID: sender.SID, From: actorConcurrencyParty1, To: actorConcurrencyParty2, MID: actorConcurrencyFirst}:       true,
		{SID: sender.SID, From: actorConcurrencyParty1, To: dissy.MustID("actorparty3"), MID: actorConcurrencySecond}: true,
	}
	for _, event := range after {
		key := dissy.MessageKey{SID: event.From.SID, From: event.From.Party, To: event.To.Party, MID: event.MID}
		if event.Kind != dissy.EventSend || !want[key] {
			t.Fatalf("unexpected published send %+v", event)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Fatalf("published send batch is incomplete; missing %v", want)
	}
}

type actorDeliverabilitySender struct {
	dissy.Ports
	sent bool
}

func (actor *actorDeliverabilitySender) Activate(schedule *dissy.Schedule) {
	if !actor.sent {
		actor.sent = true
		schedule.Send(actorConcurrencyParty2, actorConcurrencyMsg, "body")
	}
}

type actorDeliverabilityReceiver struct {
	dissy.Ports
	opened  bool
	entered chan<- struct{}
	release <-chan struct{}
}

func (actor *actorDeliverabilityReceiver) Activate(schedule *dissy.Schedule) {
	if !actor.opened {
		actor.opened = true
		schedule.ListenAs[string](actorConcurrencyParty1, actorConcurrencyMsg)
		return
	}
	actor.entered <- struct{}{}
	<-actor.release
}

func TestInMemoryDeliverableExcludesActiveReceiver(t *testing.T) {
	world := dissy.NewTestParties()
	senderLibrary := dissy.NewLibrary()
	receiverLibrary := dissy.NewLibrary()
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseReceiver := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseReceiver)

	senderLibrary.RegisterFactory("base", func() dissy.StateMachine {
		return &actorDeliverabilitySender{}
	})
	receiverLibrary.RegisterFactory("base", func() dissy.StateMachine {
		return &actorDeliverabilityReceiver{entered: entered, release: release}
	})
	if err := world.AddParty(actorConcurrencyParty1, senderLibrary); err != nil {
		t.Fatal(err)
	}
	if err := world.AddParty(actorConcurrencyParty2, receiverLibrary); err != nil {
		t.Fatal(err)
	}
	sender := dissy.Endpoint{Party: actorConcurrencyParty1, SID: dissy.BaseSID}
	receiver := dissy.Endpoint{Party: actorConcurrencyParty2, SID: dissy.BaseSID}
	if err := world.Step(receiver); err != nil {
		t.Fatal(err)
	}
	if err := world.Step(sender); err != nil {
		t.Fatal(err)
	}
	want := dissy.MessageKey{
		SID: sender.SID, From: actorConcurrencyParty1, To: actorConcurrencyParty2, MID: actorConcurrencyMsg,
	}
	before := world.Deliverable()
	if len(before) != 1 || before[0] != want {
		t.Fatalf("Deliverable before receiver activation = %v, want [%v]", before, want)
	}

	stepDone := make(chan error, 1)
	go func() { stepDone <- world.Step(receiver) }()
	actorConcurrencyAwait(t, entered, "the receiving Actor to enter Activate")

	viewDone := make(chan []dissy.MessageKey, 1)
	go func() { viewDone <- world.Deliverable() }()
	var during []dissy.MessageKey
	select {
	case during = <-viewDone:
	case <-time.After(actorConcurrencyTimeout):
		releaseReceiver()
		actorConcurrencyRequireStep(t, stepDone, "blocked receiver Step cleanup")
		t.Fatal("Deliverable blocked while the receiving Actor was active")
	}
	if len(during) != 0 {
		releaseReceiver()
		actorConcurrencyRequireStep(t, stepDone, "active receiver Step cleanup")
		t.Fatalf("Deliverable exposed messages for an active receiver: %v", during)
	}

	releaseReceiver()
	actorConcurrencyRequireStep(t, stepDone, "receiving Actor Step")
	after := world.Deliverable()
	if len(after) != 1 || after[0] != want {
		t.Fatalf("Deliverable after receiver activation = %v, want [%v]", after, want)
	}
}
