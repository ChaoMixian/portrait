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
import type { Snapshot } from "./types";

export type DeskWindowKind = "terminal" | "files" | "screen";

export interface TerminalWindowState {
  id: string;
  kind: DeskWindowKind;
  nodeId: string;
  /** Current directory of a file window. */
  path?: string;
  x: number;
  y: number;
  width: number;
  height: number;
  z: number;
  minimized: boolean;
  maximized: boolean;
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

interface TerminalsContextValue {
  windows: TerminalWindowState[];
  broadcasting: boolean;
  open: (nodeId: string, kind?: DeskWindowKind) => void;
  close: (id: string) => void;
  closeAll: () => void;
  focus: (id: string) => void;
  update: (id: string, patch: Partial<TerminalWindowState>) => void;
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
            kind: item.kind === "files" || item.kind === "screen" ? item.kind : "terminal",
            broadcast: item.broadcast !== false,
          }))
      : [];
  } catch {
    return [];
  }
}

export function TerminalsProvider({ children }: { children: ReactNode }) {
  const [windows, setWindows] = useState<TerminalWindowState[]>(loadWindows);
  const [broadcasting, setBroadcasting] = useState(false);
  const senders = useRef(new Map<string, Sender>());
  const windowsRef = useRef(windows);
  windowsRef.current = windows;
  const broadcastingRef = useRef(broadcasting);
  broadcastingRef.current = broadcasting;

  useEffect(() => {
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(windows));
  }, [windows]);

  const topZ = (list: TerminalWindowState[]) => list.reduce((max, item) => Math.max(max, item.z), 0) + 1;

  const open = useCallback((nodeId: string, kind: DeskWindowKind = "terminal") => {
    setWindows((list) => {
      const offset = (list.length % 6) * 28;
      const baseWidth = kind === "screen" ? 920 : kind === "files" ? 760 : 720;
      const baseHeight = kind === "screen" ? 600 : kind === "files" ? 500 : 440;
      const width = Math.min(baseWidth, window.innerWidth - 48);
      const height = Math.min(baseHeight, window.innerHeight - 96);
      return [
        ...list,
        {
          id: newId(),
          kind,
          nodeId,
          x: Math.max(24, (window.innerWidth - width) / 2 + offset),
          y: Math.max(24, (window.innerHeight - height) / 2 - 40 + offset),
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

  const close = useCallback((id: string) => {
    setWindows((list) => list.filter((item) => item.id !== id));
  }, []);

  const closeAll = useCallback(() => setWindows([]), []);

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
    () => ({ windows, broadcasting, open, close, closeAll, focus, update, tile, setBroadcasting, register, input }),
    [broadcasting, close, closeAll, focus, input, open, register, tile, update, windows],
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
