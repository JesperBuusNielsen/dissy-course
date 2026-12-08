package dissy

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Removing the final complete record models a crash before that append became
// visible, without inventing a separate test encoding of the journal format.
func publicationWithoutLastRecord(t *testing.T, contents []byte) []byte {
	t.Helper()
	if len(contents) == 0 || contents[len(contents)-1] != '\n' {
		t.Fatal("expected complete publication records")
	}
	end := bytes.LastIndexByte(contents[:len(contents)-1], '\n') + 1
	return bytes.Clone(contents[:end])
}

func TestPublicationRecoveryRestoresWitnessAndPrunesVolatileTail(t *testing.T) {
	directory := t.TempDir()
	store := &snapshotStore{directory: directory}
	appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 0, appendTestEvent("durable")))
	generation := appendStorageMustPublish(t, store)
	journalPath := filepath.Join(directory, "Current.txt")
	intent := publicationWithoutLastRecord(t, appendStorageRead(t, journalPath))
	if err := os.WriteFile(journalPath, intent, 0o600); err != nil {
		t.Fatal(err)
	}
	state, exists, err := readPublicationJournal(directory)
	if err != nil || !exists || state.Generation != generation || state.PersistedRecorded {
		t.Fatalf("fixture did not stop after WILL: state=%+v, exists=%v, error=%v", state, exists, err)
	}
	appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 1, appendTestEvent("volatile")))
	reloaded := &snapshotStore{directory: directory}
	image, restored, err := reloaded.loadCurrent()
	if err != nil || restored != generation || len(image.actors) != 1 || len(image.actors[0].History) != 1 || image.actors[0].History[0].MID != "durable" {
		t.Fatalf("recover WILL: generation=%d, image=%+v, error=%v", restored, image, err)
	}
	repaired := appendStorageRead(t, journalPath)
	state, _, err = readPublicationJournal(directory)
	if err != nil || state.Generation != generation || !state.PersistedRecorded || !bytes.HasPrefix(repaired, intent) || len(repaired) <= len(intent) {
		t.Fatalf("recovery did not append PERSISTED: state=%+v, error=%v", state, err)
	}
	witness, err := decodePublicationRecord(repaired[len(intent):])
	if err != nil || witness != fmt.Sprintf("PERSIST %d PERSISTED %s", generation, publicationManifestPath(generation)) {
		t.Fatalf("unexpected recovery record: %q, error=%v", witness, err)
	}
	if _, _, err := (&snapshotStore{directory: directory}).loadCurrent(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(repaired, appendStorageRead(t, journalPath)) {
		t.Fatal("repeated recovery appended a second witness")
	}
}

func TestPublicationRecoveryIgnoresAttemptWithoutIntentAndTornTail(t *testing.T) {
	directory := t.TempDir()
	store := &snapshotStore{directory: directory}
	appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 0, appendTestEvent("durable")))
	first := appendStorageMustPublish(t, store)
	journalPath := filepath.Join(directory, "Current.txt")
	firstPublication := appendStorageRead(t, journalPath)
	appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 1, appendTestEvent("uncommitted")))
	second := appendStorageMustPublish(t, store)
	secondRecords := bytes.SplitAfter(appendStorageRead(t, journalPath)[len(firstPublication):], []byte("\n"))
	if len(secondRecords) < 3 {
		t.Fatal("second checkpoint did not write progress, intent, and witness")
	}
	validPrefix := append(bytes.Clone(firstPublication), secondRecords[0]...)
	crashed := append(bytes.Clone(validPrefix), secondRecords[1][:len(secondRecords[1])/2]...)
	if err := os.WriteFile(journalPath, crashed, 0o600); err != nil {
		t.Fatal(err)
	}
	reloaded := &snapshotStore{directory: directory}
	image, restored, err := reloaded.loadCurrent()
	if err != nil || restored != first || len(image.actors) != 1 || len(image.actors[0].History) != 1 || image.actors[0].History[0].MID != "durable" {
		t.Fatalf("recovery used an attempt without WILL: generation=%d, image=%+v, error=%v", restored, image, err)
	}
	if !bytes.Equal(appendStorageRead(t, journalPath), validPrefix) {
		t.Fatal("recovery did not discard exactly the incomplete final record")
	}
	if _, err := os.Stat(filepath.Join(directory, "snapshots", snapshotGenerationName(second))); !os.IsNotExist(err) {
		t.Fatalf("uncommitted manifest survived: %v", err)
	}
	appendStorageMustAppend(t, reloaded, appendTestAction(appendTestEndpoint, 1, appendTestEvent("replacement")))
	third := appendStorageMustPublish(t, reloaded)
	if third <= second {
		t.Fatalf("reused an attempted generation: got %d after attempt %d", third, second)
	}
	image, restored, err = (&snapshotStore{directory: directory}).loadCurrent()
	if err != nil || restored != third || len(image.actors[0].History) != 2 || image.actors[0].History[1].MID != "replacement" {
		t.Fatalf("could not append after interrupted attempt: generation=%d, image=%+v, error=%v", restored, image, err)
	}
}

func TestPublicationRecoveryRejectsCommittedManifestDamageBeforePruning(t *testing.T) {
	for _, damage := range []string{"missing", "invalid"} {
		t.Run(damage, func(t *testing.T) {
			directory := t.TempDir()
			store := &snapshotStore{directory: directory}
			appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 0, appendTestEvent("durable")))
			generation := appendStorageMustPublish(t, store)
			journalPath := filepath.Join(directory, "Current.txt")
			intent := publicationWithoutLastRecord(t, appendStorageRead(t, journalPath))
			if err := os.WriteFile(journalPath, intent, 0o600); err != nil {
				t.Fatal(err)
			}
			appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 1, appendTestEvent("volatile")))
			actorPath := appendStorageActorPath(directory, appendTestEndpoint)
			actorBefore := appendStorageRead(t, actorPath)
			manifestPath := filepath.Join(directory, "snapshots", snapshotGenerationName(generation), "manifest.json")
			var err error
			if damage == "missing" {
				err = os.Remove(manifestPath)
			} else {
				err = os.WriteFile(manifestPath, []byte("{incomplete"), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := (&snapshotStore{directory: directory}).loadCurrent(); err == nil {
				t.Fatal("accepted a damaged manifest named by WILL")
			}
			if !bytes.Equal(actorBefore, appendStorageRead(t, actorPath)) {
				t.Fatal("pruned Actor data before validating the committed manifest")
			}
			if !bytes.Equal(intent, appendStorageRead(t, journalPath)) {
				t.Fatal("published a generation before validating its committed manifest")
			}
		})
	}
}

func TestPersistHasSnapshotRequiresCommittedIntent(t *testing.T) {
	for _, state := range []string{"empty", "in-progress", "intent", "witness-recorded"} {
		t.Run(state, func(t *testing.T) {
			directory := t.TempDir()
			store := &snapshotStore{directory: directory}
			appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 0, appendTestEvent("durable")))
			appendStorageMustPublish(t, store)
			journalPath := filepath.Join(directory, "Current.txt")
			contents := appendStorageRead(t, journalPath)
			switch state {
			case "empty":
				contents = nil
			case "in-progress":
				contents = publicationWithoutLastRecord(t, publicationWithoutLastRecord(t, contents))
			case "intent":
				contents = publicationWithoutLastRecord(t, contents)
			}
			if err := os.WriteFile(journalPath, contents, 0o600); err != nil {
				t.Fatal(err)
			}
			persist, err := NewPersist(directory)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = persist.Close() })
			hasSnapshot, err := persist.HasSnapshot()
			want := state == "intent" || state == "witness-recorded"
			if err != nil || hasSnapshot != want {
				t.Fatalf("HasSnapshot = %v, %v; want %v", hasSnapshot, err, want)
			}
			if !bytes.Equal(contents, appendStorageRead(t, journalPath)) {
				t.Fatal("read-only snapshot probe modified the journal")
			}
		})
	}
}

func TestFirstCheckpointWithExistingWorkerFiles(t *testing.T) {
	root := t.TempDir()
	lock := filepath.Join(root, "worker.lock")
	if err := os.WriteFile(lock, []byte("worker"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A crash can also leave these empty directories before the journal is created.
	for _, name := range []string{"actors", "snapshots"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	persist, err := NewPersist(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = persist.Close() })
	if has, err := persist.HasSnapshot(); err != nil || has {
		t.Fatalf("first startup: HasSnapshot = %v, %v", has, err)
	}
	appendStorageMustAppend(t, persist.store, appendTestAction(appendTestEndpoint, 0, appendTestEvent("fresh")))
	appendStorageMustPublish(t, persist.store)
	if has, err := persist.HasSnapshot(); err != nil || !has {
		t.Fatalf("after first checkpoint: HasSnapshot = %v, %v", has, err)
	}
	if string(appendStorageRead(t, lock)) != "worker" {
		t.Fatal("startup changed worker.lock")
	}
}

func TestMissingPublicationStateLeavesPersistentDataIntact(t *testing.T) {
	for _, test := range []struct {
		name        string
		path        string
		withJournal bool
	}{
		{"actor log", filepath.Join("actors", actorLogFileName(appendTestEndpoint)), false},
		{"manifest", publicationManifestPath(1), false},
		{"ACK ledger", transportACKStoreFileName, false},
		{"ACK ledger without committed intent", transportACKStoreFileName, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, test.path)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			data := []byte("existing persistent data")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			journal := filepath.Join(root, publicationJournalName)
			if test.withJournal {
				if err := os.WriteFile(journal, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			persist, err := NewPersist(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = persist.Close() })
			if _, err := persist.HasSnapshot(); err == nil {
				t.Fatal("startup accepted inconsistent persistent data")
			}
			if _, _, err := persist.store.loadCurrent(); err == nil {
				t.Fatal("restored a checkpoint without a published manifest")
			}
			if _, err := persist.store.publishAppended(appendTestParties); err == nil {
				t.Fatal("published over inconsistent persistent data")
			}
			if !bytes.Equal(appendStorageRead(t, path), data) {
				t.Fatal("startup changed the existing data")
			}
			if test.withJournal {
				if len(appendStorageRead(t, journal)) != 0 {
					t.Fatal("startup changed the journal")
				}
			} else if _, err := os.Stat(journal); !os.IsNotExist(err) {
				t.Fatalf("startup created a journal: %v", err)
			}
		})
	}
}

func TestInterruptedFirstCheckpointCanStartAgain(t *testing.T) {
	root := t.TempDir()
	store := &snapshotStore{directory: root}
	appendStorageMustAppend(t, store, appendTestAction(appendTestEndpoint, 0, appendTestEvent("unpublished")))
	first := appendStorageMustPublish(t, store)
	journal := filepath.Join(root, publicationJournalName)
	lines := bytes.SplitAfter(appendStorageRead(t, journal), []byte("\n"))
	// Only the first IN PROGRESS record and half of its WILL reached disk.
	torn := append(bytes.Clone(lines[0]), lines[1][:len(lines[1])/2]...)
	if err := os.WriteFile(journal, torn, 0o600); err != nil {
		t.Fatal(err)
	}
	if generation, err := readCurrentGeneration(root); err != nil || generation != 0 {
		t.Fatalf("discovered interrupted first checkpoint: %d, %v", generation, err)
	}
	restarted := &snapshotStore{directory: root}
	appendStorageMustAppend(t, restarted, appendTestAction(appendTestEndpoint, 0, appendTestEvent("fresh")))
	second := appendStorageMustPublish(t, restarted)
	image, generation, err := (&snapshotStore{directory: root}).loadCurrent()
	if err != nil || second <= first || generation != second || len(image.actors) != 1 ||
		len(image.actors[0].History) != 1 || image.actors[0].History[0].MID != "fresh" {
		t.Fatalf("restart after torn first checkpoint: generation=%d, image=%+v, error=%v", generation, image, err)
	}
}
