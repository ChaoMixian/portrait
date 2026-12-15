import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";

export interface ContextMenuItem {
  label: string;
  icon?: ReactNode;
  keys?: string;
  disabled?: boolean;
  danger?: boolean;
  checked?: boolean;
  run: () => void;
}

export type ContextMenuEntry = ContextMenuItem | null;

const EDGE = 8;
const GAP = 6;

/**
 * Unified Portal context menu (inspired by unkernel's Menu.tsx).
 * Renders into document.body so no stacking context clips it; clamps within viewport edges;
 * supports full keyboard navigation (Arrows, Home, End, Enter, Space, Esc).
 */
export default function ContextMenu({
  label,
  header,
  items,
  anchor,
  point = true,
  placement = "above",
  onClose,
}: {
  label: string;
  header?: string;
  items: ContextMenuEntry[];
  anchor: { x: number; y: number; width?: number; height?: number };
  point?: boolean;
  placement?: "above" | "below";
  onClose: () => void;
}) {
  const boxRef = useRef<HTMLDivElement>(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null);

  useLayoutEffect(() => {
    const el = boxRef.current;
    if (!el) return;
    const w = el.offsetWidth;
    const h = el.offsetHeight;
    if (point) {
      const x = anchor.x + w > window.innerWidth - EDGE ? anchor.x - w : anchor.x;
      const y = anchor.y + h > window.innerHeight - EDGE ? anchor.y - h : anchor.y;
      setPos({
        left: Math.max(EDGE, Math.min(x, window.innerWidth - EDGE - w)),
        top: Math.max(EDGE, Math.min(y, window.innerHeight - EDGE - h)),
      });
      return;
    }
    const aw = anchor.width ?? 0;
    const ah = anchor.height ?? 0;
    let top = placement === "below" ? anchor.y + ah + GAP : anchor.y - GAP - h;
    if (placement === "below" && top + h > window.innerHeight - EDGE) {
      top = Math.max(EDGE, anchor.y - GAP - h);
    } else if (placement === "above" && top < EDGE) {
      top = Math.min(anchor.y + ah + GAP, window.innerHeight - EDGE - h);
    }
    const left = Math.min(Math.max(EDGE, anchor.x + aw / 2 - w / 2), window.innerWidth - EDGE - w);
    setPos({ left: Math.max(EDGE, left), top: Math.max(EDGE, top) });
  }, [anchor, point, placement, items.length, header]);

  useEffect(() => {
    const first = boxRef.current?.querySelector<HTMLButtonElement>('[role="menuitem"]:not(:disabled)');
    first?.focus({ preventScroll: true });
    const onPointerDown = (event: PointerEvent) => {
      if (boxRef.current && !boxRef.current.contains(event.target as Node)) {
        closeRef.current();
      }
    };
    const onDismiss = () => closeRef.current();
    window.addEventListener("pointerdown", onPointerDown, true);
    window.addEventListener("resize", onDismiss);
    window.addEventListener("blur", onDismiss);
    return () => {
      window.removeEventListener("pointerdown", onPointerDown, true);
      window.removeEventListener("resize", onDismiss);
      window.removeEventListener("blur", onDismiss);
    };
  }, []);

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    event.stopPropagation();
    const list = Array.from(
      boxRef.current?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]:not(:disabled)') ?? [],
    );
    const idx = list.indexOf(document.activeElement as HTMLButtonElement);
    const go = (next: number) => list[(next + list.length) % list.length]?.focus();
    switch (event.key) {
      case "ArrowDown":
        go(idx + 1);
        break;
      case "ArrowUp":
        go(idx < 0 ? -1 : idx - 1);
        break;
      case "Home":
        go(0);
        break;
      case "End":
        go(-1);
        break;
      case "Escape":
      case "Tab":
        closeRef.current();
        break;
      case "Enter":
      case " ":
        (document.activeElement as HTMLElement | null)?.click();
        break;
      default:
        return;
    }
    event.preventDefault();
  };

  return createPortal(
    <div
      ref={boxRef}
      aria-label={label}
      className="os-menu"
      role="menu"
      style={{ left: pos?.left ?? -9999, top: pos?.top ?? 0 }}
      onContextMenu={(event) => event.preventDefault()}
      onKeyDown={onKeyDown}
    >
      {header ? <div className="os-menu-header">{header}</div> : null}
      {items.map((item, index) =>
        item === null ? (
          <div key={`sep-${index}`} className="os-menu-sep" role="separator" />
        ) : (
          <button
            key={item.label}
            className={`os-menu-item ${item.danger ? "os-menu-item-danger" : ""}`}
            disabled={item.disabled}
            role="menuitem"
            type="button"
            onClick={() => {
              closeRef.current();
              item.run();
            }}
          >
            {item.icon ? <span className="os-menu-icon">{item.icon}</span> : null}
            <span className="truncate">{item.label}</span>
            {item.keys ? <span className="os-menu-keys">{item.keys}</span> : null}
            {item.checked ? <span className="os-menu-check">✓</span> : null}
          </button>
        ),
      )}
    </div>,
    document.body,
  );
}
