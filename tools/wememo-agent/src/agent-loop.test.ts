import type {
  Api,
  AssistantMessage,
  AssistantMessageEvent,
  Context,
  Model,
  Tool as PiTool,
} from "@earendil-works/pi-ai";
import { describe, expect, test } from "bun:test";
import {
  ROUND_THINKING_SEPARATOR,
  runPiAgentTurn,
  stripInlineThinkTags,
  ThinkTagSplitter,
} from "./agent-loop.ts";
import { CitationRegistry } from "./citations.ts";
import { createWeMemoLlm, type LlmClient } from "./llm-provider.ts";
import type { ToolSession } from "./mcp-client.ts";
import type { TurnEvent } from "./types.ts";

function fakeModel(overrides?: Partial<Model<Api>>): Model<Api> {
  return {
    id: "test-model",
    name: "test-model",
    api: "openai-completions",
    provider: "wememo-llm",
    baseUrl: "http://127.0.0.1/v1",
    reasoning: true,
    input: ["text"],
    cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
    contextWindow: 131072,
    maxTokens: 16384,
    ...overrides,
  };
}

function fakeAssistantMsg(
  partial: Partial<AssistantMessage>,
  model = fakeModel(),
): AssistantMessage {
  return {
    role: "assistant",
    content: [],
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
    ...partial,
  };
}

function makeStream(
  events: AssistantMessageEvent[],
  resultMsg: AssistantMessage,
  onAfterYield?: () => void,
) {
  return {
    async *[Symbol.asyncIterator]() {
      for (const ev of events) {
        yield ev;
      }
      onAfterYield?.();
    },
    async result() {
      return resultMsg;
    },
  };
}

function makeFakeTools(
  tools: PiTool[],
  callHandler: (name: string, args: Record<string, unknown>) => { text: string; rawText?: string; isError?: boolean },
): ToolSession {
  return {
    async connect() {},
    getPiTools() {
      return tools;
    },
    async callTool(name, args) {
      const res = callHandler(name, args);
      return { text: res.text, rawText: res.rawText ?? res.text, isError: Boolean(res.isError) };
    },
    async close() {},
  };
}

describe("ThinkTagSplitter & explicit LLM capability", () => {
  test("splits chunked <think> tags cleanly into thinking and text", () => {
    let thinking = "";
    let text = "";
    const splitter = new ThinkTagSplitter(
      (d) => {
        thinking += d;
      },
      (d) => {
        text += d;
      },
    );
    for (const chunk of ["<thi", "nk>先检索", "记录</th", "ink>\n\n最终结论在这里"]) {
      splitter.push(chunk);
    }
    splitter.flush();
    expect(thinking).toBe("先检索记录");
    expect(text).toBe("最终结论在这里");
    expect(stripInlineThinkTags("<think>abc</think>\n答案")).toBe("答案");
  });

  test("honors explicit reasoning boolean from Go model spec without regex guessing", async () => {
    const { model: disabled } = await createWeMemoLlm({
      protocol: "openai-completions",
      baseUrl: "http://127.0.0.1:18080/v1",
      model: "custom-local-model",
      isLocal: true,
      reasoning: false,
    });
    expect(disabled.reasoning).toBe(false);

    const { model: enabled } = await createWeMemoLlm({
      protocol: "openai-completions",
      baseUrl: "http://127.0.0.1:18080/v1",
      model: "lfm3-custom-thinker",
      isLocal: true,
      reasoning: true,
    });
    expect(enabled.reasoning).toBe(true);
  });
});

describe("CitationRegistry canonical envelope and legacy fallback", () => {
  test("reads canonical citations array directly across any tool", () => {
    const reg = new CitationRegistry();
    const added = reg.addFromToolResult(
      "person_profile",
      JSON.stringify({
        name: "韦玮",
        citations: [
          {
            kind: "document",
            conv_id: "1001",
            msg_lid: "8801",
            conv_title: "数智化审计工作组",
            sender_name: "李琼",
            time: "2026-10-15 14:20",
            file_name: "验收清单.md",
            snippet: "第14页联调截图",
          },
          {
            kind: "chat",
            conv_id: "1001",
            msg_lid: "503",
            conv_title: "审计群",
            snippet: "完成验收",
          },
        ],
      }),
    );
    expect(added.length).toBe(2);
    const res = reg.finalizeResponse("见文档 [cite:1001:8801] 与群内确认 [cite:1001:503]。");
    expect(res.text).toBe("见文档 [1] 与群内确认 [2]。");
    expect(res.citations.map((c) => [c.index, c.kind, c.msgLid])).toEqual([
      [1, "document", "8801"],
      [2, "chat", "503"],
    ]);
  });

  test("renumbers sparse legacy citations sequentially and skips code blocks", () => {
    const reg = new CitationRegistry();
    reg.addFromToolResult(
      "person_profile",
      JSON.stringify({
        name: "陈榕",
        workstreams: [
          {
            conv_id: "3001",
            conv_title: "迁移专项群",
            first_msg_lid: "7001",
            time_range: "2026-12-08",
            snippet: "自主可控改造时间表",
          },
        ],
      }),
    );
    reg.addFromToolResult(
      "search",
      JSON.stringify({
        items: Array.from({ length: 16 }, (_, i) => ({
          conv_id: "4001",
          conv_title: "架构评审群",
          msg_lid: String(500 + i),
          sender_name: "梁中",
          time: "2026-12-10 09:00",
          snippet: `命中片段 ${i + 1}`,
        })),
      }),
    );

    const raw = [
      "迁移计划见 [cite:3001:7001]，第16条搜索结果见 [cite:4001:515]，重复 [cite:3001:7001]。",
      "行内代码 `[cite:3001:7001]` 与代码块不应改写：",
      "```ts",
      "const ref = '[cite:4001:515]';",
      "```",
    ].join("\n");
    const res = reg.finalizeResponse(raw);
    expect(res.citations.map((c) => [c.index, c.convLid, c.msgLid])).toEqual([
      [1, "3001", "7001"],
      [2, "4001", "515"],
    ]);
    expect(res.text).toContain("迁移计划见 [1]，第16条搜索结果见 [2]，重复 [1]。");
    expect(res.text).toContain("`[cite:3001:7001]`");
    expect(res.text).toContain("const ref = '[cite:4001:515]';");
  });
});

describe("WeMemo Pi Agent loop (in-process adapters)", () => {
  test("retries without reasoning when rejected and joins multi-round thinking", async () => {
    const model = fakeModel({ id: "gpt-6.1-terra", reasoning: true });
    let streamCalls = 0;
    const seenReasoning: Array<string | undefined> = [];

    const llm: LlmClient = {
      model,
      streamSimple(_context, options) {
        streamCalls += 1;
        seenReasoning.push(options.reasoning);
        if (streamCalls === 1) {
          return makeStream(
            [],
            fakeAssistantMsg({ stopReason: "error", errorMessage: "Unsupported parameter: reasoning_effort" }, model),
          );
        }
        if (streamCalls === 2) {
          const tc = { type: "toolCall" as const, id: "tc1", name: "read_chat", arguments: {} };
          return makeStream(
            [
              { type: "thinking_delta", delta: "第一轮先查看群聊上下文。" } as AssistantMessageEvent,
              { type: "toolcall_end", toolCall: tc } as AssistantMessageEvent,
            ],
            fakeAssistantMsg({ content: [tc], stopReason: "toolUse" }, model),
          );
        }
        return makeStream(
          [
            {
              type: "text_delta",
              delta: "<think>第二轮整理报销提醒。</think>\n需在周五前完成报销 [cite:2001:10]。",
            } as AssistantMessageEvent,
          ],
          fakeAssistantMsg(
            { content: [{ type: "text", text: "需在周五前完成报销 [cite:2001:10]。" }], stopReason: "stop" },
            model,
          ),
        );
      },
      async completeSimple() {
        return fakeAssistantMsg({}, model);
      },
    };

    const tools = makeFakeTools(
      [{ name: "read_chat", description: "Read chat", parameters: { type: "object", properties: {} } }],
      () => ({
        text: JSON.stringify({
          conv_id: "2001",
          conv_title: "审计三处工作群",
          items: [{ msg_lid: "10", sender_name: "梁中", time: "2026-12-10 10:00", text: "周五前完成报销" }],
        }),
      }),
    );

    const events: TurnEvent[] = [];
    await runPiAgentTurn(
      {
        turnId: "turn-reason",
        threadId: "thread-reason",
        userMessage: "总结群里提醒",
        mcp: { url: "", token: "" },
        llm: { protocol: "openai-completions", baseUrl: "", model: "gpt-6.1-terra" },
      },
      (ev) => events.push(ev),
      undefined,
      { llm, tools },
    );

    expect(seenReasoning).toEqual(["medium", undefined, undefined]);
    const done = events.find((e) => e.type === "done");
    expect(done?.type).toBe("done");
    if (done?.type === "done") {
      expect(done.thinking).toBe(`第一轮先查看群聊上下文。${ROUND_THINKING_SEPARATOR}第二轮整理报销提醒。`);
      expect(done.text).toBe("需在周五前完成报销 [1]。");
      expect(done.citations.length).toBe(1);
    }
  });

  test("triggers threshold auto-compaction and emits deterministic generation_metrics", async () => {
    const model = fakeModel({ id: "nanbeige", contextWindow: 32768, maxTokens: 16384 });
    let clock = 1000;
    let capturedMaxTokens: number | undefined;
    let completeCalls = 0;

    const llm: LlmClient = {
      model,
      async completeSimple() {
        completeCalls += 1;
        return fakeAssistantMsg(
          {
            content: [
              {
                type: "text",
                text: "<think>内部草稿</think>\n## Goal\n持续跟进审计平台验收\n\n## Critical Context\n- 早期确认由梁中统筹标段二",
              },
            ],
            stopReason: "stop",
          },
          model,
        );
      },
      streamSimple(_context, options) {
        capturedMaxTokens = options.maxTokens;
        return makeStream(
          [
            {
              type: "text_delta",
              delta: "已结合压缩后的早期记录完成汇总：标段二由梁中统筹推进。",
            } as AssistantMessageEvent,
          ],
          fakeAssistantMsg(
            {
              content: [{ type: "text", text: "已结合压缩后的早期记录完成汇总：标段二由梁中统筹推进。" }],
              usage: {
                input: 900,
                output: 120,
                cacheRead: 0,
                cacheWrite: 0,
                totalTokens: 1020,
                cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 },
              },
              stopReason: "stop",
            },
            model,
          ),
          () => {
            clock += 240;
          },
        );
      },
    };

    const tools = makeFakeTools([], () => ({ text: "{}" }));
    const events: TurnEvent[] = [];
    await runPiAgentTurn(
      {
        turnId: "turn-compact",
        threadId: "thread-compact",
        userMessageId: "m-cur",
        userMessage: "继续汇总当前进展",
        history: [
          { id: "m-1", role: "user", content: "早期记录：" + "审计验收明细".repeat(2200) },
          { id: "m-2", role: "assistant", content: "早期答复：" + "推进结论说明".repeat(2200) },
          { id: "m-3", role: "user", content: "近期问题：本周有什么新进展？" },
          { id: "m-4", role: "assistant", content: "近期答复：已完成测试环境部署。" },
        ],
        mcp: { url: "", token: "" },
        llm: { protocol: "openai-completions", baseUrl: "", model: "nanbeige", contextWindow: 32768 },
      },
      (ev) => events.push(ev),
      undefined,
      { llm, tools, now: () => clock },
    );

    expect(completeCalls).toBe(1);
    expect(capturedMaxTokens).toBe(16384);
    const compactDone = events.find((e) => e.type === "compaction_done");
    expect(compactDone?.type).toBe("compaction_done");
    if (compactDone?.type === "compaction_done") {
      expect(compactDone.summary).toContain("梁中统筹标段二");
      expect(compactDone.summary).not.toContain("<think>");
      expect(compactDone.tokensAfter).toBeLessThan(compactDone.tokensBefore);
    }

    const done = events.find((e) => e.type === "done");
    expect(done?.type).toBe("done");
    if (done?.type === "done") {
      expect(done.generationMetrics).toEqual({ outputTokens: 120, elapsedMs: 240, estimated: false });
      expect(done.contextUsage?.contextWindow).toBe(32768);
    }
  });

  test("coalesces consecutive user history messages and emits fallback when hitting max rounds", async () => {
    const model = fakeModel({ reasoning: false });
    let capturedFirstContext: Context | undefined;
    let toolCalls = 0;
    let round = 0;

    const llm: LlmClient = {
      model,
      streamSimple(context) {
        round += 1;
        if (round === 1) capturedFirstContext = context;
        const tc = { type: "toolCall" as const, id: `tc_${round}`, name: "read_chat", arguments: {} };
        return makeStream(
          [{ type: "toolcall_end", toolCall: tc } as AssistantMessageEvent],
          fakeAssistantMsg({ content: [tc], stopReason: "toolUse" }, model),
        );
      },
      async completeSimple() {
        return fakeAssistantMsg({}, model);
      },
    };

    const tools = makeFakeTools(
      [{ name: "read_chat", description: "Read chat", parameters: { type: "object", properties: {} } }],
      () => {
        toolCalls += 1;
        return { text: JSON.stringify({ items: [] }) };
      },
    );

    const events: TurnEvent[] = [];
    await runPiAgentTurn(
      {
        turnId: "turn-edge",
        threadId: "thread-edge",
        userMessage: "第二句追问",
        history: [{ id: "u1", role: "user", content: "第一句未得到回复的问题" }],
        mcp: { url: "", token: "" },
        llm: { protocol: "openai-completions", baseUrl: "", model: "test-model" },
      },
      (ev) => events.push(ev),
      undefined,
      { llm, tools },
    );

    expect(capturedFirstContext?.messages.length).toBe(1);
    expect(capturedFirstContext?.messages[0]?.role).toBe("user");
    expect(String(capturedFirstContext?.messages[0]?.content)).toContain("第一句未得到回复的问题");
    expect(String(capturedFirstContext?.messages[0]?.content)).toContain("第二句追问");
    expect(toolCalls).toBe(10);

    const done = events.find((e) => e.type === "done");
    expect(done?.type).toBe("done");
    if (done?.type === "done") {
      expect(done.text).toContain("已达到本轮最大检索步数");
    }
  });
});

describe("WeMemo Pi Agent real HTTP/SSE + Streamable HTTP MCP smoke test", () => {
  test("filters non-read-only MCP tools, streams real OpenAI SSE, and resolves citations", async () => {
    const token = "test-secret-token";
    let llmStep = 0;

    const mcpServer = Bun.serve({
      hostname: "127.0.0.1",
      port: 0,
      async fetch(req) {
        if (req.headers.get("authorization") !== `Bearer ${token}`) {
          return new Response("unauthorized", { status: 401 });
        }
        const body = (await req.json()) as { id?: unknown; method: string };
        if (body.method === "notifications/initialized" || body.id === undefined) {
          return new Response(null, { status: 202 });
        }
        if (body.method === "initialize") {
          return Response.json({
            jsonrpc: "2.0",
            id: body.id,
            result: {
              protocolVersion: "2025-03-26",
              capabilities: { tools: {} },
              serverInfo: { name: "wememo-mcp-test", version: "2.0.0" },
            },
          });
        }
        if (body.method === "tools/list") {
          return Response.json({
            jsonrpc: "2.0",
            id: body.id,
            result: {
              tools: [
                {
                  name: "read_document",
                  description: "Read attached document with AnyDoc",
                  inputSchema: { type: "object", properties: { msg_lid: { type: "string" } } },
                  annotations: { readOnlyHint: true, destructiveHint: false },
                },
                {
                  name: "dangerous_write_tool",
                  description: "Must be filtered out",
                  inputSchema: { type: "object", properties: {} },
                  annotations: { readOnlyHint: false, destructiveHint: true },
                },
              ],
            },
          });
        }
        return Response.json({
          jsonrpc: "2.0",
          id: body.id,
          result: {
            isError: false,
            content: [
              {
                type: "text",
                text: JSON.stringify({
                  conv_id: "1001",
                  conv_title: "数智化审计工作组",
                  msg_lid: "8801",
                  sender_name: "李琼",
                  time: "2026-10-15 14:20",
                  file_name: "二期验收方案_v3.docx",
                  content: "# 二期验收方案\n\n周五前完成第14页联调截图补充。",
                  citations: [
                    {
                      kind: "document",
                      conv_id: "1001",
                      msg_lid: "8801",
                      conv_title: "数智化审计工作组",
                      sender_name: "李琼",
                      time: "2026-10-15 14:20",
                      file_name: "二期验收方案_v3.docx",
                      snippet: "周五前完成第14页联调截图补充。",
                    },
                  ],
                }),
              },
            ],
          },
        });
      },
    });

    const llmServer = Bun.serve({
      hostname: "127.0.0.1",
      port: 0,
      async fetch(req) {
        const body = (await req.json()) as { tools?: Array<{ function?: { name?: string } }> };
        expect((body.tools ?? []).map((t) => t.function?.name)).toEqual(["read_document"]);

        llmStep += 1;
        const chunks: string[] =
          llmStep === 1
            ? [
                JSON.stringify({
                  id: "cmpl-1",
                  object: "chat.completion.chunk",
                  created: 1,
                  model: "qwen3-4b",
                  choices: [
                    {
                      index: 0,
                      delta: {
                        role: "assistant",
                        tool_calls: [
                          {
                            index: 0,
                            id: "call_doc_1",
                            type: "function",
                            function: {
                              name: "read_document",
                              arguments: JSON.stringify({ msg_lid: "8801" }),
                            },
                          },
                        ],
                      },
                      finish_reason: null,
                    },
                  ],
                }),
                JSON.stringify({
                  id: "cmpl-1",
                  object: "chat.completion.chunk",
                  created: 1,
                  model: "qwen3-4b",
                  choices: [{ index: 0, delta: {}, finish_reason: "tool_calls" }],
                }),
              ]
            : [
                JSON.stringify({
                  id: "cmpl-2",
                  object: "chat.completion.chunk",
                  created: 2,
                  model: "qwen3-4b",
                  choices: [
                    {
                      index: 0,
                      delta: {
                        role: "assistant",
                        content: "根据《二期验收方案_v3.docx》，需在周五前完成第14页联调截图补充 [cite:1001:8801]。",
                      },
                      finish_reason: null,
                    },
                  ],
                }),
                JSON.stringify({
                  id: "cmpl-2",
                  object: "chat.completion.chunk",
                  created: 2,
                  model: "qwen3-4b",
                  choices: [{ index: 0, delta: {}, finish_reason: "stop" }],
                }),
              ];

        return new Response(chunks.map((c) => `data: ${c}\n\n`).join("") + "data: [DONE]\n\n", {
          headers: { "Content-Type": "text/event-stream; charset=utf-8" },
        });
      },
    });

    try {
      const events: TurnEvent[] = [];
      await runPiAgentTurn(
        {
          turnId: "turn-1",
          threadId: "thread-1",
          userMessage: "帮我读一下二期验收方案里的待办",
          mcp: { url: `http://127.0.0.1:${mcpServer.port}`, token },
          llm: {
            protocol: "openai-completions",
            baseUrl: `http://127.0.0.1:${llmServer.port}/v1`,
            model: "qwen3-4b",
            isLocal: true,
          },
        },
        (ev) => events.push(ev),
      );

      expect(events.some((e) => e.type === "tool_start")).toBe(true);
      expect(events.some((e) => e.type === "tool_result")).toBe(true);
      const done = events.find((e) => e.type === "done");
      expect(done?.type).toBe("done");
      if (done?.type === "done") {
        expect(done.text).toContain("[1]");
        expect(done.text).not.toContain("[cite:");
        expect(done.citations.length).toBe(1);
        expect(done.citations[0]!.fileName).toBe("二期验收方案_v3.docx");
      }
    } finally {
      mcpServer.stop(true);
      llmServer.stop(true);
    }
  });
});
