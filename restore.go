package dissy

import (
	"encoding/json"
	"fmt"
)

// Restore reconstructs every Actor in this Party's persistence domain. Attach
// Transport and Persist first, but do not activate roots or start networking.
// The library's automatically prepared base is replaced by the recovered state.
// A shared persistence owner restores its Parties together, not independently.
func (party *Party) Restore() (Snapshot, error) {
	parties := make(map[ID]*Party)
	party.domain.mu.RLock()
	for _, local := range party.domain.parties {
		if local.persist == party.persist {
			parties[local.Me()] = local
		}
	}
	party.domain.mu.RUnlock()
	return restoreParties(party.domain, party.persist, parties)
}

// restoreParties takes exclusive control of the local recovery domain, reconstructs
// the recorded actors and reinstalls their transport obligations.
func restoreParties(domain *failureDomain, persist *Persist, parties map[ID]*Party) (snapshot Snapshot, err error) {
	domain.actions.Lock()
	defer domain.actions.Unlock()
	failRestore := func(cause error) (Snapshot, error) {
		failure := fmt.Errorf("restore runtime: %w", cause)
		domain.requestFailure(failure)
		domain.finishFailureLocked()
		return Snapshot{}, failure
	}
	defer func() {
		if failure := recover(); failure != nil {
			snapshot, err = failRestore(fmt.Errorf("replay panicked: %v", failure))
		}
	}()
	if persist == nil {
		return Snapshot{}, fmt.Errorf("snapshot storage is not configured")
	}
	if err := domain.operational(); err != nil {
		return Snapshot{}, err
	}
	for _, party := range parties {
		if party.domain != domain || party.persist != persist {
			return Snapshot{}, fmt.Errorf("Party %q belongs to a different recovery domain", party.Me())
		}
		if party.transport == nil {
			return Snapshot{}, fmt.Errorf("Party %q has no Transport", party.Me())
		}
		if party.transport.transportRuntime().started() {
			return Snapshot{}, fmt.Errorf("cannot restore after networking started")
		}
		if !party.onlyPreparedBase() {
			return Snapshot{}, fmt.Errorf("cannot restore Party %q with live Actors", party.Me())
		}
	}

	domain.cancelCheckpoint()
	replay, err := loadPartyReplay(persist, parties)
	if err != nil {
		return failRestore(err)
	}
	for _, actor := range replay.actors {
		if actor.emulator != nil {
			return failRestore(fmt.Errorf("cannot restore an emulator endpoint after process restart: its joint state lives in memory"))
		}
	}
	for _, saved := range replay.image.actors {
		mode := parties[saved.Endpoint.Party].transport.transportRuntime().modeFor(saved.Endpoint.Party)
		if err := replayActor(replay.actors[saved.Endpoint], saved.History, mode, replay.transport); err != nil {
			return failRestore(fmt.Errorf("restore %s: %w", saved.Endpoint, err))
		}
	}
	if err := replay.install(persist, parties); err != nil {
		return failRestore(err)
	}
	for _, party := range parties {
		party.transport.transportRuntime().resumeMatching()
		party.notify()
	}
	return replay.cut, nil
}

// partyReplay is a detached reconstruction. Histories are the durable source;
// the fresh Actors hold only the prefix actually replayed so far.
type partyReplay struct {
	image        snapshotImage
	cut          Snapshot
	acknowledged map[MessageKey]struct{}
	retirements  map[ID][]SID
	// Fresh protocol instances rebuilt from each actor's own durable ingress
	// and activation history.
	actors    map[Endpoint]*actorRuntime
	transport *transportState
}

// durableOutgoing reads only the published log. This restores already owed
// messages without waiting for Activate to reconstruct the sender's private
// state. Replay still checks the deterministic computation against that log.
func (replay *partyReplay) durableOutgoing(party ID) ([]transportSend, error) {
	var sends []transportSend
	keys := make(map[MessageKey]struct{})
	for _, saved := range replay.image.actors {
		if saved.Endpoint.Party != party {
			return nil, fmt.Errorf("outgoing recovery contains another party %q", saved.Endpoint.Party)
		}
		if replay.retired(saved.Endpoint) {
			continue
		}
		for position, event := range saved.History {
			if event.Kind != EventSend {
				continue
			}
			key := event.messageKey()
			if event.From != saved.Endpoint || event.To.SID != saved.Endpoint.SID || !key.valid() || !validBody(event.Body) {
				return nil, fmt.Errorf("invalid durable Send at %s event %d", saved.Endpoint, position)
			}
			if _, duplicate := keys[key]; duplicate {
				return nil, fmt.Errorf("durable log contains duplicate Send %s", key)
			}
			keys[key] = struct{}{}
			if key.From != key.To {
				sends = append(sends, transportSend{event: cloneEvent(event), durableAt: position + 1})
			}
		}
	}
	return sends, nil
}

// retired checks whether a durable retirement covers this local endpoint before
// restoring a send or listen.
func (replay *partyReplay) retired(endpoint Endpoint) bool {
	for _, root := range replay.retirements[endpoint.Party] {
		if sidWithin(endpoint.SID, root) {
			return true
		}
	}
	return false
}

// Durable retirement is known before reconstruction starts. It gates restored
// traffic immediately, while retained historical activations still replay.
func (replay *partyReplay) restoreTransportRetirements(party *Party) {
	for _, root := range replay.retirements[party.Me()] {
		party.transport.transportRuntime().retireSubtree(Endpoint{SID: root, Party: party.Me()})
	}
}

// loadPartyReplay validates the published cut against the configured parties and
// allocates fresh actors whose state will be rebuilt from their own histories.
func loadPartyReplay(persist *Persist, parties map[ID]*Party) (*partyReplay, error) {
	image, cut, acknowledged, err := persist.load()
	if err != nil {
		return nil, err
	}
	if len(image.parties) != len(parties) {
		return nil, fmt.Errorf(
			"snapshot contains %d parties, current configuration contains %d",
			len(image.parties), len(parties),
		)
	}
	for _, saved := range image.parties {
		party := parties[saved.Party]
		if party == nil {
			return nil, fmt.Errorf("snapshot contains unknown party %q", saved.Party)
		}
		mode := party.transport.transportRuntime().modeFor(party.Me())
		if mode != saved.Transport || party.corrupted != saved.Corrupted {
			return nil, fmt.Errorf(
				"snapshot configuration for party %q is transport=%s corrupted=%v, current configuration is transport=%s corrupted=%v",
				saved.Party, saved.Transport, saved.Corrupted, mode, party.corrupted,
			)
		}
	}
	retirements := make(map[ID][]SID)
	for _, saved := range image.actors {
		for _, event := range saved.History {
			if event.Kind == EventRetire {
				retirements[saved.Endpoint.Party] = append(retirements[saved.Endpoint.Party], event.To.SID)
			}
		}
	}
	restored := make(map[Endpoint]*actorRuntime, len(image.actors))
	for _, saved := range image.actors {
		if err := validateSnapshotActorStart(saved); err != nil {
			return nil, err
		}
		party := parties[saved.Endpoint.Party]
		if party == nil {
			return nil, fmt.Errorf("snapshot contains unknown party %q", saved.Endpoint.Party)
		}
		actor, err := newActorRuntime(saved.Endpoint, saved.Protocol, party.library)
		if err != nil {
			return nil, fmt.Errorf("restore %s: %w", saved.Endpoint, err)
		}
		if saved.Endpoint.SID == BaseSID {
			actor.stepable = true
		}
		restored[saved.Endpoint] = actor
	}

	replay := &partyReplay{
		image: image, cut: cut, acknowledged: acknowledged, retirements: retirements,
		actors: restored, transport: newTransportState(),
	}
	for endpoint, actor := range restored {
		actor.retired.Store(replay.retired(endpoint))
	}
	// Passive ports have no local computation or scheduling choice to replay.
	// Restore their durable records mechanically; their parent's own history
	// still supplies each recorded ingress at its original activation cut.
	for _, saved := range image.actors {
		actor := restored[saved.Endpoint]
		if actor.emulator != nil {
			if err := replayActor(actor, saved.History, TransportInMemory, replay.transport); err != nil {
				return nil, err
			}
		}
	}
	return replay, nil
}

// install rebuilds runtime indexes before enabling fresh ingress and Actor
// actions. Each Actor trusts its recorded ingress; local transfers are not
// routed again or cross-checked against another Actor's history.
func (replay *partyReplay) install(persist *Persist, parties map[ID]*Party) error {
	image, cut, acknowledged := replay.image, replay.cut, replay.acknowledged
	restored, restoredTransport := replay.actors, replay.transport
	for _, party := range parties {
		replay.restoreTransportRetirements(party)
	}
	for _, actor := range restored {
		if actor.retired.Load() {
			actor.stepable = false
			clear(actor.openListens)
			actor.stateMachine = nil
		}
	}
	for key := range acknowledged {
		if !replay.retired(Endpoint{SID: key.SID, Party: key.From}) {
			restoredTransport.acknowledge(key)
		}
	}

	// Rebuild all transient port/retry indexes before enabling any automatic
	// matching. The transport sees callbacks, not ownership of these Actors.
	for _, reference := range image.parties {
		party := parties[reference.Party]
		transport := party.transport.transportRuntime()
		if err := transport.restoreParty(party.Me(), restored, restoredTransport); err != nil {
			return err
		}
	}
	if err := persist.acceptRestored(image, cut, acknowledged); err != nil {
		return err
	}
	for _, party := range parties {
		party.mu.Lock()
		clear(party.actors)
		party.mu.Unlock()
	}
	for endpoint, actor := range restored {
		for key := range actor.openListens {
			if key.From != key.To {
				delete(actor.openListens, key)
			}
		}
		if !parties[endpoint.Party].addActor(actor) {
			return fmt.Errorf("Actor %s was constructed during recovery", endpoint)
		}
	}
	for _, party := range parties {
		// A checkpoint can precede library attachment. The configured base
		// then starts fresh, just as when the library was first attached.
		if party.library != nil && party.actor(BaseSID) == nil {
			if err := party.prepareBase(); err != nil {
				return err
			}
		}
		party.restoreRetirements(replay.retirements[party.Me()])
	}
	return nil
}

// validateSnapshotActorStart checks the fixed base entry point or the construction
// input at the beginning of a child actor's history.
func validateSnapshotActorStart(saved actorSnapshot) error {
	if !sidWithin(saved.Endpoint.SID, BaseSID) {
		return fmt.Errorf("actor %s lies outside %s", saved.Endpoint, BaseSID)
	}
	if saved.Endpoint.SID == BaseSID {
		if saved.Protocol != "base" {
			return fmt.Errorf("actor %s must use the base program", saved.Endpoint)
		}
		return nil
	}
	if len(saved.History) == 0 || saved.History[0].Kind != EventInput {
		return fmt.Errorf("child actor %s was not constructed by an Input", saved.Endpoint)
	}
	return nil
}

// replayActor reconstructs one actor through its entire durable prefix during
// startup restore.
func replayActor(actor *actorRuntime, saved []Event, mode TransportMode, transport *transportState) error {
	for len(actor.history) < len(saved) {
		if err := replayActorNext(actor, saved, mode, transport); err != nil {
			return err
		}
	}
	return nil
}

// replayActorNext reconstructs one recorded ingress or one complete activation,
// including its immediate self-receives. Both full Restore and interactive
// recovery use this path; neither publishes the reproduced effects to live peers.
func replayActorNext(actor *actorRuntime, saved []Event, mode TransportMode, transport *transportState) error {
	index := len(actor.history)
	event := cloneEvent(saved[index])
	switch event.Kind {
	case EventActivate:
		activation, err := replayActivation(actor, saved[index+1:])
		if err != nil {
			return fmt.Errorf("history event %d: %w", index, err)
		}
		actor.history = append(actor.history, event)
		for offset := range activation.records {
			actor.history = append(actor.history, cloneEvent(saved[index+1+offset]))
		}
		index += 1 + len(activation.records)
		transport.publish(mode, activation.remoteSends)
		// Self-sends enter the same history after the complete activation
		// record. Consume them here in canonical materialization order so a
		// snapshot cannot delay or reorder an ingress that was immediate.
		for _, send := range activation.selfSends {
			if index >= len(saved) {
				return fmt.Errorf("history event %d: self-send %s has no immediate receive", index, send.messageKey())
			}
			receive := cloneEvent(saved[index])
			codec, open := actor.openListens[send.messageKey()]
			if !open {
				return fmt.Errorf("history event %d: self-send %s has no open listen", index, send.messageKey())
			}
			normalized, normalizationError := codec.normalize(send.Body)
			if receive.Kind != EventReceive || receive.From != send.From || receive.To != send.To ||
				receive.MID != send.MID || normalizationError != nil ||
				!equalBodies(receive.Body, normalized) {
				return fmt.Errorf("history event %d does not immediately receive self-send %s", index, send.messageKey())
			}
			if err := replayReceive(actor, receive); err != nil {
				return fmt.Errorf("history event %d: %w", index, err)
			}
			actor.history = append(actor.history, receive)
			index++
		}
		if activation.terminates {
			actor.finishTermination()
		}
	case EventReceive:
		if err := replayReceive(actor, event); err != nil {
			return fmt.Errorf("history event %d: %w", index, err)
		}
		actor.history = append(actor.history, event)
		index++
	case EventInput:
		if err := replayInput(actor, event); err != nil {
			return fmt.Errorf("history event %d: %w", index, err)
		}
		actor.history = append(actor.history, event)
		index++
	case EventOutput:
		if actor.emulator != nil && event.From == actor.endpoint {
			parent, exists := actor.endpoint.Parent()
			if !exists || event.To != parent || !event.MID.Valid() || !validBody(event.Body) {
				return fmt.Errorf("invalid emulator output at history event %d", index)
			}
		} else if err := replayOutput(actor, event); err != nil {
			return fmt.Errorf("history event %d: %w", index, err)
		}
		actor.history = append(actor.history, event)
		index++
	case EventInstruction:
		if err := replayInstruction(actor, event); err != nil {
			return fmt.Errorf("history event %d: %w", index, err)
		}
		actor.history = append(actor.history, event)
		index++
	default:
		return fmt.Errorf("history event %d is effect %q outside an activation", index, event.Kind)
	}
	return nil
}

// replayActivationResult carries the reproduced records and sends needed to rebuild
// actor state and transport obligations from one step.
type replayActivationResult struct {
	records     []Event
	selfSends   []Event
	remoteSends []transportSend
	terminates  bool
}

// replayActivation runs the actual protocol with its recorded choices and checks
// that it reproduces the saved records in order.
func replayActivation(actor *actorRuntime, following []Event) (result replayActivationResult, err error) {
	if actor.stateMachine == nil || actor.failed || actor.terminated || !actor.stepable {
		return replayActivationResult{}, fmt.Errorf("recorded activation is not executable")
	}
	schedule := newReplaySchedule(actor, following)
	defer func() {
		schedule.close()
		if failure := recover(); failure != nil {
			err = fmt.Errorf("protocol panicked during replay: %v", failure)
		}
	}()
	actor.stateMachine.Activate(schedule)
	result.records = cloneEvents(schedule.records())
	effects := cloneEvents(schedule.effects())

	actor.stepable = len(effects) > 0
	positions := make(map[MessageKey]int)
	basePosition := len(actor.history) + 2
	for index, record := range result.records {
		if record.Kind == EventSend {
			positions[record.messageKey()] = basePosition + index
		}
	}
	materializationOrder := cloneEvents(effects)
	canonicalizeEffects(materializationOrder)
	for _, effect := range materializationOrder {
		switch effect.Kind {
		case EventListen:
			key := effect.messageKey()
			actor.everListened[key] = struct{}{}
			actor.openListens[key] = schedule.state.activationListen[key]
		case EventSend:
			key := effect.messageKey()
			actor.everSent[key] = struct{}{}
			if key.From == key.To {
				result.selfSends = append(result.selfSends, cloneEvent(effect))
				continue
			}
			result.remoteSends = append(result.remoteSends, transportSend{
				event:     cloneEvent(effect),
				durableAt: positions[key],
			})
		case EventType:
			actor.childTypes[effect.To.SID.LocalID()] = effect.Protocol
		case EventInput, EventRetire:
			// Local ingress is replayed from each recipient's history;
			// durable retirement was collected before replay began.
		case EventOutput:
			if effect.isPartyOutput() {
				actor.appendRootOutput(effect, basePosition-1+len(result.records))
			}
		case EventTerminate:
			result.terminates = true
		default:
			return replayActivationResult{}, fmt.Errorf("activation produced unsupported effect %q", effect.Kind)
		}
	}
	return result, nil
}

// replayReceive restores one message admission and the corresponding consumed
// Listen from the receiver's history.
func replayReceive(actor *actorRuntime, event Event) error {
	if event.To != actor.endpoint || event.From.SID != event.To.SID ||
		!event.From.valid() || !event.MID.Valid() || actor.failed || actor.terminated || !validBody(event.Body) {
		return fmt.Errorf("invalid receive event %+v", event)
	}
	key := event.messageKey()
	localKey := localMessageKey{from: key.From, mid: key.MID}
	if _, duplicate := actor.messages.values[localKey]; duplicate {
		return fmt.Errorf("duplicate receive %s", key)
	}
	codec, open := actor.openListens[key]
	if !open {
		return fmt.Errorf("receive %s has no open listen", key)
	}
	normalized, err := codec.normalize(event.Body)
	if err != nil || !equalBodies(normalized, event.Body) {
		return fmt.Errorf("receive %s does not match its typed listen", key)
	}
	delete(actor.openListens, key)
	actor.messages.add(localKey, storedMessage{
		body:       cloneBody(event.Body),
		receivedAt: len(actor.history) + 1,
	})
	actor.stepable = true
	return nil
}

// replayInput reconstructs an input stream entry from the recipient's own history,
// including external input at base.
func replayInput(actor *actorRuntime, event Event) error {
	parent, hasParent := actor.endpoint.Parent()
	if !hasParent {
		parent = Endpoint{Party: actor.endpoint.Party}
	}
	if event.To != actor.endpoint || event.From != parent || !event.MID.Valid() ||
		actor.failed || !validBody(event.Body) {
		return fmt.Errorf("invalid input event %+v", event)
	}
	values := actor.inputs.values[event.MID]
	actor.inputs.values[event.MID] = append(values, storedValue{body: cloneBody(event.Body)})
	actor.stepable = actor.emulator == nil && !actor.terminated
	return nil
}

// replayOutput restores a child's value in the local parent's Outputs stream from
// the parent's recorded ingress.
func replayOutput(actor *actorRuntime, event Event) error {
	if !event.From.valid() {
		return fmt.Errorf("invalid output event %+v", event)
	}
	parentSID, hasParent := event.From.SID.Parent()
	if event.To != actor.endpoint || event.From.Party != actor.endpoint.Party ||
		!hasParent || parentSID != actor.endpoint.SID || !event.MID.Valid() ||
		actor.failed || !validBody(event.Body) {
		return fmt.Errorf("invalid output event %+v", event)
	}
	key := localOutputKey{child: event.From.SID.LocalID(), mid: event.MID}
	values := actor.outputs.values[key]
	actor.outputs.values[key] = append(values, storedValue{body: cloneBody(event.Body)})
	actor.stepable = !actor.terminated
	return nil
}

// replayInstruction reconstructs one manual instruction so the controlled actor can
// reproduce its subsequent activation.
func replayInstruction(actor *actorRuntime, event Event) error {
	if event.From != actor.endpoint || event.To.SID != actor.endpoint.SID || !event.To.Party.Valid() ||
		!event.MID.Valid() || actor.failed || actor.terminated {
		return fmt.Errorf("invalid instruction event %+v", event)
	}
	var body string
	if err := json.Unmarshal(event.Body, &body); err != nil {
		return fmt.Errorf("decode instruction body: %w", err)
	}
	stateMachine, controlled := actor.stateMachine.(instructedStateMachine)
	if !controlled {
		return fmt.Errorf("instruction targets an uncontrolled actor")
	}
	if err := stateMachine.acceptInstruction(SendInstruction{To: event.To.Party, MID: event.MID, Body: body}); err != nil {
		return err
	}
	actor.stepable = true
	return nil
}
