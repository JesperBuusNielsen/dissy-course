package dissy

// DISSYF NAMEDPATH QUICTLSConfig

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"sync"

	quic "github.com/quic-go/quic-go"
)

const quicApplicationProtocol = "dissy/1"

// QUICConnectionTransport authenticates named peers on one UDP endpoint.
// Connections share TLS key establishment; each packet uses a separate stream.
type QUICConnectionTransport struct {
	config    PartyConfig
	addresses map[ID]*net.UDPAddr
	socket    net.PacketConn
	transport *quic.Transport
	listener  *quic.Listener
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.RWMutex
	closed    bool
	claimed   bool
}

// NewQUICConnectionTransport starts an authenticated QUIC endpoint. QUIC's
// standard handshake and connection-idle timeouts apply; streams have no
// application deadlines.
func NewQUICConnectionTransport(config PartyConfig) (*QUICConnectionTransport, error) {
	if err := validateTransportConfig(config, TransportQUIC); err != nil {
		return nil, err
	}
	socket, err := net.ListenPacket("udp", config.ListenAddress)
	if err != nil {
		return nil, fmt.Errorf("listen for QUIC party %q on %q: %w", config.Me, config.ListenAddress, err)
	}
	return newQUICConnectionTransport(config, socket)
}

// The prebound socket seam lets tests allocate both peer addresses before
// constructing either authenticated endpoint. Ownership transfers on entry.
func newQUICConnectionTransport(config PartyConfig, socket net.PacketConn) (*QUICConnectionTransport, error) {
	if socket == nil {
		return nil, fmt.Errorf("nil QUIC socket")
	}
	if err := validateTransportConfig(config, TransportQUIC); err != nil {
		_ = socket.Close()
		return nil, err
	}
	cloned, err := clonePartyConfig(config)
	if err != nil {
		_ = socket.Close()
		return nil, err
	}
	addresses := make(map[ID]*net.UDPAddr, len(cloned.Peers))
	for peer, settings := range cloned.Peers {
		address, err := net.ResolveUDPAddr("udp", settings.Address)
		if err != nil {
			_ = socket.Close()
			return nil, fmt.Errorf("resolve QUIC peer %q at %q: %w", peer, settings.Address, err)
		}
		addresses[peer] = address
	}
	ctx, cancel := context.WithCancel(context.Background())
	transport := &QUICConnectionTransport{
		config: cloned, addresses: addresses, socket: socket,
		transport: &quic.Transport{Conn: socket}, ctx: ctx, cancel: cancel,
	}
	listener, err := transport.listen()
	if err != nil {
		cancel()
		_ = transport.transport.Close()
		_ = socket.Close()
		return nil, fmt.Errorf("listen for authenticated QUIC party %q: %w", cloned.Me, err)
	}
	transport.listener = listener
	return transport, nil
}

// listen starts the QUIC listener using this party's incoming TLS policy.
// DISSYF SNIPPET QUICListen BEGIN
func (transport *QUICConnectionTransport) listen() (*quic.Listener, error) {
	return transport.transport.Listen(transport.serverTLSConfig(), quicConnectionConfig())
}

// DISSYF SNIPPET QUICListen END

// quicConnectionConfig enables the bidirectional streams used for packet bodies and
// receipt replies.
func quicConnectionConfig() *quic.Config {
	// Packet streams are bidirectional. Keep the library's ordinary timeout and
	// bidirectional-stream defaults, and reject unused unidirectional streams.
	return &quic.Config{MaxIncomingUniStreams: -1}
}

// serverTLSConfig requires a client certificate and authenticates it against the
// configured parties on every incoming handshake.
func (transport *QUICConnectionTransport) serverTLSConfig() *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{transport.config.TLS.Certificate},
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{quicApplicationProtocol},
		ClientAuth:   tls.RequireAnyClientCert,
		VerifyConnection: func(state tls.ConnectionState) error {
			_, err := transport.identifyPeer(state.PeerCertificates)
			return err
		},
	}
}

// identifyPeer turns an accepted certificate chain into the incoming connection's
// party identity.
func (transport *QUICConnectionTransport) identifyPeer(chain []*x509.Certificate) (ID, error) {
	return identifyTLSClient(chain, transport.config)
}

// Address returns the local bound UDP address, including an OS-assigned port, while
// the listener is open.
func (transport *QUICConnectionTransport) Address() string {
	if transport == nil {
		return ""
	}
	transport.mu.RLock()
	defer transport.mu.RUnlock()
	if transport.closed {
		return ""
	}
	return transport.listener.Addr().String()
}

// claimLocalParty reserves this authenticated connector for the local party
// configured at construction.
func (transport *QUICConnectionTransport) claimLocalParty(party ID) error {
	if transport == nil {
		return fmt.Errorf("cannot attach a nil QUIC transport")
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return claimConnectionTransport(&transport.claimed, transport.config.Me, party)
}

// releaseLocalParty releases the ownership claim when this local transport
// detaches.
func (transport *QUICConnectionTransport) releaseLocalParty(party ID) {
	if transport == nil {
		return
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	releaseConnectionTransport(&transport.claimed, transport.config.Me, party)
}

// Connect dials a configured party and returns a packet connection authenticated as
// that peer.
func (transport *QUICConnectionTransport) Connect(peer ID) (PacketConn, error) {
	return transport.connectContext(context.Background(), peer)
}

// connectContext ties a cancellable dial to the configured identity and handles
// connector shutdown.
func (transport *QUICConnectionTransport) connectContext(ctx context.Context, peer ID) (PacketConn, error) {
	if transport == nil {
		return nil, fmt.Errorf("connect through nil QUIC transport")
	}
	_, configured := transport.addresses[peer]
	if !configured || peer == transport.config.Me {
		return nil, fmt.Errorf("party %q has no remote QUIC peer %q", transport.config.Me, peer)
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(transport.ctx, cancel)
	defer stop()
	defer cancel()
	connection, err := transport.dialPeer(ctx, peer)
	if err != nil {
		return nil, fmt.Errorf("connect QUIC party %q to %q: %w", transport.config.Me, peer, err)
	}
	return &quicPacketConn{conn: connection, peer: peer}, nil
}

// dialPeer passes the peer's configured address and expected identity into the QUIC
// handshake.
// DISSYF SNIPPET QUICConnect BEGIN
func (transport *QUICConnectionTransport) dialPeer(ctx context.Context, peer ID) (*quic.Conn, error) {
	return transport.transport.Dial(
		ctx, transport.addresses[peer],
		transport.clientTLSConfig(peer), quicConnectionConfig(),
	)
}

// DISSYF SNIPPET QUICConnect END

// clientTLSConfig presents the local certificate and verifies the exact intended
// party on an outgoing handshake.
func (transport *QUICConnectionTransport) clientTLSConfig(peer ID) *tls.Config {
	return &tls.Config{
		Certificates:       []tls.Certificate{transport.config.TLS.Certificate},
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{quicApplicationProtocol},
		InsecureSkipVerify: true, // The callback verifies trust and the exact party identity.
		VerifyConnection: func(state tls.ConnectionState) error {
			return verifyTLSPeer(state.PeerCertificates, *transport.config.TLS, peer, x509.ExtKeyUsageServerAuth)
		},
	}
}

// Accept waits for an incoming authenticated connection and labels it with the
// verified peer identity.
func (transport *QUICConnectionTransport) Accept() (PacketConn, error) {
	if transport == nil {
		return nil, fmt.Errorf("accept through nil QUIC transport")
	}
	connection, err := transport.acceptPeer()
	if err != nil {
		return nil, err
	}
	peer, err := transport.identifyPeer(connection.ConnectionState().TLS.PeerCertificates)
	if err != nil {
		_ = connection.CloseWithError(1, "unrecognized party")
		return nil, err
	}
	return &quicPacketConn{conn: connection, peer: peer}, nil
}

// acceptPeer waits on the QUIC listener until a connection is established or the
// transport closes.
// DISSYF SNIPPET QUICAccept BEGIN
func (transport *QUICConnectionTransport) acceptPeer() (*quic.Conn, error) {
	return transport.listener.Accept(transport.ctx)
}

// DISSYF SNIPPET QUICAccept END

// Close cancels outstanding connection operations and releases the listener, QUIC
// transport and UDP socket.
func (transport *QUICConnectionTransport) Close() error {
	if transport == nil {
		return nil
	}
	transport.mu.Lock()
	if transport.closed {
		transport.mu.Unlock()
		return nil
	}
	transport.closed = true
	transport.mu.Unlock()
	transport.cancel()
	first := transport.transport.Close()
	second := transport.socket.Close()
	if errors.Is(first, net.ErrClosed) {
		first = nil
	}
	if errors.Is(second, net.ErrClosed) {
		second = nil
	}
	return errors.Join(first, second)
}

// quicPacketConn retains PacketConn for connector tests. The runtime uses its
// independent streams directly instead of serializing packets through this API.
type quicPacketConn struct {
	conn *quic.Conn
	peer ID
}

// Peer returns the party identity established by the TLS handshake.
func (connection *quicPacketConn) Peer() ID { return connection.peer }

// Close closes the QUIC connection and releases its streams.
func (connection *quicPacketConn) Close() error {
	return connection.conn.CloseWithError(0, "transport closed")
}

// SendPacket writes one framed packet on a new stream through the PacketConn
// interface.
func (connection *quicPacketConn) SendPacket(packet Packet) error {
	stream, err := connection.conn.OpenStreamSync(connection.conn.Context())
	if err != nil {
		return err
	}
	stream.CancelRead(quicStreamNoReply)
	if err := writeQUICPacket(stream, packet); err != nil {
		stream.CancelWrite(quicStreamInvalid)
		return err
	}
	return stream.Close()
}

// ReceivePacket accepts one stream and reads a complete framed packet through the
// PacketConn interface.
func (connection *quicPacketConn) ReceivePacket() (Packet, error) {
	stream, err := connection.conn.AcceptStream(connection.conn.Context())
	if err != nil {
		return Packet{}, err
	}
	defer stream.Close()
	packet, err := readQUICPacket(stream)
	if err != nil {
		stream.CancelRead(quicStreamInvalid)
	}
	return packet, err
}
