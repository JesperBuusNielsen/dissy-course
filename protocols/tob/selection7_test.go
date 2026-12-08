package tob

import (
	"reflect"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bracha"
	"github.com/JesperBuusNielsen/dissy-course/protocols/svup"
)

// Release a chosen Bracha7 output or ABA7 result by stepping its child.
// This isolates proposal selection from the student's ABA7 implementation.
func scriptedSelection7(t *testing.T, forceOne bool, late ...Transaction) *dissy.Party {
	t.Helper()
	bodies := map[dissy.ID]dissy.Body{}
	for i, sender := range parties7() {
		bodies[sender] = proposalBody(int64(i+1), record(string(sender)))
	}
	lib := dissy.NewLibrary()
	lib.RegisterFactory("base", func() *application { return &application{initial: []Transaction{record("P1")}, late: late} })
	lib.Register[FiveBracha]("TOB")
	lib.Register[pulse]("Pulse")
	lib.RegisterFactory("Bracha7", func() *broadcastFixture { return &broadcastFixture{bodies: bodies} })
	lib.RegisterFactory("ABA7", func() *agreementFixture { return &agreementFixture{forceOne: forceOne} })
	p := dissy.NewParty("P1", lib)
	p.SetTransport(dissy.NewInMemoryTransport())
	stepActor(t, p, "/base")
	stepActor(t, p, orderSID)
	return p
}

func TestSelection7FivePositiveDecisionsAndHeldHead(t *testing.T) {
	p := scriptedSelection7(t, false)
	releaseChildren(t, p, "Candidate", 1, "P1", "P2", "P3", "P4", "P5")
	stepActor(t, p, orderSID)
	releaseChildren(t, p, "Select", 1, "P1", "P2", "P3", "P4")
	stepActor(t, p, orderSID)
	checkVotes(t, p, 1, "P7") // Four decisions do not permit a zero.
	releaseChildren(t, p, "Select", 1, "P5")
	releaseChildren(t, p, "Candidate", 1, "P6")
	stepActor(t, p, orderSID)
	checkVotes(t, p, 1, "P6", 1) // Available on this activation: supply 1 before any 0.
	checkVotes(t, p, 1, "P7", 0)
	releaseChildren(t, p, "Select", 1, "P7")
	stepActor(t, p, orderSID)
	if got := orderedRecords(p); len(got) != 0 {
		t.Fatalf("emitted with P6's decision still missing: %v", got)
	}
	releaseChildren(t, p, "Select", 1, "P6")
	stepActor(t, p, orderSID)
	got := orderedRecords(p)
	var want []Transaction
	for _, sender := range parties7()[:6] {
		want = append(want, record(string(sender)))
	}
	if !samePayments(got, want) {
		t.Fatalf("ordered %v, want all six positive candidates in sender order", got)
	}
	for _, tx := range got {
		if !tx.TimeUTC.Equal(time.Unix(4, 0)) {
			t.Fatalf("stamp %s, want the third-highest of the six selected stamps", tx.TimeUTC)
		}
	}
	// Deliver the omitted proposal after the first selection. It should still
	// be eligible in round two, and its nonempty body wakes all seven peers.
	releaseChildren(t, p, "Candidate", 1, "P7")
	stepActor(t, p, orderSID)
	checkVotes(t, p, 2, "P7", 1)
	if got := wakeSends(p, 2); got != 7 {
		t.Fatalf("late P7 proposal woke %d parties, want 7", got)
	}
}

func TestSelection7WaitsForEverySelectedBody(t *testing.T) {
	p := scriptedSelection7(t, true)
	releaseChildren(t, p, "Candidate", 1, "P7", "P6", "P5", "P4", "P3")
	stepActor(t, p, orderSID)
	releaseChildren(t, p, "Select", 1, "P3", "P4", "P5", "P6", "P7")
	stepActor(t, p, orderSID)
	// A local 0 may decide 1 if this sender's proposal reached other parties.
	releaseChildren(t, p, "Select", 1, "P1", "P2")
	stepActor(t, p, orderSID)
	releaseChildren(t, p, "Candidate", 1, "P2")
	stepActor(t, p, orderSID)
	if got := orderedRecords(p); len(got) != 0 {
		t.Fatalf("emitted %v before the final selected body", got)
	}
	releaseChildren(t, p, "Candidate", 1, "P1")
	stepActor(t, p, orderSID)
	got := orderedRecords(p)
	for i, sender := range parties7() {
		if len(got) != 7 || !samePayments(got[i:i+1], []Transaction{record(string(sender))}) || !got[i].TimeUTC.Equal(time.Unix(5, 0)) {
			t.Fatalf("ordered %v; want all seven senders in order with the third-highest stamp", got)
		}
	}
}

func TestSelection7KeepsUnselectedLocalBatchAndLaterIngress(t *testing.T) {
	later := record("later")
	p := scriptedSelection7(t, false, later)
	// Select P3–P7, holding P1's frozen candidate. Enqueue new local ingress
	// after P1 has already offered its first batch.
	selected := parties7()[2:]
	releaseChildren(t, p, "Candidate", 1, selected...)
	stepActor(t, p, orderSID)
	releaseChildren(t, p, "Select", 1, selected...)
	stepActor(t, p, orderSID)
	stepActor(t, p, "/base/pulse")
	stepActor(t, p, "/base")
	releaseChildren(t, p, "Select", 1, "P1", "P2")
	stepActor(t, p, orderSID)
	if got := orderedRecords(p); len(got) != 5 || !got[0].TimeUTC.Equal(time.Unix(5, 0)) {
		t.Fatalf("first selection = %v; want five records with stamp 5", got)
	}
	if got := childInputs(p, "Candidate1P1", "msg"); len(got) != 1 {
		t.Fatalf("held local candidate was proposed %d times", len(got))
	}

	// The second selection includes older P1/P2 and fresh P3/P4/P5 heads.
	// Its raw timestamp is 3, but the ledger already reached 5.
	releaseChildren(t, p, "Candidate", 1, "P1", "P2")
	releaseChildren(t, p, "Candidate", 2, "P3", "P4", "P5")
	stepActor(t, p, orderSID)
	releaseChildren(t, p, "Select", 2, "P1", "P2", "P3", "P4", "P5")
	stepActor(t, p, orderSID)
	releaseChildren(t, p, "Select", 2, "P6", "P7")
	stepActor(t, p, orderSID)
	got := orderedRecords(p)
	if len(got) != 10 || !got[9].TimeUTC.Equal(time.Unix(5, 0)) {
		t.Fatalf("second selection regressed ledger time or lost records: %v", got)
	}
	batches := childInputs(p, "Candidate2P1", "msg")
	if len(batches) != 1 || !reflect.DeepEqual(decodeProposal(batches[0], time.Time{}).Transactions, []Transaction{later}) {
		t.Fatalf("new local proposal = %s; want exactly the later payment", batches)
	}
}

func TestSelection7AgreesWithTwoSilentReplicas(t *testing.T) {
	// Silent interior positions catch implementations that only use P1–P5.
	transport := dissy.NewInMemoryTransport()
	scheduler := dissy.NewFIFOScheduler()
	var honest []*dissy.Party
	want := []Transaction{record("first"), record("second")}
	for _, id := range parties7() {
		lib := dissy.NewLibrary()
		lib.RegisterFactory("base", func() *application {
			if id == "P7" {
				return &application{initial: want}
			}
			return &application{}
		})
		silent := id == "P2" || id == "P4"
		if silent {
			lib.Register[silentBracha]("TOB")
		} else {
			lib.Register[FiveBracha]("TOB")
			lib.Register[bracha.Bracha7]()
			lib.Register[svup.ABA7]()
			lib.Register[svup.SVUP7]()
		}
		p := dissy.NewParty(id)
		p.SetCorrupted(silent)
		p.SetLibrary(lib)
		p.SetTransport(transport)
		scheduler.Attach(p)
		if !silent {
			honest = append(honest, p)
		}
	}
	runIdle(t, scheduler)
	var first []Transaction
	for i, p := range honest {
		got := outputs(p)
		if !samePayments(got, want) || got[0].TimeUTC.IsZero() {
			t.Fatalf("%s output %v, want both payments with ledger time", p.Me(), got)
		}
		if i == 0 {
			first = got
		} else if !reflect.DeepEqual(first, got) {
			t.Fatalf("%s disagreed about the stream or its timestamps", p.Me())
		}
	}
}
