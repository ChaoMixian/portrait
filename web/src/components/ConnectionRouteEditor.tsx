import { Label, Input, ListBox, Select, TextField } from "@heroui/react";
import { ArrowLeftRight, Globe } from "lucide-react";
import { type ReactNode, useRef, useState } from "react";
import {
  type ConnectionDraft,
  LOOPBACK,
  DEFAULT_SERVICE_PORT,
  defaultEntryHost,
  draftProblem,
  entryAddrOf,
  entryPortTaken,
  entryScope,
  joinHostPort,
  resolveAddr,
  reverseDraft,
  serviceAddrOf,
  splitHostPort,
  suggestedEntryAddr,
} from "../connections";
import { useI18n } from "../i18n";
import { nodeNameById } from "../lib";
import type { ConnectionMode, MeshTransport, Snapshot } from "../types";
import ModeSwitch from "./ModeSwitch";

export function TransportSelect({ label, value, onChange, inherit = false }: {
  label: string;
  value?: MeshTransport;
  onChange: (value: MeshTransport) => void;
  inherit?: boolean;
}) {
  const { t } = useI18n();
  const options = [
    { value: "auto", label: inherit ? t("inspector.inheritTransport") : t("inspector.autoTransport") },
    { value: "udp", label: "UDP (QUIC)" },
    { value: "tcp", label: "TCP" },
  ] as const;
  return (
    <Select fullWidth value={value ?? "auto"} onChange={(key) => {
      const selected = options.find((option) => option.value === key);
      if (selected) onChange(selected.value);
    }}>
      <Label>{label}</Label>
      <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
      <Select.Popover>
        <ListBox>
          {options.map((option) => (
            <ListBox.Item key={option.value} id={option.value} textValue={option.label}>
              {option.label}
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </Select.Popover>
    </Select>
  );
}

interface ConnectionRouteEditorProps {
  snapshot: Snapshot;
  draft: ConnectionDraft;
  onChange: (draft: ConnectionDraft) => void;
  /** Let the entry address follow the service port until the user edits it. */
  autoEntry?: boolean;
  /** Connection being edited; its own listener is ignored for conflict checks. */
  editingId?: string;
}

function MachinePicker({
  snapshot,
  label,
  value,
  onChange,
}: {
  snapshot: Snapshot;
  label: string;
  value: string;
  onChange: (nodeId: string) => void;
}) {
  return (
    <Select
      fullWidth
      aria-label={label}
      value={value || null}
      onChange={(next) => next !== null && onChange(String(next))}
    >
      <Select.Trigger className="min-h-8 px-2.5 text-[13px] font-semibold">
        <Select.Value />
        <Select.Indicator />
      </Select.Trigger>
      <Select.Popover>
        <ListBox>
          {snapshot.nodes.map((node) => (
            <ListBox.Item id={node.id} key={node.id} textValue={node.name}>
              {node.name}
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </Select.Popover>
    </Select>
  );
}

function AddrField({
  label,
  value,
  placeholder,
  defaultHost,
  invalid,
  onChange,
}: {
  label: string;
  value: string;
  placeholder: string;
  defaultHost: string;
  invalid?: boolean;
  onChange: (value: string) => void;
}) {
  return (
    <TextField fullWidth aria-label={label} isInvalid={invalid} value={value} onChange={onChange}>
      <Input
        className="font-mono text-[13px] font-semibold tabular-nums"
        placeholder={placeholder}
        spellCheck={false}
        onBlur={() => {
          const resolved = resolveAddr(value, defaultHost);
          if (resolved !== value) {
            onChange(resolved);
          }
        }}
      />
    </TextField>
  );
}

function EndCard({
  title,
  hint,
  children,
}: {
  title: string;
  hint: string;
  children: ReactNode;
}) {
  return (
    <div className="route-end flex min-w-0 flex-col gap-2 rounded-[14px] p-2.5">
      <div className="flex items-baseline justify-between gap-2 px-0.5">
        <span className="text-[11px] font-semibold text-foreground">{title}</span>
        <span className="truncate text-[10px] text-muted">{hint}</span>
      </div>
      <div className="grid grid-cols-[minmax(0,0.9fr)_minmax(0,1.1fr)] gap-2 @[380px]:grid-cols-1">{children}</div>
    </div>
  );
}

export default function ConnectionRouteEditor({
  snapshot,
  draft,
  onChange,
  autoEntry = false,
  editingId,
}: ConnectionRouteEditorProps) {
  const { t } = useI18n();
  const entryTouched = useRef(!autoEntry);
  const [turns, setTurns] = useState(0);

  const follow = (next: ConnectionDraft) =>
    entryTouched.current ? next : { ...next, toAddr: suggestedEntryAddr(snapshot, next) };

  const setMode = (mode: ConnectionMode) => {
    const next = { ...draft, mode };
    if (entryTouched.current) {
      onChange(next);
      return;
    }
    onChange({ ...next, toAddr: suggestedEntryAddr(snapshot, { ...next, toAddr: "" }) });
  };

  const reverse = () => {
    entryTouched.current = true;
    setTurns((value) => value + 1);
    onChange(reverseDraft(draft));
  };

  const fromName = nodeNameById(snapshot, draft.fromNodeId);
  const toName = nodeNameById(snapshot, draft.toNodeId);
  const proxy = draft.mode === "proxy";
  const serviceAddr = serviceAddrOf(draft);
  const entryAddr = entryAddrOf(draft);
  const entry = splitHostPort(entryAddr);
  const taken = entryPortTaken(snapshot, draft, editingId);
  const problem = draftProblem(draft);
  const scope = entryScope(draft);

  return (
    <div className="@container flex flex-col gap-3">
      <ModeSwitch value={draft.mode} onChange={setMode} />

      <div className="grid grid-cols-1 items-stretch gap-1 @[380px]:grid-cols-[minmax(0,1fr)_34px_minmax(0,1fr)] @[380px]:gap-0">
        <EndCard
          hint={proxy ? t("connection.fromHintProxy") : t("connection.fromHint")}
          title={t("connection.from")}
        >
          <MachinePicker
            label={t("connection.from")}
            snapshot={snapshot}
            value={draft.fromNodeId}
            onChange={(fromNodeId) => onChange(follow({ ...draft, fromNodeId }))}
          />
          {proxy ? (
            <div className="flex h-10 items-center gap-1.5 rounded-[12px] bg-[var(--field-background)] px-3 text-[13px] font-medium text-muted">
              <Globe className="size-3.5" strokeWidth={1.8} />
              {t("connection.internet")}
            </div>
          ) : (
            <AddrField
              defaultHost={LOOPBACK}
              invalid={Boolean(draft.fromAddr.trim()) && !splitHostPort(serviceAddr)}
              label={t("connection.serviceAddr")}
              placeholder={joinHostPort(LOOPBACK, DEFAULT_SERVICE_PORT)}
              value={draft.fromAddr}
              onChange={(fromAddr) => onChange(follow({ ...draft, fromAddr }))}
            />
          )}
        </EndCard>

        <div className="flex items-center justify-center gap-2 @[380px]:flex-col @[380px]:gap-1.5">
          <svg aria-hidden className="route-flow rotate-90 @[380px]:rotate-0" height="10" viewBox="0 0 30 10" width="30">
            <line x1="1" x2="24" y1="5" y2="5" />
            <path d="M23 1.5 L28 5 L23 8.5" />
          </svg>
          <button
            aria-label={t("connection.reverse")}
            className="route-swap"
            title={t("connection.reverse")}
            type="button"
            onClick={reverse}
          >
            <ArrowLeftRight
              className="size-3.5"
              strokeWidth={2}
              style={{ transform: `rotate(${turns * 180}deg)` }}
            />
          </button>
        </div>

        <EndCard
          hint={proxy ? t("connection.toHintProxy") : t("connection.toHint")}
          title={t("connection.to")}
        >
          <MachinePicker
            label={t("connection.to")}
            snapshot={snapshot}
            value={draft.toNodeId}
            onChange={(toNodeId) => onChange(follow({ ...draft, toNodeId }))}
          />
          <AddrField
            defaultHost={defaultEntryHost(draft.mode)}
            invalid={taken || (Boolean(draft.toAddr.trim()) && !entry)}
            label={t("connection.entryAddr")}
            placeholder={joinHostPort(defaultEntryHost(draft.mode), proxy ? 10808 : 8082)}
            value={draft.toAddr}
            onChange={(toAddr) => {
              entryTouched.current = true;
              onChange({ ...draft, toAddr });
            }}
          />
        </EndCard>
      </div>

      {draft.fromNodeId !== draft.toNodeId && (
        <TransportSelect
          inherit
          label={t("inspector.connectionTransport")}
          value={draft.meshTransport}
          onChange={(meshTransport) => onChange({ ...draft, meshTransport })}
        />
      )}

      <p className="text-center text-xs leading-relaxed text-muted">
        {proxy
          ? t("connection.summaryProxy", { from: fromName, to: toName, entry: entryAddr || "—" })
          : t("connection.summaryForward", {
              from: fromName,
              to: toName,
              port: entry?.port ?? "—",
              service: serviceAddr || "—",
            })}
        {entry ? (
          <span className="block text-[11px] opacity-80">
            {scope === "local"
              ? t("connection.scopeLocal", { node: toName })
              : scope === "all"
                ? t("connection.scopeAll", { node: toName })
                : t("connection.scopeHost", { host: entry.host })}
          </span>
        ) : null}
      </p>

      {taken || problem ? (
        <p className="text-center text-xs font-medium text-[color:var(--fault)]">
          {problem ? t(problem) : t("connection.portTaken", { node: toName, port: entry?.port ?? "" })}
        </p>
      ) : null}
    </div>
  );
}
