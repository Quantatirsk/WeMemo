import {
  ArchiveService,
  type AnnouncementInfo,
  type ConvSidecar,
  type FilterMeta,
  type MessageItem,
  type MessageWindowReq,
  type MessageWindowResp,
} from "../mygo";
import { hasId } from "./format";
import {
  EMPTY_DATE_YMD,
  hasDateYmd,
  type DateYmdValue,
} from "../components/MessageFilterControls";

export const CHAT_WINDOW_SIZE = 40;
export const CHAT_LOAD_PAGE_SIZE = 60;
export const DEFAULT_MAX_DOM_MESSAGES = 360;

const MAX_CACHED_CONVS = 48;
const MAX_CACHED_SIDECARS = 64;

export const KIND_FILTERS = [
  { id: "", label: "全部" },
  { id: "图片", label: "图片" },
  { id: "文件", label: "文件" },
  { id: "语音", label: "语音" },
  { id: "视频", label: "视频" },
  { id: "链接", label: "链接" },
  { id: "合并转发", label: "转发" },
  { id: "群公告", label: "公告" },
  { id: "@我", label: "@我" },
] as const;

export type KindFilterId = (typeof KIND_FILTERS)[number]["id"];

export interface ChatFilters {
  kind: KindFilterId;
  query: string;
  sender: string;
  date: DateYmdValue;
}

export const EMPTY_CHAT_FILTERS: ChatFilters = {
  kind: "",
  query: "",
  sender: "",
  date: EMPTY_DATE_YMD,
};

export function hasActiveChatFilters(f: ChatFilters): boolean {
  return f.kind !== "" || f.query !== "" || f.sender !== "" || hasDateYmd(f.date);
}

export interface MessageWindowState {
  items: MessageItem[];
  windowStart: number;
  windowEnd: number;
  total: number;
  hasBefore: boolean;
  hasAfter: boolean;
}

export type ScrollDirective =
  | { kind: "none"; seq: number }
  | { kind: "bottom"; seq: number; behavior: ScrollBehavior }
  | { kind: "anchor"; seq: number; msgLid: string; behavior: ScrollBehavior }
  | { kind: "preserveHeight"; seq: number; prevScrollHeight: number; prevScrollTop: number };

export interface ScrollMetrics {
  scrollHeight: number;
  scrollTop: number;
}

export interface ChatWindowSnapshot {
  convLid: string;
  loadedConvLid: string;
  /** `null` while awaiting an uncached conversation switch (avoids flashing stale messages). */
  items: MessageItem[] | null;
  total: number;
  windowStart: number;
  windowEnd: number;
  hasBefore: boolean;
  hasAfter: boolean;
  loadingOlder: boolean;
  loadingNewer: boolean;
  filters: ChatFilters;
  filterMeta: FilterMeta;
  announcement: AnnouncementInfo | null;
  highlightLid: string | null;
  highlightSeq: number;
  scrollDirective: ScrollDirective;
}

export interface ChatWindowPort {
  getMessageWindow(req: MessageWindowReq): Promise<MessageWindowResp>;
  getConvFilterMeta(convLid: string): Promise<FilterMeta>;
  getConversationSidecar(convLid: string): Promise<ConvSidecar>;
}

// -----------------------------------------------------------------------------
// Pure Window Transition Primitives
// -----------------------------------------------------------------------------

export function createEmptyMessageWindow(): MessageWindowState {
  return {
    items: [],
    windowStart: 0,
    windowEnd: 0,
    total: 0,
    hasBefore: false,
    hasAfter: false,
  };
}

export function applyInitialWindow(res: MessageWindowResp): MessageWindowState {
  const items = res.items || [];
  return {
    items,
    windowStart: res.offset,
    windowEnd: res.offset + items.length,
    total: res.total,
    hasBefore: res.hasBefore,
    hasAfter: res.hasAfter,
  };
}

export function hasWindowChanged(prev: MessageWindowResp, next: MessageWindowResp): boolean {
  const prevItems = prev.items || [];
  const nextItems = next.items || [];
  const prevLast = prevItems[prevItems.length - 1]?.lid;
  const nextLast = nextItems[nextItems.length - 1]?.lid;
  return next.total !== prev.total || prevLast !== nextLast || prevItems.length !== nextItems.length;
}

export interface LiveTailMergeResult {
  next: MessageWindowState;
  appendedCount: number;
  shouldScrollBottom: boolean;
}

export function mergeLiveTailWindow(
  state: MessageWindowState,
  res: MessageWindowResp,
  atBottom: boolean,
): LiveTailMergeResult {
  const tail = res.items || [];
  const tailEnd = res.offset + tail.length;
  const base: MessageWindowState = {
    ...state,
    total: res.total,
  };

  if (atBottom && !state.hasAfter) {
    if (state.items.length > 0 && res.offset > state.windowEnd) {
      return {
        next: { ...base, hasAfter: true },
        appendedCount: 0,
        shouldScrollBottom: false,
      };
    }
    const existing = new Set(state.items.map((m) => m.lid));
    const fresh = tail.filter((m) => !existing.has(m.lid));
    if (fresh.length === 0) {
      return { next: base, appendedCount: 0, shouldScrollBottom: false };
    }
    const nextStart = state.items.length === 0 ? res.offset : state.windowStart;
    const nextHasBefore = state.items.length === 0 ? res.hasBefore : state.hasBefore;
    return {
      next: {
        items: [...state.items, ...fresh],
        windowStart: nextStart,
        windowEnd: Math.max(state.windowEnd, tailEnd),
        total: res.total,
        hasBefore: nextHasBefore,
        hasAfter: false,
      },
      appendedCount: fresh.length,
      shouldScrollBottom: true,
    };
  }

  if (tailEnd > state.windowEnd) {
    return {
      next: { ...base, hasAfter: true },
      appendedCount: 0,
      shouldScrollBottom: false,
    };
  }
  return { next: base, appendedCount: 0, shouldScrollBottom: false };
}

export interface PrependOlderResult {
  next: MessageWindowState;
  prependedCount: number;
  trimmedFromTail: number;
}

export function prependOlderWindow(
  state: MessageWindowState,
  res: MessageWindowResp,
  maxDomMessages: number = DEFAULT_MAX_DOM_MESSAGES,
): PrependOlderResult {
  const older = res.items || [];
  if (older.length === 0) {
    return {
      next: { ...state, hasBefore: false },
      prependedCount: 0,
      trimmedFromTail: 0,
    };
  }

  const seen = new Set(state.items.map((m) => m.lid));
  const uniqueFresh = older.filter((m) => !seen.has(m.lid));
  const nextStart = res.offset;
  const nextHasBefore = res.hasBefore;

  if (uniqueFresh.length === 0) {
    return {
      next: { ...state, windowStart: nextStart, hasBefore: nextHasBefore },
      prependedCount: 0,
      trimmedFromTail: 0,
    };
  }

  let combined = [...uniqueFresh, ...state.items];
  let nextEnd = state.windowEnd;
  let nextHasAfter = state.hasAfter;
  let trimmed = 0;

  if (maxDomMessages > 0 && combined.length > maxDomMessages) {
    trimmed = combined.length - maxDomMessages;
    combined = combined.slice(0, maxDomMessages);
    nextEnd = Math.max(nextStart, state.windowEnd - trimmed);
    nextHasAfter = true;
  }

  return {
    next: {
      items: combined,
      windowStart: nextStart,
      windowEnd: nextEnd,
      total: state.total,
      hasBefore: nextHasBefore,
      hasAfter: nextHasAfter,
    },
    prependedCount: uniqueFresh.length,
    trimmedFromTail: trimmed,
  };
}

export interface AppendNewerResult {
  next: MessageWindowState;
  appendedCount: number;
}

export function appendNewerWindow(
  state: MessageWindowState,
  res: MessageWindowResp,
): AppendNewerResult {
  const newer = res.items || [];
  if (newer.length === 0) {
    return {
      next: { ...state, hasAfter: false },
      appendedCount: 0,
    };
  }

  const seen = new Set(state.items.map((m) => m.lid));
  const fresh = newer.filter((m) => !seen.has(m.lid));
  return {
    next: {
      items: fresh.length > 0 ? [...state.items, ...fresh] : state.items,
      windowStart: state.windowStart,
      windowEnd: res.offset + newer.length,
      total: state.total,
      hasBefore: state.hasBefore,
      hasAfter: res.hasAfter,
    },
    appendedCount: fresh.length,
  };
}

// -----------------------------------------------------------------------------
// Generation-Scoped LRU Window & Sidecar Cache
// -----------------------------------------------------------------------------

interface WindowCacheEntry {
  resp: MessageWindowResp;
  gen: number;
}

interface SidecarCacheEntry {
  sidecar: ConvSidecar;
  gen: number;
}

export class ChatWindowCache {
  private readonly port: ChatWindowPort;
  private readonly windowLRU = new Map<string, WindowCacheEntry>();
  private readonly windowInflight = new Map<string, Promise<MessageWindowResp>>();
  private readonly sidecarLRU = new Map<string, SidecarCacheEntry>();
  private readonly sidecarInflight = new Map<string, Promise<ConvSidecar>>();
  private cacheGen = 1;

  constructor(port: ChatWindowPort) {
    this.port = port;
  }

  getCachedWindow(convLid: string): { resp: MessageWindowResp; fresh: boolean } | null {
    if (!hasId(convLid)) return null;
    const entry = this.windowLRU.get(convLid);
    if (!entry) return null;
    this.windowLRU.delete(convLid);
    this.windowLRU.set(convLid, entry);
    return { resp: entry.resp, fresh: entry.gen === this.cacheGen };
  }

  setCachedWindow(convLid: string, resp: MessageWindowResp): void {
    if (!hasId(convLid)) return;
    this.windowLRU.delete(convLid);
    this.windowLRU.set(convLid, { resp, gen: this.cacheGen });
    if (this.windowLRU.size > MAX_CACHED_CONVS) {
      const oldest = this.windowLRU.keys().next().value;
      if (oldest !== undefined) this.windowLRU.delete(oldest);
    }
  }

  prefetchWindow(convLid: string): Promise<MessageWindowResp> {
    const cached = this.getCachedWindow(convLid);
    if (cached && cached.fresh) {
      return Promise.resolve(cached.resp);
    }
    const existing = this.windowInflight.get(convLid);
    if (existing) return existing;

    const genAtStart = this.cacheGen;
    const req = this.port
      .getMessageWindow({
        convLid,
        kind: "",
        query: "",
        sender: "",
        year: 0,
        month: 0,
        day: 0,
        anchorLid: "",
        offset: -1,
        limit: CHAT_WINDOW_SIZE,
      })
      .then((res) => {
        if (genAtStart === this.cacheGen) {
          this.setCachedWindow(convLid, res);
        }
        return res;
      })
      .finally(() => {
        if (this.windowInflight.get(convLid) === req) {
          this.windowInflight.delete(convLid);
        }
      });

    this.windowInflight.set(convLid, req);
    return req;
  }

  getCachedSidecar(convLid: string): { sidecar: ConvSidecar; fresh: boolean } | null {
    if (!hasId(convLid)) return null;
    const entry = this.sidecarLRU.get(convLid);
    if (!entry) return null;
    this.sidecarLRU.delete(convLid);
    this.sidecarLRU.set(convLid, entry);
    return { sidecar: entry.sidecar, fresh: entry.gen === this.cacheGen };
  }

  prefetchSidecar(convLid: string): Promise<ConvSidecar> {
    const cached = this.getCachedSidecar(convLid);
    if (cached && cached.fresh) {
      return Promise.resolve(cached.sidecar);
    }
    const existing = this.sidecarInflight.get(convLid);
    if (existing) return existing;

    const genAtStart = this.cacheGen;
    const req = this.port
      .getConversationSidecar(convLid)
      .then((res) => {
        if (genAtStart === this.cacheGen) {
          this.sidecarLRU.delete(convLid);
          this.sidecarLRU.set(convLid, { sidecar: res, gen: this.cacheGen });
          if (this.sidecarLRU.size > MAX_CACHED_SIDECARS) {
            const oldest = this.sidecarLRU.keys().next().value;
            if (oldest !== undefined) this.sidecarLRU.delete(oldest);
          }
        }
        return res;
      })
      .finally(() => {
        if (this.sidecarInflight.get(convLid) === req) {
          this.sidecarInflight.delete(convLid);
        }
      });

    this.sidecarInflight.set(convLid, req);
    return req;
  }

  warmTopConversations(convLids: string[]): void {
    const targets = convLids.filter((lid) => {
      if (!hasId(lid)) return false;
      const hit = this.windowLRU.get(lid);
      return !hit || hit.gen !== this.cacheGen;
    });
    if (targets.length === 0) return;

    const genAtStart = this.cacheGen;
    let cursor = 0;
    const concurrency = 3;

    const pump = () => {
      if (genAtStart !== this.cacheGen || cursor >= targets.length) return;
      const lid = targets[cursor++]!;
      void this.prefetchWindow(lid)
        .catch(() => {})
        .finally(() => {
          if (genAtStart === this.cacheGen && cursor < targets.length) {
            setTimeout(pump, 8);
          }
        });
    };

    setTimeout(() => {
      for (let i = 0; i < Math.min(concurrency, targets.length); i++) {
        pump();
      }
    }, 60);
  }

  bumpGen(): void {
    this.cacheGen += 1;
    this.windowInflight.clear();
    this.sidecarInflight.clear();
  }

  clear(): void {
    this.cacheGen += 1;
    this.windowLRU.clear();
    this.windowInflight.clear();
    this.sidecarLRU.clear();
    this.sidecarInflight.clear();
  }
}

// -----------------------------------------------------------------------------
// Deep Pure-TS ChatWindowController
// -----------------------------------------------------------------------------

export interface ChatWindowControllerOptions {
  windowSize?: number;
  pageLoadSize?: number;
  maxDomMessages?: number;
  highlightDurationMs?: number;
}

export class ChatWindowController {
  private readonly port: ChatWindowPort;
  private readonly cache: ChatWindowCache;
  private readonly windowSize: number;
  private readonly pageLoadSize: number;
  private readonly maxDomMessages: number;
  private readonly highlightDurationMs: number;
  private readonly listeners = new Set<() => void>();

  private loadToken = 0;
  private sidecarToken = 0;
  private scrollSeq = 0;
  private highlightSeq = 0;
  private highlightTimer: ReturnType<typeof setTimeout> | null = null;
  private filterMetaLoadedKey = "";

  private snapshot: ChatWindowSnapshot = {
    convLid: "",
    loadedConvLid: "",
    items: [],
    total: 0,
    windowStart: 0,
    windowEnd: 0,
    hasBefore: false,
    hasAfter: false,
    loadingOlder: false,
    loadingNewer: false,
    filters: EMPTY_CHAT_FILTERS,
    filterMeta: { years: [], senders: [] },
    announcement: null,
    highlightLid: null,
    highlightSeq: 0,
    scrollDirective: { kind: "none", seq: 0 },
  };

  constructor(
    port: ChatWindowPort,
    cache?: ChatWindowCache,
    opts?: ChatWindowControllerOptions,
  ) {
    this.port = port;
    this.cache = cache ?? new ChatWindowCache(port);
    this.windowSize = opts?.windowSize ?? CHAT_WINDOW_SIZE;
    this.pageLoadSize = opts?.pageLoadSize ?? CHAT_LOAD_PAGE_SIZE;
    this.maxDomMessages = opts?.maxDomMessages ?? DEFAULT_MAX_DOM_MESSAGES;
    this.highlightDurationMs = opts?.highlightDurationMs ?? 2400;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  getSnapshot = (): ChatWindowSnapshot => this.snapshot;

  dispose(): void {
    this.loadToken += 1;
    this.sidecarToken += 1;
    if (this.highlightTimer) {
      clearTimeout(this.highlightTimer);
      this.highlightTimer = null;
    }
  }

  private emit(patch: Partial<ChatWindowSnapshot>): void {
    this.snapshot = { ...this.snapshot, ...patch };
    for (const cb of this.listeners) {
      cb();
    }
  }

  private nextScroll(
    directive:
      | { kind: "none" }
      | { kind: "bottom"; behavior: ScrollBehavior }
      | { kind: "anchor"; msgLid: string; behavior: ScrollBehavior }
      | { kind: "preserveHeight"; prevScrollHeight: number; prevScrollTop: number },
  ): ScrollDirective {
    this.scrollSeq += 1;
    return { ...directive, seq: this.scrollSeq } as ScrollDirective;
  }

  private scheduleHighlight(msgLid: string | null): {
    highlightLid: string | null;
    highlightSeq: number;
  } {
    if (this.highlightTimer) {
      clearTimeout(this.highlightTimer);
      this.highlightTimer = null;
    }
    if (!msgLid) {
      return { highlightLid: null, highlightSeq: this.highlightSeq };
    }
    this.highlightSeq += 1;
    const seqAtSchedule = this.highlightSeq;
    if (this.highlightDurationMs > 0) {
      this.highlightTimer = setTimeout(() => {
        if (this.highlightSeq === seqAtSchedule && this.snapshot.highlightLid === msgLid) {
          this.emit({ highlightLid: null });
        }
      }, this.highlightDurationMs);
    }
    return { highlightLid: msgLid, highlightSeq: this.highlightSeq };
  }

  private applyWindowResp(
    targetConvLid: string,
    res: MessageWindowResp,
    anchorLid: string | null,
  ): void {
    const win = applyInitialWindow(res);
    const hasAnchor =
      hasId(anchorLid) && (res.anchorIndex >= 0 || win.items.some((m) => m.lid === anchorLid));

    const hl = hasAnchor
      ? this.scheduleHighlight(anchorLid!)
      : { highlightLid: this.snapshot.highlightLid, highlightSeq: this.snapshot.highlightSeq };

    this.emit({
      loadedConvLid: targetConvLid,
      items: win.items,
      total: win.total,
      windowStart: win.windowStart,
      windowEnd: win.windowEnd,
      hasBefore: win.hasBefore,
      hasAfter: win.hasAfter,
      loadingOlder: false,
      loadingNewer: false,
      highlightLid: hl.highlightLid,
      highlightSeq: hl.highlightSeq,
      scrollDirective: hasAnchor
        ? this.nextScroll({ kind: "anchor", msgLid: anchorLid!, behavior: "auto" })
        : this.nextScroll({ kind: "bottom", behavior: "auto" }),
    });
  }

  private fetchWindow(
    targetConvLid: string,
    filters: ChatFilters,
    anchorLid: string | null,
  ): Promise<void> {
    const token = ++this.loadToken;
    const isUnfilteredLatest = !hasActiveChatFilters(filters) && !hasId(anchorLid);

    if (isUnfilteredLatest) {
      const cached = this.cache.getCachedWindow(targetConvLid);
      if (cached) {
        this.applyWindowResp(targetConvLid, cached.resp, null);
        if (cached.fresh) {
          return Promise.resolve();
        }
        // Cached window is from before a live sync: display immediately and revalidate quietly.
        return this.cache
          .prefetchWindow(targetConvLid)
          .then((res) => {
            if (token !== this.loadToken || this.snapshot.convLid !== targetConvLid) return;
            if (hasWindowChanged(cached.resp, res)) {
              this.applyWindowResp(targetConvLid, res, null);
            }
          })
          .catch(() => {});
      }
    }

    const reqPromise = isUnfilteredLatest
      ? this.cache.prefetchWindow(targetConvLid)
      : this.port.getMessageWindow({
          convLid: targetConvLid,
          kind: filters.kind,
          query: filters.query,
          sender: filters.sender,
          year: filters.date.year,
          month: filters.date.month,
          day: filters.date.day,
          anchorLid: anchorLid ?? "",
          offset: -1,
          limit: this.windowSize,
        });

    return reqPromise
      .then((res) => {
        if (token !== this.loadToken || this.snapshot.convLid !== targetConvLid) return;
        if (isUnfilteredLatest) {
          this.cache.setCachedWindow(targetConvLid, res);
        }
        this.applyWindowResp(targetConvLid, res, anchorLid);
      })
      .catch(() => {
        if (token !== this.loadToken || this.snapshot.convLid !== targetConvLid) return;
        this.emit({
          loadedConvLid: targetConvLid,
          items: this.snapshot.items ?? [],
          loadingOlder: false,
          loadingNewer: false,
        });
      });
  }

  /**
   * Opens or switches to a conversation (resetting filters and hydrating synchronously from LRU
   * cache when warm and unanchored).
   */
  openConversation(
    convLid: string,
    opts?: { anchorMsgLid?: string | null; hasAnnouncement?: boolean },
  ): Promise<void> {
    const hl = this.scheduleHighlight(null);
    this.filterMetaLoadedKey = "";

    if (!hasId(convLid)) {
      this.loadToken += 1;
      this.sidecarToken += 1;
      this.emit({
        convLid: "",
        loadedConvLid: "",
        items: [],
        total: 0,
        windowStart: 0,
        windowEnd: 0,
        hasBefore: false,
        hasAfter: false,
        loadingOlder: false,
        loadingNewer: false,
        filters: EMPTY_CHAT_FILTERS,
        filterMeta: { years: [], senders: [] },
        announcement: null,
        highlightLid: hl.highlightLid,
        highlightSeq: hl.highlightSeq,
        scrollDirective: this.nextScroll({ kind: "none" }),
      });
      return Promise.resolve();
    }

    const anchorLid = hasId(opts?.anchorMsgLid) ? opts!.anchorMsgLid! : null;
    const cachedHit = !anchorLid ? this.cache.getCachedWindow(convLid) : null;
    const cachedAnn = opts?.hasAnnouncement
      ? this.cache.getCachedSidecar(convLid)?.sidecar.announcement ?? null
      : null;

    this.emit({
      convLid,
      loadedConvLid: cachedHit ? convLid : "",
      items: cachedHit ? cachedHit.resp.items || [] : null,
      total: cachedHit ? cachedHit.resp.total : 0,
      windowStart: cachedHit ? cachedHit.resp.offset : 0,
      windowEnd: cachedHit ? cachedHit.resp.offset + (cachedHit.resp.items?.length ?? 0) : 0,
      hasBefore: cachedHit ? cachedHit.resp.hasBefore : false,
      hasAfter: cachedHit ? cachedHit.resp.hasAfter : false,
      loadingOlder: false,
      loadingNewer: false,
      filters: EMPTY_CHAT_FILTERS,
      filterMeta: { years: [], senders: [] },
      announcement: cachedAnn,
      highlightLid: hl.highlightLid,
      highlightSeq: hl.highlightSeq,
    });

    if (opts?.hasAnnouncement) {
      void this.syncAnnouncement(convLid, true);
    }

    return this.fetchWindow(convLid, EMPTY_CHAT_FILTERS, anchorLid);
  }

  /**
   * Jumps to a message inside the active conversation: scrolls smoothly in-place if already
   * mounted (and unfiltered), or resets filters and fetches an anchored window.
   */
  jumpToAnchor(msgLid: string): Promise<void> {
    const convLid = this.snapshot.convLid;
    if (!hasId(convLid) || !hasId(msgLid)) return Promise.resolve();

    const items = this.snapshot.items;
    if (
      items &&
      !hasActiveChatFilters(this.snapshot.filters) &&
      items.some((m) => m.lid === msgLid)
    ) {
      const hl = this.scheduleHighlight(msgLid);
      this.emit({
        highlightLid: hl.highlightLid,
        highlightSeq: hl.highlightSeq,
        scrollDirective: this.nextScroll({ kind: "anchor", msgLid, behavior: "smooth" }),
      });
      return Promise.resolve();
    }

    this.emit({
      filters: EMPTY_CHAT_FILTERS,
      loadingOlder: false,
      loadingNewer: false,
    });
    return this.fetchWindow(convLid, EMPTY_CHAT_FILTERS, msgLid);
  }

  setFilters(patch: Partial<ChatFilters>): Promise<void> {
    const nextFilters: ChatFilters = { ...this.snapshot.filters, ...patch };
    const prev = this.snapshot.filters;
    const same =
      prev.kind === nextFilters.kind &&
      prev.query === nextFilters.query &&
      prev.sender === nextFilters.sender &&
      prev.date.year === nextFilters.date.year &&
      prev.date.month === nextFilters.date.month &&
      prev.date.day === nextFilters.date.day;
    if (same) return Promise.resolve();

    this.emit({
      filters: nextFilters,
      loadingOlder: false,
      loadingNewer: false,
    });
    if (!hasId(this.snapshot.convLid)) return Promise.resolve();
    return this.fetchWindow(this.snapshot.convLid, nextFilters, null);
  }

  resetFilters(): Promise<void> {
    return this.setFilters(EMPTY_CHAT_FILTERS);
  }

  async loadFilterMeta(refreshNonce: number): Promise<void> {
    const convLid = this.snapshot.convLid;
    if (!hasId(convLid)) return;
    const key = `${convLid}:${refreshNonce}`;
    if (this.filterMetaLoadedKey === key) return;
    try {
      const meta = await this.port.getConvFilterMeta(convLid);
      if (this.snapshot.convLid !== convLid) return;
      this.filterMetaLoadedKey = key;
      this.emit({
        filterMeta: { years: meta.years || [], senders: meta.senders || [] },
      });
    } catch {
      if (this.snapshot.convLid === convLid) {
        this.emit({ filterMeta: { years: [], senders: [] } });
      }
    }
  }

  async syncAnnouncement(convLid: string, hasAnnouncement: boolean): Promise<void> {
    const token = ++this.sidecarToken;
    if (!hasId(convLid) || !hasAnnouncement) {
      if (this.snapshot.announcement !== null) {
        this.emit({ announcement: null });
      }
      return;
    }
    const hit = this.cache.getCachedSidecar(convLid);
    if (hit) {
      this.emit({ announcement: hit.sidecar.announcement || null });
      if (hit.fresh) return;
    }
    try {
      const res = await this.cache.prefetchSidecar(convLid);
      if (token !== this.sidecarToken || this.snapshot.convLid !== convLid) return;
      this.emit({ announcement: res.announcement || null });
    } catch {
      if (token === this.sidecarToken && this.snapshot.convLid === convLid && !hit) {
        this.emit({ announcement: null });
      }
    }
  }

  async mergeLiveTail(atBottomAndUnlocked: boolean): Promise<void> {
    const targetConv = this.snapshot.convLid;
    if (
      !hasId(targetConv) ||
      this.snapshot.loadedConvLid !== targetConv ||
      hasActiveChatFilters(this.snapshot.filters)
    ) {
      return;
    }

    const token = this.loadToken;
    try {
      const res = await this.port.getMessageWindow({
        convLid: targetConv,
        kind: "",
        query: "",
        sender: "",
        year: 0,
        month: 0,
        day: 0,
        anchorLid: "",
        offset: -1,
        limit: 30,
      });
      if (
        token !== this.loadToken ||
        this.snapshot.convLid !== targetConv ||
        hasActiveChatFilters(this.snapshot.filters)
      ) {
        return;
      }

      const cur = this.snapshot;
      const { next, appendedCount, shouldScrollBottom } = mergeLiveTailWindow(
        {
          items: cur.items ?? [],
          windowStart: cur.windowStart,
          windowEnd: cur.windowEnd,
          total: res.total,
          hasBefore: cur.hasBefore,
          hasAfter: cur.hasAfter,
        },
        res,
        atBottomAndUnlocked,
      );

      this.emit({
        total: next.total,
        windowStart: next.windowStart,
        windowEnd: next.windowEnd,
        hasBefore: next.hasBefore,
        hasAfter: next.hasAfter,
        items: appendedCount > 0 ? next.items : cur.items,
        scrollDirective: shouldScrollBottom
          ? this.nextScroll({ kind: "bottom", behavior: "auto" })
          : cur.scrollDirective,
      });
    } catch {
      // ignore transient live tail errors
    }
  }

  async loadOlder(getScrollMetrics?: () => ScrollMetrics | null): Promise<void> {
    const cur = this.snapshot;
    if (
      !hasId(cur.convLid) ||
      cur.loadingOlder ||
      !cur.hasBefore ||
      cur.windowStart <= 0
    ) {
      return;
    }

    const token = this.loadToken;
    const targetConv = cur.convLid;
    const filters = cur.filters;
    const nextStart = Math.max(0, cur.windowStart - this.pageLoadSize);
    const count = cur.windowStart - nextStart;

    this.emit({ loadingOlder: true });
    try {
      const res = await this.port.getMessageWindow({
        convLid: targetConv,
        kind: filters.kind,
        query: filters.query,
        sender: filters.sender,
        year: filters.date.year,
        month: filters.date.month,
        day: filters.date.day,
        anchorLid: "",
        offset: nextStart,
        limit: count,
      });
      if (token !== this.loadToken || this.snapshot.convLid !== targetConv) return;

      const live = this.snapshot;
      const { next, prependedCount } = prependOlderWindow(
        {
          items: live.items ?? [],
          windowStart: live.windowStart,
          windowEnd: live.windowEnd,
          total: live.total,
          hasBefore: live.hasBefore,
          hasAfter: live.hasAfter,
        },
        res,
        this.maxDomMessages,
      );

      const metrics = prependedCount > 0 ? getScrollMetrics?.() ?? null : null;
      this.emit({
        items: prependedCount > 0 ? next.items : live.items,
        windowStart: next.windowStart,
        windowEnd: next.windowEnd,
        hasBefore: next.hasBefore,
        hasAfter: next.hasAfter,
        loadingOlder: false,
        scrollDirective: metrics
          ? this.nextScroll({
              kind: "preserveHeight",
              prevScrollHeight: metrics.scrollHeight,
              prevScrollTop: metrics.scrollTop,
            })
          : live.scrollDirective,
      });
    } catch {
      if (token === this.loadToken) {
        this.emit({ loadingOlder: false });
      }
    }
  }

  async loadNewer(): Promise<void> {
    const cur = this.snapshot;
    if (!hasId(cur.convLid) || cur.loadingNewer || !cur.hasAfter) {
      return;
    }

    const token = this.loadToken;
    const targetConv = cur.convLid;
    const filters = cur.filters;
    const nextOffset = cur.windowEnd;

    this.emit({ loadingNewer: true });
    try {
      const res = await this.port.getMessageWindow({
        convLid: targetConv,
        kind: filters.kind,
        query: filters.query,
        sender: filters.sender,
        year: filters.date.year,
        month: filters.date.month,
        day: filters.date.day,
        anchorLid: "",
        offset: nextOffset,
        limit: this.pageLoadSize,
      });
      if (token !== this.loadToken || this.snapshot.convLid !== targetConv) return;

      const live = this.snapshot;
      const { next, appendedCount } = appendNewerWindow(
        {
          items: live.items ?? [],
          windowStart: live.windowStart,
          windowEnd: live.windowEnd,
          total: live.total,
          hasBefore: live.hasBefore,
          hasAfter: live.hasAfter,
        },
        res,
      );

      this.emit({
        items: appendedCount > 0 ? next.items : live.items,
        windowEnd: next.windowEnd,
        hasAfter: next.hasAfter,
        loadingNewer: false,
      });
    } catch {
      if (token === this.loadToken) {
        this.emit({ loadingNewer: false });
      }
    }
  }

  scrollToLatest(): Promise<void> {
    const cur = this.snapshot;
    if (!hasId(cur.convLid)) return Promise.resolve();
    if (cur.hasAfter) {
      return this.fetchWindow(cur.convLid, cur.filters, null);
    }
    if (cur.items && cur.items.length > 0) {
      this.emit({
        scrollDirective: this.nextScroll({ kind: "bottom", behavior: "smooth" }),
      });
    }
    return Promise.resolve();
  }
}

export function createChatWindowPort(): ChatWindowPort {
  return {
    getMessageWindow: (req) => ArchiveService.getMessageWindow(req),
    getConvFilterMeta: (convLid) => ArchiveService.getConvFilterMeta(convLid),
    getConversationSidecar: (convLid) => ArchiveService.getConversationSidecar(convLid),
  };
}

const defaultPort = createChatWindowPort();
export const chatWindowCache = new ChatWindowCache(defaultPort);

export function createChatWindowController(
  port: ChatWindowPort = defaultPort,
  cache: ChatWindowCache = chatWindowCache,
  opts?: ChatWindowControllerOptions,
): ChatWindowController {
  return new ChatWindowController(port, cache, opts);
}

export function getCachedMessageWindow(convLid: string) {
  return chatWindowCache.getCachedWindow(convLid);
}

export function prefetchMessageWindow(convLid: string) {
  return chatWindowCache.prefetchWindow(convLid);
}

export function getCachedConvSidecar(convLid: string) {
  return chatWindowCache.getCachedSidecar(convLid);
}

export function prefetchConvSidecar(convLid: string) {
  return chatWindowCache.prefetchSidecar(convLid);
}

export function warmTopConversations(convLids: string[]) {
  chatWindowCache.warmTopConversations(convLids);
}

export function bumpMessageWindowCacheGen() {
  chatWindowCache.bumpGen();
}

export function clearMessageWindowCache() {
  chatWindowCache.clear();
}
