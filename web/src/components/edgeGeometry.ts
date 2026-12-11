import type { InternalNode } from "@xyflow/react";

export interface Point {
  x: number;
  y: number;
}

export interface Box {
  center: Point;
  halfWidth: number;
  halfHeight: number;
}

export interface Curve {
  start: Point;
  control: Point;
  end: Point;
}

export function boxOf(node: InternalNode | undefined): Box | null {
  if (!node) {
    return null;
  }
  const width = node.measured?.width ?? node.width ?? 0;
  const height = node.measured?.height ?? node.height ?? 0;
  if (!width || !height) {
    return null;
  }
  const { x, y } = node.internals.positionAbsolute;
  return {
    center: { x: x + width / 2, y: y + height / 2 },
    halfWidth: width / 2,
    halfHeight: height / 2,
  };
}

function exitPoint(box: Box, origin: Point, toward: Point, gap: number): Point {
  const dx = toward.x - origin.x;
  const dy = toward.y - origin.y;
  const length = Math.hypot(dx, dy) || 1;
  const left = box.center.x - box.halfWidth;
  const right = box.center.x + box.halfWidth;
  const top = box.center.y - box.halfHeight;
  const bottom = box.center.y + box.halfHeight;
  const tx = dx > 0 ? (right - origin.x) / dx : dx < 0 ? (left - origin.x) / dx : Infinity;
  const ty = dy > 0 ? (bottom - origin.y) / dy : dy < 0 ? (top - origin.y) / dy : Infinity;
  const t = Math.max(0, Math.min(tx, ty));
  return {
    x: origin.x + dx * t + (dx / length) * gap,
    y: origin.y + dy * t + (dy / length) * gap,
  };
}

/** Point where the ray from the box centre toward `toward` crosses the border. */
export function borderPoint(box: Box, toward: Point, gap = 0): Point {
  return exitPoint(box, box.center, toward, gap);
}

export function containsPoint(box: Box, point: Point, pad = 0): boolean {
  return (
    Math.abs(point.x - box.center.x) <= box.halfWidth + pad &&
    Math.abs(point.y - box.center.y) <= box.halfHeight + pad
  );
}

/**
 * Builds a quadratic curve between two cards. The bend side is derived from the
 * edge's canonical (sorted) pair so it is stable regardless of direction;
 * `bendSign` picks the side and `offset` shifts the whole curve sideways so
 * parallel cables run side by side instead of fanning out.
 */
export function pairCurve(
  pairId: string,
  sourceId: string,
  source: Box,
  target: Box,
  options: { bendSign: 1 | -1; bend?: number; offset?: number; gap?: number },
): { curve: Curve; normal: Point } {
  const [firstId] = pairId.split("|");
  const forward = sourceId === firstId;
  const [from, to] = forward ? [source, target] : [target, source];
  const dx = to.center.x - from.center.x;
  const dy = to.center.y - from.center.y;
  const length = Math.max(1, Math.hypot(dx, dy));
  const normal = { x: -dy / length, y: dx / length };
  const bend = (options.bend ?? Math.min(56, Math.max(18, length * 0.1))) * options.bendSign;
  const shift = (options.offset ?? 0) + bend;
  const offset = options.offset ?? 0;
  const control = {
    x: (from.center.x + to.center.x) / 2 + normal.x * shift,
    y: (from.center.y + to.center.y) / 2 + normal.y * shift,
  };
  const shifted = (box: Box) => ({
    x: box.center.x + normal.x * offset,
    y: box.center.y + normal.y * offset,
  });
  const gap = options.gap ?? 6;
  return {
    curve: {
      start: exitPoint(source, shifted(source), control, gap),
      control,
      end: exitPoint(target, shifted(target), control, gap),
    },
    normal,
  };
}

export function curvePath({ start, control, end }: Curve): string {
  return `M ${start.x} ${start.y} Q ${control.x} ${control.y} ${end.x} ${end.y}`;
}

export function curvePoint({ start, control, end }: Curve, t: number): Point {
  const mt = 1 - t;
  return {
    x: mt * mt * start.x + 2 * mt * t * control.x + t * t * end.x,
    y: mt * mt * start.y + 2 * mt * t * control.y + t * t * end.y,
  };
}

export function curveAngle({ start, control, end }: Curve, t: number): number {
  const x = 2 * (1 - t) * (control.x - start.x) + 2 * t * (end.x - control.x);
  const y = 2 * (1 - t) * (control.y - start.y) + 2 * t * (end.y - control.y);
  return (Math.atan2(y, x) * 180) / Math.PI;
}

/** Keeps rotated text upright. */
export function readableAngle(angle: number): number {
  let value = angle;
  while (value > 90) value -= 180;
  while (value <= -90) value += 180;
  return value;
}

export function curveLength(curve: Curve): number {
  let total = 0;
  let previous = curve.start;
  for (let step = 1; step <= 16; step += 1) {
    const point = curvePoint(curve, step / 16);
    total += Math.hypot(point.x - previous.x, point.y - previous.y);
    previous = point;
  }
  return total;
}

/** Estimated rendered width of a cable tag (8px monospace). */
export function tagWidth(text: string): number {
  return Math.round(text.length * 4.9 + 12);
}
