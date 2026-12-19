import { describe, expect, test } from "bun:test";
import { annotateEdgeCurves, buildEdgeGeometry, getGraphNodeColor, mergeExpandedSubgraph } from "./presentation";
import type { GraphExplorerResp } from "../../../mygo";

describe("knowledge graph presentation helpers", () => {
  test("assigns consistent semantic colors and fans out parallel & self-loop edges", () => {
    expect(getGraphNodeColor("核心本人")).toBe("#2563eb");
    expect(getGraphNodeColor("组织部门")).toBe("#f59e0b");

    const curved = annotateEdgeCurves([
      { id: "1", source: "a", target: "b", predicate: "提及" },
      { id: "2", source: "b", target: "a", predicate: "回复" },
      { id: "3", source: "c", target: "c", predicate: "下辖部门" },
    ]);
    expect(curved[0].curveOffset).not.toBe(0);
    expect(curved[1].curveOffset).toBe(curved[0].curveOffset);
    expect(curved[2].curveOffset).toBeGreaterThan(40);

    const selfGeom = buildEdgeGeometry({ id: "c", x: 10, y: 20, radius: 16 }, { id: "c", x: 10, y: 20, radius: 16 }, curved[2].curveOffset);
    expect(selfGeom.path.startsWith("M ")).toBe(true);
    expect(selfGeom.ly < 20).toBe(true);
  });

  test("merges expanded 1-hop subgraph without duplicating existing nodes or edges", () => {
    const base: GraphExplorerResp = {
      view: "ego",
      title: "协作生态",
      subtitle: "",
      totalStoreNodes: 100,
      totalStoreEdges: 200,
      elapsedMs: 5,
      nodes: [
        { id: "person:1", label: "我", type: "核心本人", kind: "person" },
        { id: "person:2", label: "李琼", type: "协作者", kind: "person" },
      ],
      edges: [{ id: "e1", source: "person:1", target: "person:2", predicate: "协作 10 段" }],
    };
    const delta: GraphExplorerResp = {
      ...base,
      nodes: [
        { id: "person:2", label: "李琼", type: "协作者", kind: "person", properties: { 部门: "审计部" } },
        { id: "dept:9", label: "审计部", type: "组织部门", kind: "dept" },
      ],
      edges: [
        { id: "e1_dup", source: "person:1", target: "person:2", predicate: "协作 10 段" },
        { id: "e2", source: "person:2", target: "dept:9", predicate: "所属部门" },
      ],
    };

    const res = mergeExpandedSubgraph(base, delta);
    expect(res.addedNodes).toBe(1);
    expect(res.addedEdges).toBe(1);
    expect(res.merged.nodes.length).toBe(3);
    expect(res.merged.edges.length).toBe(2);
    expect(res.merged.nodes.find((n) => n.id === "person:2")?.properties?.["部门"]).toBe("审计部");
  });
});
