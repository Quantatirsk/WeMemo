import { useEffect, useMemo, useRef, useState } from "react";
import {
  Check,
  CheckCircle2,
  Copy,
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
import { buildMCPClientSnippets, type MCPClientKind } from "./helpers";

export interface MCPPanelProps {
  status: KGStatus | null;
  cfgDraft: KGConfig | null;
  savingCfg: boolean;
  onChangeDraft: (next: KGConfig) => void;
  onSaveConfig: (override?: KGConfig) => void;
  onRotateMCPToken: () => void;
  onOpenSettings: () => void;
  onNotice?: (n: { tone: "ok" | "err" | "info"; text: string } | null) => void;
}

export function MCPPanel({
  status,
  cfgDraft,
  savingCfg,
  onChangeDraft,
  onSaveConfig,
  onRotateMCPToken,
  onOpenSettings,
  onNotice,
}: MCPPanelProps) {
  const [mcpClientTab, setMcpClientTab] = useState<MCPClientKind>("metaagent");
  const [copiedId, setCopiedId] = useState<string>("");
  const [showToken, setShowToken] = useState<boolean>(false);
  const [testingMCP, setTestingMCP] = useState<boolean>(false);
  const [mcpProbe, setMcpProbe] = useState<MCPProbeResp | null>(null);
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const mcpSnippets = useMemo(
    () => buildMCPClientSnippets(status?.mcpUrl || "", status?.mcpToken || ""),
    [status?.mcpUrl, status?.mcpToken],
  );
  const activeSnippet = useMemo(
    () => mcpSnippets.find((s) => s.id === mcpClientTab) ?? mcpSnippets[0],
    [mcpSnippets, mcpClientTab],
  );

  const copyText = async (id: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedId(id);
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => setCopiedId(""), 1800);
    } catch {
      onNotice?.({ tone: "err", text: "复制失败，请手动选中复制" });
    }
  };

  const handleTestMCP = async () => {
    setTestingMCP(true);
    setMcpProbe(null);
    try {
      const res = await NativeService.testKGMCP();
      setMcpProbe(res);
    } catch (e) {
      setMcpProbe({
        url: status?.mcpUrl ?? "",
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

  const isGraphReady = status?.state === "ready";

  return (
    <div className="max-w-3xl mx-auto px-6 py-5 space-y-4">
      {!isGraphReady && (
        <div className="rounded-xl border border-[#e5e7eb] bg-white px-4 py-3 flex items-center justify-between gap-3 text-[12.5px]">
          <span className="text-[#4b5563]">
            需先完成模型配置并建立索引，外部 AI 才能检索你的聊天内容。
          </span>
          <button
            type="button"
            onClick={onOpenSettings}
            className="h-7 px-3 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[12px] font-medium shrink-0 cursor-pointer"
          >
            前往配置
          </button>
        </div>
      )}

      <div className="rounded-xl border border-[#e5e7eb] bg-white p-5 space-y-4">
        <div className="flex items-start justify-between gap-3">
          <div>
            <div className="flex items-center gap-2">
              <span className="text-[14px] font-semibold text-[#111827]">
                外部 AI 助手接入（MCP）
              </span>
              <span className="px-2 py-0.5 rounded-full bg-[#ecfdf5] text-[#059669] text-[10.5px] font-medium inline-flex items-center gap-1">
                <ShieldCheck className="w-3 h-3" />
                仅本机只读
              </span>
            </div>
            <p className="text-[12px] text-[#6b7280] mt-1">
              允许 Claude、Cursor 等本地 AI 工具按需检索你的聊天、图片与文档，数据不离开本机。
            </p>
          </div>

          <label className="inline-flex items-center gap-2 text-[12.5px] font-medium text-[#111827] shrink-0 cursor-pointer">
            <input
              type="checkbox"
              disabled={savingCfg}
              checked={cfgDraft.enableMcp}
              onChange={(e) => {
                const next = { ...cfgDraft, enableMcp: e.target.checked };
                onChangeDraft(next);
                onSaveConfig(next);
              }}
              className="w-4 h-4 accent-[#2683f5]"
            />
            开启服务
          </label>
        </div>

        {/* Port & Address */}
        <div className="flex flex-wrap items-center gap-2.5 text-[12px]">
          <label className="flex items-center gap-2">
            <span className="text-[#4b5563]">端口</span>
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
              onBlur={() => {
                if (status && cfgDraft.mcpPort !== status.config.mcpPort) {
                  onSaveConfig(cfgDraft);
                }
              }}
              className="w-24 h-8 px-2.5 rounded-lg border border-[#d1d5db] text-[12px] focus:outline-none focus:border-[#2683f5]"
            />
          </label>

          {status?.mcpUrl ? (
            <div className="flex items-center gap-2 px-2.5 h-8 rounded-lg bg-[#f3f4f6] border border-[#e5e7eb] flex-1 min-w-[200px]">
              <span className="text-[11.5px] font-mono text-[#111827] truncate flex-1">
                {status.mcpUrl}
              </span>
              <button
                type="button"
                onClick={() => copyText("url", status.mcpUrl!)}
                className="text-[11.5px] text-[#2683f5] hover:underline flex items-center gap-1 shrink-0 cursor-pointer"
              >
                {copiedId === "url" ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
                {copiedId === "url" ? "已复制" : "复制"}
              </button>
            </div>
          ) : (
            <div className="flex-1 text-[12px] text-[#9ca3af]">
              {cfgDraft.enableMcp ? "等待索引就绪后启动" : "未开启"}
            </div>
          )}

          <button
            type="button"
            disabled={testingMCP || !status?.mcpUrl}
            onClick={() => void handleTestMCP()}
            className="h-8 px-3 rounded-lg border border-[#d1d5db] bg-white hover:bg-[#f9fafb] disabled:opacity-50 text-[12px] font-medium text-[#111827] inline-flex items-center gap-1.5 cursor-pointer"
          >
            {testingMCP ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <PlugZap className="w-3.5 h-3.5 text-[#2683f5]" />}
            测试连接
          </button>
        </div>

        {/* Access Token */}
        {status?.mcpToken && (
          <div className="flex flex-wrap items-center gap-2 px-3 py-2 rounded-lg bg-[#f8fafc] border border-[#e5e7eb] text-[12px]">
            <span className="inline-flex items-center gap-1.5 text-[#4b5563] font-medium shrink-0">
              <KeyRound className="w-3.5 h-3.5 text-[#2683f5]" />
              访问令牌
            </span>
            <code className="font-mono text-[11.5px] text-[#111827] truncate flex-1 min-w-[140px] select-all">
              {showToken ? status.mcpToken : `${"•".repeat(16)}${status.mcpToken.slice(-8)}`}
            </code>
            <div className="flex items-center gap-1.5 shrink-0">
              <button
                type="button"
                onClick={() => setShowToken((v) => !v)}
                className="h-7 px-2 rounded-md border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[11px] text-[#4b5563] inline-flex items-center gap-1 cursor-pointer"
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
                {copiedId === "token" ? "已复制" : "复制"}
              </button>
              <button
                type="button"
                disabled={savingCfg}
                onClick={onRotateMCPToken}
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
            className={`rounded-lg border px-3 py-2 text-[12px] ${
              mcpProbe.reachable
                ? "bg-[#ecfdf5] border-[#a7f3d0] text-[#065f46]"
                : "bg-[#fef2f2] border-[#fecaca] text-[#991b1b]"
            }`}
          >
            <span className="font-medium inline-flex items-center gap-1.5">
              {mcpProbe.reachable ? (
                <CheckCircle2 className="w-4 h-4 text-[#059669]" />
              ) : (
                <XCircle className="w-4 h-4 text-[#dc2626]" />
              )}
              {mcpProbe.reachable
                ? `连接正常（${mcpProbe.latencyMs} ms · ${(mcpProbe.tools ?? []).length} 个工具可用）`
                : `连接失败：${mcpProbe.error}`}
            </span>
          </div>
        )}

        {/* Client Snippets */}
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
              {copiedId === activeSnippet.id ? "已复制" : "复制配置"}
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
