import { Switch } from "@heroui/react";
import {
  AppWindow,
  Check,
  Copy,
  FolderOpen,
  Monitor,
  Power,
  Search,
  Settings,
  SquareTerminal,
} from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { api } from "../api";
import BrandMark from "../components/BrandMark";
import { Keys } from "../components/ShortcutsDialog";
import { detectShellPlatform, markDesktopShell } from "../desktopEnv";
import {
  onShellEvent,
  QUICK_SHORTCUT,
  shellInvoke,
  shellMainCommand,
  shellOpenWindow,
  useDesktopPrefs,
  type ShellWindowSpec,
} from "../desktopShell";
import { deviceAccentColor } from "../fileKinds";
import { copyToClipboard } from "../components/CopyText";
import { useI18n } from "../i18n";
import { isNodeOnline, meshPathLabel, peerLatency, sortedPeers } from "../lib";
import { filesAvailable, screenAvailable, terminalAvailable } from "../terminals";
import type { Node, Snapshot, TUNState } from "../types";
import { useLiveSnapshot } from "../useLiveSnapshot";

const SEARCH_THRESHOLD = 7;

/** The glass panel that drops from the tray icon. */
export default function TrayApp() {
  const { t } = useI18n();
  const { snapshot, status, reload } = useLiveSnapshot();
  const [prefs] = useDesktopPrefs();
  const [tun, setTun] = useState<TUNState | null>(null);
  const [tunBusy, setTunBusy] = useState(false);
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const [copied, setCopied] = useState(false);
  // Bumped on every open to replay the entrance animation without remounting.
  const [opening, setOpening] = useState(0);
  const listRef = useRef<HTMLUListElement>(null);

  useEffect(() => {
    document.documentElement.dataset.surface = "tray";
    return markDesktopShell(detectShellPlatform());
  }, []);

  const loadTun = useCallback(() => {
    void api
      .tunState()
      .then(setTun)
      .catch(() => setTun(null));
  }, []);

  useEffect(() => {
    loadTun();
    return onShellEvent("portrait:tray:open", () => {
      setQuery("");
      setActive(0);
      setCopied(false);
      setOpening((value) => value + 1);
      loadTun();
      reload();
    });
  }, [loadTun, reload]);

  const self = snapshot?.nodes.find((node) => node.id === snapshot.selfId);
  const peers = useMemo(() => (snapshot ? sortedPeers(snapshot) : []), [snapshot]);
  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return peers;
    return peers.filter((node) => node.name.toLowerCase().includes(needle) || node.meshIp?.includes(needle));
  }, [peers, query]);
  const onlineCount = snapshot ? snapshot.nodes.filter((node) => isNodeOnline(snapshot, node.id)).length : 0;

  const hide = () => shellInvoke("portrait:tray:hide");
  const main = (command: object) => {
    shellMainCommand(command);
  };

  const copyIp = async () => {
    if (!self?.meshIp) return;
    try {
      if (!(await copyToClipboard(self.meshIp))) return;
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1400);
    } catch {
      setCopied(false);
    }
  };

  const toggleTun = async (enabled: boolean) => {
    if (tun?.enabled && !tun.active && tun.needsPrivilege) {
      main({ type: "navigate", page: "settings" });
      return;
    }
    setTunBusy(true);
    try {
      const next = await api.setTUNEnabled(enabled);
      setTun(next);
      if (enabled && next.needsPrivilege && !next.active) main({ type: "navigate", page: "settings" });
    } catch {
      loadTun();
    } finally {
      setTunBusy(false);
    }
  };

  const onListKey = (event: ReactKeyboardEvent) => {
    if (filtered.length === 0) return;
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      const step = event.key === "ArrowDown" ? 1 : -1;
      setActive((index) => (index + step + filtered.length) % filtered.length);
    } else if (event.key === "Enter" && snapshot) {
      const node = filtered[Math.min(active, filtered.length - 1)];
      if (node && terminalAvailable(snapshot, node.id)) {
        event.preventDefault();
        shellOpenWindow({ kind: "terminal", nodeId: node.id });
      }
    }
  };

  useEffect(() => {
    listRef.current?.querySelector(`[data-index="${active}"]`)?.scrollIntoView({ block: "nearest" });
  }, [active]);

  const tunLabel = tun?.active
    ? t("tray.tunOn", { device: tun.device || "TUN" })
    : tun?.enabled && tun.needsPrivilege
      ? t("tray.tunNeedsAuth")
      : tun?.error
        ? t("tray.tunError")
        : t("tray.tunOff");

  return (
    <div className="tray-panel" data-opening={opening % 2} onKeyDown={onListKey}>
      <header className="tray-header">
        <BrandMark className="size-8 shrink-0" />
        <div className="min-w-0 flex-1">
          <div className="truncate text-[13px] font-semibold">{snapshot?.config.networkName || "Portrait"}</div>
          <div className="tray-status">
            <span className={`tray-dot tray-dot-${status}`} />
            {status === "connected"
              ? t("tray.onlineCount", { online: onlineCount, total: snapshot?.nodes.length ?? 0 })
              : status === "connecting"
                ? t("ws.connecting")
                : t("ws.disconnected")}
          </div>
        </div>
        <button aria-label={t("tray.openApp")} className="tray-icon-btn" title={t("tray.openApp")} type="button" onClick={() => shellInvoke("portrait:main:show")}>
          <AppWindow className="size-4" />
        </button>
        <button aria-label={t("nav.settings")} className="tray-icon-btn" title={t("nav.settings")} type="button" onClick={() => main({ type: "navigate", page: "settings" })}>
          <Settings className="size-4" />
        </button>
      </header>

      {self ? (
        <section className="tray-card">
          <div className="flex items-center gap-2.5">
            <span className="tray-self-icon">
              <Monitor className="size-4" />
            </span>
            <div className="min-w-0 flex-1">
              <div className="truncate text-[13px] font-medium">{self.name}</div>
              <div className="text-[11px] text-[var(--tray-muted)]">{t("tray.thisDevice")}</div>
            </div>
            {self.meshIp ? (
              <button className="tray-ip" title={t("common.copy")} type="button" onClick={() => void copyIp()}>
                <span className="font-mono">{self.meshIp}</span>
                {copied ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
              </button>
            ) : null}
          </div>
          {tun ? (
            <div className="tray-tun">
              <div className="min-w-0 flex-1">
                <div className="text-[12px] font-medium">{t("tray.tunTitle")}</div>
                <div className="truncate text-[11px] text-[var(--tray-muted)]">{tunLabel}</div>
              </div>
              <Switch
                aria-label={t("tray.tunTitle")}
                isDisabled={tunBusy}
                isSelected={Boolean(tun.enabled)}
                size="sm"
                onChange={(next) => void toggleTun(next)}
              >
                <Switch.Control>
                  <Switch.Thumb />
                </Switch.Control>
              </Switch>
            </div>
          ) : null}
        </section>
      ) : null}

      <section className="tray-devices">
        <div className="tray-section-title">
          <span>{t("tray.devices")}</span>
          {peers.length > 0 ? <span className="tabular-nums">{peers.length}</span> : null}
        </div>
        {peers.length >= SEARCH_THRESHOLD ? (
          <label className="tray-search">
            <Search className="size-3.5 shrink-0" />
            <input
              placeholder={t("tray.search")}
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
                setActive(0);
              }}
            />
          </label>
        ) : null}
        {snapshot && filtered.length > 0 ? (
          <ul ref={listRef} className="tray-list" role="listbox" aria-label={t("tray.devices")}>
            {filtered.map((node, index) => (
              <TrayDevice
                key={node.id}
                active={index === active}
                index={index}
                node={node}
                snapshot={snapshot}
                onFocusNode={() => main({ type: "focus-node", nodeId: node.id })}
                onHover={() => setActive(index)}
              />
            ))}
          </ul>
        ) : (
          <div className="tray-empty">
            {snapshot ? (query ? t("tray.noMatch") : t("tray.noDevices")) : t("ws.connecting")}
            {snapshot && !query ? (
              <button className="tray-link" type="button" onClick={() => main({ type: "open-join" })}>
                {t("machines.addMachine")}
              </button>
            ) : null}
          </div>
        )}
      </section>

      <footer className="tray-footer">
        <button className="tray-footer-btn" type="button" onClick={() => shellInvoke("portrait:main:show")}>
          {t("tray.openApp")}
        </button>
        {prefs?.globalShortcut === false ? (
          <span className="flex-1" />
        ) : (
          <span className="tray-footer-hint" title={t("shortcuts.quick")}>
            <Keys binding={QUICK_SHORTCUT} />
          </span>
        )}
        <button
          aria-label={t("tray.quit")}
          className="tray-icon-btn"
          title={t("tray.quit")}
          type="button"
          onClick={() => {
            hide();
            shellInvoke("portrait:app:quit");
          }}
        >
          <Power className="size-4" />
        </button>
      </footer>
    </div>
  );
}

function TrayDevice({
  node,
  snapshot,
  index,
  active,
  onHover,
  onFocusNode,
}: {
  node: Node;
  snapshot: Snapshot;
  index: number;
  active: boolean;
  onHover: () => void;
  onFocusNode: () => void;
}) {
  const { t } = useI18n();
  const online = isNodeOnline(snapshot, node.id);
  const peer = snapshot.mesh?.peers?.[node.id];
  const latency = online ? peerLatency(snapshot, node.id, peer) : undefined;
  const detail = online
    ? [node.meshIp, latency ? `${Math.round(latency)} ms` : null, peer ? meshPathLabel(peer.mode, t) : null]
        .filter(Boolean)
        .join(" · ")
    : t("common.offline");
  const actions: Array<{ kind: ShellWindowSpec["kind"]; icon: typeof SquareTerminal; label: string; enabled: boolean }> = [
    { kind: "terminal", icon: SquareTerminal, label: t("terminal.openOn", { node: node.name }), enabled: terminalAvailable(snapshot, node.id) },
    { kind: "files", icon: FolderOpen, label: t("files.openOn", { node: node.name }), enabled: filesAvailable(snapshot, node.id) },
    { kind: "screen", icon: Monitor, label: t("screen.openOn", { node: node.name }), enabled: screenAvailable(snapshot, node.id) },
  ];
  return (
    <li
      aria-selected={active}
      className={`tray-device ${online ? "" : "tray-device-off"}`}
      data-active={active}
      data-index={index}
      role="option"
      onMouseEnter={onHover}
    >
      <button className="tray-device-main" type="button" onClick={onFocusNode}>
        <span className="tray-device-dot" style={{ background: online ? deviceAccentColor(node.id) : undefined }} />
        <span className="min-w-0 flex-1">
          <span className="block truncate text-[12.5px] font-medium">{node.name}</span>
          <span className="block truncate text-[11px] text-[var(--tray-muted)]">{detail}</span>
        </span>
      </button>
      {online ? (
        <span className="tray-device-actions">
          {actions.map(({ kind, icon: Icon, label, enabled }) => (
            <button
              key={kind}
              aria-label={label}
              className="tray-icon-btn tray-icon-btn-sm"
              disabled={!enabled}
              title={label}
              type="button"
              onClick={() => shellOpenWindow({ kind, nodeId: node.id })}
            >
              <Icon className="size-3.5" />
            </button>
          ))}
        </span>
      ) : null}
    </li>
  );
}
