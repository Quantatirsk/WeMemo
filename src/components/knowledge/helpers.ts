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

export function buildMCPAgentPrompt(mcpUrl: string, mcpToken = ""): string {
  const url = mcpUrl || "http://127.0.0.1:17475";
  const token = mcpToken || "<WEMEMO_MCP_TOKEN>";
  return [
    "请帮我配置并接入本地「企微拾光」只读知识图谱 MCP 服务：",
    "- 服务名称：wememo",
    "- 传输协议：Streamable HTTP (type: http)",
    `- 服务地址：${url}`,
    `- 请求头：Authorization: Bearer ${token}`,
    "",
    "请将其写入你当前环境的 MCP 配置文件并验证连接。",
  ].join("\n");
}
