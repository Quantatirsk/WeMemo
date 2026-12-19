import {
  KnowledgeService,
  type GraphEdgeConversation,
  type GraphEdgeDetailReq,
  type GraphEdgeDetailResp,
  type GraphExplorerEdge,
  type GraphExplorerNode,
  type GraphExplorerReq,
  type GraphExplorerResp,
} from "../../../mygo";
import { mergeExpandedSubgraph } from "./presentation";

export type GraphExplorerLens = "ego" | "schema";
export type SelectedItem = { kind: "node" | "edge"; id: string } | null;

export interface GraphNotice {
  tone: "ok" | "err" | "info";
  text: string;
}

export interface GraphExplorerPort {
  graphExplorer(req: GraphExplorerReq): Promise<GraphExplorerResp>;
  graphEdgeDetail(req: GraphEdgeDetailReq): Promise<GraphEdgeDetailResp>;
}

export interface GraphNodeDetail {
  kind: "node";
  node: GraphExplorerNode;
  outgoing: Array<{ edge: GraphExplorerEdge; peer: GraphExplorerNode }>;
  incoming: Array<{ edge: GraphExplorerEdge; peer: GraphExplorerNode }>;
}

export interface GraphEdgeSelectionDetail {
  kind: "edge";
  edge: GraphExplorerEdge;
  source: GraphExplorerNode | null;
  target: GraphExplorerNode | null;
}

export type SelectedGraphDetail = GraphNodeDetail | GraphEdgeSelectionDetail | null;

export interface GraphExplorerSnapshot {
  lens: GraphExplorerLens;
  graphData: GraphExplorerResp | null;
  loading: boolean;
  expandingId: string | null;
  activeLegendTypes: string[];
  searchQuery: string;
  selected: SelectedItem;
  hoveredNodeId: string | null;
  previewEdgeId: string | null;
  simPaused: boolean;
  expandedRelKeys: Record<string, boolean>;
  expandedConvKeys: Record<string, boolean>;
  edgeDetails: Record<string, GraphEdgeDetailResp>;
  edgeDetailLoading: Record<string, boolean>;
  edgeDetailError: Record<string, string>;
}

export function edgePairKey(sourceId: string, targetId: string): string {
  return sourceId < targetId ? `${sourceId}::${targetId}` : `${targetId}::${sourceId}`;
}

export function isDrillablePair(
  a?: GraphExplorerNode | null,
  b?: GraphExplorerNode | null,
): boolean {
  if (!a || !b || a.id === b.id) return false;
  return (
    (a.kind === "person" && b.kind === "person") ||
    (a.kind === "person" && b.kind === "conv") ||
    (a.kind === "conv" && b.kind === "person")
  );
}

export function selectTypeCounts(graphData: GraphExplorerResp | null): Array<[string, number]> {
  const map = new Map<string, number>();
  for (const n of graphData?.nodes ?? []) {
    map.set(n.type, (map.get(n.type) ?? 0) + 1);
  }
  return Array.from(map.entries());
}

export function selectSearchHits(
  graphData: GraphExplorerResp | null,
  searchQuery: string,
): GraphExplorerNode[] {
  const q = searchQuery.trim().toLowerCase();
  if (!q || !graphData) return [];
  return graphData.nodes
    .filter((n) => {
      const propsText = n.properties ? Object.values(n.properties).join(" ") : "";
      return (
        n.label.toLowerCase().includes(q) ||
        n.type.toLowerCase().includes(q) ||
        propsText.toLowerCase().includes(q)
      );
    })
    .slice(0, 14);
}

export function selectSelectedDetail(
  graphData: GraphExplorerResp | null,
  selected: SelectedItem,
): SelectedGraphDetail {
  if (!selected || !graphData) return null;
  const nodeMap = new Map(graphData.nodes.map((n) => [n.id, n]));
  if (selected.kind === "node") {
    const node = nodeMap.get(selected.id);
    if (!node) return null;
    const outgoing = graphData.edges
      .filter((e) => e.source === node.id)
      .map((e) => ({ edge: e, peer: nodeMap.get(e.target) }))
      .filter((x): x is { edge: GraphExplorerEdge; peer: GraphExplorerNode } => Boolean(x.peer));
    const incoming = graphData.edges
      .filter((e) => e.target === node.id)
      .map((e) => ({ edge: e, peer: nodeMap.get(e.source) }))
      .filter((x): x is { edge: GraphExplorerEdge; peer: GraphExplorerNode } => Boolean(x.peer));
    return { kind: "node", node, outgoing, incoming };
  }
  const edge = graphData.edges.find((e) => e.id === selected.id);
  if (!edge) return null;
  return {
    kind: "edge",
    edge,
    source: nodeMap.get(edge.source) ?? null,
    target: nodeMap.get(edge.target) ?? null,
  };
}

export class GraphExplorerStore {
  private readonly port: GraphExplorerPort;
  private readonly listeners = new Set<() => void>();
  readonly posCache = new Map<string, { x: number; y: number }>();

  private reqSeq = 0;
  private edgeDetailGen = 0;
  private edgeDetailCache = new Map<string, GraphEdgeDetailResp>();
  private edgeDetailInflight = new Map<string, Promise<GraphEdgeDetailResp | null>>();
  private loadedKey = "";

  private snapshot: GraphExplorerSnapshot = {
    lens: "ego",
    graphData: null,
    loading: false,
    expandingId: null,
    activeLegendTypes: [],
    searchQuery: "",
    selected: null,
    hoveredNodeId: null,
    previewEdgeId: null,
    simPaused: false,
    expandedRelKeys: {},
    expandedConvKeys: {},
    edgeDetails: {},
    edgeDetailLoading: {},
    edgeDetailError: {},
  };

  constructor(port: GraphExplorerPort) {
    this.port = port;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  getSnapshot = (): GraphExplorerSnapshot => this.snapshot;

  private emit(patch: Partial<GraphExplorerSnapshot>): void {
    this.snapshot = { ...this.snapshot, ...patch };
    for (const cb of this.listeners) {
      cb();
    }
  }

  setLens(lens: GraphExplorerLens): void {
    if (lens === this.snapshot.lens) return;
    this.emit({ lens });
  }

  ensureLoaded(refreshTick: number): Promise<GraphNotice | null> | null {
    const key = `${this.snapshot.lens}:${refreshTick}`;
    if (this.loadedKey === key && this.snapshot.graphData) {
      return null;
    }
    return this.loadGraph(this.snapshot.lens, true, refreshTick);
  }

  async loadGraph(
    targetLens: GraphExplorerLens = this.snapshot.lens,
    resetCache = false,
    refreshTick = 0,
  ): Promise<GraphNotice | null> {
    const seq = ++this.reqSeq;
    if (resetCache) {
      this.posCache.clear();
    }
    this.emit({
      lens: targetLens,
      loading: true,
      expandingId: null,
    });
    try {
      const res = await this.port.graphExplorer({ view: targetLens });
      if (seq !== this.reqSeq) return null;
      this.edgeDetailGen += 1;
      this.edgeDetailCache.clear();
      this.edgeDetailInflight.clear();
      this.loadedKey = `${targetLens}:${refreshTick}`;
      this.emit({
        graphData: res,
        loading: false,
        selected: null,
        hoveredNodeId: null,
        previewEdgeId: null,
        activeLegendTypes: [],
        searchQuery: "",
        simPaused: false,
        expandedRelKeys: {},
        expandedConvKeys: {},
        edgeDetails: {},
        edgeDetailLoading: {},
        edgeDetailError: {},
      });
      return null;
    } catch (e) {
      if (seq !== this.reqSeq) return null;
      this.emit({ loading: false });
      return { tone: "err", text: `加载图谱失败: ${String(e)}` };
    }
  }

  async expandNode(node: GraphExplorerNode): Promise<GraphNotice | null> {
    const baseData = this.snapshot.graphData;
    if (!baseData || this.snapshot.expandingId) return null;
    const seq = ++this.reqSeq;
    this.emit({ expandingId: node.id });
    try {
      const delta = await this.port.graphExplorer({
        view: "ego",
        focusNodeId: node.id,
        limit: 16,
      });
      if (seq !== this.reqSeq) return null;
      const anchorPos = this.posCache.get(node.id) ?? { x: 0, y: 0 };
      const existingIds = new Set(baseData.nodes.map((n) => n.id));
      let newIdx = 0;
      for (const n of delta.nodes) {
        if (!existingIds.has(n.id) && !this.posCache.has(n.id)) {
          const angle = (newIdx / Math.max(1, delta.nodes.length)) * Math.PI * 2;
          this.posCache.set(n.id, {
            x: anchorPos.x + Math.cos(angle) * 140,
            y: anchorPos.y + Math.sin(angle) * 140,
          });
          newIdx += 1;
        }
      }
      const { merged, addedNodes, addedEdges } = mergeExpandedSubgraph(baseData, delta);
      if (addedNodes === 0 && addedEdges === 0) {
        this.emit({ expandingId: null });
        return { tone: "info", text: `「${node.label}」的核心关联已全部在当前画布中` };
      }
      this.emit({ graphData: merged, expandingId: null });
      return {
        tone: "ok",
        text: `已展开「${node.label}」：新增 ${addedNodes} 个节点、${addedEdges} 条关系`,
      };
    } catch (e) {
      if (seq !== this.reqSeq) return null;
      this.emit({ expandingId: null });
      return { tone: "err", text: `展开关联失败: ${String(e)}` };
    }
  }

  projectConversations(
    srcNode: GraphExplorerNode,
    dstNode: GraphExplorerNode,
    convs: GraphEdgeConversation[],
  ): GraphNotice | null {
    const graphData = this.snapshot.graphData;
    if (!graphData || convs.length === 0) return null;
    const groups = convs.filter((c) => c.category !== "dm").slice(0, 8);
    const targets = groups.length > 0 ? groups : convs.slice(0, 6);
    if (targets.length === 0) return null;

    const p1 = this.posCache.get(srcNode.id) ?? { x: 0, y: 0 };
    const p2 = this.posCache.get(dstNode.id) ?? { x: 140, y: 0 };
    const mx = (p1.x + p2.x) / 2;
    const my = (p1.y + p2.y) / 2;
    const dx = p2.x - p1.x;
    const dy = p2.y - p1.y;
    const len = Math.hypot(dx, dy) || 1;
    const nx = -dy / len;
    const ny = dx / len;

    const deltaNodes: GraphExplorerNode[] = [];
    const deltaEdges: GraphExplorerEdge[] = [];
    const existingIds = new Set(graphData.nodes.map((n) => n.id));
    let seedIdx = 0;

    for (const c of targets) {
      const cidNodeId = `conv:${c.convLid}`;
      const shortTitle =
        c.convTitle.length > 20 ? `${c.convTitle.slice(0, 20)}…` : c.convTitle;
      deltaNodes.push({
        id: cidNodeId,
        label: shortTitle,
        type: c.category === "dm" ? "私聊会话" : "高频群聊",
        kind: "conv",
        convLid: c.convLid,
        expandable: true,
        properties: {
          会话名称: c.convTitle,
          共同对话段: String(c.episodeCount),
          ...(c.lastTimeText ? { 最近活跃: c.lastTimeText } : {}),
        },
      });
      if (!existingIds.has(cidNodeId) && !this.posCache.has(cidNodeId)) {
        const offset = (seedIdx - (targets.length - 1) / 2) * 58;
        this.posCache.set(cidNodeId, {
          x: mx + nx * offset,
          y: my + ny * offset,
        });
        seedIdx += 1;
      }
      const edgeLabel = `共同 ${c.episodeCount} 段`;
      deltaEdges.push({
        id: `ge_proj_${srcNode.id}_${cidNodeId}`,
        source: srcNode.id,
        target: cidNodeId,
        predicate: edgeLabel,
        weight: c.episodeCount,
      });
      deltaEdges.push({
        id: `ge_proj_${dstNode.id}_${cidNodeId}`,
        source: dstNode.id,
        target: cidNodeId,
        predicate: edgeLabel,
        weight: c.episodeCount,
      });
    }

    const deltaResp: GraphExplorerResp = {
      ...graphData,
      nodes: deltaNodes,
      edges: deltaEdges,
    };
    const { merged, addedNodes, addedEdges } = mergeExpandedSubgraph(graphData, deltaResp);
    if (addedNodes === 0 && addedEdges === 0) {
      return { tone: "info", text: "这些共同会话节点已全部在当前画布中" };
    }
    this.emit({ graphData: merged });
    return {
      tone: "ok",
      text: `已将 ${addedNodes} 个共同会话投射到画布（新增 ${addedEdges} 条关联）`,
    };
  }

  async loadEdgeDetail(sourceId: string, targetId: string): Promise<GraphEdgeDetailResp | null> {
    const key = edgePairKey(sourceId, targetId);
    const cached = this.edgeDetailCache.get(key);
    if (cached) {
      if (!this.snapshot.edgeDetails[key]) {
        this.emit({
          edgeDetails: { ...this.snapshot.edgeDetails, [key]: cached },
        });
      }
      return cached;
    }

    const inflight = this.edgeDetailInflight.get(key);
    if (inflight) return inflight;

    const gen = this.edgeDetailGen;
    this.emit({
      edgeDetailLoading: { ...this.snapshot.edgeDetailLoading, [key]: true },
      edgeDetailError: { ...this.snapshot.edgeDetailError, [key]: "" },
    });

    const req = this.port
      .graphEdgeDetail({ sourceId, targetId, limit: 30 })
      .then((res) => {
        if (gen !== this.edgeDetailGen) return null;
        this.edgeDetailCache.set(key, res);
        this.emit({
          edgeDetails: { ...this.snapshot.edgeDetails, [key]: res },
          edgeDetailLoading: { ...this.snapshot.edgeDetailLoading, [key]: false },
        });
        return res;
      })
      .catch((e) => {
        if (gen !== this.edgeDetailGen) return null;
        this.emit({
          edgeDetailError: { ...this.snapshot.edgeDetailError, [key]: String(e) },
          edgeDetailLoading: { ...this.snapshot.edgeDetailLoading, [key]: false },
        });
        return null;
      })
      .finally(() => {
        if (this.edgeDetailInflight.get(key) === req) {
          this.edgeDetailInflight.delete(key);
        }
      });

    this.edgeDetailInflight.set(key, req);
    return req;
  }

  selectItem(item: SelectedItem): void {
    this.emit({
      selected: item,
      previewEdgeId: null,
    });
    if (item?.kind === "edge" && this.snapshot.lens === "ego") {
      const detail = selectSelectedDetail(this.snapshot.graphData, item);
      if (detail?.kind === "edge" && isDrillablePair(detail.source, detail.target)) {
        void this.loadEdgeDetail(detail.edge.source, detail.edge.target);
      }
    }
  }

  toggleRelExpand(sourceId: string, targetId: string): void {
    const key = edgePairKey(sourceId, targetId);
    const nextOpen = !this.snapshot.expandedRelKeys[key];
    this.emit({
      expandedRelKeys: { ...this.snapshot.expandedRelKeys, [key]: nextOpen },
    });
    if (nextOpen) {
      void this.loadEdgeDetail(sourceId, targetId);
    }
  }

  toggleConvExpand(convKey: string): void {
    this.emit({
      expandedConvKeys: {
        ...this.snapshot.expandedConvKeys,
        [convKey]: !this.snapshot.expandedConvKeys[convKey],
      },
    });
  }

  setHoveredNode(id: string | null): void {
    if (this.snapshot.hoveredNodeId === id) return;
    this.emit({ hoveredNodeId: id });
  }

  setPreviewEdge(id: string | null): void {
    if (this.snapshot.previewEdgeId === id) return;
    this.emit({ previewEdgeId: id });
  }

  toggleLegendType(type: string): void {
    const cur = this.snapshot.activeLegendTypes;
    const next = cur.includes(type) ? cur.filter((x) => x !== type) : [...cur, type];
    this.emit({ activeLegendTypes: next });
  }

  setSearchQuery(q: string): void {
    if (this.snapshot.searchQuery === q) return;
    this.emit({ searchQuery: q });
  }

  toggleSimPaused(): boolean {
    const next = !this.snapshot.simPaused;
    this.emit({ simPaused: next });
    return next;
  }
}

export function createGraphExplorerPort(): GraphExplorerPort {
  return {
    graphExplorer: (req) => KnowledgeService.graphExplorer(req),
    graphEdgeDetail: (req) => KnowledgeService.graphEdgeDetail(req),
  };
}

export function createGraphExplorerStore(
  port: GraphExplorerPort = createGraphExplorerPort(),
): GraphExplorerStore {
  return new GraphExplorerStore(port);
}
