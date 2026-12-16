import { Spinner } from "@heroui/react";
import { useEffect, useMemo, type ReactNode } from "react";
import EditorWindow from "../components/EditorWindow";
import ErrorBoundary from "../components/ErrorBoundary";
import FilesWindow from "../components/FilesWindow";
import PreviewWindow from "../components/PreviewWindow";
import ScreenWindow from "../components/ScreenWindow";
import { windowName } from "../components/TerminalLayer";
import TerminalWindow from "../components/TerminalWindow";
import { detectShellPlatform, markDesktopShell } from "../desktopEnv";
import { isMacPlatform, shellInvoke, shellMainCommand } from "../desktopShell";
import { useI18n } from "../i18n";
import { nodeNameById } from "../lib";
import { useShortcuts } from "../shortcuts";
import { TerminalsProvider, useTerminals, type DeskWindowKind, type TerminalWindowState } from "../terminals";
import type { NavPage } from "../types";
import { useLiveSnapshot } from "../useLiveSnapshot";

const KINDS: DeskWindowKind[] = ["terminal", "files", "editor", "preview", "screen"];

function windowFromQuery(): TerminalWindowState | null {
  const query = new URLSearchParams(window.location.search);
  const kind = query.get("kind") as DeskWindowKind | null;
  const nodeId = query.get("node");
  if (!kind || !KINDS.includes(kind) || !nodeId) return null;
  const optional = (key: string) => query.get(key) || undefined;
  return {
    id: "popout",
    kind,
    nodeId,
    path: optional("path"),
    filePath: optional("filePath"),
    fileName: optional("fileName"),
    windowId: optional("windowId"),
    windowTitle: optional("windowTitle"),
    windowApp: optional("windowApp"),
    windowIcon: optional("windowIcon"),
    x: 0,
    y: 0,
    width: window.innerWidth,
    height: window.innerHeight,
    z: 1,
    minimized: false,
    maximized: false,
    broadcast: false,
  };
}

const closeSelf = () => shellInvoke("portrait:window:close");
const toMain = (command: object) => () => shellMainCommand(command);
const navigate = (page: NavPage) => toMain({ type: "navigate", page });

/** A single workspace window filling its own native window. */
export default function PopoutApp() {
  const initial = useMemo(windowFromQuery, []);
  useEffect(() => markDesktopShell(detectShellPlatform()), []);
  useEffect(() => {
    if (!initial) return;
    let second = 0;
    const first = requestAnimationFrame(() => {
      second = requestAnimationFrame(() => shellInvoke("portrait:window:ready"));
    });
    return () => {
      cancelAnimationFrame(first);
      if (second) cancelAnimationFrame(second);
    };
  }, [initial]);

  useShortcuts({
    "nav.topology": navigate("topology"),
    "nav.machines": navigate("machines"),
    "nav.connections": navigate("connections"),
    "nav.workspace": navigate("workspace"),
    "nav.plugins": navigate("plugins"),
    "nav.settings": navigate("settings"),
    launcher: toMain({ type: "launcher" }),
    addMachine: toMain({ type: "open-join" }),
    newConnection: toMain({ type: "open-connection" }),
    shortcuts: toMain({ type: "shortcuts" }),
    // macOS closes through the native "Close Window" menu item.
    closeWindow: () => (isMacPlatform ? false : closeSelf()),
  });

  useEffect(() => {
    if (!initial) closeSelf();
  }, [initial]);
  if (!initial) return null;
  return (
    <TerminalsProvider host="native" initialWindows={[initial]} onCloseWindow={closeSelf}>
      <PopoutWindow fallback={initial} />
    </TerminalsProvider>
  );
}

function PopoutWindow({ fallback }: { fallback: TerminalWindowState }) {
  const { t } = useI18n();
  const { snapshot } = useLiveSnapshot();
  const { windows } = useTerminals();
  const state = windows[0] ?? fallback;

  const title = snapshot ? `${windowName(state, t)} — ${nodeNameById(snapshot, state.nodeId)}` : "";
  useEffect(() => {
    if (!title) return;
    document.title = title;
    shellInvoke(`portrait:window:title:${title}`);
  }, [title]);

  let content: ReactNode;
  if (!snapshot) {
    content = (
      <div className="popout-loading desktop-drag-region">
        <Spinner size="sm" />
      </div>
    );
  } else {
    switch (state.kind) {
      case "files":
        content = <FilesWindow snapshot={snapshot} state={state} />;
        break;
      case "editor":
        content = <EditorWindow snapshot={snapshot} state={state} />;
        break;
      case "preview":
        content = <PreviewWindow snapshot={snapshot} state={state} />;
        break;
      case "screen":
        content = <ScreenWindow snapshot={snapshot} state={state} />;
        break;
      default:
        content = <TerminalWindow snapshot={snapshot} state={state} />;
    }
  }
  return (
    <div className="popout-root">
      <ErrorBoundary>{content}</ErrorBoundary>
    </div>
  );
}
