package dissy

// retireSubtree releases local Transport obligations only after the parent
// retirement is durable. An already-issued packet or a candidate queued at a
// live peer may still arrive; retirement does not retract another Party's work.
func (transport *transportRuntime) retireSubtree(endpoint Endpoint) {
	if transport == nil {
		return
	}
	transport.mu.Lock()
	transport.retired[endpoint] = struct{}{}
	for key := range transport.listens {
		if key.To == endpoint.Party && sidWithin(key.SID, endpoint.SID) {
			delete(transport.listens, key)
		}
	}
	for key := range transport.pending {
		if key.To == endpoint.Party && sidWithin(key.SID, endpoint.SID) {
			delete(transport.pending, key)
			if sink := transport.sinks[key.To]; sink.cancel != nil {
				sink.cancel(key)
			}
		}
	}
	for key := range transport.received {
		if key.To == endpoint.Party && sidWithin(key.SID, endpoint.SID) {
			delete(transport.received, key)
		}
	}
	for key := range transport.publishedListens {
		if key.To == endpoint.Party && sidWithin(key.SID, endpoint.SID) {
			delete(transport.publishedListens, key)
		}
	}
	for key := range transport.publishedSends {
		if key.From == endpoint.Party && sidWithin(key.SID, endpoint.SID) {
			delete(transport.publishedSends, key)
		}
	}
	for key := range transport.inMemorySends {
		if key.From == endpoint.Party && sidWithin(key.SID, endpoint.SID) {
			delete(transport.inMemorySends, key)
		}
	}
	transport.state.retireSubtree(endpoint)
	network := transport.packetLoop
	transport.mu.Unlock()
	if network != nil {
		network.retireSubtree(endpoint)
	}
	transport.wake()
}

// retiredLocked checks whether durable local retirement covers a matcher's endpoint
// or one of its ancestors.
func (transport *transportRuntime) retiredLocked(endpoint Endpoint) bool {
	for root := range transport.retired {
		if root.Party == endpoint.Party && sidWithin(endpoint.SID, root.SID) {
			return true
		}
	}
	return false
}

// The packet state also carries the retirement gate because ACK callbacks can
// reach it after releasing the matcher lock. They must not resurrect a retired
// obligation after cleanup has completed.
func (state *transportState) retireSubtree(endpoint Endpoint) {
	state.mu.Lock()
	defer state.mu.Unlock()
	state.retired[endpoint] = struct{}{}
	for key := range state.inMemory {
		if key.From == endpoint.Party && sidWithin(key.SID, endpoint.SID) {
			delete(state.inMemory, key)
		}
	}
	for key := range state.packets {
		if key.From == endpoint.Party && sidWithin(key.SID, endpoint.SID) {
			delete(state.packets, key)
		}
	}
	for key := range state.acknowledged {
		if key.From == endpoint.Party && sidWithin(key.SID, endpoint.SID) {
			delete(state.acknowledged, key)
		}
	}
}

// retiredLocked checks subtree retirement before adding or reactivating a transport
// obligation.
func (state *transportState) retiredLocked(endpoint Endpoint) bool {
	for root := range state.retired {
		if root.Party == endpoint.Party && sidWithin(endpoint.SID, root.SID) {
			return true
		}
	}
	return false
}
