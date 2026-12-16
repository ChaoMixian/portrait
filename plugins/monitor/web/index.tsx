import { Alert, Button, Chip, Description, EmptyState, Meter, Modal, Spinner, Table } from "@heroui/react";
import { Activity, Monitor } from "lucide-react";
import { createRoot } from "react-dom/client";
import { useState } from "react";
import { createTranslator } from "../../../packages/plugin-ui/i18n";
import { usePortraitResources, type PluginNode } from "../../../packages/plugin-ui/react";
import { platformName, pluginStatus } from "../../../packages/plugin-ui/status";
import { monitorMessages } from "./i18n";

interface Sample {
  time: number;
  cpu: number | null;
  memory: number;
}

interface Metrics {
  cpu: number | null;
  cpuCount: number;
  totalMemory: number;
  freeMemory: number;
  uptime: number;
  platform: string;
  arch: string;
  history: Sample[];
}

function data(node: PluginNode) {
  const resource = node.resources.find((item) => item.plugin === "monitor" && item.type === "system-metrics");
  return { resource, metrics: resource?.value as Metrics | undefined };
}

const gib = (bytes: number) => (bytes / 1073741824).toFixed(1) + " GiB";

function MonitorPage() {
  const { context, view, error } = usePortraitResources();
  const locale = context.locale || "en-US";
  const t = createTranslator(locale, monitorMessages);
  const [selected, setSelected] = useState<string | null>(null);
  const nodes = view?.nodes || [];
  const reporting = nodes.filter((node) => {
    const { resource } = data(node);
    return resource && !resource.stale && !node.error;
  }).length;
  const selectedNode = nodes.find((node) => node.node === selected);
  const selectedData = selectedNode ? data(selectedNode) : undefined;
  const time = (value: number) => new Intl.DateTimeFormat(locale, { hour: "2-digit", minute: "2-digit", second: "2-digit" }).format(value);
  const duration = (seconds: number) => {
    const days = Math.floor(seconds / 86400);
    const hours = Math.floor(seconds / 3600) % 24;
    const minutes = Math.floor(seconds / 60) % 60;
    return days ? t("durationDays", { days, hours }) : t("durationHours", { hours, minutes });
  };

  return (
    <main className="flex h-dvh min-h-[620px] flex-col gap-4 overflow-y-auto px-4 py-5 sm:px-6">
      <div className="flex shrink-0 flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-foreground">{t("title")}</h1>
          <Description className="mt-1">{t("description")}</Description>
        </div>
        <Chip size="sm" variant="soft" color={reporting ? "success" : "default"}>{t("reporting", { active: reporting, total: nodes.length })}</Chip>
      </div>

      {error && (
        <Alert status="warning">
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Title>{t("refreshError")}</Alert.Title>
            <Alert.Description>{t("refreshWaiting")}</Alert.Description>
          </Alert.Content>
        </Alert>
      )}

      {!view ? (
        <div className="flex min-h-0 flex-1 items-center justify-center p-6"><Spinner aria-label={t("loading")} /></div>
      ) : (
        <Table key={locale} className="[--radius:6.4px] [--radius-2xl:16px]">
          <Table.ScrollContainer>
            <Table.Content aria-label={t("devicePerformance")} className="w-full">
                  <Table.Header>
                    <Table.Column isRowHeader>{t("device")}</Table.Column>
                    <Table.Column>{t("system")}</Table.Column>
                    <Table.Column>{t("status")}</Table.Column>
                    <Table.Column>CPU</Table.Column>
                    <Table.Column>{t("memory")}</Table.Column>
                    <Table.Column>{t("uptime")}</Table.Column>
                    <Table.Column>{t("sampled")}</Table.Column>
                  </Table.Header>
                  <Table.Body items={nodes} renderEmptyState={() => (
                    <EmptyState className="flex h-40 w-full flex-col items-center justify-center gap-2 p-8">
                      <div className="flex items-center gap-2"><Monitor className="size-4 shrink-0 text-muted" /><p>{t("waitingTitle")}</p></div>
                      <Description>{t("waitingDescription")}</Description>
                    </EmptyState>
                  )}>
                    {(node) => {
                      const { resource, metrics } = data(node);
                      const stale = !!node.error || !!resource?.stale;
                      const status = pluginStatus(node.instances.find((instance) => instance.plugin === "monitor"), locale, !!node.error);
                      const memory = metrics ? (metrics.totalMemory - metrics.freeMemory) / metrics.totalMemory * 100 : 0;
                      return (
                        <Table.Row id={node.node}>
                          <Table.Cell>
                            <Button size="sm" variant="ghost" onPress={() => setSelected(node.node)} isDisabled={!metrics}>
                              <Monitor className="size-4" />{node.name}
                            </Button>
                          </Table.Cell>
                          <Table.Cell><span className="whitespace-nowrap text-sm">{platformName(node.platform || metrics?.platform)}</span></Table.Cell>
                          <Table.Cell>
                            <Chip size="sm" variant="soft" color={stale ? "default" : status.color}>{stale ? t("stale") : status.label}</Chip>
                          </Table.Cell>
                          <Table.Cell>
                            {metrics?.cpu != null ? <Meter size="sm" value={metrics.cpu} aria-label={node.name + " CPU"}><Meter.Output /><Meter.Track><Meter.Fill /></Meter.Track></Meter> : <span className="text-muted">—</span>}
                          </Table.Cell>
                          <Table.Cell>
                            {metrics ? <Meter size="sm" value={memory} aria-label={t("memoryLabel", { device: node.name })}><div className="flex items-center justify-between gap-3"><span className="whitespace-nowrap text-xs text-muted">{gib(metrics.totalMemory - metrics.freeMemory)} / {gib(metrics.totalMemory)}</span><Meter.Output /></div><Meter.Track><Meter.Fill /></Meter.Track></Meter> : "—"}
                          </Table.Cell>
                          <Table.Cell><span className="whitespace-nowrap text-sm">{metrics ? duration(metrics.uptime) : "—"}</span></Table.Cell>
                          <Table.Cell><span className="whitespace-nowrap text-xs text-muted">{resource ? time(resource.updatedAt) : "—"}</span></Table.Cell>
                        </Table.Row>
                      );
                    }}
                  </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table>
      )}

      <Description className="shrink-0">{t("offlineDescription")}</Description>

      <Modal.Backdrop isOpen={!!selectedData?.metrics} onOpenChange={(open) => { if (!open) setSelected(null); }}>
        <Modal.Container size="lg">
          <Modal.Dialog>
            <Modal.CloseTrigger />
            <Modal.Header>
              <Modal.Icon><Activity className="size-5" /></Modal.Icon>
              <Modal.Heading>{selectedNode?.name} · {t("recentSamples")}</Modal.Heading>
            </Modal.Header>
            <Modal.Body>
              <Description>{t("recentSamplesDescription")}</Description>
              <Table key={locale}><Table.ScrollContainer><Table.Content aria-label={t("sampleHistory")}>
                <Table.Header><Table.Column isRowHeader>{t("time")}</Table.Column><Table.Column>CPU</Table.Column><Table.Column>{t("memory")}</Table.Column></Table.Header>
                <Table.Body items={(selectedData?.metrics?.history || []).slice(-20).reverse()}>
                  {(sample) => <Table.Row id={sample.time}><Table.Cell>{time(sample.time)}</Table.Cell><Table.Cell>{sample.cpu === null ? "—" : `${sample.cpu.toFixed(1)}%`}</Table.Cell><Table.Cell>{sample.memory.toFixed(1)}%</Table.Cell></Table.Row>}
                </Table.Body>
              </Table.Content></Table.ScrollContainer></Table>
            </Modal.Body>
            <Modal.Footer><Button variant="secondary" onPress={() => setSelected(null)}>{t("close")}</Button></Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </Modal.Backdrop>
    </main>
  );
}

createRoot(document.getElementById("root")!).render(<MonitorPage />);
