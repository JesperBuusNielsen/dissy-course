package dissy

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

var appendTestEndpoint = Endpoint{SID: "/base", Party: "P1"}
var appendTestParties = []snapshotPartyRef{{Party: "P1", Transport: TransportInMemory}}

func appendTestEvent(mid ID) Event {
	return Event{Kind: EventOutput, From: appendTestEndpoint, To: Endpoint{Party: "P1"}, MID: mid, Body: encodeBody("value")}
}

func appendTestAction(endpoint Endpoint, from int, events ...Event) journalBatch {
	return journalBatch{Actors: []actorJournal{{Endpoint: endpoint, Protocol: "base", From: from, Records: events}}}
}

func appendStorageMustAppend(t *testing.T, store *snapshotStore, action journalBatch) {
	t.Helper()
	if err := store.appendAction(action); err != nil {
		t.Fatal(err)
	}
}

func appendStorageMustPublish(t *testing.T, store *snapshotStore) uint64 {
	t.Helper()
	generation, err := store.publishAppended(appendTestParties)
	if err != nil {
		t.Fatal(err)
	}
	return generation
}

func appendStorageActorPath(directory string, endpoint Endpoint) string {
	return filepath.Join(directory, "actors", actorLogFileName(endpoint))
}

func appendStorageRead(t *testing.T, path string) []byte {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return contents
}

func TestAppendStorageGrowsFileWithoutRewritingPrefix(t *testing.T) {
	directory := t.TempDir()
	store := &snapshotStore{directory: directory}
	appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 0, appendTestEvent("one")))
	path := appendStorageActorPath(directory, appendTestEndpoint)
	before := appendStorageRead(t, path) // Journaling writes before any checkpoint.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	first := appendStorageMustPublish(t, store)
	journalPath := filepath.Join(directory, "Current.txt")
	journalBefore := appendStorageRead(t, journalPath)
	journalInfo, err := os.Stat(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 1, appendTestEvent("two")))
	second := appendStorageMustPublish(t, store)
	after := appendStorageRead(t, path)
	afterInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(info, afterInfo) || len(after) <= len(before) || !bytes.HasPrefix(after, before) {
		t.Fatal("checkpoint replaced the Actor file or changed its earlier prefix")
	}
	journalAfter := appendStorageRead(t, journalPath)
	journalAfterInfo, err := os.Stat(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(journalInfo, journalAfterInfo) || len(journalAfter) <= len(journalBefore) || !bytes.HasPrefix(journalAfter, journalBefore) {
		t.Fatal("checkpoint replaced the publication journal or changed its earlier prefix")
	}
	firstRef := readSnapshotManifestForTest(t, directory, first).Actors[0]
	secondRef := readSnapshotManifestForTest(t, directory, second).Actors[0]
	if firstRef.Bytes != int64(len(before)) || secondRef.Bytes != int64(len(after)) || secondRef.HistoryEvents != 2 {
		t.Fatalf("manifest prefixes = %+v then %+v", firstRef, secondRef)
	}
	if firstRef.File != secondRef.File {
		t.Fatal("checkpoint did not reuse the growing Actor file")
	}
	if _, err := os.Stat(filepath.Join(directory, "snapshots", snapshotGenerationName(second), "actors")); !os.IsNotExist(err) {
		t.Fatalf("checkpoint copied Actor files into the generation: %v", err)
	}
	reloaded := &snapshotStore{directory: directory}
	image, _, err := reloaded.loadCurrent()
	if err != nil || len(image.actors) != 1 || len(image.actors[0].History) != 2 {
		t.Fatalf("load growing log: %+v, %v", image, err)
	}
	appendStorageMustAppend(t, reloaded, appendTestAction(appendTestEndpoint, 2, appendTestEvent("three")))
	appendStorageMustPublish(t, reloaded)
	if _, _, err := (&snapshotStore{directory: directory}).loadCurrent(); err != nil {
		t.Fatalf("incremental digest after Restore: %v", err)
	}
}

func TestAppendStoragePrunesOnlyUncommittedTailsAndActors(t *testing.T) {
	directory := t.TempDir()
	store := &snapshotStore{directory: directory}
	appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 0, appendTestEvent("one")))
	first := appendStorageMustPublish(t, store)
	firstPublication := appendStorageRead(t, filepath.Join(directory, "Current.txt"))
	path := appendStorageActorPath(directory, appendTestEndpoint)
	committed := appendStorageRead(t, path)
	child := appendTestEndpoint.Child("child")
	input := Event{Kind: EventInput, From: appendTestEndpoint, To: child, MID: "new", Body: encodeBody("new child")}
	appendStorageMustAppend(t, store, journalBatch{Actors: []actorJournal{
		{Endpoint: appendTestEndpoint, Protocol: "base", From: 1, Records: []Event{input}},
		{Endpoint: child, Protocol: "Child", Records: []Event{input}},
	}})
	second := appendStorageMustPublish(t, store)
	// Model a fully written manifest whose intent never reached the journal.
	if err := os.WriteFile(filepath.Join(directory, "Current.txt"), firstPublication, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"kind":"incomplete`); err != nil {
		t.Fatal(err)
	}
	file.Close()
	reloaded := &snapshotStore{directory: directory}
	image, generation, err := reloaded.loadCurrent()
	if err != nil {
		t.Fatal(err)
	}
	if generation != first || len(image.actors) != 1 || len(image.actors[0].History) != 1 {
		t.Fatalf("recovered unpublished data: generation %d, image %+v", generation, image)
	}
	if !bytes.Equal(appendStorageRead(t, path), committed) {
		t.Fatal("did not truncate the entire uncommitted suffix")
	}
	for _, orphan := range []string{
		appendStorageActorPath(directory, child),
		filepath.Join(directory, "snapshots", snapshotGenerationName(second)),
	} {
		if _, err := os.Stat(orphan); !os.IsNotExist(err) {
			t.Fatalf("orphan survived recovery: %s, %v", orphan, err)
		}
	}
	appendStorageMustAppend(t, reloaded, appendTestAction(appendTestEndpoint, 1, appendTestEvent("replacement")))
	appendStorageMustPublish(t, reloaded)
	image, _, err = (&snapshotStore{directory: directory}).loadCurrent()
	if err != nil || len(image.actors[0].History) != 2 || image.actors[0].History[1].MID != "replacement" {
		t.Fatalf("append after pruning reintroduced discarded data: %+v, %v", image, err)
	}
}

func TestAppendStorageRejectsCommittedDamageBeforePruning(t *testing.T) {
	for _, damage := range []string{"missing", "short", "corrupt"} {
		t.Run(damage, func(t *testing.T) {
			directory := t.TempDir()
			store := &snapshotStore{directory: directory}
			other := Endpoint{SID: "/other", Party: "P1"}
			appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 0, appendTestEvent("one")))
			appendStorageMustAppend(t, store, appendTestAction(other, 0, appendTestEvent("other")))
			appendStorageMustPublish(t, store)
			path := appendStorageActorPath(directory, other)
			contents := appendStorageRead(t, path)
			var err error
			switch damage {
			case "missing":
				err = os.Remove(path)
			case "short":
				err = os.Truncate(path, int64(len(contents)-1))
			case "corrupt":
				contents = bytes.Replace(contents, []byte("value"), []byte("wrong"), 1)
				err = os.WriteFile(path, contents, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			// The first Actor has a valid prefix and a volatile tail. Recovery
			// must not modify even that tail before checking the damaged Actor.
			appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 1, appendTestEvent("volatile")))
			firstPath := appendStorageActorPath(directory, appendTestEndpoint)
			before := appendStorageRead(t, firstPath)
			if _, _, err := (&snapshotStore{directory: directory}).loadCurrent(); err == nil {
				t.Fatal("accepted damage inside a committed prefix")
			}
			if !bytes.Equal(before, appendStorageRead(t, firstPath)) {
				t.Fatal("pruned before validating every committed prefix")
			}
		})
	}
}

func TestAppendStorageCheckpointIncludesWholeLocalEgressBatches(t *testing.T) {
	directory := t.TempDir()
	store := &snapshotStore{directory: directory}
	parent := appendTestEndpoint
	childC, childD := parent.Child("C"), parent.Child("D")
	inputC := Event{Kind: EventInput, From: parent, To: childC, MID: "start", Body: encodeBody("C")}
	inputD := Event{Kind: EventInput, From: parent, To: childD, MID: "start", Body: encodeBody("D")}
	appendStorageMustAppend(t, store, journalBatch{Actors: []actorJournal{
		{Endpoint: parent, Protocol: "base", Records: []Event{inputC, inputD}},
		{Endpoint: childC, Protocol: "Child", Records: []Event{inputC}},
		{Endpoint: childD, Protocol: "Child", Records: []Event{inputD}},
	}})
	appendStorageMustPublish(t, store)
	// C was running at the request, but D completes first. The marker after
	// C must retain D as well, including both children and their parent IO.
	outputD := Event{Kind: EventOutput, From: childD, To: parent, MID: "D", Body: encodeBody("D")}
	outputC := Event{Kind: EventOutput, From: childC, To: parent, MID: "C", Body: encodeBody("C")}
	appendStorageMustAppend(t, store, journalBatch{Actors: []actorJournal{
		{Endpoint: childD, Protocol: "Child", From: 1, Records: []Event{outputD}},
		{Endpoint: parent, Protocol: "base", From: 2, Records: []Event{outputD}},
	}})
	appendStorageMustAppend(t, store, journalBatch{Actors: []actorJournal{
		{Endpoint: childC, Protocol: "Child", From: 1, Records: []Event{outputC}},
		{Endpoint: parent, Protocol: "base", From: 3, Records: []Event{outputC}},
	}})
	appendStorageMustPublish(t, store)
	// A later complete local transfer reached both files but not a checkpoint.
	later := Event{Kind: EventInput, From: parent, To: childC, MID: "later", Body: encodeBody("tail")}
	appendStorageMustAppend(t, store, journalBatch{Actors: []actorJournal{
		{Endpoint: parent, Protocol: "base", From: 4, Records: []Event{later}},
		{Endpoint: childC, Protocol: "Child", From: 2, Records: []Event{later}},
	}})
	image, _, err := (&snapshotStore{directory: directory}).loadCurrent()
	if err != nil {
		t.Fatal(err)
	}
	histories := make(map[Endpoint][]Event)
	for _, actor := range image.actors {
		histories[actor.Endpoint] = actor.History
	}
	if !slices.EqualFunc(histories[parent], []Event{inputC, inputD, outputD, outputC}, equalEvents) ||
		!slices.EqualFunc(histories[childC], []Event{inputC, outputC}, equalEvents) ||
		!slices.EqualFunc(histories[childD], []Event{inputD, outputD}, equalEvents) {
		t.Fatalf("checkpoint split local egress or retained later work: %+v", histories)
	}
}

func TestAppendStorageFreshStartDiscardsUnpublishedFirstAttempt(t *testing.T) {
	directory := t.TempDir()
	store := &snapshotStore{directory: directory}
	appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 0, appendTestEvent("lost")))
	restarted := &snapshotStore{directory: directory}
	appendStorageMustAppend(t, restarted, appendTestAction(appendTestEndpoint, 0, appendTestEvent("fresh")))
	appendStorageMustPublish(t, restarted)
	image, _, err := (&snapshotStore{directory: directory}).loadCurrent()
	if err != nil || len(image.actors) != 1 || len(image.actors[0].History) != 1 || image.actors[0].History[0].MID != "fresh" {
		t.Fatalf("unpublished first attempt survived: %+v, %v", image, err)
	}
}
