import { Check, Copy } from "lucide-react";
import { useEffect, useRef, useState, type MouseEvent as ReactMouseEvent } from "react";
import { useI18n } from "../i18n";

/**
 * Copies text to the clipboard, falling back to a selection copy where the
 * async Clipboard API is unavailable (older WebKit, plain http origins).
 */
export async function copyToClipboard(value: string): Promise<boolean> {
  if (!value) return false;
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(value);
      return true;
    }
  } catch {
    // Fall through to the selection-based copy.
  }
  const area = document.createElement("textarea");
  area.value = value;
  area.setAttribute("readonly", "");
  area.style.position = "fixed";
  area.style.opacity = "0";
  document.body.appendChild(area);
  area.select();
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } catch {
    ok = false;
  }
  area.remove();
  return ok;
}

/** Inline value that copies itself on click and confirms with a check. */
export default function CopyText({
  value,
  display,
  mono = false,
  className = "",
  label,
  iconPosition = "end",
}: {
  value: string;
  /** Text to show when it differs from the copied value. */
  display?: string;
  mono?: boolean;
  className?: string;
  label?: string;
  /** Put the copy icon before the value for right-aligned rows. */
  iconPosition?: "start" | "end";
}) {
  const { t } = useI18n();
  const [copied, setCopied] = useState(false);
  const timer = useRef(0);

  useEffect(() => () => window.clearTimeout(timer.current), []);

  const copy = async (event: ReactMouseEvent<HTMLButtonElement>) => {
    event.preventDefault();
    event.stopPropagation();
    if (!value || value === "—") return;
    const ok = await copyToClipboard(value);
    if (!ok) return;
    setCopied(true);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setCopied(false), 1400);
  };

  const title = copied ? t("common.copied") : t("common.copy");
  const icon = (
    <span aria-hidden className="copy-text-icon">
      {copied ? <Check className="size-3" /> : <Copy className="size-3" />}
    </span>
  );
  return (
    <button
      aria-label={`${label ? `${label} ` : ""}${title}: ${value}`}
      className={`copy-text nodrag ${mono ? "copy-text-mono" : ""} ${className}`}
      data-copied={copied}
      title={label ? `${label} · ${title}` : title}
      type="button"
      onClick={copy}
      onDoubleClick={(event) => event.stopPropagation()}
      onPointerDown={(event) => event.stopPropagation()}
    >
      {iconPosition === "start" ? icon : null}
      <span className="min-w-0 truncate">{display ?? value}</span>
      {iconPosition === "end" ? icon : null}
    </button>
  );
}
