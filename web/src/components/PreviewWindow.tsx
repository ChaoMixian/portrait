import { Download, Eye, FileCode2, ZoomIn, ZoomOut } from "lucide-react";
import { useEffect, useState } from "react";
import { api, errorMessage } from "../api";
import { classifyFile, deviceAccentColor } from "../fileKinds";
import { useI18n } from "../i18n";
import { nodeNameById } from "../lib";
import { useTerminals, type TerminalWindowState } from "../terminals";
import type { Snapshot } from "../types";
import DeskWindow from "./DeskWindow";

export default function PreviewWindow({
  snapshot,
  state,
}: {
  snapshot: Snapshot;
  state: TerminalWindowState;
}) {
  const { t } = useI18n();
  const { open } = useTerminals();
  const nodeName = nodeNameById(snapshot, state.nodeId);
  const accent = deviceAccentColor(state.nodeId);
  const filePath = state.filePath || "";
  const fileName = state.fileName || filePath.split(/[\\/]/).pop() || t("preview.title");
  const kind = classifyFile(fileName);
  const contentURL = api.fileContentURL(state.nodeId, filePath);

  const [zoom, setZoom] = useState(1);
  const [naturalSize, setNaturalSize] = useState<{ w: number; h: number } | null>(null);
  const [textContent, setTextContent] = useState<string>("");
  const [loading, setLoading] = useState(kind === "text");
  const [error, setError] = useState("");

  useEffect(() => {
    if (kind !== "text" || !filePath) {
      setLoading(false);
      return;
    }
    let cancelled = false;
    setLoading(true);
    setError("");
    api
      .readFileText(state.nodeId, filePath)
      .then((text) => {
        if (!cancelled) setTextContent(text);
      })
      .catch((err) => {
        if (!cancelled) setError(errorMessage(err));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [filePath, kind, state.nodeId]);

  const download = () => {
    if (!filePath) return;
    const link = document.createElement("a");
    link.href = `/api/nodes/${encodeURIComponent(state.nodeId)}/files/download?path=${encodeURIComponent(filePath)}`;
    link.download = fileName;
    link.click();
  };

  return (
    <DeskWindow
      actions={
        <>
          {kind === "image" ? (
            <>
              <button
                aria-label={t("preview.zoomOut")}
                className="term-btn"
                title={t("preview.zoomOut")}
                type="button"
                onClick={() => setZoom((z) => Math.max(0.25, Number((z - 0.25).toFixed(2))))}
              >
                <ZoomOut className="size-3.5" />
              </button>
              <button
                aria-label={t("preview.zoomIn")}
                className="term-btn"
                title={t("preview.zoomIn")}
                type="button"
                onClick={() => setZoom((z) => Math.min(4, Number((z + 0.25).toFixed(2))))}
              >
                <ZoomIn className="size-3.5" />
              </button>
            </>
          ) : null}
          {kind === "text" || kind === "binary" ? (
            <button
              aria-label={t("editor.open")}
              className="term-btn"
              title={t("editor.open")}
              type="button"
              onClick={() => open(state.nodeId, "editor", { filePath, fileName })}
            >
              <FileCode2 className="size-3.5" />
            </button>
          ) : null}
          <button
            aria-label={t("files.download")}
            className="term-btn"
            title={t("files.download")}
            type="button"
            onClick={download}
          >
            <Download className="size-3.5" />
          </button>
        </>
      }
      className="preview-window"
      icon={<Eye className="size-3.5 shrink-0 text-muted" />}
      label={`${fileName} · ${nodeName}`}
      state={state}
      status={
        <span className="device-pill">
          <span className="device-pill-dot" style={{ background: accent }} />
          {nodeName}
        </span>
      }
      title={fileName}
    >
      <div className="editor-pathbar">
        <span className="truncate font-mono text-[11px] text-muted" title={filePath}>
          {filePath}
        </span>
        {naturalSize ? (
          <span className="editor-lang-badge">
            {naturalSize.w} × {naturalSize.h} · {Math.round(zoom * 100)}%
          </span>
        ) : null}
      </div>

      {error ? <div className="files-error">{error}</div> : null}

      <div className="preview-stage">
        {kind === "image" ? (
          <div className="preview-image-wrap">
            <img
              alt={fileName}
              src={contentURL}
              style={{ transform: `scale(${zoom})`, transformOrigin: "center center" }}
              onLoad={(event) =>
                setNaturalSize({
                  w: event.currentTarget.naturalWidth,
                  h: event.currentTarget.naturalHeight,
                })
              }
            />
          </div>
        ) : kind === "pdf" ? (
          <iframe className="h-full w-full border-0 bg-white" src={contentURL} title={fileName} />
        ) : kind === "video" ? (
          <video className="max-h-full max-w-full rounded" controls src={contentURL} />
        ) : kind === "audio" ? (
          <div className="flex flex-col items-center gap-3 p-6">
            <p className="text-sm font-medium text-foreground">{fileName}</p>
            <audio className="w-80 max-w-full" controls src={contentURL} />
          </div>
        ) : kind === "text" ? (
          <pre className="preview-text">{loading ? t("editor.loading") : textContent}</pre>
        ) : (
          <div className="flex flex-col items-center gap-3 p-6 text-center">
            <p className="text-sm font-medium text-foreground">{fileName}</p>
            <p className="text-xs text-muted">{t("preview.unsupported")}</p>
            <div className="flex items-center gap-2">
              <button
                className="launcher-pill"
                type="button"
                onClick={() => open(state.nodeId, "editor", { filePath, fileName })}
              >
                <FileCode2 className="size-3.5" />
                {t("editor.open")}
              </button>
              <button className="launcher-pill" type="button" onClick={download}>
                <Download className="size-3.5" />
                {t("files.download")}
              </button>
            </div>
          </div>
        )}
      </div>
    </DeskWindow>
  );
}
