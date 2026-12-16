// Package i18n provides the small set of native (non-WebUI) strings such as
// the desktop tray menu, in the same locales as the WebUI.
package i18n

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// Locale identifiers match the WebUI locale codes.
const (
	ZhCN = "zh-CN"
	EnUS = "en-US"
)

var catalogs = map[string]map[string]string{
	ZhCN: {
		"tray.show":          "显示主窗口",
		"tray.hide":          "隐藏到托盘",
		"tray.autostart":     "开机自启",
		"tray.openBrowser":   "在浏览器中打开",
		"tray.quit":          "退出 Portrait",
		"tray.tun":           "TUN 虚拟网卡",
		"tray.tunActive":     "TUN 虚拟网卡（已开启 · %s）",
		"tray.tunNeedsAuth":  "TUN 虚拟网卡（需要授权）",
		"tray.tunError":      "TUN 虚拟网卡（异常）",
		"status.connecting":  "Portrait（连接中…）",
		"status.online":      "%d/%d 在线",
		"menu.about":         "关于 Portrait",
		"menu.settings":      "设置…",
		"menu.services":      "服务",
		"menu.hide":          "隐藏 Portrait",
		"menu.hideOthers":    "隐藏其他",
		"menu.showAll":       "全部显示",
		"menu.file":          "文件",
		"menu.addMachine":    "添加设备…",
		"menu.newConnection": "新建连接…",
		"menu.launcher":      "启动台",
		"menu.closeWindow":   "关闭窗口",
		"menu.edit":          "编辑",
		"menu.undo":          "撤销",
		"menu.redo":          "重做",
		"menu.cut":           "剪切",
		"menu.copy":          "拷贝",
		"menu.paste":         "粘贴",
		"menu.selectAll":     "全选",
		"menu.view":          "显示",
		"menu.topology":      "拓扑",
		"menu.machines":      "设备",
		"menu.connections":   "连接",
		"menu.workspace":     "工作台",
		"menu.settingsPage":  "设置",
		"menu.sidebar":       "切换侧边栏",
		"menu.fullscreen":    "进入全屏幕",
		"menu.window":        "窗口",
		"menu.minimize":      "最小化",
		"menu.zoom":          "缩放",
		"menu.front":         "前置全部窗口",
		"menu.help":          "帮助",
		"menu.shortcuts":     "键盘快捷键",
		"menu.guide":         "使用引导",
	},
	EnUS: {
		"tray.show":          "Show Portrait",
		"tray.hide":          "Hide to Tray",
		"tray.autostart":     "Launch at Login",
		"tray.openBrowser":   "Open in Browser",
		"tray.quit":          "Quit Portrait",
		"tray.tun":           "TUN Interface",
		"tray.tunActive":     "TUN Interface (On · %s)",
		"tray.tunNeedsAuth":  "TUN Interface (Permission Needed)",
		"tray.tunError":      "TUN Interface (Error)",
		"status.connecting":  "Portrait (connecting…)",
		"status.online":      "%d/%d online",
		"menu.about":         "About Portrait",
		"menu.settings":      "Settings…",
		"menu.services":      "Services",
		"menu.hide":          "Hide Portrait",
		"menu.hideOthers":    "Hide Others",
		"menu.showAll":       "Show All",
		"menu.file":          "File",
		"menu.addMachine":    "Add Machine…",
		"menu.newConnection": "New Connection…",
		"menu.launcher":      "Launcher",
		"menu.closeWindow":   "Close Window",
		"menu.edit":          "Edit",
		"menu.undo":          "Undo",
		"menu.redo":          "Redo",
		"menu.cut":           "Cut",
		"menu.copy":          "Copy",
		"menu.paste":         "Paste",
		"menu.selectAll":     "Select All",
		"menu.view":          "View",
		"menu.topology":      "Topology",
		"menu.machines":      "Machines",
		"menu.connections":   "Connections",
		"menu.workspace":     "Workspace",
		"menu.settingsPage":  "Settings",
		"menu.sidebar":       "Toggle Sidebar",
		"menu.fullscreen":    "Enter Full Screen",
		"menu.window":        "Window",
		"menu.minimize":      "Minimize",
		"menu.zoom":          "Zoom",
		"menu.front":         "Bring All to Front",
		"menu.help":          "Help",
		"menu.shortcuts":     "Keyboard Shortcuts",
		"menu.guide":         "Quick Start",
	},
}

var current atomic.Value

func init() {
	current.Store(Normalize(detectSystem()))
}

// Normalize maps any language tag (zh, zh_CN.UTF-8, zh-Hans, en-GB, ...) to a
// supported locale.
func Normalize(tag string) string {
	lower := strings.ToLower(strings.TrimSpace(tag))
	if strings.HasPrefix(lower, "zh") {
		return ZhCN
	}
	return EnUS
}

// Current returns the active native locale.
func Current() string {
	return current.Load().(string)
}

// Set switches the native locale and reports whether it changed.
func Set(tag string) bool {
	next := Normalize(tag)
	return current.Swap(next).(string) != next
}

// T translates key into the active locale, formatting args with fmt.
func T(key string, args ...any) string {
	text, ok := catalogs[Current()][key]
	if !ok {
		text, ok = catalogs[EnUS][key]
	}
	if !ok {
		return key
	}
	if len(args) > 0 {
		return fmt.Sprintf(text, args...)
	}
	return text
}
