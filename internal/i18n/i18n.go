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
		"tray.show":         "显示主窗口",
		"tray.hide":         "隐藏到托盘",
		"tray.autostart":    "开机自启",
		"tray.openBrowser":  "在浏览器中打开",
		"tray.quit":         "退出 Portrait",
		"tray.tun":          "TUN 虚拟网卡",
		"tray.tunActive":    "TUN 虚拟网卡（已开启 · %s）",
		"tray.tunNeedsAuth": "TUN 虚拟网卡（需要授权）",
		"tray.tunError":     "TUN 虚拟网卡（异常）",
		"status.connecting": "Portrait（连接中…）",
		"status.online":     "%d/%d 在线",
	},
	EnUS: {
		"tray.show":         "Show Portrait",
		"tray.hide":         "Hide to Tray",
		"tray.autostart":    "Launch at Login",
		"tray.openBrowser":  "Open in Browser",
		"tray.quit":         "Quit Portrait",
		"tray.tun":          "TUN Interface",
		"tray.tunActive":    "TUN Interface (On · %s)",
		"tray.tunNeedsAuth": "TUN Interface (Permission Needed)",
		"tray.tunError":     "TUN Interface (Error)",
		"status.connecting": "Portrait (connecting…)",
		"status.online":     "%d/%d online",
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
