import { useEffect, useMemo, useRef, useState } from "react";
import {
  Check,
  CheckCircle2,
  Copy,
  Database,
  Eye,
  EyeOff,
  KeyRound,
  Loader2,
  PlugZap,
  RefreshCw,
  ShieldCheck,
  Terminal,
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
  onChangeDraft: (next: KGConfig) => void;
  onSaveConfig: (override?: KGConfig) => void;
  onFullRebuild: () => void;
  onRotateMCPToken: () => void;
}

export function SettingsMCPPanel({
  status,
  cfgDraft,
  savingCfg,
  onChangeDraft,
  onSaveConfig,
  onFullRebuild,
  onRotateMCPToken,
}: SettingsMCPPanelProps) {
  const [mcpClientTab, setMcpClientTab] = useState<MCPClientKind>("metaagent");
  const [copiedId, setCopiedId] = useState<string>("");
  const [showAPIKey, setShowAPIKey] = useState(false);
  const [showToken, setShowToken] = useState(false);
  const [testingMCP, setTestingMCP] = useState(false);
  const [mcpProbe, setMcpProbe] = useState<MCPProbeResp | null>(null);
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

  return (
    <div className="max-w-3xl mx-auto px-6 py-5 space-y-4">
      <div className="rounded-xl border border-[#e5e7eb] bg-white p-5 space-y-4">
        <div className="flex items-center justify-between">
          <div>
            <div className="text-[14px] font-semibold text-[#111827]">
              WeMM-Embedding-Omni-3B 与 RelateDB 引擎配置
            </div>
            <div className="text-[11.5px] text-[#6b7280]">
              默认端口 18004 · 512 维原生 MRL FLOAT16 · 零 CGO 内置官方 RelateDB v1.7.0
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

        <div className="grid grid-cols-1 md:grid-cols-2 gap-3 text-[12px]">
          <label className="space-y-1 block md:col-span-2">
            <span className="text-[#4b5563] font-medium">多模态向量服务地址（OpenAI 兼容，支持带或不带 /v1）</span>
            <input
              type="text"
              value={cfgDraft.endpoint}
              onChange={(e) => onChangeDraft({ ...cfgDraft, endpoint: e.target.value })}
              placeholder="https://api.example.com/v1 或 http://127.0.0.1:18004"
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
          <label className="space-y-1 block">
            <span className="text-[#4b5563] font-medium">向量维度（原生 MRL）</span>
            <select
              value={cfgDraft.dimensions}
              onChange={(e) => onChangeDraft({ ...cfgDraft, dimensions: Number(e.target.value) })}
              className="w-full h-9 px-3 rounded-lg border border-[#d1d5db] bg-white text-[12.5px] focus:outline-none focus:border-[#2683f5]"
            >
              <option value={512}>512 维（推荐 · 精度 99.99% 且体积减半）</option>
              <option value={1024}>1024 维</option>
              <option value={2048}>2048 维（原始全维）</option>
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
            {status?.config?.enabled && (status.config.autoSyncMinutes ?? 30) > 0 && (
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
              onClick={onFullRebuild}
              className="h-8 px-3 rounded-lg border border-[#e5e7eb] text-[12px] text-[#4b5563] hover:bg-[#f3f4f6] cursor-pointer"
            >
              全量重建
            </button>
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
