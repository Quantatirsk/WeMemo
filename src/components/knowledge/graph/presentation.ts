import type { GraphExplorerEdge, GraphExplorerNode, GraphExplorerResp } from "../../../mygo";

const SEMANTIC_TYPE_COLORS: Record<string, string> = {
  核心本人: "#2563eb",
  协作者: "#0ea5e9",
  组织部门: "#f59e0b",
  高频群聊: "#10b981",
  私聊会话: "#14b8a6",
  核心文档: "#8b5cf6",
  核心实体: "#2563eb",
  组织架构: "#f59e0b",
  对话载体: "#10b981",
  多模态资产: "#8b5cf6",
  语义索引层: "#ec4899",
};

const FALLBACK_PALETTE = [
  "#4A90E2",
  "#F5A623",
  "#10B981",
  "#8B5CF6",
  "#EC4899",
  "#06B6D4",
] as const;

export function getGraphNodeColor(type: string | undefined): string {
  const key = (type ?? "").trim();
  if (!key) return "#94a3b8";
  if (SEMANTIC_TYPE_COLORS[key]) return SEMANTIC_TYPE_COLORS[key];
  let hash = 0x811c9dc5;
  for (let i = 0; i < key.length; i += 1) {
    hash ^= key.charCodeAt(i);
    hash = Math.imul(hash, 0x01000193);
  }
  return FALLBACK_PALETTE[(hash >>> 0) % FALLBACK_PALETTE.length];
}

export interface CurveAnnotatedEdge extends GraphExplorerEdge {
  curveOffset: number;
}

export function annotateEdgeCurves(edges: GraphExplorerEdge[]): CurveAnnotatedEdge[] {
  const byPair = new Map<string, CurveAnnotatedEdge[]>();
  const annotated: CurveAnnotatedEdge[] = edges.map((e) => ({ ...e, curveOffset: 0 }));

  for (const edge of annotated) {
    const key = edge.source < edge.target ? `${edge.source}::${edge.target}` : `${edge.target}::${edge.source}`;
    const list = byPair.get(key) ?? [];
    list.push(edge);
    byPair.set(key, list);
  }

  byPair.forEach((group) => {
    const count = group.length;
    group.forEach((edge, idx) => {
      if (edge.source === edge.target) {
        edge.curveOffset = 52 + idx * 24;
      } else if (count === 1) {
        edge.curveOffset = 0;
      } else {
        const offset = (idx - (count - 1) / 2) * 32;
        edge.curveOffset = edge.source < edge.target ? offset : -offset;
      }
    });
  });

  return annotated;
}

export interface EdgePathGeometry {
  path: string;
  lx: number;
  ly: number;
}

export function buildEdgeGeometry(
  source: { id: string; x: number; y: number; radius: number },
  target: { id: string; x: number; y: number; radius: number },
  curveOffset: number,
): EdgePathGeometry {
  const x1 = source.x;
  const y1 = source.y;
  const x2 = target.x;
  const y2 = target.y;

  if (source.id === target.id) {
    const r = source.radius + (curveOffset || 48);
    const path = `M ${x1 + 8} ${y1 - source.radius} C ${x1 + r} ${y1 - r * 1.45}, ${x1 - r} ${y1 - r * 1.45}, ${x1 - 8} ${y1 - source.radius}`;
    return { path, lx: x1, ly: y1 - r * 1.08 };
  }

  const dx = x2 - x1;
  const dy = y2 - y1;
  const dist = Math.hypot(dx, dy) || 1;
  const ux = dx / dist;
  const uy = dy / dist;
  const r1 = source.radius + 3;
  const r2 = target.radius + 6;
  const sx = x1 + ux * r1;
  const sy = y1 + uy * r1;
  const tx = x2 - ux * r2;
  const ty = y2 - uy * r2;

  if (!curveOffset) {
    return { path: `M ${sx} ${sy} L ${tx} ${ty}`, lx: (sx + tx) / 2, ly: (sy + ty) / 2 };
  }

  const nx = -uy;
  const ny = ux;
  const cx = (sx + tx) / 2 + nx * curveOffset;
  const cy = (sy + ty) / 2 + ny * curveOffset;
  const lx = 0.25 * sx + 0.5 * cx + 0.25 * tx;
  const ly = 0.25 * sy + 0.5 * cy + 0.25 * ty;
  return { path: `M ${sx} ${sy} Q ${cx} ${cy} ${tx} ${ty}`, lx, ly };
}

export function mergeExpandedSubgraph(
  base: GraphExplorerResp,
  delta: GraphExplorerResp,
): { merged: GraphExplorerResp; addedNodes: number; addedEdges: number } {
  const nodeMap = new Map<string, GraphExplorerNode>();
  for (const n of base.nodes) nodeMap.set(n.id, n);

  let addedNodes = 0;
  for (const n of delta.nodes) {
    const existing = nodeMap.get(n.id);
    if (!existing) {
      nodeMap.set(n.id, n);
      addedNodes += 1;
    } else if (n.properties) {
      nodeMap.set(n.id, {
        ...existing,
        properties: { ...n.properties, ...(existing.properties ?? {}) },
        localPath: existing.localPath || n.localPath,
        mediaUrl: existing.mediaUrl || n.mediaUrl,
        convLid: existing.convLid || n.convLid,
        msgLid: existing.msgLid || n.msgLid,
      });
    }
  }

  const edgeKeys = new Set<string>();
  const edges: GraphExplorerEdge[] = [];
  for (const e of base.edges) {
    const k = `${e.source}->${e.target}::${e.predicate}`;
    edgeKeys.add(k);
    edges.push(e);
  }
  let addedEdges = 0;
  for (const e of delta.edges) {
    if (!nodeMap.has(e.source) || !nodeMap.has(e.target)) continue;
    const k = `${e.source}->${e.target}::${e.predicate}`;
    if (edgeKeys.has(k)) continue;
    edgeKeys.add(k);
    edges.push({ ...e, id: `exp_${edges.length + 1}_${e.id}` });
    addedEdges += 1;
  }

  return {
    merged: {
      ...base,
      nodes: Array.from(nodeMap.values()),
      edges,
    },
    addedNodes,
    addedEdges,
  };
}
