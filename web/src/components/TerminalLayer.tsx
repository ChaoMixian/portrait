import { FolderOpen, Monitor, SquareTerminal } from "lucide-react";
import { nodeNameById } from "../lib";
import { useTerminals } from "../terminals";
import type { Snapshot } from "../types";
import FilesWindow from "./FilesWindow";
import ScreenWindow from "./ScreenWindow";
import TerminalWindow from "./TerminalWindow";

export default function TerminalLayer({ snapshot }: { snapshot: Snapshot }) {
  const { windows, focus } = useTerminals();
  const minimized = windows.filter((item) => item.minimized);
  return (
    <>
      {windows.map((item) =>
        item.kind === "files" ? (
          <FilesWindow key={item.id} snapshot={snapshot} state={item} />
        ) : item.kind === "screen" ? (
          <ScreenWindow key={item.id} snapshot={snapshot} state={item} />
        ) : (
          <TerminalWindow key={item.id} snapshot={snapshot} state={item} />
        ),
      )}
      {minimized.length > 0 ? (
        <div className="term-dock">
          {minimized.map((item) => (
            <button key={item.id} className="term-dock-item" type="button" onClick={() => focus(item.id)}>
              {item.kind === "files" ? (
                <FolderOpen className="size-3.5" />
              ) : item.kind === "screen" ? (
                <Monitor className="size-3.5" />
              ) : (
                <SquareTerminal className="size-3.5" />
              )}
              {nodeNameById(snapshot, item.nodeId)}
            </button>
          ))}
        </div>
      ) : null}
    </>
  );
}
