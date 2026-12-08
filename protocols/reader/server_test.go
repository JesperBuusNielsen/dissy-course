package reader

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"

	dissy "github.com/JesperBuusNielsen/dissy-course"
	"github.com/JesperBuusNielsen/dissy-course/payment"
	"github.com/JesperBuusNielsen/dissy-course/protocols/buffered"
	"github.com/JesperBuusNielsen/dissy-course/util"
)

type serverRoot struct {
	dissy.Ports
	started dissy.Once
}

func (machine *serverRoot) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("endpoint", "ReaderServer")
		schedule.Input("endpoint", "config", ServerConfig{NID: testConfig.NID, ReaderID: testConfig.ReaderID})
	}
	for request := range util.Outputs[ServerRequest](machine.Outputs, "endpoint", "request") {
		schedule.Output("accepted", request)
		if request.Kind == "height" {
			schedule.Input("endpoint", "reply", ServerReply{
				Result: Result{ID: request.ID, Head: &payment.Head{NID: testConfig.NID}}, Kind: "height",
			})
		}
	}
}

type untrustedEdge struct {
	dissy.Ports
	started  dissy.Once
	requests []ServerRequest
}

func (machine *untrustedEdge) Activate(schedule *dissy.Schedule) {
	if machine.started.First() {
		schedule.Type("P1", "BufferedChannel")
		schedule.Input("P1", "config", buffered.Config{Peer: "P1"})
		for _, request := range machine.requests {
			schedule.Input("P1", "outgoing", request)
		}
	}
}

func signedRead(t *testing.T, readerID string, height uint64) payment.SignedRead {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public := hex.EncodeToString(elliptic.Marshal(key.Curve, key.X, key.Y))
	account, _ := payment.Address(public)
	signed, err := payment.SignRead(key, payment.ReadClaim{
		NID: testConfig.NID, ReaderID: readerID, RequestID: "signed1",
		Account: account, Operation: payment.ReadBalance, Height: height,
	})
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestServerAuthorizesUsingRegisteredPeerAndSignedHeight(t *testing.T) {
	valid := signedRead(t, "Reader1", 3)
	wrongReader := signedRead(t, "Reader2", 3)
	forged := valid
	forged.Signature = "00"
	requests := []ServerRequest{
		{Request: Request{ID: "wrongReader", Kind: "balance", Read: &wrongReader}},
		{Request: Request{ID: "forged", Kind: "balance", Read: &forged}},
		{Request: Request{ID: "wrongOperation", Kind: "transactions", Read: &valid}},
		{Request: Request{ID: "valid", Kind: "balance", Read: &valid}, Height: 9000},
	}
	server, scheduler := serverFixture(t, requests)
	idle(t, scheduler)
	accepted, ok := server.NextAs[ServerRequest]("accepted")
	if !ok || accepted.ID != replyID("valid") || accepted.Height != 3 {
		t.Fatalf("authorized forwarding = %+v, available=%t", accepted, ok)
	}
	if extra, ok := server.NextAs[ServerRequest]("accepted"); ok {
		t.Fatalf("unauthorized request reached Bank: %+v", extra)
	}
}

func serverFixture(t *testing.T, requests []ServerRequest) (*dissy.Party, *dissy.Scheduler) {
	t.Helper()
	transport := dissy.NewInMemoryTransport()
	scheduler := dissy.NewFIFOScheduler()
	library := dissy.NewLibrary()
	library.Register[serverRoot]("base")
	library.Register[ReaderServer]()
	library.Register[buffered.BufferedChannel]()
	server := dissy.NewParty("P1", library)
	server.SetTransport(transport)
	scheduler.Attach(server)
	library = dissy.NewLibrary()
	library.Register[peerRoot]("base")
	library.RegisterFactory("Peer", func() *untrustedEdge { return &untrustedEdge{requests: requests} })
	library.Register[buffered.BufferedChannel]()
	edge := dissy.NewParty("Reader1", library)
	edge.SetTransport(transport)
	scheduler.Attach(edge)
	return server, scheduler
}

func TestLargePeerRequestIDDoesNotAmplifyBankResponse(t *testing.T) {
	// A request close to the transport's framing limit must not make the honest
	// bank crash when adding reply metadata. No arbitrary ID length is forbidden.
	id := strings.Repeat("x", (1<<20)-512)
	server, scheduler := serverFixture(t, []ServerRequest{{Request: Request{ID: id, Kind: "height"}}})
	idle(t, scheduler)
	accepted, ok := server.NextAs[ServerRequest]("accepted")
	if !ok || accepted.ID != replyID(id) || len(accepted.ID) != 64 {
		t.Fatal("peer ID was not compacted before reaching Bank")
	}
	for _, event := range server.History("/base/endpoint/P1") {
		if event.Kind == dissy.EventSend {
			reply := dissy.Unmar[ServerReply](event.Body)
			if reply.ID != replyID(id) || reply.Head == nil || len(event.Body) > 512 {
				t.Fatalf("bank response reflected oversized peer data: %d bytes", len(event.Body))
			}
			return
		}
	}
	t.Fatal("bank did not send its compact response")
}
