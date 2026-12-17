package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSuggestDeviceName(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{"Hongs-MacBook-Pro.local", "hongs-macbook-pro"},
		{"Hong's MacBook Pro", "hongs-macbook-pro"},
		{"Hong’s iMac", "hongs-imac"},
		{"Galaxy S24 Ultra", "galaxy-s24-ultra"},
		{"Pixel 9 Pro (2)", "pixel-9-pro-2"},
		{"  --pixel--  ", "pixel"},
		{"build_box", "build-box"},
		{"홍길동의 Galaxy", "galaxy"},
		{"samsung-galaxy-z-fold-6-special-edition", "samsung-galaxy-z-fold-6"},
		{"홍길동", "fallback"},
		{"", "fallback"},
		{"...", "fallback"},
	} {
		if got := SuggestDeviceName(tt.raw, "fallback"); got != tt.want {
			t.Errorf("SuggestDeviceName(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
	if name := DefaultDeviceName(); !validDeviceName.MatchString(name) {
		t.Fatalf("default device name %q is invalid", name)
	}
}

func TestDeviceNameCommand(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := runWithStore(s, args, strings.NewReader(""), &out)
		return out.String(), err
	}
	out, err := run("device", "name")
	if err != nil || !strings.Contains(out, "not set") || !strings.Contains(out, DefaultDeviceName()) {
		t.Fatalf("unset name output %q, %v", out, err)
	}
	if _, err := run("device", "name", "studio"); err != nil {
		t.Fatal(err)
	}
	if out, err = run("device", "name"); err != nil || out != "studio\n" {
		t.Fatalf("set name output %q, %v", out, err)
	}
	for _, args := range [][]string{
		{"device", "name", "-studio"},
		{"device", "name", "two words"},
		{"device", "name", "tailcat:default"},
		{"device", "name", strings.Repeat("a", maxDeviceNameLength+1)},
		{"device", "name", ""},
		{"device", "name", "a", "b"},
		{"device", "name", "a", "--force"},
		{"device"},
		{"device", "rename", "a"},
	} {
		if _, err := run(args...); err == nil {
			t.Errorf("%q succeeded", args)
		}
	}
	if c, _ := s.Load(); c.DeviceName != "studio" {
		t.Fatalf("failed commands changed device name to %q", c.DeviceName)
	}
	if _, err := run("device", "name", strings.Repeat("a", maxDeviceNameLength)); err != nil {
		t.Fatal("maximum-length name rejected:", err)
	}
}

func TestDeviceNamePersistence(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Update(func(c *Config) error { c.Remotes["home"] = Remote{Type: aliasTC, Value: "tc-example"}; return nil }); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Dir, "config.json")
	data, _ := os.ReadFile(path)
	// Older daemons reject unknown fields, so an unset name must not be written.
	if strings.Contains(string(data), "device_name") {
		t.Fatal("unset device name was persisted")
	}
	if err := s.SetDeviceName(" studio "); err != nil {
		t.Fatal(err)
	}
	c, err := s.Load()
	if err != nil || c.DeviceName != "studio" || c.Remotes["home"].Value != "tc-example" {
		t.Fatalf("device name not saved alongside aliases: %+v, %v", c, err)
	}
	data, _ = os.ReadFile(path)
	if err := os.WriteFile(path, bytes.Replace(data, []byte(`"studio"`), []byte(`"bad name"`), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err == nil {
		t.Fatal("invalid stored device name accepted")
	}
}

func TestDeviceNameEmbedded(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if _, err := s.RunEmbedded([]string{"device", "name", "galaxy-s24"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Load(); c.DeviceName != "galaxy-s24" {
		t.Fatalf("embedded command stored %q", c.DeviceName)
	}
}

func TestTUIDeviceName(t *testing.T) {
	m := newTUI(Store{Dir: t.TempDir()}, empty())
	m = openUIOperation(t, m, "device")
	if got := m.form.value("name"); got != DefaultDeviceName() {
		t.Fatalf("unset name prefilled %q", got)
	}
	setField(t, m.form, "name", "studio")
	m = runUIForm(t, m)
	if m.config.DeviceName != "studio" {
		t.Fatalf("device name %q", m.config.DeviceName)
	}
	m.result = nil
	m = openUIOperation(t, m, "device")
	if got := m.form.value("name"); got != "studio" {
		t.Fatalf("saved name prefilled %q", got)
	}
	setField(t, m.form, "name", "bad name")
	next, cmd := m.submitForm()
	m = next.(tuiModel)
	if done := cmd().(uiCommandDone); done.err == nil {
		t.Fatal("invalid name accepted")
	}
}
