import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowUpRight,
  History,
  Plus,
  Search,
  Settings2,
  ShieldCheck,
  Sparkles,
  Trash2,
  X,
} from "lucide-react";

import type { Citation, ContextBinding } from "../../mygo";
import {
  assistantSessionStore,
  useAssistantGlobal,
  useAssistantSlot,
  type AssistantSlotId,
} from "../../lib/assistantStore";
import { AssistantComposer, bindingIcon } from "./AssistantComposer";
import { IndexHealthBanner } from "./IndexHealthBanner";
import { ModelConfigModal } from "./ModelConfigModal";
import { TurnCard } from "./TurnCard";

function quickPromptsFor(binding: ContextBinding | null): string[] {
  if (!binding) {
    return ["总结近期核心讨论", "找出最近发过的关键文档", "梳理近期未闭环待办"];
  }
  switch (binding.kind) {
    case "conv":
      return [
        "总结本群近期重点讨论与结论",
        "提取群里提到的待办与负责同事",
        "梳理群内发过的关键文档附件",
        "读取本群最新发送的文档并总结要点",
      ];
    case "person":
      return [
        `梳理我和${binding.label}今年共同推进的重点事项`,
        `汇总${binding.label}发过哪些关键文件与结论`,
        `我们最近一次重点讨论了什么？`,
      ];
    case "doc":
      return [
        `完整阅读《${binding.label}》并提炼核心要点`,
        `核对聊天里大家对《${binding.label}》的评审意见和待修改项`,
      ];
    default:
      return [
        `围绕「${binding.label}」生成完整专题复盘与时间线`,
        `「${binding.label}」相关有哪些关键文档与核心负责同事？`,
      ];
  }
}

export interface CopilotDrawerProps {
  slot: Exclude<AssistantSlotId, "main">;
  open: boolean;
  /** Auto-bound context from the active Chat conversation or Knowledge entity. */
  defaultBinding: ContextBinding | null;
  onClose: () => void;
  onPromoteToFull?: (threadId: string) => void;
  onOpenKnowledge?: () => void;
  onCitationClick: (citation: Citation) => void;
}

/**
 * Reusable right-side slide-over Copilot drawer embedded into both ChatStage
 * and KnowledgeView, backed by a named slot inside `AssistantSessionStore`.
 */
export function CopilotDrawer({
  slot,
  open,
  defaultBinding,
  onClose,
  onPromoteToFull,
  onOpenKnowledge,
  onCitationClick,
}: CopilotDrawerProps) {
  const { status, threads } = useAssistantGlobal();
  const {
    thread,
    bindings,
    pinnedSource,
    streamingMsgId,
    isStreaming,
    isCompacting,
    generationMetrics,
    error: errorToast,
    modelSetupRequired,
  } = useAssistantSlot(slot);
  const pinnedExternal = pinnedSource !== "none";
  const [modelModalOpen, setModelModalOpen] = useState(false);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [historyQuery, setHistoryQuery] = useState("");
  const scrollRef = useRef<HTMLDivElement>(null);
  const isNearBottomRef = useRef(true);
  const historyWrapRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    void assistantSessionStore.refreshStatus();
    void assistantSessionStore.refreshThreads();
  }, [open]);

  useEffect(() => {
    if (!open || !modelSetupRequired) return;
    setModelModalOpen(true);
    assistantSessionStore.clearModelSetupRequired(slot);
  }, [open, modelSetupRequired, slot]);

  useEffect(() => {
    if (!historyOpen) return;
    void assistantSessionStore.refreshThreads();
    const onDown = (e: MouseEvent) => {
      if (historyWrapRef.current && !historyWrapRef.current.contains(e.target as Node)) {
        setHistoryOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setHistoryOpen(false);
    };
    window.addEventListener("mousedown", onDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("mousedown", onDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [historyOpen]);

  const bindingKey = defaultBinding ? `${defaultBinding.kind}:${defaultBinding.id}` : "";

  useEffect(() => {
    assistantSessionStore.syncDefaultBinding(slot, defaultBinding);
  }, [slot, bindingKey, defaultBinding]);

  const handleCitationClick = useCallback(
    (cite: Citation) => {
      if (cite.convLid) {
        assistantSessionStore.markCitationJump(slot, cite.convLid);
      }
      onCitationClick(cite);
    },
    [onCitationClick, slot],
  );

  const handleResetToCurrentBinding = useCallback(() => {
    setHistoryOpen(false);
    isNearBottomRef.current = true;
    assistantSessionStore.resetSlotToDefault(slot);
  }, [slot]);

  const handleSelectHistoryThread = useCallback(
    async (id: string) => {
      setHistoryOpen(false);
      setHistoryQuery("");
      isNearBottomRef.current = true;
      await assistantSessionStore.selectThread(slot, id, "history").catch(() => {});
    },
    [slot],
  );

  const handleDeleteHistoryThread = useCallback(
    async (e: React.MouseEvent, id: string) => {
      e.stopPropagation();
      await assistantSessionStore.deleteThread(id);
    },
    [],
  );

  const handleBindingsChange = useCallback(
    (next: ContextBinding[]) => {
      assistantSessionStore.updateBindings(slot, next);
    },
    [slot],
  );

  const handleSend = useCallback(
    async (prompt: string) => {
      isNearBottomRef.current = true;
      const titlePrefix = bindings[0]?.label ? `${bindings[0].label} · ` : "";
      await assistantSessionStore.sendMessage(slot, prompt, {
        title: `${titlePrefix}${prompt.slice(0, 18)}`,
      });
    },
    [bindings, slot],
  );

  const handleRetry = useCallback(
    async (msgId: string) => {
      isNearBottomRef.current = true;
      await assistantSessionStore.retryMessage(slot, msgId);
    },
    [slot],
  );

  const handleScroll = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    isNearBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 96;
  }, []);

  const lastMsg = thread?.messages[thread.messages.length - 1];
  const lastContentLen = lastMsg?.content?.length ?? 0;
  const lastThinkingLen = lastMsg?.thinking?.length ?? 0;
  const lastActLen = lastMsg?.activities?.length ?? 0;
  useEffect(() => {
    const el = scrollRef.current;
    if (!el || !isNearBottomRef.current) return;
    el.scrollTop = el.scrollHeight;
  }, [thread?.id, thread?.messages.length, lastContentLen, lastThinkingLen, lastActLen]);

  const pills = useMemo(() => quickPromptsFor(bindings[0] ?? defaultBinding), [bindings, defaultBinding]);

  const filteredThreads = useMemo(() => {
    const q = historyQuery.trim().toLowerCase();
    if (!q) return threads;
    return threads.filter(
      (t) =>
        (t.title || "").toLowerCase().includes(q) ||
        (t.preview || "").toLowerCase().includes(q),
    );
  }, [threads, historyQuery]);

  const showSwitchToCurrent =
    pinnedExternal &&
    Boolean(defaultBinding) &&
    !(
      bindings.length === 1 &&
      bindings[0]?.kind === defaultBinding?.kind &&
      bindings[0]?.id === defaultBinding?.id
    );

  if (!open) return null;

  return (
    <aside className="w-[372px] max-w-[44vw] shrink-0 border-l border-[#EAECEF] bg-white flex flex-col h-full min-h-0">
      {/* Header (52px aligned with ChatStage header) */}
      <div
        ref={historyWrapRef}
        className="relative h-[52px] shrink-0 border-b border-[#EAECEF] px-3 flex items-center justify-between gap-1.5 bg-[#FAFBFD]"
      >
        <div className="min-w-0 flex items-center gap-1.5 text-[12.5px] font-semibold text-[#0F172A]">
          <Sparkles className="size-3.5 shrink-0 text-[#2683F5]" />
          <span className="truncate">
            {pinnedExternal && thread?.title ? thread.title : "随行助手"}
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-0.5">
          {thread?.id && onPromoteToFull && (
            <button
              type="button"
              onClick={() => onPromoteToFull(thread.id)}
              title="在完整助手页面继续对话"
              className="mr-0.5 inline-flex items-center gap-0.5 rounded-md border border-[#E2E8F0] bg-white px-1.5 py-0.5 text-[10.5px] font-medium text-[#475569] hover:border-[#93C5FD] hover:text-[#2563EB] cursor-pointer transition-colors"
            >
              <span>完整打开</span>
              <ArrowUpRight className="size-3" />
            </button>
          )}
          <button
            type="button"
            onClick={() => setHistoryOpen((v) => !v)}
            title="历史对话"
            aria-label="历史对话"
            aria-expanded={historyOpen}
            className={`rounded-md p-1.5 cursor-pointer transition-colors ${
              historyOpen
                ? "bg-[#E6F0FD] text-[#2563EB]"
                : "text-[#64748B] hover:bg-[#EEF2F7] hover:text-[#0F172A]"
            }`}
          >
            <History className="size-3.5" />
          </button>
          <button
            type="button"
            onClick={handleResetToCurrentBinding}
            title="新建对话"
            aria-label="新建对话"
            className="rounded-md p-1.5 text-[#64748B] hover:bg-[#EEF2F7] hover:text-[#0F172A] cursor-pointer transition-colors"
          >
            <Plus className="size-3.5" />
          </button>
          <button
            type="button"
            onClick={() => setModelModalOpen(true)}
            title={status?.activeModelLabel || "对话模型设置"}
            aria-label="对话模型设置"
            className="rounded-md p-1.5 text-[#64748B] hover:bg-[#EEF2F7] hover:text-[#0F172A] cursor-pointer transition-colors"
          >
            <Settings2 className="size-3.5" />
          </button>
          <button
            type="button"
            onClick={onClose}
            title="收起助手"
            aria-label="收起助手"
            className="rounded-md p-1.5 text-[#64748B] hover:bg-[#EEF2F7] hover:text-[#0F172A] cursor-pointer transition-colors"
          >
            <X className="size-3.5" />
          </button>
        </div>

        {/* Compact Historical Threads Popover */}
        {historyOpen && (
          <div className="absolute right-2.5 top-[48px] z-40 w-[276px] max-w-[calc(100%-20px)] rounded-xl border border-[#DCE3ED] bg-white shadow-[0_12px_32px_rgba(15,23,42,0.14)] overflow-hidden">
            <div className="flex items-center justify-between gap-2 border-b border-[#F1F5F9] px-2.5 py-2">
              <span className="text-[11.5px] font-semibold text-[#334155]">
                历史对话{threads.length > 0 ? ` (${threads.length})` : ""}
              </span>
              <button
                type="button"
                onClick={handleResetToCurrentBinding}
                className="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-[#2563EB] hover:bg-[#EFF6FF] cursor-pointer"
              >
                <Plus className="size-3" />
                <span>新对话</span>
              </button>
            </div>

            {threads.length > 5 && (
              <div className="border-b border-[#F1F5F9] px-2 py-1.5">
                <div className="flex items-center gap-1.5 rounded-md bg-[#F8FAFC] px-2 py-1 text-[11.5px]">
                  <Search className="size-3 text-[#94A3B8] shrink-0" />
                  <input
                    type="text"
                    value={historyQuery}
                    onChange={(e) => setHistoryQuery(e.target.value)}
                    placeholder="筛选历史对话…"
                    className="w-full bg-transparent text-[#0F172A] outline-none placeholder:text-[#94A3B8]"
                  />
                </div>
              </div>
            )}

            <div className="max-h-[264px] overflow-y-auto p-1 thin-scroll">
              {filteredThreads.length === 0 ? (
                <div className="py-6 text-center text-[11px] text-[#94A3B8]">
                  {threads.length === 0 ? "暂无历史对话" : "无匹配对话"}
                </div>
              ) : (
                filteredThreads.map((item) => {
                  const isCurrent = thread?.id === item.id;
                  return (
                    <div
                      key={item.id}
                      onClick={() => void handleSelectHistoryThread(item.id)}
                      className={`group flex items-center gap-1.5 rounded-lg px-2 py-1.5 cursor-pointer transition-colors ${
                        isCurrent
                          ? "bg-[#EFF6FF] text-[#1D4ED8]"
                          : "text-[#334155] hover:bg-[#F3F6FA]"
                      }`}
                    >
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-[11.5px] font-medium leading-snug">
                          {item.title || "新对话"}
                        </div>
                        {item.preview && (
                          <div
                            className={`mt-0.5 truncate text-[10.5px] ${
                              isCurrent ? "text-[#3B82F6]/80" : "text-[#94A3B8]"
                            }`}
                          >
                            {item.preview}
                          </div>
                        )}
                      </div>
                      <button
                        type="button"
                        title="删除对话"
                        onClick={(e) => void handleDeleteHistoryThread(e, item.id)}
                        className="opacity-0 group-hover:opacity-100 rounded p-1 text-[#94A3B8] hover:bg-white hover:text-[#DC2626] cursor-pointer transition-opacity shrink-0"
                      >
                        <Trash2 className="size-3" />
                      </button>
                    </div>
                  );
                })
              )}
            </div>
          </div>
        )}
      </div>

      {/* Auto-bound Context Bar */}
      <div className="shrink-0 border-b border-[#F1F5F9] bg-[#F8FBFF] px-3 py-1.5 flex items-center justify-between gap-2 text-[11px]">
        <div className="min-w-0 flex items-center gap-1.5 text-[#1E40AF]">
          {bindings[0] ? (
            <>
              {bindingIcon(bindings[0].kind)}
              <span className="truncate font-medium">
                已绑定：{bindings.map((b) => b.label).join("、")}
              </span>
            </>
          ) : (
            <span className="truncate text-[#64748B]">
              {pinnedExternal ? "跨会话对话" : "未限定范围（全部历史）"}
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {showSwitchToCurrent && (
            <button
              type="button"
              onClick={handleResetToCurrentBinding}
              className="rounded px-1.5 py-0.5 text-[10.5px] font-medium text-[#2563EB] hover:bg-[#DBEAFE]/70 cursor-pointer transition-colors"
            >
              切到当前
            </button>
          )}
          <span className="inline-flex items-center gap-0.5 text-[10px] font-medium text-[#059669]">
            <ShieldCheck className="size-2.5" />
            只读
          </span>
        </div>
      </div>

      {/* Compact Index Health Strip (only shown when index needs build / rebuild / resume) */}
      <IndexHealthBanner active={open} compact onOpenKnowledge={onOpenKnowledge} />

      {/* Messages Area */}
      <div
        ref={scrollRef}
        onScroll={handleScroll}
        className="flex-1 overflow-y-auto px-3 py-3 flex flex-col gap-3 thin-scroll"
      >
        {!thread || thread.messages.length === 0 ? (
          <div className="flex flex-col gap-2.5 py-1">
            {status && !status.ready && (
              <div className="rounded-lg border border-[#FDE68A] bg-[#FFFBEB] p-2.5 text-[11px] text-[#92400E]">
                <div className="font-semibold">尚未配置对话模型</div>
                <div className="mt-0.5 text-[#B45309]">
                  {status.hint || "请一键下载本机离线模型，或配置云端/内网接口"}
                </div>
                <button
                  type="button"
                  onClick={() => setModelModalOpen(true)}
                  className="mt-2 rounded-md bg-[#2683F5] px-2.5 py-1 text-[11px] font-medium text-white hover:bg-[#1D72DF] cursor-pointer"
                >
                  去设置对话模型
                </button>
              </div>
            )}

            <div className="text-[11px] font-medium text-[#64748B]">快捷提问</div>
            <div className="flex flex-col gap-1.5">
              {pills.map((p) => (
                <button
                  key={p}
                  type="button"
                  onClick={() => void handleSend(p)}
                  className="rounded-lg border border-[#E6E9EF] bg-[#FAFBFD] px-2.5 py-1.5 text-left text-[11.5px] text-[#334155] hover:border-[#93C5FD] hover:bg-[#EFF6FF]/60 hover:text-[#1D4ED8] cursor-pointer transition-colors"
                >
                  {p}
                </button>
              ))}
            </div>
          </div>
        ) : (
          thread.messages.map((msg) =>
            msg.role === "user" ? (
              <div key={msg.id} className="flex justify-end">
                <div className="max-w-[90%] rounded-xl rounded-tr-sm bg-[#2683F5] px-3 py-1.5 text-[12px] leading-[1.52] text-white whitespace-pre-wrap break-words">
                  {msg.content}
                </div>
              </div>
            ) : (
              <TurnCard
                key={msg.id}
                message={msg}
                isStreaming={isStreaming && streamingMsgId === msg.id}
                compact
                onCitationClick={handleCitationClick}
                onRetry={() => void handleRetry(msg.id)}
              />
            ),
          )
        )}
      </div>

      {/* Bottom Composer (borderless MetaAgent-style compact floating zone) */}
      <div className="shrink-0 bg-white px-3 pb-3 pt-1">
        {errorToast && (
          <div className="mb-1.5 rounded-lg border border-[#FECACA] bg-[#FEF2F2] px-2.5 py-1 text-[11px] text-[#B91C1C]">
            {errorToast}
          </div>
        )}
        <AssistantComposer
          bindings={bindings}
          onChangeBindings={handleBindingsChange}
          isStreaming={isStreaming}
          compact
          contextUsage={thread?.contextUsage}
          generationMetrics={generationMetrics}
          compaction={thread?.compaction}
          isCompacting={isCompacting}
          placeholder="追问当前内容，或键入 @ 切换范围…"
          onSend={(t) => void handleSend(t)}
          onAbort={() => void assistantSessionStore.abort(slot)}
        />
      </div>

      <ModelConfigModal open={modelModalOpen} onClose={() => setModelModalOpen(false)} />
    </aside>
  );
}
