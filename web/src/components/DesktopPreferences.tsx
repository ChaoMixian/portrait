import { Switch } from "@heroui/react";
import { AppWindow, Keyboard, PanelsTopLeft } from "lucide-react";
import { useState, type ReactNode } from "react";
import { errorMessage } from "../api";
import { dispatchDesktopCommand } from "../desktopEnv";
import { inNativeShell, useDesktopPrefs } from "../desktopShell";
import { useI18n } from "../i18n";
import { shortcutHint } from "../shortcuts";
import type { DesktopInfo, DesktopPrefs } from "../types";
import { Keys } from "./ShortcutsDialog";

function Row({ title, hint, children }: { title: ReactNode; hint: ReactNode; children: ReactNode }) {
  return (
    <div className="flex items-center justify-between gap-3">
      <div className="min-w-0">
        <div className="text-sm font-medium text-foreground">{title}</div>
        <p className="mt-1 text-[11px] leading-relaxed text-muted">{hint}</p>
      </div>
      {children}
    </div>
  );
}

function Toggle({ label, value, onChange }: { label: string; value: boolean; onChange: (next: boolean) => void }) {
  return (
    <Switch aria-label={label} isSelected={value} size="sm" onChange={onChange}>
      <Switch.Control>
        <Switch.Thumb />
      </Switch.Control>
    </Switch>
  );
}

/** Desktop-only preferences, plus the shortcut reference every platform gets. */
export default function DesktopPreferences({ desktop }: { desktop: DesktopInfo | null }) {
  const { t } = useI18n();
  const [prefs, update] = useDesktopPrefs();
  const [error, setError] = useState("");
  const showDesktopPrefs = inNativeShell && Boolean(desktop?.nativeWindows) && prefs;

  const save = (patch: Partial<DesktopPrefs>) => {
    setError("");
    update(patch).catch((err: unknown) => setError(errorMessage(err)));
  };

  const modes: Array<{ id: DesktopPrefs["windowMode"]; label: string; icon: typeof AppWindow }> = [
    { id: "embedded", label: t("desktopPrefs.embedded"), icon: PanelsTopLeft },
    { id: "native", label: t("desktopPrefs.native"), icon: AppWindow },
  ];

  return (
    <div className="flex flex-col gap-2.5 sm:max-w-md">
      {showDesktopPrefs ? (
        <>
          <div className="flex flex-col gap-2.5">
            <span className="text-sm font-medium text-foreground">{t("desktopPrefs.windowMode")}</span>
            <div className="grid grid-cols-2 gap-2.5">
              {modes.map(({ id, label, icon: Icon }) => (
                <button
                  key={id}
                  aria-pressed={prefs.windowMode === id}
                  className={`flex items-center justify-center gap-2 rounded-[10px] px-3 py-2.5 text-sm font-medium transition-colors ${
                    prefs.windowMode === id
                      ? "bg-foreground text-background"
                      : "bg-surface-secondary text-foreground hover:bg-surface-tertiary"
                  }`}
                  type="button"
                  onClick={() => save({ windowMode: id })}
                >
                  <Icon className="size-4" />
                  <span>{label}</span>
                </button>
              ))}
            </div>
            <p className="text-[11px] leading-relaxed text-muted">
              {prefs.windowMode === "native" ? t("desktopPrefs.nativeHint") : t("desktopPrefs.embeddedHint")}
            </p>
          </div>

          <div className="mt-2 flex flex-col gap-3 rounded-[12px] bg-surface-secondary px-4 py-3">
            {desktop?.quickShortcut ? (
              <Row
                hint={
                  desktop.notch
                    ? t("desktopPrefs.quickHintNotch")
                    : desktop.trayPanel
                      ? t("desktopPrefs.quickHintTray")
                      : t("desktopPrefs.quickHintLauncher")
                }
                title={
                  <span className="flex items-center gap-2">
                    {t("shortcuts.quick")}
                    <Keys binding={desktop.quickShortcut} />
                  </span>
                }
              >
                <Toggle label={t("shortcuts.quick")} value={prefs.globalShortcut} onChange={(next) => save({ globalShortcut: next })} />
              </Row>
            ) : null}
            {desktop?.notch ? (
              <Row hint={t("desktopPrefs.notchHint")} title={t("desktopPrefs.notch")}>
                <Toggle label={t("desktopPrefs.notch")} value={prefs.notchEvents} onChange={(next) => save({ notchEvents: next })} />
              </Row>
            ) : null}
          </div>
          {error ? <p className="text-[11px] text-danger">{error}</p> : null}
        </>
      ) : null}

      <button
        className="mt-2 flex items-center justify-between gap-3 rounded-[12px] bg-surface-secondary px-4 py-3 text-left transition-colors hover:bg-surface-tertiary"
        type="button"
        onClick={() => dispatchDesktopCommand({ type: "shortcuts" })}
      >
        <span className="flex items-center gap-2.5 text-sm font-medium text-foreground">
          <Keyboard className="size-4 text-muted" />
          {t("shortcuts.title")}
        </span>
        <span className="text-[11px] text-muted">{shortcutHint("shortcuts")}</span>
      </button>
    </div>
  );
}
