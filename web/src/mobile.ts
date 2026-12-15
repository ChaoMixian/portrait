export const mobilePlatform = document.querySelector<HTMLMetaElement>('meta[name="portrait-platform"]')?.content;
export const isMobileApp = mobilePlatform === "android" || mobilePlatform === "ios";
export type MobileConnection = { URL: string; Token: string };
let connection: MobileConnection | null = null;
export function setMobileConnection(value: MobileConnection) { connection = value; }

// Media, downloads and WebSockets cannot set Authorization headers. Their
// per-process token is sent only to the app's loopback gateway.
export function apiURL(path: string): string {
  if (!isMobileApp) return path;
  if (!connection) throw new Error("Mobile service is not connected");
  const url = new URL(path, connection.URL);
  if (url.origin !== connection.URL || !path.startsWith("/")) throw new Error("Invalid mobile API path");
  url.searchParams.set("mobile_token", connection.Token);
  return url.toString();
}
export function socketURL(path: string): string {
  const url = new URL(apiURL(path), window.location.href);
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  return url.toString();
}
export function apiFetch(path: string, init: RequestInit = {}): Promise<Response> {
  if (!isMobileApp) return fetch(path, init);
  if (!connection) return Promise.reject(new Error("Mobile service is not connected"));
  const url = new URL(apiURL(path));
  url.searchParams.delete("mobile_token");
  const headers = new Headers(init.headers);
  headers.set("Authorization", "Bearer " + connection.Token);
  return fetch(url, { ...init, headers, credentials: "omit", referrerPolicy: "no-referrer" });
}
