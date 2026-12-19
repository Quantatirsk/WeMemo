import { describe, expect, test } from "bun:test";
import type { Api, AssistantMessage, Context, Message, Model } from "@earendil-works/pi-ai";
import type { LlmClient } from "./llm-provider.ts";
import {
  buildContextWithCompaction,
  compactTranscript,
  estimateContextTokens,
  estimateTextTokens,
  findCutPoint,
  resolveCompactionSettings,
  serializeConversation,
  shouldCompact,
  type TrackedMessage,
} from "./compaction.ts";

function makeAssistant(text: string, opts?: { output?: number; total?: number; toolCallId?: string }): AssistantMessage {
  const content: AssistantMessage["content"] = [];
  if (text) content.push({ type: "text", text });
  if (opts?.toolCallId) {
    content.push({
      type: "toolCall",
      id: opts.toolCallId,
      name: "search",
      arguments: { query: "项目复盘" },
    });
  }
  return {
    role: "assistant",
    content,
    api: "openai-completions",
    provider: "wememo-llm",
    model: "test-model",
    usage: {
      input: opts?.total ? opts.total - (opts.output ?? 0) : 0,
      output: opts?.output ?? 0,
      cacheRead: 0,
      cacheWrite: 0,
      totalTokens: opts?.total ?? 0,
      cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 },
    },
    stopReason: "stop",
    timestamp: Date.now(),
  };
}

function makeUser(text: string): Message {
  return { role: "user", content: text, timestamp: Date.now() };
}

function makeToolResult(id: string, text: string): Message {
  return {
    role: "toolResult",
    toolCallId: id,
    toolName: "search",
    content: [{ type: "text", text }],
    isError: false,
    timestamp: Date.now(),
  };
}

describe("compaction", () => {
  test("estimateTextTokens is CJK-aware", () => {
    // 4 Chinese characters ≈ 4 tokens; 16 ASCII characters ≈ 4 tokens
    expect(estimateTextTokens("企微拾光")).toBe(4);
    expect(estimateTextTokens("abcdefghijklmnop")).toBe(4);
  });

  test("shouldCompact matches Pi Coding Agent reserve threshold", () => {
    const settings = resolveCompactionSettings(131_072, 16_384);
    expect(settings.reserveTokens).toBe(32_768);
    expect(settings.keepRecentTokens).toBe(20_000);
    // Threshold = 131_072 - 32_768 = 98_304
    expect(shouldCompact(98_304, 131_072, settings)).toBe(false);
    expect(shouldCompact(98_305, 131_072, settings)).toBe(true);
  });

  test("findCutPoint never cuts on toolResult and aligns to valid message boundaries", () => {
    const entries: TrackedMessage[] = [
      { id: "m1", message: makeUser("第一轮问题 " + "甲".repeat(500)) },
      { id: "m2", message: makeAssistant("第一轮回答 " + "乙".repeat(500)) },
      { id: "m3", message: makeUser("第二轮问题") },
      { message: makeAssistant("", { toolCallId: "tc1" }) },
      { message: makeToolResult("tc1", "工具返回大量内容 " + "丙".repeat(1200)) },
    ];

    // Keep recent ~800 tokens -> toolResult alone exceeds 800, so cutPoint must step to its
    // preceding assistant toolCall (index 3), NOT the toolResult (index 4).
    const cut = findCutPoint(entries, 800);
    expect(cut).not.toBeNull();
    expect(cut!.firstKeptIndex).toBe(3);
    expect(cut!.isSplitTurn).toBe(true);
    expect(cut!.turnStartIndex).toBe(2);
  });

  test("serializeConversation omits thinking blocks and truncates oversized tool results", () => {
    const bigToolText = "x".repeat(3000);
    const msgs: Message[] = [
      makeUser("查一下文档"),
      {
        ...makeAssistant("好的", { toolCallId: "tc1" }),
        content: [
          { type: "thinking", thinking: "秘密内部思考不应进入摘要" },
          { type: "text", text: "好的" },
          { type: "toolCall", id: "tc1", name: "read_document", arguments: { msg_lid: "100" } },
        ],
      },
      makeToolResult("tc1", bigToolText),
    ];

    const out = serializeConversation(msgs);
    expect(out).not.toContain("秘密内部思考不应进入摘要");
    expect(out).toContain("[User]: 查一下文档");
    expect(out).toContain("read_document");
    expect(out).toContain("[... 1000 more characters truncated]");
  });

  test("compactTranscript summarizes old turns, preserves recent turns, and emits persistFirstKeptMsgId", async () => {
    const entries: TrackedMessage[] = [
      { id: "u1", message: makeUser("早期问题：" + "讨论内容".repeat(400)) },
      { id: "a1", message: makeAssistant("早期结论：梁中负责标段二验收。" + "细节".repeat(400)) },
      { id: "u2", message: makeUser("中期问题：" + "更多记录".repeat(400)) },
      { id: "a2", message: makeAssistant("中期结论：12月10日提交材料。" + "说明".repeat(400)) },
      { id: "u3", message: makeUser("最新问题：请汇总未闭环待办") },
    ];

    let capturedPrompt = "";
    const fakeModel = {
      id: "test-model",
      api: "openai-completions",
      provider: "wememo-llm",
      contextWindow: 8192,
      maxTokens: 2048,
    } as Model<Api>;

    const fakeLlm: LlmClient = {
      model: fakeModel,
      streamSimple() {
        throw new Error("unused");
      },
      async completeSimple(ctx: Context) {
        const first = ctx.messages[0];
        if (first && first.role === "user" && Array.isArray(first.content)) {
          capturedPrompt = first.content.map((b) => (b.type === "text" ? b.text : "")).join("");
        }
        return makeAssistant("## Goal\n汇总待办\n\n## Critical Context\n- 梁中负责标段二验收", {
          output: 80,
          total: 2000,
        });
      },
    };

    const before = estimateContextTokens("sys", entries).tokens;
    const outcome = await compactTranscript({
      llm: fakeLlm,
      systemPrompt: "sys",
      entries,
      previousSummary: "## Goal\n旧目标",
      settings: { enabled: true, reserveTokens: 2048, keepRecentTokens: 1200 },
      tokensBefore: before,
    });

    expect(outcome).not.toBeNull();
    expect(capturedPrompt).toContain("<previous-summary>");
    expect(capturedPrompt).toContain("旧目标");
    expect(capturedPrompt).toContain("早期问题");
    expect(capturedPrompt).not.toContain("中期问题");
    expect(outcome!.summary).toContain("梁中负责标段二验收");
    // u3 (~17 tok) + a2 (~820 tok) < 1200, adding u2 (~1610 tok) >= 1200 -> cut at u2 (keeping u2, a2, u3).
    expect(outcome!.persistFirstKeptMsgId).toBe("u2");
    expect(outcome!.keptEntries.map((e) => e.id)).toEqual(["u2", "a2", "u3"]);
    expect(outcome!.tokensAfter).toBeLessThan(outcome!.tokensBefore);

    // Normal user-boundary compaction injects summary into systemPrompt so no consecutive user msgs occur.
    const nextCtx = buildContextWithCompaction("BASE_SYS", outcome!.keptEntries, undefined, outcome!.summary);
    expect(nextCtx.systemPrompt).toContain("梁中负责标段二验收");
    expect(nextCtx.messages).toHaveLength(3);
    expect(nextCtx.messages[0]!.role).toBe("user");
  });
});
