package dissy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSchedulerRunUntilIdleReturnsAndCanRunAgain(t *testing.T) {
	scheduler := NewScheduler()
	if err := scheduler.RunUntilIdle(); err != nil {
		t.Fatal(err)
	}
	activated := make(chan struct{}, 1)
	untilIdleParty(t, "P1", scheduler, NewInMemoryTransport(), &schedulerSilentMachine{activated: activated})
	if err := scheduler.RunUntilIdle(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-activated:
	default:
		t.Fatal("second run did not activate the new root")
	}
	if actions := scheduler.Actions(); len(actions) != 0 {
		t.Fatalf("actions remain after RunUntilIdle: %+v", actions)
	}
}

func TestSchedulerRunUntilIdleDrainsRemoteReceives(t *testing.T) {
	for _, fifo := range []bool{false, true} {
		t.Run(fmt.Sprintf("fifo=%v", fifo), func(t *testing.T) {
			scheduler := NewScheduler()
			if fifo {
				scheduler = NewFIFOScheduler()
			}
			transport := NewInMemoryTransport()
			received := make(chan string, 1)
			for _, id := range []ID{"P1", "P2"} {
				untilIdleParty(t, id, scheduler, transport, &schedulerMessageMachine{received: received})
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := scheduler.RunUntilIdle(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-received:
				if got != "hello" {
					t.Fatalf("received %q, want hello", got)
				}
			default:
				t.Fatal("RunUntilIdle returned before remote Receive and subsequent activation")
			}
			if actions := scheduler.Actions(); len(actions) != 0 {
				t.Fatalf("actions remain after RunUntilIdle: %+v", actions)
			}
		})
	}
}

func TestSchedulerRunUntilIdleCancelsProductiveActor(t *testing.T) {
	scheduler := NewFIFOScheduler()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	machine := &untilIdleProductiveMachine{cancel: cancel}
	party := untilIdleParty(t, "P1", scheduler, NewInMemoryTransport(), machine)
	if err := scheduler.RunUntilIdle(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunUntilIdle = %v, want cancellation", err)
	}
	if machine.steps != 5 || !party.Stepable("/base") {
		t.Fatalf("cancellation should leave productive Actor after 5 steps; steps=%d, stepable=%v", machine.steps, party.Stepable("/base"))
	}
	if err := party.Failure(); err != nil {
		t.Fatalf("cancellation failed Party: %v", err)
	}
}

func TestSchedulerAutomaticLoopsShareOwnership(t *testing.T) {
	for _, continuous := range []bool{false, true} {
		t.Run(fmt.Sprintf("continuous=%v", continuous), func(t *testing.T) {
			scheduler := NewScheduler()
			entered, release := make(chan struct{}), make(chan struct{})
			untilIdleParty(t, "P1", scheduler, NewInMemoryTransport(), &untilIdleBlockingMachine{entered: entered, release: release})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				if continuous {
					done <- scheduler.Run(ctx)
				} else {
					done <- scheduler.RunUntilIdle(ctx)
				}
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				close(release)
				t.Fatal("automatic loop did not start its activation")
			}
			for _, run := range []func(...context.Context) error{scheduler.Run, scheduler.RunUntilIdle} {
				if err := run(context.Background()); err == nil || !strings.Contains(err.Error(), "already running") {
					close(release)
					t.Fatalf("concurrent automatic loop = %v, want already running", err)
				}
			}
			cancel()
			close(release)
			awaitSchedulerCancellation(t, done)
			if err := scheduler.RunUntilIdle(context.Background()); err != nil {
				t.Fatalf("automatic ownership was not released: %v", err)
			}
		})
	}
}

func TestSchedulerRunUntilIdleReportsViolationAndPropagatesUnexpectedPanic(t *testing.T) {
	for _, unexpected := range []bool{false, true} {
		t.Run(fmt.Sprintf("unexpected=%v", unexpected), func(t *testing.T) {
			scheduler := NewScheduler()
			var failure any = Violation{Message: "deliberate until-idle failure"}
			if unexpected {
				failure = errors.New("unexpected until-idle failure")
			}
			party := untilIdleParty(t, "P1", scheduler, NewInMemoryTransport(), &untilIdlePanicMachine{failure: failure})
			var recovered any
			var err error
			func() {
				defer func() { recovered = recover() }()
				err = scheduler.RunUntilIdle(context.Background())
			}()
			if unexpected {
				if recovered != failure {
					t.Fatalf("panic = %v, want original panic %v", recovered, failure)
				}
			} else {
				var violation Violation
				if recovered != nil || !errors.As(err, &violation) {
					t.Fatalf("error=%v, panic=%v, want Violation returned as error", err, recovered)
				}
			}
			if party.Failure() == nil || party.Stepable("/base") {
				t.Fatal("failed Party can still execute")
			}
			if err := scheduler.RunUntilIdle(context.Background()); err == nil || strings.Contains(err.Error(), "already running") {
				t.Fatalf("next run = %v, want Party failure after automatic ownership is released", err)
			}
		})
	}
}

func TestSchedulerRunContextArguments(t *testing.T) {
	for _, continuous := range []bool{false, true} {
		t.Run(fmt.Sprintf("continuous=%v", continuous), func(t *testing.T) {
			var missing *Scheduler
			runMissing := missing.RunUntilIdle
			scheduler := NewScheduler()
			run := scheduler.RunUntilIdle
			if continuous {
				runMissing = missing.Run
				run = scheduler.Run
			}
			if err := runMissing(); err == nil {
				t.Fatal("nil Scheduler accepted")
			}
			activated := make(chan struct{}, 1)
			untilIdleParty(t, "P1", scheduler, NewInMemoryTransport(), &schedulerSilentMachine{activated: activated})
			if err := run(nil); err == nil || !strings.Contains(err.Error(), "nil scheduler context") {
				t.Fatalf("nil context = %v, want nil context error", err)
			}
			if err := run(context.Background(), context.Background()); err == nil || !strings.Contains(err.Error(), "at most one") {
				t.Fatalf("multiple contexts = %v, want context count error", err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if err := run(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled run = %v, want cancellation", err)
			}
			select {
			case <-activated:
				t.Fatal("rejected run activated an actor")
			default:
			}
			if err := scheduler.RunUntilIdle(); err != nil {
				t.Fatalf("rejected run retained scheduler ownership: %v", err)
			}
			select {
			case <-activated:
			default:
				t.Fatal("valid run did not activate the actor")
			}
		})
	}
}

func untilIdleParty(t *testing.T, id ID, scheduler *Scheduler, transport Transport, machine StateMachine) *Party {
	t.Helper()
	library := NewLibrary()
	library.RegisterFactory("base", func() StateMachine { return machine })
	party := NewParty(id)

	party.SetLibrary(library)
	party.SetTransport(transport)
	scheduler.Attach(party)
	return party
}

type untilIdleProductiveMachine struct {
	Ports
	steps  int
	cancel context.CancelFunc
}

func (machine *untilIdleProductiveMachine) Activate(schedule *Schedule) {
	machine.steps++
	schedule.Send("Remote", ID(fmt.Sprintf("m%d", machine.steps)), machine.steps)
	if machine.steps == 5 {
		machine.cancel()
	}
}

type untilIdleBlockingMachine struct {
	Ports
	entered chan<- struct{}
	release <-chan struct{}
}

func (machine *untilIdleBlockingMachine) Activate(*Schedule) {
	close(machine.entered)
	<-machine.release
}

type untilIdlePanicMachine struct {
	Ports
	failure any
}

func (machine *untilIdlePanicMachine) Activate(*Schedule) {
	panic(machine.failure)
}
