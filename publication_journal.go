package dissy

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const publicationJournalName = "Current.txt"

// WILL commits recoverable intent. PERSISTED witnesses its successful sync,
// not completed delivery or live frontier advancement.
// A later abandoned attempt does not supersede the most recent committed intent.
type publicationJournalState struct {
	// The last generation selected by a complete WILL record.
	Generation uint64
	// Highest reserved generation, including an incomplete attempt to publish.
	MaxGeneration     uint64
	PersistedRecorded bool
	// End of the last complete valid record, where a writer can resume after a
	// torn tail.
	ValidBytes int64
	TornTail   bool

	pending   uint64
	fileBytes int64
	exists    bool
}

// The persistence worker is the sole writer. Cached state avoids rereading the
// growing journal on every checkpoint. After a write error it must be reopened
// through recovery, never retried with an uncertain append position.
type publicationJournal struct {
	directory string
	state     publicationJournalState
	failed    error
}

// publicationManifestPath gives a generation its store-relative manifest name for
// use in journal records.
func publicationManifestPath(generation uint64) string {
	return "snapshots/" + snapshotGenerationName(generation) + "/manifest.json"
}

// readPublicationJournal validates complete records in order and identifies a torn
// final record so the next writer can resume safely.
func readPublicationJournal(root string) (publicationJournalState, bool, error) {
	file, err := os.Open(filepath.Join(root, publicationJournalName))
	if errors.Is(err, os.ErrNotExist) {
		return publicationJournalState{}, false, nil
	}
	if err != nil {
		return publicationJournalState{}, false, fmt.Errorf("open publication journal: %w", err)
	}
	defer file.Close()
	state := publicationJournalState{exists: true}
	reader := bufio.NewReaderSize(file, 512)
	for {
		line, err := reader.ReadSlice('\n')
		state.fileBytes += int64(len(line))
		if errors.Is(err, io.EOF) {
			state.TornTail = len(line) != 0
			return state, true, nil
		}
		if err != nil {
			return publicationJournalState{}, true, fmt.Errorf("read publication journal at byte %d: %w", state.ValidBytes, err)
		}
		payload, err := decodePublicationRecord(line)
		if err == nil {
			err = state.accept(payload)
		}
		if err != nil {
			return publicationJournalState{}, true, fmt.Errorf("invalid publication journal at byte %d: %w", state.ValidBytes, err)
		}
		state.ValidBytes += int64(len(line))
	}
}

// Call only after validating the selected manifest and every committed prefix.
// An incomplete final record is uncommitted; a complete invalid record is an
// error in readPublicationJournal and must never be repaired by truncation.
func openPublicationJournal(root string, state publicationJournalState) (*publicationJournal, error) {
	flags := os.O_WRONLY
	if !state.exists {
		flags |= os.O_CREATE | os.O_EXCL
	}
	file, err := os.OpenFile(filepath.Join(root, publicationJournalName), flags, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open publication journal for appending: %w", err)
	}
	info, err := file.Stat()
	if err == nil && info.Size() != state.fileBytes {
		err = fmt.Errorf("journal changed since validation")
	}
	if err == nil && state.TornTail {
		err = file.Truncate(state.ValidBytes)
	}
	if err == nil {
		// A recovered WILL may have been written just before a
		// crash interrupted Sync. Make it durable before resuming its effects.
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return nil, fmt.Errorf("prepare publication journal: %w", err)
	}
	// Also cover a previous attempt that created the journal and failed while
	// syncing its directory. File contents alone do not persist its name.
	if err := syncDirectory(root); err != nil {
		return nil, fmt.Errorf("sync publication journal directory: %w", err)
	}
	state.exists, state.TornTail = true, false
	state.fileBytes = state.ValidBytes
	return &publicationJournal{directory: root, state: state}, nil
}

// Begin reserves a new generation in the journal before the writer publishes any of
// its selected files.
func (journal *publicationJournal) Begin(generation uint64) error {
	return journal.append(fmt.Sprintf("PERSIST %d IN PROGRESS", generation), false)
}

// Will may be called only after the named manifest, its selected
// log prefixes, and their directory entries have been flushed. Its own flush
// commits the recoverable intent before any durability-gated effects are released.
func (journal *publicationJournal) Will(generation uint64) error {
	return journal.append(fmt.Sprintf("PERSIST %d WILL %s", generation, publicationManifestPath(generation)), true)
}

// Persisted witnesses that the preceding WILL sync returned successfully.
// The caller must first complete Will or openPublicationJournal. The witness
// needs no further sync: recovery restores the same obligations with or without it.
func (journal *publicationJournal) Persisted(generation uint64) error {
	return journal.append(fmt.Sprintf("PERSIST %d PERSISTED %s", generation, publicationManifestPath(generation)), false)
}

// append checks the state transition, writes the framed record and optionally syncs
// it before advancing the writer's remembered state.
func (journal *publicationJournal) append(payload string, durable bool) error {
	if journal.failed != nil {
		return fmt.Errorf("publication journal requires recovery: %w", journal.failed)
	}
	next := journal.state
	if err := next.accept(payload); err != nil {
		return err
	}
	frame := encodePublicationRecord(payload)
	file, err := os.OpenFile(filepath.Join(journal.directory, publicationJournalName), os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		var written int
		written, err = file.Write(frame)
		if err == nil && written != len(frame) {
			err = io.ErrShortWrite
		}
		if err == nil && durable {
			err = file.Sync()
		}
		err = errors.Join(err, file.Close())
	}
	if err != nil {
		journal.failed = err
		return fmt.Errorf("append publication record: %w", err)
	}
	next.ValidBytes += int64(len(frame))
	next.fileBytes = next.ValidBytes
	journal.state = next
	return nil
}

// Length and checksum detect partial/torn records, not malicious disk changes.
// The newline is the final framing byte; only its incomplete tail is discarded.
func encodePublicationRecord(payload string) []byte {
	digest := sha256.Sum256([]byte(payload))
	return fmt.Appendf(nil, "%d %x %s\n", len(payload), digest, payload)
}

// decodePublicationRecord checks a record's length and checksum before interpreting
// its publication state.
func decodePublicationRecord(line []byte) (string, error) {
	frame := strings.SplitN(strings.TrimSuffix(string(line), "\n"), " ", 3)
	if len(frame) != 3 {
		return "", fmt.Errorf("incomplete frame")
	}
	length, err := strconv.ParseUint(frame[0], 10, 64)
	if err != nil || frame[0] != strconv.FormatUint(length, 10) || length != uint64(len(frame[2])) {
		return "", fmt.Errorf("invalid record length")
	}
	digest := sha256.Sum256([]byte(frame[2]))
	if frame[1] != hex.EncodeToString(digest[:]) {
		return "", fmt.Errorf("record checksum mismatch")
	}
	return frame[2], nil
}

// accept validates the ordering of IN PROGRESS, WILL and PERSISTED and advances the
// recovered journal position.
func (state *publicationJournalState) accept(payload string) error {
	fields := strings.Split(payload, " ")
	if len(fields) != 4 || fields[0] != "PERSIST" {
		return fmt.Errorf("invalid persistence record")
	}
	generation, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil || generation == 0 || fields[1] != strconv.FormatUint(generation, 10) {
		return fmt.Errorf("invalid persistence generation %q", fields[1])
	}
	switch fields[2] {
	case "IN":
		if fields[3] != "PROGRESS" || generation <= state.MaxGeneration {
			return fmt.Errorf("invalid IN PROGRESS generation %d", generation)
		}
		state.MaxGeneration, state.pending = generation, generation
	case "WILL":
		if fields[3] != publicationManifestPath(generation) || generation != state.pending {
			return fmt.Errorf("WILL does not match the current attempt %d", generation)
		}
		state.Generation, state.PersistedRecorded, state.pending = generation, false, 0
	case "PERSISTED":
		if fields[3] != publicationManifestPath(generation) || generation != state.Generation {
			return fmt.Errorf("PERSISTED does not match the latest WILL %d", generation)
		}
		state.PersistedRecorded = true
	default:
		return fmt.Errorf("unknown persistence phase %q", fields[2])
	}
	return nil
}
