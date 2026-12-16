package desktop

import (
	"encoding/json"

	"github.com/wailsapp/wails/v3/pkg/application"
	"portrait/internal/i18n"
)

// menuCommand mirrors the WebUI DesktopCommand dispatched on "portrait:command".
type menuCommand struct {
	Type   string      `json:"type"`
	Page   string      `json:"page,omitempty"`
	NodeID string      `json:"nodeId,omitempty"`
	Spec   *windowSpec `json:"spec,omitempty"`
}

var commandPages = map[string]struct{}{
	"topology": {}, "machines": {}, "connections": {}, "workspace": {}, "settings": {},
}

func (c menuCommand) valid() bool {
	switch c.Type {
	case "navigate":
		_, ok := commandPages[c.Page]
		return ok
	case "open-join", "open-guide", "open-connection", "toggle-sidebar", "launcher", "shortcuts":
		return true
	case "focus-node":
		return c.NodeID != "" && len(c.NodeID) <= maxSpecField
	case "open-window":
		return c.Spec != nil && c.Spec.valid()
	}
	return false
}

// parseMenuCommand accepts a command from a secondary Portrait page (tray
// panel, notch) for the main window.
func parseMenuCommand(raw string) (menuCommand, bool) {
	var cmd menuCommand
	if len(raw) > 8*maxSpecField || json.Unmarshal([]byte(raw), &cmd) != nil || !cmd.valid() {
		return menuCommand{}, false
	}
	return cmd, true
}

func menuCommandScript(cmd menuCommand) string {
	payload, err := json.Marshal(cmd)
	if err != nil {
		return ""
	}
	return `window.dispatchEvent(new CustomEvent("portrait:command",{detail:` + string(payload) + `}))`
}

func roleItem(role application.Role, label string) *application.MenuItem {
	item := application.NewRole(role)
	if item != nil && label != "" {
		item.SetLabel(label)
	}
	return item
}

func menuOf(items ...*application.MenuItem) *application.Menu {
	kept := make([]*application.MenuItem, 0, len(items))
	for _, item := range items {
		if item != nil {
			kept = append(kept, item)
		}
	}
	if len(kept) == 0 {
		return application.NewMenu()
	}
	return application.NewMenuFromItems(kept[0], kept[1:]...)
}

func commandItem(label, accelerator string, dispatch func(menuCommand), cmd menuCommand) *application.MenuItem {
	item := application.NewMenuItem(label)
	if accelerator != "" {
		item.SetAccelerator(accelerator)
	}
	item.OnClick(func(_ *application.Context) { dispatch(cmd) })
	return item
}

// newMacAppMenu builds the localized macOS menu bar. Standard items keep their
// AppKit roles so text editing, Services, Hide and the window list behave like
// any native app; Portrait commands are forwarded to the WebUI.
func newMacAppMenu(dispatch func(menuCommand)) *application.Menu {
	sep := application.NewMenuItemSeparator
	navigate := func(key, page, accelerator string) *application.MenuItem {
		return commandItem(i18n.T(key), accelerator, dispatch, menuCommand{Type: "navigate", Page: page})
	}

	services := application.NewServicesMenu()
	services.SetLabel(i18n.T("menu.services"))
	appMenu := application.NewSubmenu("Portrait", menuOf(
		roleItem(application.About, i18n.T("menu.about")),
		sep(),
		navigate("menu.settings", "settings", "CmdOrCtrl+,"),
		sep(),
		services,
		sep(),
		roleItem(application.Hide, i18n.T("menu.hide")),
		roleItem(application.HideOthers, i18n.T("menu.hideOthers")),
		roleItem(application.ShowAll, i18n.T("menu.showAll")),
		sep(),
		roleItem(application.Quit, i18n.T("tray.quit")),
	))

	fileMenu := application.NewSubmenu(i18n.T("menu.file"), menuOf(
		commandItem(i18n.T("menu.addMachine"), "CmdOrCtrl+n", dispatch, menuCommand{Type: "open-join"}),
		commandItem(i18n.T("menu.newConnection"), "CmdOrCtrl+Shift+n", dispatch, menuCommand{Type: "open-connection"}),
		commandItem(i18n.T("menu.launcher"), "CmdOrCtrl+k", dispatch, menuCommand{Type: "launcher"}),
		sep(),
		roleItem(application.CloseWindow, i18n.T("menu.closeWindow")),
	))

	editMenu := application.NewSubmenu(i18n.T("menu.edit"), menuOf(
		roleItem(application.Undo, i18n.T("menu.undo")),
		roleItem(application.Redo, i18n.T("menu.redo")),
		sep(),
		roleItem(application.Cut, i18n.T("menu.cut")),
		roleItem(application.Copy, i18n.T("menu.copy")),
		roleItem(application.Paste, i18n.T("menu.paste")),
		roleItem(application.SelectAll, i18n.T("menu.selectAll")),
	))

	viewMenu := application.NewSubmenu(i18n.T("menu.view"), menuOf(
		navigate("menu.topology", "topology", "CmdOrCtrl+1"),
		navigate("menu.machines", "machines", "CmdOrCtrl+2"),
		navigate("menu.connections", "connections", "CmdOrCtrl+3"),
		navigate("menu.workspace", "workspace", "CmdOrCtrl+4"),
		navigate("menu.settingsPage", "settings", "CmdOrCtrl+5"),
		sep(),
		commandItem(i18n.T("menu.sidebar"), "CmdOrCtrl+\\", dispatch, menuCommand{Type: "toggle-sidebar"}),
		sep(),
		roleItem(application.ToggleFullscreen, i18n.T("menu.fullscreen")),
	))

	windowMenu := application.NewSubmenu(i18n.T("menu.window"), menuOf(
		roleItem(application.Minimise, i18n.T("menu.minimize")),
		roleItem(application.Zoom, i18n.T("menu.zoom")),
		sep(),
		roleItem(application.BringAllToFront, i18n.T("menu.front")),
	)).SetRole(application.WindowMenu)

	helpMenu := application.NewSubmenu(i18n.T("menu.help"), menuOf(
		commandItem(i18n.T("menu.shortcuts"), "CmdOrCtrl+/", dispatch, menuCommand{Type: "shortcuts"}),
		commandItem(i18n.T("menu.guide"), "", dispatch, menuCommand{Type: "open-guide"}),
	))

	return menuOf(appMenu, fileMenu, editMenu, viewMenu, windowMenu, helpMenu)
}
