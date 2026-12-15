package main

import (
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"portrait/build/internal/buildutil"
)

// patchANet keeps interface enumeration but removes optional writes to private
// Go IPv6 zone caches. Numeric IPv6 scope IDs continue to work on Android.
func patchANet(source string) (string, error) {
	startMarker := "// An ipv6ZoneCache"
	endMarker := "// If the ifindex is zero"
	if strings.Count(source, startMarker) != 1 || strings.Count(source, endMarker) != 1 {
		return "", fmt.Errorf("anet cache declarations changed; review the compatibility patch")
	}
	start, end := strings.Index(source, startMarker), strings.Index(source, endMarker)
	if end <= start {
		return "", fmt.Errorf("anet cache declarations are out of order")
	}
	source = source[:start] + source[end:]
	cache := "\tif len(ift) != 0 {\n\t\tzoneCache.update(ift, true)\n\t\tzoneCacheX.update(ift, true)\n\t}\n"
	var err error
	source, err = buildutil.ReplaceExact(source, cache, "", 2)
	if err != nil {
		return "", err
	}
	for _, line := range []string{"\t\"sync\"\n", "\t\"time\"\n"} {
		source, err = buildutil.ReplaceExact(source, line, "", 1)
		if err != nil {
			return "", err
		}
	}
	if strings.Contains(source, "go:linkname") || strings.Contains(source, "zoneCache") {
		return "", fmt.Errorf("anet still references private zone caches after patching")
	}
	formatted, err := format.Source([]byte(source))
	if err != nil {
		return "", err
	}
	return string(formatted), nil
}

func prepareCompatibility(config buildutil.Config) error {
	module, err := buildutil.LookupModule(config.Root, "github.com/wlynxg/anet")
	if err != nil {
		return err
	}
	if module.Version != "v0.0.5" {
		return fmt.Errorf("review the anet compatibility patch before using %s", module.Version)
	}
	source, err := os.ReadFile(filepath.Join(module.Dir, "interface_android.go"))
	if err != nil {
		return err
	}
	patched, err := patchANet(string(source))
	if err != nil {
		return err
	}
	destination := filepath.Join(config.Output, "anet")
	entries, err := os.ReadDir(module.Dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			if err = buildutil.CopyFile(filepath.Join(module.Dir, entry.Name()), filepath.Join(destination, entry.Name())); err != nil {
				return err
			}
		}
	}
	if err = buildutil.WriteFile(filepath.Join(destination, "interface_android.go"), []byte(patched), 0644); err != nil {
		return err
	}
	mod, err := os.ReadFile(filepath.Join(config.Root, "go.mod"))
	if err != nil {
		return err
	}
	mod = append(mod, []byte("\nreplace github.com/wlynxg/anet => "+strconv.Quote(filepath.ToSlash(destination))+"\n")...)
	if err = buildutil.WriteFile(filepath.Join(config.Output, "android.mod"), mod, 0644); err != nil {
		return err
	}
	return buildutil.CopyFile(filepath.Join(config.Root, "go.sum"), filepath.Join(config.Output, "android.sum"))
}
