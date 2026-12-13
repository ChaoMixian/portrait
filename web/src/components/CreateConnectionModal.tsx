import { Alert, Button, Modal } from "@heroui/react";
import { Cable } from "lucide-react";
import { useEffect, useState } from "react";
import { errorMessage } from "../api";
import {
  type ConnectionDraft,
  defaultConnectionDraft,
  draftProblem,
  entryPortTaken,
} from "../connections";
import { useI18n } from "../i18n";
import type { Snapshot } from "../types";
import ConnectionRouteEditor from "./ConnectionRouteEditor";

interface CreateConnectionModalProps {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  snapshot: Snapshot;
  onCreateConnection: (draft: ConnectionDraft) => Promise<void>;
  seed?: { sourceNodeId: string; targetNodeId: string } | null;
}

function initialDraft(snapshot: Snapshot, seed: CreateConnectionModalProps["seed"]): ConnectionDraft {
  const from =
    snapshot.nodes.find((node) => node.id === seed?.sourceNodeId) ??
    snapshot.nodes.find((node) => node.id === snapshot.selfId) ??
    snapshot.nodes[0];
  const to =
    snapshot.nodes.find((node) => node.id === seed?.targetNodeId && node.id !== from?.id) ??
    snapshot.nodes.find((node) => node.id !== from?.id);
  return defaultConnectionDraft(snapshot, from?.id ?? "", to?.id ?? "");
}

export default function CreateConnectionModal({
  isOpen,
  onOpenChange,
  snapshot,
  onCreateConnection,
  seed,
}: CreateConnectionModalProps) {
  const { t } = useI18n();
  const [draft, setDraft] = useState<ConnectionDraft>(() => initialDraft(snapshot, seed));
  const [session, setSession] = useState(0);
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);

  useEffect(() => {
    setError("");
    setPending(false);
    if (isOpen) {
      setDraft(initialDraft(snapshot, seed));
      setSession((value) => value + 1);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isOpen]);

  const blocked = Boolean(draftProblem(draft)) || entryPortTaken(snapshot, draft);

  const submit = async () => {
    if (blocked || pending) {
      return;
    }
    setPending(true);
    setError("");
    try {
      await onCreateConnection(draft);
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
              <Cable className="size-5" />
            </Modal.Icon>
            <Modal.Heading>{t("routes.newConnection")}</Modal.Heading>
          </Modal.Header>
          <Modal.Body>
            <form
              className="flex flex-col gap-4"
              onSubmit={(event) => {
                event.preventDefault();
                void submit();
              }}
            >
              <ConnectionRouteEditor
                key={session}
                autoEntry
                draft={draft}
                snapshot={snapshot}
                onChange={setDraft}
              />
              {error ? (
                <Alert status="danger">
                  <Alert.Indicator />
                  <Alert.Content>
                    <Alert.Title>{error}</Alert.Title>
                  </Alert.Content>
                </Alert>
              ) : null}
              <button className="hidden" type="submit" />
            </form>
          </Modal.Body>
          <Modal.Footer>
            <Button slot="close" variant="secondary">
              {t("common.cancel")}
            </Button>
            <Button isDisabled={blocked} isPending={pending} variant="primary" onPress={() => void submit()}>
              {t("common.create")}
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}
