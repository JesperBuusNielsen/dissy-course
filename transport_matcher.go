package dissy

import (
	"fmt"
	"maps"
	"slices"
)

// arriveMessage recognizes durable duplicates or matches an authenticated arrival
// against its open Listen. Accepted messages wait in the party for an explicit
// Receive.
func (transport *transportRuntime) arriveMessage(sink transportSink, packet Packet) {
	key := packet.messageKey()
	transport.mu.Lock()
	if transport.retiredLocked(Endpoint{SID: key.SID, Party: key.To}) {
		transport.mu.Unlock()
		return
	}
	if received, duplicate := transport.received[key]; duplicate {
		// ACK settles the immutable message key, not a claim about this retry's
		// body. Preserve the original Receive even if the peer changes its body.
		durable := transport.isDurableLocked(sink, key.receiver(), received.receivedAt)
		transport.mu.Unlock()
		if durable {
			transport.state.queueACK(key, received.receivedAt)
			transport.wake()
		}
		return
	}
	if _, alreadyPending := transport.pending[key]; alreadyPending {
		// Both identical and conflicting duplicates are inert until the one
		// scheduler-selected admission has become durable.
		transport.mu.Unlock()
		return
	}
	listen, open := transport.listens[key]
	if !open {
		transport.mu.Unlock()
		return
	}
	body, valid := packet.messageBody()
	if !valid {
		transport.mu.Unlock()
		return
	}
	message := packet.event(body)
	ingress, err := canonicalTransportIngress(message, listen.codec)
	if err != nil {
		transport.mu.Unlock()
		return
	}
	transport.pending[key] = ingress
	delete(transport.listens, key)
	if !sink.queue(ingress) {
		delete(transport.pending, key)
		transport.listens[key] = listen
	}
	transport.mu.Unlock()
}

// publishBatch installs a completed Actor's remote effects at one Transport
// linearization point. Matching runs only after the entire batch—including a
// possible termination—has been applied.
func (transport *transportRuntime) publishBatch(source Endpoint, effects []transportEffect) error {
	if transport == nil {
		return fmt.Errorf("publish remote effects from %s through nil Transport", source)
	}
	transport.mu.Lock()
	if transport.closed {
		transport.mu.Unlock()
		return fmt.Errorf("publish remote effects through closed Transport")
	}
	if _, attached := transport.sinks[source.Party]; !attached {
		transport.mu.Unlock()
		return fmt.Errorf("party %q is not attached to Transport", source.Party)
	}

	if transport.retiredLocked(source) {
		transport.mu.Unlock()
		return nil
	}

	type stagedListen struct {
		key    MessageKey
		listen transportListen
	}
	type stagedSend struct {
		key  MessageKey
		send transportSend
	}
	stagedListens := make([]stagedListen, 0)
	stagedSends := make([]stagedSend, 0)
	batchListens := make(map[MessageKey]struct{})
	batchSends := make(map[MessageKey]struct{})
	terminated := false
	for _, effect := range effects {
		event := cloneEvent(effect.event)
		switch event.Kind {
		case EventListen:
			key := event.messageKey()
			if event.To != source || event.From.SID != source.SID || event.From.Party == source.Party || !key.valid() {
				transport.mu.Unlock()
				return fmt.Errorf("invalid remote Listen %+v from %s", event, source)
			}
			if effect.codec.normalize == nil {
				transport.mu.Unlock()
				return fmt.Errorf("remote Listen %s has no admission codec", key)
			}
			if _, exists := transport.publishedListens[key]; exists {
				transport.mu.Unlock()
				return fmt.Errorf("remote Listen %s was already declared", key)
			}
			if _, duplicate := batchListens[key]; duplicate {
				transport.mu.Unlock()
				return fmt.Errorf("remote Listen %s occurs twice in one batch", key)
			}
			batchListens[key] = struct{}{}
			stagedListens = append(stagedListens, stagedListen{
				key: key, listen: transportListen{endpoint: source, codec: effect.codec},
			})
		case EventSend:
			key := event.messageKey()
			if event.From != source || event.To.SID != source.SID || event.To.Party == source.Party || !key.valid() || !validBody(event.Body) {
				transport.mu.Unlock()
				return fmt.Errorf("invalid remote Send %+v from %s", event, source)
			}
			packet := newMessagePacket(event)
			if err := outgoingPacketSizeError(transport.mode, packet); err != nil {
				transport.mu.Unlock()
				panic(oversizedPacketViolation(packet, err))
			}
			if _, exists := transport.publishedSends[key]; exists {
				transport.mu.Unlock()
				return fmt.Errorf("remote Send %s was already issued", key)
			}
			if _, duplicate := batchSends[key]; duplicate {
				transport.mu.Unlock()
				return fmt.Errorf("remote Send %s occurs twice in one batch", key)
			}
			batchSends[key] = struct{}{}
			stagedSends = append(stagedSends, stagedSend{
				key: key, send: transportSend{event: event, durableAt: effect.durableAt},
			})
		case EventTerminate:
			if event.From != source || event.To != source {
				transport.mu.Unlock()
				return fmt.Errorf("invalid remote termination %+v from %s", event, source)
			}
			terminated = true
		default:
			transport.mu.Unlock()
			return fmt.Errorf("unsupported remote Transport effect %q", event.Kind)
		}
	}
	packetSends := make([]transportSend, 0, len(stagedSends))
	for _, staged := range stagedListens {
		transport.publishedListens[staged.key] = struct{}{}
		transport.listens[staged.key] = staged.listen
	}
	for _, staged := range stagedSends {
		transport.publishedSends[staged.key] = struct{}{}
		if transport.mode == TransportInMemory {
			transport.inMemorySends[staged.key] = staged.send
		} else {
			packetSends = append(packetSends, staged.send)
		}
	}
	if terminated {
		transport.cancelActorLocked(source)
	}
	if transport.mode != TransportInMemory && len(packetSends) != 0 {
		transport.state.publish(transport.mode, packetSends)
	}
	transport.matchInMemoryLocked()
	transport.mu.Unlock()
	if len(packetSends) != 0 {
		transport.wake()
	}
	return nil
}

// DISSYF NAMEDPATH INGRESS

// matchInMemoryLocked transfers every currently valid Send/Listen pair into
// its Party ingress. The Transport lock makes Listen consumption, duplicate
// suppression, and successful queue insertion one operation.
func (transport *transportRuntime) matchInMemoryLocked() {
	if transport.mode != TransportInMemory {
		return
	}
	keys := slices.Collect(maps.Keys(transport.inMemorySends))
	slices.SortFunc(keys, compareMessageKeys)
	for _, key := range keys {
		if transport.retiredLocked(Endpoint{SID: key.SID, Party: key.To}) {
			continue
		}
		send := transport.inMemorySends[key]
		if !transport.inMemorySendReadyLocked(key, send) {
			continue
		}
		if received, duplicate := transport.received[key]; duplicate {
			transport.acknowledgeInMemoryLocked(key, received)
			continue
		}
		if _, matched := transport.pending[key]; matched {
			continue
		}
		listen, open := transport.listens[key]
		if !open {
			continue
		}
		ingress, err := canonicalTransportIngress(send.event, listen.codec)
		if err != nil {
			listen.inMemoryRejected = true
			transport.listens[key] = listen
			continue
		}
		listen.inMemoryRejected = false
		sink, attached := transport.sinks[key.To]
		if !attached {
			continue
		}
		transport.pending[key] = ingress
		delete(transport.listens, key)
		if !sink.queue(ingress) {
			delete(transport.pending, key)
			transport.listens[key] = listen
		}
	}
}

// In-memory receipt is still selected by the Scheduler. Persistence is the
// only additional gate: a Send cannot leave its Party before it is durable.
func (transport *transportRuntime) inMemorySendReadyLocked(key MessageKey, send transportSend) bool {
	source, sourceAttached := transport.sinks[key.From]
	destination, destinationAttached := transport.sinks[key.To]
	if !sourceAttached || !destinationAttached {
		return false
	}
	outbound := source.outboundOperational
	if outbound == nil {
		outbound = source.operational
	}
	if outbound != nil && outbound() != nil ||
		destination.operational != nil && destination.operational() != nil {
		return false
	}
	return transport.isDurableLocked(source, send.event.From, send.durableAt)
}

// ACKs in the logical teaching network are immediate and invisible. Keep the
// Send until its Receive is durable; a restored Send can then settle against
// the receiver's durable duplicate index without needing another Listen.
func (transport *transportRuntime) acknowledgeInMemoryLocked(key MessageKey, received transportReceipt) {
	source := transport.sinks[key.From]
	destination := transport.sinks[key.To]
	if !transport.isDurableLocked(destination, key.receiver(), received.receivedAt) {
		return
	}
	if source.persistent != nil && source.persistent() {
		if source.recordACK != nil {
			if err := source.recordACK(key); err != nil {
				transport.fail(source, fmt.Errorf("record ACK for %s: %w", key, err))
				return
			}
		}
		transport.state.acknowledge(key)
	}
	delete(transport.inMemorySends, key)
	received.ackIssued = true
	transport.received[key] = received
}

// canonicalTransportIngress applies the registered Listen's local codec and
// detaches the admitted JSON body.
func canonicalTransportIngress(message Event, codec bodyCodec) (transportIngress, error) {
	normalized, err := codec.normalize(message.Body)
	if err != nil {
		return transportIngress{}, err
	}
	message = cloneEvent(message)
	message.Body = cloneBody(normalized)
	return transportIngress{message: message}, nil
}

// matchSelf uses the same typed normalization as remote matching without
// introducing a Transport or Scheduler choice.
func matchSelf(message Event, codec bodyCodec) (transportIngress, error) {
	if message.From != message.To {
		return transportIngress{}, fmt.Errorf("message %s is not a self-send", message.messageKey())
	}
	return canonicalTransportIngress(message, codec)
}

// cancelActor withdraws the stopped actor's incoming listens and matched
// candidates.
func (transport *transportRuntime) cancelActor(endpoint Endpoint) {
	if transport == nil {
		return
	}
	transport.mu.Lock()
	transport.cancelActorLocked(endpoint)
	transport.mu.Unlock()
}

// cancelActorLocked removes this endpoint's receive-side bookkeeping while holding
// the matcher lock.
func (transport *transportRuntime) cancelActorLocked(endpoint Endpoint) {
	sink := transport.sinks[endpoint.Party]
	for key, listen := range transport.listens {
		if listen.endpoint == endpoint {
			delete(transport.listens, key)
		}
	}
	for key := range transport.pending {
		if key.receiver() != endpoint {
			continue
		}
		delete(transport.pending, key)
		if sink.cancel != nil {
			sink.cancel(key)
		}
	}
}

// admitted moves one scheduler-selected candidate from matched-pending to the
// deduplication index. A Receive earns an ACK only once it is durable; INMEM
// acknowledges internally, while QUIC queues an ACK packet.
func (transport *transportRuntime) admitted(key MessageKey, receivedAt int) {
	if transport == nil {
		return
	}
	transport.mu.Lock()
	if transport.retiredLocked(Endpoint{SID: key.SID, Party: key.To}) {
		transport.mu.Unlock()
		return
	}
	// Party reports a completed canonical Receive. An ancestor can withdraw
	// its pending candidate after Party took it but before this notification;
	// that does not retract the already-admitted local action. Trust Party's
	// completion, retaining its ACK service until retirement itself is durable.
	delete(transport.pending, key)
	received := transportReceipt{receivedAt: receivedAt}
	if transport.mode != TransportInMemory {
		received.ackIssued = transport.isDurableLocked(transport.sinks[key.To], key.receiver(), receivedAt)
	}
	transport.received[key] = received
	if transport.mode == TransportInMemory {
		if send, exists := transport.inMemorySends[key]; exists && transport.inMemorySendReadyLocked(key, send) {
			transport.acknowledgeInMemoryLocked(key, received)
		}
	}
	transport.mu.Unlock()
	if received.ackIssued {
		transport.state.queueACK(key, receivedAt)
		transport.wake()
	}
}

// receiveDurable releases first ACKs for admitted Receives newly covered by a
// published snapshot frontier.
func (transport *transportRuntime) receiveDurable(endpoint Endpoint, frontier int) {
	if transport == nil {
		return
	}
	if transport.mode == TransportInMemory {
		transport.resumeMatching()
		return
	}
	queued := false
	transport.mu.Lock()
	for key, received := range transport.received {
		if key.receiver() != endpoint || received.ackIssued || received.receivedAt > frontier {
			continue
		}
		received.ackIssued = true
		transport.received[key] = received
		transport.state.queueACK(key, received.receivedAt)
		queued = true
	}
	transport.mu.Unlock()
	if queued {
		transport.wake()
	}
}

// isDurableLocked consults the attached party's published frontier for the relevant
// history position.
func (transport *transportRuntime) isDurableLocked(sink transportSink, endpoint Endpoint, frontier int) bool {
	return sink.durable == nil || sink.durable(endpoint, frontier)
}

// fail reports a fatal transport error to the owning party's failure domain.
func (transport *transportRuntime) fail(sink transportSink, err error) {
	if err != nil && sink.fail != nil {
		sink.fail(err)
	}
}

// wake asks peer workers to reconsider sends and ACKs after a transport or
// durability change.
func (transport *transportRuntime) wake() {
	if transport == nil {
		return
	}
	transport.mu.RLock()
	wakes := make([]chan struct{}, 0)
	for _, local := range transport.locals {
		for _, wake := range local.sendWake {
			wakes = append(wakes, wake)
		}
	}
	transport.mu.RUnlock()
	for _, wake := range wakes {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

// openListenKeys takes a detached view of a party's listens for inspection by the
// teaching tools.
func (transport *transportRuntime) openListenKeys(receiver ID) []MessageKey {
	transport.mu.RLock()
	defer transport.mu.RUnlock()
	var keys []MessageKey
	for key := range transport.listens {
		if key.To == receiver {
			keys = append(keys, key)
		}
	}
	return keys
}

// outgoingEvents is the sender's diagram view. Once a send matches, show the
// candidate as the receiving Party will see it, including typed normalization.
// That candidate survives a subsequent crash or retirement at the sender.
func (transport *transportRuntime) outgoingEvents(sender ID) []Event {
	events := make([]Event, 0)
	if transport.mode == TransportInMemory {
		transport.mu.RLock()
		for key, send := range transport.inMemorySends {
			if key.From != sender {
				continue
			}
			if _, matched := transport.pending[key]; matched {
				continue
			}
			if _, admitted := transport.received[key]; !admitted {
				events = append(events, cloneEvent(send.event))
			}
		}
		for key, candidate := range transport.pending {
			if key.From == sender {
				events = append(events, cloneEvent(candidate.message))
			}
		}
		transport.mu.RUnlock()
	} else {
		// A packet Transport owns one Party. Its incoming candidates have
		// another sender, so only its own outgoing obligations appear here.
		for _, packet := range transport.state.unacknowledgedMessages(sender) {
			events = append(events, packet.event(packet.Body))
		}
	}
	slices.SortFunc(events, func(left, right Event) int {
		return compareMessageKeys(left.messageKey(), right.messageKey())
	})
	return events
}

// outstandingDeliveries describes incoming work in a closed INMEM execution.
func (transport *transportRuntime) outstandingDeliveries(receiver ID) []MessageKey {
	transport.mu.RLock()
	defer transport.mu.RUnlock()
	if transport.mode != TransportInMemory || transport.closed {
		return nil
	}
	var keys []MessageKey
	// A matched message is pending until Party.Receive admits it. Matching
	// consumes the listen, so these keys are disjoint from the open listens.
	for key := range transport.pending {
		if key.To == receiver {
			keys = append(keys, key)
		}
	}
	for key, listen := range transport.listens {
		if key.To != receiver || listen.inMemoryRejected {
			continue
		}
		_, sent := transport.inMemorySends[key]
		_, received := transport.received[key]
		if sent && !received {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, compareMessageKeys)
	return keys
}

// unacknowledgedKeys reports the sender's remaining remote obligations, including
// admitted messages whose receipt is still volatile.
func (transport *transportRuntime) unacknowledgedKeys(sender ID) []MessageKey {
	var keys []MessageKey
	if transport.mode == TransportInMemory {
		// Include admitted but volatile Receives until persistence settles them.
		transport.mu.RLock()
		for key := range transport.inMemorySends {
			if key.From == sender {
				keys = append(keys, key)
			}
		}
		transport.mu.RUnlock()
	} else {
		for _, packet := range transport.state.unacknowledgedMessages(sender) {
			keys = append(keys, packet.messageKey())
		}
	}
	slices.SortFunc(keys, compareMessageKeys)
	return keys
}
