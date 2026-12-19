import * as React from "react";
import { createPortal } from "react-dom";
import { ArrowUpRight, Check, Copy, FileText, MessageSquare } from "lucide-react";
import remarkGfm from "remark-gfm";
import { defaultRehypePlugins, Streamdown, type Components, type PluginConfig } from "streamdown";
import { createCjkPlugin } from "@streamdown/cjk";

import type { Citation } from "../../mygo";
import { rehypeStreamingCharacters } from "./rehypeStreamingCharacters";
import {
  StreamingListItem,
  StreamingMarkdownBlock,
  StreamingSpan,
  StreamingTextProvider,
} from "./StreamingText";
import "./agent.css";

const CJK_PLUGINS: PluginConfig = {
  cjk: createCjkPlugin({ singleTilde: false }),
};

const REMARK_PLUGINS = [remarkGfm];
// Explicitly use sanitize WITHOUT Streamdown's default rehype-harden so internal citation links never render as "[blocked]".
const BASE_REHYPE_PLUGINS = [defaultRehypePlugins.sanitize];
const STREAMING_REHYPE_PLUGINS = [defaultRehypePlugins.sanitize, rehypeStreamingCharacters];
const LINK_SAFETY_DISABLED = { enabled: false } as const;

const CITE_HASH_IDX_PREFIX = "#wememo-cite-idx-";
const CITE_HASH_ID_PREFIX = "#wememo-cite-id-";

/**
 * Rewrites inline `[cite:convLid:msgLid]` and `[N]` citation references outside fenced/inline code
 * into safe relative hash links (`#wememo-cite-...`) that render as interactive jumpable citation
 * pills with sequential numbering even during live streaming.
 */
function preprocessCitations(
  markdown: string,
  citations: readonly Citation[],
  isStreaming: boolean,
): string {
  if (!markdown) return "";
  const byIdx = new Map<number, Citation>();
  for (const c of citations) {
    byIdx.set(c.index, c);
  }

  // Avoid flashing partial `[cite:1001:...` fragments while the model is still typing a citation marker.
  const source = isStreaming
    ? markdown.replace(/\[(?:c(?:i(?:t(?:e(?::[^\]]*)?)?)?)?)$/, "")
    : markdown;

  // Assign sequential 1..N display numbers during streaming for [cite:conv:msg] markers.
  const streamOrder = new Map<string, number>();

  const replaceInline = (seg: string): string => {
    const parts = seg.split(/(`[^`\n]+`)/g);
    return parts
      .map((part, j) => {
        if (j % 2 === 1) return part;
        let out = part.replace(
          /\[cite:(\d+):(\d+)\]/g,
          (_m, convLid: string, msgLid: string) => {
            const key = `${convLid}:${msgLid}`;
            let num = streamOrder.get(key);
            if (num === undefined) {
              num = streamOrder.size + 1;
              streamOrder.set(key, num);
            }
            return `[${num}](${CITE_HASH_ID_PREFIX}${convLid}-${msgLid})`;
          },
        );
        if (byIdx.size > 0) {
          out = out.replace(/(?<!\!)\[(\d{1,3})\](?!\()/g, (match, numStr: string) => {
            const idx = Number(numStr);
            const found = byIdx.get(idx);
            if (!found) return match;
            return `[${idx}](${CITE_HASH_IDX_PREFIX}${idx})`;
          });
        }
        return out;
      })
      .join("");
  };

  const segments = source.split(/(```[\s\S]*?```)/g);
  return segments
    .map((seg, i) => {
      if (i % 2 === 1) return seg;
      // Preserve an unclosed trailing code fence while streaming so `[1]` inside code is never rewritten.
      const unclosedIdx = seg.indexOf("```");
      if (unclosedIdx >= 0) {
        return replaceInline(seg.slice(0, unclosedIdx)) + seg.slice(unclosedIdx);
      }
      return replaceInline(seg);
    })
    .join("");
}

function CitationPill({
  cite,
  label,
  onClick,
}: {
  cite: Citation | undefined;
  label: React.ReactNode;
  onClick: () => void;
}) {
  const [anchor, setAnchor] = React.useState<{ x: number; y: number } | null>(null);
  const btnRef = React.useRef<HTMLButtonElement>(null);

  const showPreview = () => {
    if (!cite || !btnRef.current) return;
    const rect = btnRef.current.getBoundingClientRect();
    const x = Math.min(Math.max(rect.left + rect.width / 2, 150), window.innerWidth - 150);
    const y = rect.top;
    setAnchor({ x, y });
  };

  const isDoc = Boolean(cite?.kind === "document" || cite?.fileName);

  return (
    <>
      <button
        ref={btnRef}
        type="button"
        onMouseEnter={showPreview}
        onMouseLeave={() => setAnchor(null)}
        onFocus={showPreview}
        onBlur={() => setAnchor(null)}
        onClick={(e) => {
          e.preventDefault();
          e.stopPropagation();
          setAnchor(null);
          onClick();
        }}
        className="mx-0.5 inline-flex h-[17px] min-w-[17px] -translate-y-[1px] items-center justify-center rounded-full border border-[#BFDBFE] bg-[#EFF6FF] px-1 align-middle text-[10px] font-semibold leading-none text-[#2563EB] hover:border-[#2563EB] hover:bg-[#2563EB] hover:text-white cursor-pointer transition-colors tabular-nums"
      >
        {label}
      </button>

      {anchor &&
        cite &&
        typeof document !== "undefined" &&
        createPortal(
          <div
            style={{
              position: "fixed",
              left: anchor.x,
              top: anchor.y - 8,
              transform: "translate(-50%, -100%)",
            }}
            className="pointer-events-none z-[120] w-[276px] rounded-xl border border-[#DCE3ED] bg-white/98 p-2.5 shadow-[0_12px_28px_rgba(15,23,42,0.16)] backdrop-blur-sm"
          >
            <div className="flex items-center justify-between gap-1.5 text-[11.5px] font-semibold text-[#0F172A]">
              <span className="inline-flex min-w-0 items-center gap-1.5 truncate">
                {isDoc ? (
                  <FileText className="size-3.5 shrink-0 text-[#D97706]" />
                ) : (
                  <MessageSquare className="size-3.5 shrink-0 text-[#2683F5]" />
                )}
                <span className="truncate">{cite.fileName || cite.convTitle || "聊天原文"}</span>
              </span>
              <span className="inline-flex shrink-0 items-center gap-0.5 text-[10.5px] font-medium text-[#2563EB]">
                定位
                <ArrowUpRight className="size-3" />
              </span>
            </div>
            {(cite.senderName || cite.timeText || (cite.fileName && cite.convTitle)) && (
              <div className="mt-1 truncate text-[10.5px] text-[#94A3B8]">
                {[cite.fileName ? cite.convTitle : "", cite.senderName, cite.timeText]
                  .filter(Boolean)
                  .join(" · ")}
              </div>
            )}
            {cite.snippet && (
              <div className="mt-1 line-clamp-3 text-[11.5px] leading-[1.5] text-[#475569]">
                {cite.snippet}
              </div>
            )}
          </div>,
          document.body,
        )}
    </>
  );
}

function CodeBlock({ language, code }: { language?: string; code: string }) {
  const [copied, setCopied] = React.useState(false);
  const handleCopy = () => {
    void navigator.clipboard.writeText(code).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    });
  };
  return (
    <div className="my-2 overflow-hidden rounded-lg border border-[#16283D]/[0.08] bg-[#F8FAFC]">
      <div className="flex items-center justify-between border-b border-[#16283D]/[0.06] bg-[#16283D]/[0.03] px-2.5 py-1 text-[11px] text-[#16283D]/55">
        <span className="font-mono">{language || "code"}</span>
        <button
          type="button"
          onClick={handleCopy}
          className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[#16283D]/65 hover:bg-white hover:text-[#16283D] cursor-pointer transition-colors"
        >
          {copied ? (
            <>
              <Check className="w-3 h-3 text-[#059669]" />
              <span className="text-[#059669]">已复制</span>
            </>
          ) : (
            <>
              <Copy className="w-3 h-3" />
              <span>复制</span>
            </>
          )}
        </button>
      </div>
      <pre className="overflow-x-auto px-3 py-2 text-[12px] leading-[1.52] font-mono text-[#16283D] m-0">
        <code>{code}</code>
      </pre>
    </div>
  );
}

export interface AssistantMarkdownProps {
  children: string;
  citations?: readonly Citation[];
  isStreaming?: boolean;
  settleInitial?: boolean;
  compact?: boolean;
  className?: string;
  onCitationClick?: (citation: Citation) => void;
}

export const AssistantMarkdown = React.memo(function AssistantMarkdown({
  children,
  citations = [],
  isStreaming = false,
  settleInitial = false,
  compact = false,
  className = "",
  onCitationClick,
}: AssistantMarkdownProps) {
  const hasStreamed = React.useRef(isStreaming);
  if (isStreaming) hasStreamed.current = true;

  const processed = React.useMemo(
    () => preprocessCitations(children, citations, isStreaming),
    [children, citations, isStreaming],
  );

  const citationsRef = React.useRef(citations);
  citationsRef.current = citations;
  const onCitationClickRef = React.useRef(onCitationClick);
  onCitationClickRef.current = onCitationClick;

  const components = React.useMemo<Partial<Components>>(
    () => ({
      span: StreamingSpan,
      p: ({ children: pChildren }) => (
        <p className="my-1.5 leading-[1.6] text-left text-pretty">{pChildren}</p>
      ),
      h1: ({ children: hChildren }) => (
        <h1 className="font-sans text-[1.18em] font-bold mt-3.5 mb-1.5 leading-snug text-[#0F172A]">
          {hChildren}
        </h1>
      ),
      h2: ({ children: hChildren }) => (
        <h2 className="font-sans text-[1.12em] font-semibold mt-3 mb-1.5 leading-snug text-[#0F172A]">
          {hChildren}
        </h2>
      ),
      h3: ({ children: hChildren }) => (
        <h3 className="font-sans text-[1.04em] font-semibold mt-2.5 mb-1 leading-snug text-[#16283D]">
          {hChildren}
        </h3>
      ),
      h4: ({ children: hChildren }) => (
        <h4 className="font-sans text-[1em] font-semibold mt-2 mb-0.5 leading-snug text-[#16283D]">
          {hChildren}
        </h4>
      ),
      h5: ({ children: hChildren }) => (
        <h5 className="font-sans text-[0.95em] font-semibold mt-2 mb-0.5 text-[#16283D]">
          {hChildren}
        </h5>
      ),
      h6: ({ children: hChildren }) => (
        <h6 className="font-sans text-[0.92em] font-semibold mt-2 mb-0.5 text-[#16283D]/65">
          {hChildren}
        </h6>
      ),
      ul: ({ children: ulChildren, className: ulCls }) => (
        <ul
          className={`my-1.5 space-y-0.5 marker:text-[#16283D]/45 ${
            ulCls?.includes("contains-task-list")
              ? "list-none ps-0"
              : "ps-[18px] pe-1 list-disc"
          }`}
        >
          {ulChildren}
        </ul>
      ),
      ol: ({ children: olChildren, start }) => (
        <ol
          start={start}
          className="my-1.5 pl-5 list-decimal space-y-1 marker:text-[#16283D]/45"
        >
          {olChildren}
        </ol>
      ),
      li: ({ children: liChildren, className: liCls, ...rest }) => (
        <StreamingListItem
          {...rest}
          className={`py-0 my-0 leading-[1.6] text-left text-pretty ${
            liCls?.includes("task-list-item") ? "list-none" : ""
          }`}
        >
          {liChildren}
        </StreamingListItem>
      ),
      input: ({ type, checked }) =>
        type === "checkbox" ? (
          <input
            type="checkbox"
            checked={Boolean(checked)}
            readOnly
            className="mr-1.5 align-middle rounded border-[#16283D]/30"
          />
        ) : (
          <input type={type} />
        ),
      blockquote: ({ children: bqChildren }) => (
        <blockquote className="my-2 border-l-2 border-[#16283D]/25 pl-3 text-[#16283D]/65 italic">
          {bqChildren}
        </blockquote>
      ),
      hr: () => <hr className="my-3 border-0 border-t border-[#16283D]/[0.08]" />,
      strong: ({ children: sChildren }) => (
        <strong className="font-semibold text-[#0F172A]">{sChildren}</strong>
      ),
      em: ({ children: eChildren }) => <em className="italic">{eChildren}</em>,
      del: ({ children: dChildren }) => (
        <del className="line-through text-[#16283D]/50">{dChildren}</del>
      ),
      pre: ({ children: preChildren }) => <>{preChildren}</>,
      img: ({ alt }) => (
        // Never auto-fetch external remote images from untrusted chat/document markdown (preserves offline privacy).
        <span className="inline-flex items-center rounded bg-[#F1F5F9] px-1.5 py-0.5 text-[11.5px] text-[#64748B]">
          [图片{alt ? `：${alt}` : ""}]
        </span>
      ),
      code: ({ className: codeCls, children: codeChildren, node: _node, ...rest }) => {
        const match = /language-([\w-]+)/.exec(codeCls || "");
        const raw = String(codeChildren ?? "");
        const isBlock = Boolean(match) || raw.includes("\n");
        if (!isBlock) {
          return (
            <code
              {...rest}
              className="rounded bg-[#16283D]/[0.055] px-1.5 py-0.5 font-mono text-[0.875em] text-[#16283D]"
            >
              {codeChildren}
            </code>
          );
        }
        return <CodeBlock language={match?.[1]} code={raw.replace(/\n$/, "")} />;
      },
      table: ({ children: tblChildren, node: _node, ...rest }) => (
        <div className="ma-table-frame my-2 overflow-x-auto rounded-lg thin-scroll">
          <table {...rest} className="ma-chat-table ma-prose-table w-max min-w-full border-collapse">
            {tblChildren}
          </table>
        </div>
      ),
      thead: ({ children: thdChildren }) => <thead>{thdChildren}</thead>,
      tr: ({ children: trChildren }) => (
        <tr className="border-b border-[#16283D]/[0.05] last:border-0">
          {trChildren}
        </tr>
      ),
      th: ({ children: thChildren, style }) => (
        <th
          style={style}
          className="py-1.5 px-2.5 text-left text-[0.9em] font-semibold text-[#16283D]"
        >
          <span className="ma-chat-table-text">{thChildren}</span>
        </th>
      ),
      td: ({ children: tdChildren, style }) => (
        <td style={style} className="py-1.5 px-2.5 text-left text-[#16283D]/90">
          <span className="ma-chat-table-text">{tdChildren}</span>
        </td>
      ),
      a: ({ href, children: linkChildren }) => {
        const rawHref = href ?? "";
        if (rawHref.startsWith(CITE_HASH_IDX_PREFIX) || rawHref.startsWith(CITE_HASH_ID_PREFIX)) {
          let cite: Citation | undefined;
          if (rawHref.startsWith(CITE_HASH_IDX_PREFIX)) {
            const idx = Number(rawHref.slice(CITE_HASH_IDX_PREFIX.length));
            cite = citationsRef.current.find((c) => c.index === idx);
          } else if (rawHref.startsWith(CITE_HASH_ID_PREFIX)) {
            const parts = rawHref.slice(CITE_HASH_ID_PREFIX.length).split("-");
            const convLid = parts[0] ?? "";
            const msgLid = parts[1] ?? "";
            cite =
              citationsRef.current.find(
                (c) => c.convLid === convLid && c.msgLid === msgLid,
              ) ?? {
                index: 0,
                kind: "chat",
                convLid,
                msgLid,
                convTitle: "聊天原文",
                snippet: "",
              };
          }
          return (
            <CitationPill
              cite={cite}
              label={linkChildren}
              onClick={() => {
                if (cite && onCitationClickRef.current) {
                  onCitationClickRef.current(cite);
                }
              }}
            />
          );
        }

        const safe = /^https?:\/\//i.test(rawHref);
        if (!safe) {
          return <span className="text-[#2563EB]">{linkChildren}</span>;
        }
        return (
          <a
            href={rawHref}
            target="_blank"
            rel="noopener noreferrer"
            className="text-[#2563EB] underline decoration-[#93C5FD] underline-offset-2 hover:text-[#1D4ED8]"
          >
            {linkChildren}
          </a>
        );
      },
    }),
    [],
  );

  // Strip `src` on <img> in rehype-sanitize as well so Streamdown never emits `<link rel="preload" as="image">`.
  const safeRehypePlugins = React.useMemo(() => {
    const base = hasStreamed.current ? STREAMING_REHYPE_PLUGINS : BASE_REHYPE_PLUGINS;
    return base;
  }, [isStreaming]);

  const urlTransform = React.useCallback((url: string, key?: string) => {
    if (key === "src") return "";
    if (url.startsWith(CITE_HASH_IDX_PREFIX) || url.startsWith(CITE_HASH_ID_PREFIX)) return url;
    if (/^https?:\/\//i.test(url)) return url;
    return "";
  }, []);

  const hasStreamedVal = hasStreamed.current;

  return (
    <StreamingTextProvider
      streaming={hasStreamedVal}
      live={isStreaming}
      settleInitial={settleInitial}
    >
      <Streamdown
        BlockComponent={StreamingMarkdownBlock}
        animated={false}
        className={`assistant-markdown space-y-0 ${compact ? "compact" : ""} ${className}`.trim()}
        components={components}
        controls={false}
        isAnimating={isStreaming}
        linkSafety={LINK_SAFETY_DISABLED}
        mode={hasStreamedVal ? "streaming" : "static"}
        plugins={CJK_PLUGINS}
        remarkPlugins={REMARK_PLUGINS}
        rehypePlugins={safeRehypePlugins}
        urlTransform={urlTransform}
      >
        {processed}
      </Streamdown>
    </StreamingTextProvider>
  );
});
