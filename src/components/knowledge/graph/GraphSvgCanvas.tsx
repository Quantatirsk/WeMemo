import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useRef,
} from "react";
import { drag as d3Drag } from "d3-drag";
import { select as d3Select } from "d3-selection";
import "d3-transition";
import { zoom as d3Zoom, zoomIdentity, type ZoomBehavior } from "d3-zoom";

import type { GraphExplorerNode, GraphExplorerResp } from "../../../mygo";
import type { GraphExplorerLens, SelectedItem } from "./explorerStore";
import type { PhysicsNode } from "./layout";
import { startGraphPhysics, type GraphPhysicsHandle } from "./physicsEngine";
import {
  annotateEdgeCurves,
  buildEdgeGeometry,
  getGraphNodeColor,
  type CurveAnnotatedEdge,
} from "./presentation";

interface PositionedNode extends PhysicsNode {
  raw: GraphExplorerNode;
  color: string;
  degree: number;
}

export interface GraphCanvasHandle {
  fitView(animate?: boolean): void;
  focusNode(nodeId: string): void;
  zoomBy(factor: number): void;
  setPaused(paused: boolean): void;
}

export interface GraphSvgCanvasProps {
  graphData: GraphExplorerResp | null;
  lens: GraphExplorerLens;
  posCache: Map<string, { x: number; y: number }>;
  selected: SelectedItem;
  hoveredNodeId: string | null;
  previewEdgeId: string | null;
  activeLegendTypes: string[];
  searchQuery: string;
  simPaused: boolean;
  onSelect: (item: SelectedItem) => void;
  onHoverNode: (id: string | null) => void;
  onPreviewEdge: (id: string | null) => void;
}

/**
 * Focused D3 SVG pan/zoom/drag/render adapter backed by the sealed
 * `startGraphPhysics` engine (Web Worker with transparent in-thread fallback).
 */
export const GraphSvgCanvas = forwardRef<GraphCanvasHandle, GraphSvgCanvasProps>(
  function GraphSvgCanvas(
    {
      graphData,
      lens,
      posCache,
      selected,
      hoveredNodeId,
      previewEdgeId,
      activeLegendTypes,
      searchQuery,
      simPaused,
      onSelect,
      onHoverNode,
      onPreviewEdge,
    },
    ref,
  ) {
    const svgRef = useRef<SVGSVGElement>(null);
    const viewportRef = useRef<SVGGElement>(null);
    const edgesLayerRef = useRef<SVGGElement>(null);
    const edgeLabelsLayerRef = useRef<SVGGElement>(null);
    const nodesLayerRef = useRef<SVGGElement>(null);

    const zoomRef = useRef<ZoomBehavior<SVGSVGElement, unknown> | null>(null);
    const physicsRef = useRef<GraphPhysicsHandle | null>(null);
    const nodesRef = useRef<PositionedNode[]>([]);
    const edgesRef = useRef<CurveAnnotatedEdge[]>([]);
    const edgeGeomCacheRef = useRef<Map<string, { path: string; lx: number; ly: number }>>(
      new Map(),
    );
    const visibleEdgeLabelsRef = useRef<Set<string> | "all">(new Set());
    const isDraggingRef = useRef(false);
    const simPausedRef = useRef(simPaused);
    simPausedRef.current = simPaused;

    const callbacksRef = useRef({ onSelect, onHoverNode, onPreviewEdge });
    callbacksRef.current = { onSelect, onHoverNode, onPreviewEdge };

    const fitView = useCallback((animate = true) => {
      const svgEl = svgRef.current;
      const zb = zoomRef.current;
      const curNodes = nodesRef.current;
      if (!svgEl || !zb || curNodes.length === 0) return;

      const w = svgEl.clientWidth || 960;
      const h = svgEl.clientHeight || 620;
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
      const scale = Math.min(
        1.22,
        Math.max(0.18, Math.min((w - pad * 2) / bw, (h - pad * 2) / bh)),
      );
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
      const zb = zoomRef.current;
      const target = nodesRef.current.find((n) => n.id === nodeId);
      if (!svgEl || !zb || !target) return;
      const w = svgEl.clientWidth || 960;
      const h = svgEl.clientHeight || 620;
      const scale = 1.18;
      const tx = w / 2 - (target.x ?? 0) * scale;
      const ty = h / 2 - (target.y ?? 0) * scale;
      d3Select(svgEl)
        .transition()
        .duration(340)
        .call(zb.transform, zoomIdentity.translate(tx, ty).scale(scale));
    }, []);

    const zoomBy = useCallback((factor: number) => {
      const svgEl = svgRef.current;
      const zb = zoomRef.current;
      if (!svgEl || !zb) return;
      d3Select(svgEl).transition().duration(220).call(zb.scaleBy, factor);
    }, []);

    const setPaused = useCallback((paused: boolean) => {
      simPausedRef.current = paused;
      if (paused) {
        physicsRef.current?.stop();
      } else {
        physicsRef.current?.resume();
      }
    }, []);

    useImperativeHandle(
      ref,
      () => ({ fitView, focusNode, zoomBy, setPaused }),
      [fitView, focusNode, zoomBy, setPaused],
    );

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
          grp
            .select("circle.kg-node-halo")
            .attr("opacity", isSel || isHov || isSearchMatch ? 0.24 : 0);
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
            Boolean(
              (sNode && legendSet.has(sNode.raw.type)) ||
                (tNode && legendSet.has(tNode.raw.type)),
            );
          const searchMatch =
            !hasSearch || searchNodes.has(d.source) || searchNodes.has(d.target);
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
          grp.style("pointer-events", "none");
          if (showLabel) {
            if (shownLabels !== "all") shownLabels.add(d.id);
            const g = edgeGeomCacheRef.current.get(d.id);
            if (g) {
              grp.attr("transform", `translate(${g.lx},${g.ly})`);
              const w = Math.max(28, d.predicate.length * 7.2 + 12);
              grp
                .select("rect")
                .attr("x", -w / 2)
                .attr("y", -8.5)
                .attr("width", w)
                .attr("height", 17);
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

    // Build SVG elements & attach sealed physics engine whenever graphData changes.
    useEffect(() => {
      const svgEl = svgRef.current;
      const vpEl = viewportRef.current;
      const edgesLayerEl = edgesLayerRef.current;
      const edgeLabelsEl = edgeLabelsLayerRef.current;
      const nodesLayerEl = nodesLayerRef.current;
      if (!svgEl || !vpEl || !edgesLayerEl || !edgeLabelsEl || !nodesLayerEl) return;

      physicsRef.current?.dispose();
      physicsRef.current = null;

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
        const cached = posCache.get(n.id);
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
          callbacksRef.current.onSelect({ kind: "edge", id: d.id });
        });

      const edgeHitsSel = d3Select(edgesLayerEl)
        .selectAll<SVGPathElement, CurveAnnotatedEdge>("path.kg-edge-hit")
        .data(curvedEdges, (d) => d.id)
        .join("path")
        .attr("class", "kg-edge-hit")
        .attr("fill", "none")
        .attr("stroke", "transparent")
        .attr("stroke-width", 12)
        .style("cursor", "pointer")
        .style("pointer-events", "stroke")
        .on("mouseenter", (_, d) => {
          if (isDraggingRef.current) return;
          callbacksRef.current.onPreviewEdge(d.id);
        })
        .on("mouseleave", () => {
          callbacksRef.current.onPreviewEdge(null);
        })
        .on("click", (event, d) => {
          event.stopPropagation();
          callbacksRef.current.onSelect({ kind: "edge", id: d.id });
        });

      const labelsSel = d3Select(edgeLabelsEl)
        .selectAll<SVGGElement, CurveAnnotatedEdge>("g.kg-edge-label")
        .data(curvedEdges, (d) => d.id)
        .join((enter) => {
          const g = enter
            .append("g")
            .attr("class", "kg-edge-label")
            .style("pointer-events", "none")
            .style("cursor", "pointer");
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
      labelsSel
        .on("click", (event, d) => {
          event.stopPropagation();
          callbacksRef.current.onSelect({ kind: "edge", id: d.id });
        })
        .select("text")
        .text((d) => d.predicate);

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

      nodesSel
        .select("circle.kg-node-halo")
        .attr("r", (d) => d.radius + 7)
        .attr("fill", (d) => d.color);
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
          callbacksRef.current.onHoverNode(d.id);
        })
        .on("mouseleave", () => {
          callbacksRef.current.onHoverNode(null);
        })
        .on("click", (event, d) => {
          event.stopPropagation();
          callbacksRef.current.onSelect({ kind: "node", id: d.id });
        });

      const geomCache = edgeGeomCacheRef.current;
      geomCache.clear();
      const paintFrame = () => {
        for (const n of positioned) {
          posCache.set(n.id, { x: n.x ?? 0, y: n.y ?? 0 });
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
        edgeHitsSel.each(function (e) {
          const g = geomCache.get(e.id);
          if (g) d3Select(this).attr("d", g.path);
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
            grp
              .select("rect")
              .attr("x", -w / 2)
              .attr("y", -8.5)
              .attr("width", w)
              .attr("height", 17);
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
          if (!simPausedRef.current) {
            physicsRef.current?.drag("drag-start", d);
          }
        })
        .on("drag", (event, d) => {
          d.x = event.x;
          d.y = event.y;
          d.fx = event.x;
          d.fy = event.y;
          if (!simPausedRef.current) {
            physicsRef.current?.drag("drag-move", d);
          }
          paintFrame();
        })
        .on("end", (event, d) => {
          isDraggingRef.current = false;
          d.fx = null;
          d.fy = null;
          if (!simPausedRef.current) {
            physicsRef.current?.drag("drag-end", d);
          }
          if (event.sourceEvent) {
            paintFrame();
          }
        });

      nodesSel.call(dragBehavior);

      const linkDistance = isSchema ? 215 : isDense ? 132 : 165;
      const chargeStrength = isSchema ? -1150 : isDense ? -460 : -740;
      const shouldAutoFit = posCache.size === 0;
      let firstFramePainted = false;

      physicsRef.current = startGraphPhysics(
        positioned,
        curvedEdges.map((e) => ({ source: e.source, target: e.target })),
        {
          animate: !simPausedRef.current,
          linkDistance,
          chargeStrength,
          prewarmTicks: posCache.size > 0 ? 30 : isDense ? 125 : 90,
        },
        () => {
          paintFrame();
          if (!firstFramePainted) {
            firstFramePainted = true;
            if (shouldAutoFit) fitView(false);
            applyVisualStatesRef.current();
          }
        },
      );

      return () => {
        physicsRef.current?.dispose();
        physicsRef.current = null;
      };
    }, [graphData, posCache, fitView]);

    return (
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
          onClick={() => onSelect(null)}
          onDoubleClick={() => fitView(true)}
        />
        <g ref={viewportRef}>
          <g ref={edgesLayerRef} />
          <g ref={edgeLabelsLayerRef} />
          <g ref={nodesLayerRef} />
        </g>
      </svg>
    );
  },
);
