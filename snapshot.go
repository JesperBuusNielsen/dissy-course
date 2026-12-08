package dissy

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/JesperBuusNielsen/dissy-course/internal/durablefs"
)

const snapshotFormatVersion = 5

// Snapshot describes one durably published cut of a persistence domain. A frontier is the
// number of history events from an Actor included in that cut.
type Snapshot struct {
	// The publication number associated with this cut.
	Generation uint64
	// The number of published semantic events at each included endpoint.
	Frontiers map[Endpoint]int
}

// snapshotStore holds the persistence writer's metadata for the growing per-actor
// files and the journal selecting a checkpoint.
type snapshotStore struct {
	directory   string
	generation  uint64
	actors      map[Endpoint]*actorLog
	publication *publicationJournal
}

// snapshotManifest names the parties and identifies exactly which prefixes of their
// actor logs make up one checkpoint.
type snapshotManifest struct {
	Format     int                `json:"format"`
	Generation uint64             `json:"generation"`
	Parties    []snapshotPartyRef `json:"parties"`
	Actors     []snapshotActorRef `json:"actors"`
}

// snapshotPartyRef records the party identity, corruption status and transport mode
// that a restoring launcher must match.
type snapshotPartyRef struct {
	Party     ID            `json:"party"`
	Transport TransportMode `json:"transport"`
	Corrupted bool          `json:"corrupted"`
}

// snapshotActorRef identifies an actor-log prefix by byte length, digest and event
// count even if the underlying file has grown.
type snapshotActorRef struct {
	Endpoint      Endpoint `json:"endpoint"`
	Protocol      ID       `json:"protocol"`
	File          string   `json:"file"`
	HistoryEvents int      `json:"historyEvents"`
	Bytes         int64    `json:"bytes"`
	SHA256        string   `json:"sha256"`
}

// actorSnapshot is one actor's history together with the endpoint and library name
// needed to reconstruct its private state.
type actorSnapshot struct {
	Endpoint Endpoint
	Protocol ID
	History  []Event
}

// snapshotImage groups the histories and party descriptions from a single
// checkpoint for the replay code.
type snapshotImage struct {
	parties []snapshotPartyRef
	actors  []actorSnapshot
}

// equalFrontiers checks that two cuts cover exactly the same history prefix for
// every actor.
func equalFrontiers(left, right map[Endpoint]int) bool {
	if len(left) != len(right) {
		return false
	}
	for endpoint, frontier := range left {
		if other, exists := right[endpoint]; !exists || other != frontier {
			return false
		}
	}
	return true
}

// cloneFrontiers detaches the published counts from a caller's mutable map.
func cloneFrontiers(frontiers map[Endpoint]int) map[Endpoint]int {
	cloned := make(map[Endpoint]int, len(frontiers))
	for endpoint, frontier := range frontiers {
		cloned[endpoint] = frontier
	}
	return cloned
}

// validPersistedTransportMode checks the modes recognized in a checkpoint's party
// metadata.
func validPersistedTransportMode(mode TransportMode) bool {
	return mode == TransportInMemory || mode == TransportQUIC || mode == transportTCPTest
}

// snapshotGenerationName gives generations fixed-width directory names so lexical
// and numeric order agree.
func snapshotGenerationName(generation uint64) string {
	return fmt.Sprintf("%020d", generation)
}

// actorLogFileName encodes a session path as a single safe filename and keeps the
// party name visible.
func actorLogFileName(endpoint Endpoint) string {
	sid := base64.RawURLEncoding.EncodeToString([]byte(endpoint.SID))
	return fmt.Sprintf("%s--%s.json", endpoint.Party, sid)
}

// marshalSnapshotJSON produces indented checkpoint metadata with a final newline
// for inspection.
func marshalSnapshotJSON(value any) ([]byte, error) {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

// writeDurableFile exclusively creates and syncs a new checkpoint file. The caller
// also syncs its directory entry.
func writeDurableFile(path string, contents []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(contents); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

// syncDirectory delegates the directory flush to the operating-system
// implementation used by persistence.
func syncDirectory(path string) error {
	return durablefs.SyncDirectory(path)
}

// makeDurableDirectory persists directory entries as well as their contents.
// Syncing only the new snapshot root cannot preserve its entry in its parent
// after a power failure. Create missing ancestors one at a time and sync each
// parent before allowing publication below it.
func makeDurableDirectory(path string) error {
	return makeDurableDirectoryWithSync(filepath.Clean(path), syncDirectory)
}

// makeDurableDirectoryWithSync creates each missing directory and flushes its
// parent entry, including on a retry after an interrupted sync.
func makeDurableDirectoryWithSync(path string, syncParent func(string) error) error {
	info, err := os.Stat(path)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("%s is not a directory", path)
		}
		// Also cover a previous attempt that created this directory but failed
		// while syncing its parent. A retry must not silently skip that sync.
		return syncParent(filepath.Dir(path))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return err
	}
	if err := makeDurableDirectoryWithSync(parent, syncParent); err != nil {
		return err
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		// Another creator may have won the race; still check the directory and
		// sync its parent instead of treating existence as proof of durability.
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s is not a directory", path)
		}
	}
	return syncParent(parent)
}

// readCurrentGeneration asks the publication journal which checkpoint a startup
// probe would recover.
func readCurrentGeneration(root string) (uint64, error) {
	state, err := readStoreJournal(root)
	return state.Generation, err
}
