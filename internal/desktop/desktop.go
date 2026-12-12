package desktop

import (
	"log/slog"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"portrait/brand"
)

const (
	defaultWidth     = 1280
	defaultHeight    = 840
	defaultMinWidth  = 900
	defaultMinHeight = 600
)

// Options configures the Wails v3 desktop shell.
type Options struct {
	Title         string
	URL           string
	StatusLabel   string
	Width         int
	Height        int
	MinWidth      int
	MinHeight     int
	StartHidden   bool
	RefreshStatus func() string
	OnShutdown    func()
}

// Run launches the native Wails v3 window and system tray, blocking until the
// user explicitly quits from the tray menu or application menu. Closing the
// window hides it to the system tray instead of exiting.
func Run(opts Options) error {
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = "Portrait"
	}
	width := opts.Width
	if width <= 0 {
		width = defaultWidth
	}
	height := opts.Height
	if height <= 0 {
		height = defaultHeight
	}
	minWidth := opts.MinWidth
	if minWidth <= 0 {
		minWidth = defaultMinWidth
	}
	minHeight := opts.MinHeight
	if minHeight <= 0 {
		minHeight = defaultMinHeight
	}
	statusLabel := strings.TrimSpace(opts.StatusLabel)
	if statusLabel == "" {
		statusLabel = "Portrait"
	}

	var quitting atomic.Bool
	stopRefresh := make(chan struct{})
	var stopOnce atomic.Bool
	stopTicker := func() {
		if stopOnce.CompareAndSwap(false, true) {
			close(stopRefresh)
		}
	}

	wailsApp := application.New(application.Options{
		Name:        "Portrait",
		Description: "Secure decentralized mesh networking",
		Icon:        brand.AppIconPNG,
		LogLevel:    slog.LevelError,
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		Windows: application.WindowsOptions{
			DisableQuitOnLastWindowClosed: true,
		},
		Linux: application.LinuxOptions{
			ProgramName: "portrait",
		},
		ShouldQuit: func() bool {
			quitting.Store(true)
			return true
		},
		OnShutdown: func() {
			stopTicker()
			if opts.OnShutdown != nil {
				opts.OnShutdown()
			}
		},
	})

	window := wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:      "main",
		Title:     title,
		URL:       opts.URL,
		Width:     width,
		Height:    height,
		MinWidth:  minWidth,
		MinHeight: minHeight,
		Hidden:    opts.StartHidden,
	})

	showWindow := func() {
		window.UnMinimise()
		window.Show()
		window.Focus()
	}

	// Closing the window hides it to the system tray; only Quit terminates the app.
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if quitting.Load() {
			return
		}
		event.Cancel()
		window.Hide()
	})

	wailsApp.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(_ *application.ApplicationEvent) {
		showWindow()
	})

	tray := wailsApp.SystemTray.New()
	tray.SetIcon(brand.TrayIconLightPNG)
	tray.SetDarkModeIcon(brand.TrayIconDarkPNG)
	tray.SetTooltip(title)

	trayMenu := wailsApp.NewMenu()
	statusItem := trayMenu.Add(statusLabel)
	statusItem.SetEnabled(false)
	trayMenu.AddSeparator()
	trayMenu.Add("Show Portrait").OnClick(func(_ *application.Context) {
		showWindow()
	})
	trayMenu.Add("Hide to Tray").OnClick(func(_ *application.Context) {
		window.Hide()
	})
	trayMenu.AddSeparator()
	trayMenu.Add("Quit Portrait").OnClick(func(_ *application.Context) {
		quitting.Store(true)
		wailsApp.Quit()
	})
	tray.SetMenu(trayMenu)
	if runtime.GOOS != "darwin" {
		tray.OnClick(showWindow)
		tray.OnRightClick(tray.OpenMenu)
	}

	if opts.RefreshStatus != nil {
		go func() {
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			last := statusLabel
			for {
				select {
				case <-stopRefresh:
					return
				case <-ticker.C:
					next := strings.TrimSpace(opts.RefreshStatus())
					if next != "" && next != last {
						last = next
						statusItem.SetLabel(next)
						trayMenu.Update()
					}
				}
			}
		}()
	}

	defer stopTicker()
	return wailsApp.Run()
}
