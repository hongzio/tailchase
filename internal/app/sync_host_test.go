package app

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestSyncQRFitsTerminal(t *testing.T) {
	ticket := SyncTicket{Port: 65535, Secret: make([]byte, syncSecretBytes), Address: "tc" + strings.Repeat("A", 151)}
	lines, err := syncQRLines(ticket.String())
	if err != nil {
		t.Fatal(err)
	}
	width := len([]rune(lines[0]))
	for _, line := range lines {
		if len([]rune(line)) != width {
			t.Fatal("ragged QR lines")
		}
	}
	// Version 8-9 at low error correction with a two-module quiet zone.
	if width > 57 || len(lines) > 29 {
		t.Fatalf("QR is %d × %d", width, len(lines))
	}
}

// driveSync runs cmd, feeding every resulting message to the model, and
// returns the command the last sync message produced.
func driveSync(t *testing.T, m tuiModel, cmd tea.Cmd) (tuiModel, tea.Cmd) {
	t.Helper()
	var msgs []tea.Msg
	var run func(tea.Cmd)
	run = func(c tea.Cmd) {
		if c == nil {
			return
		}
		switch msg := c().(type) {
		case tea.BatchMsg:
			for _, sub := range msg {
				run(sub)
			}
		case nil:
		default:
			msgs = append(msgs, msg)
		}
	}
	run(cmd)
	var next tea.Cmd
	for _, msg := range msgs {
		model, c := m.Update(msg)
		m = model.(tuiModel)
		switch msg.(type) {
		case uiSyncStarted, uiSyncEvent, uiCommandDone:
			next = c
		}
	}
	return m, next
}

func TestTUISyncHostsSession(t *testing.T) {
	mac := Store{Dir: t.TempDir()}
	if err := mac.Update(func(c *Config) error { c.Remotes["home"] = Remote{Type: aliasTC, Value: "tc-home"}; return nil }); err != nil {
		t.Fatal(err)
	}
	phone := syncTestStore(t, "s25", map[string]string{"cafe": "tc-cafe"})
	c, _ := mac.Load()
	m := newTUI(mac, c)
	m.width, m.height = 120, 30
	tickets := make(chan SyncTicket, 1)
	m.startSync = func() (*SyncHost, error) {
		h, ticket := startTestSyncHost(t, mac)
		tickets <- ticket
		return h, nil
	}

	// Without a device name, sync asks for one first.
	m = openUIOperation(t, m, "sync")
	if m.form.next != "sync" || m.sync != nil {
		t.Fatal("device name was not requested first")
	}
	setField(t, m.form, "name", "mac")
	next, cmd := m.submitForm()
	m, cmd = driveSync(t, next.(tuiModel), cmd)
	m, cmd = driveSync(t, m, cmd)
	if m.sync == nil || m.sync.state != "waiting" {
		t.Fatalf("sync did not start: %+v", m.sync)
	}
	view := m.View().Content
	if !strings.Contains(view, "Menu → Sync with QR") || strings.Count(view, "\n")+1 > m.height {
		t.Fatalf("QR screen does not fit:\n%s", view)
	}
	small := m
	small.width, small.height = 50, 16
	if view := small.View().Content; !strings.Contains(view, "tcsync1:") || strings.Contains(view, "Menu → Sync with QR") {
		t.Fatalf("small terminal did not fall back to the code:\n%s", view)
	}

	j, err := joinTestSync(t, phone, <-tickets)
	if err != nil {
		t.Fatal(err)
	}
	m, cmd = driveSync(t, m, cmd)
	if m.sync.state != "connected" || !strings.Contains(m.View().Content, "Connected to s25") {
		t.Fatal("connection not shown", m.sync.state)
	}
	result := make(chan error, 1)
	go func() { _, err := j.Apply(nil); result <- err }()
	m, cmd = driveSync(t, m, cmd)
	if m.sync.state != "proposal" || !strings.Contains(m.View().Content, "add cafe") {
		t.Fatalf("proposal not shown:\n%s", m.View().Content)
	}
	m, _ = press(m, 'y')
	m, cmd = driveSync(t, m, cmd)
	m, cmd = driveSync(t, m, cmd)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if m.sync.state != "done" || !strings.Contains(m.View().Content, "Synced with s25") {
		t.Fatalf("completion not shown: %+v", m.sync)
	}
	if _, ok := m.config.Remotes["cafe"]; !ok {
		t.Fatal("TUI did not reload the synced aliases")
	}
	driveSync(t, m, cmd)
	m, _ = press(m, tea.KeyEnter)
	if m.sync != nil {
		t.Fatal("sync screen did not close")
	}
}

func TestTUISyncCancelClosesHost(t *testing.T) {
	m := newTUI(syncTestStore(t, "mac", nil), empty())
	m.config.DeviceName = "mac"
	var host *SyncHost
	m.startSync = func() (*SyncHost, error) { host, _ = startTestSyncHost(t, m.store); return host, nil }
	next, cmd := m.beginOperation("sync")
	m, _ = driveSync(t, next.(tuiModel), cmd)
	m, cmd = press(m, 'q')
	if m.sync != nil || cmd == nil {
		t.Fatal("q did not cancel")
	}
	cmd()
	if _, ok := <-host.Events(); ok {
		t.Fatal("host still running after cancel")
	}
}

func TestCLISyncAsksForNameAndConfirmation(t *testing.T) {
	mac := Store{Dir: t.TempDir()}
	phone := syncTestStore(t, "s25", map[string]string{"cafe": "tc-cafe"})
	tickets := make(chan SyncTicket, 1)
	start := func() (*SyncHost, error) {
		h, ticket := startTestSyncHost(t, mac)
		tickets <- ticket
		return h, nil
	}
	joined := make(chan error, 1)
	go func() {
		j, err := joinTestSync(t, phone, <-tickets)
		if err == nil {
			_, err = j.Apply(nil)
		}
		joined <- err
	}()
	var out strings.Builder
	if err := mac.syncCommandWith(strings.NewReader("studio\ny\n"), &out, start); err != nil {
		t.Fatal(err, out.String())
	}
	if err := <-joined; err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Name this device", "add cafe (tc tc-cafe)", "Apply them? [y/N]", "Synced with s25"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
	if c, _ := mac.Load(); c.DeviceName != "studio" || c.Remotes["cafe"].Value != "tc-cafe" {
		t.Fatalf("CLI sync result: %+v", c)
	}
}
