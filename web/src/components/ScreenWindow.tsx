import {
  Activity,
  Lock,
  Clipboard,
  Eye,
  Gauge,
  Monitor,
  MoreHorizontal,
  MousePointerClick,
  RotateCw,
  ShieldAlert,
  Volume2,
  VolumeX,
} from "lucide-react";
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  type WheelEvent as ReactWheelEvent,
} from "react";
import { api } from "../api";
import { deviceAccentColor } from "../fileKinds";
import { hidUsage, modifierBit } from "../hid";
import { useI18n } from "../i18n";
import { nodeNameById } from "../lib";
import { desktopWorkArea, useTerminals, type TerminalWindowState } from "../terminals";
import type { Snapshot } from "../types";
import ContextMenu, { type ContextMenuEntry } from "./ContextMenu";
import DeskWindow, { TITLEBAR_H } from "./DeskWindow";
import WindowIcon from "./WindowIcon";

type Status = "connecting" | "open" | "closed";
type VideoCodec = "h264" | "hevc" | "av1";

interface DisplayInfo {
  id: string;
  name: string;
  x?: number;
  y?: number;
  width: number;
  height: number;
  refresh?: number;
  primary?: boolean;
}

interface ScreenInfo {
  width: number;
  height: number;
  platform: string;
  backend: string;
  inputSupported: boolean;
  codec?: VideoCodec;
  codecString?: string;
  target?: string;
  display?: string;
  displays?: DisplayInfo[];
  window?: string;
  windowTitle?: string;
  windowApp?: string;
  windows?: Array<{ id: string; width: number; height: number }>;
  audio?: boolean;
  clipboard?: boolean;
  inputBlocked?: boolean;
}

type ScreenMenuKind = "resolution" | "bitrate" | "fps" | "more";

const RESOLUTIONS = [
  { label: "720p", maxWidth: 1280 },
  { label: "1080p", maxWidth: 1920 },
  { label: "1440p", maxWidth: 2560 },
] as const;

const BITRATES = [
  { label: "auto", bitrate: 0 },
  { label: "8M", bitrate: 8000 },
  { label: "16M", bitrate: 16000 },
  { label: "32M", bitrate: 32000 },
] as const;

const FRAME_RATES = [
  { fps: 30 },
  { fps: 60 },
] as const;

const MAX_RETRIES = 6;
const WS_VIDEO = 1;
const WS_AUDIO = 2;

let acceptPromise: Promise<string> | null = null;

function supportsVideoDecoder(): boolean {
  return typeof window !== "undefined" && "VideoDecoder" in window;
}

function supportsAudioDecoder(): boolean {
  return typeof window !== "undefined" && "AudioDecoder" in window;
}

function safeCloseDecoder(decoder: VideoDecoder | AudioDecoder | null) {
  if (!decoder) return;
  try {
    if (decoder.state !== "closed") decoder.close();
  } catch {
    // Already closed or torn down by the browser.
  }
}

function safeCloseFrame(frame: VideoFrame | null) {
  if (!frame) return;
  try {
    frame.close();
  } catch {
    // Already closed.
  }
}

function safeCloseAudioContext(ctx: AudioContext | null) {
  if (!ctx) return;
  try {
    if (ctx.state !== "closed") void ctx.close().catch(() => {});
  } catch {
    // Already closed.
  }
}

async function detectAccept(): Promise<string> {
  if (!supportsVideoDecoder()) return "";
  if (acceptPromise) return acceptPromise;
  acceptPromise = (async () => {
    const checks: Array<{ name: string; codec: string }> = [
      { name: "hevc", codec: "hvc1.1.6.L150.B0" },
      { name: "hevc", codec: "hvc1.1.6.L123.B0" },
      { name: "hevc", codec: "hvc1.1.6.L93.B0" },
      { name: "av1", codec: "av01.0.05M.08" },
      { name: "h264", codec: "avc1.42E01E" },
    ];
    const accepted: string[] = [];
    for (const check of checks) {
      if (accepted.includes(check.name)) continue;
      try {
        const support = await VideoDecoder.isConfigSupported({
          codec: check.codec,
          codedWidth: 1920,
          codedHeight: 1080,
          optimizeForLatency: true,
        });
        if (support.supported) accepted.push(check.name);
      } catch {
        // Not every codec string is understood by every browser.
      }
    }
    return accepted.join(",");
  })();
  return acceptPromise;
}

function screenURL(
  nodeId: string,
  settings: { maxWidth: number; fps: number; bitrate: number },
  options: { accept: string; display: string; windowId: string; audio: boolean },
): string {
  const scheme = window.location.protocol === "https:" ? "wss" : "ws";
  const params = new URLSearchParams({
    node: nodeId,
    codec: "auto",
    accept: options.accept,
    fps: String(settings.fps),
    maxWidth: String(settings.maxWidth),
    bitrate: String(settings.bitrate),
  });
  if (options.display) params.set("display", options.display);
  if (options.windowId) params.set("window", options.windowId);
  if (options.audio) params.set("audio", "1");
  return `${scheme}://${window.location.host}/ws/screen?${params.toString()}`;
}

function videoConfigs(info: ScreenInfo): VideoDecoderConfig[] {
  const hwBase: Omit<VideoDecoderConfig, "codec"> = {
    codedWidth: info.width,
    codedHeight: info.height,
    optimizeForLatency: true,
    hardwareAcceleration: "prefer-hardware",
  };
  const base: Omit<VideoDecoderConfig, "codec"> = {
    codedWidth: info.width,
    codedHeight: info.height,
    optimizeForLatency: true,
  };
  switch (info.codec) {
    case "hevc":
      return [
        { ...hwBase, codec: info.codecString || "hvc1.1.6.L150.B0" },
        { ...hwBase, codec: "hvc1.1.6.L150.B0" },
        { ...hwBase, codec: "hvc1.1.6.L123.B0" },
        { ...hwBase, codec: "hvc1.1.6.L93.B0" },
        { ...hwBase, codec: "hev1.1.6.L150.B0" },
        { ...base, codec: info.codecString || "hvc1.1.6.L150.B0" },
        { ...base, codec: "hvc1.1.6.L123.B0" },
        { ...base, codec: info.codecString || "hvc1.1.6.L93.B0" },
        { ...base, codec: "hvc1.1.6.L93.B0" },
        { ...base, codec: "hev1.1.6.L93.B0" },
      ];
    case "av1":
      return [
        { ...hwBase, codec: info.codecString || "av01.0.05M.08" },
        { ...base, codec: info.codecString || "av01.0.05M.08" },
        { ...base, codec: "av01.0.05M.08" },
      ];
    default:
      {
        const codec = info.codecString || "avc1.64002A";
        const hwAnnexB = { ...hwBase, codec, avc: { format: "annexb" } } as VideoDecoderConfig & {
          avc: { format: "annexb" };
        };
        const annexB = { ...base, codec, avc: { format: "annexb" } } as VideoDecoderConfig & {
          avc: { format: "annexb" };
        };
        return [
          hwAnnexB,
          annexB,
          { ...base, codec },
          { ...base, codec: "avc1.64002A", avc: { format: "annexb" } } as VideoDecoderConfig & {
            avc: { format: "annexb" };
          },
          { ...base, codec: "avc1.42E01E", avc: { format: "annexb" } } as VideoDecoderConfig & {
            avc: { format: "annexb" };
          },
        ];
      }
  }
}

function isVideoCodec(codec?: string): codec is VideoCodec {
  return codec === "h264" || codec === "hevc" || codec === "av1";
}

export default function ScreenWindow({ state, snapshot }: { state: TerminalWindowState; snapshot: Snapshot }) {
  const { t } = useI18n();
  const { update } = useTerminals();
  const name = nodeNameById(snapshot, state.nodeId);
  const classifyPermission = (raw: string): "screen" | "accessibility" | null => {
    const lower = raw.toLowerCase();
    if (lower.includes("screen recording permission")) return "screen";
    if (lower.includes("accessibility permission")) return "accessibility";
    return null;
  };
  const screenErrorText = (raw: string) => {
    const perm = classifyPermission(raw);
    if (perm === "screen") return t("screen.permissionDenied");
    if (perm === "accessibility") return t("screen.inputPermissionDenied");
    if (raw.startsWith("screen: capture failed")) {
      return t("screen.captureFailed", { detail: raw.slice("screen: capture failed".length).trim() });
    }
    return raw;
  };

  const [resolutionIndex, setResolutionIndex] = useState(1);
  const [bitrateIndex, setBitrateIndex] = useState(0);
  const [fpsIndex, setFpsIndex] = useState(1);
  const resolution = RESOLUTIONS[resolutionIndex];
  const bitrateOption = BITRATES[bitrateIndex];
  const frameRate = FRAME_RATES[fpsIndex];
  const [status, setStatus] = useState<Status>("connecting");
  const [info, setInfo] = useState<ScreenInfo | null>(null);
  const [hasFrame, setHasFrame] = useState(false);
  const [error, setError] = useState("");
  const [missingPerm, setMissingPerm] = useState<"screen" | "accessibility" | null>(null);
  const [requestingPerm, setRequestingPerm] = useState(false);
  const [control, setControl] = useState(true);
  const [sound, setSound] = useState(false);
  const [session, setSession] = useState(0);
  const [fpsNow, setFpsNow] = useState(0);
  const [stageWidth, setStageWidth] = useState(state.width);
  const [menu, setMenu] = useState<{
    kind: ScreenMenuKind;
    x: number;
    y: number;
    width: number;
    height: number;
  } | null>(null);

  const socketRef = useRef<WebSocket | null>(null);
  const stageRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const ctxRef = useRef<CanvasRenderingContext2D | null>(null);
  const pendingFrameRef = useRef<VideoFrame | null>(null);
  const paintRafRef = useRef(0);
  const minimizedRef = useRef(state.minimized);
  minimizedRef.current = state.minimized;
  const mediaRef = useRef<HTMLCanvasElement | null>(null);
  const decoderRef = useRef<VideoDecoder | null>(null);
  const audioDecoderRef = useRef<AudioDecoder | null>(null);
  const audioCtxRef = useRef<AudioContext | null>(null);
  const nextAudioAtRef = useRef(0);
  const codecRef = useRef<VideoCodec | "">("");
  const decoderKeyRef = useRef("");
  const acceptRef = useRef("");
  const displayRef = useRef("");
  const windowIdRef = useRef(state.windowId || "");
  windowIdRef.current = state.windowId || "";
  const accent = deviceAccentColor(state.nodeId);
  const isFusionWindow = Boolean(state.windowId);
  const userViewOnlyRef = useRef(false);
  const audioWantedRef = useRef(false);
  const soundRef = useRef(false);
  const controlRef = useRef(true);
  const lastKeyframeRef = useRef(0);
  const awaitingKeyframeRef = useRef(true);
  const decoderErrorsRef = useRef(0);
  const hasFrameRef = useRef(false);
  const firstFrameTimerRef = useRef(0);
  const lastFpsUpdateRef = useRef(0);
  const settingsRef = useRef({
    maxWidth: resolution.maxWidth,
    fps: frameRate.fps,
    bitrate: bitrateOption.bitrate,
  });
  settingsRef.current = {
    maxWidth: resolution.maxWidth,
    fps: frameRate.fps,
    bitrate: bitrateOption.bitrate,
  };
  const retriesRef = useRef(0);
  const retryTimerRef = useRef(0);
  const lastMoveRef = useRef(0);
  const lastWheelRef = useRef(0);
  const frameTimesRef = useRef<number[]>([]);
  const heldKeysRef = useRef(new Set<string>());
  const heldButtonsRef = useRef(new Set<number>());
  const pointerDownRef = useRef(false);
  const lastGamepadsRef = useRef<string[]>([]);

  soundRef.current = sound;
  controlRef.current = control;

  useEffect(() => {
    const el = stageRef.current;
    if (!el) return;
    const measure = () => {
      const width = el.clientWidth;
      if (width > 0) setStageWidth(width);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  // Fit both remote desktops and projected app windows to the stream's exact
  // aspect ratio so the picture never sits between black bars.
  const fittedRef = useRef<{ aspect: number } | null>(null);
  const contentAspect = info && info.width > 0 && info.height > 0 ? info.width / info.height : 0;
  useEffect(() => {
    if (!info || !contentAspect || state.maximized || state.snap) return;
    const previous = fittedRef.current;
    if (previous && Math.abs(previous.aspect - contentAspect) / contentAspect < 0.01) return;
    const area = desktopWorkArea();
    const maxW = area.width * 0.92;
    const maxH = area.height * 0.92 - TITLEBAR_H;
    let width: number;
    if (previous) {
      width = state.width;
    } else if (isFusionWindow) {
      const host = info.windows?.find((win) => win.id === info.window);
      width = info.platform === "darwin" && host?.width ? host.width : info.width;
    } else {
      width = Math.max(state.width, 940);
    }
    width = Math.min(width, maxW, maxH * contentAspect);
    width = Math.max(360, Math.round(width));
    const height = Math.round(width / contentAspect) + TITLEBAR_H;
    const x = Math.min(Math.max(area.left + 8, state.x), area.left + area.width - width - 8);
    const y = Math.min(Math.max(area.top + 8, state.y), area.top + area.height - height - 8);
    fittedRef.current = { aspect: contentAspect };
    update(state.id, { width, height, x: Math.max(area.left, x), y: Math.max(area.top, y) });
  }, [contentAspect, info, isFusionWindow, state.id, state.maximized, state.snap, state.width, state.x, state.y, update]);

  useEffect(() => {
    let cancelled = false;
    let socket: WebSocket | null = null;
    window.clearTimeout(retryTimerRef.current);
    setStatus("connecting");
    setError("");
    setInfo(null);
    setHasFrame(false);
    hasFrameRef.current = false;
    codecRef.current = "";
    decoderKeyRef.current = "";
    lastKeyframeRef.current = 0;
    awaitingKeyframeRef.current = true;
    decoderErrorsRef.current = 0;
    frameTimesRef.current = [];

    const connect = async () => {
      if (!supportsVideoDecoder()) {
        setStatus("closed");
        setError(t("screen.webcodecsUnavailable"));
        return;
      }
      const accept = await detectAccept();
      if (cancelled) return;
      acceptRef.current = accept;
      socket = new WebSocket(
        screenURL(state.nodeId, settingsRef.current, {
          accept,
          display: displayRef.current,
          windowId: windowIdRef.current,
          audio: audioWantedRef.current,
        }),
      );
      socket.binaryType = "arraybuffer";
      socketRef.current = socket;

      socket.addEventListener("open", () => {
        if (cancelled) return;
        retriesRef.current = 0;
        setStatus("open");
        setError("");
      });

      const requestKeyframe = () => {
        const now = performance.now();
        if (now - lastKeyframeRef.current < 500) return;
        lastKeyframeRef.current = now;
        if (socket?.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({ kind: "config", keyframe: true }));
        }
      };

      const failVideo = (codec: string) => {
        if (cancelled) return;
        window.clearTimeout(firstFrameTimerRef.current);
        safeCloseDecoder(decoderRef.current);
        decoderRef.current = null;
        decoderKeyRef.current = "";
        codecRef.current = "";
        hasFrameRef.current = false;
        setHasFrame(false);
        const message = t("screen.codecUnsupported", { codec: codec || "unknown" });
        setStatus("closed");
        setError(message);
        try {
          socket?.close(4002, message);
        } catch {
          // Ignore close errors.
        }
      };

      const setupVideoDecoder = async (screenInfo: ScreenInfo) => {
        const key = `${screenInfo.codec}:${screenInfo.width}x${screenInfo.height}`;
        if (decoderRef.current && decoderKeyRef.current === key) return;
        safeCloseDecoder(decoderRef.current);
        decoderRef.current = null;
        decoderKeyRef.current = key;
        codecRef.current = screenInfo.codec ?? "";
        awaitingKeyframeRef.current = true;
        if (!isVideoCodec(screenInfo.codec)) return;
        try {
          let config: VideoDecoderConfig | null = null;
          for (const candidate of videoConfigs(screenInfo)) {
            try {
              const support = await VideoDecoder.isConfigSupported(candidate);
              if (cancelled) return;
              if (support.supported) {
                config = candidate;
                break;
              }
            } catch {
              // Try next candidate.
            }
          }
          if (!config) {
            failVideo(screenInfo.codec ?? "unknown");
            return;
          }
          const decoder = new VideoDecoder({
            output: (frame) => {
              if (cancelled || minimizedRef.current) {
                safeCloseFrame(frame);
                return;
              }
              safeCloseFrame(pendingFrameRef.current);
              pendingFrameRef.current = frame;
              if (paintRafRef.current) return;
              paintRafRef.current = window.requestAnimationFrame(() => {
                paintRafRef.current = 0;
                const nextFrame = pendingFrameRef.current;
                pendingFrameRef.current = null;
                if (!nextFrame) return;
                if (cancelled) {
                  safeCloseFrame(nextFrame);
                  return;
                }
                const canvas = canvasRef.current;
                if (canvas) {
                  const width = nextFrame.displayWidth || screenInfo.width;
                  const height = nextFrame.displayHeight || screenInfo.height;
                  if (canvas.width !== width) canvas.width = width;
                  if (canvas.height !== height) canvas.height = height;
                  let ctx = ctxRef.current;
                  if (!ctx || ctx.canvas !== canvas) {
                    ctx = canvas.getContext("2d", { alpha: false });
                    ctxRef.current = ctx;
                  }
                  if (ctx) {
                    ctx.drawImage(nextFrame, 0, 0, canvas.width, canvas.height);
                    if (!hasFrameRef.current) {
                      window.clearTimeout(firstFrameTimerRef.current);
                      hasFrameRef.current = true;
                      decoderErrorsRef.current = 0;
                      setHasFrame(true);
                    }
                    const now = performance.now();
                    const recent = frameTimesRef.current.filter((stamp) => now - stamp < 2000);
                    recent.push(now);
                    frameTimesRef.current = recent;
                    if (now - lastFpsUpdateRef.current >= 500) {
                      lastFpsUpdateRef.current = now;
                      setFpsNow(Math.round((recent.length / 2) * 10) / 10);
                    }
                  }
                }
                safeCloseFrame(nextFrame);
              });
            },
            error: () => {
              if (cancelled) return;
              if (decoderErrorsRef.current < 3) {
                decoderErrorsRef.current += 1;
                safeCloseDecoder(decoderRef.current);
                decoderRef.current = null;
                decoderKeyRef.current = "";
                awaitingKeyframeRef.current = true;
                void setupVideoDecoder(screenInfo);
                requestKeyframe();
                return;
              }
              failVideo(screenInfo.codec ?? "unknown");
            },
          });
          decoder.configure(config);
          decoderRef.current = decoder;
          requestKeyframe();
          window.clearTimeout(firstFrameTimerRef.current);
          firstFrameTimerRef.current = window.setTimeout(() => {
            if (!cancelled && !hasFrameRef.current) {
              failVideo(screenInfo.codec ?? "unknown");
            }
          }, 6000);
        } catch {
          failVideo(screenInfo.codec ?? "unknown");
        }
      };

      const setupAudioDecoder = async (screenInfo: ScreenInfo) => {
        if (audioDecoderRef.current) return;
        if (!screenInfo.audio || !supportsAudioDecoder()) return;
        const config: AudioDecoderConfig = {
          codec: "opus",
          sampleRate: 48000,
          numberOfChannels: 2,
        };
        try {
          const support = await AudioDecoder.isConfigSupported(config);
          if (cancelled || !support.supported) return;
          const decoder = new AudioDecoder({
            output: (data) => {
              const ctx = audioCtxRef.current;
              if (!ctx || !soundRef.current) {
                data.close();
                return;
              }
              try {
                const channels = Math.max(1, data.numberOfChannels);
                const buffer = ctx.createBuffer(channels, data.numberOfFrames, data.sampleRate);
                for (let channel = 0; channel < channels; channel++) {
                  try {
                    data.copyTo(buffer.getChannelData(channel), {
                      planeIndex: channel,
                      format: "f32-planar",
                    });
                  } catch {
                    data.copyTo(buffer.getChannelData(channel), { planeIndex: channel });
                  }
                }
                const now = ctx.currentTime;
                let at = Math.max(now + 0.06, nextAudioAtRef.current);
                if (at > now + 0.5) at = now + 0.06;
                const source = ctx.createBufferSource();
                source.buffer = buffer;
                source.connect(ctx.destination);
                source.start(at);
                nextAudioAtRef.current = at + buffer.duration;
              } finally {
                data.close();
              }
            },
            error: () => {},
          });
          decoder.configure(config);
          audioDecoderRef.current = decoder;
        } catch {
          // Audio is optional; video keeps working if Opus is unavailable.
        }
      };

      const handleVideo = (raw: Uint8Array) => {
        const decoder = decoderRef.current;
        if (!decoder || decoder.state !== "configured" || raw.length < 9) return;
        const view = new DataView(raw.buffer, raw.byteOffset, raw.byteLength);
        const keyframe = (raw[0] & 1) !== 0;
        const pts = Number(view.getBigUint64(1, false));
        if (awaitingKeyframeRef.current) {
          if (!keyframe) return;
          awaitingKeyframeRef.current = false;
        } else if (!keyframe && decoder.decodeQueueSize > 8) {
          awaitingKeyframeRef.current = true;
          requestKeyframe();
          return;
        }
        try {
          decoder.decode(
            new EncodedVideoChunk({
              type: keyframe ? "key" : "delta",
              timestamp: pts * 1000,
              data: raw.subarray(9),
            }),
          );
        } catch {
          awaitingKeyframeRef.current = true;
          requestKeyframe();
        }
      };

      const handleAudio = (raw: Uint8Array) => {
        if (!soundRef.current || raw.length <= 8) return;
        const decoder = audioDecoderRef.current;
        if (!decoder) return;
        try {
          const view = new DataView(raw.buffer, raw.byteOffset, raw.byteLength);
          const pts = Number(view.getBigUint64(0, true));
          decoder.decode(
            new EncodedAudioChunk({
              type: "key",
              timestamp: pts,
              data: raw.subarray(8),
            }),
          );
        } catch {
          // A late or malformed packet must not stop video playback.
        }
      };

      socket.addEventListener("message", (event) => {
        if (cancelled) return;
        if (event.data instanceof ArrayBuffer) {
          const bytes = new Uint8Array(event.data);
          if (bytes.length === 0) return;
          if (bytes[0] === WS_VIDEO) {
            handleVideo(bytes.subarray(1));
          } else if (bytes[0] === WS_AUDIO) {
            handleAudio(bytes.subarray(1));
          }
          return;
        }
        if (typeof event.data === "string") {
          try {
            const msg = JSON.parse(event.data) as { type?: string; info?: ScreenInfo; error?: string };
            if (msg.type === "info" && msg.info) {
              setInfo(msg.info);
              if (msg.info.display) displayRef.current = msg.info.display;
              if (!isVideoCodec(msg.info.codec)) {
                failVideo(msg.info.codec ?? "unknown");
                return;
              }
              void setupVideoDecoder(msg.info);
              void setupAudioDecoder(msg.info);
              if (!msg.info.inputSupported) {
                setControl(false);
              } else if (isFusionWindow || !userViewOnlyRef.current) {
                setControl(true);
              }
            } else if (msg.type === "error" && msg.error) {
              const perm = classifyPermission(msg.error);
              if (perm) setMissingPerm(perm);
              setError(screenErrorText(msg.error));
            } else if (msg.type === "clipboard") {
              const clipboard = (msg as { clipboard?: { text?: string } }).clipboard;
              if (clipboard?.text) {
                void navigator.clipboard?.writeText(clipboard.text).catch(() => {});
              }
            }
          } catch {
            // Ignore malformed control frames.
          }
        }
      });

      socket.addEventListener("close", (event) => {
        if (cancelled) return;
        setStatus("closed");
        setFpsNow(0);
        if (!isFusionWindow && userViewOnlyRef.current) {
          setControl(false);
        }
        const rawReason = event.reason || "";
        const perm = classifyPermission(rawReason);
        if (perm) setMissingPerm(perm);
        const reason = rawReason ? screenErrorText(rawReason) : t("screen.lost");
        if (event.code === 4001 && retriesRef.current < MAX_RETRIES) {
          const delaySec = Math.min(2 * 2 ** retriesRef.current, 16);
          retriesRef.current += 1;
          setError(`${reason} · ${t("screen.reconnectingIn", { seconds: delaySec })}`);
          retryTimerRef.current = window.setTimeout(() => {
            if (!cancelled) setSession((n) => n + 1);
          }, delaySec * 1000);
        } else {
          setError(reason);
        }
      });
    };

    void connect();

    return () => {
      cancelled = true;
      window.clearTimeout(retryTimerRef.current);
      if (paintRafRef.current) {
        window.cancelAnimationFrame(paintRafRef.current);
        paintRafRef.current = 0;
      }
      safeCloseFrame(pendingFrameRef.current);
      pendingFrameRef.current = null;
      ctxRef.current = null;
      safeCloseDecoder(decoderRef.current);
      decoderRef.current = null;
      decoderKeyRef.current = "";
      window.clearTimeout(firstFrameTimerRef.current);
      safeCloseDecoder(audioDecoderRef.current);
      audioDecoderRef.current = null;
      try {
        socket?.close();
      } catch {
        // Ignore close errors.
      }
      if (socketRef.current === socket) socketRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [state.nodeId, session]);

  useEffect(() => {
    return () => {
      safeCloseAudioContext(audioCtxRef.current);
      audioCtxRef.current = null;
    };
  }, []);

  const applyConfig = useCallback((patch: { maxWidth?: number; bitrate?: number; fps?: number }) => {
    const socket = socketRef.current;
    if (socket?.readyState === WebSocket.OPEN) {
      socket.send(JSON.stringify({ kind: "config", ...patch, keyframe: true }));
      return;
    }
    setSession((n) => n + 1);
  }, []);

  const chooseResolution = (index: number) => {
    setResolutionIndex(index);
    applyConfig({ maxWidth: RESOLUTIONS[index].maxWidth });
  };

  const chooseBitrate = (index: number) => {
    setBitrateIndex(index);
    applyConfig({ bitrate: BITRATES[index].bitrate });
  };

  const chooseFrameRate = (index: number) => {
    setFpsIndex(index);
    applyConfig({ fps: FRAME_RATES[index].fps });
  };

  const cycleResolution = () => chooseResolution((resolutionIndex + 1) % RESOLUTIONS.length);
  const cycleBitrate = () => chooseBitrate((bitrateIndex + 1) % BITRATES.length);
  const cycleFrameRate = () => chooseFrameRate((fpsIndex + 1) % FRAME_RATES.length);

  const bitrateLabel = (option: (typeof BITRATES)[number]) =>
    option.bitrate === 0 ? t("screen.bitrateAuto") : option.label;

  const cycleDisplay = () => {
    const displays = info?.displays ?? [];
    if (displays.length < 2) return;
    const current = displays.findIndex((display) => display.id === info?.display);
    const next = displays[(current + 1) % displays.length];
    displayRef.current = next.id;
    setInfo((old) => (old ? { ...old, display: next.id } : old));
    const socket = socketRef.current;
    if (socket?.readyState === WebSocket.OPEN) {
      socket.send(JSON.stringify({ kind: "config", display: next.id, keyframe: true }));
    }
  };

  const toggleSound = async () => {
    if (!info || !supportsAudioDecoder()) return;
    if (!audioCtxRef.current) {
      try {
        audioCtxRef.current = new AudioContext({ sampleRate: 48000 });
      } catch {
        audioCtxRef.current = new AudioContext();
      }
    }
    if (audioCtxRef.current.state === "suspended") {
      try {
        await audioCtxRef.current.resume();
      } catch {
        return;
      }
    }
    if (!audioWantedRef.current) {
      audioWantedRef.current = true;
      setSound(true);
      const socket = socketRef.current;
      if (socket?.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ kind: "config", audio: true }));
      }
      return;
    }
    if (soundRef.current) {
      setSound(false);
      audioWantedRef.current = false;
      const socket = socketRef.current;
      if (socket?.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ kind: "config", audio: false }));
      }
      return;
    }
    nextAudioAtRef.current = 0;
    setSound(true);
    const socket = socketRef.current;
    if (socket?.readyState === WebSocket.OPEN) {
      socket.send(JSON.stringify({ kind: "config", audio: true }));
    }
  };

  const sendClipboard = async () => {
    if (!info?.clipboard) return;
    try {
      const text = await navigator.clipboard.readText();
      const socket = socketRef.current;
      if (socket?.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({ kind: "clipboard", text }));
      }
    } catch {
      setError(t("screen.clipboardReadFailed"));
    }
  };

  const reconnect = () => {
    retriesRef.current = 0;
    window.clearTimeout(retryTimerRef.current);
    setMissingPerm(null);
    setError("");
    setSession((n) => n + 1);
  };

  const requestPermission = async (kind: "screen" | "accessibility") => {
    setMissingPerm(kind);
    setRequestingPerm(true);
    try {
      const res = await api.requestScreenPermission(state.nodeId, kind);
      const granted = kind === "screen" ? res.screenRecording : res.accessibility;
      if (granted) {
        reconnect();
      }
    } catch {
      // Older nodes may not support remote permission requests; keep instructions visible.
    } finally {
      setRequestingPerm(false);
    }
  };

  // Poll host permissions while waiting on macOS TCC approval and reconnect automatically once granted.
  useEffect(() => {
    if (!missingPerm) return;
    let active = true;
    const check = async () => {
      try {
        const perms = await api.getScreenPermissions(state.nodeId);
        if (!active) return;
        const granted = missingPerm === "screen" ? perms.screenRecording : perms.accessibility;
        if (granted) {
          setMissingPerm(null);
          setError("");
          retriesRef.current = 0;
          setSession((n) => n + 1);
        }
      } catch {
        // Ignore transient errors while polling.
      }
    };
    const timer = window.setInterval(() => void check(), 1500);
    const onFocus = () => void check();
    window.addEventListener("focus", onFocus);
    return () => {
      active = false;
      window.clearInterval(timer);
      window.removeEventListener("focus", onFocus);
    };
  }, [missingPerm, state.nodeId]);

  const sendInput = useCallback(
    (payload: Record<string, unknown>) => {
      if (!controlRef.current || !info?.inputSupported) return;
      const socket = socketRef.current;
      if (socket?.readyState !== WebSocket.OPEN) return;
      socket.send(JSON.stringify({ kind: "input", ...payload }));
    },
    [info?.inputSupported],
  );

  const normalizedCoords = (clientX: number, clientY: number, clampToEdge = false) => {
    const media = mediaRef.current;
    if (!media) return null;
    const rect = media.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return null;
    let left = rect.left;
    let top = rect.top;
    let width = rect.width;
    let height = rect.height;
    if (media.width > 0 && media.height > 0) {
      const scale = Math.min(rect.width / media.width, rect.height / media.height);
      width = media.width * scale;
      height = media.height * scale;
      left = rect.left + (rect.width - width) / 2;
      top = rect.top + (rect.height - height) / 2;
    }
    let x = (clientX - left) / width;
    let y = (clientY - top) / height;
    if (clampToEdge) {
      x = Math.min(1, Math.max(0, x));
      y = Math.min(1, Math.max(0, y));
    } else if (x < 0 || x > 1 || y < 0 || y > 1) {
      return null;
    }
    return { x, y };
  };

  const modifiers = () => {
    let bits = 0;
    for (const code of heldKeysRef.current) bits |= modifierBit(code);
    return bits;
  };

  const releaseHeld = () => {
    for (const code of heldKeysRef.current) {
      const usage = hidUsage(code);
      if (usage) {
        sendInput({ type: "key", usage, down: false, mods: 0 });
      }
    }
    heldKeysRef.current.clear();
    for (const button of heldButtonsRef.current) {
      sendInput({ type: "up", button });
    }
    heldButtonsRef.current.clear();
    pointerDownRef.current = false;
    for (let index = 0; index < lastGamepadsRef.current.length; index++) {
      if (lastGamepadsRef.current[index]) {
        sendInput({ type: "gamepad", index, buttons: 0, lt: 0, rt: 0, lx: 0, ly: 0, rx: 0, ry: 0 });
      }
    }
    lastGamepadsRef.current = [];
  };

  useEffect(() => {
    const blur = () => releaseHeld();
    window.addEventListener("blur", blur);
    return () => window.removeEventListener("blur", blur);
  });

  useEffect(() => {
    if (!control || !info?.inputSupported || status !== "open") {
      lastGamepadsRef.current = [];
      return;
    }
    let frame = 0;
    let last = 0;
    const poll = (now: number) => {
      frame = window.requestAnimationFrame(poll);
      if (now - last < 33) return;
      last = now;
      const pads = navigator.getGamepads?.() ?? [];
      for (let index = 0; index < Math.min(4, pads.length); index++) {
        const pad = pads[index];
        let state = "";
        if (pad && pad.connected) {
          let buttons = 0;
          const pressed = (i: number) => Boolean(pad.buttons[i]?.pressed);
          if (pressed(0)) buttons |= 0x1000;
          if (pressed(1)) buttons |= 0x2000;
          if (pressed(2)) buttons |= 0x4000;
          if (pressed(3)) buttons |= 0x8000;
          if (pressed(4)) buttons |= 0x0100;
          if (pressed(5)) buttons |= 0x0200;
          if (pressed(8)) buttons |= 0x0020;
          if (pressed(9)) buttons |= 0x0010;
          if (pressed(10)) buttons |= 0x0040;
          if (pressed(11)) buttons |= 0x0080;
          if (pressed(12)) buttons |= 0x0001;
          if (pressed(13)) buttons |= 0x0002;
          if (pressed(14)) buttons |= 0x0004;
          if (pressed(15)) buttons |= 0x0008;
          if (pressed(16)) buttons |= 0x0400;
          const axis = (i: number) => {
            const value = pad.axes[i] ?? 0;
            return Math.max(-32768, Math.min(32767, Math.round(value * (value < 0 ? 32768 : 32767))));
          };
          const trigger = (i: number) => Math.round(Math.max(0, Math.min(1, pad.buttons[i]?.value ?? 0)) * 255);
          const lx = axis(0);
          const ly = -axis(1);
          const rx = axis(2);
          const ry = -axis(3);
          const lt = trigger(6);
          const rt = trigger(7);
          state = `${buttons}:${lt}:${rt}:${lx}:${ly}:${rx}:${ry}`;
          if (state !== lastGamepadsRef.current[index]) {
            sendInput({ type: "gamepad", index, buttons, lt, rt, lx, ly, rx, ry });
          }
        } else if (lastGamepadsRef.current[index]) {
          sendInput({ type: "gamepad", index, buttons: 0, lt: 0, rt: 0, lx: 0, ly: 0, rx: 0, ry: 0 });
        }
        lastGamepadsRef.current[index] = state;
      }
    };
    frame = window.requestAnimationFrame(poll);
    return () => window.cancelAnimationFrame(frame);
  }, [control, info?.inputSupported, sendInput, status]);

  const handlePointerDown = (event: ReactPointerEvent<HTMLElement>) => {
    if (!control || !info?.inputSupported) return;
    event.preventDefault();
    stageRef.current?.focus();
    const point = normalizedCoords(event.clientX, event.clientY);
    if (!point) return;
    const button = event.button + 1;
    sendInput({ type: "move", x: point.x, y: point.y });
    sendInput({ type: "down", button, down: true, x: point.x, y: point.y });
    heldButtonsRef.current.add(button);
    pointerDownRef.current = true;
    try {
      event.currentTarget.setPointerCapture(event.pointerId);
    } catch {
      // Pointer capture is best-effort; drags still work inside the stage.
    }
  };

  const handlePointerUp = (event: ReactPointerEvent<HTMLElement>) => {
    if (!control || !info?.inputSupported) return;
    const point = normalizedCoords(event.clientX, event.clientY, true);
    if (point) sendInput({ type: "move", x: point.x, y: point.y });
    const button = event.button + 1;
    if (heldButtonsRef.current.delete(button)) {
      sendInput({ type: "up", button, down: false });
    }
    pointerDownRef.current = false;
    try {
      event.currentTarget.releasePointerCapture(event.pointerId);
    } catch {
      // Already released.
    }
  };

  const handlePointerMove = (event: ReactPointerEvent<HTMLElement>) => {
    if (!control || !info?.inputSupported) return;
    const now = performance.now();
    if (now - lastMoveRef.current < 16) return;
    const point = normalizedCoords(event.clientX, event.clientY, pointerDownRef.current);
    if (!point) return;
    lastMoveRef.current = now;
    sendInput({ type: "move", x: point.x, y: point.y });
  };

  const handleWheel = (event: ReactWheelEvent<HTMLElement>) => {
    if (!control || !info?.inputSupported) return;
    event.preventDefault();
    const now = performance.now();
    if (now - lastWheelRef.current < 40) return;
    const point = normalizedCoords(event.clientX, event.clientY);
    if (!point) return;
    lastWheelRef.current = now;
    const dx = Math.abs(event.deltaX) > 0 ? Math.sign(-event.deltaX) * 120 : 0;
    const dy = Math.abs(event.deltaY) > 0 ? Math.sign(-event.deltaY) * 120 : 0;
    sendInput({ type: "move", x: point.x, y: point.y });
    sendInput({ type: "wheel", dx, dy });
  };

  const handleKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (!control || !info?.inputSupported) return;
    event.preventDefault();
    const usage = hidUsage(event.code);
    if (!usage) {
      if (event.key.length === 1 && !event.ctrlKey && !event.altKey && !event.metaKey) {
        sendInput({ type: "text", text: event.key });
      }
      return;
    }
    heldKeysRef.current.add(event.code);
    sendInput({
      type: "key",
      usage,
      down: true,
      mods: modifiers(),
      system: event.ctrlKey || event.altKey || event.metaKey,
    });
  };

  const handleKeyUp = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (!control || !info?.inputSupported) return;
    event.preventDefault();
    const usage = hidUsage(event.code);
    heldKeysRef.current.delete(event.code);
    if (!usage) return;
    sendInput({
      type: "key",
      usage,
      down: false,
      mods: modifiers(),
      system: event.ctrlKey || event.altKey || event.metaKey,
    });
  };

  const canSwitchDisplay = !isFusionWindow && (info?.displays?.length ?? 0) > 1;
  const fusionTitle =
    (info?.windowApp || info?.windowTitle
      ? info.windowTitle && info.windowApp && info.windowTitle !== info.windowApp
        ? `${info.windowApp} — ${info.windowTitle}`
        : info.windowTitle || info.windowApp
      : state.windowApp && state.windowTitle && state.windowTitle !== state.windowApp
        ? `${state.windowApp} — ${state.windowTitle}`
        : state.windowTitle || state.windowApp) || t("screen.fusionWindow");
  const windowLabel = isFusionWindow ? fusionTitle : t("screen.title", { node: name });
  const displayName = info?.displays?.find((display) => display.id === info.display)?.name;
  const statusTitle =
    status === "open" ? t("screen.connected") : status === "connecting" ? t("screen.connecting") : t("screen.disconnected");
  const metaText = info
    ? `${info.width}×${info.height}${info.codec ? ` · ${info.codec.toUpperCase()}` : ""}${fpsNow > 0 ? ` · ${fpsNow.toFixed(0)} fps` : ""}`
    : "";
  const compactBar = stageWidth < 540;
  const wideBar = stageWidth >= 860;
  const needsAccessibilityGrant = Boolean(info && !info.inputSupported && info.platform === "darwin");
  const showControlButton = !isFusionWindow || needsAccessibilityGrant;
  const controlDisabled = !info || (info.platform !== "darwin" && !info.inputSupported);
  const controlTitle =
    info && !info.inputSupported
      ? info.platform === "darwin"
        ? t("screen.grantInput")
        : t("screen.inputUnsupported")
      : control
        ? t("screen.controlHint")
        : t("screen.controlOn");
  const toggleControl = () => {
    if (info && !info.inputSupported && info.platform === "darwin") {
      void requestPermission("accessibility");
      return;
    }
    const next = !control;
    userViewOnlyRef.current = !next;
    if (!next) releaseHeld();
    setControl(next);
    if (next) stageRef.current?.focus();
  };
  const openMenu = (kind: ScreenMenuKind, event: ReactMouseEvent<HTMLButtonElement>) => {
    event.stopPropagation();
    if (menu?.kind === kind) {
      setMenu(null);
      return;
    }
    const rect = event.currentTarget.getBoundingClientRect();
    setMenu({ kind, x: rect.left, y: rect.top, width: rect.width, height: rect.height });
  };
  const overflowMenuItems = (): ContextMenuEntry[] => {
    const entries: ContextMenuEntry[] = [];
    if (compactBar && showControlButton) {
      entries.push({
        label: control ? t("screen.controlOn") : t("screen.controlOff"),
        icon: control ? <MousePointerClick className="size-3.5 text-[var(--broadcast)]" /> : <Eye className="size-3.5" />,
        disabled: controlDisabled,
        run: toggleControl,
      });
    }
    if (canSwitchDisplay) {
      entries.push({
        label: t("screen.switchDisplay", { display: displayName ?? t("screen.display") }),
        icon: <Monitor className="size-3.5" />,
        run: cycleDisplay,
      });
    }
    entries.push(
      {
        label: `${t("screen.resolution")} · ${resolution.label}`,
        icon: <Monitor className="size-3.5" />,
        run: cycleResolution,
      },
      {
        label: `${t("screen.bitrate")} · ${bitrateLabel(bitrateOption)}`,
        icon: <Gauge className="size-3.5" />,
        run: cycleBitrate,
      },
      {
        label: `${t("screen.frameRate")} · ${frameRate.fps} fps`,
        icon: <Activity className="size-3.5" />,
        run: cycleFrameRate,
      },
    );
    if (compactBar) {
      entries.push({
        label: sound ? t("screen.soundOn") : t("screen.audioTry"),
        icon: sound ? <Volume2 className="size-3.5 text-[var(--broadcast)]" /> : <VolumeX className="size-3.5" />,
        disabled: !info || !supportsAudioDecoder(),
        run: () => void toggleSound(),
      });
    }
    entries.push({
      label: t("screen.sendClipboard"),
      icon: <Clipboard className="size-3.5" />,
      disabled: !info?.clipboard,
      run: () => void sendClipboard(),
    });
    entries.push(null, {
      label: t("screen.reconnect"),
      icon: <RotateCw className="size-3.5" />,
      run: reconnect,
    });
    return entries;
  };
  const menuHeader =
    menu?.kind === "resolution"
      ? t("screen.resolution")
      : menu?.kind === "bitrate"
        ? t("screen.bitrate")
        : menu?.kind === "fps"
          ? t("screen.frameRate")
          : compactBar
            ? metaText
              ? `${name} · ${metaText}`
              : name
            : metaText || name;
  const menuItems = (): ContextMenuEntry[] => {
    switch (menu?.kind) {
      case "resolution":
        return RESOLUTIONS.map((option, index) => ({
          label: option.label,
          icon: <Monitor className="size-3.5" />,
          checked: index === resolutionIndex,
          run: () => chooseResolution(index),
        }));
      case "bitrate":
        return BITRATES.map((option, index) => ({
          label: bitrateLabel(option),
          icon: <Gauge className="size-3.5" />,
          checked: index === bitrateIndex,
          run: () => chooseBitrate(index),
        }));
      case "fps":
        return FRAME_RATES.map((option, index) => ({
          label: `${option.fps} fps`,
          icon: <Activity className="size-3.5" />,
          checked: index === fpsIndex,
          run: () => chooseFrameRate(index),
        }));
      default:
        return overflowMenuItems();
    }
  };

  return (
    <>
    <DeskWindow
      actions={
        <>
          {wideBar && canSwitchDisplay ? (
            <button
              className="term-btn screen-pill-btn"
              title={t("screen.switchDisplay", { display: displayName ?? "" })}
              type="button"
              onClick={cycleDisplay}
            >
              <Monitor className="size-3.5" />
              <span className="max-w-24 truncate">{displayName ?? t("screen.display")}</span>
            </button>
          ) : null}
          {wideBar ? (
            <>
              <button
                aria-expanded={menu?.kind === "resolution"}
                aria-haspopup="menu"
                className={`term-btn screen-pill-btn ${menu?.kind === "resolution" ? "term-btn-on" : ""}`}
                title={t("screen.switchResolution")}
                type="button"
                onClick={(event) => openMenu("resolution", event)}
              >
                <Monitor className="size-3.5" />
                <span>{resolution.label}</span>
              </button>
              <button
                aria-expanded={menu?.kind === "bitrate"}
                aria-haspopup="menu"
                className={`term-btn screen-pill-btn ${menu?.kind === "bitrate" ? "term-btn-on" : ""}`}
                title={t("screen.switchBitrate")}
                type="button"
                onClick={(event) => openMenu("bitrate", event)}
              >
                <Gauge className="size-3.5" />
                <span>{bitrateLabel(bitrateOption)}</span>
              </button>
              <button
                aria-expanded={menu?.kind === "fps"}
                aria-haspopup="menu"
                className={`term-btn screen-pill-btn ${menu?.kind === "fps" ? "term-btn-on" : ""}`}
                title={t("screen.switchFrameRate")}
                type="button"
                onClick={(event) => openMenu("fps", event)}
              >
                <Activity className="size-3.5" />
                <span>{frameRate.fps}fps</span>
              </button>
            </>
          ) : null}
          {!compactBar ? (
            <button
              aria-label={t("screen.sound")}
              className={`term-btn ${sound ? "term-btn-on" : ""}`}
              disabled={!info || !supportsAudioDecoder()}
              title={info?.audio ? t("screen.sound") : t("screen.audioTry")}
              type="button"
              onClick={() => void toggleSound()}
            >
              {sound ? <Volume2 className="size-3.5" /> : <VolumeX className="size-3.5" />}
            </button>
          ) : null}
          {wideBar ? (
            <button
              aria-label={t("screen.sendClipboard")}
              className="term-btn"
              disabled={!info?.clipboard}
              title={info?.clipboard ? t("screen.sendClipboard") : t("screen.clipboardUnavailable")}
              type="button"
              onClick={() => void sendClipboard()}
            >
              <Clipboard className="size-3.5" />
            </button>
          ) : null}
          {showControlButton ? (
            <button
              aria-label={needsAccessibilityGrant ? t("screen.grantInput") : control ? t("screen.controlOn") : t("screen.controlOff")}
              className={`term-btn ${compactBar ? "" : "screen-pill-btn"} ${control ? "term-btn-on" : ""}`}
              disabled={controlDisabled}
              title={controlTitle}
              type="button"
              onClick={toggleControl}
            >
              {control ? <MousePointerClick className="size-3.5" /> : <Eye className="size-3.5" />}
              {compactBar ? null : (
                <span>{needsAccessibilityGrant ? t("screen.grantInput") : control ? t("screen.controlOn") : t("screen.controlOff")}</span>
              )}
            </button>
          ) : null}
          {wideBar ? (
            <button
              aria-label={t("screen.reconnect")}
              className="term-btn"
              title={t("screen.reconnect")}
              type="button"
              onClick={reconnect}
            >
              <RotateCw className="size-3.5" />
            </button>
          ) : (
            <button
              aria-expanded={menu?.kind === "more"}
              aria-haspopup="menu"
              aria-label={t("screen.moreActions")}
              className={`term-btn ${menu?.kind === "more" ? "term-btn-on" : ""}`}
              title={t("screen.moreActions")}
              type="button"
              onClick={(event) => openMenu("more", event)}
            >
              <MoreHorizontal className="size-3.5" />
            </button>
          )}
        </>
      }
      aspect={contentAspect || undefined}
      className={`screen-window ${isFusionWindow ? "screen-window-fusion" : ""}`}
      icon={<WindowIcon className="size-3.5 shrink-0 text-muted" item={state} />}
      label={windowLabel}
      state={state}
      status={
        <>
          <span className={`term-status term-status-${status}`} title={statusTitle} />
          {!compactBar ? (
            <span className="device-pill">
              <span className="device-pill-dot" style={{ background: accent }} />
              {name}
            </span>
          ) : null}
          {wideBar && metaText ? <span className="screen-meta">{metaText}</span> : null}
        </>
      }
      title={windowLabel}
    >
      <div
        ref={stageRef}
        className={`screen-stage ${control ? "screen-stage-control" : ""}`}
        tabIndex={0}
        onKeyDown={handleKeyDown}
        onKeyUp={handleKeyUp}
        onBlur={releaseHeld}
        onPointerDown={handlePointerDown}
        onPointerMove={handlePointerMove}
        onPointerUp={handlePointerUp}
        onPointerCancel={handlePointerUp}
        onWheel={handleWheel}
        onContextMenu={(event) => {
          if (control) event.preventDefault();
        }}
      >
        <canvas
          ref={(element) => {
            canvasRef.current = element;
            mediaRef.current = element;
          }}
          width={info?.width}
          height={info?.height}
          aria-label={t("screen.title", { node: name })}
          className="screen-frame"
        />

        {!hasFrame && status !== "closed" && !error ? (
          <div className="screen-overlay">
            <Monitor className="size-6 text-muted" strokeWidth={1.5} />
            <span>{status === "connecting" ? t("screen.connecting") : t("screen.waitingFrame")}</span>
          </div>
        ) : null}

        {missingPerm === "screen" && !hasFrame ? (
          <div className="screen-perm-card">
            <ShieldAlert className="size-6 text-warning" strokeWidth={1.6} />
            <div className="text-sm font-semibold text-foreground">{t("screen.permissionScreenTitle")}</div>
            <p className="max-w-xs text-center text-xs leading-relaxed text-muted">{t("screen.permissionDenied")}</p>
            <div className="mt-1 flex items-center gap-2">
              <button
                className="screen-perm-primary"
                disabled={requestingPerm}
                type="button"
                onClick={() => void requestPermission("screen")}
              >
                {t("screen.grantScreen")}
              </button>
              <button className="screen-retry-btn" type="button" onClick={reconnect}>
                <RotateCw className="size-3" />
                {t("screen.reconnect")}
              </button>
            </div>
            <span className="text-[11px] text-muted">{t("screen.permissionRestartHint")}</span>
          </div>
        ) : missingPerm === "accessibility" ? (
          <div className="screen-banner screen-banner-float">
            <ShieldAlert className="size-3.5 shrink-0 text-warning" />
            <span className="truncate">{t("screen.permissionInputTitle")}</span>
            <button
              className="screen-perm-primary screen-perm-compact"
              disabled={requestingPerm}
              type="button"
              onClick={() => void requestPermission("accessibility")}
            >
              {t("screen.grantInput")}
            </button>
            <button className="screen-retry-btn" type="button" onClick={() => setMissingPerm(null)}>
              ×
            </button>
          </div>
        ) : info?.inputBlocked && control ? (
          <div className="screen-banner screen-banner-float">
            <Lock className="size-3.5 shrink-0 text-warning" />
            <span className="truncate">{t("screen.inputBlocked", { node: name })}</span>
          </div>
        ) : error ? (
          <div className={`screen-banner ${hasFrame ? "screen-banner-float" : ""}`}>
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
    {menu ? (
      <ContextMenu
        anchor={menu}
        header={menuHeader}
        items={menuItems()}
        label={menuHeader}
        placement="below"
        point={false}
        onClose={() => setMenu(null)}
      />
    ) : null}
    </>
  );
}
