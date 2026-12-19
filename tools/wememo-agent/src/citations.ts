import type { CitationItem } from "./types.ts";

function str(v: unknown): string {
  return typeof v === "string" ? v.trim() : typeof v === "number" ? String(v) : "";
}

function clip(text: string, maxLen = 140): string {
  const clean = text.replace(/\s+/g, " ").trim();
  if (clean.length <= maxLen) return clean;
  return `${clean.slice(0, maxLen - 1)}…`;
}

/**
 * Extracts traceable chat/document citations from WeMemo read-only MCP tool JSON payloads
 * and assigns stable 1-based citation numbers across a turn.
 */
export class CitationRegistry {
  private readonly byKey = new Map<string, CitationItem>();
  private readonly list: CitationItem[] = [];

  addFromToolResult(toolName: string, rawText: string): CitationItem[] {
    let parsed: unknown;
    try {
      parsed = JSON.parse(rawText);
    } catch {
      return [];
    }
    if (!parsed || typeof parsed !== "object") return [];
    const obj = parsed as Record<string, unknown>;
    const added: CitationItem[] = [];

    const register = (item: Omit<CitationItem, "index">) => {
      if (!item.convLid || !item.msgLid) return;
      const key = `${item.convLid}:${item.msgLid}`;
      const existing = this.byKey.get(key);
      if (existing) {
        if (!existing.fileName && item.fileName) existing.fileName = item.fileName;
        if (!existing.senderName && item.senderName) existing.senderName = item.senderName;
        if (!existing.convTitle && item.convTitle) existing.convTitle = item.convTitle;
        added.push(existing);
        return;
      }
      const next: CitationItem = { ...item, index: this.list.length + 1 };
      this.byKey.set(key, next);
      this.list.push(next);
      added.push(next);
    };

    // 1. Canonical citation envelope emitted by internal/mcpgateway across all tools.
    if (Array.isArray(obj.citations) && obj.citations.length > 0) {
      for (const raw of obj.citations) {
        if (!raw || typeof raw !== "object") continue;
        const c = raw as Record<string, unknown>;
        const fileName = str(c.file_name ?? c.fileName);
        register({
          kind: str(c.kind) === "document" || Boolean(fileName) ? "document" : "chat",
          convLid: str(c.conv_id ?? c.convLid),
          msgLid: str(c.msg_lid ?? c.msgLid),
          convTitle: str(c.conv_title ?? c.convTitle),
          senderName: str(c.sender_name ?? c.senderName),
          timeText: str(c.time ?? c.timeText),
          fileName: fileName || undefined,
          snippet: clip(str(c.snippet) || fileName),
        });
      }
      return added;
    }

    // 2. Legacy per-tool fallback for raw payloads without canonical `citations`.
    if (toolName === "search" && Array.isArray(obj.items)) {
      for (const raw of obj.items) {
        if (!raw || typeof raw !== "object") continue;
        const it = raw as Record<string, unknown>;
        const fileName = str(it.file_name);
        register({
          kind: fileName || str(it.modality) === "file" ? "document" : "chat",
          convLid: str(it.conv_id),
          msgLid: str(it.msg_lid),
          convTitle: str(it.conv_title),
          senderName: str(it.sender_name),
          timeText: str(it.time),
          fileName: fileName || undefined,
          snippet: clip(str(it.snippet) || fileName),
        });
      }
    } else if (toolName === "read_chat" && Array.isArray(obj.items)) {
      const convLid = str(obj.conv_id);
      const convTitle = str(obj.conv_title);
      for (const raw of obj.items) {
        if (!raw || typeof raw !== "object") continue;
        const it = raw as Record<string, unknown>;
        const fileName = str(it.file_name);
        const text = str(it.text);
        if (!text && !fileName) continue;
        register({
          kind: fileName ? "document" : "chat",
          convLid,
          msgLid: str(it.msg_lid),
          convTitle,
          senderName: str(it.sender_name),
          timeText: str(it.time),
          fileName: fileName || undefined,
          snippet: clip(text || fileName),
        });
      }
    } else if (toolName === "read_document") {
      register({
        kind: "document",
        convLid: str(obj.conv_id),
        msgLid: str(obj.msg_lid),
        convTitle: str(obj.conv_title),
        senderName: str(obj.sender_name),
        timeText: str(obj.time),
        fileName: str(obj.file_name) || undefined,
        snippet: clip(str(obj.content) || str(obj.file_name), 160),
      });
    } else if (toolName === "topic_dossier") {
      if (Array.isArray(obj.docs)) {
        for (const raw of obj.docs) {
          if (!raw || typeof raw !== "object") continue;
          const d = raw as Record<string, unknown>;
          register({
            kind: "document",
            convLid: str(d.convLid ?? d.conv_id),
            msgLid: str(d.msgLid ?? d.msg_lid),
            convTitle: str(d.convTitle ?? d.conv_title),
            senderName: str(d.senderName ?? d.sender_name),
            timeText: str(d.timeText ?? d.time),
            fileName: str(d.fileName ?? d.file_name) || undefined,
            snippet: clip(str(d.snippet) || str(d.fileName ?? d.file_name)),
          });
        }
      }
      if (Array.isArray(obj.timeline)) {
        for (const raw of obj.timeline) {
          if (!raw || typeof raw !== "object") continue;
          const t = raw as Record<string, unknown>;
          register({
            kind: "chat",
            convLid: str(t.convLid ?? t.conv_id),
            msgLid: str(t.msgLid ?? t.msg_lid),
            convTitle: str(t.convTitle ?? t.conv_title),
            timeText: str(t.timeText ?? t.time),
            snippet: clip(str(t.snippet)),
          });
        }
      }
    } else if (toolName === "person_profile") {
      if (Array.isArray(obj.exchangedFiles)) {
        for (const raw of obj.exchangedFiles) {
          if (!raw || typeof raw !== "object") continue;
          const f = raw as Record<string, unknown>;
          register({
            kind: "document",
            convLid: str(f.convLid ?? f.conv_id),
            msgLid: str(f.msgLid ?? f.msg_lid),
            convTitle: str(f.convTitle ?? f.conv_title),
            senderName: str(f.senderName ?? f.sender_name),
            timeText: str(f.timeText ?? f.time),
            fileName: str(f.fileName ?? f.file_name) || undefined,
            snippet: clip(str(f.fileName ?? f.file_name)),
          });
        }
      }
      if (Array.isArray(obj.workstreams)) {
        for (const raw of obj.workstreams) {
          if (!raw || typeof raw !== "object") continue;
          const w = raw as Record<string, unknown>;
          register({
            kind: "chat",
            convLid: str(w.sampleConvLid ?? w.conv_id),
            msgLid: str(w.sampleMsgLid ?? w.first_msg_lid ?? w.msg_lid),
            convTitle: str(w.topConvTitle ?? w.conv_title),
            timeText: str(w.timeSpan ?? w.time_range),
            snippet: clip(str(w.sampleSnippet) || str(w.snippet) || str(w.label)),
          });
        }
      }
    }

    return added;
  }

  /**
   * Resolves `[cite:convLid:msgLid]` markers outside fenced/inline code blocks into sequential
   * 1-based `[1]`, `[2]`, `[3]`... numbers in order of first appearance, leaving prose/code `[N]`
   * untouched so code snippets and numbered text are never corrupted.
   */
  finalizeResponse(markdown: string): { text: string; citations: CitationItem[] } {
    const ordered: CitationItem[] = [];
    const assignedByKey = new Map<string, number>();

    const assignSequential = (item: CitationItem): number => {
      const key = `${item.convLid}:${item.msgLid}`;
      const existingIdx = assignedByKey.get(key);
      if (existingIdx !== undefined) return existingIdx;
      const nextIdx = ordered.length + 1;
      assignedByKey.set(key, nextIdx);
      ordered.push({ ...item, index: nextIdx });
      return nextIdx;
    };

    const replaceSegment = (seg: string): string => {
      const parts = seg.split(/(`[^`\n]+`)/g);
      return parts
        .map((part, j) => {
          if (j % 2 === 1) return part;
          return part.replace(
            /\[cite:(\d+):(\d+)\]/g,
            (_full, convLid: string, msgLid: string) => {
              const key = `${convLid}:${msgLid}`;
              let item = this.byKey.get(key);
              if (!item) {
                item = {
                  index: this.list.length + 1,
                  kind: "chat",
                  convLid,
                  msgLid,
                  convTitle: "",
                  snippet: "",
                };
                this.byKey.set(key, item);
                this.list.push(item);
              }
              const seq = assignSequential(item);
              return `[${seq}]`;
            },
          );
        })
        .join("");
    };

    // Split on closed fenced code blocks first, then guard against an unclosed trailing fence.
    const fencedSegments = markdown.split(/(```[\s\S]*?```)/g);
    const normalized = fencedSegments
      .map((seg, i) => {
        if (i % 2 === 1) return seg;
        const unclosedIdx = seg.indexOf("```");
        if (unclosedIdx >= 0) {
          return replaceSegment(seg.slice(0, unclosedIdx)) + seg.slice(unclosedIdx);
        }
        return replaceSegment(seg);
      })
      .join("");

    return { text: normalized, citations: ordered };
  }

  all(): CitationItem[] {
    return [...this.list];
  }
}
