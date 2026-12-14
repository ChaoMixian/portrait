//go:build windows

package screen

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modUser32               = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows         = modUser32.NewProc("EnumWindows")
	procIsWindowVisible     = modUser32.NewProc("IsWindowVisible")
	procGetWindowTextLength = modUser32.NewProc("GetWindowTextLengthW")
	procGetWindowText       = modUser32.NewProc("GetWindowTextW")
	procGetWindowRect       = modUser32.NewProc("GetWindowRect")
	procGetWindowThreadPID  = modUser32.NewProc("GetWindowThreadProcessId")
)

// Available reports that Windows can capture its desktop. Video goes through
// Planck's DXGI and hardware-encoder stack.
func Available() bool { return true }

func newPlatformBackend() (Backend, error) {
	return newPlanckDesktopBackend("windows", nil), nil
}

func platformDisplays() ([]DisplayInfo, error) { return planckDisplays() }

type winRect struct {
	Left, Top, Right, Bottom int32
}

func platformWindows() ([]WindowInfo, error) {
	var out []WindowInfo
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		if vis == 0 {
			return 1
		}
		n, _, _ := procGetWindowTextLength.Call(hwnd)
		if n == 0 {
			return 1
		}
		buf := make([]uint16, n+1)
		procGetWindowText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		title := syscall.UTF16ToString(buf)
		if strings.TrimSpace(title) == "" {
			return 1
		}
		var r winRect
		procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
		w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
		if w < 120 || h < 80 {
			return 1
		}
		var pid uint32
		procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		out = append(out, WindowInfo{
			ID:       strconv.FormatUint(uint64(hwnd), 10),
			Title:    title,
			App:      title,
			PID:      int(pid),
			X:        int(r.Left),
			Y:        int(r.Top),
			Width:    w,
			Height:   h,
			OnScreen: true,
		})
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return out, nil
}

func platformApps() ([]AppInfo, error) {
	var dirs []string
	if pd := os.Getenv("ProgramData"); pd != "" {
		dirs = append(dirs, filepath.Join(pd, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if ad := os.Getenv("AppData"); ad != "" {
		dirs = append(dirs, filepath.Join(ad, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	seen := make(map[string]bool)
	var apps []AppInfo
	for _, root := range dirs {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(d.Name()), ".lnk") {
				return nil
			}
			name := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
			lower := strings.ToLower(name)
			if strings.Contains(lower, "uninstall") || seen[lower] {
				return nil
			}
			seen[lower] = true
			apps = append(apps, AppInfo{ID: path, Name: name, Path: path})
			return nil
		})
	}
	sort.Slice(apps, func(i, j int) bool {
		return strings.ToLower(apps[i].Name) < strings.ToLower(apps[j].Name)
	})
	return apps, nil
}

func launchPlatformApp(ctx context.Context, appID, appPath string) (string, error) {
	target := strings.TrimSpace(appPath)
	if target == "" {
		target = strings.TrimSpace(appID)
	}
	if target == "" {
		return "", errors.New("screen: app path is required")
	}
	cmd := exec.CommandContext(ctx, "cmd", "/c", "start", "", target)
	if err := cmd.Start(); err != nil {
		return "", err
	}
	go func() { _ = cmd.Wait() }()
	return strings.TrimSuffix(filepath.Base(target), filepath.Ext(target)), nil
}

func platformAppHints(appID, appPath string) (bundleID string, hints []string) {
	target := strings.TrimSpace(appPath)
	if target == "" {
		target = strings.TrimSpace(appID)
	}
	if target == "" {
		return "", nil
	}
	name := strings.TrimSuffix(filepath.Base(target), filepath.Ext(target))
	if name != "" {
		hints = append(hints, name)
	}
	return "", hints
}
