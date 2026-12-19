import {
  isContextOverflow,
  type AssistantMessage,
  type ToolCall,
  type ToolResultMessage,
} from "@earendil-works/pi-ai";
import { CitationRegistry } from "./citations.ts";
import {
  buildContextWithCompaction,
  calculateUsageContextTokens,
  compactTranscript,
  estimateContextTokens,
  estimateStaticPrefixTokens,
  estimateTextTokens,
  findCutPoint,
  resolveCompactionSettings,
  shouldCompact,
  type TrackedMessage,
} from "./compaction.ts";
import { createWeMemoLlmClient, type LlmClient } from "./llm-provider.ts";
import { WeMemoMcpSession, type ToolSession } from "./mcp-client.ts";
import { stripInlineThinkTags, ThinkTagSplitter } from "./think-tags.ts";
import type {
  ContextBinding,
  ContextUsageSnapshot,
  GenerationMetrics,
  TurnEvent,
  TurnRequest,
} from "./types.ts";

export { stripInlineThinkTags, ThinkTagSplitter } from "./think-tags.ts";

const MAX_AGENT_ROUNDS = 10;
export const ROUND_THINKING_SEPARATOR = "\n\n<!--round-->\n\n";

export interface TurnRuntimeDeps {
  llm?: LlmClient;
  tools?: ToolSession;
  now?: () => number;
}

/** Tracks active LLM generation throughput across multi-round tool calls (excluding tool wait time). */
class TurnTelemetry {
  private completedGenMs = 0;
  private completedOutputTokens = 0;
  private allRoundsReportedOutput = true;
  private lastMetricsEmitAt = 0;
  private roundGenStart: number | null = null;
  private roundEstTokens = 0;
  latest?: GenerationMetrics;

  constructor(
    private readonly turnId: string,
    private readonly emit: (event: TurnEvent) => void,
    private readonly now: () => number,
  ) {}

  beginRoundAttempt(): void {
    this.roundGenStart = null;
    this.roundEstTokens = 0;
  }

  recordOutputChunk(tokenEstimate: number): void {
    this.roundGenStart ??= this.now();
    this.roundEstTokens += tokenEstimate;
    this.emitMetrics(false);
  }

  recordToolCallEnd(name: string, args: unknown): void {
    this.roundGenStart ??= this.now();
    if (this.roundEstTokens === 0) {
      this.roundEstTokens +=
        estimateTextTokens(name) + estimateTextTokens(JSON.stringify(args ?? {}));
    }
    this.emitMetrics(false);
  }

  commitRound(reportedOutput?: number): void {
    if (this.roundGenStart === null) return;
    const hasReported =
      typeof reportedOutput === "number" && Number.isFinite(reportedOutput) && reportedOutput > 0;
    const roundElapsed = this.now() - this.roundGenStart;
    if (!hasReported) {
      this.allRoundsReportedOutput = false;
    }
    this.emitMetrics(true, hasReported ? reportedOutput : undefined);
    this.completedGenMs += roundElapsed;
    this.completedOutputTokens += hasReported ? reportedOutput : Math.ceil(this.roundEstTokens);
  }

  private emitMetrics(finalRound: boolean, reportedOutput?: number): void {
    if (this.roundGenStart === null && this.completedGenMs <= 0) return;
    const now = this.now();
    const roundElapsed = this.roundGenStart !== null ? now - this.roundGenStart : 0;
    const totalElapsedMs = this.completedGenMs + roundElapsed;
    if (!finalRound && (totalElapsedMs < 500 || now - this.lastMetricsEmitAt < 250)) {
      return;
    }
    if (finalRound && totalElapsedMs < 150) {
      return;
    }
    let outputTokens: number;
    let estimated: boolean;
    if (finalRound && typeof reportedOutput === "number" && reportedOutput > 0) {
      outputTokens = this.completedOutputTokens + reportedOutput;
      estimated = !this.allRoundsReportedOutput;
    } else {
      outputTokens = this.completedOutputTokens + Math.ceil(this.roundEstTokens);
      estimated = true;
    }
    if (outputTokens <= 0) return;
    this.lastMetricsEmitAt = now;
    const metrics: GenerationMetrics = {
      outputTokens,
      elapsedMs: Math.round(totalElapsedMs),
      estimated,
    };
    this.latest = metrics;
    this.emit({
      type: "generation_metrics",
      turnId: this.turnId,
      generationMetrics: metrics,
    });
  }
}

function isReasoningParamRejectedError(msg: string): boolean {
  const lower = msg.toLowerCase();
  const mentionsReasoning =
    lower.includes("reasoning") || lower.includes("thinking") || lower.includes("effort");
  const looksLikeParamReject =
    lower.includes("unsupported") ||
    lower.includes("unknown") ||
    lower.includes("invalid") ||
    lower.includes("unrecognized") ||
    lower.includes("not allowed") ||
    lower.includes("unexpected") ||
    lower.includes("forbidden") ||
    lower.includes("400") ||
    lower.includes("bad request");
  return mentionsReasoning && looksLikeParamReject;
}

function formatBindingsPrompt(bindings?: ContextBinding[]): string {
  if (!bindings || bindings.length === 0) return "";
  const lines = bindings.map((b) => {
    if (b.kind === "conv") {
      return `- 绑定会话（群聊/单聊）：名称「${b.label}」，conv_id="${b.convLid || b.id}"${b.meta ? `（${b.meta}）` : ""}`;
    }
    if (b.kind === "person") {
      return `- 绑定同事：姓名「${b.label}」，uid="${b.id}"${b.meta ? `（${b.meta}）` : ""}`;
    }
    if (b.kind === "doc") {
      return `- 绑定文档：文件名「${b.label}」${b.msgLid ? `，msg_lid="${b.msgLid}"` : ""}${b.convLid ? `，conv_id="${b.convLid}"` : ""}`;
    }
    return `- 绑定专题/议题：「${b.label}」${b.meta ? `（${b.meta}）` : ""}`;
  });
  return `\n## 当前已绑定的上下文范围\n用户本次提问已明确关联以下对象，请优先围绕这些 ID 定向检索：\n${lines.join("\n")}\n`;
}

function buildSystemPrompt(req: TurnRequest): string {
  const nowBeijing = new Intl.DateTimeFormat("zh-CN", {
    timeZone: "Asia/Shanghai",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  }).format(new Date());

  const selfLine = req.selfUserName ? `当前用户姓名：${req.selfUserName}。\n` : "";
  const bindingSection = formatBindingsPrompt(req.bindings);

  return `你是「企微拾光」内置的本地只读智能助手，专门帮助用户检索、阅读、归纳本机企业微信历史聊天记录、联系人协作脉络与历史文档附件。

当前时间（北京时间）：${nowBeijing}
${selfLine}${bindingSection}
## 工具使用策略（纯只读闭环）
1. **核对真实记录再作答**：不要凭空猜测历史事实，优先调用本机只读工具核验后再总结。
2. **查阅聊天原话**：
   - 问「最近聊了什么 / 本周待办 / 会议结论 / 谁负责」→ 直接调用 \`read_chat(conv_id=...)\` 或 \`read_chat(conv_name=...)\` 读取完整原话，必要时配合 \`search\` 查找更早记录。
3. **涉及文件 / PDF / Word / Excel / PPT 内容时**：
   - 不要仅凭文件名或简短摘要臆断！找到文件对应的 \`msg_lid\`（或 \`conv_id\` + \`file_name\`）后，立即调用 \`read_document\` 用内置文档引擎读取完整 Markdown 原文；如果文档较长且返回 \`has_more: true\`，可按 \`next_offset\` 继续读取关键章节。
4. **涉及同事协作 / 领域专家 / 专题复盘时**：
   - 同事分析用 \`person_profile\`（支持 \`uid\` 或 \`name\`）；项目/专题复盘与找懂行同事统一用 \`topic_dossier\`；如需结构化统计或组织架构查询且工具可用，可调用 \`get_schema\` / \`read_cypher\`。
   - 发现关键片段后，如需核对前后完整原话，务必用 \`read_chat(conv_id, msg_lid)\` 查证。

## 回答风格与精准溯源规范
- 使用简洁、结构化的中文 Markdown 输出（善用加粗、要点列表、表格整理结论、责任人与时间节点）。
- **必须保留可点击溯源角标**：每当你引用工具返回的某条具体聊天消息或文档结论时，在该句末尾插入精确标记 \`[cite:<conv_id>:<msg_lid>]\`（必须使用工具结果中真实存在的数字 ID，不要编造 ID）。前端会自动将其渲染为可点击跳转原文的数字角标。
- 若检索结果中没有找到相关信息，请如实说明，不要编造。
- 面向终端用户回答时，避免输出内部工具名或底层数据库/模型术语。`;
}

export async function runPiAgentTurn(
  req: TurnRequest,
  emit: (event: TurnEvent) => void,
  signal?: AbortSignal,
  deps?: TurnRuntimeDeps,
): Promise<void> {
  const startedAt = Date.now();
  const toolSession: ToolSession = deps?.tools ?? new WeMemoMcpSession(req.mcp);
  const ownsToolSession = !deps?.tools;
  const citations = new CitationRegistry();
  const telemetry = new TurnTelemetry(req.turnId, emit, deps?.now ?? (() => performance.now()));

  let accumulatedThinking = "";
  let finalText = "";
  let latestRoundText = "";
  let fallbackPreToolText = "";
  let latestContextUsage: ContextUsageSnapshot | undefined;

  const finalizeTurn = (stopReason: string, candidateText: string) => {
    const finalized = citations.finalizeResponse(candidateText);
    emit({
      type: "done",
      turnId: req.turnId,
      text: finalized.text,
      thinking: accumulatedThinking,
      citations: finalized.citations,
      stopReason,
      durationMs: Date.now() - startedAt,
      generationMetrics: telemetry.latest,
      contextUsage: latestContextUsage,
    });
  };

  emit({
    type: "start",
    turnId: req.turnId,
    threadId: req.threadId,
    model: req.llm.model,
  });

  try {
    await toolSession.connect(signal);
    const tools = toolSession.getPiTools();
    const llm: LlmClient = deps?.llm ?? (await createWeMemoLlmClient(req.llm));
    const model = llm.model;
    const maxOutputTokens = model.maxTokens;
    const compactionSettings = resolveCompactionSettings(model.contextWindow, maxOutputTokens);
    const compactionLimitTokens = Math.max(1024, model.contextWindow - compactionSettings.reserveTokens);

    let transcript: TrackedMessage[] = [];
    const pushUserMessage = (id: string | undefined, text: string) => {
      const prev = transcript[transcript.length - 1];
      if (prev && prev.message.role === "user" && typeof prev.message.content === "string") {
        prev.id = id ?? prev.id;
        prev.message = {
          ...prev.message,
          content: `${prev.message.content}\n\n${text}`,
          timestamp: Date.now(),
        };
        return;
      }
      transcript.push({
        id,
        message: {
          role: "user",
          content: text,
          timestamp: Date.now(),
        },
      });
    };

    if (Array.isArray(req.history)) {
      for (const h of req.history) {
        const text = (h.content ?? "").trim();
        if (!text) continue;
        if (h.role === "user") {
          pushUserMessage(h.id, text);
        } else {
          transcript.push({
            id: h.id,
            message: {
              role: "assistant",
              content: [{ type: "text", text }],
              api: model.api,
              provider: model.provider,
              model: model.id,
              usage: {
                input: 0,
                output: 0,
                cacheRead: 0,
                cacheWrite: 0,
                totalTokens: 0,
                cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 },
              },
              stopReason: "stop",
              timestamp: Date.now(),
            },
          });
        }
      }
    }

    pushUserMessage(req.userMessageId, req.userMessage);

    const baseSystemPrompt = buildSystemPrompt(req);
    const staticPrefixTokens = estimateStaticPrefixTokens(baseSystemPrompt, tools);
    let activeCompactionSummary = req.compactionSummary?.trim() || undefined;
    let usageInvalidatedByCompaction = false;

    const emitContextUsage = (forceEstimate = false): ContextUsageSnapshot => {
      const est = estimateContextTokens(
        baseSystemPrompt,
        transcript,
        tools,
        activeCompactionSummary,
        forceEstimate || usageInvalidatedByCompaction,
        staticPrefixTokens,
      );
      const snapshot: ContextUsageSnapshot = {
        usedTokens: est.tokens,
        limitTokens: compactionLimitTokens,
        contextWindow: model.contextWindow,
        isEstimate: est.isEstimate,
      };
      latestContextUsage = snapshot;
      emit({
        type: "context_usage",
        turnId: req.turnId,
        contextUsage: snapshot,
      });
      return snapshot;
    };

    const maybeCompact = async (forceOverflowRecovery = false): Promise<boolean> => {
      const est = estimateContextTokens(
        baseSystemPrompt,
        transcript,
        tools,
        activeCompactionSummary,
        usageInvalidatedByCompaction,
        staticPrefixTokens,
      );
      if (!forceOverflowRecovery && !shouldCompact(est.tokens, model.contextWindow, compactionSettings)) {
        return false;
      }
      if (!forceOverflowRecovery && !findCutPoint(transcript, compactionSettings.keepRecentTokens)) {
        return false;
      }

      emit({ type: "compacting", turnId: req.turnId });
      let compacted = false;
      try {
        const outcome = await compactTranscript({
          llm,
          systemPrompt: baseSystemPrompt,
          tools,
          entries: transcript,
          previousSummary: activeCompactionSummary,
          settings: compactionSettings,
          tokensBefore: est.tokens,
          forceOverflowRecovery,
          signal,
        });
        if (!outcome) return false;
        transcript = outcome.keptEntries;
        activeCompactionSummary = outcome.summary;
        usageInvalidatedByCompaction = true;
        compacted = true;
        emit({
          type: "compaction_done",
          turnId: req.turnId,
          summary: outcome.persistSummary ?? outcome.summary,
          firstKeptMsgId: outcome.persistFirstKeptMsgId,
          tokensBefore: outcome.tokensBefore,
          tokensAfter: outcome.tokensAfter,
        });
        emitContextUsage(true);
        return true;
      } catch (err) {
        if (signal?.aborted) {
          throw err;
        }
        return false;
      } finally {
        if (!compacted && !signal?.aborted) {
          emit({
            type: "compaction_done",
            turnId: req.turnId,
            summary: "",
            tokensBefore: est.tokens,
            tokensAfter: est.tokens,
          });
        }
      }
    };

    emitContextUsage(true);
    await maybeCompact(false);

    let finalStopReason = "stop";
    let useReasoning = Boolean(model.reasoning);
    let overflowRecoveryUsed = false;

    for (let round = 0; round < MAX_AGENT_ROUNDS; round++) {
      signal?.throwIfAborted();

      const context = buildContextWithCompaction(
        baseSystemPrompt,
        transcript,
        tools,
        activeCompactionSummary,
      );

      const announcedToolIds = new Set<string>();
      let roundText = "";
      let roundThinkingStarted = false;
      let message: AssistantMessage | null = null;

      const appendThinking = (delta: string) => {
        if (!delta) return;
        if (!roundThinkingStarted) {
          roundThinkingStarted = true;
          if (accumulatedThinking.trim().length > 0) {
            accumulatedThinking += ROUND_THINKING_SEPARATOR;
            emit({
              type: "thinking_delta",
              turnId: req.turnId,
              delta: ROUND_THINKING_SEPARATOR,
            });
          }
        }
        accumulatedThinking += delta;
        emit({
          type: "thinking_delta",
          turnId: req.turnId,
          delta,
        });
      };

      const appendText = (delta: string) => {
        if (!delta) return;
        roundText += delta;
        latestRoundText = roundText;
        emit({
          type: "text_delta",
          turnId: req.turnId,
          delta,
        });
      };

      for (let attempt = 0; attempt < 2; attempt++) {
        const splitter = new ThinkTagSplitter(appendThinking, appendText);
        let receivedAnyOutput = false;
        telemetry.beginRoundAttempt();

        const stream = llm.streamSimple(context, {
          signal,
          maxTokens: maxOutputTokens,
          reasoning: useReasoning ? "medium" : undefined,
        });

        for await (const ev of stream) {
          if (ev.type === "thinking_delta" && ev.delta) {
            receivedAnyOutput = true;
            appendThinking(ev.delta);
            telemetry.recordOutputChunk(estimateTextTokens(ev.delta));
          } else if (ev.type === "text_delta" && ev.delta) {
            receivedAnyOutput = true;
            splitter.push(ev.delta);
            telemetry.recordOutputChunk(estimateTextTokens(ev.delta));
          } else if (ev.type === "toolcall_delta" && ev.delta) {
            receivedAnyOutput = true;
            telemetry.recordOutputChunk(estimateTextTokens(ev.delta));
          } else if (ev.type === "toolcall_end" && ev.toolCall) {
            receivedAnyOutput = true;
            const tc = ev.toolCall;
            if (tc.id && !announcedToolIds.has(tc.id)) {
              announcedToolIds.add(tc.id);
              emit({
                type: "tool_start",
                turnId: req.turnId,
                toolCallId: tc.id,
                toolName: tc.name,
                input: (tc.arguments ?? {}) as Record<string, unknown>,
              });
            }
            telemetry.recordToolCallEnd(tc.name, tc.arguments);
          }
        }
        splitter.flush();

        const resMsg = await stream.result();
        if (
          resMsg.stopReason === "error" &&
          attempt === 0 &&
          useReasoning &&
          !receivedAnyOutput &&
          isReasoningParamRejectedError(resMsg.errorMessage ?? "")
        ) {
          useReasoning = false;
          model.reasoning = false;
          continue;
        }
        message = resMsg;
        break;
      }

      if (!message) {
        throw new Error("大模型未返回有效响应");
      }

      if (
        message.stopReason === "error" &&
        !overflowRecoveryUsed &&
        isContextOverflow(message, model.contextWindow)
      ) {
        overflowRecoveryUsed = true;
        const compacted = await maybeCompact(true);
        if (compacted) {
          round--;
          continue;
        }
      }

      telemetry.commitRound(message.usage?.output);
      finalStopReason = message.stopReason;

      if (message.stopReason === "aborted") {
        finalizeTurn("aborted", finalText || roundText || fallbackPreToolText);
        return;
      }

      if (message.stopReason === "error") {
        throw new Error(message.errorMessage || "大模型请求失败，请检查模型配置或服务状态");
      }

      transcript.push({ message });
      if (calculateUsageContextTokens(message.usage) > 0) {
        usageInvalidatedByCompaction = false;
      }
      emitContextUsage(false);

      const toolCalls = message.content.filter(
        (block): block is ToolCall => block.type === "toolCall",
      );

      if (toolCalls.length === 0) {
        const rawBlocks = message.content
          .filter((b): b is { type: "text"; text: string } => b.type === "text")
          .map((b) => b.text)
          .join("");
        const cleanBlocks = stripInlineThinkTags(rawBlocks);
        finalText = roundText.trim() || cleanBlocks || fallbackPreToolText;
        break;
      }

      if (roundText.trim().length > 0) {
        fallbackPreToolText += (fallbackPreToolText ? "\n\n" : "") + roundText.trim();
      }

      for (let tcIdx = 0; tcIdx < toolCalls.length; tcIdx++) {
        const tc = toolCalls[tcIdx]!;
        signal?.throwIfAborted();
        const callId = tc.id || `tc_${round}_${tcIdx}`;
        const input = (tc.arguments ?? {}) as Record<string, unknown>;
        if (!announcedToolIds.has(callId)) {
          announcedToolIds.add(callId);
          emit({
            type: "tool_start",
            turnId: req.turnId,
            toolCallId: callId,
            toolName: tc.name,
            input,
          });
        }

        const t0 = Date.now();
        let toolText = "";
        let rawToolText = "";
        let isError = false;
        if (tc.argumentsError) {
          toolText = `工具调用参数 JSON 格式无效，请修正后重试: ${tc.argumentsError}`;
          rawToolText = toolText;
          isError = true;
        } else {
          try {
            const res = await toolSession.callTool(tc.name, input, signal);
            toolText = res.text;
            rawToolText = res.rawText;
            isError = res.isError;
          } catch (err) {
            if (signal?.aborted) {
              throw err;
            }
            toolText = err instanceof Error ? err.message : String(err);
            rawToolText = toolText;
            isError = true;
          }
        }
        const durationMs = Date.now() - t0;
        const addedCitations = isError ? [] : citations.addFromToolResult(tc.name, rawToolText);

        emit({
          type: "tool_result",
          turnId: req.turnId,
          toolCallId: callId,
          toolName: tc.name,
          input,
          content: toolText,
          isError,
          durationMs,
          citations: addedCitations,
        });

        const toolMsg: ToolResultMessage = {
          role: "toolResult",
          toolCallId: callId,
          toolName: tc.name,
          content: [{ type: "text", text: toolText }],
          isError,
          timestamp: Date.now(),
          durationMs,
        };
        transcript.push({ message: toolMsg });
      }

      emitContextUsage(false);
      if (round + 1 < MAX_AGENT_ROUNDS) {
        await maybeCompact(false);
      }
    }

    if (!finalText.trim()) {
      finalText =
        fallbackPreToolText.trim() ||
        "已达到本轮最大检索步数，未能生成完整总结。您可以缩小范围或继续追问以获取结论。";
    }
    finalizeTurn(finalStopReason, finalText);
  } catch (err) {
    if (signal?.aborted) {
      finalizeTurn("aborted", finalText || latestRoundText || fallbackPreToolText);
      return;
    }
    const msg = err instanceof Error ? err.message : String(err);
    emit({
      type: "error",
      turnId: req.turnId,
      error: msg,
    });
  } finally {
    if (ownsToolSession) {
      await toolSession.close();
    }
  }
}
