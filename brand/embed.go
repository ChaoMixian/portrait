package brand

import _ "embed"

//go:embed icon-dark-512.png
var AppIconPNG []byte

//go:embed icon-light-64.png
var TrayIconLightPNG []byte

//go:embed icon-dark-64.png
var TrayIconDarkPNG []byte

//go:embed tray-template.png
var TrayTemplatePNG []byte
