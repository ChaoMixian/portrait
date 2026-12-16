import { createTranslator, type PluginCatalogs } from "./i18n";

export type InstanceStatus = { state: string; rolledBack?: boolean };

export function platformName(platform?: string) {
  return ({ darwin: "macOS", windows: "Windows", linux: "Linux", android: "Android", ios: "iOS" } as Record<string, string>)[platform || ""] || platform || "—";
}

const statusMessages: PluginCatalogs = {
  "en-US": {
    "offline.label": "Offline",
    "unsupported.label": "Not supported",
    "rolledBack.label": "Previous version restored",
    "active.label": "Running",
    "disabled.label": "Paused",
    "uninstalled.label": "Not installed",
    "unavailable.label": "Runtime unavailable",
    "failed.label": "Could not start",
    "backoff.label": "Retrying",
    "starting.label": "Starting",
    "syncing.label": "Syncing",
  },
  "zh-CN": {
    "offline.label": "离线",
    "unsupported.label": "此设备不支持",
    "rolledBack.label": "已恢复旧版本",
    "active.label": "运行中",
    "disabled.label": "已暂停",
    "uninstalled.label": "未安装",
    "unavailable.label": "运行环境未就绪",
    "failed.label": "启动失败",
    "backoff.label": "正在重试",
    "starting.label": "正在启动",
    "syncing.label": "同步中",
  },
};

export function pluginStatus(instance: InstanceStatus | undefined, locale: string, offline = false) {
  const t = createTranslator(locale, statusMessages);
  const status = (key: string, color: "default" | "success" | "warning" | "danger" = "default") => ({
    label: t(`${key}.label`),
    color,
  });
  if (offline) return status("offline");
  if (instance?.state === "unsupported") return status("unsupported");
  if (instance?.rolledBack) return status("rolledBack", "warning");
  switch (instance?.state) {
    case "active": return status("active", "success");
    case "disabled": return status("disabled");
    case "uninstalled": return status("uninstalled");
    case "unavailable": return status("unavailable", "warning");
    case "failed": return status("failed", "danger");
    case "backoff": return status("backoff", "warning");
    case "starting": return status("starting");
    default: return status("syncing");
  }
}
