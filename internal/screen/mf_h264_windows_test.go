//go:build windows

package screen

import (
	"bytes"
	"context"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/planckdotgg/planck/pkg/capture"
	"github.com/planckdotgg/planck/pkg/capture/display"
	"github.com/planckdotgg/planck/pkg/encode"
	"github.com/planckdotgg/planck/pkg/gpu"
)

var (
	testD3D11       = syscall.NewLazyDLL("d3d11.dll")
	procCreateD3D11 = testD3D11.NewProc("D3D11CreateDevice")
)

func TestMFH264Encoder(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_SCREEN") != "1" {
		t.Skip("set PORTRAIT_LIVE_SCREEN=1 to exercise Media Foundation encoding")
	}
	dev, ctx := createTestDevice(t)
	defer comRelease(dev)
	defer comRelease(ctx)
	src := &display.Source{Device: gpu.Device{Handle: dev}}

	const width, height = 640, 360
	pixels := make([]byte, width*height*4)
	for i := 0; i < len(pixels); i += 4 {
		pixels[i+0] = 40
		pixels[i+1] = 120
		pixels[i+2] = 200
		pixels[i+3] = 255
	}
	desc := d3d11Texture2DDesc{
		Width: width, Height: height, MipLevels: 1, ArraySize: 1,
		Format: dxgiFormatB8G8R8A8, SampleCount: 1,
	}
	init := struct {
		Mem        uintptr
		Pitch      uint32
		SlicePitch uint32
	}{uintptr(unsafe.Pointer(&pixels[0])), uint32(width * 4), 0}
	var texture uintptr
	if hr := comCall(src.Device.Handle, slotDevCreateTexture2D, uintptr(unsafe.Pointer(&desc)), uintptr(unsafe.Pointer(&init)), uintptr(unsafe.Pointer(&texture))); int32(hr) < 0 || texture == 0 {
		t.Fatal("create source texture")
	}
	defer comRelease(texture)

	enc, err := newMFH264Encoder(encode.Config{
		Codec: encode.H264, Chroma: encode.NV12, Source: capture.FormatBGRA8,
		Width: width, Height: height, FPS: 30, BitrateKbps: 2000,
	}, src)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()

	frame := capture.Frame{Surface: texture, Format: capture.FormatBGRA8, Width: width, Height: height}
	var packet encode.Packet
	for i := 0; i < 30 && len(packet.Data) == 0; i++ {
		packet, err = enc.Encode(frame, i == 0, nil)
		if err != nil {
			t.Fatalf("encode frame %d: %v", i, err)
		}
	}
	if len(packet.Data) == 0 {
		t.Fatal("software encoder produced no H.264 packet")
	}
	if !bytes.HasPrefix(packet.Data, []byte{0, 0, 0, 1}) {
		t.Fatalf("packet is not Annex-B: %x", packet.Data[:min(len(packet.Data), 16)])
	}
	if !h264HasIDR(packet.Data) {
		t.Fatal("first packet has no IDR slice")
	}
	t.Logf("encoded %d bytes, keyframe=%v, pts=%d", len(packet.Data), packet.Keyframe, packet.PTS)
	time.Sleep(10 * time.Millisecond)
}

func TestPlanckSoftwareFallback(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_SCREEN") != "1" {
		t.Skip("set PORTRAIT_LIVE_SCREEN=1 to exercise the software fallback")
	}
	req := Request{Codec: "h264", FPS: 30, MaxWidth: 1280, Bitrate: 2000}
	video, err := openPlanckVideo(req, "h264")
	if err != nil {
		t.Skipf("open display: %v", err)
	}
	defer video.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i := 0; i < 30; i++ {
		frame, err := video.Capture(ctx, req)
		if err != nil {
			t.Fatalf("capture: %v", err)
		}
		if len(frame.Data) == 0 {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if frame.Codec != "h264" || !frame.Keyframe || !bytes.HasPrefix(frame.Data, []byte{0, 0, 0, 1}) {
			t.Fatalf("unexpected frame: codec=%s key=%v head=%x", frame.Codec, frame.Keyframe, frame.Data[:min(len(frame.Data), 8)])
		}
		t.Logf("fallback encoded %dx%d, %d bytes", frame.Width, frame.Height, len(frame.Data))
		return
	}
	t.Fatal("software fallback produced no frame")
}

func TestPlanckSoftwareEncoderSelection(t *testing.T) {
	if os.Getenv("PORTRAIT_LIVE_SCREEN") != "1" {
		t.Skip("set PORTRAIT_LIVE_SCREEN=1 to exercise the software fallback")
	}
	dev, ctx := createTestDevice(t)
	defer comRelease(dev)
	defer comRelease(ctx)
	const width, height = 640, 360
	pixels := make([]byte, width*height*4)
	for i := 0; i < len(pixels); i += 4 {
		pixels[i+0] = 40
		pixels[i+1] = 120
		pixels[i+2] = 200
		pixels[i+3] = 255
	}
	desc := d3d11Texture2DDesc{
		Width: width, Height: height, MipLevels: 1, ArraySize: 1,
		Format: dxgiFormatB8G8R8A8, SampleCount: 1,
	}
	init := struct {
		Mem        uintptr
		Pitch      uint32
		SlicePitch uint32
	}{uintptr(unsafe.Pointer(&pixels[0])), uint32(width * 4), 0}
	var texture uintptr
	if hr := comCall(dev, slotDevCreateTexture2D, uintptr(unsafe.Pointer(&desc)), uintptr(unsafe.Pointer(&init)), uintptr(unsafe.Pointer(&texture))); int32(hr) < 0 || texture == 0 {
		t.Fatal("create source texture")
	}
	defer comRelease(texture)

	video := &planckVideo{
		src:     &display.Source{Device: gpu.Device{Handle: dev}},
		fps:     30,
		bitrate: 2000,
	}
	frame := capture.Frame{Surface: texture, Format: capture.FormatBGRA8, Width: width, Height: height}
	if err := video.openEncoder(frame, Request{FPS: 30, MaxWidth: width, Bitrate: 2000, Codec: "h264"}); err != nil {
		t.Fatal(err)
	}
	if video.enc == nil || video.codec != encode.H264 {
		t.Fatalf("encoder = %T, codec = %v", video.enc, video.codec)
	}
	defer video.enc.Close()
	t.Logf("selected %T with codec %v", video.enc, video.codec)
}

func createTestDevice(t *testing.T) (uintptr, uintptr) {
	t.Helper()
	const (
		driverHardware = 1
		driverWARP     = 5
		bgraSupport    = 0x20
		videoSupport   = 0x800
		featureLevel11 = 0xb000
	)
	levels := []uint32{0xc100, 0xb100, featureLevel11}
	for _, driver := range []uintptr{driverHardware, driverWARP} {
		var dev, ctx uintptr
		var level uint32
		hr, _, _ := procCreateD3D11.Call(
			0, driver, 0, bgraSupport|videoSupport,
			uintptr(unsafe.Pointer(&levels[0])), uintptr(len(levels)), 7,
			uintptr(unsafe.Pointer(&dev)), uintptr(unsafe.Pointer(&level)), uintptr(unsafe.Pointer(&ctx)),
		)
		if int32(hr) >= 0 && dev != 0 && ctx != 0 {
			return dev, ctx
		}
	}
	t.Fatal("D3D11CreateDevice failed")
	return 0, 0
}
