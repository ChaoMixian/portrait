import { extractPortNumber } from "./lib";
import type { Port, PortKind, RuleMatch, Snapshot, Wire } from "./types";

export type ConnectionMode = "forward" | "proxy";

export interface ConnectionDraft {
  mode: ConnectionMode;
  listenAddr: string;
  targetAddr: string;
  name?: string;
  enabled?: boolean;
  priority?: number;
  viaNodeIds?: string[];
  rule?: RuleMatch;
}

export function connectionModeOf(snapshot: Snapshot, wire: Wire): ConnectionMode {
  const source = snapshot.ports.find((port) => port.id === wire.sourcePortId);
  const target = snapshot.ports.find((port) => port.id === wire.targetPortId);
  return source?.kind === "local_proxy" || target?.kind === "direct_exit" ? "proxy" : "forward";
}

export function connectionDraftOf(snapshot: Snapshot, wire: Wire): ConnectionDraft {
  const source = snapshot.ports.find((port) => port.id === wire.sourcePortId);
  const target = snapshot.ports.find((port) => port.id === wire.targetPortId);
  const mode = connectionModeOf(snapshot, wire);
  return {
    mode,
    listenAddr: source?.listenAddr ?? "",
    targetAddr: mode === "proxy" ? "" : (target?.targetAddr ?? ""),
    name: wire.name ?? "",
    enabled: wire.enabled,
    priority: wire.priority || 100,
    viaNodeIds: wire.viaNodeIds ?? [],
    rule: wire.rule,
  };
}

export function isLoopbackAddr(addr: string): boolean {
  const host = addr.trim().replace(/:\d+$/, "").replace(/^\[|\]$/g, "");
  return host === "127.0.0.1" || host === "localhost" || host === "::1";
}

export function sourceKindFor(mode: ConnectionMode, listenAddr: string): PortKind {
  if (mode === "proxy") {
    return "local_proxy";
  }
  return isLoopbackAddr(listenAddr) ? "local_forward" : "public_listener";
}

export function sourcePortBody(
  nodeId: string,
  mode: ConnectionMode,
  listenAddr: string,
  name: string,
): Partial<Port> {
  const kind = sourceKindFor(mode, listenAddr);
  return {
    nodeId,
    kind,
    deck: kind === "public_listener" ? "external" : "internal",
    name,
    protocol: mode === "proxy" ? "mixed" : "tcp",
    listenAddr: listenAddr.trim(),
    targetAddr: "",
  };
}

export function servicePortBody(nodeId: string, targetAddr: string, name: string): Partial<Port> {
  return {
    nodeId,
    kind: "local_service",
    deck: "internal",
    name,
    protocol: "tcp",
    targetAddr: targetAddr.trim(),
    listenAddr: "",
  };
}

export function exitPortOf(snapshot: Snapshot, nodeId: string): Port | undefined {
  return snapshot.ports.find((port) => port.nodeId === nodeId && port.kind === "direct_exit");
}

export function portUseCount(snapshot: Snapshot, portId: string): number {
  return snapshot.wires.filter(
    (wire) => wire.sourcePortId === portId || wire.targetPortId === portId,
  ).length;
}

export function nextFreeListenPort(snapshot: Snapshot, nodeId: string, start: number): number {
  const used = new Set(
    snapshot.ports
      .filter((port) => port.nodeId === nodeId && port.listenAddr)
      .map((port) => Number(extractPortNumber(port.listenAddr))),
  );
  let candidate = start;
  while (used.has(candidate)) {
    candidate += 1;
  }
  return candidate;
}

export function defaultConnectionDraft(snapshot: Snapshot, sourceNodeId: string): ConnectionDraft {
  const port = nextFreeListenPort(snapshot, sourceNodeId, 8080);
  return {
    mode: "forward",
    listenAddr: `127.0.0.1:${port}`,
    targetAddr: `127.0.0.1:${port}`,
  };
}
