package dissy

import (
	"fmt"
	"maps"
	"sync"
	"time"
)

// Transport owns every remote Listen and Send below Actor egress. Concrete
// transports deliberately expose no protocol-facing methods; Party is the
// semantic client of their shared runtime.
type Transport interface {
	// Start enables remote communication once the local callbacks and any
	// required persistence are attached.
	Start() error
	// Close releases this transport's network resources when its owning run
	// ends.
	Close() error
	// transportRuntime gives Party the internal matcher to which it submits
	// protocol Send and Listen effects.
	transportRuntime() *transportRuntime
}

// InMemoryTransport is a reliable network shared by local Parties.
// A matching Send and Listen enable a Receive at the destination Party.
type InMemoryTransport struct {
	runtime *transportRuntime
}

// NewInMemoryTransport creates a network for an asynchronous local execution.
func NewInMemoryTransport() *InMemoryTransport {
	return &InMemoryTransport{runtime: newTransportRuntime(TransportInMemory)}
}

// transportRuntime exposes the logical matcher to the Party's internal transport
// wiring.
func (transport *InMemoryTransport) transportRuntime() *transportRuntime {
	if transport == nil {
		return nil
	}
	return transport.runtime
}

// Start enables this local transport after the participating parties have installed
// their ingress callbacks.
func (transport *InMemoryTransport) Start() error {
	if transport == nil || transport.runtime == nil {
		return fmt.Errorf("start nil in-memory Transport")
	}
	return transport.runtime.Start()
}

// Close releases this in-memory network when its owning run ends.
func (transport *InMemoryTransport) Close() error {
	if transport == nil || transport.runtime == nil {
		return nil
	}
	return transport.runtime.close()
}

// QUICTransport owns one local TLS identity, its authenticated QUIC connections,
// logical ports, retry state, and acknowledgements.
type QUICTransport struct {
	runtime *transportRuntime
}

// NewQUICTransport creates a QUIC transport without attaching a Party or
// starting its packet loops. The enclosing runtime starts it after wiring the
// Party ingress sink and persistence callbacks. Start the returned Transport
// independently of whichever Scheduler controls its attached Party.
func NewQUICTransport(config QUICConfig) (Transport, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	cloned, err := cloneQUICConfig(config)
	if err != nil {
		return nil, err
	}
	connector, err := NewQUICConnectionTransport(cloned.partyConfig())
	if err != nil {
		return nil, err
	}
	runtime := newTransportRuntime(TransportQUIC)
	if err := runtime.addLocal(cloned.Me, cloned.Peers, connector); err != nil {
		_ = connector.Close()
		return nil, err
	}
	return &QUICTransport{runtime: runtime}, nil
}

// transportRuntime gives the Party access to the same logical matcher used by
// INMEM.
func (transport *QUICTransport) transportRuntime() *transportRuntime {
	if transport == nil {
		return nil
	}
	return transport.runtime
}

// Start launches the peer packet workers after the local party's ingress sink is
// attached.
func (transport *QUICTransport) Start() error {
	if transport == nil || transport.runtime == nil {
		return fmt.Errorf("start nil QUIC Transport")
	}
	return transport.runtime.Start()
}

// Close shuts down this party's QUIC workers and connections.
func (transport *QUICTransport) Close() error {
	if transport == nil || transport.runtime == nil {
		return nil
	}
	return transport.runtime.close()
}

// transportIngress is already matched, typed, canonical JSON. It is the only
// kind of remote message that may enter Party.Incoming.
type transportIngress struct {
	message Event
}

// transportEffect is one remote effect in a completed Actor egress batch.
// codec is populated only for Listen; durableAt is populated only for Send.
type transportEffect struct {
	event     Event
	codec     bodyCodec
	durableAt int
}

// transportSink is the deliberately narrow callback boundary into one Party.
// queue and cancel take only the Party ingress lock, never an Actor lock.
type transportSink struct {
	// Places a matched value in the party's Incoming buffer for a future
	// Receive action.
	queue func(transportIngress) bool
	// Removes a matched candidate when its destination stops listening.
	cancel func(MessageKey)
	// Tests whether the enclosing party has published the given history
	// position.
	durable func(Endpoint, int) bool
	// Tells the matcher whether a receipt has to wait for a checkpoint.
	persistent func() bool
	// Checks ordinary ingress admission, including the recovery barrier.
	operational func() error
	// Checks for terminal failure while permitting previously durable outgoing
	// work during replay.
	outboundOperational func() error
	// Records acknowledgement state with the local persistence owner.
	recordACK func(MessageKey) error
	// Reports a terminal error to the party that owns this sink.
	fail func(error)
}

// transportListen represents one open sender/MID admission at a receiving actor.
// Its codec was supplied locally by Listen or ListenAs.
type transportListen struct {
	endpoint Endpoint
	codec    bodyCodec
	// The INMEM observer can distinguish an attempted, rejected match from
	// a send whose sender has yet to publish its history prefix.
	inMemoryRejected bool
}

// A receipt needs only the acceptance position and whether the first ACK
// was issued. The Actor owns the admitted body.
type transportReceipt struct {
	receivedAt int
	ackIssued  bool
}

// transportLocal holds the addressing, authenticated connector and worker wakeups
// for one local network identity.
type transportLocal struct {
	id        ID
	peers     map[ID]PeerConfig
	connector ConnectionTransport
	sendWake  map[ID]chan struct{}
}

// transportRuntime contains the common logical matcher and the packet state
// used by QUIC. It retains callbacks rather than Party pointers.
type transportRuntime struct {
	mu sync.RWMutex

	mode TransportMode
	// Each attached identity supplies its party's callbacks for matched
	// ingress, persistence and failure.
	sinks map[ID]transportSink
	// The connector and peer directory for each local packet identity. A
	// deployed QUIC transport serves one local party.
	locals map[ID]*transportLocal
	// Admission rules still open for a remote sender, MID and local receiver. A
	// successful match moves the candidate into pending.
	listens map[MessageKey]transportListen
	// INMEM can observe both ends of a send. Keep the send until it is
	// withdrawn or its receipt settles.
	inMemorySends map[MessageKey]transportSend
	// publishedListens and publishedSends defensively enforce exactly-once
	// publication at the Party-to-Transport boundary. Actor history remains the
	// semantic authority for whether protocol code has used a message key.
	publishedListens map[MessageKey]struct{}
	publishedSends   map[MessageKey]struct{}
	// Matched, type-checked ingress awaiting admission by the receiving party.
	pending map[MessageKey]transportIngress
	// Receipts retained so the transport can acknowledge durable acceptance and
	// answer duplicate deliveries.
	received map[MessageKey]transportReceipt
	// Durable outgoing obligations may resume while Actors are still replaying.
	// Their reconstruction must not publish those Sends a second time.
	replayingSends map[ID]bool
	retired        map[Endpoint]struct{} // Durable subtree retirement, local to each Party.
	// Outbound obligations and their retry/ACK state, read by transport workers
	// independently of actor execution.
	state *transportState
	// Local time source for retry backoff. Actors receive no clock from this
	// field.
	now func() time.Time
	// The packet handoff accepts an attempt without reporting whether the peer
	// will receive it.
	network        packetNetwork
	packetLoop     *packetNetworkRuntime
	networkStarted bool
	closed         bool
}

// newTransportRuntime constructs the logical matcher and per-message bookkeeping
// shared by INMEM and packet delivery.
func newTransportRuntime(mode TransportMode) *transportRuntime {
	return &transportRuntime{
		mode:             mode,
		sinks:            make(map[ID]transportSink),
		locals:           make(map[ID]*transportLocal),
		listens:          make(map[MessageKey]transportListen),
		inMemorySends:    make(map[MessageKey]transportSend),
		publishedListens: make(map[MessageKey]struct{}),
		publishedSends:   make(map[MessageKey]struct{}),
		pending:          make(map[MessageKey]transportIngress),
		received:         make(map[MessageKey]transportReceipt),
		replayingSends:   make(map[ID]bool),
		retired:          make(map[Endpoint]struct{}),
		state:            newTransportState(),
		now:              time.Now,
	}
}

// attachParty wires callbacks for already matched ingress and durable progress. An
// in-memory network may host multiple local identities.
func (transport *transportRuntime) attachParty(id ID, sink transportSink) error {
	if transport == nil {
		return fmt.Errorf("attach party %q to nil Transport", id)
	}
	if !id.Valid() {
		return fmt.Errorf("attach invalid party %q to Transport", id)
	}
	if sink.queue == nil {
		return fmt.Errorf("attach party %q without an incoming queue", id)
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	if transport.closed {
		return fmt.Errorf("attach party %q to closed Transport", id)
	}
	if _, exists := transport.sinks[id]; exists {
		return fmt.Errorf("party %q is already attached to Transport", id)
	}
	if transport.mode != TransportInMemory {
		if _, configured := transport.locals[id]; !configured {
			return fmt.Errorf("QUIC Transport is configured for another local party, not %q", id)
		}
		if len(transport.sinks) != 0 {
			return fmt.Errorf("QUIC Transport already has a local Party")
		}
	}
	transport.sinks[id] = sink
	return nil
}

// addLocal is the temporary internal bridge used by connection-level packet
// tests and by NewQUICTransport. Public QUIC transports have exactly one local.
func (transport *transportRuntime) addLocal(id ID, peers map[ID]PeerConfig, connector ConnectionTransport) error {
	if transport == nil {
		return fmt.Errorf("add local party %q to nil Transport", id)
	}
	if !id.Valid() || connector == nil {
		return fmt.Errorf("invalid local packet transport for party %q", id)
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	if transport.closed {
		return fmt.Errorf("add local party %q to closed Transport", id)
	}
	if _, exists := transport.locals[id]; exists {
		return fmt.Errorf("packet transport for party %q already exists", id)
	}
	if claimable, ok := connector.(claimableConnectionTransport); ok {
		if err := claimable.claimLocalParty(id); err != nil {
			return err
		}
	}
	wakes := make(map[ID]chan struct{}, len(peers))
	for peer := range peers {
		wakes[peer] = make(chan struct{}, 1)
	}
	transport.locals[id] = &transportLocal{
		id: id, peers: maps.Clone(peers), connector: connector, sendWake: wakes,
	}
	return nil
}

// modeFor reports the configured transport mode only for a party attached to this
// runtime.
func (transport *transportRuntime) modeFor(party ID) TransportMode {
	if transport == nil {
		return ""
	}
	transport.mu.RLock()
	defer transport.mu.RUnlock()
	if _, attached := transport.sinks[party]; !attached {
		return ""
	}
	return transport.mode
}
