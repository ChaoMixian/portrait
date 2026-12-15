import { useEffect, useState, type ReactNode } from "react";
import { useI18n } from "../i18n";
import { isMobileApp, setMobileConnection, type MobileConnection } from "../mobile";

export default function MobileGate({ children }: { children: ReactNode }) {
  const [key, setKey] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const { t } = useI18n();
  useEffect(() => {
    if (!isMobileApp) return;
    let disposed = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const { Call } = await import("@wailsio/runtime");
        const value = await Call.ByName("main.MobileService.Bootstrap") as MobileConnection;
        const response = await fetch(value.URL + "/api/auth/status", {
          headers: { Authorization: "Bearer " + value.Token }, credentials: "omit",
          signal: AbortSignal.timeout(2000),
        });
        if (!response.ok) throw new Error("Service unavailable");
        if (!disposed) { setMobileConnection(value); setKey(value.Token); setBusy(false); setError(""); }
      } catch {
        if (!disposed) {
          setKey("");
          try { const { Call } = await import("@wailsio/runtime"); const status = await Call.ByName("main.MobileService.Status") as string; if (!disposed) setError(status); } catch { /* Runtime is still starting. */ }
        }
      } finally {
        if (!disposed) timer = setTimeout(() => void poll(), 2000);
      }
    };
    void poll();
    return () => { disposed = true; clearTimeout(timer); };
  }, []);
  if (!isMobileApp) return children;
  if (key) return <div key={key} className="mobile-root">{children}</div>;
  return <main className="flex h-dvh flex-col items-center justify-center gap-5 p-8 text-center">
    <h1 className="text-2xl font-semibold">{t("brand.name")}</h1>
    <p className="max-w-sm text-muted">{t("mobile.connectHint")}</p>
    <button className="min-h-11 rounded-xl bg-accent px-6 py-3 text-accent-foreground" disabled={busy} onClick={async () => {
      setBusy(true); setError("");
      try { const { Call } = await import("@wailsio/runtime"); await Call.ByName("main.MobileService.Connect"); }
      catch (e) { setError(String(e)); }
      finally { setBusy(false); }
    }}>{t("mobile.connect")}</button>
    {error && <p role="alert" className="text-sm text-muted">{error}</p>}
  </main>;
}
