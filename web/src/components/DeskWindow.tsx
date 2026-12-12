import { Maximize2, Minimize2, Minus, X } from "lucide-react";
import { useCallback, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";
import { useI18n } from "../i18n";
import { useTerminals, type TerminalWindowState } from "../terminals";

const MIN_W = 360;
const MIN_H = 200;

/**
 * A floating workspace window: draggable title bar, resize corner, minimize,
 * maximize (double-click the title) and close. Terminals and file browsers
 * render their content inside it.
 */
export default function DeskWindow({
  state,
  label,
  icon,
  title,
  status,
  actions,
  className = "",
  children,
}: {
  state: TerminalWindowState;
  label: string;
  icon: ReactNode;
  title: ReactNode;
  status?: ReactNode;
  actions?: ReactNode;
  className?: string;
  children: ReactNode;
}) {
  const { t } = useI18n();
  const { close, focus, update } = useTerminals();

  const drag = useCallback(
    (mode: "move" | "resize") => (event: ReactPointerEvent) => {
      if (event.button !== 0 || state.maximized) return;
      if (mode === "move" && (event.target as HTMLElement).closest("button, input")) return;
      event.preventDefault();
      focus(state.id);
      const startX = event.clientX;
      const startY = event.clientY;
      const origin = { x: state.x, y: state.y, width: state.width, height: state.height };
      const onMove = (move: PointerEvent) => {
        const dx = move.clientX - startX;
        const dy = move.clientY - startY;
        if (mode === "move") {
          update(state.id, {
            x: Math.min(Math.max(origin.x + dx, 8 - origin.width + 120), window.innerWidth - 120),
            y: Math.min(Math.max(origin.y + dy, 8), window.innerHeight - 40),
          });
        } else {
          update(state.id, {
            width: Math.max(MIN_W, origin.width + dx),
            height: Math.max(MIN_H, origin.height + dy),
          });
        }
      };
      const onUp = () => {
        window.removeEventListener("pointermove", onMove);
        window.removeEventListener("pointerup", onUp);
        document.body.classList.remove("term-dragging");
      };
      document.body.classList.add("term-dragging");
      window.addEventListener("pointermove", onMove);
      window.addEventListener("pointerup", onUp);
    },
    [focus, state, update],
  );

  const frame = state.maximized
    ? { left: 16, top: 16, width: "calc(100vw - 32px)", height: "calc(100vh - 32px)" }
    : { left: state.x, top: state.y, width: state.width, height: state.height };

  return (
    <section
      aria-label={label}
      className={`term-window ${state.minimized ? "term-window-hidden" : ""} ${className}`}
      style={{ ...frame, zIndex: 60 + state.z }}
      onPointerDown={() => focus(state.id)}
    >
      <header
        className="term-titlebar"
        onDoubleClick={() => update(state.id, { maximized: !state.maximized })}
        onPointerDown={drag("move")}
      >
        {icon}
        <span className="truncate text-xs font-semibold">{title}</span>
        {status}
        <div className="ml-auto flex items-center gap-0.5">
          {actions}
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
            onClick={() => update(state.id, { maximized: !state.maximized })}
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
        </div>
      </header>
      {children}
      {state.maximized ? null : <div aria-hidden className="term-resize" onPointerDown={drag("resize")} />}
    </section>
  );
}
