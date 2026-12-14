//go:build windows

package screen

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"strings"
	"syscall"
	"unsafe"
)

var (
	modShell32         = syscall.NewLazyDLL("shell32.dll")
	modGdi32           = syscall.NewLazyDLL("gdi32.dll")
	procSHGetFileInfoW = modShell32.NewProc("SHGetFileInfoW")
	procGetIconInfo    = modUser32.NewProc("GetIconInfo")
	procDestroyIcon    = modUser32.NewProc("DestroyIcon")
	procGetDC          = modUser32.NewProc("GetDC")
	procReleaseDC      = modUser32.NewProc("ReleaseDC")
	procGetObjectW     = modGdi32.NewProc("GetObjectW")
	procGetDIBits      = modGdi32.NewProc("GetDIBits")
	procDeleteObject   = modGdi32.NewProc("DeleteObject")
)

const (
	shgfiIcon      = 0x000000100
	shgfiLargeIcon = 0x000000000
	biRGB          = 0
	dibRGBColors   = 0
)

type shFileInfoW struct {
	HIcon         uintptr
	IIcon         int32
	DwAttributes  uint32
	SzDisplayName [260]uint16
	SzTypeName    [80]uint16
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type winBitmap struct {
	BmType       int32
	BmWidth      int32
	BmHeight     int32
	BmWidthBytes int32
	BmPlanes     uint16
	BmBitsPixel  uint16
	BmBits       uintptr
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

func platformAppIcon(appID, appPath, _ string) ([]byte, string, error) {
	target := strings.TrimSpace(appPath)
	if target == "" {
		target = strings.TrimSpace(appID)
	}
	if target == "" {
		return nil, "", errors.New("screen: app path is required")
	}
	pathPtr, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return nil, "", err
	}
	var shfi shFileInfoW
	r, _, _ := procSHGetFileInfoW.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		0,
		uintptr(unsafe.Pointer(&shfi)),
		unsafe.Sizeof(shfi),
		shgfiIcon|shgfiLargeIcon,
	)
	if r == 0 || shfi.HIcon == 0 {
		return nil, "", errors.New("screen: SHGetFileInfoW failed")
	}
	defer procDestroyIcon.Call(shfi.HIcon)

	var ii iconInfo
	ok, _, _ := procGetIconInfo.Call(shfi.HIcon, uintptr(unsafe.Pointer(&ii)))
	if ok == 0 {
		return nil, "", errors.New("screen: GetIconInfo failed")
	}
	if ii.HbmMask != 0 {
		defer procDeleteObject.Call(ii.HbmMask)
	}
	if ii.HbmColor != 0 {
		defer procDeleteObject.Call(ii.HbmColor)
	}
	if ii.HbmColor == 0 {
		return nil, "", errors.New("screen: icon has no color bitmap")
	}

	var bm winBitmap
	if got, _, _ := procGetObjectW.Call(ii.HbmColor, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm))); got == 0 {
		return nil, "", errors.New("screen: GetObjectW failed")
	}
	w, h := int(bm.BmWidth), int(bm.BmHeight)
	if w <= 0 || h <= 0 || w > 256 || h > 256 {
		return nil, "", errors.New("screen: invalid icon dimensions")
	}

	bih := bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:       int32(w),
		BiHeight:      -int32(h), // top-down DIB
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: biRGB,
	}
	bgra := make([]byte, w*h*4)
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return nil, "", errors.New("screen: GetDC failed")
	}
	defer procReleaseDC.Call(0, hdc)

	lines, _, _ := procGetDIBits.Call(
		hdc,
		ii.HbmColor,
		0,
		uintptr(h),
		uintptr(unsafe.Pointer(&bgra[0])),
		uintptr(unsafe.Pointer(&bih)),
		dibRGBColors,
	)
	if lines == 0 {
		return nil, "", errors.New("screen: GetDIBits failed")
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	hasAlpha := false
	for i := 0; i < len(bgra); i += 4 {
		if bgra[i+3] != 0 {
			hasAlpha = true
			break
		}
	}
	for i := 0; i < len(bgra); i += 4 {
		img.Pix[i+0] = bgra[i+2] // R
		img.Pix[i+1] = bgra[i+1] // G
		img.Pix[i+2] = bgra[i+0] // B
		if hasAlpha {
			img.Pix[i+3] = bgra[i+3]
		} else {
			img.Pix[i+3] = 0xff
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, "", err
	}
	return out.Bytes(), "image/png", nil
}
