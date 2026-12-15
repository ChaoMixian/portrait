//go:build android || ios

package main

import (
	"errors"
	"io/fs"
	"net/http"
	"path"
	"runtime"
	"strings"

	"portrait/internal/mobile"
	webassets "portrait/web"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type MobileService struct{}

func (*MobileService) Status() string { return vpnError() }

func (*MobileService) Bootstrap() (mobile.Connection, error) {
	dir := dataDir()
	if dir == "" {
		return mobile.Connection{}, errors.New("App storage is unavailable; check App Group signing")
	}
	return mobile.ReadConnection(dir)
}
func (*MobileService) Platform() string { return runtime.GOOS }
func (*MobileService) Connect()         { connectVPN() }

func main() {
	assets, err := webassets.DistFS()
	if err != nil {
		panic(err)
	}
	app := application.New(application.Options{
		Name:     "Portrait",
		Services: []application.Service{application.NewService(&MobileService{})},
		Assets:   application.AssetOptions{Handler: mobileAssets(assets)},
		Flags:    map[string]any{"portraitMobile": runtime.GOOS},
		IOS:      application.IOSOptions{DisableBounce: true, DisableScroll: true, DisableLinkPreview: true, EnableInlineMediaPlayback: true},
	})
	app.Window.NewWithOptions(application.WebviewWindowOptions{Title: "Portrait"})
	if err = app.Run(); err != nil {
		panic(err)
	}
}

func mobileAssets(assets fs.FS) http.Handler {
	files := http.FileServerFS(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path.Ext(r.URL.Path) == "" || r.URL.Path == "/index.html" {
			data, err := fs.ReadFile(assets, "index.html")
			if err != nil {
				http.Error(w, "Missing frontend", 500)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			html := strings.Replace(string(data), "<head>", "<head><meta name=\"portrait-platform\" content=\""+runtime.GOOS+"\">", 1)
			_, _ = w.Write([]byte(html))
			return
		}
		files.ServeHTTP(w, r)
	})
}
