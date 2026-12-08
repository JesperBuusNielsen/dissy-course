package dissy

import (
	"errors"
	"fmt"
	"time"
)

// Start begins only transport activity. Scheduler execution remains an
// independent concern, and in-memory matching needs no background goroutine.
func (transport *transportRuntime) Start() error {
	if transport == nil {
		return fmt.Errorf("start nil Transport")
	}
	transport.mu.Lock()
	if transport.closed {
		transport.mu.Unlock()
		return fmt.Errorf("start closed Transport")
	}
	if transport.networkStarted {
		transport.mu.Unlock()
		return fmt.Errorf("Transport is already started")
	}
	if transport.mode == TransportInMemory {
		transport.networkStarted = true
		transport.mu.Unlock()
		return nil
	}
	if len(transport.locals) == 0 {
		transport.mu.Unlock()
		return fmt.Errorf("start network Transport without a local party")
	}
	locals := make([]*transportLocal, 0, len(transport.locals))
	for id, local := range transport.locals {
		sink, attached := transport.sinks[id]
		if !attached {
			transport.mu.Unlock()
			return fmt.Errorf("start network Transport before party %q is attached", id)
		}
		if transport.mode == TransportQUIC && (sink.persistent == nil || !sink.persistent()) {
			transport.mu.Unlock()
			return fmt.Errorf("QUIC Transport for party %q requires persistence", id)
		}
		locals = append(locals, local)
	}
	packetLoop := newPacketNetworkRuntime(transport)
	transport.packetLoop = packetLoop
	if transport.network == nil {
		transport.network = packetLoop
	}
	transport.networkStarted = true
	// Register and launch the initial loops before exposing the started runtime
	// to Close. This also prevents WaitGroup registration after Close has
	// already returned.
	if !packetLoop.start(locals) {
		transport.mu.Unlock()
		return fmt.Errorf("start closed packet Transport")
	}
	transport.mu.Unlock()
	transport.wake()
	return nil
}

// Close is the runtime-level lifecycle hook used by a failure domain.
func (transport *transportRuntime) Close() error { return transport.close() }

// close shuts down the packet workers and connectors owned by this logical
// transport.
func (transport *transportRuntime) close() error {
	if transport == nil {
		return nil
	}
	transport.mu.Lock()
	if transport.closed {
		transport.mu.Unlock()
		return nil
	}
	transport.closed = true
	packetLoop := transport.packetLoop
	locals := make([]*transportLocal, 0, len(transport.locals))
	for _, local := range transport.locals {
		locals = append(locals, local)
	}
	transport.mu.Unlock()

	var closeErrors []error
	if packetLoop != nil {
		closeErrors = append(closeErrors, packetLoop.close())
	} else {
		for _, local := range locals {
			closeErrors = append(closeErrors, local.connector.Close())
		}
	}
	for _, local := range locals {
		if claimable, ok := local.connector.(claimableConnectionTransport); ok {
			claimable.releaseLocalParty(local.id)
		}
	}
	return errors.Join(closeErrors...)
}

// started reports whether the packet network has been started.
func (transport *transportRuntime) started() bool {
	if transport == nil {
		return false
	}
	transport.mu.RLock()
	defer transport.mu.RUnlock()
	return transport.networkStarted
}

// setNetwork installs the unreliable packet handoff used by transport delivery
// attempts.
func (transport *transportRuntime) setNetwork(network packetNetwork) {
	if transport == nil {
		return
	}
	transport.mu.Lock()
	if !transport.networkStarted {
		transport.network = network
	}
	transport.mu.Unlock()
}

// clockNow reads local time to schedule transport retries. Protocol actors do not
// observe this reading.
func (transport *transportRuntime) clockNow() time.Time {
	transport.mu.RLock()
	now := transport.now
	transport.mu.RUnlock()
	if now == nil {
		return time.Now()
	}
	return now()
}

// local looks up the peer configuration and workers for this local network
// identity.
func (transport *transportRuntime) local(id ID) *transportLocal {
	transport.mu.RLock()
	defer transport.mu.RUnlock()
	return transport.locals[id]
}
