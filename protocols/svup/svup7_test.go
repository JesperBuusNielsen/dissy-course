package svup_test

import (
	cryptorand "crypto/rand"
	"fmt"
	"math/rand"
	"slices"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/protocols/svup"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

var svup7Members = []dissy.ID{"P1", "P2", "P3", "P4", "P5", "P6", "P7"}

// Change this registration to exercise another solution. Tests observe the
// protocol interfaces and outputs, never its private state or helper calls.
func registerSVUP7(library *dissy.Library) { library.Register[svup.SVUP7]("base") }

// Boundary tests control when each broadcast finishes. Each child reads its
// selected result exactly once. This tests SVUP's use of ARB, not Bracha itself;
// the integration tests below use the student's real Bracha7 in both stages.
type svup7BroadcastFixture struct {
	dissy.Ports
	result map[dissy.ID]dissy.Body
}

func (machine *svup7BroadcastFixture) Activate(schedule *dissy.Schedule) {
	if sender, ok := machine.Inputs.GetAs[dissy.ID]("sender"); ok {
		schedule.Output("msg", machine.result[sender])
		schedule.Terminate()
	}
}

// svup7Boundary runs one honest SVUP participant. A test chooses which broadcast
// results to release to it, then observes the participant’s outputs and recorded
// choices.
type svup7Boundary struct {
	t      *testing.T
	party  *dissy.Party
	result map[dissy.ID]dissy.Body
}

func newSVUP7Boundary(t *testing.T) *svup7Boundary {
	t.Helper()
	run := &svup7Boundary{t: t, result: make(map[dissy.ID]dissy.Body)}
	library := dissy.NewLibrary()
	registerSVUP7(library)
	library.RegisterFactory("Bracha7", func() *svup7BroadcastFixture {
		return &svup7BroadcastFixture{result: run.result}
	})
	// P7 is the observer; tests release P1–P6 broadcasts. In particular, an
	// early M-vote need not pretend to be P7's own, not-yet-sent M-vote.
	run.party = dissy.NewParty("P7", library)
	run.party.SetTransport(dissy.NewInMemoryTransport())
	if err := run.party.Input("vote", util.Bit(0)); err != nil {
		t.Fatal(err)
	}
	run.activate()
	return run
}

func (run *svup7Boundary) supply(stage string, sender dissy.ID, body string) {
	run.t.Helper()
	run.result[sender] = dissy.Body(body)
	step(run.t, run.party, dissy.SID("/base/"+stage+string(sender)))
}

func (run *svup7Boundary) supplyBits(stage string, first int, bits ...util.Bit) {
	run.t.Helper()
	for offset, bit := range bits {
		run.supply(stage, svup7Members[first+offset], fmt.Sprint(bit))
	}
}

func (run *svup7Boundary) activate() {
	run.t.Helper()
	// This is a test watchdog, not a protocol deadline or phase limit.
	for n := 0; run.party.Stepable("/base"); n++ {
		if n == 1000 {
			run.t.Fatal("SVUP7 keeps producing work without new broadcast results")
		}
		step(run.t, run.party, "/base")
	}
}

func (run *svup7Boundary) expect(mid dissy.ID, want ...util.Bit) {
	run.t.Helper()
	if got := outputBits(run.party, "/base", mid); !slices.Equal(got, want) {
		run.t.Fatalf("%s outputs = %v, want %v", mid, got, want)
	}
}

func (run *svup7Boundary) expectMajor(want ...util.Bit) {
	run.t.Helper()
	var got []util.Bit
	for _, event := range run.party.History("/base") {
		if event.Kind == dissy.EventInput && event.To.SID == "/base/majorP7" && event.MID == "msg" {
			got = append(got, dissy.Unmar[util.Bit](event.Body))
		}
	}
	if !slices.Equal(got, want) {
		run.t.Fatalf("M-vote broadcasts = %v, want %v", got, want)
	}
}

func (run *svup7Boundary) expectCoins(want ...util.Bit) {
	run.t.Helper()
	var got []util.Bit
	for _, event := range run.party.History("/base") {
		if event.Kind == dissy.EventChoice {
			got = append(got, dissy.Unmar[util.Bit](event.Body))
		}
	}
	if !slices.Equal(got, want) {
		run.t.Fatalf("recorded coins = %v, want %v", got, want)
	}
}

func TestSVUP7DecisionNeedsFiveEqualVVotes(t *testing.T) {
	for _, bit := range []util.Bit{0, 1} {
		t.Run(fmt.Sprint(bit), func(t *testing.T) {
			run := newSVUP7Boundary(t)
			run.supplyBits("vote", 0, bit, bit, bit, bit)
			run.activate()
			run.expect("decide")
			run.expect("update")
			run.expectMajor()
			run.supplyBits("vote", 4, bit)
			run.activate()
			run.expect("decide", bit)
			run.expect("update")
			if !run.party.Terminated("/base") {
				t.Fatal("DECIDE must terminate this phase")
			}
		})
	}
}

func TestSVUP7MajorRequiresAMixedSetOfFive(t *testing.T) {
	for _, bit := range []util.Bit{0, 1} {
		for _, fifth := range []util.Bit{bit, 1 - bit} {
			t.Run(fmt.Sprintf("major%d/fifth%d", bit, fifth), func(t *testing.T) {
				run := newSVUP7Boundary(t)
				run.supplyBits("vote", 0, bit, bit, bit, 1-bit)
				run.activate()
				run.expectMajor() // 3+1 is not a set of five.
				run.expect("update")
				run.supplyBits("vote", 4, fifth)
				run.activate()
				run.expectMajor(bit) // Both 4+1 and 3+2 qualify.
				run.expect("decide")
				// More evidence must not produce a second M-vote, even when
				// it also supports the opposite majority.
				run.supplyBits("vote", 5, 1-bit)
				run.activate()
				run.expectMajor(bit)
			})
		}
	}
}

func TestSVUP7SimultaneousMajoritiesChooseZeroFirst(t *testing.T) {
	run := newSVUP7Boundary(t)
	run.supplyBits("vote", 0, 1, 1, 1, 0, 0, 0)
	run.activate()
	run.expectMajor(0)
	run.expect("decide")
	run.expect("update")
}

func TestSVUP7EarlyMajorWaitsForSupportAndFiveAdmittedVotes(t *testing.T) {
	for _, bit := range []util.Bit{0, 1} {
		t.Run(fmt.Sprint(bit), func(t *testing.T) {
			run := newSVUP7Boundary(t)
			run.supplyBits("major", 0, bit, bit, bit, bit)
			run.activate()
			run.expect("update")
			run.supplyBits("vote", 0, bit, bit, bit, 1-bit)
			run.activate()
			run.expect("update") // An incomplete 3+1 cannot admit the M-votes.
			run.supplyBits("vote", 4, 1-bit)
			run.activate()
			run.expect("update") // Four admitted M-votes are still insufficient.
			run.supplyBits("major", 4, bit)
			run.activate()
			run.expect("update", bit)
			run.expect("decide")
			run.expectCoins() // Five equal admitted M-votes use DUPDATE.
			if run.party.Terminated("/base") {
				t.Fatal("UPDATE must leave the phase alive")
			}
			run.supplyBits("major", 5, bit)
			run.activate()
			run.expect("update", bit)
			run.expectCoins()
		})
	}
}

func TestSVUP7FiveMajorVotesStillNeedFiveSupportingVVotes(t *testing.T) {
	for _, bit := range []util.Bit{0, 1} {
		t.Run(fmt.Sprint(bit), func(t *testing.T) {
			run := newSVUP7Boundary(t)
			run.supplyBits("vote", 0, bit, bit, bit, 1-bit)
			run.supplyBits("major", 0, bit, bit, bit, bit, bit)
			run.activate()
			run.expect("update") // Five M-votes cannot turn 3+1 into a mixed five.
			run.expect("decide")
			run.expectCoins()
			run.supplyBits("vote", 4, 1-bit)
			run.activate()
			run.expect("update", bit)
			run.expect("decide")
			run.expectCoins()
		})
	}
}

func TestSVUP7MixedMajorVotesUseOneLocalCoinAfterAdmission(t *testing.T) {
	for _, coin := range []byte{0, 1} {
		t.Run(fmt.Sprint(coin), func(t *testing.T) {
			original := cryptorand.Reader
			cryptorand.Reader = &fixedEntropy{bit: coin}
			t.Cleanup(func() { cryptorand.Reader = original })
			run := newSVUP7Boundary(t)
			run.supplyBits("vote", 0, 0, 0, 0, 1, 1)
			run.supplyBits("major", 0, 0, 0, 0, 1, 1)
			run.activate()
			run.expect("update") // M1 still lacks three supporting V1 votes.
			run.expectCoins()
			run.supplyBits("vote", 5, 1)
			run.activate()
			run.expect("update", util.Bit(coin))
			run.expect("decide")
			run.expectCoins(util.Bit(coin))
			// A sixth M-vote wakes the phase without permitting a reroll.
			run.supplyBits("major", 5, 1)
			run.activate()
			run.expect("update", util.Bit(coin))
			run.expectCoins(util.Bit(coin))
		})
	}
}

func TestSVUP7UpdateCanBeFollowedByLateDecision(t *testing.T) {
	for _, bit := range []util.Bit{0, 1} {
		t.Run(fmt.Sprint(bit), func(t *testing.T) {
			run := newSVUP7Boundary(t)
			run.supplyBits("vote", 0, bit, bit, bit, bit)
			run.supplyBits("vote", 5, 1-bit)
			run.supplyBits("major", 0, bit, bit, bit, bit, bit)
			run.activate()
			run.expect("update", bit)
			run.expect("decide")
			run.supplyBits("vote", 4, bit)
			run.activate()
			run.expect("update", bit)
			run.expect("decide", bit)
			if !run.party.Terminated("/base") {
				t.Fatal("late DECIDE must terminate the phase")
			}
		})
	}
}

func TestSVUP7DecisionTakesPrecedenceOverUpdate(t *testing.T) {
	run := newSVUP7Boundary(t)
	run.supplyBits("vote", 0, 0, 0, 0, 0)
	run.supplyBits("vote", 5, 1)
	run.activate()
	run.supplyBits("vote", 4, 0)
	run.supplyBits("major", 0, 0, 0, 0, 0, 0)
	run.activate()
	run.expect("decide", 0)
	run.expect("update")
	run.expectCoins()
}

func TestSVUP7MalformedBroadcastsMeanZero(t *testing.T) {
	for _, body := range []string{`2`, `-1`, `true`, `"1"`, `{"vote":1}`, `null`} {
		for _, stage := range []string{"vote", "major"} {
			t.Run(stage+"/"+body, func(t *testing.T) {
				run := newSVUP7Boundary(t)
				if stage == "vote" {
					run.supplyBits("vote", 0, 0, 0, 0, 0)
				} else {
					run.supplyBits("vote", 0, 0, 0, 0, 1, 1)
					run.supplyBits("major", 0, 0, 0, 0, 0)
				}
				run.supply(stage, "P5", body)
				run.activate()
				if stage == "vote" {
					run.expect("decide", 0)
				} else {
					run.expect("update", 0)
				}
				if err := run.party.Failure(); err != nil {
					t.Fatalf("malformed adversarial broadcast failed the party: %v", err)
				}
			})
		}
	}
}

// These end-to-end tests deliberately register Bracha7 itself, not an emulator
// or the boundary fixture. Completing the earlier Bracha7 exercise is needed.
func TestSVUP7WithRealBracha7(t *testing.T) {
	original := cryptorand.Reader
	cryptorand.Reader = &fixedEntropy{}
	t.Cleanup(func() { cryptorand.Reader = original })
	for _, silent := range []bool{false, true} {
		for _, input := range []string{"0000000", "1111111", "0000111", "1111000", "0011100", "1100011"} {
			for _, seed := range []int64{7, 42} {
				t.Run(fmt.Sprintf("silent%v/input%s/schedule%d", silent, input, seed), func(t *testing.T) {
					transport := dissy.NewInMemoryTransport()
					scheduler := dissy.NewScheduler()
					var honest []*dissy.Party
					for i, id := range svup7Members {
						library := dissy.NewLibrary()
						faulty := silent && i >= 5
						if faulty {
							library.Register[silentMachine]("base")
						} else {
							registerSVUP7(library)
						}
						library.Register[bracha.Bracha7]()
						party := dissy.NewParty(id)
						party.SetCorrupted(faulty)
						party.SetLibrary(library)
						party.SetTransport(transport)
						scheduler.Attach(party)
						if !faulty {
							honest = append(honest, party)
							if err := party.Input("vote", util.Bit(input[i]-'0')); err != nil {
								t.Fatal(err)
							}
						}
					}
					random := rand.New(rand.NewSource(seed))
					for count := 0; ; count++ {
						actions := scheduler.Actions()
						if len(actions) == 0 {
							break
						}
						if count == 20000 {
							t.Fatal("selected test schedule exceeded its action watchdog")
						}
						if err := scheduler.Execute(actions[random.Intn(len(actions))]); err != nil {
							t.Fatal(err)
						}
					}
					checkSVUP7Results(t, honest, input)
				})
			}
		}
	}
}

func checkSVUP7Results(t *testing.T, parties []*dissy.Party, input string) {
	t.Helper()
	var decisions, results []util.Bit
	unanimous := true
	for i, party := range parties {
		unanimous = unanimous && input[i] == input[0]
		updates := outputBits(party, "/base", "update")
		decides := outputBits(party, "/base", "decide")
		if len(updates) > 1 || len(decides) > 1 {
			t.Fatalf("%s output more than once: update %v, decide %v", party.Me(), updates, decides)
		}
		if len(updates)+len(decides) == 0 {
			t.Fatalf("%s became idle without UPDATE or DECIDE", party.Me())
		}
		if len(decides) == 1 && !party.Terminated("/base") {
			t.Fatalf("%s decided without terminating", party.Me())
		}
		if len(decides) == 0 && party.Terminated("/base") {
			t.Fatalf("%s terminated after UPDATE", party.Me())
		}
		decisions = append(decisions, decides...)
		results = append(results, updates...)
		results = append(results, decides...)
	}
	if len(decisions) > 0 {
		for _, result := range results {
			if result != decisions[0] {
				t.Fatalf("DECIDE %d is inconsistent with honest outputs %v", decisions[0], results)
			}
		}
	}
	if unanimous {
		if len(decisions) != len(parties) {
			t.Fatal("unanimous honest inputs must make every honest party decide")
		}
		if decisions[0] != util.Bit(input[0]-'0') {
			t.Fatalf("decision %d differs from unanimous honest input", decisions[0])
		}
	}
}
