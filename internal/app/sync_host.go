package app

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const syncStartTimeout = 45 * time.Second

// StartSyncHost serves one sync session through a temporary tailcat server.
// tailcat forwards the server's port to a loopback listener with the same
// port number, and anyone holding the ticket's address may connect; the
// ticket's secret authenticates the session itself.
func (s Store) StartSyncHost() (*SyncHost, error) {
	c, err := s.Load()
	if err != nil {
		return nil, err
	}
	if c.DeviceName == "" {
		return nil, errors.New("set a device name before syncing")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	secret := make([]byte, syncSecretBytes)
	if _, err := rand.Read(secret); err != nil {
		ln.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "tailcat", "serve", "--key=new", "--json", strconv.Itoa(port))
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 2 * time.Second
	reader, writer := io.Pipe()
	cmd.Stdout = writer
	if err := cmd.Start(); err != nil {
		cancel()
		ln.Close()
		return nil, errors.New("cannot start tailcat; check installation")
	}
	address := make(chan string, 1)
	scanned := make(chan struct{})
	go func() {
		defer close(scanned)
		defer close(address)
		scanner := bufio.NewScanner(reader)
		sent := false
		for scanner.Scan() {
			var record struct {
				ListenAddr string `json:"listenAddr"`
			}
			if !sent && json.Unmarshal(scanner.Bytes(), &record) == nil && record.ListenAddr != "" {
				address <- record.ListenAddr
				sent = true
			}
		}
	}()
	stop := func() {
		cancel()
		_ = cmd.Wait()
		writer.Close()
		<-scanned
	}
	var addr string
	select {
	case addr = <-address:
	case <-time.After(syncStartTimeout):
	}
	if validateAlias(Remote{Type: aliasTC, Value: addr}) != nil {
		stop()
		ln.Close()
		return nil, errors.New("tailcat did not start a server; check the network and tailcat installation")
	}
	ticket := SyncTicket{Port: uint16(port), Secret: secret, Address: addr}
	return newSyncHost(s, ln, ticket, s.runningAddresses, stop), nil
}

// syncCommand hosts a session from the CLI, asking for a device name first
// when none is set and for confirmation before changing this device.
func (s Store) syncCommand(in io.Reader, out io.Writer) error {
	return s.syncCommandWith(in, out, s.StartSyncHost)
}

func (s Store) syncCommandWith(in io.Reader, out io.Writer, start func() (*SyncHost, error)) error {
	input := bufio.NewReader(in)
	c, err := s.Load()
	if err != nil {
		return err
	}
	if c.DeviceName == "" {
		suggested := DefaultDeviceName()
		fmt.Fprintf(out, "Name this device for other devices [%s]: ", suggested)
		line, err := input.ReadString('\n')
		if err != nil && line == "" {
			return errors.New("a device name is required; set one with: tailchase device name NAME")
		}
		name := strings.TrimSpace(line)
		if name == "" {
			name = suggested
		}
		if err := s.SetDeviceName(name); err != nil {
			return err
		}
	}
	fmt.Fprintln(out, "Starting a temporary tailcat server…")
	h, err := start()
	if err != nil {
		return err
	}
	defer h.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	lines, err := syncQRLines(h.Ticket)
	if err != nil {
		return err
	}
	for _, line := range lines {
		fmt.Fprintf(out, "\x1b[38;5;16;48;5;231m%s\x1b[0m\n", line)
	}
	fmt.Fprintf(out, "\nScan in Tailchase for Android: Menu → Sync with QR.\nOr enter this code there: %s\nExpires at %s. Press Ctrl+C to cancel.\n", h.Ticket, h.Expires.Format("15:04"))
	for {
		select {
		case <-ctx.Done():
			return errors.New("sync cancelled")
		case e, ok := <-h.Events():
			if !ok {
				return nil
			}
			switch e.Kind {
			case SyncConnected:
				fmt.Fprintf(out, "Connected to %s. Resolve any conflicts on %s.\n", e.Device, e.Device)
			case SyncProposal:
				fmt.Fprintf(out, "%s proposes these changes to this device:\n", e.Device)
				for _, change := range e.Changes {
					fmt.Fprintln(out, "  "+change)
				}
				fmt.Fprint(out, "Apply them? [y/N]: ")
				line, _ := input.ReadString('\n')
				answer := strings.ToLower(strings.TrimSpace(line))
				h.Decide(answer == "y" || answer == "yes")
			case SyncApplied:
				fmt.Fprintf(out, "Applied here: %s. Waiting for %s…\n", e.Message, e.Device)
			case SyncFinished:
				fmt.Fprintln(out, e.Message)
			case SyncFailed:
				return e.Err
			}
		}
	}
}

// runningAddresses reports the daemon's live serve addresses by service name.
func (s Store) runningAddresses() map[string]string {
	out := map[string]string{}
	r, err := s.runtime()
	if err != nil {
		return out
	}
	for id, address := range r.Addresses {
		if r.Services[id].State == "running" {
			out[id] = address
		}
	}
	return out
}

// syncQRLines draws a QR code with half blocks, two text rows per line and a
// two-module quiet zone. Dark modules are drawn with foreground blocks, so the
// lines must be shown dark on light.
func syncQRLines(text string) ([]string, error) {
	q, err := qrcode.New(text, qrcode.Low)
	if err != nil {
		return nil, err
	}
	q.DisableBorder = true
	bits := q.Bitmap()
	const quiet = 2
	size := len(bits) + 2*quiet
	dark := func(x, y int) bool {
		x, y = x-quiet, y-quiet
		return y >= 0 && y < len(bits) && x >= 0 && x < len(bits[y]) && bits[y][x]
	}
	lines := []string{}
	for y := 0; y < size; y += 2 {
		var b strings.Builder
		for x := 0; x < size; x++ {
			switch top, bottom := dark(x, y), dark(x, y+1); {
			case top && bottom:
				b.WriteRune('█')
			case top:
				b.WriteRune('▀')
			case bottom:
				b.WriteRune('▄')
			default:
				b.WriteByte(' ')
			}
		}
		lines = append(lines, b.String())
	}
	return lines, nil
}
