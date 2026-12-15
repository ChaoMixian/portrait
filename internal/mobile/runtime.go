// Package mobile owns the node inside the platform VPN service. The Wails UI
// has a separate lifecycle (and, on iOS, a separate process).
package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"portrait/internal/app"
	"portrait/internal/meshtun"
)

type VPNRequest struct {
	ID      uint64
	Address string
	Route   string
	Prefix  int
	MTU     uint32
}
type attachment struct {
	packets io.ReadWriteCloser
	err     error
}

// Runtime serializes service starts and hands native configuration requests to
// the host without calling platform UI APIs from arbitrary Go threads.
type Runtime struct {
	lifecycle sync.Mutex
	mu        sync.Mutex
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	node      *app.App
	request   VPNRequest
	nextID    uint64
	pending   chan attachment
	lastError string
}

func (r *Runtime) Start(dir string) {
	if !filepath.IsAbs(dir) {
		r.setError(errors.New("mobile: an absolute app-private data directory is required"))
		return
	}
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	r.mu.Lock()
	if r.cancel != nil {
		r.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.ctx, r.cancel = ctx, cancel
	r.done = make(chan struct{})
	done := r.done
	r.lastError = ""
	r.mu.Unlock()
	go func() {
		defer close(done)
		node, _, err := app.Start(ctx, app.Options{DataDir: dir, UIAddr: "127.0.0.1:0", MeshAddr: "0.0.0.0:0", DisableShell: true, EmbeddedUI: true, OpenTUN: r.open})
		if err != nil {
			r.setError(err)
			return
		}
		gateway, err := NewGateway(node.OwnerHandler())
		if err != nil {
			_ = node.Close()
			r.setError(err)
			return
		}
		if err = gateway.Publish(dir); err != nil {
			_ = gateway.Close()
			_ = node.Close()
			r.setError(err)
			return
		}
		r.mu.Lock()
		r.node = node
		r.mu.Unlock()
		<-ctx.Done()
		_ = os.Remove(filepath.Join(dir, ConnectionFile))
		_ = gateway.Close()
		_ = node.Close()
		r.mu.Lock()
		r.node = nil
		r.mu.Unlock()
	}()
}

func (r *Runtime) setError(err error) { r.mu.Lock(); r.lastError = err.Error(); r.mu.Unlock() }
func (r *Runtime) Error() string      { r.mu.Lock(); defer r.mu.Unlock(); return r.lastError }
func (r *Runtime) Stop() {
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
	r.mu.Lock()
	r.cancel = nil
	r.ctx = nil
	r.done = nil
	r.mu.Unlock()
}
func (r *Runtime) open(config meshtun.InterfaceConfig) (io.ReadWriteCloser, error) {
	r.mu.Lock()
	r.nextID++
	id := r.nextID
	r.request = VPNRequest{ID: id, Address: config.Address.String(), Route: config.Prefix.Masked().Addr().String(), Prefix: config.Prefix.Bits(), MTU: config.MTU}
	pending := make(chan attachment, 1)
	r.pending = pending
	ctx := r.ctx
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		if r.request.ID == id {
			r.request = VPNRequest{}
			r.pending = nil
		}
		r.mu.Unlock()
		select {
		case result := <-pending:
			if result.packets != nil {
				_ = result.packets.Close()
			}
		default:
		}
	}()
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	select {
	case result := <-pending:
		return result.packets, result.err
	case <-timer.C:
		return nil, errors.New("mobile: VPN configuration timed out; open the app to grant VPN permission")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (r *Runtime) RequestJSON() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, _ := json.Marshal(r.request)
	return string(data)
}

// Attach transfers packet-channel ownership, including on stale requests.
func (r *Runtime) Attach(id uint64, packets io.ReadWriteCloser, err error) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending != nil && r.request.ID == id {
		select {
		case r.pending <- attachment{packets, err}:
			r.pending = nil
			return true
		default:
		}
	}
	if packets != nil {
		_ = packets.Close()
	}
	return false
}

// RetryTUN is invoked only after the activity has returned from native consent.
func (r *Runtime) RetryTUN() {
	r.mu.Lock()
	node := r.node
	r.mu.Unlock()
	if node != nil && node.TUNState().Enabled {
		_, _ = node.SetTUNEnabled(true)
	}
}
