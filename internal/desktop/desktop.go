package desktop

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"portrait/brand"
	"portrait/internal/i18n"
	"portrait/internal/topology"
)

const (
	defaultWidth        = 1280
	defaultHeight       = 840
	defaultMinWidth     = 900
	defaultMinHeight    = 600
	autostartIdentifier = "io.portrait.mesh"
)

// Options configures the Wails v3 desktop shell.
type Options struct {
	Title         string
	URL           string
	BrowserURL    string
	DataDir       string
	AutostartArgs []string
	StatusLabel   string
	Width         int
	Height        int
	MinWidth      int
	MinHeight     int
	StartHidden   bool
	Bridge        *Bridge
	Elevation     ElevationConfig
	RefreshStatus func() string
	GetTUNState   func() (topology.TUNState, error)
	SetTUNEnabled func(enabled bool) (topology.TUNState, error)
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
	var hideMainWindow func()
	stopTicker := func() {
		if stopOnce.CompareAndSwap(false, true) {
			close(stopRefresh)
		}
	}

	windowsOpts := application.WindowsOptions{
		DisableQuitOnLastWindowClosed: true,
	}
	if strings.TrimSpace(opts.DataDir) != "" {
		windowsOpts.WebviewUserDataPath = filepath.Join(opts.DataDir, "webview2")
	}

	// A macOS bundle with Resources/Assets.car (built from
	// build/darwin/AppIcon.icon) lets the system pick the light, dark and
	// tinted variants. Setting an icon at runtime replaces that image with a
	// single static bitmap, so only skip it when the compiled icon is present.
	var appIcon []byte = brand.AppIconPNG
	if runtime.GOOS == "darwin" {
		if exe, err := os.Executable(); err == nil {
			if _, err := os.Stat(filepath.Join(filepath.Dir(exe), "..", "Resources", "Assets.car")); err == nil {
				appIcon = nil
			}
		}
	}

	frameless := runtime.GOOS == "windows" || runtime.GOOS == "linux"
	wailsApp := application.New(application.Options{
		Name:        "Portrait",
		Description: "Secure decentralized mesh networking",
		Icon:        appIcon,
		LogLevel:    slog.LevelError,
		Flags:       map[string]any{"portraitFrameless": frameless},
		RawMessageHandler: func(window application.Window, message string, source *application.OriginInfo) {
			if frameless && source != nil && opts.Bridge != nil {
				opts.Bridge.handleWindowMessage(window, message, source.Origin)
			}
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		Windows: windowsOpts,
		Linux: application.LinuxOptions{
			ProgramName: "portrait",
		},
		ShouldQuit: func() bool {
			quitting.Store(true)
			if hideMainWindow != nil {
				hideMainWindow()
			}
			return true
		},
		OnShutdown: func() {
			stopTicker()
			if hideMainWindow != nil {
				hideMainWindow()
			}
			if opts.OnShutdown != nil {
				done := make(chan struct{})
				go func() {
					defer close(done)
					opts.OnShutdown()
				}()
				select {
				case <-done:
				case <-time.After(8 * time.Second):
					slog.Error("desktop: shutdown cleanup timed out")
				}
			}
		},
	})

	bgType := application.BackgroundTypeSolid
	if runtime.GOOS == "darwin" {
		bgType = application.BackgroundTypeTranslucent
	}

	window := wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:           "main",
		Title:          title,
		URL:            opts.URL,
		Width:          width,
		Height:         height,
		MinWidth:       minWidth,
		MinHeight:      minHeight,
		Hidden:         opts.StartHidden,
		Frameless:      frameless,
		BackgroundType: bgType,
		Mac: application.MacWindow{
			TitleBar:                application.MacTitleBarHiddenInset,
			Backdrop:                application.MacBackdropTranslucent,
			InvisibleTitleBarHeight: 38,
		},
		Windows: application.WindowsWindow{
			Theme:        application.SystemDefault,
			BackdropType: application.Auto,
		},
	})
	hideMainWindow = func() {
		if window.IsVisible() {
			window.Hide()
		}
	}
	configureTrafficLights(window)

	showWindow := func() {
		if window.IsMinimised() {
			window.UnMinimise()
		}
		window.Show()
		window.Focus()
	}
	openSettings := func() {
		showWindow()
		window.ExecJS(`if (window.location.pathname !== "/settings") { window.history.pushState(null, "", "/settings"); window.dispatchEvent(new PopStateEvent("popstate")); }`)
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

	if runtime.GOOS == "darwin" {
		window.OnWindowEvent(events.Mac.WebViewWebContentProcessDidTerminate, func(_ *application.WindowEvent) {
			window.Reload()
		})
	}

	tray := wailsApp.SystemTray.New()
	if runtime.GOOS == "darwin" {
		// A template image carries only alpha, so macOS tints it for the
		// light and dark menu bar (and for the accent color) natively.
		tray.SetTemplateIcon(brand.TrayTemplatePNG)
	} else {
		tray.SetIcon(brand.TrayIconPNG)
		tray.SetDarkModeIcon(brand.TrayIconPNG)
	}
	tray.SetTooltip(statusLabel)

	trayMenu := wailsApp.NewMenu()
	statusItem := trayMenu.Add(statusLabel)
	statusItem.SetEnabled(false)
	trayMenu.AddSeparator()
	showItem := trayMenu.Add(i18n.T("tray.show"))
	showItem.OnClick(func(_ *application.Context) {
		showWindow()
	})
	hideItem := trayMenu.Add(i18n.T("tray.hide"))
	hideItem.OnClick(func(_ *application.Context) {
		window.Hide()
	})
	trayMenu.AddSeparator()

	var tunItem *application.MenuItem
	if opts.GetTUNState != nil && opts.SetTUNEnabled != nil {
		initialTUN, _ := opts.GetTUNState()
		tunItem = trayMenu.AddCheckbox(tunMenuLabel(initialTUN), initialTUN.Active)
		tunItem.OnClick(func(_ *application.Context) {
			go func() {
				current, _ := opts.GetTUNState()
				want := !current.Enabled
				if current.Enabled && !current.Active && current.NeedsPrivilege {
					openSettings()
					return
				}
				updated, err := opts.SetTUNEnabled(want)
				if err != nil {
					return
				}
				tunItem.SetLabel(tunMenuLabel(updated))
				tunItem.SetChecked(updated.Active)
				trayMenu.Update()
				if want && updated.NeedsPrivilege && !updated.Active {
					openSettings()
				}
			}()
		})
	}

	autostartSupported := true
	autostartEnabled := false
	autostartStrategy := ""
	if st, err := wailsApp.Autostart.Status(); err != nil {
		if errors.Is(err, application.ErrAutostartNotSupported) {
			autostartSupported = false
		}
	} else {
		autostartEnabled = st.Enabled
		autostartStrategy = string(st.Strategy)
	}
	var autostartItem *application.MenuItem
	setAutostart := func(enable bool) (bool, string, error) {
		if !autostartSupported {
			return false, "", application.ErrAutostartNotSupported
		}
		var err error
		if enable {
			err = wailsApp.Autostart.EnableWithOptions(application.AutostartOptions{
				Identifier: autostartIdentifier,
				Arguments:  opts.AutostartArgs,
			})
		} else {
			err = wailsApp.Autostart.Disable()
		}
		if err != nil {
			return autostartEnabled, autostartStrategy, err
		}
		st, stErr := wailsApp.Autostart.Status()
		if stErr == nil {
			autostartEnabled = st.Enabled
			autostartStrategy = string(st.Strategy)
		} else {
			autostartEnabled = enable
		}
		if autostartItem != nil {
			autostartItem.SetChecked(autostartEnabled)
			trayMenu.Update()
		}
		return autostartEnabled, autostartStrategy, nil
	}
	if autostartSupported {
		autostartItem = trayMenu.AddCheckbox(i18n.T("tray.autostart"), autostartEnabled)
		autostartItem.OnClick(func(_ *application.Context) {
			go func() {
				_, _, _ = setAutostart(!autostartEnabled)
			}()
		})
	}

	if opts.Bridge != nil {
		opts.Bridge.SetHooks(BridgeHooks{
			AutostartStatus: func() (bool, bool, string) {
				if !autostartSupported {
					return false, false, ""
				}
				if st, err := wailsApp.Autostart.Status(); err == nil {
					autostartEnabled = st.Enabled
					autostartStrategy = string(st.Strategy)
				}
				return true, autostartEnabled, autostartStrategy
			},
			SetAutostart: setAutostart,
			ElevateTUN: func() (bool, error) {
				relaunched, err := elevateTUN(opts.Elevation)
				if err != nil {
					return false, err
				}
				if relaunched {
					go func() {
						time.Sleep(300 * time.Millisecond)
						quitting.Store(true)
						wailsApp.Quit()
					}()
					return true, nil
				}
				// Immediately enable TUN through the newly installed helper service
				// without restarting the desktop app or elevating terminals.
				if opts.SetTUNEnabled != nil {
					updated, _ := opts.SetTUNEnabled(true)
					if tunItem != nil {
						tunItem.SetLabel(tunMenuLabel(updated))
						tunItem.SetChecked(updated.Active)
						trayMenu.Update()
					}
				}
				return false, nil
			},
			UninstallTUNHelper: func() error {
				if opts.SetTUNEnabled != nil {
					updated, _ := opts.SetTUNEnabled(false)
					if tunItem != nil {
						tunItem.SetLabel(tunMenuLabel(updated))
						tunItem.SetChecked(updated.Active)
						trayMenu.Update()
					}
				}
				return uninstallTUNHelper()
			},
		})
	}

	trayMenu.AddSeparator()
	var browserItem *application.MenuItem
	if strings.TrimSpace(opts.BrowserURL) != "" {
		browserItem = trayMenu.Add(i18n.T("tray.openBrowser"))
		browserItem.OnClick(func(_ *application.Context) {
			_ = wailsApp.Browser.OpenURL(opts.BrowserURL)
		})
	}
	quitItem := trayMenu.Add(i18n.T("tray.quit"))
	quitItem.OnClick(func(_ *application.Context) {
		quitting.Store(true)
		wailsApp.Quit()
	})
	tray.SetMenu(trayMenu)

	relabelTray := func() {
		showItem.SetLabel(i18n.T("tray.show"))
		hideItem.SetLabel(i18n.T("tray.hide"))
		quitItem.SetLabel(i18n.T("tray.quit"))
		if browserItem != nil {
			browserItem.SetLabel(i18n.T("tray.openBrowser"))
		}
		if autostartItem != nil {
			autostartItem.SetLabel(i18n.T("tray.autostart"))
		}
		if tunItem != nil && opts.GetTUNState != nil {
			if st, err := opts.GetTUNState(); err == nil {
				tunItem.SetLabel(tunMenuLabel(st))
			}
		}
		if opts.RefreshStatus != nil {
			if next := strings.TrimSpace(opts.RefreshStatus()); next != "" {
				statusItem.SetLabel(next)
				tray.SetTooltip(next)
			}
		}
		trayMenu.Update()
	}
	if opts.Bridge != nil {
		hooks := opts.Bridge.getHooks()
		hooks.SetLocale = func(locale string) {
			if i18n.Set(locale) {
				go relabelTray()
			}
		}
		opts.Bridge.SetHooks(hooks)
	}

	if runtime.GOOS != "darwin" {
		tray.OnClick(showWindow)
		tray.OnRightClick(tray.OpenMenu)
	}

	if opts.RefreshStatus != nil || tunItem != nil {
		go func() {
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			last := statusLabel
			lastTUNLabel := ""
			lastTUNChecked := false
			if tunItem != nil {
				if st, err := opts.GetTUNState(); err == nil {
					lastTUNLabel = tunMenuLabel(st)
					lastTUNChecked = st.Active
				}
			}
			for {
				select {
				case <-stopRefresh:
					return
				case <-ticker.C:
					dirty := false
					if opts.RefreshStatus != nil {
						next := strings.TrimSpace(opts.RefreshStatus())
						if next != "" && next != last {
							last = next
							statusItem.SetLabel(next)
							tray.SetTooltip(next)
							dirty = true
						}
					}
					if tunItem != nil && opts.GetTUNState != nil {
						if st, err := opts.GetTUNState(); err == nil {
							label := tunMenuLabel(st)
							if label != lastTUNLabel || st.Active != lastTUNChecked {
								lastTUNLabel = label
								lastTUNChecked = st.Active
								tunItem.SetLabel(label)
								tunItem.SetChecked(st.Active)
								dirty = true
							}
						}
					}
					if dirty {
						trayMenu.Update()
					}
				}
			}
		}()
	}

	defer stopTicker()
	return wailsApp.Run()
}

func tunMenuLabel(st topology.TUNState) string {
	switch {
	case st.Active && st.Device != "":
		return i18n.T("tray.tunActive", st.Device)
	case st.Enabled && st.NeedsPrivilege:
		return i18n.T("tray.tunNeedsAuth")
	case st.Enabled && st.Error != "":
		return i18n.T("tray.tunError")
	default:
		return i18n.T("tray.tun")
	}
}
