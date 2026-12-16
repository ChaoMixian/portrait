package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestConfigSchema(t *testing.T) {
	min, max := 1000.0, 10000.0
	m := Manifest{ConfigSchema: &ConfigSchema{Properties: map[string]ConfigProperty{"intervalMs": {Type: "integer", Default: json.RawMessage("2000"), Minimum: &min, Maximum: &max}}}}
	got, err := m.ComposeConfig(nil)
	if err != nil || string(got) != "{\"intervalMs\":2000}" {
		t.Fatal(string(got), err)
	}
	for _, raw := range []string{"null", "[]", "{\"extra\":1}", "{\"intervalMs\":999}", "{\"intervalMs\":1000.5}"} {
		if _, err = m.ComposeConfig(json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if _, err = m.ComposeConfig(json.RawMessage("{\"intervalMs\":1000}")); err != nil {
		t.Fatal(err)
	}
}
func TestDurableIndeterminateTask(t *testing.T) {
	dir := t.TempDir()
	m, err := New(Options{DataDir: dir, Self: func() string { return "node" }})
	if err != nil {
		t.Fatal(err)
	}
	request := Invoke{TaskID: "interrupted", ResourceID: "test/node/counter", Action: "increment"}
	record := Task{ID: request.TaskID, State: "running", Request: request}
	b, _ := json.Marshal(record)
	path := filepath.Join(dir, "plugins", "tasks", "node")
	if err = os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(path, "interrupted.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	task, err := m.invokeLocal(t.Context(), request)
	if err != nil || task.State != "indeterminate" {
		t.Fatal(task, err)
	}
}
