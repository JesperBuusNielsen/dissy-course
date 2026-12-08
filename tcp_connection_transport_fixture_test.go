package dissy

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"
)

const tcpHandshakeTimeout = 5 * time.Second

// tcpConnectionTransport is an unauthenticated regression fixture for the
// packet reliability layer. Deployed network transports use authenticated QUIC.
type tcpConnectionTransport struct {
	config   PartyConfig
	listener net.Listener
	mu       sync.RWMutex
	closed   bool
	claimed  bool
}

func newTCPConnectionTransport(config PartyConfig, listener net.Listener) (*tcpConnectionTransport, error) {
	if err := validateTransportConfig(config, transportTCPTest); err != nil {
		if listener != nil {
			_ = listener.Close()
		}
		return nil, err
	}
	if listener == nil {
		return nil, fmt.Errorf("party %q has a nil TCP listener", config.Me)
	}
	clonedConfig, err := clonePartyConfig(config)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	return &tcpConnectionTransport{config: clonedConfig, listener: listener}, nil
}

// Address returns the actual bound listener address. It is useful when a test
// asks the operating system to allocate an ephemeral port.
func (transport *tcpConnectionTransport) Address() string {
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

func (transport *tcpConnectionTransport) claimLocalParty(party ID) error {
	if transport == nil {
		return fmt.Errorf("cannot attach a nil TCP test transport")
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return claimConnectionTransport(&transport.claimed, transport.config.Me, party)
}

func (transport *tcpConnectionTransport) releaseLocalParty(party ID) {
	if transport == nil {
		return
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	releaseConnectionTransport(&transport.claimed, transport.config.Me, party)
}

func (transport *tcpConnectionTransport) Connect(peer ID) (PacketConn, error) {
	if transport == nil {
		return nil, fmt.Errorf("nil or closed TCP transport")
	}
	transport.mu.RLock()
	closed := transport.closed
	transport.mu.RUnlock()
	if closed {
		return nil, fmt.Errorf("nil or closed TCP transport")
	}
	if !peer.Valid() {
		return nil, fmt.Errorf("invalid peer ID %q", peer)
	}
	if peer == transport.config.Me {
		return nil, fmt.Errorf("party %q cannot open a remote connection to itself", peer)
	}
	peerConfig, exists := transport.config.Peers[peer]
	if !exists {
		return nil, fmt.Errorf("party %q has no network configuration for peer %q", transport.config.Me, peer)
	}

	raw, err := net.DialTimeout("tcp", peerConfig.Address, tcpHandshakeTimeout)
	if err != nil {
		return nil, fmt.Errorf("connect %q to %q at %q: %w", transport.config.Me, peer, peerConfig.Address, err)
	}
	if err := raw.SetWriteDeadline(time.Now().Add(tcpHandshakeTimeout)); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("set connection-hello deadline: %w", err)
	}
	if err := json.NewEncoder(raw).Encode(connectionHello{Party: transport.config.Me}); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("send connection hello from %q: %w", transport.config.Me, err)
	}
	if err := raw.SetWriteDeadline(time.Time{}); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("clear connection-hello deadline: %w", err)
	}
	return newJSONPacketConn(raw, peer, nil), nil
}

func (transport *tcpConnectionTransport) Accept() (PacketConn, error) {
	if transport == nil {
		return nil, fmt.Errorf("nil or closed TCP transport")
	}
	transport.mu.RLock()
	listener := transport.listener
	closed := transport.closed
	transport.mu.RUnlock()
	if closed || listener == nil {
		return nil, fmt.Errorf("nil or closed TCP transport")
	}
	raw, err := listener.Accept()
	if err != nil {
		return nil, err
	}
	if err := raw.SetReadDeadline(time.Now().Add(tcpHandshakeTimeout)); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("set connection-hello deadline: %w", err)
	}
	reader := bufio.NewReader(raw)
	frame, err := readJSONFrame(reader)
	if err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("receive connection hello for %q: %w", transport.config.Me, err)
	}
	var hello connectionHello
	if err := decodeExactJSON(frame, &hello); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("decode connection hello for %q: %w", transport.config.Me, err)
	}
	if !hello.Party.Valid() || hello.Party == transport.config.Me {
		_ = raw.Close()
		return nil, fmt.Errorf("invalid claimed peer %q for party %q", hello.Party, transport.config.Me)
	}
	if err := raw.SetReadDeadline(time.Time{}); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("clear connection-hello deadline: %w", err)
	}
	return newJSONPacketConn(raw, hello.Party, reader), nil
}

func (transport *tcpConnectionTransport) Close() error {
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

type connectionHello struct {
	Party ID `json:"party"`
}
