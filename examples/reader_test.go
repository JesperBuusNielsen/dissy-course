package examples

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/bank"
	"github.com/JesperBuusNielsen/dissy-course/protocols/reader"
)

func TestRealReaderBankFlowAndFutureHeight(t *testing.T) {
	testReaderBankFlow(t, bank.NetworkID, 0, reader.ReplicaCount(4).Servers())
}

func TestBank7WalletFlowWithTwoSilent(t *testing.T) {
	testReaderBankFlow(t, "DISSY-GROUP-7", 7, []dissy.ID{"P3", "P4", "P5", "P6", "P7"})
}

func TestBankServerLibraryChecksReplicaRoster(t *testing.T) {
	// P7 can be a reader of the four-server bank. In the seven-server
	// deployment the same identity already belongs to a replica.
	config := bank.Config{NID: "GROUP", Readers: []dissy.ID{"P7"}}
	BankServerLibrary(config, 4)
	for _, test := range []struct {
		name     string
		config   bank.Config
		replicas reader.ReplicaCount
	}{
		{"reader is a replica", config, 7},
		{"unknown roster without readers", bank.Config{NID: "GROUP"}, 6},
	} {
		t.Run(test.name, func(t *testing.T) {
			defer func() {
				if violation := recover(); violation == nil {
					t.Fatal("invalid bank deployment was accepted")
				} else if _, ok := violation.(dissy.Violation); !ok {
					panic(violation)
				}
			}()
			BankServerLibrary(test.config, test.replicas)
		})
	}
}

func TestBankAndReaderServerReceiveSameSetupInBothGroups(t *testing.T) {
	config := bank.Config{NID: "GROUP", Readers: []dissy.ID{"Reader1"}}
	readerSetup := func(n reader.ReplicaCount) []dissy.Event {
		t.Helper()
		party := NewBankServerParty("P1", config, n)
		party.SetTransport(dissy.NewInMemoryTransport())
		for _, sid := range []dissy.SID{"/base", "/base/bank"} {
			if err := party.Step(sid); err != nil {
				t.Fatal(err)
			}
		}
		// The bank history contains both its own configuration and the
		// configuration it sends its registered ReaderServer child.
		return party.History("/base/bank")
	}
	if four, seven := readerSetup(4), readerSetup(7); !reflect.DeepEqual(four, seven) {
		t.Fatalf("bank setup differs with TOB binding:\nfour: %+v\nseven: %+v", four, seven)
	}
}

// Every actor uses the full fixed membership. The two missing processes in the
// seven-member test cannot deliver votes, heights, or signed-read replies.
func testReaderBankFlow(t *testing.T, nid string, replicas reader.ReplicaCount, available []dissy.ID) {
	t.Helper()
	transport := dissy.NewInMemoryTransport()
	scheduler := dissy.NewFIFOScheduler()
	edge := NewReaderParty(reader.Config{ReaderID: "Reader1", NID: nid, Replicas: replicas})
	secondEdge := NewReaderParty(reader.Config{ReaderID: "Reader2", NID: nid, Replicas: replicas})
	parties := []*dissy.Party{edge, secondEdge}
	for _, id := range available {
		parties = append(parties, NewBankServerParty(id, bank.Config{NID: nid, Readers: []dissy.ID{"Reader1", "Reader2"}}, replicas))
	}
	for _, party := range parties {
		party.SetTransport(transport)
		scheduler.Attach(party)
	}
	run := func() {
		t.Helper()
		if err := scheduler.RunUntilIdle(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	input := func(request reader.Request) {
		t.Helper()
		if err := edge.Input("request", request); err != nil {
			t.Fatal(err)
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public := hex.EncodeToString(elliptic.Marshal(key.Curve, key.X, key.Y))
	account, _ := payment.Address(public)
	read := func(id, operation string, height uint64) reader.Request {
		signed, err := payment.SignRead(key, payment.ReadClaim{NID: nid, Account: account,
			ReaderID: "Reader1", RequestID: id, Operation: operation, Height: height})
		if err != nil {
			t.Fatal(err)
		}
		return reader.Request{ID: id, Kind: operation, Read: &signed}
	}
	input(read("future", "balance", 1))
	input(read("now", "balance", 0))
	input(reader.Request{ID: "head0", Kind: "head"})
	run()
	results := map[string]reader.Result{}
	for value, ok := edge.NextAs[reader.Result]("reply"); ok; value, ok = edge.NextAs[reader.Result]("reply") {
		results[value.ID] = value
	}
	if results["now"].Balance == nil || results["now"].Balance.Balance != "100" || results["head0"].Head == nil {
		t.Fatalf("ready reads were blocked: %+v", results)
	}
	if _, ready := results["future"]; ready {
		t.Fatal("future height answered early")
	}
	transaction := payment.Transaction{NID: nid, Sender: account, Receiver: hex.EncodeToString(make([]byte, 32)),
		Amount: 1, Nonce: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", ValidUntil: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}
	payload, err := payment.SigningBytesForNetwork(nid, transaction)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha512.Sum384(payload)
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	signature := make([]byte, 96)
	r.FillBytes(signature[:48])
	s.FillBytes(signature[48:])
	signed := payment.SignedPayment{Payload: payload, PublicKey: public, Signature: hex.EncodeToString(signature)}
	submit := reader.Request{ID: "payment1", Kind: "submit", Payment: &signed}
	input(submit)
	run()
	for value, ok := edge.NextAs[reader.Result]("reply"); ok; value, ok = edge.NextAs[reader.Result]("reply") {
		results[value.ID] = value
	}
	if !results["payment1"].Queued || results["future"].Balance == nil || results["future"].Balance.Balance != "99" {
		t.Fatalf("submission or retained read missing: %+v", results)
	}
	input(reader.Request{ID: "head1", Kind: "head"})
	run()
	head, ok := edge.NextAs[reader.Result]("reply")
	if !ok || head.Head == nil || head.Head.Height == 0 {
		t.Fatalf("ordered head = %+v", head)
	}
	input(read("activity", "transactions", head.Head.Height))
	input(submit) // Same request must not create more bank ingress.
	input(reader.Request{ID: "head2", Kind: "head"})
	run()
	for value, ok := edge.NextAs[reader.Result]("reply"); ok; value, ok = edge.NextAs[reader.Result]("reply") {
		results[value.ID] = value
	}
	activity := results["activity"].Transactions
	if activity == nil || len(activity.Executed) != 1 || len(activity.Outstanding) != 0 {
		encoded, _ := json.Marshal(activity)
		t.Fatalf("shared engine activity = %s", encoded)
	}
	if results["head2"].Head == nil || results["head2"].Head.Height != head.Head.Height {
		t.Fatal("reader retry ordered the payment again")
	}
	// Changing reader forwards the exact same signed payment. Extra ordered
	// copies may advance height, but may not execute a second payment.
	if err := secondEdge.Input("request", submit); err != nil {
		t.Fatal(err)
	}
	run()
	if err := secondEdge.Input("request", reader.Request{ID: "second-head", Kind: "head"}); err != nil {
		t.Fatal(err)
	}
	run()
	var secondHead *payment.Head
	for reply, ok := secondEdge.NextAs[reader.Result]("reply"); ok; reply, ok = secondEdge.NextAs[reader.Result]("reply") {
		if reply.Head != nil {
			secondHead = reply.Head
		}
	}
	if secondHead == nil {
		t.Fatal("second registered reader did not reach quorum")
	}
	claim, err := payment.SignRead(key, payment.ReadClaim{NID: nid, Account: account,
		ReaderID: "Reader2", RequestID: "second-activity", Operation: "transactions", Height: secondHead.Height})
	if err != nil {
		t.Fatal(err)
	}
	if err := secondEdge.Input("request", reader.Request{ID: "second-activity", Kind: "transactions", Read: &claim}); err != nil {
		t.Fatal(err)
	}
	run()
	reply, ok := secondEdge.NextAs[reader.Result]("reply")
	if !ok || reply.Transactions == nil || len(reply.Transactions.Executed) != 1 {
		t.Fatalf("retry via second reader executed twice or read failed: %+v", reply)
	}
}
