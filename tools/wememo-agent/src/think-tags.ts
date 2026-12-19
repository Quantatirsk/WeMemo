const OPEN_THINK_TAGS = ["<think>", "<thinking>", "<thought>"] as const;
const CLOSE_THINK_TAGS: Record<(typeof OPEN_THINK_TAGS)[number], string> = {
  "<think>": "</think>",
  "<thinking>": "</thinking>",
  "<thought>": "</thought>",
};

function findTrailingTagPrefixLen(buf: string, tags: readonly string[]): number {
  const lower = buf.toLowerCase();
  let maxKeep = 0;
  for (const tag of tags) {
    const limit = Math.min(tag.length - 1, lower.length);
    for (let len = limit; len >= 1; len--) {
      if (lower.endsWith(tag.slice(0, len))) {
        if (len > maxKeep) maxKeep = len;
        break;
      }
    }
  }
  return maxKeep;
}

/**
 * Streaming parser that splits inline `<think>...</think>` (or `<thinking>` / `<thought>`)
 * emitted inside `text_delta` by OpenAI-compatible relays/models into separate thinking and text callbacks.
 */
export class ThinkTagSplitter {
  private buf = "";
  private activeCloseTag: string | null = null;
  private stripLeadingNewlines = false;

  constructor(
    private readonly onThinking: (delta: string) => void,
    private readonly onText: (delta: string) => void,
  ) {}

  push(chunk: string): void {
    if (!chunk) return;
    this.buf += chunk;
    this.drain(false);
  }

  flush(): void {
    this.drain(true);
  }

  private emitText(text: string): void {
    if (!text) return;
    if (this.stripLeadingNewlines) {
      text = text.replace(/^\s+/, "");
      if (!text) return;
      this.stripLeadingNewlines = false;
    }
    this.onText(text);
  }

  private drain(final: boolean): void {
    while (this.buf.length > 0) {
      if (this.activeCloseTag) {
        const lower = this.buf.toLowerCase();
        const closeIdx = lower.indexOf(this.activeCloseTag);
        if (closeIdx >= 0) {
          const inner = this.buf.slice(0, closeIdx);
          if (inner) this.onThinking(inner);
          this.buf = this.buf.slice(closeIdx + this.activeCloseTag.length);
          this.activeCloseTag = null;
          this.stripLeadingNewlines = true;
          continue;
        }
        if (final) {
          if (this.buf) this.onThinking(this.buf);
          this.buf = "";
          return;
        }
        const keep = findTrailingTagPrefixLen(this.buf, [this.activeCloseTag]);
        const safeLen = this.buf.length - keep;
        if (safeLen > 0) {
          this.onThinking(this.buf.slice(0, safeLen));
          this.buf = this.buf.slice(safeLen);
        }
        return;
      }

      const lower = this.buf.toLowerCase();
      let bestIdx = -1;
      let bestTag: (typeof OPEN_THINK_TAGS)[number] | null = null;
      for (const tag of OPEN_THINK_TAGS) {
        const idx = lower.indexOf(tag);
        if (idx >= 0 && (bestIdx === -1 || idx < bestIdx)) {
          bestIdx = idx;
          bestTag = tag;
        }
      }
      if (bestIdx >= 0 && bestTag) {
        const before = this.buf.slice(0, bestIdx);
        if (before) this.emitText(before);
        this.buf = this.buf.slice(bestIdx + bestTag.length);
        this.activeCloseTag = CLOSE_THINK_TAGS[bestTag];
        continue;
      }

      if (final) {
        this.emitText(this.buf);
        this.buf = "";
        return;
      }
      const keep = findTrailingTagPrefixLen(this.buf, OPEN_THINK_TAGS);
      const safeLen = this.buf.length - keep;
      if (safeLen > 0) {
        this.emitText(this.buf.slice(0, safeLen));
        this.buf = this.buf.slice(safeLen);
      }
      return;
    }
  }
}

export function stripInlineThinkTags(text: string): string {
  return text
    .replace(/<(think|thinking|thought)>[\s\S]*?<\/\1>\s*/gi, "")
    .replace(/<(think|thinking|thought)>[\s\S]*$/gi, "")
    .trim();
}
