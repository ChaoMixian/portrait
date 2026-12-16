import { apiFetch, apiURL, isMobileApp, mobilePlatform } from "./mobile";
import type {
  AppsResponse,
  AuthStatus,
  Connection,
  DesktopInfo,
  DesktopPrefs,
  FileListing,
  LaunchResponse,
  ListenerSettings,
  LoginResponse,
  NetworkTokenResponse,
  Node,
  NodePosition,
  RenameNetworkResponse,
  ScreenPermissions,
  Snapshot,
  TUNState,
  WindowsResponse,
} from "./types";

export class ApiError extends Error {
  status: number;
  code?: string;

  constructor(status: number, message: string, code?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

let unauthorizedHandler: (() => void) | null = null;

export function setUnauthorizedHandler(handler: (() => void) | null): void {
  unauthorizedHandler = handler;
}

export async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers);
  if (init.body !== undefined && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  const response = await apiFetch(path, {
    credentials: "same-origin",
    ...init,
    headers,
  });
  if (response.status === 401) {
    if (!path.startsWith("/api/auth/login")) {
      unauthorizedHandler?.();
    }
    throw new ApiError(401, "Unauthorized");
  }
  const text = await response.text();
  let payload: unknown = null;
  if (text) {
    try {
      payload = JSON.parse(text);
    } catch {
      payload = text;
    }
  }
  if (!response.ok) {
    const body = typeof payload === "object" && payload !== null ? (payload as { error?: unknown; code?: unknown }) : null;
    const message =
      typeof body?.error === "string" ? body.error : `Request failed (${response.status})`;
    throw new ApiError(response.status, message, typeof body?.code === "string" ? body.code : undefined);
  }
  return payload as T;
}

function post<T>(path: string, body: unknown): Promise<T> {
  return request<T>(path, { method: "POST", body: JSON.stringify(body) });
}

function put<T>(path: string, body: unknown): Promise<T> {
  return request<T>(path, { method: "PUT", body: JSON.stringify(body) });
}

export const api = {
  authStatus: () => request<AuthStatus>("/api/auth/status"),
  login: (password: string) => post<LoginResponse>("/api/auth/login", { password }),
  logout: () => post<{ ok: boolean }>("/api/auth/logout", {}),
  changePassword: (currentPassword: string, newPassword: string) =>
    post<LoginResponse>("/api/auth/password", { currentPassword, newPassword }),
  renameNetwork: (name: string) => put<RenameNetworkResponse>("/api/network", { name }),
  updateMeshCIDR: (meshCidr: string) =>
    put<{ meshCidr: string }>("/api/network/mesh-cidr", { meshCidr }),
  updateListeners: (listeners: { uiAddr: string; meshAddr: string; advertise: string[] }) =>
    put<ListenerSettings>("/api/local/listeners", listeners),
  updateExcludedRanges: (ranges: string[]) =>
    put<{ excludedRanges: string[] }>("/api/network/excluded-ranges", { ranges }),
  joinNetwork: (token: string) =>
    post<{ ok: boolean; alreadyMember: boolean }>("/api/network/join", { token }),
  tunState: () => request<TUNState>("/api/tun"),
  setTUNEnabled: (enabled: boolean) => put<TUNState>("/api/tun", { enabled }),
  desktopInfo: async (): Promise<DesktopInfo | null> => {
    try {
      if (isMobileApp) return { desktop: true, platform: mobilePlatform!, titlebarInset: false, canElevateTun: false, canUninstallTunHelper: false, autostartSupported: false, autostartEnabled: false };
      const response = await apiFetch("/_desktop/info", { credentials: "same-origin" });
      if (!response.ok) {
        return null;
      }
      const data = (await response.json()) as Partial<DesktopInfo>;
      return data && data.desktop ? (data as DesktopInfo) : null;
    } catch {
      return null;
    }
  },
  setDesktopLocale: (locale: string) => put<{ ok: boolean }>("/_desktop/locale", { locale }),
  desktopPrefs: () => request<DesktopPrefs>("/_desktop/prefs"),
  setDesktopPrefs: (prefs: DesktopPrefs) => put<DesktopPrefs>("/_desktop/prefs", prefs),
  setDesktopAutostart: (enabled: boolean) =>
    put<{ autostartEnabled: boolean; autostartStrategy?: string }>("/_desktop/autostart", { enabled }),
  elevateDesktopTUN: () =>
    post<{ ok: boolean; relaunched: boolean }>("/_desktop/elevate-tun", {}),
  uninstallDesktopTUNHelper: () =>
    post<{ ok: boolean }>("/_desktop/uninstall-tun-helper", {}),
  topology: () => request<Snapshot>("/api/topology"),
  updateNode: (id: string, node: Partial<Node>) => put<Node>(`/api/nodes/${encodeURIComponent(id)}`, node),
  updateNodePositions: (positions: Record<string, NodePosition>) =>
    put<{ nodes: Node[] }>("/api/nodes/positions", { positions }),
  deleteNode: (id: string) => request<{ ok: boolean }>(`/api/nodes/${encodeURIComponent(id)}`, { method: "DELETE" }),
  createConnection: (conn: Omit<Connection, "id">) => post<Connection>("/api/connections", conn),
  updateConnection: (conn: Connection) =>
    put<Connection>(`/api/connections/${encodeURIComponent(conn.id)}`, conn),
  deleteConnection: (id: string) =>
    request<{ ok: boolean }>(`/api/connections/${encodeURIComponent(id)}`, { method: "DELETE" }),
  networkToken: (advertise: string) =>
    request<NetworkTokenResponse>(
      `/api/network/token${advertise ? `?advertise=${encodeURIComponent(advertise)}` : ""}`,
    ),
  listFiles: (nodeId: string, path: string) =>
    request<FileListing>(`/api/nodes/${encodeURIComponent(nodeId)}/files?path=${encodeURIComponent(path)}`),
  fileOp: (nodeId: string, op: "mkdir" | "rename" | "delete", path: string, to?: string) =>
    post<{ path?: string }>(`/api/nodes/${encodeURIComponent(nodeId)}/files/op`, { op, path, to }),
  fileContentURL: (nodeId: string, path: string) =>
    apiURL(`/api/nodes/${encodeURIComponent(nodeId)}/files/content?path=${encodeURIComponent(path)}`),
  readFileText: async (nodeId: string, path: string): Promise<string> => {
    const response = await apiFetch(
      `/api/nodes/${encodeURIComponent(nodeId)}/files/content?path=${encodeURIComponent(path)}`,
      { credentials: "same-origin" },
    );
    if (!response.ok) {
      const text = await response.text();
      throw new ApiError(response.status, text || `Failed to read file (${response.status})`);
    }
    return response.text();
  },
  writeFileText: async (nodeId: string, path: string, content: string): Promise<void> => {
    const bytes = new TextEncoder().encode(content);
    const response = await apiFetch(
      `/api/nodes/${encodeURIComponent(nodeId)}/files/upload?path=${encodeURIComponent(path)}`,
      {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/octet-stream" },
        body: bytes,
      },
    );
    if (!response.ok) {
      const text = await response.text();
      throw new ApiError(response.status, text || `Failed to save file (${response.status})`);
    }
  },
  listScreenWindows: (nodeId: string) =>
    request<WindowsResponse>(`/api/nodes/${encodeURIComponent(nodeId)}/screen/windows`),
  listScreenApps: (nodeId: string) =>
    request<AppsResponse>(`/api/nodes/${encodeURIComponent(nodeId)}/screen/apps`),
  screenAppIconURL: (nodeId: string, app: { id?: string; path?: string; icon?: string }) => {
    const params = new URLSearchParams();
    if (app.id) params.set("id", app.id);
    if (app.path) params.set("path", app.path);
    if (app.icon) params.set("icon", app.icon);
    return apiURL(`/api/nodes/${encodeURIComponent(nodeId)}/screen/icon?${params.toString()}`);
  },
  launchScreenApp: (nodeId: string, app: { appId?: string; appPath?: string }) =>
    post<LaunchResponse>(`/api/nodes/${encodeURIComponent(nodeId)}/screen/launch`, app),
  getScreenPermissions: (nodeId: string) =>
    request<ScreenPermissions>(`/api/nodes/${encodeURIComponent(nodeId)}/screen/permissions`),
  requestScreenPermission: (nodeId: string, permission: "screen" | "accessibility") =>
    post<ScreenPermissions>(`/api/nodes/${encodeURIComponent(nodeId)}/screen/permissions/request`, {
      permission,
    }),
  refreshMesh: () => post<{ ok: boolean }>("/api/mesh/refresh", {}),
};

export function errorMessage(error: unknown): string {
  if (error instanceof Error) {
    return error.message;
  }
  return String(error);
}
