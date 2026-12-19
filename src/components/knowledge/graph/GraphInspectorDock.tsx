import {
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  Crosshair,
  ExternalLink,
  Loader2,
  MessageSquare,
  PlusCircle,
  Sparkles,
  User,
  X,
} from "lucide-react";

import type {
  ContextBinding,
  GraphEdgeConversation,
  GraphEdgeDetailResp,
  GraphExplorerNode,
} from "../../../mygo";
import {
  edgePairKey,
  isDrillablePair,
  type GraphExplorerLens,
  type SelectedGraphDetail,
} from "./explorerStore";
import { getGraphNodeColor } from "./presentation";

export interface GraphInspectorDockProps {
  lens: GraphExplorerLens;
  detail: NonNullable<SelectedGraphDetail>;
  expandingId: string | null;
  expandedRelKeys: Record<string, boolean>;
  expandedConvKeys: Record<string, boolean>;
  edgeDetails: Record<string, GraphEdgeDetailResp>;
  edgeDetailLoading: Record<string, boolean>;
  edgeDetailError: Record<string, string>;
  onClose: () => void;
  onFocusNode: (nodeId: string) => void;
  onSelectNode: (nodeId: string) => void;
  onPreviewEdge: (edgeId: string | null) => void;
  onExpandNode: (node: GraphExplorerNode) => void;
  onOpenAsset: (node: GraphExplorerNode) => void;
  onToggleRelExpand: (sourceId: string, targetId: string) => void;
  onToggleConvExpand: (convKey: string) => void;
  onProjectConversations: (
    srcNode: GraphExplorerNode,
    dstNode: GraphExplorerNode,
    convs: GraphEdgeConversation[],
  ) => void;
  onJumpToMessage: (convLid: string, msgLid: string) => void;
  onSelectUser?: (uid: string) => void;
  onAskAssistant?: (binding: ContextBinding, prompt?: string) => void;
  onExitFullscreen: () => void;
}

export function GraphInspectorDock({
  lens,
  detail,
  expandingId,
  expandedRelKeys,
  expandedConvKeys,
  edgeDetails,
  edgeDetailLoading,
  edgeDetailError,
  onClose,
  onFocusNode,
  onSelectNode,
  onPreviewEdge,
  onExpandNode,
  onOpenAsset,
  onToggleRelExpand,
  onToggleConvExpand,
  onProjectConversations,
  onJumpToMessage,
  onSelectUser,
  onAskAssistant,
  onExitFullscreen,
}: GraphInspectorDockProps) {
  const renderDrilldownBody = (
    srcNode: GraphExplorerNode,
    dstNode: GraphExplorerNode,
    compact = false,
  ) => {
    const key = edgePairKey(srcNode.id, dstNode.id);
    const loadingDetail = Boolean(edgeDetailLoading[key]);
    const errText = edgeDetailError[key];
    const edgeDetail = edgeDetails[key];
    const isPersonPair = srcNode.kind === "person" && dstNode.kind === "person";

    if (loadingDetail && !edgeDetail) {
      return (
        <div className="flex items-center gap-1.5 py-2.5 px-2 text-[11.5px] text-[#64748b]">
          <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683f5]" />
          <span>正在加载共同会话与对话片段…</span>
        </div>
      );
    }
    if (errText) {
      return (
        <div className="py-2 px-2.5 text-[11.5px] text-[#b91c1c] bg-[#fef2f2] rounded-md border border-[#fecaca]">
          加载失败：{errText}
        </div>
      );
    }
    if (!edgeDetail) return null;

    if (edgeDetail.conversations.length === 0) {
      return (
        <div className="py-2 px-2 text-[11.5px] text-[#94a3b8]">
          暂无可展开的共同会话记录
        </div>
      );
    }

    return (
      <div className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-1.5 text-[11px] text-[#475569]">
          <div className="flex flex-wrap items-center gap-1.5 tabular-nums">
            <span>
              {isPersonPair ? (
                <>
                  共 <strong className="text-[#0f172a]">{edgeDetail.totalConversations}</strong> 个会话 ·{" "}
                  <strong className="text-[#0f172a]">{edgeDetail.totalEpisodes}</strong> 段
                </>
              ) : (
                <>
                  参与 <strong className="text-[#0f172a]">{edgeDetail.totalEpisodes}</strong> 段对话
                </>
              )}
            </span>
            {(edgeDetail.mentionCount ?? 0) > 0 && (
              <span className="px-1.5 py-0.5 rounded bg-[#eff6ff] text-[#1d4ed8] text-[10px]">
                @提及 {edgeDetail.mentionCount}
              </span>
            )}
            {(edgeDetail.replyCount ?? 0) > 0 && (
              <span className="px-1.5 py-0.5 rounded bg-[#f0fdf4] text-[#15803d] text-[10px]">
                回复 {edgeDetail.replyCount}
              </span>
            )}
          </div>
          {isPersonPair && edgeDetail.conversations.length > 0 && (
            <button
              type="button"
              onClick={() => onProjectConversations(srcNode, dstNode, edgeDetail.conversations)}
              title="将共同群聊作为节点投射到当前画布中"
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-[#bfdbfe] bg-white hover:bg-[#eff6ff] text-[#2563eb] text-[10.5px] font-medium cursor-pointer transition"
            >
              <PlusCircle className="w-3 h-3" />
              <span>投射到画布</span>
            </button>
          )}
        </div>

        <div
          className={`${compact ? "max-h-72" : "max-h-[420px]"} overflow-y-auto thin-scroll space-y-1.5 pr-0.5`}
        >
          {edgeDetail.conversations.map((conv) => {
            const convKey = `${key}::${conv.convLid}`;
            const epList = conv.episodes ?? [];
            const isConvExpanded =
              Boolean(expandedConvKeys[convKey]) || (!isPersonPair && epList.length > 0);
            return (
              <div
                key={conv.convLid}
                className="rounded-lg border border-[#e2e8f0] bg-white overflow-hidden"
              >
                <div className="px-2.5 py-2 flex items-start justify-between gap-2 hover:bg-[#f8fbff] transition">
                  <button
                    type="button"
                    onClick={() => onJumpToMessage(conv.convLid, conv.latestMsgLid || "")}
                    title="穿透进入此会话查看原始聊天记录"
                    className="min-w-0 flex-1 text-left cursor-pointer group"
                  >
                    <div className="flex items-center gap-1.5 min-w-0">
                      <span
                        className={`px-1.5 py-0.25 rounded text-[10px] font-semibold shrink-0 ${
                          conv.category === "dm"
                            ? "bg-[#fef3c7] text-[#b45309]"
                            : "bg-[#ecfdf5] text-[#047857]"
                        }`}
                      >
                        {conv.category === "dm" ? "私聊" : "群聊"}
                      </span>
                      <span className="text-[12px] font-semibold text-[#0f172a] group-hover:text-[#2563eb] truncate transition-colors">
                        {conv.convTitle}
                      </span>
                    </div>
                    <div className="mt-0.5 flex items-center gap-1.5 text-[10.5px] text-[#64748b] tabular-nums">
                      <span>{conv.episodeCount} 段对话</span>
                      {conv.lastTimeText && (
                        <>
                          <span className="opacity-50">·</span>
                          <span>最近 {conv.lastTimeText}</span>
                        </>
                      )}
                    </div>
                    {conv.sampleSnippet && !isConvExpanded && (
                      <div className="mt-1 text-[11px] text-[#475569] line-clamp-1">
                        {conv.sampleSnippet}
                      </div>
                    )}
                  </button>

                  <div className="flex items-center gap-1 shrink-0 pt-0.5">
                    {epList.length > 0 && isPersonPair && (
                      <button
                        type="button"
                        onClick={() => onToggleConvExpand(convKey)}
                        title={isConvExpanded ? "收起对话片段" : "展开具体对话片段"}
                        className="h-6 px-1.5 rounded-md border border-[#e2e8f0] bg-[#f8fafc] hover:bg-[#eff6ff] hover:border-[#93c5fd] text-[#475569] hover:text-[#1d4ed8] text-[10.5px] inline-flex items-center gap-0.5 cursor-pointer transition"
                      >
                        <span>片段</span>
                        {isConvExpanded ? (
                          <ChevronDown className="w-3 h-3" />
                        ) : (
                          <ChevronRight className="w-3 h-3" />
                        )}
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => onJumpToMessage(conv.convLid, conv.latestMsgLid || "")}
                      title="直接进入会话"
                      className="h-6 px-1.5 rounded-md bg-[#eff6ff] hover:bg-[#2683f5] text-[#2563eb] hover:text-white text-[10.5px] font-medium inline-flex items-center gap-0.5 cursor-pointer transition"
                    >
                      <span>进入</span>
                      <ArrowUpRight className="w-3 h-3" />
                    </button>
                  </div>
                </div>

                {isConvExpanded && epList.length > 0 && (
                  <div className="border-t border-[#f1f5f9] bg-[#f8fafc]/85 px-2 py-1.5 space-y-1">
                    {epList.map((ep, idx) => (
                      <button
                        key={ep.episodeId || `${ep.msgLid}-${idx}`}
                        type="button"
                        onClick={() => onJumpToMessage(ep.convLid, ep.msgLid)}
                        title="点击精准定位到这段对话原文"
                        className="w-full px-2 py-1.5 rounded-md bg-white hover:bg-[#eff6ff] border border-transparent hover:border-[#bfdbfe] text-left transition cursor-pointer group"
                      >
                        <div className="flex items-center justify-between gap-2 text-[10.5px] text-[#64748b] tabular-nums">
                          <span>
                            {ep.timeText || "历史对话"}
                            {ep.msgCount > 0 ? ` · ${ep.msgCount} 条消息` : ""}
                          </span>
                          <span className="inline-flex items-center gap-0.5 text-[#2563eb] opacity-75 group-hover:opacity-100 font-medium">
                            定位原文
                            <ArrowUpRight className="w-2.5 h-2.5" />
                          </span>
                        </div>
                        {ep.snippet && (
                          <div className="mt-0.5 text-[11px] text-[#334155] leading-relaxed line-clamp-2">
                            {ep.snippet}
                          </div>
                        )}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      </div>
    );
  };

  const propEntries = Object.entries(
    (detail.kind === "node" ? detail.node.properties : detail.edge.properties) ?? {},
  );

  return (
    <div className="absolute top-4 right-4 bottom-4 z-25 w-[min(368px,calc(100vw-32px))] pointer-events-none flex flex-col">
      <div className="pointer-events-auto max-h-full flex flex-col rounded-xl bg-white/96 backdrop-blur-md border border-[#e2e8f0] shadow-[0_18px_42px_rgba(15,23,42,0.14)] overflow-hidden">
        <div className="px-3.5 py-3 border-b border-[#edf2f7] flex items-start justify-between gap-2">
          <div className="min-w-0">
            <div className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-[#f1f5f9] text-[#334155] text-[10.5px] font-semibold mb-1">
              <span
                className="w-2 h-2 rounded-full"
                style={{
                  backgroundColor:
                    detail.kind === "node" ? getGraphNodeColor(detail.node.type) : "#2563eb",
                }}
              />
              <span>{detail.kind === "node" ? detail.node.type : "关系边"}</span>
            </div>
            <div className="text-[14.5px] font-bold text-[#0f172a] break-words">
              {detail.kind === "node" ? detail.node.label : detail.edge.predicate}
            </div>
          </div>
          <div className="flex items-center gap-1 shrink-0">
            {detail.kind === "node" && (
              <button
                type="button"
                onClick={() => onFocusNode(detail.node.id)}
                title="居中聚焦"
                className="w-6 h-6 rounded-md text-[#64748b] hover:text-[#1d4ed8] hover:bg-[#f1f5f9] inline-flex items-center justify-center cursor-pointer"
              >
                <Crosshair className="w-3.5 h-3.5" />
              </button>
            )}
            <button
              type="button"
              onClick={onClose}
              title="关闭详情"
              className="w-6 h-6 rounded-md text-[#64748b] hover:text-[#0f172a] hover:bg-[#f1f5f9] inline-flex items-center justify-center cursor-pointer"
            >
              <X className="w-3.5 h-3.5" />
            </button>
          </div>
        </div>

        <div className="p-3.5 overflow-y-auto thin-scroll space-y-3 select-text">
          {detail.kind === "node" && lens === "ego" && (
            <div className="flex flex-wrap gap-1.5 select-none">
              {detail.node.expandable && (
                <button
                  type="button"
                  disabled={expandingId === detail.node.id}
                  onClick={() => onExpandNode(detail.node)}
                  className="h-7 px-2.5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
                >
                  {expandingId === detail.node.id ? (
                    <Loader2 className="w-3 h-3 animate-spin" />
                  ) : (
                    <PlusCircle className="w-3 h-3" />
                  )}
                  <span>展开关联</span>
                </button>
              )}
              {detail.node.kind === "person" && detail.node.uid && onSelectUser && (
                <button
                  type="button"
                  onClick={() => onSelectUser(detail.node.uid!)}
                  className="h-7 px-2.5 rounded-lg border border-[#dbe2ec] bg-white hover:bg-[#f8fafc] text-[#334155] text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
                >
                  <User className="w-3 h-3 text-[#2683f5]" />
                  <span>查看名片</span>
                </button>
              )}
              {detail.node.kind === "conv" && detail.node.convLid && (
                <button
                  type="button"
                  onClick={() => onJumpToMessage(detail.node.convLid!, "")}
                  className="h-7 px-2.5 rounded-lg border border-[#dbe2ec] bg-white hover:bg-[#f8fafc] text-[#334155] text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
                >
                  <MessageSquare className="w-3 h-3 text-[#10b981]" />
                  <span>打开群聊</span>
                </button>
              )}
              {detail.node.kind === "asset" && (
                <>
                  {(detail.node.localPath || detail.node.mediaUrl) && (
                    <button
                      type="button"
                      onClick={() => onOpenAsset(detail.node)}
                      className="h-7 px-2.5 rounded-lg border border-[#dbe2ec] bg-white hover:bg-[#f8fafc] text-[#334155] text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
                    >
                      <ExternalLink className="w-3 h-3 text-[#8b5cf6]" />
                      <span>打开文件</span>
                    </button>
                  )}
                  {detail.node.convLid && (
                    <button
                      type="button"
                      onClick={() =>
                        onJumpToMessage(detail.node.convLid!, detail.node.msgLid || "")
                      }
                      className="h-7 px-2.5 rounded-lg border border-[#dbe2ec] bg-white hover:bg-[#f8fafc] text-[#334155] text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
                    >
                      <MessageSquare className="w-3 h-3 text-[#2683f5]" />
                      <span>定位原文</span>
                    </button>
                  )}
                </>
              )}
              {onAskAssistant &&
                (detail.node.kind === "person" ||
                  detail.node.kind === "conv" ||
                  detail.node.kind === "asset") && (
                  <button
                    type="button"
                    onClick={() => {
                      onExitFullscreen();
                      const n = detail.node;
                      if (n.kind === "person" && n.uid) {
                        onAskAssistant(
                          { kind: "person", id: n.uid, label: n.label },
                          `帮我梳理我和${n.label}共同推进的核心事项和互传文档`,
                        );
                      } else if (n.kind === "conv" && n.convLid) {
                        onAskAssistant(
                          { kind: "conv", id: n.convLid, convLid: n.convLid, label: n.label },
                          `总结「${n.label}」近期核心讨论、结论和关键文档`,
                        );
                      } else if (n.kind === "asset") {
                        const name = n.fileName || n.label;
                        onAskAssistant(
                          {
                            kind: "doc",
                            id: n.msgLid || n.id,
                            convLid: n.convLid,
                            msgLid: n.msgLid,
                            label: name,
                          },
                          `完整阅读《${name}》并总结要点以及聊天中的相关讨论`,
                        );
                      }
                    }}
                    className="h-7 px-2.5 rounded-lg border border-[#bfdbfe] bg-[#eff6ff] hover:bg-[#2683f5] text-[#2563eb] hover:text-white text-[11.5px] font-medium inline-flex items-center gap-1 transition cursor-pointer"
                  >
                    <Sparkles className="w-3 h-3" />
                    <span>问助手</span>
                  </button>
                )}
            </div>
          )}

          {propEntries.length > 0 && (
            <div>
              <div className="text-[10.5px] font-bold text-[#64748b] uppercase tracking-wider mb-1.5">
                {detail.kind === "node" ? "节点属性" : "关系属性"}
              </div>
              <div className="grid grid-cols-[auto_1fr] gap-x-2.5 gap-y-1.5 text-[12px] bg-[#f8fafc] border border-[#edf2f7] rounded-lg px-2.5 py-2">
                {propEntries.map(([k, v]) => (
                  <div key={k} className="contents">
                    <span className="text-[#64748b] whitespace-nowrap">{k}</span>
                    <span className="text-[#0f172a] font-medium break-words">{v}</span>
                  </div>
                ))}
              </div>
            </div>
          )}

          {detail.kind === "node" ? (
            <>
              {(
                [
                  { label: "发出关系", items: detail.outgoing },
                  { label: "指向关系", items: detail.incoming },
                ] as const
              ).map(({ label, items }) =>
                items.length > 0 ? (
                  <div key={label}>
                    <div className="flex items-center justify-between gap-2 mb-1.5">
                      <div className="text-[10.5px] font-bold text-[#64748b] uppercase tracking-wider">
                        {label} ({items.length})
                      </div>
                      {lens === "ego" &&
                        items.some(({ peer }) => isDrillablePair(detail.node, peer)) && (
                          <span className="text-[10px] text-[#94a3b8]">点关系标签展开会话</span>
                        )}
                    </div>
                    <div className="space-y-1.5">
                      {items.map(({ edge, peer }) => {
                        const canDrill = lens === "ego" && isDrillablePair(detail.node, peer);
                        const relKey = edgePairKey(detail.node.id, peer.id);
                        const isExpanded = canDrill && Boolean(expandedRelKeys[relKey]);
                        return (
                          <div
                            key={edge.id}
                            onMouseEnter={() => onPreviewEdge(edge.id)}
                            onMouseLeave={() => onPreviewEdge(null)}
                            className={`rounded-lg border transition ${
                              isExpanded
                                ? "border-[#93c5fd] bg-[#f8fbff]"
                                : "border-[#e2e8f0] bg-white hover:border-[#60a5fa] hover:bg-[#f0f7ff]/60"
                            }`}
                          >
                            <div className="px-2 py-1.5 flex items-center justify-between gap-2 text-[12px]">
                              {canDrill ? (
                                <button
                                  type="button"
                                  onClick={() => onToggleRelExpand(detail.node.id, peer.id)}
                                  title={
                                    isExpanded
                                      ? "收起共同会话列表"
                                      : "展开共同会话列表并穿透查看原文"
                                  }
                                  className={`px-1.5 py-0.5 rounded text-[10.5px] font-semibold shrink-0 inline-flex items-center gap-0.5 transition cursor-pointer ${
                                    isExpanded
                                      ? "bg-[#2683f5] text-white"
                                      : "bg-[#eff6ff] hover:bg-[#dbeafe] text-[#1d4ed8]"
                                  }`}
                                >
                                  <span>{edge.predicate}</span>
                                  {isExpanded ? (
                                    <ChevronDown className="w-3 h-3" />
                                  ) : (
                                    <ChevronRight className="w-3 h-3" />
                                  )}
                                </button>
                              ) : (
                                <span className="px-1.5 py-0.5 rounded bg-[#eff6ff] text-[#1d4ed8] text-[10.5px] font-semibold shrink-0">
                                  {edge.predicate}
                                </span>
                              )}
                              <button
                                type="button"
                                onClick={() => {
                                  onSelectNode(peer.id);
                                  onFocusNode(peer.id);
                                }}
                                title={`聚焦并查看「${peer.label}」`}
                                className="min-w-0 flex-1 text-right text-[#0f172a] hover:text-[#2563eb] font-medium truncate cursor-pointer transition-colors"
                              >
                                {peer.label}
                              </button>
                            </div>

                            {isExpanded && (
                              <div className="px-2 pb-2 pt-1.5 border-t border-[#dbeafe]">
                                {renderDrilldownBody(detail.node, peer, true)}
                              </div>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  </div>
                ) : null,
              )}
            </>
          ) : (
            <div className="space-y-3">
              <div>
                <div className="text-[10.5px] font-bold text-[#64748b] uppercase tracking-wider mb-1.5">
                  连接节点
                </div>
                <div className="space-y-1">
                  {(
                    [
                      ["起点", detail.source],
                      ["终点", detail.target],
                    ] as const
                  ).map(([role, node]) =>
                    node ? (
                      <button
                        key={role}
                        type="button"
                        onClick={() => {
                          onSelectNode(node.id);
                          onFocusNode(node.id);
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

              {lens === "ego" &&
                detail.source &&
                detail.target &&
                isDrillablePair(detail.source, detail.target) && (
                  <div>
                    <div className="text-[10.5px] font-bold text-[#64748b] uppercase tracking-wider mb-1.5">
                      {detail.source.kind === "person" && detail.target.kind === "person"
                        ? "共同会话与原文穿透"
                        : "会话对话片段"}
                    </div>
                    {renderDrilldownBody(detail.source, detail.target, false)}
                  </div>
                )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
