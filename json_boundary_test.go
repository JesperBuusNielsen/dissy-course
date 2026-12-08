package dissy

import (
	"bytes"
	"slices"
	"testing"
)

func TestEncodingBodyIsIdempotentAndOwnsItsBytes(t *testing.T) {
	raw := Body(`{ "value": "<", "items": [1, 2] }`)
	once := encodeBody(raw)
	twice := encodeBody(once)
	if !bytes.Equal(once, twice) {
		t.Fatalf("encoding an encoded Body changed it: once %s, twice %s", once, twice)
	}
	if !validBody(once) {
		t.Fatalf("encoded Body is not valid JSON: %s", once)
	}

	raw[2] = 'X'
	if !bytes.Equal(once, twice) {
		t.Fatal("mutating the source Body changed framework-owned bytes")
	}
}

func TestEncodingBodyRejectsInvalidJSON(t *testing.T) {
	defer func() {
		failure := recover()
		if _, ok := failure.(Violation); !ok {
			t.Fatalf("panic = %T(%v), want Violation", failure, failure)
		}
	}()
	_ = encodeBody(Body(`{"unfinished":`))
}

const (
	snapshotOpaqueChild ID = "SnapshotOpaqueChild"
	snapshotOpaqueMID   ID = "values"
)

type snapshotOpaqueProducer struct {
	Ports
	next int
}

func (machine *snapshotOpaqueProducer) Activate(schedule *Schedule) {
	if machine.next == 0 {
		schedule.Type(snapshotChildID, snapshotOpaqueChild)
	}
	switch machine.next {
	case 0:
		schedule.Input(snapshotChildID, snapshotOpaqueMID, Body(`{ "kind": "object" }`))
	case 1:
		schedule.Input(snapshotChildID, snapshotOpaqueMID, 2)
	case 2:
		schedule.Input(snapshotChildID, snapshotOpaqueMID, true)
	default:
		return
	}
	machine.next++
}

type snapshotOpaqueConsumer struct {
	Ports
	stream *Stream[Body]
	Seen   []string
}

func (machine *snapshotOpaqueConsumer) Activate(*Schedule) {
	if machine.stream == nil {
		machine.stream = machine.Inputs.Stream(snapshotOpaqueMID)
	}
	if body, ok := machine.stream.Next(); ok {
		machine.Seen = append(machine.Seen, string(body))
	}
}

func TestRestoreReconstructsOpaqueHeterogeneousStreamCursor(t *testing.T) {
	directory := t.TempDir()
	world := NewTestParties(withFixtureStorage(directory))
	parent := addSnapshotOpaqueParty(t, world)
	child := parent.Child(snapshotChildID)

	for range 2 {
		if err := world.Step(parent); err != nil {
			t.Fatal(err)
		}
		if err := world.Step(child); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := world.Snapshot(); err != nil {
		t.Fatal(err)
	}

	restored := NewTestParties(withFixtureStorage(directory))
	restoredParent := addSnapshotOpaqueParty(t, restored)
	if _, err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	consumer := restored.actor(child).stateMachine.(*snapshotOpaqueConsumer)
	if want := []string{`{"kind":"object"}`, `2`}; !slices.Equal(consumer.Seen, want) {
		t.Fatalf("restored opaque stream = %v, want %v", consumer.Seen, want)
	}

	if err := restored.Step(restoredParent); err != nil {
		t.Fatal(err)
	}
	if err := restored.Step(restoredParent.Child(snapshotChildID)); err != nil {
		t.Fatal(err)
	}
	if want := []string{`{"kind":"object"}`, `2`, `true`}; !slices.Equal(consumer.Seen, want) {
		t.Fatalf("continued opaque stream = %v, want %v", consumer.Seen, want)
	}
}

func addSnapshotOpaqueParty(t *testing.T, world *TestParties) Endpoint {
	t.Helper()
	library := NewLibrary()
	library.Register[snapshotOpaqueProducer]("base")
	library.Register[snapshotOpaqueConsumer](snapshotOpaqueChild)
	if err := world.AddParty(networkParty1, library); err != nil {
		t.Fatal(err)
	}
	return Endpoint{SID: BaseSID, Party: networkParty1}
}
