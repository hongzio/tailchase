package mobile

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tailscale/tailcat"
	"golang.org/x/crypto/ssh"
)

func serviceSSHHandler(ctx context.Context, server *tailcat.Server, dir, shared string, shell, files bool, authorized []string) (func(net.Conn), error) {
	if !tailcat.SupportsSSHServer() {
		return nil, errors.New("SSH serving is unavailable on this platform")
	}
	opts := tailcat.SSHOptions{Shell: shell, AuthorizedKeys: authorized}
	if files || shell {
		opts.Files = &tailcat.FileService{Dir: shared, Mode: tailcat.FileServeRO}
	}
	if runtime.GOOS == "android" {
		os.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "ssh-config"))
		os.Setenv("SHELL", "/system/bin/sh")
	}
	handler := server.SSHConnHandler(opts)
	return func(conn net.Conn) {
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		handler(conn)
	}, nil
}

// SSHObserver receives the interactive terminal output and close result.
type SSHObserver interface {
	OnOutput(data []byte)
	OnClosed(message string)
}

// SSHConnection is a shell session over the embedded Tailcat client.
type SSHConnection struct {
	input     io.WriteCloser
	transport net.Conn
	once      sync.Once
}

func (s *SSHConnection) Write(data []byte) error {
	_, err := s.input.Write(data)
	return err
}

func (s *SSHConnection) Close() {
	s.once.Do(func() {
		s.transport.Close()
	})
}

// OpenSSH opens a PTY and returns after authentication, with a pinned host key.
func (m *Manager) OpenSSH(alias, user, clientKey, password, passphrase, fingerprint string, privateKey []byte, output SSHObserver) (*SSHConnection, error) {
	if output == nil {
		return nil, errors.New("SSH output required")
	}
	endpoint, err := m.store.EmbeddedSSH(alias, user, clientKey)
	if err != nil {
		return nil, err
	}
	tc, err := endpointClient(endpoint)
	if err != nil {
		return nil, err
	}
	info, err := tailcat.ParseAddr(tc.Server)
	if err != nil {
		return nil, err
	}
	var auth []ssh.AuthMethod
	if len(privateKey) > 0 {
		var signer ssh.Signer
		if passphrase == "" {
			signer, err = ssh.ParsePrivateKey(privateKey)
		} else {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(privateKey, []byte(passphrase))
		}
		if err != nil {
			return nil, errors.New("could not unlock the SSH private key")
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if password != "" {
		auth = append(auth, ssh.Password(password), ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range questions {
				if echos[i] {
					return nil, errors.New("unsupported SSH authentication challenge")
				}
				answers[i] = password
			}
			return answers, nil
		}))
	}
	trustedPath := filepath.Join(m.store.Dir, "host-"+strings.TrimPrefix(info.ServerPublic.String(), "nodekey:"))
	pinned, err := os.ReadFile(trustedPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	transport, err := tc.DialTCPPort(ctx, 22)
	if err != nil {
		tc.Close()
		return nil, errors.New("could not reach TCP port 22 through Tailcat")
	}
	ok := false
	defer func() {
		if !ok {
			transport.Close()
			tc.Close()
		}
	}()
	deadline, _ := ctx.Deadline()
	transport.SetDeadline(deadline)
	var seen string
	conn, channels, requests, err := ssh.NewClientConn(transport, "tailcat:22", &ssh.ClientConfig{
		User: user, Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, public ssh.PublicKey) error {
			seen = ssh.FingerprintSHA256(public)
			if len(pinned) > 0 {
				if subtle.ConstantTimeCompare(pinned, []byte(seen)) != 1 {
					return errors.New("SSH host key changed")
				}
				return nil
			}
			if fingerprint != seen {
				return errors.New("SSH host key is untrusted")
			}
			return nil
		},
	})
	if err != nil {
		if seen != "" && len(pinned) == 0 && fingerprint != seen {
			return nil, fmt.Errorf("SSH_HOST_KEY:%s", seen)
		}
		if seen != "" && len(pinned) > 0 && string(pinned) != seen {
			return nil, errors.New("SSH host key changed for this Tailcat server")
		}
		return nil, fmt.Errorf("SSH connection failed: %w", err)
	}
	sshClient := ssh.NewClient(conn, channels, requests)
	defer func() {
		if !ok {
			sshClient.Close()
		}
	}()
	session, err := sshClient.NewSession()
	if err != nil {
		return nil, err
	}
	input, err := session.StdinPipe()
	if err != nil {
		return nil, err
	}
	stream := sshOutput{output}
	session.Stdout = stream
	session.Stderr = stream
	if err = session.RequestPty("dumb", 24, 80, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		return nil, err
	}
	if err = session.Shell(); err != nil {
		return nil, err
	}
	if len(pinned) == 0 {
		if err = writeClientKey(trustedPath, []byte(seen)); err != nil {
			return nil, errors.New("could not save the SSH host key")
		}
	}
	transport.SetDeadline(time.Time{})
	result := &SSHConnection{input: input, transport: transport}
	ok = true
	go func() {
		err := session.Wait()
		result.Close()
		sshClient.Close()
		tc.Close()
		message := ""
		if err != nil {
			message = err.Error()
		}
		output.OnClosed(message)
	}()
	return result, nil
}

// OpenSSHWithSavedKey uses a managed OpenSSH client key to open a session.
func (m *Manager) OpenSSHWithSavedKey(alias, user, clientKey, sshKey, password, fingerprint string, output SSHObserver) (*SSHConnection, error) {
	config, err := m.store.Load()
	if err != nil {
		return nil, err
	}
	private, err := config.SSHPrivateKey(sshKey)
	if err != nil {
		return nil, err
	}
	return m.OpenSSH(alias, user, clientKey, password, "", fingerprint, private, output)
}

type sshOutput struct{ output SSHObserver }

func (s sshOutput) Write(data []byte) (int, error) {
	s.output.OnOutput(data)
	return len(data), nil
}
