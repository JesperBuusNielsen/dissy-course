package dissy

import (
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"
)

type scriptedConnector struct {
	mu          sync.Mutex
	connections []PacketConn
	connects    int
}

func (transport *scriptedConnector) Connect(ID) (PacketConn, error) {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	if transport.connects >= len(transport.connections) {
		return nil, fmt.Errorf("no scripted connection")
	}
	connection := transport.connections[transport.connects]
	transport.connects++
	return connection, nil
}

func (*scriptedConnector) Accept() (PacketConn, error) {
	return nil, fmt.Errorf("scripted transport cannot accept")
}

func (*scriptedConnector) Close() error { return nil }

type recordingPacketConn struct {
	peer    ID
	fail    bool
	closed  bool
	packets []Packet
}

func (connection *recordingPacketConn) Peer() ID { return connection.peer }

func (connection *recordingPacketConn) SendPacket(packet Packet) error {
	if connection.fail {
		return fmt.Errorf("scripted write failure")
	}
	connection.packets = append(connection.packets, packet)
	return nil
}

func (*recordingPacketConn) ReceivePacket() (Packet, error) {
	return Packet{}, fmt.Errorf("recording connection cannot receive")
}

func (connection *recordingPacketConn) Close() error {
	connection.closed = true
	return nil
}

func TestPacketNetworkRuntimeReconnectsAfterWriteFailureAndThenReusesConnection(t *testing.T) {
	failed := &recordingPacketConn{peer: networkParty2, fail: true}
	working := &recordingPacketConn{peer: networkParty2}
	transport := &scriptedConnector{connections: []PacketConn{failed, working}}
	world := NewTestParties()
	library := idleTestLibrary()
	config := PartyConfig{Me: networkParty1, Transport: transportTCPTest, ListenAddress: "test"}
	if _, err := world.addConfiguredParty(config, library, transport, true); err != nil {
		t.Fatal(err)
	}
	network := newPacketNetworkRuntime(world.party(networkParty1).transport.transportRuntime())

	first := NewMessagePacket(BaseSID, networkParty1, networkParty2, "first", "one")
	second := NewMessagePacket(BaseSID, networkParty1, networkParty2, "second", "two")
	third := NewMessagePacket(BaseSID, networkParty1, networkParty2, "third", "three")
	network.send(first)
	network.send(second)
	network.send(third)

	if transport.connects != 2 {
		t.Fatalf("connection attempts = %d, want 2", transport.connects)
	}
	if !reflect.DeepEqual(working.packets, []Packet{second, third}) {
		t.Fatalf("reused connection packets = %+v, want second and third", working.packets)
	}
}

func TestPacketNetworkRuntimeRejectsConnectionForWrongPeer(t *testing.T) {
	wrong := &recordingPacketConn{peer: "party3"}
	transport := &scriptedConnector{connections: []PacketConn{wrong}}
	world := NewTestParties()
	library := idleTestLibrary()
	config := PartyConfig{Me: networkParty1, Transport: transportTCPTest, ListenAddress: "test"}
	if _, err := world.addConfiguredParty(config, library, transport, true); err != nil {
		t.Fatal(err)
	}
	network := newPacketNetworkRuntime(world.party(networkParty1).transport.transportRuntime())

	network.send(NewMessagePacket(BaseSID, networkParty1, networkParty2, networkMID, "hello"))
	if !wrong.closed {
		t.Fatal("connection carrying the wrong peer identity was not closed")
	}
	if len(wrong.packets) != 0 {
		t.Fatalf("packet was written to wrong peer: %+v", wrong.packets)
	}
}

func TestRejectedTransportConfigurationDoesNotClaimLibrary(t *testing.T) {
	world := NewTestParties()
	if err := world.AddParty(networkParty1, idleTestLibrary()); err != nil {
		t.Fatal(err)
	}

	library := idleTestLibrary()
	config := PartyConfig{
		Me:            networkParty2,
		Transport:     transportTCPTest,
		ListenAddress: "test",
	}
	if _, err := world.AddConfiguredParty(config, library, inertTestTransport{}); err == nil {
		t.Fatal("public party configuration accepted the internal TCP-test mode")
	}
	if err := world.AddParty("party3", library); err != nil {
		t.Fatalf("rejected transport configuration consumed its Library: %v", err)
	}
}

func TestPublicPartyConfigurationRejectsInternalTCPFixtureMode(t *testing.T) {
	world := NewTestParties()
	config := PartyConfig{
		Me:            networkParty1,
		Transport:     TransportMode("tcp-test"),
		ListenAddress: "test",
	}
	if _, err := world.AddConfiguredParty(config, idleTestLibrary(), inertTestTransport{}); err == nil {
		t.Fatal("public party configuration accepted the internal TCP fixture mode")
	}
}

func TestPartyTransportModeDoesNotConstrainOtherLocalParties(t *testing.T) {
	world := NewTestParties()
	if err := world.AddParty(networkParty1, idleTestLibrary()); err != nil {
		t.Fatal(err)
	}
	config := PartyConfig{
		Me: networkParty2, Transport: transportTCPTest, ListenAddress: "test",
	}
	party, err := world.addConfiguredParty(config, idleTestLibrary(), inertTestTransport{}, true)
	if err != nil {
		t.Fatalf("independent local transport configuration: %v", err)
	}
	if party.transport == world.party(networkParty1).transport {
		t.Fatal("differently configured Parties unexpectedly share one transport")
	}
}

func TestTransportSenderStopsWithImmediatelyDuePacket(t *testing.T) {
	world := NewTestParties()
	library := NewLibrary()
	machine := &networkSender{}
	library.RegisterFactory("base", func() StateMachine { return machine })
	config := PartyConfig{
		Me:            networkParty1,
		Transport:     transportTCPTest,
		ListenAddress: "test",
		Peers:         map[ID]PeerConfig{networkParty2: {Address: "test"}},
	}
	party, err := world.addConfiguredParty(config, library, inertTestTransport{}, true)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := Endpoint{SID: BaseSID, Party: networkParty1}
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}

	runtime := party.transport.transportRuntime()
	network := newPacketNetworkRuntime(runtime)
	close(network.closed)
	network.wg.Add(1)
	go network.sendLoop(runtime.locals[party.Me()], networkParty2)

	done := make(chan struct{})
	go func() {
		network.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("sender loop ignored shutdown while a packet was immediately due")
	}
}

func TestPacketNetworkRuntimeRejectsInboundRegistrationAfterClose(t *testing.T) {
	connection := &recordingPacketConn{peer: networkParty1}
	network := &packetNetworkRuntime{
		inbound: make(map[PacketConn]struct{}),
		closed:  make(chan struct{}),
	}
	close(network.closed)

	if network.registerInbound(connection) {
		t.Fatal("closed network registered a new inbound receive loop")
	}
	if len(network.inbound) != 0 {
		t.Fatalf("closed network retained inbound connections: %+v", network.inbound)
	}

	done := make(chan struct{})
	go func() {
		network.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("rejected inbound registration changed the WaitGroup")
	}
}

func TestPacketNetworkRuntimeRejectsInitialRegistrationAfterClose(t *testing.T) {
	connector := &scriptedConnector{}
	network := newPacketNetworkRuntime(newTransportRuntime(transportTCPTest))
	if err := network.close(); err != nil {
		t.Fatal(err)
	}
	local := &transportLocal{
		id: networkParty1,
		peers: map[ID]PeerConfig{
			networkParty2: {Address: "test"},
		},
		connector: connector,
		sendWake: map[ID]chan struct{}{
			networkParty2: make(chan struct{}, 1),
		},
	}
	if network.start([]*transportLocal{local}) {
		t.Fatal("closed packet network registered initial loops")
	}

	done := make(chan struct{})
	go func() {
		network.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("rejected initial registration changed the WaitGroup")
	}
}
