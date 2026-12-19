import { useCallback, useSyncExternalStore } from "react";

import {
  AssistantService,
  events,
  type AssistantConfig,
  type AssistantProbeResp,
  type AssistantStatus,
  type Citation,
  type ContextBinding,
  type GenerationMetrics,
  type Message,
  type ModelInstallProgress,
  type SendMessageReq,
  type SendMessageResp,
  type StreamEvent,
  type Thread,
  type ThreadSummary,
  type ToolActivity,
} from "../mygo";

export type AssistantSlotId = "main" | "chatCopilot" | "knowledgeCopilot";
export type PinnedSource = "none" | "external" | "history";

const ALL_SLOTS: readonly AssistantSlotId[] = ["main", "chatCopilot", "knowledgeCopilot"];

export interface AssistantBackendPort {
  status(): Promise<AssistantStatus>;
  saveConfig(cfg: AssistantConfig): Promise<AssistantStatus>;
  probeConfig(cfg: AssistantConfig): Promise<AssistantProbeResp>;
  startModelInstall(tier: string): Promise<void>;
  cancelModelInstall(): Promise<void>;
  deleteLocalModel(tier: string): Promise<AssistantStatus>;
  listThreads(): Promise<ThreadSummary[]>;
  getThread(threadId: string): Promise<Thread>;
  deleteThread(threadId: string): Promise<void>;
  updateThreadBindings(threadId: string, bindings: ContextBinding[]): Promise<Thread>;
  sendMessage(req: SendMessageReq): Promise<SendMessageResp>;
  abortTurn(turnId: string): Promise<void>;
  onStream(cb: (ev: StreamEvent) => void): () => void;
  onModelInstall(cb: (prog: ModelInstallProgress) => void): () => void;
}

export interface AssistantSlotSnapshot {
  slot: AssistantSlotId;
  thread: Thread | null;
  bindings: ContextBinding[];
  defaultBinding: ContextBinding | null;
  pinnedSource: PinnedSource;
  activeTurnId: string | null;
  streamingMsgId: string | null;
  isStreaming: boolean;
  isCompacting: boolean;
  generationMetrics: GenerationMetrics | null;
  error: string;
  modelSetupRequired: boolean;
}

export interface AssistantGlobalSnapshot {
  status: AssistantStatus | null;
  installProgress: ModelInstallProgress | null;
  threads: ThreadSummary[];
}

export interface SendMessageOptions {
  title?: string;
  bindings?: ContextBinding[];
  forceNewThread?: boolean;
  replaceMessageId?: string;
}

export type SendResult =
  | { kind: "sent"; resp: SendMessageResp }
  | { kind: "needs_model_config" }
  | { kind: "ignored" };

function mergeCitations(prev: Citation[], added?: Citation[]): Citation[] {
  if (!added || added.length === 0) return prev;
  const map = new Map<string, Citation>();
  for (const c of prev) {
    map.set(`${c.convLid}:${c.msgLid}`, c);
  }
  for (const c of added) {
    map.set(`${c.convLid}:${c.msgLid}`, c);
  }
  return Array.from(map.values()).sort((a, b) => a.index - b.index);
}

export function applyStreamEventToMessage(msg: Message, ev: StreamEvent): Message {
  switch (ev.type) {
    case "start":
      return { ...msg, model: ev.model || msg.model };

    case "thinking_delta":
      return { ...msg, thinking: (msg.thinking ?? "") + (ev.delta ?? "") };

    case "tool_start": {
      const id = ev.toolCallId || `tool_${Date.now()}`;
      const list = msg.activities ? [...msg.activities] : [];
      if (!list.some((a) => a.toolCallId === id)) {
        list.push({
          id,
          toolCallId: id,
          toolName: ev.toolName ?? "",
          input: ev.toolInput,
          status: "running",
          timestamp: Date.now(),
        });
      }
      return { ...msg, activities: list };
    }

    case "tool_result": {
      const id = ev.toolCallId || "";
      const list: ToolActivity[] = msg.activities ? [...msg.activities] : [];
      const status = ev.isError ? "error" : "completed";
      const idx = list.findIndex((a) => a.toolCallId === id);
      if (idx >= 0) {
        list[idx] = {
          ...list[idx]!,
          output: ev.toolOutput ?? list[idx]!.output,
          status,
          isError: ev.isError,
          durationMs: ev.durationMs,
        };
      } else {
        list.push({
          id: id || `tool_${Date.now()}`,
          toolCallId: id,
          toolName: ev.toolName ?? "",
          input: ev.toolInput,
          output: ev.toolOutput,
          status,
          isError: ev.isError,
          durationMs: ev.durationMs,
          timestamp: Date.now(),
        });
      }
      return {
        ...msg,
        activities: list,
        citations: mergeCitations(msg.citations ?? [], ev.citations),
      };
    }

    case "text_delta":
      return { ...msg, content: (msg.content ?? "") + (ev.delta ?? "") };

    case "generation_metrics":
      return ev.generationMetrics
        ? { ...msg, generationMetrics: ev.generationMetrics }
        : msg;

    case "done": {
      const hasFinalText = ev.text !== undefined && ev.text !== "";
      // Go omits empty `citations: []` via omitempty; when finalized text is delivered with no citations,
      // clear accumulated raw tool_result candidates so uncited sources don't leak into the UI.
      const nextCitations =
        ev.citations !== undefined
          ? ev.citations
          : hasFinalText || ev.stopReason !== "aborted"
            ? []
            : msg.citations;
      return {
        ...msg,
        content: hasFinalText ? ev.text! : msg.content,
        thinking: ev.thinking !== undefined && ev.thinking !== "" ? ev.thinking : msg.thinking,
        citations: nextCitations,
        model: ev.model || msg.model,
        stopReason: ev.stopReason || "stop",
        durationMs: ev.durationMs ?? msg.durationMs,
        generationMetrics: ev.generationMetrics ?? msg.generationMetrics,
      };
    }

    case "error":
      return {
        ...msg,
        error: ev.error || "请求失败，请检查模型配置",
        stopReason: "error",
      };

    default:
      return msg;
  }
}

function bindingKeyOf(binding: ContextBinding | null): string {
  return binding ? `${binding.kind}:${binding.id}` : "";
}

function extractLatestMetrics(thread: Thread): GenerationMetrics | null {
  for (let i = (thread.messages?.length ?? 0) - 1; i >= 0; i--) {
    const m = thread.messages[i];
    if (m?.generationMetrics) return m.generationMetrics;
  }
  return null;
}

interface PendingDeltaBatch {
  threadId: string;
  messageId: string;
  text: string;
  thinking: string;
}

interface SlotInternalState {
  snapshot: AssistantSlotSnapshot;
  sending: boolean;
  inFlightSend: boolean;
  inFlightTargetThreadId: string;
  earlyEvents: StreamEvent[];
  lastAppliedTurnId: string;
  lastAppliedSeq: number;
  loadSeq: number;
  prevBindingKey: string;
  skipResetForConvLid: string | null;
  pendingDeltas: PendingDeltaBatch | null;
  flushTimer: ReturnType<typeof setTimeout> | null;
}

function makeInitialSlotState(slot: AssistantSlotId): SlotInternalState {
  return {
    snapshot: {
      slot,
      thread: null,
      bindings: [],
      defaultBinding: null,
      pinnedSource: "none",
      activeTurnId: null,
      streamingMsgId: null,
      isStreaming: false,
      isCompacting: false,
      generationMetrics: null,
      error: "",
      modelSetupRequired: false,
    },
    sending: false,
    inFlightSend: false,
    inFlightTargetThreadId: "",
    earlyEvents: [],
    lastAppliedTurnId: "",
    lastAppliedSeq: 0,
    loadSeq: 0,
    prevBindingKey: "",
    skipResetForConvLid: null,
    pendingDeltas: null,
    flushTimer: null,
  };
}

export interface AssistantSessionStoreOptions {
  flushIntervalMs?: number;
}

export class AssistantSessionStore {
  private readonly port: AssistantBackendPort;
  private readonly flushIntervalMs: number;
  private readonly slots: Record<AssistantSlotId, SlotInternalState>;
  private readonly slotListeners: Record<AssistantSlotId, Set<() => void>>;
  private readonly globalListeners = new Set<() => void>();
  private globalSnapshot: AssistantGlobalSnapshot = {
    status: null,
    installProgress: null,
    threads: [],
  };

  private subscribed = false;
  private unsubStream: (() => void) | null = null;
  private unsubInstall: (() => void) | null = null;
  private statusInflight: Promise<AssistantStatus | null> | null = null;
  private threadsInflight: Promise<ThreadSummary[]> | null = null;

  constructor(port: AssistantBackendPort, opts?: AssistantSessionStoreOptions) {
    this.port = port;
    this.flushIntervalMs = opts?.flushIntervalMs ?? 40;
    this.slots = {
      main: makeInitialSlotState("main"),
      chatCopilot: makeInitialSlotState("chatCopilot"),
      knowledgeCopilot: makeInitialSlotState("knowledgeCopilot"),
    };
    this.slotListeners = {
      main: new Set(),
      chatCopilot: new Set(),
      knowledgeCopilot: new Set(),
    };
  }

  private ensureSubscribed(): void {
    if (this.subscribed) return;
    this.subscribed = true;
    this.unsubStream = this.port.onStream((ev) => this.handleStreamEvent(ev));
    this.unsubInstall = this.port.onModelInstall((prog) => this.handleInstallProgress(prog));
  }

  dispose(): void {
    this.unsubStream?.();
    this.unsubInstall?.();
    this.unsubStream = null;
    this.unsubInstall = null;
    this.subscribed = false;
    for (const id of ALL_SLOTS) {
      this.discardPendingDeltas(this.slots[id]);
    }
  }

  subscribeGlobal = (listener: () => void): (() => void) => {
    this.ensureSubscribed();
    this.globalListeners.add(listener);
    return () => {
      this.globalListeners.delete(listener);
    };
  };

  getGlobalSnapshot = (): AssistantGlobalSnapshot => this.globalSnapshot;

  subscribeSlot(slot: AssistantSlotId, listener: () => void): () => void {
    this.ensureSubscribed();
    this.slotListeners[slot].add(listener);
    return () => {
      this.slotListeners[slot].delete(listener);
    };
  }

  getSlotSnapshot(slot: AssistantSlotId): AssistantSlotSnapshot {
    return this.slots[slot].snapshot;
  }

  private emitGlobal(patch: Partial<AssistantGlobalSnapshot>): void {
    this.globalSnapshot = { ...this.globalSnapshot, ...patch };
    for (const cb of this.globalListeners) {
      cb();
    }
  }

  private emitSlot(st: SlotInternalState, patch: Partial<AssistantSlotSnapshot>): void {
    const next: AssistantSlotSnapshot = { ...st.snapshot, ...patch };
    next.isStreaming = Boolean(next.activeTurnId || st.sending);
    st.snapshot = next;
    for (const cb of this.slotListeners[next.slot]) {
      cb();
    }
  }

  // ---------------------------------------------------------------------------
  // Shared Status, Model Config & Thread Directory
  // ---------------------------------------------------------------------------

  async refreshStatus(): Promise<AssistantStatus | null> {
    this.ensureSubscribed();
    if (this.statusInflight) return this.statusInflight;
    const req = this.port
      .status()
      .then((fresh) => {
        const curProg = this.globalSnapshot.installProgress;
        const nextInstall =
          curProg?.running && !fresh.install?.running
            ? fresh.install
            : curProg?.running
              ? curProg
              : fresh.install ?? null;
        this.emitGlobal({
          status: fresh,
          installProgress: nextInstall,
        });
        return fresh;
      })
      .catch(() => this.globalSnapshot.status)
      .finally(() => {
        if (this.statusInflight === req) {
          this.statusInflight = null;
        }
      });
    this.statusInflight = req;
    return req;
  }

  async saveConfig(cfg: AssistantConfig): Promise<AssistantStatus> {
    this.ensureSubscribed();
    const next = await this.port.saveConfig(cfg);
    this.emitGlobal({
      status: next,
      installProgress: this.globalSnapshot.installProgress?.running
        ? this.globalSnapshot.installProgress
        : next.install ?? null,
    });
    return next;
  }

  async probeConfig(cfg: AssistantConfig): Promise<AssistantProbeResp> {
    this.ensureSubscribed();
    return this.port.probeConfig(cfg);
  }

  async startModelInstall(tier: string): Promise<void> {
    this.ensureSubscribed();
    await this.port.startModelInstall(tier);
  }

  async cancelModelInstall(): Promise<void> {
    this.ensureSubscribed();
    await this.port.cancelModelInstall().catch(() => {});
  }

  async deleteLocalModel(tier: string): Promise<AssistantStatus> {
    this.ensureSubscribed();
    const next = await this.port.deleteLocalModel(tier);
    this.emitGlobal({
      status: next,
      installProgress: next.install ?? null,
    });
    return next;
  }

  async refreshThreads(): Promise<ThreadSummary[]> {
    this.ensureSubscribed();
    if (this.threadsInflight) return this.threadsInflight;
    const req = this.port
      .listThreads()
      .then((list) => {
        const next = list ?? [];
        this.emitGlobal({ threads: next });
        return next;
      })
      .catch(() => this.globalSnapshot.threads)
      .finally(() => {
        if (this.threadsInflight === req) {
          this.threadsInflight = null;
        }
      });
    this.threadsInflight = req;
    return req;
  }

  async deleteThread(threadId: string): Promise<void> {
    this.ensureSubscribed();
    await this.port.deleteThread(threadId).catch(() => {});
    for (const id of ALL_SLOTS) {
      const st = this.slots[id];
      if (st.snapshot.thread?.id === threadId) {
        this.resetSlotToDefault(id);
      }
    }
    await this.refreshThreads();
  }

  private handleInstallProgress(prog: ModelInstallProgress): void {
    const curStatus = this.globalSnapshot.status;
    this.emitGlobal({
      installProgress: prog,
      status: curStatus ? { ...curStatus, install: prog } : curStatus,
    });
    if (!prog.running && (prog.stage === "done" || prog.stage === "error" || prog.stage === "canceled")) {
      void this.refreshStatus();
    }
  }

  // ---------------------------------------------------------------------------
  // Slot Navigation & Pinning Transitions (replaces all nonce prop bags)
  // ---------------------------------------------------------------------------

  async selectThread(
    slot: AssistantSlotId,
    threadId: string,
    pinKind?: PinnedSource,
  ): Promise<Thread | null> {
    this.ensureSubscribed();
    const st = this.slots[slot];
    const reqSeq = ++st.loadSeq;
    this.discardPendingDeltas(st);
    const loaded = await this.port.getThread(threadId);
    if (reqSeq !== st.loadSeq) return loaded;

    this.applyLoadedThread(st, loaded, pinKind);
    return loaded;
  }

  async promoteToMain(threadId: string): Promise<Thread | null> {
    const loaded = await this.selectThread("main", threadId, "none");
    void this.refreshThreads();
    return loaded;
  }

  async pinExternalThread(slot: AssistantSlotId, threadId: string): Promise<Thread | null> {
    this.ensureSubscribed();
    const st = this.slots[slot];
    st.prevBindingKey = bindingKeyOf(st.snapshot.defaultBinding);
    this.emitSlot(st, { pinnedSource: "external", error: "" });
    try {
      return await this.selectThread(slot, threadId, "external");
    } catch {
      return null;
    }
  }

  clearExternalPin(slot: AssistantSlotId): void {
    const st = this.slots[slot];
    if (st.snapshot.pinnedSource !== "external") return;
    this.resetSlotToDefault(slot);
  }

  async refreshSlotIfIdle(slot: AssistantSlotId): Promise<void> {
    const st = this.slots[slot];
    const curId = st.snapshot.thread?.id;
    if (!curId || st.snapshot.isStreaming || st.inFlightSend) return;
    const seqBefore = st.loadSeq;
    try {
      const loaded = await this.port.getThread(curId);
      if (seqBefore !== st.loadSeq || st.snapshot.isStreaming || st.inFlightSend) return;
      this.applyLoadedThread(st, loaded, st.snapshot.pinnedSource);
    } catch {
      if (seqBefore === st.loadSeq && st.snapshot.thread?.id === curId) {
        this.resetSlotToDefault(slot);
      }
    }
  }

  syncDefaultBinding(slot: AssistantSlotId, nextDefault: ContextBinding | null): void {
    this.ensureSubscribed();
    const st = this.slots[slot];
    const nextKey = bindingKeyOf(nextDefault);
    if (nextKey === st.prevBindingKey) {
      if (st.snapshot.defaultBinding !== nextDefault) {
        this.emitSlot(st, { defaultBinding: nextDefault });
      }
      return;
    }
    st.prevBindingKey = nextKey;
    if (st.snapshot.pinnedSource !== "none") {
      this.emitSlot(st, { defaultBinding: nextDefault });
      return;
    }
    if (
      st.skipResetForConvLid &&
      nextDefault?.kind === "conv" &&
      nextDefault.id === st.skipResetForConvLid
    ) {
      st.skipResetForConvLid = null;
      this.emitSlot(st, { defaultBinding: nextDefault });
      return;
    }
    st.skipResetForConvLid = null;
    st.loadSeq += 1;
    this.discardPendingDeltas(st);
    st.sending = false;
    st.lastAppliedTurnId = "";
    st.lastAppliedSeq = 0;
    this.emitSlot(st, {
      defaultBinding: nextDefault,
      bindings: nextDefault ? [nextDefault] : [],
      thread: null,
      activeTurnId: null,
      streamingMsgId: null,
      isCompacting: false,
      generationMetrics: null,
      error: "",
    });
  }

  markCitationJump(slot: AssistantSlotId, convLid?: string): void {
    if (!convLid) return;
    this.slots[slot].skipResetForConvLid = convLid;
  }

  resetSlotToDefault(slot: AssistantSlotId): void {
    const st = this.slots[slot];
    st.loadSeq += 1;
    this.discardPendingDeltas(st);
    st.sending = false;
    st.skipResetForConvLid = null;
    st.lastAppliedTurnId = "";
    st.lastAppliedSeq = 0;
    const def = st.snapshot.defaultBinding;
    this.emitSlot(st, {
      thread: null,
      bindings: def ? [def] : [],
      pinnedSource: "none",
      activeTurnId: null,
      streamingMsgId: null,
      isCompacting: false,
      generationMetrics: null,
      error: "",
    });
  }

  clearError(slot: AssistantSlotId): void {
    const st = this.slots[slot];
    if (st.snapshot.error) {
      this.emitSlot(st, { error: "" });
    }
  }

  clearModelSetupRequired(slot: AssistantSlotId): void {
    const st = this.slots[slot];
    if (st.snapshot.modelSetupRequired) {
      this.emitSlot(st, { modelSetupRequired: false });
    }
  }

  updateBindings(slot: AssistantSlotId, next: ContextBinding[]): void {
    const st = this.slots[slot];
    this.emitSlot(st, { bindings: next });
    const tid = st.snapshot.thread?.id;
    if (tid) {
      void this.port.updateThreadBindings(tid, next).catch(() => {});
    }
  }

  async askWithBinding(
    slot: AssistantSlotId,
    prompt: string,
    binding: ContextBinding,
  ): Promise<SendResult> {
    this.ensureSubscribed();
    const st = this.slots[slot];
    if (st.snapshot.isStreaming) {
      void this.abort(slot);
    }
    st.loadSeq += 1;
    this.discardPendingDeltas(st);
    st.sending = false;
    st.skipResetForConvLid = null;
    st.lastAppliedTurnId = "";
    st.lastAppliedSeq = 0;
    const nextBindings = [binding];
    this.emitSlot(st, {
      thread: null,
      bindings: nextBindings,
      pinnedSource: "none",
      activeTurnId: null,
      streamingMsgId: null,
      isCompacting: false,
      generationMetrics: null,
      error: "",
    });
    const titlePrefix = binding.label ? `${binding.label} · ` : "";
    return this.sendMessage(slot, prompt, {
      bindings: nextBindings,
      title: `${titlePrefix}${prompt.trim().slice(0, 18)}`,
      forceNewThread: true,
    });
  }

  // ---------------------------------------------------------------------------
  // Turn Execution, Streaming & Wave Coalescing
  // ---------------------------------------------------------------------------

  async sendMessage(
    slot: AssistantSlotId,
    content: string,
    opts?: SendMessageOptions,
  ): Promise<SendResult> {
    this.ensureSubscribed();
    const st = this.slots[slot];
    const trimmed = content.trim();
    if (!trimmed || (st.sending && !opts?.forceNewThread)) {
      return { kind: "ignored" };
    }

    this.emitSlot(st, { error: "" });
    const curStatus = this.globalSnapshot.status ?? (await this.refreshStatus());
    if (curStatus && !curStatus.ready) {
      this.emitSlot(st, { modelSetupRequired: true });
      return { kind: "needs_model_config" };
    }

    const activeBindings = opts?.bindings ?? st.snapshot.bindings;
    const targetThreadId = opts?.forceNewThread ? "" : st.snapshot.thread?.id ?? "";
    st.sending = true;
    st.inFlightSend = true;
    st.inFlightTargetThreadId = targetThreadId;
    st.earlyEvents = [];
    this.emitSlot(st, {});

    try {
      const resp = await this.port.sendMessage({
        threadId: targetThreadId || undefined,
        content: trimmed,
        bindings: activeBindings,
        title: opts?.title,
        replaceMessageId: opts?.replaceMessageId,
      });

      this.discardPendingDeltas(st);
      st.lastAppliedTurnId = resp.turnId;
      st.lastAppliedSeq = 0;

      const now = Date.now();
      const prev = st.snapshot.thread;
      const nextThread = buildOptimisticThread(prev, resp, trimmed, activeBindings, now, opts);

      this.emitSlot(st, {
        thread: nextThread,
        activeTurnId: resp.turnId,
        streamingMsgId: resp.assistantMessageId,
      });

      const buffered = st.earlyEvents;
      st.earlyEvents = [];
      st.inFlightSend = false;
      st.inFlightTargetThreadId = "";
      for (const ev of buffered) {
        this.processStreamEventForSlot(st, ev);
      }

      // Mirror optimistic turn and buffered early events to any sibling slot viewing the exact same thread.
      for (const otherId of ALL_SLOTS) {
        if (otherId === slot) continue;
        const other = this.slots[otherId];
        if (other.snapshot.thread?.id === resp.threadId) {
          this.discardPendingDeltas(other);
          other.sending = true;
          other.lastAppliedTurnId = resp.turnId;
          other.lastAppliedSeq = 0;
          this.emitSlot(other, {
            thread: nextThread,
            activeTurnId: resp.turnId,
            streamingMsgId: resp.assistantMessageId,
          });
          for (const ev of buffered) {
            this.processStreamEventForSlot(other, ev);
          }
        }
      }

      void this.refreshThreads();
      return { kind: "sent", resp };
    } catch (err) {
      const buffered = st.earlyEvents;
      st.earlyEvents = [];
      st.inFlightSend = false;
      st.inFlightTargetThreadId = "";
      st.sending = false;
      this.emitSlot(st, { error: String(err) });
      for (const ev of buffered) {
        this.processStreamEventForSlot(st, ev);
      }
      return { kind: "ignored" };
    }
  }

  async retryMessage(slot: AssistantSlotId, assistantMsgId: string): Promise<SendResult> {
    const st = this.slots[slot];
    const thread = st.snapshot.thread;
    if (!thread || st.snapshot.isStreaming) return { kind: "ignored" };
    const idx = thread.messages.findIndex((m) => m.id === assistantMsgId);
    if (idx <= 0) return { kind: "ignored" };
    const prevUser = [...thread.messages.slice(0, idx)]
      .reverse()
      .find((m) => m.role === "user");
    if (!prevUser?.content) return { kind: "ignored" };
    return this.sendMessage(slot, prevUser.content, {
      bindings: prevUser.bindings ?? thread.bindings ?? st.snapshot.bindings,
      replaceMessageId: assistantMsgId,
    });
  }

  async abort(slot: AssistantSlotId): Promise<void> {
    const tid = this.slots[slot].snapshot.activeTurnId;
    if (!tid) return;
    await this.port.abortTurn(tid).catch(() => {});
  }

  flushSlotDeltasNow(slot: AssistantSlotId): void {
    this.flushPendingDeltas(this.slots[slot]);
  }

  private applyLoadedThread(
    st: SlotInternalState,
    loaded: Thread,
    pinKind?: PinnedSource,
  ): void {
    st.lastAppliedTurnId = loaded.activeTurnId ?? "";
    st.lastAppliedSeq = loaded.streamSeq ?? 0;
    const isLive = Boolean(loaded.activeTurnId && loaded.streamingMessageId);
    st.sending = isLive;
    this.emitSlot(st, {
      thread: loaded,
      bindings: loaded.bindings ?? [],
      pinnedSource: pinKind ?? st.snapshot.pinnedSource,
      activeTurnId: isLive ? loaded.activeTurnId! : null,
      streamingMsgId: isLive ? loaded.streamingMessageId! : null,
      isCompacting: Boolean(loaded.compacting),
      generationMetrics: extractLatestMetrics(loaded),
      error: "",
    });
  }

  private discardPendingDeltas(st: SlotInternalState): void {
    if (st.flushTimer) {
      clearTimeout(st.flushTimer);
      st.flushTimer = null;
    }
    st.pendingDeltas = null;
  }

  private flushPendingDeltas(st: SlotInternalState): void {
    if (st.flushTimer) {
      clearTimeout(st.flushTimer);
      st.flushTimer = null;
    }
    const batch = st.pendingDeltas;
    if (!batch || (!batch.text && !batch.thinking)) return;
    st.pendingDeltas = null;
    const prev = st.snapshot.thread;
    if (!prev || prev.id !== batch.threadId) return;
    const msgs = prev.messages ? [...prev.messages] : [];
    const idx = msgs.findIndex((m) => m.id === batch.messageId);
    if (idx >= 0) {
      const cur = msgs[idx]!;
      msgs[idx] = {
        ...cur,
        content: batch.text ? (cur.content ?? "") + batch.text : cur.content,
        thinking: batch.thinking ? (cur.thinking ?? "") + batch.thinking : cur.thinking,
      };
    } else {
      msgs.push({
        id: batch.messageId,
        role: "assistant",
        content: batch.text,
        thinking: batch.thinking || undefined,
        createdAt: Date.now(),
      });
    }
    this.emitSlot(st, {
      thread: { ...prev, messages: msgs, updatedAt: Date.now() },
    });
  }

  private handleStreamEvent(ev: StreamEvent): void {
    const heldForThread = ALL_SLOTS.some(
      (id) => this.slots[id].inFlightSend && this.slots[id].inFlightTargetThreadId === ev.threadId,
    );
    for (const id of ALL_SLOTS) {
      const st = this.slots[id];
      if (st.inFlightSend) {
        st.earlyEvents.push(ev);
        continue;
      }
      if (heldForThread && st.snapshot.thread?.id === ev.threadId) {
        continue;
      }
      if (st.snapshot.thread?.id === ev.threadId) {
        this.processStreamEventForSlot(st, ev);
      }
    }
    if (ev.type === "done" || ev.type === "error") {
      void this.refreshThreads();
    }
  }

  private processStreamEventForSlot(st: SlotInternalState, ev: StreamEvent): void {
    const prevThread = st.snapshot.thread;
    if (!prevThread || ev.threadId !== prevThread.id) {
      return;
    }

    // Ignore stale events from a superseded/canceled earlier turn on this same thread.
    if (st.snapshot.activeTurnId && ev.turnId && ev.turnId !== st.snapshot.activeTurnId) {
      return;
    }

    // Skip events already folded into the snapshot returned by getThread (prevents duplicate chars).
    if (ev.turnId && ev.turnId !== st.lastAppliedTurnId) {
      st.lastAppliedTurnId = ev.turnId;
      st.lastAppliedSeq = 0;
    }
    if (ev.seq && ev.seq > 0) {
      if (ev.seq <= st.lastAppliedSeq) return;
      st.lastAppliedSeq = ev.seq;
    }

    // Keep active streaming state synchronized if an active turn streams events for this thread.
    if (
      ev.type !== "done" &&
      ev.type !== "error" &&
      ev.turnId &&
      st.snapshot.activeTurnId !== ev.turnId
    ) {
      st.sending = true;
      this.emitSlot(st, {
        activeTurnId: ev.turnId,
        streamingMsgId: ev.messageId,
      });
    }

    // Coalesce high-frequency text/thinking deltas into smooth ~40ms waves.
    if (ev.type === "text_delta" || ev.type === "thinking_delta") {
      if (st.snapshot.isCompacting) {
        this.emitSlot(st, { isCompacting: false });
      }
      const cur = st.pendingDeltas;
      if (cur && (cur.threadId !== ev.threadId || cur.messageId !== ev.messageId)) {
        this.flushPendingDeltas(st);
      }
      const target =
        st.pendingDeltas ?? {
          threadId: ev.threadId,
          messageId: ev.messageId,
          text: "",
          thinking: "",
        };
      if (ev.type === "text_delta") target.text += ev.delta ?? "";
      else target.thinking += ev.delta ?? "";
      st.pendingDeltas = target;

      if (this.flushIntervalMs <= 0) {
        this.flushPendingDeltas(st);
      } else if (!st.flushTimer) {
        st.flushTimer = setTimeout(() => this.flushPendingDeltas(st), this.flushIntervalMs);
      }
      return;
    }

    // Lightweight live telemetry updates without flushing buffered text waves.
    if (ev.type === "generation_metrics") {
      if (ev.generationMetrics) {
        const curThread = st.snapshot.thread;
        let nextThread = curThread;
        if (curThread && curThread.id === ev.threadId) {
          const msgs = curThread.messages ? [...curThread.messages] : [];
          const idx = msgs.findIndex((m) => m.id === ev.messageId);
          if (idx >= 0) {
            msgs[idx] = { ...msgs[idx]!, generationMetrics: ev.generationMetrics };
            nextThread = { ...curThread, messages: msgs };
          }
        }
        this.emitSlot(st, {
          generationMetrics: ev.generationMetrics,
          thread: nextThread,
        });
      }
      return;
    }

    if (ev.type === "context_usage") {
      if (ev.contextUsage && st.snapshot.thread?.id === ev.threadId) {
        this.emitSlot(st, {
          thread: { ...st.snapshot.thread, contextUsage: ev.contextUsage },
        });
      }
      return;
    }

    if (ev.type === "compacting") {
      this.emitSlot(st, {
        isCompacting: true,
        thread:
          st.snapshot.thread?.id === ev.threadId
            ? { ...st.snapshot.thread, compacting: true }
            : st.snapshot.thread,
      });
      return;
    }

    if (ev.type === "compaction_done") {
      this.emitSlot(st, {
        isCompacting: false,
        thread:
          st.snapshot.thread?.id === ev.threadId
            ? {
                ...st.snapshot.thread,
                compacting: false,
                compaction: ev.compaction ?? st.snapshot.thread.compaction,
              }
            : st.snapshot.thread,
      });
      return;
    }

    // Non-delta lifecycle events flush buffered text first to preserve exact ordering.
    this.flushPendingDeltas(st);

    const cur = st.snapshot.thread;
    let nextThread = cur;
    if (cur && cur.id === ev.threadId) {
      const msgs = cur.messages ? [...cur.messages] : [];
      const idx = msgs.findIndex((m) => m.id === ev.messageId);
      if (idx >= 0) {
        msgs[idx] = applyStreamEventToMessage(msgs[idx]!, ev);
      } else {
        msgs.push(
          applyStreamEventToMessage(
            {
              id: ev.messageId,
              role: "assistant",
              content: "",
              createdAt: Date.now(),
            },
            ev,
          ),
        );
      }
      nextThread = {
        ...cur,
        messages: msgs,
        contextUsage: ev.contextUsage ?? cur.contextUsage,
        compacting: ev.type === "done" || ev.type === "error" ? false : cur.compacting,
        updatedAt: Date.now(),
      };
    }

    const patch: Partial<AssistantSlotSnapshot> = { thread: nextThread };
    if (ev.type === "done" && ev.generationMetrics) {
      patch.generationMetrics = ev.generationMetrics;
    }
    if (ev.type === "done" || ev.type === "error") {
      patch.isCompacting = false;
      if (!st.snapshot.activeTurnId || st.snapshot.activeTurnId === ev.turnId) {
        st.sending = false;
        patch.activeTurnId = null;
        patch.streamingMsgId = null;
      }
    }
    this.emitSlot(st, patch);
  }
}

function buildOptimisticThread(
  prev: Thread | null,
  resp: SendMessageResp,
  trimmed: string,
  bindings: ContextBinding[],
  now: number,
  opts?: SendMessageOptions,
): Thread {
  const userMsg: Message = {
    id: resp.userMessageId,
    role: "user",
    content: trimmed,
    bindings,
    createdAt: now,
  };
  const asstMsg: Message = {
    id: resp.assistantMessageId,
    role: "assistant",
    content: "",
    createdAt: now + 1,
  };
  if (prev && prev.id === resp.threadId) {
    if (opts?.replaceMessageId) {
      const replaceIdx = prev.messages.findIndex((m) => m.id === opts.replaceMessageId);
      if (replaceIdx > 0) {
        let userIdx = -1;
        for (let i = replaceIdx - 1; i >= 0; i--) {
          if (prev.messages[i]?.role === "user") {
            userIdx = i;
            break;
          }
        }
        if (userIdx >= 0) {
          return {
            ...prev,
            bindings: bindings.length > 0 ? bindings : prev.bindings,
            messages: [...prev.messages.slice(0, userIdx + 1), asstMsg],
            updatedAt: now,
          };
        }
      }
    }
    const deduped = prev.messages.filter(
      (m) => m.id !== resp.userMessageId && m.id !== resp.assistantMessageId,
    );
    return {
      ...prev,
      title: !prev.title || prev.title === "新对话" ? trimmed.slice(0, 24) : prev.title,
      bindings: bindings.length > 0 ? bindings : prev.bindings,
      messages: [...deduped, userMsg, asstMsg],
      updatedAt: now,
    };
  }
  return {
    id: resp.threadId,
    title: opts?.title || trimmed.slice(0, 24),
    bindings,
    messages: [userMsg, asstMsg],
    createdAt: now,
    updatedAt: now,
  };
}

export function createAssistantBackendPort(): AssistantBackendPort {
  return {
    status: () => AssistantService.status(),
    saveConfig: (cfg) => AssistantService.saveConfig(cfg),
    probeConfig: (cfg) => AssistantService.probeConfig(cfg),
    startModelInstall: (tier) => AssistantService.startModelInstall(tier),
    cancelModelInstall: () => AssistantService.cancelModelInstall(),
    deleteLocalModel: (tier) => AssistantService.deleteLocalModel(tier),
    listThreads: () => AssistantService.listThreads(),
    getThread: (id) => AssistantService.getThread(id),
    deleteThread: (id) => AssistantService.deleteThread(id),
    updateThreadBindings: (id, bindings) => AssistantService.updateThreadBindings(id, bindings),
    sendMessage: (req) => AssistantService.sendMessage(req),
    abortTurn: (turnId) => AssistantService.abortTurn(turnId),
    onStream: (cb) => events.assistantStream.on(cb),
    onModelInstall: (cb) => events.assistantModelInstall.on(cb),
  };
}

export function createAssistantSessionStore(
  port: AssistantBackendPort,
  opts?: AssistantSessionStoreOptions,
): AssistantSessionStore {
  return new AssistantSessionStore(port, opts);
}

export const assistantSessionStore = createAssistantSessionStore(createAssistantBackendPort());

export function useAssistantGlobal(): AssistantGlobalSnapshot {
  return useSyncExternalStore(
    assistantSessionStore.subscribeGlobal,
    assistantSessionStore.getGlobalSnapshot,
    assistantSessionStore.getGlobalSnapshot,
  );
}

export function useAssistantSlot(slot: AssistantSlotId): AssistantSlotSnapshot {
  const subscribe = useCallback(
    (cb: () => void) => assistantSessionStore.subscribeSlot(slot, cb),
    [slot],
  );
  const getSnapshot = useCallback(
    () => assistantSessionStore.getSlotSnapshot(slot),
    [slot],
  );
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}
