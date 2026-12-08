package dissy

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicationJournalIntentSurvivesMissingWitnessAndAbandonedAttempts(t *testing.T) {
	root := t.TempDir()
	state, exists, err := readPublicationJournal(root)
	if err != nil || exists || state.Generation != 0 {
		t.Fatalf("fresh journal: %+v, exists=%v, err=%v", state, exists, err)
	}
	journal, err := openPublicationJournal(root, state)
	if err != nil {
		t.Fatal(err)
	}
	for _, write := range []func() error{
		func() error { return journal.Begin(42) },
		func() error { return journal.Will(42) },
		func() error { return journal.Begin(43) },
	} {
		if err := write(); err != nil {
			t.Fatal(err)
		}
	}
	state, exists, err = readPublicationJournal(root)
	if err != nil || !exists || state.Generation != 42 || state.MaxGeneration != 43 || state.PersistedRecorded || state.TornTail {
		t.Fatalf("WILL must survive a later abandoned attempt: %+v, exists=%v, err=%v", state, exists, err)
	}
	// The caller validates generation 42's manifest before opening the writer.
	journal, err = openPublicationJournal(root, state)
	if err != nil {
		t.Fatal(err)
	}
	for _, write := range []func() error{
		func() error { return journal.Persisted(42) },
		func() error { return journal.Persisted(42) }, // Repeating the witness is harmless.
		func() error { return journal.Begin(44) },
		func() error { return journal.Will(44) },
		func() error { return journal.Persisted(44) },
	} {
		if err := write(); err != nil {
			t.Fatal(err)
		}
	}
	state, _, err = readPublicationJournal(root)
	if err != nil || state.Generation != 44 || state.MaxGeneration != 44 || !state.PersistedRecorded {
		t.Fatalf("next publication: %+v, err=%v", state, err)
	}
	contents, err := os.ReadFile(filepath.Join(root, publicationJournalName))
	if err != nil {
		t.Fatal(err)
	}
	if lines := bytes.Count(contents, []byte{'\n'}); lines != 8 || !bytes.Contains(contents, []byte("PERSIST 42 WILL snapshots/00000000000000000042/manifest.json")) {
		t.Fatalf("journal must retain earlier readable records: %q", contents)
	}
	if !bytes.Contains(contents, []byte("PERSIST 44 PERSISTED "+publicationManifestPath(44))) {
		t.Fatalf("writer must use WILL and PERSISTED record names: %q", contents)
	}
}

func TestPublicationJournalDiscardsOnlyIncompleteFinalRecord(t *testing.T) {
	base := publicationTestRecords(
		"PERSIST 1 IN PROGRESS",
		"PERSIST 1 WILL "+publicationManifestPath(1),
		"PERSIST 2 IN PROGRESS",
	)
	for _, phase := range []struct {
		name       string
		prefix     []byte
		last       []byte
		generation uint64
	}{
		{"intent", base, encodePublicationRecord("PERSIST 2 WILL " + publicationManifestPath(2)), 1},
		{"witness", append(bytes.Clone(base), encodePublicationRecord("PERSIST 2 WILL "+publicationManifestPath(2))...),
			encodePublicationRecord("PERSIST 2 PERSISTED " + publicationManifestPath(2)), 2},
	} {
		for cut := 1; cut < len(phase.last); cut++ {
			t.Run(phase.name+"/"+fmt.Sprint(cut), func(t *testing.T) {
				root := t.TempDir()
				path := filepath.Join(root, publicationJournalName)
				contents := append(bytes.Clone(phase.prefix), phase.last[:cut]...)
				if err := os.WriteFile(path, contents, 0o600); err != nil {
					t.Fatal(err)
				}
				state, _, err := readPublicationJournal(root)
				if err != nil || state.Generation != phase.generation || state.MaxGeneration != 2 || state.PersistedRecorded || !state.TornTail || state.ValidBytes != int64(len(phase.prefix)) {
					t.Fatalf("torn suffix: %+v, err=%v", state, err)
				}
				unchanged, _ := os.ReadFile(path)
				if !bytes.Equal(unchanged, contents) {
					t.Fatal("inspection modified the journal before manifest validation")
				}
				journal, err := openPublicationJournal(root, state)
				if err != nil {
					t.Fatal(err)
				}
				trimmed, _ := os.ReadFile(path)
				if !bytes.Equal(trimmed, phase.prefix) {
					t.Fatal("recovery changed complete records")
				}
				if err := journal.Persisted(phase.generation); err != nil {
					t.Fatal(err)
				}
				state, _, err = readPublicationJournal(root)
				if err != nil || state.Generation != phase.generation || !state.PersistedRecorded || state.TornTail {
					t.Fatalf("recovered publication: %+v, err=%v", state, err)
				}
			})
		}
	}
}

func TestPublicationJournalRejectsCompleteCorruptionAndInvalidSequences(t *testing.T) {
	will1 := "PERSIST 1 WILL " + publicationManifestPath(1)
	persisted1 := "PERSIST 1 PERSISTED " + publicationManifestPath(1)
	cases := map[string][]byte{
		"checksum":              []byte("21 " + strings.Repeat("0", 64) + " PERSIST 1 IN PROGRESS\n"),
		"length":                bytes.Replace(encodePublicationRecord("PERSIST 1 IN PROGRESS"), []byte("21 "), []byte("20 "), 1),
		"leading zero":          publicationTestRecords("PERSIST 01 IN PROGRESS"),
		"zero generation":       publicationTestRecords("PERSIST 0 IN PROGRESS"),
		"unknown phase":         publicationTestRecords("PERSIST 1 WHAT ever"),
		"intent without start":  publicationTestRecords(will1),
		"witness before intent": publicationTestRecords("PERSIST 1 IN PROGRESS", persisted1),
		"reused generation":     publicationTestRecords("PERSIST 1 IN PROGRESS", will1, "PERSIST 1 IN PROGRESS"),
		"duplicate intent":      publicationTestRecords("PERSIST 1 IN PROGRESS", will1, will1),
		"abandoned intent":      publicationTestRecords("PERSIST 1 IN PROGRESS", "PERSIST 2 IN PROGRESS", will1),
		"noncanonical path":     publicationTestRecords("PERSIST 1 IN PROGRESS", "PERSIST 1 WILL snapshots/1/manifest.json"),
		"outside path":          publicationTestRecords("PERSIST 1 IN PROGRESS", "PERSIST 1 WILL ../manifest.json"),
		"old generation witness": publicationTestRecords("PERSIST 1 IN PROGRESS", will1,
			"PERSIST 2 IN PROGRESS", "PERSIST 2 WILL "+publicationManifestPath(2), persisted1),
	}
	for name, contents := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, publicationJournalName)
			if err := os.WriteFile(path, contents, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := readPublicationJournal(root); err == nil {
				t.Fatalf("accepted invalid complete record: %q", contents)
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(contents, after) {
				t.Fatal("corruption must not be repaired or rolled back")
			}
		})
	}
}

func TestPublicationJournalRejectsChangesAfterValidation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, publicationJournalName)
	if err := os.WriteFile(path, publicationTestRecords("PERSIST 1 IN PROGRESS"), 0o600); err != nil {
		t.Fatal(err)
	}
	state, _, err := readPublicationJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	newContents := publicationTestRecords("PERSIST 1 IN PROGRESS", "PERSIST 1 WILL "+publicationManifestPath(1))
	if err := os.WriteFile(path, newContents, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openPublicationJournal(root, state); err == nil {
		t.Fatal("opened writer using stale validation")
	}
	contents, _ := os.ReadFile(path)
	if !bytes.Equal(contents, newContents) {
		t.Fatal("stale validation must not truncate newer records")
	}
}

func publicationTestRecords(payloads ...string) []byte {
	var contents []byte
	for _, payload := range payloads {
		contents = append(contents, encodePublicationRecord(payload)...)
	}
	return contents
}
