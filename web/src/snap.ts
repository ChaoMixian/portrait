/**
 * Pure window snapping & tile geometry (inspired by unkernel's core/snap.ts).
 * Supports left/right halves, 4 quarters (tl/tr/bl/br), and maximize ("max").
 */

export type SnapSide = "left" | "right" | "tl" | "tr" | "bl" | "br";
export type SnapZone = SnapSide | "max";

export interface WorkArea {
  left: number;
  top: number;
  width: number;
  height: number;
}

export interface WindowRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export const SNAP_GAP = 10;
export const SNAP_EDGE = 14;
export const SNAP_CORNER = 64;

const isLeft = (side: SnapSide) => side === "left" || side === "tl" || side === "bl";
const isBottom = (side: SnapSide) => side === "bl" || side === "br";

/** Computes the pixel rectangle for a snap zone within the workspace area. */
export function snapRect(zone: SnapZone, area: WorkArea, gap = SNAP_GAP): WindowRect {
  if (zone === "max") {
    return {
      x: area.left + gap,
      y: area.top + gap,
      width: Math.max(360, area.width - 2 * gap),
      height: Math.max(200, area.height - 2 * gap),
    };
  }
  const halfW = Math.floor((area.width - 3 * gap) / 2);
  const rightW = area.width - 3 * gap - halfW;
  const halfH = Math.floor((area.height - 3 * gap) / 2);
  const bottomH = area.height - 3 * gap - halfH;
  const x = area.left + (isLeft(zone) ? gap : 2 * gap + halfW);
  const width = isLeft(zone) ? halfW : rightW;
  if (zone === "left" || zone === "right") {
    return { x, y: area.top + gap, width, height: Math.max(200, area.height - 2 * gap) };
  }
  return isBottom(zone)
    ? { x, y: area.top + 2 * gap + halfH, width, height: Math.max(200, bottomH) }
    : { x, y: area.top + gap, width, height: Math.max(200, halfH) };
}

/** Detects the snap zone under viewport pointer coordinates, or null if not near an edge. */
export function zoneAt(clientX: number, clientY: number, area: WorkArea): SnapZone | null {
  if (area.width <= 0 || area.height <= 0) return null;
  const px = clientX - area.left;
  const py = clientY - area.top;
  const nearLeft = px < SNAP_EDGE;
  const nearRight = px >= area.width - SNAP_EDGE;
  if (nearLeft || nearRight) {
    if (py < SNAP_CORNER) return nearLeft ? "tl" : "tr";
    if (py >= area.height - SNAP_CORNER) return nearLeft ? "bl" : "br";
    return nearLeft ? "left" : "right";
  }
  if (py < SNAP_EDGE) {
    if (px < SNAP_CORNER) return "tl";
    if (px >= area.width - SNAP_CORNER) return "tr";
    return "max";
  }
  if (py >= area.height - SNAP_EDGE) {
    if (px < SNAP_CORNER) return "bl";
    if (px >= area.width - SNAP_CORNER) return "br";
  }
  return null;
}
