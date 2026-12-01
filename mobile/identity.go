package mobile

import (
	"errors"
	"os"
	"path/filepath"
	"sync"

	"tailscale.com/types/key"
)

var keyMu sync.Mutex

// ClientPublicKey returns the public key for the app's persistent identity.
// The corresponding private key is created in app-private storage on first use.
func ClientPublicKey(path string) (string, error) {
	identity, err := loadClientKey(path)
	if err != nil {
		return "", err
	}
	return identity.Public().String(), nil
}

func loadClientKey(path string) (key.NodePrivate, error) {
	keyMu.Lock()
	defer keyMu.Unlock()

	var identity key.NodePrivate
	data, err := os.ReadFile(path)
	if err == nil {
		if identity.UnmarshalText(data) != nil || identity.IsZero() {
			return key.NodePrivate{}, errors.New("saved client key is invalid")
		}
		return identity, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return identity, errors.New("could not read the client key")
	}
	identity = key.NewNode()
	data, err = identity.MarshalText()
	if err != nil || writeClientKey(path, data) != nil {
		return key.NodePrivate{}, errors.New("could not save the client key")
	}
	return identity, nil
}

func writeClientKey(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".client-key-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if err = errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
