//go:build (linux) && !android && !ios

package screen

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func platformAppIcon(appID, appPath, appIcon string) ([]byte, string, error) {
	iconName := strings.TrimSpace(appIcon)
	if iconName == "" && strings.HasSuffix(appPath, ".desktop") {
		e, _ := parseDesktopEntry(appPath)
		iconName = e.Icon
	}
	if iconName == "" {
		if e, ok := findDesktopEntry(appID); ok {
			iconName = e.Icon
		}
	}
	if iconName == "" {
		iconName = strings.TrimSpace(appID)
	}
	if iconName == "" {
		return nil, "", errors.New("screen: icon name is empty")
	}
	if filepath.IsAbs(iconName) {
		return readIconFile(iconName)
	}

	var roots, pixmaps []string
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, ".icons"))
	}
	for _, dir := range xdgDataDirs() {
		roots = append(roots, filepath.Join(dir, "icons"))
		pixmaps = append(pixmaps, filepath.Join(dir, "pixmaps"))
	}

	themes := []string{"hicolor", "Cosmic", "Adwaita", "Papirus", "breeze", "Yaru", "gnome"}
	sizes := []string{"128x128", "scalable", "256x256", "96x96", "64x64", "48x48", "512x512", "32x32"}
	exts := []string{".svg", ".png"}
	if ext := filepath.Ext(iconName); ext == ".png" || ext == ".svg" {
		exts = []string{""}
	}
	for _, root := range roots {
		for _, theme := range themes {
			for _, size := range sizes {
				for _, ext := range exts {
					if data, ct, err := readIconFile(filepath.Join(root, theme, size, "apps", iconName+ext)); err == nil {
						return data, ct, nil
					}
				}
			}
		}
	}
	for _, root := range pixmaps {
		for _, ext := range exts {
			if data, ct, err := readIconFile(filepath.Join(root, iconName+ext)); err == nil {
				return data, ct, nil
			}
		}
	}
	return nil, "", errors.New("screen: icon not found")
}

func readIconFile(path string) ([]byte, string, error) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > 1<<20 {
		return nil, "", errors.New("screen: icon not found")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".svg":
		return data, "image/svg+xml", nil
	case ".png":
		return data, "image/png", nil
	default:
		return nil, "", errors.New("screen: unsupported icon format")
	}
}
