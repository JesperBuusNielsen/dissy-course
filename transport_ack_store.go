package dissy

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

const (
	transportACKStoreFormatVersion = 1
	transportACKStoreFileName      = "transport-acks.json"
)

// transportACKStore is Persist's file helper for transport reliability state.
// It deliberately lives beside snapshot generations rather than inside any
// Actor history. Only an explicit Persist.Snapshot calls publish.
type transportACKStore struct {
	mu        sync.Mutex
	directory string
	loaded    bool
	keys      map[MessageKey]struct{}
}

// persistedTransportACKs is the on-disk list of acknowledged message keys used to
// suppress unnecessary retries after recovery.
type persistedTransportACKs struct {
	Format       int          `json:"format"`
	Acknowledged []MessageKey `json:"acknowledged"`
}

// load returns the acknowledged keys retained on disk for this execution.
func (store *transportACKStore) load() (map[MessageKey]struct{}, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if err := store.loadOnce(); err != nil {
		return nil, err
	}
	return cloneMessageKeySet(store.keys), nil
}

// publish replaces the stored set with the acknowledgements selected for a
// checkpoint.
func (store *transportACKStore) publish(acknowledged map[MessageKey]struct{}) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	for key := range acknowledged {
		if !key.valid() || key.From == key.To {
			return fmt.Errorf("invalid acknowledged message key %s", key)
		}
	}
	if err := store.loadOnce(); err != nil {
		return err
	}
	if maps.Equal(store.keys, acknowledged) {
		return nil
	}
	next := cloneMessageKeySet(acknowledged)
	keys := slices.Collect(maps.Keys(next))
	slices.SortFunc(keys, compareMessageKeys)
	contents, err := marshalSnapshotJSON(persistedTransportACKs{
		Format:       transportACKStoreFormatVersion,
		Acknowledged: keys,
	})
	if err != nil {
		return fmt.Errorf("encode transport acknowledgements: %w", err)
	}
	if err := writeAtomicFile(store.directory, transportACKStoreFileName, contents); err != nil {
		return fmt.Errorf("persist transport acknowledgements: %w", err)
	}
	store.keys = next
	return nil
}

// loadOnce reads and checks the ACK file, treating the absence of a file as an
// empty set.
func (store *transportACKStore) loadOnce() error {
	if store.loaded {
		return nil
	}
	store.keys = make(map[MessageKey]struct{})
	contents, err := os.ReadFile(filepath.Join(store.directory, transportACKStoreFileName))
	if errors.Is(err, os.ErrNotExist) {
		store.loaded = true
		return nil
	}
	if err != nil {
		return fmt.Errorf("read transport acknowledgements: %w", err)
	}
	var persisted persistedTransportACKs
	if err := json.Unmarshal(contents, &persisted); err != nil {
		return fmt.Errorf("decode transport acknowledgements: %w", err)
	}
	if persisted.Format != transportACKStoreFormatVersion {
		return fmt.Errorf("unsupported transport-ack format %d", persisted.Format)
	}
	for _, key := range persisted.Acknowledged {
		if !key.valid() || key.From == key.To {
			return fmt.Errorf("invalid persisted acknowledged message key %s", key)
		}
		if _, duplicate := store.keys[key]; duplicate {
			return fmt.Errorf("duplicate persisted acknowledged message key %s", key)
		}
		store.keys[key] = struct{}{}
	}
	store.loaded = true
	return nil
}

// cloneMessageKeySet detaches an acknowledgement snapshot from the live transport
// state.
func cloneMessageKeySet(source map[MessageKey]struct{}) map[MessageKey]struct{} {
	cloned := make(map[MessageKey]struct{}, len(source))
	for key := range source {
		cloned[key] = struct{}{}
	}
	return cloned
}

// writeAtomicFile installs complete metadata through a synced temporary file and
// syncs the destination directory after rename.
func writeAtomicFile(directory, name string, contents []byte) error {
	if err := makeDurableDirectory(directory); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, "."+name+"-")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	cleanup := true
	defer func() {
		_ = temporary.Close()
		if cleanup {
			_ = os.Remove(temporaryName)
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		return err
	}
	if _, err := temporary.Write(contents); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryName, filepath.Join(directory, name)); err != nil {
		return err
	}
	cleanup = false
	return syncDirectory(directory)
}
