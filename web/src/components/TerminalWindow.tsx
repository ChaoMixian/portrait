import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { Radio, RotateCw, SquareTerminal } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useI18n } from "../i18n";
import { nodeNameById } from "../lib";
import { useTerminals, type TerminalWindowState } from "../terminals";
import { useTheme } from "../theme";
import type { Snapshot } from "../types";
import DeskWindow from "./DeskWindow";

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


const MAX_RETRIES = 6;

/** Turns transport errors into something a person can act on. */
function closeReason(code: number, raw: string, t: ReturnType<typeof useI18n>["t"]): { text: string; retry: boolean } {
  if (code === 1000) {
    return { text: t("terminal.exited"), retry: false };
  }
  const reason = raw.toLowerCase();
  if (reason.includes("disabled")) {
    return { text: t("terminal.disabled"), retry: false };
  }
  if (reason.includes("not supported")) {
    return { text: raw, retry: false };
  }
  if (reason.includes("unknown target node")) {
    return { text: t("terminal.unknownNode"), retry: false };
  }
  return { text: t("terminal.lost"), retry: true };
}

function termURL(nodeId: string, cols: number, rows: number) {
  const scheme = window.location.protocol === "https:" ? "wss" : "ws";
  const params = new URLSearchParams({ node: nodeId, cols: String(cols), rows: String(rows) });
  return `${scheme}://${window.location.host}/ws/term?${params.toString()}`;
}

export default function TerminalWindow({ state, snapshot }: { state: TerminalWindowState; snapshot: Snapshot }) {
  const { t } = useI18n();
  const { resolved } = useTheme();
  const { update, register, input, broadcasting } = useTerminals();
  const hostRef = useRef<HTMLDivElement>(null);
  const termRef = useRef<Terminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const socketRef = useRef<WebSocket | null>(null);
  const [status, setStatus] = useState<Status>("connecting");
  const [reason, setReason] = useState("");
  const [session, setSession] = useState(0);
  const retries = useRef(0);
  const retryTimer = useRef(0);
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
      try {
        term.dispose();
      } catch {
        // Already disposed during unmount.
      }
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
      setReason("");
      retries.current = 0;
      term.focus();
    };
    socket.onmessage = (event) => {
      if (event.data instanceof ArrayBuffer) {
        term.write(new Uint8Array(event.data));
      }
    };
    socket.onclose = (event) => {
      const { text, retry } = closeReason(event.code, event.reason, t);
      if (retry && retries.current < MAX_RETRIES) {
        const delay = Math.min(15000, 1000 * 2 ** retries.current);
        if (retries.current === 0) {
          term.write(`\r\n\x1b[2m— ${text}, ${t("terminal.reconnecting")} —\x1b[0m\r\n`);
        }
        retries.current += 1;
        setStatus("connecting");
        setReason(t("terminal.reconnectingIn", { seconds: Math.round(delay / 1000) }));
        retryTimer.current = window.setTimeout(() => setSession((value) => value + 1), delay);
        return;
      }
      setStatus("closed");
      setReason(text);
      term.write(`\r\n\x1b[2m— ${text} —\x1b[0m\r\n`);
    };
    return () => {
      socket.onclose = null;
      window.clearTimeout(retryTimer.current);
      socket.close();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session, state.nodeId]);

  return (
    <DeskWindow
      actions={
        <>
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
            <button
              aria-label={t("terminal.reconnect")}
              className="term-btn"
              title={t("terminal.reconnect")}
              type="button"
              onClick={() => {
                retries.current = 0;
                setSession((v) => v + 1);
              }}
            >
              <RotateCw className="size-3.5" />
            </button>
          ) : null}
        </>
      }
      className={broadcasting && state.broadcast ? "term-window-broadcast" : ""}
      icon={<SquareTerminal className="size-3.5 shrink-0 opacity-70" />}
      label={t("terminal.title", { node: name })}
      state={state}
      status={
        <>
          <span className={`term-status term-status-${status}`} title={reason || t(STATUS_KEY[status])} />
          <span className="truncate text-[11px] text-muted">{reason || t(STATUS_KEY[status])}</span>
        </>
      }
      title={name}
    >
      <div ref={hostRef} className="term-body" />
    </DeskWindow>
  );
}
