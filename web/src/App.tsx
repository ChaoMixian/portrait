import { socketURL } from "./mobile";
import { Alert, Button, Card, Drawer, Spinner } from "@heroui/react";
import { X } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ApiError, api, errorMessage, setUnauthorizedHandler } from "./api";
import AppShell from "./components/AppShell";
import CreateConnectionModal from "./components/CreateConnectionModal";
import InspectorPanel, { type InspectorActions, useInspectorTitle } from "./components/InspectorPanel";
import JoinNodeModal from "./components/JoinNodeModal";
import LoginView from "./components/LoginView";
import OnboardingModal from "./components/OnboardingModal";
import ShortcutsDialog from "./components/ShortcutsDialog";
import TerminalLayer from "./components/TerminalLayer";
import TopologyCanvas from "./components/TopologyCanvas";
import { useI18n } from "./i18n";
import { type ConnectionDraft, connectionOf, draftOf, reverseDraft } from "./connections";
import { dispatchDesktopCommand, markDesktopShell, onDesktopCommand } from "./desktopEnv";
import { inNativeShell, isMacPlatform, shellInvoke } from "./desktopShell";
import { nodeNameById } from "./lib";
import { useShortcuts } from "./shortcuts";
import { useTerminals } from "./terminals";
import { useTheme } from "./theme";
import MachinesPage from "./pages/MachinesPage";
import ConnectionsPage from "./pages/ConnectionsPage";
import SettingsPage from "./pages/SettingsPage";
import WorkspacePage from "./pages/WorkspacePage";
import PluginsPage from "./pages/PluginsPage";
import { PluginProvider } from "./plugins";
import type {
  AuthStatus,
  Connection,
  DesktopInfo,
  NavPage,
  Node,
  NodePosition,
  Selection,
  Snapshot,
  TUNState,
  WsMessage,
} from "./types";

const ONBOARDING_DISMISSED_KEY = "portrait.onboarding.dismissed.v1";

type AuthState = "loading" | "authenticated" | "unauthenticated";
type WsStatus = "connecting" | "connected" | "disconnected";

function parsePageFromPath(pathname: string): NavPage {
  const clean = pathname.replace(/^\/+|\/+$/g, "");
  switch (clean) {
    case "plugins": return "plugins";
    case "machines":
      return "machines";
    case "connections":
      return "connections";
    case "settings":
      return "settings";
    case "workspace":
      return "workspace";
    default:
      return "topology";
  }
}

function InspectorDrawer({
  snapshot,
  selection,
  actions,
}: {
  snapshot: Snapshot;
  selection: Selection;
  actions: InspectorActions;
}) {
  const title = useInspectorTitle(snapshot, selection);
  const isOpen = Boolean(selection);

  return (
    <Drawer.Backdrop isOpen={isOpen} onOpenChange={(open) => !open && actions.close()}>
      <Drawer.Content placement="right">
        <Drawer.Dialog className="w-full max-w-[420px]">
          <Drawer.CloseTrigger />
          <Drawer.Header className="pb-3">
            <Drawer.Heading className="text-base font-semibold">{title}</Drawer.Heading>
          </Drawer.Header>
          <Drawer.Body className="flex flex-col pb-0 pt-2 [--inspector-bg:var(--overlay)] [--inspector-pad:3px]">
            <InspectorPanel
              embedded
              actions={actions}
              selection={selection}
              snapshot={snapshot}
            />
          </Drawer.Body>
        </Drawer.Dialog>
      </Drawer.Content>
    </Drawer.Backdrop>
  );
}

export default function App() {
  const { t, locale } = useI18n();
  const [auth, setAuth] = useState<AuthState>("loading");
  const [info, setInfo] = useState<AuthStatus | null>(null);
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [page, setPage] = useState<NavPage>(() => parsePageFromPath(window.location.pathname));
  const [selection, setSelection] = useState<Selection>(null);
  const [focusNodeId, setFocusNodeId] = useState<string | null>(null);
  const [wsStatus, setWsStatus] = useState<WsStatus>("disconnected");
  const [notice, setNotice] = useState("");
  const [actionError, setActionError] = useState("");

  const [joinOpen, setJoinOpen] = useState(false);
  const [guideOpen, setGuideOpen] = useState(false);
  const [shortcutsOpen, setShortcutsOpen] = useState(false);
  const terminals = useTerminals();
  const { cycleMode } = useTheme();
  const [desktop, setDesktop] = useState<DesktopInfo | null>(null);
  const [tun, setTun] = useState<TUNState | null>(null);
  const [tunPending, setTunPending] = useState(false);
  const [elevatePending, setElevatePending] = useState(false);
  const [uninstallHelperPending, setUninstallHelperPending] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const guideCheckedRef = useRef(false);
  const [createSeed, setCreateSeed] = useState<{ sourceNodeId: string; targetNodeId: string } | null>(null);
  const pendingPositionsRef = useRef<Record<string, NodePosition>>({});
  const pendingTimerRef = useRef(0);

  const clearPendingPositions = useCallback(() => {
    pendingPositionsRef.current = {};
    if (pendingTimerRef.current) {
      window.clearTimeout(pendingTimerRef.current);
      pendingTimerRef.current = 0;
    }
  }, []);

  const markPendingPositions = useCallback((positions: Record<string, NodePosition>) => {
    pendingPositionsRef.current = { ...pendingPositionsRef.current, ...positions };
    if (pendingTimerRef.current) {
      window.clearTimeout(pendingTimerRef.current);
    }
    pendingTimerRef.current = window.setTimeout(() => {
      pendingPositionsRef.current = {};
      pendingTimerRef.current = 0;
    }, 4000);
  }, []);

  const applyPendingPositions = useCallback(
    (incoming: Snapshot): Snapshot => {
      const pending = pendingPositionsRef.current;
      const ids = Object.keys(pending);
      if (ids.length === 0) {
        return incoming;
      }
      let matched = 0;
      const nodes = incoming.nodes.map((node) => {
        const position = pending[node.id];
        if (!position) {
          return node;
        }
        if (Math.abs(node.posX - position.x) < 0.01 && Math.abs(node.posY - position.y) < 0.01) {
          matched += 1;
          return node;
        }
        return { ...node, posX: position.x, posY: position.y };
      });
      if (matched === ids.length) {
        clearPendingPositions();
        return incoming;
      }
      return { ...incoming, nodes };
    },
    [clearPendingPositions],
  );

  useEffect(
    () => () => {
      if (pendingTimerRef.current) {
        window.clearTimeout(pendingTimerRef.current);
      }
    },
    [],
  );

  const navigate = useCallback((next: NavPage, keepSelection = false) => {
    setPage(next);
    const targetPath = `/${next}`;
    if (window.location.pathname !== targetPath) {
      window.history.pushState(null, "", targetPath);
    }
    if (!keepSelection) {
      setSelection(null);
    }
    if (next !== "topology") {
      setFocusNodeId(null);
    }
  }, []);

  useEffect(() => {
    const onPopState = () => {
      setPage(parsePageFromPath(window.location.pathname));
    };
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  const handleUnauthorized = useCallback(() => {
    setAuth("unauthenticated");
    setSnapshot(null);
    setSelection(null);
    setWsStatus("disconnected");
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(handleUnauthorized);
    return () => setUnauthorizedHandler(null);
  }, [handleUnauthorized]);

  const refreshTUN = useCallback(async () => {
    try {
      const state = await api.tunState();
      setTun(state);
    } catch {
      // ignore transient errors
    }
  }, []);

  useEffect(() => {
    if (auth !== "authenticated") {
      return;
    }
    let cancelled = false;
    void (async () => {
      const [deskInfo, tunInfo] = await Promise.all([
        api.desktopInfo(),
        api.tunState().catch(() => null),
      ]);
      if (cancelled) {
        return;
      }
      setDesktop(deskInfo);
      if (tunInfo) {
        setTun(tunInfo);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [auth]);

  useEffect(() => {
    if (desktop?.desktop) {
      void api.setDesktopLocale(locale).catch(() => undefined);
    }
  }, [desktop?.desktop, locale]);

  const desktopPlatform = desktop?.desktop ? desktop.platform : "";
  useEffect(() => (desktopPlatform ? markDesktopShell(desktopPlatform) : undefined), [desktopPlatform]);

  const helperErrorMessage = useCallback(
    (err: unknown) => {
      switch (err instanceof ApiError ? err.code : undefined) {
        case "auth_canceled":
          return t("settings.tunAuthCanceled");
        case "start_timeout":
          return t("settings.tunHelperStartTimeout");
        case "gui_unavailable":
          return t("settings.tunHelperGuiUnavailable");
        default:
          return errorMessage(err);
      }
    },
    [t],
  );

  useEffect(() => {
    if (auth !== "authenticated" || !snapshot) {
      return;
    }
    void refreshTUN();
  }, [
    auth,
    refreshTUN,
    snapshot?.config.meshCidr,
    snapshot?.selfId ? snapshot.telemetry?.[snapshot.selfId]?.tunDevice : "",
    snapshot?.selfId ? snapshot.telemetry?.[snapshot.selfId]?.tunError : "",
  ]);

  useEffect(() => {
    if (auth !== "authenticated" || !snapshot || guideCheckedRef.current) {
      return;
    }
    guideCheckedRef.current = true;
    const dismissed = window.localStorage.getItem(ONBOARDING_DISMISSED_KEY) === "true";
    if (!dismissed && snapshot.nodes.length <= 1) {
      setGuideOpen(true);
    }
  }, [auth, snapshot]);

  const toggleTUN = useCallback(
    async (enabled: boolean) => {
      setTunPending(true);
      setActionError("");
      try {
        const updated = await api.setTUNEnabled(enabled);
        setTun(updated);
        if (enabled && updated.active) {
          setNotice(t("settings.tunEnabledToast"));
        } else if (!enabled) {
          setNotice(t("settings.tunDisabledToast"));
        }
      } catch (err) {
        setActionError(errorMessage(err));
      } finally {
        setTunPending(false);
      }
    },
    [t],
  );

  const toggleAutostart = useCallback(async (enabled: boolean) => {
    const result = await api.setDesktopAutostart(enabled);
    setDesktop((prev) =>
      prev
        ? {
            ...prev,
            autostartEnabled: result.autostartEnabled,
            autostartStrategy: result.autostartStrategy ?? prev.autostartStrategy,
          }
        : prev,
    );
  }, []);

  const dismissOnboardingForever = useCallback(() => {
    window.localStorage.setItem(ONBOARDING_DISMISSED_KEY, "true");
  }, []);

  const elevateTUN = useCallback(async () => {
    setElevatePending(true);
    setActionError("");
    try {
      const res = await api.elevateDesktopTUN();
      if (!res.relaunched) {
        setNotice(t("settings.tunElevatedToast"));
        const nextDesktop = await api.desktopInfo();
        if (nextDesktop) {
          setDesktop(nextDesktop);
        }
        window.setTimeout(() => {
          void refreshTUN();
        }, 800);
      }
    } catch (err) {
      setActionError(helperErrorMessage(err));
    } finally {
      setElevatePending(false);
    }
  }, [helperErrorMessage, refreshTUN, t]);

  const uninstallTUNHelper = useCallback(async () => {
    setUninstallHelperPending(true);
    setActionError("");
    try {
      await api.uninstallDesktopTUNHelper();
      setNotice(t("settings.tunHelperUninstalledToast"));
      const nextDesktop = await api.desktopInfo();
      if (nextDesktop) {
        setDesktop(nextDesktop);
      }
      await refreshTUN();
    } catch (err) {
      setActionError(helperErrorMessage(err));
    } finally {
      setUninstallHelperPending(false);
    }
  }, [helperErrorMessage, refreshTUN, t]);

  const joinExistingNetwork = useCallback(
    async (token: string) => {
      const res = await api.joinNetwork(token);
      setNotice(res.alreadyMember ? t("join.joinExistingAlready") : t("join.joinExistingSuccess"));
      const next = await api.topology();
      setSnapshot(next);
      void refreshTUN();
    },
    [refreshTUN, t],
  );

  useEffect(() => {
    if (!notice) {
      return;
    }
    const timer = window.setTimeout(() => setNotice(""), 3600);
    return () => window.clearTimeout(timer);
  }, [notice]);

  useEffect(() => {
    if (!snapshot || !selection) {
      return;
    }
    const exists =
      selection.kind === "node"
        ? snapshot.nodes.some((node) => node.id === selection.id)
        : snapshot.connections.some((conn) => conn.id === selection.id);
    if (!exists) {
      setSelection(null);
    }
  }, [selection, snapshot]);

  const loadTopology = useCallback(async () => {
    const value = await api.topology();
    setSnapshot(applyPendingPositions(value));
  }, [applyPendingPositions]);

  useEffect(() => {
    let active = true;
    api
      .authStatus()
      .then((status) => {
        if (!active) {
          return;
        }
        setInfo(status);
        if (status.authenticated) {
          setAuth("authenticated");
          void loadTopology().catch((err: unknown) => {
            if (active) {
              setActionError(errorMessage(err));
            }
          });
        } else {
          setAuth("unauthenticated");
        }
      })
      .catch(() => {
        if (active) {
          setAuth("unauthenticated");
        }
      });
    return () => {
      active = false;
    };
  }, [loadTopology]);

  useEffect(() => {
    if (auth !== "authenticated") {
      return;
    }
    let stopped = false;
    let socket: WebSocket | null = null;
    let reconnectTimer = 0;

    const applyMessage = (raw: string) => {
      let message: WsMessage;
      try {
        message = JSON.parse(raw) as WsMessage;
      } catch {
        return;
      }
      if (message.type === "telemetry" && message.telemetry) {
        setSnapshot((current) =>
          current
            ? { ...current, telemetry: message.telemetry, mesh: message.mesh ?? current.mesh }
            : current,
        );
        return;
      }
      if (message.snapshot) {
        setSnapshot(applyPendingPositions(message.snapshot));
      }
    };

    const connect = () => {
      if (stopped) {
        return;
      }
      setWsStatus("connecting");
      socket = new WebSocket(socketURL("/ws/events"));
      socket.onopen = () => {
        if (!stopped) {
          setWsStatus("connected");
        }
      };
      socket.onmessage = (event) => {
        if (typeof event.data === "string") {
          applyMessage(event.data);
        }
      };
      socket.onerror = () => {
        if (!stopped) {
          setWsStatus("disconnected");
        }
      };
      socket.onclose = () => {
        if (stopped) {
          return;
        }
        setWsStatus("disconnected");
        api
          .authStatus()
          .then((status) => {
            if (!stopped && !status.authenticated) {
              handleUnauthorized();
            }
          })
          .catch(() => undefined);
        reconnectTimer = window.setTimeout(connect, 2000);
      };
    };

    connect();
    return () => {
      stopped = true;
      window.clearTimeout(reconnectTimer);
      socket?.close();
    };
  }, [applyPendingPositions, auth, handleUnauthorized]);

  const authenticated = async () => {
    setAuth("authenticated");
    setActionError("");
    try {
      const [status, topology] = await Promise.all([api.authStatus(), api.topology()]);
      setInfo(status);
      if (!status.authenticated) {
        handleUnauthorized();
        return;
      }
      setSnapshot(topology);
    } catch (err) {
      setActionError(errorMessage(err));
    }
  };

  const logout = useCallback(async () => {
    try {
      await api.logout();
    } finally {
      handleUnauthorized();
    }
  }, [handleUnauthorized]);

  const saveNode = useCallback(
    async (nodeId: string, patch: Partial<Node>, notice = t("machines.saved")) => {
      const updated = await api.updateNode(nodeId, patch);
      setSnapshot((current) =>
        current
          ? { ...current, nodes: current.nodes.map((node) => (node.id === nodeId ? updated : node)) }
          : current,
      );
      setNotice(notice);
    },
    [t],
  );

  const deleteNode = useCallback(
    async (nodeId: string) => {
      await api.deleteNode(nodeId);
      setSnapshot((current) =>
        current
          ? {
              ...current,
              nodes: current.nodes.filter((node) => node.id !== nodeId),
              connections: current.connections.filter(
                (conn) =>
                  conn.listenNodeId !== nodeId &&
                  conn.targetNodeId !== nodeId &&
                  !conn.viaNodeIds?.includes(nodeId),
              ),
            }
          : current,
      );
      setSelection(null);
      setNotice(t("machines.deleted"));
    },
    [t],
  );

  const storeConnection = useCallback((saved: Connection) => {
    setSnapshot((current) =>
      current
        ? {
            ...current,
            connections: current.connections.some((conn) => conn.id === saved.id)
              ? current.connections.map((conn) => (conn.id === saved.id ? saved : conn))
              : [...current.connections, saved],
          }
        : current,
    );
  }, []);

  const createConnection = useCallback(
    async (draft: ConnectionDraft) => {
      const created = await api.createConnection(connectionOf(draft));
      storeConnection(created);
      if (page === "topology") {
        setSelection({ kind: "connection", id: created.id });
      }
      setNotice(
        t("topology.connectionCreated", {
          source: snapshot ? nodeNameById(snapshot, draft.fromNodeId) : draft.fromNodeId,
          target: snapshot ? nodeNameById(snapshot, draft.toNodeId) : draft.toNodeId,
        }),
      );
    },
    [page, snapshot, storeConnection, t],
  );

  const saveConnection = useCallback(
    async (conn: Connection, notice = t("routes.saved")) => {
      storeConnection(await api.updateConnection(conn));
      setNotice(notice);
    },
    [storeConnection, t],
  );

  const reverseConnection = useCallback(
    async (conn: Connection) => {
      const draft = reverseDraft(draftOf(conn));
      await saveConnection(
        { ...connectionOf(draft), id: conn.id },
        t("connection.reversed", {
          from: snapshot ? nodeNameById(snapshot, draft.fromNodeId) : draft.fromNodeId,
          to: snapshot ? nodeNameById(snapshot, draft.toNodeId) : draft.toNodeId,
        }),
      );
    },
    [saveConnection, snapshot, t],
  );

  const deleteConnection = useCallback(
    async (id: string) => {
      await api.deleteConnection(id);
      setSnapshot((current) =>
        current ? { ...current, connections: current.connections.filter((conn) => conn.id !== id) } : current,
      );
      setSelection(null);
      setNotice(t("routes.deleted"));
    },
    [t],
  );

  const reportErrors = useCallback(async (action: Promise<void>) => {
    try {
      await action;
    } catch (err) {
      setActionError(errorMessage(err));
    }
  }, []);

  const openCreateConnection = useCallback((seed: { sourceNodeId: string; targetNodeId: string } | null) => {
    setCreateSeed(seed);
    setCreateOpen(true);
  }, []);

  const moveNode = useCallback(async (nodeId: string, x: number, y: number) => {
    markPendingPositions({ [nodeId]: { x, y } });
    setSnapshot((current) =>
      current
        ? {
            ...current,
            nodes: current.nodes.map((node) =>
              node.id === nodeId ? { ...node, posX: x, posY: y } : node,
            ),
          }
        : current,
    );
    try {
      await api.updateNode(nodeId, { posX: x, posY: y });
    } catch (err) {
      clearPendingPositions();
      setActionError(errorMessage(err));
    }
  }, [clearPendingPositions, markPendingPositions]);

  const batchMoveNodes = useCallback(async (positions: Record<string, NodePosition>) => {
    markPendingPositions(positions);
    setSnapshot((current) =>
      current
        ? {
            ...current,
            nodes: current.nodes.map((node) => {
              const next = positions[node.id];
              return next ? { ...node, posX: next.x, posY: next.y } : node;
            }),
          }
        : current,
    );
    try {
      await api.updateNodePositions(positions);
    } catch (err) {
      clearPendingPositions();
      setActionError(errorMessage(err));
      void loadTopology().catch(() => undefined);
    }
  }, [clearPendingPositions, loadTopology, markPendingPositions]);

  const closeInspector = useCallback(() => {
    setSelection(null);
  }, []);

  const locateInTopology = useCallback(
    (targetSelection: Selection, nodeId: string) => {
      setSelection(targetSelection);
      setFocusNodeId(nodeId);
      navigate("topology", true);
    },
    [navigate],
  );

  const { open: openDeskWindow, toggleLauncher, openLauncher } = terminals;
  useEffect(
    () =>
      onDesktopCommand((command) => {
        switch (command.type) {
          case "navigate":
            navigate(command.page);
            break;
          case "open-join":
            setJoinOpen(true);
            break;
          case "open-guide":
            setGuideOpen(true);
            break;
          case "open-connection":
            openCreateConnection(null);
            break;
          case "launcher":
            openLauncher();
            break;
          case "shortcuts":
            setShortcutsOpen(true);
            break;
          case "focus-node":
            locateInTopology({ kind: "node", id: command.nodeId }, command.nodeId);
            break;
          case "open-window": {
            const { kind, nodeId, title: _title, ...options } = command.spec;
            navigate("workspace");
            openDeskWindow(nodeId, kind, options);
            break;
          }
        }
      }),
    [locateInTopology, navigate, openCreateConnection, openDeskWindow, openLauncher],
  );

  const closeTopWindow = () => {
    const top = terminals.windows.filter((item) => !item.minimized).sort((a, b) => b.z - a.z)[0];
    if (top) {
      terminals.close(top.id);
      return true;
    }
    // macOS hides through the native "Close Window" menu item.
    if (!inNativeShell || isMacPlatform) return false;
    shellInvoke("portrait:window:close");
    return true;
  };

  useShortcuts(
    {
      "nav.topology": () => navigate("topology"),
      "nav.machines": () => navigate("machines"),
      "nav.connections": () => navigate("connections"),
      "nav.workspace": () => navigate("workspace"),
      "nav.plugins": () => navigate("plugins"),
      "nav.settings": () => navigate("settings"),
      launcher: toggleLauncher,
      addMachine: () => setJoinOpen(true),
      newConnection: () => openCreateConnection(null),
      theme: cycleMode,
      sidebar: () => dispatchDesktopCommand({ type: "toggle-sidebar" }),
      closeWindow: closeTopWindow,
      shortcuts: () => setShortcutsOpen((open) => !open),
    },
    auth === "authenticated" && Boolean(snapshot),
  );

  const inspectorActions = useMemo<InspectorActions>(
    () => ({
      saveNode,
      deleteNode,
      saveConnection,
      reverseConnection,
      deleteConnection,
      close: closeInspector,
    }),
    [closeInspector, deleteConnection, deleteNode, reverseConnection, saveConnection, saveNode],
  );

  if (auth === "loading") {
    return (
      <main className="flex min-h-screen items-center justify-center bg-background p-6">
        <div className="flex items-center gap-3 text-sm text-muted">
          <Spinner size="sm" />
          <span>{t("common.loading")}</span>
        </div>
      </main>
    );
  }

  if (auth === "unauthenticated") {
    return <LoginView networkName={info?.networkName} onAuthenticated={() => void authenticated()} />;
  }

  if (!snapshot) {
    return (
      <main className="flex min-h-screen items-center justify-center bg-background p-6">
        <Card className="w-full max-w-sm rounded-[16px]">
          <Card.Content className="flex flex-col items-center gap-4 py-6">
            {actionError ? (
              <Alert status="danger">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>{actionError}</Alert.Title>
                </Alert.Content>
              </Alert>
            ) : (
              <div className="flex items-center gap-3 text-sm text-muted">
                <Spinner size="sm" />
                <span>{t("common.loading")}</span>
              </div>
            )}
            <Button
              size="sm"
              variant="secondary"
              onPress={() => {
                setActionError("");
                void loadTopology().catch((err: unknown) => setActionError(errorMessage(err)));
              }}
            >
              {t("common.retry")}
            </Button>
          </Card.Content>
        </Card>
      </main>
    );
  }

  const inspectorActive = Boolean(selection);

  return (
    <PluginProvider key={snapshot.selfId}>
    <div
      className="app-shell relative flex h-dvh gap-3 overflow-hidden bg-[var(--shell)] p-3 text-foreground"
    >
      <AppShell
        isDesktop={Boolean(desktop?.desktop)}
        titlebarInset={Boolean(desktop?.titlebarInset)}
        page={page}
        snapshot={snapshot}
        wsStatus={wsStatus}
        onLogout={logout}
        onNavigate={(next) => navigate(next)}
        onOpenGuide={() => setGuideOpen(true)}
        onOpenJoin={() => setJoinOpen(true)}
      />

      <div className="app-workspace flex min-w-0 flex-1 flex-col overflow-hidden rounded-[16px] bg-background">
        {page === "topology" ? (
          <div className="flex min-h-0 flex-1 overflow-hidden">
            <main className="min-w-0 flex-1">
              <TopologyCanvas
                focusNodeId={focusNodeId}
                inspectorOpen={inspectorActive}
                selection={selection}
                snapshot={snapshot}
                onBatchMoveNodes={batchMoveNodes}
                onConnectNodes={(sourceNodeId, targetNodeId) => openCreateConnection({ sourceNodeId, targetNodeId })}
                onMoveNode={moveNode}
                onReverseConnection={(conn) => reportErrors(reverseConnection(conn))}
                onOpenCreateConnection={() => openCreateConnection(null)}
                onAddMachine={() => setJoinOpen(true)}
                onSelect={(next) => {
                  setSelection(next);
                }}
              />
            </main>
            {inspectorActive ? (
              <aside className="topology-inspector w-[380px] shrink-0 overflow-hidden p-3">
                <InspectorPanel
                  actions={inspectorActions}
                  selection={selection}
                  snapshot={snapshot}
                />
              </aside>
            ) : null}
          </div>
        ) : (
          <main className="app-page-scroll min-h-0 flex-1 overflow-y-auto">
            {page === "machines" ? (
              <MachinesPage
                snapshot={snapshot}
                onAddMachine={() => setJoinOpen(true)}
                onDeleteNode={async (nodeId) => {
                  try {
                    await deleteNode(nodeId);
                  } catch (err) {
                    setActionError(errorMessage(err));
                  }
                }}
                onEditNode={(nodeId) => {
                  setSelection({ kind: "node", id: nodeId });
                }}
                onLocateNode={(nodeId) => locateInTopology({ kind: "node", id: nodeId }, nodeId)}
              />
            ) : null}

            {page === "connections" ? (
              <ConnectionsPage
                snapshot={snapshot}
                onDelete={(id) => reportErrors(deleteConnection(id))}
                onEdit={(id) => setSelection({ kind: "connection", id })}
                onLocate={(conn) => locateInTopology({ kind: "connection", id: conn.id }, conn.listenNodeId)}
                onNew={() => openCreateConnection(null)}
                onToggle={(conn, enabled) => reportErrors(saveConnection({ ...conn, enabled }))}
              />
            ) : null}

            {page === "settings" ? (
              <SettingsPage
                desktop={desktop}
                elevatePending={elevatePending}
                snapshot={snapshot}
                tun={tun}
                tunPending={tunPending}
                uninstallHelperPending={uninstallHelperPending}
                onElevateTUN={elevateTUN}
                onUninstallTUNHelper={uninstallTUNHelper}
                onJoinNetwork={joinExistingNetwork}
                onNotify={setNotice}
                onOpenGuide={() => setGuideOpen(true)}
                onSaveNodeName={(nodeId, name) =>
                  saveNode(nodeId, { name }, t("settings.nodeNameUpdated"))
                }
                onToggleAutostart={toggleAutostart}
                onToggleTUN={toggleTUN}
              />
            ) : null}

            {page === "workspace" ? <WorkspacePage snapshot={snapshot} /> : null}
            {page === "plugins" ? <PluginsPage snapshot={snapshot} onError={setActionError} onNotify={setNotice} /> : null}

            <InspectorDrawer
              actions={inspectorActions}
              selection={selection}
              snapshot={snapshot}
            />
          </main>
        )}

        <JoinNodeModal isOpen={joinOpen} onOpenChange={setJoinOpen} snapshot={snapshot} />

        <OnboardingModal
          desktop={desktop}
          elevatePending={elevatePending}
          isOpen={guideOpen}
          snapshot={snapshot}
          tun={tun}
          tunPending={tunPending}
          onDismissForever={dismissOnboardingForever}
          onElevateTUN={elevateTUN}
          onJoinNetwork={joinExistingNetwork}
          onNavigate={(next) => navigate(next)}
          onOpenChange={setGuideOpen}
          onOpenJoin={() => setJoinOpen(true)}
          onToggleTUN={toggleTUN}
        />

        <TerminalLayer desktop={page === "workspace"} snapshot={snapshot} />

        <CreateConnectionModal
          isOpen={createOpen}
          seed={createSeed}
          onCreateConnection={createConnection}
          snapshot={snapshot}
          onOpenChange={setCreateOpen}
        />

        <ShortcutsDialog
          isOpen={shortcutsOpen}
          quickShortcut={desktop?.quickShortcut}
          onOpenChange={setShortcutsOpen}
        />

        {notice || actionError ? (
          <div className="pointer-events-none fixed bottom-4 right-4 z-50 flex w-full max-w-sm flex-col gap-2 px-4 sm:px-0">
            {notice ? (
              <Alert className="pointer-events-auto" status="success">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>{notice}</Alert.Title>
                </Alert.Content>
                <Button
                  isIconOnly
                  aria-label={t("common.close")}
                  size="sm"
                  variant="ghost"
                  onPress={() => setNotice("")}
                >
                  <X className="size-4" />
                </Button>
              </Alert>
            ) : null}
            {actionError ? (
              <Alert className="pointer-events-auto" status="danger">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>{actionError}</Alert.Title>
                </Alert.Content>
                <Button
                  isIconOnly
                  aria-label={t("common.close")}
                  size="sm"
                  variant="ghost"
                  onPress={() => setActionError("")}
                >
                  <X className="size-4" />
                </Button>
              </Alert>
            ) : null}
          </div>
        ) : null}
      </div>
    </div>
    </PluginProvider>
  );
}
