import {
  Alert,
  Button,
  Input,
  Label,
  ListBox,
  Modal,
  Select,
  TextField,
} from "@heroui/react";
import { ArrowRight } from "lucide-react";
import { useEffect, useState } from "react";
import { errorMessage } from "../api";
import { type ConnectionDraft, type ConnectionMode, nextFreeListenPort } from "../connections";
import { useI18n } from "../i18n";
import type { Snapshot } from "../types";
import ModeSwitch from "./ModeSwitch";

interface CreateWireModalProps {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  snapshot: Snapshot;
  onCreateConnection: (sourceNodeId: string, targetNodeId: string, draft: ConnectionDraft) => Promise<void>;
  seed?: { sourceNodeId: string; targetNodeId: string } | null;
}

function defaultListenAddr(snapshot: Snapshot, nodeId: string | undefined, mode: ConnectionMode): string {
  if (!nodeId) {
    return "";
  }
  return `127.0.0.1:${nextFreeListenPort(snapshot, nodeId, mode === "proxy" ? 10808 : 8080)}`;
}

export default function CreateWireModal({
  isOpen,
  onOpenChange,
  snapshot,
  onCreateConnection,
  seed,
}: CreateWireModalProps) {
  const { t } = useI18n();
  const [mode, setMode] = useState<ConnectionMode>("forward");
  const [sourceNodeId, setSourceNodeId] = useState("");
  const [targetNodeId, setTargetNodeId] = useState("");
  const [sourceListenAddr, setSourceListenAddr] = useState("");
  const [targetAddr, setTargetAddr] = useState("127.0.0.1:8080");
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);

  useEffect(() => {
    if (!isOpen) {
      setError("");
      setPending(false);
      return;
    }
    const source =
      snapshot.nodes.find((node) => node.id === seed?.sourceNodeId) ??
      snapshot.nodes.find((node) => node.id === snapshot.selfId) ??
      snapshot.nodes[0];
    const target =
      snapshot.nodes.find((node) => node.id === seed?.targetNodeId && node.id !== source?.id) ??
      snapshot.nodes.find((node) => node.id !== source?.id);
    setMode("forward");
    setSourceNodeId(source?.id ?? "");
    setTargetNodeId(target?.id ?? "");
    setSourceListenAddr(defaultListenAddr(snapshot, source?.id, "forward"));
    setTargetAddr("127.0.0.1:8080");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isOpen]);

  const submit = async () => {
    if (!sourceNodeId || !targetNodeId || sourceNodeId === targetNodeId || pending) {
      return;
    }
    setPending(true);
    setError("");
    try {
      await onCreateConnection(sourceNodeId, targetNodeId, {
        mode,
        listenAddr: sourceListenAddr.trim(),
        targetAddr: targetAddr.trim(),
      });
      onOpenChange(false);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setPending(false);
    }
  };

  return (
    <Modal.Backdrop isOpen={isOpen} onOpenChange={onOpenChange}>
      <Modal.Container placement="auto" size="md">
        <Modal.Dialog>
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Icon>
              <ArrowRight className="size-5" />
            </Modal.Icon>
            <Modal.Heading>{t("routes.newWire")}</Modal.Heading>
          </Modal.Header>
          <Modal.Body className="flex flex-col gap-4">
            <ModeSwitch
              value={mode}
              onChange={(next) => {
                setMode(next);
                setSourceListenAddr(defaultListenAddr(snapshot, sourceNodeId, next));
              }}
            />

            <Select
              fullWidth
              value={sourceNodeId || null}
              onChange={(value) => {
                const nextId = value ? String(value) : "";
                setSourceNodeId(nextId);
                setSourceListenAddr(defaultListenAddr(snapshot, nextId, mode));
                if (nextId === targetNodeId) {
                  setTargetNodeId("");
                }
              }}
            >
              <Label>{t("routes.sourceMachine")}</Label>
              <Select.Trigger>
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

            <TextField fullWidth value={sourceListenAddr} onChange={setSourceListenAddr}>
              <Label>{mode === "proxy" ? t("connection.proxyListen") : t("routes.listenAddr")}</Label>
              <Input className="font-mono" placeholder="127.0.0.1:8080" />
            </TextField>

            <div className="flex items-center gap-3 py-1">
              <span className="h-px flex-1 bg-separator" />
              <ArrowRight className="size-4 text-muted" />
              <span className="h-px flex-1 bg-separator" />
            </div>

            <Select
              fullWidth
              value={targetNodeId || null}
              onChange={(value) => setTargetNodeId(value ? String(value) : "")}
            >
              <Label>{t("routes.targetMachine")}</Label>
              <Select.Trigger>
                <Select.Value />
                <Select.Indicator />
              </Select.Trigger>
              <Select.Popover>
                <ListBox>
                  {snapshot.nodes
                    .filter((node) => node.id !== sourceNodeId)
                    .map((node) => (
                      <ListBox.Item id={node.id} key={node.id} textValue={node.name}>
                        {node.name}
                        <ListBox.ItemIndicator />
                      </ListBox.Item>
                    ))}
                </ListBox>
              </Select.Popover>
            </Select>

            {mode === "forward" ? (
              <TextField fullWidth value={targetAddr} onChange={setTargetAddr}>
                <Label>{t("routes.targetAddr")}</Label>
                <Input className="font-mono" placeholder="127.0.0.1:8080" />
              </TextField>
            ) : (
              <p className="text-xs text-muted">{t("connection.proxyHint")}</p>
            )}

            {error ? (
              <Alert status="danger">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>{error}</Alert.Title>
                </Alert.Content>
              </Alert>
            ) : null}
          </Modal.Body>
          <Modal.Footer>
            <Button slot="close" variant="secondary">
              {t("common.cancel")}
            </Button>
            <Button
              isDisabled={
                !sourceNodeId ||
                !targetNodeId ||
                sourceNodeId === targetNodeId ||
                !sourceListenAddr.trim() ||
                (mode === "forward" && !targetAddr.trim())
              }
              isPending={pending}
              variant="primary"
              onPress={() => void submit()}
            >
              {t("common.create")}
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}
