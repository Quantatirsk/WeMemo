export type LlmProtocol = "openai-completions" | "anthropic-messages";

export interface LlmConfig {
  protocol: LlmProtocol;
  baseUrl: string;
  apiKey?: string;
  model: string;
  contextWindow?: number;
  maxTokens?: number;
  isLocal?: boolean;
  reasoning?: boolean;
}

export interface McpConfig {
  url: string;
  token: string;
}

export interface ContextBinding {
  kind: "conv" | "person" | "doc" | "topic";
  id: string;
  label: string;
  meta?: string;
  convLid?: string;
  msgLid?: string;
}

export interface HistoryMessage {
  id?: string;
  role: "user" | "assistant";
  content: string;
}

export interface TurnRequest {
  turnId: string;
  threadId: string;
  userMessageId?: string;
  userMessage: string;
  history?: HistoryMessage[];
  compactionSummary?: string;
  bindings?: ContextBinding[];
  selfUserName?: string;
  mcp: McpConfig;
  llm: LlmConfig;
}

export interface CitationItem {
  index: number;
  kind: "chat" | "document";
  convLid: string;
  msgLid: string;
  convTitle: string;
  senderName?: string;
  timeText?: string;
  fileName?: string;
  snippet: string;
}

export interface GenerationMetrics {
  outputTokens: number;
  elapsedMs: number;
  estimated: boolean;
}

export interface ContextUsageSnapshot {
  usedTokens: number;
  limitTokens: number;
  contextWindow: number;
  isEstimate: boolean;
}

export type TurnEvent =
  | { type: "start"; turnId: string; threadId: string; model: string }
  | { type: "compacting"; turnId: string }
  | {
      type: "compaction_done";
      turnId: string;
      summary: string;
      firstKeptMsgId?: string;
      tokensBefore: number;
      tokensAfter: number;
    }
  | {
      type: "context_usage";
      turnId: string;
      contextUsage: ContextUsageSnapshot;
    }
  | {
      type: "generation_metrics";
      turnId: string;
      generationMetrics: GenerationMetrics;
    }
  | { type: "thinking_delta"; turnId: string; delta: string }
  | {
      type: "tool_start";
      turnId: string;
      toolCallId: string;
      toolName: string;
      input: Record<string, unknown>;
    }
  | {
      type: "tool_result";
      turnId: string;
      toolCallId: string;
      toolName: string;
      input: Record<string, unknown>;
      content: string;
      isError: boolean;
      durationMs: number;
      citations: CitationItem[];
    }
  | { type: "text_delta"; turnId: string; delta: string }
  | {
      type: "done";
      turnId: string;
      text: string;
      thinking: string;
      citations: CitationItem[];
      stopReason: string;
      durationMs: number;
      generationMetrics?: GenerationMetrics;
      contextUsage?: ContextUsageSnapshot;
    }
  | { type: "error"; turnId: string; error: string };
