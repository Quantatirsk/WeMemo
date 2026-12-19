import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { drag as d3Drag } from "d3-drag";
import { select as d3Select } from "d3-selection";
import "d3-transition";
import { zoom as d3Zoom, zoomIdentity, type ZoomBehavior } from "d3-zoom";
import {
  ChevronDown,
  ChevronUp,
  Crosshair,
  ExternalLink,
  GitBranch,
  Loader2,
  Maximize2,
  MessageSquare,
  Minimize2,
  Network,
  Pause,
  Play,
  PlusCircle,
  RefreshCw,
  Search,
  User,
  X,
  ZoomIn,
  ZoomOut,
} from "lucide-react";

import {
  NativeService,
  type GraphExplorerEdge,
  type GraphExplorerNode,
  type GraphExplorerResp,
  type Status as KGStatus,
} from "../../../mygo";
import { useLatestSeq } from "../../../lib/latestSeq";
import type { PreviewTarget } from "../../../lib/previewTypes";
import { attachGraphLayoutWorker, type GraphLayoutHandle } from "./graphLayoutWorker";
import { createSimulation, type PhysicsNode } from "./layout";
import {
  annotateEdgeCurves,
  buildEdgeGeometry,
  getGraphNodeColor,
  mergeExpandedSubgraph,
  type CurveAnnotatedEdge,
} from "./presentation";

export type GraphExplorerLens = "ego" | "schema";

export interface GraphExplorerPanelProps {
  active?: boolean;
  status: KGStatus | null;
  refreshTick?: number;
  onOpenSettings: () => void;
  onStartSync: () => void;
  onCancelSync: () => void;
  onJumpToMessage: (convLid: string, msgLid: string) => void;
  onPreviewFile?: (target: PreviewTarget) => void;
  onSelectUser?: (uid: string) => void;
  onNotice: (notice: { tone: "ok" | "err" | "info"; text: string } | null) => void;
}

interface PositionedNode extends PhysicsNode {
  raw: GraphExplorerNode;
  color: string;
  degree: number;
}

type SelectedItem = { kind: "node" | "edge"; id: string } | null;

export function GraphExplorerPanel({
  active = true,
  status,
  refreshTick = 0,
  onOpenSettings,
  onStartSync,
  onCancelSync,
  onJumpToMessage,
  onPreviewFile,
  onSelectUser,
  onNotice,
}: GraphExplorerPanelProps) {
  const [lens, setLens] = useState<GraphExplorerLens>("ego");
  const [graphData, setGraphData] = useState<GraphExplorerResp | null>(null);
  const [loading, setLoading] = useState(false);
  const [expandingId, setExpandingId] = useState<string | null>(null);

  const [overviewTab, setOverviewTab] = useState<"types" | "search">("types");
  const [overviewCollapsed, setOverviewCollapsed] = useState(false);
  const [activeLegendTypes, setActiveLegendTypes] = useState<string[]>([]);
  const [searchQuery, setSearchQuery] = useState("");
  const [selected, setSelected] = useState<SelectedItem>(null);
  const [hoveredNodeId, setHoveredNodeId] = useState<string | null>(null);
  const [previewEdgeId, setPreviewEdgeId] = useState<string | null>(null);
  const [simPaused, setSimPaused] = useState(false);
  const [isFullscreen, setIsFullscreen] = useState(false);

  const stageRef = useRef<HTMLDivElement>(null);
  const svgRef = useRef<SVGSVGElement>(null);
  const viewportRef = useRef<SVGGElement>(null);
  const edgesLayerRef = useRef<SVGGElement>(null);
  const edgeLabelsLayerRef = useRef<SVGGElement>(null);
  const nodesLayerRef = useRef<SVGGElement>(null);

  const zoomRef = useRef<ZoomBehavior<SVGSVGElement, unknown> | null>(null);
  const layoutHandleRef = useRef<GraphLayoutHandle | null>(null);
  const fallbackSimRef = useRef<ReturnType<typeof createSimulation> | null>(null);
  const nodesRef = useRef<PositionedNode[]>([]);
  const edgesRef = useRef<CurveAnnotatedEdge[]>([]);
  const posCacheRef = useRef<Map<string, { x: number; y: number }>>(new Map());
  const edgeGeomCacheRef = useRef<Map<string, { path: string; lx: number; ly: number }>>(new Map());
  const visibleEdgeLabelsRef = useRef<Set<string> | "all">(new Set());
  const isDraggingRef = useRef(false);
  const simPausedRef = useRef(false);
  simPausedRef.current = simPaused;

  const loadedKeyRef = useRef("");
  const reqSeq = useLatestSeq();

  const isModelConfigured = Boolean(
    status?.config?.enabled &&
      ((status.config.embedMode || "local") === "local"
        ? status.localAi?.ready
        : Boolean(status.config.endpoint)),
  );
  const hasIndexed = status?.state === "ready" && (status?.counts.episodes ?? 0) > 0;
  const isSyncing = Boolean(status?.sync?.running);
  const isPaused = !isSyncing && status?.sync?.stage === "paused";

  const loadGraph = useCallback(
    async (targetLens: GraphExplorerLens, resetCache = false) => {
      const ticket = reqSeq.next();
      setLoading(true);
      setExpandingId(null);
      if (resetCache) {
        posCacheRef.current.clear();
      }
      try {
        const res = await NativeService.getKGGraphExplorer({
          view: targetLens,
        });
        if (!ticket.isCurrent()) return;
        setGraphData(res);
        setSelected(null);
        setHoveredNodeId(null);
        setPreviewEdgeId(null);
        setActiveLegendTypes([]);
        setSearchQuery("");
        setSimPaused(false);
        loadedKeyRef.current = `${targetLens}:${refreshTick}`;
      } catch (e) {
        if (ticket.isCurrent()) {
          onNotice({ tone: "err", text: `加载图谱失败: ${String(e)}` });
        }
      } finally {
        if (ticket.isCurrent()) {
          setLoading(false);
        }
      }
    },
    [reqSeq, refreshTick, onNotice],
  );

  useEffect(() => {
    if (!active || !hasIndexed) return;
    const key = `${lens}:${refreshTick}`;
    if (loadedKeyRef.current === key && graphData) return;
    void loadGraph(lens, true);
  }, [active, hasIndexed, lens, refreshTick, graphData, loadGraph]);

  // Escape exits fullscreen first, then clears selection
  useEffect(() => {
    if (!active) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (isFullscreen) {
        setIsFullscreen(false);
      } else if (selected) {
        setSelected(null);
        setPreviewEdgeId(null);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [active, isFullscreen, selected]);

  const fitView = useCallback((animate = true) => {
    const svgEl = svgRef.current;
    const stageEl = stageRef.current;
    const zb = zoomRef.current;
    const curNodes = nodesRef.current;
    if (!svgEl || !stageEl || !zb || curNodes.length === 0) return;

    const w = stageEl.clientWidth || 960;
    const h = stageEl.clientHeight || 620;
    let minX = Infinity;
    let maxX = -Infinity;
    let minY = Infinity;
    let maxY = -Infinity;
    for (const n of curNodes) {
      const r = n.radius + 32;
      const nx = n.x ?? 0;
      const ny = n.y ?? 0;
      if (nx - r < minX) minX = nx - r;
      if (nx + r > maxX) maxX = nx + r;
      if (ny - r < minY) minY = ny - r;
      if (ny + r > maxY) maxY = ny + r;
    }
    const bw = Math.max(120, maxX - minX);
    const bh = Math.max(120, maxY - minY);
    const pad = 64;
    const scale = Math.min(1.22, Math.max(0.18, Math.min((w - pad * 2) / bw, (h - pad * 2) / bh)));
    const tx = w / 2 - ((minX + maxX) / 2) * scale;
    const ty = h / 2 - ((minY + maxY) / 2) * scale;
    const t = zoomIdentity.translate(tx, ty).scale(scale);
    const sel = d3Select(svgEl);
    if (animate) {
      sel.transition().duration(360).call(zb.transform, t);
    } else {
      sel.call(zb.transform, t);
    }
  }, []);

  const focusNode = useCallback((nodeId: string) => {
    const svgEl = svgRef.current;
    const stageEl = stageRef.current;
    const zb = zoomRef.current;
    const target = nodesRef.current.find((n) => n.id === nodeId);
    if (!svgEl || !stageEl || !zb || !target) return;
    const w = stageEl.clientWidth || 960;
    const h = stageEl.clientHeight || 620;
    const scale = 1.18;
    const tx = w / 2 - (target.x ?? 0) * scale;
    const ty = h / 2 - (target.y ?? 0) * scale;
    d3Select(svgEl)
      .transition()
      .duration(340)
      .call(zb.transform, zoomIdentity.translate(tx, ty).scale(scale));
  }, []);

  // Re-fit smoothly when toggling fullscreen
  useEffect(() => {
    if (!graphData) return;
    const timer = window.setTimeout(() => fitView(true), 60);
    return () => window.clearTimeout(timer);
  }, [isFullscreen, graphData, fitView]);

  const applyVisualStates = useCallback(() => {
    const nodesLayerEl = nodesLayerRef.current;
    const edgesLayerEl = edgesLayerRef.current;
    const edgeLabelsEl = edgeLabelsLayerRef.current;
    if (!nodesLayerEl || !edgesLayerEl || !edgeLabelsEl) return;

    const curNodes = nodesRef.current;
    const curEdges = edgesRef.current;
    const focusNodeId = hoveredNodeId || (selected?.kind === "node" ? selected.id : null);
    const focusEdgeId = previewEdgeId || (selected?.kind === "edge" ? selected.id : null);
    const legendSet = new Set(activeLegendTypes);
    const hasLegend = legendSet.size > 0;
    const q = searchQuery.trim().toLowerCase();
    const hasSearch = q.length > 0;

    const connectedEdges = new Set<string>();
    const neighborNodes = new Set<string>();
    if (focusNodeId) {
      neighborNodes.add(focusNodeId);
      for (const e of curEdges) {
        if (e.source === focusNodeId || e.target === focusNodeId) {
          connectedEdges.add(e.id);
          neighborNodes.add(e.source);
          neighborNodes.add(e.target);
        }
      }
    }
    if (focusEdgeId) {
      const fe = curEdges.find((e) => e.id === focusEdgeId);
      if (fe) {
        connectedEdges.add(fe.id);
        neighborNodes.add(fe.source);
        neighborNodes.add(fe.target);
      }
    }

    const searchNodes = new Set<string>();
    if (hasSearch) {
      for (const n of curNodes) {
        const propsText = n.raw.properties ? Object.values(n.raw.properties).join(" ") : "";
        if (
          n.raw.label.toLowerCase().includes(q) ||
          n.raw.type.toLowerCase().includes(q) ||
          propsText.toLowerCase().includes(q)
        ) {
          searchNodes.add(n.id);
        }
      }
    }

    const nodeById = new Map(curNodes.map((n) => [n.id, n]));

    d3Select(nodesLayerEl)
      .selectAll<SVGGElement, PositionedNode>("g.kg-node")
      .each(function (d) {
        const isSel = selected?.kind === "node" && selected.id === d.id;
        const isHov = hoveredNodeId === d.id;
        const isLegendMatch = legendSet.has(d.raw.type);
        const isSearchMatch = searchNodes.has(d.id);

        let visible = true;
        if (focusEdgeId) visible = neighborNodes.has(d.id);
        else if (focusNodeId) visible = neighborNodes.has(d.id);
        else if (hasSearch) visible = isSearchMatch;
        else if (hasLegend) visible = isLegendMatch;

        const grp = d3Select(this);
        grp.style("opacity", visible ? "1" : "0.14");
        grp.select("circle.kg-node-halo").attr("opacity", isSel || isHov || isSearchMatch ? 0.24 : 0);
        grp
          .select("circle.kg-node-circle")
          .attr("stroke", isSel ? "#0f172a" : "#ffffff")
          .attr("stroke-width", isSel ? 3.2 : 2.2);
      });

    d3Select(edgesLayerEl)
      .selectAll<SVGPathElement, CurveAnnotatedEdge>("path.kg-edge")
      .each(function (d) {
        const sNode = nodeById.get(d.source);
        const tNode = nodeById.get(d.target);
        const isFocus = focusEdgeId
          ? d.id === focusEdgeId
          : focusNodeId
            ? connectedEdges.has(d.id)
            : false;
        const legendMatch =
          !hasLegend ||
          Boolean((sNode && legendSet.has(sNode.raw.type)) || (tNode && legendSet.has(tNode.raw.type)));
        const searchMatch = !hasSearch || searchNodes.has(d.source) || searchNodes.has(d.target);
        const activeEdge = focusEdgeId || focusNodeId ? isFocus : legendMatch && searchMatch;

        d3Select(this)
          .attr("stroke", isFocus ? "#2563eb" : "#94a3b8")
          .attr("stroke-width", isFocus ? 2.4 : 1.45)
          .attr("marker-end", isFocus ? "url(#kg-arrow-focus)" : "url(#kg-arrow-normal)")
          .style("opacity", activeEdge ? (isFocus ? "0.98" : "0.58") : "0.07");
      });

    const shownLabels = lens === "schema" ? ("all" as const) : new Set<string>();
    d3Select(edgeLabelsEl)
      .selectAll<SVGGElement, CurveAnnotatedEdge>("g.kg-edge-label")
      .each(function (d) {
        const showLabel =
          lens === "schema" ||
          (focusEdgeId != null && d.id === focusEdgeId) ||
          (focusNodeId != null && connectedEdges.has(d.id));
        const grp = d3Select(this);
        grp.style("opacity", showLabel ? "1" : "0");
        if (showLabel) {
          if (shownLabels !== "all") shownLabels.add(d.id);
          const g = edgeGeomCacheRef.current.get(d.id);
          if (g) {
            grp.attr("transform", `translate(${g.lx},${g.ly})`);
            const w = Math.max(28, d.predicate.length * 7.2 + 12);
            grp.select("rect").attr("x", -w / 2).attr("y", -8.5).attr("width", w).attr("height", 17);
          }
        }
      });
    visibleEdgeLabelsRef.current = shownLabels;
  }, [hoveredNodeId, selected, previewEdgeId, activeLegendTypes, searchQuery, lens]);

  const applyVisualStatesRef = useRef(applyVisualStates);
  applyVisualStatesRef.current = applyVisualStates;

  useEffect(() => {
    applyVisualStates();
  }, [applyVisualStates]);

  // Build SVG elements + attach MetaWiki Web Worker physics whenever graphData changes
  useEffect(() => {
    const svgEl = svgRef.current;
    const vpEl = viewportRef.current;
    const edgesLayerEl = edgesLayerRef.current;
    const edgeLabelsEl = edgeLabelsLayerRef.current;
    const nodesLayerEl = nodesLayerRef.current;
    if (!svgEl || !vpEl || !edgesLayerEl || !edgeLabelsEl || !nodesLayerEl) return;

    layoutHandleRef.current?.dispose();
    layoutHandleRef.current = null;
    fallbackSimRef.current?.stop();
    fallbackSimRef.current = null;

    const svgSel = d3Select(svgEl);
    if (!zoomRef.current) {
      const zb = d3Zoom<SVGSVGElement, unknown>()
        .scaleExtent([0.14, 3.2])
        .on("zoom", (event) => {
          d3Select(vpEl).attr("transform", event.transform.toString());
        });
      zoomRef.current = zb;
      svgSel.call(zb).on("dblclick.zoom", null);
    }

    if (!graphData || graphData.nodes.length === 0) {
      d3Select(edgesLayerEl).selectAll("*").remove();
      d3Select(edgeLabelsEl).selectAll("*").remove();
      d3Select(nodesLayerEl).selectAll("*").remove();
      nodesRef.current = [];
      edgesRef.current = [];
      return;
    }

    const deg = new Map<string, number>();
    for (const e of graphData.edges) {
      deg.set(e.source, (deg.get(e.source) ?? 0) + 1);
      deg.set(e.target, (deg.get(e.target) ?? 0) + 1);
    }

    const prevPos = posCacheRef.current;
    const isSchema = graphData.view === "schema";
    const isDense = graphData.nodes.length > 100;
    const positioned: PositionedNode[] = graphData.nodes.map((n, i) => {
      const d = deg.get(n.id) ?? 1;
      const isHero = n.type === "核心本人" || isSchema;
      const radius = isHero
        ? 22
        : isDense
          ? Math.min(17, 8.5 + Math.sqrt(d) * 1.9)
          : Math.min(20, 11 + Math.sqrt(d) * 2.4);
      const cached = prevPos.get(n.id);
      const angle = (i / Math.max(1, graphData.nodes.length)) * Math.PI * 2;
      const ring = isHero ? 0 : (isDense ? 240 : 185) + (i % 5) * 62;
      return {
        id: n.id,
        raw: n,
        color: getGraphNodeColor(n.type),
        radius,
        degree: d,
        x: cached ? cached.x : Math.cos(angle) * ring,
        y: cached ? cached.y : Math.sin(angle) * ring,
      };
    });
    const curvedEdges = annotateEdgeCurves(graphData.edges);
    const nodeById = new Map(positioned.map((n) => [n.id, n]));

    nodesRef.current = positioned;
    edgesRef.current = curvedEdges;

    const edgesSel = d3Select(edgesLayerEl)
      .selectAll<SVGPathElement, CurveAnnotatedEdge>("path.kg-edge")
      .data(curvedEdges, (d) => d.id)
      .join("path")
      .attr("class", "kg-edge")
      .attr("fill", "none")
      .style("cursor", "pointer")
      .on("click", (event, d) => {
        event.stopPropagation();
        setSelected({ kind: "edge", id: d.id });
        setPreviewEdgeId(null);
      });

    const labelsSel = d3Select(edgeLabelsEl)
      .selectAll<SVGGElement, CurveAnnotatedEdge>("g.kg-edge-label")
      .data(curvedEdges, (d) => d.id)
      .join((enter) => {
        const g = enter.append("g").attr("class", "kg-edge-label").style("pointer-events", "none");
        g.append("rect")
          .attr("rx", 4)
          .attr("ry", 4)
          .attr("fill", "rgba(255,255,255,0.92)")
          .attr("stroke", "rgba(203,213,225,0.85)")
          .attr("stroke-width", 0.75);
        g.append("text")
          .attr("font-size", 10)
          .attr("fill", "#475569")
          .attr("text-anchor", "middle")
          .attr("dominant-baseline", "central")
          .style("user-select", "none");
        return g;
      });
    labelsSel.select("text").text((d) => d.predicate);

    const nodesSel = d3Select(nodesLayerEl)
      .selectAll<SVGGElement, PositionedNode>("g.kg-node")
      .data(positioned, (d) => d.id)
      .join((enter) => {
        const g = enter.append("g").attr("class", "kg-node").style("cursor", "pointer");
        g.append("circle").attr("class", "kg-node-halo").attr("opacity", 0);
        g.append("circle")
          .attr("class", "kg-node-circle")
          .attr("stroke", "#ffffff")
          .attr("stroke-width", 2.2)
          .attr("filter", "url(#kg-node-shadow)");
        g.append("text")
          .attr("class", "kg-node-label")
          .attr("font-size", 11.5)
          .attr("font-weight", 600)
          .attr("fill", "#1e293b")
          .attr("text-anchor", "middle")
          .style("pointer-events", "none")
          .style("user-select", "none")
          .style("paint-order", "stroke")
          .style("stroke", "rgba(255,255,255,0.94)")
          .style("stroke-width", "3.5px")
          .style("stroke-linejoin", "round");
        return g;
      });

    nodesSel.select("circle.kg-node-halo").attr("r", (d) => d.radius + 7).attr("fill", (d) => d.color);
    nodesSel
      .select("circle.kg-node-circle")
      .attr("r", (d) => d.radius)
      .attr("fill", (d) => d.color)
      .attr("filter", isDense ? null : "url(#kg-node-shadow)");
    nodesSel
      .select("text.kg-node-label")
      .attr("font-size", isDense ? 10.5 : 11.5)
      .attr("dy", (d) => d.radius + (isDense ? 12 : 14))
      .text((d) => d.raw.label);

    nodesSel
      .on("mouseenter", (_, d) => {
        if (isDraggingRef.current) return;
        setHoveredNodeId(d.id);
      })
      .on("mouseleave", () => {
        setHoveredNodeId(null);
      })
      .on("click", (event, d) => {
        event.stopPropagation();
        setSelected({ kind: "node", id: d.id });
        setPreviewEdgeId(null);
      });

    const geomCache = edgeGeomCacheRef.current;
    geomCache.clear();
    const paintFrame = () => {
      for (const n of positioned) {
        posCacheRef.current.set(n.id, { x: n.x ?? 0, y: n.y ?? 0 });
      }
      edgesSel.each(function (e) {
        const s = nodeById.get(e.source);
        const t = nodeById.get(e.target);
        if (!s || !t) return;
        const g = buildEdgeGeometry(
          { id: s.id, x: s.x ?? 0, y: s.y ?? 0, radius: s.radius },
          { id: t.id, x: t.x ?? 0, y: t.y ?? 0, radius: t.radius },
          e.curveOffset,
        );
        geomCache.set(e.id, g);
        d3Select(this).attr("d", g.path);
      });
      const visLabels = visibleEdgeLabelsRef.current;
      if (visLabels === "all" || visLabels.size > 0) {
        labelsSel.each(function (e) {
          if (visLabels !== "all" && !visLabels.has(e.id)) return;
          const g = geomCache.get(e.id);
          if (!g) return;
          const grp = d3Select(this);
          grp.attr("transform", `translate(${g.lx},${g.ly})`);
          const w = Math.max(28, e.predicate.length * 7.2 + 12);
          grp.select("rect").attr("x", -w / 2).attr("y", -8.5).attr("width", w).attr("height", 17);
        });
      }
      nodesSel.attr("transform", (d) => `translate(${d.x ?? 0},${d.y ?? 0})`);
    };

    const dragBehavior = d3Drag<SVGGElement, PositionedNode>()
      .on("start", (event, d) => {
        isDraggingRef.current = true;
        d.x = event.x;
        d.y = event.y;
        d.fx = event.x;
        d.fy = event.y;
        d3Select(edgeLabelsEl).style("pointer-events", "none");
        if (!simPausedRef.current) {
          layoutHandleRef.current?.drag("drag-start", d);
          fallbackSimRef.current?.alphaTarget(0.12).restart();
        }
      })
      .on("drag", (event, d) => {
        d.x = event.x;
        d.y = event.y;
        d.fx = event.x;
        d.fy = event.y;
        if (!simPausedRef.current) {
          layoutHandleRef.current?.drag("drag-move", d);
        }
        paintFrame();
      })
      .on("end", (event, d) => {
        isDraggingRef.current = false;
        d.fx = null;
        d.fy = null;
        if (!simPausedRef.current) {
          layoutHandleRef.current?.drag("drag-end", d);
          fallbackSimRef.current?.alphaTarget(0);
        }
        if (event.sourceEvent) {
          paintFrame();
        }
      });

    nodesSel.call(dragBehavior);

    const linkDistance = isSchema ? 215 : isDense ? 132 : 165;
    const chargeStrength = isSchema ? -1150 : isDense ? -460 : -740;
    const shouldAutoFit = prevPos.size === 0;
    let firstFramePainted = false;

    const startInThreadFallback = () => {
      const sim = createSimulation(
        {
          nodeIds: positioned.map((n) => n.id),
          radii: positioned.map((n) => n.radius),
          edges: curvedEdges.map((e) => ({ source: e.source, target: e.target })),
          linkDistance,
          chargeStrength,
        },
        positioned.map(({ x, y }) => ({ x, y })),
      );
      for (let i = 0; i < 85; i += 1) sim.tick();
      const simNodes = sim.nodes();
      for (let i = 0; i < positioned.length; i += 1) {
        positioned[i].x = simNodes[i].x;
        positioned[i].y = simNodes[i].y;
      }
      paintFrame();
      if (shouldAutoFit) fitView(false);
      applyVisualStatesRef.current();
      sim.on("tick", () => {
        const sn = sim.nodes();
        for (let i = 0; i < positioned.length; i += 1) {
          if (positioned[i].fx == null) {
            positioned[i].x = sn[i].x;
            positioned[i].y = sn[i].y;
          }
        }
        paintFrame();
      });
      if (!simPausedRef.current) sim.alpha(0.15).restart();
      fallbackSimRef.current = sim;
    };

    try {
      const worker = new Worker(new URL("./layout.worker.ts", import.meta.url), { type: "module" });
      layoutHandleRef.current = attachGraphLayoutWorker(
        worker,
        positioned,
        curvedEdges.map((e) => ({ source: e.source, target: e.target })),
        {
          animate: !simPausedRef.current,
          linkDistance,
          chargeStrength,
          prewarmTicks: prevPos.size > 0 ? 30 : isDense ? 125 : 90,
        },
        () => {
          paintFrame();
          if (!firstFramePainted) {
            firstFramePainted = true;
            if (shouldAutoFit) fitView(false);
            applyVisualStatesRef.current();
          }
        },
        () => {
          layoutHandleRef.current = null;
          startInThreadFallback();
        },
      );
    } catch {
      startInThreadFallback();
    }

    return () => {
      layoutHandleRef.current?.dispose();
      layoutHandleRef.current = null;
      fallbackSimRef.current?.stop();
      fallbackSimRef.current = null;
    };
  }, [graphData, fitView]);

  const handleTogglePause = () => {
    setSimPaused((prev) => {
      const next = !prev;
      if (next) {
        layoutHandleRef.current?.stop();
        fallbackSimRef.current?.stop();
      } else {
        layoutHandleRef.current?.resume();
        fallbackSimRef.current?.alpha(0.2).restart();
      }
      return next;
    });
  };

  const handleZoomBy = (factor: number) => {
    const svgEl = svgRef.current;
    const zb = zoomRef.current;
    if (!svgEl || !zb) return;
    d3Select(svgEl).transition().duration(220).call(zb.scaleBy, factor);
  };

  const handleExpandNode = async (node: GraphExplorerNode) => {
    if (!graphData || expandingId) return;
    const ticket = reqSeq.next();
    const baseData = graphData;
    setExpandingId(node.id);
    try {
      const delta = await NativeService.getKGGraphExplorer({
        view: "ego",
        focusNodeId: node.id,
        limit: 16,
      });
      if (!ticket.isCurrent()) return;
      // Seed new nodes around the clicked node so expansion radiates smoothly
      const anchorPos = posCacheRef.current.get(node.id) ?? { x: 0, y: 0 };
      const existingIds = new Set(baseData.nodes.map((n) => n.id));
      let newIdx = 0;
      for (const n of delta.nodes) {
        if (!existingIds.has(n.id) && !posCacheRef.current.has(n.id)) {
          const angle = (newIdx / Math.max(1, delta.nodes.length)) * Math.PI * 2;
          posCacheRef.current.set(n.id, {
            x: anchorPos.x + Math.cos(angle) * 140,
            y: anchorPos.y + Math.sin(angle) * 140,
          });
          newIdx += 1;
        }
      }
      const { merged, addedNodes, addedEdges } = mergeExpandedSubgraph(baseData, delta);
      if (addedNodes === 0 && addedEdges === 0) {
        onNotice({ tone: "info", text: `「${node.label}」的核心关联已全部在当前画布中` });
      } else {
        setGraphData(merged);
        onNotice({
          tone: "ok",
          text: `已展开「${node.label}」：新增 ${addedNodes} 个节点、${addedEdges} 条关系`,
        });
      }
    } catch (e) {
      if (ticket.isCurrent()) {
        onNotice({ tone: "err", text: `展开关联失败: ${String(e)}` });
      }
    } finally {
      if (ticket.isCurrent()) {
        setExpandingId(null);
      }
    }
  };

  const handleOpenAsset = (node: GraphExplorerNode) => {
    if (node.localPath) {
      if (onPreviewFile && node.mediaUrl) {
        onPreviewFile({
          fileName: node.fileName || node.label,
          mediaUrl: node.mediaUrl,
          localPath: node.localPath,
          ext: node.fileExt,
        });
        return;
      }
      void NativeService.openLocalFile(node.localPath).catch((e) => {
        onNotice({ tone: "err", text: `无法打开文件: ${String(e)}` });
      });
      return;
    }
    if (node.convLid) {
      onJumpToMessage(node.convLid, node.msgLid || "");
    }
  };

  const typeCounts = useMemo(() => {
    const map = new Map<string, number>();
    for (const n of graphData?.nodes ?? []) {
      map.set(n.type, (map.get(n.type) ?? 0) + 1);
    }
    return Array.from(map.entries());
  }, [graphData?.nodes]);

  const searchHits = useMemo(() => {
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
  }, [searchQuery, graphData]);

  const selectedDetail = useMemo(() => {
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
      return { kind: "node" as const, node, outgoing, incoming };
    }
    const edge = graphData.edges.find((e) => e.id === selected.id);
    if (!edge) return null;
    return {
      kind: "edge" as const,
      edge,
      source: nodeMap.get(edge.source) ?? null,
      target: nodeMap.get(edge.target) ?? null,
    };
  }, [selected, graphData]);

  if (status === null) {
    return (
      <div className="h-full w-full flex items-center justify-center gap-2 text-[12.5px] text-[#6b7280]">
        <Loader2 className="w-4 h-4 animate-spin text-[#2683f5]" />
        <span>正在加载图谱…</span>
      </div>
    );
  }

  if (!hasIndexed) {
    return (
      <div className="max-w-5xl mx-auto px-6 py-5">
        {isSyncing ? (
          <div className="rounded-xl border border-[#e5e7eb] bg-white px-8 py-14 text-center space-y-4 max-w-xl mx-auto mt-6">
            <div className="w-11 h-11 mx-auto rounded-full bg-[#eff6ff] text-[#2683f5] flex items-center justify-center">
              <Loader2 className="w-5 h-5 animate-spin" />
            </div>
            <div className="space-y-1">
              <div className="text-[15px] font-semibold text-[#111827]">正在构建关系图谱…</div>
              <p className="text-[12.5px] text-[#6b7280]">
                {status.sync.stageLabel || "正在构建索引"}
                {status.sync.detail ? ` · ${status.sync.detail}` : ""}
              </p>
            </div>
            <div className="max-w-xs mx-auto space-y-1.5">
              <div className="h-2 rounded-full bg-[#e5e7eb] overflow-hidden">
                <div
                  className="h-full bg-[#2683f5] transition-all duration-300"
                  style={{ width: `${Math.max(4, Math.min(100, status.sync.percent ?? 0))}%` }}
                />
              </div>
              <div className="text-[11.5px] text-[#6b7280] tabular-nums">
                {status.sync.total ? `${status.sync.done} / ${status.sync.total} · ` : ""}
                {status.sync.percent ?? 0}%{status.sync.etaText ? ` · ${status.sync.etaText}` : ""}
              </div>
            </div>
            <div className="pt-1">
              <button
                type="button"
                onClick={onCancelSync}
                className="h-8 px-4 rounded-lg border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[#4b5563] text-[12.5px] cursor-pointer"
              >
                暂停构建
              </button>
            </div>
          </div>
        ) : (
          <div className="rounded-xl border border-[#e5e7eb] bg-white px-8 py-14 text-center space-y-3.5 max-w-xl mx-auto mt-6">
            <div className="w-11 h-11 mx-auto rounded-full bg-[#eff6ff] text-[#2683f5] flex items-center justify-center">
              <Network className="w-5 h-5" />
            </div>
            <div className="text-[15px] font-semibold text-[#111827]">
              {!isModelConfigured ? "先完成配置，解锁交互式图谱" : isPaused ? "图谱构建已暂停" : "尚未构建关系图谱"}
            </div>
            <p className="text-[12.5px] text-[#6b7280] max-w-sm mx-auto leading-relaxed">
              {!isModelConfigured
                ? "配置完成后即可探索你的协作生态关系网与底层实体结构。"
                : isPaused
                  ? "当前进度已保存，点击继续构建即可从断点恢复。"
                  : "配置已就绪，开始构建后即可在画布中自由探索人物、部门、群聊与文档之间的关联。"}
            </p>
            <div className="pt-1 flex items-center justify-center gap-2.5">
              {!isModelConfigured ? (
                <button
                  type="button"
                  onClick={onOpenSettings}
                  className="h-9 px-5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[13px] font-medium cursor-pointer"
                >
                  前往配置
                </button>
              ) : (
                <>
                  <button
                    type="button"
                    onClick={onStartSync}
                    className="h-9 px-5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[13px] font-medium cursor-pointer"
                  >
                    {isPaused ? "继续构建" : "开始构建"}
                  </button>
                  <button
                    type="button"
                    onClick={onOpenSettings}
                    className="h-9 px-4 rounded-lg border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[#374151] text-[13px] cursor-pointer"
                  >
                    前往配置
                  </button>
                </>
              )}
            </div>
          </div>
        )}
      </div>
    );
  }

  return (
    <div
      ref={stageRef}
      className={`${
        isFullscreen ? "fixed inset-0 z-[60]" : "relative h-full w-full"
      } overflow-hidden select-none`}
      style={{
        background:
          "radial-gradient(circle at top left, rgba(59, 130, 246, 0.10), transparent 34%), radial-gradient(circle at bottom right, rgba(249, 115, 22, 0.09), transparent 28%), linear-gradient(180deg, #f5f6f8 0%, #eef2f7 100%)",
      }}
    >
      {/* Top-Center 2-Lens Switcher: 协作生态 | 存储模型 */}
      <div className="absolute top-4 left-1/2 -translate-x-1/2 z-20 flex items-center gap-1 p-1 rounded-xl bg-white/92 backdrop-blur-md border border-[#dbe2ec] shadow-[0_10px_28px_rgba(15,23,42,0.10)]">
        {(
          [
            { id: "ego", label: "协作生态" },
            { id: "schema", label: "存储模型" },
          ] as const
        ).map((item) => {
          const isCurrent = lens === item.id;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => {
                if (item.id === lens) return;
                setLens(item.id);
              }}
              className={`h-7 px-3.5 rounded-lg text-[12px] font-semibold transition-all cursor-pointer whitespace-nowrap ${
                isCurrent
                  ? "bg-[#2683f5] text-white shadow-[0_2px_8px_rgba(38,131,245,0.28)]"
                  : "text-[#4b5563] hover:text-[#111827] hover:bg-[#f1f5f9]"
              }`}
            >
              {item.label}
            </button>
          );
        })}
      </div>

      {/* Left Floating Overview & Controls Glass Dock (MetaWiki pattern) */}
      <div className="absolute left-4 top-4 z-20 w-[min(320px,calc(100vw-32px))] pointer-events-none">
        <div className="pointer-events-auto rounded-xl bg-white/94 backdrop-blur-md border border-[#e2e8f0] shadow-[0_16px_38px_rgba(15,23,42,0.12)] p-3">
          <div className="flex items-center justify-between gap-2 mb-2.5">
            <div className="inline-flex items-center bg-[#f1f5f9] p-0.5 rounded-lg gap-0.5">
              <button
                type="button"
                onClick={() => setOverviewTab("types")}
                className={`px-2 py-1 rounded-md text-[11px] font-semibold transition cursor-pointer ${
                  overviewTab === "types"
                    ? "bg-white text-[#1d4ed8] shadow-2xs"
                    : "text-[#64748b] hover:text-[#0f172a]"
                }`}
              >
                类型概览
              </button>
              <button
                type="button"
                onClick={() => setOverviewTab("search")}
                className={`px-2 py-1 rounded-md text-[11px] font-semibold transition cursor-pointer ${
                  overviewTab === "search"
                    ? "bg-white text-[#1d4ed8] shadow-2xs"
                    : "text-[#64748b] hover:text-[#0f172a]"
                }`}
              >
                节点搜索
              </button>
            </div>

            <div className="inline-flex items-center gap-0.5">
              <button
                type="button"
                onClick={() => handleZoomBy(1.25)}
                title="放大"
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                <ZoomIn className="w-3.5 h-3.5" />
              </button>
              <button
                type="button"
                onClick={() => handleZoomBy(0.8)}
                title="缩小"
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                <ZoomOut className="w-3.5 h-3.5" />
              </button>
              <button
                type="button"
                onClick={() => fitView(true)}
                title="居中适配画面"
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                <Crosshair className="w-3.5 h-3.5" />
              </button>
              <button
                type="button"
                onClick={handleTogglePause}
                title={simPaused ? "恢复物理布局" : "暂停物理布局"}
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                {simPaused ? <Play className="w-3.5 h-3.5" /> : <Pause className="w-3.5 h-3.5" />}
              </button>
              <button
                type="button"
                onClick={() => void loadGraph(lens, true)}
                title="重置当前画布"
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                <RefreshCw className={`w-3.5 h-3.5 ${loading ? "animate-spin" : ""}`} />
              </button>
              <button
                type="button"
                onClick={() => setIsFullscreen((v) => !v)}
                title={isFullscreen ? "退出全屏" : "全屏查看"}
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                {isFullscreen ? <Minimize2 className="w-3.5 h-3.5" /> : <Maximize2 className="w-3.5 h-3.5" />}
              </button>
            </div>
          </div>

          {overviewTab === "types" ? (
            <div>
              <div className="flex items-center justify-between gap-2">
                <div className="text-[11px] text-[#64748b] truncate">
                  {graphData?.subtitle || "悬停节点查看邻域，点击展开详情"}
                </div>
                <button
                  type="button"
                  onClick={() => setOverviewCollapsed((v) => !v)}
                  className="text-[11px] text-[#64748b] hover:text-[#111827] inline-flex items-center gap-0.5 shrink-0 cursor-pointer"
                >
                  <span>{overviewCollapsed ? "展开" : "收起"}</span>
                  {overviewCollapsed ? <ChevronDown className="w-3 h-3" /> : <ChevronUp className="w-3 h-3" />}
                </button>
              </div>
              {!overviewCollapsed && typeCounts.length > 0 && (
                <div className="flex flex-wrap gap-1.5 mt-2.5">
                  {typeCounts.map(([type, cnt]) => {
                    const isActive = activeLegendTypes.includes(type);
                    return (
                      <button
                        key={type}
                        type="button"
                        onClick={() =>
                          setActiveLegendTypes((prev) =>
                            prev.includes(type) ? prev.filter((x) => x !== type) : [...prev, type],
                          )
                        }
                        className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[11px] border transition cursor-pointer ${
                          isActive
                            ? "border-[#2563eb] bg-[#eff6ff] text-[#1d4ed8] font-semibold"
                            : "border-[#e2e8f0] bg-white text-[#334155] hover:border-[#93c5fd] hover:bg-[#f8fbff]"
                        }`}
                      >
                        <span
                          className="w-2 h-2 rounded-full shrink-0"
                          style={{ backgroundColor: getGraphNodeColor(type) }}
                        />
                        <span>{type}</span>
                        <span className="opacity-60 tabular-nums">{cnt}</span>
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          ) : (
            <div className="space-y-2">
              <div className="relative">
                <Search className="w-3.5 h-3.5 text-[#94a3b8] absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
                <input
                  type="text"
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  placeholder="搜索人名、部门、群名或文件名…"
                  className="w-full h-8 pl-8 pr-7 rounded-lg border border-[#cbd5e1] bg-white text-[12px] text-[#0f172a] placeholder:text-[#94a3b8] focus:outline-none focus:border-[#2563eb]"
                />
                {searchQuery && (
                  <button
                    type="button"
                    onClick={() => setSearchQuery("")}
                    className="absolute right-2 top-1/2 -translate-y-1/2 text-[#94a3b8] hover:text-[#475569] cursor-pointer"
                  >
                    <X className="w-3.5 h-3.5" />
                  </button>
                )}
              </div>
              {searchQuery.trim() && (
                <div className="max-h-40 overflow-y-auto thin-scroll space-y-1">
                  {searchHits.length === 0 ? (
                    <div className="text-[11px] text-[#94a3b8] px-1 py-1">未找到匹配节点</div>
                  ) : (
                    searchHits.map((n) => (
                      <button
                        key={n.id}
                        type="button"
                        onClick={() => {
                          setSelected({ kind: "node", id: n.id });
                          focusNode(n.id);
                        }}
                        className="w-full px-2 py-1.5 rounded-md bg-[#f8fafc] hover:bg-[#eff6ff] text-left flex items-center justify-between gap-2 text-[11.5px] text-[#1e293b] hover:text-[#1d4ed8] transition cursor-pointer"
                      >
                        <span className="inline-flex items-center gap-1.5 min-w-0">
                          <span
                            className="w-2 h-2 rounded-full shrink-0"
                            style={{ backgroundColor: getGraphNodeColor(n.type) }}
                          />
                          <span className="truncate">{n.label}</span>
                        </span>
                        <span className="text-[10px] text-[#64748b] shrink-0">{n.type}</span>
                      </button>
                    ))
                  )}
                </div>
              )}
            </div>
          )}

          <div className="mt-2.5 pt-2 border-t border-[#edf2f7] flex items-center justify-between text-[11px] text-[#64748b] tabular-nums">
            <span>
              画布节点 <strong className="text-[#0f172a]">{graphData?.nodes.length ?? 0}</strong>
            </span>
            <span>
              关系边 <strong className="text-[#0f172a]">{graphData?.edges.length ?? 0}</strong>
            </span>
            <span
              title={`全库共 ${(graphData?.totalStoreNodes ?? 0).toLocaleString()} 个实体节点 · ${(graphData?.totalStoreEdges ?? 0).toLocaleString()} 条关系边`}
            >
              全库 <strong className="text-[#0f172a]">{(graphData?.totalStoreNodes ?? 0).toLocaleString()}</strong> 点
            </span>
          </div>
        </div>
      </div>

      {/* Right Floating Detail Inspector Dock */}
      {selectedDetail && (
        <div className="absolute top-4 right-4 bottom-4 z-25 w-[min(330px,calc(100vw-32px))] pointer-events-none flex flex-col">
          <div className="pointer-events-auto max-h-full flex flex-col rounded-xl bg-white/96 backdrop-blur-md border border-[#e2e8f0] shadow-[0_18px_42px_rgba(15,23,42,0.14)] overflow-hidden">
            <div className="px-3.5 py-3 border-b border-[#edf2f7] flex items-start justify-between gap-2">
              <div className="min-w-0">
                <div className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-[#f1f5f9] text-[#334155] text-[10.5px] font-semibold mb-1">
                  <span
                    className="w-2 h-2 rounded-full"
                    style={{
                      backgroundColor:
                        selectedDetail.kind === "node"
                          ? getGraphNodeColor(selectedDetail.node.type)
                          : "#2563eb",
                    }}
                  />
                  <span>{selectedDetail.kind === "node" ? selectedDetail.node.type : "关系边"}</span>
                </div>
                <div className="text-[14.5px] font-bold text-[#0f172a] break-words">
                  {selectedDetail.kind === "node" ? selectedDetail.node.label : selectedDetail.edge.predicate}
                </div>
              </div>
              <div className="flex items-center gap-1 shrink-0">
                {selectedDetail.kind === "node" && (
                  <button
                    type="button"
                    onClick={() => focusNode(selectedDetail.node.id)}
                    title="居中聚焦"
                    className="w-6 h-6 rounded-md text-[#64748b] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center cursor-pointer"
                  >
                    <Crosshair className="w-3.5 h-3.5" />
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => {
                    setSelected(null);
                    setPreviewEdgeId(null);
                  }}
                  title="关闭详情"
                  className="w-6 h-6 rounded-md text-[#64748b] hover:text-[#0f172a] hover:bg-[#f1f5f9] inline-flex items-center justify-center cursor-pointer"
                >
                  <X className="w-3.5 h-3.5" />
                </button>
              </div>
            </div>

            <div className="p-3.5 overflow-y-auto thin-scroll space-y-3 select-text">
              {/* Entity Quick Actions (协作生态) */}
              {selectedDetail.kind === "node" && lens === "ego" && (
                <div className="flex flex-wrap gap-1.5 select-none">
                  {selectedDetail.node.expandable && (
                    <button
                      type="button"
                      disabled={expandingId === selectedDetail.node.id}
                      onClick={() => void handleExpandNode(selectedDetail.node)}
                      className="h-7 px-2.5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
                    >
                      {expandingId === selectedDetail.node.id ? (
                        <Loader2 className="w-3 h-3 animate-spin" />
                      ) : (
                        <PlusCircle className="w-3 h-3" />
                      )}
                      <span>展开关联</span>
                    </button>
                  )}
                  {selectedDetail.node.kind === "person" && selectedDetail.node.uid && onSelectUser && (
                    <button
                      type="button"
                      onClick={() => onSelectUser(selectedDetail.node.uid!)}
                      className="h-7 px-2.5 rounded-lg border border-[#dbe2ec] bg-white hover:bg-[#f8fafc] text-[#334155] text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
                    >
                      <User className="w-3 h-3 text-[#2683f5]" />
                      <span>查看名片</span>
                    </button>
                  )}
                  {selectedDetail.node.kind === "conv" && selectedDetail.node.convLid && (
                    <button
                      type="button"
                      onClick={() => onJumpToMessage(selectedDetail.node.convLid!, "")}
                      className="h-7 px-2.5 rounded-lg border border-[#dbe2ec] bg-white hover:bg-[#f8fafc] text-[#334155] text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
                    >
                      <MessageSquare className="w-3 h-3 text-[#10b981]" />
                      <span>打开群聊</span>
                    </button>
                  )}
                  {selectedDetail.node.kind === "asset" && (
                    <>
                      {(selectedDetail.node.localPath || selectedDetail.node.mediaUrl) && (
                        <button
                          type="button"
                          onClick={() => handleOpenAsset(selectedDetail.node)}
                          className="h-7 px-2.5 rounded-lg border border-[#dbe2ec] bg-white hover:bg-[#f8fafc] text-[#334155] text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
                        >
                          <ExternalLink className="w-3 h-3 text-[#8b5cf6]" />
                          <span>打开文件</span>
                        </button>
                      )}
                      {selectedDetail.node.convLid && (
                        <button
                          type="button"
                          onClick={() =>
                            onJumpToMessage(selectedDetail.node.convLid!, selectedDetail.node.msgLid || "")
                          }
                          className="h-7 px-2.5 rounded-lg border border-[#dbe2ec] bg-white hover:bg-[#f8fafc] text-[#334155] text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
                        >
                          <MessageSquare className="w-3 h-3 text-[#2683f5]" />
                          <span>定位原文</span>
                        </button>
                      )}
                    </>
                  )}
                </div>
              )}

              {/* Properties */}
              {(() => {
                const props =
                  selectedDetail.kind === "node"
                    ? selectedDetail.node.properties
                    : selectedDetail.edge.properties;
                const entries = props ? Object.entries(props) : [];
                if (entries.length === 0) return null;
                return (
                  <div>
                    <div className="text-[10.5px] font-bold text-[#64748b] uppercase tracking-wider mb-1.5">
                      {selectedDetail.kind === "node" ? "节点属性" : "关系属性"}
                    </div>
                    <div className="grid grid-cols-[auto_1fr] gap-x-2.5 gap-y-1.5 text-[12px] bg-[#f8fafc] border border-[#edf2f7] rounded-lg px-2.5 py-2">
                      {entries.map(([k, v]) => (
                        <div key={k} className="contents">
                          <span className="text-[#64748b] whitespace-nowrap">{k}</span>
                          <span className="text-[#0f172a] font-medium break-words">{v}</span>
                        </div>
                      ))}
                    </div>
                  </div>
                );
              })()}

              {/* Relations */}
              {selectedDetail.kind === "node" ? (
                <>
                  {selectedDetail.outgoing.length > 0 && (
                    <div>
                      <div className="text-[10.5px] font-bold text-[#64748b] uppercase tracking-wider mb-1.5">
                        发出关系 ({selectedDetail.outgoing.length})
                      </div>
                      <div className="space-y-1">
                        {selectedDetail.outgoing.map(({ edge, peer }) => (
                          <button
                            key={edge.id}
                            type="button"
                            onMouseEnter={() => setPreviewEdgeId(edge.id)}
                            onMouseLeave={() => setPreviewEdgeId(null)}
                            onClick={() => {
                              setPreviewEdgeId(null);
                              setSelected({ kind: "node", id: peer.id });
                              focusNode(peer.id);
                            }}
                            className="w-full px-2.5 py-1.5 rounded-lg border border-[#e2e8f0] bg-white hover:border-[#60a5fa] hover:bg-[#f0f7ff] text-left flex items-center justify-between gap-2 text-[12px] transition cursor-pointer"
                          >
                            <span className="px-1.5 py-0.5 rounded bg-[#eff6ff] text-[#1d4ed8] text-[10.5px] font-semibold shrink-0">
                              {edge.predicate}
                            </span>
                            <span className="text-[#0f172a] font-medium truncate">{peer.label}</span>
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  {selectedDetail.incoming.length > 0 && (
                    <div>
                      <div className="text-[10.5px] font-bold text-[#64748b] uppercase tracking-wider mb-1.5">
                        指向关系 ({selectedDetail.incoming.length})
                      </div>
                      <div className="space-y-1">
                        {selectedDetail.incoming.map(({ edge, peer }) => (
                          <button
                            key={edge.id}
                            type="button"
                            onMouseEnter={() => setPreviewEdgeId(edge.id)}
                            onMouseLeave={() => setPreviewEdgeId(null)}
                            onClick={() => {
                              setPreviewEdgeId(null);
                              setSelected({ kind: "node", id: peer.id });
                              focusNode(peer.id);
                            }}
                            className="w-full px-2.5 py-1.5 rounded-lg border border-[#e2e8f0] bg-white hover:border-[#60a5fa] hover:bg-[#f0f7ff] text-left flex items-center justify-between gap-2 text-[12px] transition cursor-pointer"
                          >
                            <span className="px-1.5 py-0.5 rounded bg-[#eff6ff] text-[#1d4ed8] text-[10.5px] font-semibold shrink-0">
                              {edge.predicate}
                            </span>
                            <span className="text-[#0f172a] font-medium truncate">{peer.label}</span>
                          </button>
                        ))}
                      </div>
                    </div>
                  )}
                </>
              ) : (
                <div>
                  <div className="text-[10.5px] font-bold text-[#64748b] uppercase tracking-wider mb-1.5">
                    连接节点
                  </div>
                  <div className="space-y-1">
                    {(
                      [
                        ["起点", selectedDetail.source],
                        ["终点", selectedDetail.target],
                      ] as const
                    ).map(([role, node]) =>
                      node ? (
                        <button
                          key={role}
                          type="button"
                          onClick={() => {
                            setSelected({ kind: "node", id: node.id });
                            focusNode(node.id);
                          }}
                          className="w-full px-2.5 py-1.5 rounded-lg border border-[#e2e8f0] bg-white hover:border-[#60a5fa] hover:bg-[#f0f7ff] text-left flex items-center justify-between gap-2 text-[12px] transition cursor-pointer"
                        >
                          <span className="px-1.5 py-0.5 rounded bg-[#eff6ff] text-[#1d4ed8] text-[10.5px] font-semibold shrink-0">
                            {role}
                          </span>
                          <span className="text-[#0f172a] font-medium truncate">{node.label}</span>
                        </button>
                      ) : null,
                    )}
                  </div>
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      {/* Subtle Bottom Hint Bar */}
      <div className="absolute left-1/2 -translate-x-1/2 bottom-3.5 z-10 pointer-events-none px-3.5 py-1 rounded-full bg-white/88 backdrop-blur-sm border border-[#dbe2ec] text-[11px] text-[#475569] shadow-xs whitespace-nowrap">
        悬停高亮邻域 · 拖拽节点实时联动 · 点击查看详情{lens === "ego" ? "并展开关联" : ""} · 滚轮缩放
      </div>

      {/* Loading Overlay */}
      {loading && (
        <div className="absolute inset-0 z-30 bg-[#f8fafc]/70 backdrop-blur-[3px] flex items-center justify-center gap-2 text-[12.5px] text-[#475569]">
          <Loader2 className="w-4 h-4 animate-spin text-[#2683f5]" />
          <span>正在加载{lens === "schema" ? "存储模型" : "协作生态"}…</span>
        </div>
      )}

      {/* Empty Overlay */}
      {!loading && graphData && graphData.nodes.length === 0 && (
        <div className="absolute inset-0 z-15 flex flex-col items-center justify-center gap-2 text-[#64748b]">
          <GitBranch className="w-7 h-7 opacity-40" />
          <div className="text-[13px]">当前视图暂无可展示的节点数据</div>
        </div>
      )}

      {/* SVG Force-Directed Vector Canvas */}
      <svg ref={svgRef} className="w-full h-full block cursor-grab active:cursor-grabbing">
        <defs>
          <filter id="kg-node-shadow" x="-80%" y="-80%" width="260%" height="260%">
            <feDropShadow dx="0" dy="4" stdDeviation="5" floodColor="rgba(15,23,42,0.22)" />
          </filter>
          <marker
            id="kg-arrow-normal"
            viewBox="0 -4 8 8"
            refX="8"
            refY="0"
            markerWidth="6"
            markerHeight="6"
            orient="auto"
          >
            <path d="M0,-3.5L8,0L0,3.5" fill="#94a3b8" />
          </marker>
          <marker
            id="kg-arrow-focus"
            viewBox="0 -4 8 8"
            refX="8"
            refY="0"
            markerWidth="6"
            markerHeight="6"
            orient="auto"
          >
            <path d="M0,-3.5L8,0L0,3.5" fill="#2563eb" />
          </marker>
        </defs>
        <rect
          width="100%"
          height="100%"
          fill="transparent"
          onClick={() => {
            setSelected(null);
            setPreviewEdgeId(null);
          }}
          onDoubleClick={() => fitView(true)}
        />
        <g ref={viewportRef}>
          <g ref={edgesLayerRef} />
          <g ref={edgeLabelsLayerRef} />
          <g ref={nodesLayerRef} />
        </g>
      </svg>
    </div>
  );
}
