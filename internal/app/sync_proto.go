package app

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A sync session runs over one TCP connection:
//
//	joiner → host  hello{proto, secret, device}
//	host → joiner  snapshot{snapshot}
//	joiner → host  apply{ops} or cancel
//	host → joiner  result{summary}, after the host user accepts
//	joiner → host  done{summary}
//
// Either side may send error{error} instead and close.

const (
	syncProtocol        = 1
	syncTicketPrefix    = "tcsync1:"
	syncSecretBytes     = 16
	maxSyncMessage      = 16 << 20
	syncHelloTimeout    = 15 * time.Second
	syncDecisionTimeout = 15 * time.Minute
	syncFinishTimeout   = time.Minute
)

// syncTicketLifetime bounds how long a shown code accepts a connection.
var syncTicketLifetime = 3 * time.Minute

// SyncTicket is what the QR code carries: the port of the host's temporary
// tailcat server, a one-time secret, and the server's TC address.
type SyncTicket struct {
	Port    uint16
	Secret  []byte
	Address string
}

func (t SyncTicket) String() string {
	return syncTicketPrefix + strconv.Itoa(int(t.Port)) + ":" + base64.RawURLEncoding.EncodeToString(t.Secret) + ":" + t.Address
}

func ParseSyncTicket(text string) (SyncTicket, error) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), syncTicketPrefix)
	parts := strings.SplitN(rest, ":", 3)
	if !ok || len(parts) != 3 {
		return SyncTicket{}, errors.New("not a Tailchase sync code")
	}
	port, err := strconv.ParseUint(parts[0], 10, 16)
	if err != nil || port == 0 {
		return SyncTicket{}, errors.New("invalid port in sync code")
	}
	secret, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(secret) != syncSecretBytes {
		return SyncTicket{}, errors.New("invalid secret in sync code")
	}
	if validateAlias(Remote{Type: aliasTC, Value: parts[2]}) != nil {
		return SyncTicket{}, errors.New("invalid TC address in sync code")
	}
	return SyncTicket{Port: uint16(port), Secret: secret, Address: parts[2]}, nil
}

type syncMessage struct {
	Type     string        `json:"type"`
	Proto    int           `json:"proto,omitempty"`
	Secret   []byte        `json:"secret,omitempty"`
	Device   string        `json:"device,omitempty"`
	Snapshot *SyncSnapshot `json:"snapshot,omitempty"`
	Ops      []SyncOp      `json:"ops,omitempty"`
	Error    string        `json:"error,omitempty"`
	Summary  string        `json:"summary,omitempty"`
}

func writeSyncMessage(w io.Writer, m syncMessage) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(data) > maxSyncMessage {
		return errors.New("sync message is too large")
	}
	frame := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(data)), uint32(len(data)))
	_, err = w.Write(append(frame, data...))
	return err
}

func readSyncMessage(r io.Reader) (syncMessage, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return syncMessage{}, err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n > maxSyncMessage {
		return syncMessage{}, errors.New("sync message is too large")
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return syncMessage{}, err
	}
	var m syncMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return syncMessage{}, errors.New("invalid sync message")
	}
	return m, nil
}

// expectSyncMessage reads the next message, turning a peer's error report
// into an error attributed to the peer.
func expectSyncMessage(conn net.Conn, peer string, timeout time.Duration, types ...string) (syncMessage, error) {
	conn.SetDeadline(time.Now().Add(timeout))
	m, err := readSyncMessage(conn)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
			return m, fmt.Errorf("%s disconnected", peer)
		}
		var timeoutErr net.Error
		if errors.As(err, &timeoutErr) && timeoutErr.Timeout() {
			return m, fmt.Errorf("%s did not respond in time", peer)
		}
		return m, err
	}
	if m.Type == "error" {
		return m, fmt.Errorf("%s: %s", peer, m.Error)
	}
	for _, t := range types {
		if m.Type == t {
			return m, nil
		}
	}
	return m, fmt.Errorf("unexpected sync message %q from %s", m.Type, peer)
}

func sendSyncError(conn net.Conn, err error) {
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = writeSyncMessage(conn, syncMessage{Type: "error", Error: err.Error()})
}

// sendSyncBye acknowledges the joiner's final message so it can close at once.
func sendSyncBye(conn net.Conn) {
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = writeSyncMessage(conn, syncMessage{Type: "bye"})
}

const (
	SyncConnected = "connected"
	SyncProposal  = "proposal"
	SyncApplied   = "applied"
	SyncFinished  = "finished"
	SyncFailed    = "failed"
)

// SyncEvent reports host progress. A proposal waits for Decide; finished and
// failed events end the session.
type SyncEvent struct {
	Kind    string
	Device  string
	Changes []string
	Message string
	Err     error
}

type SyncHost struct {
	Ticket  string
	Expires time.Time

	store     Store
	ln        net.Listener
	secret    []byte
	addresses func() map[string]string
	cleanup   func()
	events    chan SyncEvent
	decision  chan bool
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
}

var errSyncSecret = errors.New("invalid sync secret")

// newSyncHost serves one session on ln. addresses reports live serve
// addresses by service name; cleanup releases the transport after the session.
func newSyncHost(s Store, ln net.Listener, ticket SyncTicket, addresses func() map[string]string, cleanup func()) *SyncHost {
	ctx, cancel := context.WithCancel(context.Background())
	h := &SyncHost{
		Ticket: ticket.String(), Expires: time.Now().Add(syncTicketLifetime),
		store: s, ln: ln, secret: ticket.Secret, addresses: addresses, cleanup: cleanup,
		events: make(chan SyncEvent, 8), decision: make(chan bool, 1),
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
	}
	go h.run()
	return h
}

// Events closes after the session ends.
func (h *SyncHost) Events() <-chan SyncEvent { return h.events }

// Decide answers a proposal: accept applies the peer's changes here.
func (h *SyncHost) Decide(accept bool) {
	select {
	case h.decision <- accept:
	default:
	}
}

// Close aborts the session and waits for the transport to be released.
func (h *SyncHost) Close() {
	h.closeOnce.Do(h.cancel)
	<-h.done
}

func (h *SyncHost) emit(e SyncEvent) {
	select {
	case h.events <- e:
	case <-h.ctx.Done():
	}
}

func (h *SyncHost) run() {
	defer close(h.done)
	defer close(h.events)
	defer func() {
		if h.cleanup != nil {
			h.cleanup()
		}
	}()
	defer h.ln.Close()
	if err := h.serve(); err != nil && h.ctx.Err() == nil {
		h.emit(SyncEvent{Kind: SyncFailed, Err: err})
	}
}

func (h *SyncHost) serve() error {
	var expired atomic.Bool
	timer := time.AfterFunc(time.Until(h.Expires), func() { expired.Store(true); h.ln.Close() })
	defer timer.Stop()
	stop := context.AfterFunc(h.ctx, func() { h.ln.Close() })
	defer stop()
	for {
		conn, err := h.ln.Accept()
		if err != nil {
			if expired.Load() {
				return errors.New("the sync code expired; start a new sync")
			}
			return err
		}
		hello, err := h.hello(conn)
		if errors.Is(err, errSyncSecret) {
			// Ignore stray connections; only the ticket holder may proceed.
			conn.Close()
			continue
		}
		timer.Stop()
		// The ticket is single-use.
		h.ln.Close()
		return h.session(conn, hello, err)
	}
}

func (h *SyncHost) hello(conn net.Conn) (syncMessage, error) {
	m, err := expectSyncMessage(conn, "peer", syncHelloTimeout, "hello")
	if err != nil || subtle.ConstantTimeCompare(m.Secret, h.secret) != 1 {
		return m, errSyncSecret
	}
	if m.Proto != syncProtocol {
		return m, errors.New("the devices run incompatible Tailchase versions; update both")
	}
	if !validDeviceName.MatchString(m.Device) {
		return m, errors.New("peer sent an invalid device name")
	}
	return m, nil
}

func (h *SyncHost) session(conn net.Conn, hello syncMessage, helloErr error) error {
	defer conn.Close()
	stop := context.AfterFunc(h.ctx, func() { conn.Close() })
	defer stop()
	fail := func(err error) error {
		sendSyncError(conn, err)
		return err
	}
	if helloErr != nil {
		return fail(helloErr)
	}
	peer := hello.Device
	h.emit(SyncEvent{Kind: SyncConnected, Device: peer})
	c, err := h.store.Load()
	if err != nil {
		return fail(err)
	}
	snap, err := syncSnapshot(c, RunningServeAddresses(c, h.addresses()))
	if err != nil {
		return fail(err)
	}
	if snap.Device == peer {
		return fail(fmt.Errorf("both devices are named %s; rename one before syncing", peer))
	}
	conn.SetWriteDeadline(time.Now().Add(syncHelloTimeout))
	if err := writeSyncMessage(conn, syncMessage{Type: "snapshot", Snapshot: &snap}); err != nil {
		return err
	}
	m, err := expectSyncMessage(conn, peer, syncDecisionTimeout, "apply", "cancel")
	if err != nil {
		return err
	}
	if m.Type == "cancel" {
		sendSyncBye(conn)
		h.emit(SyncEvent{Kind: SyncFinished, Device: peer, Message: "Sync was cancelled on " + peer + "."})
		return nil
	}
	if len(m.Ops) > maxSyncOps {
		return fail(errors.New("too many sync changes"))
	}
	if len(m.Ops) > 0 {
		changes := []string{}
		for _, op := range orderSyncOps(m.Ops) {
			changes = append(changes, DescribeSyncOp(op))
		}
		h.emit(SyncEvent{Kind: SyncProposal, Device: peer, Changes: changes})
		// The joiner sends nothing until the result, so anything it sends
		// while the user decides is a cancellation or a disconnect.
		left := make(chan error, 1)
		conn.SetReadDeadline(time.Time{})
		go func() {
			m, err := readSyncMessage(conn)
			if err == nil && m.Type != "cancel" {
				err = fmt.Errorf("unexpected sync message %q from %s", m.Type, peer)
			}
			left <- err
		}()
		select {
		case accept := <-h.decision:
			conn.SetReadDeadline(time.Now())
			var timeout net.Error
			if err := <-left; !errors.As(err, &timeout) || !timeout.Timeout() {
				h.emit(SyncEvent{Kind: SyncFinished, Device: peer, Message: peer + " left before the decision; nothing changed here."})
				return nil
			}
			if !accept {
				sendSyncError(conn, errors.New("changes were declined on "+snap.Device))
				h.emit(SyncEvent{Kind: SyncFinished, Device: peer, Message: "Declined; nothing changed on either device."})
				return nil
			}
		case <-left:
			sendSyncBye(conn)
			h.emit(SyncEvent{Kind: SyncFinished, Device: peer, Message: "Sync was cancelled on " + peer + "; nothing changed here."})
			return nil
		case <-h.ctx.Done():
			return h.ctx.Err()
		}
	}
	if err := h.store.applySync(snap.Aliases, m.Ops); err != nil {
		return fail(err)
	}
	summary := syncSummary(m.Ops)
	conn.SetWriteDeadline(time.Now().Add(syncHelloTimeout))
	if err := writeSyncMessage(conn, syncMessage{Type: "result", Summary: summary}); err != nil {
		return err
	}
	h.emit(SyncEvent{Kind: SyncApplied, Device: peer, Message: summary})
	done, err := expectSyncMessage(conn, peer, syncFinishTimeout, "done")
	if err != nil {
		return fmt.Errorf("this device was updated (%s), but %w", summary, err)
	}
	sendSyncBye(conn)
	h.emit(SyncEvent{Kind: SyncFinished, Device: peer, Message: fmt.Sprintf("Synced with %s. This device: %s. %s: %s.", peer, summary, peer, done.Summary)})
	return nil
}

// SyncJoin is the scanning side of a session. It plans the merge, so the user
// resolves conflicts here before either device changes.
type SyncJoin struct {
	Local SyncSnapshot
	Peer  SyncSnapshot

	store Store
	conn  net.Conn
}

// JoinSync starts a session on conn. addresses reports live serve addresses
// by service name.
func (s Store) JoinSync(conn net.Conn, ticket SyncTicket, addresses map[string]string) (*SyncJoin, error) {
	c, err := s.Load()
	if err != nil {
		return nil, err
	}
	local, err := syncSnapshot(c, RunningServeAddresses(c, addresses))
	if err != nil {
		return nil, err
	}
	conn.SetWriteDeadline(time.Now().Add(syncHelloTimeout))
	if err := writeSyncMessage(conn, syncMessage{Type: "hello", Proto: syncProtocol, Secret: ticket.Secret, Device: local.Device}); err != nil {
		return nil, err
	}
	m, err := expectSyncMessage(conn, "the other device", syncHelloTimeout, "snapshot")
	if err != nil {
		return nil, err
	}
	if m.Snapshot == nil {
		return nil, errors.New("the other device sent no address book")
	}
	if err := validateSyncSnapshot(*m.Snapshot); err != nil {
		return nil, err
	}
	return &SyncJoin{Local: local, Peer: *m.Snapshot, store: s, conn: conn}, nil
}

func (j *SyncJoin) Plan(choices map[string]string) SyncPlan {
	return PlanSync(j.Local, j.Peer, choices)
}

// Apply checks this device's changes, waits for the host to accept and apply
// its own, then applies them here.
func (j *SyncJoin) Apply(choices map[string]string) (string, error) {
	plan := j.Plan(choices)
	if plan.Unresolved > 0 {
		return "", errors.New("choose how to resolve every conflict")
	}
	// Reject locally first, so the host never applies half of a failing plan.
	c, err := j.store.Load()
	if err != nil {
		return "", err
	}
	got, _ := json.Marshal(syncAliases(c))
	want, _ := json.Marshal(j.Local.Aliases)
	if string(got) != string(want) {
		return "", errSyncChanged
	}
	if err := applySyncOps(&c, plan.Local); err != nil {
		return "", err
	}
	if err := c.Validate(); err != nil {
		return "", err
	}
	j.conn.SetWriteDeadline(time.Now().Add(syncHelloTimeout))
	if err := writeSyncMessage(j.conn, syncMessage{Type: "apply", Ops: plan.Peer}); err != nil {
		return "", err
	}
	result, err := expectSyncMessage(j.conn, j.Peer.Device, syncDecisionTimeout, "result")
	if err != nil {
		return "", err
	}
	if err := j.store.applySync(j.Local.Aliases, plan.Local); err != nil {
		sendSyncError(j.conn, err)
		return "", fmt.Errorf("%s was updated (%s), but this device was not: %w", j.Peer.Device, result.Summary, err)
	}
	summary := syncSummary(plan.Local)
	j.conn.SetWriteDeadline(time.Now().Add(syncHelloTimeout))
	if writeSyncMessage(j.conn, syncMessage{Type: "done", Summary: summary}) == nil {
		j.awaitBye()
	}
	return fmt.Sprintf("This device: %s. %s: %s.", summary, j.Peer.Device, result.Summary), nil
}

// awaitBye waits briefly for the host to acknowledge a final message, or to
// close the connection. Closing first can drop the message: a userspace
// tunnel torn down right after a write may never transmit it. Over a tunnel
// the host's close can take seconds to arrive, so the host acknowledges.
func (j *SyncJoin) awaitBye() {
	j.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _ = readSyncMessage(j.conn)
}

// Cancel tells the host nothing will change and ends the session.
func (j *SyncJoin) Cancel() {
	j.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if writeSyncMessage(j.conn, syncMessage{Type: "cancel"}) == nil {
		j.awaitBye()
	}
	j.conn.Close()
}

func (j *SyncJoin) Close() error { return j.conn.Close() }
