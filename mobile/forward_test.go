package mobile

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestForwardCopiesHalfClosedStreamsAndStops(t *testing.T) {
	backend := listenOnLoopback(t)
	listener := listenOnLoopback(t)
	ctx, cancel := context.WithCancel(t.Context())
	forward := &Forward{listener: listener, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(forward.done)
		forward.serve(ctx, func(ctx context.Context) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "tcp4", backend.Addr().String())
		}, nil)
	}()
	t.Cleanup(forward.Close)

	client, err := net.DialTCP("tcp4", nil, listener.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	deadline := time.Now().Add(5 * time.Second)
	if err := client.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := backend.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	remote, err := backend.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	if err := remote.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(client, "request"); err != nil {
		t.Fatal(err)
	}
	if err := client.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(remote); err != nil || string(got) != "request" {
		t.Fatalf("backend read %q, %v", got, err)
	}
	if _, err := io.WriteString(remote, "response"); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, len("response"))
	if _, err := io.ReadFull(client, response); err != nil || string(response) != "response" {
		t.Fatalf("client read %q, %v", response, err)
	}
	forward.Close()
	if _, err := client.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("active stream survived stop: %v", err)
	}
	if replacement, err := net.Listen("tcp4", listener.Addr().String()); err != nil {
		t.Fatalf("local port was not released: %v", err)
	} else {
		replacement.Close()
	}
}

func listenOnLoopback(t *testing.T) *net.TCPListener {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func TestClientKeyPersistsAndPreservesInvalidFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client.key")
	first, err := ClientPublicKey(path)
	if err != nil || !strings.HasPrefix(first, "nodekey:") {
		t.Fatalf("create identity: %q, %v", first, err)
	}
	if second, err := ClientPublicKey(path); err != nil || second != first {
		t.Fatalf("reload identity: %q, %v", second, err)
	}
	if err := os.WriteFile(path, []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ClientPublicKey(path); err == nil {
		t.Fatal("loaded invalid identity")
	}
	if saved, err := os.ReadFile(path); err != nil || string(saved) != "invalid" {
		t.Fatalf("invalid key file was replaced: %q, %v", saved, err)
	}
}
