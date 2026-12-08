package dissy

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	quic "github.com/quic-go/quic-go"
)

const (
	maximumPeerDataAttempts = 16
	maximumPeerACKAttempts  = 4
)

// connectionKey selects a reusable outgoing connection by its local and remote
// parties. Multiple protocol sessions share that connection.
type connectionKey struct {
	from ID
	to   ID
}

// outboundPacketConn guards creation and replacement of the cached connection for
// one direction between parties.
type outboundPacketConn struct {
	mu   sync.Mutex
	conn PacketConn
}

// packetNetworkRuntime owns the goroutines and cached connections beneath one
// Transport. It retains no Party pointers.
type packetNetworkRuntime struct {
	transport *transportRuntime

	mu sync.Mutex
	// Cached outbound connections are shared by all sessions using the same
	// ordered pair of party identities.
	connections map[connectionKey]*outboundPacketConn
	// Accepted connections with a live receive worker. Shutdown closes them to
	// unblock reads.
	inbound map[PacketConn]struct{}
	// Each entry occupies one dispatch slot until its transfer finishes or is
	// retired.
	active map[PacketKey]struct{}
	// Per-transfer cancellation lets retirement interrupt a blocked stream
	// while other streams on its connection continue.
	attempts map[PacketKey]packetAttempt
	// Local subtree roots whose transfers must no longer acquire dispatch
	// slots.
	retired map[Endpoint]struct{}
	// Last packet chosen per directed peer connection. Round-robin selection
	// resumes after this key among eligible packets.
	lastSelected map[connectionKey]PacketKey
	closed       chan struct{}
	closeOnce    sync.Once
	// Close waits for accept, send, receive and transfer workers registered
	// before shutdown.
	wg sync.WaitGroup
}

// newPacketNetworkRuntime allocates connection and attempt tracking before any
// goroutines start.
func newPacketNetworkRuntime(transport *transportRuntime) *packetNetworkRuntime {
	return &packetNetworkRuntime{
		transport:    transport,
		connections:  make(map[connectionKey]*outboundPacketConn),
		inbound:      make(map[PacketConn]struct{}),
		active:       make(map[PacketKey]struct{}),
		attempts:     make(map[PacketKey]packetAttempt),
		retired:      make(map[Endpoint]struct{}),
		lastSelected: make(map[connectionKey]PacketKey),
		closed:       make(chan struct{}),
	}
}

// start registers every initial loop before launching any of them. Registration
// shares network.mu with dynamic receive-loop registration and shutdown, so a
// concurrent close can never finish waiting and then have a goroutine added to
// the WaitGroup behind it.
func (network *packetNetworkRuntime) start(locals []*transportLocal) bool {
	network.mu.Lock()
	if network.isClosed() {
		network.mu.Unlock()
		return false
	}
	loopCount := 0
	for _, local := range locals {
		loopCount += 1 + len(local.peers)
	}
	network.wg.Add(loopCount)
	network.mu.Unlock()

	for _, local := range locals {
		go network.acceptLoop(local)
		for peer := range local.peers {
			go network.sendLoop(local, peer)
		}
	}
	return true
}

// sendLoop drives one peer's outstanding sends and ACKs, waking for new
// obligations, eligible retries or shutdown.
func (network *packetNetworkRuntime) sendLoop(local *transportLocal, peer ID) {
	defer network.wg.Done()
	wake := local.sendWake[peer]
	for {
		if network.isClosed() {
			return
		}
		key, wait, pending := network.nextPacket(local.id, peer)
		if pending && wait <= 0 {
			if _, streams := local.connector.(*QUICConnectionTransport); streams {
				network.startAttempt(key)
			} else {
				_ = network.transport.AttemptDelivery(key)
			}
			continue
		}

		var timer *time.Timer
		var timerChannel <-chan time.Time
		if pending {
			timer = time.NewTimer(wait)
			timerChannel = timer.C
		}
		select {
		case <-network.closed:
			if timer != nil {
				timer.Stop()
			}
			return
		case <-wake:
			if timer != nil {
				timer.Stop()
			}
		case <-timerChannel:
		}
	}
}

// Each message gets at most one active stream. ACKs have their own budget so
// blocked data transfers cannot occupy every local opportunity to acknowledge.
func (network *packetNetworkRuntime) canStartAttemptLocked(key PacketKey) bool {
	if _, running := network.active[key]; running {
		return false
	}
	count := 0
	for active := range network.active {
		if active.From == key.From && active.To == key.To && active.Kind == key.Kind {
			count++
		}
	}
	limit := maximumPeerDataAttempts
	if key.Kind == PacketACK {
		limit = maximumPeerACKAttempts
	}
	return count < limit
}

// startAttempt reserves a dispatch slot and runs one cancellable packet transfer
// without blocking transfers for other sessions.
func (network *packetNetworkRuntime) startAttempt(key PacketKey) {
	network.mu.Lock()
	if network.isClosed() || network.retiredLocked(key) || !network.canStartAttemptLocked(key) {
		network.mu.Unlock()
		return
	}
	if network.active == nil {
		network.active = make(map[PacketKey]struct{})
	}
	ctx, cancel := context.WithCancel(context.Background())
	if network.attempts == nil {
		network.attempts = make(map[PacketKey]packetAttempt)
	}
	network.attempts[key] = packetAttempt{context: ctx, cancel: cancel}
	network.active[key] = struct{}{}
	network.wg.Add(1)
	network.mu.Unlock()
	go func() {
		defer network.wg.Done()
		defer cancel()
		_ = network.transport.AttemptDelivery(key)
		network.mu.Lock()
		delete(network.active, key)
		delete(network.attempts, key)
		network.mu.Unlock()
		network.transport.wake()
	}()
}

// nextPacket rotates among eligible packets for a peer or reports when the earliest
// pending retry can begin.
func (network *packetNetworkRuntime) nextPacket(local, peer ID) (PacketKey, time.Duration, bool) {
	if network == nil || network.transport == nil || network.isClosed() {
		return PacketKey{}, 0, false
	}
	now := network.transport.clockNow()
	peerKey := connectionKey{from: local, to: peer}
	network.mu.Lock()
	last, hasLast := network.lastSelected[peerKey]
	network.mu.Unlock()
	var first, after, future PacketKey
	var futureAt time.Time
	hasFirst, hasAfter, hasFuture := false, false, false
	for key, outgoing := range network.transport.state.packetSnapshot() {
		if key.From != local || key.To != peer || outgoing.inFlight {
			continue
		}
		network.mu.Lock()
		available := network.canStartAttemptLocked(key)
		network.mu.Unlock()
		if !available {
			continue
		}
		if key.Kind == PacketMessage && network.transport.state.isAcknowledged(key.messageKey()) {
			continue
		}
		if !network.transport.packetDurable(key, outgoing) {
			continue
		}
		dueAt := outgoing.nextAttempt
		if key.Kind == PacketACK || dueAt.IsZero() {
			dueAt = now
		}
		if !dueAt.After(now) {
			if !hasFirst || comparePacketKeys(key, first) < 0 {
				first, hasFirst = key, true
			}
			if hasLast && comparePacketKeys(key, last) > 0 && (!hasAfter || comparePacketKeys(key, after) < 0) {
				after, hasAfter = key, true
			}
		} else if !hasFuture || dueAt.Before(futureAt) ||
			(dueAt.Equal(futureAt) && comparePacketKeys(key, future) < 0) {
			future, futureAt, hasFuture = key, dueAt, true
		}
	}
	if hasFirst {
		selected := first
		if hasAfter {
			selected = after
		}
		network.mu.Lock()
		if network.lastSelected == nil {
			network.lastSelected = make(map[connectionKey]PacketKey)
		}
		network.lastSelected[peerKey] = selected
		network.mu.Unlock()
		return selected, 0, true
	}
	if hasFuture {
		return future, futureAt.Sub(now), true
	}
	return PacketKey{}, 0, false
}

// send is packetNetwork's unreliable one-way handoff. Connection failures are
// intentionally not reported as delivery results; data remains queued for a
// later retry and ACKs are regenerated only by a later duplicate data packet.
func (network *packetNetworkRuntime) send(packet Packet) {
	key := connectionKey{from: packet.From, to: packet.To}
	network.mu.Lock()
	connection := network.connections[key]
	if connection == nil {
		connection = &outboundPacketConn{}
		network.connections[key] = connection
	}
	network.mu.Unlock()

	connection.mu.Lock()
	if network.isClosed() {
		connection.mu.Unlock()
		return
	}
	if existing, ok := connection.conn.(*quicPacketConn); ok && existing.conn.Context().Err() != nil {
		connection.conn = nil
	}
	if connection.conn == nil {
		local := network.transport.local(packet.From)
		if local == nil || local.connector == nil {
			connection.mu.Unlock()
			return
		}
		var conn PacketConn
		var err error
		if connector, ok := local.connector.(*QUICConnectionTransport); ok {
			conn, err = connector.connectContext(network.attemptContext(packet.Key()), packet.To)
		} else {
			conn, err = local.connector.Connect(packet.To)
		}
		if err != nil {
			connection.mu.Unlock()
			return
		}
		if conn == nil || conn.Peer() != packet.To {
			if conn != nil {
				_ = conn.Close()
			}
			connection.mu.Unlock()
			return
		}
		connection.conn = conn
		if _, streams := conn.(*quicPacketConn); streams {
			if !network.registerInbound(conn) {
				_ = conn.Close()
				connection.conn = nil
				connection.mu.Unlock()
				return
			}
			go network.receiveLoop(packet.From, conn)
		}
	}
	if streams, ok := connection.conn.(*quicPacketConn); ok {
		connection.mu.Unlock()
		network.sendQUICPacket(streams, packet)
		return
	}
	defer connection.mu.Unlock()
	if err := connection.conn.SendPacket(packet); err != nil {
		_ = connection.conn.Close()
		connection.conn = nil
	}
}

// The reverse direction remains readable after STOP_SENDING interrupts a body
// write. In particular, an already-durable receiver can return its ACK there.
// DISSYF SNIPPET QUICAttempt BEGIN
func (network *packetNetworkRuntime) sendQUICStream(
	ctx context.Context, connection *quicPacketConn, packet Packet,
) {
	stream, err := connection.conn.OpenStreamSync(ctx)
	if err != nil {
		return
	}
	network.exchangeMessageAndReply(ctx, connection, stream, packet)
}

// DISSYF SNIPPET QUICAttempt END

// exchangeMessageAndReply writes data and watches the reverse stream direction for
// the receiver's transport response.
func (network *packetNetworkRuntime) exchangeMessageAndReply(ctx context.Context, connection *quicPacketConn, stream *quic.Stream, packet Packet) {
	defer stopStreamOnCancellation(ctx, stream)()
	written := make(chan struct{})
	go func() {
		defer close(written)
		if err := writeQUICPacket(stream, packet); err != nil {
			stream.CancelWrite(quicStreamInvalid)
			return
		}
		_ = stream.Close()
	}()
	reply, err := readQUICPacket(stream)
	if err == nil && packet.Kind == PacketMessage && reply.Key() == newACKPacket(packet).Key() && reply.validACK() {
		network.transport.ArrivalFrom(connection.Peer(), packet.From, reply)
	}
	// A reply, clean empty FIN, or failed read ends this transfer attempt. Do
	// not leave a body writer blocked after its peer has finished responding.
	stream.CancelRead(quicStreamNoReply)
	select {
	case <-written:
	default:
		stream.CancelWrite(quicStreamNoReply)
		<-written
	}
}

// acceptLoop dispatches newly authenticated inbound connections to receive workers
// until shutdown.
func (network *packetNetworkRuntime) acceptLoop(local *transportLocal) {
	defer network.wg.Done()
	for {
		connection, err := local.connector.Accept()
		if err != nil {
			if network.isClosed() {
				return
			}
			continue
		}
		if !network.registerInbound(connection) {
			_ = connection.Close()
			return
		}
		if _, streams := connection.(*quicPacketConn); streams {
			// An incoming authenticated connection can carry our outgoing streams
			// too. Simultaneous initial dials may briefly create two connections;
			// each remains independently readable until it closes or goes idle.
			network.mu.Lock()
			key := connectionKey{from: local.id, to: connection.Peer()}
			cached := network.connections[key]
			if cached == nil {
				cached = &outboundPacketConn{}
				network.connections[key] = cached
			}
			network.mu.Unlock()
			cached.mu.Lock()
			if cached.conn == nil {
				cached.conn = connection
			}
			cached.mu.Unlock()
		}
		go network.receiveLoop(local.id, connection)
	}
}

// registerInbound serializes dynamic WaitGroup registration with shutdown.
func (network *packetNetworkRuntime) registerInbound(connection PacketConn) bool {
	if connection == nil {
		return false
	}
	network.mu.Lock()
	defer network.mu.Unlock()
	if network.isClosed() {
		return false
	}
	network.inbound[connection] = struct{}{}
	network.wg.Add(1)
	return true
}

// receiveLoop routes packets from this authenticated peer into the transport
// matcher and releases the connection on exit.
func (network *packetNetworkRuntime) receiveLoop(local ID, connection PacketConn) {
	defer network.wg.Done()
	defer func() {
		_ = connection.Close()
		network.mu.Lock()
		delete(network.inbound, connection)
		network.mu.Unlock()
	}()
	if streams, ok := connection.(*quicPacketConn); ok {
		network.receiveQUICStreams(local, streams)
		return
	}
	for {
		packet, err := connection.ReceivePacket()
		if err != nil {
			return
		}
		network.transport.ArrivalFrom(connection.Peer(), local, packet)
	}
}

// receiveQUICStreams dispatches each incoming bidirectional stream independently so
// a slow body need not block another delivery.
// DISSYF SNIPPET QUICAcceptStream BEGIN
func (network *packetNetworkRuntime) receiveQUICStreams(local ID, connection *quicPacketConn) {
	for {
		stream, err := connection.conn.AcceptStream(connection.conn.Context())
		if err != nil {
			return
		}
		if !network.startStreamHandler(local, connection.Peer(), stream) {
			return
		}
	}
}

// DISSYF SNIPPET QUICAcceptStream END

// Each stream runs independently; registration is serialized with shutdown.
func (network *packetNetworkRuntime) startStreamHandler(local, peer ID, stream *quic.Stream) bool {
	network.mu.Lock()
	if network.isClosed() {
		network.mu.Unlock()
		stream.CancelRead(quicStreamRejected)
		stream.CancelWrite(quicStreamRejected)
		return false
	}
	network.wg.Add(1)
	network.mu.Unlock()
	go func() {
		defer network.wg.Done()
		network.receiveQUICStream(local, peer, stream)
	}()
	return true
}

// receiveQUICStream checks the header against the connection identity and consults
// the receiver before admitting the body or answering a duplicate.
func (network *packetNetworkRuntime) receiveQUICStream(local, peer ID, stream *quic.Stream) {
	// Close finishes only our write direction. Never reset that direction after
	// sending an ACK: QUIC must be allowed to retransmit its remaining bytes.
	defer stream.Close()
	header, length, err := readQUICHeader(stream)
	if err != nil || header.From != peer || header.To != local {
		stream.CancelRead(quicStreamInvalid)
		return
	}
	if header.Kind == PacketMessage {
		switch network.transport.classifyIncomingHeader(peer, local, header) {
		case incomingHeaderReject:
			stream.CancelRead(quicStreamRejected)
			return
		case incomingHeaderDurableDuplicate:
			_ = acknowledgeReceived(stream, header)
			return
		case incomingHeaderReadBody:
		}
	}
	packet, err := readQUICBody(stream, header, length)
	if err != nil {
		if !errors.Is(err, io.EOF) {
			stream.CancelRead(quicStreamInvalid)
		}
		return
	}
	network.transport.ArrivalFrom(peer, local, packet)
}

// acknowledgeReceived stops reading a duplicate body and replies on the same stream
// with the ACK for its durable receipt.
// DISSYF SNIPPET QUICAlreadyReceived BEGIN
func acknowledgeReceived(stream *quic.Stream, header Packet) error {
	stream.CancelRead(quicStreamAlreadyReceived) // Stop the incoming body.
	defer stream.Close()                         // Finish our reply, without resetting it.
	ack, err := encodeQUICHeader(newACKPacket(header))
	if err != nil {
		return err
	}
	_, err = stream.Write(ack)
	return err
}

// DISSYF SNIPPET QUICAlreadyReceived END

// isClosed lets workers and new dispatches observe the shutdown signal.
func (network *packetNetworkRuntime) isClosed() bool {
	if network == nil || network.closed == nil {
		return true
	}
	select {
	case <-network.closed:
		return true
	default:
		return false
	}
}

// close stops admitting work, closes connections and joins all registered transport
// workers.
func (network *packetNetworkRuntime) close() error {
	if network == nil {
		return nil
	}
	var closeErrors []error
	recordCloseError := func(err error) {
		if err != nil && !errors.Is(err, net.ErrClosed) {
			closeErrors = append(closeErrors, err)
		}
	}
	network.closeOnce.Do(func() {
		close(network.closed)
		// Closing connectors first cancels pending QUIC handshakes and stream
		// I/O. Never wait for a connection lock while holding network.mu.
		if network.transport != nil {
			network.transport.mu.RLock()
			locals := make([]*transportLocal, 0, len(network.transport.locals))
			for _, local := range network.transport.locals {
				locals = append(locals, local)
			}
			network.transport.mu.RUnlock()
			for _, local := range locals {
				recordCloseError(local.connector.Close())
			}
		}
		network.mu.Lock()
		connections := make([]*outboundPacketConn, 0, len(network.connections))
		for _, connection := range network.connections {
			connections = append(connections, connection)
		}
		inbound := make([]PacketConn, 0, len(network.inbound))
		for connection := range network.inbound {
			inbound = append(inbound, connection)
		}
		network.mu.Unlock()
		for _, connection := range connections {
			connection.mu.Lock()
			if connection.conn != nil {
				recordCloseError(connection.conn.Close())
				connection.conn = nil
			}
			connection.mu.Unlock()
		}
		for _, connection := range inbound {
			recordCloseError(connection.Close())
		}
		network.wg.Wait()
	})
	return errors.Join(closeErrors...)
}
