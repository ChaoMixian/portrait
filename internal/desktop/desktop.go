package desktop

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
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

	// quickShortcut summons the quick panel from anywhere: the notch on
	// macOS, the tray panel on Windows, the launcher on Linux.
	quickShortcut = "CmdOrCtrl+Shift+Space"

	statusInterval     = 3 * time.Second
	notchQuietPeriod   = 15 * time.Second
	notchToastDuration = 4200 * time.Millisecond
	notchToastLinger   = 1500 * time.Millisecond
	trayPanelWidth     = 340
	trayPanelHeight    = 520
	dimmedIconAlpha    = 0.4
)

// Options configures the Wails v3 desktop shell.
type Options struct {
	Title string
	// URL is the first page the main window loads (the bridge bootstrap URL).
	URL string
	// PageURL is the origin serving WebUI pages for secondary windows. Empty
	// means the bridge itself.
	PageURL       string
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
	Status        func() Status
	GetTUNState   func() (topology.TUNState, error)
	SetTUNEnabled func(enabled bool) (topology.TUNState, error)
	OnShutdown    func()
}

type shell struct {
	opts     Options
	app      *application.App
	main     *application.WebviewWindow
	pageBase string
	prefs    *prefsStore
	quitting atomic.Bool

	tray      *application.SystemTray
	trayMenu  *application.Menu
	trayPanel *application.WebviewWindow
	trayIcons [2][]byte
	trayDim   atomic.Int32

	notchReady atomic.Bool
	toastOpen  atomic.Bool
	quickOpen  atomic.Bool
	toastGen   atomic.Int64
	quickGen   atomic.Int64
	islandAnim atomic.Bool
	islandSpec map[string]islandSpec

	toastMu    sync.Mutex
	toastTimer *time.Timer
	toastHeld  bool

	shortcutMu sync.Mutex
	shortcutOn bool
}

type islandSpec struct {
	width  int
	height int
	radius float64
}

// Run launches the native Wails v3 window and system tray, blocking until the
// user explicitly quits from the tray menu or application menu. Closing the
// main window hides it to the system tray instead of exiting.
func Run(opts Options) error {
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = "Portrait"
	}
	width := positiveOr(opts.Width, defaultWidth)
	height := positiveOr(opts.Height, defaultHeight)
	minWidth := positiveOr(opts.MinWidth, defaultMinWidth)
	minHeight := positiveOr(opts.MinHeight, defaultMinHeight)
	statusLabel := strings.TrimSpace(opts.StatusLabel)
	if statusLabel == "" {
		statusLabel = "Portrait"
	}

	s := &shell{opts: opts, prefs: loadPrefs(opts.DataDir)}
	s.pageBase = strings.TrimRight(strings.TrimSpace(opts.PageURL), "/")
	if s.pageBase == "" && opts.Bridge != nil {
		s.pageBase = opts.Bridge.BaseURL()
	}
	s.trayDim.Store(-1)

	stopRefresh := make(chan struct{})
	var stopOnce sync.Once
	stopTicker := func() { stopOnce.Do(func() { close(stopRefresh) }) }

	windowsOpts := application.WindowsOptions{DisableQuitOnLastWindowClosed: true}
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
	s.app = application.New(application.Options{
		Name:        "Portrait",
		Description: "Secure decentralized mesh networking",
		Icon:        appIcon,
		LogLevel:    slog.LevelError,
		Flags:       map[string]any{"portraitFrameless": frameless},
		RawMessageHandler: func(window application.Window, message string, source *application.OriginInfo) {
			if source != nil && opts.Bridge != nil {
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
			s.quitting.Store(true)
			s.hideAll()
			return true
		},
		OnShutdown: func() {
			stopTicker()
			s.hideAll()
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
	s.main = s.app.Window.NewWithOptions(application.WebviewWindowOptions{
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
	configureTrafficLights(s.main)

	// Closing the main window hides it to the system tray; only Quit exits.
	s.main.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if s.quitting.Load() {
			return
		}
		event.Cancel()
		s.main.Hide()
	})
	s.app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(_ *application.ApplicationEvent) {
		s.showMain()
	})
	if runtime.GOOS == "darwin" {
		s.main.OnWindowEvent(events.Mac.WebViewWebContentProcessDidTerminate, func(_ *application.WindowEvent) {
			s.main.Reload()
		})
		s.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(_ *application.ApplicationEvent) {
			go s.setupNotch()
		})
	}

	applyAppMenu := func() {
		if runtime.GOOS == "darwin" {
			s.app.Menu.Set(newMacAppMenu(s.command))
		}
	}
	applyAppMenu()

	// System tray: a glass panel on left click (macOS, Windows), the native
	// menu on right click, and an icon that dims while disconnected.
	s.tray = s.app.SystemTray.New()
	if runtime.GOOS == "darwin" {
		s.trayIcons = [2][]byte{brand.TrayTemplatePNG, dimIcon(brand.TrayTemplatePNG, dimmedIconAlpha)}
	} else {
		s.trayIcons = [2][]byte{brand.TrayIconPNG, dimIcon(brand.TrayIconPNG, dimmedIconAlpha)}
	}
	s.setTrayDimmed(false)
	s.tray.SetTooltip(statusLabel)

	s.trayMenu = s.app.NewMenu()
	trayMenu := s.trayMenu
	statusItem := trayMenu.Add(statusLabel)
	statusItem.SetEnabled(false)
	trayMenu.AddSeparator()
	showItem := trayMenu.Add(i18n.T("tray.show"))
	showItem.OnClick(func(_ *application.Context) { s.showMain() })
	hideItem := trayMenu.Add(i18n.T("tray.hide"))
	hideItem.OnClick(func(_ *application.Context) { s.main.Hide() })
	trayMenu.AddSeparator()

	var tunItem *application.MenuItem
	syncTUNItem := func(st topology.TUNState) {
		if tunItem != nil {
			tunItem.SetLabel(tunMenuLabel(st))
			tunItem.SetChecked(st.Active)
			trayMenu.Update()
		}
	}
	openSettings := func() { s.command(menuCommand{Type: "navigate", Page: "settings"}) }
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
				syncTUNItem(updated)
				if want && updated.NeedsPrivilege && !updated.Active {
					openSettings()
				}
			}()
		})
	}

	autostartSupported := true
	autostartEnabled := false
	autostartStrategy := ""
	if st, err := s.app.Autostart.Status(); err != nil {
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
			err = s.app.Autostart.EnableWithOptions(application.AutostartOptions{
				Identifier: autostartIdentifier,
				Arguments:  opts.AutostartArgs,
			})
		} else {
			err = s.app.Autostart.Disable()
		}
		if err != nil {
			return autostartEnabled, autostartStrategy, err
		}
		if st, stErr := s.app.Autostart.Status(); stErr == nil {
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
			go func() { _, _, _ = setAutostart(!autostartEnabled) }()
		})
	}

	trayMenu.AddSeparator()
	var browserItem *application.MenuItem
	if strings.TrimSpace(opts.BrowserURL) != "" {
		browserItem = trayMenu.Add(i18n.T("tray.openBrowser"))
		browserItem.OnClick(func(_ *application.Context) {
			_ = s.app.Browser.OpenURL(opts.BrowserURL)
		})
	}
	quitItem := trayMenu.Add(i18n.T("tray.quit"))
	quitItem.OnClick(func(_ *application.Context) { s.quit() })
	s.tray.SetMenu(trayMenu)

	if s.pageBase != "" && (runtime.GOOS == "darwin" || runtime.GOOS == "windows") {
		s.trayPanel = s.newTrayPanel()
		s.tray.AttachWindow(s.trayPanel).WindowOffset(6)
		if runtime.GOOS == "windows" {
			s.tray.WindowDebounce(200 * time.Millisecond)
		}
		s.trayPanel.OnWindowEvent(events.Common.WindowShow, func(_ *application.WindowEvent) {
			s.app.Event.Emit("portrait:tray:open")
		})
	} else if runtime.GOOS != "darwin" {
		s.tray.OnClick(s.showMain)
		s.tray.OnRightClick(s.tray.OpenMenu)
	}

	currentLabel := func() string {
		if opts.Status != nil {
			return strings.TrimSpace(opts.Status().Label)
		}
		return ""
	}
	relabelTray := func() {
		applyAppMenu()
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
		if next := currentLabel(); next != "" {
			statusItem.SetLabel(next)
			s.tray.SetTooltip(next)
		}
		trayMenu.Update()
	}

	if opts.Bridge != nil {
		opts.Bridge.SetHooks(BridgeHooks{
			AutostartStatus: func() (bool, bool, string) {
				if !autostartSupported {
					return false, false, ""
				}
				if st, err := s.app.Autostart.Status(); err == nil {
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
						s.quit()
					}()
					return true, nil
				}
				// Immediately enable TUN through the newly installed helper service
				// without restarting the desktop app or elevating terminals.
				if opts.SetTUNEnabled != nil {
					updated, _ := opts.SetTUNEnabled(true)
					syncTUNItem(updated)
				}
				return false, nil
			},
			UninstallTUNHelper: func() error {
				if opts.SetTUNEnabled != nil {
					updated, _ := opts.SetTUNEnabled(false)
					syncTUNItem(updated)
				}
				return uninstallTUNHelper()
			},
			SetLocale: func(locale string) {
				if i18n.Set(locale) {
					go relabelTray()
				}
			},
			Info: func(info *DesktopInfo) {
				info.NativeWindows = s.pageBase != ""
				info.Notch = notchSupported && s.pageBase != ""
				info.TrayPanel = s.trayPanel != nil
				info.QuickShortcut = quickShortcut
			},
			Prefs: s.prefs.Get,
			SetPrefs: func(next Prefs) (Prefs, error) {
				saved, err := s.prefs.Update(next)
				if err != nil {
					return saved, err
				}
				s.syncShortcut()
				if !saved.NotchEvents {
					s.dismissToast()
				}
				s.app.Event.Emit("portrait:prefs", saved)
				return saved, nil
			},
			Message: s.handleMessage,
		})
	}

	s.syncShortcut()
	go s.watch(stopRefresh, statusItem, statusLabel, tunItem)

	defer stopTicker()
	return s.app.Run()
}

func positiveOr(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}

func (s *shell) showMain() {
	if s.main.IsMinimised() {
		s.main.UnMinimise()
	}
	s.main.Show()
	s.main.Focus()
	if s.trayPanel != nil && s.trayPanel.IsVisible() {
		s.trayPanel.Hide()
	}
}

// command brings the main window forward and hands it a WebUI command.
func (s *shell) command(cmd menuCommand) {
	s.showMain()
	if script := menuCommandScript(cmd); script != "" {
		s.main.ExecJS(script)
	}
}

func (s *shell) quit() {
	s.quitting.Store(true)
	s.app.Quit()
}

func (s *shell) hideAll() {
	if s.main != nil && s.main.IsVisible() {
		s.main.Hide()
	}
	if s.trayPanel != nil && s.trayPanel.IsVisible() {
		s.trayPanel.Hide()
	}
	for _, name := range []string{"notch-toast", "notch-quick"} {
		if window, ok := s.app.Window.GetByName(name); ok {
			window.Hide()
		}
	}
	s.toastOpen.Store(false)
	s.quickOpen.Store(false)
	s.toastGen.Add(1)
	s.quickGen.Add(1)
}

func (s *shell) setTrayDimmed(dimmed bool) {
	state := int32(0)
	if dimmed {
		state = 1
	}
	if s.trayDim.Swap(state) == state {
		return
	}
	icon := s.trayIcons[state]
	if runtime.GOOS == "darwin" {
		// A template image carries only alpha, so macOS tints it for the
		// light and dark menu bar (and for the accent color) natively.
		s.tray.SetTemplateIcon(icon)
		return
	}
	s.tray.SetIcon(icon)
	s.tray.SetDarkModeIcon(icon)
}

// The tray can load before the main window has established its session.
func (s *shell) trayLaunchURL() string {
	next := s.pageBase + "/tray"
	bridge := s.opts.Bridge
	if bridge == nil {
		return next
	}
	if s.pageBase == bridge.BaseURL() {
		next = "/tray"
	}
	return bridge.launchURL(bridge.trayToken, next)
}

// newTrayPanel builds the glass panel attached to the tray icon. macOS 26+
// renders Liquid Glass; earlier releases fall back to a popover material.
func (s *shell) newTrayPanel() *application.WebviewWindow {
	options := application.WebviewWindowOptions{
		Name:            "tray",
		Title:           "Portrait",
		URL:             s.trayLaunchURL(),
		Width:           trayPanelWidth,
		Height:          trayPanelHeight,
		Frameless:       true,
		Hidden:          true,
		DisableResize:   true,
		AlwaysOnTop:     true,
		HideOnFocusLost: true,
		HideOnEscape:    true,
		BackgroundType:  application.BackgroundTypeTransparent,
		Mac: application.MacWindow{
			Backdrop: application.MacBackdropLiquidGlass,
			LiquidGlass: application.MacLiquidGlass{
				Style:        application.LiquidGlassStyleAutomatic,
				Material:     application.NSVisualEffectMaterialPopover,
				CornerRadius: 18,
			},
			WindowClass:      application.MacWindowClassPanel,
			PanelPreferences: application.MacPanelPreferences{FloatingPanel: true},
			WindowLevel:      application.MacWindowLevelStatus,
			CollectionBehavior: application.MacWindowCollectionBehaviorMoveToActiveSpace |
				application.MacWindowCollectionBehaviorTransient |
				application.MacWindowCollectionBehaviorFullScreenAuxiliary |
				application.MacWindowCollectionBehaviorIgnoresCycle,
		},
		Windows: application.WindowsWindow{
			HiddenOnTaskbar: true,
			Theme:           application.SystemDefault,
		},
	}
	if runtime.GOOS == "windows" {
		options.BackgroundType = application.BackgroundTypeSolid
	}
	return s.app.Window.NewWithOptions(options)
}

// setupNotch creates the two camera-housing windows. When the native shape
// mask is available the window is only a canvas: it appears and disappears
// instantly and the page-sized island inside it morphs out of the housing.
func (s *shell) setupNotch() {
	if !notchSupported || s.pageBase == "" {
		return
	}
	housingW, inset := cameraHousing()
	canvas := notchCanvasSupported()
	quickHeight := inset + 300
	adaptive := "0"
	if canvas {
		quickHeight = inset + 150
		adaptive = "1"
	}
	s.islandSpec = map[string]islandSpec{
		"notch-toast": {width: 420, height: inset + 48, radius: 24},
		"notch-quick": {width: 600, height: quickHeight, radius: 28},
	}
	s.islandAnim.Store(canvas)
	create := func(mode string) {
		name := "notch-" + mode
		spec := s.islandSpec[name]
		page := s.pageBase + "/notch?mode=" + mode +
			"&inset=" + strconv.Itoa(inset) +
			"&w=" + strconv.Itoa(spec.width) +
			"&h=" + strconv.Itoa(spec.height) +
			"&housing=" + strconv.Itoa(housingW) +
			"&adaptive=" + adaptive
		s.app.Window.NewNotchWindow(application.NotchWindowOptions{
			Width:         spec.width,
			Height:        spec.height,
			Animated:      !canvas,
			WindowOptions: application.WebviewWindowOptions{Name: name, URL: page, Hidden: true},
		})
		if canvas {
			if window, ok := s.app.Window.GetByName(name); ok {
				prepareNotchCanvas(window, spec)
			}
		}
	}
	create("toast")
	create("quick")
	s.notchReady.Store(true)
}

// presentIsland shows or hides an island window with the morph animation. A
// close animates the shape back into the housing and only then hides the
// window; a generation counter keeps a late hide from closing a reopened
// island.
func (s *shell) presentIsland(name string, gen *atomic.Int64, openFlag *atomic.Bool, open bool) {
	window, ok := s.app.Window.GetByName(name)
	if !ok {
		return
	}
	n := gen.Add(1)
	if open {
		raiseNotchWindow(window)
		animated := s.islandAnim.Load() && prepareNotchCanvas(window, s.islandSpec[name])
		if !window.IsVisible() {
			if animated {
				morphNotch(window, false, false)
			}
			window.Show()
		}
		if animated {
			morphNotch(window, true, true)
		}
		openFlag.Store(true)
		return
	}
	openFlag.Store(false)
	if !window.IsVisible() {
		return
	}
	if !s.islandAnim.Load() {
		window.Hide()
		return
	}
	morphNotch(window, false, true)
	time.AfterFunc(340*time.Millisecond, func() {
		if gen.Load() == n && !openFlag.Load() {
			window.Hide()
		}
	})
}

type notchSize struct {
	Width  int `json:"w"`
	Height int `json:"h"`
}

// parseNotchSize accepts the page-measured island rect, clamped so a bad page
// message cannot create an enormous window.
func parseNotchSize(raw string) (notchSize, bool) {
	var size notchSize
	if err := json.Unmarshal([]byte(raw), &size); err != nil {
		return notchSize{}, false
	}
	if size.Width <= 0 || size.Height <= 0 {
		return notchSize{}, false
	}
	size.Width = min(max(size.Width, 240), 900)
	size.Height = min(max(size.Height, 40), 900)
	return size, true
}

// A page can report its size before the first show. Build the mask using
// the original window dimensions so its transparent insets stay accurate.
func (s *shell) resizeIsland(window application.Window, size notchSize) {
	if !s.islandAnim.Load() || window == nil {
		return
	}
	spec, ok := s.islandSpec[window.Name()]
	if !ok {
		return
	}
	application.InvokeAsync(func() {
		if prepareNotchCanvas(window, spec) {
			resizeNotchCanvas(window, size)
		}
	})
}

func (s *shell) showToast() {
	s.presentIsland("notch-toast", &s.toastGen, &s.toastOpen, true)
}

func (s *shell) dismissToast() {
	s.presentIsland("notch-toast", &s.toastGen, &s.toastOpen, false)
}

func (s *shell) showQuick() {
	s.presentIsland("notch-quick", &s.quickGen, &s.quickOpen, true)
}

func (s *shell) hideQuick() {
	s.presentIsland("notch-quick", &s.quickGen, &s.quickOpen, false)
}

func (s *shell) syncShortcut() {
	want := s.prefs.Get().GlobalShortcut
	s.shortcutMu.Lock()
	defer s.shortcutMu.Unlock()
	if want == s.shortcutOn {
		return
	}
	if want {
		if err := s.app.GlobalShortcut.Register(quickShortcut, func() { go s.toggleQuick() }); err != nil {
			slog.Warn("desktop: register quick shortcut", "err", err)
			return
		}
	} else if err := s.app.GlobalShortcut.Unregister(quickShortcut); err != nil {
		slog.Warn("desktop: unregister quick shortcut", "err", err)
	}
	s.shortcutOn = want
}

func (s *shell) toggleQuick() {
	if s.notchReady.Load() {
		if s.quickOpen.Load() {
			s.hideQuick()
			return
		}
		s.dismissToast()
		s.app.Event.Emit("portrait:quick:open")
		s.showQuick()
		if window, ok := s.app.Window.GetByName("notch-quick"); ok {
			focusNotchWebView(window)
		}
		return
	}
	if s.trayPanel != nil {
		if s.trayPanel.IsVisible() {
			s.trayPanel.Hide()
		} else {
			s.tray.ShowWindow()
		}
		return
	}
	s.command(menuCommand{Type: "launcher"})
}

// announce shows a notch island event unless the user is already looking at
// the main window.
func (s *shell) announce(event notchEvent) {
	if !s.notchReady.Load() || !s.prefs.Get().NotchEvents || s.main.IsFocused() {
		return
	}
	if s.quickOpen.Load() {
		return
	}
	s.app.Event.Emit("portrait:notch", event)
	s.showToast()
	s.toastMu.Lock()
	s.toastHeld = false
	s.scheduleToastHideLocked(notchToastDuration)
	s.toastMu.Unlock()
}

func (s *shell) scheduleToastHideLocked(after time.Duration) {
	if s.toastTimer != nil {
		s.toastTimer.Stop()
	}
	s.toastTimer = time.AfterFunc(after, func() {
		s.toastMu.Lock()
		held := s.toastHeld
		s.toastMu.Unlock()
		if !held {
			s.dismissToast()
		}
	})
}

func (s *shell) holdToast(hold bool) {
	s.toastMu.Lock()
	defer s.toastMu.Unlock()
	s.toastHeld = hold
	if hold {
		if s.toastTimer != nil {
			s.toastTimer.Stop()
		}
		return
	}
	s.scheduleToastHideLocked(notchToastLinger)
}

// openWindow opens a workspace window either as a standalone native window
// or inside the main window, following the user's window mode.
func (s *shell) openWindow(spec windowSpec, forceNative bool) {
	if forceNative || s.prefs.Get().WindowMode == WindowModeNative {
		if s.trayPanel != nil && s.trayPanel.IsVisible() {
			s.trayPanel.Hide()
		}
		openPopout(s.app, s.pageBase, spec)
		return
	}
	s.command(menuCommand{Type: "open-window", Spec: &spec})
}

// handleMessage serves window messages from Portrait pages. The bridge has
// already checked that they come from a Portrait origin.
func (s *shell) handleMessage(window application.Window, message string) {
	switch {
	case message == "portrait:window:ready":
		if window != nil && strings.HasPrefix(window.Name(), "popout-") {
			revealPopout(window)
		}
	case strings.HasPrefix(message, "portrait:window:title:"):
		title := strings.TrimSpace(strings.TrimPrefix(message, "portrait:window:title:"))
		if window != nil && title != "" && len(title) <= 256 && strings.HasPrefix(window.Name(), "popout-") {
			go window.SetTitle(title)
		}
	case strings.HasPrefix(message, "portrait:window:open:"):
		if spec, ok := parseWindowSpec(strings.TrimPrefix(message, "portrait:window:open:")); ok {
			go s.openWindow(spec, false)
		}
	case strings.HasPrefix(message, "portrait:window:popout:"):
		if spec, ok := parseWindowSpec(strings.TrimPrefix(message, "portrait:window:popout:")); ok {
			go s.openWindow(spec, true)
		}
	case strings.HasPrefix(message, "portrait:main:command:"):
		if cmd, ok := parseMenuCommand(strings.TrimPrefix(message, "portrait:main:command:")); ok {
			go s.command(cmd)
		}
	case message == "portrait:main:show":
		go s.showMain()
	case message == "portrait:tray:hide":
		if s.trayPanel != nil {
			go s.trayPanel.Hide()
		}
	case message == "portrait:notch:hold":
		s.holdToast(true)
	case message == "portrait:notch:release":
		s.holdToast(false)
	case message == "portrait:notch:dismiss":
		go s.dismissToast()
	case strings.HasPrefix(message, "portrait:notch:size:"):
		if size, ok := parseNotchSize(strings.TrimPrefix(message, "portrait:notch:size:")); ok {
			s.resizeIsland(window, size)
		}
	case message == "portrait:quick:hide":
		go s.hideQuick()
	case message == "portrait:app:quit":
		go s.quit()
	}
}

// watch refreshes the tray label, icon and TUN item, and turns topology and
// TUN transitions into notch announcements.
func (s *shell) watch(stop <-chan struct{}, statusItem *application.MenuItem, label string, tunItem *application.MenuItem) {
	ticker := time.NewTicker(statusInterval)
	defer ticker.Stop()
	started := time.Now()
	var known map[string]NodeStatus
	var lastTUN *topology.TUNState
	lastTUNLabel := ""
	for {
		dirty := false
		settled := time.Since(started) > notchQuietPeriod
		if s.opts.Status != nil {
			st := s.opts.Status()
			if next := strings.TrimSpace(st.Label); next != "" && next != label {
				label = next
				statusItem.SetLabel(next)
				s.tray.SetTooltip(next)
				dirty = true
			}
			s.setTrayDimmed(!st.Reachable)
			if st.Reachable {
				if known != nil && settled {
					for _, event := range diffNodes(known, st.Nodes) {
						s.announce(event)
					}
				}
				known = nodeIndex(st.Nodes)
			}
		}
		if s.opts.GetTUNState != nil {
			if st, err := s.opts.GetTUNState(); err == nil {
				if tunItem != nil {
					if next := tunMenuLabel(st); next != lastTUNLabel || lastTUN == nil || st.Active != lastTUN.Active {
						lastTUNLabel = next
						tunItem.SetLabel(next)
						tunItem.SetChecked(st.Active)
						dirty = true
					}
				}
				if lastTUN != nil && settled && st.Active != lastTUN.Active {
					kind := notchKindTUNOff
					if st.Active {
						kind = notchKindTUNOn
					}
					s.announce(notchEvent{Kind: kind, Device: st.Device})
				}
				lastTUN = &st
			}
		}
		if dirty {
			s.trayMenu.Update()
		}
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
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
