import * as React from "react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion, useReducedMotion } from "motion/react";

const HEADING_SCAN_CHARS = 4_000;
const BODY_TAIL_CHARS = 1_200;
const FALLBACK_WIDTH_PX = 420;
const DWELL_MS = 1_500;
const REDUCED_MOTION_DWELL_MS = 1_200;

interface PackedSlot {
  slotKey: string;
  heading?: string;
  detail: string;
  overflows: boolean;
}

function cleanInlineMarkdown(text: string): string {
  return text
    .replace(/```(?:\w+)?\n?([\s\S]*?)```/g, "$1")
    .replace(/`([^`]+)`/g, "$1")
    .replace(/^#{1,6}\s+/gm, "")
    .replace(/\*\*([^*]+)\*\*/g, "$1")
    .replace(/\*([^*]+)\*/g, "$1")
    .replace(/__([^_]+)__/g, "$1")
    .replace(/_([^_]+)_/g, "$1")
    .replace(/!\[[^\]]*\]\([^)]+\)/g, "")
    .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
    .replace(/^>\s+/gm, "")
    .replace(/^---+$/gm, "")
    .replace(/^\*{1,2}(?=\S)/, "")
    .replace(/\*{1,2}$/, "")
    .replace(/^`(?=\S)/, "")
    .replace(/`$/, "")
    .replace(/\s+/g, " ")
    .trim();
}

function visualWeight(text: string): number {
  let weight = 0;
  for (const ch of text) {
    weight += /[\u3000-\u9fff\uf900-\ufaff\uff00-\uffef]/.test(ch) ? 1 : 0.56;
  }
  return weight;
}

const measureTextWidth = (() => {
  let ctx: CanvasRenderingContext2D | null | undefined;
  return (text: string, font: string): number => {
    if (!text) return 0;
    if (ctx === undefined) {
      try {
        ctx = typeof document === "undefined" ? null : document.createElement("canvas").getContext("2d");
      } catch {
        ctx = null;
      }
    }
    if (!ctx) return visualWeight(text) * 12;
    ctx.font = font;
    return ctx.measureText(text).width;
  };
})();

function joinPieces(left: string, right: string): string {
  if (!left) return right;
  if (!right) return left;
  return /[。！？；，、：]$/.test(left) ? `${left}${right}` : `${left} ${right}`;
}

function splitSentences(raw: string): string[] {
  const paragraphs = raw
    .split(/\n+/)
    .map((part) => cleanInlineMarkdown(part))
    .filter(Boolean);
  const sentences: string[] = [];
  for (const paragraph of paragraphs) {
    let start = 0;
    for (let i = 0; i < paragraph.length; i++) {
      const ch = paragraph[i]!;
      const next = paragraph[i + 1] ?? "";
      const isCjkEnd = ch === "。" || ch === "！" || ch === "？" || ch === "；";
      const isLatinEnd = (ch === "." || ch === "!" || ch === "?") && (next === "" || /\s/.test(next));
      if (!isCjkEnd && !isLatinEnd) continue;
      const piece = paragraph.slice(start, i + 1).trim();
      if (piece) sentences.push(piece);
      start = i + 1;
      while (start < paragraph.length && /\s/.test(paragraph[start]!)) start++;
      i = start - 1;
    }
    const tail = paragraph.slice(start).trim();
    if (tail) sentences.push(tail);
  }
  return sentences;
}

function splitClauses(sentence: string): string[] {
  const clauses: string[] = [];
  let start = 0;
  for (let i = 0; i < sentence.length; i++) {
    const ch = sentence[i]!;
    const next = sentence[i + 1] ?? "";
    const isBreak =
      ch === "。" ||
      ch === "！" ||
      ch === "？" ||
      ch === "；" ||
      ch === "，" ||
      ch === "、" ||
      ((ch === "." || ch === "!" || ch === "?" || ch === ";" || ch === ",") &&
        (next === "" || /\s/.test(next)));
    if (!isBreak) continue;
    const piece = sentence.slice(start, i + 1).trim();
    if (piece) clauses.push(piece);
    start = i + 1;
    while (start < sentence.length && /\s/.test(sentence[start]!)) start++;
    i = start - 1;
  }
  const rest = sentence.slice(start).trim();
  if (rest) clauses.push(rest);
  return clauses;
}

function trimOversizedClause(clause: string, availablePx: number, font: string): string {
  const tokens = clause.includes(" ")
    ? clause.split(/\s+/)
    : Array.from(clause.matchAll(/.{1,12}/g), (m) => m[0]);
  if (tokens.length <= 1) return clause;
  const separator = clause.includes(" ") ? " " : "";
  let idx = tokens.length - 1;
  let packed = tokens[idx]!;
  let width = measureTextWidth(packed, font);
  while (idx > 0 && width < availablePx * 0.92) {
    const candidate = `${tokens[idx - 1]!}${separator}${packed}`;
    const candidateWidth = measureTextWidth(candidate, font);
    if (candidateWidth > availablePx * 1.1 && width >= availablePx * 0.72) break;
    idx--;
    packed = candidate;
    width = candidateWidth;
  }
  return packed;
}

function sliceTailCleanly(text: string, maxChars: number): string {
  if (text.length <= maxChars) return text;
  const tail = text.slice(-maxChars);
  const newline = tail.indexOf("\n");
  if (newline >= 0 && newline < tail.length - 1) return tail.slice(newline + 1);
  const space = tail.indexOf(" ");
  if (space >= 0 && space < tail.length - 1) return tail.slice(space + 1);
  return tail;
}

function extractHeadingAndBody(raw: string): { heading?: string; body: string } {
  const windowText = sliceTailCleanly(raw, HEADING_SCAN_CHARS);
  const blocks = windowText
    .split(/\n+/)
    .map((line) => line.trim())
    .filter(Boolean);

  let lastHeadingIndex = -1;
  let heading: string | undefined;
  for (let i = 0; i < blocks.length; i++) {
    const block = blocks[i]!;
    const mdHeading = /^#{1,6}\s+(.+)$/.exec(block);
    if (mdHeading) {
      heading = cleanInlineMarkdown(mdHeading[1]!);
      lastHeadingIndex = i;
      continue;
    }
    const boldTitle = /^\*\*([^*\n]{2,60})\*\*[:：]?$/.exec(block);
    if (boldTitle) {
      heading = cleanInlineMarkdown(boldTitle[1]!);
      lastHeadingIndex = i;
    }
  }

  if (lastHeadingIndex === -1) {
    return { body: sliceTailCleanly(windowText, BODY_TAIL_CHARS) };
  }
  const after = blocks.slice(lastHeadingIndex + 1).join("\n");
  return { heading, body: sliceTailCleanly(after, BODY_TAIL_CHARS) };
}

function packLatestClauses(
  text: string,
  availablePx: number,
  font: string,
): { detail: string; anchorKey: string; overflows: boolean } {
  const sentences = splitSentences(text);
  if (sentences.length === 0) return { detail: "", anchorKey: "empty", overflows: false };
  const clauses = sentences.flatMap(splitClauses);
  if (clauses.length === 0) return { detail: "", anchorKey: "empty", overflows: false };

  let startIdx = clauses.length - 1;
  let joined = clauses[startIdx]!;
  let width = measureTextWidth(joined, font);
  if (width > availablePx * 1.25) {
    joined = trimOversizedClause(joined, availablePx, font);
    width = measureTextWidth(joined, font);
    return { detail: joined, anchorKey: joined.slice(0, 32), overflows: width > availablePx + 1 };
  }

  const targetPx = Math.max(120, availablePx * 0.92);
  while (startIdx > 0 && width < targetPx) {
    const candidate = joinPieces(clauses[startIdx - 1]!, joined);
    const candidateWidth = measureTextWidth(candidate, font);
    if (candidateWidth > availablePx * 1.15 && width >= availablePx * 0.72) break;
    startIdx--;
    joined = candidate;
    width = candidateWidth;
  }

  return {
    detail: joined,
    anchorKey: clauses[startIdx]!.slice(0, 32),
    overflows: width > availablePx + 1,
  };
}

function isInPlaceGrowth(current: PackedSlot, next: PackedSlot): boolean {
  if (current.slotKey === next.slotKey) return true;
  if (current.heading !== next.heading) return false;
  if (!current.detail) return Boolean(next.detail);
  return next.detail.startsWith(current.detail);
}

/**
 * Ported directly from MetaAgent `ReasoningPreview.tsx`:
 * renders a smooth single-line rolling preview of active model reasoning.
 */
export function ReasoningPreview({ text, active }: { text: string; active: boolean }) {
  const reduceMotion = useReducedMotion();
  const hasStreamed = useRef(active);
  if (active) hasStreamed.current = true;

  const viewportRef = useRef<HTMLSpanElement>(null);
  const [metrics, setMetrics] = useState<{ width: number; font: string }>({
    width: FALLBACK_WIDTH_PX,
    font: "400 12px sans-serif",
  });

  useLayoutEffect(() => {
    const element = viewportRef.current;
    if (!element) return;
    const update = () => {
      const style = getComputedStyle(element);
      const width = element.clientWidth > 0 ? element.clientWidth : FALLBACK_WIDTH_PX;
      const font = `${style.fontWeight || "400"} ${style.fontSize || "12px"} ${style.fontFamily || "sans-serif"}`;
      setMetrics((prev) => (prev.width === width && prev.font === font ? prev : { width, font }));
    };
    update();
    const observer = new ResizeObserver(update);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const targetSlot = useMemo<PackedSlot>(() => {
    if (!text.trim()) return { slotKey: "empty", detail: "", overflows: false };
    const { heading, body } = extractHeadingAndBody(text);
    if (heading) {
      const headingWidth = Math.min(metrics.width * 0.42, measureTextWidth(heading, metrics.font) + 22);
      const remainingPx = Math.max(100, metrics.width - headingWidth);
      const packed = packLatestClauses(body, remainingPx, metrics.font);
      return {
        slotKey: `${heading}::${packed.anchorKey}`,
        heading,
        detail: packed.detail,
        overflows: packed.overflows,
      };
    }
    const packed = packLatestClauses(body, metrics.width, metrics.font);
    return {
      slotKey: `prose::${packed.anchorKey}`,
      detail: packed.detail,
      overflows: packed.overflows,
    };
  }, [text, metrics]);

  const [displayed, setDisplayed] = useState<{
    slot: PackedSlot;
    renderKey: string;
    switchedAt: number;
    width: number;
  }>(() => ({
    slot: targetSlot,
    renderKey: targetSlot.slotKey,
    switchedAt: 0,
    width: metrics.width,
  }));

  useLayoutEffect(() => {
    const growingInPlace = isInPlaceGrowth(displayed.slot, targetSlot);
    const immediate =
      !active ||
      displayed.slot.slotKey === "empty" ||
      growingInPlace ||
      displayed.width !== metrics.width;
    if (!immediate) return;
    setDisplayed((prev) => {
      if (
        prev.slot.slotKey === targetSlot.slotKey &&
        prev.slot.heading === targetSlot.heading &&
        prev.slot.detail === targetSlot.detail &&
        prev.slot.overflows === targetSlot.overflows &&
        prev.width === metrics.width
      ) {
        return prev;
      }
      const preserveKey =
        prev.slot.slotKey !== "empty" &&
        (isInPlaceGrowth(prev.slot, targetSlot) || prev.width !== metrics.width);
      return {
        slot: targetSlot,
        renderKey: preserveKey ? prev.renderKey : targetSlot.slotKey,
        switchedAt: preserveKey ? prev.switchedAt : performance.now(),
        width: metrics.width,
      };
    });
  }, [active, displayed.slot, displayed.width, metrics.width, targetSlot]);

  useEffect(() => {
    if (
      !active ||
      displayed.slot.slotKey === "empty" ||
      isInPlaceGrowth(displayed.slot, targetSlot) ||
      displayed.width !== metrics.width
    ) {
      return;
    }
    const elapsed = performance.now() - displayed.switchedAt;
    const dwell = reduceMotion ? REDUCED_MOTION_DWELL_MS : DWELL_MS;
    const waitMs = Math.max(0, dwell - elapsed);
    const timer = window.setTimeout(() => {
      setDisplayed({
        slot: targetSlot,
        renderKey: targetSlot.slotKey,
        switchedAt: performance.now(),
        width: metrics.width,
      });
    }, waitMs);
    return () => window.clearTimeout(timer);
  }, [active, displayed.slot, displayed.switchedAt, displayed.width, metrics.width, reduceMotion, targetSlot]);

  const slot = displayed.slot;
  const animateTransitions = hasStreamed.current && !reduceMotion;
  const maskStyle: React.CSSProperties | undefined = slot.overflows
    ? {
        maskImage: "linear-gradient(to right, black calc(100% - 24px), transparent)",
        WebkitMaskImage: "linear-gradient(to right, black calc(100% - 24px), transparent)",
      }
    : undefined;

  return (
    <span ref={viewportRef} className="relative block h-full w-full overflow-hidden" style={maskStyle}>
      <AnimatePresence mode="popLayout" initial={false}>
        <motion.span
          key={displayed.renderKey}
          className="flex items-center whitespace-nowrap"
          initial={animateTransitions ? { opacity: 0, y: 6 } : false}
          animate={{ opacity: 1, y: 0 }}
          exit={animateTransitions ? { opacity: 0, y: -6 } : { opacity: 0 }}
          transition={{ duration: animateTransitions ? 0.18 : 0, ease: [0.23, 1, 0.32, 1] }}
        >
          {slot.heading && (
            <>
              <span className="max-w-[40%] shrink-0 truncate font-medium text-[#334155]">
                {slot.heading}
              </span>
              {slot.detail && (
                <span aria-hidden="true" className="mx-1.5 shrink-0 opacity-45">
                  ·
                </span>
              )}
            </>
          )}
          <span className="min-w-0 whitespace-nowrap">{slot.detail}</span>
        </motion.span>
      </AnimatePresence>
    </span>
  );
}
