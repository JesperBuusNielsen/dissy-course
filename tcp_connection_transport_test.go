package dissy

import (
	"encoding/json"
	"fmt"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

type tcpConnectionTransportPair struct {
	party1Config PartyConfig
	party2Config PartyConfig
	party1       *tcpConnectionTransport
	party2       *tcpConnectionTransport
}

func newTCPConnectionTransportPair(t *testing.T) tcpConnectionTransportPair {
	t.Helper()
	listener1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = listener1.Close()
		t.Fatal(err)
	}

	config1 := PartyConfig{
		Me:            networkParty1,
		Transport:     transportTCPTest,
		ListenAddress: listener1.Addr().String(),
		Peers: map[ID]PeerConfig{
			networkParty2: {Address: listener2.Addr().String()},
		},
	}
	config2 := PartyConfig{
		Me:            networkParty2,
		Transport:     transportTCPTest,
		ListenAddress: listener2.Addr().String(),
		Peers: map[ID]PeerConfig{
			networkParty1: {Address: listener1.Addr().String()},
		},
	}
	transport1, err := newTCPConnectionTransport(config1, listener1)
	if err != nil {
		_ = listener2.Close()
		t.Fatal(err)
	}
	transport2, err := newTCPConnectionTransport(config2, listener2)
	if err != nil {
		_ = transport1.Close()
		t.Fatal(err)
	}
	return tcpConnectionTransportPair{
		party1Config: config1,
		party2Config: config2,
		party1:       transport1,
		party2:       transport2,
	}
}

func TestTCPTransportCarriesSequentialJSONPackets(t *testing.T) {
	pair := newTCPConnectionTransportPair(t)
	defer pair.party1.Close()
	defer pair.party2.Close()

	accepted := make(chan PacketConn, 1)
	acceptErrors := make(chan error, 1)
	go func() {
		connection, err := pair.party2.Accept()
		if err != nil {
			acceptErrors <- err
			return
		}
		accepted <- connection
	}()

	sender, err := pair.party1.Connect(networkParty2)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	var receiver PacketConn
	select {
	case receiver = <-accepted:
	case err := <-acceptErrors:
		t.Fatal(err)
	case <-time.After(time.Second):
		t.Fatal("timed out accepting TCP connection")
	}
	defer receiver.Close()

	if got := sender.Peer(); got != networkParty2 {
		t.Fatalf("sender peer = %q, want %q", got, networkParty2)
	}
	if got := receiver.Peer(); got != networkParty1 {
		t.Fatalf("receiver peer = %q, want claimed %q", got, networkParty1)
	}

	packets := []Packet{
		NewMessagePacket(BaseSID, networkParty1, networkParty2, "first", "one\nline"),
		{Kind: PacketACK, SID: BaseSID, From: networkParty1, To: networkParty2, MID: "second"},
	}
	for _, packet := range packets {
		if err := sender.SendPacket(packet); err != nil {
			t.Fatal(err)
		}
	}
	for index, want := range packets {
		got, err := receiver.ReceivePacket()
		if err != nil {
			t.Fatalf("receive packet %d: %v", index, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("packet %d = %+v, want %+v", index, got, want)
		}
	}
}

func TestTCPPacketConnRejectsMalformedAndOversizedFrames(t *testing.T) {
	left, right := net.Pipe()
	connection := newJSONPacketConn(left, networkParty1, nil)
	defer connection.Close()
	defer right.Close()

	go func() {
		_, _ = fmt.Fprintln(right, `{"kind":`)
	}()
	if _, err := connection.ReceivePacket(); err == nil {
		t.Fatal("malformed JSON frame was accepted")
	}

	left2, right2 := net.Pipe()
	connection2 := newJSONPacketConn(left2, networkParty1, nil)
	defer connection2.Close()
	defer right2.Close()
	go func() {
		_, _ = fmt.Fprintln(right2, strings.Repeat("x", maximumJSONFrameSize))
	}()
	if _, err := connection2.ReceivePacket(); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized frame error = %v", err)
	}
}

func TestTCPPacketConnRejectsUnknownFields(t *testing.T) {
	left, right := net.Pipe()
	connection := newJSONPacketConn(left, networkParty1, nil)
	defer connection.Close()
	defer right.Close()

	go func() {
		_ = json.NewEncoder(right).Encode(struct {
			Kind     PacketKind `json:"kind"`
			SID      SID        `json:"sid"`
			From     ID         `json:"from"`
			To       ID         `json:"to"`
			MID      ID         `json:"mid"`
			Surprise bool       `json:"surprise"`
		}{PacketACK, BaseSID, networkParty1, networkParty2, networkMID, true})
	}()
	if _, err := connection.ReceivePacket(); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unknown JSON field error = %v", err)
	}
}

func TestTCPPacketConnRejectsOversizedOutgoingPacket(t *testing.T) {
	left, right := net.Pipe()
	connection := newJSONPacketConn(left, networkParty2, nil)
	defer connection.Close()
	defer right.Close()

	packet := NewMessagePacket(
		BaseSID, networkParty1, networkParty2, networkMID,
		strings.Repeat("x", maximumJSONFrameSize),
	)
	if err := connection.SendPacket(packet); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized outgoing packet error = %v", err)
	}
}

func TestTCPTransportUsesOneArrivalPathAndBindsClaimedSender(t *testing.T) {
	pair := newTCPConnectionTransportPair(t)
	senderWorld := NewTestParties()
	receiverWorld := NewTestParties()

	senderMachine := &networkSender{}
	receiverMachine := &networkReceiver{}
	senderLibrary := NewLibrary()
	senderLibrary.RegisterFactory("base", func() StateMachine { return senderMachine })
	receiverLibrary := NewLibrary()
	receiverLibrary.RegisterFactory("base", func() StateMachine { return receiverMachine })
	if _, err := senderWorld.addConfiguredParty(pair.party1Config, senderLibrary, pair.party1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := receiverWorld.addConfiguredParty(pair.party2Config, receiverLibrary, pair.party2, true); err != nil {
		t.Fatal(err)
	}
	sender := Endpoint{SID: BaseSID, Party: networkParty1}
	receiver := Endpoint{SID: BaseSID, Party: networkParty2}
	if err := senderWorld.StartNetwork(); err != nil {
		t.Fatal(err)
	}
	if err := receiverWorld.StartNetwork(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := senderWorld.CloseNetwork(); err != nil {
			t.Errorf("close sender network: %v", err)
		}
		if err := receiverWorld.CloseNetwork(); err != nil {
			t.Errorf("close receiver network: %v", err)
		}
	}()

	mustNetworkStep(t, receiverWorld, receiver)

	// The internal bare-TCP hello can claim any valid party. ArrivalFrom must
	// still bind every packet's From field to that connection claim. Mutual TLS
	// makes the corresponding identity trustworthy without changing this check.
	receiverWorld.ArrivalFrom("party3", networkParty2,
		NewMessagePacket(BaseSID, networkParty1, networkParty2, networkMID, "forged"))
	if listens := receiverWorld.OpenListens(); len(listens) != 1 || listens[0] != networkMessageKey() {
		t.Fatalf("forged connection identity consumed Listen: %+v", listens)
	}

	mustNetworkStep(t, senderWorld, sender)
	eventually(t, func() bool {
		return len(receiverWorld.party(networkParty2).Receivable()) == 1
	})
	if actorReceivedString(receiverWorld, receiver, networkParty1, networkMID, "hello") {
		t.Fatal("TCP arrival bypassed the Party's Receive scheduling boundary")
	}
	if err := receiverWorld.party(networkParty2).Receive(networkMessageKey()); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		return actorReceivedString(receiverWorld, receiver, networkParty1, networkMID, "hello")
	})

	eventually(t, func() bool {
		acknowledged := senderWorld.Acknowledged()
		return len(acknowledged) == 1 && acknowledged[0] == networkMessageKey()
	})
}

func actorReceivedString(world *TestParties, endpoint Endpoint, from, mid ID, want string) bool {
	for _, event := range world.History(endpoint) {
		if event.Kind == EventReceive && event.From.Party == from && event.MID == mid {
			return decodeBody[string](event.Body) == want
		}
	}
	return false
}

func eventually(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition was not satisfied before timeout")
		}
		time.Sleep(time.Millisecond)
	}
}
