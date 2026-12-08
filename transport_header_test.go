package dissy

import (
	"fmt"
	"testing"
)

func TestIncomingHeaderLeavesListenUntilValidBodyAndAcknowledgesOnlyDurableReceive(t *testing.T) {
	transport := newTransportRuntime(TransportQUIC)
	transport.locals[networkParty2] = &transportLocal{
		id: networkParty2, peers: map[ID]PeerConfig{networkParty1: {Address: "test"}},
	}
	frontier := 0
	var queued []transportIngress
	if err := transport.attachParty(networkParty2, transportSink{
		queue:   func(ingress transportIngress) bool { queued = append(queued, ingress); return true },
		durable: func(_ Endpoint, position int) bool { return position <= frontier },
	}); err != nil {
		t.Fatal(err)
	}
	packet := NewMessagePacket(BaseSID, networkParty1, networkParty2, networkMID, "hello")
	header := packet
	header.Body = nil
	classify := func() incomingHeaderDisposition {
		return transport.classifyIncomingHeader(networkParty1, networkParty2, header)
	}
	if got := classify(); got != incomingHeaderReject {
		t.Fatalf("unmatched header = %v, want rejection", got)
	}
	listen := packet.event(nil)
	listen.Kind = EventListen
	if err := transport.publishBatch(listen.To, []transportEffect{{event: listen, codec: codecFor[string]()}}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := classify(); got != incomingHeaderReadBody {
			t.Fatalf("open Listen header = %v, want read body without consuming Listen", got)
		}
	}
	invalid := packet
	invalid.Body = encodeBody(7)
	transport.ArrivalFrom(networkParty1, networkParty2, invalid)
	if len(queued) != 0 || classify() != incomingHeaderReadBody {
		t.Fatal("invalid body consumed Listen or reached Incoming")
	}
	transport.ArrivalFrom(networkParty1, networkParty2, packet)
	if len(queued) != 1 || classify() != incomingHeaderReject {
		t.Fatal("pending candidate did not suppress further header bodies")
	}
	transport.ArrivalFrom(networkParty1, networkParty2, packet)
	if len(queued) != 1 {
		t.Fatal("two streams that passed header inspection admitted the same key twice")
	}
	transport.admitted(packet.messageKey(), 3)
	if classify() != incomingHeaderReject || len(transport.state.packetSnapshot()) != 0 {
		t.Fatal("volatile Receive produced a durable acknowledgement")
	}
	frontier = 3
	if got := classify(); got != incomingHeaderDurableDuplicate {
		t.Fatalf("durable key without body = %v, want duplicate acknowledgement", got)
	}
	if len(transport.state.packetSnapshot()) != 0 {
		t.Fatal("header inspection queued an additional standalone ACK")
	}
	transport.receiveDurable(listen.To, frontier)
	if outgoing, ok := transport.state.packet(ackPacketKey(packet.messageKey())); !ok || !outgoing.packet.validACK() || len(outgoing.packet.Body) != 0 {
		t.Fatalf("persisted Receive should produce a bodyless standalone ACK: %+v", outgoing.packet)
	}
}

func TestIncomingHeaderAuthenticatesBeforeUsingDurableKey(t *testing.T) {
	transport := newTransportRuntime(TransportQUIC)
	transport.locals[networkParty2] = &transportLocal{
		id: networkParty2, peers: map[ID]PeerConfig{networkParty1: {Address: "test"}},
	}
	operational := true
	transport.sinks[networkParty2] = transportSink{
		operational: func() error {
			if !operational {
				return fmt.Errorf("stopped")
			}
			return nil
		},
	}
	header := Packet{Kind: PacketMessage, SID: BaseSID, From: networkParty1, To: networkParty2, MID: networkMID}
	transport.received[header.messageKey()] = transportReceipt{receivedAt: 1}
	checkRejected := func(peer, at ID, packet Packet) {
		t.Helper()
		if got := transport.classifyIncomingHeader(peer, at, packet); got != incomingHeaderReject {
			t.Fatalf("header %+v from %s at %s = %v, want rejection", packet, peer, at, got)
		}
	}
	checkRejected("stranger", networkParty2, header)
	checkRejected(networkParty1, networkParty1, header)
	invalid := header
	invalid.SID = "invalid"
	checkRejected(networkParty1, networkParty2, invalid)
	invalid = header
	invalid.Kind = PacketACK
	checkRejected(networkParty1, networkParty2, invalid)
	delete(transport.locals[networkParty2].peers, networkParty1)
	checkRejected(networkParty1, networkParty2, header)
	transport.locals[networkParty2].peers[networkParty1] = PeerConfig{Address: "test"}
	operational = false
	checkRejected(networkParty1, networkParty2, header)
	operational = true
	transport.closed = true
	checkRejected(networkParty1, networkParty2, header)
}
