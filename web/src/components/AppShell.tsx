import { useCompactLayout } from "./useCompactLayout";
import { Tooltip } from "@heroui/react";
import {
  ArrowLeftRight,
  ChevronLeft,
  HelpCircle,
  Languages,
  LogOut,
  Monitor,
  Moon,
  Network,
  Puzzle,
  Plus,
  Server,
  Settings,
  SquareTerminal,
  Sun,
} from "lucide-react";
import { useEffect, useState } from "react";
import { onDesktopCommand } from "../desktopEnv";
import { shortcutHint, type ShortcutId } from "../shortcuts";
import { useTerminals } from "../terminals";
import { useI18n } from "../i18n";
import { useTheme } from "../theme";
import type { NavPage, Snapshot } from "../types";
import BrandMark from "./BrandMark";
import PluginNavigation from "./PluginNavigation";

const SIDEBAR_STORAGE_KEY = "portrait-sidebar-collapsed";
const SIDEBAR_WIDTH = 224;
const SIDEBAR_COLLAPSED_WIDTH = 64;
const SIDEBAR_COLLAPSED_WIDTH_INSET = 76;

function initialSidebarCollapsed(): boolean {
  if (typeof window === "undefined") {
    return false;
  }
  const stored = window.localStorage.getItem(SIDEBAR_STORAGE_KEY);
  if (stored === "true") {
    return true;
  }
  if (stored === "false") {
    return false;
  }
  return window.matchMedia("(max-width: 900px)").matches;
}

function SidebarAction({
  collapsed,
  titlebarInset,
  icon: Icon,
  label,
  onClick,
}: {
  collapsed: boolean;
  titlebarInset?: boolean;
  icon: typeof Network;
  label: string;
  onClick: () => void;
}) {
  return (
    <button
      className={`flex h-9 w-full cursor-pointer items-center rounded-[10px] text-[12px] font-medium text-[var(--sidebar-muted)] transition-[padding,background-color,color] duration-[320ms] ease-[cubic-bezier(0.22,1,0.36,1)] hover:bg-[var(--sidebar-hover)] hover:text-white ${
        collapsed ? (titlebarInset ? "pl-[22px] pr-0" : "pl-4 pr-0") : "px-3"
      }`}
      title={collapsed ? label : undefined}
      type="button"
      onClick={onClick}
    >
      <Icon className="size-4 shrink-0" strokeWidth={1.8} />
      <span className="sidebar-label ml-2.5">{label}</span>
    </button>
  );
}

interface AppShellProps {
  page: NavPage;
  snapshot: Snapshot;
  wsStatus: "connecting" | "connected" | "disconnected";
  isDesktop?: boolean;
  titlebarInset?: boolean;
  onNavigate: (page: NavPage) => void;
  onOpenJoin: () => void;
  onOpenGuide: () => void;
  onLogout: () => Promise<void>;
}

export default function AppShell({
  page,
  snapshot,
  wsStatus,
  isDesktop = false,
  titlebarInset = false,
  onNavigate,
  onOpenJoin,
  onOpenGuide,
  onLogout,
}: AppShellProps) {
  const compact = useCompactLayout();
  const { locale, setLocale, t } = useI18n();
  const { mode, cycleMode } = useTheme();
  const [collapsed, setCollapsed] = useState(initialSidebarCollapsed);

  useEffect(() => {
    window.localStorage.setItem(SIDEBAR_STORAGE_KEY, String(collapsed));
  }, [collapsed]);

  useEffect(
    () =>
      onDesktopCommand((command) => {
        if (command.type === "toggle-sidebar") setCollapsed((value) => !value);
      }),
    [],
  );

  const ThemeIcon = mode === "system" ? Monitor : mode === "light" ? Sun : Moon;
  const themeLabel =
    mode === "system" ? t("theme.system") : mode === "light" ? t("theme.light") : t("theme.dark");
  const localeLabel = locale === "zh-CN" ? t("locale.en") : t("locale.zh");
  const syncLabel =
    wsStatus === "connected"
      ? t("ws.connected")
      : wsStatus === "connecting"
        ? t("ws.connecting")
        : t("ws.disconnected");

  const terminals = useTerminals();
  const navItems: Array<{
    id: NavPage;
    label: string;
    count?: number;
    icon: typeof Network;
  }> = [
    { id: "topology", label: t("nav.topology"), icon: Network },
    { id: "machines", label: t("nav.machines"), count: snapshot.nodes.length, icon: Server },
    {
      id: "connections",
      label: t("nav.connections"),
      count: snapshot.connections.length,
      icon: ArrowLeftRight,
    },
    {
      id: "workspace",
      label: t("nav.workspace"),
      count: terminals.windows.length || undefined,
      icon: SquareTerminal,
    },
    { id: "plugins", label: t("nav.plugins"), icon: Puzzle },
    { id: "settings", label: t("nav.settings"), icon: Settings },
  ];

  if (compact) return (
    <div className="mobile-navigation">
      <header className="mobile-header">
        <button onClick={onOpenGuide} aria-label={t("nav.guide")}><BrandMark className="size-6" /></button>
        <span className="min-w-0 flex-1 truncate text-sm font-medium">{snapshot.config.networkName}</span>
        <span className="sr-only" role="status">{syncLabel}</span>
        <button onClick={() => setLocale(locale === "zh-CN" ? "en-US" : "zh-CN")} aria-label={localeLabel}><Languages className="size-5" /></button>
        <button onClick={cycleMode} aria-label={themeLabel}><ThemeIcon className="size-5" /></button>
        <button onClick={onOpenJoin} aria-label={t("machines.addMachine")}><Plus className="size-5" /></button>
        {!isDesktop && <button onClick={() => void onLogout()} aria-label={t("auth.logout")}><LogOut className="size-5" /></button>}
      </header>
      <nav className="mobile-tabs" aria-label="Primary">
        {navItems.map(({id, label, icon: Icon}) => <button key={id} aria-current={page === id ? "page" : undefined} onClick={() => onNavigate(id)}>
          <Icon className="size-5" /><span>{label}</span>
        </button>)}
      </nav>
    </div>
  );

  const collapsedWidth = titlebarInset ? SIDEBAR_COLLAPSED_WIDTH_INSET : SIDEBAR_COLLAPSED_WIDTH;
  const collapsedItemPad = titlebarInset ? "pl-[22px] pr-0" : "pl-4 pr-0";

  return (
    <aside
      className="app-sidebar flex h-full shrink-0 flex-col overflow-hidden rounded-[16px] bg-[var(--sidebar)] text-[var(--sidebar-foreground)]"
      data-collapsed={collapsed}
      style={{ width: collapsed ? collapsedWidth : SIDEBAR_WIDTH }}
    >
      {titlebarInset ? <div className="desktop-drag-region h-9 w-full shrink-0" /> : null}
      <div
        className={`desktop-drag-region relative flex shrink-0 items-center transition-[padding] duration-[320ms] ease-[cubic-bezier(0.22,1,0.36,1)] ${
          titlebarInset ? "h-12" : "h-16"
        } ${
          collapsed
            ? titlebarInset
              ? "pl-6 pr-0"
              : "pl-[18px] pr-0"
            : "pl-3 pr-12"
        }`}
      >
        <button
          aria-label={t("brand.name")}
          className="desktop-no-drag flex min-w-0 cursor-pointer items-center text-left"
          type="button"
          onClick={() => onNavigate("topology")}
        >
          <BrandMark className="size-7 shrink-0" />
          <span className="sidebar-label sidebar-brand-name ml-2.5 text-[16px] font-semibold tracking-[-0.02em]">
            {t("brand.name")}
          </span>
        </button>

        <Tooltip delay={300}>
          <button
            aria-expanded={!collapsed}
            aria-label={collapsed ? t("sidebar.expand") : t("sidebar.collapse")}
            className={`desktop-no-drag absolute z-10 flex size-8 shrink-0 cursor-pointer items-center justify-center rounded-[10px] text-[var(--sidebar-muted)] transition-[top,right,background-color,color] duration-[320ms] ease-[cubic-bezier(0.22,1,0.36,1)] hover:bg-[var(--sidebar-hover)] hover:text-white ${
              collapsed
                ? titlebarInset
                  ? "top-[50px] right-[22px]"
                  : "top-[62px] right-4"
                : titlebarInset
                  ? "top-2 right-3"
                  : "top-4 right-3"
            }`}
            type="button"
            onClick={() => setCollapsed((value) => !value)}
          >
            <ChevronLeft
              className={`size-4 transition-transform duration-[320ms] ease-[cubic-bezier(0.22,1,0.36,1)] ${
                collapsed ? "rotate-180" : ""
              }`}
              strokeWidth={1.8}
            />
          </button>
          <Tooltip.Content>
            {collapsed ? t("sidebar.expand") : t("sidebar.collapse")}
            <span className="ml-2 opacity-60">{shortcutHint("sidebar")}</span>
          </Tooltip.Content>
        </Tooltip>
      </div>

      <div
        aria-hidden={collapsed}
        className={`grid transition-[grid-template-rows,opacity] duration-[320ms] ease-[cubic-bezier(0.22,1,0.36,1)] ${
          collapsed ? "grid-rows-[0fr] opacity-0" : "grid-rows-[1fr] opacity-100"
        }`}
      >
        <div className="min-h-0 overflow-hidden">
          <div className="mx-3 rounded-[12px] bg-[var(--sidebar-hover)] px-3.5 py-3">
            <div className="truncate text-[13px] font-medium">
              {snapshot.config.networkName}
            </div>
            <div className="mt-1.5 flex items-center gap-1.5 text-[11px] text-[var(--sidebar-muted)]">
              <span
                className={`size-1.5 rounded-full ${
                  wsStatus === "connected"
                    ? "bg-white"
                    : wsStatus === "connecting"
                      ? "animate-pulse bg-[var(--sidebar-muted)]"
                      : "border border-[var(--sidebar-muted)]"
                }`}
              />
              <span className="truncate">{syncLabel}</span>
            </div>
          </div>
        </div>
      </div>

      <nav
        aria-label="Primary"
        className={`flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto transition-[padding,margin] duration-[320ms] ease-[cubic-bezier(0.22,1,0.36,1)] ${
          collapsed
            ? titlebarInset
              ? "mt-11 px-2"
              : "mt-10 px-2"
            : "mt-4 px-3"
        }`}
      >
        {navItems.map((item) => {
          if (item.id === "plugins") return <PluginNavigation key={item.id} active={page === "plugins"} collapsed={collapsed} titlebarInset={titlebarInset} expandSidebar={() => setCollapsed(false)} />;
          const Icon = item.icon;
          const active = page === item.id;
          return (
            <button
              key={item.id}
              aria-current={active ? "page" : undefined}
              className={`flex h-10 shrink-0 cursor-pointer items-center rounded-[12px] text-left text-[13px] font-medium transition-[padding,background-color,color] duration-[320ms] ease-[cubic-bezier(0.22,1,0.36,1)] ${
                collapsed ? collapsedItemPad : "px-3"
              } ${
                active
                  ? "bg-[var(--sidebar-active)] text-white"
                  : "text-[var(--sidebar-muted)] hover:bg-[var(--sidebar-hover)] hover:text-white"
              }`}
              title={`${item.label}  ${shortcutHint(`nav.${item.id}` as ShortcutId)}`}
              type="button"
              onClick={() => onNavigate(item.id)}
            >
              <Icon className="size-4 shrink-0" strokeWidth={1.8} />
              <span className="sidebar-label ml-3">{item.label}</span>
              {item.count !== undefined ? (
                <span
                  className={`sidebar-label ml-auto font-mono text-[10px] ${
                    active ? "text-white/55" : "text-[var(--sidebar-muted)]"
                  }`}
                >
                  {item.count}
                </span>
              ) : null}
            </button>
          );
        })}
      </nav>

      <div
        className={`mt-auto flex flex-col gap-2 pb-2 transition-[padding] duration-300 ${
          collapsed ? "px-2" : "px-3"
        }`}
      >
        <button
          className="flex h-10 w-full cursor-pointer items-center justify-center rounded-[12px] bg-white px-3 text-[13px] font-semibold text-black transition-opacity hover:opacity-85"
          title={collapsed ? t("machines.addMachine") : undefined}
          type="button"
          onClick={onOpenJoin}
        >
          <Plus className="size-4 shrink-0" strokeWidth={2.2} />
          <span className="sidebar-label ml-2">{t("machines.addMachine")}</span>
        </button>

        <div className="flex flex-col gap-0.5">
          <SidebarAction
            collapsed={collapsed}
            titlebarInset={titlebarInset}
            icon={HelpCircle}
            label={t("nav.guide")}
            onClick={onOpenGuide}
          />
          <SidebarAction
            collapsed={collapsed}
            titlebarInset={titlebarInset}
            icon={Languages}
            label={localeLabel}
            onClick={() => setLocale(locale === "zh-CN" ? "en-US" : "zh-CN")}
          />
          <SidebarAction
            collapsed={collapsed}
            titlebarInset={titlebarInset}
            icon={ThemeIcon}
            label={themeLabel}
            onClick={cycleMode}
          />
          {!isDesktop ? (
            <SidebarAction
              collapsed={collapsed}
              titlebarInset={titlebarInset}
              icon={LogOut}
              label={t("auth.logout")}
              onClick={() => void onLogout()}
            />
          ) : null}
        </div>
      </div>
    </aside>
  );
}
