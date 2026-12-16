package sdkassets

import "embed"

//go:embed plugin-sdk/index.ts plugin-ui/bridge.js
var Files embed.FS
