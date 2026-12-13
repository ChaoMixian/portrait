import type { Connection, MeshStatus, Node } from "../types";

export const MACHINE_WIDTH = 280;
export const HEADER_HEIGHT = 158;

export function pickMeshHandles(
  source: { posX: number; posY: number; height: number },
  target: { posX: number; posY: number; height: number },
): { sourceHandle: string; targetHandle: string } {
  const sourceCenter = {
    x: source.posX + MACHINE_WIDTH / 2,
    y: source.posY + source.height / 2,
  };
  const targetCenter = {
    x: target.posX + MACHINE_WIDTH / 2,
    y: target.posY + target.height / 2,
  };
  const dx = targetCenter.x - sourceCenter.x;
  const dy = targetCenter.y - sourceCenter.y;

  if (Math.abs(dy) < 80 && Math.abs(dx) >= Math.abs(dy)) {
    return dx >= 0
      ? { sourceHandle: "mesh-out-right", targetHandle: "mesh-in-left" }
      : { sourceHandle: "mesh-out-left", targetHandle: "mesh-in-right" };
  }
  return dy >= 0
    ? { sourceHandle: "mesh-out-bottom", targetHandle: "mesh-in-top" }
    : { sourceHandle: "mesh-out-top", targetHandle: "mesh-in-bottom" };
}

function positionNodes(
  nodes: Node[],
  cols: number,
  colGap: number,
  rowGap: number,
): Record<string, { x: number; y: number }> {
  const positions: Record<string, { x: number; y: number }> = {};
  nodes.forEach((node, index) => {
    const col = index % cols;
    const row = Math.floor(index / cols);
    positions[node.id] = {
      x: 40 + col * (MACHINE_WIDTH + colGap),
      y: 40 + row * (HEADER_HEIGHT + rowGap),
    };
  });
  return positions;
}

function layoutCost(
  positions: Record<string, { x: number; y: number }>,
  connections: Connection[],
): number {
  let cost = 0;
  const seen = new Set<string>();
  for (const conn of connections) {
    if (conn.listenNodeId === conn.targetNodeId) {
      continue;
    }
    const edgeKey =
      conn.listenNodeId < conn.targetNodeId
        ? `${conn.listenNodeId}|${conn.targetNodeId}`
        : `${conn.targetNodeId}|${conn.listenNodeId}`;
    if (seen.has(edgeKey)) {
      continue;
    }
    seen.add(edgeKey);
    const source = positions[conn.listenNodeId];
    const target = positions[conn.targetNodeId];
    if (!source || !target) {
      continue;
    }
    const dx = source.x - target.x;
    const dy = source.y - target.y;
    cost += dx * dx + dy * dy;
  }
  return cost;
}

function permutations<T>(items: T[], limit: number): T[][] {
  const result: T[][] = [];
  const walk = (prefix: T[], rest: T[]) => {
    if (result.length >= limit) {
      return;
    }
    if (rest.length === 0) {
      result.push(prefix);
      return;
    }
    for (let i = 0; i < rest.length; i += 1) {
      walk([...prefix, rest[i]], [...rest.slice(0, i), ...rest.slice(i + 1)]);
    }
  };
  walk([], items);
  return result;
}

export function computeAutoLayout(
  nodes: Node[],
  connections: Connection[] = [],
  mesh?: MeshStatus,
  selfId?: string,
): Record<string, { x: number; y: number }> {
  const meshLayout = computeMeshLayout(nodes, mesh, selfId);
  if (meshLayout) {
    return meshLayout;
  }
  const sorted = [...nodes].sort((a, b) => {
    const rankA = a.isNat ? 1 : 0;
    const rankB = b.isNat ? 1 : 0;
    if (rankA !== rankB) {
      return rankA - rankB;
    }
    return a.name.localeCompare(b.name);
  });
  const cols = sorted.length <= 4 ? Math.min(2, sorted.length) : Math.min(3, Math.max(1, sorted.length));
  const colGap = 96;
  const rowGap = 72;
  const fallback = positionNodes(sorted, cols, colGap, rowGap);
  if (connections.length === 0 || sorted.length > 8) {
    return fallback;
  }

  let best = fallback;
  let bestCost = layoutCost(fallback, connections);
  const publicNodes = sorted.filter((node) => !node.isNat);
  const natNodes = sorted.filter((node) => node.isNat);
  const publicPerms = permutations(publicNodes, 40320);
  for (const publicOrder of publicPerms) {
    const remaining = Math.max(1, Math.floor(40320 / publicPerms.length));
    for (const natOrder of permutations(natNodes, remaining)) {
      const candidate = [...publicOrder, ...natOrder];
      const positions = positionNodes(candidate, cols, colGap, rowGap);
      const cost = layoutCost(positions, connections);
      if (cost < bestCost - 0.001) {
        best = positions;
        bestCost = cost;
      }
    }
  }
  return best;
}

function computeMeshLayout(
  nodes: Node[],
  mesh?: MeshStatus,
  selfId?: string,
): Record<string, { x: number; y: number }> | null {
  const peers = Object.values(mesh?.peers ?? {});
  if (!mesh || peers.length === 0 || nodes.length < 2) {
    return null;
  }

  const byId = new Map(nodes.map((node) => [node.id, node]));
  const self = selfId || mesh.self?.nodeId;
  if (!self || !byId.has(self)) {
    return null;
  }

  const adjacency = new Map<string, Set<string>>();
  for (const node of nodes) {
    adjacency.set(node.id, new Set());
  }
  const link = (a: string, b: string) => {
    if (a === b) {
      return;
    }
    const from = adjacency.get(a);
    const to = adjacency.get(b);
    if (!from || !to) {
      return;
    }
    from.add(b);
    to.add(a);
  };

  for (const peer of peers) {
    if (!byId.has(peer.nodeId) || peer.mode === "offline") {
      continue;
    }
    const relayId = peer.mode === "relayed" ? peer.relayNodeId : "";
    if (relayId && relayId !== peer.nodeId && byId.has(relayId)) {
      link(self, relayId);
      link(relayId, peer.nodeId);
    } else {
      link(self, peer.nodeId);
    }
  }

  let linkCount = 0;
  for (const neighbors of adjacency.values()) {
    linkCount += neighbors.size;
  }
  if (linkCount === 0) {
    return null;
  }

  const heightOf = (_nodeId: string) => HEADER_HEIGHT;

  const degree = new Map<string, number>();
  for (const [nodeId, neighbors] of adjacency) {
    degree.set(nodeId, neighbors.size);
  }
  const publicHubs = nodes
    .filter((node) => !node.isNat && (degree.get(node.id) ?? 0) > 0)
    .sort((a, b) => {
      const diff = (degree.get(b.id) ?? 0) - (degree.get(a.id) ?? 0);
      return diff !== 0 ? diff : a.name.localeCompare(b.name);
    });
  const root = publicHubs[0]?.id ?? self;

  const depth = new Map<string, number>();
  const queue = [root];
  depth.set(root, 0);
  while (queue.length > 0) {
    const current = queue.shift() as string;
    for (const neighbor of adjacency.get(current) ?? []) {
      if (depth.has(neighbor)) {
        continue;
      }
      depth.set(neighbor, (depth.get(current) ?? 0) + 1);
      queue.push(neighbor);
    }
  }

  const maxConnectedDepth = Math.max(...depth.values());
  for (const node of nodes) {
    if (!depth.has(node.id)) {
      depth.set(node.id, maxConnectedDepth + 1);
    }
  }

  const rows = new Map<number, Node[]>();
  for (const node of nodes) {
    const level = depth.get(node.id) ?? 0;
    const row = rows.get(level) ?? [];
    row.push(node);
    rows.set(level, row);
  }
  for (const row of rows.values()) {
    row.sort((a, b) => {
      if (a.id === self) return -1;
      if (b.id === self) return 1;
      if (a.isNat !== b.isNat) return a.isNat ? 1 : -1;
      return a.name.localeCompare(b.name);
    });
  }

  const rowGap = 150;
  const colGap = 240;
  const padding = 40;
  const depths = [...rows.keys()].sort((a, b) => a - b);
  const rowWidths = new Map<number, number>();
  for (const level of depths) {
    const count = rows.get(level)?.length ?? 0;
    rowWidths.set(level, count * MACHINE_WIDTH + Math.max(0, count - 1) * colGap);
  }
  const maxRowWidth = Math.max(...rowWidths.values());
  const centerX = padding + maxRowWidth / 2;

  const positions: Record<string, { x: number; y: number }> = {};
  let y = padding;
  for (const level of depths) {
    const row = rows.get(level) ?? [];
    const rowWidth = rowWidths.get(level) ?? 0;
    let x = centerX - rowWidth / 2;
    let rowHeight = 0;
    for (const node of row) {
      positions[node.id] = { x, y };
      x += MACHINE_WIDTH + colGap;
      rowHeight = Math.max(rowHeight, heightOf(node.id));
    }
    y += rowHeight + rowGap;
  }

  return positions;
}
