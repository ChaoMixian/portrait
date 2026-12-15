package main

import (
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"portrait/build/internal/buildutil"
)

func TestXcodeEmbedsAndBuildsPacketTunnel(t *testing.T) {
	p, root, app := makeProject("/tmp/Portrait project", "io.example.mesh")
	if p.objects[root]["isa"] != "PBXProject" {
		t.Fatal("invalid root object")
	}
	targets := p.objects[root]["targets"].([]string)
	if len(targets) != 2 || targets[0] != app {
		t.Fatal("expected app and extension targets")
	}
	vpn := targets[1]
	dependencies := p.objects[app]["dependencies"].([]string)
	if len(dependencies) != 1 || p.objects[dependencies[0]]["target"] != vpn {
		t.Fatal("app does not depend on VPN target")
	}
	embedded := false
	for _, phase := range p.objects[app]["buildPhases"].([]string) {
		object := p.objects[phase]
		if object["isa"] == "PBXCopyFilesBuildPhase" {
			if object["dstSubfolderSpec"] != 13 {
				t.Fatal("extension not installed in PlugIns")
			}
			files := object["files"].([]string)
			embedded = len(files) == 1 && p.objects[files[0]]["fileRef"] == p.objects[vpn]["productReference"]
		}
	}
	if !embedded {
		t.Fatal("VPN product not embedded in app")
	}
	for _, target := range targets {
		phases := p.objects[target]["buildPhases"].([]string)
		first := p.objects[phases[0]]
		if first["isa"] != "PBXShellScriptBuildPhase" || len(first["outputPaths"].([]string)) != 1 {
			t.Fatal("Go archive must be generated before native linking")
		}
	}
}

func TestGenerateIOSMetadataAndProject(t *testing.T) {
	root, err := buildutil.FindRoot()
	if err != nil {
		t.Fatal(err)
	}
	module, err := buildutil.LookupModule(root, "github.com/wailsapp/wails/v3")
	if err != nil {
		t.Fatal(err)
	}
	config := buildutil.Config{Root: root, Wails: filepath.Join(module.Dir, "internal/commands/build_assets"), Output: t.TempDir(), AppID: "io.example.mesh", AppGroup: "group.io.example.mesh", Version: "2.3.4", Build: "123"}
	if err = config.Initialize("ios"); err != nil {
		t.Fatal(err)
	}
	if err = prepare(config); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(config.Output, "project")
	for _, name := range []string{"App-Info.plist", "VPN-Info.plist", "App.entitlements", "VPN.entitlements", "Portrait.xcodeproj/xcshareddata/xcschemes/Portrait.xcscheme"} {
		data, err := os.ReadFile(filepath.Join(project, name))
		if err != nil {
			t.Fatal(err)
		}
		decoder := xml.NewDecoder(bytes.NewReader(data))
		for {
			_, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if strings.HasSuffix(name, "Info.plist") {
			for _, want := range []string{"<string>2.3.4</string>", "<string>123</string>", "<string>group.io.example.mesh</string>"} {
				if !bytes.Contains(data, []byte(want)) {
					t.Fatalf("%s missing %s", name, want)
				}
			}
		}
	}
	path := filepath.Join(project, "Portrait.xcodeproj/project.pbxproj")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = prepare(config); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("project IDs or serialization changed on regeneration")
	}
}
