import { describe, expect, test } from "bun:test";

import type {
  GraphEdgeDetailReq,
  GraphEdgeDetailResp,
  GraphExplorerReq,
  GraphExplorerResp,
} from "../../../mygo";
import {
  createGraphExplorerStore,
  edgePairKey,
  selectSearchHits,
  selectSelectedDetail,
  selectTypeCounts,
  type GraphExplorerPort,
} from "./explorerStore";
import { startGraphPhysics, type LayoutWorker } from "./physicsEngine";

function makeBaseGraph(): GraphExplorerResp {
  return {
    view: "ego",
    title: "协作生态",
    subtitle: "测试图谱",
    totalStoreNodes: 10,
    totalStoreEdges: 12,
    elapsedMs: 5,
    nodes: [
      { id: "p:1", label: "我", type: "核心本人", kind: "person", uid: "1", expandable: true },
      { id: "p:2", label: "张伟", type: "协作者", kind: "person", uid: "2", expandable: true },
    ],
    edges: [
      { id: "e:1", source: "p:1", target: "p:2", predicate: "共同 12 段", weight: 12 },
    ],
  };
}

describe("GraphExplorerStore", () => {
  test("deduplicates concurrent edge detail loads and auto-loads on drillable edge selection", async () => {
    let edgeCalls = 0;
    const port: GraphExplorerPort = {
      async graphExplorer(): Promise<GraphExplorerResp> {
        return makeBaseGraph();
      },
      async graphEdgeDetail(req: GraphEdgeDetailReq): Promise<GraphEdgeDetailResp> {
        edgeCalls += 1;
        return {
          sourceId: req.sourceId,
          targetId: req.targetId,
          totalConversations: 1,
          totalEpisodes: 5,
          mentionCount: 2,
          replyCount: 3,
          elapsedMs: 3,
          conversations: [
            {
              convLid: "900",
              convTitle: "审计二期群",
              category: "group",
              episodeCount: 5,
              latestMsgLid: "5001",
              lastTimeText: "昨天",
              episodes: [],
            },
          ],
        };
      },
    };

    const store = createGraphExplorerStore(port);
    await store.loadGraph("ego", true, 1);

    // Selecting the person-person edge auto-fetches edge detail once.
    store.selectItem({ kind: "edge", id: "e:1" });
    // Calling loadEdgeDetail concurrently while in-flight reuses the same promise.
    await Promise.all([
      store.loadEdgeDetail("p:1", "p:2"),
      store.loadEdgeDetail("p:2", "p:1"),
    ]);
    expect(edgeCalls).toBe(1);

    const key = edgePairKey("p:1", "p:2");
    expect(store.getSnapshot().edgeDetails[key]?.totalConversations).toBe(1);

    const detail = selectSelectedDetail(store.getSnapshot().graphData, store.getSnapshot().selected);
    expect(detail?.kind).toBe("edge");
    expect(selectTypeCounts(store.getSnapshot().graphData).length).toBe(2);
    expect(selectSearchHits(store.getSnapshot().graphData, "张伟").map((n) => n.id)).toEqual(["p:2"]);
  });

  test("expands 1-hop subgraph with seeded radial positions and projects shared conversations", async () => {
    const port: GraphExplorerPort = {
      async graphExplorer(req: GraphExplorerReq): Promise<GraphExplorerResp> {
        if (req.focusNodeId === "p:2") {
          return {
            ...makeBaseGraph(),
            nodes: [
              { id: "p:2", label: "张伟", type: "协作者", kind: "person", uid: "2" },
              { id: "p:3", label: "陈榕", type: "协作者", kind: "person", uid: "3" },
            ],
            edges: [
              { id: "e:2", source: "p:2", target: "p:3", predicate: "共同 4 段", weight: 4 },
            ],
          };
        }
        return makeBaseGraph();
      },
      async graphEdgeDetail(): Promise<GraphEdgeDetailResp> {
        throw new Error("unused");
      },
    };

    const store = createGraphExplorerStore(port);
    await store.loadGraph("ego", true, 1);
    store.posCache.set("p:1", { x: 0, y: 0 });
    store.posCache.set("p:2", { x: 200, y: 0 });

    const expandNotice = await store.expandNode(store.getSnapshot().graphData!.nodes[1]!);
    expect(expandNotice?.tone).toBe("ok");
    expect(store.getSnapshot().graphData?.nodes.map((n) => n.id)).toEqual(["p:1", "p:2", "p:3"]);
    expect(store.posCache.has("p:3")).toBe(true);

    const projNotice = store.projectConversations(
      store.getSnapshot().graphData!.nodes[0]!,
      store.getSnapshot().graphData!.nodes[1]!,
      [
        {
          convLid: "777",
          convTitle: "产品核心群",
          category: "group",
          episodeCount: 8,
          latestMsgLid: "100",
          lastTimeText: "10:00",
          episodes: [],
        },
      ],
    );
    expect(projNotice?.tone).toBe("ok");
    expect(store.getSnapshot().graphData?.nodes.some((n) => n.id === "conv:777")).toBe(true);
    expect(store.posCache.has("conv:777")).toBe(true);
  });
});

describe("startGraphPhysics sealed Worker-with-fallback seam", () => {
  test("transparently falls back to in-thread d3-force when worker reports error", () => {
    let terminated = false;
    const fakeWorker: LayoutWorker = {
      onmessage: null,
      onerror: null,
      postMessage() {
        // Trigger worker error synchronously after initialize
        const onErr = fakeWorker.onerror as ((ev: ErrorEvent) => void) | null;
        onErr?.(new Event("error") as ErrorEvent);
      },
      terminate() {
        terminated = true;
      },
    };

    const nodes = [
      { id: "a", radius: 16, x: 0, y: 0 },
      { id: "b", radius: 16, x: 100, y: 0 },
    ];
    let ticks = 0;
    const handle = startGraphPhysics(
      nodes,
      [{ source: "a", target: "b" }],
      {
        animate: false,
        prewarmTicks: 10,
        workerFactory: () => fakeWorker,
      },
      () => {
        ticks += 1;
      },
    );

    expect(terminated).toBe(true);
    expect(ticks).toBeGreaterThan(0);
    expect(Number.isFinite(nodes[0]!.x)).toBe(true);
    expect(Number.isFinite(nodes[1]!.x)).toBe(true);

    // Drag, stop, resume, dispose all work uniformly through the single handle.
    nodes[0]!.x = 42;
    nodes[0]!.y = 24;
    handle.drag("drag-start", nodes[0]!);
    handle.drag("drag-end", nodes[0]!);
    handle.stop();
    handle.resume();
    handle.dispose();
  });
});
