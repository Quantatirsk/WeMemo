import { useEffect, useMemo, useRef, useState } from "react";
import {
  Check,
  CheckCircle2,
  Cloud,
  Copy,
  Cpu,
  Database,
  Download,
  Eye,
  EyeOff,
  FolderOpen,
  KeyRound,
  Loader2,
  Pause,
  PlugZap,
  RefreshCw,
  ShieldCheck,
  Terminal,
  Trash2,
  XCircle,
} from "lucide-react";

import {
  NativeService,
  type KGConfig,
  type MCPProbeResp,
  type Status as KGStatus,
} from "../../mygo";
import { formatBytes } from "../../lib/format";
import {
  buildMCPClientSnippets,
  type MCPClientKind,
} from "./helpers";

export interface SettingsMCPPanelProps {
  status: KGStatus | null;
  cfgDraft: KGConfig | null;
  savingCfg: boolean;
  clearingStore?: boolean;
  onChangeDraft: (next: KGConfig) => void;
  onSaveConfig: (override?: KGConfig) => void;
  onClearStore: () => void;
  onFullRebuild: () => void;
  onRotateMCPToken: () => void;
  onRefreshStatus?: () => void;
  onNotice?: (n: { tone: "ok" | "err" | "info"; text: string } | null) => void;
}

export function SettingsMCPPanel({
  status,
  cfgDraft,
  savingCfg,
  clearingStore = false,
  onChangeDraft,
  onSaveConfig,
  onClearStore,
  onFullRebuild,
  onRotateMCPToken,
  onRefreshStatus,
  onNotice,
}: SettingsMCPPanelProps) {
  const [mcpClientTab, setMcpClientTab] = useState<MCPClientKind>("metaagent");
  const [copiedId, setCopiedId] = useState<string>("");
  const [confirmStoreAction, setConfirmStoreAction] = useState<null | "clear" | "rebuild">(null);
  const [showAPIKey, setShowAPIKey] = useState(false);
  const [showToken, setShowToken] = useState(false);
  const [testingMCP, setTestingMCP] = useState(false);
  const [mcpProbe, setMcpProbe] = useState<MCPProbeResp | null>(null);
  const [startingLocalDL, setStartingLocalDL] = useState(false);
  const [importingLocalDir, setImportingLocalDir] = useState(false);
  const [clearingLocal, setClearingLocal] = useState(false);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
    };
  }, []);

  const mcpSnippets = useMemo(
    () => buildMCPClientSnippets(status?.mcpUrl || "", status?.mcpToken || ""),
    [status?.mcpUrl, status?.mcpToken],
  );
  const activeSnippet = mcpSnippets.find((s) => s.id === mcpClientTab) ?? mcpSnippets[0];

  const copyText = (id: string, text: string) => {
    void navigator.clipboard
      ?.writeText(text)
      .then(() => {
        setCopiedId(id);
        if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
        copyTimerRef.current = setTimeout(() => {
          copyTimerRef.current = null;
          setCopiedId((prev) => (prev === id ? "" : prev));
        }, 1800);
      })
      .catch(() => {});
  };

  const handleTestMCP = async () => {
    setTestingMCP(true);
    try {
      const res = await NativeService.testKGMCP();
      setMcpProbe(res);
    } catch (e) {
      setMcpProbe({
        reachable: false,
        readOnly: true,
        latencyMs: 0,
        tools: [],
        error: String(e),
      });
    } finally {
      setTestingMCP(false);
    }
  };

  if (!cfgDraft) return null;

  const isLocalMode = (cfgDraft.embedMode || "remote") === "local";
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
      onNotice?.({ tone: "info", text: "已启用本地模式，正在从 R2 / ModelScope 断点续传下载引擎与 0.9B 模型…" });
    } catch (e) {
      onNotice?.({ tone: "err", text: `启动下载失败: ${String(e)}` });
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

  const handleImportLocalDir = async () => {
    setImportingLocalDir(true);
    try {
      const picked = await NativeService.pickKGLocalModelDir();
      if (!picked) return;
      const updated = await NativeService.importKGLocalModelDir(picked);
      onChangeDraft(updated.config);
      onRefreshStatus?.();
      onNotice?.({ tone: "ok", text: `已导入离线模型目录：${picked}` });
    } catch (e) {
      onNotice?.({ tone: "err", text: `导入离线模型失败: ${String(e)}` });
    } finally {
      setImportingLocalDir(false);
    }
  };

  const handleClearLocalAI = async (deleteModel: boolean) => {
    const msg = deleteModel
      ? "确定停止并删除本地 llama-server 引擎以及 WeMM-0.9B-GGUF 模型文件（约 1.35 GB）吗？其他共享缓存中的无关模型不会被删除。"
      : "确定停止并删除企微拾光私有的 llama-server 运行时（约 25 MB）吗？共享缓存中的 1.32 GB 模型文件将被保留。";
    if (!window.confirm(msg)) return;
    setClearingLocal(true);
    try {
      await NativeService.clearKGLocalAI(deleteModel);
      onRefreshStatus?.();
      onNotice?.({
        tone: "ok",
        text: deleteModel ? "已清理本地推理引擎与 WeMM-0.9B 模型文件" : "已清理本地推理引擎（模型权重已保留在共享缓存）",
      });
    } catch (e) {
      onNotice?.({ tone: "err", text: `清理失败: ${String(e)}` });
    } finally {
      setClearingLocal(false);
    }
  };

  return (
    <div className="max-w-3xl mx-auto px-6 py-5 space-y-4">
      <div className="rounded-xl border border-[#e5e7eb] bg-white p-5 space-y-4">
        <div className="flex items-center justify-between">
          <div>
            <div className="text-[14px] font-semibold text-[#111827]">
              多模态向量引擎与 RelateDB 图谱配置
            </div>
            <div className="text-[11.5px] text-[#6b7280]">
              支持一键本地离线 0.9B 多模态引擎（CPU/核显/Metal 通用，闲置自动释放内存）或连接远程 / Unsloth 服务
            </div>
          </div>
          <label className="flex items-center gap-2 text-[12.5px] font-medium text-[#111827] cursor-pointer">
            <input
              type="checkbox"
              checked={cfgDraft.enabled}
              onChange={(e) => onChangeDraft({ ...cfgDraft, enabled: e.target.checked })}
              className="w-4 h-4 accent-[#2683f5]"
            />
            启用知识图谱
          </label>
        </div>

        {/* Mode selector cards */}
        <div className="grid grid-cols-1 md:grid-cols-2 gap-2.5">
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
                本地离线引擎（推荐）
              </span>
              {localAI?.ready ? (
                <span className="px-2 py-0.5 rounded-full bg-[#ecfdf5] text-[#059669] text-[10.5px] font-medium">
                  已就绪
                </span>
              ) : (
                <span className="px-2 py-0.5 rounded-full bg-[#eff6ff] text-[#2563eb] text-[10.5px] font-medium">
                  免配置 · 1.35 GB
                </span>
              )}
            </div>
            <p className="mt-1 text-[11.5px] text-[#6b7280] leading-relaxed">
              一键下载 WeMM-0.9B 多模态模型与 llama-server，安装后可完全断网/内网使用（文本 + 图片 + PDF），闲置 5 分钟自动休眠释放内存。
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
                远程 API / 本机已有服务
              </span>
              <span className="px-2 py-0.5 rounded-full bg-[#f3f4f6] text-[#4b5563] text-[10.5px] font-medium">
                WeMM-3B / Unsloth
              </span>
            </div>
            <p className="mt-1 text-[11.5px] text-[#6b7280] leading-relaxed">
              连接企业内网/云端 OpenAI 兼容向量服务（支持语音与视频），或直接接入本机已运行的 Unsloth Desktop / llama-server。
            </p>
          </button>
        </div>

        {isLocalMode ? (
          <div className="rounded-xl border border-[#dbeafe] bg-[#f8fbff] p-4 space-y-3">
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div className="space-y-1 text-[12px]">
                <div className="font-semibold text-[#111827] flex items-center gap-2">
                  <span>WeMM-Embedding-Omni-0.9B（文本 + 视觉完整包）</span>
                  {localAI?.running ? (
                    <span className="px-2 py-0.5 rounded-full bg-[#ecfdf5] text-[#059669] text-[10.5px] font-mono">
                      运行中 · {localAI.accelMode}
                    </span>
                  ) : localAI?.ready ? (
                    <span className="px-2 py-0.5 rounded-full bg-[#f1f5f9] text-[#475569] text-[10.5px]">
                      闲置休眠 · 0 MB 内存
                    </span>
                  ) : null}
                </div>
                <div className="text-[11.5px] text-[#4b5563]">
                  推理引擎：{localAI?.runtimeInstalled ? `llama-server ${localAI.runtimeVersion}（已安装）` : "未下载（R2 国内加速 · 约 17~30 MB）"}
                  {" · "}
                  模型权重：
                  {localAI?.modelInstalled
                    ? `${localAI.modelFile}${localAI.visionInstalled ? " + mmproj.gguf" : "（仅文本）"} (${formatBytes(localAI.modelBytes)})`
                    : "未下载（ModelScope 国内直连 · 1.32 GB）"}
                </div>
                {localAI?.modelDir && (
                  <div className="text-[11px] font-mono text-[#6b7280] break-all">
                    共享模型目录（兼容 Unsloth / HF / ModelScope）：{localAI.modelDir}
                  </div>
                )}
                {!localAI?.modelDir && (
                  <div className="text-[11px] text-[#6b7280]">
                    模型将默认下载至标准共享缓存 <code className="font-mono">~/.cache/huggingface/hub/</code>（与 Unsloth 等工具共享，卸载企微拾光时不误删共享模型，可随时在此手动清理）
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
                    暂停下载
                  </button>
                ) : (
                  <>
                    <button
                      type="button"
                      disabled={importingLocalDir}
                      onClick={() => void handleImportLocalDir()}
                      className="h-8 px-3 rounded-lg border border-[#d1d5db] bg-white hover:bg-[#f9fafb] disabled:opacity-50 text-[12px] text-[#374151] inline-flex items-center gap-1.5 cursor-pointer"
                    >
                      <FolderOpen className="w-3.5 h-3.5" />
                      导入离线目录
                    </button>
                    {(!localAI?.ready || !localAI?.visionInstalled) && localAI?.supported !== false && (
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
                          ? "仅下载推理引擎 (~25 MB)"
                          : "一键下载并启用 (1.35 GB)"}
                      </button>
                    )}
                  </>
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
                <div className="h-2 rounded-full bg-[#dbeafe] overflow-hidden">
                  <div
                    className="h-full bg-[#2683f5] transition-all duration-300"
                    style={{ width: `${Math.max(2, Math.min(100, localInstall.percent))}%` }}
                  />
                </div>
                {localInstall.detail && (
                  <div className="text-[11px] text-[#6b7280]">{localInstall.detail}</div>
                )}
              </div>
            )}

            {!localInstall?.running && localInstall?.error && (
              <div className="text-[11.5px] text-[#b91c1c] bg-[#fef2f2] border border-[#fecaca] rounded-lg px-3 py-2">
                {localInstall.stageLabel}：{localInstall.error}
              </div>
            )}

            {!localInstall?.running && (localAI?.runtimeInstalled || localAI?.modelInstalled) && (
              <div className="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-[#dbeafe]/80 text-[11.5px] text-[#6b7280]">
                <span>卸载软件时仅自动清理私有引擎（~25 MB），共享模型缓存默认保留以防误删其他 AI 工具依赖。</span>
                <div className="flex items-center gap-2 shrink-0">
                  {localAI?.runtimeInstalled && (
                    <button
                      type="button"
                      disabled={clearingLocal}
                      onClick={() => void handleClearLocalAI(false)}
                      className="text-[#4b5563] hover:text-[#111827] underline underline-offset-2 disabled:opacity-50 cursor-pointer"
                    >
                      仅删引擎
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
                      清理引擎与 0.9B 模型
                    </button>
                  )}
                </div>
              </div>
            )}
          </div>
        ) : null}

        <div className="grid grid-cols-1 md:grid-cols-2 gap-3 text-[12px]">
          {!isLocalMode && (
            <>
              <label className="space-y-1 block md:col-span-2">
                <span className="text-[#4b5563] font-medium">
                  多模态向量服务地址（OpenAI 兼容，支持云端 API / Unsloth Desktop `http://127.0.0.1:8888` / llama-server）
                </span>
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
                <span className="text-[#4b5563] font-medium">API Key（Bearer 鉴权；内网免鉴权可留空）</span>
                <div className="relative flex items-center">
                  <input
                    type={showAPIKey ? "text" : "password"}
                    value={cfgDraft.apiKey ?? ""}
                    onChange={(e) => onChangeDraft({ ...cfgDraft, apiKey: e.target.value })}
                    placeholder="sk-...（保存并测试连接时自动验证 Key）"
                    className="w-full h-9 pl-3 pr-9 rounded-lg border border-[#d1d5db] text-[12.5px] focus:outline-none focus:border-[#2683f5]"
                  />
                  <button
                    type="button"
                    onClick={() => setShowAPIKey((v) => !v)}
                    title={showAPIKey ? "隐藏 API Key" : "显示 API Key"}
                    className="absolute right-2.5 text-[#6b7280] hover:text-[#111827] cursor-pointer"
                  >
                    {showAPIKey ? <EyeOff className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
                  </button>
                </div>
              </label>
            </>
          )}
          <label className="space-y-1 block">
            <span className="text-[#4b5563] font-medium">向量维度（原生 MRL）</span>
            <select
              value={cfgDraft.dimensions}
              onChange={(e) => onChangeDraft({ ...cfgDraft, dimensions: Number(e.target.value) })}
              className="w-full h-9 px-3 rounded-lg border border-[#d1d5db] bg-white text-[12.5px] focus:outline-none focus:border-[#2683f5]"
            >
              <option value={512}>512 维（推荐 · 精度一致且体积减半）</option>
              <option value={1024}>1024 维</option>
              {!isLocalMode && <option value={2048}>2048 维（仅 3B/9B 云端全维）</option>}
            </select>
          </label>
          <label className="space-y-1 block">
            <span className="text-[#4b5563] font-medium">扫描 PDF 最大视觉切片页数（120 DPI）</span>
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
          {isLocalMode && (
            <label className="space-y-1 block md:col-span-2">
              <span className="text-[#4b5563] font-medium">本地模式图片索引范围（保护纯 CPU 办公本体验）</span>
              <select
                value={cfgDraft.localRecentDays ?? 0}
                onChange={(e) => onChangeDraft({ ...cfgDraft, localRecentDays: Number(e.target.value) })}
                className="w-full h-9 px-3 rounded-lg border border-[#d1d5db] bg-white text-[12.5px] focus:outline-none focus:border-[#2683f5]"
              >
                <option value={0}>最近 1 年 + 全部收藏图片（推荐 · 兼顾速度与视觉洞察）</option>
                <option value={90}>仅最近 90 天 + 全部收藏图片（轻薄本最省时）</option>
                <option value={-1}>全部历史图片（图片较多时首次建库耗时较长）</option>
              </select>
            </label>
          )}
          <label className="space-y-1 block md:col-span-2">
            <span className="text-[#4b5563] font-medium">定时自动增量同步与新缓存补算</span>
            <select
              value={cfgDraft.autoSyncMinutes ?? 30}
              onChange={(e) => onChangeDraft({ ...cfgDraft, autoSyncMinutes: Number(e.target.value) })}
              className="w-full h-9 px-3 rounded-lg border border-[#d1d5db] bg-white text-[12.5px] focus:outline-none focus:border-[#2683f5]"
            >
              <option value={30}>每 30 分钟（推荐 · 自动发现新消息与后续下载到本地的图片/文件并补做向量化）</option>
              <option value={15}>每 15 分钟</option>
              <option value={60}>每 60 分钟</option>
              <option value={-1}>关闭（仅手动点击增量同步）</option>
            </select>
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
            索引图片（零 OCR）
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
                索引语音（零 ASR 直传 WAV）
              </label>
              <label className="flex items-center gap-1.5 cursor-pointer">
                <input
                  type="checkbox"
                  checked={cfgDraft.indexVideo}
                  onChange={(e) => onChangeDraft({ ...cfgDraft, indexVideo: e.target.checked })}
                  className="accent-[#2683f5]"
                />
                索引视频（音视频联合）
              </label>
            </>
          )}
          <label className="flex items-center gap-1.5 cursor-pointer">
            <input
              type="checkbox"
              checked={cfgDraft.indexDocs ?? true}
              onChange={(e) => onChangeDraft({ ...cfgDraft, indexDocs: e.target.checked })}
              className="accent-[#2683f5]"
            />
            智能混合文档（anydoc + 视觉页）
          </label>
        </div>

        {/* Graph & Vector Store Maintenance */}
        <div className="rounded-lg border border-[#e5e7eb] bg-[#f9fafb] p-3.5 space-y-2.5">
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div className="space-y-0.5 text-[11.5px] text-[#4b5563]">
              <div className="text-[12.5px] font-medium text-[#111827] flex items-center gap-1.5">
                <Database className="w-3.5 h-3.5 text-[#2683f5]" />
                图谱与向量数据管理
                {status?.indexedEmbedSpec && (
                  <span className="px-1.5 py-0.5 rounded bg-white border border-[#e5e7eb] font-mono text-[10.5px] text-[#4b5563]">
                    {status.indexedEmbedSpec}
                  </span>
                )}
              </div>
              <div>
                当前存储：{formatBytes(status?.counts.storeBytes ?? 0)}
                {status?.counts
                  ? ` · 人物 ${status.counts.persons} · 对话段 ${status.counts.episodes} (${status.counts.embeddedEpisodes} 向量) · 媒体向量 ${
                      status.counts.embeddedImages + status.counts.embeddedAudios + status.counts.embeddedVideos
                    } · 文档切片 ${status.counts.docUnits}`
                  : ""}
              </div>
              <div className="text-[#6b7280]">
                清空或重建仅移除 RelateDB 图数据、向量索引与衍生洞察缓存，不删除企微聊天记录原文与已下载的本地 AI 模型。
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
                    确认仅清空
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
                    确认清空并全量重建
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
                    disabled={clearingStore || Boolean(status?.sync?.running)}
                    onClick={() => setConfirmStoreAction("clear")}
                    className="h-8 px-3 rounded-lg border border-[#fecaca] bg-white hover:bg-[#fef2f2] disabled:opacity-50 text-[#b91c1c] text-[12px] inline-flex items-center gap-1.5 cursor-pointer"
                  >
                    {clearingStore ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Trash2 className="w-3.5 h-3.5" />}
                    仅清空图谱与向量
                  </button>
                  <button
                    type="button"
                    disabled={clearingStore || Boolean(status?.sync?.running)}
                    onClick={() => setConfirmStoreAction("rebuild")}
                    className="h-8 px-3 rounded-lg border border-[#fcd34d] bg-white hover:bg-[#fffbeb] disabled:opacity-50 text-[#b45309] text-[12px] font-medium inline-flex items-center gap-1.5 cursor-pointer"
                  >
                    <RefreshCw className="w-3.5 h-3.5" />
                    清空并全量重建
                  </button>
                </>
              )}
            </div>
          </div>
        </div>

        <div className="pt-2 flex items-center justify-between gap-2 border-t border-[#f3f4f6]">
          <div className="text-[11.5px] text-[#6b7280] space-y-0.5">
            <div>
              图谱引擎：{status?.relateAvailable ? status.relateVersion || "RelateDB 已内置" : "未找到 relate 二进制"}
              {status?.counts.storeBytes ? ` · 存储 ${formatBytes(status.counts.storeBytes)}` : ""}
            </div>
            <div>
              文档引擎：{status?.anydocAvailable ? status.anydocVersion || "wememo-anydoc 已内置" : "纯 Go OOXML 兜底"}
              {status?.pdfRenderer === "builtin"
                ? " · PDF 视觉渲染 (内置引擎)"
                : status?.pdfRenderer
                  ? ` · PDF 视觉渲染 (${status.pdfRenderer})`
                  : " · 未检测到内置渲染器"}
            </div>
            {status?.config?.enabled && (status.config.autoSyncMinutes ?? 30) > 0 && !status?.indexMismatch && (
              <div className="text-[#2563eb]">
                定时自动增量：每 {status.config.autoSyncMinutes} 分钟检查新消息与新缓存文件
                {status.nextAutoSyncText ? ` · 下次检查 ${status.nextAutoSyncText}` : ""}
              </div>
            )}
            {status?.endpointHealthy ? (
              <div className="text-[#059669]">
                向量服务在线：{status.endpointModel} ({status.endpointLatencyMs} ms)
              </div>
            ) : status?.endpointError ? (
              <div className="text-[#b45309]">向量服务离线：{status.endpointError}</div>
            ) : null}
          </div>

          <div className="flex items-center gap-2 shrink-0">
            <button
              type="button"
              disabled={savingCfg}
              onClick={() => onSaveConfig()}
              className="h-8 px-4 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[12.5px] font-medium flex items-center gap-1.5 cursor-pointer"
            >
              {savingCfg && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
              保存并测试连接
            </button>
          </div>
        </div>
      </div>

      {/* Phase 3 External Agent One-Click MCP Wizard */}
      <div className="rounded-xl border border-[#e5e7eb] bg-white p-5 space-y-4">
        <div className="flex items-start justify-between gap-3">
          <div>
            <div className="flex items-center gap-2">
              <Database className="w-4 h-4 text-[#2683f5]" />
              <span className="text-[14px] font-semibold text-[#111827]">
                外部 Agent 一键只读 MCP 接入向导
              </span>
              <span className="px-2 py-0.5 rounded-full bg-[#ecfdf5] text-[#059669] text-[10.5px] font-medium inline-flex items-center gap-1">
                <ShieldCheck className="w-3 h-3" />
                引擎级只读 --safe
              </span>
            </div>
            <p className="text-[11.5px] text-[#6b7280] mt-1">
              通过企微拾光语义 MCP 网关（Streamable HTTP，仅监听 127.0.0.1，严禁写入），提供{" "}
              <code className="font-mono text-[#374151]">wememo_hybrid_search</code>（五模态混合检索）、
              <code className="font-mono text-[#374151]">wememo_find_experts</code>（三模态专家发现）、
              <code className="font-mono text-[#374151]">wememo_topic_dossier</code>（跨模态议题卷宗）、
              <code className="font-mono text-[#374151]">wememo_person_profile</code>（同事协作画像）、
              <code className="font-mono text-[#374151]">wememo_workspace_overview</code>（工作台全景摘要），以及{" "}
              <code className="font-mono text-[#374151]">read_cypher</code> /{" "}
              <code className="font-mono text-[#374151]">get_schema</code> 共七个只读工具，并在握手时自动注入 v2 字段与组织树语义指南。
            </p>
          </div>

          <label className="flex items-center gap-2 text-[12.5px] font-medium text-[#111827] shrink-0 cursor-pointer">
            <input
              type="checkbox"
              checked={cfgDraft.enableMcp}
              onChange={(e) => {
                const next = { ...cfgDraft, enableMcp: e.target.checked };
                onChangeDraft(next);
              }}
              className="w-4 h-4 accent-[#2683f5]"
            />
            开启只读 MCP
          </label>
        </div>

        <div className="flex flex-wrap items-center gap-3 text-[12px]">
          <label className="flex items-center gap-2">
            <span className="text-[#4b5563]">监听端口（0 为随机）：</span>
            <input
              type="number"
              min={0}
              max={65535}
              value={cfgDraft.mcpPort ?? 0}
              onChange={(e) => {
                const raw = e.target.value.trim();
                const parsed = raw === "" ? 0 : Number(raw);
                if (Number.isFinite(parsed)) {
                  onChangeDraft({ ...cfgDraft, mcpPort: parsed });
                }
              }}
              className="w-24 h-8 px-2.5 rounded-lg border border-[#d1d5db] text-[12px] focus:outline-none focus:border-[#2683f5]"
            />
          </label>

          {status?.mcpUrl && (
            <div className="flex items-center gap-2 px-2.5 py-1 rounded-lg bg-[#f3f4f6] border border-[#e5e7eb] flex-1 min-w-[200px]">
              <span className="text-[11.5px] font-mono text-[#111827] truncate flex-1">
                {status.mcpUrl}
              </span>
              <button
                type="button"
                onClick={() => copyText("url", status.mcpUrl!)}
                className="text-[11px] text-[#2683f5] hover:underline flex items-center gap-1 shrink-0 cursor-pointer"
              >
                {copiedId === "url" ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
                {copiedId === "url" ? "已复制" : "复制地址"}
              </button>
            </div>
          )}

          <button
            type="button"
            disabled={testingMCP || !status?.mcpUrl}
            onClick={() => void handleTestMCP()}
            className="h-8 px-3 rounded-lg border border-[#d1d5db] bg-white hover:bg-[#f9fafb] disabled:opacity-50 text-[12px] font-medium text-[#111827] inline-flex items-center gap-1.5 cursor-pointer"
          >
            {testingMCP ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <PlugZap className="w-3.5 h-3.5 text-[#2683f5]" />}
            测试 MCP 握手
          </button>
        </div>

        {/* Persistent Bearer API Token Bar */}
        {status?.mcpToken && (
          <div className="flex flex-wrap items-center gap-2 px-3 py-2 rounded-lg bg-[#f8fafc] border border-[#e5e7eb] text-[12px]">
            <span className="inline-flex items-center gap-1.5 text-[#4b5563] font-medium shrink-0">
              <KeyRound className="w-3.5 h-3.5 text-[#2683f5]" />
              API Token（持久保存）：
            </span>
            <code className="font-mono text-[11.5px] text-[#111827] truncate flex-1 min-w-[140px] select-all">
              {showToken
                ? status.mcpToken
                : `${"•".repeat(16)}${status.mcpToken.slice(-8)}`}
            </code>
            <div className="flex items-center gap-1.5 shrink-0">
              <button
                type="button"
                onClick={() => setShowToken((v) => !v)}
                className="h-7 px-2 rounded-md border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[11px] text-[#4b5563] inline-flex items-center gap-1 cursor-pointer"
                title={showToken ? "隐藏明文" : "显示明文"}
              >
                {showToken ? <EyeOff className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
                {showToken ? "隐藏" : "显示"}
              </button>
              <button
                type="button"
                onClick={() => copyText("token", status.mcpToken!)}
                className="h-7 px-2.5 rounded-md border border-[#bfdbfe] bg-[#eff6ff] hover:bg-[#dbeafe] text-[11px] font-medium text-[#1d4ed8] inline-flex items-center gap-1 cursor-pointer"
              >
                {copiedId === "token" ? <Check className="w-3.5 h-3.5 text-[#059669]" /> : <Copy className="w-3.5 h-3.5" />}
                {copiedId === "token" ? "已复制 Token" : "复制 Token"}
              </button>
              <button
                type="button"
                disabled={savingCfg}
                onClick={onRotateMCPToken}
                title="重新生成新的 256-bit API Token（旧 Token 将立即失效）"
                className="h-7 px-2 rounded-md border border-[#e5e7eb] bg-white hover:bg-[#fef2f2] hover:border-[#fecaca] hover:text-[#b91c1c] disabled:opacity-50 text-[11px] text-[#4b5563] inline-flex items-center gap-1 cursor-pointer"
              >
                <RefreshCw className="w-3 h-3" />
                重置
              </button>
            </div>
          </div>
        )}

        {status?.mcpError && (
          <div className="rounded-lg bg-[#fef2f2] border border-[#fecaca] px-3 py-2 text-[12px] text-[#b91c1c]">
            {status.mcpError}
          </div>
        )}

        {mcpProbe && (
          <div
            className={`rounded-lg border px-3 py-2.5 text-[12px] space-y-1.5 ${
              mcpProbe.reachable
                ? "bg-[#ecfdf5] border-[#a7f3d0] text-[#065f46]"
                : "bg-[#fef2f2] border-[#fecaca] text-[#991b1b]"
            }`}
          >
            <div className="flex items-center justify-between">
              <span className="font-medium inline-flex items-center gap-1.5">
                {mcpProbe.reachable ? (
                  <CheckCircle2 className="w-4 h-4 text-[#059669]" />
                ) : (
                  <XCircle className="w-4 h-4 text-[#dc2626]" />
                )}
                {mcpProbe.reachable
                  ? `Streamable HTTP MCP 握手成功（${mcpProbe.latencyMs} ms · 只读工具 ${(mcpProbe.tools ?? []).length} 个）`
                  : `MCP 探测失败：${mcpProbe.error}`}
              </span>
            </div>
            {(mcpProbe.tools ?? []).length > 0 && (
              <div className="flex flex-wrap gap-1.5 pt-0.5">
                {(mcpProbe.tools ?? []).map((tool) => (
                  <span
                    key={tool.name}
                    title={tool.description}
                    className="px-2 py-0.5 rounded bg-white/80 border border-[#a7f3d0] font-mono text-[11px] text-[#047857]"
                  >
                    {tool.name}
                  </span>
                ))}
              </div>
            )}
          </div>
        )}

        {/* Client Configuration Snippets */}
        <div className="rounded-lg border border-[#e5e7eb] bg-[#f9fafb] overflow-hidden">
          <div className="flex items-center justify-between px-3 py-2 border-b border-[#e5e7eb] bg-white">
            <div className="flex items-center gap-1">
              {mcpSnippets.map((s) => (
                <button
                  key={s.id}
                  type="button"
                  onClick={() => setMcpClientTab(s.id)}
                  className={`px-2.5 py-1 rounded-md text-[11.5px] font-medium transition-colors cursor-pointer ${
                    mcpClientTab === s.id
                      ? "bg-[#111827] text-white"
                      : "text-[#4b5563] hover:bg-[#f3f4f6]"
                  }`}
                >
                  {s.name}
                </button>
              ))}
            </div>
            <button
              type="button"
              onClick={() => copyText(activeSnippet.id, activeSnippet.code)}
              className="px-2.5 py-1 rounded-md border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[11.5px] text-[#374151] inline-flex items-center gap-1 cursor-pointer"
            >
              {copiedId === activeSnippet.id ? <Check className="w-3.5 h-3.5 text-[#059669]" /> : <Copy className="w-3.5 h-3.5" />}
              {copiedId === activeSnippet.id ? "已复制配置" : "一键复制"}
            </button>
          </div>
          <div className="p-3 space-y-1.5">
            <div className="text-[11.5px] text-[#6b7280] flex items-center gap-1.5">
              <Terminal className="w-3.5 h-3.5 text-[#9ca3af]" />
              {activeSnippet.hint}
            </div>
            <pre className="p-2.5 rounded-md bg-[#111827] text-[#e5e7eb] text-[11.5px] font-mono overflow-x-auto leading-relaxed">
              {activeSnippet.code}
            </pre>
          </div>
        </div>
      </div>
    </div>
  );
}
