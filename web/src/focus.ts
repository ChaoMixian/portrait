/**
 * Unified keyboard & focus arbitration for the fusion desktop (inspired by unkernel's focus.ts).
 * Ensures global desktop shortcuts never steal keys from terminals, editors, or remote screens,
 * while context menus and modals keep their own keyboard navigation isolated.
 */

const TERMINALS = ".xterm, [data-win-kind='terminal']";
const REMOTE_SCREENS = ".screen-stage, [data-win-kind='screen']";
const FIELDS = "input, select, textarea, [contenteditable]";
const OVERLAYS = "[role='menu'], .launcher-backdrop, dialog";
const CHROME = ".os-taskbar, [role='menu'], .term-titlebar";

type Target = EventTarget | Element | null | undefined;
const asElement = (target: Target): Element | null =>
  target && typeof (target as Element).closest === "function" ? (target as Element) : null;

export const inTerminal = (target: Target): boolean => Boolean(asElement(target)?.closest(TERMINALS));

export const inRemoteScreen = (target: Target): boolean => Boolean(asElement(target)?.closest(REMOTE_SCREENS));

export const isField = (target: Target): boolean =>
  Boolean(asElement(target)?.closest(FIELDS)) && !inTerminal(target);

export const inOverlay = (target: Target): boolean => Boolean(asElement(target)?.closest(OVERLAYS));

export const inChrome = (target: Target): boolean => Boolean(asElement(target)?.closest(CHROME));

/**
 * Whether a key event belongs to an active interactive surface (terminal, remote screen,
 * text field, or modal/menu) and should not trigger bare-desktop shortcuts.
 */
export const surfaceOwnsKeys = (target: Target): boolean =>
  inTerminal(target) || inRemoteScreen(target) || isField(target) || inOverlay(target);
