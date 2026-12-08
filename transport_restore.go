package dissy

import "fmt"

// restoreParty merges one local Party's replayed logical transport state. It
// deliberately does not match in-memory Sends and Listens: all Parties in the
// restored image must be installed before resumeMatching exposes a candidate.
func (transport *transportRuntime) restoreParty(party ID, actors map[Endpoint]*actorRuntime, scratch *transportState) error {
	if transport == nil || scratch == nil {
		return fmt.Errorf("restore party %q into nil Transport state", party)
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	if transport.closed {
		return fmt.Errorf("cannot restore closed Transport")
	}
	if transport.networkStarted && transport.mode != TransportInMemory {
		return fmt.Errorf("cannot restore Transport after packet loops start")
	}
	if _, attached := transport.sinks[party]; !attached {
		return fmt.Errorf("restore unattached party %q into Transport", party)
	}
	outboundRestored := transport.replayingSends[party]

	for endpoint, actor := range actors {
		if endpoint.Party != party || transport.retiredLocked(endpoint) {
			continue
		}
		for key := range actor.everListened {
			if key.From == key.To {
				continue
			}
			if _, duplicate := transport.publishedListens[key]; duplicate {
				return fmt.Errorf("restored Listen %s appears more than once", key)
			}
			transport.publishedListens[key] = struct{}{}
		}
		for key, codec := range actor.openListens {
			if key.From == key.To {
				continue
			}
			if _, duplicate := transport.listens[key]; duplicate {
				return fmt.Errorf("restored open Listen %s appears more than once", key)
			}
			transport.listens[key] = transportListen{endpoint: endpoint, codec: codec}
		}
		for key := range actor.everSent {
			if key.From == key.To {
				continue
			}
			if _, duplicate := transport.publishedSends[key]; duplicate && !outboundRestored {
				return fmt.Errorf("restored Send %s appears more than once", key)
			} else if !duplicate && outboundRestored {
				return fmt.Errorf("replayed Send %s was not in the restored outgoing log", key)
			}
			transport.publishedSends[key] = struct{}{}
		}
		for localKey, stored := range actor.messages.values {
			if localKey.from == party {
				continue
			}
			key := MessageKey{SID: endpoint.SID, From: localKey.from, To: party, MID: localKey.mid}
			if _, duplicate := transport.received[key]; duplicate {
				return fmt.Errorf("restored Receive %s appears more than once", key)
			}
			transport.received[key] = transportReceipt{
				receivedAt: stored.receivedAt,
				// Recovery does not proactively resurrect old one-shot ACKs.
				// A later duplicate data packet generates a fresh one.
				ackIssued: true,
			}
		}
	}

	if transport.mode == TransportInMemory {
		if outboundRestored {
			delete(transport.replayingSends, party)
			return nil
		}
		for _, key := range scratch.inMemoryKeys() {
			if key.From != party || transport.retiredLocked(Endpoint{SID: key.SID, Party: key.From}) {
				continue
			}
			send, exists := scratch.inMemorySend(key)
			if !exists {
				continue
			}
			if scratch.isAcknowledged(key) {
				continue
			}
			if _, duplicate := transport.inMemorySends[key]; duplicate {
				return fmt.Errorf("restored outgoing Send %s appears more than once", key)
			}
			transport.inMemorySends[key] = send
			transport.publishedSends[key] = struct{}{}
		}
		for _, key := range scratch.acknowledgedKeys() {
			if key.From == party && !transport.retiredLocked(Endpoint{SID: key.SID, Party: key.From}) {
				transport.state.acknowledge(key)
			}
		}
		return nil
	}

	packetSends := make([]transportSend, 0)
	for key, outgoing := range scratch.packetSnapshot() {
		if key.Kind != PacketMessage || key.From != party || transport.retiredLocked(Endpoint{SID: key.SID, Party: key.From}) {
			continue
		}
		event := outgoing.packet.event(outgoing.packet.Body)
		send := transportSend{event: event, durableAt: outgoing.durableAt}
		transport.publishedSends[key.messageKey()] = struct{}{}
		packetSends = append(packetSends, send)
	}
	transport.state.publish(transport.mode, packetSends)
	for _, key := range scratch.acknowledgedKeys() {
		if key.From == party && !transport.retiredLocked(Endpoint{SID: key.SID, Party: key.From}) {
			transport.state.acknowledge(key)
		}
	}
	return nil
}

// restoreOutgoing reinstates durable INMEM obligations before Actor replay.
// No Listen or Receive index is installed until the Actors have caught up.
// The caller supplies Sends and ACKs checked against the loaded durable log.
func (transport *transportRuntime) restoreOutgoing(party ID, sends []transportSend, acknowledged map[MessageKey]struct{}) error {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	if transport.closed || transport.mode != TransportInMemory {
		return fmt.Errorf("early outgoing recovery requires an open INMEM Transport")
	}
	if _, attached := transport.sinks[party]; !attached || transport.replayingSends[party] {
		return fmt.Errorf("cannot restore outgoing messages for party %q", party)
	}
	for _, send := range sends {
		if transport.retiredLocked(send.event.From) {
			continue
		}
		key := send.event.messageKey()
		if _, duplicate := transport.publishedSends[key]; duplicate {
			return fmt.Errorf("restored Send %s appears more than once", key)
		}
	}
	for _, send := range sends {
		if transport.retiredLocked(send.event.From) {
			continue
		}
		key := send.event.messageKey()
		transport.publishedSends[key] = struct{}{}
		if _, settled := acknowledged[key]; !settled {
			transport.inMemorySends[key] = send
		}
	}
	for key := range acknowledged {
		if !transport.retiredLocked(Endpoint{SID: key.SID, Party: key.From}) {
			transport.state.acknowledge(key)
		}
	}
	transport.replayingSends[party] = true
	return nil
}

// crashParty discards one Party's volatile transport incarnation. Its peer
// Parties and their outstanding Sends survive. Callers close the Party's
// operational gate and hold its exclusive action barrier first.
func (transport *transportRuntime) crashParty(party ID) {
	if transport == nil {
		return
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	delete(transport.replayingSends, party)
	for endpoint := range transport.retired {
		if endpoint.Party == party {
			delete(transport.retired, endpoint)
		}
	}
	for key := range transport.pending {
		if key.To != party {
			continue
		}
		delete(transport.pending, key)
		if sink := transport.sinks[key.To]; sink.cancel != nil {
			sink.cancel(key)
		}
	}
	// A candidate already queued at a live peer belongs to that peer. It
	// survives a sender crash, including when the peer is admitting it now.
	for key := range transport.listens {
		if key.To == party {
			delete(transport.listens, key)
		}
	}
	for key := range transport.publishedListens {
		if key.To == party {
			delete(transport.publishedListens, key)
		}
	}
	for key := range transport.received {
		if key.To == party {
			delete(transport.received, key)
		}
	}
	for key := range transport.inMemorySends {
		if key.From == party {
			delete(transport.inMemorySends, key)
		}
	}
	for key := range transport.publishedSends {
		if key.From == party {
			delete(transport.publishedSends, key)
		}
	}
	transport.state.forgetParty(party)
}

// resumeMatching revisits INMEM send/listen pairs and wakes packet workers after
// recovery changes eligibility.
func (transport *transportRuntime) resumeMatching() {
	if transport == nil {
		return
	}
	transport.mu.Lock()
	transport.matchInMemoryLocked()
	transport.mu.Unlock()
	transport.wake()
}
