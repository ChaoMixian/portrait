import { useEffect, useSyncExternalStore } from "react";
import { api } from "./api";
import { isMobileApp } from "./mobile";
import type { DesktopPrefs } from "./types";

type Runtime = typeof import("@wailsio/runtime");
type ShellWindow = Window & {
  _wails?: unknown;
  webkit?: { messageHandlers?: Record<string, unknown> };
  chrome?: { webview?: unknown };
};

const shellWindow = window as ShellWindow;

/** True inside the Portrait desktop app (any Wails webview), false in a browser. */
export const inNativeShell =
  !isMobileApp &&
  Boolean(shellWindow._wails || shellWindow.webkit?.messageHandlers?.external || shellWindow.chrome?.webview);

export const isMacPlatform = /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent);

/** Mirrors the shell's global quick-panel shortcut (internal/desktop/desktop.go). */
export const QUICK_SHORTCUT = "Mod+Shift+Space";

let runtimePromise: Promise<Runtime | null> | null = null;

/**
 * Loads the Wails runtime. Importing it announces "runtime ready" to the
 * shell, which is what lets native menus and the tray deliver commands.
 */
export function loadShellRuntime(): Promise<Runtime | null> {
  if (!inNativeShell) return Promise.resolve(null);
  runtimePromise ??= import("@wailsio/runtime").catch(() => null);
  return runtimePromise;
}

/** Sends a message to the native shell for the current window. */
export function shellInvoke(message: string): void {
  void loadShellRuntime().then((runtime) => runtime?.System.invoke(message));
}

/** Subscribes to an application event emitted by the native shell. */
export function onShellEvent<T>(name: string, callback: (data: T) => void): () => void {
  let off: () => void = () => undefined;
  let disposed = false;
  void loadShellRuntime().then((runtime) => {
    if (!runtime || disposed) return;
    off = runtime.Events.On(name as never, (event: { data: unknown }) => callback(event.data as T));
  });
  return () => {
    disposed = true;
    off();
  };
}

export interface ShellWindowSpec {
  kind: "terminal" | "files" | "editor" | "preview" | "screen";
  nodeId: string;
  title?: string;
  path?: string;
  filePath?: string;
  fileName?: string;
  windowId?: string;
  windowTitle?: string;
  windowApp?: string;
  windowIcon?: string;
  theme?: "light" | "dark";
}

function themedWindowSpec(spec: ShellWindowSpec): ShellWindowSpec {
  return { ...spec, theme: document.documentElement.dataset.theme === "dark" ? "dark" : "light" };
}

/** Opens a workspace window where the user's window mode says it belongs. */
export function shellOpenWindow(spec: ShellWindowSpec): void {
  shellInvoke(`portrait:window:open:${JSON.stringify(themedWindowSpec(spec))}`);
}

/** Opens a workspace window as a standalone native window. */
export function shellPopoutWindow(spec: ShellWindowSpec): void {
  shellInvoke(`portrait:window:popout:${JSON.stringify(themedWindowSpec(spec))}`);
}

/** Brings the main window forward and runs a command in it. */
export function shellMainCommand(command: object): void {
  shellInvoke(`portrait:main:command:${JSON.stringify(command)}`);
}

const DEFAULT_PREFS: DesktopPrefs = { windowMode: "embedded", notchEvents: true, globalShortcut: true };
let prefs: DesktopPrefs | null = null;
let prefsPromise: Promise<DesktopPrefs | null> | null = null;
let prefsEventsReady = false;
const prefsListeners = new Set<() => void>();

function setPrefs(next: DesktopPrefs) {
  prefs = next;
  prefsListeners.forEach((listener) => listener());
}

function ensurePrefs(): Promise<DesktopPrefs | null> {
  if (!inNativeShell) return Promise.resolve(null);
  if (!prefsEventsReady) {
    prefsEventsReady = true;
    onShellEvent<DesktopPrefs>("portrait:prefs", (next) => {
      if (next && typeof next === "object") setPrefs(next);
    });
  }
  prefsPromise ??= api
    .desktopPrefs()
    .then((loaded) => {
      setPrefs(loaded);
      return loaded;
    })
    .catch(() => null);
  return prefsPromise;
}

function subscribePrefs(listener: () => void) {
  prefsListeners.add(listener);
  return () => prefsListeners.delete(listener);
}

const readPrefs = () => prefs;

/** Current desktop prefs; null in the browser or before they load. */
export function currentDesktopPrefs(): DesktopPrefs | null {
  void ensurePrefs();
  return prefs;
}

/** Resolves with the desktop prefs once the shell has answered, or null outside the desktop app. */
export function loadDesktopPrefs(): Promise<DesktopPrefs | null> {
  return ensurePrefs();
}

export function useDesktopPrefs(): [DesktopPrefs | null, (patch: Partial<DesktopPrefs>) => Promise<void>] {
  useEffect(() => {
    void ensurePrefs();
  }, []);
  const value = useSyncExternalStore(subscribePrefs, readPrefs);
  const update = async (patch: Partial<DesktopPrefs>) => {
    const optimistic = { ...(prefs ?? DEFAULT_PREFS), ...patch };
    const previous = prefs;
    setPrefs(optimistic);
    try {
      setPrefs(await api.setDesktopPrefs(optimistic));
    } catch (err) {
      setPrefs(previous ?? DEFAULT_PREFS);
      throw err;
    }
  };
  return [value, update];
}
