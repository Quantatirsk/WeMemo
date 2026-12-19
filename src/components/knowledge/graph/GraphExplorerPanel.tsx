import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import {
  ChevronDown,
  ChevronUp,
  Crosshair,
  GitBranch,
  Loader2,
  Maximize2,
  Minimize2,
  Network,
  Pause,
  Play,
  RefreshCw,
  Search,
  X,
  ZoomIn,
  ZoomOut,
} from "lucide-react";

import {
  SessionService,
  type ContextBinding,
  type GraphEdgeConversation,
  type GraphExplorerNode,
  type Status as KGStatus,
} from "../../../mygo";
import { deriveKGIndexState } from "../../../lib/kgStatusCache";
import type { PreviewTarget } from "../../../lib/previewTypes";
import { KGIndexGate } from "../KGIndexGate";
import {
  createGraphExplorerStore,
  selectSearchHits,
  selectSelectedDetail,
  selectTypeCounts,
  type GraphExplorerLens,
} from "./explorerStore";
import { GraphInspectorDock } from "./GraphInspectorDock";
import { GraphSvgCanvas, type GraphCanvasHandle } from "./GraphSvgCanvas";
import { getGraphNodeColor } from "./presentation";

export type { GraphExplorerLens };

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
  onAskAssistant?: (binding: ContextBinding, prompt?: string) => void;
  onNotice: (notice: { tone: "ok" | "err" | "info"; text: string } | null) => void;
}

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
  onAskAssistant,
  onNotice,
}: GraphExplorerPanelProps) {
  const [store] = useState(() => createGraphExplorerStore());
  const snap = useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot);

  const [overviewTab, setOverviewTab] = useState<"types" | "search">("types");
  const [overviewCollapsed, setOverviewCollapsed] = useState(false);
  const [isFullscreen, setIsFullscreen] = useState(false);

  const canvasRef = useRef<GraphCanvasHandle | null>(null);
  const { hasIndexed } = deriveKGIndexState(status);

  useEffect(() => {
    if (!active || !hasIndexed) return;
    const req = store.ensureLoaded(refreshTick);
    if (!req) return;
    void req.then((notice) => {
      if (notice) onNotice(notice);
    });
  }, [active, hasIndexed, snap.lens, refreshTick, store, onNotice]);

  // Escape exits fullscreen first, then clears selection.
  useEffect(() => {
    if (!active) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (isFullscreen) {
        setIsFullscreen(false);
      } else if (snap.selected) {
        store.selectItem(null);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [active, isFullscreen, snap.selected, store]);

  // Re-fit smoothly when toggling fullscreen.
  useEffect(() => {
    if (!snap.graphData) return;
    const timer = window.setTimeout(() => canvasRef.current?.fitView(true), 60);
    return () => window.clearTimeout(timer);
  }, [isFullscreen, snap.graphData]);

  const handleTogglePause = useCallback(() => {
    const nextPaused = store.toggleSimPaused();
    canvasRef.current?.setPaused(nextPaused);
  }, [store]);

  const handleReload = useCallback(() => {
    void store.loadGraph(snap.lens, true, refreshTick).then((notice) => {
      if (notice) onNotice(notice);
    });
  }, [store, snap.lens, refreshTick, onNotice]);

  const handleExpandNode = useCallback(
    (node: GraphExplorerNode) => {
      void store.expandNode(node).then((notice) => {
        if (notice) onNotice(notice);
      });
    },
    [store, onNotice],
  );

  const handleProjectConversations = useCallback(
    (srcNode: GraphExplorerNode, dstNode: GraphExplorerNode, convs: GraphEdgeConversation[]) => {
      const notice = store.projectConversations(srcNode, dstNode, convs);
      if (notice) onNotice(notice);
    },
    [store, onNotice],
  );

  const handleOpenAsset = useCallback(
    (node: GraphExplorerNode) => {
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
        void SessionService.openLocalFile(node.localPath).catch((e) => {
          onNotice({ tone: "err", text: `无法打开文件: ${String(e)}` });
        });
        return;
      }
      if (node.convLid) {
        onJumpToMessage(node.convLid, node.msgLid || "");
      }
    },
    [onPreviewFile, onNotice, onJumpToMessage],
  );

  const typeCounts = useMemo(() => selectTypeCounts(snap.graphData), [snap.graphData]);
  const searchHits = useMemo(
    () => selectSearchHits(snap.graphData, snap.searchQuery),
    [snap.graphData, snap.searchQuery],
  );
  const selectedDetail = useMemo(
    () => selectSelectedDetail(snap.graphData, snap.selected),
    [snap.graphData, snap.selected],
  );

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
        <KGIndexGate
          status={status}
          icon={Network}
          syncingTitle="正在构建关系图谱…"
          unconfiguredTitle="先完成配置，解锁交互式图谱"
          unconfiguredDesc="配置完成后即可探索你的协作生态关系网与底层实体结构。"
          pausedTitle="图谱构建已暂停"
          pausedDesc="当前进度已保存，点击继续构建即可从断点恢复。"
          unbuiltTitle="尚未构建关系图谱"
          unbuiltDesc="配置已就绪，开始构建后即可在画布中自由探索人物、部门、群聊与文档之间的关联。"
          onOpenSettings={onOpenSettings}
          onStartSync={onStartSync}
          onCancelSync={onCancelSync}
        />
      </div>
    );
  }

  return (
    <div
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
          const isCurrent = snap.lens === item.id;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => store.setLens(item.id)}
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

      {/* Left Floating Overview & Controls Glass Dock */}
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
                onClick={() => canvasRef.current?.zoomBy(1.25)}
                title="放大"
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                <ZoomIn className="w-3.5 h-3.5" />
              </button>
              <button
                type="button"
                onClick={() => canvasRef.current?.zoomBy(0.8)}
                title="缩小"
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                <ZoomOut className="w-3.5 h-3.5" />
              </button>
              <button
                type="button"
                onClick={() => canvasRef.current?.fitView(true)}
                title="居中适配画面"
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                <Crosshair className="w-3.5 h-3.5" />
              </button>
              <button
                type="button"
                onClick={handleTogglePause}
                title={snap.simPaused ? "恢复物理布局" : "暂停物理布局"}
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                {snap.simPaused ? <Play className="w-3.5 h-3.5" /> : <Pause className="w-3.5 h-3.5" />}
              </button>
              <button
                type="button"
                onClick={handleReload}
                title="重置当前画布"
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                <RefreshCw className={`w-3.5 h-3.5 ${snap.loading ? "animate-spin" : ""}`} />
              </button>
              <button
                type="button"
                onClick={() => setIsFullscreen((v) => !v)}
                title={isFullscreen ? "退出全屏" : "全屏查看"}
                className="w-6 h-6 rounded-md text-[#475569] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center transition cursor-pointer"
              >
                {isFullscreen ? (
                  <Minimize2 className="w-3.5 h-3.5" />
                ) : (
                  <Maximize2 className="w-3.5 h-3.5" />
                )}
              </button>
            </div>
          </div>

          {overviewTab === "types" ? (
            <div>
              <div className="flex items-center justify-between gap-2">
                <div className="text-[11px] text-[#64748b] truncate">
                  {snap.graphData?.subtitle || "悬停节点查看邻域，点击展开详情"}
                </div>
                <button
                  type="button"
                  onClick={() => setOverviewCollapsed((v) => !v)}
                  className="text-[11px] text-[#64748b] hover:text-[#111827] inline-flex items-center gap-0.5 shrink-0 cursor-pointer"
                >
                  <span>{overviewCollapsed ? "展开" : "收起"}</span>
                  {overviewCollapsed ? (
                    <ChevronDown className="w-3 h-3" />
                  ) : (
                    <ChevronUp className="w-3 h-3" />
                  )}
                </button>
              </div>
              {!overviewCollapsed && typeCounts.length > 0 && (
                <div className="flex flex-wrap gap-1.5 mt-2.5">
                  {typeCounts.map(([type, cnt]) => {
                    const isActive = snap.activeLegendTypes.includes(type);
                    return (
                      <button
                        key={type}
                        type="button"
                        onClick={() => store.toggleLegendType(type)}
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
                  value={snap.searchQuery}
                  onChange={(e) => store.setSearchQuery(e.target.value)}
                  placeholder="搜索人名、部门、群名或文件名…"
                  className="w-full h-8 pl-8 pr-7 rounded-lg border border-[#cbd5e1] bg-white text-[12px] text-[#0f172a] placeholder:text-[#94a3b8] focus:outline-none focus:border-[#2563eb]"
                />
                {snap.searchQuery && (
                  <button
                    type="button"
                    onClick={() => store.setSearchQuery("")}
                    className="absolute right-2 top-1/2 -translate-y-1/2 text-[#94a3b8] hover:text-[#475569] cursor-pointer"
                  >
                    <X className="w-3.5 h-3.5" />
                  </button>
                )}
              </div>
              {snap.searchQuery.trim() && (
                <div className="max-h-40 overflow-y-auto thin-scroll space-y-1">
                  {searchHits.length === 0 ? (
                    <div className="text-[11px] text-[#94a3b8] px-1 py-1">未找到匹配节点</div>
                  ) : (
                    searchHits.map((n) => (
                      <button
                        key={n.id}
                        type="button"
                        onClick={() => {
                          store.selectItem({ kind: "node", id: n.id });
                          canvasRef.current?.focusNode(n.id);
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
              画布节点 <strong className="text-[#0f172a]">{snap.graphData?.nodes.length ?? 0}</strong>
            </span>
            <span>
              关系边 <strong className="text-[#0f172a]">{snap.graphData?.edges.length ?? 0}</strong>
            </span>
            <span
              title={`全库共 ${(snap.graphData?.totalStoreNodes ?? 0).toLocaleString()} 个实体节点 · ${(snap.graphData?.totalStoreEdges ?? 0).toLocaleString()} 条关系边`}
            >
              全库 <strong className="text-[#0f172a]">{(snap.graphData?.totalStoreNodes ?? 0).toLocaleString()}</strong> 点
            </span>
          </div>
        </div>
      </div>

      {/* Right Floating Detail Inspector Dock */}
      {selectedDetail && (
        <GraphInspectorDock
          lens={snap.lens}
          detail={selectedDetail}
          expandingId={snap.expandingId}
          expandedRelKeys={snap.expandedRelKeys}
          expandedConvKeys={snap.expandedConvKeys}
          edgeDetails={snap.edgeDetails}
          edgeDetailLoading={snap.edgeDetailLoading}
          edgeDetailError={snap.edgeDetailError}
          onClose={() => store.selectItem(null)}
          onFocusNode={(id) => canvasRef.current?.focusNode(id)}
          onSelectNode={(id) => store.selectItem({ kind: "node", id })}
          onPreviewEdge={(id) => store.setPreviewEdge(id)}
          onExpandNode={handleExpandNode}
          onOpenAsset={handleOpenAsset}
          onToggleRelExpand={(s, t) => store.toggleRelExpand(s, t)}
          onToggleConvExpand={(k) => store.toggleConvExpand(k)}
          onProjectConversations={handleProjectConversations}
          onJumpToMessage={onJumpToMessage}
          onSelectUser={onSelectUser}
          onAskAssistant={onAskAssistant}
          onExitFullscreen={() => setIsFullscreen(false)}
        />
      )}

      {/* Subtle Bottom Hint Bar */}
      <div className="absolute left-1/2 -translate-x-1/2 bottom-3.5 z-10 pointer-events-none px-3.5 py-1 rounded-full bg-white/88 backdrop-blur-sm border border-[#dbe2ec] text-[11px] text-[#475569] shadow-xs whitespace-nowrap">
        悬停高亮邻域 · 拖拽节点实时联动 · 点击查看详情{snap.lens === "ego" ? "并展开关联" : ""} · 滚轮缩放
      </div>

      {/* Loading Overlay */}
      {snap.loading && (
        <div className="absolute inset-0 z-30 bg-[#f8fafc]/70 backdrop-blur-[3px] flex items-center justify-center gap-2 text-[12.5px] text-[#475569]">
          <Loader2 className="w-4 h-4 animate-spin text-[#2683f5]" />
          <span>正在加载{snap.lens === "schema" ? "存储模型" : "协作生态"}…</span>
        </div>
      )}

      {/* Empty Overlay */}
      {!snap.loading && snap.graphData && snap.graphData.nodes.length === 0 && (
        <div className="absolute inset-0 z-15 flex flex-col items-center justify-center gap-2 text-[#64748b]">
          <GitBranch className="w-7 h-7 opacity-40" />
          <div className="text-[13px]">当前视图暂无可展示的节点数据</div>
        </div>
      )}

      {/* SVG Force-Directed Vector Canvas */}
      <GraphSvgCanvas
        ref={canvasRef}
        graphData={snap.graphData}
        lens={snap.lens}
        posCache={store.posCache}
        selected={snap.selected}
        hoveredNodeId={snap.hoveredNodeId}
        previewEdgeId={snap.previewEdgeId}
        activeLegendTypes={snap.activeLegendTypes}
        searchQuery={snap.searchQuery}
        simPaused={snap.simPaused}
        onSelect={(item) => store.selectItem(item)}
        onHoverNode={(id) => store.setHoveredNode(id)}
        onPreviewEdge={(id) => store.setPreviewEdge(id)}
      />
    </div>
  );
}
