package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hongzio/tailchase/internal/app"
	"github.com/tailscale/tailcat"
)

const syncDialTimeout = 45 * time.Second

// SyncSession is a sync with a desktop that showed a QR code. Plan and Apply
// take conflict choices as a JSON object from conflict ID to option ID.
type SyncSession struct {
	join   *app.SyncJoin
	client *tailcat.Client
}

// StartSync connects with an ephemeral Tailcat identity to the host named by
// a scanned or pasted sync code and receives its address book.
func (m *Manager) StartSync(code string) (*SyncSession, error) {
	ticket, err := app.ParseSyncTicket(code)
	if err != nil {
		return nil, err
	}
	client, err := endpointClient(app.EmbeddedEndpoint{Address: ticket.Address})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), syncDialTimeout)
	defer cancel()
	conn, err := client.DialTCPPort(ctx, ticket.Port)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("cannot reach the other device; check that its QR code is still shown: %w", err)
	}
	join, err := m.store.JoinSync(conn, ticket, m.serveAddresses())
	if err != nil {
		conn.Close()
		client.Close()
		return nil, err
	}
	return &SyncSession{join: join, client: client}, nil
}

// serveAddresses reports the running serve services' live addresses.
func (m *Manager) serveAddresses() map[string]string {
	m.mu.Lock()
	daemon := m.daemon
	m.mu.Unlock()
	out := map[string]string{}
	if daemon == nil {
		return out
	}
	for name, status := range daemon.snapshot() {
		if status.State == "running" && status.Address != "" {
			out[name] = status.Address
		}
	}
	return out
}

func syncChoices(choicesJSON string) (map[string]string, error) {
	choices := map[string]string{}
	if choicesJSON == "" {
		return choices, nil
	}
	if err := json.Unmarshal([]byte(choicesJSON), &choices); err != nil {
		return nil, errors.New("invalid conflict choices")
	}
	return choices, nil
}

// Plan returns the merge as JSON: the changes for each device, conflicts
// with their options, notes, and how many conflicts lack a valid choice.
func (s *SyncSession) Plan(choicesJSON string) (string, error) {
	choices, err := syncChoices(choicesJSON)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(s.join.Plan(choices))
	return string(data), err
}

// Apply sends the desktop its changes, waits for the user there to accept,
// then applies this device's changes. It returns a summary of both.
func (s *SyncSession) Apply(choicesJSON string) (string, error) {
	choices, err := syncChoices(choicesJSON)
	if err != nil {
		return "", err
	}
	return s.join.Apply(choices)
}

// Cancel tells the desktop nothing will change and closes the session.
func (s *SyncSession) Cancel() {
	s.join.Cancel()
	s.client.Close()
}

func (s *SyncSession) Close() {
	s.join.Close()
	s.client.Close()
}
