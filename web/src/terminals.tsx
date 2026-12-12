import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from "react";
import type { Snapshot } from "./types";

export interface TerminalWindowState {
  id: string;
  nodeId: string;
  x: number;
  y: number;
  width: number;
  height: number;
  z: number;
  minimized: boolean;
  maximized: boolean;
}

interface TerminalsContextValue {
  windows: TerminalWindowState[];
  open: (nodeId: string) => void;
  close: (id: string) => void;
  focus: (id: string) => void;
  update: (id: string, patch: Partial<TerminalWindowState>) => void;
}

const TerminalsContext = createContext<TerminalsContextValue | null>(null);

let counter = 0;

export function TerminalsProvider({ children }: { children: ReactNode }) {
  const [windows, setWindows] = useState<TerminalWindowState[]>([]);

  const topZ = (list: TerminalWindowState[]) => list.reduce((max, item) => Math.max(max, item.z), 0) + 1;

  const open = useCallback((nodeId: string) => {
    setWindows((list) => {
      const offset = (list.length % 6) * 28;
      const width = Math.min(720, window.innerWidth - 48);
      const height = Math.min(440, window.innerHeight - 96);
      counter += 1;
      return [
        ...list,
        {
          id: `term-${Date.now().toString(36)}-${counter}`,
          nodeId,
          x: Math.max(24, (window.innerWidth - width) / 2 + offset),
          y: Math.max(24, (window.innerHeight - height) / 2 - 40 + offset),
          width,
          height,
          z: topZ(list),
          minimized: false,
          maximized: false,
        },
      ];
    });
  }, []);

  const close = useCallback((id: string) => {
    setWindows((list) => list.filter((item) => item.id !== id));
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

  const value = useMemo(() => ({ windows, open, close, focus, update }), [close, focus, open, update, windows]);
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
