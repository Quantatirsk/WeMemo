import { describe, expect, test } from "bun:test";

import type { Status as KGStatus } from "../../mygo";
import { classifyAssistantIndexHealth } from "./IndexHealthBanner";

function makeStatus(overrides: Partial<KGStatus> = {}): KGStatus {
  return {
    state: "ready",
    config: {
      enabled: true,
      embedMode: "local",
      endpoint: "",
      apiKey: "",
      model: "",
      dimensions: 0,
      localModelDir: "",
      autoSyncMinutes: 30,
      enableMcp: false,
      mcpPort: 0,
      mcpToken: "",
      indexImages: false,
      indexAudio: false,
      indexVideo: false,
      indexDocs: true,
      maxDocVisualPages: 12,
    },
    relateAvailable: true,
    anydocAvailable: true,
    mcpReadOnly: true,
    endpointHealthy: true,
    localAi: {
      supported: true,
      runtimeInstalled: true,
      runtimeVersion: "b13494",
      modelInstalled: true,
      visionInstalled: true,
      modelBytes: 1000,
      ready: true,
      running: false,
      accelMode: "metal",
      idleSleepMin: 5,
      install: {
        running: false,
        stage: "idle",
        stageLabel: "",
        percent: 0,
        bytesDone: 0,
        bytesTotal: 0,
        speedBps: 0,
      },
    },
    counts: {
      persons: 10,
      departments: 3,
      conversations: 5,
      episodes: 120,
      assets: 5,
      embeddedEpisodes: 120,
      pendingEpisodes: 0,
      embeddedImages: 2,
      embeddedAudios: 0,
      embeddedVideos: 0,
      docUnits: 3,
      docTextChunks: 12,
      docVisualPages: 0,
      docEmbeddedImages: 0,
      edges: 40,
      storeBytes: 4096,
    },
    sync: {
      running: false,
      stage: "done",
      stageLabel: "已完成",
      detail: "",
      done: 120,
      total: 120,
      percent: 100,
      lastSyncUnix: 1700000000,
      lastSyncedLid: 100,
    },
    ...overrides,
  };
}

describe("classifyAssistantIndexHealth", () => {
  test("returns null when index is healthy and ready", () => {
    expect(classifyAssistantIndexHealth(makeStatus())).toBe(null);
    expect(classifyAssistantIndexHealth(null)).toBe(null);
  });

  test("prompts immediate build when unbuilt and local model is ready", () => {
    const st = makeStatus({
      state: "empty",
      counts: { ...makeStatus().counts, episodes: 0, embeddedEpisodes: 0 },
    });
    const res = classifyAssistantIndexHealth(st);
    expect(res?.kind).toBe("unbuilt");
    expect(res?.canDirectAction).toBe(true);
    expect(res?.actionLabel).toBe("立即构建");
    expect(res?.fullRebuild).toBe(false);
  });

  test("guides to 拾光 when unbuilt and embed model is not ready yet", () => {
    const base = makeStatus();
    const st = makeStatus({
      state: "disabled",
      config: { ...base.config, enabled: false },
      localAi: { ...base.localAi!, ready: false, modelInstalled: false },
      counts: { ...base.counts, episodes: 0 },
    });
    const res = classifyAssistantIndexHealth(st);
    expect(res?.kind).toBe("unbuilt");
    expect(res?.canDirectAction).toBe(false);
    expect(res?.actionLabel).toBe("去拾光构建");
  });

  test("prompts full rebuild on indexMismatch", () => {
    const res = classifyAssistantIndexHealth(makeStatus({ indexMismatch: true }));
    expect(res?.kind).toBe("mismatch");
    expect(res?.fullRebuild).toBe(true);
    expect(res?.actionLabel).toBe("立即重建");
  });

  test("prompts full rebuild when index state is error or lastError is set", () => {
    const res = classifyAssistantIndexHealth(
      makeStatus({ state: "error", lastError: "corrupted db" }),
    );
    expect(res?.kind).toBe("broken");
    expect(res?.tone).toBe("err");
    expect(res?.fullRebuild).toBe(true);
    expect(res?.actionLabel).toBe("立即重建");
  });

  test("prompts resume when build is paused", () => {
    const base = makeStatus();
    const res = classifyAssistantIndexHealth(
      makeStatus({
        sync: { ...base.sync, stage: "paused", lastSyncUnix: 0 },
        counts: { ...base.counts, embeddedEpisodes: 50, pendingEpisodes: 70 },
      }),
    );
    expect(res?.kind).toBe("paused");
    expect(res?.fullRebuild).toBe(false);
    expect(res?.actionLabel).toBe("继续构建");
  });

  test("shows progress state while actively syncing", () => {
    const base = makeStatus();
    const res = classifyAssistantIndexHealth(
      makeStatus({
        sync: {
          ...base.sync,
          running: true,
          stage: "embedding",
          stageLabel: "正在构建对话索引",
          percent: 42,
          etaText: "约剩 1 分钟",
        },
      }),
    );
    expect(res?.kind).toBe("syncing");
    expect(res?.percent).toBe(42);
    expect(res?.etaText).toBe("约剩 1 分钟");
  });
});
