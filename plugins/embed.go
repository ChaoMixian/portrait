// Package builtin contains release assets only; the host never imports plugin logic.
package builtin

import "embed"

//go:embed monitor/portrait.plugin.json monitor/package.json monitor/src monitor/web
var Files embed.FS
