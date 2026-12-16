import { useCallback, useEffect, useState } from "react";
import { api } from "./api";
import { socketURL } from "./mobile";
import type { Snapshot, WsMessage } from "./types";

type LiveStatus = "connecting" | "connected" | "disconnected";

/**
 * Topology for secondary desktop pages: one fetch, then the same event stream
 * the main window uses, reconnecting quietly.
 */
export function useLiveSnapshot(): { snapshot: Snapshot | null; status: LiveStatus; reload: () => void } {
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [status, setStatus] = useState<LiveStatus>("connecting");

  const reload = useCallback(() => {
    void api
      .topology()
      .then(setSnapshot)
      .catch(() => undefined);
  }, []);

  useEffect(() => {
    let stopped = false;
    let socket: WebSocket | null = null;
    let timer = 0;
    const connect = () => {
      if (stopped) return;
      socket = new WebSocket(socketURL("/ws/events"));
      socket.onopen = () => !stopped && setStatus("connected");
      socket.onmessage = (event) => {
        if (typeof event.data !== "string") return;
        let message: WsMessage;
        try {
          message = JSON.parse(event.data) as WsMessage;
        } catch {
          return;
        }
        if (message.type === "telemetry" && message.telemetry) {
          setSnapshot((current) =>
            current ? { ...current, telemetry: message.telemetry, mesh: message.mesh ?? current.mesh } : current,
          );
        } else if (message.snapshot) {
          setSnapshot(message.snapshot);
        }
      };
      socket.onclose = () => {
        if (stopped) return;
        setStatus("disconnected");
        timer = window.setTimeout(connect, 2000);
      };
    };
    reload();
    connect();
    return () => {
      stopped = true;
      window.clearTimeout(timer);
      socket?.close();
    };
  }, [reload]);

  return { snapshot, status, reload };
}
