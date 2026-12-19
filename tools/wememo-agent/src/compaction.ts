/**
 * Threshold-based context compaction modeled directly after Pi Coding Agent
 * (`@earendil-works/pi-coding-agent/src/core/compaction/compaction.ts`) and MetaAgent's
 * runtime defaults (`reserveTokens = 32_768`, `keepRecentTokens = 20_000`), using CJK-aware
 * token estimation so Chinese WeCom chats never silently overflow the model's context window.
 */
import {
  contentText,
  type AssistantMessage,
  type Context,
  type Message,
  type Tool,
  type Usage,
} from "@earendil-works/pi-ai";
import type { LlmClient } from "./llm-provider.ts";
import { stripInlineThinkTags } from "./think-tags.ts";

interface CompactionSettings {
  enabled: boolean;
  /** Tokens kept free for the reply + tool calls before auto-compaction triggers. */
  reserveTokens: number;
  /** Recent conversation tokens preserved verbatim when cutting older turns. */
  keepRecentTokens: number;
}

export interface TrackedMessage {
  /** Persisted WeMemo message ID (present for history items & current user prompt). */
  id?: string;
  message: Message;
}

interface CutPointResult {
  firstKeptIndex: number;
  turnStartIndex: number;
  isSplitTurn: boolean;
}

interface ContextTokenEstimate {
  tokens: number;
  isEstimate: boolean;
}

interface CompactionOutcome {
  /** New active summary (history + optional split-turn prefix for immediate in-memory continuation). */
  summary: string;
  /** Summary safe to persist on Thread (covers only turns strictly before `persistFirstKeptMsgId`). */
  persistSummary?: string;
  /** Persisted message ID from which future turns replay verbatim. */
  persistFirstKeptMsgId?: string;
  keptEntries: TrackedMessage[];
  tokensBefore: number;
  tokensAfter: number;
  usage?: Usage;
}

const CJK_CHAR_RE = /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u;
const ESTIMATED_IMAGE_TOKENS = 1200;
const TOOL_RESULT_MAX_CHARS = 2000;
const MESSAGE_SUMMARY_MAX_CHARS = 4000;

const COMPACTION_SUMMARY_PREFIX =
  "The conversation history before this point was compacted into the following summary:\n\n<summary>\n";
const COMPACTION_SUMMARY_SUFFIX = "\n</summary>";

const SUMMARIZATION_SYSTEM_PROMPT = `You are a context summarization assistant. Your task is to read a conversation between a user and an AI assistant, then produce a structured summary following the exact format specified.

Do NOT continue the conversation. Do NOT respond to any questions in the conversation. ONLY output the structured summary.`;

const SUMMARIZATION_PROMPT = `The messages above are a conversation to summarize. Create a structured context checkpoint summary that another LLM will use to continue the work.

Use this EXACT format:

## Goal
[What is the user trying to accomplish? Can be multiple items if the session covers different tasks.]

## Constraints & Preferences
- [Any constraints, preferences, or requirements mentioned by user]
- [Or "(none)" if none were mentioned]

## Progress
### Done
- [x] [Completed findings/tasks]

### In Progress
- [ ] [Current work]

### Blocked
- [Issues preventing progress, if any]

## Key Decisions
- **[Decision]**: [Brief rationale]

## Next Steps
1. [Ordered list of what should happen next]

## Critical Context
- [Exact colleague names, group names, document names, conv_id / msg_lid citations, dates, and conclusions needed to continue]
- [Or "(none)" if not applicable]

Keep each section concise. Preserve exact names, document titles, dates, and message/conversation IDs.`;

const UPDATE_SUMMARIZATION_PROMPT = `The messages above are NEW conversation messages to incorporate into the existing summary provided in <previous-summary> tags.

Update the existing structured summary with new information. RULES:
- PRESERVE all existing important information from the previous summary
- ADD new progress, findings, decisions, and context from the new messages
- UPDATE the Progress section: move items from "In Progress" to "Done" when completed
- UPDATE "Next Steps" based on what was accomplished
- PRESERVE exact colleague names, group names, document titles, dates, and conv_id / msg_lid IDs
- If something is no longer relevant, you may remove it

Use this EXACT format:

## Goal
[Preserve existing goals, add new ones if the task expanded]

## Constraints & Preferences
- [Preserve existing, add new ones discovered]

## Progress
### Done
- [x] [Include previously done items AND newly completed items]

### In Progress
- [ ] [Current work - update based on progress]

### Blocked
- [Current blockers - remove if resolved]

## Key Decisions
- **[Decision]**: [Brief rationale] (preserve all previous, add new)

## Next Steps
1. [Update based on current state]

## Critical Context
- [Preserve important context, add new if needed]

Keep each section concise. Preserve exact names, document titles, dates, and IDs.`;

const TURN_PREFIX_SUMMARIZATION_PROMPT = `The messages above are earlier context from an ongoing conversation turn. Later messages are stored separately and do not need to be reconstructed.

Create a concise checkpoint of the user's request and the progress shown above. This checkpoint will be placed before the later messages so the conversation can continue with the necessary context.

## Original Request
[What did the user ask for?]

## Progress So Far
- [Key findings and tool queries completed in these messages]

## Context Needed to Continue
- [Exact colleague names, group names, document titles, conv_id / msg_lid IDs, and facts needed to understand later work]

Only summarize information explicitly present above. Do not infer or recreate later messages.`;

/**
 * Resolves Pi Coding Agent / MetaAgent compaction thresholds scaled cleanly to the active model's context window.
 * For 128K+ windows this matches MetaAgent defaults: `reserveTokens = 32_768`, `keepRecentTokens = 20_000`.
 */
export function resolveCompactionSettings(
  contextWindow: number,
  maxTokens = 16384,
): CompactionSettings {
  const safeWindow = Math.max(4096, contextWindow);
  const reserveFloor = Math.min(maxTokens, Math.floor(safeWindow * 0.3));
  const reserveTokens = Math.max(
    1024,
    Math.min(32_768, Math.max(reserveFloor, Math.floor(safeWindow * 0.25))),
  );
  const keepRecentTokens = Math.max(
    1024,
    Math.min(20_000, Math.floor(safeWindow * 0.25)),
  );
  return {
    enabled: true,
    reserveTokens,
    keepRecentTokens,
  };
}

/** Exact Pi Coding Agent trigger condition: `contextTokens > contextWindow - reserveTokens`. */
export function shouldCompact(
  contextTokens: number,
  contextWindow: number,
  settings: CompactionSettings,
): boolean {
  if (!settings.enabled || contextWindow <= 0) return false;
  return contextTokens > Math.max(1024, contextWindow - settings.reserveTokens);
}

/**
 * CJK-aware output/context token estimator matching MetaAgent `state-adapter.ts`:
 * CJK ideographs/kana/hangul count ~1 token each; Latin/ASCII counts ~0.25 tokens/char.
 */
export function estimateTextTokens(text: string): number {
  if (!text) return 0;
  let tokens = 0;
  for (const ch of text) {
    tokens += CJK_CHAR_RE.test(ch) ? 1 : 0.25;
  }
  return tokens;
}

function estimateMessageTokens(message: Message): number {
  let tokens = 4; // per-message role/framing overhead
  if (message.role === "user") {
    if (typeof message.content === "string") {
      tokens += estimateTextTokens(message.content);
    } else {
      for (const block of message.content) {
        if (block.type === "text") tokens += estimateTextTokens(block.text);
        else if (block.type === "image") tokens += ESTIMATED_IMAGE_TOKENS;
      }
    }
    return Math.ceil(tokens);
  }
  if (message.role === "assistant") {
    for (const block of message.content) {
      if (block.type === "text") tokens += estimateTextTokens(block.text);
      else if (block.type === "thinking") tokens += estimateTextTokens(block.thinking);
      else if (block.type === "toolCall") {
        tokens +=
          estimateTextTokens(block.name) +
          estimateTextTokens(JSON.stringify(block.arguments ?? {}));
      }
    }
    return Math.ceil(tokens);
  }
  if (message.role === "toolResult") {
    for (const block of message.content) {
      if (block.type === "text") tokens += estimateTextTokens(block.text);
      else if (block.type === "image") tokens += ESTIMATED_IMAGE_TOKENS;
    }
    return Math.ceil(tokens);
  }
  return Math.ceil(tokens);
}

export function calculateUsageContextTokens(usage?: Usage): number {
  if (!usage) return 0;
  return (
    usage.totalTokens ||
    (usage.input ?? 0) +
      (usage.output ?? 0) +
      (usage.cacheRead ?? 0) +
      (usage.cacheWrite ?? 0)
  );
}

/**
 * Estimates total context tokens for the next LLM call.
 * Follows Pi Coding Agent's `estimateContextTokens`: uses the latest valid assistant
 * provider `usage` when available (and not invalidated by a later compaction), adding
 * estimated tokens for messages appended after that assistant response; otherwise sums
 * system prompt + tools + summary + all messages.
 */
export function estimateStaticPrefixTokens(
  systemPrompt: string,
  tools?: readonly Tool[],
): number {
  let total = Math.ceil(estimateTextTokens(systemPrompt));
  if (tools && tools.length > 0) {
    total += Math.ceil(estimateTextTokens(JSON.stringify(tools)));
  }
  return total;
}

export function estimateContextTokens(
  systemPrompt: string,
  entries: readonly TrackedMessage[],
  tools?: readonly Tool[],
  compactionSummary?: string,
  ignoreUsage = false,
  staticPrefixTokens?: number,
): ContextTokenEstimate {
  if (!ignoreUsage) {
    for (let i = entries.length - 1; i >= 0; i--) {
      const msg = entries[i]!.message;
      if (
        msg.role === "assistant" &&
        msg.stopReason !== "aborted" &&
        msg.stopReason !== "error"
      ) {
        const usageTokens = calculateUsageContextTokens(msg.usage);
        if (usageTokens > 0) {
          let trailing = 0;
          for (let j = i + 1; j < entries.length; j++) {
            trailing += estimateMessageTokens(entries[j]!.message);
          }
          return {
            tokens: usageTokens + trailing,
            isEstimate: trailing > 0,
          };
        }
      }
    }
  }

  let total =
    staticPrefixTokens !== undefined
      ? staticPrefixTokens
      : estimateStaticPrefixTokens(systemPrompt, tools);
  if (compactionSummary) {
    total += Math.ceil(
      estimateTextTokens(
        COMPACTION_SUMMARY_PREFIX + compactionSummary + COMPACTION_SUMMARY_SUFFIX,
      ),
    );
  }
  for (const entry of entries) {
    total += estimateMessageTokens(entry.message);
  }
  return { tokens: total, isEstimate: true };
}

function isCutPointMessage(message: Message): boolean {
  return message.role === "user" || message.role === "assistant";
}

function isTurnStartMessage(message: Message): boolean {
  return message.role === "user";
}

function findTurnStartIndex(entries: readonly TrackedMessage[], fromIndex: number): number {
  for (let i = fromIndex; i >= 0; i--) {
    if (isTurnStartMessage(entries[i]!.message)) return i;
  }
  return -1;
}

/**
 * Exact Pi Coding Agent `findCutPoint` algorithm:
 * walks backward from newest accumulating token estimates until `keepRecentTokens`
 * is reached, cutting ONLY at `user` or `assistant` messages (never `toolResult`).
 * Never drops the latest turn completely if it alone is the only cut point.
 */
export function findCutPoint(
  entries: readonly TrackedMessage[],
  keepRecentTokens: number,
): CutPointResult | null {
  const cutPoints: number[] = [];
  for (let i = 0; i < entries.length; i++) {
    if (isCutPointMessage(entries[i]!.message)) {
      cutPoints.push(i);
    }
  }
  if (cutPoints.length <= 1) return null;

  let accumulated = 0;
  let cutIndex = cutPoints[0]!;
  for (let i = entries.length - 1; i >= 0; i--) {
    const tokens = estimateMessageTokens(entries[i]!.message);
    if (tokens === 0) continue;
    accumulated += tokens;
    if (accumulated >= keepRecentTokens) {
      cutIndex =
        cutPoints.find((candidate) => candidate >= i) ??
        cutPoints[cutPoints.length - 1]!;
      break;
    }
  }

  if (cutIndex === 0) return null;

  const startsTurn = isTurnStartMessage(entries[cutIndex]!.message);
  const turnStartIndex = startsTurn ? -1 : findTurnStartIndex(entries, cutIndex);
  return {
    firstKeptIndex: cutIndex,
    turnStartIndex,
    isSplitTurn: !startsTurn && turnStartIndex !== -1,
  };
}

function truncateForSummary(text: string, maxChars: number): string {
  if (text.length <= maxChars) return text;
  const truncatedChars = text.length - maxChars;
  return `${text.slice(0, maxChars)}\n\n[... ${truncatedChars} more characters truncated]`;
}

/**
 * Exact Pi Coding Agent `serializeConversation`:
 * converts messages into a transcript text block for summarization, omitting thinking
 * blocks and truncating long tool outputs to 2,000 characters.
 */
export function serializeConversation(
  messages: readonly Message[],
  maxTotalChars?: number,
): string {
  const parts: string[] = [];
  for (const msg of messages) {
    if (msg.role === "user") {
      const content = contentText(msg.content, "").trim();
      if (content) parts.push(`[User]: ${truncateForSummary(content, MESSAGE_SUMMARY_MAX_CHARS)}`);
    } else if (msg.role === "assistant") {
      const toolCalls: string[] = [];
      for (const block of msg.content) {
        if (block.type === "toolCall") {
          const args = (block.arguments ?? {}) as Record<string, unknown>;
          const argsStr = Object.entries(args)
            .map(([k, v]) => `${k}=${JSON.stringify(v)}`)
            .join(", ");
          toolCalls.push(`${block.name}(${argsStr})`);
        }
      }
      if (msg.content.some((block) => block.type === "text")) {
        const text = contentText(msg.content).trim();
        if (text) parts.push(`[Assistant]: ${truncateForSummary(text, MESSAGE_SUMMARY_MAX_CHARS)}`);
      }
      if (toolCalls.length > 0) {
        parts.push(`[Assistant tool calls]: ${truncateForSummary(toolCalls.join("; "), TOOL_RESULT_MAX_CHARS)}`);
      }
    } else if (msg.role === "toolResult") {
      const content = contentText(msg.content, "").trim();
      if (content) {
        parts.push(`[Tool result]: ${truncateForSummary(content, TOOL_RESULT_MAX_CHARS)}`);
      }
    }
  }
  const joined = parts.join("\n\n");
  if (maxTotalChars && maxTotalChars > 512 && joined.length > maxTotalChars) {
    // Keep the most recent tail of the serialized segment so the summarizer stays within contextWindow.
    const dropped = joined.length - maxTotalChars;
    return `[... ${dropped} earlier characters omitted to fit summarization context]\n\n${joined.slice(joined.length - maxTotalChars)}`;
  }
  return joined;
}

function addUsagePair(a?: Usage, b?: Usage): Usage | undefined {
  if (!a) return b;
  if (!b) return a;
  return {
    input: (a.input ?? 0) + (b.input ?? 0),
    output: (a.output ?? 0) + (b.output ?? 0),
    cacheRead: (a.cacheRead ?? 0) + (b.cacheRead ?? 0),
    cacheWrite: (a.cacheWrite ?? 0) + (b.cacheWrite ?? 0),
    totalTokens: (a.totalTokens ?? 0) + (b.totalTokens ?? 0),
    cost: {
      input: (a.cost?.input ?? 0) + (b.cost?.input ?? 0),
      output: (a.cost?.output ?? 0) + (b.cost?.output ?? 0),
      cacheRead: (a.cost?.cacheRead ?? 0) + (b.cost?.cacheRead ?? 0),
      cacheWrite: (a.cost?.cacheWrite ?? 0) + (b.cost?.cacheWrite ?? 0),
      total: (a.cost?.total ?? 0) + (b.cost?.total ?? 0),
    },
  };
}

/**
 * Builds the final LLM `Context` injecting any compaction summary safely without
 * creating consecutive `user` messages that strict chat templates reject.
 */
export function buildContextWithCompaction(
  baseSystemPrompt: string,
  entries: readonly TrackedMessage[],
  tools: readonly Tool[] | undefined,
  compactionSummary?: string,
): Context {
  const messages = entries.map((e) => e.message);
  if (!compactionSummary?.trim()) {
    return {
      systemPrompt: baseSystemPrompt,
      messages,
      tools: tools && tools.length > 0 ? [...tools] : undefined,
    };
  }

  const first = messages[0];
  if (first && first.role === "assistant") {
    // Split-turn continuation: prepend summary as the opening user message so the
    // conversation still starts with a user role before the kept assistant turn.
    return {
      systemPrompt: baseSystemPrompt,
      messages: [
        {
          role: "user",
          content: COMPACTION_SUMMARY_PREFIX + compactionSummary.trim() + COMPACTION_SUMMARY_SUFFIX,
          timestamp: Date.now(),
        },
        ...messages,
      ],
      tools: tools && tools.length > 0 ? [...tools] : undefined,
    };
  }

  return {
    systemPrompt: `${baseSystemPrompt}\n\n## 早期对话摘要（已自动压缩）\n${COMPACTION_SUMMARY_PREFIX}${compactionSummary.trim()}${COMPACTION_SUMMARY_SUFFIX}`,
    messages,
    tools: tools && tools.length > 0 ? [...tools] : undefined,
  };
}

async function runSummarizationCall(
  llm: LlmClient,
  promptText: string,
  signal?: AbortSignal,
): Promise<{ text: string; usage?: Usage }> {
  const summaryMaxTokens = Math.min(4096, Math.max(1024, Math.floor((llm.model.maxTokens || 16384) / 2)));
  const response: AssistantMessage = await llm.completeSimple(
    {
      systemPrompt: SUMMARIZATION_SYSTEM_PROMPT,
      messages: [
        {
          role: "user",
          content: [{ type: "text", text: promptText }],
          timestamp: Date.now(),
        },
      ],
    },
    {
      signal,
      maxTokens: summaryMaxTokens,
      cacheRetention: "none",
    },
  );
  if (response.stopReason === "error") {
    throw new Error(`Compaction summarization failed: ${response.errorMessage || "Unknown error"}`);
  }
  if (response.stopReason === "aborted") {
    throw new Error("Compaction summarization aborted");
  }
  if (response.content.some((b) => b.type === "toolCall")) {
    throw new Error("Compaction summarization attempted to call a tool");
  }
  const text = stripInlineThinkTags(contentText(response.content));
  if (!text) {
    throw new Error("Compaction summarization returned empty summary");
  }
  return { text, usage: response.usage };
}

/**
 * Compacts `entries` using Pi Coding Agent's cut-point & structured summarization flow.
 * Returns `null` when there is nothing safe to compact (e.g., only a single unsplittable message).
 */
export async function compactTranscript(params: {
  llm: LlmClient;
  systemPrompt: string;
  tools?: readonly Tool[];
  entries: readonly TrackedMessage[];
  previousSummary?: string;
  settings: CompactionSettings;
  tokensBefore: number;
  forceOverflowRecovery?: boolean;
  signal?: AbortSignal;
}): Promise<CompactionOutcome | null> {
  const {
    llm,
    systemPrompt,
    tools,
    entries,
    previousSummary,
    settings,
    tokensBefore,
    forceOverflowRecovery,
    signal,
  } = params;

  let cut = findCutPoint(entries, settings.keepRecentTokens);
  if (!cut && forceOverflowRecovery) {
    // On provider-reported overflow (e.g. a real 16K cloud model when 128K was assumed),
    // progressively shrink keepRecentTokens so older turns can still be compacted.
    let reducedKeep = Math.floor(settings.keepRecentTokens / 2);
    while (!cut && reducedKeep >= 512) {
      cut = findCutPoint(entries, reducedKeep);
      reducedKeep = Math.floor(reducedKeep / 2);
    }
    if (!cut) {
      cut = findCutPoint(entries, 1);
    }
  }
  if (!cut) return null;

  const historyEnd = cut.isSplitTurn ? cut.turnStartIndex : cut.firstKeptIndex;
  const messagesToSummarize = entries.slice(0, historyEnd).map((e) => e.message);
  const turnPrefixMessages = cut.isSplitTurn
    ? entries.slice(cut.turnStartIndex, cut.firstKeptIndex).map((e) => e.message)
    : [];

  if (messagesToSummarize.length === 0 && turnPrefixMessages.length === 0) {
    return null;
  }

  // Cap serialized input to ~60% of the model's context window (conservative 1 char ≈ 1 CJK token)
  // so compaction itself never overflows on 16K–32K models.
  const maxSummaryInputChars = Math.max(4000, Math.floor((llm.model.contextWindow || 32768) * 0.6));

  let historySummary: string | undefined = previousSummary?.trim() || undefined;
  let totalUsage: Usage | undefined;

  if (messagesToSummarize.length > 0) {
    const convText = serializeConversation(messagesToSummarize, maxSummaryInputChars);
    if (convText) {
      const basePrompt = historySummary ? UPDATE_SUMMARIZATION_PROMPT : SUMMARIZATION_PROMPT;
      let promptText = `<conversation>\n${convText}\n</conversation>\n\n`;
      if (historySummary) {
        promptText += `<previous-summary>\n${historySummary}\n</previous-summary>\n\n`;
      }
      promptText += basePrompt;
      const res = await runSummarizationCall(llm, promptText, signal);
      historySummary = res.text;
      totalUsage = addUsagePair(totalUsage, res.usage);
    }
  }

  let activeSummary = historySummary ?? "";
  if (cut.isSplitTurn && turnPrefixMessages.length > 0) {
    const prefixText = serializeConversation(turnPrefixMessages, maxSummaryInputChars);
    if (prefixText) {
      const promptText = `# Conversation\n${prefixText}\n\n# Instructions\n${TURN_PREFIX_SUMMARIZATION_PROMPT}`;
      const prefixRes = await runSummarizationCall(llm, promptText, signal);
      totalUsage = addUsagePair(totalUsage, prefixRes.usage);
      activeSummary = `${historySummary || "No prior history."}\n\n---\n\n**Turn Context (split turn):**\n\n${prefixRes.text}`;
    }
  }

  if (!activeSummary.trim()) return null;

  const keptEntries = entries.slice(cut.firstKeptIndex);
  const tokensAfter = estimateContextTokens(
    systemPrompt,
    keptEntries,
    tools,
    activeSummary,
    true,
  ).tokens;

  // Determine the persisted compaction boundary (must reference a real saved Thread message ID).
  let persistFirstKeptMsgId: string | undefined;
  let persistSummary: string | undefined;
  if (!cut.isSplitTurn) {
    const boundaryId = entries[cut.firstKeptIndex]?.id;
    if (boundaryId) {
      persistFirstKeptMsgId = boundaryId;
      persistSummary = activeSummary;
    }
  } else if (historySummary && messagesToSummarize.length > 0) {
    const turnStartId = entries[cut.turnStartIndex]?.id;
    if (turnStartId) {
      persistFirstKeptMsgId = turnStartId;
      persistSummary = historySummary;
    }
  }

  return {
    summary: activeSummary,
    persistSummary,
    persistFirstKeptMsgId,
    keptEntries,
    tokensBefore,
    tokensAfter,
    usage: totalUsage,
  };
}
