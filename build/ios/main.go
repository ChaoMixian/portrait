// Command ios generates Portrait's Xcode app and packet-tunnel extension targets.
package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"

	"portrait/build/internal/buildutil"
)

type dict = map[string]any

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "ios:", err)
		os.Exit(1)
	}
}

func run() error {
	config, err := buildutil.Load("ios")
	if err != nil {
		return err
	}
	if err = config.Initialize("ios"); err != nil {
		return err
	}
	if err = prepare(config); err != nil {
		return err
	}
	fmt.Println(filepath.Join(config.Output, "project/Portrait.xcodeproj"))
	return nil
}

func prepare(config buildutil.Config) error {
	identifier := regexp.MustCompile("^[[:alnum:]-]+(\\.[[:alnum:]-]+)+$")
	if !identifier.MatchString(config.AppID) || !identifier.MatchString(config.AppGroup) {
		return fmt.Errorf("invalid iOS bundle or App Group identifier")
	}
	project := filepath.Join(config.Output, "project")
	if err := buildutil.CopyFile(filepath.Join(config.Wails, "ios/main.m"), filepath.Join(project, "main.m")); err != nil {
		return err
	}
	for _, name := range []string{"PacketTunnelProvider.m", "PortraitCore.h"} {
		if err := buildutil.CopyFile(filepath.Join(config.Root, "internal/mobile/ios", name), filepath.Join(project, name)); err != nil {
			return err
		}
	}
	common := dict{
		"CFBundleDevelopmentRegion": "en", "CFBundleExecutable": "$(EXECUTABLE_NAME)",
		"CFBundleIdentifier": "$(PRODUCT_BUNDLE_IDENTIFIER)", "CFBundleInfoDictionaryVersion": "6.0",
		"CFBundleName": "$(PRODUCT_NAME)", "CFBundleShortVersionString": config.Version,
		"CFBundleVersion": config.Build, "PortraitAppGroup": config.AppGroup,
	}
	app := maps.Clone(common)
	maps.Copy(app, dict{
		"CFBundlePackageType": "APPL", "CFBundleDisplayName": "Portrait", "LSRequiresIPhoneOS": true,
		"UILaunchScreen":                   dict{},
		"UISupportedInterfaceOrientations": []string{"UIInterfaceOrientationPortrait", "UIInterfaceOrientationLandscapeLeft", "UIInterfaceOrientationLandscapeRight"},
		"NSLocalNetworkUsageDescription":   "Connect to your Portrait mesh peers and local mesh service.",
		"NSAppTransportSecurity":           dict{"NSAllowsLocalNetworking": true, "NSExceptionDomains": dict{"127.0.0.1": dict{"NSExceptionAllowsInsecureHTTPLoads": true}}},
	})
	vpn := maps.Clone(common)
	maps.Copy(vpn, dict{"CFBundlePackageType": "XPC!", "NSExtension": dict{
		"NSExtensionPointIdentifier": "com.apple.networkextension.packet-tunnel", "NSExtensionPrincipalClass": "PacketTunnelProvider",
	}})
	entitlements := dict{"com.apple.security.application-groups": []string{config.AppGroup}, "com.apple.developer.networking.networkextension": []string{"packet-tunnel-provider"}}
	for name, metadata := range map[string]dict{"App-Info.plist": app, "VPN-Info.plist": vpn, "App.entitlements": entitlements, "VPN.entitlements": entitlements} {
		if err := buildutil.WritePlist(filepath.Join(project, name), metadata); err != nil {
			return err
		}
	}
	icons := filepath.Join(project, "Assets.xcassets/AppIcon.appiconset")
	if err := buildutil.CopyFile(filepath.Join(config.Root, "brand/icon-1024.png"), filepath.Join(icons, "icon.png")); err != nil {
		return err
	}
	catalog, err := json.MarshalIndent(dict{"images": []dict{{"idiom": "universal", "platform": "ios", "size": "1024x1024", "filename": "icon.png"}}, "info": dict{"author": "xcode", "version": 1}}, "", "  ")
	if err != nil {
		return err
	}
	if err = buildutil.WriteFile(filepath.Join(icons, "Contents.json"), catalog, 0644); err != nil {
		return err
	}
	return writeProject(project, config.Root, config.AppID)
}
