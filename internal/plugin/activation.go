package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// A last-good activation is local execution history, not competing mesh intent.
// Falling back never edits the replicated desired version.
type activation struct {
	Digest string          `json:"digest"`
	Config json.RawMessage `json:"config,omitempty"`
}

func (m *Manager) activationPath(node, id string) string {
	return filepath.Join(m.opts.DataDir, "plugins", "activations", node, id+".json")
}
func (m *Manager) previous(node, id, digest string) *activation {
	b, err := os.ReadFile(m.activationPath(node, id))
	if err != nil {
		return nil
	}
	var a activation
	if json.Unmarshal(b, &a) != nil || a.Digest == digest {
		return nil
	}
	p, err := m.Packages.Get(a.Digest)
	if err != nil || p.Manifest.ID != id {
		return nil
	}
	return &a
}
func (r *runner) remember() {
	if r.pkg.Digest != r.deployment.Digest {
		return
	}
	path := r.manager.activationPath(r.node, r.pkg.Manifest.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		r.log(err.Error())
		return
	}
	if err := atomicJSON(path, activation{Digest: r.pkg.Digest, Config: r.executionConfig}); err != nil {
		r.log(err.Error())
	}
}
