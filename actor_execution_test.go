package dissy_test

import (
	"slices"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

var (
	party1 = dissy.MustID("party1")
	party2 = dissy.MustID("party2")
	ping   = dissy.MustID("ping")
	pong   = dissy.MustID("pong")
)

type pingPong struct {
	dissy.Ports
	initialized bool
	replied     bool
	received    string
}

func (machine *pingPong) Activate(schedule *dissy.Schedule) {
	switch machine.Me() {
	case party1:
		if !machine.initialized {
			machine.initialized = true
			schedule.ListenAs[string](party2, pong)
			schedule.Send(party2, ping, "hello")
			return
		}
		if body, ok := machine.Messages.GetAs[string](party2, pong); ok {
			machine.received = body
		}
	case party2:
		if !machine.initialized {
			machine.initialized = true
			schedule.ListenAs[string](party1, ping)
			return
		}
		if body, ok := machine.Messages.GetAs[string](party1, ping); ok && !machine.replied {
			machine.replied = true
			schedule.Send(party1, pong, "reply to "+body)
		}
	}
}

func TestSingleSessionPingPong(t *testing.T) {
	world := dissy.NewTestParties()

	machines := make(map[dissy.ID]*pingPong)
	for _, party := range []dissy.ID{party1, party2} {
		library := dissy.NewLibrary()
		party := party
		library.RegisterFactory("base", func() dissy.StateMachine {
			machine := &pingPong{}
			machines[party] = machine
			return machine
		})
		if err := world.AddParty(party, library); err != nil {
			t.Fatal(err)
		}
	}

	endpoint1 := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	endpoint2 := dissy.Endpoint{Party: party2, SID: dissy.BaseSID}

	// The receiver chooses to listen before the sender chooses to send.
	mustStep(t, world, endpoint2)
	mustStep(t, world, endpoint1)

	pingKey := dissy.MessageKey{SID: dissy.BaseSID, From: party1, To: party2, MID: ping}
	assertDeliverable(t, world, pingKey)
	if err := world.Deliver(pingKey); err != nil {
		t.Fatal(err)
	}
	if machines[party2].replied {
		t.Fatal("delivery unexpectedly activated party2")
	}
	if !world.Stepable(endpoint2) {
		t.Fatal("delivery did not make party2 stepable")
	}

	mustStep(t, world, endpoint2)
	pongKey := dissy.MessageKey{SID: dissy.BaseSID, From: party2, To: party1, MID: pong}
	assertDeliverable(t, world, pongKey)
	if err := world.Deliver(pongKey); err != nil {
		t.Fatal(err)
	}
	if machines[party1].received != "" {
		t.Fatal("delivery unexpectedly activated party1")
	}

	mustStep(t, world, endpoint1)
	if got, want := machines[party1].received, "reply to hello"; got != want {
		t.Fatalf("party1 received %q, want %q", got, want)
	}
	if world.Stepable(endpoint1) {
		t.Fatal("silent activation should make party1 quiescent")
	}
}

type terminatingReceiver struct {
	dissy.Ports
	opened bool
}

func (machine *terminatingReceiver) Activate(schedule *dissy.Schedule) {
	if !machine.opened {
		machine.opened = true
		schedule.ListenAs[string](party1, ping)
		return
	}
	schedule.Terminate()
}

func TestTerminateClosesListensAndRetractsDelivery(t *testing.T) {
	world := dissy.NewTestParties()
	senderLibrary := dissy.NewLibrary()
	senderLibrary.Register[sendsOnce]("base")
	receiverLibrary := dissy.NewLibrary()
	receiverLibrary.Register[terminatingReceiver]("base")
	if err := world.AddParty(party1, senderLibrary); err != nil {
		t.Fatal(err)
	}
	if err := world.AddParty(party2, receiverLibrary); err != nil {
		t.Fatal(err)
	}
	sender := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	receiver := dissy.Endpoint{Party: party2, SID: dissy.BaseSID}

	mustStep(t, world, receiver)
	mustStep(t, world, sender)
	if got := world.Deliverable(); len(got) != 1 {
		t.Fatalf("deliverable before termination = %v, want one message", got)
	}
	mustStep(t, world, receiver)

	if !world.Terminated(receiver) {
		t.Fatal("Terminate effect did not mark the receiver terminated")
	}
	if world.Stepable(receiver) {
		t.Fatal("terminated receiver remained stepable")
	}
	if got := world.OpenListens(); len(got) != 0 {
		t.Fatalf("terminated receiver retained open listens: %v", got)
	}
	if got := world.Deliverable(); len(got) != 0 {
		t.Fatalf("message remained deliverable after its listen terminated: %v", got)
	}
	if got := world.Outgoing(); len(got) != 1 {
		t.Fatalf("sender's pending send was discarded on receiver termination: %v", got)
	}
	if err := world.Step(receiver); err == nil {
		t.Fatal("terminated receiver was stepped")
	}

	history := world.History(receiver)
	wantKinds := []dissy.EventKind{
		dissy.EventActivate,
		dissy.EventListen,
		dissy.EventActivate,
		dissy.EventTerminate,
	}
	if len(history) != len(wantKinds) {
		t.Fatalf("termination history = %v, want kinds %v", history, wantKinds)
	}
	for index, want := range wantKinds {
		if history[index].Kind != want {
			t.Fatalf("history[%d] = %q, want %q", index, history[index].Kind, want)
		}
	}
}

type schedulesAfterTerminate struct {
	dissy.Ports
}

type panickingMachine struct {
	dissy.Ports
}

func (*panickingMachine) Activate(*dissy.Schedule) {
	panic("boom")
}

type silentMachine struct {
	dissy.Ports
}

func (*silentMachine) Activate(*dissy.Schedule) {}

func TestProtocolPanicFailsOnlyItsParty(t *testing.T) {
	firstLibrary := dissy.NewLibrary()
	secondLibrary := dissy.NewLibrary()
	firstLibrary.Register[panickingMachine]("base")
	secondLibrary.Register[silentMachine]("base")
	failing := dissy.NewParty(party1, firstLibrary)
	other := dissy.NewParty(party2, secondLibrary)
	failing.SetTransport(dissy.NewInMemoryTransport())
	other.SetTransport(dissy.NewInMemoryTransport())
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("protocol panic did not propagate")
			}
		}()
		_ = failing.Step(dissy.BaseSID)
	}()
	if failing.Failure() == nil || failing.Stepable(dissy.BaseSID) {
		t.Fatal("failed Party remained operational")
	}
	if err := other.Step(dissy.BaseSID); err != nil {
		t.Fatalf("unrelated Party failed: %v", err)
	}
}

func (machine *schedulesAfterTerminate) Activate(schedule *dissy.Schedule) {
	schedule.Terminate()
	schedule.Send(party2, ping, "too late")
}

func TestTerminateMustBeTheFinalSchedulingAction(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	library.Register[schedulesAfterTerminate]("base")
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	endpoint := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	assertViolation(t, func() { _ = world.Step(endpoint) })
	if !world.Failed(endpoint) || world.Terminated(endpoint) {
		t.Fatalf("invalid termination left failed=%v terminated=%v", world.Failed(endpoint), world.Terminated(endpoint))
	}
}

type twoMessageReceiver struct {
	dissy.Ports
	initialized bool
	seen        int
}

func (machine *twoMessageReceiver) Activate(schedule *dissy.Schedule) {
	if !machine.initialized {
		machine.initialized = true
		if machine.Me() == party1 {
			schedule.Send(party2, dissy.MustID("one"), "1")
			schedule.Send(party2, dissy.MustID("two"), "2")
		} else {
			schedule.ListenAs[string](party1, dissy.MustID("one"))
			schedule.ListenAs[string](party1, dissy.MustID("two"))
		}
		return
	}
	for _, mid := range []dissy.ID{dissy.MustID("one"), dissy.MustID("two")} {
		if _, ok := machine.Messages.GetAs[string](party1, mid); ok {
			machine.seen++
		}
	}
}

func TestSchedulerMayDeliverTwiceBeforeStepping(t *testing.T) {
	world := dissy.NewTestParties()
	machines := make(map[dissy.ID]*twoMessageReceiver)
	var endpoints = make(map[dissy.ID]dissy.Endpoint)

	for _, party := range []dissy.ID{party1, party2} {
		library := dissy.NewLibrary()
		party := party
		library.RegisterFactory("base", func() dissy.StateMachine {
			machine := &twoMessageReceiver{}
			machines[party] = machine
			return machine
		})
		if err := world.AddParty(party, library); err != nil {
			t.Fatal(err)
		}
		endpoints[party] = dissy.Endpoint{Party: party, SID: dissy.BaseSID}
	}

	mustStep(t, world, endpoints[party2])
	mustStep(t, world, endpoints[party1])
	for _, key := range world.Deliverable() {
		if err := world.Deliver(key); err != nil {
			t.Fatal(err)
		}
	}
	if got := machines[party2].seen; got != 0 {
		t.Fatalf("delivery ran protocol code: seen=%d", got)
	}
	mustStep(t, world, endpoints[party2])
	if got := machines[party2].seen; got != 2 {
		t.Fatalf("one activation saw %d messages, want 2", got)
	}
}

type selfMessage struct {
	dissy.Ports
	sent     bool
	received string
}

func (machine *selfMessage) Activate(schedule *dissy.Schedule) {
	if !machine.sent {
		machine.sent = true
		schedule.ListenAs[string](machine.Me(), ping)
		schedule.Send(machine.Me(), ping, "to myself")
		return
	}
	machine.received, _ = machine.Messages.GetAs[string](machine.Me(), ping)
}

func TestSelfMessageIsRoutedThroughTypedListen(t *testing.T) {
	world := dissy.NewTestParties()
	machine := &selfMessage{}
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() dissy.StateMachine { return machine })
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	endpoint := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	mustStep(t, world, endpoint)
	if machine.received != "" {
		t.Fatal("self-delivery unexpectedly activated the state machine")
	}
	if len(world.Deliverable()) != 0 {
		t.Fatal("self-message should not enter the remote delivery queue")
	}
	mustStep(t, world, endpoint)
	if got, want := machine.received, "to myself"; got != want {
		t.Fatalf("received %q, want %q", got, want)
	}

	history := world.History(endpoint)
	wantKinds := []dissy.EventKind{
		dissy.EventActivate,
		dissy.EventListen,
		dissy.EventSend,
		dissy.EventReceive,
		dissy.EventActivate,
	}
	if len(history) != len(wantKinds) {
		t.Fatalf("history has %d events, want %d: %v", len(history), len(wantKinds), history)
	}
	for i, want := range wantKinds {
		if history[i].Kind != want {
			t.Fatalf("history[%d].Kind = %q, want %q", i, history[i].Kind, want)
		}
	}
}

type selfListenThenSend struct {
	dissy.Ports
	phase    int
	received string
}

func (machine *selfListenThenSend) Activate(schedule *dissy.Schedule) {
	switch machine.phase {
	case 0:
		machine.phase++
		schedule.ListenAs[string](machine.Me(), ping)
	case 1:
		machine.phase++
		schedule.Send(machine.Me(), ping, "declared self message")
	default:
		machine.received, _ = machine.Messages.GetAs[string](machine.Me(), ping)
	}
}

func TestSelfListenIsOpenThenConsumedByImmediateSend(t *testing.T) {
	world := dissy.NewTestParties()
	machine := &selfListenThenSend{}
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() dissy.StateMachine { return machine })
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	endpoint := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	key := dissy.MessageKey{SID: endpoint.SID, From: party1, To: party1, MID: ping}

	mustStep(t, world, endpoint)
	if got := world.OpenListens(); len(got) != 1 || got[0] != key {
		t.Fatalf("open listens = %v, want self-listen %v", got, key)
	}
	if got := world.Deliverable(); len(got) != 0 {
		t.Fatalf("self-listen created scheduler deliveries: %v", got)
	}

	mustStep(t, world, endpoint)
	if got := world.OpenListens(); len(got) != 0 {
		t.Fatalf("self-send did not consume its listen: %v", got)
	}
	if got := world.Outgoing(); len(got) != 0 {
		t.Fatalf("self-send entered outgoing: %+v", got)
	}
	mustStep(t, world, endpoint)
	if got, want := machine.received, "declared self message"; got != want {
		t.Fatalf("received %q, want %q", got, want)
	}

	assertEventKinds(t, world.History(endpoint),
		dissy.EventActivate,
		dissy.EventListen,
		dissy.EventActivate,
		dissy.EventSend,
		dissy.EventReceive,
		dissy.EventActivate,
	)
}

type simultaneousSelfListen struct {
	dissy.Ports
	started dissy.Once
}

func (machine *simultaneousSelfListen) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.ListenAs[string](machine.Me(), ping)
		schedule.Send(machine.Me(), ping, "together")
	}
}

func TestSelfListenAndSendMayBeProducedInOneActivation(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	library.Register[simultaneousSelfListen]("base")
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	endpoint := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	mustStep(t, world, endpoint)
	if got := world.OpenListens(); len(got) != 0 {
		t.Fatalf("same-activation self-send left its Listen open: %v", got)
	}
	if body, ok := world.History(endpoint)[3].Body, world.History(endpoint)[3].Kind == dissy.EventReceive; !ok || bodyAs[string](t, body) != "together" {
		t.Fatalf("self-receive = %q, %v; want together, true", body, ok)
	}
}

type listensAfterSelfReceive struct {
	dissy.Ports
	sent dissy.Once
}

func (machine *listensAfterSelfReceive) Activate(schedule *dissy.Schedule) {
	if machine.sent.First() {
		schedule.ListenAs[string](machine.Me(), ping)
		schedule.Send(machine.Me(), ping, "already here")
		return
	}
	schedule.ListenAs[string](machine.Me(), ping)
}

type sendsBeforeSelfListen struct {
	dissy.Ports
}

func (machine *sendsBeforeSelfListen) Activate(schedule *dissy.Schedule) {
	schedule.Send(machine.Me(), ping, "too early")
	schedule.ListenAs[string](machine.Me(), ping)
}

func TestSelfSendRequiresEarlierTypedListen(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	library.Register[sendsBeforeSelfListen]("base")
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	endpoint := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	assertViolation(t, func() { _ = world.Step(endpoint) })
}

func TestSelfListenAfterReceiveIsViolation(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	library.Register[listensAfterSelfReceive]("base")
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	endpoint := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	mustStep(t, world, endpoint)
	assertViolation(t, func() {
		_ = world.Step(endpoint)
	})
}

type capturesSchedule struct {
	dissy.Ports
	schedule       *dissy.Schedule
	copiedSchedule *dissy.Schedule
}

func (machine *capturesSchedule) Activate(schedule *dissy.Schedule) {
	machine.schedule = schedule
	copyOfSchedule := *schedule
	machine.copiedSchedule = &copyOfSchedule
}

func TestScheduleExpiresWhenActivationReturns(t *testing.T) {
	world := dissy.NewTestParties()
	machine := &capturesSchedule{}
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() dissy.StateMachine { return machine })
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	endpoint := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	mustStep(t, world, endpoint)

	assertViolation(t, func() {
		machine.schedule.Send(party2, ping, "too late")
	})
	assertViolation(t, func() {
		machine.copiedSchedule.Send(party2, ping, "still too late")
	})
}

type violatesDuringActivation struct {
	dissy.Ports
	schedule *dissy.Schedule
}

func (machine *violatesDuringActivation) Activate(schedule *dissy.Schedule) {
	machine.schedule = schedule
	schedule.ListenAs[string](party2, ping)
	schedule.ListenAs[string](party2, ping)
}

func TestViolationExpiresScheduleAndFailsExecution(t *testing.T) {
	world := dissy.NewTestParties()
	machine := &violatesDuringActivation{}
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() dissy.StateMachine { return machine })
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	endpoint := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	assertViolation(t, func() {
		_ = world.Step(endpoint)
	})
	if !world.Failed(endpoint) {
		t.Fatal("a protocol panic should fail its execution")
	}
	if world.Stepable(endpoint) {
		t.Fatal("a failed execution must not remain stepable")
	}
	assertViolation(t, func() {
		machine.schedule.Send(party2, ping, "after failure")
	})
}

func TestLibraryBelongsToOneParty(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	library.Register[capturesSchedule]("base")
	if err := world.AddParty(party1, library); err != nil {
		t.Fatal(err)
	}
	if err := setupError(func() { library.RegisterFactory("Later", func() dissy.StateMachine { return &capturesSchedule{} }) }); err == nil {
		t.Fatal("a party-owned Library still accepted registrations")
	}
	if err := world.AddParty(party2, library); err == nil {
		t.Fatal("one Library object was accepted for two different parties")
	}
}

func TestFactoryReturningTypedNilIsRejected(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() dissy.StateMachine {
		var machine *capturesSchedule
		return machine
	})
	if err := world.AddParty(party1, library); err == nil {
		t.Fatal("factory returning a typed nil pointer was accepted")
	}
}

func TestBaseFactoryPanicFailsPartyAndEscapesSetup(t *testing.T) {
	world := dissy.NewTestParties()
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() dissy.StateMachine {
		panic("factory boom")
	})
	var failure any
	func() {
		defer func() { failure = recover() }()
		_ = world.AddParty(party1, library)
	}()
	if failure != "factory boom" {
		t.Fatalf("Party setup propagated %v, want the original factory panic", failure)
	}
	if world.Failure() == nil {
		t.Fatal("panicking root factory did not fail its Party")
	}
}

type repeatsListen struct {
	dissy.Ports
}

func (machine *repeatsListen) Activate(schedule *dissy.Schedule) {
	schedule.ListenAs[string](party1, ping)
}

type sendsOnce struct {
	dissy.Ports
	sent bool
}

func (machine *sendsOnce) Activate(schedule *dissy.Schedule) {
	if !machine.sent {
		machine.sent = true
		schedule.Send(party2, ping, "hello")
	}
}

func TestListenCannotBeRepeatedAfterItWasConsumed(t *testing.T) {
	world := dissy.NewTestParties()

	senderLibrary := dissy.NewLibrary()
	senderLibrary.Register[sendsOnce]("base")
	receiverLibrary := dissy.NewLibrary()
	receiverLibrary.Register[repeatsListen]("base")
	if err := world.AddParty(party1, senderLibrary); err != nil {
		t.Fatal(err)
	}
	if err := world.AddParty(party2, receiverLibrary); err != nil {
		t.Fatal(err)
	}
	sender := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}
	receiver := dissy.Endpoint{Party: party2, SID: dissy.BaseSID}
	mustStep(t, world, receiver)
	mustStep(t, world, sender)
	key := dissy.MessageKey{SID: dissy.BaseSID, From: party1, To: party2, MID: ping}
	if err := world.Deliver(key); err != nil {
		t.Fatal(err)
	}

	assertViolation(t, func() {
		_ = world.Step(receiver)
	})
}

func TestActorReadViewsExposeCurrentSchedulerState(t *testing.T) {
	world := dissy.NewTestParties()

	senderLibrary := dissy.NewLibrary()
	senderLibrary.Register[sendsOnce]("base")
	receiverLibrary := dissy.NewLibrary()
	receiverLibrary.RegisterFactory("base", func() dissy.StateMachine {
		return &listenOnce{from: party1, mid: ping}
	})
	if err := world.AddParty(party2, receiverLibrary); err != nil {
		t.Fatal(err)
	}
	if err := world.AddParty(party1, senderLibrary); err != nil {
		t.Fatal(err)
	}
	receiver := dissy.Endpoint{Party: party2, SID: dissy.BaseSID}
	sender := dissy.Endpoint{Party: party1, SID: dissy.BaseSID}

	if got, want := world.Endpoints(), []dissy.Endpoint{sender, receiver}; !slices.Equal(got, want) {
		t.Fatalf("endpoints = %v, want %v", got, want)
	}
	if got, ok := world.Protocol(sender); !ok || got != "base" {
		t.Fatalf("sender protocol = %q, %v; want base, true", got, ok)
	}

	mustStep(t, world, receiver)
	mustStep(t, world, sender)
	key := dissy.MessageKey{SID: dissy.BaseSID, From: party1, To: party2, MID: ping}
	if got := world.OpenListens(); len(got) != 1 || got[0] != key {
		t.Fatalf("open listens = %v, want [%v]", got, key)
	}
	outgoing := world.Outgoing()
	if len(outgoing) != 1 || outgoing[0].Kind != dissy.EventSend || bodyAs[string](t, outgoing[0].Body) != "hello" {
		t.Fatalf("outgoing = %+v, want one send carrying hello", outgoing)
	}
	copy(outgoing[0].Body, []byte(`"wrong"`))
	if fresh := world.Outgoing(); len(fresh) != 1 || bodyAs[string](t, fresh[0].Body) != "hello" {
		t.Fatalf("mutating an Outgoing view changed framework state: %+v", fresh)
	}

	if err := world.Deliver(key); err != nil {
		t.Fatal(err)
	}
	if got := world.OpenListens(); len(got) != 0 {
		t.Fatalf("consumed listen remains open: %v", got)
	}
	if got := world.Outgoing(); len(got) != 0 {
		t.Fatalf("delivered send remains outgoing: %+v", got)
	}
}

type listenOnce struct {
	dissy.Ports
	opened dissy.Once
	from   dissy.ID
	mid    dissy.ID
}

func (machine *listenOnce) Activate(schedule *dissy.Schedule) {
	if machine.opened.First() {
		schedule.ListenAs[string](machine.from, machine.mid)
	}
}

func mustStep(t *testing.T, world *dissy.TestParties, endpoint dissy.Endpoint) {
	t.Helper()
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}
}

func assertDeliverable(t *testing.T, world *dissy.TestParties, want dissy.MessageKey) {
	t.Helper()
	got := world.Deliverable()
	if len(got) != 1 || got[0] != want {
		t.Fatalf("deliverable = %v, want [%v]", got, want)
	}
}

func assertViolation(t *testing.T, action func()) {
	t.Helper()
	defer func() {
		value := recover()
		if value == nil {
			t.Fatal("expected a framework violation")
		}
		if _, ok := value.(dissy.Violation); !ok {
			t.Fatalf("panic = %T(%v), want dissy.Violation", value, value)
		}
	}()
	action()
}

// setupError preserves validation assertions across the panic-based setup API.
func setupError(action func()) (err error) {
	defer func() {
		if failure := recover(); failure != nil {
			var ok bool
			err, ok = failure.(error)
			if !ok {
				panic(failure)
			}
		}
	}()
	action()
	return nil
}
