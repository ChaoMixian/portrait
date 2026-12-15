import MobileGate from "./components/MobileGate";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import DesktopTitlebar from "./components/DesktopTitlebar";
import ErrorBoundary from "./components/ErrorBoundary";
import { I18nProvider } from "./i18n";
import "./index.css";
import { TerminalsProvider } from "./terminals";
import { ThemeProvider } from "./theme";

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
          <DesktopTitlebar />
          <TerminalsProvider>
            <MobileGate><App /></MobileGate>
          </TerminalsProvider>
        </I18nProvider>
      </ThemeProvider>
    </ErrorBoundary>
  </StrictMode>,
);
