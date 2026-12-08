package dissy

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// actorJournal appends Records after exactly From existing history events.
// An empty append with From == 0 also declares a newly constructed root Actor.
type actorJournal struct {
	Endpoint Endpoint
	Protocol ID
	From     int
	Records  []Event
}

// A journalBatch groups one action's history changes at all affected Actors.
// An activation stages the batch before handing its effects to Transport.
type journalBatch struct {
	Actors     []actorJournal
	completion *stepCompletion // nil when the action is already complete
}

// Persist owns staged journals, published durability frontiers, and the
// separate transport acknowledgement ledger. The writer appends a staged batch
// once its action has completed successfully. Checkpoint markers in that same
// queue publish durable prefixes; neither Actors nor Transport perform disk I/O.
// One owner belongs to one failure/recovery domain. Independently constructed
// Parties use separate Persist owners and directories.
type Persist struct {
	mu     sync.Mutex
	domain *failureDomain // binding identity only; Persist never executes its actions

	// The writer appends actor logs and publishes manifests here. The separate
	// ACK file records which sends no longer need retries.
	store    *snapshotStore
	ackStore *transportACKStore
	// Party identity, corruption and transport metadata to include in the next
	// checkpoint.
	parties map[ID]snapshotPartyRef
	// Staged histories include work reserved ahead of its transport handoff.
	actors map[Endpoint]actorSnapshot

	// Sender-side ACKs accepted since startup, including those still awaiting
	// publication. Losing a volatile ACK can cause a retry.
	acknowledged map[MessageKey]struct{}
	// The latest checkpoint successfully published by this owner.
	generation uint64
	// For each actor, the published event count that gates external effects.
	durableFrontiers map[Endpoint]int
	// Published party metadata and ACKs are compared with the staged versions
	// to decide whether another checkpoint has work.
	durableParties      []snapshotPartyRef
	durableAcknowledged map[MessageKey]struct{}

	// Action batches and checkpoint markers share one writer queue so each
	// marker selects a prefix of whole actions.
	queue []persistWork
	// Closed when the current writer has drained its work, allowing shutdown or
	// recovery to take over the files.
	workerDone chan struct{}
	// Recovery advances the epoch so results from a previous writer cannot
	// publish into the new incarnation.
	epoch     uint64
	resetting bool
	closed    bool
	// The first writer failure prevents later markers from publishing
	// apparently successful checkpoints.
	writeErr error
	// Test seam: blocks the disk worker at a checkpoint, never execution.
	beforeCheckpoint func()
}

// persistWork reserves one place in the disk writer's ordered queue for either an
// action batch or a checkpoint marker.
type persistWork struct {
	action     *journalBatch
	checkpoint *persistCheckpoint
	epoch      uint64
}

// persistCheckpoint carries the frozen set of party and actor prefixes selected by
// the marker. Closing done publishes the result to the requester.
type persistCheckpoint struct {
	done         chan struct{}
	cut          Snapshot
	err          error
	parties      []snapshotPartyRef
	acknowledged map[MessageKey]struct{}
}

// NewPersist prepares a persistence owner without creating or writing files.
// Relative paths are resolved once so later changes to the working directory
// cannot redirect snapshots or the ACK ledger.
func NewPersist(directory string) (*Persist, error) {
	if strings.TrimSpace(directory) == "" {
		return nil, fmt.Errorf("configure persistence: empty directory")
	}
	root, err := filepath.Abs(directory)
	if err != nil {
		return nil, fmt.Errorf("configure persistence: %w", err)
	}
	return &Persist{
		store:               &snapshotStore{directory: root},
		ackStore:            &transportACKStore{directory: root},
		parties:             make(map[ID]snapshotPartyRef),
		actors:              make(map[Endpoint]actorSnapshot),
		acknowledged:        make(map[MessageKey]struct{}),
		durableFrontiers:    make(map[Endpoint]int),
		durableAcknowledged: make(map[MessageKey]struct{}),
	}, nil
}

// HasSnapshot reports whether storage selects a committed checkpoint, including
// a WILL without PERSISTED. It is a startup probe only:
// Restore still validates the manifest and all committed histories.
func (persist *Persist) HasSnapshot() (bool, error) {
	generation, err := readCurrentGeneration(persist.store.directory)
	return generation != 0, err
}

// registerParty records the party metadata to validate on restore and binds the
// writer to the same failure domain.
func (persist *Persist) registerParty(reference snapshotPartyRef, domain *failureDomain) error {
	persist.mu.Lock()
	defer persist.mu.Unlock()
	if domain == nil {
		return fmt.Errorf("cannot bind persistence to a nil failure domain")
	}
	if persist.domain != nil && persist.domain != domain {
		return fmt.Errorf("Persist cannot be shared by Parties in different failure domains; use a separate Persist for each independent Party")
	}
	if !reference.Party.Valid() || !validPersistedTransportMode(reference.Transport) {
		return fmt.Errorf("invalid persistence Party reference for %q", reference.Party)
	}
	if previous, registered := persist.parties[reference.Party]; registered && previous != reference {
		return fmt.Errorf("Party %q is already registered with different persistence metadata", reference.Party)
	}
	persist.domain = domain
	persist.parties[reference.Party] = reference
	return nil
}

// Journal validates and queues a batch, including every local ingress it
// produced. The short mutex only orders batches; disk I/O is separate.
func (persist *Persist) Journal(action journalBatch) error {
	persist.mu.Lock()
	defer persist.mu.Unlock()
	if err := persist.writableLocked(); err != nil {
		return err
	}
	seen := make(map[Endpoint]bool, len(action.Actors))
	for _, journal := range action.Actors {
		if !journal.Endpoint.valid() || !journal.Protocol.Valid() || journal.From < 0 {
			return fmt.Errorf("invalid journal append for %s", journal.Endpoint)
		}
		if _, registered := persist.parties[journal.Endpoint.Party]; !registered {
			return fmt.Errorf("journal Actor %s belongs to an unregistered Party", journal.Endpoint)
		}
		if seen[journal.Endpoint] {
			return fmt.Errorf("action contains duplicate journal append for %s", journal.Endpoint)
		}
		seen[journal.Endpoint] = true
		previous, exists := persist.actors[journal.Endpoint]
		if exists && previous.Protocol != journal.Protocol {
			return fmt.Errorf("journal protocol changed for %s", journal.Endpoint)
		}
		if journal.From != len(previous.History) {
			return fmt.Errorf("journal %s starts at %d, want %d", journal.Endpoint, journal.From, len(previous.History))
		}
		if _, child := journal.Endpoint.Parent(); child && len(previous.History) == 0 && (len(journal.Records) == 0 || journal.Records[0].Kind != EventInput) {
			return fmt.Errorf("child Actor %s journal must begin with its construction Input", journal.Endpoint)
		}
	}
	owned := journalBatch{Actors: make([]actorJournal, len(action.Actors)), completion: action.completion}
	hasRecords := false
	for index, journal := range action.Actors {
		journal.Records = cloneEvents(journal.Records)
		owned.Actors[index] = journal
		previous := persist.actors[journal.Endpoint]
		// Amortized append: never copy the whole previous history on every action.
		previous.Endpoint, previous.Protocol = journal.Endpoint, journal.Protocol
		previous.History = append(previous.History, journal.Records...)
		persist.actors[journal.Endpoint] = previous
		hasRecords = hasRecords || len(journal.Records) > 0
	}
	persist.queue = append(persist.queue, persistWork{action: &owned, epoch: persist.epoch})
	// Assembly may prepare an empty base before choosing Restore. Do not touch
	// an existing execution's files until actual execution or a checkpoint.
	if hasRecords || persist.workerDone != nil || persist.generation != 0 {
		persist.startWriterLocked()
	}
	return nil
}

// writableLocked checks whether the current incarnation can still accept journal
// work or checkpoint requests.
func (persist *Persist) writableLocked() error {
	if persist.writeErr != nil {
		return persist.writeErr
	}
	if persist.closed {
		return fmt.Errorf("persistence is closed")
	}
	if persist.resetting {
		return fmt.Errorf("%w: persistence is recovering", ErrActionUnavailable)
	}
	return nil
}

// RecordACK stages an acknowledgement already authenticated and validated by
// Transport against a durable outgoing Send. Stopping retries need not wait
// for Snapshot: losing a volatile ACK only causes a harmless retry on recovery.
func (persist *Persist) RecordACK(key MessageKey) error {
	if !key.valid() || key.From == key.To {
		return fmt.Errorf("invalid acknowledged message key %s", key)
	}
	persist.mu.Lock()
	defer persist.mu.Unlock()
	if err := persist.writableLocked(); err != nil {
		return err
	}
	persist.acknowledged[key] = struct{}{}
	return nil
}

// Dirty reports whether Snapshot would publish staged protocol or ACK changes.
// It is used to offer Snapshot as a Party scheduling action, including when
// only transport acknowledgements have changed.
func (persist *Persist) Dirty() bool {
	persist.mu.Lock()
	defer persist.mu.Unlock()
	return persist.dirtyLocked()
}

// dirtyLocked compares staged actor prefixes, party registrations and transport
// ACKs with the published cut.
func (persist *Persist) dirtyLocked() bool {
	if len(persist.actors) != len(persist.durableFrontiers) || len(persist.parties) != len(persist.durableParties) {
		return true
	}
	for endpoint, actor := range persist.actors {
		frontier, exists := persist.durableFrontiers[endpoint]
		if !exists || frontier != len(actor.History) {
			return true
		}
	}
	for _, reference := range persist.durableParties {
		if persist.parties[reference.Party] != reference {
			return true
		}
	}
	return !maps.Equal(persist.acknowledged, persist.durableAcknowledged)
}

// Snapshot waits for one checkpoint in the append queue. Actors can journal
// further complete actions while its selected prefixes are written and synced.
func (persist *Persist) Snapshot() (Snapshot, error) {
	checkpoint := persist.requestSnapshot()
	<-checkpoint.done
	return checkpoint.cut, checkpoint.err
}

// requestSnapshot freezes the staged frontiers and enqueues their marker. The
// returned completion signals whether this exact cut became durable.
func (persist *Persist) requestSnapshot() *persistCheckpoint {
	persist.mu.Lock()
	defer persist.mu.Unlock()
	checkpoint := &persistCheckpoint{done: make(chan struct{})}
	if err := persist.writableLocked(); err != nil {
		checkpoint.err = err
		close(checkpoint.done)
		return checkpoint
	}
	if persist.generation != 0 && !persist.dirtyLocked() {
		checkpoint.cut = persist.snapshotLocked()
		close(checkpoint.done)
		return checkpoint
	}
	checkpoint.cut.Frontiers = make(map[Endpoint]int, len(persist.actors))
	for endpoint, actor := range persist.actors {
		checkpoint.cut.Frontiers[endpoint] = len(actor.History)
	}
	for _, party := range persist.parties {
		checkpoint.parties = append(checkpoint.parties, party)
	}
	slices.SortFunc(checkpoint.parties, func(a, b snapshotPartyRef) int { return strings.Compare(string(a.Party), string(b.Party)) })
	checkpoint.acknowledged = cloneMessageKeySet(persist.acknowledged)
	persist.queue = append(persist.queue, persistWork{checkpoint: checkpoint, epoch: persist.epoch})
	persist.startWriterLocked()
	return checkpoint
}

// There is only one writer. It exits when the queue drains; idle Parties retain
// neither a background goroutine nor open actor files.
func (persist *Persist) startWriterLocked() {
	if persist.workerDone != nil {
		return
	}
	persist.workerDone = make(chan struct{})
	go persist.writeQueued()
}

// writeQueued processes journal entries in reservation order. An actor step can
// reserve its position before handing work to Transport. Only a successful handoff
// permits that batch and a following checkpoint to reach disk.
func (persist *Persist) writeQueued() {
	for {
		persist.mu.Lock()
		if len(persist.queue) == 0 {
			close(persist.workerDone)
			persist.workerDone = nil
			persist.mu.Unlock()
			return
		}
		work := persist.queue[0]
		persist.queue[0] = persistWork{}
		persist.queue = persist.queue[1:]
		err := persist.writeErr
		persist.mu.Unlock()
		var generation uint64
		// The journal reserves a step's place before its transport handoff.
		// A marker queued in that interval must never commit a rejected step.
		if err == nil && work.action != nil && work.action.completion != nil {
			completion := work.action.completion
			<-completion.done
			err = completion.err
		}
		if err == nil {
			if work.action != nil {
				err = persist.store.appendAction(*work.action)
			} else {
				if persist.beforeCheckpoint != nil {
					persist.beforeCheckpoint()
				}
				generation, err = persist.store.publishAppended(work.checkpoint.parties)
				if err == nil {
					err = persist.ackStore.publish(work.checkpoint.acknowledged)
				}
			}
		}
		persist.mu.Lock()
		current := work.epoch == persist.epoch
		if !current {
			err = fmt.Errorf("%w: checkpoint superseded by recovery", ErrActionUnavailable)
		}
		firstFailure := current && err != nil && persist.writeErr == nil
		if firstFailure {
			persist.writeErr = fmt.Errorf("persistence writer: %w", err)
		}
		if checkpoint := work.checkpoint; checkpoint != nil {
			checkpoint.err = err
			if err == nil {
				persist.generation = generation
				persist.durableFrontiers = cloneFrontiers(checkpoint.cut.Frontiers)
				persist.durableParties = slices.Clone(checkpoint.parties)
				persist.durableAcknowledged = cloneMessageKeySet(checkpoint.acknowledged)
				checkpoint.cut.Generation = generation
			}
			close(checkpoint.done)
		}
		domain := persist.domain
		persist.mu.Unlock()
		if firstFailure && domain != nil {
			domain.requestFailure(err)
			domain.notifyPersistence()
			go domain.finishFailure()
		}
	}
}

// Close drains queued writes without implicitly committing them. Call it before
// removing temporary storage or relinquishing this execution's persistence owner.
func (persist *Persist) Close() error {
	persist.mu.Lock()
	persist.closed = true
	done := persist.workerDone
	if done == nil {
		persist.queue = nil
	} // unexecuted, prepared roots only
	persist.mu.Unlock()
	if done != nil {
		<-done
	}
	persist.mu.Lock()
	defer persist.mu.Unlock()
	return persist.writeErr
}

// snapshotLocked gives an observer its own copy of the last published durable
// prefixes.
func (persist *Persist) snapshotLocked() Snapshot {
	return Snapshot{Generation: persist.generation, Frontiers: cloneFrontiers(persist.durableFrontiers)}
}

// durable answers whether a particular history position can release a send, receipt
// or root output.
func (persist *Persist) durable(endpoint Endpoint, count int) bool {
	persist.mu.Lock()
	defer persist.mu.Unlock()
	frontier, exists := persist.durableFrontiers[endpoint]
	return exists && count > 0 && frontier >= count
}

// imageFrontiers reconstructs each actor's durable event count from its validated
// checkpoint history.
func imageFrontiers(image snapshotImage) map[Endpoint]int {
	frontiers := make(map[Endpoint]int, len(image.actors))
	for _, actor := range image.actors {
		frontiers[actor.Endpoint] = len(actor.History)
	}
	return frontiers
}

// load reads a candidate recovery image. It does not install a frontier or make
// messages eligible: Party validates the saved outgoing log before resuming
// those obligations, and reconstructs Actor state separately through replay.
func (persist *Persist) load() (snapshotImage, Snapshot, map[MessageKey]struct{}, error) {
	// Stop the old writer before pruning. An already executing publication may
	// finish; recovery uses the latest committed intent, never an earlier guessed cut.
	persist.mu.Lock()
	persist.resetting = true
	persist.epoch++
	for _, work := range persist.queue {
		if work.checkpoint != nil {
			work.checkpoint.err = fmt.Errorf("%w: checkpoint canceled by recovery", ErrActionUnavailable)
			close(work.checkpoint.done)
		}
	}
	persist.queue = nil
	done := persist.workerDone
	persist.mu.Unlock()
	if done != nil {
		<-done
	}
	image, generation, err := persist.store.loadCurrent()
	var acknowledged map[MessageKey]struct{}
	if err == nil {
		acknowledged, err = persist.ackStore.load()
	}
	persist.mu.Lock()
	persist.resetting = false
	persist.mu.Unlock()
	if err != nil {
		return snapshotImage{}, Snapshot{}, nil, err
	}
	return image, Snapshot{Generation: generation, Frontiers: imageFrontiers(image)}, acknowledged, nil
}

// discardVolatile models losing the process's staged journal and ACK knowledge.
// The caller holds the exclusive Party action barrier with execution blocked;
// only a validated replay may populate the staged journal again. Published
// frontiers and files remain intact, including during incremental replay.
func (persist *Persist) discardVolatile(image snapshotImage, snapshot Snapshot, acknowledged map[MessageKey]struct{}) {
	persist.mu.Lock()
	defer persist.mu.Unlock()
	clear(persist.actors)
	persist.generation = snapshot.Generation
	persist.durableFrontiers = cloneFrontiers(snapshot.Frontiers)
	persist.durableParties = slices.Clone(image.parties)
	persist.durableAcknowledged = cloneMessageKeySet(acknowledged)
	persist.acknowledged = cloneMessageKeySet(acknowledged)
}

// acceptRestored installs a candidate only after Party has successfully replayed
// the retained Actor histories. Each Actor trusts its own recorded ingress.
func (persist *Persist) acceptRestored(image snapshotImage, snapshot Snapshot, acknowledged map[MessageKey]struct{}) error {
	persist.mu.Lock()
	defer persist.mu.Unlock()
	for _, actor := range persist.actors {
		// Normal assembly journals its automatically prepared base before the
		// caller chooses fresh execution or recovery. Only that empty creation
		// record may be replaced; executed history must never be discarded.
		if actor.Endpoint.SID != BaseSID || actor.Protocol != "base" || len(actor.History) != 0 {
			return fmt.Errorf("cannot restore persistence with staged Actors")
		}
	}
	if snapshot.Generation == 0 || !equalFrontiers(snapshot.Frontiers, imageFrontiers(image)) {
		return fmt.Errorf("restored durability frontier does not match its image")
	}
	if len(persist.parties) != len(image.parties) {
		return fmt.Errorf("restored Party set differs from persistence configuration")
	}
	for _, reference := range image.parties {
		if persist.parties[reference.Party] != reference {
			return fmt.Errorf("restored Party %q differs from persistence configuration", reference.Party)
		}
	}
	actors := make(map[Endpoint]actorSnapshot, len(image.actors))
	for _, actor := range image.actors {
		actor.History = cloneEvents(actor.History)
		actors[actor.Endpoint] = actor
	}
	persist.actors = actors
	// Durable Sends may earn new ACKs while their Actors replay. Preserve these
	// staged ACKs without claiming that the loaded generation already saved them.
	for key := range acknowledged {
		persist.acknowledged[key] = struct{}{}
	}
	persist.durableAcknowledged = cloneMessageKeySet(acknowledged)
	persist.generation = snapshot.Generation
	persist.store.generation = snapshot.Generation
	persist.durableFrontiers = cloneFrontiers(snapshot.Frontiers)
	persist.durableParties = slices.Clone(image.parties)
	return nil
}
