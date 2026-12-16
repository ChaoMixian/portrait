import { Tooltip } from "@heroui/react";
import {
  Handle,
  Position,
  useConnection,
  type Node as FlowNode,
  type NodeProps,
} from "@xyflow/react";
import { Repeat2, Server, SlidersHorizontal, SquareTerminal } from "lucide-react";
import type { CSSProperties } from "react";
import { useI18n } from "../i18n";
import { useTerminals } from "../terminals";
import { meshPathLabel, natTypeLabel, shortId } from "../lib";
import type { MeshPathMode, MeshStatus, Node, NodeTelemetry } from "../types";
import CopyText from "./CopyText";
import { HEADER_HEIGHT, MACHINE_WIDTH } from "./topologyLayout";

export interface MachinePath {
  mode: MeshPathMode;
  rttMs?: number;
  relayName?: string;
}

export interface MachineFrameData {
  [key: string]: unknown;
  node: Node;
  telemetry?: NodeTelemetry;
  mesh?: MeshStatus;
  selfId?: string;
  path?: MachinePath;
  width: number;
  height: number;
  onEditNode: (nodeId: string) => void;
}

export type MachineFlowNode = FlowNode<MachineFrameData, "machineFrame">;

const meshHandleStyle: CSSProperties = {
  width: 1,
  height: 1,
  minWidth: 1,
  minHeight: 1,
  border: 0,
  background: "transparent",
  opacity: 0,
  pointerEvents: "none",
};

const GRIP = 12;

const gripBase: CSSProperties = {
  position: "absolute",
  minWidth: 0,
  minHeight: 0,
  border: 0,
  borderRadius: 0,
  background: "transparent",
  transform: "none",
  cursor: "crosshair",
  zIndex: 8,
};

const gripSides: Array<{ id: string; position: Position; horizontal: boolean; style: CSSProperties }> = [
  { id: "top", position: Position.Top, horizontal: true, style: { left: 0, right: 0, top: -GRIP / 2, width: "auto", height: GRIP } },
  { id: "bottom", position: Position.Bottom, horizontal: true, style: { left: 0, right: 0, top: "auto", bottom: -GRIP / 2, width: "auto", height: GRIP } },
  { id: "left", position: Position.Left, horizontal: false, style: { top: 0, bottom: 0, left: -GRIP / 2, width: GRIP, height: "auto" } },
  { id: "right", position: Position.Right, horizontal: false, style: { top: 0, bottom: 0, left: "auto", right: -GRIP / 2, width: GRIP, height: "auto" } },
];

const meshSides: Array<{ id: string; position: Position }> = [
  { id: "top", position: Position.Top },
  { id: "right", position: Position.Right },
  { id: "bottom", position: Position.Bottom },
  { id: "left", position: Position.Left },
];

export default function MachineFrameNode({
  data,
  selected,
  positionAbsoluteX,
  positionAbsoluteY,
}: NodeProps<MachineFlowNode>) {
  const { t } = useI18n();
  const terminals = useTerminals();
  const connection = useConnection();
  const {
    node,
    telemetry,
    mesh,
    selfId,
    path,
    height,
    onEditNode,
  } = data;
  const isSelf = node.id === selfId;
  const online = isSelf || Boolean(telemetry?.online);
  const pathText = isSelf
    ? mesh?.self.publicEndpoint ?? ""
    : path && path.mode !== "offline"
      ? [
          meshPathLabel(path.mode, t),
          path.mode === "relayed" && path.relayName ? `via ${path.relayName}` : "",
          path.rttMs ? `${Math.round(path.rttMs)}ms` : "",
        ]
          .filter(Boolean)
          .join(" · ")
      : "";
  const relayCount = Object.values(mesh?.peers ?? {}).filter(
    (item) => item.mode === "relayed" && item.relayNodeId === node.id,
  ).length;
  const shellCount = telemetry?.shellSessions?.length ?? 0;
  const shellReady = online && Boolean(telemetry?.services?.includes("shell"));
  const natType = telemetry?.natType || (isSelf ? mesh?.self.natType : undefined);
  const networkType =
    natType === "public" || !node.isNat ? t("common.public") : natTypeLabel(natType, t);
  const dropTarget =
    connection.inProgress &&
    connection.fromNode?.id !== node.id &&
    (connection.toNode?.id === node.id ||
      (connection.to.x >= positionAbsoluteX - 10 &&
        connection.to.x <= positionAbsoluteX + MACHINE_WIDTH + 10 &&
        connection.to.y >= positionAbsoluteY - 10 &&
        connection.to.y <= positionAbsoluteY + height + 10));

  return (
    <div
      className={`relative select-none rounded-[16px] border border-border/80 bg-surface text-foreground shadow-[var(--node-shadow)] transition-shadow duration-200 hover:shadow-[var(--node-hover-shadow)] ${
        selected
          ? "ring-1 ring-foreground/80"
          : dropTarget
            ? "ring-1 ring-foreground/35"
            : ""
      }`}
      style={{ width: MACHINE_WIDTH, height }}
    >
      {meshSides.flatMap(({ id, position }) => [
        <Handle
          key={`mesh-${id}-out`}
          className="!border-0 !bg-transparent"
          id={`mesh-out-${id}`}
          isConnectable={false}
          position={position}
          style={meshHandleStyle}
          type="source"
        />,
        <Handle
          key={`mesh-${id}-in`}
          className="!border-0 !bg-transparent"
          id={`mesh-in-${id}`}
          isConnectable={false}
          position={position}
          style={meshHandleStyle}
          type="target"
        />,
      ])}
      {gripSides.map(({ id, position, style, horizontal }) => (
        <Handle
          key={`grip-${id}`}
          className={`edge-grip nodrag nopan ${horizontal ? "edge-grip-h" : "edge-grip-v"}`}
          id={`node-src:${node.id}:${id}`}
          position={position}
          style={{ ...gripBase, ...style }}
          title={t("connection.dragHint")}
          type="source"
          onMouseMove={(event) => {
            const rect = event.currentTarget.getBoundingClientRect();
            const ratio = horizontal
              ? (event.clientX - rect.left) / rect.width
              : (event.clientY - rect.top) / rect.height;
            event.currentTarget.style.setProperty("--grip", `${Math.round(ratio * 1000) / 10}%`);
          }}
        />
      ))}
      {dropTarget ? (
        <div className="pointer-events-none absolute inset-x-4 top-3 z-20 flex justify-center">
          <span className="rounded-full bg-foreground px-2.5 py-1 text-[9px] font-semibold text-background shadow-sm">
            {t("topology.dropToConnect")}
          </span>
        </div>
      ) : null}

      <div
        className="absolute inset-x-0 top-0 flex flex-col px-4 pb-4 pt-4"
        style={{ height: HEADER_HEIGHT }}
      >
        <div className="flex h-6 shrink-0 items-center gap-1.5">
          <span className="font-mono text-[9px] uppercase tracking-[0.12em] text-muted/80">
            {shortId(node.id)}
          </span>
          <div className="ml-auto flex items-center gap-1">
            {isSelf ? (
              <span className="shrink-0 rounded-full bg-surface-secondary px-1.5 py-0.5 text-[8px] font-semibold text-muted">
                {t("common.self")}
              </span>
            ) : null}
            {shellCount > 0 ? (
              <span
                className="flex shrink-0 items-center gap-1 rounded-full bg-foreground px-1.5 py-0.5 text-[8px] font-semibold text-background"
                title={t("inspector.shellSessions", { count: shellCount })}
              >
                <SquareTerminal className="size-2.5" strokeWidth={2} />
                {shellCount}
              </span>
            ) : null}
            {relayCount > 0 ? (
              <span
                className="flex shrink-0 items-center gap-1 rounded-full border border-dashed border-foreground/30 px-1.5 py-0.5 text-[8px] font-semibold text-muted"
                title={t("topology.relayingFor", { count: relayCount })}
              >
                <Repeat2 className="size-2.5" strokeWidth={2} />
                {t("topology.relayingFor", { count: relayCount })}
              </span>
            ) : null}
            {shellReady ? (
              <Tooltip delay={300}>
                <button
                  aria-label={t("terminal.openOn", { node: node.name })}
                  className="nodrag nopan flex size-6 cursor-pointer items-center justify-center rounded-[8px] text-muted transition-colors hover:bg-surface-secondary hover:text-foreground"
                  type="button"
                  onClick={(event) => {
                    event.stopPropagation();
                    terminals.open(node.id);
                  }}
                >
                  <SquareTerminal className="size-3.5" strokeWidth={1.8} />
                </button>
                <Tooltip.Content>{t("terminal.openOn", { node: node.name })}</Tooltip.Content>
              </Tooltip>
            ) : null}
            <Tooltip delay={300}>
              <button
                aria-label={t("inspector.machine")}
                className="nodrag nopan flex size-6 cursor-pointer items-center justify-center rounded-[8px] text-muted transition-colors hover:bg-surface-secondary hover:text-foreground"
                type="button"
                onClick={(event) => {
                  event.stopPropagation();
                  onEditNode(node.id);
                }}
              >
                <SlidersHorizontal className="size-3.5" strokeWidth={1.8} />
              </button>
              <Tooltip.Content>{t("inspector.machine")}</Tooltip.Content>
            </Tooltip>
          </div>
        </div>

        <div className="mt-4 flex items-center gap-3">
          <span className="flex size-12 shrink-0 items-center justify-center rounded-[14px] bg-foreground text-background">
            <Server className="size-5" strokeWidth={1.7} />
          </span>
          <div className="min-w-0 flex-1">
            <div
              className="truncate text-[16px] font-semibold tracking-[-0.02em]"
              title={node.name}
            >
              {node.name}
            </div>
            <div className="mt-1 flex min-w-0 items-center gap-1.5">
              <span className="shrink-0 rounded-[4px] bg-surface-secondary px-1.5 py-0.5 text-[8px] font-semibold text-muted">
                {networkType}
              </span>
              {node.meshIp ? (
                <CopyText
                  className="font-mono text-[9px] text-muted/70"
                  label={t("inspector.meshIp")}
                  value={node.meshIp}
                />
              ) : null}
            </div>
          </div>
        </div>

        <div className="mt-auto min-w-0">
          <div className="flex min-w-0 items-center gap-1.5">
            <span
              className={
                online
                  ? "size-1.5 rounded-full bg-foreground"
                  : "size-1.5 rounded-full border border-muted/45"
              }
            />
            <span className="truncate text-[10px] font-medium text-muted">
              {online ? t("common.online") : t("common.offline")}
            </span>
            {telemetry?.transportError ? (
              <span className="text-[10px] font-semibold text-foreground">!</span>
            ) : null}
            {pathText ? (
              <span
                className={`ml-auto max-w-[150px] truncate rounded-[4px] px-1.5 py-0.5 font-mono text-[9px] ${
                  path?.mode === "relayed"
                    ? "border border-dashed border-foreground/30 text-muted"
                    : "bg-surface-secondary text-muted"
                }`}
                title={pathText}
              >
                {pathText}
              </span>
            ) : null}
          </div>
        </div>
      </div>

    </div>
  );
}
