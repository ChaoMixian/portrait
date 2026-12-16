import { request } from "./api";
export interface ConfigProperty {
 type: "string" | "boolean" | "number" | "integer";
 title?: string; titles?: Record<string, string>;
 description?: string; descriptions?: Record<string, string>;
 default?: unknown; minimum?: number; maximum?: number; enum?: unknown[];
}
export interface PluginManifest {
 id: string; name: string; version: string; build: number; api: number; page?: string;
 titles?: Record<string,string>; description?: string; descriptions?: Record<string,string>;
 os?: string[]; arch?: string[]; permissions?: string[];
 configSchema?: { properties: Record<string, ConfigProperty>; required?: string[] };
}
export interface PluginPackage { manifest: PluginManifest; digest: string; }
export interface Deployment { removed?: boolean; id: string; digest: string; enabled: boolean; config?: Record<string, unknown>; }
export interface PluginResource { id: string; plugin: string; node: string; key: string; type: string; name: string; updatedAt: number; stale: boolean; value: unknown; }
export interface PluginInstance { desiredDigest: string; rolledBack?: boolean; plugin: string; node: string; digest: string; state: string; error?: string; logs?: string[]; restarts: number; }
export interface PluginView { nodes: { node: string; name: string; platform?: string; arch?: string; error?: string; observedAt: number; resources: PluginResource[]; instances: PluginInstance[]; }[]; }
export interface Catalog { packages: PluginPackage[]; deployments: Deployment[]; builtins: PluginPackage[]; protocol: number; }
export interface PageDocument { html: string; bridge: string; manifest: PluginManifest; }
export const plugins = {
 catalog: (signal?: AbortSignal) => request<Catalog>("/api/plugins", { signal }),
 resources: (signal?: AbortSignal) => request<PluginView>("/api/plugins/resources", { signal }),
 pageResources: (digest: string, signal?: AbortSignal) => request<PluginView>("/api/plugins/page/resources?digest=" + encodeURIComponent(digest), { signal }),
 deploy: (deployment: Deployment) => request<Deployment>("/api/plugins/deployments", { method: "PUT", body: JSON.stringify(deployment) }),
 install: (file: File) => request<PluginPackage>("/api/plugins/install", { method: "POST", body: file, headers: { "Content-Type": "application/zip" } }),
 installPackage: (digest: string) => request<PluginPackage>("/api/plugins/install", { method: "POST", body: JSON.stringify({digest}) }),
 pageInvoke: (digest: string, requestBody: unknown) => request<unknown>("/api/plugins/page/invoke?digest=" + encodeURIComponent(digest), { method: "POST", body: JSON.stringify(requestBody) }),
 page: (digest: string, signal?: AbortSignal) => request<PageDocument>("/api/plugins/page?digest=" + encodeURIComponent(digest), { signal }),
};
export function pluginName(manifest: PluginManifest | undefined, locale: string, fallback: string) {
 return manifest?.titles?.[locale] || manifest?.titles?.[locale.split("-")[0]] || manifest?.name || fallback;
}
export function pluginDescription(manifest: PluginManifest | undefined, locale: string) {
 return manifest?.descriptions?.[locale] || manifest?.descriptions?.[locale.split("-")[0]] || manifest?.description || "";
}
