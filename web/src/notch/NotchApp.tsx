import {
  Activity,
  AppWindow,
  Check,
  ChevronRight,
  CircleSlash,
  Copy,
  FolderOpen,
  Monitor,
  Network,
  Search,
  Settings,
  ShieldCheck,
  ShieldOff,
  SquareTerminal,
  UserPlus,
  Wifi,
  WifiOff,
} from "lucide-react";
import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent,
  type RefObject,
} from "react";
import { api } from "../api";
import { copyToClipboard } from "../components/CopyText";
import { detectShellPlatform, markDesktopShell } from "../desktopEnv";
import { isMacPlatform, onShellEvent, shellInvoke, shellMainCommand, shellOpenWindow } from "../desktopShell";
import { useI18n } from "../i18n";
import { isNodeOnline, meshPathLabel, peerLatency, sortedPeers } from "../lib";
import { filesAvailable, screenAvailable, terminalAvailable } from "../terminals";
import type { Node, Snapshot, TUNState } from "../types";
import { useLiveSnapshot } from "../useLiveSnapshot";

interface NotchEvent {
  kind: "online" | "offline" | "tun-on" | "tun-off";
  nodeId?: string;
  name?: string;
  meshIp?: string;
  count?: number;
  device?: string;
}

function useNotchFrame() {
  const query = new URLSearchParams(window.location.search);
  const mode = query.get("mode") === "quick" ? "quick" : "toast";
  const inset = Math.max(0, Number(query.get("inset")) || 0);
  const housing = Math.max(0, Number(query.get("housing")) || 0);
  const width = Math.max(240, Number(query.get("w")) || (mode === "quick" ? 600 : 420));
  const height = Math.max(inset + 40, Number(query.get("h")) || inset + (mode === "quick" ? 150 : 48));
  const adaptive = query.get("adaptive") === "1";
  useEffect(() => {
    const root = document.documentElement;
    root.dataset.surface = "notch";
    root.style.setProperty("--notch-inset", `${inset}px`);
    root.style.setProperty("--notch-housing", `${housing}px`);
    root.style.setProperty("--island-w", `${width}px`);
    root.style.setProperty("--island-h", `${height}px`);
    return markDesktopShell(detectShellPlatform());
  }, [inset, housing, width, height]);
  return { mode, adaptive };
}

/** Reports the page-measured island to the native shape mask. */
function useIslandAutoSize(ref: RefObject<HTMLDivElement | null>, enabled: boolean) {
  useEffect(() => {
    const node = ref.current;
    if (!enabled || !node) return;
    const observer = new ResizeObserver(([entry]) => {
      const { width, height } = entry.contentRect;
      const size = { w: Math.round(width), h: Math.round(height) };
      shellInvoke(`portrait:notch:size:${JSON.stringify(size)}`);
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, [enabled, ref]);
}

export default function NotchApp() {
  const { mode, adaptive } = useNotchFrame();
  const islandRef = useRef<HTMLDivElement>(null);
  useIslandAutoSize(islandRef, adaptive);
  return (
    <div ref={islandRef} className="notch-island" data-adaptive={adaptive}>
      <div className="notch-island-content">
        {mode === "quick" ? <QuickPanel /> : <NotchToast />}
      </div>
    </div>
  );
}

/** A short announcement that drops out of the camera housing. */
function NotchToast() {
  const { t } = useI18n();
  const [event, setEvent] = useState<NotchEvent | null>(null);
  const [serial, setSerial] = useState(0);

  useEffect(
    () =>
      onShellEvent<NotchEvent>("portrait:notch", (next) => {
        setEvent(next);
        setSerial((value) => value + 1);
      }),
    [],
  );
  if (!event) return null;

  const many = (event.count ?? 1) > 1;
  const view = {
    online: {
      icon: <Wifi className="size-4" />,
      title: many ? t("notch.onlineMany", { name: event.name ?? "", count: event.count ?? 0 }) : t("notch.online", { name: event.name ?? "" }),
      detail: many ? t("notch.tapToView") : event.meshIp || t("notch.tapToView"),
      tone: "on",
    },
    offline: {
      icon: <WifiOff className="size-4" />,
      title: many ? t("notch.offlineMany", { name: event.name ?? "", count: event.count ?? 0 }) : t("notch.offline", { name: event.name ?? "" }),
      detail: t("notch.tapToView"),
      tone: "off",
    },
    "tun-on": { icon: <Network className="size-4" />, title: t("notch.tunOn"), detail: event.device || "TUN", tone: "on" },
    "tun-off": { icon: <CircleSlash className="size-4" />, title: t("notch.tunOff"), detail: t("notch.tunOffDetail"), tone: "off" },
  }[event.kind];

  const open = () => {
    shellInvoke("portrait:notch:dismiss");
    if (event.kind === "tun-on" || event.kind === "tun-off") {
      shellMainCommand({ type: "navigate", page: "settings" });
    } else if (event.nodeId && !many) {
      shellMainCommand({ type: "focus-node", nodeId: event.nodeId });
    } else {
      shellMainCommand({ type: "navigate", page: "machines" });
    }
  };

  return (
    <button
      className="notch-toast"
      data-tone={view.tone}
      type="button"
      onClick={open}
      onMouseEnter={() => shellInvoke("portrait:notch:hold")}
      onMouseLeave={() => shellInvoke("portrait:notch:release")}
    >
      <span key={serial} className="notch-fade flex min-w-0 flex-1 items-center gap-[11px]">
        <span className="notch-toast-icon">{view.icon}</span>
        <span className="min-w-0 flex-1 text-left">
          <span className="block truncate text-[13px] font-semibold tracking-[-0.01em]">{view.title}</span>
          <span className="block truncate text-[11px] text-white/50">{view.detail}</span>
        </span>
        <ChevronRight className="size-4 shrink-0 text-white/25" />
      </span>
    </button>
  );
}

const PAGE_SIZE = 4;

const actionAvailable = {
  terminal: terminalAvailable,
  files: filesAvailable,
  screen: screenAvailable,
};
type QuickAction = keyof typeof actionAvailable;

/** Keyboard-first device switcher summoned by the global shortcut. */
function QuickPanel() {
  const { t } = useI18n();
  const { snapshot, status, reload } = useLiveSnapshot();
  const [tun, setTun] = useState<TUNState | null>(null);
  const [query, setQuery] = useState("");
  const [activeIndex, setActive] = useState(0);
  const [serial, setSerial] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const pageAnimation = useRef<Animation | null>(null);

  const hide = () => shellInvoke("portrait:quick:hide");

  useEffect(() => {
    let focusTimer = 0;
    const focusInput = () => {
      window.clearTimeout(focusTimer);
      focusTimer = window.setTimeout(() => inputRef.current?.focus(), 30);
    };
    const loadTun = () => api.tunState().then(setTun).catch(() => setTun(null));
    const off = onShellEvent("portrait:quick:open", () => {
      pageAnimation.current?.cancel();
      setQuery("");
      setActive(0);
      setSerial((value) => value + 1);
      reload();
      void loadTun();
      focusInput();
    });
    const onBlur = () => hide();
    void loadTun();
    window.addEventListener("focus", focusInput);
    window.addEventListener("blur", onBlur);
    return () => {
      off();
      window.clearTimeout(focusTimer);
      window.removeEventListener("focus", focusInput);
      window.removeEventListener("blur", onBlur);
    };
  }, [reload]);

  const self = snapshot?.nodes.find((node) => node.id === snapshot.selfId);
  const peers = useMemo(() => (snapshot ? sortedPeers(snapshot).filter((node) => isNodeOnline(snapshot, node.id)) : []), [snapshot]);
  const results = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return peers;
    return peers.filter((node) => node.name.toLowerCase().includes(needle) || node.meshIp?.includes(needle));
  }, [peers, query]);
  const active = Math.min(activeIndex, results.length - 1);
  // Reserve complete pages so even a short last page can align at the top.
  const rows = results.length <= PAGE_SIZE ? results.length : Math.ceil(results.length / PAGE_SIZE) * PAGE_SIZE;
  const onlineCount = peers.length + (self ? 1 : 0);
  const bestLatency = useMemo(() => {
    if (!snapshot) return undefined;
    let best: number | undefined;
    for (const node of peers) {
      const rtt = peerLatency(snapshot, node.id, snapshot.mesh?.peers?.[node.id]);
      if (rtt && (!best || rtt < best)) best = rtt;
    }
    return best;
  }, [peers, snapshot]);

  const run = (node: Node | undefined, action: QuickAction) => {
    if (!node || !snapshot || !actionAvailable[action](snapshot, node.id)) return;
    hide();
    shellOpenWindow({ kind: action, nodeId: node.id });
  };

  const openSettings = () => {
    hide();
    shellMainCommand({ type: "navigate", page: "settings" });
  };

  const invite = () => {
    hide();
    shellMainCommand({ type: "open-join" });
  };

  const moveActive = (step: number) => {
    const count = results.length;
    if (!count) return;
    const next = (active + step + count) % count;
    setActive(next);
    const list = listRef.current;
    const pageStart = next - (next % PAGE_SIZE);
    const content = list?.firstElementChild;
    const first = content?.children[pageStart];
    if (!list || !content || !(first instanceof HTMLElement)) return;
    const distance = first.offsetTop - list.scrollTop;
    if (!distance) return;

    // Commit the page immediately so animation frames never change the selection.
    pageAnimation.current?.cancel();
    list.scrollTop = first.offsetTop;
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    const wrapped = next - active !== step;
    const offset = wrapped ? step * 24 : distance;
    pageAnimation.current = content.animate(
      [
        { transform: `translateY(${offset}px)`, opacity: wrapped ? 0.3 : 1 },
        { transform: "translateY(0)", opacity: 1 },
      ],
      { duration: 190, easing: "cubic-bezier(0.22, 0.75, 0.25, 1)" },
    );
  };

  const onKeyDown = (event: ReactKeyboardEvent) => {
    const mod = isMacPlatform ? event.metaKey : event.ctrlKey;
    if (event.key === "Escape") {
      event.preventDefault();
      hide();
    } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      inputRef.current?.focus();
      moveActive(event.key === "ArrowDown" ? 1 : -1);
    } else if (event.key === "Enter" && event.target === inputRef.current) {
      event.preventDefault();
      run(results[active], event.shiftKey ? "screen" : mod ? "files" : "terminal");
    }
  };

  const tunShort =
    tun?.active
      ? t("notch.tunOnShort")
      : tun?.enabled && tun.needsPrivilege
        ? t("notch.tunNeedsAuthShort")
        : t("notch.tunOffShort");

  return (
    <div className="notch-quick" onKeyDown={onKeyDown}>
      <header className="notch-head">
        <div className="notch-wing" title={snapshot?.config.networkName}>
          <span className={`notch-live-dot notch-live-${status}`} />
          {snapshot ? (
            <span className="notch-wing-count tabular-nums">
              {onlineCount}/{snapshot.nodes.length}
            </span>
          ) : null}
          {self?.meshIp ? <CopyIP key={serial} ip={self.meshIp} showAddress /> : null}
        </div>
        <span aria-hidden="true" className="notch-housing-gap" />
        <div className="notch-wing notch-wing-right">
          {bestLatency ? (
            <span className="notch-metric" title={t("notch.latency")}>
              <Activity className="size-3.5" />
              <span className="tabular-nums">{Math.round(bestLatency)} ms</span>
            </span>
          ) : null}
          {tun ? (
            <button className="notch-metric" title={t("notch.tunTitle")} type="button" onClick={openSettings}>
              {tun.active ? <ShieldCheck className="size-3.5" /> : <ShieldOff className="size-3.5" />}
              <span>{tunShort}</span>
            </button>
          ) : null}
          <button
            aria-label={t("tray.openApp")}
            className="notch-icon-btn"
            title={t("tray.openApp")}
            type="button"
            onClick={() => {
              hide();
              shellInvoke("portrait:main:show");
            }}
          >
            <AppWindow className="size-3.5" />
          </button>
          <button aria-label={t("nav.settings")} className="notch-icon-btn" title={t("nav.settings")} type="button" onClick={openSettings}>
            <Settings className="size-3.5" />
          </button>
        </div>
      </header>

      <label className="notch-search">
        <Search className="size-4 shrink-0 text-white/50" />
        <input
          ref={inputRef}
          placeholder={t("notch.searchPlaceholder")}
          spellCheck={false}
          value={query}
          onChange={(event) => {
            pageAnimation.current?.cancel();
            if (listRef.current) listRef.current.scrollTop = 0;
            setQuery(event.target.value);
            setActive(0);
          }}
        />
      </label>

      <div key={serial} className="notch-fade notch-body">
        {snapshot && results.length > 0 ? (
          <div
            ref={listRef}
            className="notch-list"
            onWheel={() => pageAnimation.current?.cancel()}
            style={{ "--rows": rows, "--page-size": PAGE_SIZE } as CSSProperties}
            onScroll={({ currentTarget: list }) => {
              // Keep Enter on a visible node when scrolling with the mouse.
              const second = list.firstElementChild?.children[1];
              if (!(second instanceof HTMLElement)) return;
              const first = Math.round(list.scrollTop / second.offsetTop);
              const last = Math.min(first + PAGE_SIZE, results.length) - 1;
              if (active < first) setActive(first);
              else if (active > last) setActive(last);
            }}
          >
            <ul role="listbox">
              {results.map((node, index) => (
                <QuickRow
                  key={node.id}
                  active={index === active}
                  node={node}
                  snapshot={snapshot}
                  onHover={() => setActive(index)}
                  onRun={(action) => run(node, action)}
                />
              ))}
            </ul>
          </div>
        ) : (
          <div className="notch-empty">
            {snapshot ? (query ? t("tray.noMatch") : t("notch.noneOnline")) : t("ws.connecting")}
            {snapshot && !query ? (
              <button className="notch-empty-action" type="button" onClick={invite}>
                <UserPlus className="size-3" />
                {t("notch.invite")}
              </button>
            ) : null}
          </div>
        )}
        <div className="notch-hints">
          <span>
            <kbd>↵</kbd> {t("notch.hintTerminal")}
          </span>
          <span>
            <kbd>{isMacPlatform ? "⌘↵" : "Ctrl+↵"}</kbd> {t("notch.hintFiles")}
          </span>
          <span>
            <kbd>{isMacPlatform ? "⇧↵" : "Shift+↵"}</kbd> {t("notch.hintScreen")}
          </span>
          <span className="notch-hints-spacer" />
          <button className="notch-invite" type="button" onClick={invite}>
            <UserPlus className="size-3" />
            {t("notch.invite")}
          </button>
          <kbd>esc</kbd>
        </div>
      </div>
    </div>
  );
}

function CopyIP({ ip, showAddress = false }: { ip?: string; showAddress?: boolean }) {
  const { t } = useI18n();
  const [copied, setCopied] = useState(false);
  const timer = useRef(0);
  useEffect(() => () => window.clearTimeout(timer.current), []);

  const copy = async () => {
    if (!ip || !(await copyToClipboard(ip))) return;
    window.clearTimeout(timer.current);
    setCopied(true);
    timer.current = window.setTimeout(() => setCopied(false), 1400);
  };
  const Icon = copied ? Check : Copy;
  const label = copied ? t("common.copied") : t("common.copy");
  return (
    <button
      aria-label={ip ? `${label} ${ip}` : label}
      className={showAddress ? "notch-ip" : "notch-copy-btn"}
      disabled={!ip}
      title={showAddress || copied || !ip ? label : `${label} ${ip}`}
      type="button"
      onClick={() => void copy()}
    >
      {showAddress ? <span className="font-mono">{ip}</span> : null}
      <Icon className={showAddress ? "size-3" : "size-3.5"} />
    </button>
  );
}

function SignalBars({ latency }: { latency: number | undefined }) {
  const level = latency == null ? 0 : latency < 50 ? 3 : latency < 120 ? 2 : 1;
  return (
    <span aria-hidden="true" className="notch-signal" data-level={level}>
      <span />
      <span />
      <span />
    </span>
  );
}

function QuickRow({
  node,
  snapshot,
  active,
  onHover,
  onRun,
}: {
  node: Node;
  snapshot: Snapshot;
  active: boolean;
  onHover: () => void;
  onRun: (action: QuickAction) => void;
}) {
  const { t } = useI18n();
  const peer = snapshot.mesh?.peers?.[node.id];
  const latency = peerLatency(snapshot, node.id, peer);
  const detail = [peer ? meshPathLabel(peer.mode, t) : null, latency ? `${Math.round(latency)} ms` : null, node.meshIp]
    .filter(Boolean)
    .join(" · ");
  const actions = [
    { action: "terminal", icon: SquareTerminal, label: t("notch.hintTerminal") },
    { action: "files", icon: FolderOpen, label: t("notch.hintFiles") },
    { action: "screen", icon: Monitor, label: t("notch.hintScreen") },
  ] as const;
  return (
    <li
      aria-selected={active}
      className="notch-row"
      role="option"
      onPointerMove={(event) => {
        if (event.movementX || event.movementY) onHover();
      }}
    >
      <button className="notch-row-main" type="button" onClick={() => onRun("terminal")}>
        <SignalBars latency={latency} />
        <span className="notch-row-name truncate">{node.name}</span>
        <span className="notch-row-detail truncate">{detail}</span>
      </button>
      <CopyIP ip={node.meshIp} />
      <span className="notch-row-actions">
        {actions.map(({ action, icon: Icon, label }) => (
          <button
            key={action}
            aria-label={label}
            className="notch-icon-btn"
            disabled={!actionAvailable[action](snapshot, node.id)}
            title={label}
            type="button"
            onClick={() => onRun(action)}
          >
            <Icon className="size-3.5" />
          </button>
        ))}
      </span>
    </li>
  );
}
