import * as React from "react";
import { useState } from "react";
import { AnimatePresence, motion, useReducedMotion } from "motion/react";
import {
  AlertTriangle,
  ArrowUpRight,
  BookOpen,
  Check,
  ChevronDown,
  Copy,
  FileText,
  MessageSquare,
  RotateCcw,
} from "lucide-react";

import type { Citation, Message } from "../../mygo";
import { ActivityTimeline } from "./ActivityTimeline";
import { AssistantMarkdown } from "./AssistantMarkdown";
import { formatTokensPerSecond } from "./ContextUsageIndicator";
import { useStreamingAnswer } from "./StreamingText";
import { formatToolDuration } from "./toolMeta";
import "./agent.css";

export interface TurnCardProps {
  message: Message;
  isStreaming: boolean;
  compact?: boolean;
  onCitationClick?: (citation: Citation) => void;
  onRetry?: () => void;
}

/**
 * Ported from MetaAgent `TurnCard.tsx`:
 * composes MetaAgent's borderless `ActivityTimeline` (reasoning + read-only tool trace),
 * smooth streaming `AssistantMarkdown` with inline hoverable/clickable `[1]` citation pills,
 * and a compact optional footer drawer (`引用 N 处`) collapsed by default so all cited sources
 * remain accessible without cluttering the conversation.
 */
export const TurnCard = React.memo(function TurnCard({
  message,
  isStreaming,
  compact = false,
  onCitationClick,
  onRetry,
}: TurnCardProps) {
  const [copied, setCopied] = useState(false);
  const [citationsOpen, setCitationsOpen] = useState(false);
  const reduceMotion = useReducedMotion();
  // True when re-mounting a TurnCard that already accumulated text in the background before switching back.
  const mountedWithContentRef = React.useRef(Boolean(message.content));

  const activities = message.activities ?? [];
  const citations = message.citations ?? [];
  const speedLabel = formatTokensPerSecond(message.generationMetrics);
  const hasRunningTool = activities.some((a) => a.status === "running" || a.status === "pending");
  const hasThinking = Boolean(message.thinking?.trim());
  const { visibleContent } = useStreamingAnswer(message.content || "", isStreaming);

  // MetaAgent TurnPhase state machine: pending -> tool_active -> awaiting -> streaming -> complete
  const turnPhase = !isStreaming
    ? "complete"
    : visibleContent
      ? "streaming"
      : hasRunningTool
        ? "tool_active"
        : activities.length > 0
          ? "awaiting"
          : "pending";
  const isThinkingPhase = turnPhase === "pending" || turnPhase === "awaiting";
  const showReasoning = hasThinking || isThinkingPhase;
  const reasoningPlaceholder =
    turnPhase === "awaiting" ? "正在综合检索结果…" : "正在分析问题与本地记录…";

  const handleCopy = () => {
    if (!message.content) return;
    void navigator.clipboard.writeText(message.content).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    });
  };

  return (
    <div className="ma-turn-surface group flex flex-col min-w-0">
      {/* MetaAgent Borderless Activity Timeline & Unified Reasoning Panel */}
      <ActivityTimeline
        thinking={message.thinking}
        showReasoning={showReasoning}
        reasoningActive={isStreaming}
        thinkingRunning={isStreaming && !visibleContent}
        reasoningPlaceholder={reasoningPlaceholder}
        activities={activities}
        isComplete={!isStreaming}
        compact={compact}
      />

      {/* Streaming Markdown answer with inline hoverable & clickable citation badges */}
      {visibleContent && (
        <div className="min-w-0">
          <AssistantMarkdown
            citations={citations}
            isStreaming={isStreaming}
            settleInitial={mountedWithContentRef.current}
            compact={compact}
            onCitationClick={onCitationClick}
          >
            {visibleContent}
          </AssistantMarkdown>
        </div>
      )}

      {/* Error banner */}
      {message.error && (
        <div className="mt-2 flex items-start gap-2 rounded-lg border border-[#FECACA] bg-[#FEF2F2] px-3 py-2 text-[12px] text-[#B91C1C]">
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <div className="min-w-0 flex-1 break-words">{message.error}</div>
          {onRetry && (
            <button
              type="button"
              onClick={onRetry}
              className="inline-flex shrink-0 items-center gap-1 rounded border border-[#FCA5A5] bg-white px-2 py-0.5 text-[11px] font-medium text-[#B91C1C] hover:bg-[#FEE2E2] cursor-pointer"
            >
              <RotateCcw className="size-3" />
              重试
            </button>
          )}
        </div>
      )}

      {/* Aborted note */}
      {!isStreaming && message.stopReason === "aborted" && !message.error && (
        <div className="mt-1.5 text-[11.5px] text-[#94A3B8]">已停止本次生成</div>
      )}

      {/* Footer actions + Optional Collapsed Full Citations List */}
      {!isStreaming && (visibleContent || message.error || message.stopReason === "aborted") && (
        <div className="mt-2 flex flex-col gap-1.5">
          <div className="flex items-center gap-2 text-[11.5px] text-[#94A3B8]">
            {citations.length > 0 && (
              <button
                type="button"
                aria-expanded={citationsOpen}
                onClick={() => setCitationsOpen((v) => !v)}
                className={`inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] font-medium transition-colors cursor-pointer ${
                  citationsOpen
                    ? "bg-[#EFF6FF] text-[#2563EB]"
                    : "text-[#64748B] hover:bg-[#F1F5F9] hover:text-[#1E293B]"
                }`}
              >
                <BookOpen className="size-3" />
                <span>引用 {citations.length} 处</span>
                <ChevronDown
                  className={`size-3 transition-transform duration-150 ${
                    citationsOpen ? "rotate-180" : ""
                  }`}
                />
              </button>
            )}

            <div className="ma-turn-actions flex items-center gap-1.5">
              {visibleContent && (
                <button
                  type="button"
                  onClick={handleCopy}
                  className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 hover:bg-[#F1F5F9] hover:text-[#334155] cursor-pointer transition-colors"
                >
                  {copied ? (
                    <>
                      <Check className="size-3 text-[#059669]" />
                      <span className="text-[#059669]">已复制</span>
                    </>
                  ) : (
                    <>
                      <Copy className="size-3" />
                      <span>复制</span>
                    </>
                  )}
                </button>
              )}
              {onRetry && (
                <button
                  type="button"
                  onClick={onRetry}
                  className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 hover:bg-[#F1F5F9] hover:text-[#334155] cursor-pointer transition-colors"
                >
                  <RotateCcw className="size-3" />
                  <span>重试</span>
                </button>
              )}
            </div>

            {(speedLabel || (message.durationMs && message.durationMs >= 1000)) && (
              <span
                className="ml-auto inline-flex items-center gap-1.5 tabular-nums font-mono text-[10.5px] text-[#94A3B8]"
                title={
                  message.generationMetrics
                    ? `${message.generationMetrics.estimated ? "约 " : ""}${message.generationMetrics.outputTokens} tokens · ${(message.generationMetrics.elapsedMs / 1000).toFixed(1)}s`
                    : undefined
                }
              >
                {speedLabel && <span className="text-[#64748B]">{speedLabel}</span>}
                {speedLabel && message.durationMs && message.durationMs >= 1000 && (
                  <span aria-hidden="true">·</span>
                )}
                {message.durationMs && message.durationMs >= 1000
                  ? formatToolDuration(message.durationMs)
                  : null}
              </span>
            )}
          </div>

          <AnimatePresence initial={false}>
            {citationsOpen && citations.length > 0 && (
              <motion.div
                initial={{ gridTemplateRows: "0fr", opacity: 0 }}
                animate={{ gridTemplateRows: "1fr", opacity: 1 }}
                exit={{ gridTemplateRows: "0fr", opacity: 0 }}
                transition={{ duration: reduceMotion ? 0 : 0.18, ease: [0.23, 1, 0.32, 1] }}
                className="grid overflow-hidden"
              >
                <div className="min-h-0 overflow-hidden">
                  <div className="max-h-60 overflow-y-auto rounded-lg border border-[#E6E9EF] bg-[#FAFBFD] divide-y divide-[#F1F5F9] thin-scroll">
                    {citations.map((c) => {
                      const isDoc = c.kind === "document" || Boolean(c.fileName);
                      return (
                        <button
                          key={`${c.convLid}:${c.msgLid}:${c.index}`}
                          type="button"
                          onClick={() => onCitationClick?.(c)}
                          className="group/cite flex w-full items-start gap-2 px-2.5 py-2 text-left hover:bg-[#EFF6FF]/60 cursor-pointer transition-colors min-w-0"
                        >
                          <span className="mt-0.5 inline-flex h-[17px] min-w-[17px] shrink-0 items-center justify-center rounded-full border border-[#BFDBFE] bg-[#EFF6FF] px-1 text-[10px] font-semibold text-[#2563EB] tabular-nums">
                            {c.index}
                          </span>
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-1.5 text-[11.5px] font-medium text-[#1E293B]">
                              {isDoc ? (
                                <FileText className="size-3 shrink-0 text-[#D97706]" />
                              ) : (
                                <MessageSquare className="size-3 shrink-0 text-[#2683F5]" />
                              )}
                              <span className="truncate">
                                {c.fileName || c.convTitle || "聊天原文"}
                              </span>
                              {(c.senderName || c.timeText) && (
                                <span className="shrink-0 text-[10.5px] font-normal text-[#94A3B8]">
                                  {[c.senderName, c.timeText].filter(Boolean).join(" · ")}
                                </span>
                              )}
                            </div>
                            {c.snippet && (
                              <div className="mt-0.5 line-clamp-1 text-[11px] text-[#64748B]">
                                {c.snippet}
                              </div>
                            )}
                          </div>
                          <ArrowUpRight className="mt-0.5 size-3.5 shrink-0 text-[#94A3B8] group-hover/cite:text-[#2563EB] transition-colors" />
                        </button>
                      );
                    })}
                  </div>
                </div>
              </motion.div>
            )}
          </AnimatePresence>
        </div>
      )}
    </div>
  );
});
