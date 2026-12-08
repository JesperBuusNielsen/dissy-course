package dissy

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"sync"
	"time"
)

const tlsHandshakeTimeout = 5 * time.Second

// tlsTestConnectionTransport retains the old TCP/TLS path as a regression
// fixture for packet reliability. Deployed transports use QUIC.
type tlsTestConnectionTransport struct {
	config   PartyConfig
	listener net.Listener
	mu       sync.RWMutex
	closed   bool
	claimed  bool
}

// newTLSTestConnectionTransport starts the local mutual-TLS connection endpoint
// described by config.
func newTLSTestConnectionTransport(config PartyConfig) (*tlsTestConnectionTransport, error) {
	if err := validateTransportConfig(config, TransportQUIC); err != nil {
		return nil, err
	}
	clonedConfig, err := clonePartyConfig(config)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", config.ListenAddress)
	if err != nil {
		return nil, fmt.Errorf("listen for party %q on %q: %w", config.Me, config.ListenAddress, err)
	}
	return &tlsTestConnectionTransport{config: clonedConfig, listener: listener}, nil
}

func newTLSConnectionTransport(config PartyConfig, listener net.Listener) (*tlsTestConnectionTransport, error) {
	if err := validateTransportConfig(config, TransportQUIC); err != nil {
		if listener != nil {
			_ = listener.Close()
		}
		return nil, err
	}
	if listener == nil {
		return nil, fmt.Errorf("party %q has a nil TLS listener", config.Me)
	}
	clonedConfig, err := clonePartyConfig(config)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	return &tlsTestConnectionTransport{config: clonedConfig, listener: listener}, nil
}

// Address returns the actual bound listener address.
func (transport *tlsTestConnectionTransport) Address() string {
	if transport == nil {
		return ""
	}
	transport.mu.RLock()
	defer transport.mu.RUnlock()
	if transport.closed || transport.listener == nil {
		return ""
	}
	return transport.listener.Addr().String()
}

func (transport *tlsTestConnectionTransport) claimLocalParty(party ID) error {
	if transport == nil {
		return fmt.Errorf("cannot attach a nil TLS transport")
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return claimConnectionTransport(&transport.claimed, transport.config.Me, party)
}

func (transport *tlsTestConnectionTransport) releaseLocalParty(party ID) {
	if transport == nil {
		return
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	releaseConnectionTransport(&transport.claimed, transport.config.Me, party)
}

func (transport *tlsTestConnectionTransport) Connect(peer ID) (PacketConn, error) {
	if transport == nil {
		return nil, fmt.Errorf("nil or closed TLS transport")
	}
	transport.mu.RLock()
	closed := transport.closed
	transport.mu.RUnlock()
	if closed {
		return nil, fmt.Errorf("nil or closed TLS transport")
	}
	if !peer.Valid() || peer == transport.config.Me {
		return nil, fmt.Errorf("invalid remote TLS peer %q", peer)
	}
	peerConfig, exists := transport.config.Peers[peer]
	if !exists {
		return nil, fmt.Errorf("party %q has no network configuration for peer %q", transport.config.Me, peer)
	}
	raw, err := net.DialTimeout("tcp", peerConfig.Address, tlsHandshakeTimeout)
	if err != nil {
		return nil, fmt.Errorf("connect %q to %q at %q: %w", transport.config.Me, peer, peerConfig.Address, err)
	}
	secure := tls.Client(raw, &tls.Config{
		Certificates:       []tls.Certificate{transport.config.TLS.Certificate},
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true, // The callback verifies trust and the exact party identity.
		VerifyConnection: func(state tls.ConnectionState) error {
			return verifyTLSPeer(state.PeerCertificates, *transport.config.TLS, peer, x509.ExtKeyUsageServerAuth)
		},
	})
	if err := handshakeTLS(secure); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("authenticate TLS peer %q: %w", peer, err)
	}
	return newJSONPacketConn(secure, peer, nil), nil
}

func (transport *tlsTestConnectionTransport) Accept() (PacketConn, error) {
	if transport == nil {
		return nil, fmt.Errorf("nil or closed TLS transport")
	}
	transport.mu.RLock()
	listener := transport.listener
	closed := transport.closed
	transport.mu.RUnlock()
	if closed || listener == nil {
		return nil, fmt.Errorf("nil or closed TLS transport")
	}
	raw, err := listener.Accept()
	if err != nil {
		return nil, err
	}
	var peer ID
	secure := tls.Server(raw, &tls.Config{
		Certificates: []tls.Certificate{transport.config.TLS.Certificate},
		MinVersion:   tls.VersionTLS13,
		ClientAuth:   tls.RequireAnyClientCert,
		VerifyConnection: func(state tls.ConnectionState) error {
			var err error
			peer, err = identifyTLSClient(state.PeerCertificates, transport.config)
			return err
		},
	})
	if err := handshakeTLS(secure); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("authenticate incoming TLS peer for %q: %w", transport.config.Me, err)
	}
	return newJSONPacketConn(secure, peer, nil), nil
}

func handshakeTLS(connection *tls.Conn) error {
	if err := connection.SetDeadline(time.Now().Add(tlsHandshakeTimeout)); err != nil {
		return fmt.Errorf("set TLS handshake deadline: %w", err)
	}
	if err := connection.Handshake(); err != nil {
		return err
	}
	if err := connection.SetDeadline(time.Time{}); err != nil {
		return fmt.Errorf("clear TLS handshake deadline: %w", err)
	}
	return nil
}

func (transport *tlsTestConnectionTransport) Close() error {
	if transport == nil {
		return nil
	}
	transport.mu.Lock()
	if transport.closed || transport.listener == nil {
		transport.mu.Unlock()
		return nil
	}
	transport.closed = true
	listener := transport.listener
	transport.mu.Unlock()
	return listener.Close()
}
