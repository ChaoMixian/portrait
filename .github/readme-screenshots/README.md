# README screenshots

`capture.mjs` generates every product image used by `README.md` and
`README.zh-CN.md`.

It builds the current WebUI and Portrait binary, starts a temporary four-node
mesh, gives the nodes a fake home directory, seeds machines, positions and
connections, installs the built-in monitor plugin, then logs into the real WebUI
with Playwright and captures:

- topology in light and dark mode
- machines and connections
- a tiled workspace with a terminal and file manager
- the installed plugin list and the performance monitor page

Nothing touches the developer's real Portrait data, home directory or plugin
deployments.

## Run

```sh
npm install
npx playwright install chromium
npm run capture
```

Use an installed Chrome instead of downloading Chromium:

```sh
PLAYWRIGHT_CHANNEL=chrome npm run capture
```

Useful environment variables:

| Variable | Default | Meaning |
| --- | --- | --- |
| `PORTRAIT_SHOTS_OUT` | `docs/readme` | Output directory |
| `PORTRAIT_SHOTS_LOCALE` | `en-US` | WebUI locale (`zh-CN` for the Chinese README) |
| `PORTRAIT_SHOTS_KEEP` | unset | Keep temporary node data and logs |
| `PORTRAIT_SHOTS_URL` | unset | Attach to an existing WebUI instead of starting nodes |
| `PORTRAIT_SHOTS_SKIP_BUILD` | unset | Reuse `web/dist` and `build/.dev/portrait` |
| `PORTRAIT_BIN` | unset | Reuse a specific Portrait binary |
| `PLAYWRIGHT_CHANNEL` | unset | Playwright browser channel, such as `chrome` |

The Chinese screenshots are written with:

```sh
PORTRAIT_SHOTS_LOCALE=zh-CN \
PORTRAIT_SHOTS_OUT=docs/readme/zh \
npm run capture
```
