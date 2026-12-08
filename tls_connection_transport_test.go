package dissy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/JesperBuusNielsen/dissy-course/minica"
)

type testTLSMaterial struct {
	ca         *x509.Certificate
	identities map[ID]tls.Certificate
	leaves     map[ID]*x509.Certificate
}

func newTestTLSMaterial(t *testing.T, parties ...ID) testTLSMaterial {
	t.Helper()
	ca, err := minica.New()
	if err != nil {
		t.Fatal(err)
	}
	material := testTLSMaterial{
		ca:         ca.Certificate,
		identities: make(map[ID]tls.Certificate, len(parties)),
		leaves:     make(map[ID]*x509.Certificate, len(parties)),
	}
	for _, party := range parties {
		key, err := minica.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := ca.Issue(string(party), &key.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		material.identities[party] = tls.Certificate{
			Certificate: [][]byte{leaf.Raw, ca.Certificate.Raw},
			PrivateKey:  key,
			Leaf:        leaf,
		}
		material.leaves[party] = leaf
	}
	return material
}

type tlsConnectionTransportPair struct {
	party1Config PartyConfig
	party2Config PartyConfig
	party1       *tlsTestConnectionTransport
	party2       *tlsTestConnectionTransport
	material     testTLSMaterial
}

func newTLSConnectionTransportPair(t *testing.T) tlsConnectionTransportPair {
	t.Helper()
	material := newTestTLSMaterial(t, networkParty1, networkParty2, "party3")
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
		Transport:     TransportQUIC,
		ListenAddress: listener1.Addr().String(),
		Peers: map[ID]PeerConfig{
			networkParty2: {Address: listener2.Addr().String()},
		},
		TLS: &TLSCredentials{
			Certificate: material.identities[networkParty1],
			TrustedPeers: map[ID]*x509.Certificate{
				networkParty2: material.leaves[networkParty2],
			},
		},
	}
	config2 := PartyConfig{
		Me:            networkParty2,
		Transport:     TransportQUIC,
		ListenAddress: listener2.Addr().String(),
		Peers: map[ID]PeerConfig{
			networkParty1: {Address: listener1.Addr().String()},
		},
		TLS: &TLSCredentials{
			Certificate: material.identities[networkParty2],
			TrustedPeers: map[ID]*x509.Certificate{
				networkParty1: material.leaves[networkParty1],
			},
		},
	}
	transport1, err := newTLSConnectionTransport(config1, listener1)
	if err != nil {
		_ = listener2.Close()
		t.Fatal(err)
	}
	transport2, err := newTLSConnectionTransport(config2, listener2)
	if err != nil {
		_ = transport1.Close()
		t.Fatal(err)
	}
	return tlsConnectionTransportPair{config1, config2, transport1, transport2, material}
}

func TestPartyConfigCloneOwnsPinnedCertificateData(t *testing.T) {
	pair := newTLSConnectionTransportPair(t)
	defer pair.party1.Close()
	defer pair.party2.Close()

	cloned, err := clonePartyConfig(pair.party1Config)
	if err != nil {
		t.Fatal(err)
	}
	original := pair.party1Config.TLS.TrustedPeers[networkParty2]
	pinned := cloned.TLS.TrustedPeers[networkParty2]
	if pinned == original {
		t.Fatal("PartyConfig clone retained caller-owned certificate pointer")
	}
	want := pinned.Raw[0]
	original.Raw[0] ^= 0xff
	if pinned.Raw[0] != want {
		t.Fatal("mutating caller certificate data changed cloned TLS pin")
	}
}

func TestTransportChecksConnectorIdentityAndOwnership(t *testing.T) {
	pair := newTLSConnectionTransportPair(t)
	defer pair.party1.Close()
	defer pair.party2.Close()

	wrongIdentity := NewTestParties()
	if _, err := wrongIdentity.AddConfiguredParty(pair.party2Config, idleTestLibrary(), pair.party1); err == nil {
		t.Fatal("World attached a TLS transport under the wrong party identity")
	}

	owner := NewTestParties()
	if _, err := owner.AddConfiguredParty(pair.party1Config, idleTestLibrary(), pair.party1); err != nil {
		t.Fatalf("World rejected the TLS transport's configured owner: %v", err)
	}
	reuse := NewTestParties()
	if _, err := reuse.AddConfiguredParty(pair.party1Config, idleTestLibrary(), pair.party1); err == nil {
		t.Fatal("World attached one TLS transport to two live parties")
	}
}

func TestTLSConnectionTransportAuthenticatesPeersAndCarriesJSONPackets(t *testing.T) {
	pair := newTLSConnectionTransportPair(t)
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
		t.Fatal("timed out accepting TLS connection")
	}
	defer receiver.Close()
	if sender.Peer() != networkParty2 || receiver.Peer() != networkParty1 {
		t.Fatalf("authenticated peers = %q and %q", sender.Peer(), receiver.Peer())
	}

	want := NewMessagePacket(BaseSID, networkParty1, networkParty2, networkMID, "secret\nmessage")
	if err := sender.SendPacket(want); err != nil {
		t.Fatal(err)
	}
	got, err := receiver.ReceivePacket()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("TLS packet = %+v, want %+v", got, want)
	}
}

func TestTLSConnectionTransportRejectsUnpinnedClient(t *testing.T) {
	pair := newTLSConnectionTransportPair(t)
	defer pair.party1.Close()
	defer pair.party2.Close()

	config3 := PartyConfig{
		Me:            "party3",
		Transport:     TransportQUIC,
		ListenAddress: "127.0.0.1:0",
		Peers: map[ID]PeerConfig{
			networkParty2: {Address: pair.party2.Address()},
		},
		TLS: &TLSCredentials{
			Certificate: pair.material.identities["party3"],
			TrustedPeers: map[ID]*x509.Certificate{
				networkParty2: pair.material.leaves[networkParty2],
			},
		},
	}
	party3, err := newTLSTestConnectionTransport(config3)
	if err != nil {
		t.Fatal(err)
	}
	defer party3.Close()

	acceptErrors := make(chan error, 1)
	go func() {
		connection, err := pair.party2.Accept()
		if connection != nil {
			_ = connection.Close()
		}
		acceptErrors <- err
	}()
	// With TLS 1.3 the client can finish its local side of the handshake before
	// it observes the server's certificate-rejection alert. The authoritative
	// assertion is therefore that the receiver never accepts the connection.
	if connection, err := party3.Connect(networkParty2); err == nil {
		_ = connection.Close()
	}
	select {
	case err := <-acceptErrors:
		if err == nil {
			t.Fatal("TLS server accepted an unpinned client certificate")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for TLS server to reject client")
	}
}

func TestTLSConnectionTransportRejectsServerThatDoesNotMatchIntendedPeer(t *testing.T) {
	pair := newTLSConnectionTransportPair(t)
	defer pair.party1.Close()
	defer pair.party2.Close()

	config := pair.party1Config
	config.ListenAddress = "127.0.0.1:0"
	config.TLS = &TLSCredentials{
		Certificate: pair.material.identities[networkParty1],
		TrustedPeers: map[ID]*x509.Certificate{
			// The address belongs to party2, but this deliberately wrong trust
			// map says that party2 must present party3's exact certificate.
			networkParty2: pair.material.leaves["party3"],
		},
	}
	client, err := newTLSTestConnectionTransport(config)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	acceptDone := make(chan struct{})
	go func() {
		connection, _ := pair.party2.Accept()
		if connection != nil {
			_ = connection.Close()
		}
		close(acceptDone)
	}()
	if connection, err := client.Connect(networkParty2); err == nil {
		_ = connection.Close()
		t.Fatal("TLS client accepted a certificate not pinned to its intended peer")
	}
	select {
	case <-acceptDone:
	case <-time.After(time.Second):
		t.Fatal("TLS server did not finish the rejected handshake")
	}
}

func TestTLSTransportRequiresPersistenceBeforeStart(t *testing.T) {
	pair := newTLSConnectionTransportPair(t)
	defer pair.party1.Close()
	defer pair.party2.Close()

	world := NewTestParties()
	if _, err := world.AddConfiguredParty(pair.party1Config, idleTestLibrary(), pair.party1); err != nil {
		t.Fatal(err)
	}
	if err := world.StartNetwork(); err == nil {
		t.Fatal("TLS networking started without snapshot storage")
	}
}

func TestTLSUsesExistingReliabilityAndIngressLayers(t *testing.T) {
	pair := newTLSConnectionTransportPair(t)
	senderWorld := NewTestParties(withFixtureStorage(t.TempDir()))
	receiverWorld := NewTestParties(withFixtureStorage(t.TempDir()))
	senderMachine := &networkSender{}
	receiverMachine := &networkReceiver{}
	senderLibrary := NewLibrary()
	receiverLibrary := NewLibrary()
	senderLibrary.RegisterFactory("base", func() StateMachine { return senderMachine })
	receiverLibrary.RegisterFactory("base", func() StateMachine { return receiverMachine })
	if _, err := senderWorld.AddConfiguredParty(pair.party1Config, senderLibrary, pair.party1); err != nil {
		t.Fatal(err)
	}
	if _, err := receiverWorld.AddConfiguredParty(pair.party2Config, receiverLibrary, pair.party2); err != nil {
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
	defer senderWorld.CloseNetwork()
	defer receiverWorld.CloseNetwork()

	mustNetworkStep(t, receiverWorld, receiver)
	mustNetworkStep(t, senderWorld, sender)
	if _, err := senderWorld.Snapshot(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		return len(receiverWorld.party(networkParty2).Receivable()) == 1
	})
	if actorReceivedString(receiverWorld, receiver, networkParty1, networkMID, "hello") {
		t.Fatal("TLS arrival bypassed the Party's Receive scheduling boundary")
	}
	if acknowledged := senderWorld.Acknowledged(); len(acknowledged) != 0 {
		t.Fatalf("pending but unadmitted TLS message was ACKed: %+v", acknowledged)
	}
	if err := receiverWorld.party(networkParty2).Receive(networkMessageKey()); err != nil {
		t.Fatal(err)
	}
	if acknowledged := senderWorld.Acknowledged(); len(acknowledged) != 0 {
		t.Fatalf("unpersisted Receive was ACKed: %+v", acknowledged)
	}
	if _, err := receiverWorld.Snapshot(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		return actorReceivedString(receiverWorld, receiver, networkParty1, networkMID, "hello")
	})
	eventually(t, func() bool {
		return reflect.DeepEqual(senderWorld.Acknowledged(), []MessageKey{networkMessageKey()})
	})
}

func TestStandaloneTLSSchedulersDriveReceiveAndSnapshot(t *testing.T) {
	pair := newTLSConnectionTransportPair(t)
	defer pair.party1.Close()
	defer pair.party2.Close()
	configurations := []PartyConfig{pair.party1Config, pair.party2Config}
	connectors := []ConnectionTransport{pair.party1, pair.party2}
	parties := make([]*Party, 0, 2)
	schedulers := make([]*Scheduler, 0, 2)
	for index, config := range configurations {
		library := NewLibrary()
		factory := func() StateMachine { return &networkSender{} }
		if index == 1 {
			factory = func() StateMachine { return &networkReceiver{} }
		}
		library.RegisterFactory("base", factory)
		party := NewParty(config.Me, library)

		transport, err := newConfiguredTransport(config, connectors[index], time.Now)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = transport.Close() })
		party.SetTransport(transport)
		persist, err := NewPersist(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := party.SetPersist(persist); err != nil {
			t.Fatal(err)
		}
		scheduler := NewScheduler()
		party.SetScheduler(scheduler)

		if err := transport.Start(); err != nil {
			t.Fatal(err)
		}
		parties = append(parties, party)
		schedulers = append(schedulers, scheduler)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, len(schedulers))
	for _, scheduler := range schedulers {
		go func() { done <- scheduler.Run(ctx) }()
	}
	eventually(t, func() bool {
		received := false
		for _, event := range parties[1].History(BaseSID) {
			if event.Kind == EventReceive && decodeBody[string](event.Body) == "hello" {
				received = true
			}
		}
		acked := parties[0].transport.transportRuntime().state.acknowledgedKeys()
		return received && len(acked) == 1 && acked[0] == networkMessageKey() && !parties[0].persist.Dirty()
	})
	cancel()
	for range schedulers {
		awaitSchedulerCancellation(t, done)
	}
}
