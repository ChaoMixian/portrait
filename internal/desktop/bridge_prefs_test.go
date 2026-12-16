package desktop

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"path/filepath"
	"strings"
	"testing"
)

func TestBridgeDesktopPrefs(t *testing.T) {
	bridge, err := NewBridge(filepath.Join(t.TempDir(), "absent.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()

	store := loadPrefs(t.TempDir())
	bridge.SetHooks(BridgeHooks{
		Prefs:    store.Get,
		SetPrefs: store.Update,
		Info: func(info *DesktopInfo) {
			info.NativeWindows = true
			info.QuickShortcut = quickShortcut
		},
	})

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	resp, err := client.Get(bridge.LaunchURL())
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	req, _ := http.NewRequest(http.MethodPut, bridge.BaseURL()+desktopPrefsPath, strings.NewReader(`{"windowMode":"native"}`))
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var saved Prefs
	if err := json.NewDecoder(resp.Body).Decode(&saved); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || saved.WindowMode != WindowModeNative || !saved.NotchEvents {
		t.Fatalf("PUT prefs = %d %+v", resp.StatusCode, saved)
	}

	resp, err = client.Get(bridge.BaseURL() + desktopInfoPath)
	if err != nil {
		t.Fatal(err)
	}
	var info DesktopInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if !info.NativeWindows || info.QuickShortcut != quickShortcut {
		t.Fatalf("info = %+v", info)
	}

	resp, err = http.Get(bridge.BaseURL() + desktopPrefsPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unauthenticated prefs status = %d", resp.StatusCode)
	}
}
