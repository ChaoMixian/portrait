import { isMacPlatform, loadShellRuntime, type ShellWindowSpec } from "./desktopShell";
import type { NavPage } from "./types";

const DESKTOP_COMMAND_EVENT = "portrait:command";

export type DesktopCommand =
  | { type: "navigate"; page: NavPage }
  | { type: "toggle-sidebar" }
  | { type: "open-join" }
  | { type: "open-guide" }
  | { type: "open-connection" }
  | { type: "launcher" }
  | { type: "shortcuts" }
  | { type: "focus-node"; nodeId: string }
  | { type: "open-window"; spec: ShellWindowSpec };

const NATIVE_PLATFORMS = new Set(["darwin", "windows", "linux"]);

const TEXT_CONTEXT_SELECTOR =
  'input, textarea, [contenteditable="true"], [data-selectable="true"], .xterm, code, pre';

/** The desktop platform as the shell names it, for pages that never fetch /_desktop/info. */
export function detectShellPlatform(): string {
  if (isMacPlatform) return "darwin";
  return /Windows/i.test(navigator.userAgent) ? "windows" : "linux";
}

/** Keeps WebKit's page menu (Reload, Inspect Element) out of the native shell, except over text. */
function suppressPageContextMenu(event: MouseEvent) {
  if (event.defaultPrevented) return;
  const target = event.target instanceof Element ? event.target : null;
  if (target?.closest(TEXT_CONTEXT_SELECTOR)) return;
  if (window.getSelection()?.toString()) return;
  event.preventDefault();
}

/** Marks the document as running inside the native shell so CSS can drop web-page behaviour. */
export function markDesktopShell(platform: string): () => void {
  const root = document.documentElement;
  if (!NATIVE_PLATFORMS.has(platform)) return () => undefined;
  void loadShellRuntime();
  root.dataset.desktop = "true";
  root.dataset.platform = platform;

  const syncFocus = () => {
    root.toggleAttribute("data-window-inactive", !document.hasFocus());
  };
  const deferSync = () => window.setTimeout(syncFocus, 0);
  window.addEventListener("focus", syncFocus);
  window.addEventListener("blur", deferSync);
  document.addEventListener("visibilitychange", syncFocus);
  window.addEventListener("contextmenu", suppressPageContextMenu);
  syncFocus();

  return () => {
    window.removeEventListener("focus", syncFocus);
    window.removeEventListener("blur", deferSync);
    document.removeEventListener("visibilitychange", syncFocus);
    window.removeEventListener("contextmenu", suppressPageContextMenu);
    delete root.dataset.desktop;
    delete root.dataset.platform;
    root.removeAttribute("data-window-inactive");
  };
}

export function onDesktopCommand(handler: (command: DesktopCommand) => void): () => void {
  const listener = (event: Event) => handler((event as CustomEvent<DesktopCommand>).detail);
  window.addEventListener(DESKTOP_COMMAND_EVENT, listener);
  return () => window.removeEventListener(DESKTOP_COMMAND_EVENT, listener);
}

export function dispatchDesktopCommand(command: DesktopCommand) {
  window.dispatchEvent(new CustomEvent<DesktopCommand>(DESKTOP_COMMAND_EVENT, { detail: command }));
}
