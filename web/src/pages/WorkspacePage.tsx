import { AppWindow, FolderOpen, LayoutGrid, Monitor, Radio, Search, SquareTerminal, X } from "lucide-react";
import { useState, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent, type MouseEvent as ReactMouseEvent } from "react";
import ContextMenu, { type ContextMenuEntry } from "../components/ContextMenu";
import { deviceAccentColor } from "../fileKinds";
import { useI18n } from "../i18n";
import {
  desktopWorkArea,
  filesAvailable,
  screenAvailable,
  terminalAvailable,
  useTerminals,
} from "../terminals";
import type { Node, Snapshot } from "../types";

function sortedNodes(snapshot: Snapshot): Node[] {
  return [...snapshot.nodes].sort((left, right) => {
    if (left.id === snapshot.selfId) return -1;
    if (right.id === snapshot.selfId) return 1;
    return left.name.localeCompare(right.name);
  });
}

/**
 * The workspace is one desktop for the whole mesh. Every device sits on it
 * as an icon; windows from any device float above it and the taskbar
 * (rendered by TerminalLayer) launches and switches between them.
 */
export default function WorkspacePage({ snapshot }: { snapshot: Snapshot }) {
  const { t } = useI18n();
  const { windows, broadcasting, open, tile, setBroadcasting, closeAll, openLauncher } = useTerminals();
  const [selected, setSelected] = useState<string | null>(null);
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; node?: Node } | null>(null);
  const nodes = sortedNodes(snapshot);
  const broadcastCount = windows.filter((item) => item.kind === "terminal" && item.broadcast).length;

  const tileAll = () => {
    const area = desktopWorkArea();
    tile({ left: area.left, top: area.top, width: area.width, height: area.height });
  };

  const openDevice = (node: Node) => {
    if (filesAvailable(snapshot, node.id)) open(node.id, "files");
    else if (terminalAvailable(snapshot, node.id)) open(node.id, "terminal");
  };

  const deviceItems = (node: Node): ContextMenuEntry[] => [
    {
      label: t("launcher.nativeFiles"),
      icon: <FolderOpen className="size-3.5" />,
      disabled: !filesAvailable(snapshot, node.id),
      run: () => open(node.id, "files"),
    },
    {
      label: t("launcher.nativeTerminal"),
      icon: <SquareTerminal className="size-3.5" />,
      disabled: !terminalAvailable(snapshot, node.id),
      run: () => open(node.id, "terminal"),
    },
    null,
    {
      label: t("launcher.sectionApps"),
      icon: <AppWindow className="size-3.5" />,
      disabled: !screenAvailable(snapshot, node.id),
      run: () => openLauncher(node.id),
    },
    {
      label: t("launcher.desktop"),
      icon: <Monitor className="size-3.5" />,
      disabled: !screenAvailable(snapshot, node.id),
      run: () => open(node.id, "screen"),
    },
  ];

  const desktopItems: ContextMenuEntry[] = [
    {
      label: t("launcher.button"),
      icon: <Search className="size-3.5" />,
      keys: "⌘K",
      run: () => openLauncher(),
    },
    ...(windows.length > 0
      ? [
          null,
          { label: t("workspace.tile"), icon: <LayoutGrid className="size-3.5" />, run: tileAll },
          {
            label: t("workspace.closeAll"),
            icon: <X className="size-3.5" />,
            danger: true,
            run: () => {
              setBroadcasting(false);
              closeAll();
            },
          },
        ]
      : []),
  ];

  const onContextMenu = (event: ReactMouseEvent<HTMLDivElement>) => {
    const target = event.target as HTMLElement;
    if (target.closest(".term-window, .os-taskbar, .os-menu, .launcher-backdrop, input, textarea")) return;
    event.preventDefault();
    const icon = target.closest<HTMLElement>("[data-device]");
    const node = icon ? nodes.find((item) => item.id === icon.dataset.device) : undefined;
    if (node) setSelected(node.id);
    setMenu({ at: { x: event.clientX, y: event.clientY }, node });
  };

  const onIconKey = (event: ReactKeyboardEvent<HTMLButtonElement>, node: Node) => {
    if (event.key === "Enter") {
      event.preventDefault();
      openDevice(node);
    }
  };

  return (
    <div
      className="desk-surface"
      onContextMenu={onContextMenu}
      onPointerDown={(event) => {
        if (!(event.target as HTMLElement).closest("[data-device]")) setSelected(null);
      }}
    >
      <div className="desk-icons" role="list">
        {nodes.map((node) => {
          const online = terminalAvailable(snapshot, node.id) || filesAvailable(snapshot, node.id);
          const self = node.id === snapshot.selfId;
          return (
            <button
              key={node.id}
              className={`desk-icon ${selected === node.id ? "desk-icon-selected" : ""} ${online ? "" : "desk-icon-offline"}`}
              data-device={node.id}
              role="listitem"
              title={node.meshIp ? `${node.name} · ${node.meshIp}` : node.name}
              type="button"
              onClick={() => setSelected(node.id)}
              onDoubleClick={() => openDevice(node)}
              onKeyDown={(event) => onIconKey(event, node)}
            >
              <span className="desk-icon-art" style={{ "--device": deviceAccentColor(node.id) } as CSSProperties}>
                <Monitor className="size-7" strokeWidth={1.5} />
                <span className={`desk-icon-status ${online ? "desk-icon-status-on" : ""}`} />
              </span>
              <span className="desk-icon-label">{self ? `${node.name} · ${t("common.self")}` : node.name}</span>
            </button>
          );
        })}
      </div>

      {broadcasting ? (
        <div className="desk-broadcast" role="status">
          <Radio className="size-3.5" />
          <span>{t("workspace.broadcastHint", { count: broadcastCount })}</span>
          <button type="button" onClick={() => setBroadcasting(false)}>
            {t("workspace.broadcastStop")}
          </button>
        </div>
      ) : null}

      {menu ? (
        <ContextMenu
          anchor={menu.at}
          header={menu.node?.name}
          items={menu.node ? deviceItems(menu.node) : desktopItems}
          label={menu.node?.name ?? t("workspace.title")}
          onClose={() => setMenu(null)}
        />
      ) : null}
    </div>
  );
}
