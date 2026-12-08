package dissy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const (
	snapshotChildProtocol ID = "SnapshotChild"
	snapshotStreamChild   ID = "SnapshotStreamChild"
	snapshotOutputChild   ID = "SnapshotOutputChild"
	snapshotChildID       ID = "child"
	snapshotInputMID      ID = "request"
	snapshotOutputMID     ID = "response"
)

type snapshotStreamProducer struct {
	Ports
	next int
}

func (machine *snapshotStreamProducer) Activate(schedule *Schedule) {
	values := []string{"first", "second", "third"}
	if machine.next == 0 {
		schedule.Type(snapshotChildID, snapshotStreamChild)
	}
	if machine.next < len(values) {
		schedule.Input(snapshotChildID, snapshotInputMID, values[machine.next])
		machine.next++
	}
}

type snapshotStreamConsumer struct {
	Ports
	stream *Stream[string]
	Seen   []string
}

func (machine *snapshotStreamConsumer) Activate(*Schedule) {
	if machine.stream == nil {
		machine.stream = machine.Inputs.StreamAs[string](snapshotInputMID)
	}
	if value, ok := machine.stream.Next(); ok {
		machine.Seen = append(machine.Seen, value)
	}
}

type snapshotDefaultCursorConsumer struct {
	Ports
	Seen []string
}

func (machine *snapshotDefaultCursorConsumer) Activate(*Schedule) {
	if value, ok := machine.Inputs.NextAs[string](snapshotInputMID); ok {
		machine.Seen = append(machine.Seen, value)
	}
}

type snapshotDefaultOutputConsumer struct {
	Ports
	started Once
	Seen    []string
}

func (machine *snapshotDefaultOutputConsumer) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.Type(snapshotChildID, snapshotOutputChild)
		schedule.Input(snapshotChildID, snapshotInputMID, "start")
		return
	}
	if value, ok := machine.Outputs.NextAs[string](snapshotChildID, snapshotOutputMID); ok {
		machine.Seen = append(machine.Seen, value)
	}
}

type snapshotOutputProducer struct {
	Ports
	next int
}

func (machine *snapshotOutputProducer) Activate(schedule *Schedule) {
	values := []string{"first", "second", "third"}
	if machine.next < len(values) {
		schedule.Output(snapshotOutputMID, values[machine.next])
		machine.next++
	}
}

type snapshotReplaySender struct {
	Ports
	sent Once
}

func (machine *snapshotReplaySender) Activate(schedule *Schedule) {
	if machine.sent.First() {
		schedule.Send(networkParty2, networkMID, "hello")
	}
}

type snapshotReplayReceiver struct {
	Ports
	listened Once
	Seen     string
}

type snapshotSelfTerminator struct {
	Ports
	started Once
}

type snapshotText string

func (machine *snapshotSelfTerminator) Activate(schedule *Schedule) {
	if !machine.started.First() {
		return
	}
	schedule.ListenAs[snapshotText](machine.Me(), "zeta")
	schedule.ListenAs[snapshotText](machine.Me(), "alpha")
	schedule.Send(machine.Me(), "zeta", "last")
	schedule.Send(machine.Me(), "alpha", "first")
	schedule.Terminate()
}

type snapshotParent struct {
	Ports
	started Once
	Reply   string
}

func (machine *snapshotParent) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.Type(snapshotChildID, snapshotChildProtocol)
		schedule.Input(snapshotChildID, snapshotInputMID, "hello")
		return
	}
	machine.Reply, _ = machine.Outputs.GetAs[string](snapshotChildID, snapshotOutputMID)
}

type snapshotChild struct {
	Ports
	replied Once
}

func (machine *snapshotChild) Activate(schedule *Schedule) {
	if input, ok := machine.Inputs.GetAs[string](snapshotInputMID); ok && machine.replied.First() {
		schedule.Output(snapshotOutputMID, "echo "+input)
	}
}

func (machine *snapshotReplayReceiver) Activate(schedule *Schedule) {
	if machine.listened.First() {
		schedule.ListenAs[string](networkParty1, networkMID)
		return
	}
	machine.Seen, _ = machine.Messages.GetAs[string](networkParty1, networkMID)
}

func TestSnapshotPublishesCompletePerActorPrefixes(t *testing.T) {
	directory := t.TempDir()
	world := newSnapshotPacketWorld(t, directory)
	sender := addNetworkParty(t, world, networkParty1, &networkSender{})
	receiver := addNetworkParty(t, world, networkParty2, &networkReceiver{})
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)

	message := messagePacketKey(networkMessageKey())
	if due := world.DuePackets(); len(due) != 0 {
		t.Fatalf("unsnapshotted packet became due: %v", due)
	}
	if err := world.AttemptDelivery(message); err == nil {
		t.Fatal("unsnapshotted packet crossed network egress")
	}
	world.ArrivalFrom(networkParty2, networkParty1, Packet{
		Kind: PacketACK,
		SID:  networkMessageKey().SID,
		From: networkParty2,
		To:   networkParty1,
		MID:  networkMID,
	})
	if acknowledged := world.Acknowledged(); len(acknowledged) != 0 {
		t.Fatalf("ACK acknowledged unsnapshotted data: %v", acknowledged)
	}
	if _, err := os.Stat(filepath.Join(directory, transportACKStoreFileName)); !os.IsNotExist(err) {
		t.Fatalf("ACK for unsnapshotted data touched durable ACK state: %v", err)
	}

	first, err := world.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if first.Generation != 1 {
		t.Fatalf("generation = %d, want 1", first.Generation)
	}
	if first.Frontiers[sender] != len(world.History(sender)) || first.Frontiers[receiver] != len(world.History(receiver)) {
		t.Fatalf("frontiers = %v, want complete current histories", first.Frontiers)
	}
	if due := world.DuePackets(); len(due) != 1 || due[0] != message {
		t.Fatalf("due after snapshot = %v, want data message", due)
	}

	current, err := readCurrentGeneration(directory)
	if err != nil {
		t.Fatal(err)
	}
	if current != 1 {
		t.Fatalf("current generation = %d, want 1", current)
	}
	manifest := readSnapshotManifestForTest(t, directory, first.Generation)
	if len(manifest.Actors) != 2 {
		t.Fatalf("manifest actors = %d, want 2", len(manifest.Actors))
	}
	if len(manifest.Parties) != 2 {
		t.Fatalf("manifest parties = %d, want 2", len(manifest.Parties))
	}
	for _, party := range manifest.Parties {
		if party.Transport != transportTCPTest || party.Corrupted {
			t.Fatalf("manifest configuration for %s = transport %s corrupted %v", party.Party, party.Transport, party.Corrupted)
		}
	}
	for _, actor := range manifest.Actors {
		if actor.HistoryEvents != first.Frontiers[actor.Endpoint] {
			t.Fatalf("manifest frontier for %s = %d, want %d", actor.Endpoint, actor.HistoryEvents, first.Frontiers[actor.Endpoint])
		}
		actorPath := filepath.Join(directory, filepath.FromSlash(actor.File))
		contents, err := os.ReadFile(actorPath)
		if err != nil {
			t.Fatalf("Actor file for %s: %v", actor.Endpoint, err)
		}
		if int64(len(contents)) != actor.Bytes {
			t.Fatalf("Actor %s file has %d bytes, committed prefix has %d", actor.Endpoint, len(contents), actor.Bytes)
		}
		if _, _, err := readActorLog(actorPath, actor); err != nil {
			t.Fatalf("decode Actor log for %s: %v", actor.Endpoint, err)
		}
	}

	if err := world.AttemptDelivery(message); err != nil {
		t.Fatal(err)
	}
	ack := ackPacketKey(networkMessageKey())
	if slices.Contains(world.PendingPackets(), ack) {
		t.Fatalf("unsnapshotted receive queued ACK: %v", world.PendingPackets())
	}
	if slices.Contains(world.DuePackets(), ack) {
		t.Fatal("ACK became due before its receive was snapshotted")
	}

	second, err := world.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if second.Generation != 2 {
		t.Fatalf("generation = %d, want 2", second.Generation)
	}
	if !slices.Contains(world.DuePackets(), ack) {
		t.Fatalf("ACK not due after receiver snapshot: %v", world.DuePackets())
	}
	if err := world.AttemptDelivery(ack); err != nil {
		t.Fatal(err)
	}
	mustSnapshotForTest(t, world)
	contents, err := os.ReadFile(filepath.Join(directory, transportACKStoreFileName))
	if err != nil {
		t.Fatal(err)
	}
	var persisted persistedTransportACKs
	if err := json.Unmarshal(contents, &persisted); err != nil {
		t.Fatal(err)
	}
	if len(persisted.Acknowledged) != 1 || persisted.Acknowledged[0] != networkMessageKey() {
		t.Fatalf("persisted acknowledgements = %v, want %s", persisted.Acknowledged, networkMessageKey())
	}
	if _, err := os.Stat(filepath.Join(directory, "snapshots", snapshotGenerationName(first.Generation), "manifest.json")); err != nil {
		t.Fatalf("previous immutable generation disappeared: %v", err)
	}
}

func TestRestoreReplaysAndContinuesInMemoryActors(t *testing.T) {
	directory := t.TempDir()
	world := NewTestParties(withFixtureStorage(directory))
	sender := addSnapshotReplayParty(t, world, networkParty1)
	receiver := addSnapshotReplayParty(t, world, networkParty2)
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)
	// INMEM shares TLS's causal durability rule: persist Send before ingress.
	mustSnapshotForTest(t, world)
	if err := world.Deliver(networkMessageKey()); err != nil {
		t.Fatal(err)
	}
	wantSenderHistory := world.History(sender)
	wantReceiverHistory := world.History(receiver)
	if _, err := world.Snapshot(); err != nil {
		t.Fatal(err)
	}

	restored := NewTestParties(withFixtureStorage(directory))
	restoredSender := addSnapshotReplayParty(t, restored, networkParty1)
	restoredReceiver := addSnapshotReplayParty(t, restored, networkParty2)
	cut, err := restored.Restore()
	if err != nil {
		t.Fatal(err)
	}
	if cut.Generation == 0 {
		t.Fatal("restored generation is zero")
	}
	if !eventsEqual(restored.History(restoredSender), wantSenderHistory) || !eventsEqual(restored.History(restoredReceiver), wantReceiverHistory) {
		t.Fatalf("restored histories differ\nsender: %v\nreceiver: %v", restored.History(restoredSender), restored.History(restoredReceiver))
	}
	if deliverable := restored.Deliverable(); len(deliverable) != 0 {
		t.Fatalf("already delivered message became deliverable again: %v", deliverable)
	}
	if !restored.Stepable(restoredSender) || !restored.Stepable(restoredReceiver) {
		t.Fatalf("restored stepability sender=%v receiver=%v", restored.Stepable(restoredSender), restored.Stepable(restoredReceiver))
	}
	if err := restored.Step(restoredReceiver); err != nil {
		t.Fatal(err)
	}
	receiverMachine := restored.actor(restoredReceiver).stateMachine.(*snapshotReplayReceiver)
	if receiverMachine.Seen != "hello" {
		t.Fatalf("restored receiver observed %q, want hello", receiverMachine.Seen)
	}
	if err := restored.Step(restoredSender); err != nil {
		t.Fatal(err)
	}
	senderMachine := restored.actor(restoredSender).stateMachine.(*snapshotReplaySender)
	if senderMachine.sent.First() {
		t.Fatal("replay failed to reconstruct sender's Once state")
	}
}

func TestRestoreContainsFactoryPanicAndFailsDomain(t *testing.T) {
	directory := t.TempDir()
	original := NewTestParties(withFixtureStorage(directory))
	parent := addSnapshotParentParty(t, original)
	if err := original.Step(parent); err != nil {
		t.Fatal(err)
	}
	mustSnapshotForTest(t, original)

	restored := NewTestParties(withFixtureStorage(directory))
	library := NewLibrary()
	library.Register[snapshotParent]("base")
	library.RegisterFactory(snapshotChildProtocol, func() StateMachine {
		panic("factory boom")
	})
	if err := restored.AddParty(networkParty1, library); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Restore(); err == nil {
		t.Fatal("Restore accepted a panicking StateMachine factory")
	}
	if restored.Failure() == nil {
		t.Fatal("factory panic during Restore did not fail the World")
	}
}

func TestRestoreRejectsChangedPartyCorruptionStatus(t *testing.T) {
	directory := t.TempDir()
	original := NewTestParties(withFixtureStorage(directory))
	addSnapshotReplayParty(t, original, networkParty1)
	mustSnapshotForTest(t, original)

	restored := NewTestParties(withFixtureStorage(directory))
	library := NewLibrary()
	library.RegisterFactory("base", func() StateMachine { return &snapshotReplaySender{} })
	if _, err := restored.AddConfiguredParty(PartyConfig{
		Me:        networkParty1,
		Transport: TransportInMemory,
		Corrupted: true,
	}, library, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Restore(); err == nil {
		t.Fatal("Restore accepted a changed static-corruption configuration")
	}
}

func TestRestoreRejectsChangedPartyTransportMode(t *testing.T) {
	directory := t.TempDir()
	original := NewTestParties(withFixtureStorage(directory))
	addSnapshotReplayParty(t, original, networkParty1)
	mustSnapshotForTest(t, original)

	restored := NewTestParties(withFixtureStorage(directory))
	library := NewLibrary()
	library.RegisterFactory("base", func() StateMachine { return &snapshotReplaySender{} })
	config := PartyConfig{Me: networkParty1, Transport: transportTCPTest, ListenAddress: "test"}
	if _, err := restored.addConfiguredParty(config, library, inertTestTransport{}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Restore(); err == nil {
		t.Fatal("Restore accepted a changed transport mode")
	}
}

func TestSnapshotRecordsPartyConfigurationBeforeFirstActivation(t *testing.T) {
	directory := t.TempDir()
	original := NewTestParties(withFixtureStorage(directory))
	config := PartyConfig{
		Me:        networkParty1,
		Transport: TransportInMemory,
		Corrupted: true,
	}
	if _, err := original.AddConfiguredParty(config, idleTestLibrary(), nil); err != nil {
		t.Fatal(err)
	}
	cut, err := original.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	manifest := readSnapshotManifestForTest(t, directory, cut.Generation)
	if len(manifest.Parties) != 1 || manifest.Parties[0] != (snapshotPartyRef{
		Party:     networkParty1,
		Transport: TransportInMemory,
		Corrupted: true,
	}) {
		t.Fatalf("manifest parties = %+v, want one record for %s", manifest.Parties, networkParty1)
	}
	endpoint := Endpoint{SID: BaseSID, Party: networkParty1}
	if len(manifest.Actors) != 1 || manifest.Actors[0].Endpoint != endpoint ||
		manifest.Actors[0].Protocol != "base" || manifest.Actors[0].HistoryEvents != 0 {
		t.Fatalf("manifest actors = %+v, want the unstepped base", manifest.Actors)
	}

	restored := NewTestParties(withFixtureStorage(directory))
	if _, err := restored.AddConfiguredParty(config, idleTestLibrary(), nil); err != nil {
		t.Fatal(err)
	}
	restoredCut, err := restored.Restore()
	if err != nil {
		t.Fatal(err)
	}
	if length, ok := restoredCut.Frontiers[endpoint]; !ok || length != 0 || len(restoredCut.Frontiers) != 1 || restoredCut.Generation != cut.Generation {
		t.Fatalf("restored cut = %+v, want unstepped base in generation %d", restoredCut, cut.Generation)
	}
}

func TestSnapshotAddingPartyPublishesNewGeneration(t *testing.T) {
	directory := t.TempDir()
	original := NewTestParties(withFixtureStorage(directory))
	if err := original.AddParty(networkParty1, idleTestLibrary()); err != nil {
		t.Fatal(err)
	}
	first, err := original.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if err := original.AddParty(networkParty2, idleTestLibrary()); err != nil {
		t.Fatal(err)
	}
	second, err := original.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if second.Generation <= first.Generation {
		t.Fatalf("generation after adding Party = %d, want newer than %d", second.Generation, first.Generation)
	}

	manifest := readSnapshotManifestForTest(t, directory, second.Generation)
	wantParties := []snapshotPartyRef{
		{Party: networkParty1, Transport: TransportInMemory},
		{Party: networkParty2, Transport: TransportInMemory},
	}
	if !slices.Equal(manifest.Parties, wantParties) {
		t.Fatalf("manifest parties = %+v, want %+v", manifest.Parties, wantParties)
	}
	for _, ref := range wantParties {
		endpoint := Endpoint{SID: BaseSID, Party: ref.Party}
		if length, ok := second.Frontiers[endpoint]; !ok || length != 0 {
			t.Fatalf("second cut = %+v, want an unstepped base for %s", second, ref.Party)
		}
	}

	restored := NewTestParties(withFixtureStorage(directory))
	if err := restored.AddParty(networkParty1, idleTestLibrary()); err != nil {
		t.Fatal(err)
	}
	if err := restored.AddParty(networkParty2, idleTestLibrary()); err != nil {
		t.Fatal(err)
	}
	restoredCut, err := restored.Restore()
	if err != nil {
		t.Fatal(err)
	}
	if restoredCut.Generation != second.Generation {
		t.Fatalf("restored generation = %d, want %d", restoredCut.Generation, second.Generation)
	}
}

func TestReplayOutputRejectsInvalidSenderSID(t *testing.T) {
	actor := &actorRuntime{endpoint: Endpoint{SID: BaseSID, Party: networkParty1}}
	event := Event{
		Kind: EventOutput,
		From: Endpoint{SID: "not-a-sid", Party: networkParty1},
		To:   actor.endpoint,
		MID:  snapshotOutputMID,
		Body: encodeBody("value"),
	}
	if err := replayOutput(actor, event); err == nil {
		t.Fatal("replay accepted an Output with an invalid sender SID")
	}
}

func TestReplayDeadFamilyIOStaysLegalWithoutReactivation(t *testing.T) {
	root := Endpoint{SID: BaseSID, Party: networkParty1}
	child := root.Child(snapshotChildID)

	inputTarget := &actorRuntime{endpoint: child, inputs: &inputStore{values: make(map[ID][]storedValue)}, terminated: true}
	input := Event{
		Kind: EventInput,
		From: root,
		To:   child,
		MID:  snapshotInputMID,
		Body: encodeBody("value"),
	}
	if err := replayInput(inputTarget, input); err != nil || inputTarget.stepable {
		t.Fatalf("local Input after termination: err=%v stepable=%v", err, inputTarget.stepable)
	}

	outputTarget := &actorRuntime{endpoint: root, outputs: &outputStore{values: make(map[localOutputKey][]storedValue)}, terminated: true}
	output := Event{
		Kind: EventOutput,
		From: child,
		To:   root,
		MID:  snapshotOutputMID,
		Body: encodeBody("value"),
	}
	if err := replayOutput(outputTarget, output); err != nil || outputTarget.stepable {
		t.Fatalf("local Output after termination: err=%v stepable=%v", err, outputTarget.stepable)
	}

	instructionTarget := &actorRuntime{endpoint: root, terminated: true}
	instruction := Event{
		Kind: EventInstruction,
		From: root,
		To:   Endpoint{SID: root.SID, Party: networkParty2},
		MID:  networkMID,
		Body: encodeBody("value"),
	}
	if err := replayInstruction(instructionTarget, instruction); err == nil {
		t.Fatal("replay accepted an adversarial instruction after termination")
	}
}

func TestSnapshotChildMustBeginWithConstructionInput(t *testing.T) {
	root := Endpoint{SID: BaseSID, Party: networkParty1}
	child := root.Child(snapshotChildID)
	for _, history := range [][]Event{
		nil,
		{{Kind: EventOutput, From: child, To: root, MID: snapshotOutputMID, Body: encodeBody("value")}},
		{{Kind: EventInstruction, From: child, To: Endpoint{SID: child.SID, Party: networkParty2}, MID: networkMID, Body: encodeBody("value")}},
	} {
		if err := validateSnapshotActorStart(actorSnapshot{Endpoint: child, History: history}); err == nil {
			t.Fatalf("accepted child history beginning with %v", history)
		}
	}
	if err := validateSnapshotActorStart(actorSnapshot{
		Endpoint: child,
		History:  []Event{{Kind: EventInput, From: root, To: child, MID: snapshotInputMID, Body: encodeBody("value")}},
	}); err != nil {
		t.Fatalf("rejected child history beginning with its construction Input: %v", err)
	}
	if err := validateSnapshotActorStart(actorSnapshot{Endpoint: root, Protocol: "base"}); err != nil {
		t.Fatalf("applied child-construction rule to a root: %v", err)
	}
	for _, saved := range []actorSnapshot{
		{Endpoint: root, Protocol: "Other"},
		{Endpoint: Endpoint{SID: "/other", Party: networkParty1}, Protocol: "base"},
	} {
		if err := validateSnapshotActorStart(saved); err == nil {
			t.Fatalf("accepted invalid application root %+v", saved)
		}
	}
}

func TestSnapshotDirectoryIsResolvedOnce(t *testing.T) {
	firstWorkingDirectory := t.TempDir()
	secondWorkingDirectory := t.TempDir()
	t.Chdir(firstWorkingDirectory)

	world := NewTestParties(withFixtureStorage("state"))
	want := filepath.Join(firstWorkingDirectory, "state")
	if world.persist == nil || world.persist.store.directory != want {
		t.Fatalf("snapshot root = %v, want %q", world.persist, want)
	}
	if world.persist.ackStore.directory != want {
		t.Fatalf("ACK root = %v, want %q", world.persist.ackStore, want)
	}

	t.Chdir(secondWorkingDirectory)
	if world.persist.store.directory != want || world.persist.ackStore.directory != want {
		t.Fatal("durable storage roots changed with the process working directory")
	}
}

func TestRestoreConsumesImmediateSelfReceivesBeforeTermination(t *testing.T) {
	directory := t.TempDir()
	world := NewTestParties(withFixtureStorage(directory))
	library := NewLibrary()
	library.RegisterFactory("base", func() StateMachine {
		return &snapshotSelfTerminator{}
	})
	if err := world.AddParty(networkParty1, library); err != nil {
		t.Fatal(err)
	}
	endpoint := Endpoint{SID: BaseSID, Party: networkParty1}
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}
	wantHistory := world.History(endpoint)
	if !world.Terminated(endpoint) {
		t.Fatal("original Actor did not terminate")
	}
	if len(wantHistory) < 2 || wantHistory[len(wantHistory)-2].MID != "alpha" || wantHistory[len(wantHistory)-1].MID != "zeta" {
		t.Fatalf("self receives are not in canonical materialization order: %+v", wantHistory)
	}
	mustSnapshotForTest(t, world)

	restored := NewTestParties(withFixtureStorage(directory))
	restoredLibrary := NewLibrary()
	var restoredMachine *snapshotSelfTerminator
	restoredLibrary.RegisterFactory("base", func() StateMachine {
		restoredMachine = &snapshotSelfTerminator{}
		return restoredMachine
	})
	if err := restored.AddParty(networkParty1, restoredLibrary); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	if !restored.Terminated(endpoint) || restored.Stepable(endpoint) {
		t.Fatalf("restored termination state: terminated=%v stepable=%v", restored.Terminated(endpoint), restored.Stepable(endpoint))
	}
	if listens := restored.OpenListens(); len(listens) != 0 {
		t.Fatalf("restored terminated session retained listens: %v", listens)
	}
	if !eventsEqual(restored.History(endpoint), wantHistory) {
		t.Fatalf("restored self-send history differs\ngot:  %+v\nwant: %+v", restored.History(endpoint), wantHistory)
	}
	if body, ok := restoredMachine.Messages.GetAs[snapshotText](networkParty1, "alpha"); !ok || body != "first" {
		t.Fatalf("restored alpha self-message = %q, %v", body, ok)
	}
	if body, ok := restoredMachine.Messages.GetAs[snapshotText](networkParty1, "zeta"); !ok || body != "last" {
		t.Fatalf("restored zeta self-message = %q, %v", body, ok)
	}
}

type differentSnapshotSender struct {
	Ports
	sent Once
	body string
}

func (machine *differentSnapshotSender) Activate(schedule *Schedule) {
	if machine.sent.First() {
		schedule.Send(networkParty2, networkMID, machine.body)
	}
}

func TestRestoreRejectsDifferentProtocolEffects(t *testing.T) {
	directory := t.TempDir()
	world := NewTestParties(withFixtureStorage(directory))
	library := NewLibrary()
	library.RegisterFactory("base", func() StateMachine {
		return &differentSnapshotSender{body: "recorded"}
	})
	if err := world.AddParty(networkParty1, library); err != nil {
		t.Fatal(err)
	}
	endpoint := Endpoint{SID: BaseSID, Party: networkParty1}
	mustNetworkStep(t, world, endpoint)
	if _, err := world.Snapshot(); err != nil {
		t.Fatal(err)
	}

	restored := NewTestParties(withFixtureStorage(directory))
	restoredLibrary := NewLibrary()
	restoredLibrary.RegisterFactory("base", func() StateMachine {
		return &differentSnapshotSender{body: "changed"}
	})
	if err := restored.AddParty(networkParty1, restoredLibrary); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Restore(); err == nil {
		t.Fatal("restore accepted protocol code that reproduced a different effect")
	}
	if restored.Failure() == nil {
		t.Fatal("failed replay did not fail the World")
	}
	if endpoints := restored.Endpoints(); !slices.Equal(endpoints, []Endpoint{endpoint}) || len(restored.History(endpoint)) != 0 {
		t.Fatalf("failed replay changed the prepared base: endpoints=%v, history=%v", endpoints, restored.History(endpoint))
	}
}

func TestExistingSnapshotMustBeRestoredBeforePublishing(t *testing.T) {
	directory := t.TempDir()
	world := NewTestParties(withFixtureStorage(directory))
	addSnapshotReplayParty(t, world, networkParty1)
	mustSnapshotForTest(t, world)

	replacement := NewTestParties(withFixtureStorage(directory))
	library := NewLibrary()
	library.RegisterFactory("base", func() StateMachine { return &snapshotReplaySender{} })
	if err := replacement.AddParty(networkParty1, library); err != nil {
		t.Fatal(err)
	}

	if _, err := replacement.Snapshot(); err == nil {
		t.Fatal("new runtime overwrote an existing snapshot without Restore")
	}
	if replacement.Failure() == nil {
		t.Fatal("unsafe publication did not fail the replacement World")
	}
}

func TestSnapshotManifestExactlyNamesCanonicalActorFilesAndParties(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*snapshotManifest)
	}{
		{
			name: "unsupported format",
			mutate: func(manifest *snapshotManifest) {
				manifest.Format++
			},
		},
		{
			name: "unknown transport",
			mutate: func(manifest *snapshotManifest) {
				manifest.Parties[0].Transport = "unknown"
			},
		},
		{
			name: "duplicate Actor reference",
			mutate: func(manifest *snapshotManifest) {
				manifest.Actors = append(manifest.Actors, manifest.Actors[0])
			},
		},
		{
			name: "noncanonical Actor path",
			mutate: func(manifest *snapshotManifest) {
				manifest.Actors[0].File = "./" + manifest.Actors[0].File
			},
		},
		{
			name: "missing Party metadata",
			mutate: func(manifest *snapshotManifest) {
				manifest.Parties = nil
			},
		},
		{
			name: "duplicate Party metadata",
			mutate: func(manifest *snapshotManifest) {
				manifest.Parties = append(manifest.Parties, manifest.Parties[0])
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			world := NewTestParties(withFixtureStorage(directory))
			addSnapshotReplayParty(t, world, networkParty1)
			mustSnapshotForTest(t, world)
			generation, err := readCurrentGeneration(directory)
			if err != nil {
				t.Fatal(err)
			}
			manifest := readSnapshotManifestForTest(t, directory, generation)
			test.mutate(&manifest)
			contents, err := marshalSnapshotJSON(manifest)
			if err != nil {
				t.Fatal(err)
			}
			manifestPath := filepath.Join(directory, "snapshots", snapshotGenerationName(generation), "manifest.json")
			if err := os.WriteFile(manifestPath, contents, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := (&snapshotStore{directory: directory}).loadCurrent(); err == nil {
				t.Fatal("snapshot loader accepted an incomplete or noncanonical manifest")
			}
		})
	}
}

func TestSnapshotSkipsAnUnpublishedCrashResidue(t *testing.T) {
	directory := t.TempDir()
	world := NewTestParties(withFixtureStorage(directory))
	endpoint := addSnapshotReplayParty(t, world, networkParty1)
	mustSnapshotForTest(t, world)
	orphan := filepath.Join(directory, "snapshots", snapshotGenerationName(2))
	if err := os.Mkdir(orphan, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := world.Step(endpoint); err != nil {
		t.Fatal(err)
	}
	mustSnapshotForTest(t, world)
	current, err := readCurrentGeneration(directory)
	if err != nil {
		t.Fatal(err)
	}
	if current != 3 {
		t.Fatalf("current generation = %d, want generation 3 after orphan", current)
	}
}

func TestRestoreReconcilesImmediateChildInputAndOutput(t *testing.T) {
	directory := t.TempDir()
	world := NewTestParties(withFixtureStorage(directory))
	parentEndpoint := addSnapshotParentParty(t, world)
	childEndpoint := parentEndpoint.Child(snapshotChildID)
	if err := world.Step(parentEndpoint); err != nil {
		t.Fatal(err)
	}
	if err := world.Step(childEndpoint); err != nil {
		t.Fatal(err)
	}
	mustSnapshotForTest(t, world)

	restored := NewTestParties(withFixtureStorage(directory))
	restoredParentEndpoint := addSnapshotParentParty(t, restored)
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	if !restored.Exists(restoredParentEndpoint.Child(snapshotChildID)) {
		t.Fatal("restored World lost the lazily constructed child")
	}
	if !restored.Stepable(restoredParentEndpoint) {
		t.Fatal("restored child output did not leave the parent stepable")
	}
	if err := restored.Step(restoredParentEndpoint); err != nil {
		t.Fatal(err)
	}
	parentMachine := restored.actor(restoredParentEndpoint).stateMachine.(*snapshotParent)
	childMachine := restored.actor(childEndpoint).stateMachine.(*snapshotChild)
	if parentMachine.Reply != "echo hello" {
		t.Fatalf("restored parent reply = %q, want echo hello", parentMachine.Reply)
	}
	if childMachine.replied.First() {
		t.Fatal("child replay did not reconstruct its Once state")
	}
}

func TestRestoreReconstructsTypedStreamCursor(t *testing.T) {
	directory := t.TempDir()
	world := NewTestParties(withFixtureStorage(directory))
	parentEndpoint := addSnapshotStreamParty(t, world)
	childEndpoint := parentEndpoint.Child(snapshotChildID)

	for range 2 {
		if err := world.Step(parentEndpoint); err != nil {
			t.Fatal(err)
		}
		if err := world.Step(childEndpoint); err != nil {
			t.Fatal(err)
		}
	}
	mustSnapshotForTest(t, world)

	restored := NewTestParties(withFixtureStorage(directory))
	restoredParent := addSnapshotStreamParty(t, restored)
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	restoredChild := restored.actor(childEndpoint).stateMachine.(*snapshotStreamConsumer)
	if got := restoredChild.Seen; !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("restored stream observations = %v, want [first second]", got)
	}

	if err := restored.Step(restoredParent); err != nil {
		t.Fatal(err)
	}
	if err := restored.Step(restoredParent.Child(snapshotChildID)); err != nil {
		t.Fatal(err)
	}
	if got := restoredChild.Seen; !slices.Equal(got, []string{"first", "second", "third"}) {
		t.Fatalf("continued stream observations = %v, want [first second third]", got)
	}
}

func TestRestoreReconstructsInputDefaultCursor(t *testing.T) {
	directory := t.TempDir()
	world := NewTestParties(withFixtureStorage(directory))
	parentEndpoint := addSnapshotDefaultCursorParty(t, world)
	childEndpoint := parentEndpoint.Child(snapshotChildID)

	for range 2 {
		if err := world.Step(parentEndpoint); err != nil {
			t.Fatal(err)
		}
		if err := world.Step(childEndpoint); err != nil {
			t.Fatal(err)
		}
	}
	mustSnapshotForTest(t, world)

	restored := NewTestParties(withFixtureStorage(directory))
	restoredParent := addSnapshotDefaultCursorParty(t, restored)
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	restoredChild := restored.actor(childEndpoint).stateMachine.(*snapshotDefaultCursorConsumer)
	if got := restoredChild.Seen; !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("restored default-cursor observations = %v, want [first second]", got)
	}

	if err := restored.Step(restoredParent); err != nil {
		t.Fatal(err)
	}
	if err := restored.Step(restoredParent.Child(snapshotChildID)); err != nil {
		t.Fatal(err)
	}
	if got := restoredChild.Seen; !slices.Equal(got, []string{"first", "second", "third"}) {
		t.Fatalf("continued default-cursor observations = %v, want [first second third]", got)
	}
}

func TestRestoreReconstructsOutputDefaultCursor(t *testing.T) {
	directory := t.TempDir()
	world := NewTestParties(withFixtureStorage(directory))
	parentEndpoint := addSnapshotDefaultOutputParty(t, world)
	childEndpoint := parentEndpoint.Child(snapshotChildID)

	if err := world.Step(parentEndpoint); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := world.Step(childEndpoint); err != nil {
			t.Fatal(err)
		}
		if err := world.Step(parentEndpoint); err != nil {
			t.Fatal(err)
		}
	}
	mustSnapshotForTest(t, world)

	restored := NewTestParties(withFixtureStorage(directory))
	restoredParent := addSnapshotDefaultOutputParty(t, restored)
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	restoredMachine := restored.actor(restoredParent).stateMachine.(*snapshotDefaultOutputConsumer)
	if got := restoredMachine.Seen; !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("restored output default-cursor observations = %v, want [first second]", got)
	}

	if err := restored.Step(restoredParent.Child(snapshotChildID)); err != nil {
		t.Fatal(err)
	}
	if err := restored.Step(restoredParent); err != nil {
		t.Fatal(err)
	}
	if got := restoredMachine.Seen; !slices.Equal(got, []string{"first", "second", "third"}) {
		t.Fatalf("continued output default-cursor observations = %v, want [first second third]", got)
	}
}

func TestRestoreLoadsNetworkACKsOutsideSIHistories(t *testing.T) {
	directory := t.TempDir()
	world := newSnapshotPacketWorld(t, directory)
	sender := addNetworkParty(t, world, networkParty1, &networkSender{})
	receiver := addNetworkParty(t, world, networkParty2, &networkReceiver{})
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)
	if _, err := world.Snapshot(); err != nil {
		t.Fatal(err)
	}
	message := messagePacketKey(networkMessageKey())
	if err := world.AttemptDelivery(message); err != nil {
		t.Fatal(err)
	}
	if _, err := world.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if err := world.AttemptDelivery(ackPacketKey(networkMessageKey())); err != nil {
		t.Fatal(err)
	}
	mustSnapshotForTest(t, world)

	restored := newSnapshotPacketWorld(t, directory)
	var restoredReceiver *networkReceiver
	addNetworkPartyFactory(t, restored, networkParty1, func() StateMachine { return &networkSender{} })
	addNetworkPartyFactory(t, restored, networkParty2, func() StateMachine {
		restoredReceiver = &networkReceiver{}
		return restoredReceiver
	})
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	if got := restored.Acknowledged(); len(got) != 1 || got[0] != networkMessageKey() {
		t.Fatalf("restored acknowledgements = %v, want %s", got, networkMessageKey())
	}
	if pending := restored.PendingPackets(); len(pending) != 0 {
		t.Fatalf("acknowledged data became pending after restore: %v", pending)
	}
	if body, ok := restoredReceiver.Messages.GetAs[string](networkParty1, networkMID); !ok || body != "hello" {
		t.Fatalf("restored network ingress = %q, %v; want hello, true", body, ok)
	}
}

func TestSnapshotWaitsForActorAdmissionBeforeACK(t *testing.T) {
	world := newSnapshotPacketWorld(t, t.TempDir())
	sender := addNetworkParty(t, world, networkParty1, &networkSender{})
	receiver := addNetworkParty(t, world, networkParty2, &networkReceiver{})
	mustNetworkStep(t, world, receiver)
	mustNetworkStep(t, world, sender)
	first := mustSnapshotForTest(t, world)
	before := world.History(receiver)
	key := networkMessageKey()
	packet := NewMessagePacket(key.SID, key.From, key.To, key.MID, "hello")
	world.ArrivalFrom(key.From, key.To, packet)
	world.ArrivalFrom(key.From, key.To, packet)
	if !eventsEqual(world.History(receiver), before) {
		t.Fatal("physical arrival entered Actor history without a Receive action")
	}
	if got := world.Deliverable(); len(got) != 1 || got[0] != key {
		t.Fatalf("duplicate physical arrival created extra receive actions: %v", got)
	}
	if cut := mustSnapshotForTest(t, world); cut.Generation != first.Generation {
		t.Fatal("pending Incoming unexpectedly changed the durable Actor cut")
	}
	ack := ackPacketKey(key)
	if slices.Contains(world.PendingPackets(), ack) {
		t.Fatal("pending Incoming acquired an ACK merely because Snapshot ran")
	}
	if err := world.Deliver(key); err != nil {
		t.Fatal(err)
	}
	if !world.persist.Dirty() || slices.Contains(world.PendingPackets(), ack) {
		t.Fatal("admission must dirty the journal without sending an ACK yet")
	}
	mustSnapshotForTest(t, world)
	if !slices.Contains(world.DuePackets(), ack) {
		t.Fatal("durably admitted message did not release its ACK")
	}
}

func TestRestoreAcceptsRetryAfterUnpublishedArrival(t *testing.T) {
	for _, admitBeforeCrash := range []bool{false, true} {
		name := "pending"
		if admitBeforeCrash {
			name = "admittedbutvolatile"
		}
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			world := newSnapshotPacketWorld(t, directory)
			sender := addNetworkParty(t, world, networkParty1, &networkSender{})
			receiver := addNetworkParty(t, world, networkParty2, &networkReceiver{})
			mustNetworkStep(t, world, receiver)
			mustNetworkStep(t, world, sender)
			mustSnapshotForTest(t, world)
			key := networkMessageKey()
			packet := NewMessagePacket(key.SID, key.From, key.To, key.MID, "hello")
			world.ArrivalFrom(key.From, key.To, packet)
			if admitBeforeCrash {
				if err := world.Deliver(key); err != nil {
					t.Fatal(err)
				}
			}
			if slices.Contains(world.PendingPackets(), ackPacketKey(key)) {
				t.Fatal("volatile receipt acquired an ACK")
			}

			restored := newSnapshotPacketWorld(t, directory)
			var receiverMachine *networkReceiver
			addNetworkPartyFactory(t, restored, networkParty1, func() StateMachine { return &networkSender{} })
			addNetworkPartyFactory(t, restored, networkParty2, func() StateMachine {
				receiverMachine = &networkReceiver{}
				return receiverMachine
			})
			if _, err := restored.Restore(); err != nil {
				t.Fatal(err)
			}
			if _, exists := receiverMachine.Messages.Get(key.From, key.MID); exists {
				t.Fatal("unpublished message survived crash recovery")
			}
			if !slices.Contains(restored.OpenListens(), key) || !slices.Contains(restored.DuePackets(), messagePacketKey(key)) {
				t.Fatal("recovery failed to reopen Listen and retain the unACKed Send")
			}
			restored.ArrivalFrom(key.From, key.To, packet)
			if err := restored.Deliver(key); err != nil {
				t.Fatal(err)
			}
			mustSnapshotForTest(t, restored)
			if !slices.Contains(restored.DuePackets(), ackPacketKey(key)) {
				t.Fatal("retried and snapshotted receive did not release ACK")
			}
		})
	}
}

func TestRecoveryFromCheckpointBeforeLibraryAttachment(t *testing.T) {
	for _, mode := range []string{"simulated crash", "process restart"} {
		t.Run(mode, func(t *testing.T) {
			directory := t.TempDir()
			library := NewLibrary()
			library.Register[rootInputEcho]("base")
			party := NewParty("P1")
			party.SetTransport(NewInMemoryTransport())
			persist, err := NewPersist(directory)
			if err != nil {
				t.Fatal(err)
			}
			if err := party.SetPersist(persist); err != nil {
				t.Fatal(err)
			}
			cut, err := party.Snapshot()
			if err != nil || len(cut.Frontiers) != 0 {
				t.Fatalf("checkpoint before library attachment = %+v, %v", cut, err)
			}
			party.SetLibrary(library)
			if err := party.Input("requests", "volatile"); err != nil {
				t.Fatal(err)
			}
			if err := party.Step(BaseSID); err != nil {
				t.Fatal(err)
			}
			if countEventKind(party.History(BaseSID), EventOutput) != 1 {
				t.Fatal("expected an output after the checkpoint")
			}

			if mode == "simulated crash" {
				if err := party.Crash(); err != nil {
					t.Fatal(err)
				}
				finishIncrementalReplay(t, party)
			} else {
				if err := persist.Close(); err != nil {
					t.Fatal(err)
				}
				party = inputTestParty(t, directory)
				if _, err := party.Restore(); err != nil {
					t.Fatal(err)
				}
			}

			if !party.Stepable(BaseSID) || len(party.History(BaseSID)) != 0 {
				t.Fatalf("recovered base should be ready for its first step: %+v", party.History(BaseSID))
			}
			if _, ok := party.Get("replies"); ok {
				t.Fatal("recovered a volatile reply")
			}
			if err := party.Input("requests", "new"); err != nil {
				t.Fatal(err)
			}
			if err := party.Step(BaseSID); err != nil {
				t.Fatal(err)
			}
			if _, err := party.Snapshot(); err != nil {
				t.Fatal(err)
			}
			if err := party.persistence().Close(); err != nil {
				t.Fatal(err)
			}

			restarted := inputTestParty(t, directory)
			if _, err := restarted.Restore(); err != nil {
				t.Fatal(err)
			}
			if reply, ok := restarted.GetAs[string]("replies"); !ok || reply != "new" {
				t.Fatalf("restored reply = %q, %v; want new", reply, ok)
			}
		})
	}
}

func TestStandalonePartyRestore(t *testing.T) {
	directory := t.TempDir()
	makeStandalone := func() *Party {
		library := NewLibrary()
		library.RegisterFactory("base", func() StateMachine { return &snapshotSelfTerminator{} })
		party := NewParty(networkParty1, library)

		// INMEM here is an isolated replay fixture; no networking is involved.
		party.SetTransport(NewInMemoryTransport())
		persist, err := NewPersist(directory)
		if err != nil {
			t.Fatal(err)
		}
		if err := party.SetPersist(persist); err != nil {
			t.Fatal(err)
		}
		return party
	}
	party := makeStandalone()
	endpoint := Endpoint{SID: BaseSID, Party: party.Me()}
	if err := party.Step(endpoint.SID); err != nil {
		t.Fatal(err)
	}
	cut, err := party.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := makeStandalone()
	recovered, err := restored.Restore()
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Generation != cut.Generation || !restored.Terminated(endpoint.SID) ||
		!eventsEqual(restored.History(endpoint.SID), party.History(endpoint.SID)) {
		t.Fatal("standalone Party recovery changed the execution")
	}
}

type snapshotCausalParent struct {
	Ports
	started   Once
	forwarded Once
	sent      Once
	Share     string
}

func (machine *snapshotCausalParent) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.Type("child", "SnapshotCausalChild")
		schedule.ListenAs[string](networkParty2, "share")
		return
	}
	if share, ok := machine.Messages.GetAs[string](networkParty2, "share"); ok && machine.forwarded.First() {
		machine.Share = share
		schedule.Input("child", "request", share)
		return
	}
	if reply, ok := machine.Outputs.GetAs[string]("child", "response"); ok && machine.sent.First() {
		schedule.Send(networkParty2, "result", reply)
	}
}

type snapshotCausalChild struct {
	Ports
	replied Once
}

func (machine *snapshotCausalChild) Activate(schedule *Schedule) {
	if request, ok := machine.Inputs.GetAs[string]("request"); ok && machine.replied.First() {
		schedule.Output("response", request)
	}
}

func TestSnapshotRemoteResultCannotOutliveItsCausalIngress(t *testing.T) {
	directory := t.TempDir()
	addParty := func(world *TestParties) Endpoint {
		library := NewLibrary()
		library.Register[snapshotCausalParent]("base")
		library.RegisterFactory("SnapshotCausalChild", func() StateMachine { return &snapshotCausalChild{} })
		party, err := world.addConfiguredParty(PartyConfig{
			Me: networkParty1, Transport: transportTCPTest, ListenAddress: "test",
		}, library, inertTestTransport{}, true)
		if err != nil {
			t.Fatal(err)
		}
		fixture, _ := packetTestNetworks.Load(world)
		party.transport.transportRuntime().setNetwork(fixture.(*packetTestNetwork))
		endpoint := Endpoint{SID: BaseSID, Party: networkParty1}
		return endpoint
	}
	world := newSnapshotPacketWorld(t, directory)
	endpoint := addParty(world)
	child := endpoint.Child("child")
	mustNetworkStep(t, world, endpoint)
	mustSnapshotForTest(t, world) // Only the initial Listen and Type are durable.
	share := NewMessagePacket(endpoint.SID, networkParty2, networkParty1, "share", "first")
	world.ArrivalFrom(networkParty2, networkParty1, share)
	if err := world.Deliver(share.Key().messageKey()); err != nil {
		t.Fatal(err)
	}
	mustNetworkStep(t, world, endpoint) // Receive -> child Input.
	mustNetworkStep(t, world, child)    // Child Input -> parent Output.
	mustNetworkStep(t, world, endpoint) // Parent Output -> remote result.
	result := PacketKey{Kind: PacketMessage, SID: endpoint.SID, From: networkParty1, To: networkParty2, MID: "result"}
	if !slices.Contains(world.PendingPackets(), result) || slices.Contains(world.DuePackets(), result) {
		t.Fatal("remote result should be staged but not transmissible")
	}
	if err := world.AttemptDelivery(result); err == nil {
		t.Fatal("result escaped before the Receive and local I/O chain were durable")
	}
	cut := mustSnapshotForTest(t, world)
	if cut.Frontiers[endpoint] != len(world.History(endpoint)) || cut.Frontiers[child] != len(world.History(child)) {
		t.Fatal("released result was not covered by the complete local causal cut")
	}
	fixture, _ := packetTestNetworks.Load(world)
	var exposed []Packet
	fixture.(*packetTestNetwork).dropper = func(packet Packet) bool {
		exposed = append(exposed, packet)
		return true
	}
	if err := world.AttemptDelivery(result); err != nil {
		t.Fatal(err)
	}
	if len(exposed) != 1 || exposed[0].MID != "result" || decodeBody[string](exposed[0].Body) != "first" {
		t.Fatalf("unexpected externally exposed result: %+v", exposed)
	}

	// Once that result is visible, recovery must remember which share produced
	// it. A peer cannot obtain a second result by crashing us and replacing the
	// forgotten input with another value under the same logical port.
	restored := newSnapshotPacketWorld(t, directory)
	addParty(restored)
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	restoredParent := restored.actor(endpoint).stateMachine.(*snapshotCausalParent)
	if restoredParent.Share != "first" || countEventKind(restored.History(endpoint), EventReceive) != 1 {
		t.Fatal("recovery forgot the ingress that justified the exposed result")
	}
	conflict := NewMessagePacket(endpoint.SID, networkParty2, networkParty1, "share", "second")
	restored.ArrivalFrom(networkParty2, networkParty1, conflict)
	if len(restored.Deliverable()) != 0 {
		t.Fatal("a conflicting second share became admissible after recovery")
	}
	mustNetworkStep(t, restored, endpoint)
	if restoredParent.Share != "first" || countEventKind(restored.History(endpoint), EventSend) != 1 {
		t.Fatal("recovery enabled a second result from a different share")
	}
}

func addSnapshotReplayParty(t *testing.T, world *TestParties, party ID) Endpoint {
	t.Helper()
	library := NewLibrary()
	if party == networkParty1 {
		library.Register[snapshotReplaySender]("base")
	} else {
		library.Register[snapshotReplayReceiver]("base")
	}
	if err := world.AddParty(party, library); err != nil {
		t.Fatal(err)
	}
	return Endpoint{SID: BaseSID, Party: party}
}

func addSnapshotParentParty(t *testing.T, world *TestParties) Endpoint {
	t.Helper()
	library := NewLibrary()
	library.Register[snapshotParent]("base")
	library.Register[snapshotChild](snapshotChildProtocol)
	if err := world.AddParty(networkParty1, library); err != nil {
		t.Fatal(err)
	}
	return Endpoint{SID: BaseSID, Party: networkParty1}
}

func addSnapshotStreamParty(t *testing.T, world *TestParties) Endpoint {
	t.Helper()
	library := NewLibrary()
	library.Register[snapshotStreamProducer]("base")
	library.Register[snapshotStreamConsumer](snapshotStreamChild)
	if err := world.AddParty(networkParty1, library); err != nil {
		t.Fatal(err)
	}
	return Endpoint{SID: BaseSID, Party: networkParty1}
}

func addSnapshotDefaultCursorParty(t *testing.T, world *TestParties) Endpoint {
	t.Helper()
	library := NewLibrary()
	library.Register[snapshotStreamProducer]("base")
	library.Register[snapshotDefaultCursorConsumer](snapshotStreamChild)
	if err := world.AddParty(networkParty1, library); err != nil {
		t.Fatal(err)
	}
	return Endpoint{SID: BaseSID, Party: networkParty1}
}

func addSnapshotDefaultOutputParty(t *testing.T, world *TestParties) Endpoint {
	t.Helper()
	library := NewLibrary()
	library.Register[snapshotDefaultOutputConsumer]("base")
	library.Register[snapshotOutputProducer](snapshotOutputChild)
	if err := world.AddParty(networkParty1, library); err != nil {
		t.Fatal(err)
	}
	return Endpoint{SID: BaseSID, Party: networkParty1}
}

func eventsEqual(left, right []Event) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if !equalEvents(left[index], right[index]) {
			return false
		}
	}
	return true
}

func newSnapshotPacketWorld(t *testing.T, directory string) *TestParties {
	t.Helper()
	world := NewTestParties(withFixtureStorage(directory))
	attachPacketTestNetwork(t, world)
	return world
}

func mustSnapshotForTest(t *testing.T, world *TestParties) Snapshot {
	t.Helper()
	cut, err := world.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return cut
}

func readSnapshotManifestForTest(t *testing.T, directory string, generation uint64) snapshotManifest {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(directory, "snapshots", snapshotGenerationName(generation), "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest snapshotManifest
	if err := json.Unmarshal(contents, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}
