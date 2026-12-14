import {
  AppWindow,
  ChevronDown,
  ChevronUp,
  ChevronsDown,
  FolderOpen,
  LayoutGrid,
  Maximize2,
  Minimize2,
  Minus,
  PanelLeft,
  PanelRight,
  PanelsTopLeft,
  Radio,
  X,
} from "lucide-react";
import { useEffect, useRef, useState, type WheelEvent as ReactWheelEvent } from "react";
import { deviceAccentColor } from "../fileKinds";
import { inOverlay } from "../focus";
import { useI18n, type Translator } from "../i18n";
import { nodeNameById } from "../lib";
import { snapRect } from "../snap";
import {
  desktopWorkArea,
  filesAvailable,
  screenAvailable,
  terminalAvailable,
  useTerminals,
  type TerminalWindowState,
} from "../terminals";
import type { Snapshot } from "../types";
import ContextMenu, { type ContextMenuEntry } from "./ContextMenu";
import EditorWindow from "./EditorWindow";
import ErrorBoundary from "./ErrorBoundary";
import FilesWindow from "./FilesWindow";
import LauncherModal from "./LauncherModal";
import PreviewWindow from "./PreviewWindow";
import ScreenWindow from "./ScreenWindow";
import TerminalWindow from "./TerminalWindow";
import WindowIcon from "./WindowIcon";

/** What a window is called on the taskbar: its app, file or folder, never just the device. */
function windowName(item: TerminalWindowState, t: Translator): string {
  switch (item.kind) {
    case "editor":
    case "preview":
      return item.fileName || item.filePath?.split(/[\\/]/).pop() || t("editor.untitled");
    case "files": {
      const folder = item.path?.split(/[\\/]/).filter(Boolean).pop();
      return folder || t("launcher.nativeFiles");
    }
    case "screen":
      return item.windowId ? item.windowApp || item.windowTitle || t("screen.fusionWindow") : t("launcher.desktop");
    default:
      return t("launcher.nativeTerminal");
  }
}

export default function TerminalLayer({
  snapshot,
  desktop,
}: {
  snapshot: Snapshot;
  desktop: boolean;
}) {
  const { t } = useI18n();
  const {
    windows,
    snapPreview,
    focus,
    update,
    close,
    snapWindow,
    tile,
    broadcasting,
    setBroadcasting,
    showDesktop,
    launcher,
    toggleLauncher,
    closeLauncher,
    openLauncher,
    open,
  } = useTerminals();
  const [taskMenu, setTaskMenu] = useState<{
    item: TerminalWindowState;
    anchor: { x: number; y: number; width: number; height: number };
  } | null>(null);
  const topZ = windows.reduce((max, item) => (item.minimized ? max : Math.max(max, item.z)), -1);
  const previewRect = snapPreview ? snapRect(snapPreview, desktopWorkArea()) : null;
  const multiDevice = snapshot.nodes.length > 1;
  const terminalCount = windows.filter((item) => item.kind === "terminal").length;
  const devices = [...snapshot.nodes].sort((left, right) => {
    if (left.id === snapshot.selfId) return -1;
    if (right.id === snapshot.selfId) return 1;
    return left.name.localeCompare(right.name);
  });
  const [expanded, setExpanded] = useState(false);
  const [peeking, setPeeking] = useState(false);
  const [, setLayoutTick] = useState(0);
  const scrollRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    setExpanded(false);
    setPeeking(false);
  }, [desktop]);

  useEffect(() => {
    const panel = document.querySelector(".app-workspace");
    if (!panel) return;
    const place = () => {
      const rect = panel.getBoundingClientRect();
      const center = rect.left + rect.width / 2;
      const maxHalf = Math.max(120, Math.min(rect.width / 2 - 12, center - 12, window.innerWidth - center - 12));
      document.documentElement.style.setProperty("--taskbar-center", `${center}px`);
      document.documentElement.style.setProperty("--taskbar-max-width", `${Math.floor(maxHalf * 2)}px`);
      setLayoutTick((tick) => tick + 1);
    };
    place();
    const observer = new ResizeObserver(place);
    observer.observe(panel);
    window.addEventListener("resize", place);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", place);
    };
  }, [desktop]);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (!(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== "k") return;
      if (inOverlay(event.target) && !launcher.open) return;
      event.preventDefault();
      toggleLauncher();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [launcher.open, toggleLauncher]);

  const taskMenuItems = (item: TerminalWindowState): ContextMenuEntry[] => [
    item.minimized
      ? { label: t("terminal.restore"), icon: <Maximize2 className="size-3.5" />, run: () => focus(item.id) }
      : {
          label: t("terminal.minimize"),
          icon: <Minus className="size-3.5" />,
          run: () => update(item.id, { minimized: true }),
        },
    item.maximized
      ? {
          label: t("terminal.restore"),
          icon: <Minimize2 className="size-3.5" />,
          run: () => update(item.id, { maximized: false, snap: null }),
        }
      : { label: t("terminal.maximize"), icon: <Maximize2 className="size-3.5" />, run: () => snapWindow(item.id, "max") },
    null,
    {
      label: t("workspace.snapLeft"),
      icon: <PanelLeft className="size-3.5" />,
      disabled: item.snap === "left",
      run: () => snapWindow(item.id, "left"),
    },
    {
      label: t("workspace.snapRight"),
      icon: <PanelRight className="size-3.5" />,
      disabled: item.snap === "right",
      run: () => snapWindow(item.id, "right"),
    },
    null,
    { label: t("common.close"), icon: <X className="size-3.5" />, danger: true, run: () => close(item.id) },
  ];

  const autoHide = !desktop;
  const dockCollapsed = autoHide && !expanded && !peeking && !launcher.open && !taskMenu;
  const handleDockWheel = (event: ReactWheelEvent<HTMLDivElement>) => {
    const el = scrollRef.current;
    if (!el || el.scrollWidth <= el.clientWidth) return;
    if (Math.abs(event.deltaY) <= Math.abs(event.deltaX)) return;
    event.preventDefault();
    el.scrollLeft += event.deltaY;
  };

  return (
    <>
      {previewRect ? (
        <div
          aria-hidden
          className="wm-snap-preview"
          style={{ left: previewRect.x, top: previewRect.y, width: previewRect.width, height: previewRect.height }}
        />
      ) : null}
      {windows.map((item) => {
        let win: React.ReactNode;
        switch (item.kind) {
          case "files":
            win = <FilesWindow snapshot={snapshot} state={item} />;
            break;
          case "editor":
            win = <EditorWindow snapshot={snapshot} state={item} />;
            break;
          case "preview":
            win = <PreviewWindow snapshot={snapshot} state={item} />;
            break;
          case "screen":
            win = <ScreenWindow snapshot={snapshot} state={item} />;
            break;
          default:
            win = <TerminalWindow snapshot={snapshot} state={item} />;
            break;
        }
        return <ErrorBoundary key={item.id}>{win}</ErrorBoundary>;
      })}
      {autoHide ? (
        <>
          {dockCollapsed ? (
            <div aria-hidden className="os-taskbar-reveal" onPointerEnter={() => setPeeking(true)} />
          ) : null}
          <button
            aria-expanded={!dockCollapsed}
            aria-label={t("workspace.expandDock")}
            className={`os-taskbar-handle ${dockCollapsed ? "" : "os-taskbar-handle-hidden"}`}
            tabIndex={dockCollapsed ? 0 : -1}
            title={t("workspace.expandDock")}
            type="button"
            onClick={() => setExpanded(true)}
          >
            <ChevronUp className="size-3.5" />
            {windows.length > 0 ? <span className="os-taskbar-handle-count">{windows.length}</span> : null}
          </button>
        </>
      ) : null}
        <nav
          aria-label={t("workspace.title")}
          className={`os-taskbar ${dockCollapsed ? "os-taskbar-hidden" : ""}`}
          onPointerEnter={() => autoHide && setPeeking(true)}
          onPointerLeave={() => autoHide && !taskMenu && setPeeking(false)}
        >
          <button
            aria-pressed={launcher.open}
            className={`os-task-btn os-task-start ${launcher.open ? "os-task-btn-on" : ""}`}
            title={t("launcher.openHint")}
            type="button"
            onClick={toggleLauncher}
          >
            <LayoutGrid className="size-4" />
          </button>
          <span aria-hidden className="os-task-sep" />
          <div ref={scrollRef} className="os-task-scroll" onWheel={handleDockWheel}>
          <div className="os-task-devices">
            {devices.map((node) => {
              const term = terminalAvailable(snapshot, node.id);
              const files = filesAvailable(snapshot, node.id);
              const apps = screenAvailable(snapshot, node.id);
              const count = windows.filter((item) => item.nodeId === node.id).length;
              return (
                <span key={node.id} className={`os-task-device-group ${term || files ? "" : "os-task-device-off"}`}>
                  <button
                    className="os-task-device-name"
                    disabled={!term}
                    title={term ? t("terminal.openOn", { node: node.name }) : t("terminal.unavailable")}
                    type="button"
                    onClick={() => open(node.id, "terminal")}
                  >
                    <span className="os-task-device-dot" style={{ background: term ? deviceAccentColor(node.id) : undefined }} />
                    <span className="truncate">{node.name}</span>
                    {count > 0 ? <span className="os-task-device-count">{count}</span> : null}
                  </button>
                  <button
                    aria-label={t("files.openOn", { node: node.name })}
                    className="os-task-device-btn"
                    disabled={!files}
                    title={t("files.openOn", { node: node.name })}
                    type="button"
                    onClick={() => open(node.id, "files")}
                  >
                    <FolderOpen className="size-3.5" />
                  </button>
                  <button
                    aria-label={t("launcher.appsOn", { node: node.name })}
                    className="os-task-device-btn"
                    disabled={!apps}
                    title={apps ? t("launcher.appsOn", { node: node.name }) : t("screen.unavailable")}
                    type="button"
                    onClick={() => openLauncher(node.id)}
                  >
                    <AppWindow className="size-3.5" />
                  </button>
                </span>
              );
            })}
          </div>
          {windows.length > 0 ? <span aria-hidden className="os-task-sep" /> : null}
          <div className="os-task-windows">
            {windows.map((item) => {
              const active = !item.minimized && item.z === topZ;
              const name = windowName(item, t);
              const device = nodeNameById(snapshot, item.nodeId);
              return (
                <button
                  key={item.id}
                  className={`os-task-item ${active ? "os-task-item-active" : ""} ${item.minimized ? "os-task-item-min" : ""}`}
                  title={`${name} · ${device}`}
                  type="button"
                  onClick={() => {
                    if (active) update(item.id, { minimized: true });
                    else focus(item.id);
                  }}
                  onContextMenu={(event) => {
                    event.preventDefault();
                    event.stopPropagation();
                    const rect = event.currentTarget.getBoundingClientRect();
                    setTaskMenu({ item, anchor: { x: rect.left, y: rect.top, width: rect.width, height: rect.height } });
                  }}
                >
                  <span className="os-task-icon">
                    <WindowIcon className="size-4" item={item} />
                    {multiDevice ? (
                      <span className="os-task-device" style={{ background: deviceAccentColor(item.nodeId) }} />
                    ) : null}
                  </span>
                  <span className="os-task-label">{name}</span>
                </button>
              );
            })}
          </div>
          </div>
          {windows.length > 0 || autoHide ? (
            <>
              <span aria-hidden className="os-task-sep" />
              {terminalCount > 1 ? (
                <button
                  aria-pressed={broadcasting}
                  className={`os-task-btn ${broadcasting ? "os-task-btn-broadcast" : ""}`}
                  title={broadcasting ? t("workspace.broadcastOn") : t("workspace.broadcast")}
                  type="button"
                  onClick={() => setBroadcasting(!broadcasting)}
                >
                  <Radio className="size-4" />
                </button>
              ) : null}
              {windows.length > 1 ? (
                <button
                  className="os-task-btn"
                  title={t("workspace.tile")}
                  type="button"
                  onClick={() => {
                    const area = desktopWorkArea();
                    tile({ left: area.left, top: area.top, width: area.width, height: area.height });
                  }}
                >
                  <PanelsTopLeft className="size-4" />
                </button>
              ) : null}
              {windows.length > 0 ? (
                <button className="os-task-btn" title={t("workspace.showDesktop")} type="button" onClick={showDesktop}>
                  <ChevronsDown className="size-4" />
                </button>
              ) : null}
              {autoHide ? (
                <button
                  aria-label={t("workspace.collapseDock")}
                  className="os-task-btn"
                  title={t("workspace.collapseDock")}
                  type="button"
                  onClick={() => {
                    setExpanded(false);
                    setPeeking(false);
                  }}
                >
                  <ChevronDown className="size-4" />
                </button>
              ) : null}
            </>
          ) : null}
        </nav>
      <LauncherModal
        initialNodeId={launcher.nodeId}
        open={launcher.open}
        snapshot={snapshot}
        onClose={closeLauncher}
      />
      {taskMenu ? (
        <ContextMenu
          anchor={taskMenu.anchor}
          header={`${windowName(taskMenu.item, t)} · ${nodeNameById(snapshot, taskMenu.item.nodeId)}`}
          items={taskMenuItems(taskMenu.item)}
          label={windowName(taskMenu.item, t)}
          point={false}
          onClose={() => setTaskMenu(null)}
        />
      ) : null}
    </>
  );
}
