package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// RunEmbedded runs the configuration commands shared by the desktop and Android
// frontends. Commands that launch processes or read arbitrary paths are excluded.
func (s Store) RunEmbedded(args []string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("command required")
	}
	allowed := map[string][]string{
		"alias": {"add", "set", "show", "delete"}, "service": {"add", "ssh-keys"},
		"key": {"show", "delete", "save-alias", "set-region"}, "allow": nil, "enable": nil, "disable": nil,
		"device": {"name"},
	}
	subs, ok := allowed[args[0]]
	if !ok || subs != nil && (len(args) < 2 || !slices.Contains(subs, args[1])) {
		return "", errors.New("unsupported embedded command")
	}
	var out bytes.Buffer
	err := runWithStore(s, args, strings.NewReader(""), &out)
	return out.String(), err
}

// AddEmbeddedKey records a key already parsed and verified by the host.
func (s Store) AddEmbeddedKey(name string, identity Identity) error {
	return s.Update(func(c *Config) error {
		if !validName.MatchString(name) {
			return errors.New("invalid identity name")
		}
		if _, ok := c.Keys[name]; ok {
			return errors.New("identity already exists")
		}
		for n, old := range c.Keys {
			if old.Source != "tailcat" && (old.Public == identity.Public || samePrivate(identity.Private, old.Private)) {
				return fmt.Errorf("key already stored as %s", n)
			}
		}
		c.Keys[name] = identity
		return nil
	})
}

// ExportEmbeddedAliases returns the desktop bundle format for a document picker.
func (s Store) ExportEmbeddedAliases(password, confirmation string) ([]byte, error) {
	if password != confirmation {
		return nil, errors.New("passwords do not match")
	}
	c, err := s.Load()
	if err != nil {
		return nil, err
	}
	b, err := exportBundle(c)
	if err != nil {
		return nil, err
	}
	return encryptBundle(b, password)
}

// ImportEmbeddedAliases validates or imports a bundle supplied by a document picker.
func (s Store) ImportEmbeddedAliases(data []byte, password string, dryRun bool) (ImportSummary, error) {
	b, err := decryptBundle(data, password)
	if err != nil {
		return ImportSummary{}, err
	}
	return s.mergeImportedAliases(b, dryRun)
}

type EmbeddedEndpoint struct {
	Address string
	Private json.RawMessage
}

func (s Store) EmbeddedSSH(alias, user, client string) (EmbeddedEndpoint, error) {
	c, err := s.Load()
	if err != nil {
		return EmbeddedEndpoint{}, err
	}
	remote := c.Remotes[alias]
	address := aliasAddress(remote)
	if address == "" {
		return EmbeddedEndpoint{}, errors.New("TC address alias required")
	}
	if user == "" || !validName.MatchString(user) {
		return EmbeddedEndpoint{}, errors.New("valid SSH user required")
	}
	if client != "" {
		remote.Client = resolveIdentity(c, client)
	}
	name, err := s.clientIdentity(c, remote)
	return EmbeddedEndpoint{Address: address, Private: c.Keys[name].Private}, err
}

type EmbeddedService struct {
	Service
	EmbeddedEndpoint
	Clients []string
}

func (s Store) EmbeddedService(c Config, v Service) (EmbeddedService, error) {
	name, err := s.serviceIdentity(c, v)
	if err != nil {
		return EmbeddedService{}, err
	}
	clients, err := serviceAllowedKeys(c, v)
	if err != nil {
		return EmbeddedService{}, err
	}
	v.SSHAuthorizedKeys, err = sshAuthorizedSources(c, v)
	if err != nil {
		return EmbeddedService{}, err
	}
	return EmbeddedService{
		Service: v,
		EmbeddedEndpoint: EmbeddedEndpoint{
			Address: aliasAddress(c.Remotes[v.Remote]),
			Private: c.Keys[name].Private,
		},
		Clients: clients,
	}, nil
}
