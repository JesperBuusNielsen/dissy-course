package dissy

import (
	"context"
	"testing"
	"time"
)

func TestTransportRetireSubtreeKeepsPeerCandidatesAndOtherSessions(t *testing.T) {
	transport := newTransportRuntime(TransportInMemory)
	queued := map[ID]map[MessageKey]transportIngress{}
	for _, id := range []ID{networkParty1, networkParty2} {
		queued[id] = make(map[MessageKey]transportIngress)
		if err := transport.attachParty(id, transportSink{
			queue: func(ingress transportIngress) bool {
				queued[id][ingress.message.messageKey()] = ingress
				return true
			},
			cancel: func(key MessageKey) { delete(queued[id], key) },
		}); err != nil {
			t.Fatal(err)
		}
	}
	root := Endpoint{SID: BaseSID.Child("child"), Party: networkParty1}
	child := root.SID.Child("grandchild")
	sibling := BaseSID.Child("childish")
	var messages []Packet
	for _, sid := range []SID{root.SID, child, sibling} {
		for _, from := range []ID{networkParty1, networkParty2} {
			to := networkParty1
			if from == networkParty1 {
				to = networkParty2
			}
			packet := NewMessagePacket(sid, from, to, "m", "body")
			messages = append(messages, packet)
			listen := packet.event(nil)
			listen.Kind = EventListen
			if err := transport.publishBatch(listen.To, []transportEffect{{event: listen, codec: codecFor[string]()}}); err != nil {
				t.Fatal(err)
			}
			if err := transport.publishBatch(packet.event(nil).From, []transportEffect{{event: packet.event(packet.Body)}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	transport.retireSubtree(root)
	transport.retireSubtree(root) // Repeated parent retirement is harmless.
	if len(queued[networkParty1]) != 1 || len(queued[networkParty2]) != 3 {
		t.Fatalf("pending ingress after retirement: P1=%d P2=%d", len(queued[networkParty1]), len(queued[networkParty2]))
	}
	for _, packet := range messages {
		_, outgoing := transport.inMemorySends[packet.messageKey()]
		wantOutgoing := packet.From != root.Party || packet.SID == sibling
		if outgoing != wantOutgoing {
			t.Fatalf("outgoing %s = %v, want %v", packet.Key(), outgoing, wantOutgoing)
		}
		if packet.From == root.Party && packet.SID != sibling {
			// A peer can still admit a candidate handed off before retirement.
			transport.admitted(packet.messageKey(), 1)
			if _, received := transport.received[packet.messageKey()]; !received {
				t.Fatal("retiring sender retracted peer Receive")
			}
		}
	}
	late := NewMessagePacket(child, networkParty1, networkParty2, "late", "body")
	if err := transport.publishBatch(late.event(nil).From, []transportEffect{{event: late.event(late.Body)}}); err != nil {
		t.Fatal(err)
	}
	if _, exists := transport.inMemorySends[late.messageKey()]; exists {
		t.Fatal("finishing retired activation recreated Send")
	}
}

func TestTransportRetireDropsDuplicateACKAndLateCallbacks(t *testing.T) {
	transport := newTransportRuntime(TransportQUIC)
	transport.locals[networkParty2] = &transportLocal{
		id: networkParty2, peers: map[ID]PeerConfig{networkParty1: {Address: "test"}},
	}
	transport.sinks[networkParty2] = transportSink{queue: func(transportIngress) bool { return true }}
	root := Endpoint{SID: BaseSID.Child("child"), Party: networkParty2}
	packet := NewMessagePacket(root.SID.Child("inner"), networkParty1, networkParty2, "m", "body")
	listen := packet.event(nil)
	listen.Kind = EventListen
	if err := transport.publishBatch(listen.To, []transportEffect{{event: listen, codec: codecFor[string]()}}); err != nil {
		t.Fatal(err)
	}
	transport.ArrivalFrom(packet.From, packet.To, packet)
	transport.admitted(packet.messageKey(), 1)
	if got := transport.classifyIncomingHeader(packet.From, packet.To, packet); got != incomingHeaderDurableDuplicate {
		t.Fatalf("before retirement header = %v", got)
	}
	transport.retireSubtree(root)
	transport.receiveDurable(listen.To, 100)
	transport.ArrivalFrom(packet.From, packet.To, packet)
	transport.state.queueACK(packet.messageKey(), 1) // A callback admitted before retirement.
	if got := transport.classifyIncomingHeader(packet.From, packet.To, packet); got != incomingHeaderReject {
		t.Fatalf("retired duplicate header = %v", got)
	}
	if len(transport.received) != 0 || len(transport.pending) != 0 || len(transport.state.packetSnapshot()) != 0 {
		t.Fatal("retired receiver retained or recreated receipt/ACK state")
	}
	outgoing := NewMessagePacket(packet.SID, networkParty2, networkParty1, "out", "body")
	transport.state.publish(TransportQUIC, []transportSend{{event: outgoing.event(outgoing.Body)}})
	transport.state.acknowledge(outgoing.messageKey())
	if len(transport.state.packetSnapshot()) != 0 || len(transport.state.acknowledgedKeys()) != 0 {
		t.Fatal("late callback reinstated retired sending state")
	}
}

func TestTransportRetireAllowsAlreadyAdmittedReceiveToFinish(t *testing.T) {
	transport := newTransportRuntime(TransportQUIC)
	transport.locals[networkParty2] = &transportLocal{
		id: networkParty2, peers: map[ID]PeerConfig{networkParty1: {Address: "test"}},
	}
	durable := false
	var failure error
	transport.sinks[networkParty2] = transportSink{
		queue:   func(transportIngress) bool { return true },
		durable: func(Endpoint, int) bool { return durable },
		fail:    func(err error) { failure = err },
	}
	packet := NewMessagePacket(BaseSID.Child("child"), networkParty1, networkParty2, "m", "body")
	listen := packet.event(nil)
	listen.Kind = EventListen
	if err := transport.publishBatch(listen.To, []transportEffect{{event: listen, codec: codecFor[string]()}}); err != nil {
		t.Fatal(err)
	}
	transport.ArrivalFrom(packet.From, packet.To, packet)
	// Party has taken the candidate. Volatile ancestor retirement withdraws
	// listens before that Receive's journal completion reaches Transport.
	transport.cancelActor(listen.To)
	transport.admitted(packet.messageKey(), 3)
	if failure != nil || len(transport.received) != 1 {
		t.Fatalf("finishing admission after cancellation: failure=%v receipts=%d", failure, len(transport.received))
	}
	durable = true // The Receive can persist before its ancestor's Retire.
	transport.receiveDurable(listen.To, 3)
	if _, queued := transport.state.packet(newACKPacket(packet).Key()); !queued {
		t.Fatal("completed Receive lost its ACK obligation before durable retirement")
	}
	transport.retireSubtree(listen.To)
	if len(transport.state.packetSnapshot()) != 0 || len(transport.received) != 0 {
		t.Fatal("durable retirement retained the completed Receive's ACK service")
	}
}

func TestTransportRetireRecoveryGatePrecedesOutgoingImport(t *testing.T) {
	transport := newTransportRuntime(TransportInMemory)
	for _, id := range []ID{networkParty1, networkParty2} {
		transport.sinks[id] = transportSink{queue: func(transportIngress) bool { return true }}
	}
	root := Endpoint{SID: BaseSID.Child("child"), Party: networkParty1}
	retired := NewMessagePacket(root.SID.Child("inner"), networkParty1, networkParty2, "m", "retired")
	live := NewMessagePacket(BaseSID.Child("sibling"), networkParty1, networkParty2, "m", "live")
	sends := []transportSend{{event: retired.event(retired.Body)}, {event: live.event(live.Body)}}
	transport.retireSubtree(root)
	if err := transport.restoreOutgoing(networkParty1, sends, nil); err != nil {
		t.Fatal(err)
	}
	if got := transport.outgoingEvents(networkParty1); len(got) != 1 || got[0].From.SID != live.SID {
		t.Fatalf("restored outgoing = %+v", got)
	}
	// Retired actor logs are retained but may not reinstall Listen/ACK state.
	actors := map[Endpoint]*actorRuntime{
		root: {everSent: map[MessageKey]struct{}{retired.messageKey(): {}}},
	}
	if err := transport.restoreParty(networkParty1, actors, newTransportState()); err != nil {
		t.Fatal(err)
	}
	transport.crashParty(networkParty1)
	if err := transport.restoreOutgoing(networkParty1, sends, nil); err != nil {
		t.Fatal(err)
	}
	if len(transport.outgoingEvents(networkParty1)) != 2 {
		t.Fatal("crash did not clear previous incarnation's retirement gate")
	}
}

func TestTransportRetireCancelsQUICAttemptWithoutClosingConnection(t *testing.T) {
	pair := newQUICConnectionTransportPair(t)
	client, server := connectQUICPair(t, pair)
	transport := newTransportRuntime(TransportQUIC)
	transport.networkStarted = true
	transport.sinks[networkParty1] = transportSink{durable: func(Endpoint, int) bool { return true }}
	network := newPacketNetworkRuntime(transport)
	transport.network, transport.packetLoop = network, network
	network.connections[connectionKey{from: networkParty1, to: networkParty2}] = &outboundPacketConn{conn: client}
	packet := NewMessagePacket(BaseSID.Child("retired"), networkParty1, networkParty2, "m", "body")
	transport.state.publish(TransportQUIC, []transportSend{{event: packet.event(packet.Body)}})
	network.startAttempt(packet.Key())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream, err := server.conn.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readQUICPacket(stream); err != nil {
		t.Fatal(err)
	}
	// The receiver withholds its reply and FIN. Retirement must end that wait.
	transport.retireSubtree(packet.event(nil).From)
	network.startAttempt(packet.Key()) // A dispatcher may have selected it before retirement.
	finished := make(chan struct{})
	go func() { network.wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("retired QUIC attempt remained blocked")
	}
	if err := client.conn.Context().Err(); err != nil {
		t.Fatalf("retirement closed shared connection: %v", err)
	}
	other := NewMessagePacket(BaseSID.Child("live"), networkParty1, networkParty2, "m", "other")
	if err := client.SendPacket(other); err != nil {
		t.Fatal(err)
	}
	got, err := server.ReceivePacket()
	if err != nil || got.Key() != other.Key() {
		t.Fatalf("unrelated session on reused connection = %+v, %v", got, err)
	}
}
