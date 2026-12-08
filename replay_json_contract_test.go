package dissy

import "testing"

type replayJSONSelfMachine[T any] struct {
	Ports
	started  Once
	generate func() T
	chosen   T
}

func (machine *replayJSONSelfMachine[T]) Activate(schedule *Schedule) {
	if !machine.started.First() {
		return
	}
	machine.chosen = schedule.Choice(choiceCID, machine.generate)
	schedule.ListenAs[T](machine.Me(), choiceMID)
	schedule.Send(machine.Me(), choiceMID, machine.chosen)
}

func TestReplayAcceptsCompatibleGoTypesWithIdenticalJSON(t *testing.T) {
	directory := t.TempDir()
	world, endpoint := worldWithChoiceMachine(t, directory, func() StateMachine {
		return &replayJSONSelfMachine[int]{generate: func() int { return 7 }}
	})
	mustNetworkStep(t, world, endpoint)
	history := world.History(endpoint)
	mustSnapshotForTest(t, world)

	generate := func() int64 {
		t.Fatal("replay called the Choice generator")
		return 0
	}
	restored, _ := worldWithChoiceMachine(t, directory, func() StateMachine { return &replayJSONSelfMachine[int64]{generate: generate} })
	if _, err := restored.Restore(); err != nil {
		t.Fatalf("restore rejected compatible Go types with identical JSON: %v", err)
	}
	replayed := restored.actor(endpoint).stateMachine.(*replayJSONSelfMachine[int64])
	if replayed.chosen != 7 {
		t.Fatalf("replayed choice = %d, want 7", replayed.chosen)
	}
	if got, ok := replayed.Messages.GetAs[int](networkParty1, choiceMID); !ok || got != 7 {
		t.Fatalf("restored self-message = %d, %v; want 7, true", got, ok)
	}
	if !eventsEqual(restored.History(endpoint), history) {
		t.Fatalf("compatible Go types changed the replayed history: %+v", restored.History(endpoint))
	}
}

type replayJSONByte uint8

type replayJSONListener[T any] struct {
	Ports
	started Once
}

func (machine *replayJSONListener[T]) Activate(schedule *Schedule) {
	if machine.started.First() {
		schedule.ListenAs[T](networkParty1, networkMID)
	}
}

func TestRestoreReconstructsTypedListenWithoutRecordedGoType(t *testing.T) {
	directory := t.TempDir()
	world := newSnapshotPacketWorld(t, directory)
	addNetworkParty(t, world, networkParty1, &networkSender{})
	receiver := addNetworkParty(t, world, networkParty2, &replayJSONListener[uint8]{})
	mustNetworkStep(t, world, receiver)
	history := world.History(receiver)
	mustSnapshotForTest(t, world)

	restored := newSnapshotPacketWorld(t, directory)
	addNetworkPartyFactory(t, restored, networkParty1, func() StateMachine { return &networkSender{} })
	addNetworkPartyFactory(t, restored, networkParty2, func() StateMachine { return &replayJSONListener[replayJSONByte]{} })
	if _, err := restored.Restore(); err != nil {
		t.Fatalf("restore rejected the equivalent named admission type: %v", err)
	}
	party := restored.party(networkParty2)
	key := networkMessageKey()
	for _, body := range []Body{Body(`"7"`), Body(`256`)} {
		packet := NewMessagePacket(receiver.SID, networkParty1, networkParty2, networkMID, body)
		restored.ArrivalFrom(networkParty1, networkParty2, packet)
		if got := party.Receivable(); len(got) != 0 {
			t.Fatalf("body %s passed the restored typed listen: %v", body, got)
		}
		if got := restored.OpenListens(); len(got) != 1 || got[0] != key {
			t.Fatalf("rejected body %s consumed the restored listen: %v", body, got)
		}
	}

	valid := NewMessagePacket(receiver.SID, networkParty1, networkParty2, networkMID, 7)
	restored.ArrivalFrom(networkParty1, networkParty2, valid)
	if got := party.Receivable(); len(got) != 1 || got[0] != key {
		t.Fatalf("valid integer did not match the restored listen: %v", got)
	}
	if !eventsEqual(restored.History(receiver), history) {
		t.Fatal("remote matching changed Actor history before Receive")
	}
	if err := party.Receive(key); err != nil {
		t.Fatal(err)
	}
	replayed := restored.actor(receiver).stateMachine.(*replayJSONListener[replayJSONByte])
	if got, ok := replayed.Messages.GetAs[int](networkParty1, networkMID); !ok || got != 7 {
		t.Fatalf("restored typed admission = %d, %v; want 7, true", got, ok)
	}
}
