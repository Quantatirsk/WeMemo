import { useEffect, useState } from "react";
import {
  AlertTriangle,
  ArrowUpRight,
  DatabaseZap,
  Loader2,
  Pause,
  Play,
  RefreshCw,
} from "lucide-react";

import type { Status as KGStatus } from "../../mygo";
import {
  deriveKGIndexState,
  kgIndexStore,
  useKGIndex,
} from "../../lib/kgStatusCache";

export type AssistantIndexHealthKind =
  | "syncing"
  | "mismatch"
  | "broken"
  | "paused"
  | "unbuilt";

export interface AssistantIndexHealth {
  kind: AssistantIndexHealthKind;
  tone: "info" | "warn" | "err";
  title: string;
  desc: string;
  compactText: string;
  canDirectAction: boolean;
  actionLabel: string;
  /** When true, direct action runs a full rebuild; when false, incremental/initial build. */
  fullRebuild: boolean;
  percent?: number;
  etaText?: string;
}

export function isKGEmbedModelReady(kg: KGStatus): boolean {
  return deriveKGIndexState(kg).isEmbedModelReady;
}

/**
 * Classifies WeMemo's local memory index state for the Assistant workspace:
 * returns `null` when healthy/ready (zero clutter) or still hydrating, and returns
 * an actionable prompt when unbuilt, paused, mismatched, broken, or actively building.
 */
export function classifyAssistantIndexHealth(
  kg: KGStatus | null,
): AssistantIndexHealth | null {
  if (!kg) return null;

  const {
    isSyncing,
    isPaused,
    hasIndexData,
    pendingEpisodes: pending,
    embeddedEpisodes: embedded,
    isEmbedModelReady: embedReady,
  } = deriveKGIndexState(kg);

  if (isSyncing) {
    const pct = Math.max(0, Math.min(100, Math.round(kg.sync.percent ?? 0)));
    const stageText = kg.sync.stageLabel || "正在构建记忆索引";
    return {
      kind: "syncing",
      tone: "info",
      title: `${stageText}（${pct}%）`,
      desc: "构建期间仍可直接对话，完成后跨群与文档理解能力将更全面",
      compactText: `索引构建中 ${pct}%`,
      canDirectAction: false,
      actionLabel: "查看进度",
      fullRebuild: false,
      percent: pct,
      etaText: kg.sync.etaText || undefined,
    };
  }

  if (kg.indexMismatch) {
    return {
      kind: "mismatch",
      tone: "warn",
      title: "记忆索引需要重建",
      desc: "当前索引模型配置已变更，需重建索引后助手才能准确检索跨群记录与文档",
      compactText: "索引模型已变更，需重建",
      canDirectAction: embedReady,
      actionLabel: embedReady ? "立即重建" : "前往拾光",
      fullRebuild: true,
    };
  }

  const hasBrokenSignal =
    kg.state === "error" ||
    kg.sync?.stage === "error" ||
    Boolean(kg.lastError?.trim()) ||
    Boolean(kg.mcpError?.trim());
  if (hasBrokenSignal) {
    return {
      kind: "broken",
      tone: "err",
      title: "记忆索引异常，建议重建",
      desc: "检测到本地索引异常或上次构建未完成，重建后助手即可恢复完整检索与洞察能力",
      compactText: "记忆索引异常，建议重建",
      canDirectAction: embedReady,
      actionLabel: embedReady ? "立即重建" : "前往拾光",
      fullRebuild: true,
    };
  }

  if (isPaused) {
    const total = embedded + pending;
    return {
      kind: "paused",
      tone: "warn",
      title: "记忆索引构建已暂停",
      desc:
        total > 0
          ? `已完成 ${embedded.toLocaleString()} / ${total.toLocaleString()} 段对话索引，继续完成构建可获得完整跨群记忆`
          : "已保存当前构建进度，继续构建可获得完整跨群记忆与文档理解",
      compactText: "索引构建已暂停",
      canDirectAction: embedReady,
      actionLabel: embedReady ? "继续构建" : "前往拾光",
      fullRebuild: false,
    };
  }

  const isUnbuilt =
    !kg.config?.enabled ||
    !hasIndexData ||
    kg.state === "disabled" ||
    kg.state === "empty" ||
    kg.state === "uninitialized";
  if (isUnbuilt) {
    return {
      kind: "unbuilt",
      tone: "warn",
      title: "尚未构建记忆索引",
      desc: "构建完成后，助手才能跨群检索历史讨论、同事协作脉络与全部文档附件",
      compactText: "尚未构建索引，部分跨群检索受限",
      canDirectAction: embedReady,
      actionLabel: embedReady ? "立即构建" : "去拾光构建",
      fullRebuild: false,
    };
  }

  return null;
}

export interface IndexHealthBannerProps {
  active?: boolean;
  compact?: boolean;
  onOpenKnowledge?: () => void;
}

/**
 * Self-contained live index health banner for AssistantView & CopilotDrawer.
 * Reads from the shared reactive `kgIndexStore` (zero flicker, single event subscription).
 */
export function IndexHealthBanner({
  active = true,
  compact = false,
  onOpenKnowledge,
}: IndexHealthBannerProps) {
  const { status: kg } = useKGIndex();
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState("");

  useEffect(() => {
    if (!active) return;
    void kgIndexStore.refresh(false);
  }, [active]);

  const health = classifyAssistantIndexHealth(kg);
  if (!health) return null;

  const handlePrimaryAction = async () => {
    setActionError("");
    if (!health.canDirectAction || !kg) {
      onOpenKnowledge?.();
      return;
    }
    setBusy(true);
    try {
      await kgIndexStore.startSync(health.fullRebuild, kg.config);
    } catch (e) {
      setActionError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const palette =
    health.tone === "info"
      ? "border-[#DBEAFE] bg-[#EFF6FF]/90 text-[#1E40AF]"
      : health.tone === "err"
        ? "border-[#FECACA] bg-[#FEF2F2]/90 text-[#991B1B]"
        : "border-[#FDE68A] bg-[#FFFBEB]/95 text-[#92400E]";

  const primaryBtnCls =
    health.tone === "err"
      ? "bg-[#DC2626] hover:bg-[#B91C1C] text-white"
      : "bg-[#2683F5] hover:bg-[#1D72DF] text-white";

  const Icon =
    health.kind === "syncing"
      ? Loader2
      : health.kind === "paused"
        ? Pause
        : health.kind === "broken" || health.kind === "mismatch"
          ? AlertTriangle
          : DatabaseZap;

  if (compact) {
    const showActionBtn = health.canDirectAction || Boolean(onOpenKnowledge);
    return (
      <div className={`shrink-0 border-b px-3 py-1.5 flex flex-col gap-1 text-[11px] ${palette}`}>
        <div className="flex items-center justify-between gap-2">
          <div className="min-w-0 flex items-center gap-1.5">
            <Icon
              className={`size-3.5 shrink-0 ${health.kind === "syncing" ? "animate-spin text-[#2563EB]" : ""}`}
            />
            <span className="truncate font-medium">{health.compactText}</span>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            {health.kind === "syncing" ? (
              onOpenKnowledge && (
                <button
                  type="button"
                  onClick={onOpenKnowledge}
                  className="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10.5px] font-medium text-[#1D4ED8] hover:bg-[#DBEAFE] cursor-pointer"
                >
                  <span>查看</span>
                  <ArrowUpRight className="size-2.5" />
                </button>
              )
            ) : (
              showActionBtn && (
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void handlePrimaryAction()}
                  className={`inline-flex items-center gap-1 rounded px-2 py-0.5 text-[10.5px] font-semibold disabled:opacity-50 cursor-pointer transition-colors ${primaryBtnCls}`}
                >
                  {busy && <Loader2 className="size-2.5 animate-spin" />}
                  <span>{health.actionLabel}</span>
                </button>
              )
            )}
          </div>
        </div>
        {actionError && (
          <div className="truncate text-[10.5px] text-[#B91C1C]">{actionError}</div>
        )}
      </div>
    );
  }

  return (
    <div className={`shrink-0 border-b px-5 py-2.5 ${palette}`}>
      <div className="mx-auto w-full max-w-[760px] flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0 flex-1 flex items-start gap-2.5">
          <Icon
            className={`mt-0.5 size-4 shrink-0 ${
              health.kind === "syncing"
                ? "animate-spin text-[#2563EB]"
                : health.tone === "err"
                  ? "text-[#DC2626]"
                  : "text-[#D97706]"
            }`}
          />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2 text-[12.5px] font-semibold">
              <span>{health.title}</span>
              {health.etaText && (
                <span className="rounded-full border border-[#BFDBFE] bg-white/80 px-2 py-px text-[10.5px] font-medium text-[#1D4ED8] tabular-nums">
                  {health.etaText}
                </span>
              )}
            </div>
            <div className="mt-0.5 text-[11.5px] opacity-85 leading-[1.45]">
              {actionError ? `启动失败：${actionError}` : health.desc}
            </div>
            {health.kind === "syncing" && health.percent !== undefined && (
              <div className="mt-1.5 h-1.5 w-full max-w-[280px] overflow-hidden rounded-full bg-[#BFDBFE]">
                <div
                  className="h-full rounded-full bg-[#2563EB] transition-all duration-300"
                  style={{ width: `${Math.max(4, health.percent)}%` }}
                />
              </div>
            )}
          </div>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          {health.kind !== "syncing" && (
            <button
              type="button"
              disabled={busy}
              onClick={() => void handlePrimaryAction()}
              className={`inline-flex h-7 items-center gap-1 rounded-lg px-3 text-[11.5px] font-semibold disabled:opacity-50 cursor-pointer transition-colors ${primaryBtnCls}`}
            >
              {busy ? (
                <Loader2 className="size-3 animate-spin" />
              ) : health.fullRebuild ? (
                <RefreshCw className="size-3" />
              ) : health.canDirectAction ? (
                <Play className="size-3 fill-current" />
              ) : (
                <ArrowUpRight className="size-3" />
              )}
              <span>{health.actionLabel}</span>
            </button>
          )}
          {onOpenKnowledge && (health.canDirectAction || health.kind === "syncing") && (
            <button
              type="button"
              onClick={onOpenKnowledge}
              className="inline-flex h-7 items-center gap-0.5 rounded-lg border border-current/20 bg-white/75 px-2.5 text-[11.5px] font-medium hover:bg-white cursor-pointer transition-colors"
            >
              <span>{health.kind === "syncing" ? "查看进度" : "前往拾光"}</span>
              <ArrowUpRight className="size-3" />
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
