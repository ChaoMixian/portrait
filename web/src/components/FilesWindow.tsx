import { apiURL, isMobileApp } from "../mobile";
import {
  ArrowUp,
  Download,
  Eye,
  EyeOff,
  File,
  FileCode2,
  FilePlus,
  FileSymlink,
  Folder,
  FolderOpen,
  FolderPlus,
  House,
  Pencil,
  RefreshCw,
  Trash2,
  Upload,
} from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent, type KeyboardEvent } from "react";
import { api, errorMessage } from "../api";
import { classifyFile, deviceAccentColor } from "../fileKinds";
import { useI18n } from "../i18n";
import { formatBytes, nodeNameById } from "../lib";
import { useTerminals, type TerminalWindowState } from "../terminals";
import type { FileEntry, FileListing, Snapshot } from "../types";
import DeskWindow from "./DeskWindow";

interface UploadJob {
  id: number;
  name: string;
  loaded: number;
  total: number;
  error?: string;
}

let uploadSeq = 0;

function joinPath(dir: string, name: string): string {
  return dir.endsWith("/") ? `${dir}${name}` : `${dir}/${name}`;
}

function formatTime(unix: number, locale: string): string {
  const date = new Date(unix * 1000);
  const sameYear = date.getFullYear() === new Date().getFullYear();
  return date.toLocaleString(locale, {
    year: sameYear ? undefined : "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function downloadURL(nodeId: string, path: string): string {
  return apiURL(`/api/nodes/${encodeURIComponent(nodeId)}/files/download?path=${encodeURIComponent(path)}`);
}

function uploadFile(nodeId: string, path: string, file: File, onProgress: (loaded: number) => void): Promise<void> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("POST", apiURL(`/api/nodes/${encodeURIComponent(nodeId)}/files/upload?path=${encodeURIComponent(path)}`));
    xhr.withCredentials = !isMobileApp;
    xhr.upload.onprogress = (event) => onProgress(event.loaded);
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve();
        return;
      }
      try {
        reject(new Error((JSON.parse(xhr.responseText) as { error?: string }).error || `HTTP ${xhr.status}`));
      } catch {
        reject(new Error(`HTTP ${xhr.status}`));
      }
    };
    xhr.onerror = () => reject(new Error("network error"));
    xhr.send(file);
  });
}

export default function FilesWindow({ state, snapshot }: { state: TerminalWindowState; snapshot: Snapshot }) {
  const { t, locale } = useI18n();
  const { open, update } = useTerminals();
  const name = nodeNameById(snapshot, state.nodeId);
  const accent = deviceAccentColor(state.nodeId);
  const [listing, setListing] = useState<FileListing | null>(null);
  const [pathInput, setPathInput] = useState(state.path ?? "~");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [selected, setSelected] = useState("");
  const [renaming, setRenaming] = useState("");
  const [renameValue, setRenameValue] = useState("");
  const [confirmDelete, setConfirmDelete] = useState("");
  const [showHidden, setShowHidden] = useState(false);
  const [uploads, setUploads] = useState<UploadJob[]>([]);
  const [dragOver, setDragOver] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);

  const load = useCallback(
    async (path: string, focusName = "") => {
      setLoading(true);
      setError("");
      try {
        const next = await api.listFiles(state.nodeId, path);
        next.entries = next.entries ?? [];
        setListing(next);
        setPathInput(next.path);
        setSelected(focusName);
        setConfirmDelete("");
        update(state.id, { path: next.path });
      } catch (err) {
        setError(errorMessage(err));
        if (listing) setPathInput(listing.path);
      } finally {
        setLoading(false);
      }
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [listing, state.id, state.nodeId, update],
  );

  useEffect(() => {
    void load(state.path ?? "~");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [state.nodeId]);

  const entries = useMemo(
    () => (listing?.entries ?? []).filter((entry) => showHidden || !entry.name.startsWith(".")),
    [listing, showHidden],
  );
  const hiddenCount = (listing?.entries?.length ?? 0) - entries.length;
  const cwd = listing?.path ?? "";

  const downloadEntry = (entry: FileEntry) => {
    if (isMobileApp) {
      setError("");
      void import("@wailsio/runtime").then(({ Call }) => Call.ByName("main.MobileService.ExportFile", state.nodeId, joinPath(cwd, entry.name))).catch((error: unknown) => setError(errorMessage(error)));
      return;
    }
    const anchor = document.createElement("a");
    anchor.href = downloadURL(state.nodeId, joinPath(cwd, entry.name));
    anchor.download = entry.name;
    anchor.click();
  };

  const previewEntry = (entry: FileEntry) => {
    open(state.nodeId, "preview", { filePath: joinPath(cwd, entry.name), fileName: entry.name });
  };

  const editEntry = (entry: FileEntry) => {
    open(state.nodeId, "editor", { filePath: joinPath(cwd, entry.name), fileName: entry.name });
  };

  const openEntry = (entry: FileEntry) => {
    if (entry.dir) {
      void load(joinPath(cwd, entry.name));
      return;
    }
    const kind = classifyFile(entry.name);
    if (kind === "text") {
      editEntry(entry);
      return;
    }
    if (kind === "image" || kind === "pdf" || kind === "audio" || kind === "video") {
      previewEntry(entry);
      return;
    }
    downloadEntry(entry);
  };

  const run = async (action: () => Promise<unknown>, focusName = "") => {
    setError("");
    try {
      await action();
      await load(cwd, focusName);
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  const remove = (entry: FileEntry) => {
    if (confirmDelete !== entry.name) {
      setConfirmDelete(entry.name);
      return;
    }
    void run(() => api.fileOp(state.nodeId, "delete", joinPath(cwd, entry.name)));
  };

  const startRename = (entry: FileEntry) => {
    setRenaming(entry.name);
    setRenameValue(entry.name);
    setConfirmDelete("");
  };

  const commitRename = () => {
    const from = renaming;
    const to = renameValue.trim();
    setRenaming("");
    if (!from || !to || to === from) return;
    void run(() => api.fileOp(state.nodeId, "rename", joinPath(cwd, from), to), to);
  };

  const newFolder = () => {
    const taken = new Set((listing?.entries ?? []).map((entry) => entry.name));
    const base = t("files.newFolderName");
    let candidate = base;
    for (let n = 2; taken.has(candidate); n += 1) candidate = `${base} ${n}`;
    void (async () => {
      await run(() => api.fileOp(state.nodeId, "mkdir", joinPath(cwd, candidate)), candidate);
      setRenaming(candidate);
      setRenameValue(candidate);
    })();
  };

  const newFile = () => {
    if (!cwd) return;
    const taken = new Set((listing?.entries ?? []).map((entry) => entry.name));
    let candidate = "untitled.txt";
    for (let n = 2; taken.has(candidate); n += 1) candidate = `untitled-${n}.txt`;
    const fullPath = joinPath(cwd, candidate);
    void (async () => {
      await run(() => api.writeFileText(state.nodeId, fullPath, ""), candidate);
      open(state.nodeId, "editor", { filePath: fullPath, fileName: candidate });
    })();
  };

  const upload = async (files: FileList | File[]) => {
    const dir = cwd;
    const list = Array.from(files);
    if (!dir || list.length === 0) return;
    const jobs = list.map((file) => ({ id: (uploadSeq += 1), name: file.name, loaded: 0, total: file.size }));
    setUploads((current) => [...current, ...jobs]);
    await Promise.all(
      list.map(async (file, index) => {
        const job = jobs[index];
        try {
          await uploadFile(state.nodeId, joinPath(dir, file.name), file, (loaded) =>
            setUploads((current) => current.map((item) => (item.id === job.id ? { ...item, loaded } : item))),
          );
          setUploads((current) => current.filter((item) => item.id !== job.id));
        } catch (err) {
          setUploads((current) =>
            current.map((item) => (item.id === job.id ? { ...item, error: errorMessage(err) } : item)),
          );
        }
      }),
    );
    if (dir === listing?.path) await load(dir, list.length === 1 ? list[0].name : "");
  };

  const onDrop = (event: DragEvent) => {
    event.preventDefault();
    setDragOver(false);
    if (event.dataTransfer.files.length > 0) void upload(event.dataTransfer.files);
  };

  const onListKey = (event: KeyboardEvent) => {
    if (renaming) return;
    const index = entries.findIndex((entry) => entry.name === selected);
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      const next = entries[Math.min(entries.length - 1, Math.max(0, index + (event.key === "ArrowDown" ? 1 : -1)))];
      if (next) setSelected(next.name);
    } else if (event.key === "Enter" && index >= 0) {
      openEntry(entries[index]);
    } else if (event.key === "Backspace" && listing?.parent) {
      void load(listing.parent, cwd.split("/").pop() ?? "");
    } else if (event.key === "F2" && index >= 0) {
      startRename(entries[index]);
    } else if ((event.key === "Delete" || (event.metaKey && event.key === "Backspace")) && index >= 0) {
      remove(entries[index]);
    }
  };

  useEffect(() => {
    if (!selected) return;
    listRef.current?.querySelector<HTMLElement>(`[data-name="${CSS.escape(selected)}"]`)?.scrollIntoView({ block: "nearest" });
  }, [selected]);

  const crumbs = cwd.split("/").filter(Boolean);
  const visibleUploads = uploads.slice(-3);

  return (
    <DeskWindow
      actions={
        <button
          aria-label={t("files.refresh")}
          className="term-btn"
          title={t("files.refresh")}
          type="button"
          onClick={() => void load(cwd || "~")}
        >
          <RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />
        </button>
      }
      className="files-window"
      icon={<FolderOpen className="size-3.5 shrink-0 opacity-70" />}
      label={t("files.title", { node: name })}
      state={state}
      status={
        <span className="device-pill">
          <span className="device-pill-dot" style={{ background: accent }} />
          {name}
        </span>
      }
      title={t("files.windowName")}
    >
      <div className="files-toolbar">
        <button
          aria-label={t("files.up")}
          className="term-btn"
          disabled={!listing?.parent}
          title={t("files.up")}
          type="button"
          onClick={() => listing?.parent && void load(listing.parent, crumbs[crumbs.length - 1] ?? "")}
        >
          <ArrowUp className="size-3.5" />
        </button>
        <button
          aria-label={t("files.home")}
          className="term-btn"
          title={t("files.home")}
          type="button"
          onClick={() => void load("~")}
        >
          <House className="size-3.5" />
        </button>
        <form
          className="files-path"
          onSubmit={(event) => {
            event.preventDefault();
            void load(pathInput.trim() || "~");
          }}
        >
          <input
            aria-label={t("files.path")}
            className="files-path-input"
            spellCheck={false}
            value={pathInput}
            onBlur={() => listing && setPathInput(listing.path)}
            onChange={(event) => setPathInput(event.target.value)}
          />
          <div className="files-crumbs" aria-hidden>
            <button type="button" onClick={() => void load("/")}>/</button>
            {crumbs.map((crumb, index) => (
              <span key={`${crumb}-${index}`} className="flex items-center">
                <button type="button" onClick={() => void load(`/${crumbs.slice(0, index + 1).join("/")}`)}>
                  {crumb}
                </button>
                {index < crumbs.length - 1 ? <span className="opacity-40">/</span> : null}
              </span>
            ))}
          </div>
        </form>
        <button
          aria-label={showHidden ? t("files.hideHidden") : t("files.showHidden")}
          aria-pressed={showHidden}
          className={`term-btn ${showHidden ? "term-btn-active" : ""}`}
          title={showHidden ? t("files.hideHidden") : t("files.showHidden")}
          type="button"
          onClick={() => setShowHidden((value) => !value)}
        >
          {showHidden ? <Eye className="size-3.5" /> : <EyeOff className="size-3.5" />}
        </button>
        <button
          aria-label={t("files.newFile")}
          className="term-btn"
          disabled={!cwd}
          title={t("files.newFile")}
          type="button"
          onClick={newFile}
        >
          <FilePlus className="size-3.5" />
        </button>
        <button
          aria-label={t("files.newFolder")}
          className="term-btn"
          disabled={!listing}
          title={t("files.newFolder")}
          type="button"
          onClick={newFolder}
        >
          <FolderPlus className="size-3.5" />
        </button>
        <button
          className="files-upload-btn"
          disabled={!listing}
          type="button"
          onClick={() => fileInput.current?.click()}
        >
          <Upload className="size-3.5" />
          {t("files.upload")}
        </button>
        <input
          ref={fileInput}
          hidden
          multiple
          type="file"
          onChange={(event) => {
            if (event.target.files) void upload(event.target.files);
            event.target.value = "";
          }}
        />
      </div>

      {error ? <div className="files-error">{error}</div> : null}

      <div
        ref={listRef}
        className={`files-list ${dragOver ? "files-list-drop" : ""}`}
        role="listbox"
        tabIndex={0}
        onDragLeave={(event) => {
          if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDragOver(false);
        }}
        onDragOver={(event) => {
          if (event.dataTransfer.types.includes("Files")) {
            event.preventDefault();
            setDragOver(true);
          }
        }}
        onDrop={onDrop}
        onKeyDown={onListKey}
      >
        <div className="files-head">
          <span>{t("files.name")}</span>
          <span className="text-right">{t("files.size")}</span>
          <span>{t("files.modified")}</span>
          <span />
        </div>
        {entries.map((entry) => {
          const active = selected === entry.name;
          const Icon = entry.dir ? Folder : entry.link ? FileSymlink : File;
          return (
            <div
              key={entry.name}
              aria-selected={active}
              className={`files-row ${active ? "files-row-active" : ""}`}
              data-name={entry.name}
              role="option"
              title={`${entry.mode}  ${entry.name}`}
              onClick={() => {
                setSelected(entry.name);
                if (confirmDelete !== entry.name) setConfirmDelete("");
              }}
              onDoubleClick={() => openEntry(entry)}
            >
              <span className="flex min-w-0 items-center gap-2">
                <Icon className={`size-4 shrink-0 ${entry.dir ? "text-foreground" : "text-muted"}`} strokeWidth={1.7} />
                {renaming === entry.name ? (
                  <input
                    // eslint-disable-next-line jsx-a11y/no-autofocus
                    autoFocus
                    className="files-rename"
                    spellCheck={false}
                    value={renameValue}
                    onBlur={commitRename}
                    onChange={(event) => setRenameValue(event.target.value)}
                    onClick={(event) => event.stopPropagation()}
                    onDoubleClick={(event) => event.stopPropagation()}
                    onFocus={(event) => {
                      const dot = entry.dir ? -1 : event.target.value.lastIndexOf(".");
                      event.target.setSelectionRange(0, dot > 0 ? dot : event.target.value.length);
                    }}
                    onKeyDown={(event) => {
                      event.stopPropagation();
                      if (event.key === "Enter") commitRename();
                      if (event.key === "Escape") setRenaming("");
                    }}
                  />
                ) : (
                  <span className="truncate">{entry.name}</span>
                )}
              </span>
              <span className="text-right font-mono text-[11px] tabular-nums text-muted">
                {entry.dir ? "—" : formatBytes(entry.size)}
              </span>
              <span className="truncate font-mono text-[11px] tabular-nums text-muted">
                {formatTime(entry.modUnix, locale)}
              </span>
              <span className="files-actions">
                {entry.dir ? null : (
                  <>
                    <button
                      aria-label={t("preview.open")}
                      className="term-btn"
                      title={t("preview.open")}
                      type="button"
                      onClick={(event) => {
                        event.stopPropagation();
                        previewEntry(entry);
                      }}
                    >
                      <Eye className="size-3.5" />
                    </button>
                    <button
                      aria-label={t("editor.open")}
                      className="term-btn"
                      title={t("editor.open")}
                      type="button"
                      onClick={(event) => {
                        event.stopPropagation();
                        editEntry(entry);
                      }}
                    >
                      <FileCode2 className="size-3.5" />
                    </button>
                    <button
                      aria-label={t("files.download")}
                      className="term-btn"
                      title={t("files.download")}
                      type="button"
                      onClick={(event) => {
                        event.stopPropagation();
                        downloadEntry(entry);
                      }}
                    >
                      <Download className="size-3.5" />
                    </button>
                  </>
                )}
                <button
                  aria-label={t("files.rename")}
                  className="term-btn"
                  title={t("files.rename")}
                  type="button"
                  onClick={(event) => {
                    event.stopPropagation();
                    startRename(entry);
                  }}
                >
                  <Pencil className="size-3.5" />
                </button>
                <button
                  aria-label={confirmDelete === entry.name ? t("files.confirmDelete") : t("common.delete")}
                  className={`term-btn ${confirmDelete === entry.name ? "files-delete-armed" : ""}`}
                  title={confirmDelete === entry.name ? t("files.confirmDelete") : t("common.delete")}
                  type="button"
                  onClick={(event) => {
                    event.stopPropagation();
                    setSelected(entry.name);
                    remove(entry);
                  }}
                >
                  <Trash2 className="size-3.5" />
                  {confirmDelete === entry.name ? <span>{t("files.confirmDelete")}</span> : null}
                </button>
              </span>
            </div>
          );
        })}
        {listing && entries.length === 0 ? (
          <div className="files-empty">{hiddenCount > 0 ? t("files.onlyHidden", { count: hiddenCount }) : t("files.empty")}</div>
        ) : null}
        {dragOver ? (
          <div className="files-drop-hint">
            <Upload className="size-5" />
            {t("files.dropHint", { path: cwd })}
          </div>
        ) : null}
      </div>

      <div className="files-status">
        <span>
          {t("files.count", { count: entries.length })}
          {hiddenCount > 0 && !showHidden ? ` · ${t("files.hidden", { count: hiddenCount })}` : ""}
        </span>
        {visibleUploads.map((job) => (
          <span key={job.id} className={`files-job ${job.error ? "files-job-error" : ""}`} title={job.error || job.name}>
            <span className="truncate">{job.name}</span>
            {job.error ? (
              <button type="button" onClick={() => setUploads((current) => current.filter((item) => item.id !== job.id))}>
                {t("files.failed")} ×
              </button>
            ) : (
              <span className="files-job-bar">
                <span style={{ width: `${job.total ? Math.round((job.loaded / job.total) * 100) : 100}%` }} />
              </span>
            )}
          </span>
        ))}
      </div>
    </DeskWindow>
  );
}
