import { useEffect, useRef } from "react";
import { inNativeShell, isMacPlatform } from "./desktopShell";
import { inRemoteScreen, inTerminal, isField } from "./focus";
import type { TranslationKey } from "./i18n";

export type ShortcutId =
  | "nav.topology"
  | "nav.machines"
  | "nav.connections"
  | "nav.workspace"
  | "nav.plugins"
  | "nav.settings"
  | "launcher"
  | "addMachine"
  | "newConnection"
  | "theme"
  | "sidebar"
  | "closeWindow"
  | "shortcuts";

export type ShortcutGroup = "navigation" | "actions" | "window";

interface ShortcutDef {
  id: ShortcutId;
  group: ShortcutGroup;
  label: TranslationKey;
  /** Binding inside the desktop app. Mod is ⌘ on macOS and Ctrl elsewhere. */
  desktop: string;
  /** Binding in a browser, where Mod+digit, Mod+N and Mod+W belong to the browser. */
  web: string;
  /** Safe to take from a focused terminal on Windows and Linux (no shell meaning). */
  terminalSafe?: boolean;
  /** An alternate binding that is not listed separately. */
  alias?: boolean;
}

export const SHORTCUTS: ShortcutDef[] = [
  { id: "nav.topology", group: "navigation", label: "nav.topology", desktop: "Mod+1", web: "Alt+1", terminalSafe: true },
  { id: "nav.machines", group: "navigation", label: "nav.machines", desktop: "Mod+2", web: "Alt+2", terminalSafe: true },
  { id: "nav.connections", group: "navigation", label: "nav.connections", desktop: "Mod+3", web: "Alt+3", terminalSafe: true },
  { id: "nav.workspace", group: "navigation", label: "nav.workspace", desktop: "Mod+4", web: "Alt+4", terminalSafe: true },
  { id: "nav.plugins", group: "navigation", label: "nav.plugins", desktop: "Mod+5", web: "Alt+5", terminalSafe: true },
  { id: "nav.settings", group: "navigation", label: "nav.settings", desktop: "Mod+6", web: "Alt+6", terminalSafe: true },
  { id: "nav.settings", group: "navigation", label: "nav.settings", desktop: "Mod+,", web: "", alias: true },
  { id: "launcher", group: "actions", label: "shortcuts.launcher", desktop: "Mod+K", web: "Mod+K" },
  { id: "addMachine", group: "actions", label: "machines.addMachine", desktop: "Mod+N", web: "Alt+N" },
  { id: "newConnection", group: "actions", label: "shortcuts.newConnection", desktop: "Mod+Shift+N", web: "Alt+Shift+N" },
  { id: "theme", group: "actions", label: "shortcuts.theme", desktop: "Mod+Shift+L", web: "Alt+Shift+L" },
  { id: "sidebar", group: "window", label: "shortcuts.sidebar", desktop: "Mod+\\", web: "Mod+\\" },
  { id: "closeWindow", group: "window", label: "shortcuts.closeWindow", desktop: "Mod+W", web: "Alt+W" },
  { id: "shortcuts", group: "window", label: "shortcuts.title", desktop: "Mod+/", web: "Mod+/" },
];

interface Combo {
  mod: boolean;
  ctrl: boolean;
  shift: boolean;
  alt: boolean;
  code: string;
  key: string;
}

const CODE_FOR_KEY: Record<string, string> = {
  ",": "Comma",
  ".": "Period",
  "/": "Slash",
  "\\": "Backslash",
  Space: "Space",
  Enter: "Enter",
};

function parseCombo(combo: string): Combo {
  const parts = combo.split("+");
  const key = parts.pop() ?? "";
  const has = (name: string) => parts.some((part) => part.toLowerCase() === name);
  const code = CODE_FOR_KEY[key] ?? (/^[0-9]$/.test(key) ? `Digit${key}` : `Key${key.toUpperCase()}`);
  return {
    mod: has("mod") || has("cmdorctrl"),
    ctrl: has("ctrl"),
    shift: has("shift"),
    alt: has("alt") || has("optionoralt"),
    code,
    key,
  };
}

export function bindingFor(def: ShortcutDef): string {
  return inNativeShell ? def.desktop : def.web;
}

function matches(event: KeyboardEvent, combo: Combo): boolean {
  if (event.code !== combo.code) return false;
  const wantMeta = isMacPlatform && combo.mod;
  const wantCtrl = combo.ctrl || (!isMacPlatform && combo.mod);
  return (
    event.metaKey === wantMeta &&
    event.ctrlKey === wantCtrl &&
    event.shiftKey === combo.shift &&
    event.altKey === combo.alt
  );
}

/** Renders a binding the way the platform writes it: ⌘⇧N on macOS, Ctrl+Shift+N elsewhere. */
export function formatShortcut(binding: string): string[] {
  const combo = parseCombo(binding);
  const key = combo.key.length === 1 ? combo.key.toUpperCase() : combo.key;
  if (isMacPlatform) {
    return [
      ...(combo.ctrl ? ["⌃"] : []),
      ...(combo.alt ? ["⌥"] : []),
      ...(combo.shift ? ["⇧"] : []),
      ...(combo.mod ? ["⌘"] : []),
      key,
    ];
  }
  return [
    ...(combo.mod || combo.ctrl ? ["Ctrl"] : []),
    ...(combo.alt ? ["Alt"] : []),
    ...(combo.shift ? ["Shift"] : []),
    key,
  ];
}

export function shortcutHint(id: ShortcutId): string {
  const def = SHORTCUTS.find((item) => item.id === id);
  if (!def) return "";
  return formatShortcut(bindingFor(def)).join(isMacPlatform ? "" : "+");
}

const MODAL = '[role="dialog"][aria-modal="true"], [role="alertdialog"]';
const ALWAYS_AVAILABLE = new Set<ShortcutId>(["shortcuts", "launcher"]);

/**
 * A key belongs to the surface under focus before it belongs to the app:
 * remote desktops get every key, terminals keep their control keys on
 * Windows and Linux, and Option-letters keep typing characters on macOS.
 */
function surfaceKeepsKey(def: ShortcutDef, combo: Combo, target: EventTarget | null): boolean {
  if (inRemoteScreen(target)) return true;
  if (inTerminal(target) && !isMacPlatform && !def.terminalSafe) return true;
  if (isField(target) && isMacPlatform && combo.alt && !combo.mod) return true;
  return !ALWAYS_AVAILABLE.has(def.id) && Boolean(document.querySelector(MODAL));
}

type ShortcutHandlers = Partial<Record<ShortcutId, () => boolean | void>>;

/**
 * Installs the app shortcuts. A handler may return false to let the key fall
 * through (for example to the native "Close Window" menu item).
 */
export function useShortcuts(handlers: ShortcutHandlers, enabled = true): void {
  const handlersRef = useRef(handlers);
  handlersRef.current = handlers;

  useEffect(() => {
    if (!enabled) return;
    const combos = SHORTCUTS.filter((def) => bindingFor(def)).map((def) => ({ def, combo: parseCombo(bindingFor(def)) }));
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.repeat || event.isComposing) return;
      for (const { def, combo } of combos) {
        if (!matches(event, combo)) continue;
        const handler = handlersRef.current[def.id];
        if (!handler || surfaceKeepsKey(def, combo, event.target)) return;
        if (handler() === false) return;
        event.preventDefault();
        event.stopPropagation();
        return;
      }
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [enabled]);
}
