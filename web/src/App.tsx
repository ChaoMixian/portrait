import { Alert, Button, Card, Drawer, Spinner } from "@heroui/react";
import { X } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api, errorMessage, setUnauthorizedHandler } from "./api";
import AppShell from "./components/AppShell";
import CreateWireModal from "./components/CreateWireModal";
import InspectorPanel, { type InspectorActions, useInspectorTitle } from "./components/InspectorPanel";
import JoinNodeModal from "./components/JoinNodeModal";
import LoginView from "./components/LoginView";
import TopologyCanvas from "./components/TopologyCanvas";
import { useI18n } from "./i18n";
import {
  type ConnectionDraft,
  type ConnectionMode,
  defaultConnectionDraft,
  exitPortOf,
  portUseCount,
  servicePortBody,
  sourcePortBody,
} from "./connections";
import { extractPortNumber } from "./lib";
import MachinesPage from "./pages/MachinesPage";
import ConnectionsPage from "./pages/ConnectionsPage";
import SettingsPage from "./pages/SettingsPage";
import type {
  AuthStatus,
  NavPage,
  Node,
  NodePosition,
  Port,
  PortDraft,
  Selection,
  Snapshot,
  Wire,
  WsMessage,
} from "./types";

type AuthState = "loading" | "authenticated" | "unauthenticated";
type WsStatus = "connecting" | "connected" | "disconnected";

function parsePageFromPath(pathname: string): NavPage {
  const clean = pathname.replace(/^\/+|\/+$/g, "");
  switch (clean) {
    case "machines":
      return "machines";
    case "connections":
    case "routes":
    case "ports":
      return "connections";
    case "settings":
      return "settings";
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
          <Drawer.Body className="py-4">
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
  const { t } = useI18n();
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
  const [createWireOpen, setCreateWireOpen] = useState(false);
  const [createWireSeed, setCreateWireSeed] = useState<{ sourceNodeId: string; targetNodeId: string } | null>(null);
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
        : selection.kind === "port"
          ? snapshot.ports.some((port) => port.id === selection.id)
          : snapshot.wires.some((wire) => wire.id === selection.id);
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
      const protocol = window.location.protocol === "https:" ? "wss" : "ws";
      socket = new WebSocket(`${protocol}://${window.location.host}/ws/events`);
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
    async (nodeId: string, patch: Partial<Node>) => {
      const updated = await api.updateNode(nodeId, patch);
      setSnapshot((current) =>
        current
          ? { ...current, nodes: current.nodes.map((node) => (node.id === nodeId ? updated : node)) }
          : current,
      );
      setNotice(t("machines.saved"));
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
              ports: current.ports.filter((port) => port.nodeId !== nodeId),
              wires: current.wires.filter(
                (wire) => wire.sourceNodeId !== nodeId && wire.targetNodeId !== nodeId,
              ),
            }
          : current,
      );
      setSelection(null);
      setNotice(t("machines.deleted"));
    },
    [t],
  );

  const savePort = useCallback(
    async (portId: string | undefined, draft: PortDraft) => {
      const body: Partial<Port> = {
        id: portId ?? draft.id,
        nodeId: draft.nodeId,
        deck: draft.deck,
        kind: draft.kind,
        name: draft.name,
        protocol: draft.protocol,
        listenAddr: draft.listenAddr,
        targetAddr: draft.targetAddr,
      };
      const saved = portId ? await api.updatePort(portId, body) : await api.createPort(body);
      setSnapshot((current) =>
        current
          ? {
              ...current,
              ports: current.ports.some((port) => port.id === saved.id)
                ? current.ports.map((port) => (port.id === saved.id ? saved : port))
                : [...current.ports, saved],
            }
          : current,
      );
      setSelection({ kind: "port", id: saved.id });
      setNotice(portId ? t("ports.saved") : t("ports.created"));
    },
    [t],
  );

  const deletePort = useCallback(
    async (portId: string) => {
      await api.deletePort(portId);
      setSnapshot((current) =>
        current
          ? {
              ...current,
              ports: current.ports.filter((port) => port.id !== portId),
              wires: current.wires.filter(
                (wire) => wire.sourcePortId !== portId && wire.targetPortId !== portId,
              ),
            }
          : current,
      );
      setSelection(null);
      setNotice(t("ports.deleted"));
    },
    [t],
  );

  const saveWire = useCallback(
    async (wire: Wire) => {
      const saved = await api.updateWire(wire.id, wire);
      setSnapshot((current) =>
        current
          ? { ...current, wires: current.wires.map((item) => (item.id === saved.id ? saved : item)) }
          : current,
      );
      setNotice(t("routes.saved"));
    },
    [t],
  );

  const deleteWire = useCallback(
    async (wireId: string) => {
      await api.deleteWire(wireId);
      setSnapshot((current) =>
        current ? { ...current, wires: current.wires.filter((wire) => wire.id !== wireId) } : current,
      );
      setSelection(null);
      setNotice(t("routes.deleted"));
    },
    [t],
  );

  const connectionPortName = useCallback(
    (mode: ConnectionMode, end: "source" | "target", addr: string) => {
      const port = extractPortNumber(addr) || "";
      if (end === "target") {
        return t("topology.autoServiceName", { port });
      }
      return t(mode === "proxy" ? "topology.autoProxyName" : "topology.autoListenerName", { port });
    },
    [t],
  );

  const createConnection = useCallback(
    async (sourceNodeId: string, targetNodeId: string, input?: ConnectionDraft) => {
      if (!snapshot || sourceNodeId === targetNodeId) {
        return;
      }
      const sourceNode = snapshot.nodes.find((node) => node.id === sourceNodeId);
      const targetNode = snapshot.nodes.find((node) => node.id === targetNodeId);
      if (!sourceNode || !targetNode) {
        return;
      }
      const draft = input ?? defaultConnectionDraft(snapshot, sourceNodeId);
      const createdPorts: Port[] = [];
      try {
        const sourcePort = await api.createPort(
          sourcePortBody(
            sourceNodeId,
            draft.mode,
            draft.listenAddr,
            connectionPortName(draft.mode, "source", draft.listenAddr),
          ),
        );
        createdPorts.push(sourcePort);
        let targetPort = draft.mode === "proxy" ? exitPortOf(snapshot, targetNodeId) : undefined;
        if (!targetPort) {
          targetPort = await api.createPort(
            servicePortBody(
              targetNodeId,
              draft.targetAddr,
              connectionPortName(draft.mode, "target", draft.targetAddr),
            ),
          );
          createdPorts.push(targetPort);
        }
        const created = await api.createWire({
          name: draft.name?.trim() || undefined,
          sourceNodeId,
          sourcePortId: sourcePort.id,
          targetNodeId,
          targetPortId: targetPort.id,
          enabled: draft.enabled ?? true,
          priority: draft.priority ?? 100,
          viaNodeIds: draft.viaNodeIds ?? [],
          rule: draft.rule,
        });
        setSnapshot((current) =>
          current
            ? {
                ...current,
                ports: [
                  ...current.ports,
                  ...createdPorts.filter((port) => !current.ports.some((item) => item.id === port.id)),
                ],
                wires: current.wires.some((wire) => wire.id === created.id)
                  ? current.wires
                  : [...current.wires, created],
              }
            : current,
        );
        if (page === "topology") {
          setSelection({ kind: "wire", id: created.id });
        }
        setNotice(
          t("topology.autoPatchConnected", { source: sourceNode.name, target: targetNode.name }),
        );
      } catch (err) {
        await Promise.all(createdPorts.map((port) => api.deletePort(port.id).catch(() => undefined)));
        throw err;
      }
    },
    [connectionPortName, page, snapshot, t],
  );

  const saveConnection = useCallback(
    async (wire: Wire, draft: ConnectionDraft) => {
      if (!snapshot) {
        return;
      }
      const oldSource = snapshot.ports.find((port) => port.id === wire.sourcePortId);
      const oldTarget = snapshot.ports.find((port) => port.id === wire.targetPortId);
      const sourceName = connectionPortName(draft.mode, "source", draft.listenAddr);
      const sourceBody = sourcePortBody(wire.sourceNodeId, draft.mode, draft.listenAddr, sourceName);
      let sourcePortId = wire.sourcePortId;
      if (oldSource && !oldSource.managed && portUseCount(snapshot, oldSource.id) <= 1) {
        const sameShape =
          oldSource.kind === sourceBody.kind && oldSource.listenAddr?.trim() === sourceBody.listenAddr;
        if (!sameShape) {
          await api.updatePort(oldSource.id, { ...oldSource, ...sourceBody, name: sourceName });
        }
      } else {
        sourcePortId = (await api.createPort(sourceBody)).id;
      }

      let targetPortId = wire.targetPortId;
      if (draft.mode === "proxy") {
        const exit = exitPortOf(snapshot, wire.targetNodeId);
        if (!exit) {
          throw new Error(t("inspector.noExitPort"));
        }
        targetPortId = exit.id;
      } else if (
        oldTarget &&
        oldTarget.kind === "local_service" &&
        portUseCount(snapshot, oldTarget.id) <= 1
      ) {
        if (oldTarget.targetAddr?.trim() !== draft.targetAddr.trim()) {
          await api.updatePort(oldTarget.id, {
            ...oldTarget,
            targetAddr: draft.targetAddr.trim(),
            name: connectionPortName(draft.mode, "target", draft.targetAddr),
          });
        }
      } else {
        targetPortId = (
          await api.createPort(
            servicePortBody(
              wire.targetNodeId,
              draft.targetAddr,
              connectionPortName(draft.mode, "target", draft.targetAddr),
            ),
          )
        ).id;
      }

      await api.updateWire(wire.id, {
        ...wire,
        sourcePortId,
        targetPortId,
        name: draft.name?.trim() ?? "",
        enabled: draft.enabled ?? wire.enabled,
        priority: draft.priority ?? wire.priority,
        viaNodeIds: draft.viaNodeIds ?? wire.viaNodeIds ?? [],
        rule: draft.rule ?? wire.rule,
      });

      const orphans = [oldSource, oldTarget].filter(
        (port): port is Port =>
          Boolean(port) &&
          !port?.managed &&
          port?.id !== sourcePortId &&
          port?.id !== targetPortId &&
          portUseCount(snapshot, port?.id ?? "") <= 1,
      );
      await Promise.all(orphans.map((port) => api.deletePort(port.id).catch(() => undefined)));
      await loadTopology();
      setNotice(t("routes.saved"));
    },
    [connectionPortName, loadTopology, snapshot, t],
  );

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

  const inspectorActions = useMemo<InspectorActions>(
    () => ({
      saveNode,
      deleteNode,
      savePort,
      deletePort,
      saveWire,
      saveConnection,
      deleteWire,
      selectPort: (portId) => setSelection({ kind: "port", id: portId }),
      close: closeInspector,
    }),
    [closeInspector, deleteNode, deletePort, deleteWire, saveConnection, saveNode, savePort, saveWire],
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
    <div className="app-shell flex h-dvh gap-3 overflow-hidden bg-[var(--shell)] p-3 text-foreground">
      <AppShell
        page={page}
        snapshot={snapshot}
        wsStatus={wsStatus}
        onLogout={logout}
        onNavigate={(next) => navigate(next)}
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
                onConnectNodes={async (sourceNodeId, targetNodeId) => {
                  setCreateWireSeed({ sourceNodeId, targetNodeId });
                  setCreateWireOpen(true);
                }}
                onMoveNode={moveNode}
                onOpenCreateWire={() => {
                  setCreateWireSeed(null);
                  setCreateWireOpen(true);
                }}
                onAddMachine={() => setJoinOpen(true)}
                onSelect={(next) => {
                  setSelection(next);
                }}
              />
            </main>
            {inspectorActive ? (
              <aside className="w-[380px] shrink-0 overflow-hidden p-3">
                <InspectorPanel
                  actions={inspectorActions}
                  selection={selection}
                  snapshot={snapshot}
                />
              </aside>
            ) : null}
          </div>
        ) : (
          <main className="min-h-0 flex-1 overflow-y-auto">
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
                onDeleteWire={async (wireId) => {
                  try {
                    await deleteWire(wireId);
                  } catch (err) {
                    setActionError(errorMessage(err));
                  }
                }}
                onEditWire={(wireId) => {
                  setSelection({ kind: "wire", id: wireId });
                }}
                onLocateWire={(wire) =>
                  locateInTopology({ kind: "wire", id: wire.id }, wire.sourceNodeId)
                }
                onNewWire={() => {
                  setCreateWireSeed(null);
                  setCreateWireOpen(true);
                }}
                onToggleWire={async (wire, enabled) => {
                  try {
                    await saveWire({ ...wire, enabled });
                  } catch (err) {
                    setActionError(errorMessage(err));
                  }
                }}
              />
            ) : null}

            {page === "settings" ? <SettingsPage snapshot={snapshot} onNotify={setNotice} /> : null}

            <InspectorDrawer
              actions={inspectorActions}
              selection={selection}
              snapshot={snapshot}
            />
          </main>
        )}

        <JoinNodeModal isOpen={joinOpen} onOpenChange={setJoinOpen} snapshot={snapshot} />

        <CreateWireModal
          isOpen={createWireOpen}
          seed={createWireSeed}
          onCreateConnection={createConnection}
          snapshot={snapshot}
          onOpenChange={setCreateWireOpen}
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
  );
}
