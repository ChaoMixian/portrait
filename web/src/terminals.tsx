import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { snapRect, type SnapSide, type SnapZone, type WorkArea } from "./snap";
import { currentDesktopPrefs, inNativeShell, loadDesktopPrefs, shellPopoutWindow } from "./desktopShell";
import type { Snapshot } from "./types";

export type DeskWindowKind = "terminal" | "files" | "editor" | "preview" | "screen";

export interface OpenWindowOptions {
  path?: string;
  filePath?: string;
  fileName?: string;
  windowId?: string;
  windowTitle?: string;
  windowApp?: string;
  windowIcon?: string;
}

export interface TerminalWindowState {
  id: string;
  kind: DeskWindowKind;
  nodeId: string;
  /** Current directory of a file window. */
  path?: string;
  /** Target file path for editor/preview windows. */
  filePath?: string;
  /** Display file name for editor/preview windows. */
  fileName?: string;
  /** Target remote window ID for single-window fusion mode. */
  windowId?: string;
  /** Target remote window title for single-window fusion mode. */
  windowTitle?: string;
  /** Target remote app name for single-window fusion mode. */
  windowApp?: string;
  /** Icon URL of the remote app, shown in the titlebar and taskbar. */
  windowIcon?: string;
  x: number;
  y: number;
  width: number;
  height: number;
  z: number;
  minimized: boolean;
  maximized: boolean;
  /** Active snap tile, or null when free-floating. */
  snap?: SnapSide | null;
  /** Receives broadcast input while broadcasting is on. */
  broadcast: boolean;
}

export interface Rect {
  left: number;
  top: number;
  width: number;
  height: number;
}

type Sender = (data: Uint8Array<ArrayBuffer>) => void;

export interface LauncherState {
  open: boolean;
  nodeId?: string;
}

/** Where desk windows live: floating in the main window, or one per native window. */
type DeskHost = "main" | "native";

interface TerminalsContextValue {
  host: DeskHost;
  windows: TerminalWindowState[];
  launcher: LauncherState;
  openLauncher: (nodeId?: string) => void;
  toggleLauncher: () => void;
  closeLauncher: () => void;
  /** Minimizes every window, or restores them when all are minimized. */
  showDesktop: () => void;
  broadcasting: boolean;
  snapPreview: SnapZone | null;
  open: (nodeId: string, kind?: DeskWindowKind, options?: OpenWindowOptions) => void;
  close: (id: string) => void;
  closeAll: () => void;
  focus: (id: string) => void;
  update: (id: string, patch: Partial<TerminalWindowState>) => void;
  snapWindow: (id: string, zone: SnapZone | null) => void;
  setSnapPreview: (zone: SnapZone | null) => void;
  tile: (area: Rect) => void;
  setBroadcasting: (on: boolean) => void;
  /** Registers a window's input sink; returns the unregister function. */
  register: (id: string, send: Sender) => () => void;
  /** Delivers keystrokes typed into window `id`, fanning out when broadcasting. */
  input: (id: string, data: Uint8Array<ArrayBuffer>) => void;
}

const TerminalsContext = createContext<TerminalsContextValue | null>(null);
const STORAGE_KEY = "portrait.terminals.v1";
const GAP = 10;

let counter = 0;
const newId = () => `term-${Date.now().toString(36)}-${(counter += 1)}`;

function loadWindows(): TerminalWindowState[] {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    const parsed = raw ? (JSON.parse(raw) as TerminalWindowState[]) : [];
    return Array.isArray(parsed)
      ? parsed
          .filter((item) => item && typeof item.nodeId === "string")
          .map((item) => ({
            ...item,
            id: newId(),
            kind:
              item.kind === "files" ||
              item.kind === "screen" ||
              item.kind === "editor" ||
              item.kind === "preview"
                ? item.kind
                : "terminal",
            broadcast: item.broadcast !== false,
          }))
      : [];
  } catch {
    return [];
  }
}

export function TerminalsProvider({
  children,
  host = "main",
  initialWindows,
  onCloseWindow,
}: {
  children: ReactNode;
  host?: DeskHost;
  /** Windows to start with instead of the ones saved by the main window. */
  initialWindows?: TerminalWindowState[];
  /** Replaces closing for native hosts, where closing means closing the native window. */
  onCloseWindow?: (id: string) => void;
}) {
  const persist = host === "main";
  const [windows, setWindows] = useState<TerminalWindowState[]>(() => initialWindows ?? loadWindows());
  const [broadcasting, setBroadcasting] = useState(false);
  const [snapPreview, setSnapPreview] = useState<SnapZone | null>(null);
  const [launcher, setLauncher] = useState<LauncherState>({ open: false });
  const senders = useRef(new Map<string, Sender>());
  const windowsRef = useRef(windows);
  windowsRef.current = windows;
  const broadcastingRef = useRef(broadcasting);
  broadcastingRef.current = broadcasting;

  useEffect(() => {
    if (inNativeShell && host === "main") void loadDesktopPrefs();
  }, [host]);

  useEffect(() => {
    if (!persist) return;
    const timer = window.setTimeout(() => {
      try {
        window.localStorage.setItem(STORAGE_KEY, JSON.stringify(windows));
      } catch {
        // Ignore quota errors.
      }
    }, 300);
    return () => window.clearTimeout(timer);
  }, [persist, windows]);

  const topZ = (list: TerminalWindowState[]) => list.reduce((max, item) => Math.max(max, item.z), 0) + 1;

  const openEmbedded = useCallback((nodeId: string, kind: DeskWindowKind, options?: OpenWindowOptions) => {
    setWindows((list) => {
      // If opening the same file in editor/preview or the same fusion window, focus it instead of duplicating.
      if ((kind === "editor" || kind === "preview") && options?.filePath) {
        const existing = list.find(
          (item) => item.kind === kind && item.nodeId === nodeId && item.filePath === options.filePath,
        );
        if (existing) {
          const z = topZ(list);
          return list.map((item) => (item.id === existing.id ? { ...item, z, minimized: false } : item));
        }
      }
      if (kind === "screen" && options?.windowId) {
        const existing = list.find(
          (item) => item.kind === "screen" && item.nodeId === nodeId && item.windowId === options.windowId,
        );
        if (existing) {
          const z = topZ(list);
          return list.map((item) => (item.id === existing.id ? { ...item, z, minimized: false } : item));
        }
      }
      const offset = (list.length % 6) * 28;
      const baseWidth =
        kind === "screen"
          ? options?.windowId
            ? 840
            : 940
          : kind === "editor"
            ? 820
            : kind === "preview"
              ? 760
              : kind === "files"
                ? 780
                : 720;
      const baseHeight =
        kind === "screen"
          ? options?.windowId
            ? 620
            : 600
          : kind === "editor"
            ? 560
            : kind === "preview"
              ? 540
              : kind === "files"
                ? 500
                : 440;
      const width = Math.min(baseWidth, window.innerWidth - 48);
      const height = Math.min(baseHeight, window.innerHeight - 116);
      return [
        ...list,
        {
          id: newId(),
          kind,
          nodeId,
          path: options?.path,
          filePath: options?.filePath,
          fileName: options?.fileName,
          windowId: options?.windowId,
          windowTitle: options?.windowTitle,
          windowApp: options?.windowApp,
          windowIcon: options?.windowIcon,
          x: Math.max(24, (window.innerWidth - width) / 2 + offset),
          y: Math.max(48, (window.innerHeight - height) / 2 - 28 + offset),
          width,
          height,
          z: topZ(list),
          minimized: false,
          maximized: false,
          broadcast: kind === "terminal",
        },
      ];
    });
  }, []);

  const open = useCallback(
    (nodeId: string, kind: DeskWindowKind = "terminal", options?: OpenWindowOptions) => {
      if (!inNativeShell || host === "native") {
        if (inNativeShell) {
          shellPopoutWindow({ kind, nodeId, ...options });
        } else {
          openEmbedded(nodeId, kind, options);
        }
        return;
      }

      const loaded = currentDesktopPrefs();
      if (loaded) {
        if (loaded.windowMode === "native") shellPopoutWindow({ kind, nodeId, ...options });
        else openEmbedded(nodeId, kind, options);
        return;
      }

      // The first workspace action can happen before the shell preference
      // request finishes. Do not treat that startup state as embedded mode:
      // wait for the authoritative value and open in the requested host.
      void loadDesktopPrefs().then((settings) => {
        if (settings?.windowMode === "native") shellPopoutWindow({ kind, nodeId, ...options });
        else openEmbedded(nodeId, kind, options);
      });
    },
    [host, openEmbedded],
  );

  const close = useCallback(
    (id: string) => {
      if (onCloseWindow) {
        onCloseWindow(id);
        return;
      }
      setWindows((list) => list.filter((item) => item.id !== id));
    },
    [onCloseWindow],
  );

  const closeAll = useCallback(() => setWindows([]), []);

  const openLauncher = useCallback((nodeId?: string) => setLauncher({ open: true, nodeId }), []);
  const toggleLauncher = useCallback(() => setLauncher((prev) => ({ open: !prev.open })), []);
  const closeLauncher = useCallback(() => setLauncher((prev) => (prev.open ? { open: false } : prev)), []);

  const showDesktop = useCallback(() => {
    setWindows((list) => {
      const allMinimized = list.every((item) => item.minimized);
      return list.map((item) => (item.minimized === !allMinimized ? item : { ...item, minimized: !allMinimized }));
    });
  }, []);

  const focus = useCallback((id: string) => {
    setWindows((list) => {
      const target = list.find((item) => item.id === id);
      if (!target) return list;
      const z = topZ(list);
      if (target.z === z - 1 && !target.minimized) return list;
      return list.map((item) => (item.id === id ? { ...item, z, minimized: false } : item));
    });
  }, []);

  const update = useCallback((id: string, patch: Partial<TerminalWindowState>) => {
    setWindows((list) => list.map((item) => (item.id === id ? { ...item, ...patch } : item)));
  }, []);

  const snapWindow = useCallback((id: string, zone: SnapZone | null) => {
    setWindows((list) => {
      const z = topZ(list);
      const area = desktopWorkArea();
      return list.map((item) => {
        if (item.id !== id) return item;
        if (zone === null) {
          return { ...item, maximized: false, snap: null, minimized: false, z };
        }
        if (zone === "max") {
          return { ...item, maximized: true, snap: null, minimized: false, z };
        }
        const rect = snapRect(zone, area);
        return {
          ...item,
          ...rect,
          maximized: false,
          snap: zone,
          minimized: false,
          z,
        };
      });
    });
  }, []);

  const tile = useCallback((area: Rect) => {
    setWindows((list) => {
      const count = list.length;
      if (count === 0) return list;
      const cols = Math.ceil(Math.sqrt(count * (area.width / Math.max(1, area.height)) * 0.75));
      const columns = Math.max(1, Math.min(count, cols));
      const rows = Math.ceil(count / columns);
      const cellW = (area.width - GAP * (columns + 1)) / columns;
      const cellH = (area.height - GAP * (rows + 1)) / rows;
      return list.map((item, index) => {
        const row = Math.floor(index / columns);
        const inRow = row === rows - 1 ? count - row * columns : columns;
        const width = row === rows - 1 ? (area.width - GAP * (inRow + 1)) / inRow : cellW;
        const col = index - row * columns;
        return {
          ...item,
          minimized: false,
          maximized: false,
          snap: null,
          x: area.left + GAP + col * (width + GAP),
          y: area.top + GAP + row * (cellH + GAP),
          width,
          height: cellH,
        };
      });
    });
  }, []);

  const register = useCallback((id: string, send: Sender) => {
    senders.current.set(id, send);
    return () => {
      if (senders.current.get(id) === send) senders.current.delete(id);
    };
  }, []);

  const input = useCallback((id: string, data: Uint8Array<ArrayBuffer>) => {
    const source = windowsRef.current.find((item) => item.id === id);
    if (!broadcastingRef.current || !source?.broadcast) {
      senders.current.get(id)?.(data);
      return;
    }
    for (const item of windowsRef.current) {
      if (item.kind === "terminal" && item.broadcast) senders.current.get(item.id)?.(data);
    }
  }, []);

  const value = useMemo(
    () => ({
      host,
      windows,
      launcher,
      openLauncher,
      toggleLauncher,
      closeLauncher,
      showDesktop,
      broadcasting,
      snapPreview,
      open,
      close,
      closeAll,
      focus,
      update,
      snapWindow,
      setSnapPreview,
      tile,
      setBroadcasting,
      register,
      input,
    }),
    [
      broadcasting,
      close,
      closeAll,
      closeLauncher,
      focus,
      host,
      input,
      launcher,
      open,
      openLauncher,
      register,
      showDesktop,
      snapPreview,
      snapWindow,
      tile,
      toggleLauncher,
      update,
      windows,
    ],
  );
  return <TerminalsContext.Provider value={value}>{children}</TerminalsContext.Provider>;
}

export function useTerminals(): TerminalsContextValue {
  const value = useContext(TerminalsContext);
  if (!value) {
    throw new Error("useTerminals must be used inside TerminalsProvider");
  }
  return value;
}

/** Whether a node currently accepts remote terminal sessions. */
export function terminalAvailable(snapshot: Snapshot, nodeId: string): boolean {
  const telemetry = snapshot.telemetry?.[nodeId];
  if (nodeId !== snapshot.selfId && !telemetry?.online) {
    return false;
  }
  return Boolean(telemetry?.services?.includes("shell"));
}

/** Whether a node currently accepts remote file access. */
export function filesAvailable(snapshot: Snapshot, nodeId: string): boolean {
  const telemetry = snapshot.telemetry?.[nodeId];
  if (nodeId !== snapshot.selfId && !telemetry?.online) {
    return false;
  }
  return Boolean(telemetry?.services?.includes("files"));
}

/** Whether a node currently exposes a graphical remote desktop. */
export function screenAvailable(snapshot: Snapshot, nodeId: string): boolean {
  const telemetry = snapshot.telemetry?.[nodeId];
  if (nodeId !== snapshot.selfId && !telemetry?.online) {
    return false;
  }
  return Boolean(telemetry?.services?.includes("screen"));
}

/** The on-screen area of the main workspace panel. */
export function workspaceRect(): Rect {
  const el = document.querySelector(".app-workspace");
  const rect = el?.getBoundingClientRect();
  return rect
    ? { left: rect.left, top: rect.top, width: rect.width, height: rect.height }
    : { left: 0, top: 0, width: window.innerWidth, height: window.innerHeight };
}

/** Height kept free for the taskbar at the bottom of the desktop. */
export const TASKBAR_RESERVE = 64;

/** The usable desktop area: the workspace panel above the taskbar. */
export function desktopWorkArea(): WorkArea {
  const area = workspaceRect();
  return {
    left: area.left,
    top: area.top,
    width: area.width,
    height: Math.max(240, area.height - TASKBAR_RESERVE),
  };
}
