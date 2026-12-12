import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { Maximize2, Minimize2, Minus, Radio, RotateCw, SquareTerminal, X } from "lucide-react";
import { useCallback, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { useI18n } from "../i18n";
import { nodeNameById } from "../lib";
import { useTerminals, type TerminalWindowState } from "../terminals";
import { useTheme } from "../theme";
import type { Snapshot } from "../types";

type Status = "connecting" | "open" | "closed";

const STATUS_KEY = {
  connecting: "terminal.connecting",
  open: "terminal.connected",
  closed: "terminal.closed",
} as const;

const THEMES = {
  dark: {
    background: "#0c0c0e",
    foreground: "#e4e4e7",
    cursor: "#f4f4f5",
    cursorAccent: "#0c0c0e",
    selectionBackground: "#3f3f46",
  },
  light: {
    background: "#fcfcfc",
    foreground: "#18181b",
    cursor: "#18181b",
    cursorAccent: "#fcfcfc",
    selectionBackground: "#d4d4d8",
  },
} as const;

const MIN_W = 360;
const MIN_H = 200;

function termURL(nodeId: string, cols: number, rows: number) {
  const scheme = window.location.protocol === "https:" ? "wss" : "ws";
  const params = new URLSearchParams({ node: nodeId, cols: String(cols), rows: String(rows) });
  return `${scheme}://${window.location.host}/ws/term?${params.toString()}`;
}

export default function TerminalWindow({ state, snapshot }: { state: TerminalWindowState; snapshot: Snapshot }) {
  const { t } = useI18n();
  const { resolved } = useTheme();
  const { close, focus, update, register, input, broadcasting } = useTerminals();
  const hostRef = useRef<HTMLDivElement>(null);
  const termRef = useRef<Terminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const socketRef = useRef<WebSocket | null>(null);
  const [status, setStatus] = useState<Status>("connecting");
  const [reason, setReason] = useState("");
  const [session, setSession] = useState(0);
  const name = nodeNameById(snapshot, state.nodeId);

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    const term = new Terminal({
      fontFamily: '"JetBrains Mono", "SF Mono", Menlo, Consolas, monospace',
      fontSize: 13,
      lineHeight: 1.15,
      cursorBlink: true,
      allowProposedApi: false,
      scrollback: 5000,
      theme: THEMES[resolved],
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.loadAddon(new WebLinksAddon());
    term.open(host);
    termRef.current = term;
    fitRef.current = fit;
    const resize = new ResizeObserver(() => {
      if (host.clientWidth === 0 || host.clientHeight === 0) return;
      try {
        fit.fit();
      } catch {
        // host detached mid-resize
      }
    });
    resize.observe(host);
    term.onResize(({ cols, rows }) => {
      const socket = socketRef.current;
      if (socket?.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ type: "resize", cols, rows }));
      }
    });
    const encoder = new TextEncoder();
    term.onData((data) => input(state.id, encoder.encode(data)));
    const unregister = register(state.id, (bytes) => {
      const socket = socketRef.current;
      if (socket?.readyState === WebSocket.OPEN) {
        socket.send(bytes);
      }
    });
    return () => {
      unregister();
      resize.disconnect();
      term.dispose();
      termRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    if (termRef.current) {
      termRef.current.options.theme = THEMES[resolved];
    }
  }, [resolved]);

  useEffect(() => {
    const term = termRef.current;
    const fit = fitRef.current;
    if (!term || !fit) return;
    try {
      fit.fit();
    } catch {
      // not laid out yet
    }
    setStatus("connecting");
    setReason("");
    const socket = new WebSocket(termURL(state.nodeId, term.cols, term.rows));
    socket.binaryType = "arraybuffer";
    socketRef.current = socket;
    socket.onopen = () => {
      setStatus("open");
      term.focus();
    };
    socket.onmessage = (event) => {
      if (event.data instanceof ArrayBuffer) {
        term.write(new Uint8Array(event.data));
      }
    };
    socket.onclose = (event) => {
      setStatus("closed");
      setReason(event.code === 4000 ? event.reason : event.code === 1000 ? t("terminal.exited") : t("terminal.lost"));
      term.write(`\r\n\x1b[2m— ${event.reason || t("terminal.lost")} —\x1b[0m\r\n`);
    };
    return () => {
      socket.onclose = null;
      socket.close();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session, state.nodeId]);

  const drag = useCallback(
    (mode: "move" | "resize") => (event: ReactPointerEvent) => {
      if (event.button !== 0 || state.maximized) return;
      if (mode === "move" && (event.target as HTMLElement).closest("button")) return;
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
      aria-label={t("terminal.title", { node: name })}
      className={`term-window ${state.minimized ? "term-window-hidden" : ""} ${
        broadcasting && state.broadcast ? "term-window-broadcast" : ""
      }`}
      style={{ ...frame, zIndex: 60 + state.z }}
      onPointerDown={() => focus(state.id)}
    >
      <header
        className="term-titlebar"
        onDoubleClick={() => update(state.id, { maximized: !state.maximized })}
        onPointerDown={drag("move")}
      >
        <SquareTerminal className="size-3.5 shrink-0 opacity-70" />
        <span className="truncate text-xs font-semibold">{name}</span>
        <span className={`term-status term-status-${status}`} title={reason || t(STATUS_KEY[status])} />
        <span className="truncate text-[11px] text-muted">{status === "closed" ? reason : t(STATUS_KEY[status])}</span>
        <div className="ml-auto flex items-center gap-0.5">
          {broadcasting ? (
            <button
              aria-label={t("terminal.broadcastMember")}
              aria-pressed={state.broadcast}
              className={`term-btn ${state.broadcast ? "term-btn-on" : ""}`}
              title={t("terminal.broadcastMember")}
              type="button"
              onClick={() => update(state.id, { broadcast: !state.broadcast })}
            >
              <Radio className="size-3.5" />
            </button>
          ) : null}
          {status === "closed" ? (
            <button aria-label={t("terminal.reconnect")} className="term-btn" title={t("terminal.reconnect")} type="button" onClick={() => setSession((v) => v + 1)}>
              <RotateCw className="size-3.5" />
            </button>
          ) : null}
          <button aria-label={t("terminal.minimize")} className="term-btn" title={t("terminal.minimize")} type="button" onClick={() => update(state.id, { minimized: true })}>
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
          <button aria-label={t("common.close")} className="term-btn term-btn-close" title={t("common.close")} type="button" onClick={() => close(state.id)}>
            <X className="size-3.5" />
          </button>
        </div>
      </header>
      <div ref={hostRef} className="term-body" />
      {state.maximized ? null : <div aria-hidden className="term-resize" onPointerDown={drag("resize")} />}
    </section>
  );
}
