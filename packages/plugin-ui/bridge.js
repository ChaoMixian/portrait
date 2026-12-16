(() => {
 const pending = new Map(); const watchers = new Set(); const contexts = new Set(); let seq = 0;
 const call = (method, params, transfer = []) => new Promise((resolve, reject) => {
  const id = ++seq; const timer = setTimeout(() => { pending.delete(id); reject(new Error("Portrait request timed out")); }, method === "resources.invoke" ? 40000 : 15000);
  pending.set(id, { resolve, reject, timer }); parent.postMessage({ portrait: 1, id, method, params }, "*", transfer);
 });
 let context = {}; let lastView;
 const api = {
  ready: null,
  get context() { return context; },
  onContext(fn) { contexts.add(fn); fn(context); return () => contexts.delete(fn); },
  resources: { async openStream(resourceId, channel) {
   const pair = new MessageChannel(); const listeners = new Set(); const closers = new Set(); const queued = []; let queuedBytes = 0;
   pair.port1.onmessage = event => { if (event.data?.closed) { for (const fn of closers) fn(); pair.port1.close(); return; } if (event.data instanceof ArrayBuffer) { const bytes = new Uint8Array(event.data); if (listeners.size) { for (const fn of listeners) fn(bytes); } else { queuedBytes += bytes.length; if (queuedBytes > 4194304) { pair.port1.postMessage({ closed: true }); pair.port1.close(); } else queued.push(bytes); } } };
   pair.port1.start();
   try { await call("stream.open", { resourceId, channel }, [pair.port2]); } catch (e) { pair.port1.close(); throw e; }
   return { send(bytes) { if (!(bytes instanceof Uint8Array) || bytes.length > 1048576) throw new Error("Stream chunks must be Uint8Array up to 1 MiB"); pair.port1.postMessage(bytes); }, onData(fn) { listeners.add(fn); for (const bytes of queued.splice(0)) fn(bytes); queuedBytes = 0; return () => listeners.delete(fn); }, onClose(fn) { closers.add(fn); return () => closers.delete(fn); }, close() { pair.port1.postMessage({ closed: true }); pair.port1.close(); } };
  }, invoke: (resourceId, action, input, taskId = "task-" + crypto.randomUUID()) => call("resources.invoke", { resourceId, action, input, taskId }), query: () => call("resources.query"), subscribe(fn) { watchers.add(fn); return () => watchers.delete(fn); } },
 };
 addEventListener("message", (event) => {
  if (event.source !== parent || event.data?.portrait !== 1) return;
  const msg = event.data;
  if (msg.event === "context") { context = msg.value; document.documentElement.dataset.theme = context.theme; document.documentElement.lang = context.locale; document.documentElement.style.colorScheme = context.theme; document.documentElement.classList.toggle("dark",context.theme === "dark"); document.documentElement.classList.toggle("light",context.theme !== "dark"); for (const fn of contexts) fn(context); dispatchEvent(new CustomEvent("portrait-context", { detail: context })); }
  if (msg.event === "connection" && lastView) { const stale = { nodes: lastView.nodes.map(n => ({ ...n, error: msg.error, resources: n.resources.map(r => ({ ...r, stale: true })) })) }; for (const fn of watchers) { try { fn(stale); } catch (e) { console.error(e); } } }
  if (msg.event === "resources") lastView = msg.value;
  if (msg.event === "resources") for (const fn of watchers) { try { fn(msg.value); } catch (e) { console.error(e); } }
  const p = pending.get(msg.id); if (p) { clearTimeout(p.timer); pending.delete(msg.id); msg.error ? p.reject(new Error(msg.error)) : p.resolve(msg.value); }
 });
 window.portrait = api; api.ready = call("ready");
 addEventListener("error", (event) => parent.postMessage({ portrait: 1, method: "error", params: event.message }, "*"));
})();
