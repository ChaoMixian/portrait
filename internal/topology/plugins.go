package topology

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"sort"
)

const EntryKindPlugin = "plugin-deployment"

var pluginIDPattern = regexp.MustCompile("^[a-z][a-z0-9.-]{0,63}$")
var digestPattern = regexp.MustCompile("^[a-f0-9]{64}$")

// PluginDeployment is replicated network-wide intent, never a process snapshot.
type PluginDeployment struct {
	Removed bool            `json:"removed,omitempty"`
	ID      string          `json:"id"`
	Digest  string          `json:"digest"`
	Enabled bool            `json:"enabled"`
	Config  json.RawMessage `json:"config,omitempty"`
}

func (d PluginDeployment) Validate() error {
	if d.Removed && d.Enabled {
		return errors.New("removed deployment cannot be enabled")
	}
	if !pluginIDPattern.MatchString(d.ID) || !digestPattern.MatchString(d.Digest) {
		return errors.New("invalid plugin ID or package digest")
	}
	if len(d.Config) > 65536 {
		return errors.New("deployment exceeds limits")
	}
	var config map[string]json.RawMessage
	if len(d.Config) > 0 && (json.Unmarshal(d.Config, &config) != nil || config == nil) {
		return errors.New("plugin config must be an object")
	}
	return nil
}
func (d PluginDeployment) Matches() bool {
	return d.Enabled && !d.Removed
}
func decodePluginDeployment(raw []byte) (PluginDeployment, error) {
	var d PluginDeployment
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil {
		return PluginDeployment{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return PluginDeployment{}, errors.New("plugin deployment has trailing JSON")
	}
	return d, nil
}
func (c *CRDT) PutPluginDeployment(d PluginDeployment) (CRDTEntry, error) {
	return c.putValue("plugin:"+d.ID, EntryKindPlugin, d)
}
func (c *CRDT) PluginDeployments() []PluginDeployment {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := []PluginDeployment{}
	for _, e := range c.entries {
		if e.Kind == EntryKindPlugin && !e.Deleted {
			if d, err := decodePluginDeployment(e.Value); err == nil {
				out = append(out, d)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
