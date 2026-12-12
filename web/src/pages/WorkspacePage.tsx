import { Button } from "@heroui/react";
import { FolderOpen, LayoutGrid, Monitor, Radio, SquareTerminal, X } from "lucide-react";
import { useRef } from "react";
import { useI18n } from "../i18n";
import { natTypeLabel } from "../lib";
import { filesAvailable, screenAvailable, terminalAvailable, useTerminals, workspaceRect } from "../terminals";
import type { Snapshot } from "../types";

/**
 * The workspace is the desktop for the whole mesh: a launcher for every
 * machine plus the window controls (tile, broadcast input) for the terminals
 * floating above it.
 */
export default function WorkspacePage({ snapshot }: { snapshot: Snapshot }) {
  const { t } = useI18n();
  const { windows, broadcasting, open, tile, setBroadcasting, closeAll } = useTerminals();
  const nodes = [...snapshot.nodes].sort((left, right) => {
    if (left.id === snapshot.selfId) return -1;
    if (right.id === snapshot.selfId) return 1;
    return left.name.localeCompare(right.name);
  });
  const openCount = (nodeId: string) => windows.filter((item) => item.nodeId === nodeId).length;
  const terminalCount = windows.filter((item) => item.kind === "terminal").length;
  const headerRef = useRef<HTMLDivElement>(null);
  const tileAll = () => {
    const area = workspaceRect();
    const bottom = headerRef.current?.getBoundingClientRect().bottom ?? area.top + 64;
    const top = Math.max(area.top, bottom - 4);
    tile({ left: area.left, top, width: area.width, height: area.top + area.height - top });
  };

  return (
    <div className="flex h-full flex-col">
      <div ref={headerRef} className="flex flex-col gap-2 pb-1">
      <div className="flex flex-wrap items-center gap-2 px-4 pt-3 sm:px-5">
        <h1 className="mr-2 text-xl font-semibold tracking-tight text-foreground">{t("workspace.title")}</h1>
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
          {nodes.map((node) => {
            const ready = terminalAvailable(snapshot, node.id);
            const count = openCount(node.id);
            const fs = filesAvailable(snapshot, node.id);
            const scr = screenAvailable(snapshot, node.id);
            return (
              <span key={node.id} className="workspace-launch-group">
                <button
                  className="workspace-launch"
                  disabled={!ready}
                  title={ready ? t("terminal.openOn", { node: node.name }) : t("terminal.unavailable")}
                  type="button"
                  onClick={() => open(node.id)}
                >
                  <span className={`workspace-dot ${ready ? "workspace-dot-on" : ""}`} />
                  <span className="truncate">{node.name}</span>
                  {count > 0 ? <span className="workspace-count">{count}</span> : null}
                </button>
                <button
                  aria-label={t("files.openOn", { node: node.name })}
                  className="workspace-launch workspace-launch-icon"
                  disabled={!fs}
                  title={fs ? t("files.openOn", { node: node.name }) : t("terminal.unavailable")}
                  type="button"
                  onClick={() => open(node.id, "files")}
                >
                  <FolderOpen className="size-3.5" />
                </button>
                <button
                  aria-label={t("screen.openOn", { node: node.name })}
                  className="workspace-launch workspace-launch-icon"
                  disabled={!scr}
                  title={scr ? t("screen.openOn", { node: node.name }) : t("screen.unavailable")}
                  type="button"
                  onClick={() => open(node.id, "screen")}
                >
                  <Monitor className="size-3.5" />
                </button>
              </span>
            );
          })}
        </div>
        <div className="flex items-center gap-1.5">
          <Button
            className={broadcasting ? "workspace-broadcast-on" : ""}
            isDisabled={terminalCount < 2}
            size="sm"
            variant={broadcasting ? "primary" : "secondary"}
            onPress={() => setBroadcasting(!broadcasting)}
          >
            <Radio className="size-4" />
            {broadcasting ? t("workspace.broadcastOn") : t("workspace.broadcast")}
          </Button>
          <Button isDisabled={windows.length === 0} size="sm" variant="secondary" onPress={tileAll}>
            <LayoutGrid className="size-4" />
            {t("workspace.tile")}
          </Button>
          <Button
            isIconOnly
            aria-label={t("workspace.closeAll")}
            isDisabled={windows.length === 0}
            size="sm"
            variant="ghost"
            onPress={() => {
              setBroadcasting(false);
              closeAll();
            }}
          >
            <X className="size-4" />
          </Button>
        </div>
      </div>

      {broadcasting ? (
        <div className="mx-4 rounded-[10px] bg-[color:var(--broadcast)]/12 px-3 py-2 text-xs text-foreground sm:mx-5">
          {t("workspace.broadcastHint", {
            count: windows.filter((item) => item.kind === "terminal" && item.broadcast).length,
          })}
        </div>
      ) : null}
      </div>

      {windows.length === 0 ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-5 px-6 pb-16 text-center">
          <SquareTerminal className="size-8 text-muted" strokeWidth={1.4} />
          <div>
            <div className="text-sm font-medium text-foreground">{t("workspace.emptyTitle")}</div>
            <div className="mt-1 text-xs text-muted">{t("workspace.emptyHint")}</div>
          </div>
          <div className="grid w-full max-w-3xl grid-cols-[repeat(auto-fill,minmax(180px,1fr))] gap-2.5">
            {nodes.map((node) => {
              const ready = terminalAvailable(snapshot, node.id);
              const fs = filesAvailable(snapshot, node.id);
              const scr = screenAvailable(snapshot, node.id);
              const telemetry = snapshot.telemetry?.[node.id];
              return (
                <div key={node.id} className={`workspace-card ${ready ? "" : "workspace-card-disabled"}`}>
                  <button
                    className="w-full text-left"
                    disabled={!ready}
                    type="button"
                    onClick={() => open(node.id)}
                  >
                    <span className="flex items-center gap-2">
                      <span className={`workspace-dot ${ready ? "workspace-dot-on" : ""}`} />
                      <span className="truncate text-sm font-semibold text-foreground">{node.name}</span>
                      {node.id === snapshot.selfId ? (
                        <span className="ml-auto text-[10px] text-muted">{t("common.self")}</span>
                      ) : null}
                    </span>
                    <span className="mt-1 block truncate text-left text-[11px] text-muted">
                      {ready
                        ? `${natTypeLabel(telemetry?.natType, t)} · ${node.meshIp ?? ""}`
                        : t("terminal.unavailable")}
                    </span>
                  </button>
                  <div className="mt-2.5 flex items-center gap-1 border-t border-foreground/6 pt-2">
                    <button
                      className="workspace-card-action"
                      disabled={!ready}
                      title={ready ? t("terminal.openOn", { node: node.name }) : t("terminal.unavailable")}
                      type="button"
                      onClick={() => open(node.id, "terminal")}
                    >
                      <SquareTerminal className="size-3.5" />
                    </button>
                    <button
                      className="workspace-card-action"
                      disabled={!fs}
                      title={fs ? t("files.openOn", { node: node.name }) : t("terminal.unavailable")}
                      type="button"
                      onClick={() => open(node.id, "files")}
                    >
                      <FolderOpen className="size-3.5" />
                    </button>
                    <button
                      className="workspace-card-action"
                      disabled={!scr}
                      title={scr ? t("screen.openOn", { node: node.name }) : t("screen.unavailable")}
                      type="button"
                      onClick={() => open(node.id, "screen")}
                    >
                      <Monitor className="size-3.5" />
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      ) : (
        <div className="flex-1" />
      )}
    </div>
  );
}
