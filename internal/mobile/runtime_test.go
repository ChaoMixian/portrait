package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"portrait/internal/meshtun"
)

func TestPacketFlowBoundariesAndShutdown(t *testing.T) {
	flow := NewPacketFlow()
	source := []byte{0x45, 1, 2, 3}
	if _, err := flow.Input(source); err != nil {
		t.Fatal(err)
	}
	source[1] = 9
	buffer := make([]byte, 64)
	n, err := flow.Read(buffer)
	if err != nil || n != 4 || buffer[1] != 1 {
		t.Fatalf("packet not copied: %v %v", buffer[:n], err)
	}
	_, _ = flow.Input([]byte{1, 2, 3})
	if _, err = flow.Read(make([]byte, 2)); !errors.Is(err, io.ErrShortBuffer) {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := flow.Read(buffer); done <- err }()
	_ = flow.Close()
	_ = flow.Close()
	select {
	case err := <-done:
		if !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not unblock reader")
	}
	if _, err = flow.Write(source); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func TestRuntimeCancelPendingConfiguration(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	runtime := &Runtime{ctx: ctx}
	done := make(chan error, 1)
	go func() {
		_, err := runtime.open(meshtun.InterfaceConfig{Address: netip.MustParseAddr("100.64.0.2"), Prefix: netip.MustParsePrefix("100.64.0.0/10"), MTU: 1500})
		done <- err
	}()
	deadline := time.Now().Add(time.Second)
	var request VPNRequest
	for request.ID == 0 && time.Now().Before(deadline) {
		_ = json.Unmarshal([]byte(runtime.RequestJSON()), &request)
		time.Sleep(time.Millisecond)
	}
	if request.ID == 0 {
		cancel()
		t.Fatal("configuration request not published")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel blocked")
	}
	stale := NewPacketFlow()
	if runtime.Attach(request.ID, stale, nil) || !stale.Closed() {
		t.Fatal("stale attachment was not rejected and closed")
	}
}

func TestRuntimeStartStop(t *testing.T) {
	var runtime Runtime
	dir := t.TempDir()
	runtime.Start(dir)
	defer runtime.Stop()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var request VPNRequest
		_ = json.Unmarshal([]byte(runtime.RequestJSON()), &request)
		if request.ID != 0 {
			runtime.Attach(request.ID, nil, errors.New("test: VPN consent declined"))
		}
		if _, err := ReadConnection(dir); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	connection, err := ReadConnection(dir)
	if err != nil {
		t.Fatalf("start failed: %v (%s)", err, runtime.Error())
	}
	req, _ := http.NewRequest("GET", connection.URL+"/api/topology", nil)
	req.Header.Set("Authorization", "Bearer "+connection.Token)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != 200 {
		t.Errorf("topology status %d", response.StatusCode)
	}
	done := make(chan struct{})
	go func() { runtime.Stop(); runtime.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown blocked")
	}
	if _, err = os.Stat(filepath.Join(dir, ConnectionFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale connection descriptor remains")
	}
}
