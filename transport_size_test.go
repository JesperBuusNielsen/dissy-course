package dissy

import (
	"strings"
	"testing"
)

func TestOversizedLocalQUICSendPanicsBeforeRetryQueue(t *testing.T) {
	transport := newTransportRuntime(TransportQUIC)
	transport.sinks[networkParty1] = transportSink{}
	packet := NewMessagePacket(BaseSID, networkParty1, networkParty2, "large", strings.Repeat("x", maximumJSONFrameSize))
	defer func() {
		failure := recover()
		if _, expected := failure.(Violation); !expected {
			t.Fatalf("oversized local Send panic = %v, want visible protocol violation", failure)
		}
		if len(transport.state.packetSnapshot()) != 0 {
			t.Fatal("unsendable message entered retry queue")
		}
		// Publication must unlock before propagating its fail-fast error.
		if !transport.mu.TryLock() {
			t.Fatal("oversized publication left Transport locked")
		}
		transport.mu.Unlock()
	}()
	_ = transport.publishBatch(packet.event(nil).From, []transportEffect{{event: packet.event(packet.Body)}})
}

func TestOversizedRestoredQUICPacketCannotSilentlyRetry(t *testing.T) {
	transport := newTransportRuntime(TransportQUIC)
	transport.networkStarted = true
	transport.network = newPacketNetworkRuntime(transport)
	var reported error
	transport.sinks[networkParty1] = transportSink{
		durable: func(Endpoint, int) bool { return true },
		fail:    func(err error) { reported = err },
	}
	packet := NewMessagePacket(BaseSID, networkParty1, networkParty2, "large", strings.Repeat("x", maximumJSONFrameSize))
	transport.state.publish(TransportQUIC, []transportSend{{event: packet.event(packet.Body)}})
	defer func() {
		if failure := recover(); failure == nil || reported == nil {
			t.Fatalf("restored oversized packet: panic=%v reported=%v", failure, reported)
		}
	}()
	_ = transport.AttemptDelivery(packet.Key())
}
