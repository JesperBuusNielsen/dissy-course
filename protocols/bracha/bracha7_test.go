package bracha_test

import (
	"bytes"
	"fmt"
	"math/rand"
	"slices"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
)

var sevenParties = []dissy.ID{"P1", "P2", "P3", "P4", "P5", "P6", "P7"}

// Change this registration to run the same tests against another solution.
func registerBracha7(library *dissy.Library) {
	library.Register[bracha.Bracha7]("base")
}

// bracha7Run lets a test choose individual deliveries and actor steps for seven
// Parties. After each action it reads the outputs at honest Parties to check agreement
// at every prefix.
type bracha7Run struct {
	t         *testing.T
	scheduler *dissy.Scheduler
	parties   map[dissy.ID]*dissy.Party
	outputs   map[dissy.ID][]dissy.Body
}

// Bracha itself is the root here. Party.Input and Party.Next exercise its
// ordinary sender/msg interface without introducing a second test protocol.
// A nil body means no message input; Body(`null`) is a real message.
func newBracha7Run(t *testing.T, sender dissy.ID, body dissy.Body, corrupt ...dissy.ID) *bracha7Run {
	t.Helper()
	run := &bracha7Run{
		t: t, scheduler: dissy.NewScheduler(),
		parties: make(map[dissy.ID]*dissy.Party), outputs: make(map[dissy.ID][]dissy.Body),
	}
	transport := dissy.NewInMemoryTransport()
	for _, id := range sevenParties {
		library := dissy.NewLibrary()
		faulty := slices.Contains(corrupt, id)
		if faulty {
			library.RegisterFactory("base", dissy.NewManualStateMachine)
		} else {
			registerBracha7(library)
		}
		party := dissy.NewParty(id)
		party.SetCorrupted(faulty)
		party.SetLibrary(library)
		party.SetTransport(transport)
		run.scheduler.Attach(party)
		run.parties[id] = party
		if sender != "" {
			if err := party.Input("sender", sender); err != nil {
				t.Fatal(err)
			}
		}
		if id == sender && body != nil {
			if err := party.Input("msg", body); err != nil {
				t.Fatal(err)
			}
		}
	}
	return run
}

func (run *bracha7Run) execute(action dissy.Action) {
	run.t.Helper()
	if err := run.scheduler.Execute(action); err != nil {
		run.t.Fatal(err)
	}
	run.checkAgreement()
}

func (run *bracha7Run) step(id dissy.ID) {
	run.t.Helper()
	run.execute(dissy.Action{Kind: dissy.ActionStep, Party: id, SID: "/base"})
}

func (run *bracha7Run) deliver(from, to, mid dissy.ID) {
	run.t.Helper()
	if from == to {
		return // Local sends are admitted atomically, without a Receive action.
	}
	key := dissy.MessageKey{SID: "/base", From: from, To: to, MID: mid}
	run.execute(dissy.Action{Kind: dissy.ActionReceive, Party: to, SID: key.SID, Message: key})
}

func (run *bracha7Run) send(from, to, mid dissy.ID, body string) {
	run.t.Helper()
	if err := run.parties[from].Instruct("/base", dissy.SendInstruction{To: to, MID: mid, Body: body}); err != nil {
		run.t.Fatal(err)
	}
	run.step(from)
}

// Check every execution prefix, not just the final state. Also retain every
// output, so producing the same value twice does not pass the agreement check.
func (run *bracha7Run) checkAgreement() {
	run.t.Helper()
	var agreed dissy.Body
	for _, id := range sevenParties {
		party := run.parties[id]
		if party.Corrupted() {
			continue
		}
		for body, ok := party.Next("msg"); ok; body, ok = party.Next("msg") {
			run.outputs[id] = append(run.outputs[id], body)
		}
		if len(run.outputs[id]) > 1 {
			run.t.Fatalf("%s output more than once: %s", id, run.outputs[id])
		}
		if len(run.outputs[id]) == 1 {
			body := run.outputs[id][0]
			if agreed != nil && !bytes.Equal(body, agreed) {
				run.t.Fatalf("honest parties disagree: %s output %s, another output %s", id, body, agreed)
			}
			agreed = body
		}
	}
}

func (run *bracha7Run) expectOutput(id dissy.ID, want dissy.Body) {
	run.t.Helper()
	run.checkAgreement()
	got := run.outputs[id]
	if len(got) != 1 || !bytes.Equal(got[0], want) {
		run.t.Fatalf("%s outputs = %s; want exactly one %s", id, got, want)
	}
}

func (run *bracha7Run) expectNoOutput() {
	run.t.Helper()
	run.checkAgreement()
	for id, outputs := range run.outputs {
		if len(outputs) != 0 {
			run.t.Fatalf("%s output prematurely: %s", id, outputs)
		}
	}
}

func (run *bracha7Run) expectAllHonest(want dissy.Body) {
	run.t.Helper()
	for _, id := range sevenParties {
		if !run.parties[id].Corrupted() {
			run.expectOutput(id, want)
		}
	}
}

func (run *bracha7Run) drain(seed int64, stepsOnly bool) {
	run.t.Helper()
	random := rand.New(rand.NewSource(seed))
	// A test watchdog only: the protocol has no timeout or delivery bound.
	for count := 0; count < 3000; count++ {
		actions := run.scheduler.Actions()
		if stepsOnly {
			actions = slices.DeleteFunc(actions, func(action dissy.Action) bool {
				return action.Kind != dissy.ActionStep
			})
		}
		if len(actions) == 0 {
			return
		}
		run.execute(actions[random.Intn(len(actions))])
	}
	run.t.Fatal("test execution did not become idle within 3000 actions")
}

func TestBracha7HonestSendersAndOpaqueValues(t *testing.T) {
	values := []dissy.Body{
		[]byte(`"hello"`), []byte(`null`), []byte(`false`),
		[]byte(`90071992547409931234567890`),
		[]byte(`{"z":9007199254740993,"a":{"text":"æ"}}`),
		[]byte(`["same","same",null,{"amount":10}]`),
	}
	for _, sender := range sevenParties {
		for i, body := range values {
			for _, seed := range []int64{1, 7, 42} {
				t.Run(fmt.Sprintf("%s/value%d/seed%d", sender, i, seed), func(t *testing.T) {
					run := newBracha7Run(t, sender, body)
					run.drain(seed, false)
					run.expectAllHonest(body)
				})
			}
		}
	}
}

func TestBracha7ToleratesTwoSilentParties(t *testing.T) {
	for _, sender := range []dissy.ID{"P1", "P3", "P5"} {
		for _, seed := range []int64{2, 17, 53} {
			t.Run(fmt.Sprintf("%s/seed%d", sender, seed), func(t *testing.T) {
				body := dissy.Body(`{"payment":["A","B",10]}`)
				run := newBracha7Run(t, sender, body, "P6", "P7")
				run.drain(seed, false)
				run.expectAllHonest(body)
			})
		}
	}
}

func TestBracha7WaitsForSenderAndMessageInputs(t *testing.T) {
	for _, sender := range []dissy.ID{"P1", "P7"} {
		t.Run(fmt.Sprintf("sender=%s", sender), func(t *testing.T) {
			run := newBracha7Run(t, "", nil)
			if err := run.parties[sender].Input("sender", sender); err != nil {
				t.Fatal(err)
			}
			run.drain(1, false)
			run.expectNoOutput()

			body := dissy.Body(`"provided later"`)
			if err := run.parties[sender].Input("msg", body); err != nil {
				t.Fatal(err)
			}
			run.drain(1, false)

			// Other callers may configure after the sender has published.
			for _, id := range sevenParties {
				if id == sender {
					continue
				}
				if err := run.parties[id].Input("sender", sender); err != nil {
					t.Fatal(err)
				}
			}
			run.drain(42, false)
			run.expectAllHonest(body)
		})
	}
}

func TestBracha7TwoCorruptReadiesCannotCreateAnOutput(t *testing.T) {
	run := newBracha7Run(t, "P1", nil, "P1", "P7")
	run.drain(1, true)
	for _, from := range []dissy.ID{"P1", "P7"} {
		for _, to := range []dissy.ID{"P2", "P3", "P4", "P5", "P6"} {
			run.send(from, to, "ready", "invented")
		}
	}
	run.drain(42, false)
	run.expectNoOutput()
}

func TestBracha7NeedsFiveMatchingEchoes(t *testing.T) {
	run := newBracha7Run(t, "P1", nil, "P1", "P7")
	run.drain(1, true)
	// Only P2 and P3 receive MSG, so there are two honest ECHOs. Even with
	// both faulty ECHOs, these four messages must not make P2 send READY.
	for _, id := range []dissy.ID{"P2", "P3"} {
		run.send("P1", id, "msg", "alpha")
		run.deliver("P1", id, "msg")
	}
	run.drain(1, true)
	run.deliver("P3", "P2", "echo")
	for _, id := range []dissy.ID{"P1", "P7"} {
		run.send(id, "P2", "echo", "alpha")
		run.deliver(id, "P2", "echo")
	}
	run.drain(1, true)
	for _, event := range run.parties["P2"].History("/base") {
		if event.Kind == dissy.EventSend && event.MID == "ready" {
			t.Fatal("four matching ECHOs caused P2 to send READY")
		}
	}
	run.expectNoOutput()
}

func TestBracha7FiveReadiesAndTerminationTwo(t *testing.T) {
	run := newBracha7Run(t, "P1", nil, "P1", "P7")
	run.drain(1, true)
	echoers := []dissy.ID{"P2", "P3", "P4"}
	for _, id := range echoers {
		run.send("P1", id, "msg", "alpha")
		run.deliver("P1", id, "msg")
	}
	run.drain(1, true)
	for _, to := range echoers {
		for _, from := range echoers {
			run.deliver(from, to, "echo")
		}
		for _, from := range []dissy.ID{"P1", "P7"} {
			run.send(from, to, "echo", "alpha")
			if from != "P7" || to != "P4" {
				run.deliver(from, to, "echo")
			}
		}
	}
	run.drain(1, true)

	// P2 and P3 have five ECHOs and send READY. P2 sees their two READYs
	// plus two faulty READYs: four must still be insufficient for output.
	run.deliver("P3", "P2", "ready")
	for _, from := range []dissy.ID{"P1", "P7"} {
		run.send(from, "P2", "ready", "alpha")
		run.deliver(from, "P2", "ready")
	}
	run.drain(1, true)
	run.expectNoOutput()

	// Give P4 its fifth ECHO. Its READY is P2's fifth, so P2 outputs.
	run.deliver("P7", "P4", "echo")
	run.drain(1, true)
	run.deliver("P4", "P2", "ready")
	run.drain(1, true)
	run.expectOutput("P2", dissy.Body(`"alpha"`))

	// Faulty parties now stop. P5 and P6 receive only three ECHOs; only the
	// three-READY relay can let them join and satisfy Termination 2.
	run.drain(53, false)
	run.expectAllHonest(dissy.Body(`"alpha"`))
}

func TestBracha7AgreementWithEquivocationAndMixedSchedules(t *testing.T) {
	for seed := int64(0); seed < 12; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			run := newBracha7Run(t, "P1", nil, "P1", "P7")
			run.drain(seed, true)
			random := rand.New(rand.NewSource(seed))
			for _, to := range []dissy.ID{"P2", "P3", "P4", "P5", "P6"} {
				for _, from := range []dissy.ID{"P1", "P7"} {
					mids := []dissy.ID{"echo", "ready"}
					if from == "P1" {
						mids = append(mids, "msg")
					}
					for _, mid := range mids {
						body := []string{"alpha", "beta"}[random.Intn(2)]
						run.send(from, to, mid, body)
					}
				}
			}
			run.drain(seed, false)
			// Equivocation need not produce any output. Once one honest party
			// outputs, however, all honest parties must eventually output it.
			for _, outputs := range run.outputs {
				if len(outputs) == 1 {
					run.expectAllHonest(outputs[0])
					break
				}
			}
		})
	}
}
