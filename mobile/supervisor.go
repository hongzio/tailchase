package mobile

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/hongzio/tailchase/internal/app"
)

type serviceStatus struct {
	State     string   `json:"state"`
	Error     string   `json:"error,omitempty"`
	Address   string   `json:"address,omitempty"`
	Listeners []string `json:"listeners,omitempty"`
}

type worker struct {
	signature string
	cancel    context.CancelFunc
	done      chan struct{}
}

type supervisor struct {
	cancel context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	status map[string]serviceStatus
}

func (m *Manager) StartDaemon() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.daemon == nil {
		ctx, cancel := context.WithCancel(context.Background())
		d := &supervisor{cancel: cancel, done: make(chan struct{}), status: map[string]serviceStatus{}}
		m.daemon = d
		go d.run(ctx, m.store)
	}
}

func (m *Manager) StopDaemon() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d := m.daemon; d != nil {
		d.cancel()
		<-d.done
		m.daemon = nil
	}
}

func (d *supervisor) snapshot() map[string]serviceStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	status := make(map[string]serviceStatus, len(d.status))
	for name, state := range d.status {
		status[name] = state
	}
	return status
}

func (d *supervisor) update(name string, state serviceStatus) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if state.State == "" {
		delete(d.status, name)
	} else {
		d.status[name] = state
	}
}

func (d *supervisor) run(ctx context.Context, store app.Store) {
	defer close(d.done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	workers := map[string]worker{}
	defer func() {
		for _, w := range workers {
			w.cancel()
		}
		for _, w := range workers {
			<-w.done
		}
	}()
	for ctx.Err() == nil {
		d.reconcile(ctx, store, workers)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (d *supervisor) reconcile(ctx context.Context, store app.Store, workers map[string]worker) {
	c, err := store.Load()
	if err != nil {
		for _, w := range workers {
			w.cancel()
		}
		d.update("", serviceStatus{State: "blocked", Error: err.Error()})
		return
	}
	d.update("", serviceStatus{})
	type desired struct {
		spec      app.EmbeddedService
		signature string
	}
	wanted := map[string]desired{}
	blocked := map[string]string{}
	for name, v := range c.Services {
		if !v.Enabled {
			continue
		}
		spec, err := store.EmbeddedService(c, v)
		if err != nil {
			blocked[name] = err.Error()
			continue
		}
		data, err := json.Marshal(spec)
		if err != nil {
			blocked[name] = "Invalid service configuration"
			continue
		}
		wanted[name] = desired{spec, string(data)}
	}
	for name, w := range workers {
		select {
		case <-w.done:
			delete(workers, name)
			d.update(name, serviceStatus{})
			continue
		default:
		}
		if wanted[name].signature == w.signature {
			continue
		}
		w.cancel()
		select {
		case <-w.done:
			delete(workers, name)
			d.update(name, serviceStatus{})
		default:
			d.update(name, serviceStatus{State: "stopping"})
		}
	}
	for name := range d.snapshot() {
		if _, active := workers[name]; !active {
			d.update(name, serviceStatus{})
		}
	}
	for name, message := range blocked {
		if _, active := workers[name]; !active {
			d.update(name, serviceStatus{State: "blocked", Error: message})
		}
	}
	for name, config := range wanted {
		if _, active := workers[name]; active {
			continue
		}
		workCtx, cancel := context.WithCancel(ctx)
		w := worker{signature: config.signature, cancel: cancel, done: make(chan struct{})}
		workers[name] = w
		d.update(name, serviceStatus{State: "starting"})
		go func() {
			defer close(w.done)
			for workCtx.Err() == nil {
				report := func(state serviceStatus) {
					if workCtx.Err() == nil {
						d.update(name, state)
					}
				}
				report(serviceStatus{State: "starting"})
				err := runService(workCtx, store.Dir, name, config.spec, report)
				if workCtx.Err() != nil {
					return
				}
				message := "Service stopped unexpectedly"
				if err != nil {
					message = err.Error()
				}
				report(serviceStatus{State: "retrying", Error: message})
				select {
				case <-workCtx.Done():
					return
				case <-time.After(5 * time.Second):
				}
			}
		}()
	}
}
