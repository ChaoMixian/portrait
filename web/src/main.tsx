import MobileGate from "./components/MobileGate";
import { StrictMode, lazy, Suspense, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import DesktopTitlebar from "./components/DesktopTitlebar";
import ErrorBoundary from "./components/ErrorBoundary";
import { inNativeShell, loadShellRuntime } from "./desktopShell";
import { I18nProvider } from "./i18n";
import "./index.css";
import { TerminalsProvider } from "./terminals";
import { ThemeProvider } from "./theme";

const PopoutApp = lazy(() => import("./popout/PopoutApp"));
const TrayApp = lazy(() => import("./tray/TrayApp"));
const NotchApp = lazy(() => import("./notch/NotchApp"));

/** Secondary desktop windows (standalone, tray panel, notch) render one surface each. */
function surfaceFor(pathname: string): ReactNode {
  switch (pathname.replace(/\/+$/, "")) {
    case "/popout":
      return <PopoutApp />;
    case "/tray":
      return <TrayApp />;
    case "/notch":
      return <NotchApp />;
    default:
      return null;
  }
}

const pathname = window.location.pathname.replace(/\/+$/, "");
const surface = surfaceFor(pathname);

// Tag panel surfaces before the first paint so they never flash the app's
// opaque background inside the glass panel or the notch's black shape.
const surfaceName = pathname.slice(1);
if (surfaceName === "tray" || surfaceName === "notch") {
  document.documentElement.dataset.surface = surfaceName;
}

// The native menu bar, tray and notch deliver commands only once the page has
// announced the Wails runtime, so load it before anything else renders.
if (inNativeShell) void loadShellRuntime();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ErrorBoundary
      fallback={
        <div className="flex h-dvh items-center justify-center bg-background text-foreground">
          <button
            className="rounded-lg border border-border px-4 py-2 text-sm"
            type="button"
            onClick={() => window.location.reload()}
          >
            Reload Portrait
          </button>
        </div>
      }
    >
      <ThemeProvider>
        <I18nProvider>
          {surface ? (
            <Suspense fallback={null}>{surface}</Suspense>
          ) : (
            <>
              <DesktopTitlebar />
              <TerminalsProvider>
                <MobileGate><App /></MobileGate>
              </TerminalsProvider>
            </>
          )}
        </I18nProvider>
      </ThemeProvider>
    </ErrorBoundary>
  </StrictMode>,
);
