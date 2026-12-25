package mobile

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tailscale/tailcat"
)

func TestServerKeyRegion(t *testing.T) {
	regions := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"Regions":{"304":{"RegionID":304,"RegionCode":"tok","RegionName":"Tokyo"}}}`)
	}))
	defer regions.Close()
	t.Setenv("TAILCAT_DERPMAP_URL", regions.URL)
	manager, err := OpenManager(t.TempDir(), "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if labels, err := manager.Regions(); err != nil || labels != `["304 tok Tokyo"]` {
		t.Fatal(labels, err)
	}
	if err := manager.GenerateKey("client", "client", "304"); err == nil {
		t.Fatal("client key accepted a region")
	}
	if err := manager.GenerateKey("server", "server", "304"); err != nil {
		t.Fatal(err)
	}
	saved := func() tailcat.PrivateKey {
		t.Helper()
		c, err := manager.store.Load()
		if err != nil {
			t.Fatal(err)
		}
		var key tailcat.PrivateKey
		if err := json.Unmarshal(c.Keys["server"].Private, &key); err != nil {
			t.Fatal(err)
		}
		return key
	}
	before := saved()
	if before.Public.RegionID != 304 {
		t.Fatal("generated key ignores the region")
	}
	if _, err := manager.Execute(`["key","set-region","server","--region=relay.example.com"]`); err != nil {
		t.Fatal(err)
	}
	after := saved()
	if !after.Private.Equal(before.Private) || after.Public.PresharedKey != before.Public.PresharedKey {
		t.Fatal("region change replaced the identity")
	}
	if after.Public.RegionID != 0 || len(after.Public.Region) != 1 || after.Public.Region[0].Nodes[0].HostName != "relay.example.com" {
		t.Fatal("custom relay not saved")
	}
}
