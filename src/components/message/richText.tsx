import type { ReactNode } from "react";

import type { MentionItem } from "../../mygo";
import { hasId } from "../../lib/format";
import { safeExternalUrl } from "../../lib/sanitize";
import { lookupWecomEmoji, WECOM_EMOJI_TOKEN_RE } from "../../lib/wecomEmoji";

const URL_RE = /(https?:\/\/[^\s<>"'`]+)/g;

function escapeRegex(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

export function highlightPlain(text: string, query: string): ReactNode {
  if (!query) return text;
  const lower = text.toLowerCase();
  const qLower = query.toLowerCase();
  const parts: ReactNode[] = [];
  let cursor = 0;
  let matchIdx = lower.indexOf(qLower, cursor);
  let k = 0;
  while (matchIdx !== -1) {
    if (matchIdx > cursor) parts.push(text.slice(cursor, matchIdx));
    parts.push(
      <mark key={k++} className="bg-[#ffe58f] text-[#1f2329] rounded-[2px] px-0.5">
        {text.slice(matchIdx, matchIdx + query.length)}
      </mark>,
    );
    cursor = matchIdx + query.length;
    matchIdx = lower.indexOf(qLower, cursor);
  }
  if (cursor < text.length) parts.push(text.slice(cursor));
  return parts;
}

export interface RichTextOptions {
  query?: string;
  mentions?: MentionItem[];
  isSelf?: boolean;
  onSelectUser?: (uid: string) => void;
}

/**
 * Single rich-text renderer shared by ChatStage and ForwardRecordView:
 * links safe http(s) URLs, turns WeCom [emoji] tokens into crisp glyphs,
 * highlights search matches, and turns @mentions into clickable user links.
 */
export function renderRichMessageText(text: string, opts: RichTextOptions = {}): ReactNode {
  if (!text) return null;
  const q = (opts.query || "").trim();
  const isSelf = Boolean(opts.isSelf);
  const onSelectUser = opts.onSelectUser;

  const validMentions = (opts.mentions || []).filter((m) => m.name || m.isAll);
  let mentionRe: RegExp | null = null;
  const mentionByToken = new Map<string, MentionItem>();
  if (validMentions.length > 0) {
    const tokens: string[] = [];
    for (const m of validMentions) {
      const label = m.isAll ? "所有人" : m.name;
      if (!label) continue;
      const tok = `@${label}`;
      if (!mentionByToken.has(tok)) {
        mentionByToken.set(tok, m);
        tokens.push(tok);
      }
    }
    tokens.sort((a, b) => b.length - a.length);
    if (tokens.length > 0) {
      mentionRe = new RegExp(`(${tokens.map(escapeRegex).join("|")})`, "g");
    }
  }

  const renderPlainAndEmojis = (chunk: string, keyPrefix: string): ReactNode => {
    const emojiParts = chunk.split(WECOM_EMOJI_TOKEN_RE);
    return emojiParts.map((part, j) => {
      const emoji = lookupWecomEmoji(part);
      if (emoji) {
        return (
          <span
            key={`${keyPrefix}-e-${j}`}
            role="img"
            aria-label={part}
            title={part}
            className="inline-block align-[-0.14em] text-[17px] leading-none mx-[0.5px]"
          >
            {emoji}
          </span>
        );
      }
      return <span key={`${keyPrefix}-t-${j}`}>{highlightPlain(part, q)}</span>;
    });
  };

  const segments = text.split(URL_RE);
  return segments.map((seg, i) => {
    if (i % 2 === 1) {
      const safeHref = safeExternalUrl(seg);
      if (!safeHref) {
        return <span key={`u-${i}`}>{seg}</span>;
      }
      return (
        <a
          key={`u-${i}`}
          href={safeHref}
          target="_blank"
          rel="noopener noreferrer"
          className={`${
            isSelf ? "text-[#0e4ca0] decoration-[#0e4ca0]/45" : "text-[#1a6fd8] decoration-[#1a6fd8]/40"
          } underline hover:decoration-current break-all`}
        >
          {seg}
        </a>
      );
    }

    if (!mentionRe) {
      return <span key={`s-${i}`}>{renderPlainAndEmojis(seg, `s-${i}`)}</span>;
    }

    const mParts = seg.split(mentionRe);
    return (
      <span key={`s-${i}`}>
        {mParts.map((part, mi) => {
          const info = mentionByToken.get(part);
          if (info) {
            if (!info.isAll && hasId(info.uid) && onSelectUser) {
              return (
                <button
                  key={`m-${i}-${mi}`}
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation();
                    onSelectUser(info.uid);
                  }}
                  className={`inline font-medium hover:underline cursor-pointer ${
                    isSelf ? "text-[#0d4a9e]" : "text-[#1a6fd8]"
                  }`}
                >
                  {part}
                </button>
              );
            }
            return (
              <span
                key={`m-${i}-${mi}`}
                className={`font-medium ${isSelf ? "text-[#0d4a9e]" : "text-[#1a6fd8]"}`}
              >
                {part}
              </span>
            );
          }
          return <span key={`mp-${i}-${mi}`}>{renderPlainAndEmojis(part, `mp-${i}-${mi}`)}</span>;
        })}
      </span>
    );
  });
}
