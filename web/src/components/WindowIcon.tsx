import { AppWindow, Eye, FileCode2, FolderOpen, Monitor, SquareTerminal } from "lucide-react";
import { useState } from "react";
import type { TerminalWindowState } from "../terminals";

/** The icon of a desktop window: the real app icon for projected windows, the kind's glyph otherwise. */
export default function WindowIcon({
  item,
  className = "size-3.5",
}: {
  item: Pick<TerminalWindowState, "kind" | "windowId" | "windowIcon">;
  className?: string;
}) {
  const [failed, setFailed] = useState(false);
  if (item.kind === "screen" && item.windowIcon && !failed) {
    return (
      <img
        alt=""
        className={`${className} shrink-0 object-contain`}
        decoding="async"
        draggable={false}
        src={item.windowIcon}
        onError={() => setFailed(true)}
      />
    );
  }
  switch (item.kind) {
    case "files":
      return <FolderOpen className={className} />;
    case "editor":
      return <FileCode2 className={className} />;
    case "preview":
      return <Eye className={className} />;
    case "screen":
      return item.windowId ? <AppWindow className={className} /> : <Monitor className={className} />;
    default:
      return <SquareTerminal className={className} />;
  }
}
