import {
  Alert,
  Button,
  Chip,
  Form,
  Input,
  Label,
  ListBox,
  Select,
  Separator,
  Switch,
  TextArea,
  TextField,
} from "@heroui/react";
import { ArrowDown, ArrowUp, ChevronRight, FolderOpen, Plus, RefreshCw, SquareTerminal, Trash2, X } from "lucide-react";
import { type ReactNode, useState } from "react";
import { api, errorMessage } from "../api";
import { type ConnectionDraft, connectionOf, draftOf, draftProblem, entryPortTaken } from "../connections";
import { useI18n } from "../i18n";
import { filesAvailable, terminalAvailable, useTerminals } from "../terminals";
import CopyText from "./CopyText";
import {
  connectionErrorReason,
  connectionTraffic,
  formatRelativeTime,
  meshPathLabel,
  natTypeLabel,
  nodeNameById,
  pairLatency,
  parseList,
  portMappingLabel,
} from "../lib";
import type { Connection, MeshStatus, Node, NodeTelemetry, Selection, Snapshot } from "../types";
import ConnectionRouteEditor, { TransportSelect } from "./ConnectionRouteEditor";

export interface InspectorActions {
  saveNode: (nodeId: string, patch: Partial<Node>) => Promise<void>;
  deleteNode: (nodeId: string) => Promise<void>;
  saveConnection: (conn: Connection) => Promise<void>;
  reverseConnection: (conn: Connection) => Promise<void>;
  deleteConnection: (id: string) => Promise<void>;
  close: () => void;
}

interface InspectorPanelProps {
  snapshot: Snapshot;
  selection: Selection;
  actions: InspectorActions;
  embedded?: boolean;
}

interface Choice {
  value: string;
  label: string;
}

function ChoiceSelect({
  label,
  value,
  placeholder,
  options,
  isDisabled,
  onChange,
}: {
  label: string;
  value: string;
  placeholder?: string;
  options: Choice[];
  isDisabled?: boolean;
  onChange: (value: string) => void;
}) {
  return (
    <Select
      fullWidth
      isDisabled={isDisabled}
      placeholder={placeholder}
      value={value || null}
      onChange={(next) => next !== null && onChange(String(next))}
    >
      <Label>{label}</Label>
      <Select.Trigger>
        <Select.Value />
        <Select.Indicator />
      </Select.Trigger>
      <Select.Popover>
        <ListBox>
          {options.map((option) => (
            <ListBox.Item id={option.value} key={option.value} textValue={option.label}>
              {option.label}
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </Select.Popover>
    </Select>
  );
}

function ToggleRow({
  label,
  isSelected,
  onChange,
}: {
  label: string;
  isSelected: boolean;
  onChange: (isSelected: boolean) => void;
}) {
  return (
    <Switch isSelected={isSelected} onChange={onChange}>
      <Switch.Content>
        <Switch.Control>
          <Switch.Thumb />
        </Switch.Control>
        <Label>{label}</Label>
      </Switch.Content>
    </Switch>
  );
}

function ErrorBanner({ error }: { error: string }) {
  if (!error) {
    return null;
  }
  return (
    <Alert status="danger">
      <Alert.Indicator />
      <Alert.Content>
        <Alert.Title>{error}</Alert.Title>
      </Alert.Content>
    </Alert>
  );
}

function Disclosure({
  label,
  defaultOpen = false,
  children,
}: {
  label: string;
  defaultOpen?: boolean;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(defaultOpen);
  return (
    <div className="flex flex-col gap-3">
      <button
        aria-expanded={open}
        className="flex w-fit cursor-pointer items-center gap-1 text-xs font-medium text-muted transition-colors hover:text-foreground"
        type="button"
        onClick={() => setOpen((value) => !value)}
      >
        <ChevronRight
          className="size-3.5 transition-transform duration-200"
          style={{ transform: open ? "rotate(90deg)" : undefined }}
        />
        {label}
      </button>
      {open ? <div className="flex flex-col gap-4">{children}</div> : null}
    </div>
  );
}

function InfoRow({
  label,
  value,
  mono = false,
  copy = false,
}: {
  label: string;
  value: string;
  mono?: boolean;
  copy?: boolean;
}) {
  const textClass = `min-w-0 truncate text-right text-foreground ${mono ? "font-mono text-[11px]" : ""}`;
  return (
    <div className="flex items-center justify-between gap-3">
      <span className="shrink-0 text-muted">{label}</span>
      {copy && value !== "—" ? (
        <CopyText
          className={`justify-end ${textClass}`}
          iconPosition="start"
          label={label}
          mono={mono}
          value={value}
        />
      ) : (
        <span className={textClass}>{value}</span>
      )}
    </div>
  );
}

function NodeEditor({
  node,
  telemetry,
  mesh,
  snapshot,
  isSelf,
  actions,
}: {
  node: Node;
  telemetry?: NodeTelemetry;
  mesh?: MeshStatus;
  snapshot: Snapshot;
  isSelf: boolean;
  actions: InspectorActions;
}) {
  const { t } = useI18n();
  const [name, setName] = useState(node.name);
  const [advertise, setAdvertise] = useState((node.advertiseAddrs ?? []).join("\n"));
  const [isNat, setIsNat] = useState(node.isNat);
  const [meshTransport, setMeshTransport] = useState<Node["meshTransport"]>();
  const [peerTransports, setPeerTransports] = useState<Node["peerTransports"]>();
  const preferences = peerTransports ?? node.peerTransports ?? {};
  const [shellOn, setShellOn] = useState(!node.shellDisabled);
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  const [refreshPending, setRefreshPending] = useState(false);
  const [refreshNotice, setRefreshNotice] = useState("");
  const [showDetails, setShowDetails] = useState(false);
  const terminals = useTerminals();
  const estimate = snapshot.selfId ? pairLatency(snapshot, snapshot.selfId, node.id) : {};
  const peerRtt = estimate.rttMs
    ? `${estimate.mode === "relayed" ? "~" : ""}${Math.round(estimate.rttMs)} ms`
    : "—";

  const save = async () => {
    setPending(true);
    setError("");
    try {
      await actions.saveNode(node.id, {
        name: name.trim() || node.id,
        advertiseAddrs: parseList(advertise),
        isNat,
        shellDisabled: !shellOn,
        meshTransport,
        peerTransports,
      });
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setPending(false);
    }
  };

  const remove = async () => {
    setPending(true);
    setError("");
    try {
      await actions.deleteNode(node.id);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setPending(false);
    }
  };

  const refreshMesh = async () => {
    setRefreshPending(true);
    setRefreshNotice("");
    try {
      await api.refreshMesh();
      setRefreshNotice(t("inspector.detectionStarted"));
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setRefreshPending(false);
    }
  };

  const peers = Object.entries(mesh?.peers ?? {}).filter(([, peer]) => peer.nodeId !== node.id);
  const selfMesh = mesh?.self;
  const peer = mesh?.peers?.[node.id];

  return (
    <Form
      className="flex min-h-full flex-col gap-4"
      onSubmit={(event) => {
        event.preventDefault();
        void save();
      }}
    >
      <ErrorBanner error={error} />

      <div className="flex flex-wrap items-center gap-1.5">
        <Chip color={telemetry?.online ? "success" : "default"} size="sm" variant="soft">
          {telemetry?.online ? t("common.online") : t("common.offline")}
        </Chip>
        {node.isNat ? (
          <Chip color="warning" size="sm" variant="soft">
            {t("common.nat")}
          </Chip>
        ) : null}
        {isSelf ? (
          <Chip color="accent" size="sm" variant="soft">
            {t("common.self")}
          </Chip>
        ) : null}
        <span className="ml-auto font-mono text-[11px] text-muted">{node.id}</span>
      </div>

      <TextField fullWidth value={name} onChange={setName}>
        <Label>{t("inspector.nodeName")}</Label>
        <Input />
      </TextField>

      <div className="rounded-[12px] bg-surface-secondary px-3 py-2.5">
        <div className="flex items-center justify-between gap-2">
          <span className="text-xs font-medium text-muted">{t("inspector.connection")}</span>
          {isSelf ? (
            <Button
              isPending={refreshPending}
              size="sm"
              variant="ghost"
              onPress={() => void refreshMesh()}
            >
              <RefreshCw className="size-3.5" />
              {t("inspector.redetect")}
            </Button>
          ) : null}
        </div>
        <div className="mt-1.5 flex flex-col gap-1.5 text-xs">
          {isSelf ? (
            <>
              <InfoRow copy label={t("inspector.meshIp")} value={node.meshIp || "—"} mono />
              <InfoRow label={t("inspector.natType")} value={natTypeLabel(selfMesh?.natType, t)} />
              <InfoRow copy label={t("inspector.publicEndpoint")} value={selfMesh?.publicEndpoint || "—"} mono />
              {showDetails ? (
                <>
                  <InfoRow copy label={t("inspector.localEndpoint")} value={selfMesh?.localEndpoint || "—"} mono />
                  <InfoRow
                    label={t("inspector.portMapping")}
                    value={portMappingLabel(selfMesh?.portMapping, t)}
                  />
                  <InfoRow
                    label={t("inspector.tunDevice")}
                    value={telemetry?.tunDevice || t("inspector.disabled")}
                    mono
                  />
                </>
              ) : null}
            </>
          ) : (
            <>
              <InfoRow copy label={t("inspector.meshIp")} value={node.meshIp || "—"} mono />
              <InfoRow
                label={t("inspector.path")}
                value={
                  peer?.relayNodeId
                    ? `${meshPathLabel(peer?.mode, t)} · ${t("common.via", { name: nodeNameById(snapshot, peer.relayNodeId) })}`
                    : meshPathLabel(peer?.mode, t)
                }
              />
              <InfoRow label={t("inspector.peerRtt")} value={peerRtt} />
              {showDetails ? (
                <>
                  <InfoRow
                    label={t("inspector.linkProtocol")}
                    value={peer?.transport === "tcp" ? "TCP" : peer?.transport ? "UDP (QUIC)" : "—"}
                    mono
                  />
                  <InfoRow
                    label={t("inspector.candidateCount")}
                    value={String(peer?.candidateCount ?? 0)}
                  />
                  <InfoRow label={t("inspector.publicEndpoint")} value={peer?.publicEndpoint || "—"} mono />
                </>
              ) : null}
            </>
          )}
        </div>
        <button
          className="mt-1.5 cursor-pointer text-[11px] font-medium text-muted transition-colors hover:text-foreground"
          type="button"
          onClick={() => setShowDetails((value) => !value)}
        >
          {showDetails ? t("inspector.lessDetails") : t("inspector.moreDetails")}
        </button>
        {refreshNotice ? <div className="mt-1.5 text-[11px] text-muted">{refreshNotice}</div> : null}
        {telemetry?.tunError ? (
          <div className="mt-1.5 text-[11px] text-danger">{telemetry.tunError}</div>
        ) : null}
      </div>

      <TransportSelect label={t("inspector.defaultTransport")} value={meshTransport ?? node.meshTransport} onChange={setMeshTransport} />
      {snapshot.nodes.length > 1 && (
        <Disclosure label={t("inspector.peerTransports")}>
          <div className="flex flex-col gap-2">
            {snapshot.nodes.filter((item) => item.id !== node.id).map((item) => (
              <TransportSelect
                inherit
                key={item.id}
                label={item.name || item.id}
                value={preferences[item.id]}
                onChange={(value) => {
                  const next = { ...preferences };
                  if (value === "auto") delete next[item.id];
                  else next[item.id] = value;
                  setPeerTransports(next);
                }}
              />
            ))}
          </div>
        </Disclosure>
      )}

      <div className="flex flex-col gap-2 rounded-[12px] bg-surface-secondary px-3 py-2.5">
        <Switch
          isDisabled={Boolean(telemetry?.shellLocked)}
          isSelected={shellOn && !telemetry?.shellLocked}
          onChange={setShellOn}
        >
          <Switch.Content>
            <Switch.Control>
              <Switch.Thumb />
            </Switch.Control>
            <Label className="flex flex-col">
              <span>{t("inspector.shellAllow")}</span>
              <span className="text-[11px] font-normal text-muted">
                {telemetry?.shellLocked ? t("inspector.shellLocked") : t("inspector.shellAllowHint")}
              </span>
            </Label>
          </Switch.Content>
        </Switch>
        {telemetry?.shellSessions?.length ? (
          <div className="flex flex-col gap-1 border-t border-foreground/8 pt-2 text-xs">
            <span className="text-muted">{t("inspector.shellSessions", { count: telemetry.shellSessions.length })}</span>
            {telemetry.shellSessions.map((session) => (
              <div key={`${session.fromNodeId}-${session.startedUnix}`} className="flex items-center justify-between gap-2">
                <span className="flex min-w-0 items-center gap-1.5 truncate text-foreground">
                  <SquareTerminal className="size-3.5 shrink-0 text-muted" />
                  {nodeNameById(snapshot, session.fromNodeId) || t("inspector.shellUnknown")}
                </span>
                <span className="shrink-0 text-[11px] text-muted">{formatRelativeTime(session.startedUnix, t)}</span>
              </div>
            ))}
          </div>
        ) : null}
      </div>

      <Disclosure defaultOpen={Boolean(node.advertiseAddrs?.length)} label={t("inspector.advanced")}>
        <TextField fullWidth value={advertise} onChange={setAdvertise}>
          <Label>{t("inspector.advertiseAddrs")}</Label>
          <TextArea className="font-mono text-xs" placeholder={t("inspector.advertisePlaceholder")} rows={2} />
        </TextField>

        {node.autoAddrs && node.autoAddrs.length > 0 ? (
          <div className="flex flex-col gap-1.5">
            <span className="text-xs font-medium text-muted">{t("inspector.autoAddrs")}</span>
            <div className="flex flex-wrap gap-1.5">
              {node.autoAddrs.map((addr) => (
                <span
                  key={addr}
                  className="rounded-md bg-surface-secondary px-2 py-0.5 font-mono text-[11px] text-muted"
                >
                  {addr}
                </span>
              ))}
            </div>
          </div>
        ) : null}

        <ToggleRow isSelected={isNat} label={t("inspector.natMode")} onChange={setIsNat} />
      </Disclosure>

      {isSelf && peers.length > 0 ? (
        <>
          <Separator />
          <div className="flex flex-col gap-2">
            <span className="text-xs font-medium text-muted">{t("inspector.peerRtt")}</span>
            {peers.map(([peerId, status]) => (
              <div key={peerId} className="flex items-center justify-between gap-2 text-xs">
                <span className="truncate text-foreground">{nodeNameById(snapshot, peerId)}</span>
                <div className="flex items-center gap-1.5">
                  <Chip color="default" size="sm" variant="soft">
                    {status.transport ? (status.transport === "tcp" ? "TCP · " : "UDP · ") : ""}{meshPathLabel(status.mode, t)}
                  </Chip>
                  {status.rttMs ? (
                    <span className="font-mono text-[11px] text-muted">{status.rttMs} ms</span>
                  ) : null}
                </div>
              </div>
            ))}
          </div>
        </>
      ) : null}

      <div className="inspector-footer flex flex-wrap gap-2">
        <Button isPending={pending} variant="primary" onPress={() => void save()}>
          {t("common.save")}
        </Button>
        <Button
          isDisabled={!terminalAvailable(snapshot, node.id)}
          variant="secondary"
          onPress={() => terminals.open(node.id)}
        >
          <SquareTerminal className="size-4" />
          {t("terminal.open")}
        </Button>
        <Button
          isIconOnly
          aria-label={t("files.openOn", { node: node.name })}
          isDisabled={!filesAvailable(snapshot, node.id)}
          variant="secondary"
          onPress={() => terminals.open(node.id, "files")}
        >
          <FolderOpen className="size-4" />
        </Button>
        {!isSelf ? (
          <Button className="ml-auto" variant="danger-soft" onPress={() => void remove()}>
            <Trash2 className="size-4" />
            {t("common.delete")}
          </Button>
        ) : null}
      </div>
    </Form>
  );
}

function ConnectionEditor({
  conn,
  snapshot,
  actions,
}: {
  conn: Connection;
  snapshot: Snapshot;
  actions: InspectorActions;
}) {
  const { t } = useI18n();
  const [route, setRoute] = useState<ConnectionDraft>(() => draftOf(conn));
  const [name, setName] = useState(conn.name ?? "");
  const [enabled, setEnabled] = useState(conn.enabled);
  const [via, setVia] = useState<string[]>(conn.viaNodeIds ?? []);
  const [viaToAdd, setViaToAdd] = useState("");
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);

  const traffic = connectionTraffic(snapshot, conn.id);
  const availableHops = snapshot.nodes.filter(
    (node) => node.id !== route.fromNodeId && node.id !== route.toNodeId && !via.includes(node.id),
  );
  const routeBlocked = Boolean(draftProblem(route)) || entryPortTaken(snapshot, route, conn.id);

  const moveHop = (index: number, direction: -1 | 1) => {
    const next = [...via];
    const target = index + direction;
    if (target < 0 || target >= next.length) {
      return;
    }
    [next[index], next[target]] = [next[target], next[index]];
    setVia(next);
  };

  const run = async (action: () => Promise<void>) => {
    setPending(true);
    setError("");
    try {
      await action();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setPending(false);
    }
  };

  const save = () => {
    const viaNodeIds = route.fromNodeId === route.toNodeId ? [] : via;
    return run(() => actions.saveConnection({ ...connectionOf({ ...route, name, enabled, viaNodeIds }), id: conn.id }));
  };

  const remove = () => run(() => actions.deleteConnection(conn.id));

  return (
    <Form
      className="flex min-h-full flex-col gap-4"
      onSubmit={(event) => {
        event.preventDefault();
        void save();
      }}
    >
      <ErrorBanner error={error} />
      {conn.enabled && traffic.lastError ? (
        <div className="flex items-start gap-2 rounded-lg border border-[color:var(--fault)]/40 bg-[color:var(--fault)]/10 px-3 py-2 text-xs">
          <span className="cable-fault-dot mt-1" />
          <div className="min-w-0">
            <div className="font-medium text-foreground">
              {t("connection.failing")} · {connectionErrorReason(traffic.lastError, t)}
            </div>
            <div className="mt-0.5 break-all font-mono text-[10px] text-muted">{traffic.lastError}</div>
          </div>
        </div>
      ) : null}

      <ConnectionRouteEditor
        editingId={conn.id}
        draft={route}
        snapshot={snapshot}
        onChange={(next) => {
          if (next.fromNodeId !== route.fromNodeId && next.toNodeId !== route.toNodeId) {
            setVia([...via].reverse());
          }
          setRoute(next);
        }}
      />

      <ToggleRow isSelected={enabled} label={t("common.enabled")} onChange={setEnabled} />

      <TextField fullWidth value={name} onChange={setName}>
        <Label>{t("inspector.connectionName")}</Label>
        <Input placeholder={t("inspector.connectionNamePlaceholder")} />
      </TextField>

      {route.fromNodeId !== route.toNodeId ? (
        <Disclosure defaultOpen={via.length > 0} label={t("inspector.advanced")}>
          <div className="flex flex-col gap-2">
            <span className="text-xs font-medium text-muted">{t("inspector.viaHops")}</span>
            {via.map((nodeId, index) => (
              <div
                key={`${nodeId}-${index}`}
                className="flex items-center gap-1.5 rounded-[8px] bg-surface-secondary px-2.5 py-1.5"
              >
                <span className="font-mono text-[11px] text-muted">{index + 1}</span>
                <span className="min-w-0 flex-1 truncate text-xs font-medium text-foreground">
                  {nodeNameById(snapshot, nodeId)}
                </span>
                <Button
                  isIconOnly
                  aria-label="Up"
                  size="sm"
                  variant="ghost"
                  onPress={() => moveHop(index, -1)}
                >
                  <ArrowUp className="size-3.5" />
                </Button>
                <Button
                  isIconOnly
                  aria-label="Down"
                  size="sm"
                  variant="ghost"
                  onPress={() => moveHop(index, 1)}
                >
                  <ArrowDown className="size-3.5" />
                </Button>
                <Button
                  isIconOnly
                  aria-label={t("common.delete")}
                  size="sm"
                  variant="ghost"
                  onPress={() => setVia(via.filter((_, hopIndex) => hopIndex !== index))}
                >
                  <X className="size-3.5" />
                </Button>
              </div>
            ))}

            {availableHops.length > 0 ? (
              <div className="flex items-end gap-2">
                <div className="min-w-0 flex-1">
                  <ChoiceSelect
                    label={t("inspector.addHop")}
                    options={availableHops.map((node) => ({ value: node.id, label: node.name }))}
                    placeholder={t("inspector.selectHop")}
                    value={viaToAdd}
                    onChange={setViaToAdd}
                  />
                </div>
                <Button
                  isDisabled={!viaToAdd}
                  variant="secondary"
                  onPress={() => {
                    if (viaToAdd) {
                      setVia([...via, viaToAdd]);
                      setViaToAdd("");
                    }
                  }}
                >
                  <Plus className="size-4" />
                </Button>
              </div>
            ) : null}
          </div>
        </Disclosure>
      ) : null}

      <div className="inspector-footer flex flex-wrap gap-2">
        <Button isDisabled={routeBlocked} isPending={pending} variant="primary" onPress={() => void save()}>
          {t("common.save")}
        </Button>
        <Button className="ml-auto" variant="danger-soft" onPress={() => void remove()}>
          <Trash2 className="size-4" />
          {t("common.delete")}
        </Button>
      </div>
    </Form>
  );
}

export function useInspectorTitle(snapshot: Snapshot, selection: Selection): string {
  const { t } = useI18n();
  if (selection?.kind === "node") {
    const node = snapshot.nodes.find((item) => item.id === selection.id);
    return node ? node.name : t("inspector.machine");
  }
  if (selection?.kind === "connection") {
    const conn = snapshot.connections.find((item) => item.id === selection.id);
    return conn?.name || t("inspector.connectionTitle");
  }
  return "";
}

export default function InspectorPanel({
  snapshot,
  selection,
  actions,
  embedded = false,
}: InspectorPanelProps) {
  const { t } = useI18n();
  const title = useInspectorTitle(snapshot, selection);

  const selectedNode =
    selection?.kind === "node" ? snapshot.nodes.find((node) => node.id === selection.id) : undefined;
  const selectedConnection =
    selection?.kind === "connection"
      ? snapshot.connections.find((conn) => conn.id === selection.id)
      : undefined;

  const content = selectedNode ? (
    <NodeEditor
      key={selectedNode.id}
      actions={actions}
      isSelf={selectedNode.id === snapshot.selfId}
      mesh={snapshot.mesh}
      node={selectedNode}
      snapshot={snapshot}
      telemetry={snapshot.telemetry?.[selectedNode.id]}
    />
  ) : selectedConnection ? (
    <ConnectionEditor
      key={JSON.stringify(selectedConnection)}
      actions={actions}
      conn={selectedConnection}
      snapshot={snapshot}
    />
  ) : null;

  if (!content) {
    return null;
  }

  if (embedded) {
    return content;
  }

  return (
    <div className="flex h-full flex-col overflow-hidden rounded-[16px] bg-surface">
      <div className="flex h-12 shrink-0 items-center justify-between gap-2 px-4">
        <h2 className="truncate text-sm font-semibold text-foreground">{title}</h2>
        <Button
          isIconOnly
          aria-label={t("common.close")}
          className="rounded-[8px]"
          size="sm"
          variant="ghost"
          onPress={actions.close}
        >
          <X className="size-4" />
        </Button>
      </div>
      <div className="flex flex-1 flex-col overflow-y-auto px-4 pt-1 [--inspector-pad:16px]">{content}</div>
    </div>
  );
}
