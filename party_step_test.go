package dissy

import (
	"errors"
	"strings"
	"testing"
)

type preparingChildFailureParent struct {
	Ports
	started Once
}

func (machine *preparingChildFailureParent) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.Type("existing", "Idle")
		schedule.Input("existing", "start", "first")
		return
	}
	schedule.Input("existing", "start", "second")
	schedule.Type("newchild", "Idle")
	schedule.Input("newchild", "start", "prepared")
	schedule.Type("zbroken", "Fails")
	schedule.Input("zbroken", "start", "never delivered")
	schedule.Send("P2", "message", "never published")
}

type preparingChildFailureIdle struct{ Ports }

func (*preparingChildFailureIdle) Activate(*Schedule) {}

func TestChildFactoryPanicReleasesStepAndFamilyLocks(t *testing.T) {
	testChildFactoryFailureReleasesStepAndFamilyLocks(t, true)
}

func TestChildFactoryErrorReleasesStepAndFamilyLocks(t *testing.T) {
	testChildFactoryFailureReleasesStepAndFamilyLocks(t, false)
}

func testChildFactoryFailureReleasesStepAndFamilyLocks(t *testing.T, panicFactory bool) {
	t.Helper()
	transport := NewInMemoryTransport()
	t.Cleanup(func() { _ = transport.Close() })
	library := NewLibrary()
	library.RegisterFactory("base", func() StateMachine { return &preparingChildFailureParent{} })
	idleConstructed := 0
	library.RegisterFactory("Idle", func() StateMachine {
		idleConstructed++
		return &preparingChildFailureIdle{}
	})
	panicValue := errors.New("child factory panic")
	var existing *actorRuntime
	targetWasLocked := false
	library.RegisterFactory("Fails", func() StateMachine {
		// Preparation must already hold the existing family target while a
		// new child's factory runs. No concurrent goroutine holds this lock.
		targetWasLocked = !existing.mu.TryLock()
		if !targetWasLocked {
			existing.mu.Unlock()
		}
		if panicFactory {
			panic(panicValue)
		}
		var child *preparingChildFailureIdle
		return child
	})
	party := NewParty("P1", library)

	party.SetTransport(transport)
	endpoint := Endpoint{SID: "/base", Party: party.Me()}
	if err := party.Step(endpoint.SID); err != nil {
		t.Fatal(err)
	}
	source := party.actor(endpoint.SID)
	existing = party.actor(endpoint.Child("existing").SID)
	if existing == nil {
		t.Fatal("initial activation did not create the existing child")
	}
	sourceHistory := len(source.history)
	targetHistory := len(existing.history)
	var recovered any
	var stepErr error
	func() {
		defer func() { recovered = recover() }()
		stepErr = party.Step(endpoint.SID)
	}()
	if panicFactory {
		if recovered != panicValue {
			t.Fatalf("Step propagated %v, want the original panic value %v", recovered, panicValue)
		}
	} else {
		if recovered != nil {
			t.Fatalf("typed-nil factory panicked instead of returning an error: %v", recovered)
		}
		if stepErr == nil || !strings.Contains(stepErr.Error(), "returned nil") {
			t.Fatalf("Step error = %v, want rejection of the typed-nil child", stepErr)
		}
	}
	if !targetWasLocked || idleConstructed != 2 {
		t.Fatalf("factory failure did not exercise locked-target preparation: locked=%v, Idle constructions=%d", targetWasLocked, idleConstructed)
	}
	if party.Failure() == nil {
		t.Fatal("child factory failure did not fail the execution domain")
	}
	for name, actor := range map[string]*actorRuntime{"source": source, "family target": existing} {
		if !actor.mu.TryLock() {
			t.Fatalf("failure retained the %s actor lock", name)
		}
		actor.mu.Unlock()
	}
	if !party.activeMu.TryLock() {
		t.Fatal("failure retained the active-step registry lock")
	}
	activeSteps := len(party.active)
	party.activeMu.Unlock()
	if activeSteps != 0 {
		t.Fatalf("failure retained %d active-step reservations", activeSteps)
	}
	if !party.domain.actions.TryLock() {
		t.Fatal("failure retained the action barrier")
	}
	party.domain.actions.Unlock()
	if len(source.history) != sourceHistory || len(existing.history) != targetHistory {
		t.Fatal("failed preparation appended an activation or family ingress")
	}
	for _, child := range []ID{"newchild", "zbroken"} {
		if party.actor(endpoint.Child(child).SID) != nil {
			t.Fatalf("failed preparation published child %q", child)
		}
	}
	if outgoing := party.Outgoing(); len(outgoing) != 0 {
		t.Fatalf("failed preparation published sends: %+v", outgoing)
	}
}
