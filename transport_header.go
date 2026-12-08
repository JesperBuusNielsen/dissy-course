package dissy

// incomingHeaderDisposition tells the QUIC stream handler whether an authenticated
// header warrants reading a body, replying to a durable duplicate, or rejecting the
// stream.
type incomingHeaderDisposition uint8

const (
	incomingHeaderReject incomingHeaderDisposition = iota
	incomingHeaderReadBody
	incomingHeaderDurableDuplicate
)

// incomingPacketSink checks the authenticated connection identities before any
// packet metadata can select a Listen or acknowledge an outgoing obligation.
func (transport *transportRuntime) incomingPacketSink(peer, at ID, packet Packet) (transportSink, bool) {
	if transport == nil || !packet.validHeader() || peer != packet.From || at != packet.To || peer == at {
		return transportSink{}, false
	}
	transport.mu.RLock()
	local := transport.locals[at]
	sink, attached := transport.sinks[at]
	mode := transport.mode
	closed := transport.closed
	retired := transport.retiredLocked(Endpoint{SID: packet.SID, Party: at})
	transport.mu.RUnlock()
	if closed || retired || mode == TransportInMemory || local == nil || !attached {
		return transportSink{}, false
	}
	if sink.operational != nil && sink.operational() != nil {
		return transportSink{}, false
	}
	if mode == TransportQUIC {
		if _, configured := local.peers[peer]; !configured {
			return transportSink{}, false
		}
	}
	return sink, true
}

// classifyIncomingHeader lets a stream stop before reading an unwanted body.
// It never consumes a Listen: complete-body admission rechecks the live matcher.
// A durable Receive acknowledges its key regardless of the duplicate's body.
func (transport *transportRuntime) classifyIncomingHeader(peer, at ID, header Packet) incomingHeaderDisposition {
	if header.Kind != PacketMessage {
		return incomingHeaderReject
	}
	sink, accepted := transport.incomingPacketSink(peer, at, header)
	if !accepted {
		return incomingHeaderReject
	}
	key := header.messageKey()
	transport.mu.RLock()
	defer transport.mu.RUnlock()
	if transport.retiredLocked(Endpoint{SID: key.SID, Party: at}) {
		return incomingHeaderReject
	}
	if received, duplicate := transport.received[key]; duplicate {
		if transport.isDurableLocked(sink, key.receiver(), received.receivedAt) {
			return incomingHeaderDurableDuplicate
		}
		return incomingHeaderReject
	}
	if _, pending := transport.pending[key]; pending {
		return incomingHeaderReject
	}
	if _, open := transport.listens[key]; open {
		return incomingHeaderReadBody
	}
	return incomingHeaderReject
}
