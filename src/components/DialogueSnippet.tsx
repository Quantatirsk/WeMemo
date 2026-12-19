import { useMemo } from "react";
import { parseDialogueSnippet } from "../lib/dialogueSnippet";

export interface DialogueSnippetProps {
  text: string;
  maxTurns?: number;
  tone?: "default" | "almanac";
  compact?: boolean;
  className?: string;
}

export function DialogueSnippet({
  text,
  maxTurns = 3,
  tone = "default",
  compact = false,
  className = "",
}: DialogueSnippetProps) {
  const turns = useMemo(() => parseDialogueSnippet(text), [text]);
  if (turns.length === 0) return null;

  const isMultiTurn = turns.length > 1 || turns[0].speaker !== "";
  const visible = turns.slice(0, maxTurns);
  const hasMore = turns.length > maxTurns;

  if (!isMultiTurn) {
    return (
      <div
        className={`${compact ? "line-clamp-2" : "line-clamp-3"} break-words ${className}`}
      >
        {turns[0].text}
      </div>
    );
  }

  const speakerCls =
    tone === "almanac"
      ? "font-semibold text-[#1d1a16]"
      : "font-medium text-[#1f2937]";
  const bodyCls =
    tone === "almanac"
      ? "text-[#4a4238]"
      : "text-[#374151]";
  const lineClampCls = compact ? "line-clamp-1" : "line-clamp-2";

  return (
    <div className={`${compact ? "space-y-0.5" : "space-y-1"} ${className}`}>
      {visible.map((turn, idx) => (
        <div key={idx} className={`${lineClampCls} break-words`}>
          {turn.speaker ? (
            <>
              <span className={speakerCls}>{turn.speaker}：</span>
              <span className={bodyCls}>{turn.text}</span>
            </>
          ) : (
            <span className={bodyCls}>{turn.text}</span>
          )}
          {hasMore && idx === visible.length - 1 ? (
            <span className="opacity-60"> …</span>
          ) : null}
        </div>
      ))}
    </div>
  );
}
