# Portrait icon

Dark dock-style six-node mesh icon.

- **Primary:** `icon.svg`
- **Rendered master:** `icon-1024.png` (generated from `icon.svg` by `task icons`)
- **Exports:** `icon-*.png` at 1024, 512, 64
- **Favicon:** `web/public/favicon.svg`
- **macOS AppIcon:** `build/darwin/AppIcon.icon`, `build/darwin/Assets.car`

## Construction

- Transparent outside a dark rounded hexagonal plate.
- Plate: solid `#2A3B51`, rounded joins.
- Six nodes on the vertices of a regular hexagon.
- Nine strokes: the six-sided outer ring plus a smaller inner triangle.
- The inner triangle is scaled to 94% around the center.
- 120° rotational symmetry and three mirror axes.
- Lines are solid `#A8B7C9`, 2.2 units wide.
- Nodes are solid `#FFFFFF`.
- The top-level `plate`, `lines`, and `nodes` groups are the canonical layer
  boundaries for generated icon assets.
- The raster mark is fixed-color; the macOS AppIcon uses appearance-aware layer
  fills.
- The macOS menu-bar template remains a separate simplified monochrome glyph.
- No lettering, gradients, or offset elements.

## Palette

| Token | Value |
| --- | --- |
| Plate | `#2A3B51` |
| Line | `#A8B7C9` |
| Node | `#FFFFFF` |

## Usage

- Keep the area outside the plate transparent.
- Minimum size: 16px for all nine edges.
- Do not offset or resize individual nodes.

## macOS AppIcon (`build/darwin/AppIcon.icon`)

`AppIcon.icon` is the Icon Composer document. Its three black alpha layers are
rendered directly from the `plate`, `lines`, and `nodes` groups in
`brand/icon.svg` by `build/icon/main.go`:

- `plate.png`: the hexagonal plate silhouette.
- `lines.png`: the outer ring and inner triangle.
- `nodes.png`: the six node fills.

`icon.json` maps those layers to light, dark and tinted fills. The dark
appearance lightens the plate to `#405671` and the lines to `#C7D4E4`; nodes
stay white in both appearances. The tinted appearance uses a gray plate with
white lines and nodes. `task icons`
regenerates the flat assets and AppIcon layers. On macOS, `task icons:macos`
also rebuilds `Portrait.icns` and the compiled `Assets.car`.

The generator uses a pure Go SVG renderer. It never extracts layers by matching
colors in the flattened PNG; changing a palette only changes the SVG and
`icon.json`.

`Assets.car` and `Portrait.icns` are committed, so packaging does not require
Xcode. `build/package-macos-app.sh` copies them and sets `CFBundleIconName` to
`AppIcon`.

Pass the `.icon` document to `actool` directly as an input file. Copying it into
an `Assets.xcassets` folder is silently ignored by `actool` and produces no
`Assets.car`.

Do not reintroduce per-appearance layer opacity: `ictool`/`actool` ignore it and
the dark layer bleeds into light mode.
