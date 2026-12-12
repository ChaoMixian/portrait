import { Eye, Gauge, Monitor, MousePointerClick, RotateCw } from "lucide-react";
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type WheelEvent as ReactWheelEvent,
} from "react";
import { useI18n } from "../i18n";
import { nodeNameById } from "../lib";
import type { TerminalWindowState } from "../terminals";
import type { Snapshot } from "../types";
import DeskWindow from "./DeskWindow";

type Status = "connecting" | "open" | "closed";

interface ScreenInfo {
  width: number;
  height: number;
  platform: string;
  backend: string;
  inputSupported: boolean;
}

interface QualityPreset {
  id: "low" | "balanced" | "high";
  labelKey: "screen.qualityLow" | "screen.qualityBalanced" | "screen.qualityHigh";
  fps: number;
  quality: number;
  maxWidth: number;
}

const PRESETS: QualityPreset[] = [
  { id: "balanced", labelKey: "screen.qualityBalanced", fps: 6, quality: 68, maxWidth: 1440 },
  { id: "high", labelKey: "screen.qualityHigh", fps: 10, quality: 78, maxWidth: 1920 },
  { id: "low", labelKey: "screen.qualityLow", fps: 3, quality: 52, maxWidth: 1024 },
];

const MAX_RETRIES = 6;
const MODIFIER_KEYS = new Set(["Shift", "Control", "Alt", "Meta", "CapsLock"]);

function screenURL(nodeId: string, preset: QualityPreset): string {
  const scheme = window.location.protocol === "https:" ? "wss" : "ws";
  const params = new URLSearchParams({
    node: nodeId,
    fps: String(preset.fps),
    quality: String(preset.quality),
    maxWidth: String(preset.maxWidth),
  });
  return `${scheme}://${window.location.host}/ws/screen?${params.toString()}`;
}

export default function ScreenWindow({ state, snapshot }: { state: TerminalWindowState; snapshot: Snapshot }) {
  const { t } = useI18n();
  const name = nodeNameById(snapshot, state.nodeId);
  const screenErrorText = (raw: string) => {
    if (raw.includes("screen recording permission")) {
      return t("screen.permissionDenied");
    }
    if (raw.startsWith("screen: capture failed")) {
      return t("screen.captureFailed", { detail: raw.slice("screen: capture failed".length).trim() });
    }
    return raw;
  };
  const [presetIndex, setPresetIndex] = useState(0);
  const preset = PRESETS[presetIndex];
  const [status, setStatus] = useState<Status>("connecting");
  const [info, setInfo] = useState<ScreenInfo | null>(null);
  const [frameUrl, setFrameUrl] = useState("");
  const [error, setError] = useState("");
  const [control, setControl] = useState(false);
  const [session, setSession] = useState(0);
  const [fpsNow, setFpsNow] = useState(0);

  const socketRef = useRef<WebSocket | null>(null);
  const stageRef = useRef<HTMLDivElement>(null);
  const imgRef = useRef<HTMLImageElement>(null);
  const presetRef = useRef(preset);
  presetRef.current = preset;
  const currentUrlRef = useRef("");
  const staleUrlRef = useRef("");
  const retriesRef = useRef(0);
  const retryTimerRef = useRef(0);
  const lastMoveRef = useRef(0);
  const lastWheelRef = useRef(0);
  const frameTimesRef = useRef<number[]>([]);

  const revokeUrls = useCallback(() => {
    if (staleUrlRef.current) {
      URL.revokeObjectURL(staleUrlRef.current);
      staleUrlRef.current = "";
    }
    if (currentUrlRef.current) {
      URL.revokeObjectURL(currentUrlRef.current);
      currentUrlRef.current = "";
    }
  }, []);

  useEffect(() => {
    let cancelled = false;
    window.clearTimeout(retryTimerRef.current);
    setStatus("connecting");
    setError("");

    const socket = new WebSocket(screenURL(state.nodeId, presetRef.current));
    socket.binaryType = "blob";
    socketRef.current = socket;

    socket.addEventListener("open", () => {
      if (cancelled) return;
      retriesRef.current = 0;
      setStatus("open");
      setError("");
    });

    socket.addEventListener("message", (event) => {
      if (cancelled) return;
      if (event.data instanceof Blob) {
        const nextUrl = URL.createObjectURL(event.data);
        if (staleUrlRef.current) {
          URL.revokeObjectURL(staleUrlRef.current);
        }
        staleUrlRef.current = currentUrlRef.current;
        currentUrlRef.current = nextUrl;
        setFrameUrl(nextUrl);
        setError("");
        const now = performance.now();
        const recent = frameTimesRef.current.filter((stamp) => now - stamp < 2000);
        recent.push(now);
        frameTimesRef.current = recent;
        setFpsNow(Math.round((recent.length / 2) * 10) / 10);
        return;
      }
      if (typeof event.data === "string") {
        try {
          const msg = JSON.parse(event.data) as { type?: string; info?: ScreenInfo; error?: string };
          if (msg.type === "info" && msg.info) {
            setInfo(msg.info);
            if (!msg.info.inputSupported) {
              setControl(false);
            }
          } else if (msg.type === "error" && msg.error) {
            setError(screenErrorText(msg.error));
          }
        } catch {
          // ignore malformed control frame
        }
      }
    });

    socket.addEventListener("close", (event) => {
      if (cancelled) return;
      setStatus("closed");
      setFpsNow(0);
      const reason = event.reason || t("screen.lost");
      if (event.code === 4001 && retriesRef.current < MAX_RETRIES) {
        const delaySec = Math.min(2 * 2 ** retriesRef.current, 16);
        retriesRef.current += 1;
        setError(`${reason} · ${t("screen.reconnectingIn", { seconds: delaySec })}`);
        retryTimerRef.current = window.setTimeout(() => {
          if (!cancelled) {
            setSession((n) => n + 1);
          }
        }, delaySec * 1000);
      } else {
        setError(reason);
      }
    });

    return () => {
      cancelled = true;
      window.clearTimeout(retryTimerRef.current);
      socket.close();
      if (socketRef.current === socket) {
        socketRef.current = null;
      }
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [state.nodeId, session]);

  useEffect(() => revokeUrls, [revokeUrls]);

  const cyclePreset = () => {
    const nextIndex = (presetIndex + 1) % PRESETS.length;
    const next = PRESETS[nextIndex];
    setPresetIndex(nextIndex);
    const socket = socketRef.current;
    if (socket?.readyState === WebSocket.OPEN) {
      socket.send(
        JSON.stringify({
          kind: "config",
          fps: next.fps,
          quality: next.quality,
          maxWidth: next.maxWidth,
        }),
      );
    }
  };

  const reconnect = () => {
    retriesRef.current = 0;
    window.clearTimeout(retryTimerRef.current);
    setSession((n) => n + 1);
  };

  const sendInput = useCallback(
    (payload: Record<string, unknown>) => {
      if (!control || !info?.inputSupported) return;
      const socket = socketRef.current;
      if (socket?.readyState !== WebSocket.OPEN) return;
      socket.send(JSON.stringify({ kind: "input", ...payload }));
    },
    [control, info?.inputSupported],
  );

  const normalizedCoords = (clientX: number, clientY: number): { x: number; y: number } | null => {
    const img = imgRef.current;
    if (!img) return null;
    const rect = img.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return null;
    const x = (clientX - rect.left) / rect.width;
    const y = (clientY - rect.top) / rect.height;
    if (x < 0 || x > 1 || y < 0 || y > 1) return null;
    return { x, y };
  };

  const handleMouseDown = (event: ReactMouseEvent<HTMLImageElement>) => {
    if (!control || !info?.inputSupported) return;
    stageRef.current?.focus();
    const pt = normalizedCoords(event.clientX, event.clientY);
    if (!pt) return;
    if (event.button === 2) {
      event.preventDefault();
      sendInput({ type: "click", x: pt.x, y: pt.y, button: 3 });
    } else if (event.button === 1) {
      event.preventDefault();
      sendInput({ type: "click", x: pt.x, y: pt.y, button: 2 });
    } else if (event.button === 0 && event.detail <= 1) {
      sendInput({ type: "click", x: pt.x, y: pt.y, button: 1 });
    }
  };

  const handleDoubleClick = (event: ReactMouseEvent<HTMLImageElement>) => {
    if (!control || !info?.inputSupported || event.button !== 0) return;
    const pt = normalizedCoords(event.clientX, event.clientY);
    if (!pt) return;
    sendInput({ type: "click", x: pt.x, y: pt.y, button: 1, double: true });
  };

  const handleMouseMove = (event: ReactMouseEvent<HTMLImageElement>) => {
    if (!control || !info?.inputSupported) return;
    const now = performance.now();
    if (now - lastMoveRef.current < 120) return;
    const pt = normalizedCoords(event.clientX, event.clientY);
    if (!pt) return;
    lastMoveRef.current = now;
    sendInput({ type: "move", x: pt.x, y: pt.y });
  };

  const handleWheel = (event: ReactWheelEvent<HTMLImageElement>) => {
    if (!control || !info?.inputSupported) return;
    event.preventDefault();
    const now = performance.now();
    if (now - lastWheelRef.current < 80) return;
    const pt = normalizedCoords(event.clientX, event.clientY);
    if (!pt) return;
    lastWheelRef.current = now;
    sendInput({ type: "wheel", x: pt.x, y: pt.y, dy: event.deltaY < 0 ? 3 : -3 });
  };

  const handleKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (!control || !info?.inputSupported) return;
    if (MODIFIER_KEYS.has(event.key)) return;
    event.preventDefault();
    const hasMod = event.ctrlKey || event.altKey || event.metaKey;
    const isNonAsciiText = !hasMod && event.key.length === 1 && event.key.charCodeAt(0) > 127;
    if (isNonAsciiText) {
      sendInput({ type: "text", text: event.key });
      return;
    }
    sendInput({
      type: "key",
      key: event.key,
      ctrl: event.ctrlKey,
      alt: event.altKey,
      shift: event.shiftKey,
      meta: event.metaKey,
    });
  };

  const canControl = Boolean(info?.inputSupported && status === "open");
  const statusTitle =
    status === "open" ? t("screen.connected") : status === "connecting" ? t("screen.connecting") : t("screen.disconnected");

  return (
    <DeskWindow
      actions={
        <>
          <button
            className="term-btn screen-pill-btn"
            title={t("screen.switchQuality")}
            type="button"
            onClick={cyclePreset}
          >
            <Gauge className="size-3.5" />
            <span>{t(preset.labelKey)}</span>
          </button>
          <button
            className={`term-btn screen-pill-btn ${control ? "term-btn-on" : ""}`}
            disabled={!canControl}
            title={info && !info.inputSupported ? t("screen.inputUnsupported") : control ? t("screen.controlHint") : t("screen.controlOn")}
            type="button"
            onClick={() => {
              const next = !control;
              setControl(next);
              if (next) stageRef.current?.focus();
            }}
          >
            {control ? <MousePointerClick className="size-3.5" /> : <Eye className="size-3.5" />}
            <span>{control ? t("screen.controlOn") : t("screen.controlOff")}</span>
          </button>
          <button
            aria-label={t("screen.reconnect")}
            className="term-btn"
            title={t("screen.reconnect")}
            type="button"
            onClick={reconnect}
          >
            <RotateCw className="size-3.5" />
          </button>
        </>
      }
      className="screen-window"
      icon={<Monitor className="size-3.5 shrink-0 text-muted" />}
      label={t("screen.title", { node: name })}
      state={state}
      status={
        <>
          <span className={`term-status term-status-${status}`} title={statusTitle} />
          {info ? (
            <span className="hidden text-[10px] tabular-nums text-muted sm:inline">
              {info.width}×{info.height}
              {fpsNow > 0 ? ` · ${fpsNow.toFixed(0)} fps` : ""}
            </span>
          ) : null}
        </>
      }
      title={t("screen.title", { node: name })}
    >
      <div
        ref={stageRef}
        className={`screen-stage ${control ? "screen-stage-control" : ""}`}
        tabIndex={0}
        onKeyDown={handleKeyDown}
      >
        {frameUrl ? (
          <img
            ref={imgRef}
            alt={t("screen.title", { node: name })}
            className="screen-frame"
            draggable={false}
            src={frameUrl}
            onContextMenu={(event) => {
              if (control) event.preventDefault();
            }}
            onDoubleClick={handleDoubleClick}
            onLoad={() => {
              if (staleUrlRef.current) {
                URL.revokeObjectURL(staleUrlRef.current);
                staleUrlRef.current = "";
              }
            }}
            onMouseDown={handleMouseDown}
            onMouseMove={handleMouseMove}
            onWheel={handleWheel}
          />
        ) : null}

        {!frameUrl && status !== "closed" && !error ? (
          <div className="screen-overlay">
            <Monitor className="size-6 text-muted" strokeWidth={1.5} />
            <span>{status === "connecting" ? t("screen.connecting") : t("screen.waitingFrame")}</span>
          </div>
        ) : null}

        {error ? (
          <div className={`screen-banner ${frameUrl ? "screen-banner-float" : ""}`}>
            <span className="truncate">{error}</span>
            {status === "closed" ? (
              <button className="screen-retry-btn" type="button" onClick={reconnect}>
                <RotateCw className="size-3" />
                {t("screen.reconnect")}
              </button>
            ) : null}
          </div>
        ) : null}
      </div>
    </DeskWindow>
  );
}
