import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import { I18nProvider } from "./i18n";
import "./index.css";
import { TerminalsProvider } from "./terminals";
import { ThemeProvider } from "./theme";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ThemeProvider>
      <I18nProvider>
        <TerminalsProvider>
          <App />
        </TerminalsProvider>
      </I18nProvider>
    </ThemeProvider>
  </StrictMode>,
);
