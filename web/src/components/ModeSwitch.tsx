import { ArrowRightLeft, Globe } from "lucide-react";
import type { ConnectionMode } from "../connections";
import { useI18n } from "../i18n";

export default function ModeSwitch({
  value,
  onChange,
}: {
  value: ConnectionMode;
  onChange: (mode: ConnectionMode) => void;
}) {
  const { t } = useI18n();
  const options: Array<{ mode: ConnectionMode; label: string; hint: string; icon: typeof Globe }> = [
    {
      mode: "forward",
      label: t("connection.forward"),
      hint: t("connection.forwardHint"),
      icon: ArrowRightLeft,
    },
    { mode: "proxy", label: t("connection.proxy"), hint: t("connection.proxyModeHint"), icon: Globe },
  ];
  return (
    <div className="grid grid-cols-2 gap-1 rounded-[12px] bg-surface-secondary p-1" role="radiogroup">
      {options.map(({ mode, label, hint, icon: Icon }) => {
        const active = value === mode;
        return (
          <button
            key={mode}
            aria-checked={active}
            className={`flex cursor-pointer items-start gap-2 rounded-[9px] px-2.5 py-2 text-left transition-colors ${
              active ? "bg-surface text-foreground shadow-sm" : "text-muted hover:text-foreground"
            }`}
            role="radio"
            type="button"
            onClick={() => onChange(mode)}
          >
            <Icon className="mt-0.5 size-3.5 shrink-0" strokeWidth={1.8} />
            <span className="min-w-0">
              <span className="block text-xs font-semibold">{label}</span>
              <span className="block text-[10px] leading-snug text-muted">{hint}</span>
            </span>
          </button>
        );
      })}
    </div>
  );
}
