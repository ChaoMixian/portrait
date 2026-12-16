package app

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"strings"
	"time"

	"portrait/internal/plugin"
	"portrait/internal/topology"
	sdkassets "portrait/packages"
	builtin "portrait/plugins"
)

func (a *App) Plugins() *plugin.Manager { return a.plugins.Load() }
func (a *App) startPlugins() error {
	m, err := plugin.New(plugin.Options{DataDir: a.opts.DataDir, Self: a.SelfID, Snapshot: a.Snapshot,
		Deployments: func() []topology.PluginDeployment {
			_, crdt, _, _ := a.netState()
			if crdt == nil {
				return nil
			}
			return crdt.PluginDeployments()
		},
		Dial: func(ctx context.Context, node string, args any) (net.Conn, error) {
			_, _, _, ov := a.netState()
			if ov == nil {
				return nil, errors.New("mesh unavailable")
			}
			return ov.DialService(ctx, node, plugin.ServiceName, args)
		},
	})
	if err != nil {
		return err
	}
	entries, err := fs.ReadDir(builtin.Files, ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		files := map[string][]byte{}
		prefix := entry.Name() + "/"
		err = fs.WalkDir(builtin.Files, entry.Name(), func(p string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() {
				if p != entry.Name() && strings.HasPrefix(d.Name(), ".") {
					return fs.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			b, e := fs.ReadFile(builtin.Files, p)
			if e == nil {
				files[strings.TrimPrefix(p, prefix)] = b
			}
			return e
		})
		if err != nil {
			return err
		}
		sdk, e := fs.ReadFile(sdkassets.Files, "plugin-sdk/index.ts")
		if e != nil {
			return e
		}
		files["sdk/index.ts"] = sdk
		raw, e := plugin.Archive(files)
		if e != nil {
			return e
		}
		if e = m.AddBuiltin(raw); e != nil {
			return e
		}
	}
	if err = m.Start(); err != nil {
		return err
	}
	a.plugins.Store(m)
	return nil
}
func (a *App) PutPluginDeployment(d topology.PluginDeployment) error {
	if err := d.Validate(); err != nil {
		return err
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	m := a.Plugins()
	if m == nil {
		return errors.New("plugins unavailable")
	}
	// A removal tombstone must remain publishable when the package is missing,
	// corrupt or no longer available from any peer.
	if !d.Removed {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		defer cancel()
		p, err := m.Ensure(ctx, d.Digest)
		if err != nil {
			return err
		}
		if _, err := p.Manifest.ComposeConfig(d.Config); err != nil {
			return err
		}
		if p.Manifest.ID != d.ID {
			return errors.New("package identity mismatch")
		}
	}
	_, crdt, _, _ := a.netState()
	entry, err := crdt.PutPluginDeployment(d)
	if err != nil {
		return err
	}
	if err = a.commit(entry); err != nil {
		return err
	}
	a.notifyTopology()
	return nil
}
