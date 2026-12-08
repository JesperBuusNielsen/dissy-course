package dissy

import (
	"errors"
	"slices"
	"testing"
)

type incrementalReplayRoot struct {
	Ports
	activations *int
	generations *int
	step        int
}

func (machine *incrementalReplayRoot) Activate(schedule *Schedule) {
	*machine.activations++
	switch machine.step {
	case 0:
		value := schedule.Choice("coin", func() int {
			*machine.generations++
			return 7
		})
		schedule.ListenAs[int](machine.Me(), "value")
		schedule.Send(machine.Me(), "value", value)
	case 1:
		for sender, mid := range machine.Messages.Unread() {
			value, _ := machine.Messages.GetAs[int](sender, mid)
			schedule.Output("result", value)
		}
	case 2:
		for range machine.Messages.Unread() {
			panic("replay lost the Messages.Unread cursor")
		}
		schedule.Output("tentative", 99)
		schedule.Terminate()
	}
	machine.step++
}

func newIncrementalReplayParty(t *testing.T, name ID, library *Library, transport *InMemoryTransport) *Party {
	t.Helper()
	party := NewParty(name, library)
	party.SetTransport(transport)
	persist, err := NewPersist(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := party.SetPersist(persist); err != nil {
		t.Fatal(err)
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	return party
}

func finishIncrementalReplay(t *testing.T, party *Party) {
	t.Helper()
	for steps := 0; party.Recovery() != nil; steps++ {
		if steps == 100 {
			t.Fatal("replay did not finish")
		}
		actions := party.Actions()
		if len(actions) == 0 {
			t.Fatal("recovery has no legal replay action")
		}
		for _, action := range actions {
			if action.Kind != ActionReplay {
				t.Fatalf("normal action exposed during replay: %+v", action)
			}
		}
		// Deliberately reconstruct children before parents. Their recorded
		// ingress must be sufficient; replay must not route local effects again.
		if err := party.Execute(actions[len(actions)-1]); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSimulatedCrashDisabledForWholeEmulatedRun(t *testing.T) {
	transport := NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	library := NewLibrary()
	library.Register[rootStreamMachine]("base")
	library.RegisterEmulator("Joint", NewEmulator(func() Emulator {
		t.Fatal("crash policy should apply before the first emulator session")
		return nil
	}))
	emulated := newIncrementalReplayParty(t, "P1", library, transport)
	plainLibrary := NewLibrary()
	plainLibrary.Register[rootStreamMachine]("base")
	plain := newIncrementalReplayParty(t, "P2", plainLibrary, transport)
	scheduler := NewScheduler()
	scheduler.Attach(plain)
	if scheduler.UsesEmulators() {
		t.Fatal("a run with ordinary protocols was classified as emulated")
	}
	if err := emulated.Crash(); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("standalone party with emulator registration: Crash returned %v", err)
	}
	scheduler.Attach(emulated)
	if !scheduler.UsesEmulators() {
		t.Fatal("expected the whole run to use emulators even before an emulator starts")
	}
	for _, party := range []*Party{plain, emulated} {
		action := Action{Kind: ActionCrash, Party: party.Me()}
		for _, attempt := range []func() error{party.Crash, func() error { return party.Execute(action) }, func() error { return scheduler.Execute(action) }} {
			if err := attempt(); !errors.Is(err, ErrActionUnavailable) {
				t.Fatalf("crash attempt at %s returned %v", party.Me(), err)
			}
		}
		if party.Recovery() != nil || party.Failure() != nil || !party.Stepable("/base") {
			t.Fatalf("refusing the crash changed party %s", party.Me())
		}
	}
}

func TestPartyCrashReplaysActivationsAndDiscardsVolatileOutputs(t *testing.T) {
	transport := NewInMemoryTransport()
	activations, generations := 0, 0
	library := NewLibrary()
	library.RegisterFactory("base", func() *incrementalReplayRoot {
		return &incrementalReplayRoot{activations: &activations, generations: &generations}
	})
	party := newIncrementalReplayParty(t, "P1", library, transport)
	peerLibrary := NewLibrary()
	peerLibrary.Register[rootStreamMachine]("base")
	peer := newIncrementalReplayParty(t, "P2", peerLibrary, transport)
	for range 2 {
		if err := party.Step("/base"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	durableHistory := party.History("/base")
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, ok := party.GetAs[int]("tentative"); ok {
		t.Fatal("root output was exposed before persistence")
	}
	if err := party.Execute(Action{Kind: ActionCrash, Party: party.Me()}); err != nil {
		t.Fatal(err)
	}
	view := party.Recovery()
	if view == nil || len(view.Actors) != 1 || view.Actors[0].Position != 0 {
		t.Fatalf("crash did not rewind reconstruction: %+v", view)
	}
	if !eventsEqual(view.Actors[0].History, durableHistory) {
		t.Fatal("crash changed the retained durable timeline")
	}
	view.Actors[0].History[0].Kind = EventTerminate
	if !eventsEqual(party.Recovery().Actors[0].History, durableHistory) {
		t.Fatal("Recovery exposed mutable durable history")
	}
	if _, ok := party.Get("tentative"); ok {
		t.Fatal("crash retained a volatile root output")
	}
	for name, action := range map[string]func() error{
		"Step":    func() error { return party.Step("/base") },
		"Receive": func() error { return party.Receive(MessageKey{SID: "/base", From: "P2", To: "P1", MID: "m"}) },
		"Instruct": func() error {
			return party.Instruct("/base", SendInstruction{To: "P2", MID: "m", Body: "value"})
		},
	} {
		if err := action(); !errors.Is(err, ErrActionUnavailable) {
			t.Fatalf("%s during recovery = %v, want unavailable", name, err)
		}
	}
	if party.Failure() != nil {
		t.Fatal("rejecting normal actions failed the recovering Party")
	}
	if err := peer.Step("/base"); err != nil {
		t.Fatalf("another Party could not continue: %v", err)
	}
	if _, err := peer.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if _, ok := peer.Get("items"); !ok {
		t.Fatal("another Party failed to produce output during recovery")
	}
	if err := party.Replay("/base"); err != nil {
		t.Fatal(err)
	}
	view = party.Recovery()
	if view == nil || view.Actors[0].Position <= 0 || view.Actors[0].Position >= len(durableHistory) {
		t.Fatalf("first replay did not reconstruct one activation: %+v", view)
	}
	if activations != 4 || generations != 1 {
		t.Fatalf("after one replay: Activate calls=%d, generator calls=%d; want 4, 1", activations, generations)
	}
	finishIncrementalReplay(t, party)
	if activations != 5 || generations != 1 {
		t.Fatalf("after recovery: Activate calls=%d, generator calls=%d; want 5, 1", activations, generations)
	}
	if !eventsEqual(party.History("/base"), durableHistory) {
		t.Fatal("reconstructed history differs from the durable prefix")
	}
	if value, ok := party.GetAs[int]("result"); !ok || value != 7 {
		t.Fatal("recorded self ingress was not consumed again during replay")
	}
	if _, ok := party.Get("tentative"); ok {
		t.Fatal("recovery resurrected volatile output")
	}
	if party.Terminated("/base") {
		t.Fatal("recovery retained volatile termination")
	}
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, ok := party.Get("tentative"); ok {
		t.Fatal("resumed root output was exposed before persistence")
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if value, ok := party.GetAs[int]("tentative"); !ok || value != 99 {
		t.Fatal("reconstructed machine could not resume from its durable state")
	}
}

type incrementalReplayParent struct {
	Ports
	started  Once
	received int
}

func (machine *incrementalReplayParent) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.Type("child", "Child")
		schedule.Input("child", "items", 11)
		schedule.Input("child", "items", 22)
	}
	if value, ok := machine.Outputs.NextAs[int]("child", "items"); ok {
		schedule.Output("items", value)
		machine.received++
		if machine.received == 1 {
			schedule.Input("child", "items", 33)
		}
	}
}

type incrementalReplayChild struct{ Ports }

func (machine *incrementalReplayChild) Activate(schedule *Schedule) {
	if value, ok := machine.Inputs.NextAs[int]("items"); ok {
		schedule.Output("items", value)
	}
}

func TestPartyReplayReconstructsLocalStreamsWithoutRoutingTwice(t *testing.T) {
	library := NewLibrary()
	library.Register[incrementalReplayParent]("base")
	library.Register[incrementalReplayChild]("Child")
	party := newIncrementalReplayParty(t, "P1", library, NewInMemoryTransport())
	for _, sid := range []SID{"/base", "/base/child", "/base", "/base/child", "/base"} {
		if err := party.Step(sid); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	parentHistory, childHistory := party.History("/base"), party.History("/base/child")
	if err := party.Crash(); err != nil {
		t.Fatal(err)
	}
	for len(party.History("/base/child")) < len(childHistory) {
		if err := party.Replay("/base/child"); err != nil {
			t.Fatal(err)
		}
	}
	if party.Recovery() == nil || len(party.History("/base")) != 0 {
		t.Fatal("child replay advanced its parent or completed whole-Party recovery")
	}
	if party.Stepable("/base/child") {
		t.Fatal("caught-up child became stepable while its Party was still replaying")
	}
	if err := party.Step("/base/child"); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("caught-up child Step = %v, want unavailable", err)
	}
	if _, err := party.Snapshot(); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("Snapshot of incomplete reconstruction = %v, want unavailable", err)
	}
	finishIncrementalReplay(t, party)
	if !eventsEqual(party.History("/base"), parentHistory) || !eventsEqual(party.History("/base/child"), childHistory) {
		t.Fatal("local replay duplicated or reordered input/output history")
	}
	for _, sid := range []SID{"/base/child", "/base"} {
		if err := party.Step(sid); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	var values []int
	for {
		value, ok := party.NextAs[int]("items")
		if !ok {
			break
		}
		values = append(values, value)
	}
	if !slices.Equal(values, []int{11, 22, 33}) {
		t.Fatalf("replayed and continued local stream = %v, want [11 22 33]", values)
	}
}

type incrementalReplayDivergence struct {
	Ports
	value int
}

func (machine *incrementalReplayDivergence) Activate(schedule *Schedule) {
	schedule.Output("value", machine.value)
}

func TestPartyReplayFailureCannotBeRecoveredAsABenignCrash(t *testing.T) {
	value := 1
	library := NewLibrary()
	library.RegisterFactory("base", func() *incrementalReplayDivergence {
		return &incrementalReplayDivergence{value: value}
	})
	party := newIncrementalReplayParty(t, "P1", library, NewInMemoryTransport())
	if err := party.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	value = 2 // A changed implementation must fail validation, not resume it.
	if err := party.Crash(); err != nil {
		t.Fatal(err)
	}
	if err := party.Replay("/base"); err == nil || party.Failure() == nil {
		t.Fatal("replay accepted an output differing from its durable record")
	}
	if err := party.Crash(); err == nil {
		t.Fatal("Crash revived a protocol with a replay failure")
	}
	if err := party.Replay("/base"); err == nil {
		t.Fatal("Replay retried a failed activation")
	}
	if actions := party.Actions(); len(actions) != 0 {
		t.Fatalf("failed Party still offered actions: %+v", actions)
	}
}

func TestPartyCrashDoesNotRestartProgrammingViolation(t *testing.T) {
	library := NewLibrary()
	library.Register[duplicateChoiceMachine]("base")
	party := newIncrementalReplayParty(t, "P1", library, NewInMemoryTransport())
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("duplicate Choice did not panic")
			}
		}()
		_ = party.Step("/base")
	}()
	if party.Failure() == nil {
		t.Fatal("programming violation did not fail the Party")
	}
	if err := party.Crash(); err == nil || party.Recovery() != nil {
		t.Fatal("Crash restarted a protocol with a programming violation")
	}
	if err := party.Replay("/base"); err == nil {
		t.Fatal("Replay revived a failed protocol")
	}
}

type replayOutgoingSender struct {
	Ports
	step int
}

func (machine *replayOutgoingSender) Activate(schedule *Schedule) {
	switch machine.step {
	case 0:
		schedule.ListenAs[string]("P2", "reply")
		schedule.Send("P2", "durable", "hello")
	case 1:
		schedule.Send("P2", "volatile", "not saved")
	}
	machine.step++
}

type replayOutgoingReceiver struct {
	Ports
	started Once
}

func (machine *replayOutgoingReceiver) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.ListenAs[string]("P1", "durable")
		schedule.ListenAs[string]("P1", "volatile")
		schedule.Send("P1", "reply", "back to you")
	}
}

func TestPartySendsDurableLogWhileActorsReplay(t *testing.T) {
	transport := NewInMemoryTransport()
	senderLibrary, receiverLibrary := NewLibrary(), NewLibrary()
	senderLibrary.Register[replayOutgoingSender]("base")
	receiverLibrary.Register[replayOutgoingReceiver]("base")
	sender := newIncrementalReplayParty(t, "P1", senderLibrary, transport)
	receiver := newIncrementalReplayParty(t, "P2", receiverLibrary, transport)
	if err := sender.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if err := sender.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if err := sender.Crash(); err != nil {
		t.Fatal(err)
	}
	// The peer had no Listen when the sender crashed. Its new Listen must
	// match a recovered durable Send before any Actor is replayed at P1.
	if err := receiver.Step("/base"); err != nil {
		t.Fatal(err)
	}
	key := MessageKey{SID: "/base", From: "P1", To: "P2", MID: "durable"}
	if got := receiver.Receivable(); !slices.Equal(got, []MessageKey{key}) {
		t.Fatalf("delivery during sender replay = %v, want only durable Send %s", got, key)
	}
	if view := sender.Recovery(); view == nil || view.Actors[0].Position != 0 {
		t.Fatal("resending durable obligations prematurely replayed the Actor")
	}
	if err := sender.Step("/base"); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("new sender activation during replay = %v", err)
	}
	if err := receiver.Receive(key); err != nil {
		t.Fatal(err)
	}
	if _, err := receiver.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if len(sender.Incoming()) != 0 {
		t.Fatal("recovering sender admitted the peer's new reply before reconstruction")
	}
	if !transport.runtime.state.isAcknowledged(key) {
		t.Fatal("the durable receipt did not acknowledge the Send during replay")
	}
	finishIncrementalReplay(t, sender)
	if len(receiver.Incoming()) != 0 || len(sender.Outgoing()) != 0 {
		t.Fatal("completing replay duplicated a settled Send or leaked the volatile tail")
	}
	if got := sender.Receivable(); !slices.Equal(got, []MessageKey{{SID: "/base", From: "P2", To: "P1", MID: "reply"}}) {
		t.Fatalf("fresh ingress after replay = %v, want the peer's reply", got)
	}
	sender.persist.mu.Lock()
	_, staged := sender.persist.acknowledged[key]
	_, durable := sender.persist.durableAcknowledged[key]
	sender.persist.mu.Unlock()
	if !staged || durable || !sender.persist.Dirty() {
		t.Fatal("ACK learned during replay was lost or incorrectly treated as durable")
	}
	// Losing that new ACK is harmless too: the receiver's durable duplicate
	// index settles the old Send immediately, without a Listen or another Receive.
	if err := sender.Crash(); err != nil {
		t.Fatal(err)
	}
	if !transport.runtime.state.isAcknowledged(key) || len(receiver.Incoming()) != 0 {
		t.Fatal("crashing again did not silently settle the durable duplicate")
	}
	finishIncrementalReplay(t, sender)
	if _, err := sender.Snapshot(); err != nil {
		t.Fatal(err)
	}
	sender.persist.mu.Lock()
	_, durable = sender.persist.durableAcknowledged[key]
	sender.persist.mu.Unlock()
	if !durable {
		t.Fatal("the next Snapshot did not persist the acknowledgment learned during replay")
	}
}
