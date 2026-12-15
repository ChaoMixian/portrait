// Command icon generates the platform icon files used by desktop packaging.
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

const (
	sourcePath   = "brand/icon-1024.png"
	macIconDir   = "build/darwin/AppIcon.icon"
	macAssetsDir = macIconDir + "/Assets"
	macAssetsCar = "build/darwin/Assets.car"
	macICNS      = "build/darwin/Portrait.icns"
)

const appIconManifest = `{
  "fill-specializations" : [
    {
      "value" : {
        "linear-gradient" : [
          "srgb:0.97000,0.97000,0.99000,1.00000",
          "srgb:0.90000,0.90000,0.94000,1.00000"
        ]
      }
    },
    {
      "appearance" : "dark",
      "value" : {
        "linear-gradient" : [
          "srgb:0.08500,0.09000,0.11000,1.00000",
          "srgb:0.17000,0.18000,0.21000,1.00000"
        ]
      }
    }
  ],
  "groups" : [
    {
      "layers" : [
        {
          "blend-mode" : "normal",
          "fill-specializations" : [
            {
              "value" : {
                "solid" : "srgb:0.95686,0.96471,0.98039,1.00000"
              }
            },
            {
              "appearance" : "dark",
              "value" : {
                "solid" : "srgb:0.95686,0.96471,0.98039,1.00000"
              }
            },
            {
              "appearance" : "tinted",
              "value" : {
                "solid" : "srgb:1.00000,1.00000,1.00000,1.00000"
              }
            }
          ],
          "glass" : false,
          "hidden" : false,
          "image-name" : "nodes.png",
          "name" : "nodes",
          "opacity" : 1,
          "position" : {
            "scale" : 0.84,
            "translation-in-points" : [
              0,
              0
            ]
          }
        },
        {
          "blend-mode" : "normal",
          "fill-specializations" : [
            {
              "value" : {
                "solid" : "srgb:0.53725,0.58824,0.66667,1.00000"
              }
            },
            {
              "appearance" : "dark",
              "value" : {
                "solid" : "srgb:0.68235,0.72549,0.78824,1.00000"
              }
            },
            {
              "appearance" : "tinted",
              "value" : {
                "solid" : "srgb:1.00000,1.00000,1.00000,1.00000"
              }
            }
          ],
          "glass" : false,
          "hidden" : false,
          "image-name" : "lines.png",
          "name" : "lines",
          "opacity" : 1,
          "position" : {
            "scale" : 0.84,
            "translation-in-points" : [
              0,
              0
            ]
          }
        },
        {
          "blend-mode" : "normal",
          "fill-specializations" : [
            {
              "value" : {
                "solid" : "srgb:0.10980,0.15686,0.22745,1.00000"
              }
            },
            {
              "appearance" : "dark",
              "value" : {
                "solid" : "srgb:0.14902,0.20392,0.28627,1.00000"
              }
            },
            {
              "appearance" : "tinted",
              "value" : {
                "solid" : "srgb:0.50000,0.50000,0.50000,1.00000"
              }
            }
          ],
          "glass" : false,
          "hidden" : false,
          "image-name" : "plate.png",
          "name" : "plate",
          "opacity" : 1,
          "position" : {
            "scale" : 0.84,
            "translation-in-points" : [
              0,
              0
            ]
          }
        }
      ],
      "shadow" : {
        "kind" : "neutral",
        "opacity" : 0.18
      },
      "translucency" : {
        "enabled" : false,
        "value" : 0.5
      }
    }
  ],
  "supported-platforms" : {
    "squares" : [
      "macOS"
    ]
  }
}
`

var (
	windowsSizes = []int{16, 20, 24, 32, 40, 48, 64, 128, 256}
	linuxSizes   = []int{16, 24, 32, 48, 64, 128, 256, 512}
	brandSizes   = []int{512, 64}
)

func main() {
	source, err := loadPNG(sourcePath)
	if err != nil {
		fatal(err)
	}

	for _, size := range brandSizes {
		path := fmt.Sprintf("brand/icon-%d.png", size)
		if err := writePNG(path, resize(source, size, size)); err != nil {
			fatal(err)
		}
	}
	for _, size := range windowsSizes {
		path := filepath.Join("build", "windows", "generated", fmt.Sprintf("icon-%d.png", size))
		if err := writePNG(path, resize(source, size, size)); err != nil {
			fatal(err)
		}
	}
	for _, size := range linuxSizes {
		path := filepath.Join("build", "linux", "icons", fmt.Sprintf("%dx%d", size, size), "apps", "portrait.png")
		if err := writePNG(path, resize(source, size, size)); err != nil {
			fatal(err)
		}
	}
	if err := writeAppIconManifest(); err != nil {
		fatal(err)
	}
	if err := writeAlphaMask(source, filepath.Join(macAssetsDir, "plate.png")); err != nil {
		fatal(err)
	}
	if err := writeMask(source, filepath.Join(macAssetsDir, "lines.png"), color.NRGBA{R: 0x89, G: 0x96, B: 0xaa, A: 0xff}); err != nil {
		fatal(err)
	}
	if err := writeMask(source, filepath.Join(macAssetsDir, "nodes.png"), color.NRGBA{R: 0xf4, G: 0xf6, B: 0xfa, A: 0xff}); err != nil {
		fatal(err)
	}
	if os.Getenv("PORTRAIT_ICON_MACOS") == "1" {
		if runtime.GOOS != "darwin" {
			fatal(fmt.Errorf("compiled macOS icons require macOS"))
		}
		if err := makeICNS(source); err != nil {
			fatal(fmt.Errorf("icns: %w", err))
		}
		if err := compileAppIcon(); err != nil {
			fatal(fmt.Errorf("AppIcon.car: %w", err))
		}
	}
	fmt.Printf("generated brand, Windows, Linux and macOS icon assets\n")
}

func loadPNG(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	return img, nil
}

func writePNG(path string, img image.Image) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// writeMask keeps pixels painted in target and turns them into a black
// alpha mask for Icon Composer. The flat source colours make this exact
// enough to split the mark into independently tinted layers.
func writeMask(src image.Image, path string, target color.NRGBA) error {
	bounds := src.Bounds()
	dst := image.NewNRGBA(bounds)
	const tolerance = 10
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			if c.A == 0 {
				continue
			}
			dr := int(c.R) - int(target.R)
			dg := int(c.G) - int(target.G)
			db := int(c.B) - int(target.B)
			if dr*dr+dg*dg+db*db > tolerance*tolerance {
				continue
			}
			dst.SetNRGBA(x, y, color.NRGBA{A: c.A})
		}
	}
	return writePNG(path, dst)
}

// writeAlphaMask keeps the complete silhouette as a black alpha layer. The
// plate is behind every line and node, so the source alpha is its shape.
func writeAlphaMask(src image.Image, path string) error {
	bounds := src.Bounds()
	dst := image.NewNRGBA(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			if c.A == 0 {
				continue
			}
			dst.SetNRGBA(x, y, color.NRGBA{A: c.A})
		}
	}
	return writePNG(path, dst)
}

// writeAppIconManifest keeps the layer order in the generator: Icon Composer
// treats the first layer as topmost, so nodes are above lines and the plate
// is the bottom layer.
func writeAppIconManifest() error {
	if err := os.MkdirAll(macAssetsDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(macIconDir, "icon.json"), []byte(appIconManifest), 0o644)
}

func makeICNS(source image.Image) error {
	if _, err := exec.LookPath("iconutil"); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "portrait-iconset-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	set := filepath.Join(tmp, "Portrait.iconset")
	entries := []struct {
		name string
		size int
	}{
		{"icon_16x16.png", 16},
		{"icon_16x16@2x.png", 32},
		{"icon_32x32.png", 32},
		{"icon_32x32@2x.png", 64},
		{"icon_128x128.png", 128},
		{"icon_128x128@2x.png", 256},
		{"icon_256x256.png", 256},
		{"icon_256x256@2x.png", 512},
		{"icon_512x512.png", 512},
		{"icon_512x512@2x.png", 1024},
	}
	for _, entry := range entries {
		if err := writePNG(filepath.Join(set, entry.name), resize(source, entry.size, entry.size)); err != nil {
			return err
		}
	}
	out, err := exec.Command("iconutil", "-c", "icns", set, "-o", macICNS).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}
	return nil
}

func compileAppIcon() error {
	if _, err := exec.LookPath("actool"); err != nil {
		return err
	}
	if _, err := os.Stat(macIconDir); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "portrait-appicon-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	out, err := exec.Command(
		"actool", macIconDir,
		"--compile", tmp,
		"--platform", "macosx",
		"--minimum-deployment-target", "13.0",
		"--target-device", "mac",
		"--app-icon", "AppIcon",
		"--output-partial-info-plist", filepath.Join(tmp, "partial.plist"),
	).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(tmp, "Assets.car"))
	if err != nil {
		return err
	}
	return os.WriteFile(macAssetsCar, data, 0o644)
}

// resize uses a box filter. The source artwork is 1024px square and the
// generated sizes are small, so this keeps edges stable without another
// image dependency or a platform-specific resizer.
func resize(src image.Image, width, height int) *image.NRGBA {
	bounds := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		sy0 := bounds.Min.Y + y*bounds.Dy()/height
		sy1 := bounds.Min.Y + (y+1)*bounds.Dy()/height
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for x := 0; x < width; x++ {
			sx0 := bounds.Min.X + x*bounds.Dx()/width
			sx1 := bounds.Min.X + (x+1)*bounds.Dx()/width
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			var r, g, b, a uint64
			var n uint64
			for sy := sy0; sy < sy1; sy++ {
				for sx := sx0; sx < sx1; sx++ {
					c := color.NRGBAModel.Convert(src.At(sx, sy)).(color.NRGBA)
					r += uint64(c.R)
					g += uint64(c.G)
					b += uint64(c.B)
					a += uint64(c.A)
					n++
				}
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(r / n),
				G: uint8(g / n),
				B: uint8(b / n),
				A: uint8(a / n),
			})
		}
	}
	return dst
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "icon:", err)
	os.Exit(1)
}
