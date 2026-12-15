#!/usr/bin/env python3
"""Generate native hosts from the exact Wails version pinned by go.mod."""
import json
import os
from pathlib import Path
import plistlib
import shutil
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
MODULE = json.loads(subprocess.check_output(['go', 'list', '-m', '-json', 'github.com/wailsapp/wails/v3'], cwd=ROOT))
WAILS = Path(MODULE['Dir']) / 'internal/commands/build_assets'
OUT = ROOT / 'build/.mobile'
APP_ID = os.environ.get('PORTRAIT_APP_ID', 'io.portrait.mesh')
GROUP = os.environ.get('PORTRAIT_APP_GROUP', 'group.' + APP_ID)


def android():
    target = OUT / 'android'
    if target.exists():
        for path in target.rglob('*'):
            path.chmod(0o755 if path.is_dir() else 0o644)
        target.chmod(0o755)
    shutil.copytree(WAILS / 'android', target, dirs_exist_ok=True)
    for path in target.rglob('*'):
        path.chmod(0o755 if path.is_dir() else 0o644)
    target.chmod(0o755)
    for icon in (target / 'app/src/main/res').glob('mipmap-*/*.png'):
        shutil.copyfile(ROOT / 'brand/icon-512.png', icon)
    java = target / 'app/src/main/java/com/wails/app'
    for source in (ROOT / 'build/mobile/android').glob('*.java'):
        shutil.copy2(source, java / source.name)
    activity = java / 'MainActivity.java'
    # Cleartext is restricted to the authenticated loopback gateway below.
    activity.write_text(activity.read_text().replace('WebSettings.MIXED_CONTENT_NEVER_ALLOW', 'WebSettings.MIXED_CONTENT_ALWAYS_ALLOW'))
    bridge = java / 'WailsBridge.java'
    share = (ROOT / 'build/mobile/android/share-file.java.txt').read_text()
    bridge.write_text(bridge.read_text().replace('String text = opts.optString("text", "");', share + '\n                String text = opts.optString("text", "");', 1))
    (target / 'app/src/main/res/xml/file_paths.xml').write_text('<paths><cache-path name="captures" path="captures/"/><files-path name="exports" path="exports/"/></paths>')
    manifest = target / 'app/src/main/AndroidManifest.xml'
    manifest.write_text((ROOT / 'build/mobile/android/AndroidManifest.xml').read_text().replace('PORTRAIT_APP_ID', APP_ID))
    (target / 'app/src/main/res/xml/network_security_config.xml').write_text('''<network-security-config>
 <base-config cleartextTrafficPermitted="false"/>
 <domain-config cleartextTrafficPermitted="true"><domain>127.0.0.1</domain></domain-config>
</network-security-config>''')
    gradle = target / 'app/build.gradle'
    gradle.write_text(gradle.read_text().replace('applicationId = "com.wails.app"', 'applicationId = ' + json.dumps(APP_ID)).replace('minSdk = 21', 'minSdk = 26'))
    mirror = os.environ.get('PORTRAIT_MAVEN_MIRROR', '')
    if mirror:
        from urllib.parse import urlparse
        if urlparse(mirror).scheme != 'https':
            raise SystemExit('PORTRAIT_MAVEN_MIRROR must use HTTPS')
        settings = target / 'settings.gradle'
        settings.write_text(settings.read_text().replace('repositories {', 'repositories {\n        maven { url ' + json.dumps(mirror) + ' }'))
    (target / 'gradlew').chmod(0o755)
    print(target)


def ios():
    target = OUT / 'ios'
    target.mkdir(parents=True, exist_ok=True)
    if (target / 'main.m').exists(): (target / 'main.m').chmod(0o644)
    shutil.copyfile(WAILS / 'ios/main.m', target / 'main.m')
    for source in (ROOT / 'build/mobile/ios').iterdir():
        if source.is_file(): shutil.copy2(source, target / source.name)
    common = {'CFBundleDevelopmentRegion': 'en', 'CFBundleExecutable': '$(EXECUTABLE_NAME)',
              'CFBundleIdentifier': '$(PRODUCT_BUNDLE_IDENTIFIER)', 'CFBundleInfoDictionaryVersion': '6.0',
              'CFBundleName': '$(PRODUCT_NAME)', 'CFBundleShortVersionString': '1.0.0', 'CFBundleVersion': '1',
              'PortraitAppGroup': GROUP}
    def plist(name, value): (target / name).write_bytes(plistlib.dumps(value))
    plist('App-Info.plist', {**common, 'CFBundlePackageType': 'APPL', 'CFBundleDisplayName': 'Portrait',
        'LSRequiresIPhoneOS': True, 'UILaunchScreen': {},
        'UISupportedInterfaceOrientations': ['UIInterfaceOrientationPortrait', 'UIInterfaceOrientationLandscapeLeft', 'UIInterfaceOrientationLandscapeRight'],
        'NSLocalNetworkUsageDescription': 'Connect to your Portrait mesh peers and local mesh service.',
        'NSAppTransportSecurity': {'NSAllowsLocalNetworking': True, 'NSExceptionDomains': {'127.0.0.1': {'NSExceptionAllowsInsecureHTTPLoads': True}}}})
    plist('VPN-Info.plist', {**common, 'CFBundlePackageType': 'XPC!', 'NSExtension': {
        'NSExtensionPointIdentifier': 'com.apple.networkextension.packet-tunnel', 'NSExtensionPrincipalClass': 'PacketTunnelProvider'}})
    entitlements = {'com.apple.security.application-groups': [GROUP], 'com.apple.developer.networking.networkextension': ['packet-tunnel-provider']}
    plist('App.entitlements', entitlements)
    plist('VPN.entitlements', entitlements)
    icons = target / 'Assets.xcassets/AppIcon.appiconset'
    icons.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(ROOT / 'brand/icon-1024.png', icons / 'icon.png')
    (icons / 'Contents.json').write_text(json.dumps({'images':[{'idiom':'universal', 'platform':'ios', 'size':'1024x1024', 'filename':'icon.png'}], 'info':{'author':'xcode', 'version':1}}))
    from xcode_project import generate
    generate(target, ROOT, APP_ID)
    print(target / 'Portrait.xcodeproj')


if __name__ == '__main__':
    {'android': android, 'ios': ios}[sys.argv[1]]()
