import { Button, Chip, EmptyState, SearchField, Switch, Table, Tabs, Tooltip } from "@heroui/react";
import { ArrowRight, Crosshair, Pencil, Plus, Trash2 } from "lucide-react";
import { useMemo, useState } from "react";
import { useI18n } from "../i18n";
import {
  formatBytes,
  formatRate,
  hasWireRule,
  nodeNameById,
  portById,
  portShortDisplay,
  ruleSummary,
  wireTraffic,
  wireProtocolSummary,
  wireTransportSummary,
} from "../lib";
import type { Snapshot, Wire } from "../types";

interface ConnectionsPageProps {
  snapshot: Snapshot;
  onNewWire: () => void;
  onEditWire: (wireId: string) => void;
  onLocateWire: (wire: Wire) => void;
  onToggleWire: (wire: Wire, enabled: boolean) => Promise<void>;
  onDeleteWire: (wireId: string) => Promise<void>;
}

export default function ConnectionsPage({
  snapshot,
  onNewWire,
  onEditWire,
  onLocateWire,
  onToggleWire,
  onDeleteWire,
}: ConnectionsPageProps) {
  const { t } = useI18n();
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<"all" | "enabled" | "multihop" | "rules">("all");

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return snapshot.wires.filter((wire) => {
      if (filter === "enabled" && !wire.enabled) return false;
      if (filter === "multihop" && !(wire.viaNodeIds && wire.viaNodeIds.length > 0)) return false;
      if (filter === "rules" && !hasWireRule(wire)) return false;
      if (!needle) return true;
      const srcNode = nodeNameById(snapshot, wire.sourceNodeId);
      const dstNode = nodeNameById(snapshot, wire.targetNodeId);
      const srcPort = portShortDisplay(portById(snapshot, wire.sourcePortId), t);
      const dstPort = portShortDisplay(portById(snapshot, wire.targetPortId), t);
      const transport = wireTransportSummary(snapshot, wire, t);
      const protocol = wireProtocolSummary(snapshot, wire, t);
      const rule = ruleSummary(wire, t);
      return [wire.name ?? "", wire.id, srcNode, dstNode, srcPort, dstPort, transport, protocol, rule]
        .join(" ")
        .toLowerCase()
        .includes(needle);
    });
  }, [filter, query, snapshot, t]);

  return (
    <div className="mx-auto flex w-full max-w-[1440px] flex-col gap-5 px-4 py-6 sm:px-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-xl font-semibold tracking-tight text-foreground">{t("routes.title")}</h1>
        <Button size="sm" variant="primary" onPress={onNewWire}>
          <Plus className="size-4" />
          {t("routes.newWire")}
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
              <Tabs.Tab id="rules">
                {t("routes.filterRules")}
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
              <Table.Column isRowHeader>{t("routes.colWire")}</Table.Column>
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
              {(wire) => {
                    const srcPort = portById(snapshot, wire.sourcePortId);
                    const dstPort = portById(snapshot, wire.targetPortId);
                    const traffic = wireTraffic(snapshot, wire.id);
                    const hops = wire.viaNodeIds ?? [];
                    const sameNode = wire.sourceNodeId === wire.targetNodeId;

                    return (
                      <Table.Row id={wire.id}>
                        <Table.Cell>
                          <div className="flex items-center gap-3">
                            <Switch
                              aria-label={wire.name || wire.id}
                              isSelected={wire.enabled}
                              size="sm"
                              onChange={(next) => void onToggleWire(wire, next)}
                            >
                              <Switch.Control>
                                <Switch.Thumb />
                              </Switch.Control>
                            </Switch>
                            <div className="min-w-0">
                              <Button
                                className="h-auto min-w-0 justify-start px-0 py-0 text-sm font-medium"
                                variant="ghost"
                                onPress={() => onEditWire(wire.id)}
                              >
                                {wire.name || `${nodeNameById(snapshot, wire.targetNodeId)} → ${nodeNameById(snapshot, wire.sourceNodeId)}`}
                              </Button>
                              {wire.priority !== 100 ? (
                                <div className="font-mono text-[11px] text-muted">P{wire.priority}</div>
                              ) : null}
                            </div>
                          </div>
                        </Table.Cell>

                        <Table.Cell>
                          <div className="flex flex-wrap items-center gap-1.5 text-xs">
                            <span className="rounded bg-surface-secondary px-1.5 py-0.5 font-mono text-foreground">
                              {nodeNameById(snapshot, wire.targetNodeId)} · {portShortDisplay(dstPort, t)}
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
                                ? portShortDisplay(srcPort, t)
                                : `${nodeNameById(snapshot, wire.sourceNodeId)} · ${portShortDisplay(srcPort, t)}`}
                            </span>
                          </div>
                        </Table.Cell>

                        <Table.Cell>
                          <div className="flex flex-col gap-1">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <Chip color="default" size="sm" variant="soft">
                                {wireTransportSummary(snapshot, wire, t)}
                              </Chip>
                              {!sameNode ? (
                                <span className="font-mono text-[11px] text-muted">
                                  {wireProtocolSummary(snapshot, wire, t)}
                                </span>
                              ) : null}
                            </div>
                            <span className="text-xs text-muted">{ruleSummary(wire, t)}</span>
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
                                onPress={() => onLocateWire(wire)}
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
                                onPress={() => onEditWire(wire.id)}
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
                                onPress={() => void onDeleteWire(wire.id)}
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
