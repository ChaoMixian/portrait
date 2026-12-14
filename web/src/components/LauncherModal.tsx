import {
  AppWindow,
  FolderOpen,
  Loader2,
  Monitor,
  RefreshCw,
  Search,
  ShieldAlert,
  SquareTerminal,
  X,
} from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ApiError, api, errorMessage } from "../api";
import { deviceAccentColor } from "../fileKinds";
import { useI18n } from "../i18n";
import { filesAvailable, screenAvailable, terminalAvailable, useTerminals } from "../terminals";
import type { AppInfo, Node, ScreenPermissions, Snapshot, WindowInfo } from "../types";

const WINDOW_PREVIEW = 5;

interface DeviceDesktopCache {
  windows: WindowInfo[];
  apps: AppInfo[];
  loading: boolean;
  unsupported?: boolean;
  permissions?: ScreenPermissions;
}

type UnifiedAppItem =
  | { key: string; kind: "terminal" | "files" | "desktop"; node: Node; name: string }
  | { key: string; kind: "remoteApp"; node: Node; name: string; app: AppInfo };

function AppIconThumb({
  src,
  name,
  size = "lg",
}: {
  src?: string;
  name: string;
  size?: "sm" | "lg";
}) {
  const [failed, setFailed] = useState(false);
  const letter = (name.trim()[0] || "?").toUpperCase();
  if (!src || failed) {
    return (
      <span className={`launcher-fallback-icon launcher-fallback-${size}`}>
        {size === "sm" ? <AppWindow className="size-3.5" /> : letter}
      </span>
    );
  }
  return (
    <img
      alt=""
      className={`launcher-app-img launcher-app-img-${size}`}
      decoding="async"
      loading="lazy"
      src={src}
      onError={() => setFailed(true)}
    />
  );
}

export default function LauncherModal({
  open: isOpen,
  snapshot,
  initialNodeId,
  onClose,
}: {
  open: boolean;
  snapshot: Snapshot;
  initialNodeId?: string;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const { open: openWindow } = useTerminals();
  const [query, setQuery] = useState("");
  const [selectedNode, setSelectedNode] = useState<string>(initialNodeId || "all");
  const [cache, setCache] = useState<Record<string, DeviceDesktopCache>>({});
  const [launching, setLaunching] = useState<string>("");
  const [launchError, setLaunchError] = useState<string>("");
  const [showAllWindows, setShowAllWindows] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const snapshotRef = useRef(snapshot);
  snapshotRef.current = snapshot;
  const cacheRef = useRef(cache);
  cacheRef.current = cache;

  const nodes = useMemo(() => {
    return [...snapshot.nodes].sort((left, right) => {
      if (left.id === snapshot.selfId) return -1;
      if (right.id === snapshot.selfId) return 1;
      return left.name.localeCompare(right.name);
    });
  }, [snapshot.nodes, snapshot.selfId]);

  const targetNodes = useMemo(
    () => (selectedNode === "all" ? nodes : nodes.filter((n) => n.id === selectedNode)),
    [nodes, selectedNode],
  );

  const fetchNodes = useCallback((nodeFilter: string, force = false) => {
    const snap = snapshotRef.current;
    const list = nodeFilter === "all" ? snap.nodes : snap.nodes.filter((n) => n.id === nodeFilter);
    for (const node of list) {
      const online = node.id === snap.selfId || Boolean(snap.telemetry?.[node.id]?.online);
      if (!online) continue;
      const existing = cacheRef.current[node.id];
      // Skip re-probing legacy nodes unless user explicitly clicks refresh.
      if (!force && existing?.unsupported) continue;
      setCache((prev) => ({
        ...prev,
        [node.id]: {
          windows: prev[node.id]?.windows ?? [],
          apps: prev[node.id]?.apps ?? [],
          loading: true,
          unsupported: force ? false : prev[node.id]?.unsupported,
          permissions: prev[node.id]?.permissions,
        },
      }));
      void Promise.all([
        api.listScreenWindows(node.id).then(
          (res) => ({ ok: true as const, res }),
          (err: unknown) => ({ ok: false as const, err }),
        ),
        api.listScreenApps(node.id).then(
          (res) => ({ ok: true as const, res }),
          (err: unknown) => ({ ok: false as const, err }),
        ),
        api.getScreenPermissions(node.id).then(
          (res) => ({ ok: true as const, res }),
          () => ({ ok: false as const }),
        ),
      ]).then(([winOut, appOut, permOut]) => {
        const isUnsupported =
          (!appOut.ok && appOut.err instanceof ApiError && appOut.err.code === "unsupported") ||
          (!winOut.ok && winOut.err instanceof ApiError && winOut.err.code === "unsupported");
        setCache((prev) => ({
          ...prev,
          [node.id]: {
            windows: winOut.ok ? winOut.res.windows ?? [] : prev[node.id]?.windows ?? [],
            apps: appOut.ok ? appOut.res.apps ?? [] : prev[node.id]?.apps ?? [],
            loading: false,
            unsupported: isUnsupported,
            permissions: permOut.ok ? permOut.res : prev[node.id]?.permissions,
          },
        }));
      });
    }
  }, []);

  useEffect(() => {
    if (!isOpen) return;
    const nextNode = initialNodeId || "all";
    setQuery("");
    setLaunchError("");
    setShowAllWindows(false);
    setSelectedNode(nextNode);
    requestAnimationFrame(() => inputRef.current?.focus());
    fetchNodes(nextNode);
  }, [isOpen, initialNodeId, fetchNodes]);

  useEffect(() => {
    if (!isOpen) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    const onFocus = () => {
      // Re-check permissions & windows when user returns from System Settings.
      const needsRefresh = Object.values(cacheRef.current).some(
        (entry) => entry.permissions && !entry.permissions.screenRecording,
      );
      if (needsRefresh) fetchNodes(selectedNode, true);
    };
    window.addEventListener("keydown", onKey);
    window.addEventListener("focus", onFocus);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("focus", onFocus);
    };
  }, [isOpen, onClose, fetchNodes, selectedNode]);

  if (!isOpen) return null;

  const showDeviceBadge = selectedNode === "all" && nodes.length > 1;
  const q = query.trim().toLowerCase();
  const matches = (...parts: Array<string | undefined>) =>
    !q || parts.some((p) => p && p.toLowerCase().includes(q));

  const openWindows = targetNodes.flatMap((node) => {
    const list = cache[node.id]?.windows ?? [];
    const apps = cache[node.id]?.apps ?? [];
    return list
      .filter((win) => matches(node.name, win.app, win.title, win.bundleId))
      .map((win) => {
        const matchedApp = apps.find(
          (a) => a.name.toLowerCase() === win.app.toLowerCase(),
        );
        const iconURL =
          win.bundleId || matchedApp
            ? api.screenAppIconURL(node.id, {
                id: win.bundleId || matchedApp?.id,
                path: matchedApp?.path,
                icon: matchedApp?.icon,
              })
            : undefined;
        return { node, win, iconURL };
      });
  });

  const unifiedApps: UnifiedAppItem[] = [];
  for (const node of targetNodes) {
    if (terminalAvailable(snapshot, node.id) && matches(node.name, "terminal", "shell", "终端")) {
      unifiedApps.push({
        key: `${node.id}:terminal`,
        kind: "terminal",
        node,
        name: t("launcher.nativeTerminal"),
      });
    }
    if (filesAvailable(snapshot, node.id) && matches(node.name, "files", "finder", "文件", "编辑", "预览")) {
      unifiedApps.push({
        key: `${node.id}:files`,
        kind: "files",
        node,
        name: t("launcher.nativeFiles"),
      });
    }
    if (screenAvailable(snapshot, node.id) && matches(node.name, "desktop", "screen", "桌面")) {
      unifiedApps.push({
        key: `${node.id}:desktop`,
        kind: "desktop",
        node,
        name: t("launcher.desktop"),
      });
    }
  }
  for (const node of targetNodes) {
    const list = cache[node.id]?.apps ?? [];
    for (const app of list) {
      if (matches(node.name, app.name, app.id)) {
        unifiedApps.push({
          key: `${node.id}:app:${app.id}`,
          kind: "remoteApp",
          node,
          name: app.name,
          app,
        });
      }
    }
  }

  const anyLoading = targetNodes.some((node) => cache[node.id]?.loading);
  const unsupportedNodes = targetNodes.filter((node) => cache[node.id]?.unsupported);
  const missingScreenPermNodes = targetNodes.filter((node) => {
    const perms = cache[node.id]?.permissions;
    return perms && !perms.screenRecording;
  });

  const handleRequestScreenPerm = async (node: Node) => {
    try {
      const res = await api.requestScreenPermission(node.id, "screen");
      setCache((prev) => ({
        ...prev,
        [node.id]: {
          windows: prev[node.id]?.windows ?? [],
          apps: prev[node.id]?.apps ?? [],
          loading: false,
          permissions: res,
        },
      }));
      if (res.screenRecording) {
        fetchNodes(node.id, true);
      }
    } catch {
      // Ignore errors; user can grant via System Settings directly.
    }
  };

  const handleLaunchApp = async (node: Node, app: AppInfo) => {
    const key = `${node.id}:app:${app.id}`;
    setLaunching(key);
    setLaunchError("");
    const beforeIds = new Set((cacheRef.current[node.id]?.windows ?? []).map((w) => w.id));
    try {
      const res = await api.launchScreenApp(node.id, { appId: app.id, appPath: app.path });
      const wins = res.windows ?? [];
      setCache((prev) => ({
        ...prev,
        [node.id]: {
          windows: wins,
          apps: prev[node.id]?.apps ?? [],
          loading: false,
        },
      }));
      const appLower = (res.app || app.name).toLowerCase();
      const matched =
        res.window ??
        wins.find((w) => !beforeIds.has(w.id) && w.bundleId !== "io.portrait.mesh") ??
        wins.find((w) => {
          const wa = w.app.toLowerCase();
          const wt = w.title.toLowerCase();
          return (
            (wa && (wa.includes(appLower) || appLower.includes(wa))) ||
            (wt && wt.includes(appLower))
          );
        });
      if (matched) {
        projectWindow(node, matched, api.screenAppIconURL(node.id, { id: app.id, path: app.path, icon: app.icon }));
      } else {
        setLaunchError(t("launcher.noLaunchedWindow", { app: app.name }));
      }
    } catch (err) {
      setLaunchError(errorMessage(err));
    } finally {
      setLaunching("");
    }
  };

  const projectWindow = (node: Node, win: WindowInfo, iconURL?: string) => {
    openWindow(node.id, "screen", {
      windowId: win.id,
      windowTitle: win.title,
      windowApp: win.app,
      windowIcon: iconURL,
    });
    onClose();
  };

  const triggerAppItem = (item: UnifiedAppItem) => {
    if (item.kind === "remoteApp") {
      void handleLaunchApp(item.node, item.app);
      return;
    }
    openWindow(item.node.id, item.kind === "desktop" ? "screen" : item.kind);
    onClose();
  };

  const handleSearchKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (event.key !== "Enter") return;
    event.preventDefault();
    if (openWindows.length > 0 && q && unifiedApps.length === 0) {
      const first = openWindows[0];
      projectWindow(first.node, first.win, first.iconURL);
      return;
    }
    if (unifiedApps.length > 0) {
      triggerAppItem(unifiedApps[0]);
    }
  };

  return (
    <div className="launcher-backdrop" onClick={onClose}>
      <div className="launcher-panel" onClick={(event) => event.stopPropagation()}>
        <div className="launcher-search">
          <Search className="size-4 shrink-0 text-muted" />
          <input
            ref={inputRef}
            className="launcher-input"
            placeholder={t("launcher.searchPlaceholder")}
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            onKeyDown={handleSearchKeyDown}
          />
          <button
            aria-label={t("files.refresh")}
            className="term-btn"
            title={t("files.refresh")}
            type="button"
            onClick={() => fetchNodes(selectedNode, true)}
          >
            <RefreshCw className={`size-3.5 ${anyLoading ? "animate-spin" : ""}`} />
          </button>
          <button aria-label={t("common.close")} className="term-btn" type="button" onClick={onClose}>
            <X className="size-3.5" />
          </button>
        </div>

        <div className="launcher-devices">
          <button
            className={`launcher-device-tab ${selectedNode === "all" ? "launcher-device-tab-active" : ""}`}
            type="button"
            onClick={() => {
              setSelectedNode("all");
              fetchNodes("all");
            }}
          >
            {t("launcher.allDevices")}
          </button>
          {nodes.map((node) => {
            const accent = deviceAccentColor(node.id);
            const online =
              node.id === snapshot.selfId || Boolean(snapshot.telemetry?.[node.id]?.online);
            return (
              <button
                key={node.id}
                className={`launcher-device-tab ${selectedNode === node.id ? "launcher-device-tab-active" : ""}`}
                type="button"
                onClick={() => {
                  setSelectedNode(node.id);
                  fetchNodes(node.id);
                }}
              >
                <span
                  className="device-pill-dot"
                  style={{ background: online ? accent : "var(--muted)" }}
                />
                <span>{node.name}</span>
              </button>
            );
          })}
        </div>

        {launchError ? <div className="files-error">{launchError}</div> : null}

        <div className="launcher-body">
          {missingScreenPermNodes.length > 0 ? (
            <div className="launcher-perm-bar">
              <ShieldAlert className="size-4 shrink-0 text-warning" />
              <span className="min-w-0 flex-1 truncate text-xs text-foreground">
                {t("screen.permissionScreenTitle")}
                {missingScreenPermNodes.length === 1 ? ` · ${missingScreenPermNodes[0].name}` : ""}
              </span>
              {missingScreenPermNodes.map((node) => {
                const perms = cache[node.id]?.permissions;
                if (!perms?.canRequest) return null;
                return (
                  <button
                    key={node.id}
                    className="screen-perm-primary screen-perm-compact"
                    type="button"
                    onClick={() => void handleRequestScreenPerm(node)}
                  >
                    {missingScreenPermNodes.length > 1
                      ? `${t("screen.grantScreen")} (${node.name})`
                      : t("screen.grantScreen")}
                  </button>
                );
              })}
            </div>
          ) : null}

          <div className="launcher-section">
            <div className="launcher-section-title">
              <span>{t("launcher.sectionApps")}</span>
              <span>{unifiedApps.length}</span>
            </div>
            {unifiedApps.length > 0 ? (
              <div className="launcher-app-grid">
                {unifiedApps.slice(0, 80).map((item) => {
                  const accent = deviceAccentColor(item.node.id);
                  const busy = launching === item.key;
                  const iconURL =
                    item.kind === "remoteApp"
                      ? api.screenAppIconURL(item.node.id, {
                          id: item.app.id,
                          path: item.app.path,
                          icon: item.app.icon,
                        })
                      : undefined;
                  return (
                    <button
                      key={item.key}
                      className="launcher-app-tile"
                      disabled={Boolean(launching)}
                      title={showDeviceBadge ? `${item.name} · ${item.node.name}` : item.name}
                      type="button"
                      onClick={() => triggerAppItem(item)}
                    >
                      <span className="launcher-app-icon-wrap">
                        {busy ? (
                          <span className="launcher-native-icon">
                            <Loader2 className="size-5 animate-spin" />
                          </span>
                        ) : item.kind === "terminal" ? (
                          <span className="launcher-native-icon launcher-native-terminal">
                            <SquareTerminal className="size-5" />
                          </span>
                        ) : item.kind === "files" ? (
                          <span className="launcher-native-icon launcher-native-files">
                            <FolderOpen className="size-5" />
                          </span>
                        ) : item.kind === "desktop" ? (
                          <span className="launcher-native-icon launcher-native-desktop">
                            <Monitor className="size-5" />
                          </span>
                        ) : (
                          <AppIconThumb name={item.name} size="lg" src={iconURL} />
                        )}
                        {showDeviceBadge ? (
                          <span
                            className="launcher-tile-dot"
                            style={{ background: accent }}
                          />
                        ) : null}
                      </span>
                      <span className="launcher-app-label">{item.name}</span>
                    </button>
                  );
                })}
              </div>
            ) : (
              <div className="launcher-empty">{t("launcher.empty")}</div>
            )}

            {unsupportedNodes.length > 0 ? (
              <div className="launcher-notice">
                {unsupportedNodes.map((n) => t("launcher.needsUpdate", { node: n.name })).join(" · ")}
              </div>
            ) : null}
          </div>
          {openWindows.length > 0 ? (
            <div className="launcher-section">
              <div className="launcher-section-title">
                <span>{t("launcher.sectionWindows")}</span>
                {!q && openWindows.length > WINDOW_PREVIEW ? (
                  <button className="launcher-more" type="button" onClick={() => setShowAllWindows((v) => !v)}>
                    {showAllWindows ? t("launcher.showLess") : t("launcher.showAll", { count: openWindows.length })}
                  </button>
                ) : (
                  <span>{openWindows.length}</span>
                )}
              </div>
              <div className="launcher-list">
                {(showAllWindows || q ? openWindows : openWindows.slice(0, WINDOW_PREVIEW)).map(({ node, win, iconURL }) => {
                  const accent = deviceAccentColor(node.id);
                  return (
                    <button
                      key={`${node.id}:${win.id}`}
                      className="launcher-row"
                      type="button"
                      onClick={() => projectWindow(node, win, iconURL)}
                    >
                      <AppIconThumb name={win.app || win.title} size="sm" src={iconURL} />
                      <span className="min-w-0 flex-1 truncate text-left text-[13px]">
                        <span className="font-medium text-foreground">{win.app || win.title}</span>
                        {win.title && win.title !== win.app ? (
                          <span className="ml-1.5 text-xs text-muted">{win.title}</span>
                        ) : null}
                      </span>
                      {showDeviceBadge ? (
                        <span className="device-pill shrink-0">
                          <span className="device-pill-dot" style={{ background: accent }} />
                          {node.name}
                        </span>
                      ) : null}
                    </button>
                  );
                })}
              </div>
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
}
