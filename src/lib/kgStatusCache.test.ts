import { describe, expect, test } from "bun:test";

import type { Status as KGStatus } from "../mygo";
import {
  getCachedKGStatus,
  resetKGStatusCacheForTest,
  setActiveKGProfile,
  setCachedKGStatus,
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
});
