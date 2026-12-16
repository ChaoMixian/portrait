import { Alert, Button, Input, Label, Modal, Tabs, TextArea, TextField } from "@heroui/react";
import { Check, Copy, Plus, RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import { api, errorMessage } from "../api";
import { useI18n } from "../i18n";
import { copyToClipboard } from "./CopyText";
import type { NetworkTokenResponse, Snapshot } from "../types";

interface JoinNodeModalProps {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  snapshot: Snapshot;
}

export default function JoinNodeModal({ isOpen, onOpenChange, snapshot }: JoinNodeModalProps) {
  const { t } = useI18n();
  const [mode, setMode] = useState<"standard" | "nat">("standard");
  const [advertise, setAdvertise] = useState("");
  const [invite, setInvite] = useState<NetworkTokenResponse | null>(null);
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  const [copied, setCopied] = useState(false);
  const [reloadKey, setReloadKey] = useState(0);

  useEffect(() => {
    if (!isOpen) {
      setCopied(false);
      setError("");
      return;
    }
    let active = true;
    setPending(true);
    setError("");
    api
      .networkToken(advertise.trim())
      .then((value) => {
        if (active) {
          setInvite(value);
        }
      })
      .catch((err: unknown) => {
        if (active) {
          setError(errorMessage(err));
        }
      })
      .finally(() => {
        if (active) {
          setPending(false);
        }
      });
    return () => {
      active = false;
    };
  }, [isOpen, reloadKey]);

  const command = invite
    ? mode === "nat"
      ? `${invite.joinCommand} --nat`
      : invite.joinCommand
    : "";

  const copy = async () => {
    if (!command) {
      return;
    }
    try {
      if (!(await copyToClipboard(command))) return;
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  return (
    <Modal.Backdrop isOpen={isOpen} onOpenChange={onOpenChange}>
      <Modal.Container placement="auto" size="md">
        <Modal.Dialog>
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Icon>
              <Plus className="size-5" />
            </Modal.Icon>
            <Modal.Heading>{t("join.title")}</Modal.Heading>
          </Modal.Header>
          <Modal.Body className="flex flex-col gap-4">
            <div className="flex items-end justify-between gap-3">
              <div className="min-w-0">
                <div className="text-xs text-muted">{t("join.network")}</div>
                <div className="truncate text-sm font-medium text-foreground">
                  {snapshot.config.networkName}
                </div>
              </div>
              <span className="shrink-0 text-xs text-muted">
                {t("join.memberCount", { count: snapshot.nodes.length })}
              </span>
            </div>

            <Tabs
              selectedKey={mode}
              variant="secondary"
              onSelectionChange={(key) => setMode(String(key) === "nat" ? "nat" : "standard")}
            >
              <Tabs.ListContainer>
                <Tabs.List className="whitespace-nowrap" aria-label={t("join.title")}>
                  <Tabs.Tab id="standard">
                    {t("join.modeStandard")}
                    <Tabs.Indicator />
                  </Tabs.Tab>
                  <Tabs.Tab id="nat">
                    {t("join.modeNat")}
                    <Tabs.Indicator />
                  </Tabs.Tab>
                </Tabs.List>
              </Tabs.ListContainer>
            </Tabs>

            <div className="flex items-end gap-2">
              <TextField fullWidth value={advertise} onChange={setAdvertise}>
                <Label>{t("join.advertise")}</Label>
                <Input
                  placeholder={t("join.advertisePlaceholder")}
                  onKeyDown={(event) => {
                    if (event.key === "Enter") {
                      event.preventDefault();
                      setReloadKey((value) => value + 1);
                    }
                  }}
                />
              </TextField>
              <Button
                isIconOnly
                aria-label={t("join.regenerate")}
                isPending={pending}
                variant="secondary"
                onPress={() => setReloadKey((value) => value + 1)}
              >
                <RefreshCw className="size-4" />
              </Button>
            </div>

            {error ? (
              <Alert status="danger">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>{error}</Alert.Title>
                </Alert.Content>
              </Alert>
            ) : null}

            <TextField fullWidth isReadOnly value={command}>
              <Label>{t("join.command")}</Label>
              <TextArea
                className="font-mono text-xs"
                placeholder={pending ? t("common.loading") : ""}
                rows={5}
              />
            </TextField>

            <p className="text-xs leading-relaxed text-muted">{t("join.hint")}</p>

            {invite?.seeds?.length ? (
              <div className="flex flex-wrap items-center gap-1.5 text-xs">
                <span className="text-muted">{t("join.seeds")}:</span>
                {invite.seeds.map((seed) => (
                  <span key={seed} className="rounded bg-surface-secondary px-1.5 py-0.5 font-mono text-foreground/85">
                    {seed}
                  </span>
                ))}
              </div>
            ) : null}
          </Modal.Body>
          <Modal.Footer>
            <Button slot="close" variant="secondary">
              {t("common.close")}
            </Button>
            <Button isDisabled={!command} variant="primary" onPress={() => void copy()}>
              {copied ? <Check className="size-4" /> : <Copy className="size-4" />}
              {copied ? t("common.copied") : t("common.copy")}
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}
