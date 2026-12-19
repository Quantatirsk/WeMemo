import * as React from "react";
import { useEffect, useRef, useState } from "react";
import { Loader2, Minimize2 } from "lucide-react";

import type { CompactionState, ContextUsage, GenerationMetrics } from "../../mygo";

export function formatContextTokenCount(tokens: number | null | undefined): string {
  if (tokens == null || !Number.isFinite(tokens) || tokens < 0) return "—";
  if (tokens >= 1_000_000) return `${(tokens / 1_000_000).toFixed(1).replace(/\.0$/, "")}M`;
  if (tokens >= 1_000) return `${(tokens / 1_000).toFixed(1).replace(/\.0$/, "")}K`;
  return String(Math.round(tokens));
}

export function computeTokensPerSecond(
  metrics: GenerationMetrics | null | undefined,
): number | null {
  if (!metrics || metrics.elapsedMs < 150 || metrics.outputTokens <= 0) return null;
  const speed = (metrics.outputTokens * 1000) / metrics.elapsedMs;
  if (!Number.isFinite(speed) || speed <= 0) return null;
  return speed;
}

export function formatTokensPerSecond(
  metrics: GenerationMetrics | null | undefined,
): string | null {
  const speed = computeTokensPerSecond(metrics);
  if (speed === null) return null;
  return `${speed.toFixed(1)} tok/s`;
}

export interface ContextUsageIndicatorProps {
  contextUsage?: ContextUsage | null;
  generationMetrics?: GenerationMetrics | null;
  compaction?: CompactionState | null;
  isCompacting?: boolean;
  compact?: boolean;
}

/**
 * Ported from MetaAgent `ContextUsageIndicator.tsx`:
 * displays a circular context-window ring, occupancy percentage, and live/final
 * output speed (`tok/s`) inside the composer toolbar, with an expandable popover
 * showing detailed context utilization, auto-compaction state, and token throughput.
 */
export function ContextUsageIndicator({
  contextUsage,
  generationMetrics,
  compaction,
  isCompacting = false,
  compact = false,
}: ContextUsageIndicatorProps) {
  const [open, setOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    window.addEventListener("mousedown", onDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("mousedown", onDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const usedTokens =
    contextUsage && Number.isFinite(contextUsage.usedTokens) && contextUsage.usedTokens >= 0
      ? contextUsage.usedTokens
      : null;
  const limitTokens =
    contextUsage && Number.isFinite(contextUsage.limitTokens) && contextUsage.limitTokens > 0
      ? contextUsage.limitTokens
      : null;
  const rawPercent =
    usedTokens !== null && limitTokens !== null ? (usedTokens / limitTokens) * 100 : null;
  const fillPercent = rawPercent === null ? 0 : Math.min(100, Math.max(0, rawPercent));
  const percentLabel = rawPercent === null ? "—" : `${Math.round(rawPercent)}%`;

  const tone: "unknown" | "normal" | "warning" | "critical" =
    rawPercent === null
      ? "unknown"
      : rawPercent >= 95
        ? "critical"
        : rawPercent >= 80
          ? "warning"
          : "normal";

  const ringColor =
    tone === "critical"
      ? "text-[#EF4444]"
      : tone === "warning"
        ? "text-[#F59E0B]"
        : tone === "normal"
          ? "text-[#10B981]"
          : "text-[#CBD5E1]";

  const barBg =
    tone === "critical"
      ? "bg-[#EF4444]"
      : tone === "warning"
        ? "bg-[#F59E0B]"
        : "bg-[#10B981]";

  const speedLabel = formatTokensPerSecond(generationMetrics);

  // Progressive disclosure: stay hidden on fresh empty threads until context or throughput exists.
  if (usedTokens === null && !speedLabel && !isCompacting) {
    return null;
  }

  const summaryTitle = [
    usedTokens !== null && limitTokens !== null
      ? `上下文 ${formatContextTokenCount(usedTokens)} / ${formatContextTokenCount(limitTokens)} (${percentLabel})`
      : null,
    speedLabel,
    isCompacting ? "正在自动精简早期上下文" : null,
  ]
    .filter(Boolean)
    .join(" · ");

  return (
    <div ref={wrapRef} className="relative inline-flex items-center">
      <button
        type="button"
        data-context-usage="true"
        data-usage-tone={tone}
        onClick={() => setOpen((v) => !v)}
        title={summaryTitle}
        aria-label={summaryTitle}
        aria-expanded={open}
        aria-busy={isCompacting}
        className={`inline-flex items-center gap-1 rounded-lg font-normal text-[#16283D]/65 hover:bg-[#16283D]/[0.05] hover:text-[#16283D] cursor-pointer transition-colors ${
          compact ? "h-7 px-1.5 text-[11px]" : "h-7 px-1.5 text-[11.5px]"
        } ${open ? "bg-[#16283D]/[0.06] text-[#16283D]" : ""}`}
      >
        <svg
          viewBox="0 0 20 20"
          className={`size-3.5 shrink-0 -rotate-90 ${ringColor} ${
            isCompacting ? "animate-pulse" : ""
          }`}
          aria-hidden="true"
        >
          <circle
            cx="10"
            cy="10"
            r="8"
            fill="none"
            stroke="currentColor"
            strokeWidth="2.4"
            className="text-[#CBD5E1]/60"
            strokeDasharray={rawPercent === null ? "2 3" : undefined}
          />
          {fillPercent > 0 && (
            <circle
              cx="10"
              cy="10"
              r="8"
              fill="none"
              stroke="currentColor"
              strokeWidth="2.4"
              pathLength="100"
              strokeDasharray="100"
              strokeDashoffset={100 - fillPercent}
              strokeLinecap="round"
              className="transition-[stroke-dashoffset] duration-300"
            />
          )}
        </svg>

        <span className="inline-flex items-center whitespace-nowrap tabular-nums">
          {isCompacting ? (
            <span className="inline-flex items-center gap-1 text-[#2563EB] font-medium">
              <Loader2 className="size-2.5 animate-spin" />
              <span>精简上下文…</span>
            </span>
          ) : (
            <>
              <span data-context-percent>{percentLabel}</span>
              {speedLabel && (
                <>
                  <span aria-hidden="true" className="mx-1.5 h-3 w-px bg-[#16283D]/18" />
                  <span data-generation-speed className="text-[#16283D]/70">
                    {speedLabel}
                  </span>
                </>
              )}
            </>
          )}
        </span>
      </button>

      {open && (
        <div
          data-context-usage-popover="true"
          className="ma-composer-popover absolute bottom-full right-0 mb-2 w-[268px] max-w-[calc(100vw-32px)] rounded-xl p-3 z-30 text-[11.5px] text-[#16283D]/80"
        >
          <div className="flex items-center justify-between gap-2">
            <span className="font-semibold text-[#0F172A]">上下文压缩窗口</span>
            <span className="inline-flex items-center gap-1 rounded-full bg-[#EFF6FF] px-2 py-0.5 text-[10px] font-medium text-[#2563EB]">
              <Minimize2 className="size-2.5" />
              {isCompacting ? "压缩中" : compaction ? "已自动精简" : "自动压缩"}
            </span>
          </div>

          <div className="mt-1.5 flex items-center justify-between gap-2 text-[11px] tabular-nums text-[#64748B]">
            <span>
              {formatContextTokenCount(usedTokens)} / {formatContextTokenCount(limitTokens)}
              {contextUsage?.contextWindow
                ? `（总窗口 ${formatContextTokenCount(contextUsage.contextWindow)}）`
                : ""}
            </span>
            <span className="font-semibold text-[#0F172A]">{percentLabel}</span>
          </div>

          <div
            role="progressbar"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={rawPercent === null ? undefined : Math.round(fillPercent)}
            className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-[#E2E8F0]"
          >
            <div
              className={`h-full w-full origin-left rounded-full transition-transform duration-200 ease-out ${barBg}`}
              style={{ transform: `scaleX(${Math.max(0, Math.min(1, fillPercent / 100))})` }}
            />
          </div>

          <p className="mt-2 text-[10.5px] leading-[1.45] text-[#64748B]">
            达到阈值时自动总结并精简早期对话，保留近期完整上下文，无需手动清理。
          </p>

          {compaction && (
            <div className="mt-2 rounded-lg bg-[#F8FAFC] border border-[#E2E8F0] px-2 py-1.5 text-[10.5px] text-[#475569] tabular-nums">
              最近一次精简：{formatContextTokenCount(compaction.tokensBefore)} →{" "}
              <span className="font-medium text-[#0F172A]">
                {formatContextTokenCount(compaction.tokensAfter)}
              </span>
            </div>
          )}

          {speedLabel && generationMetrics && (
            <div className="mt-2 pt-2 border-t border-[#F1F5F9] flex items-center justify-between gap-2 text-[11px] tabular-nums text-[#64748B]">
              <span
                data-generation-speed-detail
                title={generationMetrics.estimated ? "流式输出实时估算值" : "模型返回的精确生成统计"}
              >
                {generationMetrics.estimated ? "约 " : ""}
                {formatContextTokenCount(generationMetrics.outputTokens)} tokens ·{" "}
                {(generationMetrics.elapsedMs / 1000).toFixed(1)}s
              </span>
              <span className="shrink-0 font-mono font-medium text-[#0F172A]">{speedLabel}</span>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
