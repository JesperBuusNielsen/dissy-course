package fifo_test

import (
	"bytes"
	"fmt"
	"math/rand"
	"slices"
	"strconv"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/fifo"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

// This is the one registration to change when testing a student's receiver.
func registerReceiver(library *dissy.Library) {
	library.Register[fifo.WindowedFIFOR]("FIFOR")
}

// fifoApplication is the test’s base actor on each Party. It configures its FIFO child,
// supplies the sender’s values, and exposes the receiver’s outputs for the test to
// read.
type fifoApplication struct {
	dissy.Ports
	started dissy.Once
	role    dissy.ID
	peer    dissy.ID
	values  []dissy.Body
}

func (machine *fifoApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("fifo", machine.role)
		schedule.Input("fifo", "peer", machine.peer)
		for _, body := range machine.values {
			schedule.Input("fifo", "outgoing", body)
		}
		return
	}
	for body, ok := machine.Outputs.Next("fifo", "incoming"); ok; body, ok = machine.Outputs.Next("fifo", "incoming") {
		schedule.Output("received", body)
	}
}

// fifoRun drives two Parties over in-memory transport. It records which numbered
// packets reached the receiver separately from the sequence that the receiver released
// to its parent.
type fifoRun struct {
	t         *testing.T
	scheduler *dissy.Scheduler
	receiver  *dissy.Party
	outputs   []dissy.Body
	delivered map[int]bool
}

func startFIFO(t *testing.T, values []dissy.Body, register func(*dissy.Library)) *fifoRun {
	t.Helper()
	run := &fifoRun{t: t, scheduler: dissy.NewScheduler(), delivered: make(map[int]bool)}
	transport := dissy.NewInMemoryTransport()
	for _, id := range []dissy.ID{"P1", "P2"} {
		role, peer := dissy.ID("FIFOS"), dissy.ID("P2")
		var outgoing []dissy.Body
		if id == "P1" {
			outgoing = values
		} else {
			role, peer = "FIFOR", "P1"
		}
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *fifoApplication {
			return &fifoApplication{role: role, peer: peer, values: outgoing}
		})
		library.Register[fifo.FIFOS]()
		register(library)
		party := dissy.NewParty(id, library)
		party.SetTransport(transport)
		run.scheduler.Attach(party)
		if id == "P2" {
			run.receiver = party
		}
		run.step(id, "/base")
	}
	// Open the receive window, then let the unchanged sender queue every body.
	run.step("P2", "/base/fifo")
	run.step("P1", "/base/fifo")
	return run
}

func (run *fifoRun) step(party dissy.ID, sid dissy.SID) {
	run.t.Helper()
	run.execute(dissy.Action{Kind: dissy.ActionStep, Party: party, SID: sid})
}

func (run *fifoRun) execute(action dissy.Action) {
	run.t.Helper()
	if err := run.scheduler.Execute(action); err != nil {
		run.t.Fatal(err)
	}
	if action.Kind == dissy.ActionReceive {
		number, err := strconv.Atoi(string(action.Message.MID))
		if err != nil {
			run.t.Fatalf("unexpected message number: %s", action.Message.MID)
		}
		run.delivered[number] = true
	}
}

func message(number int) dissy.MessageKey {
	return dissy.MessageKey{SID: "/base/fifo", From: "P1", To: "P2", MID: util.ToID(number)}
}

func (run *fifoRun) deliver(number int) {
	run.t.Helper()
	run.execute(dissy.Action{Kind: dissy.ActionReceive, Party: "P2", SID: "/base/fifo", Message: message(number)})
}

func (run *fifoRun) deliveredPrefix() int {
	end := 0
	for run.delivered[end+1] {
		end++
	}
	return end
}

func reverseDeliveryNumbers(t *testing.T, available []dissy.MessageKey) []int {
	t.Helper()
	numbers := make([]int, len(available))
	for i, key := range available {
		number, err := strconv.Atoi(string(key.MID))
		if err != nil || number < 1 || key != message(number) {
			t.Fatalf("unexpected message from the ordinary FIFO sender: %s", key)
		}
		numbers[i] = number
	}
	slices.Sort(numbers)
	slices.Reverse(numbers)
	return numbers
}

func (run *fifoRun) readOutputs() []dissy.Body {
	run.t.Helper()
	if run.receiver.Stepable("/base") {
		run.step("P2", "/base")
	}
	for body, ok := run.receiver.Next("received"); ok; body, ok = run.receiver.Next("received") {
		run.outputs = append(run.outputs, body)
	}
	return run.outputs
}

func (run *fifoRun) expectOutputs(want []dissy.Body) {
	run.t.Helper()
	got := run.readOutputs()
	if !slices.EqualFunc(got, want, sameBody) {
		run.t.Fatalf("outputs = %s; want %s", got, want)
	}
}

func sameBody(a, b dissy.Body) bool { return bytes.Equal(a, b) }

func bodies(count int) []dissy.Body {
	values := make([]dissy.Body, count)
	for n := range values {
		values[n] = dissy.Body(fmt.Sprintf(`{"number":%d,"text":"body-%d"}`, n+1, count-n))
	}
	return values
}

// A batch freezes the currently deliverable messages before activating R.
// RunUntilIdle would continually interleave delivery and activation, hiding
// the difference between a one-message and a ten-message window.
func (run *fifoRun) completeBatches(values []dissy.Body) int {
	run.t.Helper()
	completed, batches := run.deliveredPrefix(), 0
	run.expectOutputs(values[:completed])
	for completed < len(values) {
		available := run.receiver.Receivable()
		if len(available) == 0 {
			run.t.Fatalf("receiver stalled after %d outputs and %d batches", completed, batches)
		}
		// In particular, MID 10 arrives before MID 1. Numeric order must not
		// be confused with the Messages iterator's lexicographic batch order.
		for _, n := range reverseDeliveryNumbers(run.t, available) {
			run.deliver(n)
		}
		run.expectOutputs(values[:completed])
		run.step("P2", "/base/fifo")
		completed = run.deliveredPrefix()
		batches++
		run.expectOutputs(values[:completed])
	}
	if len(run.receiver.Receivable()) != 0 {
		run.t.Fatal("messages remain after the input stream was delivered")
	}
	run.expectOutputs(values)
	return batches
}

func TestWindowedFIFOUsesRoughlyTenBatchesFor100Messages(t *testing.T) {
	values := bodies(100)
	windowed := startFIFO(t, values, registerReceiver)
	batches := windowed.completeBatches(values)
	// Allow small differences around a nominal ten-message window, but reject
	// one-at-a-time delivery and an effective twenty-message (or larger) window.
	if batches <= 5 || batches > 12 {
		t.Fatalf("windowed FIFO used %d batches; want more than 5 and at most 12", batches)
	}
	oneAtATime := startFIFO(t, values, func(library *dissy.Library) {
		library.Register[fifo.FIFOR]("FIFOR")
	})
	if batches := oneAtATime.completeBatches(values); batches != 100 {
		t.Fatalf("original FIFO used %d batches; want 100", batches)
	}
	t.Logf("100 messages: %d receiver data activations with the window, 100 with the original FIFO; initialization excluded", batches)
}

func TestWindowedFIFOBlocksAtAGap(t *testing.T) {
	values := bodies(20)
	run := startFIFO(t, values, registerReceiver)
	initial := reverseDeliveryNumbers(t, run.receiver.Receivable())
	if !slices.Contains(initial, 1) {
		t.Fatal("receiver did not initially listen for message 1")
	}
	for _, n := range initial {
		if n == 1 {
			continue
		}
		run.deliver(n)
		run.step("P2", "/base/fifo")
		run.expectOutputs(nil)
	}
	// New listens may open while the gap remains. Only FIFO output is required.
	run.deliver(1)
	run.step("P2", "/base/fifo")
	run.expectOutputs(values[:run.deliveredPrefix()])
	run.completeBatches(values)
}

func TestWindowedFIFOAdvancesAfterAPartialPrefix(t *testing.T) {
	values := bodies(20)
	run := startFIFO(t, values, registerReceiver)
	for _, n := range []int{4, 2, 1, 3} {
		run.deliver(n)
	}
	run.step("P2", "/base/fifo")
	run.expectOutputs(values[:4])
	run.completeBatches(values)
}

func TestWindowedFIFOHandlesShortAndPartialFinalWindows(t *testing.T) {
	for _, count := range []int{0, 1, 9, 10, 11, 103} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			values := bodies(count)
			run := startFIFO(t, values, registerReceiver)
			run.completeBatches(values)
		})
	}
}

func TestWindowedFIFOPreservesOpaqueAndRepeatedBodies(t *testing.T) {
	values := []dissy.Body{
		[]byte(`null`), []byte(`"same"`), []byte(`"same"`), []byte(`false`),
		[]byte(`37`), []byte(`{"nested":["æ",true]}`), []byte(`[]`), []byte(`{}`),
		[]byte(`[1,2,3]`), []byte(`"last in first window"`), []byte(`null`),
	}
	startFIFO(t, values, registerReceiver).completeBatches(values)
}

func TestWindowedFIFOPreservesEveryPrefixUnderMixedSchedules(t *testing.T) {
	for _, seed := range []int64{1, 7, 42, 2143} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			values := bodies(103)
			run := startFIFO(t, values, registerReceiver)
			random := rand.New(rand.NewSource(seed))
			// This is a test watchdog, not a protocol timeout or delivery bound.
			for actions := 0; actions < 1000; actions++ {
				got := run.readOutputs()
				if len(got) > run.deliveredPrefix() || len(got) > len(values) || !slices.EqualFunc(got, values[:len(got)], sameBody) {
					t.Fatalf("incorrect output prefix after %d actions: %s", actions, got)
				}
				menu := run.scheduler.Actions()
				if len(menu) == 0 {
					run.expectOutputs(values)
					return
				}
				run.execute(menu[random.Intn(len(menu))])
			}
			t.Fatal("test execution did not become idle within 1000 actions")
		})
	}
}
