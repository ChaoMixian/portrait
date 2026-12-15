package main

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"path/filepath"
	"portrait/internal/mobileffi"
)

func init()           { application.RegisterAndroidMain(main) }
func dataDir() string { return filepath.Join(application.Mobile.StoragePath(), "mesh") }
func connectVPN()     { application.Mobile.OpenURL("portrait-mesh://connect") } // The activity requests VPN consent before starting VpnService.

func vpnError() string { return mobileffi.LastError() }
