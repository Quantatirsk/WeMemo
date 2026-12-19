import { useCallback, useEffect, useRef, useState } from "react";
import {
  FileText,
  FolderSearch,
  MessageSquare,
  Plus,
  Settings2,
  ShieldCheck,
  Sparkles,
  Trash2,
  Users,
} from "lucide-react";

import type { Citation, ContextBinding } from "../../mygo";
import {
  assistantSessionStore,
  useAssistantGlobal,
  useAssistantSlot,
} from "../../lib/assistantStore";
import { AssistantComposer, bindingIcon } from "./AssistantComposer";
import { IndexHealthBanner } from "./IndexHealthBanner";
import { ModelConfigModal } from "./ModelConfigModal";
import { TurnCard } from "./TurnCard";

const STARTER_CARDS = [
  {
    icon: FolderSearch,
    title: "项目与专题复盘",
    desc: "梳理某个项目的时间线、关键结论、责任人与关联文档",
    prompt: "帮我梳理近期我参与推进的重点项目脉络、核心文档与待办事项",
  },
  {
    icon: FileText,
    title: "附件文档深度解读",
    desc: "定位并读取聊天里的 PDF / Word / Excel 全文，提炼核心要点",
    prompt: "帮我找出最近大家讨论最多的方案文档，读取全文并总结核心结论与修改项",
  },
  {
    icon: Users,
    title: "同事协作与专家定位",
    desc: "汇总与某位同事的共同议题、互传文件，或找熟悉某领域的同事",
    prompt: "帮我汇总今年和我协作最密切的几位同事，以及我们共同推进的核心工作",
  },
  {
    icon: MessageSquare,
    title: "历史结论精准回溯",
    desc: "核对某件事当时的原始聊天上下文，附带原文角标一键定位",
    prompt: "帮我查一下最近两周群里提到的重要截点、待确认问题和负责同事",
  },
];

export interface AssistantViewProps {
  active?: boolean;
  onJumpToMessage: (convLid: string, msgLid: string, threadId?: string) => void;
  onOpenKnowledge?: () => void;
}

export function AssistantView({
  active = true,
  onJumpToMessage,
  onOpenKnowledge,
}: AssistantViewProps) {
  const { status, threads } = useAssistantGlobal();
  const {
    thread,
    bindings,
    streamingMsgId,
    isStreaming,
    isCompacting,
    generationMetrics,
    error: errorToast,
    modelSetupRequired,
  } = useAssistantSlot("main");
  const [modelModalOpen, setModelModalOpen] = useState(false);
  const scrollRef = useRef<HTMLDivElement>(null);
  const isNearBottomRef = useRef(true);
  const wasActiveRef = useRef(active);

  useEffect(() => {
    const becameActive = active && !wasActiveRef.current;
    wasActiveRef.current = active;
    if (!active) return;
    void assistantSessionStore.refreshStatus();
    void assistantSessionStore.refreshThreads();
    if (becameActive) {
      void assistantSessionStore.refreshSlotIfIdle("main");
    }
  }, [active]);

  useEffect(() => {
    if (!modelSetupRequired) return;
    setModelModalOpen(true);
    assistantSessionStore.clearModelSetupRequired("main");
  }, [modelSetupRequired]);

  const handleScroll = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    isNearBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 96;
  }, []);

  // Auto-scroll to bottom on new messages / live stream tokens unless user scrolled up.
  const lastMsg = thread?.messages[thread.messages.length - 1];
  const lastMsgContentLen = lastMsg?.content?.length ?? 0;
  const lastMsgThinkingLen = lastMsg?.thinking?.length ?? 0;
  const lastMsgActLen = lastMsg?.activities?.length ?? 0;
  useEffect(() => {
    const el = scrollRef.current;
    if (!el || !isNearBottomRef.current) return;
    el.scrollTop = el.scrollHeight;
  }, [thread?.id, thread?.messages.length, lastMsgContentLen, lastMsgThinkingLen, lastMsgActLen]);

  const handleSelectThread = async (id: string) => {
    isNearBottomRef.current = true;
    await assistantSessionStore.selectThread("main", id, "none").catch(() => {});
  };

  const handleNewThread = () => {
    isNearBottomRef.current = true;
    assistantSessionStore.resetSlotToDefault("main");
  };

  const handleDeleteThread = async (e: React.MouseEvent, id: string) => {
    e.stopPropagation();
    await assistantSessionStore.deleteThread(id);
  };

  const handleSend = async (prompt: string) => {
    isNearBottomRef.current = true;
    await assistantSessionStore.sendMessage("main", prompt);
  };

  const handleRetry = async (msgId: string) => {
    isNearBottomRef.current = true;
    await assistantSessionStore.retryMessage("main", msgId);
  };

  const handleCitationClick = useCallback(
    (cite: Citation) => {
      if (cite.convLid && cite.msgLid) {
        onJumpToMessage(cite.convLid, cite.msgLid, thread?.id);
      }
    },
    [onJumpToMessage, thread?.id],
  );

  const handleBindingsChange = (next: ContextBinding[]) => {
    assistantSessionStore.updateBindings("main", next);
  };

  return (
    <div className="flex h-full w-full min-w-0 bg-white overflow-hidden">
      {/* Left Thread Sidebar */}
      <aside className="w-[236px] shrink-0 border-r border-[#EAECEF] bg-[#FAFBFD] flex flex-col">
        <div className="drag-region h-[52px] shrink-0 px-3 flex items-center justify-between border-b border-[#EAECEF]">
          <div className="flex items-center gap-1.5 text-[13.5px] font-bold text-[#0F172A] no-drag">
            <Sparkles className="size-4 text-[#2683F5]" />
            <span>拾光助手</span>
          </div>
          <button
            type="button"
            onClick={handleNewThread}
            className="no-drag inline-flex items-center gap-1 rounded-lg bg-[#2683F5] px-2.5 py-1 text-[11.5px] font-medium text-white hover:bg-[#1D72DF] cursor-pointer transition-colors"
          >
            <Plus className="size-3.5" />
            <span>新对话</span>
          </button>
        </div>

        <div className="flex-1 overflow-y-auto p-2 flex flex-col gap-1 thin-scroll">
          {threads.length === 0 ? (
            <div className="px-3 py-8 text-center text-[11.5px] text-[#94A3B8] leading-[1.6]">
              还没有历史对话
              <br />
              在右侧直接提问开始检索
            </div>
          ) : (
            threads.map((item) => {
              const activeItem = thread?.id === item.id;
              return (
                <div
                  key={item.id}
                  onClick={() => void handleSelectThread(item.id)}
                  className={`group relative rounded-lg px-2.5 py-2 cursor-pointer transition-colors ${
                    activeItem
                      ? "bg-[#E6F0FD] text-[#1D4ED8]"
                      : "text-[#334155] hover:bg-[#EEF2F7]"
                  }`}
                >
                  <div className="flex items-center justify-between gap-1.5">
                    <span className="min-w-0 flex-1 truncate text-[12.5px] font-medium">
                      {item.title || "新对话"}
                    </span>
                    <button
                      type="button"
                      title="删除对话"
                      onClick={(e) => void handleDeleteThread(e, item.id)}
                      className="opacity-0 group-hover:opacity-100 rounded p-0.5 text-[#94A3B8] hover:bg-white hover:text-[#DC2626] cursor-pointer transition-opacity"
                    >
                      <Trash2 className="size-3" />
                    </button>
                  </div>
                  {item.preview && (
                    <div
                      className={`mt-0.5 truncate text-[11px] ${
                        activeItem ? "text-[#3B82F6]/85" : "text-[#94A3B8]"
                      }`}
                    >
                      {item.preview}
                    </div>
                  )}
                </div>
              );
            })
          )}
        </div>

        {/* Bottom Model Card */}
        <div className="border-t border-[#EAECEF] p-2.5">
          <button
            type="button"
            onClick={() => setModelModalOpen(true)}
            className="w-full rounded-xl border border-[#E2E8F0] bg-white px-3 py-2 text-left hover:border-[#93C5FD] transition-colors cursor-pointer"
          >
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 text-[11.5px] font-semibold text-[#0F172A] truncate">
                <span
                  className={`size-2 shrink-0 rounded-full ${
                    status?.ready ? "bg-[#10B981]" : "bg-[#F59E0B]"
                  }`}
                />
                <span className="truncate">
                  {status?.activeModelLabel || "配置对话模型"}
                </span>
              </span>
              <Settings2 className="size-3.5 shrink-0 text-[#64748B]" />
            </div>
            <div className="mt-0.5 text-[10.5px] text-[#94A3B8] truncate">
              {status?.ready
                ? status.mode === "local"
                  ? "纯离线运行 · 数据不出本机"
                  : "已连接自定义兼容接口"
                : status?.hint || "点击下载本地模型或配置云端接口"}
            </div>
          </button>
        </div>
      </aside>

      {/* Main Conversation Stage */}
      <main className="flex-1 min-w-0 flex flex-col bg-white">
        {/* Top Header */}
        <header className="drag-region h-[52px] shrink-0 border-b border-[#EAECEF] px-5 flex items-center justify-between gap-3">
          <div className="min-w-0 flex items-center gap-2 no-drag">
            <h2 className="truncate text-[14px] font-semibold text-[#0F172A]">
              {thread?.title || "向你的历史记录与文档提问"}
            </h2>
          </div>

          <div className="no-drag flex shrink-0 items-center gap-2">
            <span className="inline-flex items-center gap-1 rounded-full bg-[#ECFDF5] border border-[#D1FAE5] px-2.5 py-0.5 text-[11px] font-medium text-[#059669]">
              <ShieldCheck className="size-3" />
              仅读取本机记录
            </span>
            <button
              type="button"
              onClick={() => setModelModalOpen(true)}
              className="inline-flex items-center gap-1.5 rounded-full border border-[#E2E8F0] bg-[#FAFBFD] px-2.5 py-1 text-[11.5px] font-medium text-[#334155] hover:border-[#93C5FD] hover:text-[#2563EB] cursor-pointer transition-colors"
            >
              <span
                className={`size-1.5 rounded-full ${
                  status?.ready ? "bg-[#10B981]" : "bg-[#F59E0B]"
                }`}
              />
              <span className="max-w-[160px] truncate">
                {status?.activeModelLabel || "对话模型设置"}
              </span>
            </button>
          </div>
        </header>

        {/* Live Local Memory Index Health Banner (build / rebuild / resume guidance) */}
        <IndexHealthBanner active={active} onOpenKnowledge={onOpenKnowledge} />

        {/* Scrollable Thread Body */}
        <div
          ref={scrollRef}
          onScroll={handleScroll}
          className="flex-1 overflow-y-auto px-5 py-6 thin-scroll"
        >
          <div className="mx-auto w-full max-w-[760px]">
            {!thread || thread.messages.length === 0 ? (
              <div className="py-8 flex flex-col items-center">
                <div className="flex size-12 items-center justify-center rounded-2xl bg-gradient-to-br from-[#2683F5] to-[#4F46E5] text-white shadow-md">
                  <Sparkles className="size-6" />
                </div>
                <h1 className="mt-4 text-[18px] font-bold text-[#0F172A]">
                  拾光智能助手
                </h1>
                <p className="mt-1.5 text-center text-[12.5px] text-[#64748B] max-w-[460px] leading-[1.6]">
                  纯只读检索你的本地聊天归档、同事协作关系与 PDF / Word / Excel 附件全文，每条结论都可一键溯源定位原文。
                </p>

                {status && !status.ready && (
                  <div className="mt-5 w-full max-w-[560px] rounded-xl border border-[#FDE68A] bg-[#FFFBEB] px-4 py-3 flex items-center justify-between gap-3">
                    <div className="text-[12px] text-[#92400E] leading-[1.5]">
                      <div className="font-semibold">尚未就绪对话模型</div>
                      <div className="text-[#B45309] mt-0.5">
                        {status.hint || "请一键下载本机离线模型，或配置企业内网 / 云端模型接口"}
                      </div>
                    </div>
                    <button
                      type="button"
                      onClick={() => setModelModalOpen(true)}
                      className="shrink-0 rounded-lg bg-[#2683F5] px-3 py-1.5 text-[12px] font-semibold text-white hover:bg-[#1D72DF] cursor-pointer"
                    >
                      立即配置
                    </button>
                  </div>
                )}

                <div className="mt-6 grid w-full grid-cols-1 sm:grid-cols-2 gap-2.5">
                  {STARTER_CARDS.map((card) => {
                    const Icon = card.icon;
                    return (
                      <button
                        key={card.title}
                        type="button"
                        onClick={() => void handleSend(card.prompt)}
                        className="group rounded-xl border border-[#E6E9EF] bg-[#FAFBFD] p-3.5 text-left transition-all hover:border-[#93C5FD] hover:bg-[#F5F9FF] cursor-pointer"
                      >
                        <div className="flex items-center gap-2 text-[13px] font-semibold text-[#0F172A] group-hover:text-[#1D4ED8]">
                          <Icon className="size-4 text-[#2683F5]" />
                          <span>{card.title}</span>
                        </div>
                        <p className="mt-1 text-[11.5px] leading-[1.5] text-[#64748B]">
                          {card.desc}
                        </p>
                      </button>
                    );
                  })}
                </div>
              </div>
            ) : (
              <div className="flex flex-col gap-5 pb-4">
                {thread.messages.map((msg) =>
                  msg.role === "user" ? (
                    <div key={msg.id} className="flex flex-col items-end gap-1.5">
                      {msg.bindings && msg.bindings.length > 0 && (
                        <div className="flex flex-wrap justify-end gap-1 max-w-[85%]">
                          {msg.bindings.map((b) => (
                            <span
                              key={`${b.kind}:${b.id}`}
                              className="inline-flex items-center gap-1 rounded-full bg-[#EFF6FF] border border-[#DBEAFE] px-2 py-0.5 text-[10.5px] font-medium text-[#2563EB]"
                            >
                              {bindingIcon(b.kind)}
                              <span className="truncate max-w-[160px]">{b.label}</span>
                            </span>
                          ))}
                        </div>
                      )}
                      <div className="max-w-[84%] rounded-2xl rounded-tr-sm bg-[#2683F5] px-4 py-2.5 text-[13.5px] leading-[1.6] text-white whitespace-pre-wrap break-words shadow-xs">
                        {msg.content}
                      </div>
                    </div>
                  ) : (
                    <div key={msg.id} className="min-w-0">
                      <TurnCard
                        message={msg}
                        isStreaming={isStreaming && streamingMsgId === msg.id}
                        onCitationClick={handleCitationClick}
                        onRetry={() => void handleRetry(msg.id)}
                      />
                    </div>
                  ),
                )}
              </div>
            )}
          </div>
        </div>

        {/* Bottom Composer (borderless MetaAgent-style floating zone) */}
        <div className="shrink-0 bg-white px-5 pb-4 pt-1">
          <div className="mx-auto w-full max-w-[760px]">
            {errorToast && (
              <div className="mb-2 rounded-xl border border-[#FECACA] bg-[#FEF2F2] px-3 py-1.5 text-[12px] text-[#B91C1C]">
                {errorToast}
              </div>
            )}
            <AssistantComposer
              bindings={bindings}
              onChangeBindings={handleBindingsChange}
              isStreaming={isStreaming}
              contextUsage={thread?.contextUsage}
              generationMetrics={generationMetrics}
              compaction={thread?.compaction}
              isCompacting={isCompacting}
              modelLabel={status?.activeModelLabel || "配置模型"}
              modelReady={Boolean(status?.ready)}
              onOpenModelSettings={() => setModelModalOpen(true)}
              onSend={(t) => void handleSend(t)}
              onAbort={() => void assistantSessionStore.abort("main")}
            />
          </div>
        </div>
      </main>

      <ModelConfigModal open={modelModalOpen} onClose={() => setModelModalOpen(false)} />
    </div>
  );
}
