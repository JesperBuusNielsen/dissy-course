package dissy

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	quic "github.com/quic-go/quic-go"
)

type quicConnectionTransportPair struct {
	party1Config PartyConfig
	party2Config PartyConfig
	party1       *QUICConnectionTransport
	party2       *QUICConnectionTransport
	material     testTLSMaterial
}

func newQUICConnectionTransportPair(t *testing.T, configure ...func(*PartyConfig, *PartyConfig, testTLSMaterial)) quicConnectionTransportPair {
	t.Helper()
	material := newTestTLSMaterial(t, networkParty1, networkParty2, "party3")
	first, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	second, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	config := func(me, peer ID, own, remote net.PacketConn) PartyConfig {
		return PartyConfig{
			Me: me, Transport: TransportQUIC, ListenAddress: own.LocalAddr().String(),
			Peers: map[ID]PeerConfig{peer: {Address: remote.LocalAddr().String()}},
			TLS:   &TLSCredentials{Certificate: material.identities[me], TrustedPeers: map[ID]*x509.Certificate{peer: material.leaves[peer]}},
		}
	}
	firstConfig := config(networkParty1, networkParty2, first, second)
	secondConfig := config(networkParty2, networkParty1, second, first)
	for _, modify := range configure {
		modify(&firstConfig, &secondConfig, material)
	}
	party1, err := newQUICConnectionTransport(firstConfig, first)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = party1.Close() })
	party2, err := newQUICConnectionTransport(secondConfig, second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = party2.Close() })
	return quicConnectionTransportPair{firstConfig, secondConfig, party1, party2, material}
}

func connectQUICPair(t *testing.T, pair quicConnectionTransportPair) (*quicPacketConn, *quicPacketConn) {
	t.Helper()
	client, err := pair.party1.Connect(networkParty2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	server, err := pair.party2.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return client.(*quicPacketConn), server.(*quicPacketConn)
}

func TestQUICConnectionAuthenticatesPeersAndCarriesPackets(t *testing.T) {
	pair := newQUICConnectionTransportPair(t)
	client, server := connectQUICPair(t, pair)
	if client.Peer() != networkParty2 || server.Peer() != networkParty1 {
		t.Fatal("incorrect authenticated peers")
	}
	want := NewMessagePacket(BaseSID, networkParty1, networkParty2, networkMID, "hello")
	if err := client.SendPacket(want); err != nil {
		t.Fatal(err)
	}
	got, err := server.ReceivePacket()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("packet = %+v, want %+v", got, want)
	}
	// The same authenticated connection carries traffic in the reverse direction.
	reply := newACKPacket(want)
	if err := server.SendPacket(reply); err != nil {
		t.Fatal(err)
	}
	got, err = client.ReceivePacket()
	if err != nil || !reflect.DeepEqual(got, reply) {
		t.Fatalf("reverse packet = %+v, %v", got, err)
	}
}

func TestQUICConnectionRejectsWrongServerPin(t *testing.T) {
	pair := newQUICConnectionTransportPair(t, func(client, server *PartyConfig, material testTLSMaterial) {
		client.TLS.TrustedPeers[networkParty2] = material.leaves["party3"]
	})
	connection, err := pair.party1.Connect(networkParty2)
	if connection != nil {
		_ = connection.Close()
	}
	if err == nil {
		t.Fatal("QUIC accepted a server with the wrong pinned certificate")
	}
}

func TestQUICConnectionRejectsUnpinnedClient(t *testing.T) {
	pair := newQUICConnectionTransportPair(t, func(client, server *PartyConfig, material testTLSMaterial) {
		server.TLS.TrustedPeers[networkParty1] = material.leaves["party3"]
	})
	connection, err := pair.party1.Connect(networkParty2)
	if err != nil {
		return // The peer can reject the client before Dial returns.
	}
	defer connection.Close()
	// TLS 1.3 can finish the client's handshake before the server reports its
	// client-certificate rejection. That connection must promptly fail too.
	select {
	case <-connection.(*quicPacketConn).conn.Context().Done():
	case <-time.After(2 * time.Second):
		t.Fatal("QUIC connection survived an unpinned client identity")
	}
}

func TestQUICHeaderDoesNotReadBodyAndRejectsOversize(t *testing.T) {
	packet := NewMessagePacket(BaseSID, networkParty1, networkParty2, networkMID, "hello")
	var encoded bytes.Buffer
	if err := writeQUICPacket(&encoded, packet); err != nil {
		t.Fatal(err)
	}
	reader := bytes.NewReader(encoded.Bytes())
	header, length, err := readQUICHeader(reader)
	if err != nil {
		t.Fatal(err)
	}
	if header.Key() != packet.Key() || length != len(packet.Body) || reader.Len() != len(packet.Body) {
		t.Fatalf("header read body: header=%+v length=%d remaining=%d", header, length, reader.Len())
	}
	var invalid [4]byte
	binary.BigEndian.PutUint32(invalid[:], maximumQUICHeaderSize+1)
	if _, _, err := readQUICHeader(bytes.NewReader(invalid[:])); err == nil {
		t.Fatal("oversized header was accepted")
	}
}

type quicWindowReceiver struct {
	Ports
	opened Once
}

func (machine *quicWindowReceiver) Activate(schedule *Schedule) {
	if machine.opened.First() {
		schedule.ListenAs[string](networkParty1, "slow")
		schedule.ListenAs[string](networkParty1, "fast")
	}
}

func serveQUICConnection(t *testing.T, runtime *transportRuntime, server *quicPacketConn) *packetNetworkRuntime {
	t.Helper()
	network := newPacketNetworkRuntime(runtime)
	if !network.registerInbound(server) {
		t.Fatal("failed to register QUIC connection")
	}
	go network.receiveLoop(networkParty2, server)
	t.Cleanup(func() {
		if err := network.close(); err != nil {
			t.Error(err)
		}
	})
	return network
}

func writeQUICHeaderOnly(t *testing.T, stream *quic.Stream, packet Packet) {
	t.Helper()
	var encoded bytes.Buffer
	if err := writeQUICPacket(&encoded, packet); err != nil {
		t.Fatal(err)
	}
	frame := encoded.Bytes()
	size := 4 + int(binary.BigEndian.Uint32(frame[:4]))
	if _, err := stream.Write(frame[:size]); err != nil {
		t.Fatal(err)
	}
}

func TestQUICSlowBodyDoesNotBlockAnotherStreamOrHeaderRejection(t *testing.T) {
	pair := newQUICConnectionTransportPair(t)
	client, server := connectQUICPair(t, pair)
	world := newPacketTestWorld(t)
	receiver := addNetworkParty(t, world, networkParty2, &quicWindowReceiver{})
	mustNetworkStep(t, world, receiver)
	serveQUICConnection(t, world.party(networkParty2).transport.transportRuntime(), server)
	open := func() *quic.Stream {
		stream, err := client.conn.OpenStreamSync(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return stream
	}
	slow := open()
	defer slow.CancelWrite(quicStreamNoReply)
	defer slow.CancelRead(quicStreamNoReply)
	writeQUICHeaderOnly(t, slow, NewMessagePacket(receiver.SID, networkParty1, networkParty2, "slow", "waiting for the body"))
	// An unwanted body is never needed to finish the rejection.
	unwanted := open()
	writeQUICHeaderOnly(t, unwanted, NewMessagePacket(receiver.SID, networkParty1, networkParty2, "unwanted", "never transmitted"))
	_ = unwanted.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := readQUICPacket(unwanted); err != io.EOF {
		t.Fatalf("unwanted header response = %v, want empty FIN", err)
	}
	unwanted.CancelWrite(quicStreamNoReply)
	// A complete message on another stream proceeds while the first body stalls.
	fast := open()
	if err := writeQUICPacket(fast, NewMessagePacket(receiver.SID, networkParty1, networkParty2, "fast", "ready")); err != nil {
		t.Fatal(err)
	}
	if err := fast.Close(); err != nil {
		t.Fatal(err)
	}
	_ = fast.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := readQUICPacket(fast); err != io.EOF {
		t.Fatalf("fresh message response = %v, want empty FIN", err)
	}
	incoming := world.party(networkParty2).Incoming()
	if len(incoming) != 1 || incoming[0].MID != "fast" {
		t.Fatalf("incoming = %+v, want only fast", incoming)
	}
}

func TestQUICDurableDuplicateACKSurvivesStoppedBodyWrite(t *testing.T) {
	pair := newQUICConnectionTransportPair(t)
	client, server := connectQUICPair(t, pair)
	world, sender, receiver, _ := newNetworkWorld(t)
	mustNetworkStep(t, world, sender)
	mustNetworkStep(t, world, receiver)
	arriveAndAdmitClaimed(world, networkParty2, NewMessagePacket(receiver.SID, networkParty1, networkParty2, networkMID, "original"))
	serveQUICConnection(t, world.party(networkParty2).transport.transportRuntime(), server)
	sending := newPacketNetworkRuntime(world.party(networkParty1).transport.transportRuntime())
	duplicate := NewMessagePacket(receiver.SID, networkParty1, networkParty2, networkMID, strings.Repeat("x", 800<<10))
	done := make(chan struct{})
	go func() { sending.sendQUICPacket(client, duplicate); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("sender did not read the ACK after its body was stopped")
	}
	if !sending.transport.state.isAcknowledged(networkMessageKey()) {
		t.Fatal("durable duplicate ACK was not processed")
	}
	if client.conn.Context().Err() != nil {
		t.Fatal("stopping one body closed its connection")
	}
	if countEventKind(world.History(receiver), EventReceive) != 1 {
		t.Fatal("duplicate was admitted twice")
	}
}

func TestQUICRuntimeDurabilityAndACKOverReusedConnection(t *testing.T) {
	pair := newQUICConnectionTransportPair(t)
	worlds := []*TestParties{NewTestParties(withFixtureStorage(t.TempDir())), NewTestParties(withFixtureStorage(t.TempDir()))}
	configs := []PartyConfig{pair.party1Config, pair.party2Config}
	connectors := []ConnectionTransport{pair.party1, pair.party2}
	roots := make([]Endpoint, 2)
	for index, world := range worlds {
		library := NewLibrary()
		if index == 0 {
			library.RegisterFactory("base", func() StateMachine { return &networkSender{} })
		} else {
			library.RegisterFactory("base", func() StateMachine { return &networkReceiver{} })
		}
		if _, err := world.AddConfiguredParty(configs[index], library, connectors[index]); err != nil {
			t.Fatal(err)
		}
		roots[index] = Endpoint{SID: BaseSID, Party: configs[index].Me}
		if err := world.StartNetwork(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := world.CloseNetwork(); err != nil {
				t.Error(err)
			}
		})
	}
	mustNetworkStep(t, worlds[1], roots[1])
	mustNetworkStep(t, worlds[0], roots[0])
	if _, err := worlds[0].Snapshot(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return len(worlds[1].party(networkParty2).Receivable()) == 1 })
	if len(worlds[0].Acknowledged()) != 0 {
		t.Fatal("pending message was acknowledged")
	}
	if err := worlds[1].party(networkParty2).Receive(networkMessageKey()); err != nil {
		t.Fatal(err)
	}
	if len(worlds[0].Acknowledged()) != 0 {
		t.Fatal("volatile Receive was acknowledged")
	}
	if _, err := worlds[1].Snapshot(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return len(worlds[0].Acknowledged()) == 1 })
	first := worlds[0].party(networkParty1).transport.transportRuntime().packetLoop
	second := worlds[1].party(networkParty2).transport.transportRuntime().packetLoop
	first.mu.Lock()
	firstCount := len(first.inbound)
	first.mu.Unlock()
	second.mu.Lock()
	secondCount := len(second.inbound)
	second.mu.Unlock()
	if firstCount != 1 || secondCount != 1 {
		t.Fatalf("ACK opened a second connection: endpoints have %d and %d", firstCount, secondCount)
	}
}

func TestQUICCloseCancelsHandshakeAndBlockedStreams(t *testing.T) {
	t.Run("handshake", func(t *testing.T) {
		pair := newQUICConnectionTransportPair(t)
		if err := pair.party2.Close(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := pair.party1.Connect(networkParty2); done <- err }()
		if err := pair.party1.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("dial succeeded after endpoint shutdown")
			}
		case <-time.After(time.Second):
			t.Fatal("shutdown did not cancel handshake")
		}
	})
	t.Run("blocked stream", func(t *testing.T) {
		pair := newQUICConnectionTransportPair(t)
		client, server := connectQUICPair(t, pair)
		world := newPacketTestWorld(t)
		root := addNetworkParty(t, world, networkParty2, &quicWindowReceiver{})
		mustNetworkStep(t, world, root)
		network := serveQUICConnection(t, world.party(networkParty2).transport.transportRuntime(), server)
		stream, err := client.conn.OpenStreamSync(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		writeQUICHeaderOnly(t, stream, NewMessagePacket(root.SID, networkParty1, networkParty2, "slow", "body never follows"))
		done := make(chan error, 1)
		go func() { done <- network.close() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("network shutdown left a blocked body reader")
		}
	})
}

func TestPacketNetworkReadyRotationIncludesFreshMessages(t *testing.T) {
	world, sender, _, _ := newNetworkWorld(t)
	mustNetworkStep(t, world, sender)
	runtime := world.party(networkParty1).transport.transportRuntime()
	network := newPacketNetworkRuntime(runtime)
	state := runtime.state
	state.mu.Lock()
	clear(state.packets)
	for index := 0; index < 40; index++ {
		packet := NewMessagePacket(sender.SID, networkParty1, networkParty2, ID(fmt.Sprintf("retry%02d", index)), "retry")
		state.packets[packet.Key()] = outgoingPacket{packet: packet, attempts: 100, nextAttempt: time.Unix(1, 0)}
	}
	fresh := NewMessagePacket(sender.SID, networkParty1, networkParty2, "zzfresh", "fresh")
	state.packets[fresh.Key()] = outgoingPacket{packet: fresh}
	state.mu.Unlock()
	for range 41 {
		key, wait, pending := network.nextPacket(networkParty1, networkParty2)
		if !pending || wait != 0 {
			t.Fatal("ready packets were not selectable")
		}
		if key == fresh.Key() {
			return
		}
		// Keep every old retry overdue, simulating sustained retry load.
	}
	t.Fatal("overdue retries starved a never-attempted message")
}

func TestPacketNetworkReservesACKCapacityWhenDataBudgetIsFull(t *testing.T) {
	world, sender, _, _ := newNetworkWorld(t)
	mustNetworkStep(t, world, sender)
	runtime := world.party(networkParty1).transport.transportRuntime()
	network := newPacketNetworkRuntime(runtime)
	for index := range maximumPeerDataAttempts {
		packet := NewMessagePacket(sender.SID, networkParty1, networkParty2, ID(fmt.Sprintf("active%d", index)), "waiting")
		network.active[packet.Key()] = struct{}{}
	}
	toAcknowledge := NewMessagePacket(sender.SID, networkParty2, networkParty1, "reverse", "received")
	runtime.state.queueACK(toAcknowledge.messageKey(), 0)
	key, wait, pending := network.nextPacket(networkParty1, networkParty2)
	if !pending || wait != 0 || key != newACKPacket(toAcknowledge).Key() {
		t.Fatalf("full data budget selected %s after %s, pending=%v; want immediate ACK", key, wait, pending)
	}
}
