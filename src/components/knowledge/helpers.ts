export type ModalityFilter = "all" | "episode" | "image" | "audio" | "video" | "file";
export type SearchMode = "hybrid" | "vector" | "fulltext";

export const MODALITY_OPTIONS: { key: ModalityFilter; label: string }[] = [
  { key: "all", label: "全部" },
  { key: "episode", label: "对话段" },
  { key: "image", label: "图片" },
  { key: "audio", label: "语音" },
  { key: "video", label: "视频" },
  { key: "file", label: "文件" },
];

export function modalityLabel(mod: string): string {
  switch (mod) {
    case "image":
      return "图片";
    case "audio":
      return "语音";
    case "video":
      return "视频";
    case "file":
      return "文件";
    case "mixed":
      return "图文对话";
    default:
      return "对话段";
  }
}

export type MCPClientKind = "metaagent" | "claude" | "cursor" | "codex";

export interface MCPClientSnippet {
  id: MCPClientKind;
  name: string;
  hint: string;
  code: string;
}

export function buildMCPClientSnippets(mcpUrl: string, mcpToken = ""): MCPClientSnippet[] {
  const url = mcpUrl || "http://127.0.0.1:17475";
  const token = mcpToken || "<WEMEMO_MCP_TOKEN>";
  const authHeader = `Bearer ${token}`;
  return [
    {
      id: "metaagent",
      name: "MetaAgent / 通用",
      hint: "在 MetaAgent 或任意支持 Streamable HTTP 的 Agent MCP 配置中粘贴（含本地 256-bit Bearer 鉴权）：",
      code: JSON.stringify(
        {
          mcpServers: {
            wememo: {
              type: "http",
              url,
              headers: {
                Authorization: authHeader,
              },
              description: "企微拾光本地只读知识图谱 (RelateDB v1.7.0)",
            },
          },
        },
        null,
        2,
      ),
    },
    {
      id: "claude",
      name: "Claude Code",
      hint: "在终端执行一条命令即可将本地企微知识图谱挂载为只读记忆：",
      code: `claude mcp add --transport http --header "Authorization: ${authHeader}" wememo ${url}`,
    },
    {
      id: "cursor",
      name: "Cursor / Windsurf",
      hint: "写入 ~/.cursor/mcp.json 或项目 .cursor/mcp.json：",
      code: JSON.stringify(
        {
          mcpServers: {
            "wememo-kg": {
              url,
              headers: {
                Authorization: authHeader,
              },
            },
          },
        },
        null,
        2,
      ),
    },
    {
      id: "codex",
      name: "Codex / Antigravity",
      hint: "在 ~/.codex/config.toml 或 MCP 配置中添加 Streamable HTTP 端点：",
      code: `[mcp_servers.wememo]\nurl = "${url}"\nhttp_headers = { Authorization = "${authHeader}" }\n`,
    },
  ];
}
