import { Download, Eye, FileCode2, RefreshCw, Save, WrapText } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { api, errorMessage } from "../api";
import { deviceAccentColor, languageLabel } from "../fileKinds";
import { useI18n } from "../i18n";
import { nodeNameById } from "../lib";
import { useTerminals, type TerminalWindowState } from "../terminals";
import type { Snapshot } from "../types";
import DeskWindow from "./DeskWindow";

export default function EditorWindow({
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
  const fileName = state.fileName || filePath.split(/[\\/]/).pop() || t("editor.untitled");

  const [content, setContent] = useState("");
  const [savedContent, setSavedContent] = useState("");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [wrap, setWrap] = useState(false);
  const [error, setError] = useState("");
  const [savedAt, setSavedAt] = useState<string>("");
  const gutterRef = useRef<HTMLDivElement>(null);
  const textareaRef = useRef<HTMLTextAreaElement>(null);

  const dirty = content !== savedContent;
  const lineCount = useMemo(() => Math.max(1, content.split("\n").length), [content]);

  const load = useCallback(async () => {
    if (!filePath) {
      setLoading(false);
      return;
    }
    setLoading(true);
    setError("");
    try {
      const text = await api.readFileText(state.nodeId, filePath);
      setContent(text);
      setSavedContent(text);
      setSavedAt("");
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [filePath, state.nodeId]);

  useEffect(() => {
    void load();
  }, [load]);

  const save = useCallback(async () => {
    if (!filePath || saving) return;
    setSaving(true);
    setError("");
    try {
      await api.writeFileText(state.nodeId, filePath, content);
      setSavedContent(content);
      setSavedAt(new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" }));
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setSaving(false);
    }
  }, [content, filePath, saving, state.nodeId]);

  const onKeyDown = (event: ReactKeyboardEvent<HTMLTextAreaElement>) => {
    if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "s") {
      event.preventDefault();
      void save();
      return;
    }
    if (event.key === "Tab") {
      event.preventDefault();
      const el = event.currentTarget;
      const start = el.selectionStart;
      const end = el.selectionEnd;
      const next = content.slice(0, start) + "  " + content.slice(end);
      setContent(next);
      requestAnimationFrame(() => {
        el.selectionStart = el.selectionEnd = start + 2;
      });
    }
  };

  const syncScroll = () => {
    if (gutterRef.current && textareaRef.current) {
      gutterRef.current.scrollTop = textareaRef.current.scrollTop;
    }
  };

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
          <button
            aria-label={t("editor.save")}
            className={`term-btn ${dirty ? "editor-save-dirty" : ""}`}
            disabled={!dirty || saving || loading}
            title={`${t("editor.save")} (⌘S)`}
            type="button"
            onClick={() => void save()}
          >
            <Save className="size-3.5" />
          </button>
          <button
            aria-label={t("editor.wrap")}
            className={`term-btn ${wrap ? "term-btn-active" : ""}`}
            title={t("editor.wrap")}
            type="button"
            onClick={() => setWrap((v) => !v)}
          >
            <WrapText className="size-3.5" />
          </button>
          <button
            aria-label={t("preview.open")}
            className="term-btn"
            title={t("preview.open")}
            type="button"
            onClick={() => open(state.nodeId, "preview", { filePath, fileName })}
          >
            <Eye className="size-3.5" />
          </button>
          <button
            aria-label={t("files.refresh")}
            className="term-btn"
            title={t("files.refresh")}
            type="button"
            onClick={() => void load()}
          >
            <RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />
          </button>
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
      className="editor-window"
      icon={<FileCode2 className="size-3.5 shrink-0 text-muted" />}
      label={`${fileName} · ${nodeName}`}
      state={state}
      status={
        <span className="flex items-center gap-1.5">
          {dirty ? <span className="editor-dirty-dot" title={t("editor.unsaved")} /> : null}
          <span className="device-pill">
            <span className="device-pill-dot" style={{ background: accent }} />
            {nodeName}
          </span>
        </span>
      }
      title={fileName}
    >
      <div className="editor-pathbar">
        <span className="truncate font-mono text-[11px] text-muted" title={filePath}>
          {filePath}
        </span>
        <span className="editor-lang-badge">{languageLabel(fileName)}</span>
      </div>

      {error ? <div className="files-error">{error}</div> : null}

      <div className="editor-body">
        <div ref={gutterRef} aria-hidden className="editor-gutter">
          {Array.from({ length: lineCount }, (_, i) => (
            <div key={i}>{i + 1}</div>
          ))}
        </div>
        <textarea
          ref={textareaRef}
          className={`editor-textarea ${wrap ? "editor-textarea-wrap" : ""}`}
          disabled={loading}
          placeholder={loading ? t("editor.loading") : ""}
          spellCheck={false}
          value={content}
          onChange={(event) => setContent(event.target.value)}
          onKeyDown={onKeyDown}
          onScroll={syncScroll}
        />
      </div>

      <div className="files-status">
        <span>
          {lineCount} {t("editor.lines")} · {new Blob([content]).size} B
        </span>
        <span className="ml-auto">
          {saving
            ? t("editor.saving")
            : dirty
              ? t("editor.unsaved")
              : savedAt
                ? t("editor.savedAt", { time: savedAt })
                : t("editor.saved")}
        </span>
      </div>
    </DeskWindow>
  );
}
