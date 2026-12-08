package svup_test

import (
	"context"
	cryptorand "crypto/rand"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/protocols/svup"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

type silentMachine struct{ dissy.Ports }

func (*silentMachine) Activate(*dissy.Schedule) {}

func realAgreement(votes uint, silentFourth bool) ([]*dissy.Party, *dissy.Scheduler) {
	transport := dissy.NewInMemoryTransport()
	scheduler := dissy.NewScheduler()
	var parties []*dissy.Party
	for i, id := range members {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *testApplication {
			return &testApplication{protocol: "ABA4", vote: util.Bit((votes >> i) & 1)}
		})
		if id == "P4" && silentFourth {
			library.Register[silentMachine]("ABA4")
		} else {
			library.Register[svup.ABA4]()
		}
		library.Register[svup.SVUP4]()
		library.Register[bracha.Bracha4]()
		party := dissy.NewParty(id)
		party.SetCorrupted(id == "P4" && silentFourth)
		party.SetLibrary(library)
		party.SetTransport(transport)
		scheduler.Attach(party)
		parties = append(parties, party)
	}
	return parties, scheduler
}

func TestABARealBrachaAgreementAndSilentByzantineParty(t *testing.T) {
	// Fixed local coin samples make each selected finite test reproducible;
	// this is not a protocol timeout or a deterministic termination bound.
	original := cryptorand.Reader
	cryptorand.Reader = &fixedEntropy{}
	t.Cleanup(func() { cryptorand.Reader = original })
	for _, silent := range []bool{false, true} {
		for votes := uint(0); votes < 16; votes++ {
			for seed := int64(0); seed < 3; seed++ {
				t.Run(fmt.Sprintf("silent%v/votes%04b/schedule%d", silent, votes, seed), func(t *testing.T) {
					parties, scheduler := realAgreement(votes, silent)
					random := rand.New(rand.NewSource(seed))
					for actions := 0; ; actions++ {
						menu := scheduler.Actions()
						if len(menu) == 0 {
							break
						}
						if actions == 30000 {
							t.Fatal("selected test execution exceeded action bound")
						}
						if err := scheduler.Execute(menu[random.Intn(len(menu))]); err != nil {
							t.Fatal(err)
						}
					}
					honest := parties
					if silent {
						honest = parties[:3]
					}
					var decision util.Bit
					for i, party := range honest {
						requireNumericProtocolValues(t, party)
						value, ok := party.GetAs[util.Bit]("decide")
						if !ok {
							t.Fatalf("%s became idle without deciding", party.Me())
						}
						if i > 0 && value != decision {
							t.Fatalf("disagreement: %s decided %v after %v", party.Me(), value, decision)
						}
						decision = value
						if got := outputBits(party, subjectSID, "decide"); len(got) != 1 {
							t.Fatalf("%s decision count = %d", party.Me(), len(got))
						}
						if !party.Terminated(subjectSID) || party.Retired(subjectSID) {
							t.Fatalf("%s shell must terminate without retiring itself", party.Me())
						}
						for _, endpoint := range party.Endpoints() {
							if strings.HasPrefix(string(endpoint.SID), string(subjectSID)+"/") && !party.Retired(endpoint.SID) {
								t.Fatalf("%s did not retire phase descendant %s", party.Me(), endpoint.SID)
							}
						}
						for _, obligation := range party.Unacknowledged() {
							if obligation.SID != subjectSID || obligation.MID != "ready" {
								t.Fatalf("%s retained retired phase obligation %s", party.Me(), obligation)
							}
						}
					}
					mask := uint((1 << len(honest)) - 1)
					if votes&mask == 0 && decision != 0 || votes&mask == mask && decision != 1 {
						t.Fatalf("decision %v violates unanimous honest input %04b", decision, votes)
					}
					if silent {
						for _, party := range honest {
							found := false
							for _, obligation := range party.Unacknowledged() {
								if obligation.SID == subjectSID && obligation.MID == "ready" && obligation.To == "P4" {
									found = true
								}
							}
							if !found {
								t.Fatalf("%s discarded its shell READY obligation to silent P4", party.Me())
							}
						}
					}
				})
			}
		}
	}
}

func TestRealBrachaAllowsUpdateBeforeDelayedThirdOriginal(t *testing.T) {
	transport := dissy.NewInMemoryTransport()
	scheduler := dissy.NewScheduler()
	var parties []*dissy.Party
	votes := []util.Bit{0, 0, 0, 1}
	for i, id := range members {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *testApplication {
			return &testApplication{protocol: "SVUP4", vote: votes[i]}
		})
		library.Register[svup.SVUP4]()
		library.Register[bracha.Bracha4]()
		party := dissy.NewParty(id)
		// P4 supplies the opposite V-vote and cooperates with the embedded
		// broadcasts. The three honest V-votes are unanimously 0.
		party.SetCorrupted(id == "P4")
		party.SetLibrary(library)
		party.SetTransport(transport)
		scheduler.Attach(party)
		parties = append(parties, party)
	}
	withheld := map[dissy.ID]dissy.SID{
		"P1": subjectSID.Child("voteP3"),
		"P2": subjectSID.Child("voteP1"),
		"P3": subjectSID.Child("voteP2"),
	}
	allUpdated := false
	for count := 0; !allUpdated; count++ {
		if count == 10000 {
			t.Fatal("selected execution exceeded test bound before UPDATE")
		}
		progress := false
		for _, action := range scheduler.Actions() {
			if action.Kind == dissy.ActionReceive && action.SID == withheld[action.Party] {
				continue
			}
			if err := scheduler.Execute(action); err != nil {
				t.Fatal(err)
			}
			progress = true
			break
		}
		if !progress {
			t.Fatal("could not produce the cyclic mixed V-vote views through real Bracha")
		}
		allUpdated = true
		for _, party := range parties[:3] {
			allUpdated = allUpdated && len(outputBits(party, subjectSID, "update")) == 1
		}
	}
	for _, party := range parties[:3] {
		requireBits(t, party, "update", 0)
		requireBits(t, party, "decide")
		if party.Terminated(subjectSID) {
			t.Fatalf("%s lost its late-DECIDE opportunity after UPDATE", party.Me())
		}
	}
	// Release every finite delay. Termination of the Bracha actors that already
	// output does not cancel their remaining reliable-broadcast Sends.
	for count := 0; ; count++ {
		menu := scheduler.Actions()
		if len(menu) == 0 {
			break
		}
		if count == 10000 {
			t.Fatal("selected execution exceeded test bound after releasing V-votes")
		}
		if err := scheduler.Execute(menu[0]); err != nil {
			t.Fatal(err)
		}
	}
	for _, party := range parties[:3] {
		requireBits(t, party, "update", 0)
		requireBits(t, party, "decide", 0)
		if !party.Terminated(subjectSID) {
			t.Fatalf("%s did not stop after its late DECIDE", party.Me())
		}
	}
}

type delayedDecision struct {
	dissy.Ports
	started dissy.Once
}

func (machine *delayedDecision) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("pulse", "Pulse")
		schedule.Input("pulse", "start", true)
		schedule.Output("update", util.Bit(0))
	}
	if _, ok := machine.Outputs.Get("pulse", "pulse"); ok {
		schedule.Output("decide", util.Bit(0))
		schedule.Terminate()
	}
}

type pulse struct{ dissy.Ports }

func (*pulse) Activate(schedule *dissy.Schedule) {
	schedule.Output("pulse", true)
	schedule.Terminate()
}

// The gadget test supplies peers' READY messages through ordinary actors and
// Transport. It controls that interface, independently of their inner phases.
type readyPeer struct {
	dissy.Ports
	body dissy.Body
}

func (machine *readyPeer) Activate(schedule *dissy.Schedule) {
	schedule.Send("P1", "ready", machine.body)
	schedule.Terminate()
}

func TestABARelaysReadyAndCompletesBeforePendingUpdate(t *testing.T) {
	for _, body := range []dissy.Body{dissy.Body(`0`), dissy.Body(`2`), dissy.Body(`-1`), dissy.Body(`true`), dissy.Body(`"1"`), dissy.Body(`{"ready":1}`), dissy.Body(`null`)} {
		t.Run(string(body), func(t *testing.T) {
			testReadyRelay(t, body)
		})
	}
}

func readyRelayReceiver(t *testing.T, peerBody dissy.Body, readyBit util.Bit) *dissy.Party {
	t.Helper()
	transport := dissy.NewInMemoryTransport()
	var parties []*dissy.Party
	for _, id := range members {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *testApplication {
			return &testApplication{protocol: "ABA4"}
		})
		if id == "P1" {
			library.Register[svup.ABA4]()
			library.Register[delayedDecision]("SVUP4")
			library.Register[pulse]("Pulse")
		} else {
			library.RegisterFactory("ABA4", func() *readyPeer {
				body := dissy.Body(fmt.Sprint(readyBit))
				if id == "P2" {
					body = peerBody // Malformed peer values are interpreted as 0.
				}
				return &readyPeer{body: body}
			})
		}
		party := dissy.NewParty(id, library)
		party.SetTransport(transport)
		parties = append(parties, party)
	}
	for _, party := range parties {
		step(t, party, "/base")
		step(t, party, subjectSID)
	}
	return parties[0]
}

func testReadyRelay(t *testing.T, peerBody dissy.Body) {
	t.Helper()
	receiver := readyRelayReceiver(t, peerBody, 0)
	for i, sender := range []dissy.ID{"P2", "P3"} {
		key := dissy.MessageKey{SID: subjectSID, From: sender, To: "P1", MID: "ready"}
		if err := receiver.Execute(dissy.Action{Kind: dissy.ActionReceive, Party: "P1", SID: subjectSID, Message: key}); err != nil {
			t.Fatal(err)
		}
		step(t, receiver, subjectSID)
		sends := 0
		for _, event := range receiver.History(subjectSID) {
			if event.Kind == dissy.EventSend && event.MID == "ready" {
				sends++
			}
		}
		want := 0
		if i == 1 {
			want = len(members)
		}
		if sends != want {
			t.Fatalf("after %d peer READYs, sent %d messages; want %d", i+1, sends, want)
		}
		if receiver.Terminated(subjectSID) {
			t.Fatal("shell terminated before observing three READYs")
		}
	}
	phase := subjectSID.Child("Phase1")
	if got := outputBits(receiver, phase, "decide"); len(got) != 0 {
		t.Fatal("fixture accidentally obtained a child DECIDE before relaying READY")
	}
	if receiver.Retired(phase) {
		t.Fatal("relay retired the phase before observing three READYs")
	}
	// The relay's self-send is now the third READY. Make an UPDATE available
	// at the same next activation: finishing must take precedence over it.
	step(t, receiver, phase)
	if got := outputBits(receiver, phase, "update"); len(got) != 1 {
		t.Fatal("fixture did not produce the pending phase UPDATE")
	}
	step(t, receiver, subjectSID)
	requireBits(t, receiver, "decide", 0)
	if !receiver.Terminated(subjectSID) || !receiver.Retired(phase) || !receiver.Retired(phase.Child("pulse")) {
		t.Fatal("three READYs failed to retire the existing phase subtree and terminate")
	}
	for _, event := range receiver.History(subjectSID) {
		if event.Kind == dissy.EventType && event.To.SID != phase {
			t.Fatalf("finishing with a pending UPDATE started another phase: %s", event.To.SID)
		}
	}
}

func TestABAFreshReadyVotesTakePrecedenceOverSimultaneousUpdate(t *testing.T) {
	for _, count := range []int{2, 3} {
		t.Run(fmt.Sprintf("%dREADYs", count), func(t *testing.T) {
			receiver := readyRelayReceiver(t, dissy.Body(`0`), 0)
			phase := subjectSID.Child("Phase1")
			step(t, receiver, phase)
			if got := outputBits(receiver, phase, "update"); len(got) != 1 {
				t.Fatal("fixture did not produce the pending phase UPDATE")
			}
			// Admit all READYs without stepping ABA. Its next activation sees
			// both the UPDATE and its first opportunity to send READY.
			for _, sender := range members[1 : count+1] {
				key := dissy.MessageKey{SID: subjectSID, From: sender, To: "P1", MID: "ready"}
				if err := receiver.Execute(dissy.Action{Kind: dissy.ActionReceive, Party: "P1", SID: subjectSID, Message: key}); err != nil {
					t.Fatal(err)
				}
			}
			step(t, receiver, subjectSID)
			if _, exists := receiver.Protocol(subjectSID.Child("Phase2")); exists {
				t.Fatal("UPDATE started another phase despite simultaneous READY evidence")
			}
			sends := 0
			for _, event := range receiver.History(subjectSID) {
				if event.Kind == dissy.EventSend && event.MID == "ready" {
					sends++
				}
			}
			if sends != len(members) {
				t.Fatalf("sent %d READY messages, want %d", sends, len(members))
			}
			if count == 3 {
				requireBits(t, receiver, "decide", 0)
				if !receiver.Terminated(subjectSID) || !receiver.Retired(phase) {
					t.Fatal("three READYs did not finish and retire the existing phase")
				}
			} else {
				requireBits(t, receiver, "decide")
				if receiver.Terminated(subjectSID) || receiver.Retired(phase) {
					t.Fatal("two READYs terminated or retired before the finishing threshold")
				}
			}
		})
	}
}

func TestABADecidesOneFromReadyWithoutChildDecision(t *testing.T) {
	receiver := readyRelayReceiver(t, dissy.Body(`1`), 1)
	phase := subjectSID.Child("Phase1")
	// Keep the local phase idle: the only decision evidence is the peers'
	// READYs, so the outer result must not fall back to its zero value.
	for _, sender := range []dissy.ID{"P2", "P3"} {
		key := dissy.MessageKey{SID: subjectSID, From: sender, To: "P1", MID: "ready"}
		if err := receiver.Execute(dissy.Action{Kind: dissy.ActionReceive, Party: "P1", SID: subjectSID, Message: key}); err != nil {
			t.Fatal(err)
		}
		step(t, receiver, subjectSID)
		if receiver.Terminated(subjectSID) || receiver.Retired(phase) {
			t.Fatal("shell finished before observing three READYs")
		}
	}
	// Relaying READY supplies the third message through the ordinary self-send.
	step(t, receiver, subjectSID)
	requireBits(t, receiver, "decide", 1)
	if got := outputBits(receiver, phase, "decide"); len(got) != 0 {
		t.Fatal("fixture accidentally produced a child DECIDE")
	}
	if !receiver.Terminated(subjectSID) || !receiver.Retired(phase) {
		t.Fatal("peer READYs did not finish and retire the idle phase")
	}
	sends := 0
	for _, event := range receiver.History(subjectSID) {
		if event.Kind == dissy.EventSend && event.MID == "ready" {
			sends++
			if got := dissy.Unmar[util.Bit](event.Body); got != 1 {
				t.Fatalf("relayed READY %v, want 1", got)
			}
		}
	}
	if sends != len(members) {
		t.Fatalf("sent %d READY messages, want one per party", sends)
	}
}

func TestABAKeepsWatchingEarlierPhaseAfterUpdate(t *testing.T) {
	checkLatePhaseDecision(t, "ABA4", "SVUP4", len(members), func(library *dissy.Library) {
		library.Register[svup.ABA4]()
	})
}

func checkLatePhaseDecision(t *testing.T, protocol, inner dissy.ID, size int, register func(*dissy.Library)) {
	t.Helper()
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() *testApplication {
		return &testApplication{protocol: protocol}
	})
	register(library)
	library.Register[delayedDecision](inner)
	library.Register[pulse]("Pulse")
	party := dissy.NewParty("P1", library)
	party.SetTransport(dissy.NewInMemoryTransport())
	step(t, party, "/base")
	step(t, party, subjectSID)
	phase1 := subjectSID.Child("Phase1")
	step(t, party, phase1)
	step(t, party, subjectSID)
	phase2 := subjectSID.Child("Phase2")
	if _, exists := party.Protocol(phase2); !exists {
		t.Fatal("UPDATE did not start the successor phase")
	}
	if party.Retired(phase1) {
		t.Fatal("advancing retired the phase before late decision evidence could arrive")
	}
	// Make the current phase's UPDATE and the older phase's late DECIDE
	// visible together. DECIDE must prevent a third phase from starting.
	step(t, party, phase2)
	if got := outputBits(party, phase2, "update"); len(got) != 1 {
		t.Fatal("fixture did not produce the current phase's pending UPDATE")
	}
	step(t, party, phase1.Child("pulse"))
	step(t, party, phase1)
	step(t, party, subjectSID)
	var ready []dissy.Event
	for _, event := range party.History(subjectSID) {
		if event.Kind == dissy.EventSend && event.MID == "ready" {
			ready = append(ready, event)
		}
	}
	if len(ready) != size {
		t.Fatalf("late DECIDE sent %d READY messages, want one per party", len(ready))
	}
	if party.Terminated(subjectSID) {
		t.Fatal("first DECIDE terminated the shell before the READY threshold")
	}
	if _, exists := party.Protocol(subjectSID.Child("Phase3")); exists {
		t.Fatal("current UPDATE started a third phase despite the older phase's late DECIDE")
	}
}

func TestABARecoversDecisionAndRetiredPhases(t *testing.T) {
	parties, scheduler := realAgreement(15, true)
	for _, party := range parties {
		persist, err := dissy.NewPersist(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := persist.Close(); err != nil {
				t.Error(err)
			}
		})
		if err := party.SetPersist(persist); err != nil {
			t.Fatal(err)
		}
	}
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, party := range parties[:3] {
		if result, ok := party.GetAs[util.Bit]("decide"); !ok || result != 1 {
			t.Fatalf("%s has no persistent decision before crash", party.Me())
		}
		before := allHistories(party)
		if err := party.Crash(); err != nil {
			t.Fatal(err)
		}
		// Durable retirement suppresses the old phase's sends immediately,
		// before any reconstructed actor executes its historical Retire.
		for _, obligation := range party.Unacknowledged() {
			if obligation.SID != subjectSID || obligation.MID != "ready" {
				t.Fatalf("%s resumed retired work before replay: %s", party.Me(), obligation)
			}
		}
		finishReplay(t, party)
		if got := allHistories(party); !reflect.DeepEqual(got, before) {
			t.Fatalf("%s recovery changed retained phase histories", party.Me())
		}
		if !party.Terminated(subjectSID) || !party.Retired(subjectSID.Child("Phase1")) {
			t.Fatalf("%s failed to reconstruct termination and retirement", party.Me())
		}
		if result, ok := party.GetAs[util.Bit]("decide"); !ok || result != 1 {
			t.Fatalf("%s lost its persistent decision", party.Me())
		}
		retained := false
		for _, obligation := range party.Unacknowledged() {
			retained = retained || obligation.SID == subjectSID && obligation.MID == "ready" && obligation.To == "P4"
		}
		if !retained {
			t.Fatalf("%s lost its outer READY obligation on recovery", party.Me())
		}
	}
}
