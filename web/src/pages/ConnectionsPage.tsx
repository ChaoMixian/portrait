import { Button, Chip, EmptyState, SearchField, Switch, Table, Tabs, Tooltip } from "@heroui/react";
import { ArrowRight, Crosshair, Pencil, Plus, Trash2 } from "lucide-react";
import { useMemo, useState } from "react";
import { useI18n } from "../i18n";
import { connectionTraffic, formatBytes, formatRate, nodeNameById, protocolSummary, transportSummary } from "../lib";
import type { Translator } from "../i18n";
import type { Connection, Snapshot } from "../types";

interface ConnectionsPageProps {
  snapshot: Snapshot;
  onNew: () => void;
  onEdit: (id: string) => void;
  onLocate: (conn: Connection) => void;
  onToggle: (conn: Connection, enabled: boolean) => Promise<void>;
  onDelete: (id: string) => Promise<void>;
}

function targetLabel(conn: Connection, t: Translator): string {
  return conn.mode === "proxy" ? t("connection.internet") : (conn.targetAddr ?? "");
}

export default function ConnectionsPage({
  snapshot,
  onNew,
  onEdit,
  onLocate,
  onToggle,
  onDelete,
}: ConnectionsPageProps) {
  const { t } = useI18n();
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<"all" | "enabled" | "multihop">("all");

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return snapshot.connections.filter((conn) => {
      if (filter === "enabled" && !conn.enabled) return false;
      if (filter === "multihop" && !conn.viaNodeIds?.length) return false;
      if (!needle) return true;
      return [
        conn.name ?? "",
        conn.id,
        nodeNameById(snapshot, conn.listenNodeId),
        nodeNameById(snapshot, conn.targetNodeId),
        conn.listenAddr,
        targetLabel(conn, t),
        transportSummary(conn, t),
        protocolSummary(snapshot, conn, t),
      ]
        .join(" ")
        .toLowerCase()
        .includes(needle);
    });
  }, [filter, query, snapshot, t]);

  return (
    <div className="mx-auto flex w-full max-w-[1440px] flex-col gap-5 px-4 py-6 sm:px-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-xl font-semibold tracking-tight text-foreground">{t("routes.title")}</h1>
        <Button size="sm" variant="primary" onPress={onNew}>
          <Plus className="size-4" />
          {t("routes.newConnection")}
        </Button>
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
            <SearchField.Input placeholder={t("routes.searchPlaceholder")} />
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
            <Tabs.List className="whitespace-nowrap" aria-label={t("routes.title")}>
              <Tabs.Tab id="all">
                {t("common.all")}
                <Tabs.Indicator />
              </Tabs.Tab>
              <Tabs.Tab id="enabled">
                {t("routes.filterEnabled")}
                <Tabs.Indicator />
              </Tabs.Tab>
              <Tabs.Tab id="multihop">
                {t("routes.filterMultiHop")}
                <Tabs.Indicator />
              </Tabs.Tab>
            </Tabs.List>
          </Tabs.ListContainer>
        </Tabs>
      </div>

      <Table className="[--radius:6.4px] [--radius-2xl:16px]">
        <Table.ScrollContainer>
          <Table.Content aria-label={t("routes.title")} className="min-w-[820px]">
            <Table.Header>
              <Table.Column isRowHeader>{t("routes.colConnection")}</Table.Column>
              <Table.Column>{t("routes.colPath")}</Table.Column>
              <Table.Column>{t("routes.colTransport")}</Table.Column>
              <Table.Column>{t("routes.colTraffic")}</Table.Column>
              <Table.Column className="text-end">{t("common.actions")}</Table.Column>
            </Table.Header>
            <Table.Body
              items={filtered}
              renderEmptyState={() => (
                <EmptyState className="flex h-40 w-full items-center justify-center text-sm text-muted">
                  {t("routes.empty")}
                </EmptyState>
              )}
            >
              {(conn) => {
                    const traffic = connectionTraffic(snapshot, conn.id);
                    const hops = conn.viaNodeIds ?? [];
                    const sameNode = conn.listenNodeId === conn.targetNodeId;

                    return (
                      <Table.Row id={conn.id}>
                        <Table.Cell>
                          <div className="flex items-center gap-3">
                            <Switch
                              aria-label={conn.name || conn.id}
                              isSelected={conn.enabled}
                              size="sm"
                              onChange={(next) => void onToggle(conn, next)}
                            >
                              <Switch.Content>
                                <Switch.Control>
                                  <Switch.Thumb />
                                </Switch.Control>
                              </Switch.Content>
                            </Switch>
                            <div className="min-w-0">
                              <Button
                                className="h-auto min-w-0 justify-start px-0 py-0 text-sm font-medium"
                                variant="ghost"
                                onPress={() => onEdit(conn.id)}
                              >
                                {conn.name || `${nodeNameById(snapshot, conn.targetNodeId)} → ${nodeNameById(snapshot, conn.listenNodeId)}`}
                              </Button>
                            </div>
                          </div>
                        </Table.Cell>

                        <Table.Cell>
                          <div className="flex flex-wrap items-center gap-1.5 text-xs">
                            <span className="rounded bg-surface-secondary px-1.5 py-0.5 font-mono text-foreground">
                              {nodeNameById(snapshot, conn.targetNodeId)} · {targetLabel(conn, t)}
                            </span>
                            {[...hops].reverse().map((hopId) => (
                              <span key={hopId} className="inline-flex items-center gap-1 text-muted">
                                <ArrowRight className="size-3" />
                                <span className="rounded bg-surface-tertiary px-1.5 py-0.5 font-mono text-foreground">
                                  {nodeNameById(snapshot, hopId)}
                                </span>
                              </span>
                            ))}
                            <ArrowRight className="size-3 text-muted" />
                            <span className="rounded bg-surface-secondary px-1.5 py-0.5 font-mono text-foreground">
                              {sameNode
                                ? conn.listenAddr
                                : `${nodeNameById(snapshot, conn.listenNodeId)} · ${conn.listenAddr}`}
                            </span>
                          </div>
                        </Table.Cell>

                        <Table.Cell>
                          <div className="flex flex-col gap-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <Chip color="default" size="sm" variant="soft">
                                {transportSummary(conn, t)}
                              </Chip>
                              {!sameNode ? (
                                <span className="font-mono text-[11px] text-muted">
                                  {protocolSummary(snapshot, conn, t)}
                                </span>
                              ) : null}
                            </div>
                          </div>
                        </Table.Cell>

                        <Table.Cell>
                          <div className="whitespace-nowrap font-mono text-xs text-foreground">
                            ↑{formatRate(traffic.uplinkRateBps)} ↓{formatRate(traffic.downlinkRateBps)}
                          </div>
                          <div className="font-mono text-[11px] text-muted">
                            {formatBytes(traffic.uplinkBytes + traffic.downlinkBytes)}
                          </div>
                        </Table.Cell>

                        <Table.Cell className="text-end">
                          <div className="flex items-center justify-end gap-1">
                            <Tooltip delay={300}>
                              <Button
                                isIconOnly
                                aria-label={t("common.locate")}
                                size="sm"
                                variant="ghost"
                                onPress={() => onLocate(conn)}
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
                                onPress={() => onEdit(conn.id)}
                              >
                                <Pencil className="size-4" />
                              </Button>
                              <Tooltip.Content>{t("common.edit")}</Tooltip.Content>
                            </Tooltip>
                            <Tooltip delay={300}>
                              <Button
                                isIconOnly
                                aria-label={t("common.delete")}
                                size="sm"
                                variant="ghost"
                                onPress={() => void onDelete(conn.id)}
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
    </div>
  );
}
