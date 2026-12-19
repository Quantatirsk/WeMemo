import * as React from "react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion, useReducedMotion } from "motion/react";
import { Ban, Check, ChevronRight, Copy, Layers, Lightbulb } from "lucide-react";

import type { ToolActivity } from "../../mygo";
import { AssistantMarkdown } from "./AssistantMarkdown";
import { ReasoningPreview } from "./ReasoningPreview";
import { Spinner } from "./Spinner";
import {
  describeToolActivity,
  formatToolDuration,
  formatToolPreviewBody,
  formatToolRollup,
} from "./toolMeta";
import "./agent.css";

const SHADOW_MINIMAL =
  "shadow-[0_1px_2px_rgba(15,23,42,0.06),0_0_0_1px_rgba(15,23,42,0.06)]";

/** MetaAgent ResultGlyph: shape + color (Check / 3x3 Spinner / Ban) */
function ResultGlyph({ status }: { status: string }) {
  if (status === "running" || status === "pending") {
    return (
      <span className="inline-flex size-[14px] shrink-0 items-center justify-center text-[#2683F5]">
        <Spinner className="text-[10px]" />
      </span>
    );
  }
  if (status === "error") {
    return <Ban aria-hidden className="size-[14px] shrink-0 text-[#DC2626]" />;
  }
  return <Check aria-hidden className="size-[14px] shrink-0 text-[#10B981]" />;
}

/** MetaAgent ToolActivityPreview: compact border-frame output viewer with Params/Content toggle + Copy */
function ToolActivityPreview({ activity }: { activity: ToolActivity }) {
  const [showParams, setShowParams] = useState(false);
  const [copied, setCopied] = useState(false);

  const text = useMemo(() => {
    if (showParams) {
      return JSON.stringify(activity.input ?? {}, null, 2);
    }
    return formatToolPreviewBody(activity);
  }, [activity, showParams]);

  const running = activity.status === "running" || activity.status === "pending";

  const handleCopy = () => {
    if (!text) return;
    void navigator.clipboard.writeText(text).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1400);
    });
  };

  return (
    <div className="my-2 flex flex-col gap-1.5 min-w-0 text-[11px]">
      {activity.isError && activity.output && (
        <p role="status" className="flex items-start gap-1.5 text-[11.5px] text-[#64748B]">
          <Ban aria-hidden className="mt-0.5 size-3 shrink-0 text-[#DC2626]" />
          <span className="min-w-0 truncate" title={activity.output}>
            {activity.output}
          </span>
        </p>
      )}
      <div className="max-h-64 overflow-auto rounded-md border border-[#E5E7EB] bg-white px-3 py-2 font-mono text-[11px] leading-[1.55] text-[#334155] whitespace-pre-wrap break-words thin-scroll">
        {text || (running ? "等待返回结果…" : "无输出内容")}
      </div>
      <div className="flex flex-wrap items-center gap-3 px-0.5 text-[11.5px] text-[#64748B]">
        <button
          type="button"
          aria-pressed={showParams}
          onClick={() => setShowParams((v) => !v)}
          className="hover:text-[#0F172A] cursor-pointer transition-colors"
        >
          {showParams ? "返回内容" : "输入参数"}
        </button>
        {text && (
          <button
            type="button"
            onClick={handleCopy}
            className="inline-flex items-center gap-1 hover:text-[#0F172A] cursor-pointer transition-colors"
          >
            {copied ? (
              <>
                <Check className="size-3 text-[#10B981]" />
                <span className="text-[#10B981]">已复制</span>
              </>
            ) : (
              <>
                <Copy className="size-3" />
                <span>复制</span>
              </>
            )}
          </button>
        )}
      </div>
    </div>
  );
}

/** MetaAgent ToolActivitySummary: shared in both collapsed header and expanded rows */
function ToolActivitySummary({
  activity,
  compact = false,
}: {
  activity: ToolActivity;
  compact?: boolean;
}) {
  const meta = useMemo(() => describeToolActivity(activity), [activity]);
  const Icon = meta.Icon;
  const dur = formatToolDuration(activity.durationMs);
  const running = activity.status === "running" || activity.status === "pending";

  if (compact) {
    const desc = [meta.summaryBadge, meta.detail].filter(Boolean).join(" · ");
    return (
      <>
        <Icon aria-hidden className={`size-[14px] shrink-0 ${meta.iconColor}`} />
        <span className="min-w-0 flex-1 truncate leading-5">
          {meta.title}
          {desc && (
            <>
              <span className="opacity-55"> · </span>
              <span className="text-[#64748B]">{desc}</span>
            </>
          )}
        </span>
        <ResultGlyph status={activity.status} />
      </>
    );
  }

  const hasSecondary = Boolean(meta.summaryBadge || meta.detail);

  return (
    <>
      <Icon aria-hidden className={`size-[14px] shrink-0 ${meta.iconColor}`} />
      <span
        className={
          hasSecondary ? "shrink-0 max-w-[42%] truncate" : "min-w-0 flex-1 truncate"
        }
      >
        {meta.title}
      </span>
      {meta.summaryBadge && (
        <span className="flex items-center shrink-0 max-w-[44%]">
          <span
            className={`truncate rounded bg-white px-1.5 py-0.5 text-[11px] leading-4 text-[#475569] ${SHADOW_MINIMAL}`}
          >
            {meta.summaryBadge}
          </span>
        </span>
      )}
      {meta.detail && (
        <span className="min-w-0 flex-1 truncate text-[#64748B]">
          <span className="opacity-55"> · </span>
          <span>{meta.detail}</span>
        </span>
      )}
      <span className="ml-auto flex shrink-0 items-center gap-2">
        {running && <span className="text-[11px] text-[#64748B] ma-reasoning-shimmer">检索中</span>}
        {!running && dur && (
          <span className="text-[11px] text-[#94A3B8] tabular-nums">{dur}</span>
        )}
        <ResultGlyph status={activity.status} />
      </span>
    </>
  );
}

/** MetaAgent ActivityRow: borderless 28px interactive row with expandable preview */
const ActivityRow = React.memo(function ActivityRow({
  activity,
  compact,
}: {
  activity: ToolActivity;
  compact: boolean;
}) {
  const [previewOpen, setPreviewOpen] = useState(false);
  const reduceMotion = useReducedMotion();

  return (
    <div className="min-w-0">
      <div
        role="button"
        tabIndex={0}
        aria-expanded={previewOpen}
        onClick={() => setPreviewOpen((v) => !v)}
        onKeyDown={(e) => {
          if (e.target === e.currentTarget && (e.key === "Enter" || e.key === " ")) {
            e.preventDefault();
            setPreviewOpen((v) => !v);
          }
        }}
        className={`group/row flex items-center gap-2 rounded-md px-[7px] py-0.5 leading-5 text-[#475569] hover:bg-black/[0.04] hover:text-[#0F172A] cursor-pointer transition-colors ${
          compact ? "min-h-[26px] text-[12px]" : "min-h-[28px] text-[12.5px]"
        }`}
      >
        <ToolActivitySummary activity={activity} />
      </div>

      <AnimatePresence initial={false}>
        {previewOpen && (
          <motion.div
            initial={{ gridTemplateRows: "0fr", opacity: 0 }}
            animate={{ gridTemplateRows: "1fr", opacity: 1 }}
            exit={{ gridTemplateRows: "0fr", opacity: 0 }}
            transition={{ duration: reduceMotion ? 0 : 0.2, ease: [0.23, 1, 0.32, 1] }}
            className="grid overflow-hidden"
          >
            <div className="min-h-0 overflow-hidden px-1">
              <ToolActivityPreview activity={activity} />
            </div>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  );
});

const ROUND_THINKING_SPLIT_RE = /\n*<!--round-->\n*/;

/** MetaAgent ReasoningPanel: unified live thinking/working surface with multi-round segments */
function ReasoningPanel({
  text,
  turnActive,
  thinkingRunning,
  placeholder,
}: {
  text: string;
  turnActive: boolean;
  thinkingRunning: boolean;
  placeholder?: string;
}) {
  const reduceMotion = useReducedMotion();
  const [expanded, setExpanded] = useState({ active: turnActive, open: false, manual: false });
  if (expanded.active !== turnActive) {
    setExpanded({ active: turnActive, open: false, manual: false });
  }
  const segments = useMemo(
    () =>
      (text || "")
        .split(ROUND_THINKING_SPLIT_RE)
        .map((s) => s.trim())
        .filter(Boolean),
    [text],
  );
  const lastContent = segments[segments.length - 1] ?? "";
  const canExpand = segments.length > 0;
  const isExpanded = expanded.active === turnActive && expanded.open && canExpand;
  const animateHeight = !reduceMotion && expanded.active === turnActive && expanded.manual;
  const scrollRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el || !isExpanded) return;
    if (thinkingRunning) {
      el.scrollTop = el.scrollHeight;
    } else {
      el.scrollTop = 0;
    }
  }, [isExpanded, thinkingRunning, text.length]);

  return (
    <section
      data-turn-reasoning
      className="overflow-hidden rounded-lg border border-black/[0.06] bg-black/[0.02]"
    >
      <button
        type="button"
        aria-expanded={isExpanded}
        disabled={!canExpand}
        onClick={() => {
          if (!canExpand) return;
          setExpanded((prev) => ({ active: turnActive, open: !prev.open, manual: true }));
        }}
        className={`flex min-h-[34px] w-full min-w-0 items-center gap-2 px-3 text-left text-[12.5px] text-[#64748B] transition-colors ${
          canExpand ? "hover:bg-black/[0.03] cursor-pointer" : "cursor-default"
        }`}
      >
        {thinkingRunning ? (
          <span className="inline-flex size-[14px] shrink-0 items-center justify-center text-[#2683F5]">
            <Spinner className="text-[10px]" />
          </span>
        ) : (
          <Lightbulb className="size-[14px] shrink-0 text-[#64748B]" />
        )}
        <span
          className={`shrink-0 font-medium text-[#334155] ${
            thinkingRunning ? "ma-reasoning-shimmer" : ""
          }`}
        >
          {thinkingRunning ? "思考中" : "思考过程"}
        </span>
        <span
          className={`h-5 min-w-0 flex-1 overflow-hidden text-[12px] leading-5 ${
            isExpanded ? "invisible" : ""
          }`}
        >
          {!isExpanded &&
            (lastContent ? (
              <ReasoningPreview key={segments.length} text={lastContent} active={thinkingRunning} />
            ) : thinkingRunning && placeholder ? (
              <span className="block truncate text-[#94A3B8]">{placeholder}</span>
            ) : null)}
        </span>
        <ChevronRight
          className={`size-[14px] shrink-0 text-[#94A3B8] transition-transform duration-150 ${
            canExpand ? (isExpanded ? "rotate-90" : "") : "opacity-0"
          }`}
        />
      </button>

      {(isExpanded || animateHeight) && (
        <AnimatePresence initial={animateHeight}>
          {isExpanded && (
            <motion.div
              initial={{ gridTemplateRows: "0fr", opacity: 0 }}
              animate={{ gridTemplateRows: "1fr", opacity: 1 }}
              exit={{ gridTemplateRows: "0fr", opacity: 0 }}
              transition={{ duration: animateHeight ? 0.2 : 0, ease: [0.23, 1, 0.32, 1] }}
              className="grid overflow-hidden"
            >
              <div className="min-h-0 overflow-hidden px-3 pb-2.5 pt-1">
                <div
                  ref={scrollRef}
                  className="max-h-44 overflow-y-auto border-l-2 border-[#2683F5]/35 pl-3 text-[12px] leading-5 text-[#475569] thin-scroll"
                >
                  {segments.map((seg, idx) => (
                    <div key={idx} className="ma-reasoning-segment">
                      {segments.length > 1 && (
                        <span className="ma-reasoning-number">#{idx + 1}</span>
                      )}
                      <AssistantMarkdown
                        compact
                        isStreaming={thinkingRunning && idx === segments.length - 1}
                      >
                        {seg}
                      </AssistantMarkdown>
                    </div>
                  ))}
                </div>
              </div>
            </motion.div>
          )}
        </AnimatePresence>
      )}
    </section>
  );
}

/**
 * Pixel-faithful port of MetaAgent's `ActivityTimeline.tsx`:
 * - Unified `ReasoningPanel` (active thinking/working + multi-round collapsible segments)
 * - Borderless transparent `[data-turn-timeline]` toggle header with rotating ChevronRight + leading activity icon
 * - Right-pinned `shadow-minimal` micro step-count badge
 * - Auto-expanded during execution, auto-collapsed to a crisp rollup summary upon completion
 * - Indented vertical guide rail (`ms-[13px] ps-[11px] border-s`) with 28px hover rows & click-to-preview
 */
export function ActivityTimeline({
  thinking,
  showReasoning,
  reasoningActive,
  thinkingRunning,
  reasoningPlaceholder,
  activities,
  isComplete,
  compact = false,
}: {
  thinking?: string;
  showReasoning?: boolean;
  reasoningActive?: boolean;
  thinkingRunning?: boolean;
  reasoningPlaceholder?: string;
  activities: readonly ToolActivity[];
  isComplete: boolean;
  compact?: boolean;
}) {
  const reduceMotion = useReducedMotion();
  const [expansion, setExpansion] = useState<{
    complete: boolean;
    manual: boolean | undefined;
    toggled: boolean;
  }>(() => ({ complete: isComplete, manual: undefined, toggled: false }));

  const completeChanged = expansion.complete !== isComplete;
  if (completeChanged) {
    setExpansion({ complete: isComplete, manual: isComplete ? false : undefined, toggled: false });
  }
  const isExpanded = completeChanged ? !isComplete : (expansion.manual ?? !isComplete);
  const animateTimelineHeight = !reduceMotion && !completeChanged && expansion.toggled;

  const toggleExpanded = useCallback(() => {
    setExpansion({ complete: isComplete, manual: !isExpanded, toggled: true });
  }, [isComplete, isExpanded]);

  const shouldShowReasoning = Boolean(showReasoning || thinking?.trim());
  const hasActivities = activities.length > 0;

  const runningActivity = useMemo(
    () => [...activities].reverse().find((a) => a.status === "running" || a.status === "pending"),
    [activities],
  );
  const headerActivity = runningActivity ?? activities[activities.length - 1];
  const headerMeta = useMemo(
    () => (headerActivity ? describeToolActivity(headerActivity) : null),
    [headerActivity],
  );
  const showRollup = isComplete && activities.length >= 2;
  const rollupText = useMemo(
    () => (showRollup ? formatToolRollup(activities) : ""),
    [showRollup, activities],
  );
  const anyError = activities.some((a) => a.status === "error");

  const ExpandedIcon = runningActivity
    ? headerMeta?.Icon ?? Layers
    : showRollup
      ? Layers
      : headerMeta?.Icon ?? Layers;
  const expandedIconColor = runningActivity
    ? headerMeta?.iconColor ?? "text-[#2683F5]"
    : showRollup
      ? "text-[#2683F5]"
      : headerMeta?.iconColor ?? "text-[#2683F5]";
  const expandedHeaderLabel = runningActivity
    ? headerMeta?.title ?? "正在检索"
    : showRollup
      ? rollupText
      : isComplete
        ? headerMeta?.title ?? "已完成检索步骤"
        : "正在处理";

  if (!shouldShowReasoning && !hasActivities) return null;

  return (
    <div className="mb-2 flex flex-col gap-1.5">
      {shouldShowReasoning && (
        <ReasoningPanel
          text={thinking ?? ""}
          turnActive={Boolean(reasoningActive)}
          thinkingRunning={Boolean(thinkingRunning ?? reasoningActive)}
          placeholder={reasoningPlaceholder}
        />
      )}

      {hasActivities && (
        <div className="relative min-w-0" data-turn-timeline>
          {/* MetaAgent Borderless Toggle Header with consistent leading Icon */}
          <button
            type="button"
            aria-expanded={isExpanded}
            onClick={toggleExpanded}
            className="flex min-h-[34px] w-full items-center gap-2 rounded-lg ps-2 pe-10 py-1.5 text-left text-[12.5px] text-[#334155]/85 hover:bg-black/[0.035] cursor-pointer transition-colors"
          >
            <div
              className={`flex size-[14px] shrink-0 items-center justify-center text-[#64748B] transition-transform duration-150 ease-out ${
                isExpanded ? "rotate-90" : ""
              }`}
            >
              <ChevronRight className="size-[14px]" />
            </div>

            {!isExpanded && showRollup ? (
              <>
                <Layers aria-hidden className="size-[14px] shrink-0 text-[#2683F5]" />
                <span className="min-w-0 flex-1 truncate leading-5 tabular-nums">
                  {rollupText}
                </span>
                <ResultGlyph status={anyError ? "error" : "completed"} />
              </>
            ) : !isExpanded && headerActivity ? (
              <ToolActivitySummary activity={headerActivity} compact />
            ) : (
              <>
                <ExpandedIcon aria-hidden className={`size-[14px] shrink-0 ${expandedIconColor}`} />
                <span
                  className={`min-w-0 flex-1 truncate leading-5 tabular-nums ${
                    runningActivity ? "ma-reasoning-shimmer" : ""
                  }`}
                >
                  {expandedHeaderLabel}
                </span>
                <ResultGlyph
                  status={
                    runningActivity || !isComplete
                      ? "running"
                      : anyError
                        ? "error"
                        : "completed"
                  }
                />
              </>
            )}
          </button>

          {/* MetaAgent Right-Pinned Micro Count Badge */}
          <div className="pointer-events-none absolute right-1.5 top-0 flex h-[34px] items-center">
            <span
              className={`inline-flex h-5 min-w-5 items-center justify-center rounded-[3px] bg-white px-1 text-[10px] font-medium leading-none text-[#64748B] tabular-nums ${SHADOW_MINIMAL}`}
            >
              {activities.length}
            </span>
          </div>

          {/* MetaAgent Indented Vertical Guide Rail + Tool Rows */}
          {(isExpanded || animateTimelineHeight) && (
            <AnimatePresence initial={animateTimelineHeight}>
              {isExpanded && (
                <motion.div
                  initial={{ gridTemplateRows: "0fr", opacity: 0 }}
                  animate={{ gridTemplateRows: "1fr", opacity: 1 }}
                  exit={{
                    gridTemplateRows: "0fr",
                    opacity: 1,
                    transition: {
                      gridTemplateRows: {
                        duration: animateTimelineHeight ? 0.2 : 0,
                        ease: [0.23, 1, 0.32, 1],
                      },
                      opacity: { duration: 0 },
                    },
                  }}
                  transition={{
                    gridTemplateRows: {
                      duration: animateTimelineHeight ? 0.2 : 0,
                      ease: [0.23, 1, 0.32, 1],
                    },
                    opacity: { duration: animateTimelineHeight ? 0.15 : 0 },
                  }}
                  className="grid overflow-hidden"
                >
                  <div className="ms-[13px] flex min-h-0 flex-col gap-0.5 overflow-hidden border-s border-[#E5E7EB] ps-[11px] pe-1 py-0.5">
                    {activities.map((act) => (
                      <ActivityRow key={act.id} activity={act} compact={compact} />
                    ))}
                  </div>
                </motion.div>
              )}
            </AnimatePresence>
          )}
        </div>
      )}
    </div>
  );
}
