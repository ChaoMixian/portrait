#!/usr/bin/env python3
"""Place the verified, compressed Bun artifact in a release bundle."""
import hashlib
import json
import os
from pathlib import Path
import sys
import tempfile
import urllib.request


def bundle(target, destination):
    root = Path(__file__).resolve().parent
    lock = json.loads((root / "bun-lock.json").read_text())
    artifact = lock["targets"][target]
    cache = root / ".tools" / "bun" / lock["version"] / artifact["asset"]
    cache.parent.mkdir(parents=True, exist_ok=True)
    data = cache.read_bytes() if cache.exists() else None
    if data is None or hashlib.sha256(data).hexdigest() != artifact["sha256"]:
        url = "https://github.com/oven-sh/bun/releases/download/bun-v" + lock["version"] + "/" + artifact["asset"]
        with urllib.request.urlopen(url, timeout=60) as response:
            data = response.read(150 * 1024 * 1024)
        if hashlib.sha256(data).hexdigest() != artifact["sha256"]:
            raise ValueError("Bun archive checksum mismatch")
        with tempfile.NamedTemporaryFile(dir=cache.parent, delete=False) as file:
            temp = Path(file.name)
            file.write(data)
        os.replace(temp, cache)
    destination = Path(destination)
    destination.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=destination, delete=False) as file:
        temp = Path(file.name)
        file.write(data)
    os.replace(temp, destination / "bun-runtime.zip")
    (destination / "bun-runtime.sha256").write_text(
        artifact["sha256"] + "  bun-runtime.zip\n", encoding="ascii"
    )
    (destination / "LICENSE.md").write_bytes((root / "bun-LICENSE.md").read_bytes())
    print("Bundled compressed Bun " + lock["version"] + " for " + target)


if __name__ == "__main__":
    bundle(sys.argv[1] + "/" + sys.argv[2], sys.argv[3])
