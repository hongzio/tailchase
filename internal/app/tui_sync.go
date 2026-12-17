package app

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Scanners need dark modules on a light background whatever the theme.
var uiQR = lipgloss.NewStyle().Foreground(lipgloss.Color("#000000")).Background(lipgloss.Color("#FFFFFF"))

type uiSync struct {
	host    *SyncHost
	state   string
	device  string
	changes []string
	offset  int
	message string
	qr      []string
}

type uiSyncStarted struct {
	host *SyncHost
	err  error
}

type uiSyncEvent struct {
	host  *SyncHost
	event SyncEvent
	ok    bool
}

func waitSyncEvent(h *SyncHost) tea.Cmd {
	return func() tea.Msg {
		e, ok := <-h.Events()
		return uiSyncEvent{h, e, ok}
	}
}

func (m tuiModel) openSync() (tea.Model, tea.Cmd) {
	m.sync = &uiSync{state: "starting"}
	start := m.startSync
	if start == nil {
		start = m.store.StartSyncHost
	}
	return m, func() tea.Msg {
		h, err := start()
		return uiSyncStarted{h, err}
	}
}

func (m tuiModel) syncStarted(msg uiSyncStarted) (tea.Model, tea.Cmd) {
	if m.sync == nil || m.sync.state != "starting" {
		if msg.host != nil {
			go msg.host.Close()
		}
		return m, nil
	}
	if msg.err != nil {
		m.sync.state, m.sync.message = "failed", msg.err.Error()
		return m, nil
	}
	m.sync.host = msg.host
	m.sync.state = "waiting"
	m.sync.qr, _ = syncQRLines(msg.host.Ticket)
	return m, waitSyncEvent(msg.host)
}

func (m tuiModel) syncEvent(msg uiSyncEvent) (tea.Model, tea.Cmd) {
	if m.sync == nil || m.sync.host != msg.host || !msg.ok {
		return m, nil
	}
	e := msg.event
	if e.Device != "" {
		m.sync.device = e.Device
	}
	switch e.Kind {
	case SyncConnected:
		m.sync.state = "connected"
	case SyncProposal:
		m.sync.state, m.sync.changes, m.sync.offset = "proposal", e.Changes, 0
	case SyncApplied:
		m.sync.state, m.sync.message = "applied", e.Message
		return m, tea.Batch(m.load(), waitSyncEvent(msg.host))
	case SyncFinished:
		m.sync.state, m.sync.message = "done", e.Message
		return m, tea.Batch(m.load(), waitSyncEvent(msg.host))
	case SyncFailed:
		m.sync.state, m.sync.message = "failed", e.Err.Error()
		return m, tea.Batch(m.load(), waitSyncEvent(msg.host))
	}
	return m, waitSyncEvent(msg.host)
}

func (m tuiModel) updateSync(key string) (tea.Model, tea.Cmd) {
	s := m.sync
	switch s.state {
	case "proposal":
		switch key {
		case "y":
			s.state = "applying"
			s.host.Decide(true)
		case "n":
			s.state = "applying"
			s.host.Decide(false)
		case "j", "down":
			s.offset = min(s.offset+1, max(0, len(s.changes)-1))
		case "k", "up":
			s.offset = max(0, s.offset-1)
		}
		return m, nil
	case "done", "failed":
		if key == "q" || key == "esc" || key == "enter" {
			m.sync = nil
			return m, m.load()
		}
		return m, nil
	}
	if key == "q" || key == "esc" {
		h := s.host
		m.sync = nil
		m.feedback(nil, "Sync cancelled")
		return m, func() tea.Msg {
			if h != nil {
				h.Close()
			}
			return nil
		}
	}
	return m, nil
}

func (m tuiModel) syncView() string {
	s := m.sync
	title := uiAccent.Render("SYNC") + uiMuted.Render("  /  "+m.config.DeviceName)
	lines := []string{title, ""}
	switch s.state {
	case "starting":
		lines = append(lines, "Starting a temporary tailcat server…", "", uiMuted.Render("q cancel"))
	case "waiting":
		width := len([]rune(s.qr[0]))
		expires := "Expires " + s.host.Expires.Format("15:04") + " · q cancel"
		if m.width >= width && m.height >= len(s.qr)+2 {
			pad := strings.Repeat(" ", (m.width-width)/2)
			lines = []string{}
			for _, line := range s.qr {
				lines = append(lines, pad+uiQR.Render(line))
			}
			hint := "Scan in Tailchase for Android: Menu → Sync with QR"
			return strings.Join(append(lines, pad+ansi.Truncate(hint, m.width-len(pad), "…"), pad+uiMuted.Render(expires)), "\n")
		}
		lines = append(lines,
			fmt.Sprintf("Enlarge the terminal to at least %d × %d to show the QR code,", width, len(s.qr)+2),
			"or enter this code in Tailchase for Android (Menu → Enter sync code):", "")
		for code := s.host.Ticket; code != ""; {
			n := min(len(code), max(10, m.width-2))
			lines = append(lines, code[:n])
			code = code[n:]
		}
		lines = append(lines, "", uiMuted.Render(expires))
	case "connected":
		lines = append(lines, "Connected to "+s.device+".", "Resolve any conflicts on "+s.device+"; it sends the changes for this device next.", "", uiMuted.Render("q cancel"))
	case "proposal":
		lines = append(lines, s.device+" proposes these changes to this device:", "")
		room := max(1, m.height-8)
		for _, change := range s.changes[s.offset:min(len(s.changes), s.offset+room)] {
			lines = append(lines, "  "+ansi.Truncate(change, m.width-4, "…"))
		}
		if len(s.changes) > room {
			lines = append(lines, uiMuted.Render(fmt.Sprintf("  %d–%d of %d · j/k scroll", s.offset+1, min(len(s.changes), s.offset+room), len(s.changes))))
		}
		lines = append(lines, "", uiAccent.Render("y")+" apply · "+uiAccent.Render("n")+" decline · q cancel")
	case "applying":
		lines = append(lines, "Sending the decision…")
	case "applied":
		lines = append(lines, "Applied here: "+s.message+".", "Waiting for "+s.device+" to apply its changes…", "", uiMuted.Render("q stop waiting"))
	case "done":
		lines = append(lines, s.message, "", uiMuted.Render("Enter close"))
	case "failed":
		lines = append(lines, uiError.Render(s.message), "", uiMuted.Render("Enter close"))
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, m.width, "…")
	}
	return strings.Join(lines, "\n")
}
