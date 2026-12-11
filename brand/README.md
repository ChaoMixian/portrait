# Portrait icon

Transparent, fully symmetric six-node mesh icon.

- **Primary:** `icon.svg`
- **Theme variants:** `icon-light.svg` (black dots), `icon-dark.svg` (white dots)
- **Exports:** `icon-light-*.png`, `icon-dark-*.png` at 1024, 512, 180, 64
- **Favicon:** `web/public/favicon.svg` (theme-aware)

## Construction

- Transparent background.
- Six nodes on the vertices of a regular hexagon.
- Twelve edges: the six sides plus the six short diagonals. The three longest
  diagonals are omitted to keep the mark calm at small sizes.
- 60° rotational symmetry and mirror symmetry.
- Lines are always gray.
- Dots are black in light mode and white in dark mode.
- No panel, border, lettering, gradients, or offset elements.

## Palette

| Token | Value |
| --- | --- |
| Line | `#8A8A92` |
| Dot light | `#111113` |
| Dot dark | `#F5F5F7` |

## Usage

- Keep the background transparent.
- Minimum size: 24px for all twelve edges; 16px still reads as a node ring.
- Do not offset or resize individual nodes.
