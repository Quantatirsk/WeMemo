import { Loader2, type LucideIcon } from "lucide-react";

import type { Status as KGStatus } from "../../mygo";
import { deriveKGIndexState } from "../../lib/kgStatusCache";

export interface KGIndexGateProps {
  status: KGStatus | null;
  icon: LucideIcon;
  syncingTitle: string;
  unconfiguredTitle: string;
  unconfiguredDesc: string;
  pausedTitle: string;
  pausedDesc?: string;
  unbuiltTitle: string;
  unbuiltDesc: string;
  onOpenSettings: () => void;
  onStartSync: () => void;
  onCancelSync: () => void;
}

/**
 * Shared empty / paused / first-build gate card used by SearchPanel,
 * GraphInsightsPanel, and GraphExplorerPanel, backed by `deriveKGIndexState`.
 */
export function KGIndexGate({
  status,
  icon: Icon,
  syncingTitle,
  unconfiguredTitle,
  unconfiguredDesc,
  pausedTitle,
  pausedDesc = "当前进度已保存，点击继续构建即可从上次断点恢复。",
  unbuiltTitle,
  unbuiltDesc,
  onOpenSettings,
  onStartSync,
  onCancelSync,
}: KGIndexGateProps) {
  const { isSyncing, isPaused, isModelConfigured } = deriveKGIndexState(status);

  if (isSyncing) {
    return (
      <div className="rounded-xl border border-[#e5e7eb] bg-white px-8 py-14 text-center space-y-4 max-w-xl mx-auto mt-6">
        <div className="w-11 h-11 mx-auto rounded-full bg-[#eff6ff] text-[#2683f5] flex items-center justify-center">
          <Loader2 className="w-5 h-5 animate-spin" />
        </div>
        <div className="space-y-1">
          <div className="text-[15px] font-semibold text-[#111827]">{syncingTitle}</div>
          <p className="text-[12.5px] text-[#6b7280]">
            {status?.sync.stageLabel || "正在构建索引"}
            {status?.sync.detail ? ` · ${status.sync.detail}` : ""}
          </p>
        </div>
        <div className="max-w-xs mx-auto space-y-1.5">
          <div className="h-2 rounded-full bg-[#e5e7eb] overflow-hidden">
            <div
              className="h-full bg-[#2683f5] transition-all duration-300"
              style={{ width: `${Math.max(4, Math.min(100, status?.sync.percent ?? 0))}%` }}
            />
          </div>
          <div className="text-[11.5px] text-[#6b7280] tabular-nums">
            {status?.sync.total ? `${status.sync.done} / ${status.sync.total} · ` : ""}
            {status?.sync.percent ?? 0}%
            {status?.sync.etaText ? ` · ${status.sync.etaText}` : ""}
          </div>
        </div>
        <div className="pt-1">
          <button
            type="button"
            onClick={onCancelSync}
            className="h-8 px-4 rounded-lg border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[#4b5563] text-[12.5px] cursor-pointer"
          >
            暂停构建
          </button>
        </div>
      </div>
    );
  }

  return (
    <div className="rounded-xl border border-[#e5e7eb] bg-white px-8 py-14 text-center space-y-3.5 max-w-xl mx-auto mt-6">
      <div className="w-11 h-11 mx-auto rounded-full bg-[#eff6ff] text-[#2683f5] flex items-center justify-center">
        <Icon className="w-5 h-5" />
      </div>
      <div className="text-[15px] font-semibold text-[#111827]">
        {!isModelConfigured ? unconfiguredTitle : isPaused ? pausedTitle : unbuiltTitle}
      </div>
      <p className="text-[12.5px] text-[#6b7280] max-w-sm mx-auto leading-relaxed">
        {!isModelConfigured ? unconfiguredDesc : isPaused ? pausedDesc : unbuiltDesc}
      </p>
      <div className="flex items-center justify-center gap-2.5 pt-1">
        {!isModelConfigured ? (
          <button
            type="button"
            onClick={onOpenSettings}
            className="h-9 px-5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[13px] font-medium cursor-pointer"
          >
            前往配置
          </button>
        ) : (
          <>
            <button
              type="button"
              onClick={onStartSync}
              className="h-9 px-5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[13px] font-medium cursor-pointer"
            >
              {isPaused ? "继续构建" : "开始构建"}
            </button>
            <button
              type="button"
              onClick={onOpenSettings}
              className="h-9 px-4 rounded-lg border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[#374151] text-[13px] cursor-pointer"
            >
              前往配置
            </button>
          </>
        )}
      </div>
    </div>
  );
}
