import type { TranslationKey, Translator } from "./i18n";
import { extractPortNumber } from "./lib";
import type { Connection, ConnectionMode, Snapshot } from "./types";

export const LOOPBACK = "127.0.0.1";
export const WILDCARD = "0.0.0.0";
export const DEFAULT_SERVICE_PORT = 8080;
export const DEFAULT_PROXY_PORT = 10808;

/**
 * Form state for a connection, in the direction the user dragged from the service end:
 *
 * - forward: the service at `fromAddr` on `fromNodeId` becomes reachable at
 *   `toAddr` on `toNodeId` (like frp: local service → remote port).
 * - proxy: the internet exit of `fromNodeId` becomes a proxy at `toAddr` on
 *   `toNodeId`.
 *
 * Addresses are raw user input; `connectionOf` normalizes them. `toNodeId`
 * is the connection's listen node and `fromNodeId` its target node.
 */
export interface ConnectionDraft {
  mode: ConnectionMode;
  meshTransport?: Connection["meshTransport"];
  fromNodeId: string;
  fromAddr: string;
  toNodeId: string;
  toAddr: string;
  name?: string;
  enabled?: boolean;
  /** Relay hops in dial order, from the listener (`toNodeId`) to `fromNodeId`. */
  viaNodeIds?: string[];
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

export function draftOf(conn: Connection): ConnectionDraft {
  return {
    mode: conn.mode,
    meshTransport: conn.meshTransport,
    fromNodeId: conn.targetNodeId,
    fromAddr: conn.targetAddr ?? "",
    toNodeId: conn.listenNodeId,
    toAddr: conn.listenAddr,
    name: conn.name ?? "",
    enabled: conn.enabled,
    viaNodeIds: conn.viaNodeIds ?? [],
  };
}

export function connectionOf(draft: ConnectionDraft): Omit<Connection, "id"> {
  return {
    name: draft.name?.trim() || undefined,
    mode: draft.mode,
    meshTransport: draft.meshTransport,
    listenNodeId: draft.toNodeId,
    listenAddr: entryAddrOf(draft),
    targetNodeId: draft.fromNodeId,
    targetAddr: draft.mode === "proxy" ? undefined : serviceAddrOf(draft),
    viaNodeIds: draft.viaNodeIds ?? [],
    enabled: draft.enabled ?? true,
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

/** Ports already listening on a machine, optionally ignoring one connection. */
export function listeningPorts(snapshot: Snapshot, nodeId: string, ignoreId?: string): Set<string> {
  return new Set(
    snapshot.connections
      .filter((conn) => conn.listenNodeId === nodeId && conn.id !== ignoreId)
      .map((conn) => extractPortNumber(conn.listenAddr)),
  );
}

/** True when the entry port is already used by another connection on the destination machine. */
export function entryPortTaken(snapshot: Snapshot, draft: ConnectionDraft, ignoreId?: string): boolean {
  const entry = splitHostPort(entryAddrOf(draft));
  return Boolean(entry) && listeningPorts(snapshot, draft.toNodeId, ignoreId).has(entry?.port ?? "");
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

/** Canvas label for the service end of a connection. */
export function targetTag(conn: Connection, t: Translator): string {
  if (conn.mode === "proxy") {
    return t("connection.exitTag");
  }
  const addr = conn.targetAddr ?? "";
  return isLoopbackAddr(addr) ? `:${extractPortNumber(addr)}` : addr;
}

/** Canvas label for the listening end of a connection. */
export function listenTag(conn: Connection): string {
  return `:${extractPortNumber(conn.listenAddr)}`;
}
