import {
  Database,
  FileText,
  FolderSearch,
  MessageSquareText,
  Search,
  Users,
  Wrench,
  type LucideIcon,
} from "lucide-react";

import type { ToolActivity } from "../../mygo";

export interface MetaToolDisplay {
  /** Short MetaAgent-style verb/tool name (e.g. "核对原话", "检索记录", "阅读文档") */
  title: string;
  /** Subtle white pill badge shown right next to title (e.g. query, filename, conv name) */
  summaryBadge?: string;
  /** Secondary muted detail separated by " · " */
  detail?: string;
  /** Lucide icon matching MetaAgent's ToolIcon palette */
  Icon: LucideIcon;
  iconColor: string;
  /** Category for MetaAgent collapsed rollup ("search" | "read" | "analyze") */
  category: "search" | "read" | "analyze";
}

function str(v: unknown): string {
  return typeof v === "string" ? v.trim() : typeof v === "number" ? String(v) : "";
}

function clip(text: string, maxLen = 32): string {
  const clean = text.replace(/\s+/g, " ").trim();
  if (clean.length <= maxLen) return clean;
  return `${clean.slice(0, maxLen - 1)}…`;
}

function parseJsonSafe(raw?: string): Record<string, unknown> | null {
  if (!raw) return null;
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === "object" ? (parsed as Record<string, unknown>) : null;
  } catch {
    return null;
  }
}

export function formatToolDuration(ms?: number): string {
  if (!ms || ms < 1000) return "";
  const seconds = ms / 1000;
  if (seconds < 60) return `${seconds.toFixed(1)}s`;
  const mins = Math.floor(seconds / 60);
  const rem = Math.round(seconds % 60);
  return `${mins}:${rem.toString().padStart(2, "0")}`;
}

/**
 * Maps WeMemo read-only MCP tool invocations into MetaAgent's clean
 * `[Icon] [Title] [SubtleBadge] · [Detail]` presentation.
 */
export function describeToolActivity(activity: ToolActivity): MetaToolDisplay {
  const input = activity.input ?? {};
  const parsedOut = parseJsonSafe(activity.output);

  switch (activity.toolName) {
    case "search": {
      const q = str(input.query);
      const count = typeof parsedOut?.count === "number" ? parsedOut.count : undefined;
      const year = str(input.year);
      return {
        title: "检索历史记录",
        summaryBadge: q ? clip(q, 24) : undefined,
        detail: [year ? `${year}年` : "", count !== undefined ? `命中 ${count} 条` : ""]
          .filter(Boolean)
          .join(" · "),
        Icon: Search,
        iconColor: "text-[#059669]",
        category: "search",
      };
    }

    case "read_chat": {
      const convTitle = str(parsedOut?.conv_title) || str(input.conv_name);
      const q = str(input.query);
      const itemCount = Array.isArray(parsedOut?.items) ? parsedOut.items.length : undefined;
      return {
        title: "核对聊天原话",
        summaryBadge: convTitle ? clip(convTitle, 22) : q ? clip(q, 22) : undefined,
        detail: [
          str(input.sender) ? `筛选 ${str(input.sender)}` : "",
          itemCount !== undefined ? `读取 ${itemCount} 条消息` : "",
        ]
          .filter(Boolean)
          .join(" · "),
        Icon: MessageSquareText,
        iconColor: "text-[#2683F5]",
        category: "read",
      };
    }

    case "read_document": {
      const fileName = str(parsedOut?.file_name) || str(input.file_name);
      const pages =
        typeof parsedOut?.page_count === "number" && parsedOut.page_count > 0
          ? `${parsedOut.page_count} 页`
          : "";
      const chars =
        typeof parsedOut?.returned_chars === "number" && parsedOut.returned_chars > 0
          ? `已读 ${parsedOut.returned_chars} 字`
          : "";
      return {
        title: "阅读文档全文",
        summaryBadge: fileName ? clip(fileName, 26) : undefined,
        detail: [pages, chars].filter(Boolean).join(" · "),
        Icon: FileText,
        iconColor: "text-[#64748B]",
        category: "read",
      };
    }

    case "topic_dossier": {
      const q = str(input.query);
      const epCount = typeof parsedOut?.episodeCount === "number" ? parsedOut.episodeCount : undefined;
      return {
        title: "汇编专题与专家",
        summaryBadge: q ? clip(q, 24) : undefined,
        detail: [str(input.year) ? `${str(input.year)}年` : "", epCount !== undefined ? `${epCount} 段讨论` : ""]
          .filter(Boolean)
          .join(" · "),
        Icon: FolderSearch,
        iconColor: "text-[#2683F5]",
        category: "analyze",
      };
    }

    case "person_profile": {
      const name = str(parsedOut?.name) || str(input.name);
      const shared = typeof parsedOut?.sharedEpisodes === "number" ? parsedOut.sharedEpisodes : undefined;
      return {
        title: "查阅协作档案",
        summaryBadge: name || undefined,
        detail: [str(input.year) ? `${str(input.year)}年` : "", shared !== undefined ? `${shared} 段共同讨论` : ""]
          .filter(Boolean)
          .join(" · "),
        Icon: Users,
        iconColor: "text-[#2683F5]",
        category: "analyze",
      };
    }

    case "read_cypher":
    case "get_schema":
      return {
        title: activity.toolName === "get_schema" ? "查看数据结构" : "执行关联查询",
        Icon: Database,
        iconColor: "text-[#2683F5]",
        category: "analyze",
      };

    default:
      return {
        title: "检索本地记录",
        Icon: Wrench,
        iconColor: "text-[#64748B]",
        category: "read",
      };
  }
}

export function formatToolRollup(activities: readonly ToolActivity[]): string {
  let reads = 0;
  let searches = 0;
  let analyzes = 0;
  for (const a of activities) {
    const cat = describeToolActivity(a).category;
    if (cat === "read") reads += 1;
    else if (cat === "search") searches += 1;
    else analyzes += 1;
  }
  const parts: string[] = [];
  if (searches > 0) parts.push(`检索 ${searches} 次`);
  if (reads > 0) parts.push(`阅读 ${reads} 次`);
  if (analyzes > 0) parts.push(`分析 ${analyzes} 次`);
  return parts.join(" · ") || `已完成 ${activities.length} 步`;
}

export function formatToolPreviewBody(activity: ToolActivity): string {
  const raw = activity.output ?? "";
  if (!raw) return "";
  try {
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    if (activity.toolName === "read_document" && typeof parsed.content === "string") {
      const header = [
        parsed.file_name ? `文件：${String(parsed.file_name)}` : "",
        parsed.conv_title ? `来源：${String(parsed.conv_title)}` : "",
        typeof parsed.total_chars === "number" ? `全文共 ${parsed.total_chars} 字` : "",
      ]
        .filter(Boolean)
        .join(" · ");
      return (header ? `${header}\n\n` : "") + parsed.content;
    }
    if (activity.toolName === "read_chat" && Array.isArray(parsed.items)) {
      return (parsed.items as Array<Record<string, unknown>>)
        .map((m) => `[${str(m.time)}] ${str(m.sender_name)}: ${str(m.text)}`)
        .join("\n");
    }
    if (activity.toolName === "search" && Array.isArray(parsed.items)) {
      return (parsed.items as Array<Record<string, unknown>>)
        .map(
          (m, idx) =>
            `${idx + 1}. [${str(m.conv_title)}] ${str(m.sender_name) ? `${str(m.sender_name)} · ` : ""}${str(m.time)}\n   ${str(m.snippet) || str(m.file_name)}`,
        )
        .join("\n\n");
    }
    return JSON.stringify(parsed, null, 2);
  } catch {
    return raw;
  }
}
