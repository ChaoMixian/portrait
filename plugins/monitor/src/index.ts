import os from "node:os";
import { startPlugin } from "../sdk/index.ts";

await startPlugin((ctx) => {
 const interval = Number(ctx.config.intervalMs ?? 2000);
 if (!Number.isInteger(interval) || interval < 1000 || interval > 10000) throw new Error("intervalMs must be an integer from 1000 to 10000");
 const history: { time: number; cpu: number | null; memory: number }[] = [];
 const readCPU = () => os.cpus().map((cpu) => ({ idle: cpu.times.idle, total: Object.values(cpu.times).reduce((sum, n) => sum + n, 0) }));
 let previous: ReturnType<typeof readCPU> | undefined;
 function sample() {
  const current = readCPU(); let cpu: number | null = null;
  if (previous && previous.length === current.length && current.length > 0) {
   const total = current.reduce((sum, c, i) => sum + c.total - previous![i].total, 0);
   const idle = current.reduce((sum, c, i) => sum + c.idle - previous![i].idle, 0);
   if (total > 0 && idle >= 0) cpu = Math.max(0, Math.min(100, (1 - idle / total) * 100));
  }
  previous = current;
  const totalMemory = os.totalmem(); const freeMemory = os.freemem(); const time = Date.now();
  history.push({ time, cpu, memory: totalMemory > 0 ? (totalMemory - freeMemory) / totalMemory * 100 : 0 });
  while (history.length && history[0].time < time - 600000) history.shift();
  ctx.publish({ key: "system", type: "system-metrics", name: os.hostname(), updatedAt: time,
   value: { cpu, cpuCount: current.length, totalMemory, freeMemory, uptime: os.uptime(), platform: os.platform(), arch: os.arch(), history } });
 }
 sample(); const timer = setInterval(sample, interval); ctx.onDispose(() => clearInterval(timer));
});
