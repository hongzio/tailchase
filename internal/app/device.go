package app

import (
	"errors"
	"os"
	"regexp"
	"strings"
)

// Device names prefix aliases derived from this device's keys when syncing, so
// they stay short enough to leave room for a key name within an alias name.
const maxDeviceNameLength = 24

var validDeviceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,23}$`)

var errInvalidDeviceName = errors.New("device name must be 1-24 letters, digits, '-' or '_', starting with a letter or digit")

// SuggestDeviceName turns a host or model name such as "Hongs-MacBook-Pro.local"
// or "Galaxy S24 Ultra" into a valid device name. It returns fallback when
// nothing usable remains, such as for a name written only in non-Latin script.
func SuggestDeviceName(raw, fallback string) string {
	raw, _, _ = strings.Cut(strings.TrimSpace(raw), ".")
	var b strings.Builder
	for _, r := range strings.ToLower(raw) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '\'' || r == '’':
			// "Hong's" reads better as "hongs" than "hong-s".
		default:
			if s := b.String(); s != "" && !strings.HasSuffix(s, "-") {
				b.WriteByte('-')
			}
		}
	}
	name := b.String()
	if len(name) > maxDeviceNameLength {
		name = name[:maxDeviceNameLength]
	}
	name = strings.TrimRight(name, "-")
	if !validDeviceName.MatchString(name) {
		return fallback
	}
	return name
}

// DefaultDeviceName suggests a name for this computer from its hostname.
func DefaultDeviceName() string {
	host, _ := os.Hostname()
	return SuggestDeviceName(host, "desktop")
}

func (s Store) SetDeviceName(name string) error {
	name = strings.TrimSpace(name)
	if !validDeviceName.MatchString(name) {
		return errInvalidDeviceName
	}
	return s.Update(func(c *Config) error {
		c.DeviceName = name
		return nil
	})
}
