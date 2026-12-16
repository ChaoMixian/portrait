package desktop

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrefsDefaultsAndPersistence(t *testing.T) {
	dir := t.TempDir()
	store := loadPrefs(dir)
	if got := store.Get(); got != defaultPrefs() {
		t.Fatalf("defaults = %+v", got)
	}
	saved, err := store.Update(Prefs{WindowMode: "bogus", NotchEvents: false, GlobalShortcut: true})
	if err != nil {
		t.Fatal(err)
	}
	if saved.WindowMode != WindowModeEmbedded || saved.NotchEvents {
		t.Fatalf("normalized = %+v", saved)
	}
	if _, err := store.Update(Prefs{WindowMode: WindowModeNative}); err != nil {
		t.Fatal(err)
	}
	reloaded := loadPrefs(dir).Get()
	if reloaded.WindowMode != WindowModeNative || reloaded.NotchEvents || reloaded.GlobalShortcut {
		t.Fatalf("reloaded = %+v", reloaded)
	}
}

func TestPrefsMissingFieldsKeepDefaults(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, prefsFileName), []byte(`{"windowMode":"native"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := loadPrefs(dir).Get()
	if got.WindowMode != WindowModeNative || !got.NotchEvents || !got.GlobalShortcut {
		t.Fatalf("got %+v", got)
	}
}

func TestPrefsWithoutDataDirStayInMemory(t *testing.T) {
	store := loadPrefs("")
	if _, err := store.Update(Prefs{WindowMode: WindowModeNative}); err != nil {
		t.Fatal(err)
	}
	if store.Get().WindowMode != WindowModeNative {
		t.Fatal("in-memory update lost")
	}
}
