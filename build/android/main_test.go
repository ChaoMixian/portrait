package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"portrait/build/internal/buildutil"
)

func testConfig(t *testing.T) buildutil.Config {
	t.Helper()
	root, err := buildutil.FindRoot()
	if err != nil {
		t.Fatal(err)
	}
	module, err := buildutil.LookupModule(root, "github.com/wailsapp/wails/v3")
	if err != nil {
		t.Fatal(err)
	}
	return buildutil.Config{Root: root, Wails: filepath.Join(module.Dir, "internal/commands/build_assets"), Output: t.TempDir(), AppID: "io.example.mesh", Version: "2.3.4", Build: "123"}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestGenerateAndroidHost(t *testing.T) {
	config := testConfig(t)
	if err := config.Initialize("android"); err != nil {
		t.Fatal(err)
	}
	mirror := "https://repo.example.com/maven"
	if err := prepare(config, mirror); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(config.Output, "project")
	gradlePath := filepath.Join(project, "app/build.gradle")
	gradle := readFile(t, gradlePath)
	for _, want := range []string{"applicationId = 'io.example.mesh'", "versionName = '2.3.4'", "versionCode = 123", "minSdk = 26"} {
		if !strings.Contains(gradle, want) {
			t.Fatalf("Gradle missing %q", want)
		}
	}
	manifest := readFile(t, filepath.Join(project, "app/src/main/AndroidManifest.xml"))
	if !strings.Contains(manifest, "io.example.mesh.fileprovider") || strings.Contains(manifest, "PORTRAIT_APP_ID") {
		t.Fatal("application ID not applied to manifest")
	}
	bridgePath := filepath.Join(project, "app/src/main/java/com/wails/app/WailsBridge.java")
	bridge := readFile(t, bridgePath)
	if strings.Count(bridge, "String sharedPath =") != 1 {
		t.Fatal("file-share bridge was not inserted exactly once")
	}
	marker := filepath.Join(project, "app/build/preserve.txt")
	if err := buildutil.WriteFile(marker, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := prepare(config, mirror); err != nil {
		t.Fatal(err)
	}
	if readFile(t, marker) != "keep" || readFile(t, bridgePath) != bridge || readFile(t, gradlePath) != gradle {
		t.Fatal("regeneration changed the host or removed build state")
	}
}

func TestAndroidRejectsInvalidInputs(t *testing.T) {
	config := testConfig(t)
	for _, mirror := range []string{"http://repo.example.com", "https:", "https://user@repo.example.com"} {
		if err := prepare(config, mirror); err == nil {
			t.Fatalf("accepted invalid repository %q", mirror)
		}
	}
	config.AppID = "io.example';bad"
	if err := prepare(config, ""); err == nil {
		t.Fatal("accepted invalid application ID")
	}
	if got := gradleString("a'$value\\b\n"); got != "'a\\'$value\\\\b\\n'" {
		t.Fatalf("unsafe Gradle quoting %q", got)
	}
}

func TestANetCompatibilityPatch(t *testing.T) {
	config := testConfig(t)
	module, err := buildutil.LookupModule(config.Root, "github.com/wlynxg/anet")
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(module.Dir, "interface_android.go")
	source := readFile(t, sourcePath)
	if err = config.Initialize("android"); err != nil {
		t.Fatal(err)
	}
	if err = prepareCompatibility(config); err != nil {
		t.Fatal(err)
	}
	patched := readFile(t, filepath.Join(config.Output, "anet/interface_android.go"))
	if strings.Contains(patched, "go:linkname") || strings.Contains(patched, "zoneCache") {
		t.Fatal("private references remain")
	}
	if _, err = parser.ParseFile(token.NewFileSet(), "interface_android.go", patched, parser.AllErrors); err != nil {
		t.Fatal(err)
	}
	if source != readFile(t, sourcePath) {
		t.Fatal("module cache was modified")
	}
	if !strings.Contains(readFile(t, filepath.Join(config.Output, "android.mod")), filepath.ToSlash(config.Output)) {
		t.Fatal("compatibility module path missing")
	}
	for _, changed := range []string{strings.Replace(source, "// An ipv6ZoneCache", "// ChangedCache", 1), strings.Replace(source, "zoneCache.update(ift, true)", "changed()", 1)} {
		if _, err = patchANet(changed); err == nil {
			t.Fatal("accepted a changed upstream implementation")
		}
	}
}
