import { useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  Cloud,
  Cpu,
  Database,
  Download,
  Eye,
  EyeOff,
  Loader2,
  Pause,
  RefreshCw,
  Trash2,
} from "lucide-react";

import {
  NativeService,
  type KGConfig,
  type Status as KGStatus,
} from "../../mygo";
import { formatBytes } from "../../lib/format";

export interface SettingsPanelProps {
  status: KGStatus | null;
  cfgDraft: KGConfig | null;
  savingCfg: boolean;
  clearingStore?: boolean;
  onChangeDraft: (next: KGConfig) => void;
  onSaveConfig: (override?: KGConfig) => void;
  onClearStore: () => void;
  onSyncData?: () => void;
  onFullRebuild: () => void;
  onRefreshStatus?: () => void;
  onNotice?: (n: { tone: "ok" | "err" | "info"; text: string } | null) => void;
}

export function SettingsPanel({
  status,
  cfgDraft,
  savingCfg,
  clearingStore = false,
  onChangeDraft,
  onSaveConfig,
  onClearStore,
  onSyncData,
  onFullRebuild,
  onRefreshStatus,
  onNotice,
}: SettingsPanelProps) {
  const [showAPIKey, setShowAPIKey] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [startingLocalDL, setStartingLocalDL] = useState(false);
  const [clearingLocal, setClearingLocal] = useState(false);
  const [confirmStoreAction, setConfirmStoreAction] = useState<null | "clear" | "rebuild">(null);

  if (!cfgDraft) {
    return (
      <div className="max-w-3xl mx-auto px-6 py-16 flex items-center justify-center gap-2 text-[12.5px] text-[#6b7280]">
        <Loader2 className="w-4 h-4 animate-spin text-[#2683f5]" />
        <span>正在加载配置…</span>
      </div>
    );
  }

  const isLocalMode = (cfgDraft.embedMode || "local") === "local";
  const localAI = status?.localAi ?? null;
  const localInstall = localAI?.install ?? null;

  const handleStartLocalInstall = async () => {
    setStartingLocalDL(true);
    try {
      const next: KGConfig = {
        ...cfgDraft,
        embedMode: "local",
        enabled: true,
        dimensions: cfgDraft.dimensions > 1024 ? 512 : cfgDraft.dimensions || 512,
      };
      const saved = await NativeService.saveKGConfig(next);
      onChangeDraft(saved.config);
      await NativeService.startKGLocalInstall();
      onRefreshStatus?.();
      onNotice?.({ tone: "info", text: "正在下载本地模型，支持断点续传…" });
    } catch (e) {
      onNotice?.({ tone: "err", text: `下载启动失败: ${String(e)}` });
    } finally {
      setStartingLocalDL(false);
    }
  };

  const handleCancelLocalInstall = async () => {
    try {
      await NativeService.cancelKGLocalInstall();
    } catch {
      // ignore
    }
  };

  const handleClearLocalAI = async (deleteModel: boolean) => {
    setClearingLocal(true);
    try {
      await NativeService.clearKGLocalAI(deleteModel);
      onRefreshStatus?.();
      onNotice?.({
        tone: "ok",
        text: deleteModel ? "已清理本地引擎与模型文件" : "已清理本地引擎（模型文件已保留）",
      });
    } catch (e) {
      onNotice?.({ tone: "err", text: `清理失败: ${String(e)}` });
    } finally {
      setClearingLocal(false);
    }
  };

  const totalMedia =
    (status?.counts.embeddedImages ?? 0) +
    (status?.counts.embeddedAudios ?? 0) +
    (status?.counts.embeddedVideos ?? 0);

  return (
    <div className="max-w-3xl mx-auto px-6 py-5 space-y-4">
      {/* Main Model & Engine Card */}
      <div className="rounded-xl border border-[#e5e7eb] bg-white p-5 space-y-4">
        <div className="flex items-center justify-between gap-3">
          <div>
            <div className="text-[14px] font-semibold text-[#111827]">模型与索引设置</div>
            <div className="text-[12px] text-[#6b7280] mt-0.5">
              开启后可对聊天、图片和文档进行语义搜索与关系洞察
            </div>
          </div>
          <label className="inline-flex items-center gap-2 text-[12.5px] font-medium text-[#111827] shrink-0 cursor-pointer">
            <input
              type="checkbox"
              checked={cfgDraft.enabled}
              onChange={(e) => onChangeDraft({ ...cfgDraft, enabled: e.target.checked })}
              className="w-4 h-4 accent-[#2683f5]"
            />
            启用
          </label>
        </div>

        {/* Mode Selector */}
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <button
            type="button"
            onClick={() =>
              onChangeDraft({
                ...cfgDraft,
                embedMode: "local",
                dimensions: cfgDraft.dimensions > 1024 ? 512 : cfgDraft.dimensions || 512,
              })
            }
            className={`text-left rounded-xl border p-3.5 transition cursor-pointer ${
              isLocalMode
                ? "border-[#2683f5] bg-[#f4f8ff] ring-1 ring-[#2683f5]/20"
                : "border-[#e5e7eb] bg-[#fafafa] hover:border-[#cbd5e1]"
            }`}
          >
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
                <Cpu className="w-4 h-4 text-[#2683f5]" />
                本地模型
              </span>
              {localAI?.ready ? (
                <span className="px-2 py-0.5 rounded-full bg-[#ecfdf5] text-[#059669] text-[10.5px] font-medium">
                  已就绪
                </span>
              ) : (
                <span className="px-2 py-0.5 rounded-full bg-[#eff6ff] text-[#2563eb] text-[10.5px] font-medium">
                  推荐
                </span>
              )}
            </div>
            <p className="mt-1 text-[11.5px] text-[#6b7280]">
              离线运行，数据不出本机，支持文本、图片与文档。
            </p>
          </button>

          <button
            type="button"
            onClick={() => onChangeDraft({ ...cfgDraft, embedMode: "remote" })}
            className={`text-left rounded-xl border p-3.5 transition cursor-pointer ${
              !isLocalMode
                ? "border-[#2683f5] bg-[#f4f8ff] ring-1 ring-[#2683f5]/20"
                : "border-[#e5e7eb] bg-[#fafafa] hover:border-[#cbd5e1]"
            }`}
          >
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
                <Cloud className="w-4 h-4 text-[#6366f1]" />
                云端模型
              </span>
              <span className="px-2 py-0.5 rounded-full bg-[#f3f4f6] text-[#4b5563] text-[10.5px] font-medium">
                自定义接口
              </span>
            </div>
            <p className="mt-1 text-[11.5px] text-[#6b7280]">
              连接自定义或企业内网兼容接口（支持语音与视频）。
            </p>
          </button>
        </div>

        {/* Local Model Status & Download */}
        {isLocalMode ? (
          <div className="rounded-xl border border-[#dbeafe] bg-[#f8fbff] p-4 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="space-y-0.5 text-[12px]">
                <div className="font-medium text-[#111827] flex items-center gap-2">
                  <span>
                    {localAI?.ready
                      ? "本地模型已就绪"
                      : localAI?.modelInstalled
                        ? "已检测到模型，还需下载运行组件"
                        : "首次使用需下载本地模型（约 1.28 GB）"}
                  </span>
                  {localAI?.running && (
                    <span className="px-2 py-0.5 rounded-full bg-[#ecfdf5] text-[#059669] text-[10.5px]">
                      运行中
                    </span>
                  )}
                </div>
                {localAI?.ready && (
                  <div className="text-[11.5px] text-[#6b7280]">
                    已占空间 {formatBytes(localAI.modelBytes)} · 闲置时自动休眠释放内存
                  </div>
                )}
                {localAI && !localAI.supported && (
                  <div className="text-[11.5px] text-[#b91c1c]">{localAI.unsupportedNote}</div>
                )}
              </div>

              <div className="flex items-center gap-2 shrink-0">
                {localInstall?.running ? (
                  <button
                    type="button"
                    onClick={() => void handleCancelLocalInstall()}
                    className="h-8 px-3 rounded-lg border border-[#d1d5db] bg-white hover:bg-[#f9fafb] text-[12px] text-[#374151] inline-flex items-center gap-1.5 cursor-pointer"
                  >
                    <Pause className="w-3.5 h-3.5" />
                    暂停
                  </button>
                ) : (
                  (!localAI?.ready || !localAI?.visionInstalled) && localAI?.supported !== false ? (
                    <button
                      type="button"
                      disabled={startingLocalDL}
                      onClick={() => void handleStartLocalInstall()}
                      className="h-8 px-3.5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[12px] font-medium inline-flex items-center gap-1.5 cursor-pointer"
                    >
                      {startingLocalDL ? (
                        <Loader2 className="w-3.5 h-3.5 animate-spin" />
                      ) : (
                        <Download className="w-3.5 h-3.5" />
                      )}
                      {localAI?.modelInstalled && !localAI?.runtimeInstalled
                        ? "下载组件 (~25 MB)"
                        : "一键下载并启用"}
                    </button>
                  ) : null
                )}
              </div>
            </div>

            {localInstall?.running && (
              <div className="space-y-1.5 pt-1">
                <div className="flex items-center justify-between text-[11.5px] text-[#1f2937]">
                  <span className="font-medium">{localInstall.stageLabel}</span>
                  <span className="font-mono text-[#2563eb] tabular-nums">
                    {localInstall.percent}%
                    {localInstall.bytesTotal > 0
                      ? ` · ${formatBytes(localInstall.bytesDone)} / ${formatBytes(localInstall.bytesTotal)}`
                      : ""}
                    {localInstall.speedBps > 0 ? ` · ${formatBytes(localInstall.speedBps)}/s` : ""}
                  </span>
                </div>
                <div className="h-1.5 rounded-full bg-[#dbeafe] overflow-hidden">
                  <div
                    className="h-full bg-[#2683f5] transition-all duration-300"
                    style={{ width: `${Math.max(2, Math.min(100, localInstall.percent))}%` }}
                  />
                </div>
              </div>
            )}

            {!localInstall?.running && localInstall?.error && (
              <div className="text-[11.5px] text-[#b91c1c] bg-[#fef2f2] border border-[#fecaca] rounded-lg px-3 py-2">
                下载失败：{localInstall.error}
              </div>
            )}

            {!localInstall?.running && (localAI?.runtimeInstalled || localAI?.modelInstalled) && (
              <div className="flex items-center justify-between gap-2 pt-2 border-t border-[#dbeafe]/80 text-[11.5px] text-[#6b7280]">
                <span className="truncate">支持断网与内网环境离线使用</span>
                <div className="flex items-center gap-3 shrink-0">
                  {localAI?.runtimeInstalled && (
                    <button
                      type="button"
                      disabled={clearingLocal}
                      onClick={() => void handleClearLocalAI(false)}
                      className="text-[#4b5563] hover:text-[#111827] disabled:opacity-50 cursor-pointer"
                    >
                      仅删组件
                    </button>
                  )}
                  {localAI?.modelInstalled && (
                    <button
                      type="button"
                      disabled={clearingLocal}
                      onClick={() => void handleClearLocalAI(true)}
                      className="inline-flex items-center gap-1 text-[#b91c1c] hover:text-[#991b1b] disabled:opacity-50 cursor-pointer"
                    >
                      <Trash2 className="w-3 h-3" />
                      删除模型
                    </button>
                  )}
                </div>
              </div>
            )}
          </div>
        ) : (
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 text-[12px]">
            <label className="space-y-1 block sm:col-span-2">
              <span className="text-[#4b5563] font-medium">服务地址</span>
              <input
                type="text"
                value={cfgDraft.endpoint}
                onChange={(e) => onChangeDraft({ ...cfgDraft, endpoint: e.target.value })}
                placeholder="https://api.example.com/v1 或 http://127.0.0.1:8888"
                className="w-full h-9 px-3 rounded-lg border border-[#d1d5db] text-[12.5px] focus:outline-none focus:border-[#2683f5]"
              />
            </label>
            <label className="space-y-1 block">
              <span className="text-[#4b5563] font-medium">模型名称</span>
              <input
                type="text"
                value={cfgDraft.model}
                onChange={(e) => onChangeDraft({ ...cfgDraft, model: e.target.value })}
                className="w-full h-9 px-3 rounded-lg border border-[#d1d5db] text-[12.5px] focus:outline-none focus:border-[#2683f5]"
              />
            </label>
            <label className="space-y-1 block">
              <span className="text-[#4b5563] font-medium">API Key（可选）</span>
              <div className="relative flex items-center">
                <input
                  type={showAPIKey ? "text" : "password"}
                  value={cfgDraft.apiKey ?? ""}
                  onChange={(e) => onChangeDraft({ ...cfgDraft, apiKey: e.target.value })}
                  placeholder="留空表示免密钥"
                  className="w-full h-9 pl-3 pr-9 rounded-lg border border-[#d1d5db] text-[12.5px] focus:outline-none focus:border-[#2683f5]"
                />
                <button
                  type="button"
                  onClick={() => setShowAPIKey((v) => !v)}
                  className="absolute right-2.5 text-[#6b7280] hover:text-[#111827] cursor-pointer"
                >
                  {showAPIKey ? <EyeOff className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
                </button>
              </div>
            </label>
          </div>
        )}

        {/* Collapsible Advanced Options */}
        <div className="pt-1 border-t border-[#f3f4f6]">
          <button
            type="button"
            onClick={() => setShowAdvanced((v) => !v)}
            className="flex items-center gap-1 text-[12px] text-[#6b7280] hover:text-[#111827] cursor-pointer"
          >
            {showAdvanced ? <ChevronDown className="w-3.5 h-3.5" /> : <ChevronRight className="w-3.5 h-3.5" />}
            高级选项
          </button>

          {showAdvanced && (
            <div className="mt-3 space-y-3 text-[12px]">
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <label className="space-y-1 block">
                  <span className="text-[#4b5563] font-medium">自动同步频率</span>
                  <select
                    value={cfgDraft.autoSyncMinutes ?? 30}
                    onChange={(e) => onChangeDraft({ ...cfgDraft, autoSyncMinutes: Number(e.target.value) })}
                    className="w-full h-9 px-3 rounded-lg border border-[#d1d5db] bg-white text-[12.5px] focus:outline-none focus:border-[#2683f5]"
                  >
                    <option value={30}>每 30 分钟（推荐）</option>
                    <option value={15}>每 15 分钟</option>
                    <option value={60}>每 60 分钟</option>
                    <option value={-1}>仅手动同步</option>
                  </select>
                </label>

                <label className="space-y-1 block">
                  <span className="text-[#4b5563] font-medium">索引精度</span>
                  <select
                    value={cfgDraft.dimensions}
                    onChange={(e) => onChangeDraft({ ...cfgDraft, dimensions: Number(e.target.value) })}
                    className="w-full h-9 px-3 rounded-lg border border-[#d1d5db] bg-white text-[12.5px] focus:outline-none focus:border-[#2683f5]"
                  >
                    <option value={512}>标准（推荐）</option>
                    <option value={1024}>精细</option>
                    {!isLocalMode && <option value={2048}>高精细</option>}
                  </select>
                </label>

                <label className="space-y-1 block">
                  <span className="text-[#4b5563] font-medium">扫描 PDF 最多识别页数</span>
                  <input
                    type="number"
                    min={1}
                    max={30}
                    value={cfgDraft.maxDocVisualPages ?? 8}
                    onChange={(e) => {
                      const raw = e.target.value.trim();
                      const parsed = raw === "" ? 8 : Number(raw);
                      if (Number.isFinite(parsed)) {
                        onChangeDraft({ ...cfgDraft, maxDocVisualPages: parsed });
                      }
                    }}
                    className="w-full h-9 px-3 rounded-lg border border-[#d1d5db] text-[12.5px] focus:outline-none focus:border-[#2683f5]"
                  />
                </label>
              </div>

              <div className="flex flex-wrap items-center gap-5 pt-1 text-[12.5px] text-[#374151]">
                <label className="flex items-center gap-1.5 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={cfgDraft.indexImages}
                    onChange={(e) => onChangeDraft({ ...cfgDraft, indexImages: e.target.checked })}
                    className="accent-[#2683f5]"
                  />
                  索引图片
                </label>
                <label className="flex items-center gap-1.5 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={cfgDraft.indexDocs ?? true}
                    onChange={(e) => onChangeDraft({ ...cfgDraft, indexDocs: e.target.checked })}
                    className="accent-[#2683f5]"
                  />
                  索引文档
                </label>
                {!isLocalMode && (
                  <>
                    <label className="flex items-center gap-1.5 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={cfgDraft.indexAudio}
                        onChange={(e) => onChangeDraft({ ...cfgDraft, indexAudio: e.target.checked })}
                        className="accent-[#2683f5]"
                      />
                      索引语音
                    </label>
                    <label className="flex items-center gap-1.5 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={cfgDraft.indexVideo}
                        onChange={(e) => onChangeDraft({ ...cfgDraft, indexVideo: e.target.checked })}
                        className="accent-[#2683f5]"
                      />
                      索引视频
                    </label>
                  </>
                )}
              </div>
            </div>
          )}
        </div>

        {/* Save Bar */}
        <div className="pt-3 flex items-center justify-between gap-2 border-t border-[#f3f4f6]">
          <div className="text-[12px] text-[#6b7280]">
            {status?.endpointHealthy ? (
              <span className="text-[#059669]">
                {(status.endpointLatencyMs ?? 0) > 0
                  ? `模型连接正常（${status.endpointLatencyMs} ms）`
                  : isLocalMode
                    ? "本地模型已就绪"
                    : "模型连接正常"}
              </span>
            ) : status?.endpointError ? (
              <span className="text-[#b45309]">{status.endpointError}</span>
            ) : (
              <span>修改配置后请点击保存</span>
            )}
          </div>
          <button
            type="button"
            disabled={savingCfg}
            onClick={() => onSaveConfig()}
            className="h-8 px-4 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[12.5px] font-medium flex items-center gap-1.5 cursor-pointer"
          >
            {savingCfg && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
            保存并测试
          </button>
        </div>
      </div>

      {/* Compact Data Management Card */}
      <div className="rounded-xl border border-[#e5e7eb] bg-white p-4 flex flex-wrap items-center justify-between gap-3">
        <div className="space-y-0.5 text-[12px] text-[#6b7280]">
          <div className="text-[13px] font-semibold text-[#111827] flex items-center gap-1.5">
            <Database className="w-3.5 h-3.5 text-[#2683f5]" />
            索引数据
          </div>
          <div>
            已占空间 {formatBytes(status?.counts.storeBytes ?? 0)}
            {status?.counts && status.counts.episodes > 0
              ? ` · ${status.counts.episodes} 段对话 · ${totalMedia} 媒体 · ${status.counts.docUnits} 文档`
              : " · 暂无索引数据"}
          </div>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          {confirmStoreAction === "clear" ? (
            <>
              <button
                type="button"
                disabled={clearingStore || Boolean(status?.sync?.running)}
                onClick={() => {
                  setConfirmStoreAction(null);
                  onClearStore();
                }}
                className="h-7 px-2.5 rounded-md bg-[#dc2626] hover:bg-[#b91c1c] disabled:opacity-50 text-white text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
              >
                {clearingStore && <Loader2 className="w-3 h-3 animate-spin" />}
                确认清空
              </button>
              <button
                type="button"
                onClick={() => setConfirmStoreAction(null)}
                className="h-7 px-2 rounded-md border border-[#d1d5db] bg-white hover:bg-[#f3f4f6] text-[#4b5563] text-[11.5px] cursor-pointer"
              >
                取消
              </button>
            </>
          ) : confirmStoreAction === "rebuild" ? (
            <>
              <button
                type="button"
                disabled={clearingStore || Boolean(status?.sync?.running)}
                onClick={() => {
                  setConfirmStoreAction(null);
                  onFullRebuild();
                }}
                className="h-7 px-2.5 rounded-md bg-[#d97706] hover:bg-[#b45309] disabled:opacity-50 text-white text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
              >
                <RefreshCw className="w-3 h-3" />
                确认重建
              </button>
              <button
                type="button"
                onClick={() => setConfirmStoreAction(null)}
                className="h-7 px-2 rounded-md border border-[#d1d5db] bg-white hover:bg-[#f3f4f6] text-[#4b5563] text-[11.5px] cursor-pointer"
              >
                取消
              </button>
            </>
          ) : (
            <>
              <button
                type="button"
                disabled={clearingStore || Boolean(status?.sync?.running) || (status?.counts.storeBytes ?? 0) === 0}
                onClick={() => setConfirmStoreAction("clear")}
                className="h-8 px-3 rounded-lg border border-[#fecaca] bg-white hover:bg-[#fef2f2] disabled:opacity-40 text-[#b91c1c] text-[12px] inline-flex items-center gap-1.5 cursor-pointer"
              >
                {clearingStore ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Trash2 className="w-3.5 h-3.5" />}
                清空数据
              </button>
              <button
                type="button"
                disabled={clearingStore || Boolean(status?.sync?.running)}
                onClick={() => setConfirmStoreAction("rebuild")}
                className="h-8 px-3 rounded-lg border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] disabled:opacity-40 text-[#374151] text-[12px] font-medium inline-flex items-center gap-1.5 cursor-pointer"
              >
                <RefreshCw className="w-3.5 h-3.5" />
                重建索引
              </button>
              {onSyncData && (
                <button
                  type="button"
                  disabled={clearingStore || Boolean(status?.sync?.running)}
                  onClick={onSyncData}
                  className="h-8 px-3 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-40 text-white text-[12px] font-medium inline-flex items-center gap-1.5 cursor-pointer"
                >
                  <RefreshCw className="w-3.5 h-3.5" />
                  {(status?.counts.episodes ?? 0) > 0 ? "同步数据" : "开始构建"}
                </button>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
