import type { TranslationKey } from "./i18n";
import { extractPortNumber } from "./lib";
import type { Port, PortKind, RuleMatch, Snapshot, Wire } from "./types";

export type ConnectionMode = "forward" | "proxy";

export const LOOPBACK = "127.0.0.1";
export const WILDCARD = "0.0.0.0";
export const DEFAULT_SERVICE_PORT = 8080;
export const DEFAULT_PROXY_PORT = 10808;

/**
 * A connection carries something from one machine to another, in the
 * direction the user dragged the cable:
 *
 * - forward: the service at `fromAddr` on `fromNodeId` becomes reachable at
 *   `toAddr` on `toNodeId` (like frp: local service → remote port).
 * - proxy: the internet exit of `fromNodeId` becomes a proxy at `toAddr` on
 *   `toNodeId`.
 *
 * On the wire, `toNodeId` owns the listener (wire source) and `fromNodeId`
 * owns the service or exit (wire target).
 */
export interface ConnectionDraft {
  mode: ConnectionMode;
  fromNodeId: string;
  fromAddr: string;
  toNodeId: string;
  toAddr: string;
  name?: string;
  enabled?: boolean;
  priority?: number;
  /** Relay hops in dial order, from the listener (`toNodeId`) to `fromNodeId`. */
  viaNodeIds?: string[];
  rule?: RuleMatch;
}

export interface HostPort {
  host: string;
  port: string;
}

export function splitHostPort(addr: string): HostPort | null {
  const trimmed = addr.trim();
  const match = /^\[([^\]]+)\]:(\d+)$/.exec(trimmed) ?? /^([^:]+):(\d+)$/.exec(trimmed);
  if (!match) {
    return null;
  }
  const port = Number(match[2]);
  return port >= 1 && port <= 65535 ? { host: match[1], port: match[2] } : null;
}

export function joinHostPort(host: string, port: string | number): string {
  return host.includes(":") ? `[${host}]:${port}` : `${host}:${port}`;
}

/** Accepts `host:port`, `:port` or a bare port; bare ports get `defaultHost`. */
export function resolveAddr(raw: string, defaultHost: string): string {
  const value = raw.trim();
  const port = /^:?(\d+)$/.exec(value)?.[1];
  return port ? joinHostPort(defaultHost, port) : value;
}

export function isLoopbackAddr(addr: string): boolean {
  const host = splitHostPort(addr)?.host ?? addr.trim();
  return host === LOOPBACK || host === "localhost" || host === "::1";
}

function isWildcardHost(host: string): boolean {
  return host === WILDCARD || host === "::" || host === "";
}

export function defaultEntryHost(mode: ConnectionMode): string {
  return mode === "proxy" ? LOOPBACK : WILDCARD;
}

/** Normalized service address (forward mode only). */
export function serviceAddrOf(draft: ConnectionDraft): string {
  return draft.mode === "proxy" ? "" : resolveAddr(draft.fromAddr, LOOPBACK);
}

/** Normalized address the destination machine listens on. */
export function entryAddrOf(draft: ConnectionDraft): string {
  return resolveAddr(draft.toAddr, defaultEntryHost(draft.mode));
}

export function entryScope(draft: ConnectionDraft): "local" | "all" | "host" {
  const host = splitHostPort(entryAddrOf(draft))?.host ?? "";
  if (isLoopbackAddr(entryAddrOf(draft))) {
    return "local";
  }
  return isWildcardHost(host) ? "all" : "host";
}

export function connectionModeOf(snapshot: Snapshot, wire: Wire): ConnectionMode {
  const source = snapshot.ports.find((port) => port.id === wire.sourcePortId);
  const target = snapshot.ports.find((port) => port.id === wire.targetPortId);
  return source?.kind === "local_proxy" || target?.kind === "direct_exit" ? "proxy" : "forward";
}

export function connectionDraftOf(snapshot: Snapshot, wire: Wire): ConnectionDraft {
  const listener = snapshot.ports.find((port) => port.id === wire.sourcePortId);
  const service = snapshot.ports.find((port) => port.id === wire.targetPortId);
  const mode = connectionModeOf(snapshot, wire);
  return {
    mode,
    fromNodeId: wire.targetNodeId,
    fromAddr: mode === "proxy" ? "" : (service?.targetAddr ?? ""),
    toNodeId: wire.sourceNodeId,
    toAddr: listener?.listenAddr ?? "",
    name: wire.name ?? "",
    enabled: wire.enabled,
    priority: wire.priority || 100,
    viaNodeIds: wire.viaNodeIds ?? [],
    rule: wire.rule,
  };
}

/** Flips the direction: each machine keeps its port number, traffic flows the other way. */
export function reverseDraft(draft: ConnectionDraft): ConnectionDraft {
  const via = [...(draft.viaNodeIds ?? [])].reverse();
  if (draft.mode === "proxy") {
    return { ...draft, fromNodeId: draft.toNodeId, toNodeId: draft.fromNodeId, viaNodeIds: via };
  }
  const service = splitHostPort(serviceAddrOf(draft));
  const entry = splitHostPort(entryAddrOf(draft));
  return {
    ...draft,
    fromNodeId: draft.toNodeId,
    fromAddr: entry ? joinHostPort(LOOPBACK, entry.port) : draft.toAddr,
    toNodeId: draft.fromNodeId,
    toAddr: entry && service ? joinHostPort(entry.host, service.port) : draft.fromAddr,
    viaNodeIds: via,
  };
}

/** Ports already listening on a machine, optionally ignoring one port id. */
export function listeningPorts(snapshot: Snapshot, nodeId: string, ignorePortId?: string): Set<string> {
  return new Set(
    snapshot.ports
      .filter((port) => port.nodeId === nodeId && port.listenAddr && port.id !== ignorePortId)
      .map((port) => extractPortNumber(port.listenAddr)),
  );
}

/** True when the entry port is already used by another listener on the destination machine. */
export function entryPortTaken(snapshot: Snapshot, draft: ConnectionDraft, ignorePortId?: string): boolean {
  const entry = splitHostPort(entryAddrOf(draft));
  return Boolean(entry) && listeningPorts(snapshot, draft.toNodeId, ignorePortId).has(entry?.port ?? "");
}

/** Returns an i18n key describing why the draft cannot be saved, or "". */
export function draftProblem(draft: ConnectionDraft): TranslationKey | "" {
  if (!draft.fromNodeId || !draft.toNodeId) {
    return "connection.problemMachine";
  }
  if (draft.mode === "proxy" && draft.fromNodeId === draft.toNodeId) {
    return "connection.problemProxySelf";
  }
  const service = splitHostPort(serviceAddrOf(draft));
  if (draft.mode === "forward" && !service) {
    return "connection.problemServiceAddr";
  }
  const entry = splitHostPort(entryAddrOf(draft));
  if (!entry) {
    return "connection.problemEntryAddr";
  }
  if (
    service &&
    draft.fromNodeId === draft.toNodeId &&
    service.port === entry.port &&
    isLoopbackAddr(serviceAddrOf(draft)) &&
    (isLoopbackAddr(entryAddrOf(draft)) || isWildcardHost(entry.host))
  ) {
    return "connection.problemLoop";
  }
  return "";
}

export function listenerKindFor(draft: ConnectionDraft): PortKind {
  if (draft.mode === "proxy") {
    return "local_proxy";
  }
  return isLoopbackAddr(entryAddrOf(draft)) ? "local_forward" : "public_listener";
}

/** Listener port on the destination machine (wire source). */
export function listenerPortBody(draft: ConnectionDraft, name: string): Partial<Port> {
  const kind = listenerKindFor(draft);
  return {
    nodeId: draft.toNodeId,
    kind,
    deck: kind === "public_listener" ? "external" : "internal",
    name,
    protocol: draft.mode === "proxy" ? "mixed" : "tcp",
    listenAddr: entryAddrOf(draft),
    targetAddr: "",
  };
}

/** Service port on the origin machine (wire target, forward mode). */
export function servicePortBody(draft: ConnectionDraft, name: string): Partial<Port> {
  return {
    nodeId: draft.fromNodeId,
    kind: "local_service",
    deck: "internal",
    name,
    protocol: "tcp",
    targetAddr: serviceAddrOf(draft),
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
  const used = listeningPorts(snapshot, nodeId);
  let candidate = start;
  while (used.has(String(candidate)) && candidate < 65535) {
    candidate += 1;
  }
  return candidate;
}

/** Entry address that mirrors the service port unless it is taken on the destination machine. */
export function suggestedEntryAddr(snapshot: Snapshot, draft: ConnectionDraft): string {
  const host = splitHostPort(entryAddrOf(draft))?.host ?? defaultEntryHost(draft.mode);
  if (!draft.toNodeId) {
    return draft.toAddr;
  }
  const servicePort = Number(splitHostPort(serviceAddrOf(draft))?.port);
  const start = draft.mode === "proxy" ? DEFAULT_PROXY_PORT : servicePort || DEFAULT_SERVICE_PORT;
  return joinHostPort(host, nextFreeListenPort(snapshot, draft.toNodeId, start));
}

export function defaultConnectionDraft(
  snapshot: Snapshot,
  fromNodeId: string,
  toNodeId: string,
): ConnectionDraft {
  const draft: ConnectionDraft = {
    mode: "forward",
    fromNodeId,
    fromAddr: joinHostPort(LOOPBACK, DEFAULT_SERVICE_PORT),
    toNodeId,
    toAddr: joinHostPort(WILDCARD, DEFAULT_SERVICE_PORT),
  };
  return { ...draft, toAddr: suggestedEntryAddr(snapshot, draft) };
}
