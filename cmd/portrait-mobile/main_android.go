package main

import (
	"path/filepath"

	"portrait/internal/mobileffi"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func init()           { application.RegisterAndroidMain(main) }
func dataDir() string { return filepath.Join(application.Mobile.StoragePath(), "mesh") }
func connectVPN()     { application.Mobile.OpenURL("portrait-mesh://connect") } // The activity requests VPN consent before starting VpnService.

func vpnError() string { return mobileffi.LastError() }
