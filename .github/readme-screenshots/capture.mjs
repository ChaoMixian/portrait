#!/usr/bin/env node
// Build a throwaway Portrait mesh, seed it with a few machines and
// connections, then capture the screenshots used by README.md.
//
// The default run is self-contained: it builds the WebUI and the binary, starts
// one node and three peers in a temporary directory, and removes them again.
//
// Useful environment variables:
//   PORTRAIT_SHOTS_URL       attach to an existing WebUI instead of starting nodes
//   PORTRAIT_UI_PASSWORD     WebUI password (default: portrait)
//   PORTRAIT_SHOTS_OUT       output directory (default: docs/readme)
//   PORTRAIT_SHOTS_KEEP=1    keep the temporary node data and logs
//   PORTRAIT_SHOTS_SKIP_BUILD=1  use web/dist and build/.dev/portrait as-is
//   PLAYWRIGHT_CHANNEL=chrome    use an installed Chrome instead of Playwright's Chromium

import { spawn, spawnSync } from "node:child_process";
import { createServer } from "node:net";
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium, request } from "playwright";

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, "../..");
const OUT = resolve(process.env.PORTRAIT_SHOTS_OUT || join(ROOT, "docs/readme"));
const PASSWORD = process.env.PORTRAIT_UI_PASSWORD || "portrait";
const ATTACHED_URL = process.env.PORTRAIT_SHOTS_URL || "";
const KEEP = process.env.PORTRAIT_SHOTS_KEEP === "1";
const SKIP_BUILD = process.env.PORTRAIT_SHOTS_SKIP_BUILD === "1";
const LOCALE = process.env.PORTRAIT_SHOTS_LOCALE || "en-US";
const CHANNEL = process.env.PLAYWRIGHT_CHANNEL || undefined;
const PROVIDED_BIN = process.env.PORTRAIT_BIN || "";
const TEMP_ROOT = process.platform === "win32" ? tmpdir() : "/tmp";
const BUN = findBun();

const MACHINES = [
  { name: "aurora-mac", role: "self" },
  { name: "studio-display", role: "peer" },
  { name: "gpu-rig", role: "peer" },
  { name: "edge-fra", role: "peer" },
];

const sleep = (ms) => new Promise((resolveSleep) => setTimeout(resolveSleep, ms));

function run(command, args, options = {}) {
  const result = spawnSync(command, args, {
    cwd: ROOT,
    stdio: "inherit",
    env: process.env,
    ...options,
  });
  if (result.status !== 0) {
    throw new Error(`${command} ${args.join(" ")} exited with ${result.status}`);
  }
}

function findBun() {
  if (process.env.PORTRAIT_BUN) return process.env.PORTRAIT_BUN;
  const result = spawnSync(process.platform === "win32" ? "where" : "which", ["bun"], { encoding: "utf8" });
  if (result.status !== 0) return "";
  return result.stdout.trim().split(/\r?\n/)[0];
}

async function freePort() {
  return new Promise((resolvePort, reject) => {
    const server = createServer();
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const address = server.address();
      server.close(() => resolvePort(address.port));
    });
  });
}

async function waitFor(check, { timeout = 30000, interval = 150, label = "condition" } = {}) {
  const deadline = Date.now() + timeout;
  let lastError;
  while (Date.now() < deadline) {
    try {
      const value = await check();
      if (value) return value;
    } catch (error) {
      lastError = error;
    }
    await sleep(interval);
  }
  throw new Error(`timed out waiting for ${label}${lastError ? `: ${lastError.message}` : ""}`);
}

function startNode(binary, args, extraEnv = {}) {
  const log = [];
  const child = spawn(binary, args, {
    cwd: ROOT,
    stdio: ["ignore", "pipe", "pipe"],
    env: { ...process.env, ...extraEnv },
  });
  const collect = (chunk) => log.push(chunk.toString());
  child.stdout.on("data", collect);
  child.stderr.on("data", collect);
  return {
    child,
    log,
    async stop() {
      if (child.exitCode !== null) return;
      child.kill("SIGTERM");
      const exited = await Promise.race([
        new Promise((resolveExit) => child.once("exit", () => resolveExit(true))),
        sleep(4000).then(() => false),
      ]);
      if (!exited && child.exitCode === null) child.kill("SIGKILL");
    },
    tail() {
      return log.join("").split("\n").slice(-30).join("\n");
    },
  };
}

function createDemoHome(temporary) {
  const home = join(temporary, "home");
  const files = {
    "Projects/aurora-mesh/README.md": `# Aurora Mesh\n\nA tiny private network for four machines.\n\n- aurora-mac    100.65.125.59\n- studio-display 100.101.128.26\n- gpu-rig       100.116.153.131\n- edge-fra      100.71.253.59\n\nRun \`portrait status\` from any node.\n`,
    "Projects/aurora-mesh/src/main.go": `package main\n\nimport "fmt"\n\nfunc main() {\n\tfmt.Println("mesh online")\n}\n`,
    "Projects/aurora-mesh/src/mesh.ts": `export type Peer = {\n  id: string;\n  mode: "direct" | "relayed";\n  rttMs: number;\n};\n\nexport function bestPath(peers: Peer[]): Peer | undefined {\n  return peers.sort((a, b) => a.rttMs - b.rttMs)[0];\n}\n`,
    "Projects/aurora-mesh/docs/architecture.md": `# Architecture\n\nNodes exchange signed state over an encrypted QUIC mesh.\nDirect paths win; relays keep the graph connected.\n`,
    "Projects/aurora-mesh/package.json": `{\n  "name": "aurora-mesh",\n  "private": true,\n  "scripts": { "check": "tsc --noEmit" }\n}\n`,
    "Projects/studio-site/index.html": `<!doctype html>\n<title>Studio</title>\n<h1>Studio display</h1>\n`,
    "Documents/notes.md": "# Notes\n\n- rotate the edge relay\n- pin monitor build 3\n- try the new workspace tile mode\n",
    "Downloads/.keep": "",
  };
  for (const [name, content] of Object.entries(files)) {
    const path = join(home, name);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, content);
  }
  return home;
}

async function httpStatus(url) {
  const response = await fetch(url, { redirect: "manual" });
  return response.status;
}

async function login(baseURL) {
  const api = await request.newContext({ baseURL });
  const response = await api.post("/api/auth/login", { data: { password: PASSWORD } });
  if (!response.ok()) {
    throw new Error(`login failed: HTTP ${response.status()} ${await response.text()}`);
  }
  return api;
}

async function topology(api) {
  const response = await api.get("/api/topology");
  if (!response.ok()) throw new Error(`topology failed: HTTP ${response.status()}`);
  return response.json();
}

async function seedNetwork(api, snapshot, extraPeers) {
  await api.put("/api/network", { data: { name: "Aurora Mesh" } });

  const peerByName = new Map(extraPeers.map(({ name, nodeId }) => [name, nodeId]));
  const positions = {
    [snapshot.selfId]: { x: 460, y: 250 },
    [peerByName.get("studio-display")]: { x: 80, y: 60 },
    [peerByName.get("gpu-rig")]: { x: 80, y: 430 },
    [peerByName.get("edge-fra")]: { x: 850, y: 250 },
  };
  await api.put("/api/nodes/positions", { data: { positions } });

  const self = snapshot.selfId;
  const studio = peerByName.get("studio-display");
  const gpu = peerByName.get("gpu-rig");
  const edge = peerByName.get("edge-fra");
  const connections = [
    {
      name: "SFTP to studio",
      mode: "forward",
      listenNodeId: self,
      listenAddr: "127.0.0.1:22022",
      targetNodeId: studio,
      targetAddr: "127.0.0.1:22",
      enabled: true,
    },
    {
      name: "Preview relay",
      mode: "forward",
      listenNodeId: gpu,
      listenAddr: "127.0.0.1:18888",
      targetNodeId: studio,
      targetAddr: "127.0.0.1:8888",
      enabled: true,
    },
    {
      name: "Frankfurt exit",
      mode: "proxy",
      listenNodeId: self,
      listenAddr: "127.0.0.1:10808",
      targetNodeId: edge,
      enabled: true,
    },
  ];
  for (const connection of connections) {
    const response = await api.post("/api/connections", { data: connection });
    if (!response.ok()) {
      throw new Error(`create connection failed: HTTP ${response.status()} ${await response.text()}`);
    }
  }
}

async function installMonitor(api) {
  const catalogResponse = await api.get("/api/plugins");
  if (!catalogResponse.ok()) return false;
  const catalog = await catalogResponse.json();
  const monitor = (catalog.builtins || []).find((pkg) => pkg.manifest?.id === "monitor");
  if (!monitor) return false;
  const install = await api.post("/api/plugins/install", { data: { digest: monitor.digest } });
  if (!install.ok()) return false;
  await waitFor(async () => {
    const response = await api.get("/api/plugins/resources");
    if (!response.ok()) return false;
    const view = await response.json();
    const instances = (view.nodes || []).flatMap((node) => node.instances || []);
    return instances.filter((item) => item.plugin === "monitor" && item.state === "active").length >= MACHINES.length;
  }, { timeout: 30000, label: "monitor plugin activation" }).catch(() => false);
  return true;
}

async function dismissOnboarding(page) {
  const finish = page.getByRole("button", { name: /^(Get started|开始使用)$/ });
  await sleep(400);
  if (await finish.isVisible().catch(() => false)) {
    await finish.click();
  }
}

async function settle(page) {
  await page.evaluate(() => document.fonts.ready);
  await page.addStyleTag({
    content: "*,*::before,*::after{animation-duration:0s!important;transition-duration:0s!important}",
  });
  await page.mouse.move(2, 2);
  await sleep(350);
}

async function screenshot(page, name) {
  const path = join(OUT, name);
  await page.screenshot({ path, animations: "disabled" });
  console.log(`  wrote ${path}`);
}

async function newSession(browser, baseURL, colorScheme, deviceScaleFactor = 2) {
  const context = await browser.newContext({
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor,
    colorScheme,
    locale: LOCALE,
  });
  const loginResponse = await context.request.post(`${baseURL}/api/auth/login`, {
    data: { password: PASSWORD },
  });
  if (!loginResponse.ok()) {
    throw new Error(`browser login failed: HTTP ${loginResponse.status()}`);
  }
  const page = await context.newPage();
  await page.goto(`${baseURL}/`, { waitUntil: "domcontentloaded" });
  await waitFor(() => page.locator(".react-flow__node").count().then((count) => count >= 4), {
    timeout: 20000,
    label: "topology nodes",
  });
  await dismissOnboarding(page);
  return { context, page };
}

async function captureTopology(browser, baseURL, colorScheme, name) {
  const { context, page } = await newSession(browser, baseURL, colorScheme);
  await page.getByRole("button", { name: /^(Fit view|适配视图|适应视图)$/ }).click();
  await sleep(500);
  await settle(page);
  await screenshot(page, name);
  await context.close();
}

async function capturePage(browser, baseURL, colorScheme, route, name, waitForPage) {
  const { context, page } = await newSession(browser, baseURL, colorScheme);
  await page.goto(`${baseURL}/${route}`, { waitUntil: "domcontentloaded" });
  await waitForPage(page);
  await settle(page);
  await screenshot(page, name);
  await context.close();
}

async function captureWorkspace(browser, baseURL) {
  const { context, page } = await newSession(browser, baseURL, "dark");
  await page.goto(`${baseURL}/workspace`, { waitUntil: "domcontentloaded" });
  await page.locator('[data-device]').first().waitFor({ timeout: 10000 });

  const self = page.locator('[data-device]').filter({ hasText: "aurora-mac" }).first();
  await self.dblclick();
  const files = page.locator(".term-window").first();
  await files.waitFor({ timeout: 10000 });
  await files.locator('[data-name="Projects"]').dblclick();
  await files.locator('[data-name="aurora-mesh"]').dblclick();
  await files.locator('[data-name="README.md"]').waitFor({ timeout: 10000 });

  const peer = page.locator('[data-device]').filter({ hasText: "studio-display" }).first();
  await peer.click({ button: "right" });
  await page.getByRole("menuitem", { name: /^(Terminal|终端)$/ }).click();
  await page.locator(".xterm").first().waitFor({ timeout: 15000 });
  await sleep(2500);
  await page.locator(".xterm").first().click();
  await page.keyboard.type(
    "PROMPT='aurora %1~ %# '; PS1=$PROMPT; clear; cd ~/Projects/aurora-mesh; printf '\\033[36maurora-mesh\\033[0m  ~/Projects/aurora-mesh\\n\\n'; ls; echo; head -8 README.md\n",
  );
  const tile = page.locator('button[title="Tile"], button[title="平铺"]').first();
  if (await tile.isVisible().catch(() => false)) await tile.click();
  await sleep(900);
  await settle(page);
  await screenshot(page, "workspace-dark.png");
  await context.close();
}

async function capturePlugins(browser, baseURL) {
  // At 2x, headless Chrome can clip the sandboxed iframe to half its width and height.
  const { context, page } = await newSession(browser, baseURL, "dark", 1);
  await page.goto(`${baseURL}/plugins`, { waitUntil: "domcontentloaded" });
  await page.getByText(/Performance monitor|性能监控/).first().waitFor({ timeout: 15000 });
  await settle(page);
  await screenshot(page, "plugins-dark.png");

  const monitor = page.getByRole("button", { name: /Performance monitor|性能监控/ }).first();
  if (await monitor.isVisible().catch(() => false)) {
    await monitor.click();
    await page.frameLocator("iframe").first().locator("body").waitFor({ timeout: 15000 }).catch(() => {});
    await sleep(4000);
    await settle(page);
    await screenshot(page, "monitor-dark.png");
  }
  await context.close();
}

async function main() {
  mkdirSync(OUT, { recursive: true });
  let temporary;
  let browser;
  const nodes = [];
  let rootURL = ATTACHED_URL;
  let api;

  try {
    if (!ATTACHED_URL) {
      temporary = mkdtempSync(join(TEMP_ROOT, "prt-readme-"));
      const binary = join(temporary, "portrait");
      const demoHome = createDemoHome(temporary);
      if (PROVIDED_BIN) {
        run("cp", [PROVIDED_BIN, binary]);
      } else if (!SKIP_BUILD) {
        console.log("building WebUI and Portrait…");
        run("pnpm", ["--dir", "web", "build"]);
        run("go", ["build", "-tags", "purego", "-trimpath", "-o", binary, "./cmd/portrait"]);
      } else {
        const fallback = join(ROOT, "build/.dev/portrait");
        if (!existsSync(fallback)) throw new Error("build/.dev/portrait is missing; run without PORTRAIT_SHOTS_SKIP_BUILD");
        run("cp", [fallback, binary]);
      }

      const rootUI = await freePort();
      const rootMesh = await freePort();
      const nodeEnv = { HOME: demoHome, ...(BUN ? { PORTRAIT_BUN: BUN } : {}) };
      if (!BUN) console.log("  bun not found; plugin screenshots will show an unavailable runtime");
      const root = startNode(binary, [
        "up",
        "--data-dir", join(temporary, "nodes/aurora-mac"),
        "--name", "aurora-mac",
        "--ui-addr", `127.0.0.1:${rootUI}`,
        "--mesh-addr", `127.0.0.1:${rootMesh}`,
        "--ui-password", PASSWORD,
        "--no-tun",
        "--advertise", `127.0.0.1:${rootMesh}`,
      ], nodeEnv);
      nodes.push(root);
      rootURL = `http://127.0.0.1:${rootUI}`;
      await waitFor(() => httpStatus(`${rootURL}/api/auth/status`).then((status) => status === 200), {
        label: "root WebUI",
      });
      const token = await waitFor(() => {
        const match = root.log.join("").match(/Join command: portrait join (\S+)/);
        return match?.[1];
      }, { label: "invite token" });

      const extraPeers = [];
      for (const [index, machine] of MACHINES.slice(1).entries()) {
        const ui = await freePort();
        const mesh = await freePort();
        const peer = startNode(binary, [
          "join", token,
          "--data-dir", join(temporary, "nodes", machine.name),
          "--name", machine.name,
          "--ui-addr", `127.0.0.1:${ui}`,
          "--mesh-addr", `127.0.0.1:${mesh}`,
          "--no-tun",
          "--advertise", `127.0.0.1:${mesh}`,
        ], nodeEnv);
        nodes.push(peer);
        extraPeers.push({ name: machine.name, url: `http://127.0.0.1:${ui}` });
        await waitFor(() => httpStatus(`http://127.0.0.1:${ui}/api/auth/status`).then((status) => status === 200), {
          label: `${machine.name} WebUI`,
          timeout: 20000,
        });
        console.log(`  ${machine.name} joined (${index + 2}/${MACHINES.length})`);
      }

      api = await login(rootURL);
      const snapshot = await waitFor(async () => {
        const current = await topology(api);
        const peers = Object.values(current.mesh?.peers || {}).filter((peer) => peer.mode && peer.mode !== "offline");
        const online = MACHINES.every((machine) => current.telemetry?.[
          current.nodes.find((node) => node.name === machine.name)?.id
        ]?.online);
        return current.nodes.length >= MACHINES.length && peers.length >= MACHINES.length - 1 && online
          ? current
          : false;
      }, { timeout: 30000, label: "mesh convergence" });

      for (const machine of MACHINES.slice(1)) {
        const node = snapshot.nodes.find((item) => item.name === machine.name);
        if (!node) throw new Error(`missing node ${machine.name}`);
        extraPeers.find((peer) => peer.name === machine.name).nodeId = node.id;
      }
      await seedNetwork(api, snapshot, extraPeers);
      await waitFor(async () => {
        const current = await topology(api);
        return current.nodes.every((node) => node.posX !== 140 || node.posY !== 120) && current.connections.length === 3;
      }, { label: "seeded topology" });
      const monitor = await installMonitor(api).catch(() => false);
      console.log(`  plugin monitor ${monitor ? "active" : "not activated"}`);
    } else {
      console.log(`attaching to ${rootURL}`);
    }

    browser = await chromium.launch({ channel: CHANNEL, headless: true });
    console.log("capturing…");
    await captureTopology(browser, rootURL, "dark", "topology-dark.png");
    await captureTopology(browser, rootURL, "light", "topology-light.png");
    await capturePage(browser, rootURL, "light", "machines", "machines-light.png", async (page) => {
      await page.locator("table tbody tr").first().waitFor({ timeout: 10000 });
    });
    await capturePage(browser, rootURL, "dark", "connections", "connections-dark.png", async (page) => {
      await page.locator("table tbody tr").first().waitFor({ timeout: 10000 });
    });
    await captureWorkspace(browser, rootURL);
    await capturePlugins(browser, rootURL);
  } catch (error) {
    console.error(error);
    for (const node of nodes) {
      console.error(node.tail());
    }
    if (temporary) console.error(`node data kept at ${temporary}`);
    process.exitCode = 1;
    return;
  } finally {
    await browser?.close().catch(() => {});
    await api?.dispose().catch(() => {});
    for (const node of nodes) await node.stop().catch(() => {});
    if (temporary && !KEEP && (process.exitCode ?? 0) === 0) {
      rmSync(temporary, { recursive: true, force: true });
    } else if (temporary) {
      console.log(`node data: ${temporary}`);
    }
  }
}

await main();
