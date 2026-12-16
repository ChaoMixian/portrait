import { useCompactLayout } from "./useCompactLayout";
import { Columns2, Maximize2, Minimize2, Minus, PanelLeft, PanelRight, SquareArrowOutUpRight, X } from "lucide-react";
import {
  useCallback,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from "react";
import { inNativeShell, shellPopoutWindow } from "../desktopShell";
import { useI18n } from "../i18n";
import { zoneAt, type SnapZone } from "../snap";
import { desktopWorkArea, useTerminals, type TerminalWindowState } from "../terminals";
import ContextMenu, { type ContextMenuEntry } from "./ContextMenu";

const MIN_W = 360;
const MIN_H = 200;
/** Height of the window titlebar, the only chrome above the content. */
export const TITLEBAR_H = 34;

/** Kinds whose content survives a reconnect, so they can move to their own window. */
const MOVABLE_KINDS = new Set(["files", "preview", "screen"]);

type ResizeEdge = "n" | "s" | "e" | "w" | "ne" | "nw" | "se" | "sw";
const EDGES: ResizeEdge[] = ["n", "s", "e", "w", "ne", "nw", "se", "sw"];

/**
 * A floating workspace window: zero-rerender GPU-accelerated dragging,
 * 8-direction edge/corner resizing, edge-snap preview, titlebar context menu,
 * minimize, maximize and close.
 */
export default function DeskWindow({
  state,
  label,
  icon,
  title,
  status,
  actions,
  className = "",
  aspect,
  children,
}: {
  state: TerminalWindowState;
  label: string;
  icon: ReactNode;
  title: ReactNode;
  status?: ReactNode;
  actions?: ReactNode;
  className?: string;
  /** Locks the content area (below the titlebar) to this width/height ratio while resizing. */
  aspect?: number;
  children: ReactNode;
}) {
  const { t } = useI18n();
  const { host, close, focus, update, snapWindow, setSnapPreview } = useTerminals();
  const native = host === "native";
  const canMoveOut = inNativeShell && !native && MOVABLE_KINDS.has(state.kind);
  const sectionRef = useRef<HTMLElement>(null);
  const [menuAt, setMenuAt] = useState<{ x: number; y: number } | null>(null);

  const moveToWindow = () => {
    shellPopoutWindow({
      kind: state.kind,
      nodeId: state.nodeId,
      path: state.path,
      filePath: state.filePath,
      fileName: state.fileName,
      windowId: state.windowId,
      windowTitle: state.windowTitle,
      windowApp: state.windowApp,
      windowIcon: state.windowIcon,
    });
    close(state.id);
  };

  const keepFocus = (event: ReactMouseEvent) => {
    if (!(event.target as HTMLElement).closest("button, input, textarea, select")) {
      event.preventDefault();
    }
  };

  const startMove = useCallback(
    (event: ReactPointerEvent) => {
      if (event.button !== 0) return;
      if ((event.target as HTMLElement).closest("button, input")) return;
      event.preventDefault();
      focus(state.id);
      const el = sectionRef.current;
      if (!el) return;

      // If dragging a maximized window, restore its floating dimensions around the pointer.
      const wasMax = state.maximized;
      const originX = wasMax ? Math.max(16, event.clientX - state.width / 2) : state.x;
      const originY = wasMax ? Math.max(16, event.clientY - 18) : state.y;
      const startX = event.clientX;
      const startY = event.clientY;
      const width = state.width;
      const area = desktopWorkArea();
      const top = document.querySelector(".desktop-titlebar") ? area.top : 8;

      let curDx = 0;
      let curDy = 0;
      let activeZone: SnapZone | null = null;
      let raf = 0;
      let moved = false;

      const paint = () => {
        raf = 0;
        if (wasMax && moved) {
          el.style.left = `${originX}px`;
          el.style.top = `${originY}px`;
          el.style.width = `${width}px`;
          el.style.height = `${state.height}px`;
        }
        el.style.transform = `translate3d(${curDx}px, ${curDy}px, 0)`;
      };

      const onMove = (move: PointerEvent) => {
        const rawDx = move.clientX - startX;
        const rawDy = move.clientY - startY;
        if (!moved && Math.hypot(rawDx, rawDy) < 3) return;
        moved = true;
        const nextX = Math.min(Math.max(originX + rawDx, 8 - width + 120), window.innerWidth - 120);
        const nextY = Math.min(Math.max(originY + rawDy, top), window.innerHeight - 40);
        curDx = nextX - originX;
        curDy = nextY - originY;
        if (!raf) raf = window.requestAnimationFrame(paint);
        const zone = zoneAt(move.clientX, move.clientY, area);
        if (zone !== activeZone) {
          activeZone = zone;
          setSnapPreview(zone);
        }
      };

      const onUp = () => {
        if (raf) window.cancelAnimationFrame(raf);
        window.removeEventListener("pointermove", onMove);
        window.removeEventListener("pointerup", onUp);
        window.removeEventListener("pointercancel", onUp);
        document.body.classList.remove("term-dragging");
        el.style.transform = "";
        setSnapPreview(null);
        if (!moved) return;
        if (activeZone) {
          snapWindow(state.id, activeZone);
        } else {
          update(state.id, {
            x: originX + curDx,
            y: originY + curDy,
            maximized: false,
            snap: null,
          });
        }
      };

      document.body.classList.add("term-dragging");
      window.addEventListener("pointermove", onMove);
      window.addEventListener("pointerup", onUp);
      window.addEventListener("pointercancel", onUp);
    },
    [focus, setSnapPreview, snapWindow, state.height, state.id, state.maximized, state.width, state.x, state.y, update],
  );

  const startResize = useCallback(
    (edge: ResizeEdge) => (event: ReactPointerEvent) => {
      if (event.button !== 0 || state.maximized) return;
      event.preventDefault();
      event.stopPropagation();
      focus(state.id);
      const el = sectionRef.current;
      if (!el) return;

      const startX = event.clientX;
      const startY = event.clientY;
      const origin = { x: state.x, y: state.y, width: state.width, height: state.height };
      const top = document.querySelector(".desktop-titlebar") ? desktopWorkArea().top : 8;
      let next = { ...origin };
      let raf = 0;

      const paint = () => {
        raf = 0;
        el.style.left = `${next.x}px`;
        el.style.top = `${next.y}px`;
        el.style.width = `${next.width}px`;
        el.style.height = `${next.height}px`;
      };

      const onMove = (move: PointerEvent) => {
        const dx = move.clientX - startX;
        const dy = move.clientY - startY;
        let x = origin.x;
        let y = origin.y;
        let w = origin.width;
        let h = origin.height;
        if (edge.includes("e")) w = Math.max(MIN_W, origin.width + dx);
        if (edge.includes("s")) h = Math.max(MIN_H, origin.height + dy);
        if (edge.includes("w")) {
          w = Math.max(MIN_W, origin.width - dx);
          x = origin.x + (origin.width - w);
        }
        if (edge.includes("n")) {
          h = Math.max(MIN_H, origin.height - dy);
          y = Math.max(top, origin.y + (origin.height - h));
          h = origin.y + origin.height - y;
        }
        if (aspect && aspect > 0) {
          if (edge === "n" || edge === "s") {
            w = Math.max(MIN_W, Math.round((h - TITLEBAR_H) * aspect));
          } else {
            h = Math.max(MIN_H, Math.round(w / aspect) + TITLEBAR_H);
            w = Math.round((h - TITLEBAR_H) * aspect);
          }
          if (edge.includes("w")) x = origin.x + (origin.width - w);
          if (edge.includes("n")) y = origin.y + (origin.height - h);
        }
        next = { x, y, width: w, height: h };
        if (!raf) raf = window.requestAnimationFrame(paint);
      };

      const onUp = () => {
        if (raf) window.cancelAnimationFrame(raf);
        window.removeEventListener("pointermove", onMove);
        window.removeEventListener("pointerup", onUp);
        window.removeEventListener("pointercancel", onUp);
        document.body.classList.remove("term-dragging");
        update(state.id, { ...next, snap: null });
      };

      document.body.classList.add("term-dragging");
      window.addEventListener("pointermove", onMove);
      window.addEventListener("pointerup", onUp);
      window.addEventListener("pointercancel", onUp);
    },
    [aspect, focus, state.height, state.id, state.maximized, state.width, state.x, state.y, update],
  );

  const moveEntry: ContextMenuEntry[] = canMoveOut
    ? [{ label: t("workspace.moveToWindow"), icon: <SquareArrowOutUpRight className="size-3.5" />, run: moveToWindow }, null]
    : [];
  const menuItems: ContextMenuEntry[] = native
    ? [{ label: t("common.close"), icon: <X className="size-3.5" />, danger: true, run: () => close(state.id) }]
    : [
    ...moveEntry,
    {
      label: t("terminal.minimize"),
      icon: <Minus className="size-3.5" />,
      run: () => update(state.id, { minimized: true }),
    },
    state.maximized
      ? {
          label: t("terminal.restore"),
          icon: <Minimize2 className="size-3.5" />,
          run: () => update(state.id, { maximized: false, snap: null }),
        }
      : {
          label: t("terminal.maximize"),
          icon: <Maximize2 className="size-3.5" />,
          run: () => update(state.id, { maximized: true, snap: null }),
        },
    null,
    {
      label: t("workspace.snapLeft"),
      icon: <PanelLeft className="size-3.5" />,
      disabled: state.snap === "left",
      run: () => snapWindow(state.id, "left"),
    },
    {
      label: t("workspace.snapRight"),
      icon: <PanelRight className="size-3.5" />,
      disabled: state.snap === "right",
      run: () => snapWindow(state.id, "right"),
    },
    ...(state.snap
      ? [
          {
            label: t("terminal.restore"),
            icon: <Columns2 className="size-3.5" />,
            run: () => snapWindow(state.id, null),
          },
        ]
      : []),
    null,
    {
      label: t("common.close"),
      icon: <X className="size-3.5" />,
      danger: true,
      run: () => close(state.id),
    },
  ];

  const compact = useCompactLayout();
  const frame = native
    ? undefined
    : state.maximized
      ? maximizedFrame()
      : { left: state.x, top: state.y, width: state.width, height: state.height };

  return (
    <section
      ref={sectionRef}
      aria-label={label}
      className={`term-window ${native ? "term-window-native" : ""} ${state.minimized && !native ? "term-window-hidden" : ""} ${className}`}
      data-win-kind={state.kind}
      data-compact={compact}
      style={native ? undefined : { ...frame, zIndex: 60 + state.z }}
      onPointerDown={native ? undefined : () => focus(state.id)}
    >
      <header
        className={`term-titlebar ${native ? "desktop-drag-region" : ""}`}
        onContextMenu={(event) => {
          event.preventDefault();
          event.stopPropagation();
          focus(state.id);
          setMenuAt({ x: event.clientX, y: event.clientY });
        }}
        onDoubleClick={native ? undefined : () => update(state.id, { maximized: !state.maximized, snap: null })}
        onMouseDown={keepFocus}
        onPointerDown={compact || native ? undefined : startMove}
      >
        <div className="term-titlebar-main">
          {icon}
          <span className="min-w-0 truncate text-xs font-semibold">{title}</span>
          {status}
        </div>
        <div className="term-titlebar-actions desktop-no-drag">
          {actions}
          {canMoveOut ? (
            <button
              aria-label={t("workspace.moveToWindow")}
              className="term-btn"
              title={t("workspace.moveToWindow")}
              type="button"
              onClick={moveToWindow}
            >
              <SquareArrowOutUpRight className="size-3.5" />
            </button>
          ) : null}
          {native ? null : (
            <>
              <button
                aria-label={t("terminal.minimize")}
                className="term-btn"
                title={t("terminal.minimize")}
                type="button"
                onClick={() => update(state.id, { minimized: true })}
              >
                <Minus className="size-3.5" />
              </button>
              <button
                aria-label={state.maximized ? t("terminal.restore") : t("terminal.maximize")}
                className="term-btn"
                title={state.maximized ? t("terminal.restore") : t("terminal.maximize")}
                type="button"
                onClick={() => update(state.id, { maximized: !state.maximized, snap: null })}
              >
                {state.maximized ? <Minimize2 className="size-3.5" /> : <Maximize2 className="size-3.5" />}
              </button>
              <button
                aria-label={t("common.close")}
                className="term-btn term-btn-close"
                title={t("common.close")}
                type="button"
                onClick={() => close(state.id)}
              >
                <X className="size-3.5" />
              </button>
            </>
          )}
        </div>
      </header>
      {children}
      {state.maximized || compact || native
        ? null
        : EDGES.map((edge) => (
            <div
              key={edge}
              aria-hidden
              className={`wm-edge wm-edge-${edge}`}
              onPointerDown={startResize(edge)}
            />
          ))}
      {menuAt ? (
        <ContextMenu
          anchor={menuAt}
          items={menuItems}
          label={label}
          onClose={() => setMenuAt(null)}
        />
      ) : null}
    </section>
  );
}

/** A maximized window fills the desktop work area: the workspace panel above the taskbar. */
function maximizedFrame() {
  const area = desktopWorkArea();
  return { left: area.left, top: area.top, width: area.width, height: area.height };
}
