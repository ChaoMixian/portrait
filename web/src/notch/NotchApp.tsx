import { CircleSlash, FolderOpen, Monitor, Network, Search, SquareTerminal, Wifi, WifiOff } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { detectShellPlatform, markDesktopShell } from "../desktopEnv";
import { isMacPlatform, onShellEvent, shellInvoke, shellMainCommand, shellOpenWindow } from "../desktopShell";
import { deviceAccentColor } from "../fileKinds";
import { useI18n } from "../i18n";
import { isNodeOnline, peerLatency, sortedPeers } from "../lib";
import { filesAvailable, screenAvailable, terminalAvailable } from "../terminals";
import type { Node, Snapshot } from "../types";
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
  const inset = Math.max(0, Number(query.get("inset")) || 0);
  const width = Math.max(120, Number(query.get("w")) || 360);
  const height = Math.max(inset + 40, Number(query.get("h")) || inset + 52);
  useEffect(() => {
    const root = document.documentElement;
    root.dataset.surface = "notch";
    root.style.setProperty("--notch-inset", `${inset}px`);
    root.style.setProperty("--island-w", `${width}px`);
    root.style.setProperty("--island-h", `${height}px`);
    return markDesktopShell(detectShellPlatform());
  }, [inset, width, height]);
  return query.get("mode") === "quick" ? "quick" : "toast";
}

export default function NotchApp() {
  const mode = useNotchFrame();
  return (
    <div className="notch-island">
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
        <span
          className="notch-toast-icon"
          style={event.nodeId && event.kind === "online" ? { color: deviceAccentColor(event.nodeId) } : undefined}
        >
          {view.icon}
        </span>
        <span className="min-w-0 flex-1 text-left">
          <span className="block truncate text-[13px] font-semibold tracking-[-0.01em]">{view.title}</span>
          <span className="block truncate text-[11px] text-white/50">{view.detail}</span>
        </span>
      </span>
    </button>
  );
}

type QuickAction = "terminal" | "files" | "screen";

/** Keyboard-first device switcher summoned by the global shortcut. */
function QuickPanel() {
  const { t } = useI18n();
  const { snapshot, reload } = useLiveSnapshot();
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const [serial, setSerial] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLUListElement>(null);

  const hide = () => shellInvoke("portrait:quick:hide");

  useEffect(() => {
    const focusInput = () => window.setTimeout(() => inputRef.current?.focus(), 30);
    const off = onShellEvent("portrait:quick:open", () => {
      setQuery("");
      setActive(0);
      setSerial((value) => value + 1);
      reload();
      focusInput();
    });
    const onBlur = () => hide();
    window.addEventListener("focus", focusInput);
    window.addEventListener("blur", onBlur);
    return () => {
      off();
      window.removeEventListener("focus", focusInput);
      window.removeEventListener("blur", onBlur);
    };
  }, [reload]);

  const peers = useMemo(() => (snapshot ? sortedPeers(snapshot).filter((node) => isNodeOnline(snapshot, node.id)) : []), [snapshot]);
  const results = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return peers;
    return peers.filter((node) => node.name.toLowerCase().includes(needle) || node.meshIp?.includes(needle));
  }, [peers, query]);

  useEffect(() => {
    listRef.current?.querySelector(`[data-index="${active}"]`)?.scrollIntoView({ block: "nearest" });
  }, [active]);

  const run = (node: Node | undefined, action: QuickAction) => {
    if (!node || !snapshot) return;
    const available =
      action === "terminal"
        ? terminalAvailable(snapshot, node.id)
        : action === "files"
          ? filesAvailable(snapshot, node.id)
          : screenAvailable(snapshot, node.id);
    if (!available) return;
    hide();
    shellOpenWindow({ kind: action, nodeId: node.id });
  };

  const onKeyDown = (event: ReactKeyboardEvent) => {
    const mod = isMacPlatform ? event.metaKey : event.ctrlKey;
    if (event.key === "Escape") {
      event.preventDefault();
      hide();
    } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      if (results.length === 0) return;
      const step = event.key === "ArrowDown" ? 1 : -1;
      setActive((index) => (index + step + results.length) % results.length);
    } else if (event.key === "Enter") {
      event.preventDefault();
      run(results[Math.min(active, results.length - 1)], event.shiftKey ? "screen" : mod ? "files" : "terminal");
    }
  };

  return (
    <div className="notch-quick" onKeyDown={onKeyDown}>
      <label className="notch-search">
        <Search className="size-4 shrink-0 text-white/50" />
        <input
          ref={inputRef}
          placeholder={t("notch.searchPlaceholder")}
          spellCheck={false}
          value={query}
          onChange={(event) => {
            setQuery(event.target.value);
            setActive(0);
          }}
        />
      </label>
      <div key={serial} className="notch-fade notch-body">
      {snapshot && results.length > 0 ? (
        <ul ref={listRef} className="notch-list" role="listbox">
          {results.map((node, index) => (
            <QuickRow
              key={node.id}
              active={index === active}
              index={index}
              node={node}
              snapshot={snapshot}
              onHover={() => setActive(index)}
              onRun={(action) => run(node, action)}
            />
          ))}
        </ul>
      ) : (
        <div className="notch-empty">{snapshot ? (query ? t("tray.noMatch") : t("notch.noneOnline")) : t("ws.connecting")}</div>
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
        <span className="ml-auto">
          <kbd>esc</kbd>
        </span>
      </div>
      </div>
    </div>
  );
}

function QuickRow({
  node,
  snapshot,
  index,
  active,
  onHover,
  onRun,
}: {
  node: Node;
  snapshot: Snapshot;
  index: number;
  active: boolean;
  onHover: () => void;
  onRun: (action: QuickAction) => void;
}) {
  const { t } = useI18n();
  const latency = peerLatency(snapshot, node.id, snapshot.mesh?.peers?.[node.id]);
  const actions: Array<{ action: QuickAction; icon: typeof SquareTerminal; label: string; enabled: boolean }> = [
    { action: "terminal", icon: SquareTerminal, label: t("notch.hintTerminal"), enabled: terminalAvailable(snapshot, node.id) },
    { action: "files", icon: FolderOpen, label: t("notch.hintFiles"), enabled: filesAvailable(snapshot, node.id) },
    { action: "screen", icon: Monitor, label: t("notch.hintScreen"), enabled: screenAvailable(snapshot, node.id) },
  ];
  return (
    <li aria-selected={active} className="notch-row" data-active={active} data-index={index} role="option" onMouseEnter={onHover}>
      <button className="notch-row-main" type="button" onClick={() => onRun("terminal")}>
        <span className="notch-row-dot" style={{ background: deviceAccentColor(node.id) }} />
        <span className="min-w-0 flex-1 truncate text-[13px] font-medium">{node.name}</span>
        <span className="notch-row-meta">
          {node.meshIp}
          {latency ? ` · ${Math.round(latency)} ms` : ""}
        </span>
      </button>
      <span className="notch-row-actions">
        {actions.map(({ action, icon: Icon, label, enabled }) => (
          <button
            key={action}
            aria-label={label}
            className="notch-icon-btn"
            disabled={!enabled}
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
