//go:build (linux) && !android && !ios

package screen

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type linuxDisplayEnv struct {
	waylandDisplay string
	xdgRuntimeDir  string
	x11Display     string
	xAuthority     string
}

func detectLinuxDisplay() linuxDisplayEnv {
	env := linuxDisplayEnv{
		waylandDisplay: strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")),
		xdgRuntimeDir:  strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")),
		x11Display:     strings.TrimSpace(os.Getenv("DISPLAY")),
		xAuthority:     strings.TrimSpace(os.Getenv("XAUTHORITY")),
	}
	if env.xdgRuntimeDir == "" {
		candidate := fmt.Sprintf("/run/user/%d", os.Getuid())
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			env.xdgRuntimeDir = candidate
		}
	}
	if env.waylandDisplay == "" && env.xdgRuntimeDir != "" {
		if matches, err := filepath.Glob(filepath.Join(env.xdgRuntimeDir, "wayland-*")); err == nil {
			for _, m := range matches {
				base := filepath.Base(m)
				if !strings.HasSuffix(base, ".lock") {
					env.waylandDisplay = base
					break
				}
			}
		}
	}
	if env.x11Display == "" {
		if matches, err := filepath.Glob("/tmp/.X11-unix/X*"); err == nil && len(matches) > 0 {
			var nums []int
			for _, m := range matches {
				raw := strings.TrimPrefix(filepath.Base(m), "X")
				if n, convErr := strconv.Atoi(raw); convErr == nil {
					nums = append(nums, n)
				}
			}
			sort.Ints(nums)
			if len(nums) > 0 {
				env.x11Display = ":" + strconv.Itoa(nums[0])
			}
		}
	}
	if env.xAuthority == "" {
		if home, err := os.UserHomeDir(); err == nil {
			candidate := filepath.Join(home, ".Xauthority")
			if _, err := os.Stat(candidate); err == nil {
				env.xAuthority = candidate
			}
		}
	}
	return env
}

func (e linuxDisplayEnv) cmdEnv() []string {
	out := append([]string(nil), os.Environ()...)
	if e.xdgRuntimeDir != "" {
		out = append(out, "XDG_RUNTIME_DIR="+e.xdgRuntimeDir)
	}
	if e.waylandDisplay != "" {
		out = append(out, "WAYLAND_DISPLAY="+e.waylandDisplay)
	}
	if e.x11Display != "" {
		out = append(out, "DISPLAY="+e.x11Display)
	}
	if e.xAuthority != "" {
		out = append(out, "XAUTHORITY="+e.xAuthority)
	}
	return out
}

// attachGraphicalSession fills the display variables a process started from
// SSH or a tty lacks. The user's compositor socket and session bus are still
// present under /run/user/<uid>, so Portrait can attach to the active
// desktop without being launched by it.
func (e linuxDisplayEnv) attachGraphicalSession() {
	if os.Getenv("XDG_RUNTIME_DIR") == "" && e.xdgRuntimeDir != "" {
		_ = os.Setenv("XDG_RUNTIME_DIR", e.xdgRuntimeDir)
	}
	if os.Getenv("WAYLAND_DISPLAY") == "" && e.waylandDisplay != "" {
		_ = os.Setenv("WAYLAND_DISPLAY", e.waylandDisplay)
	}
	if os.Getenv("XDG_SESSION_TYPE") == "" && e.waylandDisplay != "" {
		_ = os.Setenv("XDG_SESSION_TYPE", "wayland")
	}
	if os.Getenv("DISPLAY") == "" && e.x11Display != "" {
		_ = os.Setenv("DISPLAY", e.x11Display)
	}
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" && e.xdgRuntimeDir != "" {
		bus := filepath.Join(e.xdgRuntimeDir, "bus")
		if _, err := os.Stat(bus); err == nil {
			_ = os.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+bus)
		}
	}
}

// Available reports whether this Linux host has an active graphical display.
func Available() bool {
	env := detectLinuxDisplay()
	env.attachGraphicalSession()
	_, err := planckDisplays()
	return err == nil
}

func newPlatformBackend() (Backend, error) {
	env := detectLinuxDisplay()
	env.attachGraphicalSession()
	xdotoolPath, _ := exec.LookPath("xdotool")
	if _, derr := planckDisplays(); derr != nil {
		return nil, fmt.Errorf("screen: no graphical display or capture backend: %w", derr)
	}
	return newPlanckDesktopBackend("linux", func(ctx context.Context, text string) error {
		if xdotoolPath == "" || env.x11Display == "" || text == "" {
			return nil
		}
		cmd := exec.CommandContext(ctx, xdotoolPath, "type", "--clearmodifiers", "--delay", "0", text)
		cmd.Env = env.cmdEnv()
		return cmd.Run()
	}), nil
}

func platformDisplays() ([]DisplayInfo, error) { return planckDisplays() }

// platformWindows lists toplevels through the Wayland compositor when it
// offers ext-foreign-toplevel-list, and through EWMH (wmctrl) on X11.
func platformWindows() ([]WindowInfo, error) {
	if desk := waylandDesktop(); desk != nil {
		return waylandWindows(desk), nil
	}
	return x11Windows(), nil
}

func x11Windows() []WindowInfo {
	wmctrlPath, err := exec.LookPath("wmctrl")
	if err != nil {
		return []WindowInfo{}
	}
	env := detectLinuxDisplay()
	if env.x11Display == "" {
		return []WindowInfo{}
	}
	cmd := exec.Command(wmctrlPath, "-lGpx")
	cmd.Env = env.cmdEnv()
	out, err := cmd.Output()
	if err != nil {
		return []WindowInfo{}
	}
	windows := []WindowInfo{}
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 9 {
			continue
		}
		pid, _ := strconv.Atoi(fields[2])
		x, _ := strconv.Atoi(fields[3])
		y, _ := strconv.Atoi(fields[4])
		w, _ := strconv.Atoi(fields[5])
		h, _ := strconv.Atoi(fields[6])
		if w < 100 || h < 60 {
			continue
		}
		cls := fields[7]
		instance, class, _ := strings.Cut(cls, ".")
		win := WindowInfo{
			ID: fields[0], Title: strings.Join(fields[9:], " "), App: class, PID: pid,
			X: x, Y: y, Width: w, Height: h, OnScreen: true,
		}
		if e, ok := findDesktopEntry(class); ok {
			win.App, win.BundleID = e.Name, e.ID
		} else if e, ok := findDesktopEntry(instance); ok {
			win.App, win.BundleID = e.Name, e.ID
		}
		windows = append(windows, win)
	}
	return windows
}

func platformApps() ([]AppInfo, error) {
	entries := desktopEntries()
	apps := make([]AppInfo, 0, len(entries))
	for _, e := range entries {
		apps = append(apps, AppInfo{ID: e.ID, Name: e.Name, Path: e.Path, Icon: e.Icon})
	}
	return apps, nil
}

func launchPlatformApp(ctx context.Context, appID, appPath string) (string, error) {
	env := detectLinuxDisplay()
	env.attachGraphicalSession()
	id := strings.TrimSpace(appID)
	if id == "" && appPath != "" {
		id = strings.TrimSuffix(filepath.Base(appPath), ".desktop")
	}
	if id == "" {
		return "", errors.New("screen: app id is required")
	}
	gtkLaunch, err := exec.LookPath("gtk-launch")
	if err != nil {
		return "", errors.New("screen: gtk-launch is not installed")
	}
	cmd := exec.CommandContext(ctx, gtkLaunch, id)
	cmd.Env = env.cmdEnv()
	if err := cmd.Start(); err != nil {
		return "", err
	}
	go func() { _ = cmd.Wait() }()
	return id, nil
}

func platformAppHints(appID, appPath string) (bundleID string, hints []string) {
	key := strings.TrimSpace(appID)
	if key == "" && appPath != "" {
		key = strings.TrimSuffix(filepath.Base(appPath), ".desktop")
	}
	if key != "" {
		hints = append(hints, key)
	}
	e, ok := findDesktopEntry(key)
	if !ok && strings.HasSuffix(appPath, ".desktop") {
		e, _ = parseDesktopEntry(appPath)
		ok = e.Name != ""
	}
	if ok {
		bundleID = e.ID
		hints = append(hints, e.WMClass, e.Name, filepath.Base(firstField(e.Exec)))
	}
	return bundleID, hints
}
