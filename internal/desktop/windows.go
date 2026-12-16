package desktop

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// windowSpec describes a workspace window (terminal, files, editor, preview
// or remote desktop) opened as a standalone native window. Field names match
// the WebUI OpenWindowOptions.
type windowSpec struct {
	Kind        string `json:"kind"`
	NodeID      string `json:"nodeId"`
	Title       string `json:"title,omitempty"`
	Path        string `json:"path,omitempty"`
	FilePath    string `json:"filePath,omitempty"`
	FileName    string `json:"fileName,omitempty"`
	WindowID    string `json:"windowId,omitempty"`
	WindowTitle string `json:"windowTitle,omitempty"`
	WindowApp   string `json:"windowApp,omitempty"`
	WindowIcon  string `json:"windowIcon,omitempty"`
	Theme       string `json:"theme,omitempty"`
}

const maxSpecField = 4096

var windowKinds = map[string]struct{}{
	"terminal": {}, "files": {}, "editor": {}, "preview": {}, "screen": {},
}

func parseWindowSpec(raw string) (windowSpec, bool) {
	var spec windowSpec
	if len(raw) > 6*maxSpecField || json.Unmarshal([]byte(raw), &spec) != nil || !spec.valid() {
		return windowSpec{}, false
	}
	return spec, true
}

func (s windowSpec) valid() bool {
	if _, ok := windowKinds[s.Kind]; !ok || strings.TrimSpace(s.NodeID) == "" {
		return false
	}
	if s.Theme != "" && s.Theme != "light" && s.Theme != "dark" {
		return false
	}
	for _, field := range []string{s.NodeID, s.Title, s.Path, s.FilePath, s.FileName, s.WindowID, s.WindowTitle, s.WindowApp, s.WindowIcon} {
		if len(field) > maxSpecField || !utf8.ValidString(field) {
			return false
		}
	}
	return true
}

// popoutPath is the WebUI route that renders a single workspace window.
func popoutPath(spec windowSpec) string {
	query := url.Values{}
	set := func(key, value string) {
		if value != "" {
			query.Set(key, value)
		}
	}
	set("kind", spec.Kind)
	set("node", spec.NodeID)
	set("path", spec.Path)
	set("filePath", spec.FilePath)
	set("fileName", spec.FileName)
	set("windowId", spec.WindowID)
	set("windowTitle", spec.WindowTitle)
	set("windowApp", spec.WindowApp)
	set("windowIcon", spec.WindowIcon)
	return "/popout?" + query.Encode()
}

func popoutSize(spec windowSpec) (int, int) {
	switch spec.Kind {
	case "screen":
		if spec.WindowID != "" {
			return 880, 640
		}
		return 1040, 680
	case "editor":
		return 860, 600
	case "preview":
		return 800, 580
	case "files":
		return 820, 540
	default:
		return 760, 480
	}
}

var popoutCounter atomic.Uint64

// openPopout creates a standalone workspace window. On macOS the WebUI
// titlebar sits under compact traffic lights; Windows and Linux keep the
// native frame so snapping, Alt+F4 and window menus behave as expected.
func openPopout(app *application.App, pageBase string, spec windowSpec) {
	n := popoutCounter.Add(1)
	width, height := popoutSize(spec)
	// Cascade successive windows from the centre of the work area.
	offset := int((n-1)%6) * 28
	position := application.WindowCentered
	x, y := 0, 0
	if screen := app.Screen.GetPrimary(); screen != nil {
		area := screen.WorkArea
		position = application.WindowXY
		x = area.X + (area.Width-width)/2 + offset
		y = area.Y + (area.Height-height)/2 + offset
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = "Portrait"
	}
	background := application.NewRGB(17, 17, 19)
	if spec.Theme == "light" {
		background = application.NewRGB(252, 252, 252)
	}
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "popout-" + strconv.FormatUint(n, 10),
		Title:            title,
		URL:              strings.TrimRight(pageBase, "/") + popoutPath(spec),
		Width:            width,
		Height:           height,
		MinWidth:         420,
		MinHeight:        260,
		InitialPosition:  position,
		X:                x,
		Y:                y,
		Hidden:           true,
		BackgroundType:   application.BackgroundTypeSolid,
		BackgroundColour: background,
		Mac: application.MacWindow{
			TitleBar:                application.MacTitleBarHiddenInset,
			Backdrop:                application.MacBackdropTranslucent,
			InvisibleTitleBarHeight: 34,
		},
		Windows: application.WindowsWindow{
			Theme:        application.SystemDefault,
			BackdropType: application.Auto,
		},
	})
	configureTrafficLightsLayout(window, popoutTrafficLights)
	time.AfterFunc(150*time.Millisecond, func() { revealPopout(window) })
}

func revealPopout(window application.Window) {
	if window == nil {
		return
	}
	application.InvokeAsync(func() {
		if window.IsVisible() {
			return
		}
		webview, _ := window.(*application.WebviewWindow)
		setWindowAlpha(webview, 0)
		window.Show()
		window.Focus()
		// Wails performs more than one macOS layout pass after a hidden window is
		// shown. Keep it transparent until that startup sequence has settled.
		time.AfterFunc(400*time.Millisecond, func() {
			application.InvokeAsync(func() {
				refreshPopoutTrafficLights(webview)
				setWindowAlpha(webview, 1)
			})
		})
	})
}
