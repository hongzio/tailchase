package mobile

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"golang.org/x/crypto/ssh"
	"tailscale.com/derp/derpserver"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

func TestManagerRunsServeAndForwardWithAllowedClient(t *testing.T) {
	manager, err := OpenManager(t.TempDir(), "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	requireCommand := func(args ...string) {
		t.Helper()
		data, _ := json.Marshal(args)
		if _, err := manager.Execute(string(data)); err != nil {
			t.Fatalf("%v: %v", args[:2], err)
		}
	}
	serverKey := tailcat.NewPrivateKey()
	serverKey.Public.Region = []*tailcfg.DERPRegion{localRelay(t)}
	data, err := json.Marshal(serverKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.ImportKey("server", "server", data); err != nil {
		t.Fatal(err)
	}
	if err := manager.GenerateKey("client", "client", ""); err != nil {
		t.Fatal(err)
	}
	config, err := manager.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	requireCommand("alias", "add", "peer", "--type=nodekey", "--value="+config.Keys["client"].Public)

	backend := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, _ *http.Request) {
		io.WriteString(out, "tailchase")
	}))
	defer backend.Close()
	port := backend.Listener.Addr().(*net.TCPAddr).Port
	requireCommand("service", "add", "server", "--kind=serve", "--server-key=server", fmt.Sprintf("--ports=%d", port), "--allow=peer")
	requireCommand("enable", "server")
	manager.StartDaemon()
	defer manager.StopDaemon()

	server := waitService(t, manager, "server")
	requireCommand("alias", "add", "test-server", "--type=tc", "--value="+server.Address)
	requireCommand("service", "add", "client", "--kind=forward", "--remote=test-server", "--client-key=client", fmt.Sprintf("--ports=0:%d", port))
	requireCommand("enable", "client")
	client := waitService(t, manager, "client")
	response, err := (&http.Client{Timeout: 15 * time.Second}).Get("http://" + client.Listeners[0])
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || string(body) != "tailchase" {
		t.Fatalf("response %q: %v", body, err)
	}
	manager.StopDaemon()
	if conn, err := net.DialTimeout("tcp", client.Listeners[0], time.Second); err == nil {
		conn.Close()
		t.Fatal("forward listener survived daemon shutdown")
	}

	password := "test password"
	bundle, err := manager.ExportAliases(password, password)
	if err != nil {
		t.Fatal(err)
	}
	other, err := OpenManager(t.TempDir(), "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.ImportAliases(bundle, password, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := other.Snapshot(); strings.Contains(got, "test-server") {
		t.Fatal("bundle dry-run changed the store")
	}
	if _, err := other.ImportAliases(bundle, password, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := other.Snapshot(); !strings.Contains(got, "test-server") || strings.Contains(got, "privkey:") {
		t.Fatal("bundle did not restore the alias or exposed a private key")
	}
}

func TestManagerDeletesRunningService(t *testing.T) {
	manager, err := OpenManager(t.TempDir(), "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	server := tailcat.NewPrivateKey()
	for _, args := range [][]string{
		{"alias", "add", "target", "--type=tc", "--value=" + string(server.Public.Addr())},
		{"service", "add", "forward", "--kind=forward", "--remote=target", "--ports=0:80"},
		{"service", "add", "keep", "--kind=forward", "--remote=target", "--ports=0:80"},
		{"enable", "forward"},
		{"enable", "keep"},
	} {
		data, _ := json.Marshal(args)
		if _, err := manager.Execute(string(data)); err != nil {
			t.Fatal(err)
		}
	}
	manager.StartDaemon()
	t.Cleanup(manager.StopDaemon)
	forward := waitService(t, manager, "forward")
	keep := waitService(t, manager, "keep")

	if err := manager.DeleteService("forward"); err != nil {
		t.Fatal(err)
	}
	config, err := manager.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(config.Services) != 1 || !config.Services["keep"].Enabled || config.Remotes["target"].Type != "tc" {
		t.Fatal("deletion did not preserve the other service and its alias")
	}
	if err := manager.DeleteService("forward"); err == nil {
		t.Fatal("deleting an absent service succeeded")
	}
	deadline := time.Now().Add(5 * time.Second)
	for manager.daemon.snapshot()["forward"].State != "" {
		if time.Now().After(deadline) {
			t.Fatal("deleted service is still running")
		}
		time.Sleep(25 * time.Millisecond)
	}
	if conn, err := net.DialTimeout("tcp", forward.Listeners[0], time.Second); err == nil {
		conn.Close()
		t.Fatal("listener survived service deletion")
	}
	if state := manager.daemon.snapshot()["keep"]; state.State != "running" || state.Listeners[0] != keep.Listeners[0] {
		t.Fatal("deleting one service interrupted another")
	}
}

func localRelay(t *testing.T) *tailcfg.DERPRegion {
	t.Helper()
	relay := derpserver.New(key.NewNode(), logger.Discard)
	t.Cleanup(func() { relay.Close() })
	endpoint := httptest.NewTLSServer(derpserver.Handler(relay))
	t.Cleanup(endpoint.Close)
	return &tailcfg.DERPRegion{
		RegionID: 1,
		Nodes: []*tailcfg.DERPNode{{
			Name: "local", RegionID: 1, HostName: "127.0.0.1", IPv4: "127.0.0.1", IPv6: "none",
			DERPPort: endpoint.Listener.Addr().(*net.TCPAddr).Port, STUNPort: -1, InsecureForTests: true,
		}},
	}
}

func TestSSHAuthenticatesWithSavedKeyAndPersistsHostTrust(t *testing.T) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := OpenManager(t.TempDir(), "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.GenerateKey("laptop", "ssh", ""); err != nil {
		t.Fatal(err)
	}
	config, err := manager.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	public, _, _, _, err := ssh.ParseAuthorizedKey([]byte(config.Keys["laptop"].Public))
	if err != nil {
		t.Fatal(err)
	}
	clientPrivate, err := config.SSHPrivateKey("laptop")
	if err != nil {
		t.Fatal(err)
	}
	host := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, offered ssh.PublicKey) (*ssh.Permissions, error) {
		if !bytes.Equal(offered.Marshal(), public.Marshal()) {
			return nil, fmt.Errorf("unauthorized key")
		}
		return nil, nil
	}}
	host.AddHostKey(signer)
	server := &tailcat.Server{Region: localRelay(t), Logf: logger.Discard}
	server.OnTCP = func(port uint16) func(net.Conn) {
		if port != 22 {
			return nil
		}
		return func(c net.Conn) {
			defer c.Close()
			s, channels, requests, err := ssh.NewServerConn(c, host)
			if err != nil {
				return
			}
			defer s.Close()
			go ssh.DiscardRequests(requests)
			for next := range channels {
				channel, requests, err := next.Accept()
				if err != nil {
					return
				}
				for req := range requests {
					req.Reply(true, nil)
					if req.Type == "shell" {
						io.WriteString(channel, "ssh ready\n")
						break
					}
				}
				go ssh.DiscardRequests(requests)
				io.Copy(io.Discard, channel)
				channel.Close()
			}
		}
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	args, _ := json.Marshal([]string{"alias", "add", "host", "--type=tc", "--value=" + string(server.TailcatAddr())})
	if _, err := manager.Execute(string(args)); err != nil {
		t.Fatal(err)
	}
	listener := testSSHObserver{output: make(chan string, 8)}
	fingerprint := ssh.FingerprintSHA256(signer.PublicKey())
	if _, err := manager.OpenSSHWithSavedKey("host", "test", "", "laptop", "", "", listener); err == nil || err.Error() != "SSH_HOST_KEY:"+fingerprint {
		t.Fatalf("untrusted SSH key: %v", err)
	}
	for _, expected := range []string{fingerprint, ""} {
		var session *SSHConnection
		var err error
		if expected != "" {
			session, err = manager.OpenSSHWithSavedKey("host", "test", "", "laptop", "", expected, listener)
		} else {
			session, err = manager.OpenSSH("host", "test", "", "", "", "", clientPrivate, listener)
		}
		if err != nil {
			t.Fatal(err)
		}
		select {
		case text := <-listener.output:
			if text != "ssh ready\n" {
				t.Fatalf("SSH output %q", text)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("SSH produced no output")
		}
		session.Close()
	}
}

type testSSHObserver struct{ output chan string }

func (o testSSHObserver) OnOutput(data []byte) { o.output <- string(data) }
func (o testSSHObserver) OnClosed(string)      {}

func waitService(t *testing.T, manager *Manager, name string) serviceStatus {
	t.Helper()
	var state serviceStatus
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		state = manager.daemon.snapshot()[name]
		if state.State == "running" {
			return state
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("service %s did not start: %s %s", name, state.State, state.Error)
	return serviceStatus{}
}
