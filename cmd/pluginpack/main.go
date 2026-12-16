// pluginpack creates the immutable archive uploaded to Portrait. Dependencies
// must already be vendored/bundled; installation never runs package scripts.
package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"portrait/internal/plugin"
	sdkassets "portrait/packages"
)

func main() {
	src := flag.String("src", "", "plugin source directory")
	out := flag.String("out", "", "output zip")
	flag.Parse()
	if *src == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/pluginpack -src plugins/monitor -out /tmp/monitor.zip")
		os.Exit(2)
	}
	if err := pack(*src, *out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func pack(src, out string) error {
	files := map[string][]byte{}
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		rel, e := filepath.Rel(src, p)
		if e != nil {
			return e
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinks are not supported: %s", p)
		}
		b, e := os.ReadFile(p)
		if e == nil {
			files[rel] = b
		}
		return e
	})
	if err != nil {
		return err
	}
	sdk, err := sdkassets.Files.ReadFile("plugin-sdk/index.ts")
	if err != nil {
		return err
	}
	files["sdk/index.ts"] = sdk
	raw, err := plugin.Archive(files)
	if err != nil {
		return err
	}
	temp, err := os.MkdirTemp("", "portrait-pack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	packages, err := plugin.OpenPackages(temp)
	if err != nil {
		return err
	}
	pkg, err := packages.Install(raw)
	if err != nil {
		return err
	}
	if err = os.WriteFile(out, raw, 0600); err != nil {
		return err
	}
	fmt.Printf("%s %s %d %s\n", pkg.Manifest.ID, pkg.Manifest.Version, pkg.Manifest.Build, pkg.Digest)
	return nil
}
