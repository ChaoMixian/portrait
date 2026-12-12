import { useMemo, useState } from "react";
import { useI18n } from "../i18n";
import { meshPathLabel, nodeNameById, pairLatency, type PairLatency } from "../lib";
import type { Node, Snapshot } from "../types";

type Tier = "good" | "fair" | "slow" | "none";

function tierOf(cell: PairLatency): Tier {
  if (!cell.rttMs) {
    return "none";
  }
  if (cell.rttMs <= 50) {
    return "good";
  }
  return cell.rttMs <= 150 ? "fair" : "slow";
}

export default function LatencyMatrix({
  snapshot,
  nodes,
  onSelectNode,
}: {
  snapshot: Snapshot;
  nodes: Node[];
  onSelectNode: (nodeId: string) => void;
}) {
  const { t } = useI18n();
  const [hover, setHover] = useState<{ row: string; col: string } | null>(null);

  const ordered = useMemo(
    () =>
      [...nodes].sort((left, right) => {
        if (left.id === snapshot.selfId) return -1;
        if (right.id === snapshot.selfId) return 1;
        return left.name.localeCompare(right.name);
      }),
    [nodes, snapshot.selfId],
  );

  const matrix = useMemo(() => {
    const out = new Map<string, PairLatency>();
    for (const row of ordered) {
      for (const col of ordered) {
        if (row.id !== col.id) {
          out.set(`${row.id}|${col.id}`, pairLatency(snapshot, row.id, col.id));
        }
      }
    }
    return out;
  }, [ordered, snapshot]);

  if (ordered.length < 2) {
    return <p className="px-1 py-10 text-center text-sm text-muted">{t("machines.latencyNeedTwo")}</p>;
  }

  const online = (id: string) => Boolean(snapshot.telemetry?.[id]?.online) || id === snapshot.selfId;
  const header = (node: Node, axis: "row" | "col") => {
    const active = axis === "row" ? hover?.row === node.id : hover?.col === node.id;
    return (
      <button
        className={`latency-head ${active ? "latency-head-active" : ""} ${online(node.id) ? "" : "opacity-45"}`}
        title={node.name}
        type="button"
        onClick={() => onSelectNode(node.id)}
      >
        <span className="truncate">{node.name}</span>
        {node.id === snapshot.selfId ? (
          <span className="latency-self" title={t("machines.selfPath")} />
        ) : null}
      </button>
    );
  };

  return (
    <div className="flex flex-col gap-3">
      <div className="overflow-x-auto rounded-[16px] bg-surface p-3">
        <table className="latency-table" onMouseLeave={() => setHover(null)}>
          <thead>
            <tr>
              <th className="latency-corner">
                <span>{t("machines.latencyFrom")}</span>
                <span>{t("machines.latencyTo")}</span>
              </th>
              {ordered.map((node) => (
                <th key={node.id} scope="col">
                  {header(node, "col")}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {ordered.map((row) => (
              <tr key={row.id}>
                <th scope="row">{header(row, "row")}</th>
                {ordered.map((col) => {
                  if (row.id === col.id) {
                    return (
                      <td key={col.id}>
                        <div className="latency-cell latency-cell-self" />
                      </td>
                    );
                  }
                  const cell = matrix.get(`${row.id}|${col.id}`) ?? {};
                  const tier = tierOf(cell);
                  const relayed = cell.mode === "relayed";
                  const lit = hover && (hover.row === row.id || hover.col === col.id);
                  const focused = hover?.row === row.id && hover.col === col.id;
                  const via = cell.relayNodeId
                    ? ` · ${t("common.via", { name: nodeNameById(snapshot, cell.relayNodeId) })}`
                    : "";
                  const rtt = cell.rttMs ? `${Math.round(cell.rttMs)} ms` : "—";
                  return (
                    <td key={col.id} onMouseEnter={() => setHover({ row: row.id, col: col.id })}>
                      <div
                        className={`latency-cell latency-${tier} ${relayed ? "latency-relayed" : ""} ${
                          lit ? "latency-lit" : ""
                        } ${focused ? "latency-focus" : ""}`}
                        title={`${row.name} → ${col.name} · ${meshPathLabel(cell.mode, t)}${via} · ${rtt}${
                          cell.mirrored ? ` (${t("machines.latencyMirrored")})` : ""
                        }`}
                      >
                        <span className="font-mono tabular-nums">
                          {cell.rttMs ? `${relayed ? "~" : ""}${Math.round(cell.rttMs)}` : "—"}
                        </span>
                        {cell.rttMs ? <span className="latency-unit">ms</span> : null}
                      </div>
                    </td>
                  );
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 px-1 text-[11px] text-muted">
        <span className="latency-key latency-good">≤ 50 ms</span>
        <span className="latency-key latency-fair">≤ 150 ms</span>
        <span className="latency-key latency-slow">&gt; 150 ms</span>
        <span className="latency-key latency-none latency-relayed">~ {t("common.relayed")}</span>
        <span className="ml-auto">{t("machines.latencyHint")}</span>
      </div>
    </div>
  );
}
