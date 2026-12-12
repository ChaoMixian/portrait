import { Button, Chip, Modal, Switch } from "@heroui/react";
import { Check, CheckCircle2, Compass, Copy, Network, Plus, ShieldAlert, Terminal } from "lucide-react";
import { useState } from "react";
import { useI18n } from "../i18n";
import { DEFAULT_MESH_CIDR, type NavPage, type Snapshot, type TUNState } from "../types";

interface OnboardingModalProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  snapshot: Snapshot;
  tun: TUNState | null;
  tunPending: boolean;
  onToggleTUN: (enabled: boolean) => Promise<void>;
  onOpenJoin: () => void;
  onNavigate: (page: NavPage) => void;
  onDismissForever: () => void;
}

export default function OnboardingModal({
  isOpen,
  onOpenChange,
  snapshot,
  tun,
  tunPending,
  onToggleTUN,
  onOpenJoin,
  onNavigate,
  onDismissForever,
}: OnboardingModalProps) {
  const { t } = useI18n();
  const [copiedCmd, setCopiedCmd] = useState(false);

  const selfNode = snapshot.nodes.find((node) => node.id === snapshot.selfId);
  const hasPeers = snapshot.nodes.length >= 2;
  const tunActive = Boolean(tun?.active);
  const meshCidr = tun?.meshCidr || snapshot.config.meshCidr || DEFAULT_MESH_CIDR;

  const copyCommand = async () => {
    if (!tun?.elevationCmd) {
      return;
    }
    try {
      await navigator.clipboard.writeText(tun.elevationCmd);
      setCopiedCmd(true);
      window.setTimeout(() => setCopiedCmd(false), 1600);
    } catch {
      // ignore clipboard errors
    }
  };

  return (
    <Modal.Backdrop isOpen={isOpen} onOpenChange={onOpenChange}>
      <Modal.Container placement="auto" size="lg">
        <Modal.Dialog>
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Icon>
              <Compass className="size-5" />
            </Modal.Icon>
            <Modal.Heading>{t("guide.title")}</Modal.Heading>
          </Modal.Header>
          <Modal.Body className="flex flex-col gap-3.5">
            <p className="text-xs leading-relaxed text-muted">{t("guide.subtitle")}</p>

            <div className="flex flex-col gap-2.5">
              <div className="flex items-start gap-3 rounded-[12px] bg-surface-secondary px-4 py-3">
                <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-success" />
                <div className="min-w-0 flex-1">
                  <div className="text-sm font-medium text-foreground">{t("guide.stepNodeTitle")}</div>
                  <p className="mt-0.5 text-xs leading-relaxed text-muted">
                    {t("guide.stepNodeDesc", {
                      name: selfNode?.name || snapshot.selfId || "local",
                      network: snapshot.config.networkName,
                      ip: selfNode?.meshIp || "—",
                    })}
                  </p>
                </div>
              </div>

              <div className="flex items-start gap-3 rounded-[12px] bg-surface-secondary px-4 py-3">
                {hasPeers ? (
                  <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-success" />
                ) : (
                  <Plus className="mt-0.5 size-4 shrink-0 text-accent" />
                )}
                <div className="min-w-0 flex-1">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-sm font-medium text-foreground">{t("guide.stepJoinTitle")}</span>
                    <Button
                      size="sm"
                      variant={hasPeers ? "ghost" : "primary"}
                      onPress={() => {
                        onOpenChange(false);
                        onOpenJoin();
                      }}
                    >
                      <Plus className="size-3.5" />
                      {t("guide.stepJoinAction")}
                    </Button>
                  </div>
                  <p className="mt-0.5 text-xs leading-relaxed text-muted">
                    {hasPeers
                      ? t("guide.stepJoinDone", { count: snapshot.nodes.length })
                      : t("guide.stepJoinTodo")}
                  </p>
                </div>
              </div>

              <div className="flex items-start gap-3 rounded-[12px] bg-surface-secondary px-4 py-3">
                {tunActive ? (
                  <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-success" />
                ) : tun?.needsPrivilege ? (
                  <ShieldAlert className="mt-0.5 size-4 shrink-0 text-warning" />
                ) : (
                  <Network className="mt-0.5 size-4 shrink-0 text-accent" />
                )}
                <div className="min-w-0 flex-1">
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <span className="text-sm font-medium text-foreground">{t("guide.stepTunTitle")}</span>
                      {tunActive && tun?.device ? (
                        <Chip color="success" size="sm" variant="soft">
                          {tun.device}
                        </Chip>
                      ) : tun?.needsPrivilege ? (
                        <Chip color="warning" size="sm" variant="soft">
                          {t("settings.tunNeedsPrivilege")}
                        </Chip>
                      ) : null}
                    </div>
                    {tun ? (
                      <Switch
                        aria-label={t("settings.tunTitle")}
                        isDisabled={tunPending}
                        isSelected={tun.enabled}
                        size="sm"
                        onChange={(next) => void onToggleTUN(next)}
                      >
                        <Switch.Control>
                          <Switch.Thumb />
                        </Switch.Control>
                      </Switch>
                    ) : null}
                  </div>
                  <p className="mt-0.5 text-xs leading-relaxed text-muted">
                    {tunActive
                      ? t("guide.stepTunDone", {
                          device: tun?.device || "tun",
                          ip: selfNode?.meshIp || "",
                          cidr: meshCidr,
                        })
                      : tun?.needsPrivilege
                        ? tun.elevationHint || t("guide.stepTunNeedPriv")
                        : t("guide.stepTunTodo")}
                  </p>
                  {tun?.needsPrivilege && tun.elevationCmd ? (
                    <div className="mt-2 flex items-center gap-2 rounded-[10px] bg-background/80 px-3 py-2">
                      <code className="min-w-0 flex-1 truncate font-mono text-[11px] text-foreground">
                        {tun.elevationCmd}
                      </code>
                      <Button size="sm" variant="secondary" onPress={() => void copyCommand()}>
                        {copiedCmd ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
                        {copiedCmd ? t("settings.tunCopied") : t("settings.tunCopyCmd")}
                      </Button>
                    </div>
                  ) : null}
                </div>
              </div>

              <div className="flex items-start gap-3 rounded-[12px] bg-surface-secondary px-4 py-3">
                <Terminal className="mt-0.5 size-4 shrink-0 text-muted" />
                <div className="min-w-0 flex-1">
                  <div className="text-sm font-medium text-foreground">{t("guide.stepWorkTitle")}</div>
                  <p className="mt-0.5 text-xs leading-relaxed text-muted">{t("guide.stepWorkDesc")}</p>
                  <div className="mt-2 flex flex-wrap gap-2">
                    <Button
                      size="sm"
                      variant="secondary"
                      onPress={() => {
                        onOpenChange(false);
                        onNavigate("topology");
                      }}
                    >
                      {t("guide.stepWorkGoTopology")}
                    </Button>
                    <Button
                      size="sm"
                      variant="secondary"
                      onPress={() => {
                        onOpenChange(false);
                        onNavigate("workspace");
                      }}
                    >
                      {t("guide.stepWorkGoWorkspace")}
                    </Button>
                  </div>
                </div>
              </div>
            </div>
          </Modal.Body>
          <Modal.Footer className="flex items-center justify-between gap-2">
            <Button
              size="sm"
              variant="ghost"
              onPress={() => {
                onDismissForever();
                onOpenChange(false);
              }}
            >
              {t("guide.dontShowAgain")}
            </Button>
            <Button
              size="sm"
              variant="primary"
              onPress={() => {
                onDismissForever();
                onOpenChange(false);
              }}
            >
              {t("guide.finish")}
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}
