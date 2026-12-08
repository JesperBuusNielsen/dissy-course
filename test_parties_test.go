package dissy

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"
)

// TestParties groups Parties for endpoint-addressed actor and transport tests.
// Its shared domain lets storage regressions exercise multi-party cuts. It is
// exported in this test file so external-package tests can use the same fixture.
type TestParties struct {
	parties  map[ID]*Party
	domain   *failureDomain
	inMemory Transport
	persist  *Persist
	now      func() time.Time
}
type partyFixtureOption func(*TestParties)

func withFixtureClock(now func() time.Time) partyFixtureOption {
	return func(w *TestParties) {
		if now != nil {
			w.now = now
		}
	}
}

// withFixtureStorage configures storage. Actions queue complete batches for
// background append without waiting for disk. Checkpoint publication remains an
// explicit scheduler choice; Actor logs grow across published snapshots.
func withFixtureStorage(directory string) partyFixtureOption {
	return func(w *TestParties) {
		p, err := NewPersist(directory)
		if err != nil {
			w.domain.requestFailure(err)
			return
		}
		w.persist = p
	}
}
func NewTestParties(options ...partyFixtureOption) *TestParties {
	w := &TestParties{parties: make(map[ID]*Party), domain: &failureDomain{}, inMemory: NewInMemoryTransport(), now: time.Now}
	for _, option := range options {
		if option != nil {
			option(w)
		}
	}
	return w
}
func (w *TestParties) AddParty(id ID, lib *Library) error {
	_, err := w.AddConfiguredParty(PartyConfig{Me: id, Transport: TransportInMemory}, lib, nil)
	return err
}
func (w *TestParties) AddConfiguredParty(config PartyConfig, lib *Library, connector ConnectionTransport) (*Party, error) {
	return w.addConfiguredParty(config, lib, connector, false)
}
func (w *TestParties) addConfiguredParty(config PartyConfig, lib *Library, connector ConnectionTransport, allowInternalTCP bool) (*Party, error) {
	if _, ok := w.parties[config.Me]; ok {
		return nil, fmt.Errorf("party %q already exists", config.Me)
	}
	config.Transport = config.transportMode()
	if err := config.validateMode(config.Transport != TransportInMemory, allowInternalTCP); err != nil {
		return nil, err
	}
	p, err := newPartyInDomain(config.Me, w.domain)
	if err != nil {
		return nil, err
	}
	p.SetCorrupted(config.Corrupted)
	if err := p.setLibrary(lib); err != nil {
		return nil, err
	}
	var transport Transport
	if config.Transport == TransportInMemory {
		if connector != nil {
			return nil, fmt.Errorf("in-memory Party cannot attach a connection transport")
		}
		transport = w.inMemory
	} else {
		transport, err = newConfiguredTransport(config, connector, w.now)
		if err != nil {
			return nil, err
		}
	}
	if err := p.setTransport(transport); err != nil {
		return nil, err
	}

	if w.persist != nil {
		if err := p.setPersist(w.persist); err != nil {
			return nil, err
		}
	}
	w.parties[p.Me()] = p

	return p, nil
}
func (w *TestParties) party(id ID) *Party { return w.parties[id] }
func (w *TestParties) partyList() []*Party {
	ps := make([]*Party, 0, len(w.parties))
	for _, p := range w.parties {
		ps = append(ps, p)
	}
	slices.SortFunc(ps, func(a, b *Party) int {
		return cmp.Compare(a.Me(), b.Me())
	})
	return ps
}
func (w *TestParties) actor(e Endpoint) *actorRuntime {
	if p := w.party(e.Party); p != nil {
		return p.actor(e.SID)
	}
	return nil
}
func (w *TestParties) transports() []*transportRuntime {
	seen := make(map[*transportRuntime]bool)
	var ts []*transportRuntime
	for _, p := range w.partyList() {
		t := p.transport.transportRuntime()
		if !seen[t] {
			seen[t] = true
			ts = append(ts, t)
		}
	}
	return ts
}
func (w *TestParties) Step(e Endpoint) error {
	p := w.party(e.Party)
	if p == nil {
		return fmt.Errorf("unknown actor %s", e)
	}
	return p.Step(e.SID)
}
func (w *TestParties) Instruct(e Endpoint, i SendInstruction) error {
	p := w.party(e.Party)
	if p == nil {
		return fmt.Errorf("unknown actor %s", e)
	}
	return p.Instruct(e.SID, i)
}

// Deliver admits a matched message using the recipient’s ordinary Receive action.
func (w *TestParties) Deliver(k MessageKey) error {
	p := w.party(k.To)
	if p == nil {
		return fmt.Errorf("unknown receiver for %s", k)
	}
	return p.Receive(k)
}
func (w *TestParties) Deliverable() []MessageKey {
	var ks []MessageKey
	for _, p := range w.partyList() {
		ks = append(ks, p.Receivable()...)
	}
	slices.SortFunc(ks, compareMessageKeys)
	return ks
}
func (w *TestParties) Endpoints() []Endpoint {
	var es []Endpoint
	for _, p := range w.partyList() {
		es = append(es, p.Endpoints()...)
	}
	slices.SortFunc(es, compareEndpoints)
	return es
}
func (w *TestParties) Protocol(e Endpoint) (ID, bool) {
	if p := w.party(e.Party); p != nil {
		return p.Protocol(e.SID)
	}
	return "", false
}
func (w *TestParties) Stepable(e Endpoint) bool {
	if p := w.party(e.Party); p != nil {
		return p.Stepable(e.SID)
	}
	return false
}
func (w *TestParties) Controlled(e Endpoint) bool {
	if p := w.party(e.Party); p != nil {
		return p.Controlled(e.SID)
	}
	return false
}
func (w *TestParties) Corrupted(id ID) bool { p := w.party(id); return p != nil && p.corrupted }
func (w *TestParties) Failed(e Endpoint) bool {
	if p := w.party(e.Party); p != nil {
		return p.Failed(e.SID)
	}
	return false
}
func (w *TestParties) Terminated(e Endpoint) bool {
	if p := w.party(e.Party); p != nil {
		return p.Terminated(e.SID)
	}
	return false
}
func (w *TestParties) Exists(e Endpoint) bool { return w.actor(e) != nil }
func (w *TestParties) History(e Endpoint) []Event {
	if p := w.party(e.Party); p != nil {
		return p.History(e.SID)
	}
	return nil
}
func (w *TestParties) Failure() error              { return w.domain.Failure() }
func (w *TestParties) Snapshot() (Snapshot, error) { return w.domain.snapshot(w.persist) }

// StartNetwork starts only Transport. Scheduler.Run is a separate choice in
// both modes; received packets do not secretly activate or drain Actors.
func (w *TestParties) StartNetwork() error {
	for _, tr := range w.transports() {
		if err := tr.Start(); err != nil {
			return err
		}
	}
	return nil
}
func (w *TestParties) CloseNetwork() error {
	var errs []error
	for _, tr := range w.transports() {
		errs = append(errs, tr.Close())
	}
	return errors.Join(errs...)
}
func (w *TestParties) ArrivalFrom(peer, at ID, packet Packet) {
	if p := w.party(at); p != nil {
		p.transport.transportRuntime().ArrivalFrom(peer, at, packet)
	}
}
func (w *TestParties) AttemptDelivery(k PacketKey) error {
	p := w.party(k.From)
	if p == nil {
		return fmt.Errorf("unknown packet sender %q", k.From)
	}
	return p.transport.transportRuntime().AttemptDelivery(k)
}
func (w *TestParties) Outgoing() []Event {
	var events []Event
	for _, p := range w.partyList() {
		events = append(events, p.Outgoing()...)
	}
	slices.SortFunc(events, func(a, b Event) int { return compareMessageKeys(a.messageKey(), b.messageKey()) })
	return events
}
func (w *TestParties) OpenListens() []MessageKey {
	var keys []MessageKey
	for _, p := range w.partyList() {
		keys = append(keys, p.OpenListens()...)
	}
	slices.SortFunc(keys, compareMessageKeys)
	return keys
}
func (w *TestParties) Restore() (Snapshot, error) {
	return restoreParties(w.domain, w.persist, w.parties)
}
func (world *TestParties) OutgoingPackets() []Packet {
	var packets []Packet
	for _, transport := range world.transports() {
		for _, outgoing := range transport.state.packetSnapshot() {
			packets = append(packets, outgoing.packet)
		}
	}
	slices.SortFunc(packets, func(a, b Packet) int { return comparePacketKeys(a.Key(), b.Key()) })
	return packets
}

func (world *TestParties) PendingPackets() []PacketKey {
	var keys []PacketKey
	for _, transport := range world.transports() {
		for key := range transport.state.packetSnapshot() {
			if key.Kind != PacketMessage || !transport.state.isAcknowledged(key.messageKey()) {
				keys = append(keys, key)
			}
		}
	}
	slices.SortFunc(keys, comparePacketKeys)
	return keys
}

func (world *TestParties) DuePackets() []PacketKey {
	if world.Failure() != nil {
		return nil
	}
	var keys []PacketKey
	for _, transport := range world.transports() {
		now := transport.now()
		for key, outgoing := range transport.state.packetSnapshot() {
			if !transport.packetDurable(key, outgoing) {
				continue
			}
			if key.Kind == PacketMessage && (outgoing.inFlight || transport.state.isAcknowledged(key.messageKey()) || !outgoing.nextAttempt.IsZero() && now.Before(outgoing.nextAttempt)) {
				continue
			}
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, comparePacketKeys)
	return keys
}

func (world *TestParties) Acknowledged() []MessageKey {
	var keys []MessageKey
	for _, transport := range world.transports() {
		keys = append(keys, transport.state.acknowledgedKeys()...)
	}
	slices.SortFunc(keys, compareMessageKeys)
	return keys
}

// Build a packet transport around a test connector or a real QUIC connection.
func newConfiguredTransport(config PartyConfig, connector ConnectionTransport, now func() time.Time) (Transport, error) {
	mode := config.transportMode()
	if err := config.validateMode(true, mode == transportTCPTest); err != nil {
		return nil, err
	}
	createdConnector := false
	if connector == nil {
		if mode != TransportQUIC {
			return nil, fmt.Errorf("party %q has no connection transport", config.Me)
		}
		created, err := NewQUICConnectionTransport(config)
		if err != nil {
			return nil, err
		}
		connector = created
		createdConnector = true
	}
	runtime := newTransportRuntime(mode)
	if now != nil {
		runtime.now = now
	}
	if err := runtime.addLocal(config.Me, config.Peers, connector); err != nil {
		if createdConnector {
			_ = connector.Close()
		}
		return nil, err
	}
	return &QUICTransport{runtime: runtime}, nil
}
