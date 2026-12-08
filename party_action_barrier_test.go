package dissy

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

const actionBarrierTestTimeout = 3 * time.Second

type actionBarrierMachine struct {
	Ports
	entered        chan<- struct{}
	release        <-chan struct{}
	panicOnRelease bool
	calls          *atomic.Int32
}

func (machine *actionBarrierMachine) Activate(*Schedule) {
	if machine.calls != nil {
		machine.calls.Add(1)
	}
	if machine.entered != nil {
		machine.entered <- struct{}{}
	}
	if machine.release != nil {
		<-machine.release
	}
	if machine.panicOnRelease {
		panic("deliberate action-barrier failure")
	}
}

func awaitActionBarrier[T any](t *testing.T, values <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(actionBarrierTestTimeout):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func TestPartyObserversWaitForExclusiveActionBarrier(t *testing.T) {
	library := NewLibrary()
	library.Register[actionBarrierMachine]("base")
	p := NewParty("barrierparty", library)
	p.SetTransport(NewInMemoryTransport())
	endpoint := Endpoint{Party: p.Me(), SID: BaseSID}

	p.domain.actions.Lock()
	observed := make(chan []Endpoint, 1)
	go func() { observed <- p.Endpoints() }()
	select {
	case <-observed:
		p.domain.actions.Unlock()
		t.Fatal("Endpoints crossed an exclusive snapshot/restore action barrier")
	case <-time.After(30 * time.Millisecond):
	}
	p.domain.actions.Unlock()

	endpoints := awaitActionBarrier(t, observed, "Endpoints after the barrier opened")
	if len(endpoints) != 1 || endpoints[0] != endpoint {
		t.Fatalf("Endpoints after barrier = %v, want [%s]", endpoints, endpoint)
	}
}

type actionBarrierParent struct {
	Ports
	started Once
}

func (machine *actionBarrierParent) Activate(schedule *Schedule) {
	if machine.started.First() {
		for _, child := range []ID{"failing", "finishing", "probe"} {
			schedule.Type(child, child)
			schedule.Input(child, "start", true)
		}
	}
}

func TestFatalActionClosesGateBeforeConcurrentActionsFinish(t *testing.T) {
	world := NewTestParties()
	library := NewLibrary()
	library.Register[actionBarrierParent]("base")
	failingEntered := make(chan struct{}, 1)
	failingRelease := make(chan struct{})
	finishingEntered := make(chan struct{}, 1)
	finishingRelease := make(chan struct{})
	probeCalls := &atomic.Int32{}

	library.RegisterFactory("failing", func() StateMachine {
		return &actionBarrierMachine{
			entered:        failingEntered,
			release:        failingRelease,
			panicOnRelease: true,
		}
	})
	library.RegisterFactory("finishing", func() StateMachine {
		return &actionBarrierMachine{entered: finishingEntered, release: finishingRelease}
	})
	library.RegisterFactory("probe", func() StateMachine {
		return &actionBarrierMachine{calls: probeCalls}
	})
	party := MustID("failuregateparty")
	if err := world.AddParty(party, library); err != nil {
		t.Fatal(err)
	}
	root := Endpoint{Party: party, SID: BaseSID}
	if err := world.Step(root); err != nil {
		t.Fatal(err)
	}
	failing, finishing, probe := root.Child("failing"), root.Child("finishing"), root.Child("probe")

	failingDone := make(chan any, 1)
	go func() {
		defer func() { failingDone <- recover() }()
		_ = world.Step(failing)
	}()
	finishingDone := make(chan error, 1)
	go func() { finishingDone <- world.Step(finishing) }()
	awaitActionBarrier(t, failingEntered, "failing Actor to enter Activate")
	awaitActionBarrier(t, finishingEntered, "concurrent Actor to enter Activate")
	close(failingRelease)

	deadline := time.Now().Add(actionBarrierTestTimeout)
	for {
		world.domain.mu.RLock()
		stopping := world.domain.stopping != nil
		world.domain.mu.RUnlock()
		if stopping {
			break
		}
		if time.Now().After(deadline) {
			close(finishingRelease)
			t.Fatal("fatal Actor did not close the Party action gate")
		}
		time.Sleep(time.Millisecond)
	}

	probeDone := make(chan struct{})
	var probeError error
	go func() {
		probeError = world.Step(probe)
		close(probeDone)
	}()
	select {
	case <-probeDone:
		if probeError == nil {
			close(finishingRelease)
			t.Fatal("an action admitted after the failure gate closed")
		}
	case <-time.After(30 * time.Millisecond):
		// The failure publisher may already be waiting exclusively; in that case
		// the new action waits behind it instead of observing the stopping flag.
	}
	if got := probeCalls.Load(); got != 0 {
		close(finishingRelease)
		t.Fatalf("probe Actor activated %d times after the failure gate closed", got)
	}

	close(finishingRelease)
	// The failure may become visible to the Step's post-activation
	// housekeeping, so its return value may report that failure. Its already
	// admitted activation must nevertheless have completed before publication.
	_ = awaitActionBarrier(t, finishingDone, "pre-admitted concurrent Step")
	if history := world.History(finishing); len(history) != 2 || history[0].Kind != EventInput || history[1].Kind != EventActivate {
		t.Fatalf("pre-admitted Actor history = %+v, want its completed activation", history)
	}
	if recovered := awaitActionBarrier(t, failingDone, "failing Step to publish failure"); recovered == nil {
		t.Fatal("failing Step did not propagate its protocol panic")
	}
	select {
	case <-probeDone:
		if probeError == nil {
			t.Fatal("probe Step succeeded after failure")
		}
	case <-time.After(actionBarrierTestTimeout):
		t.Fatal("probe Step remained blocked after failure was published")
	}
	if got := probeCalls.Load(); got != 0 {
		t.Fatalf("probe Actor activated %d times after failure", got)
	}
	if failure := world.Failure(); failure == nil {
		t.Fatal("Party did not retain the fatal action failure")
	} else if got := failure.Error(); got == "" {
		t.Fatal(fmt.Errorf("Party retained an empty failure: %v", failure))
	}
}
