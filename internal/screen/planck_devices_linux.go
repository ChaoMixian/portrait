//go:build linux && !android && (amd64 || arm64)

package screen

import (
	"github.com/planckdotgg/planck/pkg/capture/display"
	"github.com/planckdotgg/planck/pkg/encode/all"
	"github.com/planckdotgg/planck/pkg/gpu"
)

func planckEncodeDevices(_ *display.Source) []gpu.Device {
	return all.Devices()
}
