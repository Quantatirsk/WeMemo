import { useCallback, useEffect, useRef, useState } from "react";
import {
  Loader2,
  Network,
  RefreshCw,
  Search,
  Settings2,
  Sparkles,
  Square,
  X,
} from "lucide-react";

import {
  events,
  NativeService,
  type InsightsResp,
  type KGConfig,
  type SemanticInsightsResp,
  type Status as KGStatus,
  type SyncProgress,
} from "../mygo";
import type { LightboxTarget, PreviewTarget } from "../lib/previewTypes";
import { GraphInsightsPanel } from "./knowledge/GraphInsightsPanel";
import { SearchPanel } from "./knowledge/SearchPanel";
import { SettingsMCPPanel } from "./knowledge/SettingsMCPPanel";

type SubTab = "search" | "insights" | "settings";

export function KnowledgeView({
  onJumpToMessage,
  onPreviewFile,
  onOpenLightbox,
  onSelectUser,
}: {
  onJumpToMessage: (convLid: string, msgLid: string) => void;
  onPreviewFile?: (target: PreviewTarget) => void;
  onOpenLightbox?: (target: LightboxTarget) => void;
  onSelectUser?: (uid: string) => void;
}) {
  const [subTab, setSubTab] = useState<SubTab>("search");
  const [status, setStatus] = useState<KGStatus | null>(null);
  const [loadingStatus, setLoadingStatus] = useState(true);
  const [savingCfg, setSavingCfg] = useState(false);
  const [cfgDraft, setCfgDraft] = useState<KGConfig | null>(null);
  const [notice, setNotice] = useState<{ tone: "ok" | "err" | "info"; text: string } | null>(null);

  const [insights, setInsights] = useState<InsightsResp | null>(null);
  const [semantic, setSemantic] = useState<SemanticInsightsResp | null>(null);
  const [loadingInsights, setLoadingInsights] = useState(false);
  const insightsAutoAttemptedRef = useRef(false);
  const statusSeqRef = useRef(0);

  const loadStatus = useCallback(async (probeEndpoint = true) => {
    const seq = ++statusSeqRef.current;
    setLoadingStatus(true);
    try {
      const st = await NativeService.getKGStatus(probeEndpoint);
      if (seq !== statusSeqRef.current) return;
      setStatus((prev) => {
        if (!probeEndpoint && prev) {
          return {
            ...st,
            endpointHealthy: prev.endpointHealthy,
            endpointModel: prev.endpointModel,
            endpointLatencyMs: prev.endpointLatencyMs,
            endpointError: prev.endpointError,
          };
        }
        return st;
      });
      setCfgDraft((prev) => prev ?? st.config);
    } catch (e) {
      if (seq === statusSeqRef.current) {
        setNotice({ tone: "err", text: `读取知识图谱状态失败: ${String(e)}` });
      }
    } finally {
      if (seq === statusSeqRef.current) {
        setLoadingStatus(false);
      }
    }
  }, []);

  useEffect(() => {
    void loadStatus(true);
    const unsub = events.kgProgress.on((prog: SyncProgress) => {
      setStatus((prev) => (prev ? { ...prev, sync: prog } : prev));
      if (prog.running) {
        setNotice((prev) => (prev?.tone === "info" ? null : prev));
        return;
      }
      if (prog.stage === "done") {
        setNotice({ tone: "ok", text: prog.detail || "图谱同步完成" });
        setInsights(null);
        setSemantic(null);
        insightsAutoAttemptedRef.current = false;
        void loadStatus(false);
      } else if (prog.stage === "error") {
        setNotice({ tone: "err", text: prog.lastError || prog.detail || "图谱同步失败" });
        void loadStatus(false);
      } else if (prog.stage === "canceled") {
        setNotice({ tone: "info", text: "已取消同步" });
        void loadStatus(false);
      }
    });
    return () => {
      unsub();
    };
  }, [loadStatus]);

  const loadInsights = useCallback(async () => {
    setLoadingInsights(true);
    try {
      const [ins, sem] = await Promise.all([
        NativeService.getKGInsights(),
        NativeService.getKGSemanticInsights("").catch(() => null),
      ]);
      setInsights(ins);
      setSemantic(sem);
    } catch (e) {
      setNotice({ tone: "err", text: `加载协作图谱失败: ${String(e)}` });
    } finally {
      setLoadingInsights(false);
    }
  }, []);

  useEffect(() => {
    if (subTab !== "insights") {
      insightsAutoAttemptedRef.current = false;
      return;
    }
    if (status?.state === "ready" && !insights && !loadingInsights && !insightsAutoAttemptedRef.current) {
      insightsAutoAttemptedRef.current = true;
      void loadInsights();
    }
  }, [subTab, status?.state, insights, loadingInsights, loadInsights]);

  const handleSaveConfig = async (override?: KGConfig) => {
    const target = override ?? cfgDraft;
    if (!target) return;
    const seq = ++statusSeqRef.current;
    setSavingCfg(true);
    setNotice(null);
    try {
      const next = await NativeService.saveKGConfig(target);
      if (seq !== statusSeqRef.current) return;
      setStatus(next);
      setCfgDraft(next.config);
      setNotice({
        tone: "ok",
        text: next.config.enabled
          ? next.endpointHealthy
            ? `配置已保存 · RelateDB 已就绪 · WeMM-Omni 在线 (${next.endpointLatencyMs ?? 0}ms)`
            : "配置已保存 · RelateDB 已就绪（向量服务暂不可达，已启用全文降级）"
          : "已关闭本地知识图谱（已释放内存）",
      });
    } catch (e) {
      setNotice({ tone: "err", text: `保存配置失败: ${String(e)}` });
    } finally {
      setSavingCfg(false);
    }
  };

  const handleRotateMCPToken = async () => {
    setSavingCfg(true);
    setNotice(null);
    try {
      const next = await NativeService.rotateKGMCPToken();
      setStatus((prev) =>
        prev
          ? {
              ...next,
              endpointHealthy: prev.endpointHealthy,
              endpointModel: prev.endpointModel,
              endpointLatencyMs: prev.endpointLatencyMs,
              endpointError: prev.endpointError,
            }
          : next,
      );
      setCfgDraft(next.config);
      setNotice({ tone: "ok", text: "已生成并持久化新的 256-bit MCP API Token，请同步更新外部 Agent 配置" });
    } catch (e) {
      setNotice({ tone: "err", text: `重置 MCP Token 失败: ${String(e)}` });
    } finally {
      setSavingCfg(false);
    }
  };

  const handleStartSync = async (fullRebuild = false) => {
    setNotice({ tone: "info", text: fullRebuild ? "正在启动全量重建图谱与向量索引…" : "正在启动增量图谱与多模态同步…" });
    try {
      await NativeService.startKGSync(fullRebuild);
    } catch (e) {
      setNotice({ tone: "err", text: `启动同步失败: ${String(e)}` });
    }
  };

  const handleCancelSync = async () => {
    try {
      await NativeService.cancelKGSync();
    } catch {
      // ignore
    }
  };

  const isSyncing = Boolean(status?.sync?.running);
  const isReady = status?.state === "ready";

  return (
    <div className="flex-1 flex flex-col h-full bg-[#f7f8fa] min-w-0 select-text">
      {/* Header Bar */}
      <header className="h-[56px] px-5 border-b border-[#e5e7eb] bg-white flex items-center justify-between gap-3 shrink-0 drag-region select-none">
        <div className="flex items-center gap-3 min-w-0">
          <div className="w-8 h-8 rounded-lg bg-gradient-to-br from-[#2683f5] to-[#1a5fd6] text-white flex items-center justify-center shrink-0 shadow-sm">
            <Sparkles className="w-4 h-4" />
          </div>
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h2 className="text-[14px] font-semibold text-[#111827] truncate">
                全模态知识图谱
              </h2>
              <span
                className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] font-medium ${
                  isReady
                    ? "bg-[#ecfdf5] text-[#059669]"
                    : status?.state === "error"
                      ? "bg-[#fef2f2] text-[#dc2626]"
                      : "bg-[#f3f4f6] text-[#6b7280]"
                }`}
              >
                <span
                  className={`w-1.5 h-1.5 rounded-full ${
                    isReady ? "bg-[#10b981]" : status?.state === "error" ? "bg-[#ef4444]" : "bg-[#9ca3af]"
                  }`}
                />
                {isReady
                  ? "RelateDB 就绪"
                  : status?.state === "starting"
                    ? "启动中"
                    : status?.state === "error"
                      ? "异常"
                      : "未启用"}
              </span>
              {status?.endpointHealthy && (
                <span className="hidden xl:inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] bg-[#eff6ff] text-[#2563eb]">
                  WeMM-Omni · {status.endpointLatencyMs ?? 0}ms
                </span>
              )}
              {isReady && (status?.config?.autoSyncMinutes ?? 30) > 0 && (
                <span
                  title={
                    status?.nextAutoSyncText
                      ? `每 ${status.config.autoSyncMinutes} 分钟自动增量同步与新缓存补算 · 下次检查 ${status.nextAutoSyncText}`
                      : `每 ${status?.config?.autoSyncMinutes ?? 30} 分钟自动增量同步`
                  }
                  className="hidden 2xl:inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] bg-[#f3f4f6] text-[#4b5563]"
                >
                  自动增量 · {status?.config?.autoSyncMinutes ?? 30}m
                </span>
              )}
            </div>
            <div className="text-[11px] text-[#6b7280] truncate">
              {status?.counts
                ? `人物 ${status.counts.persons} · 对话段 ${status.counts.episodes} (${status.counts.embeddedEpisodes} 向量) · 图 ${status.counts.embeddedImages} · 音 ${status.counts.embeddedAudios} · 视 ${status.counts.embeddedVideos} · 文档切片 ${status.counts.docUnits}`
                : loadingStatus
                  ? "正在探测本地 RelateDB 与 WeMM-Omni 服务…"
                  : "RelateDB v1.7.0 + WeMM-Embedding-Omni-3B"}
            </div>
          </div>
        </div>

        {/* Sub-Tabs & Sync Controls */}
        <div className="flex items-center gap-2 shrink-0 no-drag">
          <div className="flex items-center bg-[#f3f4f6] p-0.5 rounded-lg text-[12px]">
            {(
              [
                { id: "search", label: "五模态搜索", icon: Search },
                { id: "insights", label: "协作与谱系", icon: Network },
                { id: "settings", label: "配置与 MCP", icon: Settings2 },
              ] as const
            ).map((t) => {
              const Icon = t.icon;
              const active = subTab === t.id;
              return (
                <button
                  key={t.id}
                  type="button"
                  onClick={() => setSubTab(t.id)}
                  className={`flex items-center gap-1.5 px-2.5 py-1 rounded-md transition-colors cursor-pointer ${
                    active ? "bg-white text-[#111827] font-medium shadow-xs" : "text-[#6b7280] hover:text-[#111827]"
                  }`}
                >
                  <Icon className="w-3.5 h-3.5" />
                  <span>{t.label}</span>
                </button>
              );
            })}
          </div>

          {isSyncing ? (
            <button
              type="button"
              onClick={() => void handleCancelSync()}
              className="h-8 px-3 rounded-lg bg-[#fee2e2] hover:bg-[#fecaca] text-[#b91c1c] text-[12px] font-medium flex items-center gap-1.5 transition-colors cursor-pointer"
            >
              <Square className="w-3 h-3 fill-current" />
              停止 ({status?.sync.percent ?? 0}%)
            </button>
          ) : (
            <button
              type="button"
              onClick={() => void handleStartSync(false)}
              className="h-8 px-3 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[12px] font-medium flex items-center gap-1.5 transition-colors shadow-xs cursor-pointer"
            >
              <RefreshCw className="w-3.5 h-3.5" />
              增量同步
            </button>
          )}
        </div>
      </header>

      {/* Sync Progress Bar */}
      {isSyncing && status?.sync && (
        <div className="px-5 py-2 bg-[#eff6ff] border-b border-[#dbeafe] flex items-center gap-3 text-[12px] text-[#1e40af]">
          <Loader2 className="w-3.5 h-3.5 animate-spin shrink-0" />
          <span className="font-medium shrink-0">{status.sync.stageLabel}</span>
          <span className="text-[#3b82f6] truncate flex-1">{status.sync.detail}</span>
          <div className="w-32 h-1.5 rounded-full bg-[#bfdbfe] overflow-hidden shrink-0">
            <div
              className="h-full bg-[#2563eb] transition-all duration-300"
              style={{ width: `${Math.max(4, Math.min(100, status.sync.percent))}%` }}
            />
          </div>
          <span className="tabular-nums font-medium shrink-0">
            {status.sync.total > 0 ? `${status.sync.done}/${status.sync.total} · ` : ""}
            {status.sync.percent}%
          </span>
        </div>
      )}

      {/* Notice Banner */}
      {notice && (
        <div
          className={`px-5 py-2 text-[12px] flex items-center justify-between border-b ${
            notice.tone === "err"
              ? "bg-[#fef2f2] text-[#b91c1c] border-[#fecaca]"
              : notice.tone === "ok"
                ? "bg-[#ecfdf5] text-[#047857] border-[#a7f3d0]"
                : "bg-[#eff6ff] text-[#1d4ed8] border-[#bfdbfe]"
          }`}
        >
          <span>{notice.text}</span>
          <button type="button" onClick={() => setNotice(null)} className="opacity-70 hover:opacity-100 cursor-pointer">
            <X className="w-3.5 h-3.5" />
          </button>
        </div>
      )}

      {/* Main Content */}
      <div className="flex-1 overflow-y-auto">
        {subTab === "search" && (
          <SearchPanel
            status={status}
            onJumpToMessage={onJumpToMessage}
            onPreviewFile={onPreviewFile}
            onOpenLightbox={onOpenLightbox}
            onOpenSettings={() => setSubTab("settings")}
            onStartSync={() => void handleStartSync(false)}
            onNotice={setNotice}
          />
        )}

        {subTab === "insights" && (
          <GraphInsightsPanel
            insights={insights}
            semantic={semantic}
            loading={loadingInsights}
            onRefresh={() => void loadInsights()}
            onJumpToMessage={onJumpToMessage}
            onOpenLightbox={onOpenLightbox}
            onSelectUser={onSelectUser}
            onNotice={setNotice}
          />
        )}

        {subTab === "settings" && (
          <SettingsMCPPanel
            status={status}
            cfgDraft={cfgDraft}
            savingCfg={savingCfg}
            onChangeDraft={setCfgDraft}
            onSaveConfig={(ov) => void handleSaveConfig(ov)}
            onFullRebuild={() => void handleStartSync(true)}
            onRotateMCPToken={() => void handleRotateMCPToken()}
          />
        )}
      </div>
    </div>
  );
}
