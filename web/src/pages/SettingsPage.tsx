import { isMobileApp } from "../mobile";
import {
  Alert,
  Button,
  Chip,
  Input,
  Label,
  Surface,
  Switch,
  TextArea,
  TextField,
} from "@heroui/react";
import {
  Check,
  Compass,
  Copy,
  ChevronRight,
  Info,
  KeyRound,
  Link2,
  Monitor,
  Network,
  Moon,
  Plus,
  RefreshCw,
  Server,
  ShieldAlert,
  ShieldCheck,
  SlidersHorizontal,
  Sun,
  Trash2,
} from "lucide-react";
import { useEffect, useState } from "react";
import { api, errorMessage } from "../api";
import BrandMark from "../components/BrandMark";
import CopyText, { copyToClipboard } from "../components/CopyText";
import DesktopPreferences from "../components/DesktopPreferences";
import { useI18n, type Locale } from "../i18n";
import { natTypeLabel, portMappingLabel } from "../lib";
import { useTheme, type ThemeMode } from "../theme";
import {
  DEFAULT_EXCLUDED_RANGES,
  DEFAULT_MESH_CIDR,
  type DesktopInfo,
  type NetworkTokenResponse,
  type ScreenPermissions,
  type Snapshot,
  type TUNState,
} from "../types";

type SettingsSection = "network" | "join" | "security" | "preferences" | "about";

const DEFAULT_UI_ADDR = "127.0.0.1:17070";
const DEFAULT_MESH_ADDR = "0.0.0.0:17071";

function addressPort(addr: string | undefined): string {
  const value = addr?.trim() ?? "";
  return value.slice(value.lastIndexOf(":") + 1);
}

function platformLabel(platform?: string): string {
  switch (platform) {
    case "darwin":
      return "macOS";
    case "windows":
      return "Windows";
    case "linux":
      return "Linux";
    case "android":
      return "Android";
    case "ios":
      return "iOS";
    default:
      return platform || "—";
  }
}

function formatBuildTime(value: string | undefined, locale: string): string {
  if (!value) {
    return "—";
  }
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return value;
  }
  return new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" }).format(date);
}

interface SettingsPageProps {
  snapshot: Snapshot;
  tun: TUNState | null;
  tunPending: boolean;
  elevatePending: boolean;
  uninstallHelperPending: boolean;
  desktop: DesktopInfo | null;
  onToggleTUN: (enabled: boolean) => Promise<void>;
  onElevateTUN: () => Promise<void>;
  onUninstallTUNHelper: () => Promise<void>;
  onJoinNetwork: (token: string) => Promise<void>;
  onSaveNodeName: (nodeId: string, name: string) => Promise<void>;
  onToggleAutostart: (enabled: boolean) => Promise<void>;
  onOpenGuide: () => void;
  onNotify: (message: string) => void;
}

export default function SettingsPage({
  snapshot,
  tun,
  tunPending,
  elevatePending,
  uninstallHelperPending,
  desktop,
  onToggleTUN,
  onElevateTUN,
  onUninstallTUNHelper,
  onJoinNetwork,
  onSaveNodeName,
  onToggleAutostart,
  onOpenGuide,
  onNotify,
}: SettingsPageProps) {
  const { locale, setLocale, t } = useI18n();
  const { mode, setMode } = useTheme();
  const selfNode = snapshot.nodes.find((node) => node.id === snapshot.selfId);
  const selfNodeName = selfNode?.name ?? "";
  const selfTelemetry = snapshot.selfId ? snapshot.telemetry?.[snapshot.selfId] : undefined;
  const [section, setSection] = useState<SettingsSection>("network");
  const [tunCmdCopied, setTunCmdCopied] = useState(false);
  const [tunUninstallCmdCopied, setTunUninstallCmdCopied] = useState(false);
  const [autostartPending, setAutostartPending] = useState(false);
  const [autostartError, setAutostartError] = useState("");
  const [joinExistingToken, setJoinExistingToken] = useState("");
  const [joinExistingPending, setJoinExistingPending] = useState(false);
  const [joinExistingError, setJoinExistingError] = useState("");
  const [perms, setPerms] = useState<ScreenPermissions | null>(null);
  const [permBusy, setPermBusy] = useState<"screen" | "accessibility" | null>(null);
  const [aboutCopied, setAboutCopied] = useState(false);

  const refreshPerms = async () => {
    if (!snapshot.selfId) return;
    try {
      const res = await api.getScreenPermissions(snapshot.selfId);
      setPerms(res);
    } catch {
      // Ignore on hosts without screen service.
    }
  };

  useEffect(() => {
    if (section !== "preferences" || !snapshot.selfId) return;
    void refreshPerms();
    const onFocus = () => void refreshPerms();
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [section, snapshot.selfId]);

  const requestLocalPerm = async (kind: "screen" | "accessibility") => {
    if (!snapshot.selfId) return;
    setPermBusy(kind);
    try {
      const res = await api.requestScreenPermission(snapshot.selfId, kind);
      setPerms(res);
    } catch {
      // Ignore errors.
    } finally {
      setPermBusy(null);
    }
  };

  const submitJoinExisting = async () => {
    if (!joinExistingToken.trim()) {
      return;
    }
    setJoinExistingPending(true);
    setJoinExistingError("");
    try {
      await onJoinNetwork(joinExistingToken.trim());
      setJoinExistingToken("");
    } catch (err) {
      setJoinExistingError(errorMessage(err));
    } finally {
      setJoinExistingPending(false);
    }
  };

  const copyElevationCmd = async () => {
    if (!tun?.elevationCmd) {
      return;
    }
    try {
      if (!(await copyToClipboard(tun.elevationCmd))) return;
      setTunCmdCopied(true);
      window.setTimeout(() => setTunCmdCopied(false), 1600);
    } catch {
      // ignore clipboard errors
    }
  };

  const handleAutostartChange = async (enabled: boolean) => {
    setAutostartPending(true);
    setAutostartError("");
    try {
      await onToggleAutostart(enabled);
      onNotify(enabled ? t("settings.autostartEnabledToast") : t("settings.autostartDisabledToast"));
    } catch (err) {
      setAutostartError(errorMessage(err));
    } finally {
      setAutostartPending(false);
    }
  };

  const [networkName, setNetworkName] = useState(snapshot.config.networkName);
  const [networkNamePending, setNetworkNamePending] = useState(false);
  const [networkNameError, setNetworkNameError] = useState("");
  const [nodeName, setNodeName] = useState(selfNodeName);
  const [nodeNamePending, setNodeNamePending] = useState(false);
  const [nodeNameError, setNodeNameError] = useState("");

  const savedMeshCidr = snapshot.config.meshCidr?.trim() || DEFAULT_MESH_CIDR;
  const [meshCidr, setMeshCidr] = useState(savedMeshCidr);
  const [meshCidrPending, setMeshCidrPending] = useState(false);
  const [meshCidrError, setMeshCidrError] = useState("");
  const meshCidrTrimmed = meshCidr.trim();
  const meshCidrDirty = (meshCidrTrimmed || DEFAULT_MESH_CIDR) !== savedMeshCidr;
  const meshCidrIsDefault = (meshCidrTrimmed || DEFAULT_MESH_CIDR) === DEFAULT_MESH_CIDR;

  useEffect(() => {
    setMeshCidr(savedMeshCidr);
  }, [savedMeshCidr]);

  const saveMeshCidr = async (value: string) => {
    setMeshCidrPending(true);
    setMeshCidrError("");
    try {
      const result = await api.updateMeshCIDR(value);
      setMeshCidr(result.meshCidr);
      onNotify(t("settings.meshCidrSaved"));
    } catch (err) {
      setMeshCidrError(errorMessage(err));
    } finally {
      setMeshCidrPending(false);
    }
  };

  const savedListenerUIAddr = snapshot.listeners?.uiAddr?.trim() || DEFAULT_UI_ADDR;
  const savedListenerUIEnabled = savedListenerUIAddr.toLowerCase() !== "off";
  const savedListenerUIInput = savedListenerUIEnabled ? savedListenerUIAddr : DEFAULT_UI_ADDR;
  const savedListenerMeshAddr = snapshot.listeners?.meshAddr?.trim() || DEFAULT_MESH_ADDR;
  const savedListenerAdvertise = (snapshot.listeners?.advertise ?? []).join("\n");
  const [listenerUIEnabled, setListenerUIEnabled] = useState(savedListenerUIEnabled);
  const [listenerUIAddr, setListenerUIAddr] = useState(savedListenerUIInput);
  const [listenerMeshAddr, setListenerMeshAddr] = useState(savedListenerMeshAddr);
  const [listenerAdvertise, setListenerAdvertise] = useState(savedListenerAdvertise);
  const [listenerPending, setListenerPending] = useState(false);
  const [listenerError, setListenerError] = useState("");
  const listenerUIValue = listenerUIEnabled ? listenerUIAddr.trim() : "off";
  const listenerAdvertiseLines = listenerAdvertise
    .split(/[\s,]+/)
    .map((line) => line.trim())
    .filter(Boolean);
  const listenersDirty =
    listenerUIValue !== savedListenerUIAddr ||
    listenerMeshAddr.trim() !== savedListenerMeshAddr ||
    listenerAdvertiseLines.join("\n") !== savedListenerAdvertise;

  useEffect(() => {
    setListenerUIEnabled(savedListenerUIEnabled);
    setListenerUIAddr(savedListenerUIInput);
    setListenerMeshAddr(savedListenerMeshAddr);
    setListenerAdvertise(savedListenerAdvertise);
  }, [savedListenerUIEnabled, savedListenerUIInput, savedListenerMeshAddr, savedListenerAdvertise]);

  const saveListeners = async () => {
    setListenerPending(true);
    setListenerError("");
    try {
      const previousPort = addressPort(snapshot.listeners?.uiActiveAddr);
      const result = await api.updateListeners({
        uiAddr: listenerUIValue,
        meshAddr: listenerMeshAddr.trim(),
        advertise: listenerAdvertiseLines,
      });
      const enabled = result.uiAddr.toLowerCase() !== "off";
      setListenerUIEnabled(enabled);
      setListenerUIAddr(enabled ? result.uiAddr : DEFAULT_UI_ADDR);
      setListenerMeshAddr(result.meshAddr);
      setListenerAdvertise((result.advertise ?? []).join("\n"));
      onNotify(t("settings.listenersSaved"));
      const nextPort = addressPort(result.uiActiveAddr);
      if (!enabled || !nextPort || isMobileApp || desktop?.desktop || previousPort !== window.location.port) {
        return;
      }
      if (window.location.port !== nextPort) {
        const next = new URL(window.location.href);
        next.port = nextPort;
        next.pathname = "/settings";
        window.location.replace(next.toString());
      }
    } catch (err) {
      setListenerError(errorMessage(err));
    } finally {
      setListenerPending(false);
    }
  };

  const savedExcluded = (snapshot.config.excludedRanges ?? DEFAULT_EXCLUDED_RANGES).join("\n");
  const [excluded, setExcluded] = useState(savedExcluded);
  const [excludedPending, setExcludedPending] = useState(false);
  const [advancedOpen, setAdvancedOpen] = useState(
    () => (snapshot.config.excludedRanges ?? DEFAULT_EXCLUDED_RANGES).join("\n") !== DEFAULT_EXCLUDED_RANGES.join("\n"),
  );
  const [excludedError, setExcludedError] = useState("");
  const excludedLines = excluded
    .split(/[\s,]+/)
    .map((line) => line.trim())
    .filter(Boolean);
  const excludedDirty = excludedLines.join("\n") !== savedExcluded;
  const excludedIsDefault = excludedLines.join("\n") === DEFAULT_EXCLUDED_RANGES.join("\n");

  useEffect(() => {
    setExcluded(savedExcluded);
  }, [savedExcluded]);

  const saveExcluded = async (ranges: string[]) => {
    setExcludedPending(true);
    setExcludedError("");
    try {
      const result = await api.updateExcludedRanges(ranges);
      setExcluded(result.excludedRanges.join("\n"));
      onNotify(t("settings.excludedSaved"));
    } catch (err) {
      setExcludedError(errorMessage(err));
    } finally {
      setExcludedPending(false);
    }
  };

  // Join state
  const [advertise, setAdvertise] = useState("");
  const [invite, setInvite] = useState<NetworkTokenResponse | null>(null);
  const [joinPending, setJoinPending] = useState(false);
  const [joinError, setJoinError] = useState("");
  const [joinCopied, setJoinCopied] = useState(false);
  const [joinReload, setJoinReload] = useState(0);

  // Password state
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [passPending, setPassPending] = useState(false);
  const [passError, setPassError] = useState("");

  useEffect(() => {
    setNetworkName(snapshot.config.networkName);
    setNetworkNameError("");
  }, [snapshot.config.networkName]);

  useEffect(() => {
    setNodeName(selfNodeName);
    setNodeNameError("");
  }, [selfNodeName]);

  useEffect(() => {
    if (section !== "join") {
      return;
    }
    let active = true;
    setJoinPending(true);
    setJoinError("");
    api
      .networkToken(advertise.trim())
      .then((value) => {
        if (active) setInvite(value);
      })
      .catch((err: unknown) => {
        if (active) setJoinError(errorMessage(err));
      })
      .finally(() => {
        if (active) setJoinPending(false);
      });
    return () => {
      active = false;
    };
  }, [section, joinReload]);

  const joinCommand = invite?.joinCommand ?? "";
  const selfMesh = snapshot.mesh?.self;
  const meshPeers = Object.values(snapshot.mesh?.peers ?? {});
  const directPeers = meshPeers.filter((peer) => peer.mode === "direct").length;
  const relayedPeers = meshPeers.filter((peer) => peer.mode === "relayed").length;
  const copyText = async (text: string, onDone: (v: boolean) => void) => {
    if (!text) return;
    if (!(await copyToClipboard(text))) return;
    onDone(true);
    window.setTimeout(() => onDone(false), 1600);
  };

  const copyAboutInfo = async () => {
    const text = [
      t("brand.name"),
      `Version: ${selfNode?.version || "—"}`,
      `Build: ${selfNode?.build || "—"}`,
      `Commit: ${selfNode?.commit || "—"}`,
      `Built: ${formatBuildTime(selfNode?.buildTime, "en-US")}`,
      `Platform: ${platformLabel(desktop?.platform)}`,
    ].join("\n");
    try {
      await copyText(text, setAboutCopied);
    } catch {
      // Ignore clipboard errors.
    }
  };

  const updatePassword = async () => {
    if (passPending) return;
    if (!currentPassword || !newPassword) {
      setPassError(t("auth.passwordRequired"));
      return;
    }
    if (newPassword !== confirmPassword) {
      setPassError(t("auth.passwordMismatch"));
      return;
    }
    setPassPending(true);
    setPassError("");
    try {
      await api.changePassword(currentPassword, newPassword);
      setCurrentPassword("");
      setNewPassword("");
      setConfirmPassword("");
      onNotify(t("auth.passwordUpdated"));
    } catch (err) {
      setPassError(errorMessage(err) === "invalid password" ? t("auth.invalidPassword") : errorMessage(err));
    } finally {
      setPassPending(false);
    }
  };

  const saveNetworkName = async () => {
    if (networkNamePending) return;
    const value = networkName.trim();
    if (!value) {
      setNetworkNameError(t("settings.networkNameRequired"));
      return;
    }
    if ([...value].length > 64) {
      setNetworkNameError(t("settings.networkNameTooLong"));
      return;
    }
    if (value === snapshot.config.networkName) return;
    setNetworkNamePending(true);
    setNetworkNameError("");
    try {
      const result = await api.renameNetwork(value);
      setNetworkName(result.networkName);
      onNotify(t("settings.networkNameUpdated"));
    } catch (err) {
      setNetworkNameError(errorMessage(err));
    } finally {
      setNetworkNamePending(false);
    }
  };

  const saveNodeName = async () => {
    if (nodeNamePending || !snapshot.selfId) return;
    const value = nodeName.trim();
    if (!value) {
      setNodeNameError(t("settings.nodeNameRequired"));
      return;
    }
    if ([...value].length > 64) {
      setNodeNameError(t("settings.nodeNameTooLong"));
      return;
    }
    if (value === selfNodeName) return;
    setNodeNamePending(true);
    setNodeNameError("");
    try {
      await onSaveNodeName(snapshot.selfId, value);
      setNodeName(value);
    } catch (err) {
      setNodeNameError(errorMessage(err));
    } finally {
      setNodeNamePending(false);
    }
  };

  const navItems: Array<{ id: SettingsSection; label: string; icon: typeof SlidersHorizontal }> = [
    { id: "network", label: t("settings.sectionNetwork"), icon: Network },
    { id: "join", label: t("settings.sectionJoin"), icon: Plus },
    { id: "security", label: t("settings.sectionSecurity"), icon: KeyRound },
    { id: "preferences", label: t("settings.sectionPreferences"), icon: SlidersHorizontal },
    { id: "about", label: t("settings.sectionAbout"), icon: Info },
  ];

  const themeOptions: Array<{ id: ThemeMode; label: string; icon: typeof Monitor }> = [
    { id: "system", label: t("theme.system"), icon: Monitor },
    { id: "light", label: t("theme.light"), icon: Sun },
    { id: "dark", label: t("theme.dark"), icon: Moon },
  ];

  const localeOptions: Array<{ id: Locale; label: string }> = [
    { id: "zh-CN", label: t("locale.zh") },
    { id: "en-US", label: t("locale.en") },
  ];

  const helperInstalled = Boolean(tun?.helperInstalled || desktop?.canUninstallTunHelper);
  const helperStopped = helperInstalled && !tun?.helperRunning;
  const helperNeedsUpdate = Boolean(tun?.helperNeedsUpdate);

  return (
    <div className="mx-auto flex w-full max-w-[1200px] flex-col gap-5 px-4 py-6 sm:px-6">
      <h1 className="text-xl font-semibold tracking-tight text-foreground">{t("settings.title")}</h1>

      <div className="grid grid-cols-1 gap-6 md:grid-cols-[220px_minmax(0,1fr)]">
        <nav aria-label={t("settings.title")} className="flex flex-row gap-1 overflow-x-auto md:flex-col">
          {navItems.map((item) => {
            const Icon = item.icon;
            const active = section === item.id;
            return (
              <button
                key={item.id}
                className={`flex shrink-0 cursor-pointer items-center gap-2.5 rounded-[10px] px-3 py-2 text-[13px] font-medium transition-colors ${
                  active
                    ? "bg-foreground text-background"
                    : "text-muted hover:bg-surface-secondary hover:text-foreground"
                }`}
                type="button"
                onClick={() => setSection(item.id)}
              >
                <Icon className={`size-4 ${active ? "text-background" : "text-muted"}`} />
                <span>{item.label}</span>
              </button>
            );
          })}
        </nav>

        <Surface className="rounded-[16px] p-5 sm:p-6">
          {section === "network" ? (
            <div className="flex flex-col gap-6">
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <div className="rounded-[12px] bg-surface-secondary px-4 py-3">
                  <TextField fullWidth value={networkName} onChange={setNetworkName}>
                    <Label>{t("settings.networkName")}</Label>
                    <Input
                      maxLength={64}
                      placeholder={t("settings.networkNamePlaceholder")}
                      onKeyDown={(event) => {
                        if (event.key === "Enter") {
                          event.preventDefault();
                          void saveNetworkName();
                        }
                      }}
                    />
                  </TextField>
                  <div className="mt-2 flex flex-wrap items-center justify-between gap-2">
                    <span className="text-[11px] text-muted">{t("settings.networkNameHint")}</span>
                    <Button
                      isDisabled={
                        !networkName.trim() ||
                        networkName.trim() === snapshot.config.networkName
                      }
                      isPending={networkNamePending}
                      size="sm"
                      variant="primary"
                      onPress={() => void saveNetworkName()}
                    >
                      {t("common.save")}
                    </Button>
                  </div>
                  {networkNameError ? (
                    <p className="mt-1.5 text-[11px] text-danger">{networkNameError}</p>
                  ) : null}
                </div>
                <div className="rounded-[12px] bg-surface-secondary px-4 py-3">
                  <TextField fullWidth value={nodeName} onChange={setNodeName}>
                    <Label>{t("settings.currentNode")}</Label>
                    <Input
                      maxLength={64}
                      placeholder={t("settings.nodeNamePlaceholder")}
                      onKeyDown={(event) => {
                        if (event.key === "Enter") {
                          event.preventDefault();
                          void saveNodeName();
                        }
                      }}
                    />
                  </TextField>
                  <div className="mt-2 flex flex-wrap items-center justify-between gap-2">
                    <span className="text-[11px] text-muted">{t("settings.nodeNameHint")}</span>
                    <Button
                      isDisabled={!nodeName.trim() || nodeName.trim() === selfNodeName}
                      isPending={nodeNamePending}
                      size="sm"
                      variant="primary"
                      onPress={() => void saveNodeName()}
                    >
                      {t("common.save")}
                    </Button>
                  </div>
                  {nodeNameError ? (
                    <p className="mt-1.5 text-[11px] text-danger">{nodeNameError}</p>
                  ) : null}
                  <div className="mt-2 flex flex-wrap items-center gap-2 text-xs text-muted">
                    {selfNode?.meshIp ? (
                      <CopyText
                        className="font-mono text-foreground"
                        label={t("inspector.meshIp")}
                        value={selfNode.meshIp}
                      />
                    ) : null}
                    {selfTelemetry?.tunDevice ? (
                      <Chip color="success" size="sm" variant="soft">
                        {t("settings.tunDevice")} {selfTelemetry.tunDevice}
                      </Chip>
                    ) : selfTelemetry?.tunError ? (
                      <Chip color="warning" size="sm" variant="soft">
                        {t("settings.tunDevice")}: {selfTelemetry.tunError}
                      </Chip>
                    ) : (
                      <Chip size="sm" variant="soft">
                        {t("settings.tunDevice")}: {t("settings.tunDisabled")}
                      </Chip>
                    )}
                  </div>
                </div>
              </div>

              <div className="rounded-[12px] bg-surface-secondary px-4 py-3">
                <div className="flex items-start justify-between gap-3">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-sm font-medium text-foreground">{t("settings.tunTitle")}</span>
                      {tun?.active && tun.device ? (
                        <Chip color="success" size="sm" variant="soft">
                          {t("settings.tunActive")} · {tun.device}
                        </Chip>
                      ) : tun?.enabled && tun.needsPrivilege ? (
                        <Chip color="warning" size="sm" variant="soft">
                          {t("settings.tunNeedsPrivilege")}
                        </Chip>
                      ) : tun?.enabled && tun.error ? (
                        <Chip color="danger" size="sm" variant="soft">
                          {t("settings.tunError")}
                        </Chip>
                      ) : (
                        <Chip size="sm" variant="soft">
                          {t("settings.tunDisabled")}
                        </Chip>
                      )}
                    </div>
                    <p className="mt-1 text-[11px] leading-relaxed text-muted">{t("settings.tunHint")}</p>
                  </div>
                  <Switch
                    aria-label={t("settings.tunTitle")}
                    isDisabled={!tun || tunPending}
                    isSelected={Boolean(tun?.enabled)}
                    size="sm"
                    onChange={(next) => void onToggleTUN(next)}
                  >
                    <Switch.Content>
                      <Switch.Control>
                        <Switch.Thumb />
                      </Switch.Control>
                    </Switch.Content>
                  </Switch>
                </div>
                {tun?.needsPrivilege || helperNeedsUpdate ? (
                  <div className="mt-3 rounded-[10px] border border-warning/30 bg-warning/5 px-3 py-2.5">
                    <div className="flex items-center gap-1.5 text-xs font-medium text-warning">
                      <ShieldAlert className="size-3.5 shrink-0" />
                      <span>
                        {helperNeedsUpdate
                          ? t("settings.tunHelperUpdateTitle")
                          : helperStopped
                            ? t("settings.tunHelperStoppedTitle")
                            : t("settings.tunPrivilegeTitle")}
                      </span>
                    </div>
                    <p className="mt-1 text-[11px] leading-relaxed text-muted">
                      {helperNeedsUpdate
                        ? t("settings.tunHelperUpdateHint")
                        : helperStopped
                          ? t("settings.tunHelperStoppedHint")
                          : t("settings.tunHelperOptionalHint")}
                    </p>
                    {desktop?.canElevateTun ? (
                      <div className="mt-2">
                        <Button
                          isPending={elevatePending}
                          size="sm"
                          variant="primary"
                          onPress={() => void onElevateTUN()}
                        >
                          <ShieldCheck className="size-3.5" />
                          {helperNeedsUpdate
                            ? t("settings.tunUpdateBtn")
                            : helperStopped
                              ? t("settings.tunStartBtn")
                              : t("settings.tunElevateBtn")}
                        </Button>
                      </div>
                    ) : null}
                    {tun?.elevationCmd ? (
                      <div className="mt-2 flex items-center gap-2 rounded-[8px] bg-background/80 px-2.5 py-1.5">
                        <code className="min-w-0 flex-1 truncate font-mono text-[11px] text-foreground">
                          {tun?.elevationCmd}
                        </code>
                        <Button size="sm" variant="secondary" onPress={() => void copyElevationCmd()}>
                          {tunCmdCopied ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
                          {tunCmdCopied ? t("settings.tunCopied") : t("settings.tunCopyCmd")}
                        </Button>
                      </div>
                    ) : null}
                  </div>
                ) : tun?.enabled && tun.error ? (
                  <p className="mt-2 font-mono text-[11px] text-danger">{tun.error}</p>
                ) : null}

                {isMobileApp && tun?.enabled && !tun.active ? (
                  <Button size="sm" variant="secondary" onPress={() => {
                    void import("@wailsio/runtime").then(({ Call }) => Call.ByName("main.MobileService.Connect")).catch((error: unknown) => onNotify(errorMessage(error)));
                  }}>{t("mobile.retryVPN")}</Button>
                ) : null}

                {tun?.runningAsRoot && tun.platform === "darwin" ? (
                  <div className="mt-3 rounded-[10px] border border-warning/30 bg-warning/5 px-3 py-2.5">
                    <div className="flex items-center gap-1.5 text-xs font-medium text-warning">
                      <ShieldAlert className="size-3.5 shrink-0" />
                      <span>{t("settings.tunRootWarnTitle")}</span>
                    </div>
                    <p className="mt-1 text-[11px] leading-relaxed text-muted">{t("settings.tunRootWarnHint")}</p>
                    {desktop?.canElevateTun ? (
                      <div className="mt-2">
                        <Button
                          isPending={elevatePending}
                          size="sm"
                          variant="primary"
                          onPress={() => void onElevateTUN()}
                        >
                          <ShieldCheck className="size-3.5" />
                          {t("settings.tunRootMigrateBtn")}
                        </Button>
                      </div>
                    ) : null}
                  </div>
                ) : null}

                {tun?.helperSupported || desktop?.canElevateTun || desktop?.canUninstallTunHelper ? (
                  <div className="mt-3 flex flex-col gap-2 rounded-[10px] bg-background/60 px-3 py-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-xs font-medium text-foreground">{t("settings.tunHelperTitle")}</span>
                          {helperNeedsUpdate ? (
                            <Chip color="warning" size="sm" variant="soft">
                              {t("settings.tunHelperNeedsUpdate")}
                            </Chip>
                          ) : tun?.helperRunning ? (
                            <Chip color="success" size="sm" variant="soft">
                              {t("settings.tunHelperRunning")}
                            </Chip>
                          ) : helperInstalled ? (
                            <Chip color="warning" size="sm" variant="soft">
                              {t("settings.tunHelperStopped")}
                            </Chip>
                          ) : (
                            <Chip size="sm" variant="soft">
                              {t("settings.tunHelperNotInstalled")}
                            </Chip>
                          )}
                        </div>
                        <p className="mt-1 text-[11px] leading-relaxed text-muted">
                          {helperNeedsUpdate
                            ? t("settings.tunHelperUpdateHint")
                            : tun?.helperRunning
                              ? t("settings.tunHelperRunningHint")
                              : t("settings.tunHelperOptionalHint")}
                        </p>
                      </div>
                      <div className="flex shrink-0 items-center gap-2">
                        {(helperNeedsUpdate || !helperInstalled || !tun?.helperRunning) && desktop?.canElevateTun ? (
                          <Button
                            isPending={elevatePending}
                            size="sm"
                            variant={helperInstalled ? "secondary" : "primary"}
                            onPress={() => void onElevateTUN()}
                          >
                            <ShieldCheck className="size-3.5" />
                            {helperNeedsUpdate
                              ? t("settings.tunHelperUpdateBtn")
                              : helperStopped
                                ? t("settings.tunHelperStartBtn")
                                : t("settings.tunElevateBtn")}
                          </Button>
                        ) : null}
                        {helperInstalled && desktop?.canUninstallTunHelper ? (
                          <Button
                            isPending={uninstallHelperPending}
                            size="sm"
                            variant="ghost"
                            onPress={() => void onUninstallTUNHelper()}
                          >
                            <Trash2 className="size-3.5" />
                            {t("settings.tunHelperUninstallBtn")}
                          </Button>
                        ) : null}
                      </div>
                    </div>
                    {helperInstalled && !desktop?.canUninstallTunHelper && tun?.helperUninstallCmd ? (
                      <div className="flex items-center gap-2 rounded-[8px] bg-surface-secondary px-2.5 py-1.5">
                        <code className="min-w-0 flex-1 truncate font-mono text-[11px] text-foreground">
                          {tun.helperUninstallCmd}
                        </code>
                        <Button
                          size="sm"
                          variant="secondary"
                          onPress={() => void copyText(tun.helperUninstallCmd ?? "", setTunUninstallCmdCopied)}
                        >
                          {tunUninstallCmdCopied ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
                          {tunUninstallCmdCopied ? t("settings.tunCopied") : t("settings.tunCopyCmd")}
                        </Button>
                      </div>
                    ) : null}
                  </div>
                ) : null}
              </div>

              <div className="rounded-[12px] bg-surface-secondary px-4 py-3">
                <TextField fullWidth value={meshCidr} onChange={setMeshCidr}>
                  <Label className="flex items-center gap-2">
                    {t("settings.meshCidrTitle")}
                    {meshCidrIsDefault ? (
                      <Chip size="sm" variant="soft">
                        {t("settings.excludedDefault")}
                      </Chip>
                    ) : null}
                  </Label>
                  <Input
                    className="font-mono text-xs"
                    placeholder={DEFAULT_MESH_CIDR}
                    onKeyDown={(event) => {
                      if (event.key === "Enter" && meshCidrDirty && !meshCidrPending) {
                        event.preventDefault();
                        void saveMeshCidr(meshCidrTrimmed);
                      }
                    }}
                  />
                </TextField>
                <p className="mt-2 text-[11px] leading-relaxed text-muted">{t("settings.meshCidrHint")}</p>
                <div className="mt-2 flex flex-wrap items-center justify-end gap-2">
                  <Button
                    isDisabled={meshCidrIsDefault || meshCidrPending}
                    size="sm"
                    variant="ghost"
                    onPress={() => void saveMeshCidr(DEFAULT_MESH_CIDR)}
                  >
                    <RefreshCw className="size-3.5" />
                    {t("settings.excludedReset")}
                  </Button>
                  <Button
                    isDisabled={!meshCidrDirty}
                    isPending={meshCidrPending}
                    size="sm"
                    variant="primary"
                    onPress={() => void saveMeshCidr(meshCidrTrimmed)}
                  >
                    {t("common.save")}
                  </Button>
                </div>
                {meshCidrError ? <p className="mt-1.5 text-[11px] text-danger">{meshCidrError}</p> : null}
              </div>

              <div className="rounded-[12px] bg-surface-secondary px-4 py-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-sm font-medium text-foreground">{t("settings.meshStatus")}</span>
                  <div className="flex items-center gap-1.5">
                    <Chip color="success" size="sm" variant="soft">
                      {t("settings.meshDirect")} {directPeers}
                    </Chip>
                    <Chip color="accent" size="sm" variant="soft">
                      {t("settings.meshRelayed")} {relayedPeers}
                    </Chip>
                  </div>
                </div>
                <div className="mt-3 grid grid-cols-2 gap-x-4 gap-y-3 text-xs">
                  <div>
                    <div className="text-muted">{t("settings.meshNetwork")}</div>
                    <div className="mt-0.5 font-medium text-foreground">{natTypeLabel(selfMesh?.natType, t)}</div>
                  </div>
                  <div>
                    <div className="text-muted">{t("settings.meshUdpPort")}</div>
                    <div className="mt-0.5 font-mono text-foreground">{selfMesh?.udpPort || "—"}</div>
                  </div>
                  <div className="col-span-2">
                    <div className="text-muted">{t("settings.meshPublicEndpoint")}</div>
                    <div className="mt-0.5 truncate font-mono text-foreground">
                      {selfMesh?.publicEndpoint || "—"}
                    </div>
                  </div>
                  <div className="col-span-2">
                    <div className="text-muted">{t("inspector.portMapping")}</div>
                    <div className="mt-0.5 text-foreground">{portMappingLabel(selfMesh?.portMapping, t)}</div>
                  </div>
                  {selfMesh?.uplink ? (
                    <div className="col-span-2">
                      <div className="text-muted">{t("settings.meshUplink")}</div>
                      <div className="mt-0.5 text-foreground">
                        <span className="font-mono">{selfMesh.uplink}</span>
                        <span className="ml-2 text-[11px] text-muted">{t("settings.meshUplinkHint")}</span>
                      </div>
                    </div>
                  ) : null}
                </div>
              </div>

              {!isMobileApp && <div className="rounded-[12px] bg-surface-secondary px-4 py-3">
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2 text-sm font-medium text-foreground">
                      <Server className="size-4 text-accent" />
                      <span>{t("settings.listenersTitle")}</span>
                    </div>
                    <p className="mt-1 text-[11px] leading-relaxed text-muted">
                      {t("settings.listenersHint")}
                    </p>
                  </div>
                  <div className="flex items-center gap-2 text-xs text-muted">
                    <span>{t("settings.uiListenEnabled")}</span>
                    <Switch
                      aria-label={t("settings.uiListenEnabled")}
                      isSelected={listenerUIEnabled}
                      size="sm"
                      onChange={setListenerUIEnabled}
                    >
                      <Switch.Content>
                        <Switch.Control>
                          <Switch.Thumb />
                        </Switch.Control>
                      </Switch.Content>
                    </Switch>
                  </div>
                </div>

                <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <TextField fullWidth isDisabled={!listenerUIEnabled} value={listenerUIAddr} onChange={setListenerUIAddr}>
                    <Label>{t("settings.uiListenAddr")}</Label>
                    <Input className="font-mono text-xs" placeholder={DEFAULT_UI_ADDR} />
                  </TextField>
                  <TextField fullWidth value={listenerMeshAddr} onChange={setListenerMeshAddr}>
                    <Label>{t("settings.meshListenAddr")}</Label>
                    <Input className="font-mono text-xs" placeholder={DEFAULT_MESH_ADDR} />
                  </TextField>
                </div>
                <p className="mt-1.5 text-[11px] leading-relaxed text-muted">
                  {t("settings.listenAddrHint")}
                </p>

                <TextField fullWidth value={listenerAdvertise} onChange={setListenerAdvertise}>
                  <Label>{t("settings.advertiseAddr")}</Label>
                  <TextArea
                    className="font-mono text-xs"
                    placeholder={t("settings.advertiseAddrPlaceholder")}
                    rows={2}
                  />
                </TextField>
                <p className="mt-1.5 text-[11px] leading-relaxed text-muted">
                  {t("settings.advertiseAddrHint")}
                </p>

                <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px] text-muted">
                  <span>{t("settings.listenersActive")}</span>
                  <span>
                    WebUI{" "}
                    <span className="font-mono text-foreground">
                      {snapshot.listeners?.uiActiveAddr || t("settings.listenersDisabled")}
                    </span>
                  </span>
                  <span>
                    Mesh{" "}
                    <span className="font-mono text-foreground">
                      {snapshot.listeners?.meshActiveAddr || "—"}
                    </span>
                  </span>
                </div>

                {snapshot.listeners?.restartRequired ? (
                  <Alert className="mt-3" status="warning">
                    <Alert.Indicator />
                    <Alert.Content>
                      <Alert.Title>{t("settings.listenersRestartRequired")}</Alert.Title>
                    </Alert.Content>
                  </Alert>
                ) : null}

                {listenerError ? <p className="mt-1.5 text-[11px] text-danger">{listenerError}</p> : null}
                <div className="mt-3 flex justify-end">
                  <Button
                    isDisabled={!listenersDirty || (listenerUIEnabled && !listenerUIAddr.trim())}
                    isPending={listenerPending}
                    size="sm"
                    variant="primary"
                    onPress={() => void saveListeners()}
                  >
                    {t("common.save")}
                  </Button>
                </div>
              </div>}

              <div className="flex flex-col gap-3">
                <button
                  aria-expanded={advancedOpen}
                  className="flex w-fit cursor-pointer items-center gap-1 text-xs font-medium text-muted transition-colors hover:text-foreground"
                  type="button"
                  onClick={() => setAdvancedOpen((open) => !open)}
                >
                  <ChevronRight
                    className="size-3.5 transition-transform duration-200"
                    style={{ transform: advancedOpen ? "rotate(90deg)" : undefined }}
                  />
                  {t("settings.advanced")}
                </button>
                {advancedOpen ? (
                  <div className="rounded-[12px] bg-surface-secondary px-4 py-3">
                    <TextField fullWidth value={excluded} onChange={setExcluded}>
                      <Label className="flex items-center gap-2">
                        {t("settings.excludedTitle")}
                        {excludedIsDefault ? (
                          <Chip size="sm" variant="soft">
                            {t("settings.excludedDefault")}
                          </Chip>
                        ) : null}
                      </Label>
                      <TextArea className="font-mono text-xs" placeholder={DEFAULT_EXCLUDED_RANGES[0]} rows={3} />
                    </TextField>
                    <p className="mt-2 text-[11px] leading-relaxed text-muted">{t("settings.excludedHint")}</p>
                    <div className="mt-2 flex flex-wrap items-center justify-end gap-2">
                      <Button
                        isDisabled={excludedIsDefault || excludedPending}
                        size="sm"
                        variant="ghost"
                        onPress={() => void saveExcluded(DEFAULT_EXCLUDED_RANGES)}
                      >
                        <RefreshCw className="size-3.5" />
                        {t("settings.excludedReset")}
                      </Button>
                      <Button
                        isDisabled={!excludedDirty}
                        isPending={excludedPending}
                        size="sm"
                        variant="primary"
                        onPress={() => void saveExcluded(excludedLines)}
                      >
                        {t("settings.excludedSave")}
                      </Button>
                    </div>
                    {excludedError ? <p className="mt-1.5 text-[11px] text-danger">{excludedError}</p> : null}
                  </div>
                ) : null}
              </div>

            </div>
          ) : null}

          {section === "preferences" ? (
            <div className="flex flex-col gap-6">
              <div className="flex flex-col gap-2.5">
                <span className="text-sm font-medium text-foreground">{t("theme.label")}</span>
                <div className="grid grid-cols-3 gap-2.5 sm:max-w-md">
                  {themeOptions.map((option) => {
                    const Icon = option.icon;
                    const active = mode === option.id;
                    return (
                      <button
                        key={option.id}
                        className={`flex cursor-pointer items-center justify-center gap-2 rounded-[10px] px-3 py-2.5 text-sm font-medium transition-colors ${
                          active
                            ? "bg-foreground text-background"
                            : "bg-surface-secondary text-foreground hover:bg-surface-tertiary"
                        }`}
                        type="button"
                        onClick={() => setMode(option.id)}
                      >
                        <Icon className="size-4" />
                        <span>{option.label}</span>
                      </button>
                    );
                  })}
                </div>
              </div>

              <div className="flex flex-col gap-2.5">
                <span className="text-sm font-medium text-foreground">{t("locale.label")}</span>
                <div className="grid grid-cols-2 gap-2.5 sm:max-w-xs">
                  {localeOptions.map((option) => {
                    const active = locale === option.id;
                    return (
                      <button
                        key={option.id}
                        className={`flex cursor-pointer items-center justify-center rounded-[10px] px-3 py-2.5 text-sm font-medium transition-colors ${
                          active
                            ? "bg-foreground text-background"
                            : "bg-surface-secondary text-foreground hover:bg-surface-tertiary"
                        }`}
                        type="button"
                        onClick={() => setLocale(option.id)}
                      >
                        {option.label}
                      </button>
                    );
                  })}
                </div>
              </div>

              {desktop?.desktop && desktop.autostartSupported ? (
                <div className="rounded-[12px] bg-surface-secondary px-4 py-3 sm:max-w-md">
                  <div className="flex items-center justify-between gap-3">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2 text-sm font-medium text-foreground">
                        <span>{t("settings.autostartTitle")}</span>
                        {desktop.autostartStrategy ? (
                          <Chip size="sm" variant="soft">
                            {desktop.autostartStrategy}
                          </Chip>
                        ) : null}
                      </div>
                      <p className="mt-1 text-[11px] leading-relaxed text-muted">{t("settings.autostartHint")}</p>
                    </div>
                    <Switch
                      aria-label={t("settings.autostartTitle")}
                      isDisabled={autostartPending}
                      isSelected={desktop.autostartEnabled}
                      size="sm"
                      onChange={(next) => void handleAutostartChange(next)}
                    >
                      <Switch.Content>
                        <Switch.Control>
                          <Switch.Thumb />
                        </Switch.Control>
                      </Switch.Content>
                    </Switch>
                  </div>
                  {autostartError ? <p className="mt-1.5 text-[11px] text-danger">{autostartError}</p> : null}
                </div>
              ) : null}

              <DesktopPreferences desktop={desktop} />

              {perms ? (
                <div className="rounded-[12px] bg-surface-secondary px-4 py-3 sm:max-w-md">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-sm font-medium text-foreground">{t("settings.permissionsTitle")}</span>
                    <Button
                      isIconOnly
                      aria-label={t("files.refresh")}
                      size="sm"
                      variant="ghost"
                      onPress={() => void refreshPerms()}
                    >
                      <RefreshCw className="size-3.5" />
                    </Button>
                  </div>
                  <div className="mt-2.5 flex flex-col gap-2">
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-2 text-xs text-foreground">
                        {perms.screenRecording ? (
                          <ShieldCheck className="size-4 text-success" />
                        ) : (
                          <ShieldAlert className="size-4 text-warning" />
                        )}
                        <span>{t("settings.permissionsScreen")}</span>
                      </div>
                      {perms.screenRecording ? (
                        <Chip color="success" size="sm" variant="soft">
                          {t("settings.permissionsGranted")}
                        </Chip>
                      ) : perms.canRequest ? (
                        <Button
                          isPending={permBusy === "screen"}
                          size="sm"
                          variant="primary"
                          onPress={() => void requestLocalPerm("screen")}
                        >
                          {t("settings.permissionsAuthorize")}
                        </Button>
                      ) : (
                        <Chip color="warning" size="sm" variant="soft">
                          {t("settings.permissionsRequired")}
                        </Chip>
                      )}
                    </div>
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-2 text-xs text-foreground">
                        {perms.accessibility ? (
                          <ShieldCheck className="size-4 text-success" />
                        ) : (
                          <ShieldAlert className="size-4 text-warning" />
                        )}
                        <span>{t("settings.permissionsInput")}</span>
                      </div>
                      {perms.accessibility ? (
                        <Chip color="success" size="sm" variant="soft">
                          {t("settings.permissionsGranted")}
                        </Chip>
                      ) : perms.canRequest ? (
                        <Button
                          isPending={permBusy === "accessibility"}
                          size="sm"
                          variant="primary"
                          onPress={() => void requestLocalPerm("accessibility")}
                        >
                          {t("settings.permissionsAuthorize")}
                        </Button>
                      ) : (
                        <Chip color="warning" size="sm" variant="soft">
                          {t("settings.permissionsRequired")}
                        </Chip>
                      )}
                    </div>
                  </div>
                  {(!perms.screenRecording || !perms.accessibility) && perms.canRequest ? (
                    <p className="mt-2.5 text-[11px] leading-relaxed text-muted">{t("settings.permissionsWaiting")}</p>
                  ) : null}
                </div>
              ) : null}

            </div>
          ) : null}

          {section === "join" ? (
            <div className="flex max-w-xl flex-col gap-6">
              <div className="flex flex-col gap-3 rounded-[12px] bg-surface-secondary px-4 py-3.5">
                <div className="flex items-center gap-2 text-sm font-medium text-foreground">
                  <Link2 className="size-4 text-accent" />
                  <span>{t("join.joinExistingTitle")}</span>
                </div>
                <p className="text-xs leading-relaxed text-muted">{t("join.joinExistingHint")}</p>
                <TextField fullWidth value={joinExistingToken} onChange={setJoinExistingToken}>
                  <TextArea
                    aria-label={t("join.joinExistingTitle")}
                    className="font-mono text-xs"
                    placeholder={t("join.joinExistingPlaceholder")}
                    rows={2}
                  />
                </TextField>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-[11px] text-muted">{t("join.joinExistingWarn")}</span>
                  <Button
                    isDisabled={!joinExistingToken.trim()}
                    isPending={joinExistingPending}
                    size="sm"
                    variant="primary"
                    onPress={() => void submitJoinExisting()}
                  >
                    <Link2 className="size-3.5" />
                    {t("join.joinExistingAction")}
                  </Button>
                </div>
                {joinExistingError ? <p className="text-[11px] text-danger">{joinExistingError}</p> : null}
              </div>

              <div className="flex flex-col gap-4">
                <div className="text-sm font-medium text-foreground">{t("join.inviteSectionTitle")}</div>
              <div className="flex items-end justify-between gap-3">
                <div className="min-w-0">
                  <div className="text-xs text-muted">{t("join.network")}</div>
                  <div className="truncate text-sm font-medium text-foreground">
                    {snapshot.config.networkName}
                  </div>
                </div>
                <span className="shrink-0 text-xs text-muted">
                  {t("join.memberCount", { count: snapshot.nodes.length })}
                </span>
              </div>

              <div className="flex items-center gap-2">
                <Chip color="success" size="sm" variant="soft">
                  {t("join.autoNat")}
                </Chip>
              </div>

              <div className="flex items-end gap-2">
                <TextField fullWidth value={advertise} onChange={setAdvertise}>
                  <Label>{t("join.advertise")}</Label>
                  <Input placeholder={t("join.advertisePlaceholder")} />
                </TextField>
                <Button
                  isIconOnly
                  aria-label={t("join.regenerate")}
                  isPending={joinPending}
                  variant="secondary"
                  onPress={() => setJoinReload((v) => v + 1)}
                >
                  <RefreshCw className="size-4" />
                </Button>
              </div>

              {joinError ? (
                <Alert status="danger">
                  <Alert.Indicator />
                  <Alert.Content>
                    <Alert.Title>{joinError}</Alert.Title>
                  </Alert.Content>
                </Alert>
              ) : null}

              <TextField fullWidth isReadOnly value={joinCommand}>
                <Label>{t("join.command")}</Label>
                <TextArea
                  className="font-mono text-xs"
                  placeholder={joinPending ? t("common.loading") : ""}
                  rows={5}
                />
              </TextField>

              <p className="text-xs leading-relaxed text-muted">{t("join.hint")}</p>

              <div className="flex items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-1.5 text-xs">
                  {invite?.seeds?.length ? (
                    <>
                      <span className="text-muted">{t("join.seeds")}:</span>
                      {invite.seeds.map((seed) => (
                        <span
                          key={seed}
                          className="rounded bg-surface-secondary px-1.5 py-0.5 font-mono text-foreground/85"
                        >
                          {seed}
                        </span>
                      ))}
                    </>
                  ) : null}
                </div>
                <Button
                  isDisabled={!joinCommand}
                  variant="primary"
                  onPress={() => void copyText(joinCommand, setJoinCopied)}
                >
                  {joinCopied ? <Check className="size-4" /> : <Copy className="size-4" />}
                  {joinCopied ? t("common.copied") : t("common.copy")}
                </Button>
              </div>
              </div>
            </div>
          ) : null}

          {section === "security" ? (
            <form
              className="flex max-w-sm flex-col gap-4"
              onSubmit={(event) => {
                event.preventDefault();
                void updatePassword();
              }}
            >
              <TextField
                fullWidth
                isRequired
                type="password"
                value={currentPassword}
                onChange={setCurrentPassword}
              >
                <Label>{t("auth.currentPassword")}</Label>
                <Input placeholder="••••••••" />
              </TextField>
              <TextField fullWidth isRequired type="password" value={newPassword} onChange={setNewPassword}>
                <Label>{t("auth.newPassword")}</Label>
                <Input placeholder="••••••••" />
              </TextField>
              <TextField
                fullWidth
                isRequired
                type="password"
                value={confirmPassword}
                onChange={setConfirmPassword}
              >
                <Label>{t("auth.confirmPassword")}</Label>
                <Input placeholder="••••••••" />
              </TextField>
              {passError ? (
                <Alert status="danger">
                  <Alert.Indicator />
                  <Alert.Content>
                    <Alert.Title>{passError}</Alert.Title>
                  </Alert.Content>
                </Alert>
              ) : null}
              <div>
                <Button isPending={passPending} variant="primary" onPress={() => void updatePassword()}>
                  {t("auth.updatePassword")}
                </Button>
              </div>
            </form>
          ) : null}

          {section === "about" ? (
            <div className="flex flex-col gap-6">
              <div className="rounded-[12px] bg-surface-secondary px-4 py-3.5 sm:max-w-md">
                <div className="flex items-start justify-between gap-3">
                  <div className="flex items-center gap-3">
                    <BrandMark className="size-10 shrink-0" />
                    <div className="min-w-0">
                      <div className="text-base font-semibold text-foreground">{t("brand.name")}</div>
                    </div>
                  </div>
                  <Button
                    isIconOnly
                    aria-label={aboutCopied ? t("common.copied") : t("settings.copyAboutInfo")}
                    size="sm"
                    variant="ghost"
                    onPress={() => void copyAboutInfo()}
                  >
                    {aboutCopied ? <Check className="size-3.5 text-success" /> : <Copy className="size-3.5" />}
                  </Button>
                </div>
                <div className="mt-3 grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-xs">
                  <span className="text-muted">{t("settings.aboutVersion")}</span>
                  <span className="truncate font-medium text-foreground">{selfNode?.version || "—"}</span>
                  <span className="text-muted">{t("settings.aboutBuild")}</span>
                  <span className="font-medium text-foreground">{selfNode?.build || "—"}</span>
                  <span className="text-muted">{t("settings.aboutCommit")}</span>
                  <span className="truncate font-mono font-medium text-foreground">{selfNode?.commit || "—"}</span>
                  <span className="text-muted">{t("settings.aboutBuildTime")}</span>
                  <span className="font-medium text-foreground">
                    {formatBuildTime(selfNode?.buildTime, locale)}
                  </span>
                  <span className="text-muted">{t("settings.aboutPlatform")}</span>
                  <span className="font-medium text-foreground">{platformLabel(desktop?.platform)}</span>
                </div>
              </div>

              <div className="rounded-[12px] bg-surface-secondary px-4 py-3 sm:max-w-md">
                <div className="flex items-center justify-between gap-3">
                  <div className="min-w-0">
                    <div className="text-sm font-medium text-foreground">{t("settings.openGuide")}</div>
                    <p className="mt-0.5 text-[11px] leading-relaxed text-muted">{t("settings.openGuideHint")}</p>
                  </div>
                  <Button size="sm" variant="secondary" onPress={onOpenGuide}>
                    <Compass className="size-3.5" />
                    {t("nav.guide")}
                  </Button>
                </div>
              </div>
            </div>
          ) : null}

        </Surface>
      </div>
    </div>
  );
}
