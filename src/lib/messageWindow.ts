import type { MessageItem, MessageWindowResp } from "../mygo";

export const DEFAULT_MAX_DOM_MESSAGES = 360;

export interface MessageWindowState {
  items: MessageItem[];
  windowStart: number;
  windowEnd: number;
  total: number;
  hasBefore: boolean;
  hasAfter: boolean;
}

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

/**
 * Normalizes a fresh MessageWindowResp (initial load, filter change, or jump-to-anchor)
 * into a bounded MessageWindowState.
 */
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

/**
 * Detects whether a background revalidation response differs meaningfully from the cached one.
 */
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

/**
 * Quietly merges a live-sync tail slice into the current window without resetting scroll.
 * - If the user is pinned at the bottom with no unmounted newer messages (`atBottom && !hasAfter`):
 *   appends deduplicated new messages if contiguous, or marks `hasAfter = true` if there is a gap.
 * - Otherwise marks `hasAfter = true` whenever the tail extends past `windowEnd`.
 */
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

/**
 * Prepends an older message slice and trims the tail if the DOM window exceeds `maxDomMessages`.
 */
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

/**
 * Appends a newer message slice fetched past `windowEnd` with LID deduplication.
 */
export function appendNewerWindow(state: MessageWindowState, res: MessageWindowResp): AppendNewerResult {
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
