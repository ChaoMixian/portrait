export type NativeFileKind = "text" | "image" | "pdf" | "audio" | "video" | "binary";

const IMAGE_EXTS = new Set([
  "png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "ico", "avif",
]);

const AUDIO_EXTS = new Set([
  "mp3", "wav", "ogg", "m4a", "flac", "aac", "opus",
]);

const VIDEO_EXTS = new Set([
  "mp4", "webm", "mov", "m4v", "ogv",
]);

const TEXT_EXTS = new Set([
  "txt", "md", "markdown", "json", "jsonc", "yaml", "yml", "toml", "ini", "cfg", "conf", "env",
  "xml", "html", "htm", "css", "scss", "less", "js", "jsx", "ts", "tsx", "mjs", "cjs",
  "go", "rs", "py", "rb", "php", "java", "kt", "kts", "swift", "c", "h", "cc", "cpp", "hpp",
  "cs", "sh", "bash", "zsh", "fish", "ps1", "bat", "cmd", "sql", "graphql", "proto",
  "dockerfile", "makefile", "cmake", "gradle", "lua", "r", "scala", "dart", "zig", "vue", "svelte",
  "log", "csv", "tsv", "gitignore", "gitattributes", "editorconfig", "npmrc", "lock", "sum", "mod",
]);

const TEXT_NAMES = new Set([
  "makefile", "dockerfile", "license", "readme", "changelog", "authors", "procfile",
  "gemfile", "rakefile", "vagrantfile", "justfile", "cmakelists.txt",
  ".gitignore", ".env", ".zshrc", ".bashrc", ".bash_profile", ".profile", ".vimrc",
]);

export function fileExtension(name: string): string {
  const base = name.split(/[\\/]/).pop() || name;
  const dot = base.lastIndexOf(".");
  if (dot <= 0) return "";
  return base.slice(dot + 1).toLowerCase();
}

export function classifyFile(name: string): NativeFileKind {
  const base = (name.split(/[\\/]/).pop() || name).toLowerCase();
  if (TEXT_NAMES.has(base)) return "text";
  const ext = fileExtension(base);
  if (ext === "pdf") return "pdf";
  if (IMAGE_EXTS.has(ext)) return "image";
  if (AUDIO_EXTS.has(ext)) return "audio";
  if (VIDEO_EXTS.has(ext)) return "video";
  if (TEXT_EXTS.has(ext)) return "text";
  return "binary";
}

export function languageLabel(name: string): string {
  const ext = fileExtension(name);
  if (!ext) return "TEXT";
  return ext.toUpperCase();
}

/** Deterministic subtle accent hue for each device badge on the fusion desktop. */
export function deviceAccentColor(nodeId: string): string {
  const palette = [
    "#10b981", // emerald
    "#3b82f6", // blue
    "#8b5cf6", // violet
    "#f59e0b", // amber
    "#ec4899", // pink
    "#06b6d4", // cyan
    "#f97316", // orange
  ];
  let hash = 0;
  for (let i = 0; i < nodeId.length; i += 1) {
    hash = (hash * 31 + nodeId.charCodeAt(i)) | 0;
  }
  return palette[Math.abs(hash) % palette.length];
}
