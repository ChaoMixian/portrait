package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/template"

	"portrait/build/internal/buildutil"
)

//go:embed Portrait.xcscheme.tmpl
var schemeTemplate string

// xcodeProject assigns deterministic identifiers and preserves typed references
// until the OpenStep property-list encoder writes the project file.
type xcodeProject struct{ objects map[string]dict }

func (p *xcodeProject) add(isa string, values dict) string {
	key := fmt.Sprintf("%024X", len(p.objects)+1)
	values["isa"] = isa
	p.objects[key] = values
	return key
}

func (p *xcodeProject) file(path, kind, tree string) string {
	return p.add("PBXFileReference", dict{"lastKnownFileType": kind, "path": path, "sourceTree": tree})
}

func (p *xcodeProject) configurations(settings dict) string {
	configurations := []string{}
	for _, name := range []string{"Debug", "Release"} {
		configurations = append(configurations, p.add("XCBuildConfiguration", dict{"name": name, "buildSettings": settings}))
	}
	return p.add("XCConfigurationList", dict{"buildConfigurations": configurations, "defaultConfigurationIsVisible": 0, "defaultConfigurationName": "Debug"})
}

func (p *xcodeProject) appendReference(object, field, reference string) {
	p.objects[object][field] = append(p.objects[object][field].([]string), reference)
}

func (p *xcodeProject) native(sources, name, kind, product, source, identifier, info, entitlements, library string) string {
	reference := p.file(source, "sourcecode.c.objc", "<group>")
	p.appendReference(sources, "children", reference)
	buildFile := p.add("PBXBuildFile", dict{"fileRef": reference})
	compile := p.add("PBXSourcesBuildPhase", dict{"buildActionMask": 2147483647, "files": []string{buildFile}, "runOnlyForDeploymentPostprocessing": 0})
	script := p.add("PBXShellScriptBuildPhase", dict{
		"buildActionMask": 2147483647, "files": []string{}, "inputPaths": []string{},
		"outputPaths": []string{"$(BUILT_PRODUCTS_DIR)/" + library + ".a"}, "alwaysOutOfDate": 1,
		"shellPath": "/bin/sh", "shellScript": "sh \"$PORTRAIT_ROOT/build/build-ios-archive.sh\" " + library,
		"runOnlyForDeploymentPostprocessing": 0,
	})
	flags := []string{"$(inherited)", "-Wl,-force_load,$(BUILT_PRODUCTS_DIR)/" + library + ".a", "-lresolv"}
	for _, framework := range []string{"Foundation", "UIKit", "WebKit", "Security", "CoreFoundation", "UniformTypeIdentifiers", "LocalAuthentication", "UserNotifications", "AVFoundation", "CoreLocation", "CoreMotion", "SystemConfiguration", "NetworkExtension"} {
		flags = append(flags, "-framework", framework)
	}
	settings := dict{"PRODUCT_NAME": name, "PRODUCT_BUNDLE_IDENTIFIER": identifier, "INFOPLIST_FILE": info, "CODE_SIGN_ENTITLEMENTS": entitlements, "OTHER_LDFLAGS": flags, "GENERATE_INFOPLIST_FILE": "NO", "SKIP_INSTALL": "NO"}
	if strings.HasSuffix(kind, "app-extension") {
		settings["SKIP_INSTALL"] = "YES"
		settings["APPLICATION_EXTENSION_API_ONLY"] = "YES"
	} else {
		settings["ASSETCATALOG_COMPILER_APPICON_NAME"] = "AppIcon"
	}
	configurations := p.configurations(settings)
	return p.add("PBXNativeTarget", dict{
		"name": name, "productName": name, "productType": kind, "productReference": product,
		"buildConfigurationList": configurations, "buildPhases": []string{script, compile}, "dependencies": []string{}, "buildRules": []string{},
	})
}

func makeProject(rootDir, appID string) (*xcodeProject, string, string) {
	p := &xcodeProject{objects: make(map[string]dict)}
	products := p.add("PBXGroup", dict{"children": []string{}, "name": "Products", "sourceTree": "<group>"})
	sources := p.add("PBXGroup", dict{"children": []string{}, "sourceTree": "<group>"})
	root := p.add("PBXGroup", dict{"children": []string{sources, products}, "sourceTree": "<group>"})
	appProduct := p.file("Portrait.app", "wrapper.application", "BUILT_PRODUCTS_DIR")
	vpnProduct := p.file("PortraitVPN.appex", "wrapper.app-extension", "BUILT_PRODUCTS_DIR")
	p.objects[products]["children"] = []string{appProduct, vpnProduct}
	global := p.configurations(dict{
		"IPHONEOS_DEPLOYMENT_TARGET": "15.0", "SDKROOT": "iphoneos", "ALWAYS_SEARCH_USER_PATHS": "NO",
		"CLANG_ENABLE_OBJC_ARC": "YES", "ENABLE_USER_SCRIPT_SANDBOXING": "NO", "CODE_SIGN_STYLE": "Automatic",
		"PORTRAIT_ROOT": rootDir, "TARGETED_DEVICE_FAMILY": "1,2", "SUPPORTED_PLATFORMS": "iphoneos iphonesimulator", "ARCHS": "arm64",
	})
	vpn := p.native(sources, "PortraitVPN", "com.apple.product-type.app-extension", vpnProduct, "PacketTunnelProvider.m", appID+".vpn", "VPN-Info.plist", "VPN.entitlements", "portraitvpn")
	app := p.native(sources, "Portrait", "com.apple.product-type.application", appProduct, "main.m", appID, "App-Info.plist", "App.entitlements", "portraitui")
	project := p.add("PBXProject", dict{
		"attributes": dict{"LastUpgradeCheck": "1600"}, "buildConfigurationList": global, "compatibilityVersion": "Xcode 14.0",
		"developmentRegion": "en", "knownRegions": []string{"en", "Base"}, "mainGroup": root, "productRefGroup": products,
		"projectDirPath": "", "projectRoot": "", "targets": []string{app, vpn},
	})
	proxy := p.add("PBXContainerItemProxy", dict{"containerPortal": project, "proxyType": 1, "remoteGlobalIDString": vpn, "remoteInfo": "PortraitVPN"})
	dependency := p.add("PBXTargetDependency", dict{"target": vpn, "targetProxy": proxy})
	p.objects[app]["dependencies"] = []string{dependency}
	assets := p.file("Assets.xcassets", "folder.assetcatalog", "<group>")
	p.appendReference(sources, "children", assets)
	assetBuild := p.add("PBXBuildFile", dict{"fileRef": assets})
	resources := p.add("PBXResourcesBuildPhase", dict{"buildActionMask": 2147483647, "files": []string{assetBuild}, "runOnlyForDeploymentPostprocessing": 0})
	p.appendReference(app, "buildPhases", resources)
	embedded := p.add("PBXBuildFile", dict{"fileRef": vpnProduct, "settings": dict{"ATTRIBUTES": []string{"RemoveHeadersOnCopy", "CodeSignOnCopy"}}})
	embed := p.add("PBXCopyFilesBuildPhase", dict{"buildActionMask": 2147483647, "dstPath": "", "dstSubfolderSpec": 13, "files": []string{embedded}, "name": "Embed VPN", "runOnlyForDeploymentPostprocessing": 0})
	p.appendReference(app, "buildPhases", embed)
	return p, project, app
}

func encodeOpenStep(output *strings.Builder, value any) error {
	switch value := value.(type) {
	case map[string]dict:
		converted := dict{}
		for key, item := range value {
			converted[key] = item
		}
		return encodeOpenStep(output, converted)
	case dict:
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		output.WriteString("{\n")
		for _, key := range keys {
			output.WriteString(strconv.Quote(key) + " = ")
			if err := encodeOpenStep(output, value[key]); err != nil {
				return err
			}
			output.WriteString(";\n")
		}
		output.WriteString("}")
	case []string:
		output.WriteString("(")
		for index, item := range value {
			if index > 0 {
				output.WriteByte(',')
			}
			output.WriteString(strconv.Quote(item))
		}
		output.WriteString(")")
	case int:
		output.WriteString(strconv.Itoa(value))
	case string:
		output.WriteString(strconv.Quote(value))
	default:
		return fmt.Errorf("unsupported Xcode project value %T", value)
	}
	return nil
}

func writeProject(target, rootDir, appID string) error {
	p, root, app := makeProject(rootDir, appID)
	var data strings.Builder
	data.WriteString("// !$*UTF8*$!\n")
	if err := encodeOpenStep(&data, dict{"archiveVersion": 1, "classes": dict{}, "objectVersion": 56, "objects": p.objects, "rootObject": root}); err != nil {
		return err
	}
	project := filepath.Join(target, "Portrait.xcodeproj")
	if err := buildutil.WriteFile(filepath.Join(project, "project.pbxproj"), []byte(data.String()), 0644); err != nil {
		return err
	}
	scheme, err := template.New("scheme").Parse(schemeTemplate)
	if err != nil {
		return err
	}
	var xml bytes.Buffer
	if err = scheme.Execute(&xml, app); err != nil {
		return err
	}
	return buildutil.WriteFile(filepath.Join(project, "xcshareddata/xcschemes/Portrait.xcscheme"), xml.Bytes(), 0644)
}
