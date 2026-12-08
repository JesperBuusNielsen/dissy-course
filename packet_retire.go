package dissy

import (
	"context"

	quic "github.com/quic-go/quic-go"
)

// packetAttempt gives a single message transfer a cancellation capability for
// durable subtree retirement.
type packetAttempt struct {
	context context.Context
	cancel  context.CancelFunc
}

// Cancel only this subtree's transfers, never the shared QUIC connection.
// Releasing its dispatch slots lets unrelated Actors continue even when a
// peer was withholding stream progress. Already-transferred data may arrive.
func (network *packetNetworkRuntime) retireSubtree(endpoint Endpoint) {
	network.mu.Lock()
	defer network.mu.Unlock()
	if network.retired == nil {
		network.retired = make(map[Endpoint]struct{})
	}
	network.retired[endpoint] = struct{}{}
	for key, attempt := range network.attempts {
		if key.From == endpoint.Party && sidWithin(key.SID, endpoint.SID) {
			attempt.cancel()
			delete(network.active, key)
		}
	}
}

// attemptContext returns the cancellation context of the selected packet attempt.
func (network *packetNetworkRuntime) attemptContext(key PacketKey) context.Context {
	network.mu.Lock()
	defer network.mu.Unlock()
	if attempt, exists := network.attempts[key]; exists {
		return attempt.context
	}
	return context.Background()
}

// streamContext links the stream's lifetime to both its QUIC connection and its
// individual delivery attempt.
func (network *packetNetworkRuntime) streamContext(connection *quicPacketConn, key PacketKey) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(connection.conn.Context())
	stop := context.AfterFunc(network.attemptContext(key), cancel)
	return ctx, func() { stop(); cancel() }
}

// Keep attempt lifecycle wiring separate from the taught QUIC stream exchange.
// Both opening the stream and transferring its contents use this same context.
func (network *packetNetworkRuntime) sendQUICPacket(connection *quicPacketConn, packet Packet) {
	ctx, cancel := network.streamContext(connection, packet.Key())
	defer cancel()
	network.sendQUICStream(ctx, connection, packet)
}

// stopStreamOnCancellation aborts both directions of this one stream when its
// attempt is canceled.
func stopStreamOnCancellation(ctx context.Context, stream *quic.Stream) func() {
	stop := context.AfterFunc(ctx, func() {
		stream.CancelRead(quicStreamRetired)
		stream.CancelWrite(quicStreamRetired)
	})
	return func() { stop() }
}

// A dispatcher may have selected a key just before retirement. Do not let that
// stale choice replace the canceled context of an attempt still winding down.
func (network *packetNetworkRuntime) retiredLocked(key PacketKey) bool {
	for endpoint := range network.retired {
		if key.From == endpoint.Party && sidWithin(key.SID, endpoint.SID) {
			return true
		}
	}
	return false
}
