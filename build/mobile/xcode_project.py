"""Generate a minimal, reviewable Xcode app + embedded packet-tunnel target."""
import json


def generate(target, root_dir, app_id):
    project = target / 'Portrait.xcodeproj'
    project.mkdir(exist_ok=True)
    objects = {}

    def obj(isa, **values):
        key = f'{len(objects)+1:024X}'
        objects[key] = {'isa': isa, **values}
        return key

    def file(path, file_type, tree='<group>'):
        return obj('PBXFileReference', lastKnownFileType=file_type, path=path, sourceTree=tree)

    products = obj('PBXGroup', children=[], name='Products', sourceTree='<group>')
    sources = obj('PBXGroup', children=[], sourceTree='<group>')
    root = obj('PBXGroup', children=[sources, products], sourceTree='<group>')
    app_product = file('Portrait.app', 'wrapper.application', 'BUILT_PRODUCTS_DIR')
    vpn_product = file('PortraitVPN.appex', 'wrapper.app-extension', 'BUILT_PRODUCTS_DIR')
    objects[products]['children'] = [app_product, vpn_product]
    frameworks = ['Foundation', 'UIKit', 'WebKit', 'Security', 'CoreFoundation', 'UniformTypeIdentifiers', 'LocalAuthentication', 'UserNotifications', 'AVFoundation', 'CoreLocation', 'CoreMotion', 'SystemConfiguration', 'NetworkExtension']

    def configurations(settings):
        return obj('XCConfigurationList', buildConfigurations=[obj('XCBuildConfiguration', name=name, buildSettings=settings) for name in ['Debug', 'Release']], defaultConfigurationIsVisible=0, defaultConfigurationName='Debug')

    global_config = configurations({'IPHONEOS_DEPLOYMENT_TARGET': '15.0', 'SDKROOT': 'iphoneos', 'ALWAYS_SEARCH_USER_PATHS': 'NO', 'CLANG_ENABLE_OBJC_ARC': 'YES', 'ENABLE_USER_SCRIPT_SANDBOXING': 'NO', 'CODE_SIGN_STYLE': 'Automatic', 'PORTRAIT_ROOT': str(root_dir), 'TARGETED_DEVICE_FAMILY': '1,2', 'SUPPORTED_PLATFORMS': 'iphoneos iphonesimulator', 'ARCHS': 'arm64'})

    def native(name, kind, product, source, identifier, info, ent, library):
        reference = file(source, 'sourcecode.c.objc')
        objects[sources]['children'].append(reference)
        build_file = obj('PBXBuildFile', fileRef=reference)
        compile_phase = obj('PBXSourcesBuildPhase', buildActionMask=2147483647, files=[build_file], runOnlyForDeploymentPostprocessing=0)
        script = obj('PBXShellScriptBuildPhase', buildActionMask=2147483647, files=[], inputPaths=[], outputPaths=['$(BUILT_PRODUCTS_DIR)/' + library + '.a'], alwaysOutOfDate=1,
            shellPath='/bin/sh', shellScript='sh "$PORTRAIT_ROOT/build/mobile/ios-archive.sh" ' + library, runOnlyForDeploymentPostprocessing=0)
        flags = ['$(inherited)', '-Wl,-force_load,$(BUILT_PRODUCTS_DIR)/' + library + '.a', '-lresolv']
        for framework in frameworks:
            flags += ['-framework', framework]
        settings = {'PRODUCT_NAME': name, 'PRODUCT_BUNDLE_IDENTIFIER': identifier, 'INFOPLIST_FILE': info, 'CODE_SIGN_ENTITLEMENTS': ent,
            'OTHER_LDFLAGS': flags, 'GENERATE_INFOPLIST_FILE': 'NO', 'SKIP_INSTALL': 'YES' if kind.endswith('app-extension') else 'NO'}
        if not kind.endswith('app-extension'):
            settings['ASSETCATALOG_COMPILER_APPICON_NAME'] = 'AppIcon'
        if kind.endswith('app-extension'):
            settings['APPLICATION_EXTENSION_API_ONLY'] = 'YES'
        return obj('PBXNativeTarget', name=name, productName=name, productType=kind, productReference=product, buildConfigurationList=configurations(settings), buildPhases=[script, compile_phase], dependencies=[], buildRules=[])

    vpn = native('PortraitVPN', 'com.apple.product-type.app-extension', vpn_product, 'PacketTunnelProvider.m', app_id+'.vpn', 'VPN-Info.plist', 'VPN.entitlements', 'portraitvpn')
    app = native('Portrait', 'com.apple.product-type.application', app_product, 'main.m', app_id, 'App-Info.plist', 'App.entitlements', 'portraitui')
    project_id = obj('PBXProject', attributes={'LastUpgradeCheck': '1600'}, buildConfigurationList=global_config, compatibilityVersion='Xcode 14.0', developmentRegion='en', knownRegions=['en', 'Base'], mainGroup=root, productRefGroup=products, projectDirPath='', projectRoot='', targets=[app, vpn])
    proxy = obj('PBXContainerItemProxy', containerPortal=project_id, proxyType=1, remoteGlobalIDString=vpn, remoteInfo='PortraitVPN')
    dependency = obj('PBXTargetDependency', target=vpn, targetProxy=proxy)
    objects[app]['dependencies'] = [dependency]
    assets = file('Assets.xcassets', 'folder.assetcatalog')
    objects[sources]['children'].append(assets)
    asset_build = obj('PBXBuildFile', fileRef=assets)
    objects[app]['buildPhases'].append(obj('PBXResourcesBuildPhase', buildActionMask=2147483647, files=[asset_build], runOnlyForDeploymentPostprocessing=0))
    embedded = obj('PBXBuildFile', fileRef=vpn_product, settings={'ATTRIBUTES': ['RemoveHeadersOnCopy', 'CodeSignOnCopy']})
    embed_phase = obj('PBXCopyFilesBuildPhase', buildActionMask=2147483647, dstPath='', dstSubfolderSpec=13, files=[embedded], name='Embed VPN', runOnlyForDeploymentPostprocessing=0)
    objects[app]['buildPhases'].append(embed_phase)

    def encode(value):
        if isinstance(value, dict):
            return '{\n' + '\n'.join(json.dumps(str(k))+' = '+encode(v)+';' for k, v in value.items()) + '\n}'
        if isinstance(value, list):
            return '(' + ','.join(encode(v) for v in value) + ')'
        if isinstance(value, int):
            return str(value)
        return json.dumps(value)

    (project / 'project.pbxproj').write_text('// !$*UTF8*$!\n' + encode({'archiveVersion': 1, 'classes': {}, 'objectVersion': 56, 'objects': objects, 'rootObject': project_id}))
    schemes = project / 'xcshareddata/xcschemes'
    schemes.mkdir(parents=True, exist_ok=True)
    reference = f'<BuildableReference BuildableIdentifier="primary" BlueprintIdentifier="{app}" BuildableName="Portrait.app" BlueprintName="Portrait" ReferencedContainer="container:Portrait.xcodeproj"/>'
    (schemes / 'Portrait.xcscheme').write_text(f'''<?xml version="1.0" encoding="UTF-8"?>
<Scheme LastUpgradeVersion="1600" version="1.3"><BuildAction parallelizeBuildables="NO" buildImplicitDependencies="YES"><BuildActionEntries><BuildActionEntry buildForTesting="YES" buildForRunning="YES" buildForProfiling="YES" buildForArchiving="YES" buildForAnalyzing="YES">{reference}</BuildActionEntry></BuildActionEntries></BuildAction><LaunchAction buildConfiguration="Debug" selectedDebuggerIdentifier="Xcode.DebuggerFoundation.Debugger.LLDB" selectedLauncherIdentifier="Xcode.IDEFoundation.Launcher.LLDB" launchStyle="0" useCustomWorkingDirectory="NO" ignoresPersistentStateOnLaunch="NO" debugDocumentVersioning="YES" debugServiceExtension="internal" allowLocationSimulation="YES"><BuildableProductRunnable runnableDebuggingMode="0">{reference}</BuildableProductRunnable></LaunchAction><ArchiveAction buildConfiguration="Release" revealArchiveInOrganizer="YES"/></Scheme>''')
