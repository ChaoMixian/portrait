#!/usr/bin/env python3
"""Keep anet's Android interface discovery without private Go zone-cache writes.

anet v0.0.5 links to net.zoneCache and x/net's internal zoneCache. Go 1.23+
rejects those symbols, and their private layouts are not an ABI. Removing
these optional cache writes retains enumeration without disabling link checks.
Use numeric scopes for IPv6 link-local endpoints on Android.
"""
import json
from pathlib import Path
import subprocess
import shutil

root = Path(__file__).resolve().parents[2]
module = json.loads(subprocess.check_output(['go', 'list', '-m', '-json', 'github.com/wlynxg/anet'], cwd=root))
if module['Version'] != 'v0.0.5':
    raise SystemExit('Review the anet compatibility patch before changing the dependency version')
source = Path(module['Dir']) / 'interface_android.go'
text = source.read_text()
start = text.index('// An ipv6ZoneCache')
end = text.index('// If the ifindex is zero', start)
text = text[:start] + text[end:]
cache = '\tif len(ift) != 0 {\n\t\tzoneCache.update(ift, true)\n\t\tzoneCacheX.update(ift, true)\n\t}\n'
assert text.count(cache) == 2
text = text.replace(cache, '').replace('\t"sync"\n', '').replace('\t"time"\n', '')
out = root / 'build/.mobile/anet'
out.mkdir(parents=True, exist_ok=True)
for original in Path(module['Dir']).glob('*'):
    if original.is_file():
        destination=out / original.name
        if destination.exists(): destination.chmod(0o644)
        shutil.copyfile(original,destination)
patched = out / source.name
patched.write_text(text)
(out / 'LICENSE').write_text((Path(module['Dir']) / 'LICENSE').read_text())
modfile = out.parent / 'android.mod'
modfile.write_text((root / 'go.mod').read_text() + '\nreplace github.com/wlynxg/anet => ' + json.dumps(str(out)) + '\n')
shutil.copyfile(root / 'go.sum', out.parent / 'android.sum')
