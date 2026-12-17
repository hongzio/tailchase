package app

import (
	"bytes"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func syncTestStore(t *testing.T, device string, aliases map[string]string) Store {
	t.Helper()
	s := Store{Dir: t.TempDir()}
	if err := s.SetDeviceName(device); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) error {
		for name, value := range aliases {
			c.Remotes[name] = Remote{Type: aliasTC, Value: value}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func startTestSyncHost(t *testing.T, s Store) (*SyncHost, SyncTicket) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ticket := SyncTicket{Port: uint16(ln.Addr().(*net.TCPAddr).Port), Secret: []byte("0123456789abcdef"), Address: "tc-test-host"}
	cleaned := make(chan struct{})
	h := newSyncHost(s, ln, ticket, func() map[string]string { return nil }, func() { close(cleaned) })
	t.Cleanup(func() {
		h.Close()
		select {
		case <-cleaned:
		default:
			t.Error("transport was not cleaned up")
		}
	})
	return h, ticket
}

func joinTestSync(t *testing.T, s Store, ticket SyncTicket) (*SyncJoin, error) {
	t.Helper()
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(ticket.Port))))
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.JoinSync(conn, ticket, nil)
	if err != nil {
		conn.Close()
	}
	return j, err
}

func nextSyncEvent(t *testing.T, h *SyncHost, kind string) SyncEvent {
	t.Helper()
	select {
	case e, ok := <-h.Events():
		if !ok {
			t.Fatalf("events closed while waiting for %s", kind)
		}
		if e.Kind != kind {
			t.Fatalf("event %s (%v %s), want %s", e.Kind, e.Err, e.Message, kind)
		}
		return e
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", kind)
	}
	return SyncEvent{}
}

func aliasValues(t *testing.T, s Store) map[string]string {
	t.Helper()
	c, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for n, r := range c.Remotes {
		out[n] = r.Value
	}
	return out
}

func TestSyncTicketRoundTrip(t *testing.T) {
	ticket := SyncTicket{Port: 4242, Secret: []byte("0123456789abcdef"), Address: "tcAbc_-123"}
	got, err := ParseSyncTicket(" " + ticket.String() + "\n")
	if err != nil || got.Port != 4242 || string(got.Secret) != "0123456789abcdef" || got.Address != "tcAbc_-123" {
		t.Fatalf("round trip %+v, %v", got, err)
	}
	for _, bad := range []string{
		"", "tc-address", "tcsync1:", "tcsync1:0:MDEyMzQ1Njc4OWFiY2RlZg:tcx",
		"tcsync1:70000:MDEyMzQ1Njc4OWFiY2RlZg:tcx", "tcsync1:80:short:tcx",
		"tcsync1:80:MDEyMzQ1Njc4OWFiY2RlZg:notc", "tcsync2:80:MDEyMzQ1Njc4OWFiY2RlZg:tcx",
	} {
		if _, err := ParseSyncTicket(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSyncSessionUpdatesBothDevices(t *testing.T) {
	mac := syncTestStore(t, "mac", map[string]string{"home": "tc-home", "office": "tc-office-mac"})
	phone := syncTestStore(t, "s25", map[string]string{"cafe": "tc-cafe", "office": "tc-office-phone"})
	h, ticket := startTestSyncHost(t, mac)
	j, err := joinTestSync(t, phone, ticket)
	if err != nil {
		t.Fatal(err)
	}
	if e := nextSyncEvent(t, h, SyncConnected); e.Device != "s25" {
		t.Fatal("connected device", e.Device)
	}
	plan := j.Plan(nil)
	if plan.Unresolved != 1 || plan.PeerDevice != "mac" {
		t.Fatalf("plan %+v", plan)
	}
	if _, err := j.Apply(nil); err == nil {
		t.Fatal("applied with an unresolved conflict")
	}
	result := make(chan error, 1)
	var summary string
	go func() {
		var err error
		summary, err = j.Apply(map[string]string{"name:office": "both"})
		result <- err
	}()
	proposal := nextSyncEvent(t, h, SyncProposal)
	if strings.Join(proposal.Changes, "\n") != "add office-s25 (tc tc-office-phone)\nadd cafe (tc tc-cafe)" {
		t.Fatalf("proposal %q", proposal.Changes)
	}
	h.Decide(true)
	nextSyncEvent(t, h, SyncApplied)
	finished := nextSyncEvent(t, h, SyncFinished)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(finished.Message, "s25") || !strings.Contains(summary, "mac: 2 added") {
		t.Fatalf("messages %q / %q", finished.Message, summary)
	}
	want := map[string]string{"home": "tc-home", "cafe": "tc-cafe", "office": "tc-office-mac", "office-s25": "tc-office-phone"}
	for _, s := range []Store{mac, phone} {
		if got := aliasValues(t, s); len(got) != len(want) || got["office"] != want["office"] || got["office-s25"] != want["office-s25"] || got["cafe"] != want["cafe"] || got["home"] != want["home"] {
			t.Fatalf("%s address book %v", s.Dir, got)
		}
	}
	if _, ok := <-h.Events(); ok {
		t.Fatal("events continued after the session finished")
	}
}

func TestSyncHostIgnoresWrongSecret(t *testing.T) {
	mac := syncTestStore(t, "mac", map[string]string{"home": "tc-home"})
	phone := syncTestStore(t, "s25", nil)
	h, ticket := startTestSyncHost(t, mac)
	wrong := ticket
	wrong.Secret = []byte("fedcba9876543210")
	if _, err := joinTestSync(t, phone, wrong); err == nil {
		t.Fatal("wrong secret joined")
	}
	j, err := joinTestSync(t, phone, ticket)
	if err != nil {
		t.Fatal(err)
	}
	nextSyncEvent(t, h, SyncConnected)
	// No changes for the host: it finishes without asking.
	if _, err := j.Apply(nil); err != nil {
		t.Fatal(err)
	}
	nextSyncEvent(t, h, SyncApplied)
	nextSyncEvent(t, h, SyncFinished)
	if aliasValues(t, phone)["home"] != "tc-home" {
		t.Fatal("joiner did not receive aliases")
	}
}

func TestSyncDeclineAndCancelChangeNothing(t *testing.T) {
	for _, decline := range []bool{true, false} {
		mac := syncTestStore(t, "mac", map[string]string{"home": "tc-home"})
		phone := syncTestStore(t, "s25", map[string]string{"cafe": "tc-cafe"})
		h, ticket := startTestSyncHost(t, mac)
		j, err := joinTestSync(t, phone, ticket)
		if err != nil {
			t.Fatal(err)
		}
		nextSyncEvent(t, h, SyncConnected)
		if decline {
			result := make(chan error, 1)
			go func() { _, err := j.Apply(nil); result <- err }()
			nextSyncEvent(t, h, SyncProposal)
			h.Decide(false)
			if err := <-result; err == nil || !strings.Contains(err.Error(), "declined") {
				t.Fatal("decline not reported:", err)
			}
		} else {
			j.Cancel()
		}
		if e := nextSyncEvent(t, h, SyncFinished); !strings.Contains(e.Message, map[bool]string{true: "Declined", false: "cancelled"}[decline]) {
			t.Fatal("finish message", e.Message)
		}
		if len(aliasValues(t, mac)) != 1 || len(aliasValues(t, phone)) != 1 {
			t.Fatal("aliases changed")
		}
	}
}

func TestSyncRejectsHostChangesDuringSession(t *testing.T) {
	mac := syncTestStore(t, "mac", nil)
	phone := syncTestStore(t, "s25", map[string]string{"cafe": "tc-cafe"})
	h, ticket := startTestSyncHost(t, mac)
	j, err := joinTestSync(t, phone, ticket)
	if err != nil {
		t.Fatal(err)
	}
	nextSyncEvent(t, h, SyncConnected)
	result := make(chan error, 1)
	go func() { _, err := j.Apply(nil); result <- err }()
	nextSyncEvent(t, h, SyncProposal)
	if err := mac.Update(func(c *Config) error { c.Remotes["late"] = Remote{Type: aliasTC, Value: "tc-late"}; return nil }); err != nil {
		t.Fatal(err)
	}
	h.Decide(true)
	if e := nextSyncEvent(t, h, SyncFailed); e.Err != errSyncChanged {
		t.Fatal("host error", e.Err)
	}
	if err := <-result; err == nil || !strings.Contains(err.Error(), "changed during sync") {
		t.Fatal("joiner error", err)
	}
	if len(aliasValues(t, phone)) != 1 || len(aliasValues(t, mac)) != 1 {
		t.Fatal("a device applied a stale plan")
	}
}

func TestSyncRejectsSameDeviceNames(t *testing.T) {
	mac := syncTestStore(t, "same", nil)
	phone := syncTestStore(t, "same", nil)
	h, ticket := startTestSyncHost(t, mac)
	if _, err := joinTestSync(t, phone, ticket); err == nil || !strings.Contains(err.Error(), "both devices are named same") {
		t.Fatal("same names accepted:", err)
	}
	nextSyncEvent(t, h, SyncConnected)
	nextSyncEvent(t, h, SyncFailed)
}

func TestSyncTicketExpires(t *testing.T) {
	old := syncTicketLifetime
	syncTicketLifetime = 50 * time.Millisecond
	t.Cleanup(func() { syncTicketLifetime = old })
	h, _ := startTestSyncHost(t, syncTestStore(t, "mac", nil))
	if e := nextSyncEvent(t, h, SyncFailed); !strings.Contains(e.Err.Error(), "expired") {
		t.Fatal(e.Err)
	}
}

func TestSyncJoinerCancelWhileHostDecides(t *testing.T) {
	mac := syncTestStore(t, "mac", map[string]string{"home": "tc-home"})
	phone := syncTestStore(t, "s25", map[string]string{"cafe": "tc-cafe"})
	h, ticket := startTestSyncHost(t, mac)
	j, err := joinTestSync(t, phone, ticket)
	if err != nil {
		t.Fatal(err)
	}
	nextSyncEvent(t, h, SyncConnected)
	result := make(chan error, 1)
	go func() { _, err := j.Apply(nil); result <- err }()
	nextSyncEvent(t, h, SyncProposal)
	j.Cancel()
	if e := nextSyncEvent(t, h, SyncFinished); !strings.Contains(e.Message, "cancelled on s25") {
		t.Fatal(e.Message)
	}
	h.Decide(true)
	if err := <-result; err == nil {
		t.Fatal("cancelled apply reported success")
	}
	if len(aliasValues(t, mac)) != 1 || len(aliasValues(t, phone)) != 1 {
		t.Fatal("a cancelled sync changed aliases")
	}
}

// recordingConn keeps every byte the joiner reads.
type recordingConn struct {
	net.Conn
	mu   sync.Mutex
	read bytes.Buffer
}

func (c *recordingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.mu.Lock()
	c.read.Write(p[:n])
	c.mu.Unlock()
	return n, err
}

func (c *recordingConn) lastMessage(t *testing.T) string {
	t.Helper()
	c.mu.Lock()
	r := bytes.NewReader(c.read.Bytes())
	c.mu.Unlock()
	last := ""
	for {
		m, err := readSyncMessage(r)
		if err != nil {
			return last
		}
		last = m.Type
	}
}

func TestSyncHostAcknowledgesFinalMessages(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		mac := syncTestStore(t, "mac", map[string]string{"home": "tc-home"})
		phone := syncTestStore(t, "s25", map[string]string{"home": "tc-home"})
		h, ticket := startTestSyncHost(t, mac)
		raw, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(ticket.Port))))
		if err != nil {
			t.Fatal(err)
		}
		conn := &recordingConn{Conn: raw}
		j, err := phone.JoinSync(conn, ticket, nil)
		if err != nil {
			t.Fatal(err)
		}
		nextSyncEvent(t, h, SyncConnected)
		if cancel {
			j.Cancel()
		} else {
			if _, err := j.Apply(nil); err != nil {
				t.Fatal(err)
			}
			nextSyncEvent(t, h, SyncApplied)
		}
		nextSyncEvent(t, h, SyncFinished)
		if got := conn.lastMessage(t); got != "bye" {
			t.Fatalf("cancel=%v: last message from host = %q, want bye", cancel, got)
		}
		j.Close()
	}
}
