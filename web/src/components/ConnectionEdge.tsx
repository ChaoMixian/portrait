import {
  BaseEdge,
  EdgeLabelRenderer,
  useInternalNode,
  useViewport,
  type EdgeProps,
  type Edge as FlowEdge,
} from "@xyflow/react";
import { ArrowLeftRight } from "lucide-react";
import { useState, type KeyboardEvent } from "react";
import { useI18n } from "../i18n";
import {
  formatRate,
  hopSummary,
  connectionErrorReason,
  connectionTraffic,
  protocolSummary,
  transportSummary,
} from "../lib";
import type { Connection, Snapshot } from "../types";
import {
  boxOf,
  curveAngle,
  curveLength,
  curvePath,
  curvePoint,
  pairCurve,
  readableAngle,
  type Box,
  type Point,
} from "./edgeGeometry";

export interface ConnectionEdgeData {
  [key: string]: unknown;
  conn: Connection;
  snapshot: Snapshot;
  pairId: string;
  bundleCount: number;
  bundleIndex: number;
  sourceTag: string;
  targetTag: string;
  sourceTagAt: number;
  targetTagAt: number;
  dimmed?: boolean;
  onSelect: (id: string) => void;
  onReverse: (conn: Connection) => Promise<void>;
}

export type PortraitFlowEdge = FlowEdge<ConnectionEdgeData, "connectionEdge">;

const CABLE_SPACING = 9;
const PLUG_LENGTH = 9;

interface CableShape {
  path: string;
  length: number;
  normal: Point;
  point: (t: number) => Point;
  angle: (t: number) => number;
}

function cubicShape(start: Point, c1: Point, c2: Point, end: Point): CableShape {
  const point = (t: number) => {
    const mt = 1 - t;
    return {
      x: mt ** 3 * start.x + 3 * mt ** 2 * t * c1.x + 3 * mt * t ** 2 * c2.x + t ** 3 * end.x,
      y: mt ** 3 * start.y + 3 * mt ** 2 * t * c1.y + 3 * mt * t ** 2 * c2.y + t ** 3 * end.y,
    };
  };
  const angle = (t: number) => {
    const mt = 1 - t;
    const x = 3 * mt ** 2 * (c1.x - start.x) + 6 * mt * t * (c2.x - c1.x) + 3 * t ** 2 * (end.x - c2.x);
    const y = 3 * mt ** 2 * (c1.y - start.y) + 6 * mt * t * (c2.y - c1.y) + 3 * t ** 2 * (end.y - c2.y);
    return (Math.atan2(y, x) * 180) / Math.PI;
  };
  let length = 0;
  let previous = start;
  for (let step = 1; step <= 16; step += 1) {
    const next = point(step / 16);
    length += Math.hypot(next.x - previous.x, next.y - previous.y);
    previous = next;
  }
  return {
    path: `M ${start.x} ${start.y} C ${c1.x} ${c1.y}, ${c2.x} ${c2.y}, ${end.x} ${end.y}`,
    length,
    normal: { x: 0.7071, y: -0.7071 },
    point,
    angle,
  };
}

function loopShape(box: Box, index: number): CableShape {
  const right = box.center.x + box.halfWidth;
  const top = box.center.y - box.halfHeight;
  const spread = index * CABLE_SPACING;
  const start = { x: right - 34 - spread, y: top - 4 };
  const end = { x: right + 4, y: top + 34 + spread };
  const reach = 58 + spread;
  return cubicShape(start, { x: start.x, y: start.y - reach }, { x: end.x + reach, y: end.y }, end);
}

function pairShape(
  pairId: string,
  sourceId: string,
  source: Box,
  target: Box,
  offset: number,
): CableShape {
  const distance = Math.hypot(target.center.x - source.center.x, target.center.y - source.center.y);
  const { curve, normal } = pairCurve(pairId, sourceId, source, target, {
    bendSign: -1,
    bend: Math.min(90, Math.max(28, distance * 0.12)),
    offset,
    gap: 4,
  });
  return {
    path: curvePath(curve),
    length: curveLength(curve),
    normal,
    point: (t) => curvePoint(curve, t),
    angle: (t) => curveAngle(curve, t),
  };
}

function Plug({ at, angle, inward }: { at: Point; angle: number; inward: boolean }) {
  const x = inward ? -PLUG_LENGTH + 4 : -4;
  return (
    <g className="cable-plug" transform={`translate(${at.x} ${at.y}) rotate(${angle})`}>
      <rect height={7} rx={1.6} width={PLUG_LENGTH} x={x} y={-3.5} />
      <rect className="cable-plug-latch" height={1.4} rx={0.7} width={PLUG_LENGTH - 4} x={x + 2} y={-0.7} />
    </g>
  );
}

export default function ConnectionEdge({ id, source, target, selected, data }: EdgeProps<PortraitFlowEdge>) {
  const { t } = useI18n();
  const { zoom } = useViewport();
  const [reversing, setReversing] = useState(false);
  const sourceBox = boxOf(useInternalNode(source));
  const targetBox = boxOf(useInternalNode(target));
  if (!data || !sourceBox || !targetBox) {
    return null;
  }

  const { conn, snapshot, onSelect, bundleCount, bundleIndex } = data;
  const loop = source === target;
  const offset = (bundleIndex - (bundleCount - 1) / 2) * CABLE_SPACING;
  const shape = loop
    ? loopShape(sourceBox, bundleIndex)
    : pairShape(data.pairId, source, sourceBox, targetBox, offset);

  const traffic = connectionTraffic(snapshot, conn.id);
  const live = conn.enabled && (traffic.uplinkRateBps > 0 || traffic.downlinkRateBps > 0);
  const failing = conn.enabled && !live && Boolean(traffic.lastError);
  const failReason = failing ? connectionErrorReason(traffic.lastError, t) : "";
  const entryFault = failing && /\blisten\b/.test(traffic.lastError ?? "");
  const hops = conn.viaNodeIds?.length ?? 0;
  const select = () => onSelect(conn.id);
  const onKey = (event: KeyboardEvent) => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      select();
    }
  };
  const dim = data.dimmed ? 0.12 : 1;
  const cableOpacity = (conn.enabled ? (selected ? 1 : 0.86) : 0.38) * dim;
  const showTags = !data.dimmed && zoom >= 0.42;

  const tagAt = (distance: number, fromEnd: boolean) => {
    const ratio = Math.min(0.46, distance / Math.max(1, shape.length));
    const tValue = fromEnd ? 1 - ratio : ratio;
    return { point: shape.point(tValue), angle: readableAngle(shape.angle(tValue)) };
  };
  const tags = [
    { key: "src", text: data.sourceTag, error: failing && !entryFault, ...tagAt(data.sourceTagAt, false) },
    ...(loop
      ? []
      : [{ key: "dst", text: data.targetTag, error: entryFault, ...tagAt(data.targetTagAt, true) }]),
  ].filter((tag) => tag.text);

  const tieIndex = Math.floor((bundleCount - 1) / 2);
  const ties =
    !loop && bundleCount > 1 && bundleIndex === tieIndex
      ? (shape.length > 420 ? [0.3, 0.5, 0.7] : [0.5]).map((tValue) => {
          const point = shape.point(tValue);
          return {
            tValue,
            x: point.x - shape.normal.x * offset,
            y: point.y - shape.normal.y * offset,
            angle: shape.angle(tValue) + 90,
          };
        })
      : [];

  const middle = shape.point(0.5);
  const outward = ((bundleCount - 1) / 2) * CABLE_SPACING + 18;
  const labelPoint = loop
    ? { x: middle.x + 16, y: middle.y - 16 }
    : { x: middle.x - shape.normal.x * outward, y: middle.y - shape.normal.y * outward };
  const transportText = transportSummary(conn, t);
  const connName = conn.name?.trim();

  return (
    <>
      <BaseEdge
        id={`${id}-sheath`}
        interactionWidth={0}
        path={shape.path}
        style={{
          stroke: "var(--background)",
          strokeLinecap: "round",
          strokeWidth: selected ? 7 : 5.5,
          opacity: 0.94 * dim,
          transition: "opacity 160ms ease",
          pointerEvents: "none",
        }}
      />
      <BaseEdge
        id={id}
        interactionWidth={12}
        path={shape.path}
        style={{
          stroke: conn.enabled ? "var(--foreground)" : "var(--muted)",
          strokeDasharray: conn.enabled ? undefined : "5 4",
          strokeLinecap: "round",
          strokeWidth: selected ? 3.4 : 2.8,
          opacity: cableOpacity,
          transition: "opacity 160ms ease, stroke-width 160ms ease",
        }}
      />
      {conn.enabled ? (
        <path
          className="cable-sheen"
          d={shape.path}
          style={{ opacity: 0.32 * dim, transform: "translate(-0.5px, -0.6px)" }}
        />
      ) : null}
      {live || selected ? (
        <path
          className="cable-pulse"
          d={shape.path}
          style={{ opacity: (live ? 0.9 : 0.55) * dim }}
        />
      ) : null}
      <g style={{ opacity: cableOpacity, transition: "opacity 160ms ease" }}>
        <Plug at={shape.point(0)} angle={shape.angle(0)} inward={false} />
        <Plug at={shape.point(1)} angle={shape.angle(1)} inward />
      </g>

      {ties.length > 0 || tags.length > 0 || selected || failing ? (
        <EdgeLabelRenderer>
          {ties.map((tie) => (
            <div
              key={`tie-${tie.tValue}`}
              className="nodrag nopan pointer-events-none absolute"
              style={{
                transform: `translate(-50%, -50%) translate(${tie.x}px, ${tie.y}px) rotate(${tie.angle}deg)`,
                opacity: dim,
                zIndex: 2,
              }}
            >
              <div className="cable-tie" style={{ width: (bundleCount - 1) * CABLE_SPACING + 9 }} />
            </div>
          ))}
          {showTags
            ? tags.map((tag) => (
                <div
                  key={tag.key}
                  aria-label={tag.text}
                  className={`cable-tag nodrag nopan absolute cursor-pointer whitespace-nowrap px-1.5 font-mono text-[8px] font-semibold leading-[12px] tabular-nums ${
                    selected ? "cable-tag-active" : ""
                  } ${conn.enabled ? "" : "cable-tag-off"} ${tag.error ? "cable-tag-error" : ""}`}
                  role="button"
                  style={{
                    transform: `translate(-50%, -50%) translate(${tag.point.x}px, ${tag.point.y}px) rotate(${tag.angle}deg)`,
                    pointerEvents: "all",
                    zIndex: selected ? 31 : 3,
                  }}
                  tabIndex={-1}
                  title={tag.error ? failReason : connName || tag.text}
                  onClick={select}
                  onKeyDown={onKey}
                >
                  {tag.text}
                </div>
              ))
            : null}
          {failing && !selected && !data.dimmed ? (
            <div
              aria-label={failReason}
              className="cable-fault nodrag nopan absolute cursor-pointer"
              role="button"
              style={{
                transform: `translate(-50%, -50%) translate(${middle.x}px, ${middle.y}px)`,
                pointerEvents: "all",
                zIndex: 4,
              }}
              tabIndex={-1}
              title={failReason}
              onClick={select}
              onKeyDown={onKey}
            >
              !
            </div>
          ) : null}
          {selected ? (
            <div
              className="nodrag nopan absolute"
              style={{
                transform: `translate(-50%, -50%) translate(${labelPoint.x}px, ${labelPoint.y}px)`,
                pointerEvents: "all",
                zIndex: 40,
              }}
            >
              <div
                aria-label={connName || conn.id}
                className="flex max-w-[220px] cursor-pointer items-center gap-1.5 rounded-[8px] bg-foreground px-2.5 py-1 text-[10px] font-medium text-background shadow-[0_6px_16px_rgb(0_0_0/18%)]"
                role="button"
                tabIndex={0}
                title={protocolSummary(snapshot, conn, t)}
                onClick={select}
                onKeyDown={onKey}
              >
                {failing ? <span className="cable-fault-dot" /> : null}
                <span className="truncate">{failing ? failReason : connName || transportText}</span>
                {connName ? <span className="whitespace-nowrap opacity-55">{transportText}</span> : null}
                {hops > 0 ? (
                  <span className="whitespace-nowrap opacity-70">· {hopSummary(hops, t)}</span>
                ) : null}
                {live ? (
                  <span className="whitespace-nowrap font-mono opacity-75">
                    ↑{formatRate(traffic.uplinkRateBps)} ↓{formatRate(traffic.downlinkRateBps)}
                  </span>
                ) : null}
                {!loop ? (
                  <button
                    aria-label={t("connection.reverse")}
                    className={`cable-reverse ${reversing ? "cable-reverse-busy" : ""}`}
                    disabled={reversing}
                    title={t("connection.reverse")}
                    type="button"
                    onClick={(event) => {
                      event.stopPropagation();
                      setReversing(true);
                      void data.onReverse(conn).finally(() => setReversing(false));
                    }}
                  >
                    <ArrowLeftRight className="size-3" strokeWidth={2.2} />
                  </button>
                ) : null}
              </div>
            </div>
          ) : null}
        </EdgeLabelRenderer>
      ) : null}
    </>
  );
}
