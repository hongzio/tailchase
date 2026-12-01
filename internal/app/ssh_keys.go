package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

const sshKeyRole = "ssh"

func normalizeSSHPublicKey(value string) (string, error) {
	value = strings.TrimSpace(value)
	if len(value) > 8192 || strings.ContainsAny(value, "\r\n") {
		return "", errors.New("expected one OpenSSH public key")
	}
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(value))
	if err != nil || len(options) != 0 || len(rest) != 0 {
		return "", errors.New("expected one OpenSSH public key without options")
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), nil
}

func (s Store) GenerateSSHKey(name string) error {
	if !validName.MatchString(name) {
		return errors.New("invalid identity name")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		return err
	}
	block, err := ssh.MarshalPrivateKey(private, name)
	if err != nil {
		return err
	}
	data, err := json.Marshal(string(pem.EncodeToMemory(block)))
	if err != nil {
		return err
	}
	return s.AddEmbeddedKey(name, Identity{Role: sshKeyRole, Public: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), Private: data})
}

func (c Config) SSHPrivateKey(name string) ([]byte, error) {
	k, ok := c.Keys[name]
	if !ok || k.Role != sshKeyRole || len(k.Private) == 0 {
		return nil, fmt.Errorf("SSH private key %s is unavailable", name)
	}
	var private string
	if err := json.Unmarshal(k.Private, &private); err != nil || private == "" {
		return nil, errors.New("invalid stored SSH private key")
	}
	return []byte(private), nil
}

func validateSSHIdentity(c Config, name string, k Identity) error {
	if k.Source != "" || k.NativeName != "" {
		return fmt.Errorf("SSH key %s must be a managed identity", name)
	}
	private, err := c.SSHPrivateKey(name)
	if err != nil {
		return err
	}
	signer, err := ssh.ParsePrivateKey(private)
	if err != nil {
		return fmt.Errorf("invalid SSH private key for %s", name)
	}
	if k.Public != strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) {
		return fmt.Errorf("SSH key %s: public/private mismatch", name)
	}
	return nil
}

func (s Store) saveSSHKeyAlias(key, name string) error {
	return s.Update(func(c *Config) error {
		k, ok := c.Keys[key]
		if !ok || k.Role != sshKeyRole {
			return errors.New("SSH key not found")
		}
		if _, exists := c.Remotes[name]; exists {
			return fmt.Errorf("alias exists: %s", name)
		}
		c.Remotes[name] = Remote{Type: aliasSSHKey, Value: k.Public}
		return nil
	})
}

func sshAuthorizedSources(c Config, v Service) (string, error) {
	if len(v.SSHKeyRefs) == 0 {
		return v.SSHAuthorizedKeys, nil
	}
	sources := make([]string, 0, len(v.SSHKeyRefs)+1)
	if v.SSHAuthorizedKeys != "" {
		sources = append(sources, v.SSHAuthorizedKeys)
	}
	for _, ref := range v.SSHKeyRefs {
		kind, name, _ := strings.Cut(ref, ":")
		var public string
		switch kind {
		case "key":
			if k := c.Keys[name]; k.Role == sshKeyRole {
				public = k.Public
			}
		case "alias":
			if r := c.Remotes[name]; r.Type == aliasSSHKey {
				public = r.Value
			}
		}
		key, err := normalizeSSHPublicKey(public)
		if err != nil {
			return "", fmt.Errorf("SSH public key %q is unavailable", ref)
		}
		sources = append(sources, key)
	}
	return strings.Join(sources, ","), nil
}

func checkSSHAliasChange(c Config, name string, next Remote) error {
	old := c.Remotes[name]
	if old.Type != aliasSSHKey || next.Type == aliasSSHKey && old.Value == next.Value {
		return nil
	}
	for _, id := range names(c.Services) {
		if containsString(c.Services[id].SSHKeyRefs, "alias:"+name) {
			return fmt.Errorf("SSH public key alias %s is used by service %s; remove the reference before changing its key", name, id)
		}
	}
	return nil
}
