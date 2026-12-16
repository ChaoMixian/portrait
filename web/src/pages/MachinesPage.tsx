import { Button, Chip, EmptyState, SearchField, Table, Tabs, Tooltip } from "@heroui/react";
import { Crosshair, FolderOpen, Grid3x3, List, Pencil, Plus, SquareTerminal, Trash2 } from "lucide-react";
import LatencyMatrix from "../components/LatencyMatrix";
import CopyText from "../components/CopyText";
import { useMemo, useState } from "react";
import { useI18n } from "../i18n";
import { filesAvailable, terminalAvailable, useTerminals } from "../terminals";
import {
  formatRelativeTime,
  meshPathColor,
  meshPathLabel,
  natTypeLabel,
  nodeNameById,
  nodePrimaryAddress,
  shortId,
} from "../lib";
import type { Snapshot } from "../types";

interface MachinesPageProps {
  snapshot: Snapshot;
  onAddMachine: () => void;
  onEditNode: (nodeId: string) => void;
  onLocateNode: (nodeId: string) => void;
  onDeleteNode: (nodeId: string) => Promise<void>;
}

export default function MachinesPage({
  snapshot,
  onAddMachine,
  onEditNode,
  onLocateNode,
  onDeleteNode,
}: MachinesPageProps) {
  const { t } = useI18n();
  const terminals = useTerminals();
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<"all" | "online" | "nat" | "public">("all");
  const [view, setView] = useState<"list" | "latency">(() =>
    window.localStorage.getItem("portrait.machines.view") === "latency" ? "latency" : "list",
  );
  const switchView = (next: "list" | "latency") => {
    setView(next);
    window.localStorage.setItem("portrait.machines.view", next);
  };
  const views = [
    { id: "list" as const, label: t("machines.viewList"), icon: List },
    { id: "latency" as const, label: t("machines.viewLatency"), icon: Grid3x3 },
  ];

  const stats = useMemo(() => {
    const online = snapshot.nodes.filter((node) => snapshot.telemetry?.[node.id]?.online).length;
    const peers = Object.values(snapshot.mesh?.peers ?? {});
    const direct = peers.filter((peer) => peer.mode === "direct").length;
    const relayed = peers.filter((peer) => peer.mode === "relayed").length;
    return { total: snapshot.nodes.length, online, direct, relayed };
  }, [snapshot]);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return snapshot.nodes.filter((node) => {
      const online = Boolean(snapshot.telemetry?.[node.id]?.online);
      if (filter === "online" && !online) return false;
      if (filter === "nat" && !node.isNat) return false;
      if (filter === "public" && node.isNat) return false;
      if (!needle) return true;
      const haystack = [
        node.name,
        node.id,
        node.version ?? "",
        ...(node.advertiseAddrs ?? []),
        ...(node.autoAddrs ?? []),
      ]
        .join(" ")
        .toLowerCase();
      return haystack.includes(needle);
    });
  }, [filter, query, snapshot.nodes, snapshot.telemetry]);

  const kpis = [
    { label: t("machines.statTotal"), value: stats.total },
    { label: t("machines.statOnline"), value: stats.online },
    { label: t("machines.statDirect"), value: stats.direct },
    { label: t("machines.statRelayed"), value: stats.relayed },
  ];

  return (
    <div className="mx-auto flex w-full max-w-[1440px] flex-col gap-5 px-4 py-6 sm:px-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-xl font-semibold tracking-tight text-foreground">{t("machines.title")}</h1>
        <div className="flex items-center gap-2">
          <div className="flex gap-0.5 rounded-[10px] bg-surface-secondary p-0.5" role="radiogroup">
            {views.map(({ id, label, icon: Icon }) => (
              <button
                key={id}
                aria-checked={view === id}
                className={`flex cursor-pointer items-center gap-1.5 rounded-[8px] px-2.5 py-1 text-xs font-medium transition-colors ${
                  view === id ? "bg-surface text-foreground shadow-sm" : "text-muted hover:text-foreground"
                }`}
                role="radio"
                type="button"
                onClick={() => switchView(id)}
              >
                <Icon className="size-3.5" />
                {label}
              </button>
            ))}
          </div>
          <Button size="sm" variant="primary" onPress={onAddMachine}>
            <Plus className="size-4" />
            {t("machines.addMachine")}
          </Button>
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-x-6 gap-y-2 px-1">
        {kpis.map((item) => (
          <div key={item.label} className="flex items-baseline gap-1.5">
            <span className="font-mono text-sm font-semibold tracking-tight text-foreground">
              {item.value}
            </span>
            <span className="text-[11px] text-muted">{item.label}</span>
          </div>
        ))}
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3">
        <SearchField
          aria-label={t("common.search")}
          className="w-full sm:w-80"
          value={query}
          onChange={setQuery}
        >
          <SearchField.Group>
            <SearchField.SearchIcon />
            <SearchField.Input placeholder={t("machines.searchPlaceholder")} />
            <SearchField.ClearButton />
          </SearchField.Group>
        </SearchField>

        <Tabs
          className="shrink-0"
          selectedKey={filter}
          variant="secondary"
          onSelectionChange={(key) => setFilter(String(key) as typeof filter)}
        >
          <Tabs.ListContainer>
            <Tabs.List className="whitespace-nowrap" aria-label={t("machines.title")}>
              <Tabs.Tab id="all">
                {t("common.all")}
                <Tabs.Indicator />
              </Tabs.Tab>
              <Tabs.Tab id="online">
                {t("machines.filterOnline")}
                <Tabs.Indicator />
              </Tabs.Tab>
              <Tabs.Tab id="public">
                {t("machines.filterPublic")}
                <Tabs.Indicator />
              </Tabs.Tab>
              <Tabs.Tab id="nat">
                {t("machines.filterNat")}
                <Tabs.Indicator />
              </Tabs.Tab>
            </Tabs.List>
          </Tabs.ListContainer>
        </Tabs>
      </div>

      {view === "latency" ? (
        <LatencyMatrix nodes={filtered} snapshot={snapshot} onSelectNode={onEditNode} />
      ) : (
      <Table className="[--radius:6.4px] [--radius-2xl:16px]">
        <Table.ScrollContainer>
          <Table.Content aria-label={t("machines.title")} className="min-w-[720px]">
            <Table.Header>
              <Table.Column isRowHeader>{t("machines.colMachine")}</Table.Column>
              <Table.Column>{t("machines.colAddress")}</Table.Column>
              <Table.Column className="whitespace-nowrap">{t("machines.colVersion")}</Table.Column>
              <Table.Column>{t("machines.colTransport")}</Table.Column>
              <Table.Column className="text-end">{t("common.actions")}</Table.Column>
            </Table.Header>
            <Table.Body
              items={filtered}
              renderEmptyState={() => (
                <EmptyState className="flex h-40 w-full items-center justify-center text-sm text-muted">
                  {t("machines.empty")}
                </EmptyState>
              )}
            >
              {(node) => {
                    const telemetry = snapshot.telemetry?.[node.id];
                    const online = telemetry?.online ?? false;
                    const isSelf = node.id === snapshot.selfId;
                    const rtts = Object.values(telemetry?.peerRttMs ?? {});
                    const minRtt = rtts.length > 0 ? Math.min(...rtts) : null;
                    const peer = snapshot.mesh?.peers?.[node.id];
                    const selfMesh = snapshot.mesh?.self;
                    const pathMode = isSelf ? undefined : peer?.mode;
                    const pathColor = isSelf
                      ? selfMesh?.natType === "public"
                        ? "success"
                        : selfMesh?.natType === "unknown"
                          ? "default"
                          : "warning"
                      : meshPathColor(pathMode);
                    const pathText = isSelf
                      ? t("machines.selfPath")
                      : meshPathLabel(pathMode, t);
                    const relayName = peer?.relayNodeId
                      ? nodeNameById(snapshot, peer.relayNodeId)
                      : "";
                    const natType = isSelf ? selfMesh?.natType : peer?.natType;
                    const publicEndpoint = isSelf
                      ? selfMesh?.publicEndpoint
                      : peer?.publicEndpoint;

                    return (
                      <Table.Row id={node.id}>
                        <Table.Cell>
                          <div className="flex items-center gap-2.5">
                            <span
                              className={`size-2.5 shrink-0 rounded-full ${
                                online ? "bg-foreground" : "border border-muted/50"
                              }`}
                            />
                            <div className="min-w-0">
                              <div className="flex items-center gap-1.5">
                                <Button
                                  className="h-auto min-w-0 justify-start px-0 py-0 text-sm font-medium"
                                  variant="ghost"
                                  onPress={() => onEditNode(node.id)}
                                >
                                  {node.name}
                                </Button>
                                {isSelf ? (
                                  <Chip color="accent" size="sm" variant="soft">
                                    {t("common.self")}
                                  </Chip>
                                ) : null}
                                {node.isNat ? (
                                  <Chip color="warning" size="sm" variant="soft">
                                    {t("common.nat")}
                                  </Chip>
                                ) : null}
                              </div>
                              <CopyText
                                className="font-mono text-[11px] text-muted"
                                display={shortId(node.id)}
                                label={t("machines.nodeId")}
                                value={node.id}
                              />
                            </div>
                          </div>
                        </Table.Cell>

                        <Table.Cell>
                          <CopyText
                            className="font-mono text-xs text-foreground"
                            label={t("machines.colAddress")}
                            value={nodePrimaryAddress(node, t)}
                          />
                          {publicEndpoint ? (
                            <div className="mt-0.5">
                              <CopyText
                                className="font-mono text-[11px] text-muted"
                                label={t("inspector.publicEndpoint")}
                                value={publicEndpoint}
                              />
                            </div>
                          ) : null}
                          {natType && natType !== "public" ? (
                            <div className="mt-0.5 text-[11px] text-muted">
                              {natTypeLabel(natType, t)}
                            </div>
                          ) : null}
                        </Table.Cell>

                        <Table.Cell>
                          <span className="whitespace-nowrap font-mono text-xs text-foreground/85">
                            {node.version || "—"}
                          </span>
                        </Table.Cell>

                        <Table.Cell>
                          <div className="flex items-center gap-2">
                            <Chip
                              color={isSelf ? (selfMesh?.natType === "public" ? "success" : "warning") : pathColor}
                              size="sm"
                              variant="soft"
                            >
                              {isSelf ? t("common.self") : pathText}
                            </Chip>
                            {!isSelf && peer?.rttMs ? (
                              <span className="font-mono text-[11px] text-muted">{peer.rttMs} ms</span>
                            ) : null}
                            {!isSelf && relayName ? (
                              <span className="truncate text-[11px] text-muted">
                                {t("common.via", { name: relayName })}
                              </span>
                            ) : null}
                            {!isSelf && peer?.mode === "direct" && !peer.rttMs && minRtt !== null ? (
                              <span className="font-mono text-[11px] text-muted">{minRtt} ms</span>
                            ) : null}
                            {telemetry?.transportError ? (
                              <Tooltip delay={300}>
                                <Chip color="danger" size="sm" variant="soft">
                                  {t("machines.transportError")}
                                </Chip>
                                <Tooltip.Content>{telemetry.transportError}</Tooltip.Content>
                              </Tooltip>
                            ) : null}
                          </div>
                          {!isSelf && !peer ? (
                            <div className="mt-1 text-[11px] text-muted">
                              {formatRelativeTime(telemetry?.lastSeenUnix, t)}
                            </div>
                          ) : null}
                        </Table.Cell>

                        <Table.Cell className="text-end">
                          <div className="flex items-center justify-end gap-1">
                            <Tooltip delay={300}>
                              <Button
                                isIconOnly
                                aria-label={t("terminal.openOn", { node: node.name })}
                                isDisabled={!terminalAvailable(snapshot, node.id)}
                                size="sm"
                                variant="ghost"
                                onPress={() => terminals.open(node.id)}
                              >
                                <SquareTerminal className="size-4" />
                              </Button>
                              <Tooltip.Content>
                                {terminalAvailable(snapshot, node.id)
                                  ? t("terminal.openOn", { node: node.name })
                                  : t("terminal.unavailable")}
                              </Tooltip.Content>
                            </Tooltip>
                            <Tooltip delay={300}>
                              <Button
                                isIconOnly
                                aria-label={t("files.openOn", { node: node.name })}
                                isDisabled={!filesAvailable(snapshot, node.id)}
                                size="sm"
                                variant="ghost"
                                onPress={() => terminals.open(node.id, "files")}
                              >
                                <FolderOpen className="size-4" />
                              </Button>
                              <Tooltip.Content>{t("files.openOn", { node: node.name })}</Tooltip.Content>
                            </Tooltip>
                            <Tooltip delay={300}>
                              <Button
                                isIconOnly
                                aria-label={t("common.locate")}
                                size="sm"
                                variant="ghost"
                                onPress={() => onLocateNode(node.id)}
                              >
                                <Crosshair className="size-4" />
                              </Button>
                              <Tooltip.Content>{t("common.locate")}</Tooltip.Content>
                            </Tooltip>
                            <Tooltip delay={300}>
                              <Button
                                isIconOnly
                                aria-label={t("common.edit")}
                                size="sm"
                                variant="ghost"
                                onPress={() => onEditNode(node.id)}
                              >
                                <Pencil className="size-4" />
                              </Button>
                              <Tooltip.Content>{t("common.edit")}</Tooltip.Content>
                            </Tooltip>
                            <Tooltip delay={300}>
                              <Button
                                isIconOnly
                                aria-label={t("common.delete")}
                                isDisabled={isSelf}
                                size="sm"
                                variant="ghost"
                                onPress={() => void onDeleteNode(node.id)}
                              >
                                <Trash2 className="size-4 text-muted" />
                              </Button>
                              <Tooltip.Content>{t("common.delete")}</Tooltip.Content>
                            </Tooltip>
                          </div>
                        </Table.Cell>
                      </Table.Row>
                    );
                  }}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
      </Table>
      )}
    </div>
  );
}
