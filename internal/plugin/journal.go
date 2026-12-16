package plugin

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// atomicJSON makes a journal transition durable before an external action begins.
func atomicJSON(path string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".journal-")
	if err != nil {
		return err
	}
	temp := f.Name()
	defer os.Remove(temp)
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(temp, path); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		dir, e := os.Open(filepath.Dir(path))
		if e != nil {
			return e
		}
		defer dir.Close()
		return dir.Sync()
	}
	return nil
}

type taskLock struct {
	mu   sync.Mutex
	refs int
}

func (m *Manager) lockTask(key string) func() {
	m.tasksMu.Lock()
	lock := m.taskLocks[key]
	if lock == nil {
		lock = &taskLock{}
		m.taskLocks[key] = lock
	}
	lock.refs++
	m.tasksMu.Unlock()
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		m.tasksMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(m.taskLocks, key)
		}
		m.tasksMu.Unlock()
	}
}
func (m *Manager) localTask(id string) (Task, error) {
	if !validID.MatchString(id) {
		return Task{}, errors.New("invalid task ID")
	}
	node := m.opts.Self()
	b, err := os.ReadFile(filepath.Join(m.opts.DataDir, "plugins", "tasks", node, id+".json"))
	if err != nil {
		return Task{}, err
	}
	var task Task
	if err = json.Unmarshal(b, &task); err != nil {
		return Task{}, err
	}
	if task.State == "running" {
		m.tasksMu.Lock()
		active := m.taskLocks[node+"/"+id] != nil
		m.tasksMu.Unlock()
		if !active {
			task.State = "indeterminate"
			task.Error = "executor interrupted; inspect resource before retrying"
		}
	}
	return task, nil
}
