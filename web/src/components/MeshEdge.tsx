import {
  BaseEdge,
  EdgeLabelRenderer,
  useInternalNode,
  useViewport,
  type Edge as FlowEdge,
  type EdgeProps,
} from "@xyflow/react";
import { useEffect, useRef, useState } from "react";
import { useI18n } from "../i18n";
import { meshPathLabel } from "../lib";
import type { MeshPathMode } from "../types";
import { boxOf, curvePath, curvePoint, pairCurve } from "./edgeGeometry";

export interface MeshEdgeData {
  [key: string]: unknown;
  mode: MeshPathMode;
  relayName?: string;
  viaNodeId?: string;
  rttMs?: number;
  focusNodeId?: string | null;
}

export type PortraitMeshEdge = FlowEdge<MeshEdgeData, "meshEdge">;

const SWITCH_MS = 1800;

interface PathSwitch {
  from: MeshPathMode;
  to: MeshPathMode;
  key: number;
}

function usePathSwitch(mode: MeshPathMode | undefined): PathSwitch | null {
  const previous = useRef(mode);
  const [change, setChange] = useState<PathSwitch | null>(null);
  useEffect(() => {
    const from = previous.current;
    previous.current = mode;
    if (!from || !mode || from === mode || from === "offline" || mode === "offline") {
      return;
    }
    setChange({ from, to: mode, key: Date.now() });
    const timer = window.setTimeout(() => setChange(null), SWITCH_MS);
    return () => window.clearTimeout(timer);
  }, [mode]);
  return change;
}

export default function MeshEdge({ id, source, target, data }: EdgeProps<PortraitMeshEdge>) {
  const { t } = useI18n();
  const { zoom } = useViewport();
  const sourceBox = boxOf(useInternalNode(source));
  const targetBox = boxOf(useInternalNode(target));
  const switched = usePathSwitch(data?.mode);
  if (!data || !sourceBox || !targetBox) {
    return null;
  }

  const { curve } = pairCurve(id, source, sourceBox, targetBox, { bendSign: 1 });
  const path = curvePath(curve);
  const labelPoint = curvePoint(curve, 0.5);
  const solid = data.mode === "direct" || data.mode === "punching";
  const relayed = data.mode === "relayed";
  const connecting = data.mode === "connecting";
  const hasFocus = Boolean(data.focusNodeId);
  const focused =
    !hasFocus ||
    source === data.focusNodeId ||
    target === data.focusNodeId ||
    data.viaNodeId === data.focusNodeId;
  const highlighted = hasFocus && focused;
  const rtt = data.rttMs ? `${relayed ? "~" : ""}${Math.round(data.rttMs)}ms` : "";
  const label = highlighted
    ? [meshPathLabel(data.mode, t), relayed && data.relayName ? `via ${data.relayName}` : "", rtt]
        .filter(Boolean)
        .join(" · ")
    : rtt || (relayed ? meshPathLabel(data.mode, t) : "");
  const showLabel = !switched && Boolean(label) && focused && (highlighted || zoom >= 0.55);
  const baseOpacity = !focused ? 0.06 : highlighted ? (solid ? 0.78 : 0.62) : solid ? 0.34 : 0.3;
  const flowOpacity = !focused ? 0 : highlighted ? (solid ? 0.5 : 0.85) : solid ? 0.18 : 0.36;

  return (
    <>
      <BaseEdge
        id={`${id}-base`}
        interactionWidth={0}
        path={path}
        style={{
          stroke: "var(--foreground)",
          strokeWidth: highlighted ? (solid ? 1.9 : 1.6) : solid ? 1.4 : 1.25,
          strokeDasharray: relayed ? "5 6" : connecting ? "2 5" : undefined,
          strokeLinecap: "round",
          opacity: switched ? Math.max(baseOpacity, 0.6) : baseOpacity,
          transition: "opacity 320ms ease, stroke-width 180ms ease",
          pointerEvents: "none",
        }}
      />
      {(solid || relayed) && flowOpacity > 0 ? (
        <BaseEdge
          id={id}
          interactionWidth={0}
          path={path}
          style={{
            stroke: "var(--foreground)",
            strokeWidth: solid ? 2.2 : 1.8,
            strokeDasharray: solid ? "1 14" : "5 6",
            strokeLinecap: "round",
            opacity: flowOpacity,
            transition: "opacity 180ms ease",
            willChange: "stroke-dashoffset",
            animation: solid
              ? "portrait-mesh-flow 2.4s linear infinite"
              : "portrait-mesh-dash 1.8s linear infinite",
            pointerEvents: "none",
          }}
        />
      ) : null}
      {switched ? (
        <path key={switched.key} className="mesh-switch" d={path} pathLength={100} />
      ) : null}
      {switched || showLabel ? (
        <EdgeLabelRenderer>
          {switched ? (
            <div
              key={switched.key}
              className="mesh-label mesh-label-active mesh-switch-label nodrag nopan pointer-events-none absolute whitespace-nowrap rounded-full px-2 py-[3px] font-mono text-[9px] font-medium tracking-[0.04em]"
              style={{
                transform: `translate(-50%, -50%) translate(${labelPoint.x}px, ${labelPoint.y}px)`,
                zIndex: 35,
              }}
            >
              {t("connection.switched", {
                from: meshPathLabel(switched.from, t),
                to: meshPathLabel(switched.to, t),
              })}
            </div>
          ) : (
            <div
              className={`mesh-label nodrag nopan pointer-events-none absolute whitespace-nowrap rounded-full px-2 py-[3px] font-mono text-[9px] font-medium tabular-nums tracking-[0.04em] ${
                highlighted ? "mesh-label-active" : ""
              }`}
              style={{
                transform: `translate(-50%, -50%) translate(${labelPoint.x}px, ${labelPoint.y}px)`,
                zIndex: highlighted ? 30 : 1,
              }}
            >
              {label}
            </div>
          )}
        </EdgeLabelRenderer>
      ) : null}
    </>
  );
}
