import { useEffect, useRef, useState } from "react";
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Cloud,
  Cpu,
  Download,
  Eye,
  EyeOff,
  Loader2,
  Pause,
  ShieldCheck,
  Trash2,
  X,
  XCircle,
} from "lucide-react";

import {
  type AssistantConfig,
  type AssistantProbeResp,
} from "../../mygo";
import { assistantSessionStore, useAssistantGlobal } from "../../lib/assistantStore";
import { formatBytes } from "../../lib/format";

export interface ModelConfigModalProps {
  open: boolean;
  onClose: () => void;
}

function configDraftFrom(cfg?: AssistantConfig | null): AssistantConfig {
  return {
    mode: cfg?.mode || "local",
    localModelTier: cfg?.localModelTier || "lfm3-1.7b",
    localModelDir: cfg?.localModelDir || "",
    cloudProtocol: cfg?.cloudProtocol || "openai-completions",
    cloudBaseUrl: cfg?.cloudBaseUrl || "",
    cloudApiKey: cfg?.cloudApiKey || "",
    cloudModel: cfg?.cloudModel || "",
  };
}

export function ModelConfigModal({ open, onClose }: ModelConfigModalProps) {
  const { status, installProgress } = useAssistantGlobal();
  const [draft, setDraft] = useState<AssistantConfig>(() => configDraftFrom(status?.config));
  const [showKey, setShowKey] = useState(false);
  const [saving, setSaving] = useState(false);
  const [probing, setProbing] = useState(false);
  const [probeRes, setProbeRes] = useState<AssistantProbeResp | null>(null);
  const [errorMsg, setErrorMsg] = useState("");
  const [deletingTier, setDeletingTier] = useState<string | null>(null);
  const [forceTryLowMem, setForceTryLowMem] = useState(false);
  const wasOpenRef = useRef(false);
  const draftDirtyRef = useRef(false);

  const installProg = installProgress ?? status?.install ?? null;

  // Initialize editable draft, low-memory gate, and API-key mask ONLY on open transition
  // so background download status refreshes never wipe unsaved cloud edits or hide pause/error banners.
  useEffect(() => {
    if (!open) {
      wasOpenRef.current = false;
      draftDirtyRef.current = false;
      return;
    }
    if (!wasOpenRef.current) {
      wasOpenRef.current = true;
      draftDirtyRef.current = false;
      setShowKey(false);
      setProbeRes(null);
      setErrorMsg("");
      setForceTryLowMem(false);
      if (status) {
        setDraft(configDraftFrom(status.config));
      }
      // Refresh live status on every open so downloads completed in the background while closed appear immediately.
      void assistantSessionStore.refreshStatus().then((fresh) => {
        if (fresh && !draftDirtyRef.current) {
          setDraft(configDraftFrom(fresh.config));
        }
      });
    }
  }, [open, status]);

  const isLocal = (draft.mode || "local") === "local";
  const isDownloading = Boolean(installProg?.running);

  useEffect(() => {
    if (open && isDownloading) {
      setProbeRes(null);
    }
  }, [open, isDownloading]);

  if (!open) return null;

  const updateDraft = (updater: (prev: AssistantConfig) => AssistantConfig) => {
    draftDirtyRef.current = true;
    setDraft(updater);
  };

  const handleSave = async () => {
    setSaving(true);
    setErrorMsg("");
    try {
      await assistantSessionStore.saveConfig(draft);
      onClose();
    } catch (e) {
      setErrorMsg(String(e));
    } finally {
      setSaving(false);
    }
  };

  const handleProbe = async () => {
    setErrorMsg("");
    if (isLocal && isDownloading) {
      setProbeRes(null);
      return;
    }
    setProbing(true);
    setProbeRes(null);
    try {
      const res = await assistantSessionStore.probeConfig(draft);
      setProbeRes(res);
    } catch (e) {
      setProbeRes({ ok: false, latencyMs: 0, error: String(e) });
    } finally {
      setProbing(false);
    }
  };

  const handleDownloadTier = async (tier: string) => {
    setErrorMsg("");
    setProbeRes(null);
    try {
      await assistantSessionStore.startModelInstall(tier);
    } catch (e) {
      setErrorMsg(String(e));
    }
  };

  const handleCancelDownload = async () => {
    await assistantSessionStore.cancelModelInstall();
  };

  const handleActivateTier = async (tier: string) => {
    const nextDraft = { ...draft, mode: "local", localModelTier: tier };
    draftDirtyRef.current = true;
    setDraft(nextDraft);
    try {
      await assistantSessionStore.saveConfig(nextDraft);
    } catch (e) {
      setErrorMsg(String(e));
    }
  };

  const handleDeleteTier = async (tier: string) => {
    setDeletingTier(tier);
    try {
      await assistantSessionStore.deleteLocalModel(tier);
    } catch (e) {
      setErrorMsg(String(e));
    } finally {
      setDeletingTier(null);
    }
  };

  const localModels = status?.localModels ?? [];
  const lowMemWarning = Boolean(status?.lowMemoryWarning);
  const memGbText =
    status?.systemMemoryBytes && status.systemMemoryBytes > 0
      ? `${(status.systemMemoryBytes / 1024 ** 3).toFixed(1)} GB`
      : "不足 8 GB";
  const hasInstalledLocal = localModels.some((m) => m.installed);
  const lowMemGated = lowMemWarning && !forceTryLowMem && !isDownloading && !hasInstalledLocal;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/35 backdrop-blur-[2px] p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-[540px] rounded-2xl border border-[#E5E7EB] bg-white shadow-2xl overflow-hidden flex flex-col">
        {/* Header */}
        <div className="flex items-start justify-between border-b border-[#F1F5F9] px-5 py-4">
          <div>
            <h3 className="text-[15px] font-bold text-[#0F172A]">对话模型设置</h3>
            <p className="mt-0.5 text-[12px] text-[#64748B]">
              默认支持本机离线运行，数据全程不出本机；也可接入单位内网或云端兼容模型
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-[#94A3B8] hover:bg-[#F1F5F9] hover:text-[#334155] cursor-pointer"
          >
            <X className="size-4" />
          </button>
        </div>

        {/* Body */}
        <div className="px-5 py-4 flex flex-col gap-4 max-h-[75vh] overflow-y-auto thin-scroll">
          {/* Mode cards */}
          <div className="grid grid-cols-2 gap-2.5">
            <button
              type="button"
              onClick={() => {
                updateDraft((prev) => ({ ...prev, mode: "local" }));
                setProbeRes(null);
              }}
              className={`rounded-xl border p-3 text-left transition-all cursor-pointer ${
                isLocal
                  ? "border-[#2683F5] bg-[#EFF6FF]/65 ring-1 ring-[#2683F5]/20"
                  : "border-[#E5E7EB] bg-white hover:border-[#CBD5E1]"
              }`}
            >
              <div className="flex items-center justify-between gap-2">
                <span className="inline-flex items-center gap-1.5 text-[13px] font-semibold text-[#0F172A]">
                  <Cpu className="size-4 text-[#2683F5]" />
                  本地离线模型
                </span>
                {lowMemWarning ? (
                  <span className="rounded-full bg-[#FEF2F2] px-2 py-0.5 text-[10.5px] font-medium text-[#DC2626]">
                    内存不足
                  </span>
                ) : (
                  <span className="rounded-full bg-[#ECFDF5] px-2 py-0.5 text-[10.5px] font-medium text-[#059669]">
                    推荐默认
                  </span>
                )}
              </div>
              <p className="mt-1.5 text-[11.5px] leading-[1.5] text-[#64748B]">
                完全离线推理，断网/内网可用，闲置 5 分钟自动休眠释放内存。
              </p>
            </button>

            <button
              type="button"
              onClick={() => {
                updateDraft((prev) => ({ ...prev, mode: "cloud" }));
                setProbeRes(null);
              }}
              className={`rounded-xl border p-3 text-left transition-all cursor-pointer ${
                !isLocal
                  ? "border-[#2683F5] bg-[#EFF6FF]/65 ring-1 ring-[#2683F5]/20"
                  : "border-[#E5E7EB] bg-white hover:border-[#CBD5E1]"
              }`}
            >
              <div className="flex items-center justify-between gap-2">
                <span className="inline-flex items-center gap-1.5 text-[13px] font-semibold text-[#0F172A]">
                  <Cloud className="size-4 text-[#6366F1]" />
                  云端 / 内网模型
                </span>
                {lowMemWarning ? (
                  <span className="rounded-full bg-[#ECFDF5] px-2 py-0.5 text-[10.5px] font-medium text-[#059669]">
                    推荐本机使用
                  </span>
                ) : (
                  <span className="rounded-full bg-[#F1F5F9] px-2 py-0.5 text-[10.5px] font-medium text-[#475569]">
                    自定义接口
                  </span>
                )}
              </div>
              <p className="mt-1.5 text-[11.5px] leading-[1.5] text-[#64748B]">
                连接单位内网大模型网关或云端 OpenAI / Anthropic 兼容接口。
              </p>
            </button>
          </div>

          {/* Local offline panel */}
          {isLocal ? (
            <div className="flex flex-col gap-2.5">
              {lowMemGated ? (
                <div className="rounded-xl border border-[#FECACA] bg-[#FEF2F2]/90 p-4 flex flex-col gap-3">
                  <div className="flex items-start gap-2.5">
                    <AlertTriangle className="mt-0.5 size-4 shrink-0 text-[#DC2626]" />
                    <div className="min-w-0 flex-1">
                      <div className="text-[13px] font-semibold text-[#991B1B]">
                        当前设备内存低于 8 GB（检测到 {memGbText}），不建议启用本地模型
                      </div>
                      <p className="mt-1 text-[12px] leading-[1.55] text-[#B91C1C]/90">
                        本地离线对话模型至少需要 8 GB 内存，当前设备强行启动极可能运行失败或导致系统严重卡顿。建议直接接入云端或单位内网模型，响应更快且不占用本机内存。
                      </p>
                    </div>
                  </div>
                  <div className="flex items-center justify-end gap-2 pt-0.5">
                    <button
                      type="button"
                      onClick={() => setForceTryLowMem(true)}
                      className="rounded-lg border border-[#FCA5A5] bg-white px-3 py-1.5 text-[11.5px] font-medium text-[#B91C1C] hover:bg-[#FEE2E2]/60 cursor-pointer transition-colors"
                    >
                      我已知晓风险，仍要尝试
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        updateDraft((prev) => ({ ...prev, mode: "cloud" }));
                        setProbeRes(null);
                      }}
                      className="rounded-lg bg-[#2683F5] px-3.5 py-1.5 text-[11.5px] font-semibold text-white hover:bg-[#1D72DF] cursor-pointer transition-colors"
                    >
                      改用云端 / 内网模型
                    </button>
                  </div>
                </div>
              ) : (
                <>
                  {lowMemWarning && (
                    <div className="flex items-center justify-between gap-2 rounded-lg border border-[#FDE68A] bg-[#FFFBEB] px-3 py-2 text-[11.5px] text-[#92400E]">
                      <span className="inline-flex items-center gap-1.5">
                        <AlertTriangle className="size-3.5 shrink-0 text-[#D97706]" />
                        <span>
                          当前内存仅 {memGbText}（低于 8 GB），若坚持尝试请优先使用默认推荐的 <strong>LFM3-1.7B</strong>。
                        </span>
                      </span>
                      <button
                        type="button"
                        onClick={() => {
                          updateDraft((prev) => ({ ...prev, mode: "cloud" }));
                          setProbeRes(null);
                        }}
                        className="shrink-0 font-medium text-[#2563EB] hover:underline cursor-pointer"
                      >
                        改用云端
                      </button>
                    </div>
                  )}

                  <div className="flex items-center justify-between text-[12px]">
                    <span className="font-medium text-[#334155]">
                      选择离线对话模型（国内高速直连 · 支持断点续传）
                    </span>
                    <span className="inline-flex items-center gap-1 text-[11px] text-[#059669]">
                      <ShieldCheck className="size-3.5" />
                      数据不出本机
                    </span>
                  </div>

                  {localModels.map((m) => {
                const downloadingThis = isDownloading && installProg?.tier === m.tier;
                const isSelected = draft.localModelTier === m.tier;
                const runtimeReady = Boolean(status?.runtimeInstalled);
                const modelReady = m.installed && runtimeReady;
                const localSupported = status?.localSupported !== false;
                return (
                  <div
                    key={m.tier}
                    className={`rounded-xl border p-3 transition-colors ${
                      isSelected && modelReady
                        ? "border-[#93C5FD] bg-[#F8FBFF]"
                        : "border-[#E5E7EB] bg-[#FAFBFD]"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-3">
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5 text-[12.5px] font-semibold text-[#0F172A]">
                          <span className="truncate">{m.label}</span>
                          {status?.localRunning && m.active && (
                            <span className="shrink-0 rounded-full bg-[#ECFDF5] px-2 py-0.5 text-[10px] font-medium text-[#059669]">
                              运行中
                            </span>
                          )}
                        </div>
                        <div className="mt-0.5 text-[11.5px] text-[#64748B]">
                          {m.installed && !runtimeReady
                            ? "已检测到本地模型文件，还需下载运行组件（约 20 MB）"
                            : m.installed && runtimeReady && m.hasDraft && !m.draftInstalled
                              ? "主模型已就绪，可补齐 DFlash2 加速模型（490 MB）以提升 ~2x 生成速度"
                              : m.description}
                        </div>
                        {!localSupported && (
                          <div className="mt-0.5 text-[11px] text-[#B91C1C]">
                            当前平台暂不支持自动下载本地推理引擎，请改用云端 / 内网模型
                          </div>
                        )}
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        {downloadingThis ? (
                          <button
                            type="button"
                            onClick={handleCancelDownload}
                            className="inline-flex items-center gap-1 rounded-lg border border-[#FCD34D] bg-[#FFFBEB] px-2.5 py-1 text-[11.5px] font-medium text-[#B45309] hover:bg-[#FEF3C7] cursor-pointer"
                          >
                            <Pause className="size-3" />
                            暂停
                          </button>
                        ) : m.installed && !runtimeReady ? (
                          <>
                            <button
                              type="button"
                              disabled={isDownloading || !localSupported}
                              onClick={() => void handleDownloadTier(m.tier)}
                              className="inline-flex items-center gap-1 rounded-lg bg-[#2683F5] px-3 py-1.5 text-[11.5px] font-medium text-white hover:bg-[#1D72DF] disabled:opacity-45 cursor-pointer"
                            >
                              <Download className="size-3.5" />
                              下载组件
                            </button>
                            <button
                              type="button"
                              title="删除此本地模型释放磁盘空间"
                              disabled={deletingTier === m.tier}
                              onClick={() => void handleDeleteTier(m.tier)}
                              className="rounded-lg p-1.5 text-[#94A3B8] hover:bg-[#FEE2E2] hover:text-[#DC2626] cursor-pointer disabled:opacity-40"
                            >
                              {deletingTier === m.tier ? (
                                <Loader2 className="size-3.5 animate-spin" />
                              ) : (
                                <Trash2 className="size-3.5" />
                              )}
                            </button>
                          </>
                        ) : m.installed ? (
                          <>
                            {m.hasDraft && !m.draftInstalled && localSupported && (
                              <button
                                type="button"
                                disabled={isDownloading}
                                onClick={() => void handleDownloadTier(m.tier)}
                                className="inline-flex items-center gap-1 rounded-lg border border-[#93C5FD] bg-[#EFF6FF] px-2.5 py-1 text-[11.5px] font-medium text-[#1D4ED8] hover:bg-[#DBEAFE] disabled:opacity-45 cursor-pointer"
                              >
                                <Download className="size-3" />
                                补齐加速模型
                              </button>
                            )}
                            {isSelected ? (
                              <span className="inline-flex items-center gap-1 rounded-lg bg-[#ECFDF5] px-2.5 py-1 text-[11.5px] font-semibold text-[#059669]">
                                <Check className="size-3.5" />
                                当前使用
                              </span>
                            ) : (
                              <button
                                type="button"
                                onClick={() => void handleActivateTier(m.tier)}
                                className="rounded-lg border border-[#CBD5E1] bg-white px-2.5 py-1 text-[11.5px] font-medium text-[#334155] hover:border-[#2683F5] hover:text-[#2683F5] cursor-pointer"
                              >
                                切换使用
                              </button>
                            )}
                            <button
                              type="button"
                              title="删除此本地模型释放磁盘空间"
                              disabled={deletingTier === m.tier}
                              onClick={() => void handleDeleteTier(m.tier)}
                              className="rounded-lg p-1.5 text-[#94A3B8] hover:bg-[#FEE2E2] hover:text-[#DC2626] cursor-pointer disabled:opacity-40"
                            >
                              {deletingTier === m.tier ? (
                                <Loader2 className="size-3.5 animate-spin" />
                              ) : (
                                <Trash2 className="size-3.5" />
                              )}
                            </button>
                          </>
                        ) : (
                          <button
                            type="button"
                            disabled={isDownloading || !localSupported}
                            onClick={() => void handleDownloadTier(m.tier)}
                            className="inline-flex items-center gap-1 rounded-lg bg-[#2683F5] px-3 py-1.5 text-[11.5px] font-medium text-white hover:bg-[#1D72DF] disabled:opacity-45 cursor-pointer"
                          >
                            <Download className="size-3.5" />
                            一键下载
                          </button>
                        )}
                      </div>
                    </div>

                    {downloadingThis && installProg && (
                      <div className="mt-2.5">
                        <div className="flex items-center justify-between text-[11px] text-[#475569]">
                          <span>{installProg.stageLabel}</span>
                          <span className="tabular-nums font-mono">
                            {installProg.percent}%
                            {installProg.bytesTotal > 0
                              ? ` · ${formatBytes(installProg.bytesDone)} / ${formatBytes(installProg.bytesTotal)}`
                              : ""}
                            {installProg.speedBps > 0
                              ? ` · ${formatBytes(installProg.speedBps)}/s`
                              : ""}
                          </span>
                        </div>
                        <div className="mt-1 h-1.5 w-full overflow-hidden rounded-full bg-[#E2E8F0]">
                          <div
                            className="h-full rounded-full bg-[#2683F5] transition-all duration-200"
                            style={{ width: `${Math.max(2, installProg.percent)}%` }}
                          />
                        </div>
                      </div>
                    )}
                  </div>
                );
              })}

              {installProg && !installProg.running && installProg.stage === "error" && installProg.error && (
                <div className="rounded-lg border border-[#FECACA] bg-[#FEF2F2] px-3 py-2 text-[11.5px] text-[#B91C1C]">
                  下载失败：{installProg.error}
                </div>
              )}
              {installProg && !installProg.running && installProg.stage === "canceled" && (
                <div className="rounded-lg border border-[#FDE68A] bg-[#FFFBEB] px-3 py-2 text-[11.5px] text-[#B45309]">
                  {installProg.stageLabel}，下次点击「一键下载」将自动从断点继续。
                </div>
              )}
                </>
              )}
            </div>
          ) : (
            /* Cloud / Intranet panel */
            <div className="flex flex-col gap-3">
              <div>
                <label className="block text-[11.5px] font-medium text-[#475569] mb-1">
                  接口协议
                </label>
                <div className="inline-flex rounded-lg border border-[#E2E8F0] bg-[#F8FAFC] p-0.5 text-[12px]">
                  {[
                    { id: "openai-completions", label: "OpenAI 兼容（推荐）" },
                    { id: "anthropic-messages", label: "Anthropic 兼容" },
                  ].map((opt) => (
                    <button
                      key={opt.id}
                      type="button"
                      onClick={() =>
                        updateDraft((prev) => ({ ...prev, cloudProtocol: opt.id }))
                      }
                      className={`rounded-md px-3 py-1 font-medium cursor-pointer transition-colors ${
                        draft.cloudProtocol === opt.id
                          ? "bg-white text-[#0F172A] shadow-xs"
                          : "text-[#64748B] hover:text-[#334155]"
                      }`}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>

              <div>
                <label className="block text-[11.5px] font-medium text-[#475569] mb-1">
                  服务地址
                </label>
                <input
                  type="text"
                  value={draft.cloudBaseUrl ?? ""}
                  onChange={(e) =>
                    updateDraft((prev) => ({ ...prev, cloudBaseUrl: e.target.value }))
                  }
                  placeholder="例如：https://api.openai.com/v1 或单位内网地址"
                  className="w-full rounded-lg border border-[#D8DEE6] bg-white px-3 py-2 text-[12.5px] text-[#0F172A] outline-none focus:border-[#2683F5]"
                />
              </div>

              <div className="grid grid-cols-2 gap-2.5">
                <div>
                  <label className="block text-[11.5px] font-medium text-[#475569] mb-1">
                    模型名称
                  </label>
                  <input
                    type="text"
                    value={draft.cloudModel ?? ""}
                    onChange={(e) =>
                      updateDraft((prev) => ({ ...prev, cloudModel: e.target.value }))
                    }
                    placeholder="例如：qwen3-32b / deepseek-chat"
                    className="w-full rounded-lg border border-[#D8DEE6] bg-white px-3 py-2 text-[12.5px] text-[#0F172A] outline-none focus:border-[#2683F5]"
                  />
                </div>
                <div>
                  <label className="block text-[11.5px] font-medium text-[#475569] mb-1">
                    API Key（可选）
                  </label>
                  <div className="relative">
                    <input
                      type={showKey ? "text" : "password"}
                      value={draft.cloudApiKey ?? ""}
                      onChange={(e) =>
                        updateDraft((prev) => ({ ...prev, cloudApiKey: e.target.value }))
                      }
                      placeholder="内网免密可留空"
                      className="w-full rounded-lg border border-[#D8DEE6] bg-white pl-3 pr-8 py-2 text-[12.5px] text-[#0F172A] outline-none focus:border-[#2683F5]"
                    />
                    <button
                      type="button"
                      onClick={() => setShowKey((v) => !v)}
                      className="absolute right-2 top-1/2 -translate-y-1/2 text-[#94A3B8] hover:text-[#475569] cursor-pointer"
                    >
                      {showKey ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
                    </button>
                  </div>
                </div>
              </div>
            </div>
          )}

          {/* Downloading notice / Probe feedback & errors */}
          {isLocal && isDownloading ? (
            <div className="flex items-center gap-2 rounded-lg border border-[#BFDBFE] bg-[#EFF6FF] px-3 py-2 text-[12px] text-[#1D4ED8]">
              <Loader2 className="size-4 shrink-0 animate-spin text-[#2683F5]" />
              <span>模型仍在下载中，请稍候下载完成后即可使用。</span>
            </div>
          ) : probeRes ? (
            <div
              className={`flex items-center gap-2 rounded-lg border px-3 py-2 text-[12px] ${
                probeRes.ok
                  ? "border-[#A7F3D0] bg-[#ECFDF5] text-[#047857]"
                  : "border-[#FECACA] bg-[#FEF2F2] text-[#B91C1C]"
              }`}
            >
              {probeRes.ok ? (
                <>
                  <CheckCircle2 className="size-4 shrink-0" />
                  <span>
                    连接正常（{probeRes.model || draft.cloudModel || draft.localModelTier} ·{" "}
                    {probeRes.latencyMs}ms）
                  </span>
                </>
              ) : (
                <>
                  <XCircle className="size-4 shrink-0" />
                  <span className="break-words">{probeRes.error || "连接测试失败"}</span>
                </>
              )}
            </div>
          ) : null}

          {errorMsg && (
            <div className="rounded-lg border border-[#FECACA] bg-[#FEF2F2] px-3 py-2 text-[12px] text-[#B91C1C]">
              {errorMsg}
            </div>
          )}
        </div>

        {/* Footer */}
        <div className="flex items-center justify-between border-t border-[#F1F5F9] bg-[#FAFBFD] px-5 py-3">
          <button
            type="button"
            disabled={probing || (isLocal && (isDownloading || lowMemGated))}
            onClick={() => void handleProbe()}
            title={
              isLocal && isDownloading
                ? "模型仍在下载中，请稍候"
                : isLocal && lowMemGated
                  ? "当前设备内存低于 8 GB，请先确认仍要尝试或改用云端模型"
                  : undefined
            }
            className="inline-flex items-center gap-1.5 rounded-lg border border-[#D8DEE6] bg-white px-3 py-1.5 text-[12px] font-medium text-[#334155] hover:bg-[#F8FAFC] disabled:opacity-50 cursor-pointer disabled:cursor-not-allowed"
          >
            {probing && <Loader2 className="size-3.5 animate-spin" />}
            测试连接
          </button>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              className="rounded-lg border border-[#D8DEE6] bg-white px-3.5 py-1.5 text-[12px] font-medium text-[#475569] hover:bg-[#F8FAFC] cursor-pointer"
            >
              取消
            </button>
            <button
              type="button"
              disabled={saving}
              onClick={() => void handleSave()}
              className="inline-flex items-center gap-1.5 rounded-lg bg-[#2683F5] px-4 py-1.5 text-[12px] font-semibold text-white hover:bg-[#1D72DF] disabled:opacity-50 cursor-pointer"
            >
              {saving && <Loader2 className="size-3.5 animate-spin" />}
              保存配置
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
