//go:build linux && !android && (amd64 || arm64) && !android && !ios

package screen

import (
	"github.com/planckdotgg/planck/pkg/capture/display"
	"github.com/planckdotgg/planck/pkg/encode"
	"github.com/planckdotgg/planck/pkg/encode/all"
	"github.com/planckdotgg/planck/pkg/gpu"
)

func planckEncodeDevices(_ *display.Source) []gpu.Device {
	return all.Devices()
}

func planckOpenEncoder(cfg encode.Config, dev gpu.Device) (encode.Encoder, error) {
	if cfg.Codec == encode.HEVC && (dev.Adapter.Vendor == gpu.VendorIntel || dev.Adapter.Vendor == gpu.VendorAMD) {
		if enc, err := openVAAPIVBREncoder(dev.Adapter, cfg); err == nil {
			return enc, nil
		}
	}
	return encode.Open(cfg, dev)
}

func planckSoftwareEncoder(encode.Config, *display.Source) (encode.Encoder, error) {
	return nil, encode.ErrUnsupported
}

func planckSupportsScaling(dev gpu.Device) bool {
	return dev.Adapter.Vendor == gpu.VendorIntel || dev.Adapter.Vendor == gpu.VendorAMD
}

func newFrameScaler(_ *display.Source) frameScaler { return nil }
