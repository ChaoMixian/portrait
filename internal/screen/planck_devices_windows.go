//go:build windows

package screen

import (
	"github.com/planckdotgg/planck/pkg/capture/display"
	"github.com/planckdotgg/planck/pkg/encode"
	_ "github.com/planckdotgg/planck/pkg/encode/all"
	"github.com/planckdotgg/planck/pkg/gpu"
)

func planckEncodeDevices(src *display.Source) []gpu.Device {
	if src == nil {
		return nil
	}
	return []gpu.Device{src.Device}
}

func planckOpenEncoder(cfg encode.Config, dev gpu.Device) (encode.Encoder, error) {
	return encode.Open(cfg, dev)
}

func planckSupportsScaling(_ gpu.Device) bool { return false }
