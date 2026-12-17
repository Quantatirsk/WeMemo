import { describe, expect, test } from "bun:test";

import type { ConvSummary, MessageItem, MessageWindowResp } from "../mygo";
import {
  appendNewerWindow,
  applyInitialWindow,
  createEmptyMessageWindow,
  hasWindowChanged,
  mergeLiveTailWindow,
  prependOlderWindow,
} from "./messageWindow";

const SAMPLE_CONV: ConvSummary = {
  lid: "100",
  rid: "100",
  convType: 0,
  category: "dm",
  title: "测试会话",
  memberCount: 2,
  messageCount: 100,
  isSticky: false,
  isMuted: false,
  isExited: false,
  isHidden: false,
  sortTime: 1700000000,
};

function msg(id: number): MessageItem {
  return {
    lid: String(id),
    rid: String(id),
    convLid: "100",
    sendTime: 1700000000 + id,
    timeText: "10:00",
    dateKey: "2026-03-10",
    senderUid: "1",
    senderName: "Alice",
    isSelf: false,
    contentType: 2,
    kind: "文本",
    text: `msg-${id}`,
  };
}

function resp(
  ids: number[],
  offset: number,
  total: number,
  hasBefore = false,
  hasAfter = false,
): MessageWindowResp {
  return {
    conv: SAMPLE_CONV,
    total,
    offset,
    hasBefore,
    hasAfter,
    anchorIndex: -1,
    items: ids.map(msg),
  };
}

describe("messageWindow pure transitions", () => {
  test("applyInitialWindow sets bounds and flags accurately", () => {
    const state = applyInitialWindow(resp([10, 11, 12], 50, 100, true, true));
    expect(state.items.map((m) => m.lid)).toEqual(["10", "11", "12"]);
    expect(state.windowStart).toBe(50);
    expect(state.windowEnd).toBe(53);
    expect(state.total).toBe(100);
    expect(state.hasBefore).toBe(true);
    expect(state.hasAfter).toBe(true);
  });

  test("hasWindowChanged detects total, length, and tail lid drift", () => {
    const a = resp([1, 2, 3], 0, 3);
    expect(hasWindowChanged(a, resp([1, 2, 3], 0, 3))).toBe(false);
    expect(hasWindowChanged(a, resp([1, 2, 4], 0, 3))).toBe(true);
    expect(hasWindowChanged(a, resp([1, 2, 3], 0, 4))).toBe(true);
    expect(hasWindowChanged(a, resp([1, 2], 0, 3))).toBe(true);
  });

  test("mergeLiveTailWindow appends deduplicated contiguous messages at bottom", () => {
    const state = applyInitialWindow(resp([10, 11, 12], 7, 10, true, false));
    const { next, appendedCount, shouldScrollBottom } = mergeLiveTailWindow(
      state,
      resp([11, 12, 13, 14], 8, 12, true, false),
      true,
    );
    expect(appendedCount).toBe(2);
    expect(shouldScrollBottom).toBe(true);
    expect(next.items.map((m) => m.lid)).toEqual(["10", "11", "12", "13", "14"]);
    expect(next.windowStart).toBe(7);
    expect(next.windowEnd).toBe(12);
    expect(next.total).toBe(12);
    expect(next.hasAfter).toBe(false);
  });

  test("mergeLiveTailWindow marks hasAfter when scrolled away from bottom or when gap exists", () => {
    const state = applyInitialWindow(resp([10, 11], 8, 10, true, false));

    // Scrolled up -> do not append, just mark hasAfter=true
    const scrolledUp = mergeLiveTailWindow(state, resp([11, 12], 9, 11, true, false), false);
    expect(scrolledUp.appendedCount).toBe(0);
    expect(scrolledUp.shouldScrollBottom).toBe(false);
    expect(scrolledUp.next.hasAfter).toBe(true);
    expect(scrolledUp.next.items.map((m) => m.lid)).toEqual(["10", "11"]);

    // Gap at bottom (res.offset > windowEnd) -> mark hasAfter=true instead of creating a hole
    const gapped = mergeLiveTailWindow(state, resp([50, 51], 48, 50, true, false), true);
    expect(gapped.appendedCount).toBe(0);
    expect(gapped.shouldScrollBottom).toBe(false);
    expect(gapped.next.hasAfter).toBe(true);
  });

  test("mergeLiveTailWindow hydrates an initially empty conversation", () => {
    const empty = createEmptyMessageWindow();
    const { next, appendedCount, shouldScrollBottom } = mergeLiveTailWindow(
      empty,
      resp([1, 2], 0, 2, false, false),
      true,
    );
    expect(appendedCount).toBe(2);
    expect(shouldScrollBottom).toBe(true);
    expect(next.windowStart).toBe(0);
    expect(next.windowEnd).toBe(2);
  });

  test("prependOlderWindow prepends deduplicated older items and trims tail past maxDomMessages", () => {
    const state = applyInitialWindow(resp([5, 6, 7, 8], 4, 8, true, false));
    const { next, prependedCount, trimmedFromTail } = prependOlderWindow(
      state,
      resp([2, 3, 4, 5], 1, 8, true, true),
      5,
    );
    expect(prependedCount).toBe(3); // 2, 3, 4 (5 deduplicated)
    expect(trimmedFromTail).toBe(2); // [2,3,4,5,6,7,8] -> sliced to 5 items
    expect(next.items.map((m) => m.lid)).toEqual(["2", "3", "4", "5", "6"]);
    expect(next.windowStart).toBe(1);
    expect(next.windowEnd).toBe(6);
    expect(next.hasBefore).toBe(true);
    expect(next.hasAfter).toBe(true);
  });

  test("appendNewerWindow appends deduplicated newer items and updates windowEnd/hasAfter", () => {
    const state = applyInitialWindow(resp([1, 2, 3], 0, 6, false, true));
    const { next, appendedCount } = appendNewerWindow(state, resp([3, 4, 5], 2, 6, true, false));
    expect(appendedCount).toBe(2);
    expect(next.items.map((m) => m.lid)).toEqual(["1", "2", "3", "4", "5"]);
    expect(next.windowEnd).toBe(5);
    expect(next.hasAfter).toBe(false);
  });
});
