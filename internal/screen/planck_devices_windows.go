//go:build windows

package screen

import (
	"github.com/planckdotgg/planck/pkg/capture/display"
	_ "github.com/planckdotgg/planck/pkg/encode/all"
	"github.com/planckdotgg/planck/pkg/gpu"
)

func planckEncodeDevices(src *display.Source) []gpu.Device {
	if src == nil {
		return nil
	}
	return []gpu.Device{src.Device}
}
