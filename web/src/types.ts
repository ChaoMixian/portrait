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
  helperVersion?: string;
  helperNeedsUpdate?: boolean;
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
  nativeWindows?: boolean;
  notch?: boolean;
  trayPanel?: boolean;
  quickShortcut?: string;
}

export interface DesktopPrefs {
  windowMode: "embedded" | "native";
  notchEvents: boolean;
  globalShortcut: boolean;
}

export type MeshTransport = "auto" | "tcp" | "udp";

export interface Node {
  meshTransport?: MeshTransport;
  peerTransports?: Record<string, MeshTransport>;
  id: string;
  name: string;
  version?: string;
  build?: string;
  commit?: string;
  buildTime?: string;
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

export type ConnectionMode = "forward" | "proxy";

/**
 * Carries traffic from a listener on `listenNodeId` to a service
 * (`targetAddr`, forward) or the internet exit (proxy) of `targetNodeId`.
 */
export interface Connection {
  meshTransport?: MeshTransport;
  id: string;
  name?: string;
  mode: ConnectionMode;
  listenNodeId: string;
  listenAddr: string;
  targetNodeId: string;
  targetAddr?: string;
  /** Relay hops in dial order, from the listen node to the target node. */
  viaNodeIds?: string[];
  enabled: boolean;
}

export interface ConnectionTraffic {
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
  peerPaths?: Record<string, { transport?: string; mode: MeshPathMode; relayNodeId?: string }>;
  transportRunning: boolean;
  transportError?: string;
  tunDevice?: string;
  tunError?: string;
  connectionStats?: Record<string, ConnectionTraffic>;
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

export interface DisplayInfo {
  id: string;
  name: string;
  x?: number;
  y?: number;
  width: number;
  height: number;
  refresh?: number;
  primary?: boolean;
}

export interface WindowInfo {
  id: string;
  title: string;
  app: string;
  bundleId?: string;
  pid?: number;
  x?: number;
  y?: number;
  width: number;
  height: number;
  onScreen?: boolean;
}

export interface AppInfo {
  id: string;
  name: string;
  path?: string;
  icon?: string;
}

export interface WindowsResponse {
  platform: string;
  displays: DisplayInfo[];
  windows: WindowInfo[];
}

export interface AppsResponse {
  platform: string;
  apps: AppInfo[];
}

export interface LaunchResponse {
  ok: boolean;
  app?: string;
  window?: WindowInfo;
  windows?: WindowInfo[];
}

export interface ScreenPermissions {
  platform: string;
  screenRecording: boolean;
  accessibility: boolean;
  canRequest?: boolean;
  screenHint?: string;
  inputHint?: string;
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

export interface ListenerSettings {
  uiAddr: string;
  meshAddr: string;
  advertise?: string[];
  uiActiveAddr?: string;
  meshActiveAddr?: string;
  restartRequired?: boolean;
}

export interface Snapshot {
  config: NetworkConfig;
  nodes: Node[];
  connections: Connection[];
  telemetry?: Record<string, NodeTelemetry>;
  mesh?: MeshStatus;
  listeners?: ListenerSettings;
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

export type NavPage = "topology" | "machines" | "connections" | "workspace" | "settings" | "plugins";

export type Selection =
  | { kind: "node"; id: string }
  | { kind: "connection"; id: string }
  | null;

export interface WsMessage {
  type: "snapshot" | "topology" | "telemetry";
  snapshot?: Snapshot;
  telemetry?: Record<string, NodeTelemetry>;
  mesh?: MeshStatus;
}
