package dissy

import "fmt"

// packetDurable checks the local party and its published frontier before a message
// or ACK can be handed to the network.
func (transport *transportRuntime) packetDurable(key PacketKey, outgoing outgoingPacket) bool {
	if transport == nil {
		return false
	}
	transport.mu.RLock()
	sink, attached := transport.sinks[key.From]
	mode := transport.mode
	started := transport.networkStarted
	retired := transport.retiredLocked(Endpoint{SID: key.SID, Party: key.From})
	transport.mu.RUnlock()
	if retired || !attached || (mode == TransportQUIC && !started) {
		return false
	}
	if sink.operational != nil && sink.operational() != nil {
		return false
	}
	if sink.durable == nil {
		return mode != TransportQUIC
	}
	return sink.durable(Endpoint{SID: key.SID, Party: key.From}, outgoing.durableAt)
}

// AttemptDelivery performs one unreliable handoff of an exact queued packet.
// It reports local eligibility errors, never remote receipt or acknowledgement.
func (transport *transportRuntime) AttemptDelivery(key PacketKey) error {
	if transport == nil {
		return fmt.Errorf("attempt packet %s through nil Transport", key)
	}
	transport.mu.RLock()
	network := transport.network
	closed := transport.closed
	mode := transport.mode
	started := transport.networkStarted
	transport.mu.RUnlock()
	if closed {
		return fmt.Errorf("attempt packet %s through closed Transport", key)
	}
	if mode == TransportInMemory {
		return fmt.Errorf("in-memory Transport has no packets")
	}
	if mode == TransportQUIC && !started {
		return fmt.Errorf("QUIC Transport is not started")
	}
	if network == nil {
		return fmt.Errorf("Transport has no packet network")
	}
	transport.mu.RLock()
	sink, attached := transport.sinks[key.From]
	transport.mu.RUnlock()
	if !attached {
		return fmt.Errorf("packet sender %q is not attached", key.From)
	}
	if sink.operational != nil {
		if err := sink.operational(); err != nil {
			return err
		}
	}
	outgoing, queued := transport.state.packet(key)
	if !queued {
		return fmt.Errorf("packet %s is not outgoing", key)
	}
	durable := transport.packetDurable(key, outgoing)
	packet, err := transport.state.preparePacket(key, transport.clockNow(), func(PacketKey, outgoingPacket) bool {
		return durable
	})
	if err != nil {
		return err
	}
	defer func() {
		transport.state.completePacketAttempt(key, transport.clockNow())
		transport.wake()
	}()
	if err := validateOutgoingPacket(packet); err != nil {
		return err
	}
	if err := outgoingPacketSizeError(mode, packet); err != nil {
		violation := oversizedPacketViolation(packet, err)
		transport.fail(sink, violation)
		panic(violation)
	}
	network.send(packet)
	return nil
}

// ArrivalFrom is the adversary-facing network boundary. Authenticated peer
// identity and the local connection identity are supplied by PacketConn, not
// trusted from the packet's own From and To fields.
func (transport *transportRuntime) ArrivalFrom(peer, at ID, packet Packet) {
	sink, accepted := transport.incomingPacketSink(peer, at, packet)
	if !accepted {
		return
	}

	if packet.Kind == PacketACK {
		key, accepted := transport.state.acceptACK(packet)
		if !accepted || key.From != at {
			return
		}
		messagePacketKey := PacketKey{
			Kind: PacketMessage, SID: key.SID, From: key.From, To: key.To, MID: key.MID,
		}
		outgoing, queued := transport.state.packet(messagePacketKey)
		if !queued || !transport.packetDurable(messagePacketKey, outgoing) {
			return
		}
		if sink.recordACK != nil {
			if err := sink.recordACK(key); err != nil {
				transport.fail(sink, fmt.Errorf("record ACK for %s: %w", key, err))
				return
			}
		}
		transport.state.acknowledge(key)
		transport.wake()
		return
	}
	transport.arriveMessage(sink, packet)
}
