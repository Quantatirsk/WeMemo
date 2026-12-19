import { describe, expect, test } from "bun:test";

import type {
  ConvSidecar,
  ConvSummary,
  FilterMeta,
  MessageItem,
  MessageWindowReq,
  MessageWindowResp,
} from "../mygo";
import {
  appendNewerWindow,
  applyInitialWindow,
  ChatWindowCache,
  createChatWindowController,
  createEmptyMessageWindow,
  hasWindowChanged,
  mergeLiveTailWindow,
  prependOlderWindow,
  type ChatWindowPort,
} from "./chatWindowController";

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

function msg(id: number, convLid = "100"): MessageItem {
  return {
    lid: String(id),
    rid: String(id),
    convLid,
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
  anchorIndex = -1,
): MessageWindowResp {
  return {
    conv: SAMPLE_CONV,
    total,
    offset,
    hasBefore,
    hasAfter,
    anchorIndex,
    items: ids.map((id) => msg(id)),
  };
}

describe("chatWindowController pure transitions", () => {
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
    const scrolledUp = mergeLiveTailWindow(state, resp([11, 12], 9, 11, true, false), false);
    expect(scrolledUp.appendedCount).toBe(0);
    expect(scrolledUp.shouldScrollBottom).toBe(false);
    expect(scrolledUp.next.hasAfter).toBe(true);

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
    expect(prependedCount).toBe(3);
    expect(trimmedFromTail).toBe(2);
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

describe("ChatWindowController deep orchestration", () => {
  function createFakePort(handler: (req: MessageWindowReq) => MessageWindowResp | Promise<MessageWindowResp>) {
    const reqs: MessageWindowReq[] = [];
    const port: ChatWindowPort = {
      async getMessageWindow(req) {
        reqs.push(req);
        return handler(req);
      },
      async getConvFilterMeta(): Promise<FilterMeta> {
        return { years: [2026], senders: [] };
      },
      async getConversationSidecar(): Promise<ConvSidecar> {
        return {
          members: [],
          announcement: { text: "本周五发版", publisherName: "张伟", timeText: "10:00" },
        };
      },
    };
    return { port, reqs, cache: new ChatWindowCache(port) };
  }

  test("hydrates synchronously from warm LRU cache, revalidates quietly when stale, and emits bottom directive", async () => {
    let version = 1;
    const { port, cache, reqs } = createFakePort(() =>
      version === 1 ? resp([10, 11], 0, 2, false, false) : resp([10, 11, 12], 0, 3, false, false),
    );
    const ctrl = createChatWindowController(port, cache, { highlightDurationMs: 0 });

    await ctrl.openConversation("100");
    expect(reqs.length).toBe(1);
    expect(ctrl.getSnapshot().items?.map((m) => m.lid)).toEqual(["10", "11"]);
    expect(ctrl.getSnapshot().scrollDirective.kind).toBe("bottom");

    // Fresh cache hit: zero extra RPCs on reopen.
    await ctrl.openConversation("100");
    expect(reqs.length).toBe(1);

    // Bump generation (live sync) -> stale hit paints old items immediately, then revalidates to 3 items.
    version = 2;
    cache.bumpGen();
    const revalidatePromise = ctrl.openConversation("100");
    expect(ctrl.getSnapshot().items?.map((m) => m.lid)).toEqual(["10", "11"]);
    await revalidatePromise;
    expect(ctrl.getSnapshot().items?.map((m) => m.lid)).toEqual(["10", "11", "12"]);
    expect(ctrl.getSnapshot().total).toBe(3);
    ctrl.dispose();
  });

  test("handles in-window smooth anchor jump vs out-of-window anchored fetch and preserves total across pagination", async () => {
    const { port, cache, reqs } = createFakePort((req) => {
      if (req.anchorLid === "50") {
        return resp([49, 50, 51], 49, 100, true, true, 1);
      }
      if (req.offset === 39) {
        return resp([39, 40, 41, 42, 43, 44, 45, 46, 47, 48], 39, 100, true, true);
      }
      if (req.offset === 52) {
        return resp([52, 53], 52, 100, true, false);
      }
      return resp([98, 99], 98, 100, true, false);
    });

    const ctrl = createChatWindowController(port, cache, {
      pageLoadSize: 10,
      maxDomMessages: 100,
      highlightDurationMs: 0,
    });

    await ctrl.openConversation("100");
    // In-window jump to "98" does NOT refetch and emits smooth anchor directive.
    await ctrl.jumpToAnchor("98");
    expect(reqs.length).toBe(1);
    expect(ctrl.getSnapshot().scrollDirective.kind).toBe("anchor");
    expect(ctrl.getSnapshot().highlightLid).toBe("98");

    // Out-of-window jump to "50" fetches anchored window.
    await ctrl.jumpToAnchor("50");
    expect(reqs.length).toBe(2);
    expect(ctrl.getSnapshot().items?.map((m) => m.lid)).toEqual(["49", "50", "51"]);
    expect(ctrl.getSnapshot().total).toBe(100);

    // Load older emits preserveHeight scroll directive and keeps total=100 (no stale closure).
    await ctrl.loadOlder(() => ({ scrollHeight: 1200, scrollTop: 180 }));
    expect(ctrl.getSnapshot().windowStart).toBe(39);
    expect(ctrl.getSnapshot().total).toBe(100);
    const scrollDir = ctrl.getSnapshot().scrollDirective;
    expect(scrollDir.kind).toBe("preserveHeight");
    if (scrollDir.kind === "preserveHeight") {
      expect(scrollDir.prevScrollHeight).toBe(1200);
    }

    // Load newer advances windowEnd and updates hasAfter=false.
    await ctrl.loadNewer();
    expect(ctrl.getSnapshot().windowEnd).toBe(54);
    expect(ctrl.getSnapshot().hasAfter).toBe(false);
    ctrl.dispose();
  });

  test("ignores stale conversation responses after rapid switching", async () => {
    let resolveSlow!: (r: MessageWindowResp) => void;
    const { port, cache } = createFakePort((req) => {
      if (req.convLid === "100") {
        return new Promise<MessageWindowResp>((resolve) => {
          resolveSlow = resolve;
        });
      }
      return resp([200, 201], 0, 2, false, false);
    });

    const ctrl = createChatWindowController(port, cache, { highlightDurationMs: 0 });
    const slowP = ctrl.openConversation("100");
    expect(ctrl.getSnapshot().items).toBe(null);

    await ctrl.openConversation("200");
    expect(ctrl.getSnapshot().loadedConvLid).toBe("200");
    expect(ctrl.getSnapshot().items?.map((m) => m.lid)).toEqual(["200", "201"]);

    // Late response for "100" must be discarded cleanly.
    resolveSlow(resp([1, 2], 0, 2, false, false));
    await slowP;
    expect(ctrl.getSnapshot().convLid).toBe("200");
    expect(ctrl.getSnapshot().items?.map((m) => m.lid)).toEqual(["200", "201"]);
    ctrl.dispose();
  });
});
