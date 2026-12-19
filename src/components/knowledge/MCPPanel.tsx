import { useEffect, useMemo, useRef, useState } from "react";
import {
  BookOpen,
  Check,
  CheckCircle2,
  Copy,
  Database,
  Eye,
  EyeOff,
  KeyRound,
  Loader2,
  Lock,
  PlugZap,
  RefreshCw,
  ShieldCheck,
  Sparkles,
  Wrench,
  XCircle,
} from "lucide-react";

import {
  KnowledgeService,
  type Config as KGConfig,
  type ProbeResp,
  type Status as KGStatus,
} from "../../mygo";
import { buildMCPAgentPrompt } from "./helpers";

interface MCPToolCatalogItem {
  name: string;
  tag: string;
  params: string;
  desc: string;
}

const MCP_TOOL_CATALOG: MCPToolCatalogItem[] = [
  {
    name: "search",
    tag: "混合检索",
    params: "query, modality?, mode?, year?, conv_id?, ego_only?, limit?",
    desc: "结合语义理解与关键词匹配，跨聊天对话、图片截图、文档、扫描件及音视频查找历史内容。",
  },
  {
    name: "read_chat",
    tag: "完整聊天",
    params: "conv_id?, conv_name?, msg_lid?, query?, sender?, year?, limit?",
    desc: "按会话 ID 或会话名称读取完整聊天原文、引用回复与附件清单，用于核对原始上下文。",
  },
  {
    name: "read_document",
    tag: "文档全文",
    params: "msg_lid?, conv_id?, file_name?, offset_chars?, max_chars?",
    desc: "调用内置文档解析引擎读取聊天附件（PDF / Word / Excel / PPT 等）的完整 Markdown 原文。",
  },
  {
    name: "topic_dossier",
    tag: "专题与专家",
    params: "query, year?, scope?, limit?",
    desc: "按项目名或业务主题一键汇编时间线、关联文档，并识别该领域的产出型与推进型核心专家。",
  },
  {
    name: "person_profile",
    tag: "协作画像",
    params: "uid?, name?, year?",
    desc: "按同事 UID 或姓名分析双向互动频次、私聊响应速度、共同参与的话题及互传文件。",
  },
  {
    name: "read_cypher",
    tag: "关联查询",
    params: "query, params?",
    desc: "按条件查询联系人、部门、群聊与文件之间的关联关系及统计结果（只读模式，保障数据安全）。",
  },
  {
    name: "get_schema",
    tag: "数据结构",
    params: "无参数",
    desc: "查看可查询的数据分类（联系人、部门、会话、对话段、附件与文档）及字段说明。",
  },
];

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
  const [copiedId, setCopiedId] = useState<string>("");
  const [showToken, setShowToken] = useState<boolean>(false);
  const [testingMCP, setTestingMCP] = useState<boolean>(false);
  const [mcpProbe, setMcpProbe] = useState<ProbeResp | null>(null);
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const agentPrompt = useMemo(
    () => buildMCPAgentPrompt(status?.mcpUrl || "", status?.mcpToken || ""),
    [status?.mcpUrl, status?.mcpToken],
  );

  const probedToolSet = useMemo(() => {
    const set = new Set<string>();
    for (const t of mcpProbe?.tools ?? []) {
      set.add(t.name);
    }
    return set;
  }, [mcpProbe]);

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
      const res = await KnowledgeService.testMCP();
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

  if (!cfgDraft) {
    return (
      <div className="max-w-4xl mx-auto px-6 py-16 flex items-center justify-center gap-2 text-[12.5px] text-[#6b7280]">
        <Loader2 className="w-4 h-4 animate-spin text-[#2683f5]" />
        <span>正在加载…</span>
      </div>
    );
  }

  const isGraphReady = status?.state === "ready";

  return (
    <div className="max-w-4xl mx-auto px-6 py-5 space-y-4">
      {!isGraphReady && (
        <div className="rounded-xl border border-[#e5e7eb] bg-white px-4 py-3 flex items-center justify-between gap-3 text-[12.5px]">
          <span className="text-[#4b5563]">
            需先完成模型配置并建立索引，外部 AI 助手才能检索你的本地数据。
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

      {/* Card 1: Connection, Security Intro & Client Snippets */}
      <div className="rounded-xl border border-[#e5e7eb] bg-white p-5 space-y-4">
        <div className="flex items-start justify-between gap-3">
          <div className="space-y-1.5">
            <div className="flex items-center gap-2 flex-wrap">
              <span className="text-[14.5px] font-semibold text-[#111827]">
                外部 AI 助手接入（MCP 服务）
              </span>
              <span className="px-2 py-0.5 rounded-full bg-[#ecfdf5] text-[#059669] text-[10.5px] font-medium inline-flex items-center gap-1">
                <ShieldCheck className="w-3 h-3" />
                本机只读网关
              </span>
            </div>
            <p className="text-[12px] text-[#6b7280] leading-relaxed">
              通过标准 HTTP MCP 协议将本地知识图谱挂载给 Claude Code、Cursor、Codex、Antigravity 或 MetaAgent，让外部 AI 在不接触原始密钥、不上传云端的前提下，直接查询你的历史工作记忆、项目文档与协作脉络。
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

        {/* 3 Compact Security Highlights */}
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5 text-[11.5px]">
          <div className="rounded-lg bg-[#f8fafc] border border-[#e5e7eb] px-3 py-2 flex items-start gap-2">
            <Lock className="w-3.5 h-3.5 text-[#2683f5] shrink-0 mt-0.5" />
            <div>
              <div className="font-medium text-[#111827]">仅限本机访问</div>
              <div className="text-[#6b7280]">仅绑定 127.0.0.1，拒绝局域网与网页跨域请求</div>
            </div>
          </div>
          <div className="rounded-lg bg-[#f8fafc] border border-[#e5e7eb] px-3 py-2 flex items-start gap-2">
            <Database className="w-3.5 h-3.5 text-[#059669] shrink-0 mt-0.5" />
            <div>
              <div className="font-medium text-[#111827]">引擎级只读保护</div>
              <div className="text-[#6b7280]">底层独立只读副本，外部 AI 无法修改或删除数据</div>
            </div>
          </div>
          <div className="rounded-lg bg-[#f8fafc] border border-[#e5e7eb] px-3 py-2 flex items-start gap-2">
            <BookOpen className="w-3.5 h-3.5 text-[#d97706] shrink-0 mt-0.5" />
            <div>
              <div className="font-medium text-[#111827]">路径脱敏与语义引导</div>
              <div className="text-[#6b7280]">握手自动注入查询指南，并剥离敏感本机临时链接</div>
            </div>
          </div>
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
              {cfgDraft.enableMcp ? "等待索引就绪后自动启动" : "服务未开启"}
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
                ? `连接正常（${mcpProbe.latencyMs} ms · ${(mcpProbe.tools ?? []).length} 个只读工具已就绪）`
                : `连接失败：${mcpProbe.error}`}
            </span>
          </div>
        )}

        {/* Unified Agent Setup Prompt */}
        <div className="rounded-lg border border-[#e5e7eb] bg-[#f9fafb] overflow-hidden">
          <div className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2 border-b border-[#e5e7eb] bg-white">
            <div className="flex items-center gap-1.5 text-[12px] font-medium text-[#111827]">
              <Sparkles className="w-3.5 h-3.5 text-[#2683f5]" />
              <span>Agent 一键接入提示词</span>
              <span className="text-[11.5px] font-normal text-[#6b7280]">
                （复制后发给任意 AI 助手即可自动完成配置）
              </span>
            </div>
            <button
              type="button"
              onClick={() => copyText("agent-prompt", agentPrompt)}
              className="px-2.5 py-1 rounded-md border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[11.5px] font-medium text-[#374151] inline-flex items-center gap-1 cursor-pointer"
            >
              {copiedId === "agent-prompt" ? (
                <Check className="w-3.5 h-3.5 text-[#059669]" />
              ) : (
                <Copy className="w-3.5 h-3.5" />
              )}
              {copiedId === "agent-prompt" ? "已复制" : "复制提示词"}
            </button>
          </div>
          <div className="p-3">
            <pre className="p-3 rounded-md bg-[#111827] text-[#e5e7eb] text-[11.5px] font-mono whitespace-pre-wrap break-all leading-relaxed select-all">
              {agentPrompt}
            </pre>
          </div>
        </div>
      </div>

      {/* Card 2: Complete 7 Read-Only Tools Reference */}
      <div className="rounded-xl border border-[#e5e7eb] bg-white p-5 space-y-3.5">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Wrench className="w-4 h-4 text-[#2683f5]" />
            <span className="text-[14px] font-semibold text-[#111827]">
              提供的只读工具列表（共 {MCP_TOOL_CATALOG.length} 个）
            </span>
          </div>
          <span className="text-[11.5px] text-[#6b7280]">
            外部 AI 会根据你的提问自动组合调用以下工具
          </span>
        </div>

        <div className="divide-y divide-[#f3f4f6] border border-[#e5e7eb] rounded-xl overflow-hidden">
          {MCP_TOOL_CATALOG.map((tool) => {
            const verified = probedToolSet.has(tool.name);
            return (
              <div
                key={tool.name}
                className="px-4 py-3 bg-white hover:bg-[#fafafa] transition-colors space-y-1"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2 flex-wrap">
                    <code className="font-mono text-[12.5px] font-semibold text-[#111827]">
                      {tool.name}
                    </code>
                    <span className="px-2 py-0.5 rounded bg-[#eff6ff] text-[#2563eb] text-[10.5px] font-medium">
                      {tool.tag}
                    </span>
                    {verified && (
                      <span className="px-1.5 py-0.5 rounded bg-[#ecfdf5] text-[#059669] text-[10px] font-medium inline-flex items-center gap-0.5">
                        <Check className="w-2.5 h-2.5" />
                        已就绪
                      </span>
                    )}
                  </div>
                  <span className="font-mono text-[11px] text-[#6b7280]">
                    参数：{tool.params}
                  </span>
                </div>
                <p className="text-[12px] text-[#4b5563] leading-relaxed">{tool.desc}</p>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
