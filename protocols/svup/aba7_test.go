package svup_test

import (
	cryptorand "crypto/rand"
	"fmt"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/protocols/svup"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

func TestABA7LateDecision(t *testing.T) {
	checkLatePhaseDecision(t, "ABA7", "SVUP7", 7, func(lib *dissy.Library) {
		lib.Register[svup.ABA7]()
	})
}

func TestABA7ReadyThresholds(t *testing.T) {
	transport := dissy.NewInMemoryTransport()
	var receiver *dissy.Party
	for _, id := range svup7Members {
		lib := dissy.NewLibrary()
		lib.RegisterFactory("base", func() *testApplication { return &testApplication{protocol: "ABA7"} })
		if id == "P1" {
			lib.Register[svup.ABA7]()
			// Withhold a local SVUP7 decision. Only the peers' READYs can finish.
			lib.Register[silentMachine]("SVUP7")
		} else {
			lib.RegisterFactory("ABA7", func() *readyPeer { return &readyPeer{body: dissy.Body("1")} })
		}
		party := dissy.NewParty(id, lib)
		party.SetTransport(transport)
		step(t, party, "/base")
		step(t, party, subjectSID)
		if id == "P1" {
			receiver = party
		}
	}
	for i, sender := range []dissy.ID{"P2", "P3", "P4", "P5"} {
		if err := receiver.Receive(dissy.MessageKey{SID: subjectSID, From: sender, To: "P1", MID: "ready"}); err != nil {
			t.Fatal(err)
		}
		step(t, receiver, subjectSID)
		var sent int
		for _, event := range receiver.History(subjectSID) {
			if event.Kind == dissy.EventSend && event.MID == "ready" {
				sent++
				if dissy.Unmar[util.Bit](event.Body) != 1 {
					t.Fatal("relayed a different bit")
				}
			}
		}
		want := 0
		if i >= 2 {
			want = 7
		}
		if sent != want {
			t.Fatalf("after %d remote READYs sent %d, want %d", i+1, sent, want)
		}
		if i < 3 && receiver.Terminated(subjectSID) {
			t.Fatal("finished before five matching READYs, counting self")
		}
	}
	requireBits(t, receiver, "decide", 1)
	if !receiver.Terminated(subjectSID) || !receiver.Retired(subjectSID.Child("Phase1")) {
		t.Fatal("five matching READYs must retire the phases and terminate the shell")
	}
}

// P2 and P6 are silent. Five other replicas must agree even with mixed inputs.
// A fixed coin source makes this finite exercise run reproducible.
func TestABA7WithRealSVUP7(t *testing.T) {
	original := cryptorand.Reader
	cryptorand.Reader = &fixedEntropy{}
	t.Cleanup(func() { cryptorand.Reader = original })
	for _, input := range []string{"1111111", "0000000", "1010011"} {
		t.Run(fmt.Sprintf("votes%s", input), func(t *testing.T) {
			transport := dissy.NewInMemoryTransport()
			scheduler := dissy.NewFIFOScheduler()
			var honest []*dissy.Party
			for i, id := range svup7Members {
				lib := dissy.NewLibrary()
				silent := id == "P2" || id == "P6"
				if silent {
					lib.Register[silentMachine]("base")
				} else {
					lib.Register[svup.ABA7]("base")
					lib.Register[svup.SVUP7]()
					lib.Register[bracha.Bracha7]()
				}
				party := dissy.NewParty(id)
				party.SetCorrupted(silent)
				party.SetLibrary(lib)
				party.SetTransport(transport)
				scheduler.Attach(party)
				if !silent {
					honest = append(honest, party)
					if err := party.Input("vote", util.Bit(input[i]-'0')); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := scheduler.RunUntilIdle(); err != nil {
				t.Fatal(err)
			}
			var decision util.Bit
			for i, p := range honest {
				got := outputBits(p, "/base", "decide")
				if len(got) != 1 {
					t.Fatalf("%s decisions %v; want one", p.Me(), got)
				}
				if i == 0 {
					decision = got[0]
				}
				if got[0] != decision || (input == "1111111" && got[0] != 1) || (input == "0000000" && got[0] != 0) {
					t.Fatalf("%s decision %d violates agreement/validity for %s", p.Me(), got[0], input)
				}
			}
		})
	}
}
