export interface NetworkConfig {
  networkName: string;
  /** Unset means DEFAULT_MESH_CIDR. */
  meshCidr?: string;
  /** Unset means DEFAULT_EXCLUDED_RANGES; an empty list disables the filter. */
  excludedRanges?: string[];
  updatedAt: number;
}

export const DEFAULT_MESH_CIDR = "100.64.0.0/10";
export const DEFAULT_EXCLUDED_RANGES = ["198.18.0.0/15"];

export interface RenameNetworkResponse {
  networkName: string;
}

export interface TUNState {
  enabled: boolean;
  active: boolean;
  device?: string;
  meshIp?: string;
  meshCidr?: string;
  error?: string;
  needsPrivilege?: boolean;
  hasPrivilege: boolean;
  helperSupported?: boolean;
  helperInstalled?: boolean;
  helperRunning?: boolean;
  runningAsRoot?: boolean;
  platform: string;
  elevationHint?: string;
  elevationCmd?: string;
  helperUninstallCmd?: string;
}

export interface DesktopInfo {
  desktop: boolean;
  platform: string;
  titlebarInset: boolean;
  canElevateTun?: boolean;
  canUninstallTunHelper?: boolean;
  autostartSupported: boolean;
  autostartEnabled: boolean;
  autostartStrategy?: string;
}

export interface Node {
  id: string;
  name: string;
  meshIp?: string;
  advertiseAddrs?: string[];
  autoAddrs?: string[];
  isNat: boolean;
  posX: number;
  posY: number;
  capabilities?: string[];
  shellDisabled?: boolean;
}

export interface NodePosition {
  x: number;
  y: number;
}

export type DeckType = "external" | "internal";

export type PortKind =
  | "public_listener"
  | "direct_exit"
  | "local_service"
  | "local_proxy"
  | "local_forward";

export interface Port {
  id: string;
  nodeId: string;
  deck: DeckType;
  kind: PortKind;
  name: string;
  protocol: string;
  listenAddr?: string;
  targetAddr?: string;
  managed?: boolean;
}

export interface RuleMatch {
  default?: boolean;
  domains?: string[];
  ips?: string[];
  ports?: string;
}

export interface Wire {
  id: string;
  name?: string;
  sourceNodeId: string;
  sourcePortId: string;
  targetNodeId: string;
  targetPortId: string;
  viaNodeIds?: string[];
  enabled: boolean;
  priority: number;
  rule?: RuleMatch;
}

export interface WireTraffic {
  uplinkBytes: number;
  downlinkBytes: number;
  uplinkRateBps: number;
  downlinkRateBps: number;
  lastError?: string;
  lastErrorUnix?: number;
}

export interface NodeTelemetry {
  nodeId: string;
  online: boolean;
  lastSeenUnix: number;
  peerRttMs?: Record<string, number>;
  peerPaths?: Record<string, { mode: MeshPathMode; relayNodeId?: string }>;
  transportRunning: boolean;
  transportError?: string;
  tunDevice?: string;
  tunError?: string;
  wireStats?: Record<string, WireTraffic>;
  meshUdpPort?: number;
  meshCandidates?: string[];
  natType?: MeshNATType;
  publicEndpoint?: string;
  portMapping?: string;
  services?: string[];
  shellLocked?: boolean;
  shellSessions?: ShellSession[];
}

export interface FileEntry {
  name: string;
  dir: boolean;
  link?: boolean;
  size: number;
  mode: string;
  modUnix: number;
}

export interface FileListing {
  path: string;
  parent?: string;
  home?: string;
  entries: FileEntry[];
}

export interface ShellSession {
  fromNodeId: string;
  startedUnix: number;
}

export type MeshNATType = "public" | "cone" | "symmetric" | "nat" | "unknown";
export type MeshPathMode = "direct" | "punching" | "relayed" | "connecting" | "offline";

export interface MeshSelfStatus {
  nodeId: string;
  natType: MeshNATType;
  publicEndpoint?: string;
  localEndpoint?: string;
  udpPort?: number;
  uplink?: string;
  portMapping?: string;
  stunReachable: boolean;
  updatedAt?: number;
}

export interface MeshPeerStatus {
  nodeId: string;
  mode: MeshPathMode;
  transport?: string;
  address?: string;
  relayNodeId?: string;
  rttMs?: number;
  lastSeenUnix?: number;
  directSinceUnix?: number;
  candidateCount?: number;
  natType?: MeshNATType;
  publicEndpoint?: string;
  error?: string;
}

export interface MeshStatus {
  self: MeshSelfStatus;
  peers?: Record<string, MeshPeerStatus>;
}

export interface Snapshot {
  config: NetworkConfig;
  nodes: Node[];
  ports: Port[];
  wires: Wire[];
  telemetry?: Record<string, NodeTelemetry>;
  mesh?: MeshStatus;
  selfId?: string;
}

export interface AuthStatus {
  authenticated: boolean;
  nodeId: string;
  nodeName: string;
  networkName: string;
}

export interface LoginResponse {
  ok: boolean;
  token: string;
}

export interface NetworkTokenResponse {
  token: string;
  joinCommand: string;
  seeds: string[];
}

export type NavPage = "topology" | "machines" | "connections" | "workspace" | "settings";

export type Selection =
  | { kind: "node"; id: string }
  | { kind: "port"; id: string }
  | { kind: "wire"; id: string }
  | null;

export interface WsMessage {
  type: "snapshot" | "topology" | "telemetry";
  snapshot?: Snapshot;
  telemetry?: Record<string, NodeTelemetry>;
  mesh?: MeshStatus;
}

export interface PortDraft {
  id?: string;
  nodeId: string;
  deck: DeckType;
  kind: PortKind;
  name: string;
  protocol: string;
  listenAddr: string;
  targetAddr: string;
}
