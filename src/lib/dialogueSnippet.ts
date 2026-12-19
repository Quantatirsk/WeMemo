export interface DialogueTurn {
  speaker: string;
  text: string;
}

const ASSET_HEADER_RE = /^(聊天图片|聊天视频|第\s*\d+\s*页|文档内嵌图表)\s*·/;
const SPEAKER_LINE_RE = /^([^\n:：·]{1,24}):\s+([\s\S]+)$/;
const INVALID_SPEAKER_RE = /^(https?|ftp|mailto|\d+)$/i;

function splitSpeakerPrefix(segment: string): DialogueTurn {
  const trimmed = segment.trim();
  const match = SPEAKER_LINE_RE.exec(trimmed);
  if (match) {
    const speaker = match[1].trim();
    const text = match[2].trim();
    if (speaker && text && !INVALID_SPEAKER_RE.test(speaker) && !speaker.includes("//")) {
      return { speaker, text };
    }
  }
  return { speaker: "", text: trimmed };
}

/**
 * Splits multi-turn dialogue snippets into one turn per line.
 * Supports both newline-delimited turns and legacy " · "-joined turns stored in earlier indexes,
 * while leaving non-dialogue metadata strings (e.g. "聊天图片 · xxx.png") intact.
 */
export function parseDialogueSnippet(raw: string | null | undefined): DialogueTurn[] {
  const input = (raw ?? "").replace(/\r\n?/g, "\n").trim();
  if (!input) return [];

  const baseLines = input
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean);

  if (baseLines.length > 1) {
    return baseLines.map(splitSpeakerPrefix);
  }

  const single = baseLines[0];
  if (single.includes(" · ") && !ASSET_HEADER_RE.test(single)) {
    const pieces = single
      .split(" · ")
      .map((part) => part.trim())
      .filter(Boolean);
    if (pieces.length > 1) {
      const parsed = pieces.map(splitSpeakerPrefix);
      if (parsed.some((turn) => turn.speaker !== "")) {
        return parsed;
      }
    }
  }

  return [splitSpeakerPrefix(single)];
}
