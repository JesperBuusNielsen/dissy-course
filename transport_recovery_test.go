package dissy

import (
	"fmt"
	"testing"
)

// The fixture controls the same persistence and liveness callbacks supplied
// by Party, without introducing packet retries or a timing simulation.
type inMemoryRecoveryFixture struct {
	transport *transportRuntime
	frontiers map[Endpoint]int
	live      map[ID]bool
	queued    map[MessageKey]transportIngress
	acks      map[MessageKey]int
}

func newInMemoryRecoveryFixture(t *testing.T) *inMemoryRecoveryFixture {
	t.Helper()
	fixture := &inMemoryRecoveryFixture{
		transport: newTransportRuntime(TransportInMemory),
		frontiers: make(map[Endpoint]int), live: map[ID]bool{"P1": true, "P2": true},
		queued: make(map[MessageKey]transportIngress), acks: make(map[MessageKey]int),
	}
	for _, party := range []ID{"P1", "P2"} {
		if err := fixture.transport.attachParty(party, transportSink{
			queue: func(ingress transportIngress) bool {
				key := ingress.message.messageKey()
				if _, exists := fixture.queued[key]; exists {
					return false
				}
				fixture.queued[key] = ingress
				return true
			},
			cancel:     func(key MessageKey) { delete(fixture.queued, key) },
			persistent: func() bool { return true },
			durable: func(endpoint Endpoint, position int) bool {
				return position > 0 && fixture.frontiers[endpoint] >= position
			},
			operational: func() error {
				if !fixture.live[party] {
					return fmt.Errorf("%s is recovering", party)
				}
				return nil
			},
			recordACK: func(key MessageKey) error { fixture.acks[key]++; return nil },
			fail:      func(err error) { t.Errorf("transport failed: %v", err) },
		}); err != nil {
			t.Fatal(err)
		}
	}
	return fixture
}

func recoveryTestSend() transportSend {
	return transportSend{event: Event{
		Kind: EventSend, From: Endpoint{SID: "/base", Party: "P1"},
		To: Endpoint{SID: "/base", Party: "P2"}, MID: "message", Body: encodeBody("hello"),
	}, durableAt: 2}
}

func (fixture *inMemoryRecoveryFixture) listen(t *testing.T, send transportSend) {
	t.Helper()
	event := send.event
	event.Kind, event.Body = EventListen, nil
	if err := fixture.transport.publishBatch(event.To, []transportEffect{{event: event, codec: rawJSONCodec()}}); err != nil {
		t.Fatal(err)
	}
}

func (fixture *inMemoryRecoveryFixture) send(t *testing.T, send transportSend) {
	t.Helper()
	if err := fixture.transport.publishBatch(send.event.From, []transportEffect{{event: send.event, durableAt: send.durableAt}}); err != nil {
		t.Fatal(err)
	}
}

func (fixture *inMemoryRecoveryFixture) admit(t *testing.T, send transportSend) {
	t.Helper()
	key := send.event.messageKey()
	if _, exists := fixture.queued[key]; !exists {
		t.Fatal("message is not available for the scheduler's Receive")
	}
	delete(fixture.queued, key)
	fixture.transport.admitted(key, 3)
}

func TestInMemoryPersistenceGatesSendAndAcknowledgment(t *testing.T) {
	fixture, send := newInMemoryRecoveryFixture(t), recoveryTestSend()
	key := send.event.messageKey()
	fixture.listen(t, send)
	fixture.send(t, send)
	if len(fixture.queued) != 0 {
		t.Fatal("volatile Send escaped the sending Party")
	}
	fixture.frontiers[send.event.From] = send.durableAt
	fixture.transport.receiveDurable(send.event.From, send.durableAt)
	fixture.admit(t, send)
	if _, retained := fixture.transport.inMemorySends[key]; !retained || fixture.acks[key] != 0 {
		t.Fatal("volatile Receive retired the sender's outstanding message")
	}
	fixture.frontiers[send.event.To] = 3
	fixture.transport.receiveDurable(send.event.To, 3)
	if _, retained := fixture.transport.inMemorySends[key]; retained || fixture.acks[key] != 1 {
		t.Fatal("durable Receive did not immediately acknowledge the Send")
	}
	if len(fixture.transport.state.packetSnapshot()) != 0 || len(fixture.queued) != 0 {
		t.Fatal("hidden acknowledgment introduced a packet or another ingress")
	}
}

func TestInMemoryReceiverCrashRetainsPeerSend(t *testing.T) {
	fixture, send := newInMemoryRecoveryFixture(t), recoveryTestSend()
	key := send.event.messageKey()
	fixture.frontiers[send.event.From] = send.durableAt
	fixture.listen(t, send)
	fixture.send(t, send)
	fixture.admit(t, send)
	fixture.live[key.To] = false
	fixture.transport.crashParty(key.To)
	if _, retained := fixture.transport.inMemorySends[key]; !retained {
		t.Fatal("receiver crash lost a peer's outstanding Send")
	}
	fixture.listen(t, send)
	if len(fixture.queued) != 0 {
		t.Fatal("message entered the recovering Party")
	}
	fixture.live[key.To] = true
	fixture.transport.resumeMatching()
	fixture.admit(t, send)
	if fixture.acks[key] != 0 {
		t.Fatal("redelivering the message acknowledged another volatile Receive")
	}
}

func TestInMemorySenderCrashPreservesPeerCandidate(t *testing.T) {
	fixture, send := newInMemoryRecoveryFixture(t), recoveryTestSend()
	key := send.event.messageKey()
	fixture.frontiers[send.event.From] = send.durableAt
	fixture.listen(t, send)
	fixture.send(t, send)
	fixture.live[key.From] = false
	fixture.transport.crashParty(key.From)
	if len(fixture.queued) != 1 || len(fixture.transport.listens) != 0 {
		t.Fatal("sender crash changed a live peer's pending candidate")
	}
	// The matched candidate remains visible at its original sender even
	// after the crash discards the sender's local copy.
	if got := fixture.transport.outgoingEvents(key.From); len(got) != 1 || !equalEvents(got[0], send.event) {
		t.Fatalf("sender's outgoing view lost the peer candidate: %v", got)
	}
	if got := fixture.transport.outgoingEvents(key.To); len(got) != 0 {
		t.Fatalf("receiver's outgoing view contains another party's send: %v", got)
	}
	// A peer can complete Receive while the sender is recovering. This also
	// covers a Receive already in progress when the source crashed.
	fixture.admit(t, send)
	fixture.frontiers[send.event.To] = 3
	fixture.transport.receiveDurable(send.event.To, 3)
	scratch := newTransportState()
	scratch.publish(TransportInMemory, []transportSend{send})
	if err := fixture.transport.Start(); err != nil {
		t.Fatal(err)
	}
	if err := fixture.transport.restoreParty(key.From, nil, scratch); err != nil {
		t.Fatal(err)
	}
	fixture.live[key.From] = true
	fixture.transport.resumeMatching()
	if len(fixture.queued) != 0 || len(fixture.transport.inMemorySends) != 0 || fixture.acks[key] != 1 {
		t.Fatal("restored Send did not settle against the peer's durable Receive")
	}
}

func TestInMemoryRestoredSendAcknowledgesDurableDuplicateWithoutListen(t *testing.T) {
	fixture, send := newInMemoryRecoveryFixture(t), recoveryTestSend()
	key := send.event.messageKey()
	fixture.frontiers[send.event.From] = send.durableAt
	fixture.listen(t, send)
	fixture.send(t, send)
	fixture.admit(t, send)
	fixture.live[key.From] = false
	fixture.transport.crashParty(key.From)
	fixture.frontiers[send.event.To] = 3
	fixture.transport.receiveDurable(send.event.To, 3)
	scratch := newTransportState()
	scratch.publish(TransportInMemory, []transportSend{send})
	if err := fixture.transport.restoreParty(key.From, nil, scratch); err != nil {
		t.Fatal(err)
	}
	if restored := fixture.transport.inMemorySends[key]; restored.durableAt != send.durableAt {
		t.Fatal("restoration lost the Send's durable frontier")
	}
	fixture.live[key.From] = true
	fixture.transport.resumeMatching()
	if len(fixture.queued) != 0 || fixture.acks[key] != 1 || len(fixture.transport.inMemorySends) != 0 {
		t.Fatal("durable duplicate was not acknowledged invisibly without a fresh Listen")
	}
}

func TestInMemoryRestoreKeepsDurableAcknowledgment(t *testing.T) {
	fixture, send := newInMemoryRecoveryFixture(t), recoveryTestSend()
	key := send.event.messageKey()
	scratch := newTransportState()
	scratch.publish(TransportInMemory, []transportSend{send})
	scratch.acknowledge(key)
	if err := fixture.transport.restoreParty(key.From, nil, scratch); err != nil {
		t.Fatal(err)
	}
	fixture.frontiers[send.event.From] = send.durableAt
	fixture.listen(t, send)
	if len(fixture.queued) != 0 || len(fixture.transport.inMemorySends) != 0 || !fixture.transport.state.isAcknowledged(key) {
		t.Fatal("restoration retried a Send whose acknowledgment was already durable")
	}
}

func TestInMemoryDurableDuplicateAcknowledgesKeyWithConflictingBody(t *testing.T) {
	fixture, send := newInMemoryRecoveryFixture(t), recoveryTestSend()
	key := send.event.messageKey()
	fixture.frontiers[send.event.From] = send.durableAt
	fixture.listen(t, send)
	fixture.send(t, send)
	fixture.admit(t, send)
	fixture.live[key.From] = false
	fixture.transport.crashParty(key.From)
	fixture.frontiers[send.event.To] = 3
	send.event.Body = encodeBody("different")
	scratch := newTransportState()
	scratch.publish(TransportInMemory, []transportSend{send})
	if err := fixture.transport.restoreParty(key.From, nil, scratch); err != nil {
		t.Fatal(err)
	}
	fixture.live[key.From] = true
	fixture.transport.resumeMatching()
	if len(fixture.queued) != 0 || fixture.acks[key] != 1 || len(fixture.transport.inMemorySends) != 0 {
		t.Fatal("durable duplicate was not acknowledged by key without reentering the actor")
	}
	if got := fixture.transport.received[key].receivedAt; got != 3 {
		t.Fatalf("duplicate changed the original receipt position to %d", got)
	}
}
