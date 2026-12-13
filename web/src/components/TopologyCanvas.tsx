import { Button, Tooltip } from "@heroui/react";
import {
  Background,
  BackgroundVariant,
  Controls,
  MiniMap,
  PanOnScrollMode,
  Panel,
  ReactFlow,
  ReactFlowProvider,
  useNodesState,
  useReactFlow,
  type EdgeTypes,
  type IsValidConnection,
  type NodeTypes,
  type OnConnectEnd,
  type OnNodeDrag,
} from "@xyflow/react";
import { LayoutGrid, Maximize2, Plus, Server } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useI18n } from "../i18n";
import { listenTag, targetTag } from "../connections";
import { peerLatency } from "../lib";
import type { Connection, Selection, Snapshot } from "../types";
import { tagWidth } from "./edgeGeometry";
import MachineFrameNode, { type MachineFlowNode, type MachinePath } from "./MachineFrameNode";
import CableConnectionLine from "./CableConnectionLine";
import MeshEdge, { type PortraitMeshEdge } from "./MeshEdge";
import {
  HEADER_HEIGHT,
  MACHINE_WIDTH,
  computeAutoLayout,
  pickMeshHandles,
} from "./topologyLayout";
import ConnectionEdge, { type PortraitFlowEdge } from "./ConnectionEdge";
import { useCanvasGestures } from "./useCanvasGestures";

type AnyFlowNode = MachineFlowNode;
type AnyFlowEdge = PortraitFlowEdge | PortraitMeshEdge;

const nodeTypes: NodeTypes = { machineFrame: MachineFrameNode };

const TAG_START = 14;
const TAG_GAP = 5;

const edgeTypes: EdgeTypes = { connectionEdge: ConnectionEdge, meshEdge: MeshEdge };

const FIT_OPTIONS = { padding: "10%", maxZoom: 1.18 } as const;
const LAYERS_KEY = "portrait.topology.layers";

interface Layers {
  mesh: boolean;
  connections: boolean;
}

function readLayers(): Layers {
  try {
    const raw = window.localStorage.getItem(LAYERS_KEY);
    if (raw) {
      const parsed = JSON.parse(raw) as Partial<Layers> & { wires?: boolean };
      return {
        mesh: parsed.mesh !== false,
        connections: (parsed.connections ?? parsed.wires) !== false,
      };
    }
  } catch {
    // ignore malformed storage
  }
  return { mesh: true, connections: true };
}

function isEditableTarget(target: EventTarget | null) {
  if (!(target instanceof HTMLElement)) {
    return false;
  }
  return (
    target.isContentEditable ||
    ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName) ||
    Boolean(target.closest("[role=dialog]"))
  );
}

const pathRank: Record<string, number> = { direct: 0, punching: 1, connecting: 2, relayed: 3 };

interface TopologyCanvasProps {
  snapshot: Snapshot;
  selection: Selection;
  focusNodeId?: string | null;
  inspectorOpen?: boolean;
  onSelect: (selection: Selection) => void;
  onOpenCreateConnection: () => void;
  onConnectNodes: (sourceNodeId: string, targetNodeId: string) => void;
  onMoveNode: (nodeId: string, x: number, y: number) => Promise<void>;
  onReverseConnection: (conn: Connection) => Promise<void>;
  onBatchMoveNodes: (positions: Record<string, { x: number; y: number }>) => Promise<void>;
  onAddMachine?: () => void;
}

function TopologyFlow({
  snapshot,
  selection,
  focusNodeId,
  inspectorOpen,
  onSelect,
  onOpenCreateConnection,
  onConnectNodes,
  onMoveNode,
  onReverseConnection,
  onBatchMoveNodes,
  onAddMachine,
}: TopologyCanvasProps) {
  const { t } = useI18n();
  const draggingRef = useRef<Set<string>>(new Set());
  const initialFitDone = useRef(false);
  const autoFitRef = useRef(true);
  const lastNodeCount = useRef(0);
  const lastCanvasSize = useRef({ width: 0, height: 0 });
  const resizeFitTimer = useRef(0);
  const autoMeshLayoutDone = useRef(false);
  const canvasRef = useRef<HTMLDivElement>(null);
  const [hoveredNodeId, setHoveredNodeId] = useState<string | null>(null);
  const hoverTimer = useRef(0);
  const [layers, setLayers] = useState<Layers>(readLayers);
  const [nodes, setNodes, onNodesChange] = useNodesState<AnyFlowNode>([]);
  const { fitView, screenToFlowPosition } = useReactFlow<AnyFlowNode, AnyFlowEdge>();
  const fitViewRef = useRef(fitView);
  useCanvasGestures(canvasRef, () => {
    autoFitRef.current = false;
  });

  useEffect(() => {
    fitViewRef.current = fitView;
  }, [fitView]);

  useEffect(() => {
    try {
      window.localStorage.setItem(LAYERS_KEY, JSON.stringify(layers));
    } catch {
      // storage unavailable
    }
  }, [layers]);

  const autoFit = useCallback((duration = 220) => {
    if (autoFitRef.current) {
      void fitViewRef.current({ ...FIT_OPTIONS, duration });
    }
  }, []);

  const fitAll = useCallback(() => {
    autoFitRef.current = true;
    void fitViewRef.current({ ...FIT_OPTIONS, duration: 240 });
  }, []);

  const hoverNode = useCallback((nodeId: string | null) => {
    window.clearTimeout(hoverTimer.current);
    hoverTimer.current = window.setTimeout(
      () => setHoveredNodeId((prev) => (prev === nodeId ? prev : nodeId)),
      nodeId ? 90 : 140,
    );
  }, []);

  useEffect(() => () => window.clearTimeout(hoverTimer.current), []);

  const focusId = hoveredNodeId ?? (selection?.kind === "node" ? selection.id : null);

  const peerPaths = useMemo(() => {
    const nodesById = new Map(snapshot.nodes.map((node) => [node.id, node]));
    const result = new Map<string, MachinePath>();
    for (const peer of Object.values(snapshot.mesh?.peers ?? {})) {
      result.set(peer.nodeId, {
        mode: peer.mode,
        rttMs: peerLatency(snapshot, peer.nodeId, peer),
        relayName: peer.relayNodeId ? nodesById.get(peer.relayNodeId)?.name : undefined,
      });
    }
    return result;
  }, [snapshot]);

  const syncNodes = () => {
    setNodes((prev) => {
      const prevById = new Map(prev.map((item) => [item.id, item]));
      return snapshot.nodes.map((node): MachineFlowNode => {
        const existing = prevById.get(node.id);
        const position =
          existing && draggingRef.current.has(node.id)
            ? existing.position
            : { x: node.posX, y: node.posY };
        const dimmed = Boolean(focusId) && !relatedIds.has(node.id);
        return {
          id: node.id,
          type: "machineFrame",
          position,
          width: MACHINE_WIDTH,
          height: HEADER_HEIGHT,
          measured: existing?.measured,
          draggable: true,
          zIndex: 4,
          className: dimmed ? "topology-dimmed" : undefined,
          selected: selection?.kind === "node" && selection.id === node.id,
          data: {
            node,
            telemetry: snapshot.telemetry?.[node.id],
            mesh: snapshot.mesh,
            selfId: snapshot.selfId,
            path: peerPaths.get(node.id),
            width: MACHINE_WIDTH,
            height: HEADER_HEIGHT,
            onEditNode: (nodeId: string) => onSelect({ kind: "node", id: nodeId }),
          },
        };
      });
    });
  };

  useEffect(() => {
    if (autoMeshLayoutDone.current) {
      return;
    }
    const peers = Object.values(snapshot.mesh?.peers ?? {});
    if (snapshot.nodes.length < 2 || peers.length === 0) {
      return;
    }

    const columns =
      snapshot.nodes.length <= 4 ? Math.min(2, snapshot.nodes.length) : Math.min(3, snapshot.nodes.length);
    const gridXs = new Set(
      Array.from({ length: columns }, (_, index) => 40 + index * (MACHINE_WIDTH + 96)),
    );
    const gridYs = new Set(snapshot.nodes.map((node) => node.posY));
    const untouched =
      (snapshot.nodes.every((node) => gridXs.has(node.posX)) &&
        gridYs.size <= Math.ceil(snapshot.nodes.length / columns)) ||
      snapshot.nodes.every((node) => node.posX === 40);
    autoMeshLayoutDone.current = true;
    if (!untouched) {
      return;
    }

    const positions = computeAutoLayout(
      snapshot.nodes,
      snapshot.connections,
      snapshot.mesh,
      snapshot.selfId,
    );
    void onBatchMoveNodes(positions).then(() => {
      window.setTimeout(() => autoFit(420), 180);
    });
  }, [autoFit, onBatchMoveNodes, snapshot]);

  const connectionEdges = useMemo<PortraitFlowEdge[]>(() => {
    const nodeIds = new Set(snapshot.nodes.map((node) => node.id));
    const visible = snapshot.connections.filter(
      (conn) => nodeIds.has(conn.listenNodeId) && nodeIds.has(conn.targetNodeId),
    );
    const bundles = new Map<string, Connection[]>();
    for (const conn of visible) {
      const key = [conn.listenNodeId, conn.targetNodeId].sort().join("|");
      const group = bundles.get(key) ?? [];
      group.push(conn);
      bundles.set(key, group);
    }
    const tagOffsets = new Map<string, { source: number; target: number }>();
    const tags = new Map<string, { source: string; target: string }>();
    for (const group of bundles.values()) {
      group.sort((a, b) => a.id.localeCompare(b.id));
      const cursor = new Map<string, number>();
      for (const conn of group) {
        // Cables are drawn in flow direction: from the service or exit (the
        // target node) to where it is accessed (the listen node).
        const source = targetTag(conn, t);
        const target = listenTag(conn);
        tags.set(conn.id, { source, target });
        const sourceKey = `src:${conn.targetNodeId}`;
        const targetKey = `dst:${conn.listenNodeId}`;
        const sourceAt = cursor.get(sourceKey) ?? TAG_START;
        cursor.set(sourceKey, sourceAt + tagWidth(source) + TAG_GAP);
        const targetAt = cursor.get(targetKey) ?? TAG_START;
        cursor.set(targetKey, targetAt + tagWidth(target) + TAG_GAP);
        tagOffsets.set(conn.id, {
          source: sourceAt + tagWidth(source) / 2,
          target: targetAt + tagWidth(target) / 2,
        });
      }
    }

    return visible.map((conn): PortraitFlowEdge => {
      const isSelected = selection?.kind === "connection" && selection.id === conn.id;
      const pairId = [conn.listenNodeId, conn.targetNodeId].sort().join("|");
      const bundle = bundles.get(pairId) ?? [conn];
      const dimmed =
        Boolean(focusId) &&
        !isSelected &&
        conn.listenNodeId !== focusId &&
        conn.targetNodeId !== focusId &&
        !conn.viaNodeIds?.includes(focusId ?? "");
      const tag = tags.get(conn.id) ?? { source: "", target: "" };
      const offsets = tagOffsets.get(conn.id) ?? { source: TAG_START, target: TAG_START };
      return {
        id: conn.id,
        type: "connectionEdge",
        source: conn.targetNodeId,
        target: conn.listenNodeId,
        hidden: !layers.connections,
        selected: isSelected,
        zIndex: isSelected ? 3 : 2,
        data: {
          conn,
          snapshot,
          pairId,
          bundleCount: bundle.length,
          bundleIndex: Math.max(0, bundle.findIndex((item) => item.id === conn.id)),
          sourceTag: tag.source,
          targetTag: tag.target,
          sourceTagAt: offsets.source,
          targetTagAt: offsets.target,
          dimmed,
          onSelect: (id: string) => onSelect({ kind: "connection", id }),
          onReverse: onReverseConnection,
        },
      };
    });
  }, [focusId, layers.connections, onReverseConnection, onSelect, selection, snapshot, t]);

  const meshEdges = useMemo<PortraitMeshEdge[]>(() => {
    const selfId = snapshot.selfId;
    if (!selfId) {
      return [];
    }

    const nodesById = new Map(snapshot.nodes.map((node) => [node.id, node]));
    if (!nodesById.has(selfId)) {
      return [];
    }

    const result: PortraitMeshEdge[] = [];
    const seen = new Set<string>();
    const addEdge = (
      sourceId: string,
      targetId: string,
      mode: "direct" | "punching" | "relayed" | "connecting",
      relayName?: string,
      rttMs?: number,
      viaNodeId?: string,
    ) => {
      if (sourceId === targetId) {
        return;
      }
      const sourceNode = nodesById.get(sourceId);
      const targetNode = nodesById.get(targetId);
      if (!sourceNode || !targetNode) {
        return;
      }
      const pair = [sourceId, targetId].sort().join("|");
      if (seen.has(pair)) {
        return;
      }
      seen.add(pair);
      const { sourceHandle, targetHandle } = pickMeshHandles(
        {
          posX: sourceNode.posX,
          posY: sourceNode.posY,
          height: HEADER_HEIGHT,
        },
        {
          posX: targetNode.posX,
          posY: targetNode.posY,
          height: HEADER_HEIGHT,
        },
      );
      result.push({
        id: pair,
        type: "meshEdge",
        source: sourceId,
        target: targetId,
        sourceHandle,
        targetHandle,
        selectable: false,
        focusable: false,
        hidden: !layers.mesh,
        zIndex: 0,
        data: {
          mode,
          relayName,
          focusNodeId: focusId,
          rttMs,
          viaNodeId,
        },
      });
    };

    const pairKey = (a: string, b: string) => [a, b].sort().join("|");
    const directPairs = new Set<string>();
    const telemetryRtt = (a: string, b: string) => {
      const forward = snapshot.telemetry?.[a]?.peerRttMs?.[b];
      const backward = snapshot.telemetry?.[b]?.peerRttMs?.[a];
      const value =
        typeof forward === "number" && forward > 0
          ? forward
          : typeof backward === "number" && backward > 0
            ? backward
            : undefined;
      return value;
    };
    const peers = Object.values(snapshot.mesh?.peers ?? {});
    for (const peer of peers) {
      if (!peer.mode || peer.mode === "offline") {
        continue;
      }
      const relayId = peer.mode === "relayed" ? peer.relayNodeId : undefined;
      const relayNode = relayId ? nodesById.get(relayId) : undefined;
      addEdge(
        selfId,
        peer.nodeId,
        peer.mode,
        relayNode?.name,
        peerLatency(snapshot, peer.nodeId, peer),
        relayNode?.id,
      );
      if (peer.mode !== "relayed") {
        directPairs.add(pairKey(selfId, peer.nodeId));
      }
    }

    const reports: Array<{
      from: string;
      to: string;
      mode: "direct" | "punching" | "relayed" | "connecting";
      relayId?: string;
    }> = [];
    for (const [nodeId, telemetry] of Object.entries(snapshot.telemetry ?? {})) {
      if (!nodesById.has(nodeId) || nodeId === selfId) {
        continue;
      }
      const paths = telemetry.peerPaths;
      for (const peerId of Object.keys(telemetry.peerRttMs ?? {})) {
        if (!nodesById.has(peerId)) {
          continue;
        }
        const path = paths?.[peerId];
        const mode = path ? path.mode : "direct";
        if (mode === "offline") {
          continue;
        }
        reports.push({ from: nodeId, to: peerId, mode, relayId: path?.relayNodeId });
      }
    }
    reports.sort((left, right) => pathRank[left.mode] - pathRank[right.mode]);
    for (const report of reports) {
      const relayNode = report.relayId ? nodesById.get(report.relayId) : undefined;
      if (report.mode !== "relayed") {
        directPairs.add(pairKey(report.from, report.to));
      }
      addEdge(
        report.from,
        report.to,
        report.mode,
        relayNode?.name,
        telemetryRtt(report.from, report.to),
        relayNode?.id,
      );
    }

    const adjacency = new Map<string, Set<string>>();
    for (const pair of directPairs) {
      const [a, b] = pair.split("|");
      if (!adjacency.has(a)) adjacency.set(a, new Set());
      if (!adjacency.has(b)) adjacency.set(b, new Set());
      adjacency.get(a)?.add(b);
      adjacency.get(b)?.add(a);
    }

    const onlineNodes = snapshot.nodes.filter(
      (node) => snapshot.telemetry?.[node.id]?.online !== false,
    );
    for (let i = 0; i < onlineNodes.length; i += 1) {
      for (let j = i + 1; j < onlineNodes.length; j += 1) {
        const a = onlineNodes[i].id;
        const b = onlineNodes[j].id;
        const pair = pairKey(a, b);
        if (directPairs.has(pair) || seen.has(pair)) {
          continue;
        }
        const common = [...(adjacency.get(a) ?? [])].filter((id) =>
          adjacency.get(b)?.has(id),
        );
        if (common.length === 0) {
          continue;
        }
        const relay = common
          .map((id) => nodesById.get(id))
          .filter((node) => node !== undefined)
          .sort((left, right) => Number(left.isNat) - Number(right.isNat))[0];
        const relayRtt = relay
          ? (() => {
              const first = telemetryRtt(a, relay.id);
              const second = telemetryRtt(b, relay.id);
              return first !== undefined && second !== undefined
                ? first + second
                : undefined;
            })()
          : undefined;
        addEdge(a, b, "relayed", relay?.name, relayRtt, relay?.id);
      }
    }

    return result;
  }, [focusId, layers.mesh, snapshot]);

  const edges = useMemo<AnyFlowEdge[]>(
    () => [...meshEdges, ...connectionEdges],
    [meshEdges, connectionEdges],
  );

  const relatedIds = useMemo(() => {
    const related = new Set<string>();
    if (!focusId) {
      return related;
    }
    related.add(focusId);
    if (layers.connections) {
      for (const edge of connectionEdges) {
        const conn = edge.data?.conn;
        if (!conn || edge.data?.dimmed) {
          continue;
        }
        related.add(conn.listenNodeId);
        related.add(conn.targetNodeId);
        for (const via of conn.viaNodeIds ?? []) {
          related.add(via);
        }
      }
    }
    if (layers.mesh) {
      for (const edge of meshEdges) {
        if (edge.source === focusId || edge.target === focusId || edge.data?.viaNodeId === focusId) {
          related.add(edge.source);
          related.add(edge.target);
          if (edge.data?.viaNodeId) {
            related.add(edge.data.viaNodeId);
          }
        }
      }
    }
    return related;
  }, [focusId, layers.mesh, layers.connections, meshEdges, connectionEdges]);

  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(syncNodes, [onSelect, selection, setNodes, snapshot, focusId, relatedIds, peerPaths]);

  const isValidConnection: IsValidConnection<AnyFlowEdge> = (connection) =>
    Boolean(connection.source && connection.target && connection.source !== connection.target);

  const connectNodes = (sourceNodeId: string, targetNodeId: string) => {
    if (sourceNodeId && targetNodeId && sourceNodeId !== targetNodeId) {
      onConnectNodes(sourceNodeId, targetNodeId);
    }
  };

  const connectEnd: OnConnectEnd = (event, state) => {
    const sourceNodeId = state.fromNode?.id;
    if (!sourceNodeId) {
      return;
    }
    const pointer =
      event instanceof MouseEvent
        ? { x: event.clientX, y: event.clientY }
        : event.changedTouches[0]
          ? { x: event.changedTouches[0].clientX, y: event.changedTouches[0].clientY }
          : null;
    const flowPoint = pointer ? screenToFlowPosition(pointer) : null;
    const hit = flowPoint
      ? snapshot.nodes.find(
          (node) =>
            flowPoint.x >= node.posX &&
            flowPoint.x <= node.posX + MACHINE_WIDTH &&
            flowPoint.y >= node.posY &&
            flowPoint.y <= node.posY + HEADER_HEIGHT,
        )
      : undefined;
    const targetNodeId = hit?.id ?? state.toNode?.id ?? "";
    connectNodes(sourceNodeId, targetNodeId);
  };

  const dragStart: OnNodeDrag<AnyFlowNode> = (_event, node) => {
    draggingRef.current.add(node.id);
  };

  const dragStop: OnNodeDrag<AnyFlowNode> = (_event, node) => {
    draggingRef.current.delete(node.id);
    void onMoveNode(node.id, node.position.x, node.position.y);
  };

  useEffect(() => {
    if (snapshot.nodes.length === 0 || initialFitDone.current) {
      return;
    }
    initialFitDone.current = true;
    lastNodeCount.current = snapshot.nodes.length;
    const timers = [60, 260, 720].map((delay) =>
      window.setTimeout(() => {
        void fitView({ duration: 220, maxZoom: 1.18, padding: "10%" });
      }, delay),
    );
    return () => {
      for (const timer of timers) {
        window.clearTimeout(timer);
      }
    };
  }, [fitView, snapshot.nodes.length]);

  useEffect(() => {
    if (!initialFitDone.current) {
      return;
    }
    if (lastNodeCount.current === snapshot.nodes.length) {
      return;
    }
    lastNodeCount.current = snapshot.nodes.length;
    const timer = window.setTimeout(() => autoFit(), 180);
    return () => window.clearTimeout(timer);
  }, [autoFit, snapshot.nodes.length]);

  useEffect(() => {
    if (!focusNodeId) {
      return;
    }
    const timer = window.setTimeout(() => {
      void fitView({ nodes: [{ id: focusNodeId }], padding: "10%", duration: 260 });
    }, 60);
    return () => window.clearTimeout(timer);
  }, [fitView, focusNodeId]);

  useEffect(() => {
    if (!initialFitDone.current) {
      return;
    }
    const timer = window.setTimeout(() => autoFit(240), 180);
    return () => window.clearTimeout(timer);
  }, [autoFit, inspectorOpen]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) {
      return;
    }
    const observer = new ResizeObserver(([entry]) => {
      const width = entry.contentRect.width;
      const height = entry.contentRect.height;
      const previous = lastCanvasSize.current;
      const changed =
        previous.width > 0 &&
        previous.height > 0 &&
        (Math.abs(width - previous.width) >= 2 || Math.abs(height - previous.height) >= 2);
      lastCanvasSize.current = { width, height };
      if (!changed) {
        return;
      }
      window.clearTimeout(resizeFitTimer.current);
      resizeFitTimer.current = window.setTimeout(() => autoFit(), 220);
    });
    observer.observe(canvas);
    const onWindowResize = () => {
      window.clearTimeout(resizeFitTimer.current);
      resizeFitTimer.current = window.setTimeout(() => autoFit(), 220);
    };
    window.addEventListener("resize", onWindowResize);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", onWindowResize);
      window.clearTimeout(resizeFitTimer.current);
    };
  }, [autoFit]);

  const autoLayout = useCallback(() => {
    const positions = computeAutoLayout(
      snapshot.nodes,
      snapshot.connections,
      snapshot.mesh,
      snapshot.selfId,
    );
    void onBatchMoveNodes(positions).then(() => {
      window.setTimeout(fitAll, 160);
    });
  }, [fitAll, onBatchMoveNodes, snapshot]);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.metaKey || event.ctrlKey || event.altKey || isEditableTarget(event.target)) {
        return;
      }
      const key = event.key.toLowerCase();
      if (key === "escape") {
        setHoveredNodeId(null);
        onSelect(null);
      } else if (key === "f") {
        event.preventDefault();
        fitAll();
      } else if (key === "l") {
        event.preventDefault();
        autoLayout();
      } else if (key === "m") {
        setLayers((prev) => ({ ...prev, mesh: !prev.mesh }));
      } else if (key === "w") {
        setLayers((prev) => ({ ...prev, connections: !prev.connections }));
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [autoLayout, fitAll, onSelect]);

  const directCount = meshEdges.filter(
    (edge) => edge.data?.mode === "direct" || edge.data?.mode === "punching",
  ).length;
  const relayedCount = meshEdges.filter(
    (edge) => edge.data?.mode === "relayed",
  ).length;
  const connectionEdgeCount = connectionEdges.length;
  const lonely = snapshot.nodes.length <= 1;
  const toggleLayer = (layer: keyof Layers) =>
    setLayers((prev) => ({ ...prev, [layer]: !prev[layer] }));

  return (
    <div ref={canvasRef} className="h-full w-full">
      <ReactFlow<AnyFlowNode, AnyFlowEdge>
        className="h-full w-full"
        connectOnClick
        connectionDragThreshold={4}
        connectionLineComponent={CableConnectionLine}
        connectionRadius={28}
        deleteKeyCode={null}
        edges={edges}
        edgeTypes={edgeTypes}
        elevateNodesOnSelect={false}
        fitViewOptions={FIT_OPTIONS}
        isValidConnection={isValidConnection}
        maxZoom={1.35}
        minZoom={0.2}
        nodes={nodes}
        nodeTypes={nodeTypes}
        nodeDragThreshold={4}
        panOnScroll
        panOnScrollMode={PanOnScrollMode.Free}
        panOnScrollSpeed={1}
        proOptions={{ hideAttribution: true }}
        onConnectEnd={connectEnd}
        onMoveStart={(event) => {
          if (event) {
            autoFitRef.current = false;
          }
        }}
        onEdgeClick={(_event, edge) => {
          if (edge.type === "connectionEdge") {
            onSelect({ kind: "connection", id: edge.id });
          }
        }}
        onNodeClick={(_event, node) => onSelect({ kind: "node", id: node.id })}
        onNodeDragStart={dragStart}
        onNodeDragStop={dragStop}
        onNodesChange={onNodesChange}
        onPaneClick={() => onSelect(null)}
        onNodeMouseEnter={(_event, node) => hoverNode(node.id)}
        onNodeMouseLeave={() => hoverNode(null)}
        zoomActivationKeyCode={null}
        zoomOnDoubleClick={false}
        zoomOnScroll={false}
        zIndexMode="manual"
      >
        <Background color="var(--border)" gap={26} size={1.15} variant={BackgroundVariant.Dots} />
        <Controls fitViewOptions={FIT_OPTIONS} showFitView={false} showInteractive={false} />
        {snapshot.nodes.length > 4 ? (
          <MiniMap
            pannable
            zoomable
            ariaLabel={t("topology.minimap")}
            nodeBorderRadius={6}
            nodeColor={(node) =>
              node.type === "machineFrame"
                ? node.id === snapshot.selfId
                  ? "var(--foreground)"
                  : "var(--muted)"
                : "transparent"
            }
            nodeStrokeWidth={0}
            position="bottom-right"
          />
        ) : null}
        <Panel position="top-left">
          <div className="flex items-center gap-1 rounded-[16px] bg-surface p-1 shadow-[var(--node-shadow)]">
            <Button
              className="!rounded-[12px]"
              size="sm"
              variant="primary"
              onPress={onOpenCreateConnection}
            >
              <Plus className="size-3.5" />
              {t("topology.newConnection")}
            </Button>
            <Tooltip delay={300}>
              <Button
                isIconOnly
                aria-label={t("topology.autoLayout")}
                className="!rounded-[12px]"
                size="sm"
                variant="ghost"
                onPress={autoLayout}
              >
                <LayoutGrid className="size-3.5" />
              </Button>
              <Tooltip.Content>
                {t("topology.autoLayout")} <kbd className="ml-1 opacity-60">L</kbd>
              </Tooltip.Content>
            </Tooltip>
            <Tooltip delay={300}>
              <Button
                isIconOnly
                aria-label={t("topology.fitView")}
                className="!rounded-[12px]"
                size="sm"
                variant="ghost"
                onPress={fitAll}
              >
                <Maximize2 className="size-3.5" />
              </Button>
              <Tooltip.Content>
                {t("topology.fitView")} <kbd className="ml-1 opacity-60">F</kbd>
              </Tooltip.Content>
            </Tooltip>
          </div>
        </Panel>
        {lonely ? (
          <Panel position="top-center">
            <div className="mt-14 flex max-w-[360px] items-center gap-3 rounded-[16px] bg-surface px-4 py-3 shadow-[var(--node-shadow)]">
              <span className="flex size-9 shrink-0 items-center justify-center rounded-[12px] bg-surface-secondary text-muted">
                <Server className="size-4" strokeWidth={1.8} />
              </span>
              <div className="min-w-0 flex-1">
                <div className="text-[12px] font-semibold">{t("topology.emptyTitle")}</div>
                <div className="mt-0.5 text-[11px] text-muted">{t("topology.emptyHint")}</div>
              </div>
              {onAddMachine ? (
                <Button className="!rounded-[12px]" size="sm" variant="primary" onPress={onAddMachine}>
                  <Plus className="size-3.5" />
                  {t("machines.addMachine")}
                </Button>
              ) : null}
            </div>
          </Panel>
        ) : (
          <Panel position="bottom-center">
            <div className="mb-1 flex items-center gap-1 rounded-[16px] bg-surface p-1 font-mono text-[9px] uppercase tracking-[0.12em] text-muted shadow-[var(--node-shadow)]">
              <span className="px-3 py-1.5">
                <span className="text-foreground">{snapshot.nodes.length}</span> {t("topology.nodes")}
              </span>
              <Tooltip delay={300}>
                <button
                  aria-pressed={layers.mesh}
                  className={`flex cursor-pointer items-center gap-3 rounded-[12px] px-3 py-1.5 transition-colors hover:bg-surface-secondary ${
                    layers.mesh ? "" : "opacity-40"
                  }`}
                  type="button"
                  onClick={() => toggleLayer("mesh")}
                >
                  <span className="flex items-center gap-1.5">
                    <span className="h-px w-4 bg-foreground/60" />
                    <span className="text-foreground">{directCount}</span> {t("common.direct")}
                  </span>
                  <span className="flex items-center gap-1.5">
                    <span className="w-4 border-t border-dashed border-foreground/55" />
                    <span className="text-foreground">{relayedCount}</span> {t("common.relayed")}
                  </span>
                </button>
                <Tooltip.Content>
                  {t("topology.toggleMesh")} <kbd className="ml-1 opacity-60">M</kbd>
                </Tooltip.Content>
              </Tooltip>
              <Tooltip delay={300}>
                <button
                  aria-pressed={layers.connections}
                  className={`flex cursor-pointer items-center gap-1.5 rounded-[12px] px-3 py-1.5 transition-colors hover:bg-surface-secondary ${
                    layers.connections ? "" : "opacity-40"
                  }`}
                  type="button"
                  onClick={() => toggleLayer("connections")}
                >
                  <span className="h-[2px] w-4 rounded-full bg-foreground" />
                  <span className="text-foreground">{connectionEdgeCount}</span> {t("topology.connections")}
                </button>
                <Tooltip.Content>
                  {t("topology.toggleConnections")} <kbd className="ml-1 opacity-60">W</kbd>
                </Tooltip.Content>
              </Tooltip>
            </div>
          </Panel>
        )}
      </ReactFlow>
    </div>
  );
}

export default function TopologyCanvas(props: TopologyCanvasProps) {
  return (
    <ReactFlowProvider>
      <TopologyFlow {...props} />
    </ReactFlowProvider>
  );
}
