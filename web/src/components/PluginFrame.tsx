import { Button, Description, EmptyState, Spinner } from "@heroui/react";
import { useEffect, useMemo, useRef, useState } from "react";
import { pluginName, plugins, type PageDocument } from "../pluginApi";
import { useTheme } from "../theme";
import { socketURL } from "../mobile";
import { useI18n } from "../i18n";

function themeDocument(html: string, theme: "light" | "dark") {
  return html
    .replace(/<html([^>]*)>/i, (_match, attributes: string) => `<html${attributes.replace(/\sdata-theme\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)/gi, "")} data-theme="${theme}">`)
    .replace(/<body([^>]*)>/i, (_match, attributes: string) => {
      const classMatch = attributes.match(/\sclass\s*=\s*(?:"([^"]*)"|'([^']*)')/i);
      const existing = classMatch?.[1] || classMatch?.[2] || "";
      const withoutClass = attributes.replace(/\sclass\s*=\s*(?:"[^"]*"|'[^']*')/gi, "");
      return `<body${withoutClass} class="${existing} bg-background text-foreground">`;
    });
}

export default function PluginFrame({ digest }: { digest: string }) {
 const frame = useRef<HTMLIFrameElement>(null);
 const [doc, setDoc] = useState<PageDocument | null>(null);
 const [error, setError] = useState("");
 const [retry, setRetry] = useState(0);
 const { resolved } = useTheme(); const { locale } = useI18n();
 const context = useRef({ theme: resolved, locale }); context.current = { theme: resolved, locale };
 useEffect(() => {
  const controller = new AbortController(); setDoc(null); setError("");
  plugins.page(digest, controller.signal).then(setDoc).catch(e => { if (!controller.signal.aborted) setError(String(e)); });
  return () => controller.abort();
 }, [digest, retry]);
 useEffect(() => {
  if (!doc) return;
  let ready = false, busy = false, stopped = false;
  const sockets = new Set<WebSocket>();
  const controller = new AbortController();
  const post = (msg: object) => frame.current?.contentWindow?.postMessage({ portrait: 1, ...msg }, "*");
  const timeout = window.setTimeout(() => { if (!ready) setError(context.current.locale.startsWith("zh") ? "插件页面未响应" : "Plugin page did not respond"); }, 10000);
  const update = async () => {
   if (busy || !ready || stopped || document.hidden || !doc.manifest.permissions?.includes("resources:read")) return;
   busy = true;
   try { const value = await plugins.pageResources(digest, controller.signal); if (!stopped) post({ event: "resources", value }); }
   catch (e) { if (!stopped) post({ event: "connection", error: String(e) }); }
   finally { busy = false; }
  };
  const listener = async (event: MessageEvent) => {
   if (event.source !== frame.current?.contentWindow || event.data?.portrait !== 1) return;
   const { id, method, params } = event.data;
   if (method === "error") { setError(String(params).slice(0, 500)); return; }
   if (method === "ready") { ready = true; clearTimeout(timeout); post({ event: "context", value: context.current }); post({ id, value: true }); void update(); return; }
   if (method === "stream.open") {
    const port = event.ports[0];
    if (!port || !doc.manifest.permissions?.includes("resources:invoke")) { post({ id, error: "Permission denied" }); port?.close(); return; }
    const query = new URLSearchParams({ digest, resource: String(params?.resourceId || ""), channel: String(params?.channel || "") });
    const socket = new WebSocket(socketURL("/ws/plugins/stream?" + query)); socket.binaryType = "arraybuffer"; sockets.add(socket);
    socket.onopen = () => post({ id, value: true });
    socket.onmessage = event => { if (event.data instanceof ArrayBuffer) port.postMessage(event.data, [event.data]); };
    socket.onerror = () => post({ id, error: "Resource stream failed" });
    socket.onclose = () => { sockets.delete(socket); port.postMessage({ closed: true }); port.close(); };
    port.onmessage = event => { if (event.data?.closed) { socket.close(); return; } if (!(event.data instanceof Uint8Array) || event.data.byteLength > 1048576 || socket.bufferedAmount > 4194304) { socket.close(); return; } if (socket.readyState === WebSocket.OPEN) socket.send(new Uint8Array(event.data)); };
    port.start(); return;
   }
   if (method === "resources.invoke") {
    if (!doc.manifest.permissions?.includes("resources:invoke")) { post({ id, error: "Permission denied" }); return; }
    try { post({ id, value: await plugins.pageInvoke(digest, params) }); } catch (e) { if (!stopped) post({ id, error: String(e) }); }
    return;
   }
   if (method === "resources.query") {
    if (!doc.manifest.permissions?.includes("resources:read")) { post({ id, error: "Permission denied" }); return; }
    try { post({ id, value: await plugins.pageResources(digest, controller.signal) }); } catch (e) { if (!stopped) post({ id, error: String(e) }); }
   }
  };
  window.addEventListener("message", listener);
  const timer = window.setInterval(() => void update(), 2000);
  return () => { stopped = true; for (const socket of sockets) socket.close(); controller.abort(); clearTimeout(timeout); clearInterval(timer); window.removeEventListener("message", listener); };
 }, [digest, doc, retry]);
 useEffect(() => { frame.current?.contentWindow?.postMessage({ portrait: 1, event: "context", value: context.current }, "*"); }, [resolved, locale]);
 const hostCSS = useMemo(() => Array.from(document.styleSheets).map(sheet => { try { return Array.from(sheet.cssRules).map(rule => rule.cssText).join("\n"); } catch { return ""; } }).join("\n"), [doc]);
 if (error) return <EmptyState className="m-auto p-6"><p>{locale.startsWith("zh") ? "插件页面暂时不可用" : "Plugin page unavailable"}</p><Description>{error}</Description><Button variant="secondary" onPress={() => setRetry(r => r + 1)}>{locale.startsWith("zh") ? "重试" : "Retry"}</Button></EmptyState>;
 if (!doc) return <div className="flex flex-1 items-center justify-center p-6"><Spinner aria-label={locale.startsWith("zh") ? "正在加载插件" : "Loading plugin"} /></div>;
 // A self-contained document avoids a sandbox frame inheriting session cookies.
 const policy = '<meta http-equiv="Content-Security-Policy" content="default-src '+"'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; form-action 'none'; base-uri 'none'"+'">';
 const themedHTML = themeDocument(doc.html, resolved);
 const source = themedHTML.replace(/<head([^>]*)>/i, (_match, attributes: string) => '<head' + attributes + '>' + policy + '<style>' + hostCSS.replace(/<\/style/gi, '<\\/style') + '</style><script>' + doc.bridge.replace(/<\/script/gi, '<\\/script') + '</script>');
 return <iframe ref={frame} title={pluginName(doc.manifest,locale,doc.manifest.id)} sandbox="allow-scripts" referrerPolicy="no-referrer" srcDoc={source} className="h-full min-h-[500px] w-full flex-1 border-0 bg-background" />;
}
