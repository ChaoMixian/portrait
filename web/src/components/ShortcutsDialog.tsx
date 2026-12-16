import { Modal } from "@heroui/react";
import { Keyboard } from "lucide-react";
import { inNativeShell } from "../desktopShell";
import { useI18n, type TranslationKey } from "../i18n";
import { SHORTCUTS, bindingFor, formatShortcut, type ShortcutGroup } from "../shortcuts";

const GROUPS: Array<{ id: ShortcutGroup; label: TranslationKey }> = [
  { id: "navigation", label: "shortcuts.groupNavigation" },
  { id: "actions", label: "shortcuts.groupActions" },
  { id: "window", label: "shortcuts.groupWindow" },
];

export function Keys({ binding, className = "" }: { binding: string; className?: string }) {
  return (
    <span className={`kbd-group ${className}`}>
      {formatShortcut(binding).map((key, index) => (
        <kbd key={`${key}-${index}`} className="kbd">
          {key}
        </kbd>
      ))}
    </span>
  );
}

export default function ShortcutsDialog({
  isOpen,
  onOpenChange,
  quickShortcut,
}: {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  quickShortcut?: string;
}) {
  const { t } = useI18n();
  return (
    <Modal.Backdrop isOpen={isOpen} onOpenChange={onOpenChange}>
      <Modal.Container placement="center" size="md">
        <Modal.Dialog>
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Icon>
              <Keyboard className="size-5" />
            </Modal.Icon>
            <Modal.Heading>{t("shortcuts.title")}</Modal.Heading>
          </Modal.Header>
          <Modal.Body className="flex flex-col gap-5">
            {GROUPS.map((group) => (
              <section key={group.id}>
                <h3 className="shortcuts-group-title">{t(group.label)}</h3>
                <ul className="shortcuts-list">
                  {SHORTCUTS.filter((def) => def.group === group.id && !def.alias && bindingFor(def)).map((def) => (
                    <li key={def.id}>
                      <span>{t(def.label)}</span>
                      <Keys binding={bindingFor(def)} />
                    </li>
                  ))}
                  {group.id === "window" && inNativeShell && quickShortcut ? (
                    <li>
                      <span>
                        {t("shortcuts.quick")}
                        <span className="shortcuts-badge">{t("shortcuts.global")}</span>
                      </span>
                      <Keys binding={quickShortcut} />
                    </li>
                  ) : null}
                </ul>
              </section>
            ))}
            {inNativeShell ? null : <p className="text-[11px] leading-relaxed text-muted">{t("shortcuts.webHint")}</p>}
          </Modal.Body>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}
