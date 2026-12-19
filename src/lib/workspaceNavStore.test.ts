import { describe, expect, test } from "bun:test";

import type { ConvSummary } from "../mygo";
import { createWorkspaceNavStore, type WorkspaceNavPort } from "./workspaceNavStore";

function makeConv(lid: string, title = `会话 ${lid}`): ConvSummary {
  return {
    lid,
    rid: lid,
    convType: 1,
    category: "group",
    title,
    memberCount: 5,
    messageCount: 20,
    isSticky: false,
    isMuted: false,
    isExited: false,
    isHidden: false,
    sortTime: 1700000000,
  };
}

function createFakeNavPort(convs: Record<string, ConvSummary> = {}) {
  const pinned: string[] = [];
  let clearPinCount = 0;
  const promoted: string[] = [];

  const port: WorkspaceNavPort = {
    async resolveConversation(convLid) {
      return convs[convLid] ?? null;
    },
    pinCopilotThread(threadId) {
      pinned.push(threadId);
    },
    clearCopilotPin() {
      clearPinCount += 1;
    },
    promoteAssistantThread(threadId) {
      promoted.push(threadId);
    },
  };

  return {
    port,
    pinned,
    promoted,
    get clearPinCount() {
      return clearPinCount;
    },
  };
}

describe("WorkspaceNavStore", () => {
  test("enforces right-rail mutual exclusion between GroupInspector and Chat Copilot", () => {
    const fake = createFakeNavPort();
    const store = createWorkspaceNavStore(fake.port);

    store.toggleInspector();
    expect(store.getSnapshot().inspectorOpen).toBe(true);
    expect(store.getSnapshot().chatCopilotOpen).toBe(false);

    store.toggleChatCopilot();
    expect(store.getSnapshot().inspectorOpen).toBe(false);
    expect(store.getSnapshot().chatCopilotOpen).toBe(true);

    store.toggleInspector();
    expect(store.getSnapshot().inspectorOpen).toBe(true);
    expect(store.getSnapshot().chatCopilotOpen).toBe(false);
    expect(fake.clearPinCount).toBe(2);
  });

  test("atomically commits returnOrigin and split Copilot ONLY after conversation resolution succeeds", async () => {
    const conv9 = makeConv("900", "审计核心群");
    const fake = createFakeNavPort({ "900": conv9 });
    const store = createWorkspaceNavStore(fake.port);

    // Non-existent conversation must NOT leave a dangling returnOrigin banner.
    const missed = await store.jumpToChat("404", "1", {
      returnOrigin: "glimmer",
    });
    expect(missed).toBe(false);
    expect(store.getSnapshot().knowledgeReturn).toBe(null);

    // Valid jump from Assistant pins Copilot thread, switches to messages, and sets returnOrigin.
    const ok = await store.jumpToChat("900", "555", {
      returnOrigin: "assistant",
      threadId: "t-42",
      openCopilot: true,
    });
    expect(ok).toBe(true);
    expect(store.getSnapshot().workspace).toBe("messages");
    expect(store.getSnapshot().activeConv?.lid).toBe("900");
    expect(store.getSnapshot().jumpTarget?.msgLid).toBe("555");
    expect(store.getSnapshot().chatCopilotOpen).toBe(true);
    expect(store.getSnapshot().knowledgeReturn).toEqual({
      origin: "assistant",
      convLid: "900",
      msgLid: "555",
      threadId: "t-42",
    });
    expect(fake.pinned).toEqual(["t-42"]);

    // Returning to Assistant promotes the thread cleanly and closes Copilot.
    store.returnToOrigin();
    expect(store.getSnapshot().workspace).toBe("assistant");
    expect(store.getSnapshot().assistantMounted).toBe(true);
    expect(store.getSnapshot().chatCopilotOpen).toBe(false);
    expect(store.getSnapshot().knowledgeReturn).toBe(null);
    expect(fake.promoted).toEqual(["t-42"]);
  });

  test("manages keep-alive mounts and Escape dismissal priority stack", () => {
    const fake = createFakeNavPort();
    const store = createWorkspaceNavStore(fake.port);

    store.openGlimmer(false);
    expect(store.getSnapshot().workspace).toBe("knowledge");
    expect(store.getSnapshot().knowledgeMounted).toBe(true);
    expect(store.getSnapshot().glimmerMounted).toBe(true);
    expect(store.getSnapshot().knowledgeViewMode).toBe("glimmer");

    store.toggleInspector();
    store.setProfileUid("u1");
    store.setLightboxTarget({ src: "/img.png", title: "图" });

    // While Glimmer overlay is active, global Escape yields to Glimmer.
    expect(store.handleEscape(true)).toBe(false);

    // Otherwise dismisses in strict top-down priority: lightbox -> profile -> inspector.
    expect(store.handleEscape(false)).toBe(true);
    expect(store.getSnapshot().lightboxTarget).toBe(null);
    expect(store.handleEscape(false)).toBe(true);
    expect(store.getSnapshot().profileUid).toBe(null);
    expect(store.handleEscape(false)).toBe(true);
    expect(store.getSnapshot().inspectorOpen).toBe(false);
    expect(store.handleEscape(false)).toBe(false);
  });
});
