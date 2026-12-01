package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hongzio/tailchase/internal/app"
	"github.com/tailscale/tailcat"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

func runService(ctx context.Context, dir, name string, spec app.EmbeddedService, report func(serviceStatus)) error {
	if spec.Kind == "serve" {
		return serveService(ctx, dir, name, spec, report)
	}
	return forwardService(ctx, spec, report)
}

func endpointClient(endpoint app.EmbeddedEndpoint) (*tailcat.Client, error) {
	addr := tailcat.Addr(endpoint.Address)
	info, err := tailcat.ParseAddr(addr)
	if err != nil || info.ServerPublic.IsZero() || info.ServerDiscoPublic.IsZero() {
		return nil, errors.New("invalid or outdated Tailcat address")
	}
	var private tailcat.PrivateKey
	if len(endpoint.Private) > 0 && (json.Unmarshal(endpoint.Private, &private) != nil || private.Private.IsZero()) {
		return nil, errors.New("invalid client key")
	}
	return &tailcat.Client{Server: addr, Key: private.Private, Logf: logger.Discard}, nil
}

type dialReporter func(string)

func (r dialReporter) OnDialResult(message string) { r(message) }

func forwardService(ctx context.Context, spec app.EmbeddedService, report func(serviceStatus)) error {
	client, err := endpointClient(spec.EmbeddedEndpoint)
	if err != nil {
		return err
	}
	defer client.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	bind := spec.Bind
	if bind == "" {
		bind = "127.0.0.1"
	}
	type mapping struct {
		l    net.Listener
		dial func(context.Context) (net.Conn, error)
	}
	var mappings []mapping
	var listeners []string
	defer func() {
		for _, item := range mappings {
			item.l.Close()
		}
	}()
	for _, port := range spec.Ports {
		local, target, found := strings.Cut(port, ":")
		if !found {
			target = local
		}
		var dial func(context.Context) (net.Conn, error)
		if remote, err := strconv.ParseUint(target, 10, 16); err == nil && remote != 0 {
			dial = func(ctx context.Context) (net.Conn, error) { return client.DialTCPPort(ctx, uint16(remote)) }
		} else {
			targetAddr, err := netip.ParseAddrPort(target)
			if err != nil {
				return errors.New("invalid forward target")
			}
			dial = func(ctx context.Context) (net.Conn, error) { return client.DialTCP(ctx, targetAddr) }
		}
		l, err := net.Listen("tcp", net.JoinHostPort(bind, local))
		if err != nil {
			return fmt.Errorf("could not bind %s:%s: %w", bind, local, err)
		}
		mappings = append(mappings, mapping{l, dial})
		listeners = append(listeners, l.Addr().String())
	}
	state := serviceStatus{State: "running", Listeners: listeners}
	report(state)
	finished := make(chan struct{}, len(mappings))
	var running []*Forward
	for _, item := range mappings {
		child, stop := context.WithCancel(ctx)
		f := &Forward{listener: item.l, cancel: stop, done: make(chan struct{})}
		running = append(running, f)
		go func() {
			defer close(f.done)
			defer func() { finished <- struct{}{} }()
			f.serve(child, item.dial, dialReporter(func(message string) {
				next := state
				next.Error = message
				report(next)
			}))
		}()
	}
	select {
	case <-ctx.Done():
	case <-finished:
	}
	cancel()
	for _, f := range running {
		f.Close()
	}
	return ctx.Err()
}

func serveService(ctx context.Context, dir, name string, spec app.EmbeddedService, report func(serviceStatus)) error {
	var conf tailcat.PrivateKey
	if json.Unmarshal(spec.Private, &conf) != nil || conf.Private.IsZero() {
		return errors.New("invalid server key")
	}
	var allowed tailcat.KeySet
	for _, text := range spec.Clients {
		var peer key.NodePublic
		if err := peer.UnmarshalText([]byte(text)); err != nil || peer.IsZero() {
			return errors.New("invalid allowed client key")
		}
		allowed.Add(peer)
	}
	startup, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var ports [65536]bool
	var all, exit, shell, files bool
	for _, entry := range spec.Ports {
		switch entry {
		case "all":
			all = true
		case "exit-node":
			exit = true
		case "ssh":
			shell = true
		case "files":
			files = true
		default:
			first, last, found := strings.Cut(entry, "-")
			if !found {
				last = first
			}
			lo, errLo := strconv.ParseUint(first, 10, 16)
			hi, errHi := strconv.ParseUint(last, 10, 16)
			if errLo != nil || errHi != nil || lo == 0 || lo > hi {
				return errors.New("invalid served port or range")
			}
			for i := lo; i <= hi; i++ {
				ports[i] = true
			}
		}
	}
	server := &tailcat.Server{
		Key: conf.Private, PresharedKey: conf.Public.PresharedKey,
		DisablePresharedKey: conf.Public.PresharedKey.IsZero(), Hybrid: conf.Public.Hybrid,
		Logf: logger.Discard,
	}
	if !spec.AllowAnyone {
		server.AllowClient = allowed.Contains
	}
	var sshHandler func(net.Conn)
	if shell || files {
		shared := filepath.Join(dir, "shared", name)
		if err := os.MkdirAll(shared, 0700); err != nil {
			return err
		}
		var authorized []string
		if spec.SSHAuthorizedKeys != "" {
			var err error
			authorized, err = authorizedKeys(startup, spec.SSHAuthorizedKeys)
			if err != nil {
				return err
			}
		}
		if shell && len(authorized) == 0 {
			return errors.New("SSH shell requires authorized keys")
		}
		var err error
		sshHandler, err = serviceSSHHandler(ctx, server, dir, shared, shell, files, authorized)
		if err != nil {
			return err
		}
	}
	server.OnTCP = func(port uint16) func(net.Conn) {
		if port == 22 && sshHandler != nil {
			return sshHandler
		}
		if ports[port] || all || exit {
			// Match the Tailcat CLI by allowing either loopback address.
			return proxyTCP(ctx, net.JoinHostPort("localhost", strconv.Itoa(int(port))))
		}
		return nil
	}
	if exit {
		server.OnTCPForward = func(dst netip.AddrPort) func(net.Conn) {
			return proxyTCP(ctx, dst.String())
		}
		server.OnUDPForward = func(dst netip.AddrPort) func(tailcat.ConnPacketConn) {
			return func(in tailcat.ConnPacketConn) {
				defer in.Close()
				local, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(dst))
				if err != nil {
					return
				}
				defer local.Close()
				stop := context.AfterFunc(ctx, func() { local.Close(); in.Close() })
				defer stop()
				tailcat.ProxyPacketConns(in, local)
			}
		}
	}
	if err := conf.Public.Expand(startup, tailcat.ExpandForServer); err != nil || len(conf.Public.Region) == 0 {
		return errors.New("could not resolve the server relay")
	}
	server.Region = conf.Public.Region[0]
	if err := server.StartContext(startup); err != nil {
		return errors.New("could not start Tailcat server")
	}
	defer server.Close()
	report(serviceStatus{State: "running", Address: string(server.TailcatAddr())})
	<-ctx.Done()
	return ctx.Err()
}

func proxyTCP(ctx context.Context, target string) func(net.Conn) {
	return func(in net.Conn) {
		defer in.Close()
		dialer := net.Dialer{Timeout: 10 * time.Second}
		out, err := dialer.DialContext(ctx, "tcp", target)
		if err != nil {
			return
		}
		defer out.Close()
		stop := context.AfterFunc(ctx, func() { out.Close(); in.Close() })
		defer stop()
		tailcat.ProxyConns(in, out)
	}
}

func authorizedKeys(ctx context.Context, sources string) ([]string, error) {
	var texts []string
	for _, raw := range strings.Split(sources, ",") {
		text := strings.TrimSpace(raw)
		if user, ok := strings.CutSuffix(text, "@github"); ok {
			if user == "" || strings.ContainsFunc(user, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-')
			}) {
				return nil, errors.New("invalid GitHub username")
			}
			req, err := http.NewRequestWithContext(ctx, "GET", "https://github.com/"+user+".keys", nil)
			if err != nil {
				return nil, err
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				return nil, errors.New("could not download GitHub SSH keys")
			}
			data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20+1))
			res.Body.Close()
			if err != nil || res.StatusCode != http.StatusOK || len(data) > 1<<20 {
				return nil, errors.New("could not download GitHub SSH keys")
			}
			text = string(data)
		}
		if err := tailcat.ValidateSSHAuthorizedKeys([]string{text}); err != nil {
			return nil, errors.New("invalid SSH authorized key source")
		}
		texts = append(texts, text)
	}
	return texts, nil
}
