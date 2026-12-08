package tob

import (
	cryptorand "crypto/rand"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/protocols/svup"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

const orderSID dissy.SID = "/base/order"

// Boundary fixtures let a test separately release a Bracha output and its
// ABA decision. Real Bracha and ABA are exercised by the integration test.
type broadcastFixture struct {
	dissy.Ports
	bodies map[dissy.ID]dissy.Body
}

func (machine *broadcastFixture) Activate(schedule *dissy.Schedule) {
	if sender, ok := machine.Inputs.GetAs[dissy.ID]("sender"); ok {
		schedule.Output("msg", machine.bodies[sender])
		schedule.Terminate()
	}
}

type agreementFixture struct {
	dissy.Ports
	forceOne bool
}

func (machine *agreementFixture) Activate(schedule *dissy.Schedule) {
	if vote, ok := machine.Inputs.GetAs[util.Bit]("vote"); ok {
		if machine.forceOne {
			vote = 1
		}
		schedule.Output("decide", vote)
		schedule.Terminate()
	}
}

func proposalBody(stamp int64, transactions ...Transaction) dissy.Body {
	if transactions == nil {
		transactions = []Transaction{}
	}
	body, err := json.Marshal(Proposal{Transactions: transactions, Stamp: time.Unix(stamp, 0).UTC()})
	if err != nil {
		panic(err)
	}
	return body
}

func threeScripted(t *testing.T, bodies map[dissy.ID]dissy.Body, initial, late []Transaction, forceOne bool) *dissy.Party {
	t.Helper()
	party := dissy.NewParty("P1", threeLibrary(bodies, initial, late, forceOne))
	party.SetTransport(dissy.NewInMemoryTransport())
	stepActor(t, party, "/base")
	stepActor(t, party, orderSID)
	return party
}

func threeLibrary(bodies map[dissy.ID]dissy.Body, initial, late []Transaction, forceOne bool) *dissy.Library {
	library := dissy.NewLibrary()
	library.RegisterFactory("base", func() *application { return &application{initial: initial, late: late} })
	library.Register[ThreeBracha]("TOB")
	library.RegisterFactory("Bracha4", func() *broadcastFixture { return &broadcastFixture{bodies: bodies} })
	library.RegisterFactory("ABA4", func() *agreementFixture { return &agreementFixture{forceOne: forceOne} })
	library.Register[pulse]("Pulse")
	return library
}

func stepActor(t *testing.T, party *dissy.Party, sid dissy.SID) {
	t.Helper()
	if err := party.Step(sid); err != nil {
		t.Fatalf("step %s:%s: %v", party.Me(), sid, err)
	}
}

func releaseChildren(t *testing.T, party *dissy.Party, kind string, number int, senders ...dissy.ID) {
	t.Helper()
	for _, sender := range senders {
		stepActor(t, party, orderSID.Child(dissy.ID(fmt.Sprintf("%s%d%s", kind, number, sender))))
	}
}

func childInputs(party *dissy.Party, child dissy.ID, mid dissy.ID) []dissy.Body {
	var bodies []dissy.Body
	for _, event := range party.History(orderSID.Child(child)) {
		if event.Kind == dissy.EventInput && event.MID == mid {
			bodies = append(bodies, event.Body)
		}
	}
	return bodies
}

func checkVotes(t *testing.T, party *dissy.Party, round int, sender dissy.ID, want ...util.Bit) {
	t.Helper()
	bodies := childInputs(party, dissy.ID(fmt.Sprintf("Select%d%s", round, sender)), "vote")
	var got []util.Bit
	for _, body := range bodies {
		got = append(got, dissy.Unmar[util.Bit](body))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Select%d%s inputs = %v; want %v", round, sender, got, want)
	}
}

func orderedRecords(party *dissy.Party) []Transaction {
	var records []Transaction
	for _, event := range party.History(orderSID) {
		if event.Kind == dissy.EventOutput && event.From.SID == orderSID && event.MID == "egress" {
			records = append(records, dissy.Unmar[Transaction](event.Body))
		}
	}
	return records
}

func wakeSends(party *dissy.Party, round int) int {
	count := 0
	for _, event := range party.History(orderSID) {
		if event.Kind == dissy.EventSend && event.MID == dissy.ID(fmt.Sprintf("wake%d", round)) {
			count++
		}
	}
	return count
}

func TestThreeBrachaVotesAvailableProposalsBeforeZeroFallback(t *testing.T) {
	bodies := map[dissy.ID]dissy.Body{}
	var want []Transaction
	for index, sender := range parties() {
		transaction := record(string(sender))
		want = append(want, transaction)
		bodies[sender] = proposalBody(int64(index+1), transaction)
	}
	party := threeScripted(t, bodies, want[:1], nil, false)
	releaseChildren(t, party, "Candidate", 1, "P1", "P2", "P3")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 1, "P1", "P2")
	stepActor(t, party, orderSID)
	checkVotes(t, party, 1, "P4") // Two positive decisions are not enough.
	releaseChildren(t, party, "Select", 1, "P3")
	releaseChildren(t, party, "Candidate", 1, "P4")
	stepActor(t, party, orderSID)
	checkVotes(t, party, 1, "P4", 1) // Availability wins over the fallback.
	if got := orderedRecords(party); len(got) != 0 {
		t.Fatal("emitted before the fourth ABA decided")
	}
	releaseChildren(t, party, "Select", 1, "P4")
	stepActor(t, party, orderSID)
	got := orderedRecords(party)
	if !samePayments(got, want) || !got[0].TimeUTC.Equal(time.Unix(3, 0)) {
		t.Fatalf("four selected proposals = %#v; want sender order and second highest stamp", got)
	}
	for _, sender := range parties() {
		if _, exists := party.Protocol(orderSID.Child("Candidate2" + sender)); !exists {
			t.Fatalf("selected slot %s did not advance", sender)
		}
	}
	for _, event := range party.History(orderSID) {
		if event.Kind == dissy.EventRetire {
			t.Fatal("local completion prematurely retired reliable-broadcast obligations")
		}
	}
}

func TestThreeBrachaRetainsLateUnselectedCandidate(t *testing.T) {
	bodies := map[dissy.ID]dissy.Body{}
	for index, sender := range parties() {
		bodies[sender] = proposalBody(int64(index+1), record(string(sender)))
	}
	party := threeScripted(t, bodies, []Transaction{record("P1")}, nil, false)
	releaseChildren(t, party, "Candidate", 1, "P1", "P2", "P3")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 1, "P1", "P2", "P3")
	stepActor(t, party, orderSID)
	checkVotes(t, party, 1, "P4", 0)
	releaseChildren(t, party, "Select", 1, "P4")
	stepActor(t, party, orderSID)
	if got := orderedRecords(party); len(got) != 3 || !got[0].TimeUTC.Equal(time.Unix(2, 0)) {
		t.Fatalf("three selected proposals = %#v; want median selected stamp", got)
	}
	if _, exists := party.Protocol(orderSID.Child("Candidate2P4")); exists {
		t.Fatal("a zero decision replaced the excluded candidate")
	}
	releaseChildren(t, party, "Candidate", 1, "P4")
	stepActor(t, party, orderSID)
	checkVotes(t, party, 1, "P4", 0)
	checkVotes(t, party, 2, "P4", 1)
	if got := wakeSends(party, 2); got != 4 {
		t.Fatalf("late nonempty candidate sent %d wake messages; want 4", got)
	}
}

func TestThreeBrachaWaitsForSelectedPayloadAfterPositiveDecision(t *testing.T) {
	bodies := map[dissy.ID]dissy.Body{}
	for _, sender := range parties() {
		bodies[sender] = proposalBody(10, record(string(sender)))
	}
	// A local zero input can legally decide one because another honest party
	// already received this Bracha output and supplied one to that ABA.
	party := threeScripted(t, bodies, []Transaction{record("P1")}, nil, true)
	releaseChildren(t, party, "Candidate", 1, "P1", "P2", "P3")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 1, "P1", "P2", "P3")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 1, "P4")
	stepActor(t, party, orderSID)
	if got := orderedRecords(party); len(got) != 0 {
		t.Fatal("emitted an incomplete selected set before the missing Bracha output")
	}
	releaseChildren(t, party, "Candidate", 1, "P4")
	stepActor(t, party, orderSID)
	if got := orderedRecords(party); len(got) != 4 {
		t.Fatalf("selected payload arrival produced %d records; want 4", len(got))
	}
}

func TestThreeBrachaMalformedProposalStillGetsAvailabilityVote(t *testing.T) {
	first := record("first")
	bodies := map[dissy.ID]dissy.Body{
		"P1": proposalBody(10, first), "P2": dissy.Body(`"not a proposal"`),
		"P3": proposalBody(20), "P4": proposalBody(30),
	}
	party := threeScripted(t, bodies, []Transaction{first}, nil, false)
	releaseChildren(t, party, "Candidate", 1, "P1", "P2", "P3")
	stepActor(t, party, orderSID)
	checkVotes(t, party, 1, "P2", 1)
	releaseChildren(t, party, "Select", 1, "P1", "P2", "P3")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 1, "P4")
	stepActor(t, party, orderSID)
	got := orderedRecords(party)
	if !samePayments(got, []Transaction{first}) || !got[0].TimeUTC.Equal(time.Unix(10, 0)) {
		t.Fatalf("malformed selected proposal should be empty at the preceding time: %#v", got)
	}
}

func TestThreeBrachaKeepsFrozenOwnPrefixAndLaterIngress(t *testing.T) {
	first, later := record("first"), record("later")
	bodies := map[dissy.ID]dissy.Body{"P1": proposalBody(5, first)}
	for _, sender := range parties()[1:] {
		bodies[sender] = proposalBody(10)
	}
	party := threeScripted(t, bodies, []Transaction{first}, []Transaction{later}, false)
	releaseChildren(t, party, "Candidate", 1, "P2", "P3", "P4")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 1, "P2", "P3", "P4")
	stepActor(t, party, orderSID)
	stepActor(t, party, "/base/pulse")
	stepActor(t, party, "/base")
	releaseChildren(t, party, "Select", 1, "P1")
	stepActor(t, party, orderSID)
	if _, exists := party.Protocol(orderSID.Child("Candidate2P1")); exists {
		t.Fatal("unselected local proposal was replaced instead of retained")
	}
	if got := childInputs(party, "Candidate1P1", "msg"); len(got) != 1 {
		t.Fatalf("retained proposal was submitted %d times", len(got))
	}
	releaseChildren(t, party, "Candidate", 1, "P1")
	releaseChildren(t, party, "Candidate", 2, "P2", "P3", "P4")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 2, "P1", "P2", "P3", "P4")
	stepActor(t, party, orderSID)
	batches := childInputs(party, "Candidate2P1", "msg")
	if len(batches) != 1 {
		t.Fatalf("next local candidate has %d submissions; want retained later ingress", len(batches))
	}
	if got := decodeProposal(batches[0], time.Time{}).Transactions; !reflect.DeepEqual(got, []Transaction{later}) {
		t.Fatalf("next local proposal = %#v; want only the later input", got)
	}
	if got := orderedRecords(party); !samePayments(got, []Transaction{first}) {
		t.Fatalf("retained prefix output = %#v", got)
	}
	choices := map[dissy.ID]int{}
	for _, event := range party.History(orderSID) {
		if event.Kind == dissy.EventChoice {
			choices[event.CID]++
		}
	}
	if choices["Candidate1P1"] != 1 || choices["Candidate2P1"] != 1 || len(choices) != 2 {
		t.Fatalf("clock choices = %v; retained proposal must not sample its clock again", choices)
	}
}

func TestThreeBrachaCarriedStampCannotMoveLedgerTimeBackward(t *testing.T) {
	bodies := map[dissy.ID]dissy.Body{
		"P1": proposalBody(5, record("held")), "P2": proposalBody(13, record("two")),
		"P3": proposalBody(1, record("corrupt")), "P4": proposalBody(11, record("four")),
	}
	party := threeScripted(t, bodies, []Transaction{record("held")}, nil, false)
	releaseChildren(t, party, "Candidate", 1, "P2", "P3", "P4")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 1, "P2", "P3", "P4")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 1, "P1")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Candidate", 1, "P1")
	releaseChildren(t, party, "Candidate", 2, "P2", "P3")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 2, "P1", "P2", "P3")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 2, "P4")
	stepActor(t, party, orderSID)
	got := orderedRecords(party)
	if len(got) != 6 {
		t.Fatalf("outputs = %#v; want two three-proposal selections", got)
	}
	for _, item := range got {
		if !item.TimeUTC.Equal(time.Unix(11, 0)) {
			t.Fatalf("ledger time = %v; carried stamp regressed the prior time 11", item.TimeUTC)
		}
	}
}

type threeWakePeer struct{ dissy.Ports }

func (*threeWakePeer) Activate(schedule *dissy.Schedule) {
	schedule.Send("P1", "wake1", true)
	schedule.Terminate()
}

func TestThreeBrachaNewIngressBehindHeldEmptyProposalWakesPeers(t *testing.T) {
	bodies := map[dissy.ID]dissy.Body{}
	for _, sender := range parties() {
		bodies[sender] = proposalBody(10)
	}
	party := dissy.NewParty("P1", threeLibrary(bodies, nil, []Transaction{record("later")}, false))
	transport := dissy.NewInMemoryTransport()
	party.SetTransport(transport)
	stepActor(t, party, "/base")
	stepActor(t, party, orderSID)
	library := dissy.NewLibrary()
	library.Register[application]("base")
	library.Register[threeWakePeer]("TOB")
	peer := dissy.NewParty("P2", library)
	peer.SetTransport(transport)
	stepActor(t, peer, "/base")
	stepActor(t, peer, orderSID)
	if err := party.Receive(dissy.MessageKey{SID: orderSID, From: "P2", To: "P1", MID: "wake1"}); err != nil {
		t.Fatal(err)
	}
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Candidate", 1, "P2", "P3", "P4")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 1, "P2", "P3", "P4")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 1, "P1")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Candidate", 1, "P1")
	stepActor(t, party, orderSID)
	if got := wakeSends(party, 2); got != 0 {
		t.Fatalf("held empty candidate alone emitted %d next-round wake messages", got)
	}
	stepActor(t, party, "/base/pulse")
	stepActor(t, party, "/base")
	stepActor(t, party, orderSID)
	if got := wakeSends(party, 2); got != 4 {
		t.Fatalf("new input behind held empty proposal sent %d wake messages; want 4", got)
	}
	checkVotes(t, party, 2, "P1", 1)
	if got := childInputs(party, "Candidate1P1", "msg"); len(got) != 1 {
		t.Fatalf("wake overwrote the old proposal: %d submissions", len(got))
	}
}

type threeEntropy struct{}

func (*threeEntropy) Read(data []byte) (int, error) {
	clear(data)
	return len(data), nil
}

func TestThreeBrachaRealProtocolsAgreeAndTolerateSilentFourth(t *testing.T) {
	original := cryptorand.Reader
	cryptorand.Reader = &threeEntropy{}
	t.Cleanup(func() { cryptorand.Reader = original })
	for _, silent := range []bool{false, true} {
		for seed := int64(0); seed < 3; seed++ {
			t.Run(fmt.Sprintf("silent%v/schedule%d", silent, seed), func(t *testing.T) {
				transport := dissy.NewInMemoryTransport()
				scheduler := dissy.NewScheduler()
				var replicas []*dissy.Party
				first, second := record("first"), record("second")
				// Original signing bytes stay opaque through both selection and
				// broadcast, including whitespace and JSON escaping choices.
				first.Payload = []byte(" {\"nonce\" : \"first\", \"comment\":\"< & ø\"} \n")
				for _, id := range parties() {
					library := dissy.NewLibrary()
					library.RegisterFactory("base", func() *application {
						machine := &application{}
						if id == "P1" {
							machine.initial = []Transaction{first, second}
						}
						return machine
					})
					if id == "P4" && silent {
						library.Register[silentBracha]("TOB")
					} else {
						library.Register[ThreeBracha]("TOB")
					}
					library.Register[bracha.Bracha4]()
					library.Register[svup.ABA4]()
					library.Register[svup.SVUP4]()
					party := dissy.NewParty(id)
					party.SetCorrupted(id == "P4" && silent)
					party.SetLibrary(library)
					party.SetTransport(transport)
					scheduler.Attach(party)
					replicas = append(replicas, party)
				}
				random := rand.New(rand.NewSource(seed))
				for count := 0; ; count++ {
					menu := scheduler.Actions()
					if len(menu) == 0 {
						break
					}
					if count == 50000 {
						t.Fatal("selected finite test schedule exceeded its action bound")
					}
					if err := scheduler.Execute(menu[random.Intn(len(menu))]); err != nil {
						t.Fatal(err)
					}
				}
				honest := replicas
				if silent {
					honest = replicas[:3]
				}
				var agreed []Transaction
				for index, party := range honest {
					got := outputs(party)
					if !samePayments(got, []Transaction{first, second}) {
						t.Fatalf("%s became idle with outputs %#v", party.Me(), got)
					}
					if index > 0 && !reflect.DeepEqual(got, agreed) {
						t.Fatal("honest replicas disagree on the ordered stream or ledger time")
					}
					agreed = got
				}
			})
		}
	}
}

func TestThreeBrachaPartialSelectionReplaysClockAndVotes(t *testing.T) {
	bodies := map[dissy.ID]dissy.Body{}
	for _, sender := range parties() {
		bodies[sender] = proposalBody(10, record(string(sender)))
	}
	party := dissy.NewParty("P1", threeLibrary(bodies, []Transaction{record("P1")}, nil, false))
	party.SetTransport(dissy.NewInMemoryTransport())
	persist, err := dissy.NewPersist(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = persist.Close() })
	if err := party.SetPersist(persist); err != nil {
		t.Fatal(err)
	}
	stepActor(t, party, "/base")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Candidate", 1, "P1", "P2", "P3")
	stepActor(t, party, orderSID)
	releaseChildren(t, party, "Select", 1, "P1", "P2", "P3")
	stepActor(t, party, orderSID)
	if _, err := party.Snapshot(); err != nil {
		t.Fatal(err)
	}
	before := map[dissy.SID][]dissy.Event{}
	for _, endpoint := range party.Endpoints() {
		before[endpoint.SID] = party.History(endpoint.SID)
	}
	if err := party.Crash(); err != nil {
		t.Fatal(err)
	}
	for count := 0; party.Recovery() != nil; count++ {
		if count == 1000 {
			t.Fatal("partial selection replay exceeded test bound")
		}
		actions := party.Actions()
		found := false
		for index := len(actions) - 1; index >= 0; index-- {
			if actions[index].Kind == dissy.ActionReplay {
				if err := party.Execute(actions[index]); err != nil {
					t.Fatal(err)
				}
				found = true
				break
			}
		}
		if !found {
			t.Fatal("recovery has no replay action")
		}
	}
	for sid, history := range before {
		if !reflect.DeepEqual(party.History(sid), history) {
			t.Fatalf("replay changed clock, votes, or candidate history at %s", sid)
		}
	}
	checkVotes(t, party, 1, "P4", 0)
	releaseChildren(t, party, "Select", 1, "P4")
	stepActor(t, party, orderSID)
	if got := orderedRecords(party); len(got) != 3 {
		t.Fatalf("recovered partial selection emitted %d records; want 3", len(got))
	}
}
