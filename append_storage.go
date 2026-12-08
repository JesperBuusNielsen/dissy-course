package dissy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Only the persistence worker accesses snapshotStore. It appends whole action
// batches in journal order and publishes checkpoints between those batches.
// Each Actor file grows for the lifetime of the execution; its manifest entry
// selects an exact prefix, even if later uncommitted bytes also reach disk.
type actorLog struct {
	// The header identifies this actor and its protocol throughout the lifetime
	// of the file.
	endpoint Endpoint
	protocol ID
	// The running event count and byte length become the prefix selected in the
	// next manifest.
	events int
	bytes  int64
	// The writer hashes each appended byte so it can identify the selected
	// prefix without reading the whole file again.
	digest hash.Hash
	// Set after an append. Publication syncs modified log files before
	// recording WILL.
	dirty bool
}

// actorLogHeader binds an append file to its local actor endpoint and protocol when
// that file is created.
type actorLogHeader struct {
	Endpoint Endpoint `json:"endpoint"`
	Protocol ID       `json:"protocol"`
}

// The journal exists durably before any Actor log or manifest is written.
// The ACK ledger is published only after a checkpoint commits.
func readStoreJournal(root string) (publicationJournalState, error) {
	state, exists, err := readPublicationJournal(root)
	if err != nil || state.Generation != 0 {
		return state, err
	}
	_, err = os.Lstat(filepath.Join(root, transportACKStoreFileName))
	if err == nil {
		return state, fmt.Errorf("ACK ledger exists without a committed checkpoint")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return state, fmt.Errorf("inspect ACK ledger: %w", err)
	}
	if !exists {
		for _, name := range []string{"actors", "snapshots"} {
			entries, err := os.ReadDir(filepath.Join(root, name))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return state, fmt.Errorf("inspect %s directory: %w", name, err)
			}
			if len(entries) != 0 {
				return state, fmt.Errorf("found %s data without %s", name, publicationJournalName)
			}
		}
	}
	return state, nil
}

// prepareAppends initializes the store's writer state, creating its journal and log
// directories before the first append.
func (store *snapshotStore) prepareAppends() error {
	if store.publication != nil {
		return nil
	}
	if strings.TrimSpace(store.directory) == "" {
		return fmt.Errorf("empty snapshot directory")
	}
	state, err := readStoreJournal(store.directory)
	if err != nil {
		return err
	}
	if state.Generation != 0 {
		return fmt.Errorf("snapshot generation %d already exists; restore it before publishing", state.Generation)
	}
	if err := makeDurableDirectory(filepath.Join(store.directory, "actors")); err != nil {
		return fmt.Errorf("create Actor log directory: %w", err)
	}
	if err := makeDurableDirectory(filepath.Join(store.directory, "snapshots")); err != nil {
		return fmt.Errorf("create snapshot directory: %w", err)
	}
	// No Actor prefix is committed until the journal contains a WILL.
	if err := store.pruneUncommitted(nil, 0); err != nil {
		return err
	}
	publication, err := openPublicationJournal(store.directory, state)
	if err != nil {
		return err
	}
	store.actors = make(map[Endpoint]*actorLog)
	store.publication = publication
	return nil
}

// appendAction writes no commit record and performs no fsync. All records of
// an action, including local egress at other Actors, precede the next marker.
// On a write failure the worker stops; recovery discards its partial suffix.
func (store *snapshotStore) appendAction(action journalBatch) error {
	if err := store.prepareAppends(); err != nil {
		return err
	}
	type appendChunk struct {
		journal actorJournal
		log     *actorLog
		created bool
		bytes   []byte
	}
	chunks := make([]appendChunk, 0, len(action.Actors))
	seen := make(map[Endpoint]struct{}, len(action.Actors))
	for _, journal := range action.Actors {
		if !journal.Endpoint.valid() || !journal.Protocol.Valid() || journal.From < 0 {
			return fmt.Errorf("invalid Actor log append for %s", journal.Endpoint)
		}
		if _, duplicate := seen[journal.Endpoint]; duplicate {
			return fmt.Errorf("duplicate Actor log append for %s", journal.Endpoint)
		}
		seen[journal.Endpoint] = struct{}{}
		log, exists := store.actors[journal.Endpoint]
		if !exists {
			log = &actorLog{endpoint: journal.Endpoint, protocol: journal.Protocol, digest: sha256.New()}
		}
		if journal.From != log.events || journal.Protocol != log.protocol {
			return fmt.Errorf("Actor %s append disagrees with log frontier or protocol", journal.Endpoint)
		}
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		if !exists {
			if err := encoder.Encode(actorLogHeader{journal.Endpoint, journal.Protocol}); err != nil {
				return fmt.Errorf("encode Actor %s header: %w", journal.Endpoint, err)
			}
		}
		for _, event := range journal.Records {
			if err := encoder.Encode(event); err != nil {
				return fmt.Errorf("encode Actor %s event: %w", journal.Endpoint, err)
			}
		}
		chunks = append(chunks, appendChunk{journal, log, !exists, encoded.Bytes()})
	}
	for _, chunk := range chunks {
		if len(chunk.bytes) != 0 {
			path := filepath.Join(store.directory, "actors", actorLogFileName(chunk.journal.Endpoint))
			flags := os.O_WRONLY | os.O_APPEND
			if chunk.created {
				flags |= os.O_CREATE | os.O_EXCL
			}
			file, err := os.OpenFile(path, flags, 0o600)
			if err != nil {
				return fmt.Errorf("open Actor %s log: %w", chunk.journal.Endpoint, err)
			}
			_, writeErr := file.Write(chunk.bytes)
			closeErr := file.Close()
			if err := errors.Join(writeErr, closeErr); err != nil {
				return fmt.Errorf("append Actor %s log: %w", chunk.journal.Endpoint, err)
			}
			_, _ = chunk.log.digest.Write(chunk.bytes)
			chunk.log.bytes += int64(len(chunk.bytes))
			chunk.log.dirty = true
		}
		chunk.log.events += len(chunk.journal.Records)
		store.actors[chunk.journal.Endpoint] = chunk.log
	}
	return nil
}

// publishAppended syncs the selected log prefixes and manifest, then records which
// generation recovery should use.
func (store *snapshotStore) publishAppended(parties []snapshotPartyRef) (uint64, error) {
	if err := store.prepareAppends(); err != nil {
		return 0, err
	}
	snapshotsDirectory := filepath.Join(store.directory, "snapshots")
	nextGeneration := max(store.generation, store.publication.state.MaxGeneration) + 1
	if nextGeneration == 0 {
		return 0, fmt.Errorf("snapshot generation overflow")
	}
	for {
		_, err := os.Stat(filepath.Join(snapshotsDirectory, snapshotGenerationName(nextGeneration)))
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("inspect snapshot generation: %w", err)
		}
		nextGeneration++
		if nextGeneration == 0 {
			return 0, fmt.Errorf("snapshot generation overflow")
		}
	}
	if err := store.publication.Begin(nextGeneration); err != nil {
		return 0, err
	}
	manifest := snapshotManifest{Format: snapshotFormatVersion, Generation: nextGeneration, Parties: slices.Clone(parties)}
	slices.SortFunc(manifest.Parties, func(a, b snapshotPartyRef) int { return strings.Compare(string(a.Party), string(b.Party)) })
	for _, log := range store.actors {
		fileName := actorLogFileName(log.endpoint)
		if log.dirty {
			file, err := os.OpenFile(filepath.Join(store.directory, "actors", fileName), os.O_WRONLY, 0)
			if err != nil {
				return 0, fmt.Errorf("open Actor %s for sync: %w", log.endpoint, err)
			}
			err = errors.Join(file.Sync(), file.Close())
			if err != nil {
				return 0, fmt.Errorf("sync Actor %s log: %w", log.endpoint, err)
			}
		}
		manifest.Actors = append(manifest.Actors, snapshotActorRef{
			Endpoint: log.endpoint, Protocol: log.protocol,
			File:          filepath.ToSlash(filepath.Join("actors", fileName)),
			HistoryEvents: log.events, Bytes: log.bytes, SHA256: hex.EncodeToString(log.digest.Sum(nil)),
		})
	}
	slices.SortFunc(manifest.Actors, func(a, b snapshotActorRef) int { return compareEndpoints(a.Endpoint, b.Endpoint) })
	// A synced new file is not durable until its directory entry is too.
	if err := syncDirectory(filepath.Join(store.directory, "actors")); err != nil {
		return 0, fmt.Errorf("sync Actor log directory: %w", err)
	}
	encoded, err := marshalSnapshotJSON(manifest)
	if err != nil {
		return 0, fmt.Errorf("encode snapshot manifest: %w", err)
	}
	// A partial manifest is harmless until WILL. Write directly
	// to its final location; publication needs no directory or pointer renames.
	generationDirectory := filepath.Join(snapshotsDirectory, snapshotGenerationName(nextGeneration))
	if err := os.Mkdir(generationDirectory, 0o700); err != nil {
		return 0, fmt.Errorf("create snapshot generation directory: %w", err)
	}
	if err := writeDurableFile(filepath.Join(generationDirectory, "manifest.json"), encoded); err != nil {
		return 0, fmt.Errorf("write snapshot manifest: %w", err)
	}
	if err := syncDirectory(generationDirectory); err != nil {
		return 0, fmt.Errorf("sync snapshot generation directory: %w", err)
	}
	if err := syncDirectory(snapshotsDirectory); err != nil {
		return 0, fmt.Errorf("sync snapshots directory: %w", err)
	}
	if err := store.publication.Will(nextGeneration); err != nil {
		return 0, err
	}
	if err := store.publication.Persisted(nextGeneration); err != nil {
		return 0, err
	}
	store.generation = nextGeneration
	for _, log := range store.actors {
		log.dirty = false
	}
	return nextGeneration, nil
}

// loadCurrent rebuilds the published generation from the journal, manifest and
// actor-log prefixes and removes unpublished tails.
func (store *snapshotStore) loadCurrent() (snapshotImage, uint64, error) {
	if strings.TrimSpace(store.directory) == "" {
		return snapshotImage{}, 0, fmt.Errorf("empty snapshot directory")
	}
	publicationState, err := readStoreJournal(store.directory)
	if err != nil {
		return snapshotImage{}, 0, err
	}
	generation := publicationState.Generation
	if generation == 0 {
		return snapshotImage{}, 0, fmt.Errorf("no published snapshot")
	}
	generationDirectory := filepath.Join(store.directory, "snapshots", snapshotGenerationName(generation))
	contents, err := os.ReadFile(filepath.Join(generationDirectory, "manifest.json"))
	if err != nil {
		return snapshotImage{}, 0, fmt.Errorf("read snapshot manifest: %w", err)
	}
	var manifest snapshotManifest
	if err := json.Unmarshal(contents, &manifest); err != nil {
		return snapshotImage{}, 0, fmt.Errorf("decode snapshot manifest: %w", err)
	}
	if manifest.Format != snapshotFormatVersion {
		return snapshotImage{}, 0, fmt.Errorf("unsupported snapshot format %d", manifest.Format)
	}
	if manifest.Generation != generation {
		return snapshotImage{}, 0, fmt.Errorf("snapshot manifest generation is %d, want %d", manifest.Generation, generation)
	}
	image := snapshotImage{}
	seenParties := make(map[ID]struct{}, len(manifest.Parties))
	for _, reference := range manifest.Parties {
		if !reference.Party.Valid() || !validPersistedTransportMode(reference.Transport) {
			return snapshotImage{}, 0, fmt.Errorf("invalid Party reference for %q", reference.Party)
		}
		if _, duplicate := seenParties[reference.Party]; duplicate {
			return snapshotImage{}, 0, fmt.Errorf("duplicate Party %q in snapshot manifest", reference.Party)
		}
		seenParties[reference.Party] = struct{}{}
		image.parties = append(image.parties, reference)
	}
	logs := make(map[Endpoint]*actorLog, len(manifest.Actors))
	for _, reference := range manifest.Actors {
		if !reference.Endpoint.valid() || !reference.Protocol.Valid() || reference.HistoryEvents < 0 {
			return snapshotImage{}, 0, fmt.Errorf("invalid Actor reference for %s", reference.Endpoint)
		}
		if _, listed := seenParties[reference.Endpoint.Party]; !listed {
			return snapshotImage{}, 0, fmt.Errorf("Actor %s belongs to a Party not listed in the snapshot manifest", reference.Endpoint)
		}
		if _, duplicate := logs[reference.Endpoint]; duplicate {
			return snapshotImage{}, 0, fmt.Errorf("duplicate Actor %s in snapshot manifest", reference.Endpoint)
		}
		if reference.File != filepath.ToSlash(filepath.Join("actors", actorLogFileName(reference.Endpoint))) {
			return snapshotImage{}, 0, fmt.Errorf("Actor %s has noncanonical snapshot path %q", reference.Endpoint, reference.File)
		}
		actor, log, err := readActorLog(filepath.Join(store.directory, filepath.FromSlash(reference.File)), reference)
		if err != nil {
			return snapshotImage{}, 0, err
		}
		logs[reference.Endpoint] = log
		image.actors = append(image.actors, actor)
	}
	// Never prune anything until every committed prefix has been validated.
	// Corrupt or missing committed bytes are failures, not recoverable tails.
	if err := store.pruneUncommitted(logs, generation); err != nil {
		return snapshotImage{}, 0, err
	}
	// WILL selects recovery even if the PERSISTED witness is missing.
	// Repair the journal only after validating every committed prefix.
	publication, err := openPublicationJournal(store.directory, publicationState)
	if err != nil {
		return snapshotImage{}, 0, err
	}
	if !publicationState.PersistedRecorded {
		if err := publication.Persisted(generation); err != nil {
			return snapshotImage{}, 0, err
		}
	}
	slices.SortFunc(image.actors, func(a, b actorSnapshot) int { return compareEndpoints(a.Endpoint, b.Endpoint) })
	slices.SortFunc(image.parties, func(a, b snapshotPartyRef) int { return strings.Compare(string(a.Party), string(b.Party)) })
	store.generation, store.actors, store.publication = generation, logs, publication
	return image, generation, nil
}

// readActorLog checks the manifest's byte count, digest and event count before
// passing one actor's committed prefix to replay.
func readActorLog(path string, reference snapshotActorRef) (actorSnapshot, *actorLog, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return actorSnapshot{}, nil, fmt.Errorf("read Actor %s log: %w", reference.Endpoint, err)
	}
	if !info.Mode().IsRegular() || reference.Bytes <= 0 || info.Size() < reference.Bytes {
		return actorSnapshot{}, nil, fmt.Errorf("Actor %s committed log prefix is missing or invalid", reference.Endpoint)
	}
	file, err := os.Open(path)
	if err != nil {
		return actorSnapshot{}, nil, fmt.Errorf("read Actor %s log: %w", reference.Endpoint, err)
	}
	defer file.Close()
	digest := sha256.New()
	decoder := json.NewDecoder(io.TeeReader(io.NewSectionReader(file, 0, reference.Bytes), digest))
	var header actorLogHeader
	if err := decoder.Decode(&header); err != nil {
		return actorSnapshot{}, nil, fmt.Errorf("decode Actor %s log header: %w", reference.Endpoint, err)
	}
	actor := actorSnapshot{Endpoint: header.Endpoint, Protocol: header.Protocol}
	for {
		var event Event
		err := decoder.Decode(&event)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return actorSnapshot{}, nil, fmt.Errorf("decode Actor %s committed event: %w", reference.Endpoint, err)
		}
		actor.History = append(actor.History, event)
	}
	if hex.EncodeToString(digest.Sum(nil)) != reference.SHA256 {
		return actorSnapshot{}, nil, fmt.Errorf("Actor %s log digest does not match manifest", reference.Endpoint)
	}
	if actor.Endpoint != reference.Endpoint || actor.Protocol != reference.Protocol || len(actor.History) != reference.HistoryEvents {
		return actorSnapshot{}, nil, fmt.Errorf("Actor %s log does not match manifest", reference.Endpoint)
	}
	return actor, &actorLog{
		endpoint: actor.Endpoint, protocol: actor.Protocol, events: len(actor.History), bytes: reference.Bytes, digest: digest,
	}, nil
}

// pruneActorLogs discards uncommitted suffixes and files outside the selected
// manifest so later appends resume at the recovered cut.
func (store *snapshotStore) pruneActorLogs(logs map[Endpoint]*actorLog) error {
	directory := filepath.Join(store.directory, "actors")
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) && len(logs) == 0 {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read Actor log directory: %w", err)
	}
	wanted := make(map[string]*actorLog, len(logs))
	for _, log := range logs {
		wanted[actorLogFileName(log.endpoint)] = log
	}
	for _, entry := range entries {
		path := filepath.Join(directory, entry.Name())
		if log := wanted[entry.Name()]; log != nil {
			info, err := entry.Info()
			if err != nil {
				return fmt.Errorf("inspect Actor log: %w", err)
			}
			if info.Size() == log.bytes {
				continue
			}
			file, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				return fmt.Errorf("open Actor log for truncation: %w", err)
			}
			truncateErr := file.Truncate(log.bytes)
			syncErr := file.Sync()
			closeErr := file.Close()
			if err := errors.Join(truncateErr, syncErr, closeErr); err != nil {
				return fmt.Errorf("discard uncommitted Actor suffix: %w", err)
			}
		} else if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("discard uncommitted Actor file: %w", err)
		}
	}
	return syncDirectory(directory)
}

// pruneUncommitted removes unpublished actor data and generation directories after
// selecting a recoverable generation.
func (store *snapshotStore) pruneUncommitted(logs map[Endpoint]*actorLog, generation uint64) error {
	if err := store.pruneActorLogs(logs); err != nil {
		return err
	}
	directory := filepath.Join(store.directory, "snapshots")
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("read snapshot directory: %w", err)
	}
	for _, entry := range entries {
		number, parseErr := strconv.ParseUint(entry.Name(), 10, 64)
		if parseErr == nil && number > generation && entry.Name() == snapshotGenerationName(number) {
			if err := os.RemoveAll(filepath.Join(directory, entry.Name())); err != nil {
				return fmt.Errorf("discard unpublished snapshot: %w", err)
			}
		}
	}
	return syncDirectory(directory)
}
