package dissy

import "fmt"

// ConnectionTransport opens authenticated packet connections in one local
// Party's name. It sits below the semantic Transport boundary;
// QUICConnectionTransport is the public implementation.
type ConnectionTransport interface {
	// Connect authenticates the configured peer before returning the outbound
	// connection.
	Connect(peer ID) (PacketConn, error)
	// Accept returns a connection with the incoming peer identity already
	// established.
	Accept() (PacketConn, error)
	// Close releases the connector's listening and dialing resources.
	Close() error
}

// claimableConnectionTransport lets framework-owned connectors enforce that their
// configured cryptographic identity is attached to exactly one live Party.
// Third-party ConnectionTransport implementations retain the public contract.
type claimableConnectionTransport interface {
	claimLocalParty(ID) error
	releaseLocalParty(ID)
}

// claimConnectionTransport ensures that a configured cryptographic identity is
// attached to only one live local party.
func claimConnectionTransport(claimed *bool, configured, requested ID) error {
	if configured != requested {
		return fmt.Errorf("transport for party %q cannot be attached to party %q", configured, requested)
	}
	if *claimed {
		return fmt.Errorf("transport for party %q is already attached", configured)
	}
	*claimed = true
	return nil
}

// releaseConnectionTransport releases the connector for its owning identity during
// detachment.
func releaseConnectionTransport(claimed *bool, configured, requested ID) {
	if configured == requested {
		*claimed = false
	}
}

// PacketConn is the compatibility packet interface for connections and fixtures.
// QUIC's runtime uses independent bidirectional streams beneath this boundary.
// Peer is fixed when the connection is
// established. One goroutine may send while another receives, but callers use
// at most one concurrent sender and one concurrent receiver.
type PacketConn interface {
	// Peer returns the identity established when the connection was
	// authenticated.
	Peer() ID
	// SendPacket writes one transport message or ACK using this connection.
	SendPacket(Packet) error
	// ReceivePacket reads a framed message or ACK for the transport to check
	// against the authenticated peer and local address.
	ReceivePacket() (Packet, error)
	// Close releases the underlying packet connection.
	Close() error
}
