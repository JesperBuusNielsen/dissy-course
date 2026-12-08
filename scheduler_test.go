package dissy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSchedulerRotatesPartiesKindsAndActorChoices(t *testing.T) {
	scheduler := NewScheduler()
	actions := []Action{
		{Kind: ActionStep, Party: "P1", SID: "/base/A"},
		{Kind: ActionStep, Party: "P1", SID: "/base/B"},
		{Kind: ActionReceive, Party: "P1", SID: "/base/A", Message: MessageKey{SID: "/base/A", From: "P2", To: "P1", MID: "message"}},
		{Kind: ActionSnapshot, Party: "P1"},
		{Kind: ActionStep, Party: "P2", SID: "/base"},
	}
	slices.SortFunc(actions, compareActions)
	want := []Action{actions[0], actions[2], actions[3], actions[4], actions[1], actions[2], actions[3], actions[4], actions[0]}
	for index, expected := range want {
		got := scheduler.choose(actions)
		if got != expected {
			t.Fatalf("choice %d = %+v, want %+v", index, got, expected)
		}
		scheduler.completed(got)
	}
}

func TestSchedulerNewActorsDoNotStarveSnapshot(t *testing.T) {
	scheduler := NewScheduler()
	snapshot := Action{Kind: ActionSnapshot, Party: "P1"}
	for index := range 100 {
		// This newly enabled Step sorts after the previous Step. A single
		// global action cursor would keep taking such Steps indefinitely.
		step := Action{Kind: ActionStep, Party: "P1", SID: SID(fmt.Sprintf("/base/child%04d", index))}
		actions := []Action{step, snapshot}
		got := scheduler.choose(actions)
		if got != step {
			t.Fatalf("choice before snapshot = %+v, want %+v", got, step)
		}
		scheduler.completed(got)
		if got = scheduler.choose(actions); got != snapshot {
			t.Fatalf("choice after new Actor = %+v, want Snapshot", got)
		}
		scheduler.completed(got)
	}
}

func TestSchedulerChoiceSurvivesDisabledAndNewActions(t *testing.T) {
	scheduler := NewScheduler()
	previous := Action{Kind: ActionStep, Party: "P2", SID: "/base"}
	scheduler.completed(previous)
	actions := []Action{
		{Kind: ActionStep, Party: "P1", SID: "/base"},
		{Kind: ActionReceive, Party: "P2", SID: "/base"},
	}
	if got := scheduler.choose(actions); got != actions[1] {
		t.Fatalf("successor of removed action = %+v, want %+v", got, actions[1])
	}
	scheduler.completed(actions[1])
	if got := scheduler.choose(actions[:1]); got != actions[0] {
		t.Fatalf("wrapped successor = %+v, want %+v", got, actions[0])
	}
}

func TestSchedulerReofferedEntryJoinsBehindWaitingActions(t *testing.T) {
	first := Action{Kind: ActionDecision, SID: "/base/joint", Decision: "first", Order: 1}
	older := Action{Kind: ActionDecision, SID: "/base/joint", Decision: "older", Order: 2}
	newer := Action{Kind: ActionDecision, SID: "/base/joint", Decision: "newer", Order: 3}
	step := Action{Kind: ActionStep, Party: "P1", SID: "/base"}
	for _, policy := range []struct {
		scheduler *Scheduler
		want      []Action
	}{
		{NewFIFOScheduler(), []Action{step, older, newer, first}},
		{NewScheduler(), []Action{older, step, newer, first}},
	} {
		// All scans below use the sorted order returned by Actions.
		policy.scheduler.observeActions([]Action{first, older, step})
		policy.scheduler.observeActions([]Action{older, newer, step}) // first has been withdrawn.
		available := []Action{first, older, newer, step}
		for _, want := range policy.want {
			got := policy.scheduler.choose(available)
			if got != want {
				t.Fatalf("next selection = %+v, want %+v", got, want)
			}
			policy.scheduler.completed(got)
			available = slices.DeleteFunc(available, func(action Action) bool { return action == got })
		}
	}
}

// Each A starts another A. All of their SIDs sort before the sibling Z.
type schedulerBranch struct{ Ports }

func (machine *schedulerBranch) Activate(schedule *Schedule) {
	schedule.Type("A", "branch")
	schedule.Input("A", "grow", true)
	if _, branch := machine.Inputs.Get("grow"); !branch {
		schedule.Type("Z", "leaf")
		schedule.Input("Z", "start", true)
	}
	schedule.Terminate()
}

func TestSchedulerNewDescendantDoesNotOvertakeWaitingSibling(t *testing.T) {
	library := NewLibrary()
	library.Register[schedulerBranch]("base")
	library.Register[schedulerBranch]("branch")
	library.Register[schedulerSilentMachine]("leaf")
	party := NewParty("P1", library)
	transport := NewInMemoryTransport()
	defer transport.Close()
	party.SetTransport(transport)
	scheduler := NewScheduler()
	scheduler.Attach(party)
	for range 3 { // root, A, Z
		if acted, err := scheduler.Advance(); err != nil || !acted {
			t.Fatalf("advance = %t, %v", acted, err)
		}
	}
	if party.Stepable("/base/Z") || !party.Stepable("/base/A/A") {
		t.Fatal("the new descendant overtook its parent's waiting sibling")
	}
}

func TestFIFOSchedulerRepeatingEmulatorOfferYields(t *testing.T) {
	for _, manual := range []bool{false, true} {
		t.Run(fmt.Sprintf("manual-first-choice=%t", manual), func(t *testing.T) {
			var choices []string
			delivered := false
			probe := emulatorStreamProbe{
				getMenu: func(*EmulatorView) EmulatorMenu {
					var menu EmulatorMenu
					menu.Offer(EmulatorDecision{ID: "inspect", Arbitrary: true})
					if !delivered {
						menu.Require(EmulatorDecision{ID: "deliver"}, "P1")
					}
					return menu
				},
				selectChoice: func(choice EmulatorChoice, schedules Schedules) {
					choices = append(choices, choice.ID)
					if choice.ID == "deliver" {
						delivered = true
						schedules["P1"].Output("msg", 1)
					}
				},
			}
			library := NewLibrary()
			library.Register[menuApplication]("base")
			library.RegisterEmulator("Joint", NewEmulator(func() Emulator { return probe }))
			party := NewParty("P1", library)
			transport := NewInMemoryTransport()
			defer transport.Close()
			party.SetTransport(transport)
			scheduler := NewFIFOScheduler()
			scheduler.Attach(party)
			testEmulatorStep(t, party)
			testEmulatorStep(t, party) // Drain the setup activation.
			decisions := scheduler.EmulatorDecisions()
			if len(decisions) != 2 || decisions[0].ID != "inspect" || decisions[1].ID != "deliver" {
				t.Fatalf("unexpected menu: %+v", decisions)
			}
			if manual {
				inspect := decisions[0].Action()
				inspect.Value = "17"
				if err := scheduler.Execute(inspect); err != nil {
					t.Fatal(err)
				}
			} else if acted, err := scheduler.Advance(); err != nil || !acted {
				t.Fatalf("first automatic choice = %t, %v", acted, err)
			}
			if acted, err := scheduler.Advance(); err != nil || !acted {
				t.Fatalf("second choice = %t, %v", acted, err)
			}
			if !slices.Equal(choices, []string{"inspect", "deliver"}) || testEmulatorOutputCount(party, "/base/joint") != 1 {
				t.Fatalf("selected %v, want inspect then deliver", choices)
			}
			if err := scheduler.Execute(decisions[1].Action()); !errors.Is(err, ErrActionUnavailable) {
				t.Fatalf("stale delivery selection = %v", err)
			}
		})
	}
}

func TestSchedulerNotifyIsBufferedAndCoalesced(t *testing.T) {
	scheduler := NewScheduler()
	for range 100 {
		scheduler.Notify()
	}
	select {
	case <-scheduler.changed:
	default:
		t.Fatal("notification was lost before a waiter started")
	}
	select {
	case <-scheduler.changed:
		t.Fatal("notifications were not coalesced")
	default:
	}
}

func TestSchedulerIdleRunWaitsUntilCancellation(t *testing.T) {
	scheduler := NewScheduler()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	select {
	case err := <-done:
		cancel()
		t.Fatalf("idle scheduler returned before cancellation: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	awaitSchedulerCancellation(t, done)
}

func TestSchedulerRejectsAmbiguousPartyIdentity(t *testing.T) {
	scheduler := NewScheduler()
	first := schedulerTestParty(t, "P1", func() StateMachine { return &schedulerSilentMachine{} })
	second := schedulerTestParty(t, "P1", func() StateMachine { return &schedulerSilentMachine{} })
	scheduler.Attach(first)
	scheduler.Attach(first)
	if err := setupError(func() { scheduler.Attach(second) }); err == nil {
		t.Fatal("accepted two different Parties with one name")
	}
	if err := setupError(func() { NewScheduler().Attach(first) }); err == nil {
		t.Fatal("attached one Party to two schedulers")
	}
	if actions := scheduler.Actions(); len(actions) != 1 || actions[0].Party != "P1" {
		t.Fatalf("actions after rejected attachments = %+v", actions)
	}
}

func TestSchedulerRejectsActionsForAnUnattachedParty(t *testing.T) {
	err := NewScheduler().Execute(Action{Kind: ActionStep, Party: "P1", SID: "/base"})
	if !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("execute unattached party: %v", err)
	}
}

func TestSchedulerWakesWhenRootIsCreated(t *testing.T) {
	activated := make(chan struct{}, 1)
	party := NewParty("P1")
	party.SetTransport(NewInMemoryTransport())
	library := NewLibrary()
	library.RegisterFactory("base", func() StateMachine {
		return &schedulerSilentMachine{activated: activated}
	})
	scheduler := NewScheduler()
	scheduler.Attach(party)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	party.SetLibrary(library)
	select {
	case <-activated:
	case err := <-done:
		t.Fatalf("scheduler exited before activation: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("idle scheduler did not wake for new root")
	}
	cancel()
	awaitSchedulerCancellation(t, done)
}

func TestSchedulerSharesOrSeparatesPartiesWithoutTransportDecisions(t *testing.T) {
	for _, shared := range []bool{true, false} {
		t.Run(fmt.Sprintf("shared=%v", shared), func(t *testing.T) {
			world := NewTestParties()
			received := make(chan string, 1)
			schedulers := []*Scheduler{NewScheduler()}
			for index, id := range []ID{"P1", "P2"} {
				library := NewLibrary()
				library.RegisterFactory("base", func() StateMachine {
					return &schedulerMessageMachine{received: received}
				})
				party, err := world.AddConfiguredParty(PartyConfig{Me: id}, library, nil)
				if err != nil {
					t.Fatal(err)
				}
				if !shared && index != 0 {
					schedulers = append(schedulers, NewScheduler())
				}
				schedulers[len(schedulers)-1].Attach(party)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, len(schedulers))
			for _, scheduler := range schedulers {
				go func() { done <- scheduler.Run(ctx) }()
			}
			select {
			case body := <-received:
				if body != "hello" {
					t.Fatalf("received %q, want hello", body)
				}
			case err := <-done:
				t.Fatalf("scheduler stopped before message delivery: %v", err)
			case <-time.After(2 * time.Second):
				t.Fatal("parties did not communicate through their independent scheduling boundaries")
			}
			cancel()
			for range schedulers {
				awaitSchedulerCancellation(t, done)
			}
		})
	}
}

func TestSchedulerRunReportsProtocolFailure(t *testing.T) {
	party := schedulerTestParty(t, "P1", func() StateMachine {
		return &schedulerPanicMachine{}
	})
	scheduler := NewScheduler()
	scheduler.Attach(party)
	err := scheduler.Run()
	if err == nil || !strings.Contains(err.Error(), "deliberate scheduler failure") {
		t.Fatalf("Run failure = %v", err)
	}
	if party.Failure() == nil {
		t.Fatal("protocol panic did not fail its Party execution domain")
	}
}

type schedulerPanicMachine struct{ Ports }

func (*schedulerPanicMachine) Activate(*Schedule) {
	panic(Violation{Message: "deliberate scheduler failure"})
}

type schedulerSilentMachine struct {
	Ports
	activated chan<- struct{}
}

func (machine *schedulerSilentMachine) Activate(*Schedule) {
	if machine.activated != nil {
		machine.activated <- struct{}{}
	}
}

type schedulerMessageMachine struct {
	Ports
	started  Once
	received chan<- string
}

func (machine *schedulerMessageMachine) Activate(schedule *Schedule) {
	if machine.Me() == "P1" {
		if machine.started.First() {
			schedule.Send("P2", "message", "hello")
		}
		return
	}
	if machine.started.First() {
		schedule.ListenAs[string]("P1", "message")
	}
	if body, ok := machine.Messages.GetAs[string]("P1", "message"); ok {
		machine.received <- body
		schedule.Terminate()
	}
}

func schedulerTestParty(t *testing.T, id ID, factory func() StateMachine) *Party {
	t.Helper()
	library := NewLibrary()
	library.RegisterFactory("base", factory)
	party := NewParty(id, library)
	party.SetTransport(NewInMemoryTransport())
	return party
}

func awaitSchedulerCancellation(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("scheduler stopped with %v, want cancellation", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("scheduler did not stop after cancellation")
	}
}

// A disk checkpoint must not occupy the scheduler dispatch lock. Already
// runnable steps proceed, while RunUntilIdle waits for durable progress.
func TestSchedulerPersistenceRunsInBackgroundUntilIdle(t *testing.T) {
	for _, cancelPending := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%v", cancelPending), func(t *testing.T) {
			persist, err := NewPersist(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			release := make(chan struct{})
			released := false
			defer func() {
				if !released {
					close(release)
				}
				if err := persist.Close(); err != nil {
					t.Error(err)
				}
			}()
			persist.beforeCheckpoint = func() { <-release }
			progress := make(chan int, 2)
			library := NewLibrary()
			library.RegisterFactory("base", func() StateMachine { return &schedulerPersistenceMachine{progress: progress} })
			party := NewParty("P1", library)
			party.SetTransport(NewInMemoryTransport())
			if err := party.SetPersist(persist); err != nil {
				t.Fatal(err)
			}
			scheduler := NewFIFOScheduler()
			scheduler.Attach(party)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- scheduler.RunUntilIdle(ctx) }()
			for step := range 2 {
				select {
				case got := <-progress:
					if got != step {
						t.Fatalf("step %d, want %d", got, step)
					}
				case err := <-done:
					t.Fatalf("scheduler stopped before the two steps finished: %v", err)
				case <-ctx.Done():
					t.Fatal("disk persistence prevented runnable steps")
				}
			}
			select {
			case err := <-done:
				t.Fatalf("RunUntilIdle returned with a checkpoint pending: %v", err)
			case <-time.After(20 * time.Millisecond):
			}
			if _, ok := party.Get("done"); ok {
				t.Fatal("unpersisted result escaped")
			}
			if cancelPending {
				cancel()
				awaitSchedulerCancellation(t, done)
				return
			}
			close(release)
			released = true
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("scheduler did not notice completed persistence")
			}
			if _, ok := party.Get("done"); !ok {
				t.Fatal("idle returned before publishing the completed result")
			}
			if party.PersistencePending() {
				t.Fatal("idle returned with pending persistence")
			}
		})
	}
}

type schedulerPersistenceMachine struct {
	Ports
	progress chan<- int
	step     int
}

func (machine *schedulerPersistenceMachine) Activate(schedule *Schedule) {
	schedule.Output("done", machine.step)
	machine.progress <- machine.step
	if machine.step == 1 {
		schedule.Terminate()
	}
	machine.step++
}
