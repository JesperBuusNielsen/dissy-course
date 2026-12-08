package svup_test

import (
	cryptorand "crypto/rand"
	"fmt"
	"reflect"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/svup"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

var members = []dissy.ID{"P1", "P2", "P3", "P4"}

const subjectSID dissy.SID = "/base/subject"

type testApplication struct {
	dissy.Ports
	started  dissy.Once
	protocol dissy.ID
	vote     util.Bit
}

func (machine *testApplication) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("subject", machine.protocol)
		schedule.Input("subject", "vote", machine.vote)
		return
	}
	for _, mid := range []dissy.ID{"update", "decide"} {
		for body := range util.Outputs[dissy.Body](machine.Outputs, "subject", mid) {
			schedule.Output(mid, body)
		}
	}
}

// This boundary fixture supplies one broadcast result when that child is
// stepped. Tests independently choose when V-vote and M-vote broadcasts
// finish; real Bracha delivery is covered separately below.
type scriptedBroadcast struct {
	dissy.Ports
	bodies map[dissy.ID]dissy.Body
}

func (machine *scriptedBroadcast) Activate(schedule *dissy.Schedule) {
	if sender, ok := machine.Inputs.GetAs[dissy.ID]("sender"); ok {
		schedule.Output("msg", machine.bodies[sender])
		schedule.Terminate()
	}
}

func scriptedInner(t *testing.T, bodies map[dissy.ID]dissy.Body, persisted bool) *dissy.Party {
	t.Helper()
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() *testApplication {
		return &testApplication{protocol: "SVUP4"}
	})
	library.Register[svup.SVUP4]()
	library.RegisterFactory("Bracha4", func() *scriptedBroadcast {
		return &scriptedBroadcast{bodies: bodies}
	})
	party := dissy.NewParty("P1", library)
	party.SetTransport(dissy.NewInMemoryTransport())
	if persisted {
		persist, err := dissy.NewPersist(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := party.SetPersist(persist); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := persist.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	step(t, party, "/base")
	step(t, party, subjectSID)
	return party
}

func step(t *testing.T, party *dissy.Party, sid dissy.SID) {
	t.Helper()
	if err := party.Step(sid); err != nil {
		t.Fatalf("step %s:%s: %v", party.Me(), sid, err)
	}
}

func completeBroadcasts(t *testing.T, party *dissy.Party, stage string, senders ...dissy.ID) {
	t.Helper()
	for _, sender := range senders {
		step(t, party, subjectSID.Child(dissy.ID(stage+string(sender))))
	}
}

func outputBits(party *dissy.Party, sid dissy.SID, mid dissy.ID) []util.Bit {
	var values []util.Bit
	for _, event := range party.History(sid) {
		if event.Kind == dissy.EventOutput && event.From.SID == sid && event.MID == mid {
			values = append(values, dissy.Unmar[util.Bit](event.Body))
		}
	}
	return values
}

func requireBits(t *testing.T, party *dissy.Party, mid dissy.ID, want ...util.Bit) {
	t.Helper()
	if got := outputBits(party, subjectSID, mid); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s outputs = %v, want %v", mid, got, want)
	}
}

// Check the representation at the interfaces too: numeric results alone would
// miss a Boolean left in an embedded broadcast or the READY gadget.
func requireNumericProtocolValues(t *testing.T, party *dissy.Party) {
	t.Helper()
	for _, endpoint := range party.Endpoints() {
		for _, event := range party.History(endpoint.SID) {
			bit := event.Kind == dissy.EventSend || event.Kind == dissy.EventReceive || event.Kind == dissy.EventChoice
			if event.Kind == dissy.EventInput {
				bit = event.MID == "vote" || event.MID == "msg"
			}
			if event.Kind == dissy.EventOutput {
				bit = event.MID == "msg" || event.MID == "update" || event.MID == "decide"
			}
			if bit && string(event.Body) != "0" && string(event.Body) != "1" {
				t.Fatalf("%s:%s %s %s has non-bit body %s", party.Me(), endpoint.SID, event.Kind, event.MID, event.Body)
			}
		}
	}
}

func TestLateOriginalCanDecideAfterUpdate(t *testing.T) {
	party := scriptedInner(t, map[dissy.ID]dissy.Body{
		"P1": dissy.Body(`0`), "P2": dissy.Body(`0`),
		"P3": dissy.Body(`0`), "P4": dissy.Body(`1`),
	}, false)
	completeBroadcasts(t, party, "vote", "P1", "P2", "P4")
	step(t, party, subjectSID)
	completeBroadcasts(t, party, "major", "P1", "P2", "P3")
	step(t, party, subjectSID)
	requireBits(t, party, "update", 0)
	requireBits(t, party, "decide")
	if party.Terminated(subjectSID) {
		t.Fatal("UPDATE terminated the phase and would lose late decision evidence")
	}
	// Its own output makes another activation legal, but UPDATE is one-shot.
	step(t, party, subjectSID)
	requireBits(t, party, "update", 0)
	completeBroadcasts(t, party, "vote", "P3")
	step(t, party, subjectSID)
	requireBits(t, party, "decide", 0)
	if !party.Terminated(subjectSID) {
		t.Fatal("DECIDE did not terminate the inner phase")
	}
}

func TestDecisionTakesPrecedenceOverUpdate(t *testing.T) {
	party := scriptedInner(t, map[dissy.ID]dissy.Body{
		"P1": dissy.Body(`0`), "P2": dissy.Body(`0`),
		"P3": dissy.Body(`0`), "P4": dissy.Body(`1`),
	}, false)
	completeBroadcasts(t, party, "vote", "P1", "P2", "P4")
	step(t, party, subjectSID)
	completeBroadcasts(t, party, "vote", "P3")
	completeBroadcasts(t, party, "major", "P1", "P2", "P3")
	step(t, party, subjectSID)
	requireBits(t, party, "decide", 0)
	requireBits(t, party, "update")
	if !party.Terminated(subjectSID) {
		t.Fatal("phase remained live after DECIDE")
	}
}

func TestMalformedBroadcastIsInterpretedAsZero(t *testing.T) {
	for _, body := range []dissy.Body{dissy.Body(`2`), dissy.Body(`-1`), dissy.Body(`true`), dissy.Body(`"1"`), dissy.Body(`{"vote":1}`), dissy.Body(`null`)} {
		t.Run(string(body), func(t *testing.T) {
			party := scriptedInner(t, map[dissy.ID]dissy.Body{
				"P1": dissy.Body(`0`), "P2": dissy.Body(`0`),
				"P3": body, "P4": dissy.Body(`1`),
			}, false)
			completeBroadcasts(t, party, "vote", "P1", "P2", "P3")
			step(t, party, subjectSID)
			requireBits(t, party, "decide", 0)
			if party.Failure() != nil {
				t.Fatalf("adversarial JSON failed the party: %v", party.Failure())
			}
		})
	}
}

type fixedEntropy struct {
	bit   byte
	reads int
}

func (source *fixedEntropy) Read(data []byte) (int, error) {
	for i := range data {
		data[i] = source.bit
	}
	source.reads += len(data)
	return len(data), nil
}

func TestMVoteWaitsForEvidenceAndCoinReplays(t *testing.T) {
	for _, bit := range []byte{0, 1} {
		t.Run(fmt.Sprintf("coin%d", bit), func(t *testing.T) {
			party := scriptedInner(t, map[dissy.ID]dissy.Body{
				"P1": dissy.Body(`0`), "P2": dissy.Body(`0`),
				"P3": dissy.Body(`1`), "P4": dissy.Body(`1`),
			}, true)
			original := cryptorand.Reader
			entropy := &fixedEntropy{bit: bit}
			cryptorand.Reader = entropy
			t.Cleanup(func() { cryptorand.Reader = original })

			completeBroadcasts(t, party, "vote", "P1", "P2", "P3")
			step(t, party, subjectSID)
			completeBroadcasts(t, party, "major", "P1", "P2", "P3")
			step(t, party, subjectSID)
			// The received M-vote for 1 cannot yet be validated: only
			// one V-vote for 1 is available. Keep it for later evidence.
			requireBits(t, party, "update")
			if entropy.reads != 0 {
				t.Fatal("sampled a coin before three M-votes were admissible")
			}
			completeBroadcasts(t, party, "vote", "P4")
			step(t, party, subjectSID)
			requireBits(t, party, "update", util.Bit(bit))
			requireBits(t, party, "decide")
			if entropy.reads != 1 {
				t.Fatalf("entropy bytes = %d, want exactly one local coin", entropy.reads)
			}
			coins := 0
			for _, event := range party.History(subjectSID) {
				if event.Kind == dissy.EventChoice {
					coins++
					if string(event.Body) != fmt.Sprint(bit) {
						t.Fatalf("recorded coin = %s, want numeric %d", event.Body, bit)
					}
				}
			}
			if coins != 1 {
				t.Fatalf("recorded %d coins, want one", coins)
			}
			step(t, party, subjectSID)
			step(t, party, "/base")
			if _, err := party.Snapshot(); err != nil {
				t.Fatal(err)
			}
			before := allHistories(party)
			if err := party.Crash(); err != nil {
				t.Fatal(err)
			}
			finishReplay(t, party)
			if got := allHistories(party); !reflect.DeepEqual(got, before) {
				t.Fatal("recovery changed V-vote or M-vote evidence or the recorded coin")
			}
			if entropy.reads != 1 {
				t.Fatal("replay sampled fresh randomness")
			}
			if got, ok := party.GetAs[util.Bit]("update"); !ok || got != util.Bit(bit) {
				t.Fatalf("replayed application UPDATE = %v, %v", got, ok)
			}
		})
	}
}

func allHistories(party *dissy.Party) map[dissy.SID][]dissy.Event {
	histories := make(map[dissy.SID][]dissy.Event)
	for _, endpoint := range party.Endpoints() {
		histories[endpoint.SID] = party.History(endpoint.SID)
	}
	return histories
}

func finishReplay(t *testing.T, party *dissy.Party) {
	t.Helper()
	for n := 0; party.Recovery() != nil; n++ {
		if n == 10000 {
			t.Fatal("replay exceeded test action bound")
		}
		found := false
		actions := party.Actions()
		for i := len(actions) - 1; i >= 0; i-- {
			if actions[i].Kind == dissy.ActionReplay {
				if err := party.Execute(actions[i]); err != nil {
					t.Fatal(err)
				}
				found = true
				break
			}
		}
		if !found {
			t.Fatal("recovering party has no replay action")
		}
	}
}
