package buildutil

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func WriteFile(path string, data []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	// Source module-cache files may be read-only. Only change the copy's mode.
	if err := os.Chmod(path, mode); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(path, data, mode)
}

func CopyFile(source, destination string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	return WriteFile(destination, data, 0644)
}

func CopyTree(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			if err = os.MkdirAll(target, 0755); err != nil {
				return err
			}
			return os.Chmod(target, 0755)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unsupported template file %s", path)
		}
		return CopyFile(path, target)
	})
}

func CopyGlob(pattern, destination string) error {
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return err
	}
	if len(matches) == 0 {
		return fmt.Errorf("no template files matched %s", pattern)
	}
	for _, path := range matches {
		if err = CopyFile(path, filepath.Join(destination, filepath.Base(path))); err != nil {
			return err
		}
	}
	return nil
}

// ReplaceExact rejects upstream template drift instead of silently producing a
// host missing required application settings or integration code.
func ReplaceExact(text, old, replacement string, count int) (string, error) {
	if found := strings.Count(text, old); found != count {
		return "", fmt.Errorf("template marker %q: found %d occurrences, expected %d", old, found, count)
	}
	return strings.ReplaceAll(text, old, replacement), nil
}

func PatchFile(path, old, replacement string, count int) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	patched, err := ReplaceExact(string(data), old, replacement, count)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return WriteFile(path, []byte(patched), 0644)
}
