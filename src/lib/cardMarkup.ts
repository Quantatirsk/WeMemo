export type CardTone = "normal" | "highlight" | "gray" | "blue" | "red" | "green";

export interface CardRun {
  text: string;
  tone: CardTone;
  bold?: boolean;
  href?: string;
  color?: string;
}

export interface CardLine {
  runs: CardRun[];
}

const CARD_HTML_TAG_RE = /<\/?(?:div|p|span|br|b|strong|i|em|font|a|u)\b[^>]*>/i;
const SAFE_COLOR_RE = /^(?:#[0-9a-fA-F]{3,8}|rgb\(\s*\d{1,3}\s*,\s*\d{1,3}\s*,\s*\d{1,3}\s*\))$/;
const BLOCK_TAGS = new Set(["DIV", "P", "LI", "H1", "H2", "H3", "H4", "H5", "H6", "BLOCKQUOTE", "TR"]);

export function hasCardHtmlMarkup(text: string): boolean {
  return CARD_HTML_TAG_RE.test(text);
}

function resolveTone(el: Element, inherited: CardTone): CardTone {
  const cls = el.classList;
  if (cls.contains("highlight") || cls.contains("orange") || cls.contains("warn")) return "highlight";
  if (cls.contains("gray") || cls.contains("grey") || cls.contains("muted")) return "gray";
  if (cls.contains("normal")) return "normal";
  if (cls.contains("blue") || cls.contains("info")) return "blue";
  if (cls.contains("red") || cls.contains("danger") || cls.contains("error")) return "red";
  if (cls.contains("green") || cls.contains("success")) return "green";
  return inherited;
}

function resolveColor(el: Element, inherited?: string): string | undefined {
  const fontColor = el.tagName === "FONT" ? el.getAttribute("color")?.trim() : undefined;
  if (fontColor && SAFE_COLOR_RE.test(fontColor)) return fontColor;
  const styleAttr = el.getAttribute("style");
  if (styleAttr) {
    const m = styleAttr.match(/(?:^|;)\s*color\s*:\s*([^;]+)/i);
    if (m) {
      const c = m[1].trim();
      if (SAFE_COLOR_RE.test(c)) return c;
    }
  }
  return inherited;
}

function resolveHref(el: Element, inherited?: string): string | undefined {
  if (el.tagName === "A") {
    const raw = (el.getAttribute("href") || "").trim();
    if (/^https?:\/\//i.test(raw)) return raw;
  }
  return inherited;
}

/**
 * Safely parses WeCom / 行云 textcard HTML markup (e.g. <div class="highlight">, <div class="gray">,
 * <div class="normal">, <br>, <span>, <font>, <a>) into structured lines of styled runs without
 * using dangerouslySetInnerHTML.
 */
export function parseCardMarkup(raw: string): CardLine[] {
  if (!raw.trim()) return [];

  if (!hasCardHtmlMarkup(raw)) {
    return raw
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean)
      .map((text) => ({ runs: [{ text, tone: "normal" }] }));
  }

  const doc = new DOMParser().parseFromString(raw, "text/html");
  const lines: CardLine[] = [];
  let currentRuns: CardRun[] = [];

  const flushLine = () => {
    if (currentRuns.length === 0) return;
    const joined = currentRuns.map((r) => r.text).join("").trim();
    if (joined) {
      lines.push({ runs: currentRuns });
    }
    currentRuns = [];
  };

  interface StyleCtx {
    tone: CardTone;
    bold: boolean;
    href?: string;
    color?: string;
  }

  const walk = (node: Node, ctx: StyleCtx) => {
    if (node.nodeType === Node.TEXT_NODE) {
      const rawText = (node.textContent || "").replace(/\u00a0/g, " ");
      if (!rawText) return;
      const parts = rawText.split(/\r?\n/);
      parts.forEach((part, idx) => {
        if (idx > 0) flushLine();
        // Skip pure whitespace between block elements when line hasn't started
        const clean = currentRuns.length === 0 ? part.replace(/^\s+/, "") : part;
        if (clean) {
          currentRuns.push({
            text: clean,
            tone: ctx.tone,
            bold: ctx.bold || undefined,
            href: ctx.href,
            color: ctx.color,
          });
        }
      });
      return;
    }

    if (node.nodeType !== Node.ELEMENT_NODE) return;
    const el = node as Element;
    const tag = el.tagName;

    if (tag === "SCRIPT" || tag === "STYLE") return;
    if (tag === "BR") {
      flushLine();
      return;
    }

    const isBlock = BLOCK_TAGS.has(tag);
    if (isBlock) flushLine();

    const nextCtx: StyleCtx = {
      tone: resolveTone(el, ctx.tone),
      bold: ctx.bold || tag === "B" || tag === "STRONG",
      href: resolveHref(el, ctx.href),
      color: resolveColor(el, ctx.color),
    };

    for (const child of Array.from(el.childNodes)) {
      walk(child, nextCtx);
    }

    if (isBlock) flushLine();
  };

  for (const child of Array.from(doc.body.childNodes)) {
    walk(child, { tone: "normal", bold: false });
  }
  flushLine();

  return lines;
}

export function cardToneClass(tone: CardTone): string {
  switch (tone) {
    case "highlight":
      return "text-[#eb7615]";
    case "gray":
      return "text-[#737a86]";
    case "blue":
      return "text-[#2683f5]";
    case "red":
      return "text-[#dc2626]";
    case "green":
      return "text-[#16a34a]";
    default:
      return "text-[#374151]";
  }
}
