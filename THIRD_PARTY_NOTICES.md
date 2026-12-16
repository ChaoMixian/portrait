# Third-party notices

Portrait's remote desktop uses components from **Planck**
(https://github.com/planckdotgg/planck), Copyright the Planck contributors,
licensed under the Apache License, Version 2.0.

The imported modules provide display capture, hardware video encoding,
input injection, desktop audio, and clipboard access. The Apache-2.0 license
text is available at:

https://www.apache.org/licenses/LICENSE-2.0

Mobile hosts are generated from Wails v3.1.0 (https://github.com/wailsapp/wails),
licensed under the MIT License; the upstream module includes its license.

Android builds include a compatibility copy of anet v0.0.5
(https://github.com/wlynxg/anet), Copyright (c) 2023, wlynxg, under the
BSD 3-Clause License. Its optional writes to private Go IPv6 zone caches are
removed for compatibility with current Go toolchains. The full license is
copied beside the generated source in build/android/generated/anet/LICENSE.

## Bun

Release bundles include the official compressed Bun 1.4.5 archive. Portrait
verifies and extracts it under the node data directory on first use. Its
upstream license and bundled component notices are included in
runtime/LICENSE.md (or BUN-LICENSE.md in the Linux package documentation
directory).
Source: https://github.com/oven-sh/bun/tree/bun-v1.4.5
