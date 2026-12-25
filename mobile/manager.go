package mobile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/hongzio/tailchase/internal/app"
	"github.com/tailscale/tailcat"
)

// Manager owns the app store and its service supervisor.
type Manager struct {
	store  app.Store
	mu     sync.Mutex
	daemon *supervisor
}

// OpenManager opens app-private state and migrates the single-forward preview once.
func OpenManager(dir, legacyKey, legacyAddress string, local, remote int) (*Manager, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if runtime.GOOS == "android" {
		home := filepath.Join(dir, "shell")
		if err := os.MkdirAll(home, 0700); err != nil {
			return nil, err
		}
		if err := os.Setenv("HOME", home); err != nil {
			return nil, err
		}
	}
	m := &Manager{store: app.Store{Dir: dir, NativeDir: filepath.Join(dir, "native-keys")}}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); errors.Is(err, os.ErrNotExist) {
		if err := m.migrate(legacyKey, legacyAddress, local, remote); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) migrate(legacyKey, address string, local, remote int) error {
	if _, err := os.Stat(legacyKey); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	node, err := loadClientKey(legacyKey)
	if err != nil {
		return err
	}
	data, err := json.Marshal(tailcat.PrivateKey{Private: node, Public: tailcat.ConnInfo{
		ServerPublic: tailcat.NodePublic{NodePublic: node.Public()},
	}})
	if err != nil {
		return err
	}
	return m.store.Update(func(c *app.Config) error {
		if len(c.Keys) != 0 || len(c.Remotes) != 0 || len(c.Services) != 0 {
			return nil
		}
		c.Keys["device"] = app.Identity{Role: "client", Public: node.Public().String(), Private: data}
		if _, err := tailcat.ParseAddr(tailcat.Addr(address)); err == nil &&
			local > 0 && local <= 65535 && remote > 0 && remote <= 65535 {
			c.Remotes["previous-server"] = app.Remote{Type: "tc", Value: address}
			c.Services["previous-forward"] = app.Service{
				Kind: "forward", Remote: "previous-server", ClientKey: "device",
				Bind: "127.0.0.1", Ports: []string{fmt.Sprintf("%d:%d", local, remote)},
			}
		}
		return nil
	})
}

func (m *Manager) Execute(argsJSON string) (string, error) {
	var args []string
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", errors.New("invalid command arguments")
	}
	return m.store.RunEmbedded(args)
}

// DeleteService removes the saved profile, which the daemon reconciles on its next poll.
func (m *Manager) DeleteService(name string) error {
	return m.store.DeleteService(name)
}

// Regions lists relay regions as a JSON array of "ID code name" labels.
func (m *Manager) Regions() (string, error) {
	labels, err := app.RegionLabels()
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(labels)
	return string(data), err
}

// GenerateKey creates a key. Region applies only to server keys; empty means auto.
func (m *Manager) GenerateKey(name, role, region string) error {
	if region != "" && role != "server" {
		return errors.New("a relay region applies only to server keys")
	}
	if role == "ssh" {
		return m.store.GenerateSSHKey(name)
	}
	private := tailcat.NewPrivateKey()
	if role == "server" {
		private.Public.RegionID = -1
	} else {
		private.Public.PresharedKey = tailcat.PresharedKey{}
	}
	data, err := json.Marshal(private)
	if err != nil {
		return err
	}
	if region != "" {
		if data, err = app.ApplyRegion(data, region); err != nil {
			return err
		}
	}
	return m.ImportKey(name, role, data)
}

func (m *Manager) ImportKey(name, role string, data []byte) error {
	var private tailcat.PrivateKey
	if len(data) > 1<<20 || json.Unmarshal(data, &private) != nil || private.Private.IsZero() {
		return errors.New("invalid Tailcat private key file")
	}
	server := private.Public.RegionID != 0 || len(private.Public.Region) != 0
	if role != "client" && role != "server" || server != (role == "server") {
		return errors.New("key file does not match the selected client or server role")
	}
	public := private.Private.Public()
	if public != private.Public.ServerPublic.NodePublic {
		return errors.New("public and private key do not match")
	}
	return m.store.AddEmbeddedKey(name, app.Identity{Role: role, Public: public.String(), Private: data})
}

func (m *Manager) ExportAliases(password, confirmation string) ([]byte, error) {
	return m.store.ExportEmbeddedAliases(password, confirmation)
}

func (m *Manager) ImportAliases(data []byte, password string, dryRun bool) (string, error) {
	summary, err := m.store.ImportEmbeddedAliases(data, password, dryRun)
	return summary.String(), err
}

func (m *Manager) Snapshot() (string, error) {
	c, err := m.store.Load()
	if err != nil {
		return "", err
	}
	for name, k := range c.Keys {
		k.Private = nil
		c.Keys[name] = k
	}
	m.mu.Lock()
	daemon := m.daemon
	m.mu.Unlock()
	state := struct {
		app.Config
		Running bool                     `json:"running"`
		Runtime map[string]serviceStatus `json:"runtime"`
	}{
		Config: c, Running: daemon != nil, Runtime: map[string]serviceStatus{},
	}
	if daemon != nil {
		state.Runtime = daemon.snapshot()
	}
	data, err := json.Marshal(state)
	return string(data), err
}
