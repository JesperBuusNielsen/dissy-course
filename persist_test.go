package dissy

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func newPersistOwnerForTest(t *testing.T, directory string) (*Persist, Endpoint) {
	t.Helper()
	persist, err := NewPersist(directory)
	if err != nil {
		t.Fatal(err)
	}
	if err := persist.registerParty(snapshotPartyRef{Party: "P1", Transport: TransportQUIC}, &failureDomain{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = persist.Close() })
	return persist, Endpoint{SID: BaseSID, Party: "P1"}
}

func persistSendForTest(endpoint Endpoint) Event {
	return Event{
		Kind: EventSend, From: endpoint, To: Endpoint{SID: endpoint.SID, Party: "P2"},
		MID: "message", Body: encodeBody("hello"),
	}
}

func journalPersistSendForTest(t *testing.T, persist *Persist, endpoint Endpoint) {
	t.Helper()
	if err := persist.Journal(journalBatch{Actors: []actorJournal{{
		Endpoint: endpoint, Protocol: "test", Records: []Event{{Kind: EventActivate}, persistSendForTest(endpoint)},
	}}}); err != nil {
		t.Fatal(err)
	}
}

func TestPersistJournalAppendsOwnedRecordsBeforeCheckpoint(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "state")
	persist, endpoint := newPersistOwnerForTest(t, directory)
	if err := persist.Journal(journalBatch{Actors: []actorJournal{{Endpoint: endpoint, Protocol: "test"}}}); err != nil {
		t.Fatal(err)
	}
	records := []Event{
		{Kind: EventActivate},
		{Kind: EventChoice, From: endpoint, To: endpoint, CID: "coin", Body: encodeBody(7)},
		persistSendForTest(endpoint),
	}
	want := cloneEvents(records)
	if err := persist.Journal(journalBatch{Actors: []actorJournal{{
		Endpoint: endpoint, Protocol: "test", Records: records,
	}}}); err != nil {
		t.Fatal(err)
	}
	records[1].Body[0] = '8'
	records[2].MID = "changed"
	waitPersistWriterForTest(persist)
	if _, err := os.Stat(filepath.Join(directory, "actors", actorLogFileName(endpoint))); err != nil {
		t.Fatalf("background journal did not append: %v", err)
	}
	if generation, err := readCurrentGeneration(directory); err != nil || generation != 0 {
		t.Fatalf("append published before checkpoint: generation=%d, error=%v", generation, err)
	}
	if !persist.Dirty() || persist.durable(endpoint, len(want)) {
		t.Fatal("staged journal should be dirty and not durable")
	}
	cut, err := persist.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if persist.Dirty() || !persist.durable(endpoint, len(want)) || persist.durable(endpoint, len(want)+1) {
		t.Fatal("Snapshot did not publish exactly the staged frontier")
	}
	cut.Frontiers[endpoint] = 999
	if persist.durable(endpoint, 999) {
		t.Fatal("returned frontier map aliases Persist state")
	}
	image, loaded, _, err := persist.load()
	if err != nil {
		t.Fatal(err)
	}
	if len(image.actors) != 1 || !eventsEqual(image.actors[0].History, want) || loaded.Frontiers[endpoint] != len(want) {
		t.Fatalf("staged history was not owned and preserved: %+v", image.actors)
	}
	unchanged, err := persist.Snapshot()
	if err != nil || unchanged.Generation != loaded.Generation {
		t.Fatalf("clean Snapshot changed generation: %+v, %v", unchanged, err)
	}
	if err := persist.Journal(journalBatch{Actors: []actorJournal{{
		Endpoint: endpoint, Protocol: "test", From: len(want), Records: []Event{{Kind: EventActivate}},
	}}}); err != nil {
		t.Fatal(err)
	}
	if !persist.Dirty() {
		t.Fatal("a silent activation must dirty the journal")
	}
	waitPersistWriterForTest(persist)
	fresh, _ := newPersistOwnerForTest(t, directory)
	restoredImage, restoredCut, acknowledged, err := fresh.load()
	if err != nil {
		t.Fatal(err)
	}
	if fresh.durable(endpoint, len(want)) {
		t.Fatal("loading a candidate released durability before replay acceptance")
	}
	if err := fresh.acceptRestored(restoredImage, restoredCut, acknowledged); err != nil {
		t.Fatal(err)
	}
	if fresh.Dirty() || !fresh.durable(endpoint, len(want)) || fresh.durable(endpoint, len(want)+1) {
		t.Fatal("recovery included the unsnapshotted silent activation")
	}
}

func TestPersistJournalStagesLocalActionAllOrNothing(t *testing.T) {
	persist, parent := newPersistOwnerForTest(t, filepath.Join(t.TempDir(), "state"))
	child := parent.Child("child")
	if err := persist.Journal(journalBatch{Actors: []actorJournal{{Endpoint: parent, Protocol: "parent"}}}); err != nil {
		t.Fatal(err)
	}
	input := Event{Kind: EventInput, From: parent, To: child, MID: "start", Body: encodeBody("hello")}
	batch := journalBatch{Actors: []actorJournal{
		{Endpoint: parent, Protocol: "parent", Records: []Event{{Kind: EventActivate}, input}},
		{Endpoint: child, Protocol: "child", From: 1, Records: []Event{input}},
	}}
	if err := persist.Journal(batch); err == nil {
		t.Fatal("accepted a child append with the wrong starting position")
	}
	if len(persist.actors[parent].History) != 0 || len(persist.actors) != 1 {
		t.Fatal("rejected batch partially changed the parent or created the child")
	}
	batch.Actors[1].From = 0
	if err := persist.Journal(batch); err != nil {
		t.Fatal(err)
	}
	cut, err := persist.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if cut.Frontiers[parent] != 2 || cut.Frontiers[child] != 1 {
		t.Fatalf("local action was not published as a whole: %+v", cut.Frontiers)
	}
	duplicate := journalBatch{Actors: []actorJournal{
		{Endpoint: parent, Protocol: "parent", From: 2, Records: []Event{{Kind: EventActivate}}},
		{Endpoint: parent, Protocol: "parent", From: 3, Records: []Event{{Kind: EventActivate}}},
	}}
	if err := persist.Journal(duplicate); err == nil || persist.Dirty() {
		t.Fatal("duplicate Actor append was accepted or changed the staged journal")
	}
}

func TestPersistSnapshotIncludesACKOnlyChanges(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "state")
	persist, endpoint := newPersistOwnerForTest(t, directory)
	journalPersistSendForTest(t, persist, endpoint)
	first, err := persist.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	key := persistSendForTest(endpoint).messageKey()
	if err := persist.RecordACK(key); err != nil {
		t.Fatal(err)
	}
	if !persist.Dirty() {
		t.Fatal("ACK-only changes must offer Snapshot")
	}
	if _, err := os.Stat(filepath.Join(directory, transportACKStoreFileName)); !os.IsNotExist(err) {
		t.Fatalf("RecordACK wrote the ledger before Snapshot: %v", err)
	}
	before, _ := newPersistOwnerForTest(t, directory)
	_, _, acknowledged, err := before.load()
	if err != nil || len(acknowledged) != 0 {
		t.Fatalf("unsnapshotted ACK survived recovery: %v, %v", acknowledged, err)
	}
	second, err := persist.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if persist.Dirty() || second.Generation <= first.Generation || !equalFrontiers(first.Frontiers, second.Frontiers) {
		t.Fatalf("ACK-only Snapshot did not complete: first=%+v, second=%+v", first, second)
	}
	after, _ := newPersistOwnerForTest(t, directory)
	image, cut, acknowledged, err := after.load()
	if err != nil {
		t.Fatal(err)
	}
	if _, found := acknowledged[key]; !found || len(acknowledged) != 1 {
		t.Fatalf("durable ACK was not restored: %+v", acknowledged)
	}
	if len(image.actors[0].History) != 2 {
		t.Fatal("transport ACK entered the Actor journal")
	}
	if err := after.acceptRestored(image, cut, acknowledged); err != nil {
		t.Fatal(err)
	}
	if err := after.RecordACK(key); err != nil || after.Dirty() {
		t.Fatalf("duplicate durable ACK dirtied persistence: %v", err)
	}
}

func TestPersistSnapshotFailureDoesNotReleaseDurability(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "state")
	persist, endpoint := newPersistOwnerForTest(t, directory)
	journalPersistSendForTest(t, persist, endpoint)
	// Force ACK-ledger loading to fail after publication of the Actor files.
	waitPersistWriterForTest(persist)
	if err := os.MkdirAll(filepath.Join(directory, transportACKStoreFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := persist.Snapshot(); err == nil {
		t.Fatal("Snapshot unexpectedly succeeded with an unreadable ACK ledger")
	}
	if persist.durable(endpoint, 2) || !persist.Dirty() || persist.generation != 0 {
		t.Fatal("failed Snapshot released its new frontier")
	}
}

func TestPersistResolvesDirectoryOnce(t *testing.T) {
	first := t.TempDir()
	t.Chdir(first)
	persist, err := NewPersist("state")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	want := filepath.Join(first, "state")
	if persist.store.directory != want || persist.ackStore.directory != want {
		t.Fatalf("persistence directories moved: %q, %q", persist.store.directory, persist.ackStore.directory)
	}
	if _, err := NewPersist("  "); err == nil {
		t.Fatal("accepted an empty persistence directory")
	}
}

func TestDurableDirectorySyncsEveryNewParent(t *testing.T) {
	existing := t.TempDir()
	party := filepath.Join(existing, "P1")
	base := filepath.Join(party, "base")
	directory := filepath.Join(base, "snapshots")
	var synced []string
	if err := makeDurableDirectoryWithSync(directory, func(parent string) error {
		synced = append(synced, parent)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Dir(existing), existing, party, base}
	if !slices.Equal(synced, want) {
		t.Fatalf("directory creation synced %v, want %v", synced, want)
	}
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		t.Fatalf("nested directory was not created: %v", err)
	}
}

func TestDurableDirectoryRetriesFailedParentSync(t *testing.T) {
	existing := t.TempDir()
	party := filepath.Join(existing, "P1")
	directory := filepath.Join(party, "base")
	failure := errors.New("injected directory sync failure")
	err := makeDurableDirectoryWithSync(directory, func(parent string) error {
		if parent == existing {
			return failure
		}
		return nil
	})
	if !errors.Is(err, failure) {
		t.Fatalf("directory sync failure was ignored: %v", err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("continued creating directories after failed sync: %v", err)
	}
	var synced []string
	if err := makeDurableDirectoryWithSync(directory, func(parent string) error {
		synced = append(synced, parent)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{existing, party}; !slices.Equal(synced, want) {
		t.Fatalf("retry skipped the previously failed parent: got %v, want %v", synced, want)
	}
}

func TestPersistSnapshotCreatesNestedDirectoryDurably(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "P1", "base", "session")
	persist, endpoint := newPersistOwnerForTest(t, directory)
	journalPersistSendForTest(t, persist, endpoint)
	waitPersistWriterForTest(persist)
	if generation, err := readCurrentGeneration(directory); err != nil || generation != 0 {
		t.Fatalf("journal committed without a checkpoint: generation=%d, error=%v", generation, err)
	}
	if _, err := persist.Snapshot(); err != nil {
		t.Fatal(err)
	}
	fresh, _ := newPersistOwnerForTest(t, directory)
	image, cut, _, err := fresh.load()
	if err != nil || len(image.actors) != 1 || cut.Frontiers[endpoint] != 2 {
		t.Fatalf("nested snapshot was not recoverable: cut=%+v, error=%v", cut, err)
	}
}

func TestPersistRejectsIndependentRecoveryDomains(t *testing.T) {
	transport := NewInMemoryTransport()
	first := NewParty("P1", idleTestLibrary())

	second := NewParty("P2", idleTestLibrary())

	for _, party := range []*Party{first, second} {
		party.SetTransport(transport)
	}
	persist, err := NewPersist(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := first.SetPersist(persist); err != nil {
		t.Fatal(err)
	}
	if err := second.SetPersist(persist); err == nil || !strings.Contains(err.Error(), "different failure domains") {
		t.Fatalf("sharing Persist across independently constructed Parties returned %v", err)
	}
	if second.persistence() != nil || len(persist.parties) != 1 || persist.domain != first.domain {
		t.Fatal("rejected attachment changed persistence ownership")
	}
	separate, err := NewPersist(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := second.SetPersist(separate); err != nil {
		t.Fatalf("rejected sharing poisoned a later valid attachment: %v", err)
	}
}

func TestSharedCutContainsBothParties(t *testing.T) {
	world := NewTestParties(withFixtureStorage(t.TempDir()))
	for _, id := range []ID{"P1", "P2"} {
		if err := world.AddParty(id, idleTestLibrary()); err != nil {
			t.Fatal(err)
		}
	}
	if world.persist.domain != world.domain || len(world.persist.parties) != 2 {
		t.Fatal("shared-domain Parties did not register with one Persist")
	}
	if _, err := world.Snapshot(); err != nil {
		t.Fatal(err)
	}
}

// Wait for appended bytes, without requesting durability or closing the owner.
func waitPersistWriterForTest(persist *Persist) {
	persist.mu.Lock()
	done := persist.workerDone
	persist.mu.Unlock()
	if done != nil {
		<-done
	}
}
