import { Copy, Minus, Square, X } from "lucide-react";
import { useEffect, useState } from "react";
import { useI18n } from "../i18n";

type Runtime = typeof import("@wailsio/runtime");
type DesktopWindow = Window & {
  _wails?: {
    flags?: { portraitFrameless?: boolean };
    setResizable?: (enabled: boolean) => void;
  };
};

const desktop = window as DesktopWindow;

export default function DesktopTitlebar() {
  const { t } = useI18n();
  const [runtime, setRuntime] = useState<Runtime | null>(null);
  const [maximized, setMaximized] = useState(false);

  useEffect(() => {
    const load = () => {
      if (desktop._wails?.flags?.portraitFrameless) {
        void import("@wailsio/runtime").then(setRuntime);
      }
    };
    window.addEventListener("wails:runtime-config-ready", load);
    load();
    return () => window.removeEventListener("wails:runtime-config-ready", load);
  }, []);

  useEffect(() => {
    if (!runtime) return;
    const { Events, System } = runtime;
    const sync = () => System.invoke("portrait:window:state");
    const common = Events.Types.Common;
    const listeners = [
      Events.On("portrait:window:maximized", ({ data }) => {
        setMaximized(data);
        desktop._wails?.setResizable?.(!data);
      }),
      Events.On(common.WindowMaximise, sync),
      Events.On(common.WindowUnMaximise, sync),
      Events.On(common.WindowRestore, sync),
      Events.On(common.WindowRuntimeReady, sync),
    ];
    sync();
    return () => listeners.forEach((off) => off());
  }, [runtime]);

  if (!runtime) return null;
  const toggle = () => runtime.System.invoke("portrait:window:toggle-maximize");
  const controls = [
    { label: t("terminal.minimize"), icon: Minus, run: () => runtime.System.invoke("portrait:window:minimize") },
    { label: t(maximized ? "terminal.restore" : "terminal.maximize"), icon: maximized ? Copy : Square, run: toggle },
    { label: t("common.close"), icon: X, run: () => runtime.System.invoke("portrait:window:close") },
  ];

  return (
    <header className="desktop-titlebar fixed inset-x-0 top-0 z-50 flex items-stretch bg-[var(--shell)] text-foreground">
      <div className="desktop-drag-region flex flex-1 items-center px-5 text-xs font-medium" onDoubleClick={toggle}>
        {t("brand.name")}
      </div>
      {controls.map(({ label, icon: Icon, run }) => (
        <button
          key={label}
          aria-label={label}
          className="desktop-no-drag flex w-11 items-center justify-center hover:bg-foreground/10 last:hover:bg-red-600 last:hover:text-white"
          title={label}
          type="button"
          onClick={run}
        >
          <Icon className="size-3.5" strokeWidth={1.6} />
        </button>
      ))}
    </header>
  );
}
