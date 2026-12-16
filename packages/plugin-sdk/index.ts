import { mkdir } from "node:fs/promises";
export type Resource = { key: string; type: string; name: string; updatedAt: number; value: unknown; actions?: string[]; channels?: string[] };
export type Action = (input: unknown, context: { taskId: string; signal: AbortSignal }) => unknown | Promise<unknown>;
export async function startPlugin(setup: (ctx: PluginContext) => void | Promise<void>) {
 const token = process.env.PORTRAIT_PLUGIN_TOKEN;
 if (!token) throw new Error("This plugin must be started by Portrait");
 const resources = new Map<string, Resource>();
 const actions = new Map<string, Record<string, Action>>();
 const streams = new Map<string, Record<string, ResourceChannel>>();
 const disposers: (() => void | Promise<void>)[] = [];
 const ctx: PluginContext = {
  nodeId: process.env.PORTRAIT_NODE_ID!,
  dataDir: process.env.PORTRAIT_PLUGIN_DATA!,
  config: JSON.parse(process.env.PORTRAIT_PLUGIN_CONFIG || "{}"),
  publish(resource, handlers = {}, channels = {}) {
   if (!/^[a-z][a-z0-9.-]{0,63}$/.test(resource.key)) throw new Error("Invalid resource key");
   if (!resources.has(resource.key) && resources.size >= 1024) throw new Error("Too many resources");
   resources.set(resource.key, { ...resource, actions: Object.keys(handlers), channels: Object.keys(channels) }); actions.set(resource.key, handlers); streams.set(resource.key, channels);
  },
  remove(key) { resources.delete(key); actions.delete(key); streams.delete(key); },
  onDispose(fn) { disposers.push(fn); },
  async query() {
   const res = await fetch(process.env.PORTRAIT_HOST_URL + "/resources", { headers: { Authorization: "Bearer " + token }, signal: AbortSignal.timeout(10000) });
   if (!res.ok) throw new Error("Portrait query: " + res.status); return res.json();
  },
  async invoke(resourceId, action, input, taskId = "task-" + crypto.randomUUID()) {
   const res = await fetch(process.env.PORTRAIT_HOST_URL + "/invoke", { method: "POST", headers: { Authorization: "Bearer " + token, "Content-Type": "application/json" }, body: JSON.stringify({ resourceId, action, input, taskId }), signal: AbortSignal.timeout(35000) });
   if (!res.ok) throw new Error("Portrait invocation: " + res.status); return res.json();
  },
  log(message) { console.error(message); },
 };
 await mkdir(ctx.dataDir, { recursive: true });
 await setup(ctx);
 const server = Bun.serve<{ key: string; channel: string }>({ hostname: "127.0.0.1", port: 0, maxRequestBodySize: 1 << 20, async fetch(req) {
  if (req.headers.get("authorization") !== "Bearer " + token || req.headers.has("origin")) return new Response("Unauthorized", { status: 401 });
  const path = new URL(req.url).pathname;
  if (path === "/stream") {
   const url = new URL(req.url), key = url.searchParams.get("key") || "", channel = url.searchParams.get("channel") || "";
   if (!streams.get(key)?.[channel]) return new Response("Channel unavailable", { status: 404 });
   if (server.upgrade(req, { data: { key, channel } })) return;
   return new Response("WebSocket required", { status: 400 });
  }
  if (path === "/shutdown" && req.method === "POST") { setTimeout(() => void stop(), 20); return Response.json({ ok: true }); }
  if (path === "/health" && req.method === "GET") return Response.json({ ok: true });
  if (path === "/resources" && req.method === "GET") return Response.json([...resources.values()]);
  if (path === "/invoke" && req.method === "POST") {
   try {
    const call = await req.json(); const fn = actions.get(call.key)?.[call.action];
    if (!fn) return Response.json({ error: "Resource action unavailable" });
    return Response.json({ result: await fn(call.input, { taskId: call.taskId, signal: req.signal }) ?? null });
   } catch (e) { return Response.json({ error: e instanceof Error ? e.message : String(e) }); }
  }
  return new Response("Not found", { status: 404 });
 }, websocket: {
  maxPayloadLength: 1 << 20,
  open(ws) { streams.get(ws.data.key)?.[ws.data.channel]?.open?.(ws); },
  message(ws, message) { streams.get(ws.data.key)?.[ws.data.channel]?.message(ws, message); },
  close(ws) { streams.get(ws.data.key)?.[ws.data.channel]?.close?.(ws); },
 }});
 process.stdout.write(JSON.stringify({ portrait: 1, port: server.port }) + "\n");
 let stopping = false;
 async function stop() { if (stopping) return; stopping = true; await server.stop(true); for (const fn of disposers.reverse()) { try { await fn(); } catch (e) { console.error(e); } } process.exit(0); }
 process.on("SIGTERM", stop); process.on("SIGINT", stop);
 return ctx;
}
export interface PluginContext {
 nodeId: string;
 dataDir: string;
 config: Record<string, unknown>;
 publish(resource: Resource, actions?: Record<string, Action>, channels?: Record<string, ResourceChannel>): void;
 remove(key: string): void;
 onDispose(fn: () => void | Promise<void>): void;
 query(): Promise<unknown>;
 invoke(resourceId: string, action: string, input?: unknown, taskId?: string): Promise<unknown>;
 log(message: string): void;
}

export interface ResourceChannel {
 open?(socket: import("bun").ServerWebSocket<{ key: string; channel: string }>): void;
 message(socket: import("bun").ServerWebSocket<{ key: string; channel: string }>, message: string | Buffer): void;
 close?(socket: import("bun").ServerWebSocket<{ key: string; channel: string }>): void;
}
