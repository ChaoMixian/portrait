package brand

import _ "embed"

//go:embed icon-512.png
var AppIconPNG []byte

// TrayIconPNG is the fixed-color tray icon used by non-macOS platforms.
//go:embed icon-64.png
var TrayIconPNG []byte

//go:embed tray-template.png
var TrayTemplatePNG []byte
