package dissy

import (
	"crypto/x509"
	"net"
	"reflect"
	"testing"
	"time"
)

// Use standalone Parties with real UDP sockets and independent Persist owners.
// New sockets on recovery also exercise migration to new network addresses.
func newQUICRecoveryParties(t *testing.T, directories [2]string, material testTLSMaterial) ([2]*Party, [2]Transport) {
	t.Helper()
	var sockets [2]net.PacketConn
	for i := range sockets {
		socket, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		sockets[i] = socket
		t.Cleanup(func() { _ = socket.Close() })
	}
	ids := [2]ID{networkParty1, networkParty2}
	var parties [2]*Party
	var transports [2]Transport
	for i, me := range ids {
		peer := ids[1-i]
		config := PartyConfig{
			Me: me, Transport: TransportQUIC, ListenAddress: sockets[i].LocalAddr().String(),
			Peers: map[ID]PeerConfig{peer: {Address: sockets[1-i].LocalAddr().String()}},
			TLS: &TLSCredentials{
				Certificate:  material.identities[me],
				TrustedPeers: map[ID]*x509.Certificate{peer: material.leaves[peer]},
			},
		}
		connector, err := newQUICConnectionTransport(config, sockets[i])
		if err != nil {
			t.Fatal(err)
		}
		transport, err := newConfiguredTransport(config, connector, time.Now)
		if err != nil {
			_ = connector.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = transport.Close() })
		library := NewLibrary()
		if i == 0 {
			library.Register[networkSender]("base")
		} else {
			library.Register[networkReceiver]("base")
		}
		party := NewParty(me, library)
		party.SetTransport(transport)
		persist, err := NewPersist(directories[i])
		if err != nil {
			t.Fatal(err)
		}
		if err := party.SetPersist(persist); err != nil {
			t.Fatal(err)
		}
		parties[i], transports[i] = party, transport
	}
	return parties, transports
}

func TestQUICRetriesLateListenAndRecoversDurableReceipt(t *testing.T) {
	directories := [2]string{t.TempDir(), t.TempDir()}
	material := newTestTLSMaterial(t, networkParty1, networkParty2)
	parties, transports := newQUICRecoveryParties(t, directories, material)
	sender, receiver := parties[0], parties[1]
	state := transports[0].transportRuntime().state
	key := networkMessageKey()
	packetKey := PacketKey{Kind: PacketMessage, SID: key.SID, From: key.From, To: key.To, MID: key.MID}
	for _, transport := range transports {
		if err := transport.Start(); err != nil {
			t.Fatal(err)
		}
	}
	if err := sender.Step("/base"); err != nil {
		t.Fatal(err)
	}
	if err := transports[0].transportRuntime().AttemptDelivery(packetKey); err == nil {
		t.Fatal("sent a volatile message")
	}
	if _, err := sender.Snapshot(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		outgoing, ok := state.packet(packetKey)
		return ok && outgoing.attempts > 0 && !outgoing.inFlight
	})
	if len(receiver.Receivable()) != 0 || state.isAcknowledged(key) {
		t.Fatal("unmatched attempt was received or ACKed")
	}
	if err := receiver.Step("/base"); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return len(receiver.Receivable()) == 1 })
	beforeReceive := receiver.History("/base")
	for _, event := range beforeReceive {
		if event.Kind == EventReceive {
			t.Fatal("QUIC bypassed the scheduler's Receive action")
		}
	}
	if state.isAcknowledged(key) {
		t.Fatal("pending message was ACKed")
	}
	if err := receiver.Receive(key); err != nil {
		t.Fatal(err)
	}
	if state.isAcknowledged(key) {
		t.Fatal("volatile Receive was ACKed")
	}
	if _, err := receiver.Snapshot(); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return state.isAcknowledged(key) })
	durableHistory := receiver.History("/base")
	// Do not snapshot the sender's ACK: it will retry after recovery, while the
	// receiver has durably consumed its one-shot Listen.
	for _, transport := range transports {
		if err := transport.Close(); err != nil {
			t.Fatal(err)
		}
	}

	parties, transports = newQUICRecoveryParties(t, directories, material)
	for _, party := range parties {
		if _, err := party.Restore(); err != nil {
			t.Fatal(err)
		}
	}
	state = transports[0].transportRuntime().state
	if state.isAcknowledged(key) {
		t.Fatal("volatile sender ACK survived recovery")
	}
	for _, transport := range transports {
		if err := transport.Start(); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, func() bool { return state.isAcknowledged(key) })
	if len(parties[1].Receivable()) != 0 || !reflect.DeepEqual(parties[1].History("/base"), durableHistory) {
		t.Fatal("recovered duplicate reentered the receiver or changed its history")
	}
}
