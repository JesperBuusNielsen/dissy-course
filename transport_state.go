package dissy

import (
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"
)

// transportState holds the obligations of one Transport. Actors hand complete
// remote-send batches to it; transports and
// schedulers can observe a batch only after publish has installed every send.
//
// Packet retries and acknowledgements are transport state, not Actor state.
// Termination retains these obligations; durable subtree retirement releases
// them without closing a connection shared with other Actors.
type transportState struct {
	mu sync.RWMutex

	inMemory     map[MessageKey]transportSend
	packets      map[PacketKey]outgoingPacket
	acknowledged map[MessageKey]struct{}
	retired      map[Endpoint]struct{}
}

// transportSend pairs an ordinary remote Send effect with the local history prefix
// needed to release it.
type transportSend struct {
	event     Event
	durableAt int
}

// newTransportState allocates one transport's outbound obligations, receipts of
// ACKs and durable retirements.
func newTransportState() *transportState {
	return &transportState{
		inMemory:     make(map[MessageKey]transportSend),
		packets:      make(map[PacketKey]outgoingPacket),
		acknowledged: make(map[MessageKey]struct{}),
		retired:      make(map[Endpoint]struct{}),
	}
}

// publish is the end-of-egress handoff. One lock covers the complete batch, so
// Deliver, sender loops, and observers see either none or all of its sends.
func (state *transportState) publish(mode TransportMode, sends []transportSend) {
	if len(sends) == 0 {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	for _, send := range sends {
		if state.retiredLocked(send.event.From) {
			continue
		}
		event := cloneEvent(send.event)
		key := event.messageKey()
		if mode == TransportInMemory {
			state.inMemory[key] = transportSend{event: event, durableAt: send.durableAt}
			continue
		}
		packet := newMessagePacket(event)
		state.packets[packet.Key()] = outgoingPacket{
			packet:    packet,
			durableAt: send.durableAt,
		}
	}
}

// inMemorySend gives the matcher a detached copy of one queued in-memory event and
// its durability gate.
func (state *transportState) inMemorySend(key MessageKey) (transportSend, bool) {
	state.mu.RLock()
	defer state.mu.RUnlock()
	send, exists := state.inMemory[key]
	send.event = cloneEvent(send.event)
	return send, exists
}

// forgetParty discards the crashed party's volatile outbound state before recovery
// reconstructs its durable obligations.
func (state *transportState) forgetParty(party ID) {
	state.mu.Lock()
	defer state.mu.Unlock()
	for endpoint := range state.retired {
		if endpoint.Party == party {
			delete(state.retired, endpoint)
		}
	}
	for key := range state.inMemory {
		if key.From == party {
			delete(state.inMemory, key)
		}
	}
	for key := range state.packets {
		if key.From == party {
			delete(state.packets, key)
		}
	}
	for key := range state.acknowledged {
		if key.From == party {
			delete(state.acknowledged, key)
		}
	}
}

// inMemoryKeys snapshots outstanding in-memory send keys for matching and
// observation.
func (state *transportState) inMemoryKeys() []MessageKey {
	state.mu.RLock()
	defer state.mu.RUnlock()
	return slices.Collect(maps.Keys(state.inMemory))
}

// queueACK schedules a single ACK handoff for a receipt. A duplicate delivery may
// schedule the same ACK again.
func (state *transportState) queueACK(key MessageKey, durableAt int) {
	ack := key.ackPacket()
	state.mu.Lock()
	if state.retiredLocked(Endpoint{SID: ack.SID, Party: ack.From}) {
		state.mu.Unlock()
		return
	}
	// Assignment is deliberately idempotent. Several duplicate messages may
	// arrive before the pending ACK gets its one delivery attempt.
	state.packets[ack.Key()] = outgoingPacket{packet: ack, durableAt: durableAt}
	state.mu.Unlock()
}

// acceptACK checks an incoming ACK against an actual queued Send and identifies the
// original message in its forward direction.
func (state *transportState) acceptACK(packet Packet) (MessageKey, bool) {
	if !packet.validACK() {
		return MessageKey{}, false
	}
	original := MessageKey{
		SID:  packet.SID,
		From: packet.To,
		To:   packet.From,
		MID:  packet.MID,
	}
	packetKey := PacketKey{
		Kind: PacketMessage,
		SID:  original.SID,
		From: original.From,
		To:   original.To,
		MID:  original.MID,
	}
	state.mu.RLock()
	_, sent := state.packets[packetKey]
	state.mu.RUnlock()
	return original, sent
}

// acknowledge records sender-side knowledge that the peer accepted this message,
// allowing retries to stop.
func (state *transportState) acknowledge(key MessageKey) {
	state.mu.Lock()
	if !state.retiredLocked(Endpoint{SID: key.SID, Party: key.From}) {
		state.acknowledged[key] = struct{}{}
	}
	state.mu.Unlock()
}

// isAcknowledged checks whether the sender can skip another delivery attempt for
// this key.
func (state *transportState) isAcknowledged(key MessageKey) bool {
	state.mu.RLock()
	_, acknowledged := state.acknowledged[key]
	state.mu.RUnlock()
	return acknowledged
}

// acknowledgedKeys snapshots the sender's knowledge of ACKs for persistence and
// restoration.
func (state *transportState) acknowledgedKeys() []MessageKey {
	state.mu.RLock()
	defer state.mu.RUnlock()
	return slices.Collect(maps.Keys(state.acknowledged))
}

// packet returns a detached copy of one queued packet and the current retry
// bookkeeping.
func (state *transportState) packet(key PacketKey) (outgoingPacket, bool) {
	state.mu.RLock()
	defer state.mu.RUnlock()
	outgoing, exists := state.packets[key]
	if exists {
		outgoing.packet.Body = cloneBody(outgoing.packet.Body)
	}
	return outgoing, exists
}

// preparePacket claims a due, durable message for one transfer or consumes the one
// handoff of an ACK.
func (state *transportState) preparePacket(key PacketKey, now time.Time, durable func(PacketKey, outgoingPacket) bool) (Packet, error) {
	state.mu.Lock()
	defer state.mu.Unlock()
	outgoing, queued := state.packets[key]
	if !queued {
		return Packet{}, fmt.Errorf("packet %s is not outgoing", key)
	}
	if !durable(key, outgoing) {
		return Packet{}, fmt.Errorf("packet %s is not covered by a durable snapshot", key)
	}
	if key.Kind == PacketMessage {
		if _, acknowledged := state.acknowledged[key.messageKey()]; acknowledged {
			return Packet{}, fmt.Errorf("message %s is already acknowledged", key.messageKey())
		}
		if outgoing.inFlight {
			return Packet{}, fmt.Errorf("message %s already has an active delivery attempt", key.messageKey())
		}
		if !outgoing.nextAttempt.IsZero() && now.Before(outgoing.nextAttempt) {
			return Packet{}, fmt.Errorf("message %s is backing off until %s", key.messageKey(), outgoing.nextAttempt.Format(time.RFC3339Nano))
		}
		if outgoing.attempts < ^uint64(0) {
			outgoing.attempts++
		}
		outgoing.inFlight = true
		state.packets[key] = outgoing
	} else {
		// An ACK receives exactly one handoff. A later duplicate data arrival may
		// enqueue the same ACK key again.
		delete(state.packets, key)
	}
	packet := outgoing.packet
	packet.Body = cloneBody(packet.Body)
	return packet, nil
}

// completePacketAttempt starts a message's retry wait after its handoff has
// finished. A slow transfer must neither overlap its own retry nor consume the
// waiting period before it has released the stream.
func (state *transportState) completePacketAttempt(key PacketKey, now time.Time) {
	if key.Kind != PacketMessage {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	outgoing, queued := state.packets[key]
	if !queued || !outgoing.inFlight {
		return
	}
	outgoing.inFlight = false
	outgoing.nextAttempt = now.Add(retryDelay(outgoing.attempts))
	state.packets[key] = outgoing
}

// unacknowledgedMessages takes one snapshot of a sender's outstanding data.
// Packet bodies are immutable inside Transport. Observers clone bodies when
// handing events across the Party boundary.
func (state *transportState) unacknowledgedMessages(sender ID) []Packet {
	state.mu.RLock()
	defer state.mu.RUnlock()
	var messages []Packet
	for key, outgoing := range state.packets {
		if key.From != sender || key.Kind != PacketMessage {
			continue
		}
		if _, acknowledged := state.acknowledged[key.messageKey()]; !acknowledged {
			messages = append(messages, outgoing.packet)
		}
	}
	return messages
}

// packetSnapshot detaches the current queue for inspection by worker scheduling and
// runtime observers.
func (state *transportState) packetSnapshot() map[PacketKey]outgoingPacket {
	state.mu.RLock()
	defer state.mu.RUnlock()
	cloned := make(map[PacketKey]outgoingPacket, len(state.packets))
	for key, outgoing := range state.packets {
		outgoing.packet.Body = cloneBody(outgoing.packet.Body)
		cloned[key] = outgoing
	}
	return cloned
}
