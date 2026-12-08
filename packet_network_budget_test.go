package dissy

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

type budgetPacketNetwork struct {
	mu      sync.Mutex
	counts  map[PacketKey]int
	started chan PacketKey
	release chan struct{}
}

func (network *budgetPacketNetwork) send(packet Packet) {
	network.mu.Lock()
	network.counts[packet.Key()]++
	network.mu.Unlock()
	network.started <- packet.Key()
	<-network.release
}

func TestPacketNetworkDispatchBudgetsAreIndependent(t *testing.T) {
	for _, firstKind := range []PacketKind{PacketMessage, PacketACK} {
		t.Run(string(firstKind), func(t *testing.T) {
			transport := newTransportRuntime(transportTCPTest)
			transport.sinks[networkParty1] = transportSink{}
			transport.now = func() time.Time { return time.Unix(1_000, 0) }
			handoff := &budgetPacketNetwork{
				counts:  make(map[PacketKey]int),
				started: make(chan PacketKey, 2*(maximumPeerDataAttempts+maximumPeerACKAttempts)),
				release: make(chan struct{}),
			}
			transport.network = handoff
			network := newPacketNetworkRuntime(transport)
			var release sync.Once
			t.Cleanup(func() {
				release.Do(func() { close(handoff.release) })
				network.wg.Wait()
			})

			limits := map[PacketKind]int{PacketMessage: maximumPeerDataAttempts, PacketACK: maximumPeerACKAttempts}
			keys := make(map[PacketKind][]PacketKey)
			messagesToAcknowledge := make(map[PacketKey]Packet)
			for kind, limit := range limits {
				for index := range limit + 1 {
					mid := ID(fmt.Sprintf("packet%d", index))
					packet := NewMessagePacket(BaseSID, networkParty1, networkParty2, mid, "body")
					if kind == PacketACK {
						packet.From, packet.To = packet.To, packet.From
						transport.state.queueACK(packet.messageKey(), 0)
						messagesToAcknowledge[newACKPacket(packet).Key()] = packet
						packet = newACKPacket(packet)
					} else {
						transport.state.publish(transportTCPTest, []transportSend{{event: packet.event(packet.Body)}})
					}
					keys[kind] = append(keys[kind], packet.Key())
				}
			}
			awaitStart := func() PacketKey {
				t.Helper()
				select {
				case key := <-handoff.started:
					return key
				case <-time.After(time.Second):
					t.Fatal("reserved delivery attempt did not reach the fake network")
					return PacketKey{}
				}
			}

			first := keys[firstKind][0]
			network.startAttempt(first)
			if got := awaitStart(); got != first {
				t.Fatalf("first handoff = %s, want %s", got, first)
			}
			// Exclude the same key while there is still room in its budget. An
			// ACK can be regenerated while an earlier one-shot handoff is active.
			if firstKind == PacketACK {
				transport.state.queueACK(messagesToAcknowledge[first].messageKey(), 0)
			}
			network.mu.Lock()
			duplicateAllowed := network.canStartAttemptLocked(first)
			network.mu.Unlock()
			if duplicateAllowed {
				t.Fatal("active key was allowed a second attempt with spare capacity")
			}
			network.startAttempt(first)
			for _, key := range keys[firstKind][1:limits[firstKind]] {
				network.startAttempt(key)
			}
			otherKind := PacketACK
			if firstKind == PacketACK {
				otherKind = PacketMessage
			}
			selected, wait, pending := network.nextPacket(networkParty1, networkParty2)
			if !pending || wait != 0 || selected.Kind != otherKind {
				t.Fatalf("full %s budget selected %s after %s, pending=%v; want immediate %s", firstKind, selected, wait, pending, otherKind)
			}
			for _, key := range keys[otherKind][:limits[otherKind]] {
				network.startAttempt(key)
			}
			for kind, limit := range limits {
				network.startAttempt(keys[kind][limit])
			}
			network.mu.Lock()
			active := len(network.active)
			_, excessData := network.active[keys[PacketMessage][maximumPeerDataAttempts]]
			_, excessACK := network.active[keys[PacketACK][maximumPeerACKAttempts]]
			network.mu.Unlock()
			if active != maximumPeerDataAttempts+maximumPeerACKAttempts || excessData || excessACK {
				t.Fatalf("active attempts = %d, excess data=%v, excess ACK=%v", active, excessData, excessACK)
			}
			if key, _, pending := network.nextPacket(networkParty1, networkParty2); pending {
				t.Fatalf("both full budgets still offered %s", key)
			}
			for range maximumPeerDataAttempts + maximumPeerACKAttempts - 1 {
				awaitStart()
			}
			release.Do(func() { close(handoff.release) })
			network.wg.Wait()
			handoff.mu.Lock()
			defer handoff.mu.Unlock()
			for kind, limit := range limits {
				for index, key := range keys[kind] {
					want := 1
					if index == limit {
						want = 0
					}
					if count := handoff.counts[key]; count != want {
						t.Fatalf("network attempts for %s = %d, want %d", key, count, want)
					}
				}
			}
			if firstKind == PacketACK {
				if _, queued := transport.state.packet(first); !queued {
					t.Fatal("ACK regenerated during its active handoff was discarded")
				}
			}
		})
	}
}
