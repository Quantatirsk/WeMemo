import { describe, expect, test } from "bun:test";

import type {
  AssistantConfig,
  AssistantProbeResp,
  AssistantStatus,
  Citation,
  ContextBinding,
  Message,
  ModelInstallProgress,
  SendMessageReq,
  SendMessageResp,
  StreamEvent,
  Thread,
  ThreadSummary,
} from "../mygo";
import {
  applyStreamEventToMessage,
  createAssistantSessionStore,
  type AssistantBackendPort,
} from "./assistantStore";

const SAMPLE_CITE: Citation = {
  index: 1,
  kind: "chat",
  convLid: "1001",
  msgLid: "9001",
  convTitle: "产品评审群",
  senderName: "张伟",
  timeText: "2026-12-10 10:00",
  snippet: "本周五发布",
};

function makeAssistantMessage(overrides: Partial<Message> = {}): Message {
  return {
    id: "m-asst-1",
    role: "assistant",
    content: "",
    createdAt: 1700000000,
    ...overrides,
  };
}

function makeStatus(overrides: Partial<AssistantStatus> = {}): AssistantStatus {
  return {
    ready: true,
    sidecarReady: true,
    mode: "local",
    activeModelLabel: "LFM3-1.7B",
    config: {
      mode: "local",
      localModelTier: "lfm3-1.7b",
      localModelDir: "",
      cloudProtocol: "openai-completions",
      cloudBaseUrl: "",
      cloudApiKey: "",
      cloudModel: "",
    },
    runtimeInstalled: true,
    localSupported: true,
    localRunning: true,
    localModels: [],
    install: {
      running: false,
      stage: "idle",
      stageLabel: "",
      tier: "",
      percent: 0,
      bytesDone: 0,
      bytesTotal: 0,
      speedBps: 0,
    },
    ...overrides,
  };
}

function createFakeAssistantPort(initialStatus = makeStatus()) {
  let streamCb: ((ev: StreamEvent) => void) | null = null;
  let installCb: ((prog: ModelInstallProgress) => void) | null = null;
  let streamSubCount = 0;
  let installSubCount = 0;

  let currentStatus = initialStatus;
  const threads = new Map<string, Thread>();
  const sentReqs: SendMessageReq[] = [];
  const abortedTurns: string[] = [];
  let pendingSend: {
    resolve: (resp: SendMessageResp) => void;
    reject: (err: unknown) => void;
  } | null = null;
  let deferNextSend = false;
  let turnSeq = 0;

  const port: AssistantBackendPort = {
    async status() {
      return currentStatus;
    },
    async saveConfig(cfg: AssistantConfig) {
      currentStatus = { ...currentStatus, config: cfg };
      return currentStatus;
    },
    async probeConfig(): Promise<AssistantProbeResp> {
      return { ok: true, latencyMs: 12, model: "LFM3-1.7B" };
    },
    async startModelInstall() {},
    async cancelModelInstall() {},
    async deleteLocalModel() {
      return currentStatus;
    },
    async listThreads(): Promise<ThreadSummary[]> {
      return Array.from(threads.values()).map((t) => ({
        id: t.id,
        title: t.title,
        preview: t.messages[t.messages.length - 1]?.content ?? "",
        createdAt: t.createdAt,
        updatedAt: t.updatedAt,
        messageCount: t.messages.length,
      }));
    },
    async getThread(threadId: string) {
      const t = threads.get(threadId);
      if (!t) throw new Error(`thread not found: ${threadId}`);
      return structuredClone(t);
    },
    async deleteThread(threadId: string) {
      threads.delete(threadId);
    },
    async updateThreadBindings(threadId: string, bindings: ContextBinding[]) {
      const t = threads.get(threadId);
      if (!t) throw new Error("missing");
      t.bindings = bindings;
      return structuredClone(t);
    },
    async sendMessage(req: SendMessageReq): Promise<SendMessageResp> {
      sentReqs.push(req);
      turnSeq += 1;
      const resp: SendMessageResp = {
        threadId: req.threadId || `t-${turnSeq}`,
        turnId: `turn-${turnSeq}`,
        userMessageId: `u-${turnSeq}`,
        assistantMessageId: `a-${turnSeq}`,
      };
      if (deferNextSend) {
        deferNextSend = false;
        return new Promise((resolve, reject) => {
          pendingSend = { resolve: (r) => resolve(r), reject };
          // Stash default resp so test can resolve with it
          (pendingSend as { defaultResp?: SendMessageResp }).defaultResp = resp;
        });
      }
      return resp;
    },
    async abortTurn(turnId: string) {
      abortedTurns.push(turnId);
    },
    onStream(cb) {
      streamSubCount += 1;
      streamCb = cb;
      return () => {
        if (streamCb === cb) streamCb = null;
      };
    },
    onModelInstall(cb) {
      installSubCount += 1;
      installCb = cb;
      return () => {
        if (installCb === cb) installCb = null;
      };
    },
  };

  return {
    port,
    threads,
    sentReqs,
    abortedTurns,
    get streamSubCount() {
      return streamSubCount;
    },
    get installSubCount() {
      return installSubCount;
    },
    setStatus(next: AssistantStatus) {
      currentStatus = next;
    },
    emitStream(ev: StreamEvent) {
      streamCb?.(ev);
    },
    emitInstall(prog: ModelInstallProgress) {
      installCb?.(prog);
    },
    deferNextSend() {
      deferNextSend = true;
    },
    resolvePendingSend(override?: SendMessageResp) {
      const p = pendingSend as
        | {
            resolve: (r: SendMessageResp) => void;
            defaultResp?: SendMessageResp;
          }
        | null;
      pendingSend = null;
      p?.resolve(override ?? p.defaultResp!);
    },
  };
}

describe("applyStreamEventToMessage", () => {
  test("accumulates tool activity, thinking, text, and clears uncited candidates on done", () => {
    let msg = makeAssistantMessage();
    msg = applyStreamEventToMessage(msg, {
      type: "tool_start",
      threadId: "t1",
      turnId: "turn1",
      messageId: "m-asst-1",
      toolCallId: "tc1",
      toolName: "search",
      toolInput: { query: "发布" },
    });
    expect(msg.activities?.length).toBe(1);
    expect(msg.activities?.[0]?.status).toBe("running");

    msg = applyStreamEventToMessage(msg, {
      type: "tool_result",
      threadId: "t1",
      turnId: "turn1",
      messageId: "m-asst-1",
      toolCallId: "tc1",
      toolName: "search",
      toolOutput: '{"count":1}',
      citations: [SAMPLE_CITE],
    });
    expect(msg.activities?.[0]?.status).toBe("completed");
    expect(msg.citations?.length).toBe(1);

    msg = applyStreamEventToMessage(msg, {
      type: "done",
      threadId: "t1",
      turnId: "turn1",
      messageId: "m-asst-1",
      text: "目前没有找到确切结论。",
      stopReason: "stop",
    });
    expect(msg.content).toBe("目前没有找到确切结论。");
    expect(msg.citations).toEqual([]);
    expect(msg.stopReason).toBe("stop");
  });

  test("preserves streamed citations when aborted without finalized text", () => {
    const initial = makeAssistantMessage({
      content: "正在分析",
      citations: [SAMPLE_CITE],
    });
    const aborted = applyStreamEventToMessage(initial, {
      type: "done",
      threadId: "t1",
      turnId: "turn1",
      messageId: "m-asst-1",
      stopReason: "aborted",
    });
    expect(aborted.stopReason).toBe("aborted");
    expect(aborted.content).toBe("正在分析");
    expect(aborted.citations).toEqual([SAMPLE_CITE]);
  });
});

describe("AssistantSessionStore", () => {
  test("maintains a single shared event subscription across all slots and surfaces", async () => {
    const fake = createFakeAssistantPort();
    const store = createAssistantSessionStore(fake.port, { flushIntervalMs: 0 });
    const unsub1 = store.subscribeSlot("main", () => {});
    const unsub2 = store.subscribeSlot("chatCopilot", () => {});
    const unsub3 = store.subscribeGlobal(() => {});

    expect(fake.streamSubCount).toBe(1);
    expect(fake.installSubCount).toBe(1);

    unsub1();
    unsub2();
    unsub3();
    store.dispose();
  });

  test("buffers early stream events arriving before sendMessage RPC resolves and deduplicates seq", async () => {
    const fake = createFakeAssistantPort();
    const store = createAssistantSessionStore(fake.port, { flushIntervalMs: 0 });
    await store.refreshStatus();

    fake.deferNextSend();
    const sendPromise = store.sendMessage("main", "总结本周进度");

    // Stream events arrive while RPC is still in flight.
    fake.emitStream({
      type: "text_delta",
      threadId: "t-1",
      turnId: "turn-1",
      messageId: "a-1",
      seq: 1,
      delta: "第一段",
    });
    fake.emitStream({
      type: "text_delta",
      threadId: "t-1",
      turnId: "turn-1",
      messageId: "a-1",
      seq: 2,
      delta: "第二段",
    });

    fake.resolvePendingSend();
    const res = await sendPromise;
    expect(res.kind).toBe("sent");

    // Duplicate seq=2 must be ignored.
    fake.emitStream({
      type: "text_delta",
      threadId: "t-1",
      turnId: "turn-1",
      messageId: "a-1",
      seq: 2,
      delta: "重复文本",
    });

    const snap = store.getSlotSnapshot("main");
    expect(snap.thread?.id).toBe("t-1");
    expect(snap.thread?.messages[1]?.content).toBe("第一段第二段");
    expect(snap.isStreaming).toBe(true);

    fake.emitStream({
      type: "done",
      threadId: "t-1",
      turnId: "turn-1",
      messageId: "a-1",
      seq: 3,
      text: "第一段第二段",
      stopReason: "stop",
    });
    expect(store.getSlotSnapshot("main").isStreaming).toBe(false);
    store.dispose();
  });

  test("coalesces rapid deltas across 40ms wave and flushes immediately on tool/done events", async () => {
    const fake = createFakeAssistantPort();
    const store = createAssistantSessionStore(fake.port, { flushIntervalMs: 40 });
    await store.refreshStatus();

    let notifications = 0;
    const unsub = store.subscribeSlot("main", () => {
      notifications += 1;
    });

    await store.sendMessage("main", "查一下方案");
    const baseline = notifications;

    fake.emitStream({
      type: "text_delta",
      threadId: "t-1",
      turnId: "turn-1",
      messageId: "a-1",
      seq: 1,
      delta: "A",
    });
    fake.emitStream({
      type: "text_delta",
      threadId: "t-1",
      turnId: "turn-1",
      messageId: "a-1",
      seq: 2,
      delta: "B",
    });
    // Still coalesced in pending buffer before 40ms timer fires.
    expect(notifications).toBe(baseline);

    // Non-delta event flushes buffered text first in order.
    fake.emitStream({
      type: "tool_start",
      threadId: "t-1",
      turnId: "turn-1",
      messageId: "a-1",
      seq: 3,
      toolCallId: "tc1",
      toolName: "search",
    });
    const msg = store.getSlotSnapshot("main").thread?.messages[1];
    expect(msg?.content).toBe("AB");
    expect(msg?.activities?.length).toBe(1);

    unsub();
    store.dispose();
  });

  test("splices history on retryMessage and mirrors live stream across pinned split-view slots", async () => {
    const fake = createFakeAssistantPort();
    fake.threads.set("t-10", {
      id: "t-10",
      title: "历史讨论",
      messages: [
        { id: "u-1", role: "user", content: "问题1", createdAt: 1 },
        { id: "a-1", role: "assistant", content: "旧回答", createdAt: 2 },
      ],
      createdAt: 1,
      updatedAt: 2,
    });
    const store = createAssistantSessionStore(fake.port, { flushIntervalMs: 0 });
    await store.refreshStatus();

    await store.promoteToMain("t-10");
    await store.pinExternalThread("chatCopilot", "t-10");

    expect(store.getSlotSnapshot("main").thread?.id).toBe("t-10");
    expect(store.getSlotSnapshot("chatCopilot").pinnedSource).toBe("external");

    // Retrying from chatCopilot replaces old assistant message and streams to BOTH slots.
    await store.retryMessage("chatCopilot", "a-1");
    expect(fake.sentReqs[0]?.replaceMessageId).toBe("a-1");

    fake.emitStream({
      type: "text_delta",
      threadId: "t-10",
      turnId: "turn-1",
      messageId: "a-1",
      seq: 1,
      delta: "新回答",
    });

    expect(store.getSlotSnapshot("chatCopilot").thread?.messages.length).toBe(2);
    expect(store.getSlotSnapshot("chatCopilot").thread?.messages[1]?.content).toBe("新回答");
    expect(store.getSlotSnapshot("main").thread?.messages[1]?.content).toBe("新回答");
    store.dispose();
  });

  test("preserves thread on citation jump, resets on manual conversation switch, and respects pinned source", async () => {
    const fake = createFakeAssistantPort();
    const store = createAssistantSessionStore(fake.port, { flushIntervalMs: 0 });
    await store.refreshStatus();

    const convA: ContextBinding = { kind: "conv", id: "100", convLid: "100", label: "群A" };
    const convB: ContextBinding = { kind: "conv", id: "200", convLid: "200", label: "群B" };
    const convC: ContextBinding = { kind: "conv", id: "300", convLid: "300", label: "群C" };

    store.syncDefaultBinding("chatCopilot", convA);
    await store.sendMessage("chatCopilot", "问群A");
    expect(store.getSlotSnapshot("chatCopilot").thread?.id).toBe("t-1");

    // Clicking a citation pointing to convB marks the jump so switching to convB keeps the thread.
    store.markCitationJump("chatCopilot", "200");
    store.syncDefaultBinding("chatCopilot", convB);
    expect(store.getSlotSnapshot("chatCopilot").thread?.id).toBe("t-1");

    // Manual switch to convC resets the unpinned slot to convC.
    store.syncDefaultBinding("chatCopilot", convC);
    expect(store.getSlotSnapshot("chatCopilot").thread).toBe(null);
    expect(store.getSlotSnapshot("chatCopilot").bindings).toEqual([convC]);
    store.dispose();
  });

  test("flags modelSetupRequired when asking with unready model and updates shared status on install done", async () => {
    const fake = createFakeAssistantPort(makeStatus({ ready: false }));
    const store = createAssistantSessionStore(fake.port, { flushIntervalMs: 0 });

    const binding: ContextBinding = { kind: "topic", id: "1", label: "审计平台" };
    const res = await store.askWithBinding("knowledgeCopilot", "生成复盘", binding);
    expect(res.kind).toBe("needs_model_config");
    expect(store.getSlotSnapshot("knowledgeCopilot").modelSetupRequired).toBe(true);

    store.clearModelSetupRequired("knowledgeCopilot");
    expect(store.getSlotSnapshot("knowledgeCopilot").modelSetupRequired).toBe(false);

    // Simulate background model download completing -> store auto-refreshes shared status.
    fake.setStatus(makeStatus({ ready: true }));
    fake.emitInstall({
      running: false,
      stage: "done",
      stageLabel: "已完成",
      tier: "lfm3-1.7b",
      percent: 100,
      bytesDone: 100,
      bytesTotal: 100,
      speedBps: 0,
    });
    await Promise.resolve();
    await Promise.resolve();
    expect(store.getGlobalSnapshot().status?.ready).toBe(true);
    store.dispose();
  });
});
