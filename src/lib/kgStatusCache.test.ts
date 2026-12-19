import { describe, expect, test } from "bun:test";

import type {
  Config as KGConfig,
  LocalAIInstallProgress,
  Status as KGStatus,
  SyncProgress,
} from "../mygo";
import {
  createKGIndexStore,
  deriveKGIndexState,
  getCachedKGStatus,
  resetKGStatusCacheForTest,
  setActiveKGProfile,
  setCachedKGStatus,
  type KGIndexPort,
} from "./kgStatusCache";

function makeMemoryStorage(): Storage {
  const map = new Map<string, string>();
  return {
    get length() {
      return map.size;
    },
    clear() {
      map.clear();
    },
    getItem(key: string) {
      return map.get(key) ?? null;
    },
    key(index: number) {
      return Array.from(map.keys())[index] ?? null;
    },
    removeItem(key: string) {
      map.delete(key);
    },
    setItem(key: string, value: string) {
      map.set(key, value);
    },
  };
}

function makeSampleStatus(overrides?: Partial<KGStatus>): KGStatus {
  return {
    state: "ready",
    config: {
      enabled: true,
      embedMode: "local",
      localModelDir: "",
      endpoint: "https://api.example.com/v1",
      model: "WeMM-0.9B",
      dimensions: 512,
      apiKey: "sk-secret-key",
      enableMcp: true,
      mcpPort: 19285,
      mcpToken: "mcp-secret-token",
      autoSyncMinutes: 30,
      indexImages: true,
      indexAudio: false,
      indexVideo: false,
      indexDocs: true,
      maxDocVisualPages: 8,
    },
    relateAvailable: true,
    anydocAvailable: true,
    storePath: "/Users/test/Library/Application Support/wememo/kg/live/prof_a",
    mcpUrl: "http://127.0.0.1:19285/mcp",
    mcpToken: "mcp-secret-token",
    mcpReadOnly: true,
    endpointHealthy: true,
    endpointModel: "WeMM-0.9B-Q4_K_M (Metal)",
    localAi: {
      supported: true,
      runtimeInstalled: true,
      runtimeVersion: "b5000",
      modelInstalled: true,
      visionInstalled: true,
      modelBytes: 1280000000,
      ready: true,
      running: true,
      accelMode: "Metal",
      idleSleepMin: 5,
      install: {
        running: true,
        stage: "model",
        stageLabel: "正在下载模型",
        percent: 42,
        bytesDone: 100,
        bytesTotal: 200,
        speedBps: 50,
      },
    },
    counts: {
      storeBytes: 409600,
      persons: 128,
      departments: 12,
      conversations: 45,
      episodes: 3620,
      embeddedEpisodes: 3620,
      pendingEpisodes: 0,
      assets: 240,
      embeddedImages: 180,
      embeddedAudios: 0,
      embeddedVideos: 0,
      docUnits: 64,
      docTextChunks: 50,
      docVisualPages: 10,
      docEmbeddedImages: 4,
      edges: 9800,
    },
    availableYears: ["2026", "2025", "2024"],
    sync: {
      running: true,
      stage: "text_embed",
      stageLabel: "正在编码对话",
      percent: 55,
      done: 55,
      total: 100,
      detail: "55 / 100",
      etaText: "约 1 分钟",
      lastSyncUnix: 1700000000,
      lastSyncText: "2026-12-19 10:00",
      lastSyncedLid: 9999,
    },
    ...overrides,
  };
}

function resetTestStorage(): void {
  (globalThis as unknown as { localStorage: Storage }).localStorage = makeMemoryStorage();
  resetKGStatusCacheForTest();
}

describe("kgStatusCache", () => {
  test("keeps live status in memory while stripping secrets and transient running flags on disk", () => {
    resetTestStorage();
    setActiveKGProfile("prof_a");
    const live = makeSampleStatus();
    setCachedKGStatus(live);

    // Same-session memory read preserves full live object
    const mem = getCachedKGStatus();
    expect(mem?.config.apiKey).toBe("sk-secret-key");
    expect(mem?.mcpToken).toBe("mcp-secret-token");
    expect(mem?.sync.running).toBe(true);

    // Simulate cold app relaunch (clear in-memory cache, keep localStorage)
    resetKGStatusCacheForTest();
    setActiveKGProfile("prof_a");

    const disk = getCachedKGStatus();
    expect(disk !== null).toBe(true);
    expect(disk?.state).toBe("ready");
    expect(disk?.counts.episodes).toBe(3620);
    expect(disk?.config.apiKey).toBe("");
    expect(disk?.config.mcpToken).toBe("");
    expect(disk?.mcpToken).toBe("");
    expect(disk?.sync.running).toBe(false);
    expect(disk?.localAi?.running).toBe(false);
    expect(disk?.localAi?.install.running).toBe(false);
  });

  test("isolates cached snapshots across different WeCom profiles", () => {
    resetTestStorage();
    setActiveKGProfile("prof_a");
    setCachedKGStatus(makeSampleStatus());

    // Switching to another profile must not leak prof_a's indexed status
    setActiveKGProfile("prof_b");
    expect(getCachedKGStatus()).toBe(null);
  });

  test("deriveKGIndexState detects cold-restart paused state and model readiness consistently", () => {
    const base = makeSampleStatus();
    const coldPaused = makeSampleStatus({
      sync: { ...base.sync, running: false, stage: "idle", lastSyncUnix: 0 },
      counts: { ...base.counts, embeddedEpisodes: 40, pendingEpisodes: 60 },
    });
    const d = deriveKGIndexState(coldPaused);
    expect(d.isSyncing).toBe(false);
    expect(d.isPaused).toBe(true);
    expect(d.initialBuildDone).toBe(false);
    expect(d.isModelConfigured).toBe(true);

    const remoteMissingModel = makeSampleStatus({
      config: { ...base.config, embedMode: "remote", endpoint: "https://api.x/v1", model: "" },
    });
    expect(deriveKGIndexState(remoteMissingModel).isEmbedModelReady).toBe(false);
    expect(deriveKGIndexState(remoteMissingModel).isModelConfigured).toBe(false);
  });

  test("reactive KGIndexStore preserves probed endpoint health and handles canceled/paused/done sync transitions", async () => {
    const storage = makeMemoryStorage();
    const handlers: {
      progress: ((p: SyncProgress) => void) | null;
      install: ((p: LocalAIInstallProgress) => void) | null;
    } = { progress: null, install: null };
    let statusCalls = 0;

    let remoteStatus = makeSampleStatus({
      config: {
        ...makeSampleStatus().config,
        embedMode: "remote",
        endpoint: "https://embed.internal/v1",
        model: "bge-m3",
      },
      endpointHealthy: true,
      endpointModel: "bge-m3",
      endpointLatencyMs: 38,
      sync: { ...makeSampleStatus().sync, running: false, stage: "done" },
    });

    const port: KGIndexPort = {
      async status(probe) {
        statusCalls += 1;
        if (probe) return remoteStatus;
        // Non-probe status omits probed latency/health details on remote endpoints.
        return {
          ...remoteStatus,
          endpointHealthy: false,
          endpointModel: "",
          endpointLatencyMs: 0,
          endpointError: "",
        };
      },
      async saveConfig(cfg: KGConfig) {
        remoteStatus = { ...remoteStatus, config: cfg };
        return remoteStatus;
      },
      async startSync() {},
      async cancelSync() {},
      async clearStore() {
        remoteStatus = {
          ...remoteStatus,
          state: "empty",
          counts: { ...remoteStatus.counts, episodes: 0, embeddedEpisodes: 0 },
        };
        return remoteStatus;
      },
      async rotateMCPToken() {
        return {
          ...remoteStatus,
          mcpToken: "new-token",
          endpointHealthy: false,
          endpointLatencyMs: 0,
        };
      },
      async startLocalAIInstall() {},
      async cancelLocalAIInstall() {},
      async clearLocalAI() {
        return remoteStatus;
      },
      onProgress(cb) {
        handlers.progress = cb;
        return () => {
          if (handlers.progress === cb) handlers.progress = null;
        };
      },
      onLocalInstall(cb) {
        handlers.install = cb;
        return () => {
          if (handlers.install === cb) handlers.install = null;
        };
      },
    };

    const store = createKGIndexStore(port, () => storage);
    const unsub = store.subscribe(() => {});

    // 1. Probed refresh sets endpoint health; subsequent non-probe refresh preserves it.
    await store.refresh(true);
    expect(store.getSnapshot().status?.endpointHealthy).toBe(true);
    expect(store.getSnapshot().status?.endpointLatencyMs).toBe(38);

    await store.refresh(false);
    expect(store.getSnapshot().status?.endpointHealthy).toBe(true);
    expect(store.getSnapshot().status?.endpointLatencyMs).toBe(38);

    // 2. rotateMCPToken also preserves probed endpoint health.
    const rotated = await store.rotateMCPToken();
    expect(rotated.mcpToken).toBe("new-token");
    expect(rotated.endpointHealthy).toBe(true);
    expect(rotated.endpointLatencyMs).toBe(38);

    // 3. Sync canceled event updates notice and triggers status refresh.
    const callsBeforeCancel = statusCalls;
    handlers.progress?.({
      ...remoteStatus.sync,
      running: false,
      stage: "canceled",
      stageLabel: "已暂停",
    });
    await Promise.resolve();
    expect(store.getSnapshot().lastNotice?.text).toBe("已暂停");
    expect(statusCalls).toBe(callsBeforeCancel + 1);

    // 4. Sync done with real new data increments dataVersion; "索引已是最新" does not.
    const v0 = store.getSnapshot().dataVersion;
    handlers.progress?.({
      ...remoteStatus.sync,
      running: false,
      stage: "done",
      stageLabel: "索引已是最新",
    });
    expect(store.getSnapshot().dataVersion).toBe(v0);

    handlers.progress?.({
      ...remoteStatus.sync,
      running: false,
      stage: "done",
      stageLabel: "同步完成",
      detail: "新增 5 段对话",
    });
    expect(store.getSnapshot().dataVersion).toBe(v0 + 1);
    expect(store.getSnapshot().lastNotice?.tone).toBe("ok");
    await Promise.resolve();
    await Promise.resolve();

    // 5. Local AI install done refreshes store status and emits ok notice.
    const callsBeforeInstall = statusCalls;
    handlers.install?.({
      running: false,
      stage: "done",
      stageLabel: "已完成",
      percent: 100,
      bytesDone: 100,
      bytesTotal: 100,
      speedBps: 0,
    });
    await Promise.resolve();
    expect(store.getSnapshot().lastNotice?.text).toBe("本地模型已就绪");
    expect(statusCalls).toBe(callsBeforeInstall + 1);

    unsub();
    store.dispose();
  });
});
