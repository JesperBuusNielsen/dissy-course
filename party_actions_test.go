package dissy

import (
	"errors"
	"testing"
	"time"
)

func TestStandalonePartyRequiresExplicitReceive(t *testing.T) {
	transport := NewInMemoryTransport()
	delivered := make(chan string, 1)
	sender := standaloneActionParty(t, "P1", transport, func() StateMachine {
		return &schedulerMessageMachine{received: delivered}
	})
	receiver := standaloneActionParty(t, "P2", transport, func() StateMachine {
		return &schedulerMessageMachine{received: delivered}
	})
	if err := sender.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if err := receiver.Step("/base"); err != nil {
		t.Fatal(err)
	}
	key := MessageKey{SID: "/base", From: "P1", To: "P2", MID: "message"}
	if incoming := receiver.Incoming(); len(incoming) != 1 || incoming[0].messageKey() != key {
		t.Fatalf("matched Incoming = %+v", incoming)
	}
	// A returned payload is a detached view, never mutable protocol state.
	copyOfIncoming := receiver.Incoming()
	copyOfIncoming[0].Body[0] = 'x'
	if got := string(receiver.Incoming()[0].Body); got != `"hello"` {
		t.Fatalf("Incoming view mutated retained message to %q", got)
	}
	// Even another activation cannot implicitly consume the matched candidate.
	if err := receiver.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if receiver.Stepable("/base") {
		t.Fatal("silent activation became stepable without admitted ingress")
	}
	for _, event := range receiver.History("/base") {
		if event.Kind == EventReceive {
			t.Fatal("Step or Transport appended a Receive without a scheduler choice")
		}
	}
	want := Action{Kind: ActionReceive, Party: "P2", SID: "/base", Message: key}
	if actions := receiver.Actions(); len(actions) != 1 || actions[0] != want {
		t.Fatalf("actions while silently awaiting admission = %+v", actions)
	}
	if err := receiver.Execute(want); err != nil {
		t.Fatal(err)
	}
	if err := receiver.Execute(want); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("repeated Receive = %v, want unavailable", err)
	}
	if !receiver.Stepable("/base") || len(receiver.Incoming()) != 0 {
		t.Fatal("Receive did not wake Actor and remove its candidate")
	}
	history := receiver.History("/base")
	if last := history[len(history)-1]; last.Kind != EventReceive || string(last.Body) != `"hello"` {
		t.Fatalf("admitted record = %+v", last)
	}
	if err := receiver.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if body := <-delivered; body != "hello" {
		t.Fatalf("delivered %q", body)
	}
}

func TestPartyTerminationDiscardsPendingAdmission(t *testing.T) {
	transport := NewInMemoryTransport()
	sender := standaloneActionParty(t, "P1", transport, func() StateMachine {
		return &schedulerMessageMachine{}
	})
	receiver := standaloneActionParty(t, "P2", transport, func() StateMachine {
		return &pendingTerminationMachine{}
	})
	if err := sender.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if err := receiver.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if len(receiver.Receivable()) != 1 {
		t.Fatal("message did not become an admission choice")
	}
	if err := receiver.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if !receiver.Terminated("/base") || len(receiver.Incoming()) != 0 || len(receiver.Receivable()) != 0 {
		t.Fatal("termination retained a message admission choice")
	}
	for _, event := range receiver.History("/base") {
		if event.Kind == EventReceive {
			t.Fatal("pending message entered a terminated Actor")
		}
	}
}

func TestPartyBuffersWhileActorIsActiveWithoutAdmitting(t *testing.T) {
	transport := NewInMemoryTransport()
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	sender := standaloneActionParty(t, "P1", transport, func() StateMachine {
		return &schedulerMessageMachine{}
	})
	receiver := standaloneActionParty(t, "P2", transport, func() StateMachine {
		return &pendingActivationMachine{entered: entered, release: release}
	})
	if err := receiver.Step("/base"); err != nil {
		t.Fatal(err)
	}
	stepped := make(chan error, 1)
	go func() { stepped <- receiver.Step("/base") }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("receiver did not enter blocking activation")
	}
	// Always unblock the test Actor, even if an assertion below fails.
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	if err := sender.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if len(receiver.Incoming()) != 1 {
		t.Fatal("active Actor prevented arrival into Party.Incoming")
	}
	if keys := receiver.Receivable(); len(keys) != 0 {
		t.Fatalf("active Actor offered Receive choices: %+v", keys)
	}
	key := MessageKey{SID: "/base", From: "P1", To: "P2", MID: "message"}
	if err := receiver.Receive(key); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("Receive during Activate = %v", err)
	}
	close(release)
	select {
	case err := <-stepped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("receiver did not complete released activation")
	}
	if keys := receiver.Receivable(); len(keys) != 1 || keys[0] != key {
		t.Fatalf("at-rest Actor admission choices = %+v", keys)
	}
}

type pendingTerminationMachine struct {
	Ports
	started Once
}

func (machine *pendingTerminationMachine) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.ListenAs[string]("P1", "message")
		return
	}
	schedule.Terminate()
}

type pendingActivationMachine struct {
	Ports
	started Once
	entered chan<- struct{}
	release <-chan struct{}
}

func (machine *pendingActivationMachine) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.ListenAs[string]("P1", "message")
		return
	}
	machine.entered <- struct{}{}
	<-machine.release
}

func standaloneActionParty(t *testing.T, id ID, transport Transport, factory func() StateMachine) *Party {
	t.Helper()
	library := NewLibrary()
	library.RegisterFactory("base", factory)
	party := NewParty(id, library)

	party.SetTransport(transport)
	return party
}
