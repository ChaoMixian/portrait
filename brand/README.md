# Portrait icon

Dark dock-style six-node mesh icon.

- **Primary:** `icon.svg`
- **Rendered master:** `icon-1024.png` (render from `icon.svg` before `task icons`)
- **Exports:** `icon-*.png` at 1024, 512, 64
- **Favicon:** `web/public/favicon.svg`
- **macOS AppIcon:** `build/darwin/AppIcon.icon`, `build/darwin/Assets.car`

## Construction

- Transparent outside a dark rounded hexagonal plate.
- Plate: solid `#1C283A`, rounded joins.
- Six nodes on the vertices of a regular hexagon.
- Nine strokes: the six-sided outer ring plus a smaller inner triangle.
- The inner triangle is scaled to 94% around the center.
- 120° rotational symmetry and three mirror axes.
- Lines are solid `#8996AA`, 2.2 units wide.
- Nodes are solid `#F4F6FA`.
- The raster mark is fixed-color; the macOS AppIcon uses appearance-aware layer
  fills.
- The macOS menu-bar template remains a separate simplified monochrome glyph.
- No lettering, gradients, or offset elements.

## Palette

| Token | Value |
| --- | --- |
| Plate | `#1C283A` |
| Line | `#8996AA` |
| Node | `#F4F6FA` |

## Usage

- Keep the area outside the plate transparent.
- Minimum size: 16px for all nine edges.
- Do not offset or resize individual nodes.

## macOS AppIcon (`build/darwin/AppIcon.icon`)

`AppIcon.icon` is the Icon Composer document. Its three black alpha layers are
generated from `brand/icon-1024.png` by `build/icon/main.go`:

- `plate.png`: the hexagonal plate silhouette.
- `lines.png`: the outer ring and inner triangle.
- `nodes.png`: the six node fills.

`icon.json` maps those layers to light, dark and tinted fills. The dark
appearance lightens the plate to `#263449` and the lines to `#AEB9C9`; the
tinted appearance uses a gray plate with white lines and nodes. `task icons`
regenerates the flat assets and AppIcon layers. On macOS, `task icons:macos`
also rebuilds `Portrait.icns` and the compiled `Assets.car`.

`Assets.car` and `Portrait.icns` are committed, so packaging does not require
Xcode. `build/package-macos-app.sh` copies them and sets `CFBundleIconName` to
`AppIcon`.

Pass the `.icon` document to `actool` directly as an input file. Copying it into
an `Assets.xcassets` folder is silently ignored by `actool` and produces no
`Assets.car`.

Do not reintroduce per-appearance layer opacity: `ictool`/`actool` ignore it and
the dark layer bleeds into light mode.
