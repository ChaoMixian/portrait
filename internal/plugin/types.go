package plugin

import "encoding/json"

type Resource struct {
	Channels   []string        `json:"channels,omitempty"`
	ID         string          `json:"id"`
	Key        string          `json:"key"`
	Plugin     string          `json:"plugin"`
	Node       string          `json:"node"`
	Type       string          `json:"type"`
	Name       string          `json:"name"`
	UpdatedAt  int64           `json:"updatedAt"`
	ObservedAt int64           `json:"observedAt"`
	Stale      bool            `json:"stale"`
	Value      json.RawMessage `json:"value"`
	Actions    []string        `json:"actions,omitempty"`
}
type Instance struct {
	DesiredDigest string   `json:"desiredDigest"`
	RolledBack    bool     `json:"rolledBack,omitempty"`
	Plugin        string   `json:"plugin"`
	Node          string   `json:"node"`
	Digest        string   `json:"digest"`
	State         string   `json:"state"`
	Error         string   `json:"error,omitempty"`
	Restarts      int      `json:"restarts"`
	Logs          []string `json:"logs,omitempty"`
}
type NodeView struct {
	Platform   string     `json:"platform"`
	Arch       string     `json:"arch"`
	Node       string     `json:"node"`
	Name       string     `json:"name"`
	ObservedAt int64      `json:"observedAt"`
	Error      string     `json:"error,omitempty"`
	Instances  []Instance `json:"instances"`
	Resources  []Resource `json:"resources"`
}
type View struct {
	Nodes []NodeView `json:"nodes"`
}
type Invoke struct {
	TaskID     string          `json:"taskId"`
	ResourceID string          `json:"resourceId"`
	Action     string          `json:"action"`
	Input      json.RawMessage `json:"input,omitempty"`
}
type Task struct {
	ID      string          `json:"id"`
	State   string          `json:"state"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
	Request Invoke          `json:"request"`
}
