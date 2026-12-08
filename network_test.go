package dissy

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

const (
	networkParty1 ID = "party1"
	networkParty2 ID = "party2"
	networkMID    ID = "message"
)

type idleTestMachine struct{ Ports }

func (*idleTestMachine) Activate(*Schedule) {}

// idleTestLibrary provides a base for tests of wiring and storage alone.
func idleTestLibrary() *Library {
	library := NewLibrary()
	library.Register[idleTestMachine]("base")
	return library
}

type networkSender struct {
	Ports
	sent Once
}

type opaqueNetworkSender struct {
	Ports
	sent Once
	body Body
}

type terminatingNetworkSender struct {
	Ports
	sent Once
}

func (machine *terminatingNetworkSender) Activate(schedule *Schedule) {
	if machine.sent.First() {
		schedule.Send(networkParty2, networkMID, "last message")
		schedule.Terminate()
	}
}

func (machine *networkSender) Activate(schedule *Schedule) {
	if machine.sent.First() {
		schedule.Send(networkParty2, networkMID, "hello")
	}
}

func (machine *opaqueNetworkSender) Activate(schedule *Schedule) {
	if machine.sent.First() {
		machine.body = Body(`{ "value": 1 }`)
		schedule.Send(networkParty2, networkMID, machine.body)
		machine.body[len(machine.body)-3] = '9'
	}
}

type networkReceiver struct {
	Ports
	listened Once
}

type terminatingNetworkReceiver struct {
	Ports
	listened Once
}

func (machine *terminatingNetworkReceiver) Activate(schedule *Schedule) {
	if machine.listened.First() {
		schedule.ListenAs[string](networkParty1, networkMID)
		return
	}
	if _, received := machine.Messages.GetAs[string](networkParty1, networkMID); received {
		schedule.Terminate()
	}
}

type typedNetworkBody struct {
	Round uint64 `json:"round"`
	Vote  bool   `json:"vote"`
}

type typedNetworkReceiver struct {
	Ports
	listened Once
}

type untypedNetworkReceiver struct {
	Ports
	listened Once
}

func TestPartyIncomingKeepsFirstCandidateForOneMessageKey(t *testing.T) {
	message := Event{
		Kind: EventSend,
		From: Endpoint{SID: BaseSID, Party: networkParty1},
		To:   Endpoint{SID: BaseSID, Party: networkParty2},
		MID:  networkMID,
		Body: encodeBody("first"),
	}
	original := message
	party := &Party{incoming: make(map[SID]map[MessageKey]Event)}
	if !party.queueIncoming(original) {
		t.Fatal("first incoming candidate was not queued")
	}
	same := cloneEvent(message)
	if party.queueIncoming(same) {
		t.Fatal("identical pending candidate was queued twice")
	}

	conflicting := same
	conflicting.Body = encodeBody("second")
	if party.queueIncoming(conflicting) {
		t.Fatal("conflicting candidate replaced a pending message key")
	}

	got, found := party.takeIncomingMessage(message.messageKey())
	if !found || !equalEvents(got, original) {
		t.Fatalf("Party ingress = %+v, want the first candidate only", got)
	}
}

func (machine *typedNetworkReceiver) Activate(schedule *Schedule) {
	if machine.listened.First() {
		schedule.ListenAs[typedNetworkBody](networkParty1, networkMID)
	}
}

func (machine *untypedNetworkReceiver) Activate(schedule *Schedule) {
	if machine.listened.First() {
		schedule.Listen(networkParty1, networkMID)
	}
}

func TestTypedListenValidatesAndPreservesJSONValue(t *testing.T) {
	world := newPacketTestWorld(t)
	addNetworkParty(t, world, networkParty1, &networkSender{})
	receiverMachine := &typedNetworkReceiver{}
	receiver := addNetworkParty(t, world, networkParty2, receiverMachine)
	mustNetworkStep(t, world, receiver)

	rejected := []json.RawMessage{
		json.RawMessage(`{"round":`),
		json.RawMessage(`"not a typed body"`),
	}
	for _, body := range rejected {
		arriveAndAdmitClaimed(world, networkParty2, Packet{
			Kind: PacketMessage,
			SID:  receiver.SID,
			From: networkParty1,
			To:   networkParty2,
			MID:  networkMID,
			Body: body,
		})
		if _, received := receiverMachine.Messages.Get(networkParty1, networkMID); received {
			t.Fatalf("rejected body %s reached Messages", body)
		}
		if got := world.OpenListens(); len(got) != 1 || got[0] != networkMessageKey() {
			t.Fatalf("rejected body %s consumed the listen: %v", body, got)
		}
	}

	rawBody := json.RawMessage(`{ "vote": true, "round": 7, "note": "preserve me" }`)
	normalizedBody, err := normalizeJSON(rawBody)
	if err != nil {
		t.Fatal(err)
	}
	valid := Packet{
		Kind: PacketMessage,
		SID:  receiver.SID,
		From: networkParty1,
		To:   networkParty2,
		MID:  networkMID,
		Body: rawBody,
	}
	arriveAndAdmitClaimed(world, networkParty2, valid)
	if got, received := receiverMachine.Messages.Get(networkParty1, networkMID); !received || string(got) != string(normalizedBody) {
		t.Fatalf("opaque typed body = %s, %v; want normalized JSON %s", got, received, normalizedBody)
	} else {
		got[0] = '['
	}
	if got, received := receiverMachine.Messages.Get(networkParty1, networkMID); !received || string(got) != string(normalizedBody) {
		t.Fatalf("mutating Get result changed stored typed body to %s, %v", got, received)
	}
	if got, received := receiverMachine.Messages.GetAs[typedNetworkBody](networkParty1, networkMID); !received || got != (typedNetworkBody{Round: 7, Vote: true}) {
		t.Fatalf("typed body = %+v, %v; want round 7 vote true", got, received)
	}
	if got, received := receiverMachine.Messages.GetAs[map[string]any](networkParty1, networkMID); !received || got["note"] != "preserve me" {
		t.Fatalf("alternate interpretation = %#v, %v; want preserved note", got, received)
	}
	history := world.History(receiver)
	receive := history[len(history)-1]
	if receive.Kind != EventReceive || string(receive.Body) != string(normalizedBody) {
		t.Fatalf("typed receive did not retain its raw body: %+v", receive)
	}

	ack := ackPacketKey(networkMessageKey())
	if err := world.AttemptDelivery(ack); err != nil {
		t.Fatal(err)
	}
	whitespaceDuplicate := valid
	whitespaceDuplicate.Body = json.RawMessage(`{"vote":true,"round":7,"note":"preserve me"}`)
	arriveAndAdmitClaimed(world, networkParty2, whitespaceDuplicate)
	if pending := world.PendingPackets(); len(pending) != 1 || pending[0] != ack {
		t.Fatalf("whitespace-only duplicate pending = %v, want a fresh ACK", pending)
	}
	if err := world.AttemptDelivery(ack); err != nil {
		t.Fatal(err)
	}
	reordered := valid
	reordered.Body = json.RawMessage(`{"round":7,"vote":true,"note":"preserve me"}`)
	arriveAndAdmitClaimed(world, networkParty2, reordered)
	if pending := world.PendingPackets(); len(pending) != 1 || pending[0] != ack {
		t.Fatalf("reordered duplicate pending = %v, want a fresh ACK", pending)
	}
	if history := world.History(receiver); countEventKind(history, EventReceive) != 1 {
		t.Fatalf("duplicate entered history again: %+v", history)
	}
}

func TestPlainListenAcceptsEveryValidJSONShape(t *testing.T) {
	cases := []struct {
		name string
		body json.RawMessage
	}{
		{name: "object", body: json.RawMessage(`{ "value": 1 }`)},
		{name: "array", body: json.RawMessage(`[true, null, "x"]`)},
		{name: "string", body: json.RawMessage(`"hello"`)},
		{name: "number", body: json.RawMessage(`17`)},
		{name: "boolean", body: json.RawMessage(`false`)},
		{name: "null", body: json.RawMessage(`null`)},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			world := newPacketTestWorld(t)
			addNetworkParty(t, world, networkParty1, &networkSender{})
			receiverMachine := &untypedNetworkReceiver{}
			receiver := addNetworkParty(t, world, networkParty2, receiverMachine)
			mustNetworkStep(t, world, receiver)

			arriveAndAdmitClaimed(world, networkParty2, Packet{
				Kind: PacketMessage,
				SID:  receiver.SID,
				From: networkParty1,
				To:   networkParty2,
				MID:  networkMID,
				Body: testCase.body,
			})
			normalized, err := normalizeJSON(testCase.body)
			if err != nil {
				t.Fatal(err)
			}
			got, received := receiverMachine.Messages.Get(networkParty1, networkMID)
			if !received || string(got) != string(normalized) {
				t.Fatalf("opaque body = %s, %v; want %s, true", got, received, normalized)
			}
			got[0] = 'x'
			if again, ok := receiverMachine.Messages.Get(networkParty1, networkMID); !ok || string(again) != string(normalized) {
				t.Fatalf("mutating Get result changed stored body to %s, %v", again, ok)
			}
		})
	}
}

func TestSendNormalizesOpaqueBodyWithoutWrapping(t *testing.T) {
	world := NewTestParties()
	sender := addInMemoryNetworkParty(t, world, networkParty1, &opaqueNetworkSender{})
	receiverMachine := &untypedNetworkReceiver{}
	receiver := addInMemoryNetworkParty(t, world, networkParty2, receiverMachine)
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)

	want := `{"value":1}`
	outgoing := world.Outgoing()
	if len(outgoing) != 1 || string(outgoing[0].Body) != want {
		t.Fatalf("opaque Send body = %+v; want normalized JSON %s", outgoing, want)
	}
	key := networkMessageKey()
	if err := world.Deliver(key); err != nil {
		t.Fatal(err)
	}
	if got, ok := receiverMachine.Messages.Get(networkParty1, networkMID); !ok || string(got) != want {
		t.Fatalf("received opaque Send = %s, %v; want %s, true", got, ok, want)
	}
}

func countEventKind(events []Event, kind EventKind) int {
	count := 0
	for _, event := range events {
		if event.Kind == kind {
			count++
		}
	}
	return count
}

func TestInMemoryTransportDeliversExactlyOnceWithoutPacketsOrACKs(t *testing.T) {
	world := NewTestParties()
	sender := addInMemoryNetworkParty(t, world, networkParty1, &networkSender{})
	receiverMachine := &networkReceiver{}
	receiver := addInMemoryNetworkParty(t, world, networkParty2, receiverMachine)
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)

	key := networkMessageKey()
	if got := world.Deliverable(); len(got) != 1 || got[0] != key {
		t.Fatalf("deliverable = %+v, want only %s", got, key)
	}
	if got := world.PendingPackets(); len(got) != 0 {
		t.Fatalf("in-memory transport created packets: %+v", got)
	}
	if got := world.OutgoingPackets(); len(got) != 0 {
		t.Fatalf("in-memory transport retained wire packets: %+v", got)
	}

	if err := world.Deliver(key); err != nil {
		t.Fatal(err)
	}
	if body, ok := receiverMachine.Messages.GetAs[string](networkParty1, networkMID); !ok || body != "hello" {
		t.Fatalf("in-memory body = %q, %v; want hello, true", body, ok)
	}
	if got := len(world.parties[networkParty2].incoming); got != 0 {
		t.Fatalf("Party incoming retained %d messages after routing, want 0", got)
	}
	if err := world.Deliver(key); err == nil {
		t.Fatal("in-memory transport delivered the same message twice")
	}
	if got := world.PendingPackets(); len(got) != 0 {
		t.Fatalf("in-memory delivery created an ACK: %+v", got)
	}
	if got := world.Acknowledged(); len(got) != 0 {
		t.Fatalf("in-memory delivery recorded transport acknowledgements: %+v", got)
	}
}

func TestInMemoryTransportDoesNotOfferBodyRejectedByTypedListen(t *testing.T) {
	world := NewTestParties()
	sender := addInMemoryNetworkParty(t, world, networkParty1, &networkSender{})
	receiver := addInMemoryNetworkParty(t, world, networkParty2, &typedNetworkReceiver{})
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)

	key := networkMessageKey()
	if deliverable := world.Deliverable(); len(deliverable) != 0 {
		t.Fatalf("wrongly typed message was offered for delivery: %v", deliverable)
	}
	if err := world.Deliver(key); err == nil {
		t.Fatal("wrongly typed message was delivered")
	}
	if listens := world.OpenListens(); len(listens) != 1 || listens[0] != key {
		t.Fatalf("wrongly typed message changed the receiver's Listen: %v", listens)
	}
	if outgoing := world.Outgoing(); len(outgoing) != 1 || outgoing[0].messageKey() != key {
		t.Fatalf("wrongly typed message stopped being pending: %+v", outgoing)
	}
}

func TestTransportCanAcknowledgeSendCommittedBeforeTermination(t *testing.T) {
	world := newPacketTestWorld(t)
	sender := addNetworkParty(t, world, networkParty1, &terminatingNetworkSender{})
	receiver := addNetworkParty(t, world, networkParty2, &networkReceiver{})
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)
	if !world.Terminated(sender) {
		t.Fatal("sender did not terminate after committing its final send")
	}

	message := messagePacketKey(networkMessageKey())
	if err := world.AttemptDelivery(message); err != nil {
		t.Fatal(err)
	}
	if err := world.AttemptDelivery(ackPacketKey(networkMessageKey())); err != nil {
		t.Fatal(err)
	}
	if got := world.Acknowledged(); len(got) != 1 || got[0] != networkMessageKey() {
		t.Fatalf("terminated sender acknowledgements = %v, want final message acknowledged", got)
	}
}

func TestDuplicateAfterReceiverTerminationRegeneratesLostACK(t *testing.T) {
	world := newPacketTestWorld(t, withTestPacketDropper(func(packet Packet) bool {
		return packet.Kind == PacketACK
	}))
	sender := addNetworkParty(t, world, networkParty1, &networkSender{})
	receiver := addNetworkParty(t, world, networkParty2, &terminatingNetworkReceiver{})
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)

	messageKey := networkMessageKey()
	if err := world.AttemptDelivery(messagePacketKey(messageKey)); err != nil {
		t.Fatal(err)
	}
	ackKey := ackPacketKey(messageKey)
	if err := world.AttemptDelivery(ackKey); err != nil {
		t.Fatal(err)
	}
	if err := world.Step(receiver); err != nil {
		t.Fatal(err)
	}
	if !world.Terminated(receiver) {
		t.Fatal("receiver did not terminate after accepting the message")
	}

	world.ArrivalFrom(networkParty1, networkParty2,
		NewMessagePacket(BaseSID, networkParty1, networkParty2, networkMID, "hello"))
	foundACK := false
	for _, pending := range world.PendingPackets() {
		if pending == ackKey {
			foundACK = true
		}
	}
	if !foundACK {
		t.Fatal("duplicate after termination did not regenerate the lost ACK")
	}
	if history := world.History(receiver); countEventKind(history, EventReceive) != 1 {
		t.Fatalf("duplicate after termination entered Actor history: %+v", history)
	}
}

func (machine *networkReceiver) Activate(schedule *Schedule) {
	if machine.listened.First() {
		schedule.ListenAs[string](networkParty1, networkMID)
	}
}

func TestMessageAndACKUseTheSamePacketBoundary(t *testing.T) {
	var attempts []Packet
	world, sender, receiver, receiverMachine := newNetworkWorld(t, withTestPacketDropper(func(packet Packet) bool {
		packet.Body = slices.Clone(packet.Body)
		attempts = append(attempts, packet)
		return false
	}))
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)

	messageKey := networkMessageKey()
	messagePacket := messagePacketKey(messageKey)
	if err := world.AttemptDelivery(messagePacket); err != nil {
		t.Fatal(err)
	}

	if len(attempts) != 1 || attempts[0].Kind != PacketMessage {
		t.Fatalf("attempts after message = %+v, want one message", attempts)
	}
	if body, ok := receiverMachine.Messages.GetAs[string](networkParty1, networkMID); !ok || body != "hello" {
		t.Fatalf("received body = %q, %v; want hello, true", body, ok)
	}
	if got := world.PendingPackets(); !slices.Contains(got, messagePacket) || !slices.Contains(got, ackPacketKey(messageKey)) {
		t.Fatalf("pending after message = %+v, want message and ACK", got)
	}

	if err := world.AttemptDelivery(ackPacketKey(messageKey)); err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 2 || attempts[1].Kind != PacketACK {
		t.Fatalf("attempts after ACK = %+v, want message then ACK", attempts)
	}
	if got := world.PendingPackets(); len(got) != 0 {
		t.Fatalf("pending after acknowledged delivery = %+v, want none", got)
	}
	if got := world.Acknowledged(); len(got) != 1 || got[0] != messageKey {
		t.Fatalf("acknowledged = %+v, want %s", got, messageKey)
	}
	if outgoing := world.Outgoing(); len(outgoing) != 0 {
		t.Fatalf("protocol-level outgoing after ACK = %+v, want empty", outgoing)
	}
	if packets := world.OutgoingPackets(); len(packets) != 1 || packets[0].Kind != PacketMessage {
		t.Fatalf("retained packets after ACK = %+v, want the data packet only", packets)
	}
	if listens := world.OpenListens(); len(listens) != 0 {
		t.Fatalf("open listens after delivery = %+v, want empty", listens)
	}
	if !world.Stepable(receiver) {
		t.Fatal("accepted remote message did not make the receiver stepable")
	}
}

func TestLostACKIsRegeneratedOnlyByDuplicateMessage(t *testing.T) {
	var attempt int
	now := time.Unix(1_000, 0)
	dropped := make([]PacketKind, 0, 2)
	world, sender, receiver, receiverMachine := newNetworkWorld(t,
		withTestClock(func() time.Time { return now }),
		withTestPacketDropper(func(packet Packet) bool {
			attempt++
			// Drop the first data attempt and the first ACK attempt. No ACK
			// retries autonomously; the next data arrival creates a fresh one.
			drop := attempt == 1 || attempt == 3
			if drop {
				dropped = append(dropped, packet.Kind)
			}
			return drop
		}),
	)
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)

	messageKey := networkMessageKey()
	messagePacket := messagePacketKey(messageKey)
	ackPacket := ackPacketKey(messageKey)

	if err := world.AttemptDelivery(messagePacket); err != nil {
		t.Fatal(err)
	}
	if _, received := receiverMachine.Messages.GetAs[string](networkParty1, networkMID); received {
		t.Fatal("dropped data reached the state machine")
	}
	if got := world.PendingPackets(); len(got) != 1 || got[0] != messagePacket {
		t.Fatalf("pending after lost data = %+v, want only data", got)
	}
	if got := world.DuePackets(); len(got) != 0 {
		t.Fatalf("data retry became due before 10 ms: %+v", got)
	}

	now = now.Add(10 * time.Millisecond)
	if err := world.AttemptDelivery(messagePacket); err != nil {
		t.Fatal(err)
	}
	if err := world.AttemptDelivery(ackPacket); err != nil {
		t.Fatal(err)
	}
	if got := world.PendingPackets(); len(got) != 1 || got[0] != messagePacket {
		t.Fatalf("pending after lost ACK = %+v, want only data", got)
	}
	if got := world.Acknowledged(); len(got) != 0 {
		t.Fatalf("lost ACK acknowledged messages: %+v", got)
	}

	now = now.Add(20 * time.Millisecond)
	if err := world.AttemptDelivery(messagePacket); err != nil {
		t.Fatal(err)
	}
	if got := world.PendingPackets(); !slices.Contains(got, messagePacket) || !slices.Contains(got, ackPacket) {
		t.Fatalf("duplicate did not regenerate ACK: %+v", got)
	}
	if err := world.AttemptDelivery(ackPacket); err != nil {
		t.Fatal(err)
	}

	if got := world.PendingPackets(); len(got) != 0 {
		t.Fatalf("pending after second ACK succeeded = %+v", got)
	}
	if want := []PacketKind{PacketMessage, PacketACK}; !slices.Equal(dropped, want) {
		t.Fatalf("dropped kinds = %v, want %v", dropped, want)
	}
	history := world.History(receiver)
	receives := 0
	for _, event := range history {
		if event.Kind == EventReceive {
			receives++
		}
	}
	if receives != 1 {
		t.Fatalf("receiver history contains %d receives, want exactly one: %+v", receives, history)
	}
}

func TestDataRetryBackoffIsPerMessageAndCapped(t *testing.T) {
	now := time.Unix(2_000, 0)
	attempts := 0
	world, sender, receiver, _ := newNetworkWorld(t,
		withTestClock(func() time.Time { return now }),
		withTestPacketDropper(func(Packet) bool {
			attempts++
			return true
		}),
	)
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)
	key := messagePacketKey(networkMessageKey())
	wantDelays := []time.Duration{
		10 * time.Millisecond,
		20 * time.Millisecond,
		40 * time.Millisecond,
		80 * time.Millisecond,
		160 * time.Millisecond,
		320 * time.Millisecond,
		640 * time.Millisecond,
		1280 * time.Millisecond,
		2560 * time.Millisecond,
		5120 * time.Millisecond,
		10240 * time.Millisecond,
		20480 * time.Millisecond,
		40960 * time.Millisecond,
		time.Minute,
		time.Minute,
	}

	for index, wantDelay := range wantDelays {
		if err := world.AttemptDelivery(key); err != nil {
			t.Fatalf("attempt %d: %v", index+1, err)
		}
		state, exists := world.party(key.From).transport.transportRuntime().state.packet(key)
		if !exists {
			t.Fatalf("attempt %d removed the data packet", index+1)
		}
		if got := state.nextAttempt.Sub(now); got != wantDelay {
			t.Fatalf("attempt %d delay = %s, want %s", index+1, got, wantDelay)
		}
		if err := world.AttemptDelivery(key); err == nil {
			t.Fatalf("attempt %d ignored active backoff", index+1)
		}
		if attempts != index+1 {
			t.Fatalf("early retry reached network: attempts=%d, want %d", attempts, index+1)
		}
		now = now.Add(wantDelay)
	}
}

type reverseSameMIDReceiver struct {
	Ports
	listened Once
	replied  Once
}

func (machine *reverseSameMIDReceiver) Activate(schedule *Schedule) {
	if machine.listened.First() {
		schedule.ListenAs[string](networkParty1, networkMID)
		return
	}
	if _, received := machine.Messages.GetAs[string](networkParty1, networkMID); received && machine.replied.First() {
		schedule.Send(networkParty1, networkMID, "ordinary reverse message")
	}
}

func TestPacketKindPreventsACKFromCollidingWithReverseMessage(t *testing.T) {
	world := newPacketTestWorld(t)
	sender := addNetworkParty(t, world, networkParty1, &networkSender{})
	receiver := addNetworkParty(t, world, networkParty2, &reverseSameMIDReceiver{})
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)

	messageKey := networkMessageKey()
	if err := world.AttemptDelivery(messagePacketKey(messageKey)); err != nil {
		t.Fatal(err)
	}
	mustNetworkStep(t, world, receiver)

	ackKey := ackPacketKey(messageKey)
	reverseKey := PacketKey{
		Kind: PacketMessage,
		SID:  messageKey.SID,
		From: networkParty2,
		To:   networkParty1,
		MID:  networkMID,
	}
	packets := world.party(networkParty2).transport.transportRuntime().state.packetSnapshot()
	if _, exists := packets[ackKey]; !exists {
		t.Fatalf("receiver is missing ACK packet %s", ackKey)
	}
	if _, exists := packets[reverseKey]; !exists {
		t.Fatalf("receiver is missing reverse message packet %s", reverseKey)
	}
	fromReceiver := 0
	for key := range packets {
		if key.From == networkParty2 {
			fromReceiver++
		}
	}
	if fromReceiver != 2 {
		t.Fatalf("Transport packets from receiver = %d in %+v, want distinct ACK and message", fromReceiver, packets)
	}
}

type unknownReceiverSender struct {
	Ports
	sent Once
}

func (machine *unknownReceiverSender) Activate(schedule *Schedule) {
	if machine.sent.First() {
		schedule.Send("party3", networkMID, "nowhere")
	}
}

func TestAttemptToUnknownReceiverDropsAndRemainsPending(t *testing.T) {
	attempts := 0
	world := newPacketTestWorld(t, withTestPacketDropper(func(Packet) bool {
		attempts++
		return false
	}))
	sender := addNetworkParty(t, world, networkParty1, &unknownReceiverSender{})
	mustNetworkStep(t, world, sender)

	pending := world.PendingPackets()
	if len(pending) != 1 {
		t.Fatalf("pending = %+v, want one message to unknown party", pending)
	}
	if err := world.AttemptDelivery(pending[0]); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Fatalf("network attempts = %d, want 1", attempts)
	}
	if got := world.PendingPackets(); len(got) != 1 || got[0] != pending[0] {
		t.Fatalf("unknown-recipient attempt changed pending queue: %+v", got)
	}
}

type networkSelfSender struct {
	Ports
	sent Once
}

type typedNetworkSelfSender struct {
	Ports
	sent Once
}

func (machine *typedNetworkSelfSender) Activate(schedule *Schedule) {
	if machine.sent.First() {
		schedule.ListenAs[typedNetworkBody](machine.Me(), networkMID)
		schedule.Send(machine.Me(), networkMID, typedNetworkBody{Round: 3, Vote: true})
	}
}

func TestExplicitTypedSelfListenUsesItsAdmissionCodec(t *testing.T) {
	world := newPacketTestWorld(t)
	machine := &typedNetworkSelfSender{}
	endpoint := addNetworkParty(t, world, networkParty1, machine)
	mustNetworkStep(t, world, endpoint)

	if got, ok := machine.Messages.GetAs[typedNetworkBody](networkParty1, networkMID); !ok || got != (typedNetworkBody{Round: 3, Vote: true}) {
		t.Fatalf("typed self-message = %+v, %v", got, ok)
	}
	history := world.History(endpoint)
	if history[len(history)-1].Kind != EventReceive {
		t.Fatalf("typed self receive = %+v", history[len(history)-1])
	}
	got, ok := machine.Messages.GetAs[map[string]any](networkParty1, networkMID)
	if !ok || got["round"] != float64(3) || got["vote"] != true {
		t.Fatalf("self-message interpreted as map = %#v, %v; want round 3 vote true", got, ok)
	}
}

func (machine *networkSelfSender) Activate(schedule *Schedule) {
	if machine.sent.First() {
		schedule.ListenAs[string](machine.Me(), networkMID)
		schedule.Send(machine.Me(), networkMID, "local")
	}
}

func TestSelfSendBypassesPacketNetwork(t *testing.T) {
	attempts := 0
	world := newPacketTestWorld(t, withTestPacketDropper(func(Packet) bool {
		attempts++
		return false
	}))
	machine := &networkSelfSender{}
	endpoint := addNetworkParty(t, world, networkParty1, machine)

	mustNetworkStep(t, world, endpoint)

	if attempts != 0 {
		t.Fatalf("self-send made %d packet attempts, want 0", attempts)
	}
	if body, ok := machine.Messages.GetAs[string](networkParty1, networkMID); !ok || body != "local" {
		t.Fatalf("self-received body = %q, %v; want local, true", body, ok)
	}
	if got := len(world.parties[networkParty1].incoming); got != 0 {
		t.Fatalf("Party incoming retained %d self-messages after routing, want 0", got)
	}
}

func TestArrivalDropsMalformedMisaddressedAndUnlistenedPackets(t *testing.T) {
	world, _, receiver, receiverMachine := newNetworkWorld(t)
	mustNetworkStep(t, world, receiver)

	valid := NewMessagePacket(receiver.SID, networkParty1, networkParty2, networkMID, "accepted")
	cases := []struct {
		at     ID
		packet Packet
	}{
		{networkParty2, NewMessagePacket("/other", networkParty1, networkParty2, networkMID, "wrong session")},
		{networkParty1, valid},
		{networkParty2, NewMessagePacket(receiver.SID, networkParty1, networkParty2, "other", "not listened for")},
		{networkParty2, NewMessagePacket("invalid", networkParty1, networkParty2, networkMID, "invalid sid")},
		{networkParty2, NewMessagePacket(receiver.SID, "not-valid", networkParty2, networkMID, "invalid sender")},
		{"party3", NewMessagePacket(receiver.SID, networkParty1, "party3", networkMID, "unknown receiver")},
		{networkParty2, Packet{Kind: PacketMessage, SID: receiver.SID, From: networkParty1, To: networkParty2, MID: networkMID, Body: json.RawMessage("17")}},
		{networkParty2, Packet{Kind: PacketMessage, SID: receiver.SID, From: networkParty1, To: networkParty2, MID: networkMID, Body: json.RawMessage("not-json")}},
	}
	for _, testCase := range cases {
		arriveAndAdmitClaimed(world, testCase.at, testCase.packet)
	}

	if _, ok := receiverMachine.Messages.GetAs[string](networkParty1, networkMID); ok {
		t.Fatal("an unacceptable packet reached Messages")
	}
	if got := len(world.OpenListens()); got != 1 {
		t.Fatalf("unacceptable packets changed open-listen count to %d, want 1", got)
	}
	if got := world.PendingPackets(); len(got) != 0 {
		t.Fatalf("unacceptable packets generated outgoing packets: %+v", got)
	}

	arriveAndAdmitClaimed(world, networkParty2, valid)
	if body, ok := receiverMachine.Messages.GetAs[string](networkParty1, networkMID); !ok || body != "accepted" {
		t.Fatalf("received body = %q, %v; want accepted, true", body, ok)
	}
	if got := len(world.parties[networkParty2].incoming); got != 0 {
		t.Fatalf("Party incoming retained %d network messages after routing, want 0", got)
	}
	if got := world.PendingPackets(); len(got) != 1 || got[0].Kind != PacketACK {
		t.Fatalf("valid arrival pending = %+v, want one ACK", got)
	}
}

func TestDurableDuplicateAcknowledgesKeyWithoutInspectingBody(t *testing.T) {
	world, _, receiver, machine := newNetworkWorld(t)
	mustNetworkStep(t, world, receiver)
	messageKey := networkMessageKey()

	arriveAndAdmitClaimed(world, networkParty2, NewMessagePacket(receiver.SID, networkParty1, networkParty2, networkMID, "first"))
	ack := ackPacketKey(messageKey)
	for _, body := range []Body{encodeBody("different"), encodeBody(17), Body("not JSON"), nil} {
		if err := world.AttemptDelivery(ack); err != nil {
			t.Fatal(err)
		}
		duplicate := Packet{Kind: PacketMessage, SID: receiver.SID, From: networkParty1, To: networkParty2, MID: networkMID, Body: body}
		arriveAndAdmitClaimed(world, networkParty2, duplicate)
		if got := world.PendingPackets(); len(got) != 1 || got[0] != ack {
			t.Fatalf("duplicate body %q pending = %+v, want ACK by key", body, got)
		}
	}
	if body, ok := machine.Messages.GetAs[string](networkParty1, networkMID); !ok || body != "first" {
		t.Fatalf("duplicates changed original body to %q, %v", body, ok)
	}
	if count := countEventKind(world.History(receiver), EventReceive); count != 1 {
		t.Fatalf("duplicate body entered history: %d Receives", count)
	}
}

func TestPacketArrivalWaitsForExplicitReceiveBeforeACK(t *testing.T) {
	world, sender, receiver, receiverMachine := newNetworkWorld(t)
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)
	packet := NewMessagePacket(receiver.SID, networkParty1, networkParty2, networkMID, "hello")
	world.ArrivalFrom(networkParty1, networkParty2, packet)
	world.ArrivalFrom(networkParty1, networkParty2, packet)
	conflicting := packet
	conflicting.Body = encodeBody("changed")
	world.ArrivalFrom(networkParty1, networkParty2, conflicting)
	party := world.party(networkParty2)
	if incoming := party.Incoming(); len(incoming) != 1 || string(incoming[0].Body) != `"hello"` {
		t.Fatalf("matched duplicate candidates = %+v, want original message only", incoming)
	}
	if _, received := receiverMachine.Messages.Get(networkParty1, networkMID); received {
		t.Fatal("physical arrival bypassed explicit Receive")
	}
	if history := world.History(receiver); countEventKind(history, EventReceive) != 0 {
		t.Fatalf("pending arrival already in Actor history: %+v", history)
	}
	for _, key := range world.PendingPackets() {
		if key.Kind == PacketACK {
			t.Fatalf("pending, unadmitted message produced ACK %s", key)
		}
	}
	if err := party.Receive(networkMessageKey()); err != nil {
		t.Fatal(err)
	}
	if pending := world.PendingPackets(); !slices.Contains(pending, ackPacketKey(networkMessageKey())) {
		t.Fatalf("admission without configured persistence did not produce ACK: %+v", pending)
	}
	if history := world.History(receiver); countEventKind(history, EventReceive) != 1 {
		t.Fatalf("explicit Receive history = %+v", history)
	}
}

func TestInvalidACKsAreIgnoredAndNeverACKed(t *testing.T) {
	world, sender, receiver, _ := newNetworkWorld(t)
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)

	messageKey := networkMessageKey()
	badBody := Packet{Kind: PacketACK, SID: messageKey.SID, From: messageKey.To, To: messageKey.From, MID: messageKey.MID, Body: json.RawMessage(`"body"`)}
	wrongMID := Packet{Kind: PacketACK, SID: messageKey.SID, From: messageKey.To, To: messageKey.From, MID: "other"}
	arriveAndAdmitClaimed(world, networkParty1, badBody)
	arriveAndAdmitClaimed(world, networkParty1, wrongMID)

	if got := world.Acknowledged(); len(got) != 0 {
		t.Fatalf("invalid ACKs acknowledged messages: %+v", got)
	}
	if got := world.PendingPackets(); len(got) != 1 || got[0] != messagePacketKey(messageKey) {
		t.Fatalf("invalid ACKs changed pending queue: %+v", got)
	}
}

func TestArrivalFromTrustsAuthenticatedPeerMetadataForACK(t *testing.T) {
	world, sender, receiver, _ := newNetworkWorld(t)
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)
	messageKey := networkMessageKey()

	// This boundary-level test supplies the peer metadata that a real
	// PacketConn derives from mutual TLS. ArrivalFrom deliberately trusts that
	// metadata and checks the packet's claimed endpoints against it.
	arriveAndAdmitClaimed(world, networkParty1, Packet{
		Kind: PacketACK,
		SID:  messageKey.SID,
		From: messageKey.To,
		To:   messageKey.From,
		MID:  messageKey.MID,
	})

	if got := world.Acknowledged(); len(got) != 1 || got[0] != messageKey {
		t.Fatalf("well-formed ACK with matching peer metadata was not recorded: %+v", got)
	}
	receiverActor := world.actor(receiver)
	receiverActor.mu.Lock()
	_, received := receiverActor.messages.values[localMessageKey{from: networkParty1, mid: networkMID}]
	receiverActor.mu.Unlock()
	if received {
		t.Fatal("ACK delivered the data packet")
	}
	if got := world.PendingPackets(); len(got) != 0 {
		t.Fatalf("accepted ACK left pending packets: %+v", got)
	}
}

type blockingPacketNetwork struct {
	entered chan struct{}
	release chan struct{}
}

func (network *blockingPacketNetwork) send(Packet) {
	close(network.entered)
	<-network.release
}

func TestRetryWaitStartsAfterHandoffAndExcludesConcurrentAttempt(t *testing.T) {
	now := time.Unix(3_000, 0)
	world, sender, receiver, _ := newNetworkWorld(t, withTestClock(func() time.Time { return now }))
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)
	network := &blockingPacketNetwork{entered: make(chan struct{}), release: make(chan struct{})}
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(network.release) }) })
	transport := world.party(networkParty1).transport.transportRuntime()
	transport.setNetwork(network)
	key := messagePacketKey(networkMessageKey())
	done := make(chan error, 1)
	go func() { done <- world.AttemptDelivery(key) }()
	select {
	case <-network.entered:
	case <-time.After(time.Second):
		t.Fatal("delivery attempt did not reach network")
	}

	// The handoff outlasts even the maximum backoff. It still owns this key.
	now = now.Add(2 * time.Minute)
	if err := world.AttemptDelivery(key); err == nil {
		t.Fatal("a second attempt overlapped the active message transfer")
	}
	if due := world.DuePackets(); slices.Contains(due, key) {
		t.Fatalf("active message was offered as another delivery action: %v", due)
	}
	release.Do(func() { close(network.release) })
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("delivery attempt did not complete")
	}
	outgoing, _ := transport.state.packet(key)
	if outgoing.inFlight || outgoing.attempts != 1 || outgoing.nextAttempt != now.Add(10*time.Millisecond) {
		t.Fatalf("completed attempt = %+v; want idle, one attempt, retry 10ms after completion", outgoing)
	}
	if err := world.AttemptDelivery(key); err == nil {
		t.Fatal("retry ignored the wait following a slow handoff")
	}
	now = now.Add(10 * time.Millisecond)
	if due := world.DuePackets(); !slices.Contains(due, key) {
		t.Fatalf("retry did not become due after its completion-based wait: %v", due)
	}
}

func TestNetworkHandoffDoesNotHoldActionBarrier(t *testing.T) {
	world, sender, receiver, _ := newNetworkWorld(t)
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)
	network := &blockingPacketNetwork{entered: make(chan struct{}), release: make(chan struct{})}
	world.party(networkParty1).transport.transportRuntime().setNetwork(network)

	attemptDone := make(chan error, 1)
	go func() { attemptDone <- world.AttemptDelivery(messagePacketKey(networkMessageKey())) }()
	<-network.entered

	stepDone := make(chan error, 1)
	go func() { stepDone <- world.Step(receiver) }()
	select {
	case err := <-stepDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("blocked network handoff retained the world action lock")
	}

	close(network.release)
	if err := <-attemptDone; err != nil {
		t.Fatal(err)
	}
}

type blockingNetworkReceiver struct {
	Ports
	listened Once
	entered  chan struct{}
	release  chan struct{}
}

func (machine *blockingNetworkReceiver) Activate(schedule *Schedule) {
	if machine.listened.First() {
		schedule.ListenAs[string](networkParty1, networkMID)
		return
	}
	_, _ = machine.Messages.GetAs[string](networkParty1, networkMID)
	close(machine.entered)
	<-machine.release
}

func TestArrivalQueuesAtPartyDuringAtomicActivation(t *testing.T) {
	world := NewTestParties()
	receiverMachine := &blockingNetworkReceiver{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	addNetworkParty(t, world, networkParty1, &networkSender{})
	receiver := addNetworkParty(t, world, networkParty2, receiverMachine)
	mustNetworkStep(t, world, receiver)

	stepDone := make(chan error, 1)
	go func() { stepDone <- world.Step(receiver) }()
	<-receiverMachine.entered

	arrivalDone := make(chan struct{})
	go func() {
		world.ArrivalFrom(networkParty1, networkParty2, NewMessagePacket(receiver.SID, networkParty1, networkParty2, networkMID, "after activation"))
		close(arrivalDone)
	}()
	select {
	case <-arrivalDone:
		// Physical arrival is allowed while Activate runs; Actor admission is not.
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Arrival did not return after queuing at the Party boundary")
	}
	party := world.party(networkParty2)
	party.mu.RLock()
	pending := len(party.incoming[receiver.SID])
	party.mu.RUnlock()
	if pending != 1 {
		t.Fatalf("Party ingress holds %d messages during Activate, want 1", pending)
	}

	close(receiverMachine.release)
	if err := <-stepDone; err != nil {
		t.Fatal(err)
	}
	if _, received := receiverMachine.Messages.Get(networkParty1, networkMID); received {
		t.Fatal("finishing Activate implicitly admitted an incoming message")
	}
	if err := party.Receive(networkMessageKey()); err != nil {
		t.Fatal(err)
	}

	if body, ok := receiverMachine.Messages.GetAs[string](networkParty1, networkMID); !ok || body != "after activation" {
		t.Fatalf("received body = %q, %v; want after activation, true", body, ok)
	}
	if !world.Stepable(receiver) {
		t.Fatal("Arrival after the silent activation did not make the receiver stepable")
	}
}

func networkMessageKey() MessageKey {
	return MessageKey{SID: BaseSID, From: networkParty1, To: networkParty2, MID: networkMID}
}

func arriveAndAdmitClaimed(world *TestParties, at ID, packet Packet) {
	world.ArrivalFrom(packet.From, at, packet)
	// Transport-refinement fixtures explicitly choose eager admission. Tests of
	// the scheduling boundary call ArrivalFrom directly and select Receive later.
	if party := world.party(at); party != nil {
		for _, key := range party.Receivable() {
			if err := party.Receive(key); err != nil {
				panic(fmt.Sprintf("test scheduler Receive: %v", err))
			}
		}
	}
}

func messagePacketKey(key MessageKey) PacketKey {
	return PacketKey{Kind: PacketMessage, SID: key.SID, From: key.From, To: key.To, MID: key.MID}
}

func ackPacketKey(key MessageKey) PacketKey {
	return PacketKey{Kind: PacketACK, SID: key.SID, From: key.To, To: key.From, MID: key.MID}
}

type packetTestOption func(*TestParties, *packetTestNetwork)

func withTestClock(now func() time.Time) packetTestOption {
	return func(world *TestParties, _ *packetTestNetwork) { world.now = now }
}

func withTestPacketDropper(dropper func(Packet) bool) packetTestOption {
	return func(_ *TestParties, network *packetTestNetwork) { network.dropper = dropper }
}

type packetTestNetwork struct {
	world   *TestParties
	dropper func(Packet) bool
	mu      sync.Mutex
}

func (network *packetTestNetwork) send(packet Packet) {
	network.mu.Lock()
	drop := network.dropper != nil && network.dropper(packet)
	network.mu.Unlock()
	if !drop {
		arriveAndAdmitClaimed(network.world, packet.To, packet)
	}
}

// This fixture wiring belongs to tests, not the World composition facade.
var packetTestNetworks sync.Map // map[*TestParties]*packetTestNetwork

func newPacketTestWorld(t *testing.T, options ...packetTestOption) *TestParties {
	t.Helper()
	world := NewTestParties()
	network := attachPacketTestNetwork(t, world)
	for _, option := range options {
		option(world, network)
	}
	return world
}

func attachPacketTestNetwork(t *testing.T, world *TestParties) *packetTestNetwork {
	t.Helper()
	network := &packetTestNetwork{world: world}
	packetTestNetworks.Store(world, network)
	t.Cleanup(func() { packetTestNetworks.Delete(world) })
	return network
}

func TestFailedDomainDoesNotAdvertiseExecutableActions(t *testing.T) {
	world := NewTestParties(withFixtureClock(func() time.Time {
		t.Fatal("DuePackets consulted the clock after World failure")
		return time.Time{}
	}))
	library := NewLibrary()
	library.RegisterFactory("base", func() StateMachine { return NewManualStateMachine() })
	if _, err := world.AddConfiguredParty(PartyConfig{
		Me:        networkParty1,
		Transport: TransportInMemory,
		Corrupted: true,
	}, library, nil); err != nil {
		t.Fatal(err)
	}
	endpoint := Endpoint{SID: BaseSID, Party: networkParty1}
	if !world.Controlled(endpoint) {
		t.Fatal("manual Actor was not controlled before failure")
	}

	world.domain.requestFailure(fmt.Errorf("test failure"))
	world.domain.finishFailure()
	if world.Controlled(endpoint) {
		t.Fatal("failed World still advertised an external instruction action")
	}
	if due := world.DuePackets(); len(due) != 0 {
		t.Fatalf("failed World still advertised packet attempts: %v", due)
	}
}

func newNetworkWorld(t *testing.T, options ...packetTestOption) (*TestParties, Endpoint, Endpoint, *networkReceiver) {
	t.Helper()
	world := newPacketTestWorld(t, options...)
	sender := addNetworkParty(t, world, networkParty1, &networkSender{})
	receiverMachine := &networkReceiver{}
	receiver := addNetworkParty(t, world, networkParty2, receiverMachine)
	return world, sender, receiver, receiverMachine
}

func addNetworkParty(t *testing.T, world *TestParties, party ID, machine StateMachine) Endpoint {
	t.Helper()
	return addNetworkPartyFactory(t, world, party, func() StateMachine { return machine })
}

func addNetworkPartyFactory(t *testing.T, world *TestParties, party ID, factory Factory) Endpoint {
	t.Helper()
	library := NewLibrary()
	library.RegisterFactory("base", factory)
	config := PartyConfig{Me: party, Transport: transportTCPTest, ListenAddress: "test"}
	local, err := world.addConfiguredParty(config, library, inertTestTransport{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if fixture, ok := packetTestNetworks.Load(world); ok {
		local.transport.transportRuntime().setNetwork(fixture.(*packetTestNetwork))
	}
	return Endpoint{SID: BaseSID, Party: party}
}

func addInMemoryNetworkParty(t *testing.T, world *TestParties, party ID, machine StateMachine) Endpoint {
	t.Helper()
	library := NewLibrary()
	library.RegisterFactory("base", func() StateMachine { return machine })
	if err := world.AddParty(party, library); err != nil {
		t.Fatal(err)
	}
	return Endpoint{SID: BaseSID, Party: party}
}

type inertTestTransport struct{}

func (inertTestTransport) Connect(ID) (PacketConn, error) {
	return nil, fmt.Errorf("inert test transport cannot connect")
}

func (inertTestTransport) Accept() (PacketConn, error) {
	return nil, fmt.Errorf("inert test transport cannot accept")
}

func (inertTestTransport) Close() error { return nil }

func mustNetworkStep(t *testing.T, world *TestParties, endpoint Endpoint) {
	t.Helper()
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}
}
