package tob

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

type application struct {
	dissy.Ports
	started dissy.Once
	initial []Transaction
	late    []Transaction
}

func (machine *application) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("order", "TOB")
		schedule.Input("order", "start", true)
		for _, transaction := range machine.initial {
			schedule.Input("order", "ingress", transaction)
		}
		if len(machine.late) > 0 {
			schedule.Type("pulse", "Pulse")
			schedule.Input("pulse", "start", true)
		}
	}
	if _, ok := machine.Outputs.Next("pulse", "tick"); ok {
		for _, transaction := range machine.late {
			schedule.Input("order", "ingress", transaction)
		}
	}
	for transaction := range util.Outputs[Transaction](machine.Outputs, "order", "egress") {
		schedule.Output("egress", transaction)
	}
}

type pulse struct{ dissy.Ports }

func (*pulse) Activate(schedule *dissy.Schedule) {
	schedule.Output("tick", true)
	schedule.Terminate()
}

type silentBracha struct{ dissy.Ports }

func (*silentBracha) Activate(*dissy.Schedule) {}

type malformedBracha struct{ dissy.Ports }

func (machine *malformedBracha) Activate(schedule *dissy.Schedule) {
	if sender, ok := machine.Inputs.GetAs[dissy.ID]("sender"); ok && sender == "P2" {
		schedule.Output("msg", "malformed proposal")
		schedule.Terminate()
	}
}

func record(name string) Transaction {
	return Payment(payment.SignedPayment{Payload: []byte(`{"nonce":"` + name + `"}`)})
}

func setup(initial map[dissy.ID][]Transaction, late []Transaction, silentFourth bool) ([]*dissy.Party, *dissy.Scheduler) {
	var replicas []*dissy.Party
	scheduler := dissy.NewFIFOScheduler()
	transport := dissy.NewInMemoryTransport()
	for _, id := range parties() {
		library := dissy.NewLibrary()
		library.RegisterFactory("base", func() *application {
			machine := &application{initial: initial[id]}
			if id == "P1" {
				machine.late = late
			}
			return machine
		})
		library.Register[FourBracha]("TOB")
		library.Register[pulse]("Pulse")
		if id == "P4" && silentFourth {
			library.Register[silentBracha]("Bracha4")
		} else {
			library.Register[bracha.Bracha4]()
		}
		party := dissy.NewParty(id, library)
		party.SetTransport(transport)
		scheduler.Attach(party)
		replicas = append(replicas, party)
	}
	return replicas, scheduler
}

func runIdle(t *testing.T, scheduler *dissy.Scheduler) {
	t.Helper()
	if err := scheduler.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func outputs(party *dissy.Party) []Transaction {
	var result []Transaction
	for transaction, ok := party.NextAs[Transaction]("egress"); ok; transaction, ok = party.NextAs[Transaction]("egress") {
		result = append(result, transaction)
	}
	return result
}

func TestSingleSenderStartsThePhaseAndEmptyProposersJoin(t *testing.T) {
	first, second := record("first"), record("second")
	replicas, scheduler := setup(map[dissy.ID][]Transaction{"P3": {first, second}}, nil, false)
	runIdle(t, scheduler)
	want := []Transaction{first, second}
	for _, party := range replicas {
		if got := outputs(party); !samePayments(got, want) {
			t.Fatalf("%s outputs = %#v; want %#v", party.Me(), got, want)
		}
	}
	if actions := scheduler.Actions(); len(actions) != 0 {
		t.Fatalf("new empty phase did not become idle: %v", actions)
	}
	// With no further ingress, running again must not generate another phase.
	runIdle(t, scheduler)
	for _, party := range replicas {
		if got := outputs(party); len(got) != 0 {
			t.Fatalf("spontaneous empty phase: %#v", got)
		}
	}
}

func TestProposalListsAreConcatenatedInServerOrder(t *testing.T) {
	initial := map[dissy.ID][]Transaction{
		"P1": {record("oneB"), record("oneA")},
		"P2": {record("two")},
		"P4": {record("fourB"), record("fourA")},
	}
	replicas, scheduler := setup(initial, nil, false)
	runIdle(t, scheduler)
	want := append(append(append([]Transaction{}, initial["P1"]...), initial["P2"]...), initial["P4"]...)
	for _, party := range replicas {
		if got := outputs(party); !samePayments(got, want) {
			t.Fatalf("%s outputs = %#v; want %#v", party.Me(), got, want)
		}
		for _, sender := range parties() {
			proposal := initial[sender]
			if proposal == nil {
				proposal = []Transaction{}
			}
			wantBody, err := json.Marshal(proposal)
			if err != nil {
				t.Fatal(err)
			}
			for _, event := range party.History(dissy.SID("/base/order/Phase1" + string(sender))) {
				if (event.Kind == dissy.EventInput && event.MID == "msg") ||
					event.Kind == dissy.EventSend || event.Kind == dissy.EventReceive || event.Kind == dissy.EventOutput {
					batch := decodeProposal(event.Body, time.Time{})
					if !reflect.DeepEqual(batch.Transactions, proposal) || batch.Stamp.IsZero() {
						t.Fatalf("%s proposal from %s: %s %s body %s, want direct list %s", party.Me(), sender, event.Kind, event.MID, event.Body, wantBody)
					}
				}
			}
		}
	}
}

func TestIngressAfterProposalWaitsForTheNextPhase(t *testing.T) {
	first, later := record("first"), record("later")
	replicas, scheduler := setup(map[dissy.ID][]Transaction{"P1": {first}}, []Transaction{later}, false)
	for _, sid := range []dissy.SID{"/base", "/base/order", "/base/pulse", "/base"} {
		if err := scheduler.Execute(dissy.Action{Kind: dissy.ActionStep, Party: "P1", SID: sid}); err != nil {
			t.Fatal(err)
		}
	}
	runIdle(t, scheduler)
	want := []Transaction{first, later}
	for _, party := range replicas {
		if got := outputs(party); !samePayments(got, want) {
			t.Fatalf("%s outputs = %#v; want %#v", party.Me(), got, want)
		}
	}
}

func TestWithheldFourthProposalPreventsPhaseCompletion(t *testing.T) {
	replicas, scheduler := setup(map[dissy.ID][]Transaction{"P1": {record("first")}}, nil, true)
	runIdle(t, scheduler)
	for _, party := range replicas {
		if got := outputs(party); len(got) != 0 {
			t.Fatalf("completed a phase without all four proposals: %#v", got)
		}
	}
	// The three cooperating servers still complete the honest Bracha broadcasts.
	for _, party := range replicas[:3] {
		for _, sender := range parties()[:3] {
			sid := dissy.SID("/base/order/Phase1" + string(sender))
			found := false
			for _, event := range party.History(sid) {
				if event.Kind == dissy.EventOutput && event.MID == "msg" {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s did not complete %s despite three cooperating replicas", party.Me(), sid)
			}
		}
	}
}

func TestMalformedBroadcastStillWakesAnEmptyProposer(t *testing.T) {
	library := dissy.NewLibrary()
	library.Register[application]("base")
	library.Register[FourBracha]("TOB")
	library.Register[malformedBracha]("Bracha4")
	party := dissy.NewParty("P1", library)
	party.SetTransport(dissy.NewInMemoryTransport())
	scheduler := dissy.NewScheduler()
	scheduler.Attach(party)
	for _, sid := range []dissy.SID{"/base", "/base/order", "/base/order/Phase1P2", "/base/order"} {
		if err := scheduler.Execute(dissy.Action{Kind: dissy.ActionStep, Party: "P1", SID: sid}); err != nil {
			t.Fatal(err)
		}
	}
	found := false
	for _, event := range party.History("/base/order/Phase1P1") {
		if event.Kind == dissy.EventInput && event.MID == "msg" {
			batch := decodeProposal(event.Body, time.Time{})
			if len(batch.Transactions) != 0 || batch.Stamp.IsZero() {
				t.Fatalf("empty proposer did not supply a JSON list: %s", event.Body)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("malformed broadcast failed to wake an empty proposer")
	}
}

func TestEmptyOrForgedIngressDoesNotStartAProposal(t *testing.T) {
	replicas, scheduler := setup(map[dissy.ID][]Transaction{"P1": {Transaction{TimeUTC: time.Now().UTC()}, {}}}, nil, false)
	runIdle(t, scheduler)
	for _, party := range replicas {
		if got := outputs(party); len(got) != 0 {
			t.Fatalf("invalid ingress started a phase: %#v", got)
		}
		for _, sender := range parties() {
			for _, event := range party.History(dissy.SID("/base/order/Phase1" + string(sender))) {
				if event.Kind == dissy.EventSend {
					t.Fatalf("invalid ingress started a broadcast: %s", event.MID)
				}
			}
		}
	}
}

func TestPaymentShapeAndProposalFiltering(t *testing.T) {
	first, last := record("first"), record("last")
	firstJSON, _ := json.Marshal(first)
	lastJSON, _ := json.Marshal(last)
	stamp := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	proposal := `{"stamp":"2026-10-07T12:00:00Z","transactions":[` + string(firstJSON) + `,{"timeUTC":null},{"endPhase":null},null,17,{"payload":17},` + string(lastJSON) + `]}`
	got := decodeProposal(dissy.Body(proposal), time.Time{})
	if !reflect.DeepEqual(got.Transactions, []Transaction{first, last}) || !got.Stamp.Equal(stamp) {
		t.Fatalf("filtered proposal = %#v", got)
	}
	for _, malformed := range []string{`{}`, `"not a batch"`, `[`, `null`, `{"transactions":[]}`, `{"stamp":"bad","transactions":[]}`} {
		got := decodeProposal(dissy.Body(malformed), stamp)
		if len(got.Transactions) != 0 || !got.Stamp.Equal(stamp) {
			t.Fatalf("malformed proposal admitted: %s", malformed)
		}
	}
	for _, forbidden := range []string{
		`{"timeUTC":null,"payload":"e30="}`,
		`{"TimeUTC":null,"payload":"e30="}`,
		`{"endPhase":null,"payload":"e30="}`,
		`{}`, `null`, `[]`,
	} {
		if _, ok := DecodePayment(dissy.Body(forbidden)); ok {
			t.Fatalf("accepted invalid ingress %s", forbidden)
		}
	}
	walletJSON, _ := json.Marshal(first.SignedPayment)
	if string(firstJSON) != string(walletJSON) {
		t.Fatalf("payment JSON changed: %s != %s", firstJSON, walletJSON)
	}
	timed := first
	timed.TimeUTC = stamp
	encoded, _ := json.Marshal(timed)
	var decoded Transaction
	if err := json.Unmarshal(encoded, &decoded); err != nil || !reflect.DeepEqual(decoded, timed) {
		t.Fatalf("timed payment did not round trip: %s, %v", encoded, err)
	}
	if _, ok := DecodePayment(encoded); ok {
		t.Fatal("client could inject ledger time on a payment")
	}
}

// Generated ledger times must exist; comparing payments does not predict clocks.
func samePayments(got, want []Transaction) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i].TimeUTC.IsZero() || !reflect.DeepEqual(got[i].SignedPayment, want[i].SignedPayment) {
			return false
		}
		if i > 0 && got[i].TimeUTC.Before(got[i-1].TimeUTC) {
			return false
		}
	}
	return true
}

type emptyBracha struct{ dissy.Ports }

func (*emptyBracha) Activate(schedule *dissy.Schedule) {
	schedule.Output("msg", Proposal{Transactions: []Transaction{}, Stamp: time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)})
	schedule.Terminate()
}

func TestCompletedEmptyPhaseEmitsNoLedgerRecord(t *testing.T) {
	library := dissy.NewLibrary()
	library.Register[application]("base")
	library.Register[FourBracha]("TOB")
	library.Register[emptyBracha]("Bracha4")
	party := dissy.NewParty("P1", library)
	party.SetTransport(dissy.NewInMemoryTransport())
	scheduler := dissy.NewScheduler()
	scheduler.Attach(party)
	for _, sid := range []dissy.SID{"/base", "/base/order", "/base/order/Phase1P2", "/base/order",
		"/base/order/Phase1P1", "/base/order/Phase1P3", "/base/order/Phase1P4", "/base/order"} {
		if err := scheduler.Execute(dissy.Action{Kind: dissy.ActionStep, Party: "P1", SID: sid}); err != nil {
			t.Fatal(err)
		}
	}
	if got := outputs(party); len(got) != 0 {
		t.Fatalf("empty phase produced ledger records: %+v", got)
	}
	if len(party.History("/base/order/Phase2P1")) == 0 {
		t.Fatal("empty phase did not prepare the next receivers")
	}
}

func TestLedgerTimeWithOneExtremeOrMalformedProposal(t *testing.T) {
	base := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	honest := []time.Time{base, base.Add(time.Second), base.Add(2 * time.Second)}
	for _, corrupt := range []time.Time{time.Time{}, base.Add(-time.Hour), base.Add(100 * 365 * 24 * time.Hour)} {
		for position := range 4 {
			stamps := append([]time.Time(nil), honest...)
			stamps = append(stamps[:position], append([]time.Time{corrupt}, stamps[position:]...)...)
			got := secondHighest(stamps)
			if got.Before(honest[0]) || got.After(honest[2]) {
				t.Fatalf("ledger time escaped honest range: %v", got)
			}
		}
	}
	last := base.Add(10 * time.Second)
	stamps := []time.Time{}
	for _, now := range honest {
		stamps = append(stamps, later(now, last))
	}
	stamps = append(stamps, decodeProposal(dissy.Body(`{"transactions":[],"stamp":"bad"}`), last).Stamp)
	if got := secondHighest(stamps); !got.Equal(last) {
		t.Fatalf("ledger time moved backward: %v", got)
	}
}

func TestSignedPayloadBytesSurviveOpaqueBrachaAndTOB(t *testing.T) {
	original := []byte(" {\"comment\":\"A&B ø 🙂\", \"nonce\" : \"original bytes\"} \n")
	transaction := Payment(payment.SignedPayment{Payload: original, Signature: "unmodified", PublicKey: "unmodified"})
	replicas, scheduler := setup(map[dissy.ID][]Transaction{"P1": {transaction}}, nil, false)
	runIdle(t, scheduler)
	var first []Transaction
	for _, party := range replicas {
		got := outputs(party)
		if !samePayments(got, []Transaction{transaction}) {
			t.Fatalf("%s changed signed payload: %#v", party.Me(), got)
		}
		if first == nil {
			first = got
		} else if !reflect.DeepEqual(first, got) {
			t.Fatal("replicas disagree on ledger time")
		}
	}
}
