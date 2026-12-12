import type { Translator } from "./i18n";
import type {
  DeckType,
  MeshNATType,
  MeshPathMode,
  MeshPeerStatus,
  Node,
  Port,
  PortKind,
  Snapshot,
  Wire,
  WireTraffic,
} from "./types";

export const PORT_KINDS: PortKind[] = [
  "public_listener",
  "direct_exit",
  "local_service",
  "local_proxy",
  "local_forward",
];

export const EXTERNAL_KINDS: PortKind[] = ["public_listener", "direct_exit"];
export const INTERNAL_KINDS: PortKind[] = ["local_proxy", "local_forward", "local_service"];

export function isInfrastructurePort(port: Port): boolean {
  return Boolean(port.managed && port.kind === "direct_exit");
}

export function portKindLabel(kind: PortKind, t: Translator): string {
  return t(`portKind.${kind}`);
}

export function deckLabel(deck: DeckType, t: Translator): string {
  return deck === "external" ? t("deck.external") : t("deck.internal");
}

export function defaultDeckForKind(kind: PortKind): DeckType {
  return EXTERNAL_KINDS.includes(kind) ? "external" : "internal";
}

export function isSourceKind(kind: PortKind): boolean {
  return kind === "public_listener" || kind === "local_proxy" || kind === "local_forward";
}

export function isTargetKind(kind: PortKind): boolean {
  return kind === "direct_exit" || kind === "local_service";
}

export function kindNeedsListen(kind: PortKind): boolean {
  return (
    kind === "public_listener" ||
    kind === "local_proxy" ||
    kind === "local_forward"
  );
}

export function kindNeedsTarget(kind: PortKind): boolean {
  return kind === "local_service";
}

export function parseList(value: string): string[] {
  return value
    .split(/[\n,]/)
    .map((item) => item.trim())
    .filter(Boolean);
}

export function splitLines(value: string): string[] {
  return value
    .split(/[\n,]/)
    .map((item) => item.trim())
    .filter(Boolean);
}

export function formatRate(bps: number): string {
  if (!Number.isFinite(bps) || bps <= 0) {
    return "0 B/s";
  }
  if (bps < 1024) {
    return `${Math.round(bps)} B/s`;
  }
  if (bps < 1024 * 1024) {
    return `${(bps / 1024).toFixed(1)} KB/s`;
  }
  if (bps < 1024 * 1024 * 1024) {
    return `${(bps / (1024 * 1024)).toFixed(1)} MB/s`;
  }
  return `${(bps / (1024 * 1024 * 1024)).toFixed(2)} GB/s`;
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return "0 B";
  }
  if (bytes < 1024) {
    return `${bytes} B`;
  }
  if (bytes < 1024 * 1024) {
    return `${(bytes / 1024).toFixed(1)} KB`;
  }
  if (bytes < 1024 * 1024 * 1024) {
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  }
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

export function wireTraffic(snapshot: Snapshot, wireId: string): WireTraffic {
  const total: WireTraffic = {
    uplinkBytes: 0,
    downlinkBytes: 0,
    uplinkRateBps: 0,
    downlinkRateBps: 0,
  };
  for (const telemetry of Object.values(snapshot.telemetry ?? {})) {
    const stats = telemetry.wireStats?.[wireId];
    if (!stats) {
      continue;
    }
    total.uplinkBytes += stats.uplinkBytes;
    total.downlinkBytes += stats.downlinkBytes;
    total.uplinkRateBps += stats.uplinkRateBps;
    total.downlinkRateBps += stats.downlinkRateBps;
    if (stats.lastError && (stats.lastErrorUnix ?? 0) >= (total.lastErrorUnix ?? 0)) {
      total.lastError = stats.lastError;
      total.lastErrorUnix = stats.lastErrorUnix;
    }
  }
  return total;
}

/** Turns a raw dial error into a short, actionable reason. */
export function wireErrorReason(raw: string | undefined, t: Translator): string {
  if (!raw) {
    return "";
  }
  const text = raw.toLowerCase();
  if (text.includes("address already in use") || text.includes("only one usage of each socket address")) {
    return t("connection.errInUse");
  }
  if (text.includes("connection refused")) {
    return t("connection.errRefused");
  }
  if (text.includes("no route") || text.includes("no recent network activity") || text.includes("timeout") || text.includes("deadline")) {
    return t("connection.errUnreachable");
  }
  if (text.includes("no such host")) {
    return t("connection.errDns");
  }
  return raw.replace(/^overlay: /, "");
}

export function wireTransportSummary(snapshot: Snapshot, wire: Wire, t: Translator): string {
  const source = snapshot.ports.find((port) => port.id === wire.sourcePortId);
  if (wire.sourceNodeId === wire.targetNodeId) {
    if (source?.kind === "local_proxy") {
      return t("topology.localSplit");
    }
    return t("topology.localDirect");
  }
  if (wire.viaNodeIds && wire.viaNodeIds.length > 0) {
    return t("topology.encryptedRelay");
  }
  return t("topology.encryptedTunnel");
}

export function wireProtocolSummary(snapshot: Snapshot, wire: Wire, t: Translator): string {
  if (wire.sourceNodeId === wire.targetNodeId) {
    return t("inspector.localOnly");
  }
  const nextHop = wire.viaNodeIds?.[0] ?? wire.targetNodeId;
  const transport = snapshot.mesh?.peers?.[nextHop]?.transport;
  if (transport === "relay") {
    return "QUIC (Relay)";
  }
  return "QUIC";
}

export function hasWireRule(wire: Wire): boolean {
  const rule = wire.rule;
  if (!rule) {
    return false;
  }
  return Boolean(rule.default || rule.domains?.length || rule.ips?.length || rule.ports?.trim());
}

export function ruleSummary(wire: Wire, t: Translator): string {
  if (wire.rule?.default) {
    return t("routes.defaultRule");
  }
  const count =
    (wire.rule?.domains?.length ?? 0) + (wire.rule?.ips?.length ?? 0) + (wire.rule?.ports?.trim() ? 1 : 0);
  if (count === 0) {
    return t("routes.allTraffic");
  }
  return count === 1 ? t("routes.ruleOne", { count }) : t("routes.rulesCount", { count });
}

export function hopSummary(count: number, t: Translator): string {
  return count === 1 ? t("topology.hopOne", { count }) : t("topology.hops", { count });
}

export function portAddress(port: Port): string {
  const parts: string[] = [];
  if (port.listenAddr) {
    parts.push(port.listenAddr);
  }
  if (port.targetAddr) {
    parts.push(port.targetAddr);
  }
  return parts.join(" → ");
}

export function extractPortNumber(addr?: string): string {
  if (!addr) {
    return "";
  }
  const trimmed = addr.trim();
  const lastColon = trimmed.lastIndexOf(":");
  if (lastColon === -1 || lastColon === trimmed.length - 1) {
    return "";
  }
  const port = trimmed.slice(lastColon + 1).replace(/\]$/, "");
  return /^\d+$/.test(port) ? port : "";
}

export function portDisplayName(port?: Port, t?: Translator): string {
  if (!port) {
    return "—";
  }
  if (port.managed && t) {
    switch (port.kind) {
      case "public_listener":
        return t("portKind.listenerShort");
      case "direct_exit":
        return t("portKind.exitShort");
      default:
        return portKindLabel(port.kind, t);
    }
  }
  const num = extractPortNumber(port.listenAddr || port.targetAddr);
  if (!num) {
    return port.name;
  }
  return port.name.replace(new RegExp(`\\s*:${num}$`), "").trim() || port.name;
}

export function nodePrimaryAddress(node: Node, t: Translator): string {
  if (node.meshIp) {
    return node.meshIp;
  }
  if (node.advertiseAddrs && node.advertiseAddrs.length > 0) {
    return node.advertiseAddrs[0];
  }
  if (node.autoAddrs && node.autoAddrs.length > 0) {
    return node.autoAddrs[0];
  }
  return node.isNat ? t("common.nat") : "—";
}

export function nodeNameById(snapshot: Snapshot, nodeId: string): string {
  return snapshot.nodes.find((node) => node.id === nodeId)?.name ?? nodeId.slice(0, 8);
}

export function meshPeer(snapshot: Snapshot, nodeId: string): MeshPeerStatus | undefined {
  return snapshot.mesh?.peers?.[nodeId];
}

export function meshPathLabel(mode: MeshPathMode | undefined, t: Translator): string {
  switch (mode) {
    case "direct":
      return t("common.direct");
    case "punching":
      return t("common.punching");
    case "relayed":
      return t("common.relayed");
    case "connecting":
      return t("common.connecting");
    default:
      return t("common.offline");
  }
}

export function peerLatency(
  snapshot: Snapshot,
  nodeId: string,
  peer?: MeshPeerStatus,
): number | undefined {
  if (peer?.rttMs && peer.rttMs > 0) {
    return peer.rttMs;
  }
  const samples = Object.values(snapshot.telemetry?.[nodeId]?.peerRttMs ?? {}).filter(
    (value) => Number.isFinite(value) && value > 0,
  );
  return samples.length > 0 ? Math.min(...samples) : undefined;
}

export interface PairLatency {
  rttMs?: number;
  mode?: MeshPathMode;
  relayNodeId?: string;
  /** True when only the reverse direction reported a sample. */
  mirrored?: boolean;
}

/**
 * Latency from `from` to `to`: the direct report if any, otherwise the reverse
 * report, and for relayed paths without a sample, the sum of both relay legs.
 */
export function pairLatency(snapshot: Snapshot, from: string, to: string): PairLatency {
  const cell = measuredLatency(snapshot, from, to);
  if (cell.rttMs || cell.mode !== "relayed" || !cell.relayNodeId) {
    if (!cell.rttMs && !cell.mode) {
      const back = measuredLatency(snapshot, to, from);
      if (back.rttMs || back.mode) {
        return { ...back, mirrored: true, rttMs: back.rttMs ?? relayEstimate(snapshot, to, from, back) };
      }
    }
    return cell;
  }
  return { ...cell, rttMs: relayEstimate(snapshot, from, to, cell) };
}

function relayEstimate(snapshot: Snapshot, from: string, to: string, cell: PairLatency): number | undefined {
  if (cell.mode !== "relayed" || !cell.relayNodeId) {
    return undefined;
  }
  const first = measuredLatency(snapshot, from, cell.relayNodeId).rttMs ?? measuredLatency(snapshot, cell.relayNodeId, from).rttMs;
  const second = measuredLatency(snapshot, cell.relayNodeId, to).rttMs ?? measuredLatency(snapshot, to, cell.relayNodeId).rttMs;
  return first && second ? first + second : undefined;
}

function measuredLatency(snapshot: Snapshot, from: string, to: string): PairLatency {
  const positive = (value: unknown): number | undefined =>
    typeof value === "number" && Number.isFinite(value) && value > 0 ? value : undefined;
  if (from === snapshot.selfId) {
    const peer = snapshot.mesh?.peers?.[to];
    if (peer && (positive(peer.rttMs) || peer.mode)) {
      return { rttMs: positive(peer.rttMs), mode: peer.mode, relayNodeId: peer.relayNodeId };
    }
  }
  // Reports from a node we no longer hear from are stale; ignore them.
  const fresh = (id: string) => id === snapshot.selfId || Boolean(snapshot.telemetry?.[id]?.online);
  const own = fresh(from) ? snapshot.telemetry?.[from] : undefined;
  const forward = positive(own?.peerRttMs?.[to]);
  const path = own?.peerPaths?.[to];
  if (forward || path) {
    return { rttMs: forward, mode: path?.mode ?? (forward ? "direct" : undefined), relayNodeId: path?.relayNodeId };
  }
  return {};
}

export function meshPathColor(
  mode: MeshPathMode | undefined,
): "success" | "warning" | "accent" | "default" | "danger" {
  switch (mode) {
    case "direct":
      return "success";
    case "punching":
      return "warning";
    case "relayed":
      return "accent";
    case "connecting":
      return "default";
    default:
      return "danger";
  }
}

export function natTypeLabel(type: MeshNATType | undefined, t: Translator): string {
  switch (type) {
    case "public":
      return t("common.natPublic");
    case "cone":
      return t("common.natCone");
    case "symmetric":
      return t("common.natSymmetric");
    case "nat":
      return t("common.natBehind");
    default:
      return t("common.natUnknown");
  }
}

export function portMappingLabel(mapping: string | undefined, t: Translator): string {
  switch ((mapping ?? "").toLowerCase()) {
    case "upnp":
      return t("inspector.mappingUpnp");
    case "nat-pmp":
    case "natpmp":
      return t("inspector.mappingNatpmp");
    case "pcp":
      return t("inspector.mappingPcp");
    default:
      return t("inspector.mappingNone");
  }
}

export function portById(snapshot: Snapshot, portId: string): Port | undefined {
  return snapshot.ports.find((port) => port.id === portId);
}

export function portShortDisplay(port?: Port, t?: Translator): string {
  if (!port) {
    return "—";
  }
  const num = extractPortNumber(port.listenAddr || port.targetAddr);
  if (port.kind === "direct_exit") {
    return portDisplayName(port, t);
  }
  if (num) {
    return `${portDisplayName(port, t)} :${num}`;
  }
  return portDisplayName(port, t) || port.id;
}

export function portCableTag(port?: Port, t?: Translator): string {
  if (!port) {
    return "";
  }
  if (port.kind === "direct_exit") {
    return t ? t("portKind.exitShort") : "exit";
  }
  const num = extractPortNumber(port.listenAddr || port.targetAddr);
  if (num) {
    return `:${num}`;
  }
  return portDisplayName(port, t);
}

export function shortId(id: string): string {
  return id.length > 8 ? id.slice(0, 8) : id;
}

export function formatRelativeTime(unixSec: number | undefined, t: Translator): string {
  if (!unixSec) {
    return t("time.never");
  }
  const diff = Math.max(0, Math.floor(Date.now() / 1000) - unixSec);
  if (diff < 10) {
    return t("time.justNow");
  }
  if (diff < 60) {
    return t("time.secondsAgo", { count: diff });
  }
  if (diff < 3600) {
    return t("time.minutesAgo", { count: Math.floor(diff / 60) });
  }
  return t("time.hoursAgo", { count: Math.floor(diff / 3600) });
}
