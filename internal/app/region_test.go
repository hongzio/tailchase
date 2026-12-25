package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func serveRegions(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"Regions":{
			"304":{"RegionID":304,"RegionCode":"tok","RegionName":"Tokyo"},
			"301":{"RegionID":301,"RegionCode":"nyc","RegionName":"New York City"},
			"305":{"RegionID":305,"RegionCode":"new","RegionName":"Newark"},
			"9":null}}`)
	}))
	t.Cleanup(server.Close)
	t.Setenv("TAILCAT_DERPMAP_URL", server.URL)
}

func offlineRegions(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	t.Setenv("TAILCAT_DERPMAP_URL", server.URL)
}

func regionStore(t *testing.T, k Identity) Store {
	t.Helper()
	s := Store{Dir: t.TempDir()}
	if err := s.Update(func(c *Config) error { c.Keys["host"] = k; return nil }); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestResolveRegion(t *testing.T) {
	serveRegions(t)
	for spec, want := range map[string]string{
		"auto": "auto", "304": "304", "TOK": "304", "york": "301", "new": "305",
		"a.example.com, b.example.com": "a.example.com,b.example.com",
	} {
		if r, err := resolveRegion(spec); err != nil || r.spec() != want {
			t.Errorf("%q resolved to %q, %v", spec, r.spec(), err)
		}
	}
	for spec, want := range map[string]string{
		"": "--region", "999": "304 tok Tokyo", "list": "available", "ne": "ambiguous", "-1": "no relay region",
		"a.example.com,": "hostname", "https://a.example.com": "hostname",
	} {
		if _, err := resolveRegion(spec); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: unexpected error %v", spec, err)
		}
	}
	offlineRegions(t)
	if _, err := resolveRegion("tok"); err == nil || !strings.Contains(err.Error(), "could not load") {
		t.Fatal("unavailable region list not reported", err)
	}
	for _, spec := range []string{"auto", "a.example.com"} {
		if _, err := resolveRegion(spec); err != nil {
			t.Fatal("region needlessly requires the network", err)
		}
	}
}

func TestSetRegionPreservesIdentityAndChangesAddress(t *testing.T) {
	serveRegions(t)
	k := addressFixture(t, -1)
	s := regionStore(t, k)
	before := savedKeyAddress(k).Address
	for _, test := range []struct{ spec, region, mode string }{
		{"tok", "304", "fixed-region"}, {"relay.example.com", "relay.example.com", "embedded-relay"}, {"auto", "auto", "auto-region-template"},
	} {
		var out bytes.Buffer
		if err := runWithStore(s, []string{"key", "set-region", "host", "--region", test.spec}, nil, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "TC address changed") {
			t.Fatal("address change not reported")
		}
		c, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		got := c.Keys["host"]
		preview := savedKeyAddress(got)
		if got.Public != k.Public || savedRegion(got) != test.region || preview.AddressMode != test.mode || preview.Address == "" {
			t.Fatalf("%s: region %q, mode %q", test.spec, savedRegion(got), preview.AddressMode)
		}
		// auto last: returning to it must restore the original address, PSK included.
		if (preview.Address == before) != (test.spec == "auto") {
			t.Fatalf("%s: unexpected address", test.spec)
		}
	}
}

func TestSetRegionLeavesSameRelayUntouched(t *testing.T) {
	k := addressFixture(t, 0)
	var doc map[string]any
	_ = json.Unmarshal(k.Private, &doc)
	doc["Public"].(map[string]any)["Region"] = []any{map[string]any{"Nodes": []any{map[string]any{"HostName": "relay.example.com", "DERPPort": 8443}}}}
	k.Private, _ = json.Marshal(doc)
	s := regionStore(t, k)
	var out bytes.Buffer
	if err := s.setKeyRegion("host", "relay.example.com", &out); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Load()
	if !bytes.Contains(c.Keys["host"].Private, []byte("8443")) || !strings.Contains(out.String(), "already uses") {
		t.Fatal("saved relay details were dropped")
	}
}

func TestSetRegionRejectsOtherKeys(t *testing.T) {
	native := addressFixture(t, -1)
	s := regionStore(t, testIdentity("client", 9))
	s.NativeDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(s.NativeDir, "default.private.json"), native.Private, 0600); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"host": "only server keys", "default": "read-only", "missing": "not found"} {
		if err := s.setKeyRegion(name, "auto", io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: unexpected error %v", name, err)
		}
	}
	for _, role := range []string{"client", "ssh"} {
		err := runWithStore(s, []string{"key", "generate", "new", "--role", role, "--region", "auto"}, nil, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "server keys") {
			t.Errorf("%s key accepted a region: %v", role, err)
		}
	}
}

func TestSetRegionChangesRunningServiceSignature(t *testing.T) {
	serveRegions(t)
	s := regionStore(t, addressFixture(t, -1))
	v := Service{Kind: "serve", ServerKey: "host", Ports: []string{"80"}, Enabled: true}
	sign := func() string {
		c, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		args, err := s.command(c, v)
		if err != nil {
			t.Fatal(err)
		}
		return signature(c, v, args)
	}
	before := sign()
	if err := s.setKeyRegion("host", "tok", io.Discard); err != nil {
		t.Fatal(err)
	}
	if sign() == before {
		t.Fatal("daemon would keep serving the old region")
	}
}

func TestTUIGeneratesServerKeyInSelectedRegion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	serveRegions(t)
	dir := t.TempDir()
	fixture := filepath.Join(dir, "generated.json")
	if err := os.WriteFile(fixture, addressFixture(t, -1).Private, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAILCHASE_TEST_KEY", fixture)
	script := "#!/bin/sh\nfor arg in \"$@\"; do case \"$arg\" in --key=*) cp \"$TAILCHASE_TEST_KEY\" \"${arg#--key=}\" ;; esac; done\n"
	if err := os.WriteFile(filepath.Join(dir, "tailcat"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	m := newTUI(Store{Dir: t.TempDir()}, empty())
	m = openUIOperation(t, m, "key.create")
	setField(t, m.form, "name", "server")
	region := m.form.regionIndex()
	if slices.Contains(m.form.visibleIndices(), region) {
		t.Fatal("client key offers a region")
	}
	setField(t, m.form, "role", "server")
	if !slices.Contains(m.form.visibleIndices(), region) {
		t.Fatal("server key offers no region")
	}
	next, _ := m.Update(m.form.loadRegions()())
	m = next.(tuiModel)
	if !slices.Equal(m.form.fields[region].choices, []string{"auto", "301 nyc New York City", "304 tok Tokyo", "305 new Newark"}) {
		t.Fatal("unexpected choices", m.form.fields[region].choices)
	}
	setField(t, m.form, "region", "304 tok Tokyo")
	m = runUIForm(t, m)
	if got := savedRegion(m.config.Keys["server"]); got != "304" {
		t.Fatalf("generated key uses region %q", got)
	}
}

func TestTUIEditsRegionOfSelectedKey(t *testing.T) {
	s := regionStore(t, addressFixture(t, 304))
	c, _ := s.Load()
	m := newTUI(s, c)
	m.tab = 2
	offlineRegions(t)
	m, cmd := press(m, 'e')
	if m.form == nil || m.form.value("region") != "304" {
		t.Fatal("current region not shown")
	}
	next, _ := m.Update(cmd())
	m = next.(tuiModel)
	if i := m.form.regionIndex(); !strings.Contains(m.form.fields[i].label, "unavailable") || !slices.Equal(m.form.fields[i].choices, []string{"auto", "304"}) {
		t.Fatal("offline form lost its choices")
	}
	serveRegions(t)
	next, _ = m.Update(m.form.loadRegions()())
	m = next.(tuiModel)
	if m.form.value("region") != "304 tok Tokyo" {
		t.Fatal("loaded list lost the current region")
	}
	stale := uiRegionsLoaded{form: &uiForm{}, labels: []string{"1 x X"}}
	next, _ = m.Update(stale)
	m = next.(tuiModel)
	if len(m.form.fields[m.form.regionIndex()].choices) != 4 {
		t.Fatal("result of a closed form was applied")
	}
	setField(t, m.form, "region", "301 nyc New York City")
	m = runUIForm(t, m)
	if savedRegion(m.config.Keys["host"]) != "301" || m.result == nil || !strings.Contains(m.result.content, "TC address changed") {
		t.Fatal("region change not applied and reported")
	}
}

func TestInstalledTailcatAcceptsChangedRegion(t *testing.T) {
	tool, err := exec.LookPath("tailcat")
	if err != nil {
		t.Skip("tailcat is not installed")
	}
	serveRegions(t)
	s := Store{Dir: t.TempDir()}
	for name, region := range map[string]string{"fixed": "tok", "custom": "relay.example.invalid"} {
		if err := runWithStore(s, []string{"key", "generate", name, "--role=server", "--region=" + region}, nil, io.Discard); err != nil {
			t.Fatal(err)
		}
		c, _ := s.Load()
		k := c.Keys[name]
		output, err := exec.Command(tool, "parse", savedKeyAddress(k).Address).Output()
		if err != nil {
			t.Fatal("tailcat rejected the address", err)
		}
		if !strings.Contains(string(output), map[string]string{"fixed": "304", "custom": region}[name]) {
			t.Fatalf("%s: wrong relay in %s", name, output)
		}
	}
}
