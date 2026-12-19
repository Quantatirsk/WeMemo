import { useSyncExternalStore } from "react";

import {
  KnowledgeService,
  events,
  type Config as KGConfig,
  type LocalAIInstallProgress,
  type Status as KGStatus,
  type SyncProgress,
} from "../mygo";

const STORAGE_KEY = "wememo.kg.status.v1";

interface PersistedKGStatusEnvelope {
  v: 1;
  profileHash: string;
  status: KGStatus;
}

export interface KGDerivedState {
  isHydrating: boolean;
  isReady: boolean;
  isSyncing: boolean;
  isPaused: boolean;
  hasIndexData: boolean;
  hasIndexed: boolean;
  initialBuildDone: boolean;
  pendingEpisodes: number;
  embeddedEpisodes: number;
  mediaCount: number;
  hasVectors: boolean;
  isEmbedModelReady: boolean;
  isModelConfigured: boolean;
  needsRebuild: boolean;
}

export interface KGNoticeEvent {
  id: number;
  tone: "ok" | "err" | "info";
  text: string;
}

export interface KGIndexSnapshot {
  status: KGStatus | null;
  derived: KGDerivedState;
  loading: boolean;
  dataVersion: number;
  lastNotice: KGNoticeEvent | null;
}

export interface KGIndexPort {
  status(probeEndpoint: boolean): Promise<KGStatus>;
  saveConfig(cfg: KGConfig): Promise<KGStatus>;
  startSync(fullRebuild: boolean): Promise<void>;
  cancelSync(): Promise<void>;
  clearStore(): Promise<KGStatus>;
  rotateMCPToken(): Promise<KGStatus>;
  startLocalAIInstall(): Promise<void>;
  cancelLocalAIInstall(): Promise<void>;
  clearLocalAI(deleteModel: boolean): Promise<KGStatus>;
  onProgress(cb: (prog: SyncProgress) => void): () => void;
  onLocalInstall(cb: (prog: LocalAIInstallProgress) => void): () => void;
}

/**
 * Canonical derived status selector shared across KnowledgeView, SearchPanel,
 * GraphInsightsPanel, GraphExplorerPanel, KGIndexGate, and IndexHealthBanner.
 */
export function deriveKGIndexState(status: KGStatus | null): KGDerivedState {
  const isHydrating = status === null;
  const isReady = status?.state === "ready";
  const isSyncing = Boolean(status?.sync?.running);
  const episodes = status?.counts?.episodes ?? 0;
  const hasIndexData = episodes > 0;
  const hasIndexed = isReady && hasIndexData;
  const pendingEpisodes = status?.counts?.pendingEpisodes ?? 0;
  const embeddedEpisodes = status?.counts?.embeddedEpisodes ?? 0;
  const isPaused =
    !isSyncing &&
    (status?.sync?.stage === "paused" ||
      (pendingEpisodes > 0 && embeddedEpisodes > 0 && (status?.sync?.lastSyncUnix ?? 0) === 0));
  const initialBuildDone =
    (status?.sync?.lastSyncUnix ?? 0) > 0 || (hasIndexData && pendingEpisodes === 0 && !isPaused);
  const mediaCount =
    (status?.counts?.embeddedImages ?? 0) +
    (status?.counts?.embeddedAudios ?? 0) +
    (status?.counts?.embeddedVideos ?? 0);
  const hasVectors =
    embeddedEpisodes + mediaCount + (status?.counts?.docUnits ?? 0) > 0;

  const mode = (status?.config?.embedMode || "local").trim();
  const isEmbedModelReady = Boolean(
    status &&
      (mode === "local"
        ? status.localAi?.ready
        : Boolean(status.config?.endpoint?.trim() && status.config?.model?.trim())),
  );
  const isModelConfigured = Boolean(status?.config?.enabled && isEmbedModelReady);
  const needsRebuild = Boolean(status?.indexMismatch || status?.state === "error");

  return {
    isHydrating,
    isReady,
    isSyncing,
    isPaused,
    hasIndexData,
    hasIndexed,
    initialBuildDone,
    pendingEpisodes,
    embeddedEpisodes,
    mediaCount,
    hasVectors,
    isEmbedModelReady,
    isModelConfigured,
    needsRebuild,
  };
}

function extractProfileFromStorePath(storePath?: string): string {
  if (!storePath) return "";
  const normalized = storePath.replace(/\\/g, "/").replace(/\/+$/, "");
  const marker = "/live/";
  const idx = normalized.lastIndexOf(marker);
  if (idx < 0) return "";
  const tail = normalized.slice(idx + marker.length);
  return tail.includes("/") ? "" : tail.trim();
}

function isValidStatusShape(v: unknown): v is KGStatus {
  if (!v || typeof v !== "object") return false;
  const st = v as Partial<KGStatus>;
  return (
    typeof st.state === "string" &&
    Boolean(st.config && typeof st.config === "object") &&
    Boolean(st.counts && typeof st.counts === "object") &&
    Boolean(st.sync && typeof st.sync === "object")
  );
}

function sanitizeStatusForStorage(st: KGStatus): KGStatus {
  const sanitizedSync = st.sync.running
    ? {
        ...st.sync,
        running: false,
        stage: "idle",
        stageLabel: "",
        detail: "",
        etaText: "",
      }
    : st.sync;

  const sanitizedLocalAi = st.localAi
    ? {
        ...st.localAi,
        running: false,
        install: st.localAi.install?.running
          ? {
              ...st.localAi.install,
              running: false,
              stage: "idle",
              stageLabel: "",
            }
          : st.localAi.install,
      }
    : undefined;

  return {
    ...st,
    mcpToken: "",
    config: {
      ...st.config,
      apiKey: "",
      mcpToken: "",
    },
    sync: sanitizedSync,
    localAi: sanitizedLocalAi,
  };
}

function preserveEndpointHealth(
  prev: KGStatus | null,
  fresh: KGStatus,
  probeEndpoint: boolean,
): KGStatus {
  if (probeEndpoint || !prev) return fresh;
  const isLocal = (fresh.config.embedMode || "local") === "local";
  if (
    !isLocal &&
    prev.config.embedMode === fresh.config.embedMode &&
    prev.config.endpoint === fresh.config.endpoint
  ) {
    return {
      ...fresh,
      endpointHealthy: prev.endpointHealthy,
      endpointModel: prev.endpointModel,
      endpointLatencyMs: prev.endpointLatencyMs,
      endpointError: prev.endpointError,
    };
  }
  if (
    isLocal &&
    fresh.endpointHealthy &&
    prev.endpointHealthy &&
    (prev.endpointLatencyMs ?? 0) > 0 &&
    !fresh.endpointLatencyMs
  ) {
    return {
      ...fresh,
      endpointLatencyMs: prev.endpointLatencyMs,
    };
  }
  return fresh;
}

export class KGIndexStore {
  private readonly port: KGIndexPort;
  private readonly getStorage: () => Storage | null;
  private readonly listeners = new Set<() => void>();

  private activeProfileHash = "";
  private hydrated = false;
  private subscribed = false;
  private unsubProgress: (() => void) | null = null;
  private unsubLocalInstall: (() => void) | null = null;
  private inflightNonProbe: Promise<KGStatus | null> | null = null;
  private statusSeq = 0;
  private noticeSeq = 0;
  private snapshot: KGIndexSnapshot;

  constructor(port: KGIndexPort, getStorage?: () => Storage | null) {
    this.port = port;
    this.getStorage =
      getStorage ??
      (() => (typeof localStorage !== "undefined" ? localStorage : null));
    this.snapshot = {
      status: null,
      derived: deriveKGIndexState(null),
      loading: false,
      dataVersion: 0,
      lastNotice: null,
    };
  }

  private matchesActiveProfile(envProfile: string, storePath?: string): boolean {
    if (!this.activeProfileHash) return true;
    if (envProfile && envProfile !== this.activeProfileHash) return false;
    const pathProfile = extractProfileFromStorePath(storePath);
    if (pathProfile && pathProfile !== this.activeProfileHash) return false;
    return true;
  }

  private readStorageSnapshot(): KGStatus | null {
    try {
      const storage = this.getStorage();
      if (!storage) return null;
      const raw = storage.getItem(STORAGE_KEY);
      if (!raw) return null;
      const parsed = JSON.parse(raw) as Partial<PersistedKGStatusEnvelope> | null;
      if (!parsed || parsed.v !== 1 || !isValidStatusShape(parsed.status)) {
        return null;
      }
      const envProfile =
        typeof parsed.profileHash === "string" ? parsed.profileHash.trim() : "";
      if (!this.matchesActiveProfile(envProfile, parsed.status.storePath)) {
        return null;
      }
      return parsed.status;
    } catch {
      return null;
    }
  }

  private writeStorageSnapshot(st: KGStatus): void {
    try {
      const storage = this.getStorage();
      if (!storage) return;
      const profileHash =
        this.activeProfileHash || extractProfileFromStorePath(st.storePath);
      const envelope: PersistedKGStatusEnvelope = {
        v: 1,
        profileHash,
        status: sanitizeStatusForStorage(st),
      };
      storage.setItem(STORAGE_KEY, JSON.stringify(envelope));
    } catch {
      // ignore storage unavailable or quota errors
    }
  }

  private ensureHydrated(): void {
    if (this.hydrated) return;
    this.hydrated = true;
    const disk = this.readStorageSnapshot();
    if (disk) {
      this.snapshot = {
        ...this.snapshot,
        status: disk,
        derived: deriveKGIndexState(disk),
      };
    }
  }

  private ensureSubscribed(): void {
    if (this.subscribed) return;
    this.subscribed = true;
    this.unsubProgress = this.port.onProgress((prog) => this.handleProgress(prog));
    this.unsubLocalInstall = this.port.onLocalInstall((prog) =>
      this.handleLocalInstall(prog),
    );
  }

  dispose(): void {
    this.unsubProgress?.();
    this.unsubLocalInstall?.();
    this.unsubProgress = null;
    this.unsubLocalInstall = null;
    this.subscribed = false;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.ensureHydrated();
    this.ensureSubscribed();
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  getSnapshot = (): KGIndexSnapshot => {
    this.ensureHydrated();
    return this.snapshot;
  };

  private emit(patch: {
    status?: KGStatus | null;
    loading?: boolean;
    dataVersion?: number;
    lastNotice?: KGNoticeEvent | null;
  }): void {
    const nextStatus =
      patch.status !== undefined ? patch.status : this.snapshot.status;
    const nextDerived =
      patch.status !== undefined
        ? deriveKGIndexState(nextStatus)
        : this.snapshot.derived;
    this.snapshot = {
      status: nextStatus,
      derived: nextDerived,
      loading: patch.loading !== undefined ? patch.loading : this.snapshot.loading,
      dataVersion:
        patch.dataVersion !== undefined
          ? patch.dataVersion
          : this.snapshot.dataVersion,
      lastNotice:
        patch.lastNotice !== undefined
          ? patch.lastNotice
          : this.snapshot.lastNotice,
    };
    for (const cb of this.listeners) {
      cb();
    }
  }

  private makeNotice(tone: KGNoticeEvent["tone"], text: string): KGNoticeEvent {
    this.noticeSeq += 1;
    return { id: this.noticeSeq, tone, text };
  }

  setActiveProfile(profileHash?: string): void {
    const next = (profileHash ?? "").trim();
    if (!next || next === this.activeProfileHash) return;
    const hadPrevious = this.activeProfileHash !== "";
    this.activeProfileHash = next;
    const curStatus = this.snapshot.status;
    if (hadPrevious || (curStatus && !this.matchesActiveProfile("", curStatus.storePath))) {
      this.hydrated = false;
      this.inflightNonProbe = null;
      this.statusSeq += 1;
      const disk = this.readStorageSnapshot();
      this.hydrated = true;
      this.emit({
        status: disk,
        loading: false,
      });
    }
  }

  getCachedStatus(): KGStatus | null {
    this.ensureHydrated();
    return this.snapshot.status;
  }

  setCachedStatus(st: KGStatus): void {
    this.hydrated = true;
    this.writeStorageSnapshot(st);
    this.emit({ status: st });
  }

  async refresh(probeEndpoint = false): Promise<KGStatus | null> {
    this.ensureHydrated();
    this.ensureSubscribed();
    if (!probeEndpoint && this.inflightNonProbe) {
      return this.inflightNonProbe;
    }

    const seq = ++this.statusSeq;
    const profileAtStart = this.activeProfileHash;
    if (this.snapshot.status === null) {
      this.emit({ loading: true });
    }

    const req = this.port
      .status(probeEndpoint)
      .then((fresh) => {
        if (seq !== this.statusSeq || profileAtStart !== this.activeProfileHash) {
          return fresh;
        }
        const merged = preserveEndpointHealth(
          this.snapshot.status,
          fresh,
          probeEndpoint,
        );
        this.hydrated = true;
        this.writeStorageSnapshot(merged);
        this.emit({ status: merged, loading: false });
        return merged;
      })
      .catch((err) => {
        if (seq === this.statusSeq) {
          this.emit({ loading: false });
        }
        if (probeEndpoint) {
          throw err;
        }
        return this.snapshot.status;
      })
      .finally(() => {
        if (!probeEndpoint && this.inflightNonProbe === req) {
          this.inflightNonProbe = null;
        }
      });

    if (!probeEndpoint) {
      this.inflightNonProbe = req;
    }
    return req;
  }

  async preload(profileHash?: string): Promise<KGStatus | null> {
    if (profileHash) {
      this.setActiveProfile(profileHash);
    }
    return this.refresh(false);
  }

  async saveConfig(cfg: KGConfig): Promise<KGStatus> {
    this.ensureSubscribed();
    const seq = ++this.statusSeq;
    const next = await this.port.saveConfig(cfg);
    if (seq === this.statusSeq) {
      this.hydrated = true;
      this.writeStorageSnapshot(next);
      this.emit({ status: next, loading: false });
    }
    return next;
  }

  async rotateMCPToken(): Promise<KGStatus> {
    this.ensureSubscribed();
    const next = await this.port.rotateMCPToken();
    const prev = this.snapshot.status;
    const merged = prev
      ? {
          ...next,
          endpointHealthy: prev.endpointHealthy,
          endpointModel: prev.endpointModel,
          endpointLatencyMs: prev.endpointLatencyMs,
          endpointError: prev.endpointError,
        }
      : next;
    this.hydrated = true;
    this.writeStorageSnapshot(merged);
    this.emit({ status: merged });
    return merged;
  }

  async startSync(fullRebuild = false, cfgToEnable?: KGConfig | null): Promise<void> {
    this.ensureSubscribed();
    const cur = this.snapshot.status;
    const shouldPersist =
      Boolean(cfgToEnable) &&
      (fullRebuild ||
        !cur?.config.enabled ||
        cur.state === "empty" ||
        cur.state === "disabled");
    if (shouldPersist && cfgToEnable) {
      await this.saveConfig({ ...cfgToEnable, enabled: true });
    }
    if (fullRebuild) {
      this.emit({ dataVersion: this.snapshot.dataVersion + 1 });
    }
    await this.port.startSync(fullRebuild);
    if (shouldPersist) {
      void this.refresh(false);
    }
  }

  async cancelSync(): Promise<void> {
    this.ensureSubscribed();
    await this.port.cancelSync().catch(() => {});
  }

  async clearStore(): Promise<KGStatus> {
    this.ensureSubscribed();
    const next = await this.port.clearStore();
    this.hydrated = true;
    this.writeStorageSnapshot(next);
    this.emit({
      status: next,
      dataVersion: this.snapshot.dataVersion + 1,
    });
    return next;
  }

  async startLocalAIInstall(cfgOverride?: KGConfig): Promise<KGStatus | null> {
    this.ensureSubscribed();
    let saved: KGStatus | null = null;
    if (cfgOverride) {
      saved = await this.saveConfig(cfgOverride);
    }
    await this.port.startLocalAIInstall();
    void this.refresh(false);
    return saved;
  }

  async cancelLocalAIInstall(): Promise<void> {
    this.ensureSubscribed();
    await this.port.cancelLocalAIInstall().catch(() => {});
  }

  async clearLocalAI(deleteModel: boolean): Promise<KGStatus> {
    this.ensureSubscribed();
    const next = await this.port.clearLocalAI(deleteModel);
    this.hydrated = true;
    this.writeStorageSnapshot(next);
    this.emit({ status: next });
    return next;
  }

  private handleProgress(prog: SyncProgress): void {
    const prev = this.snapshot.status;
    const nextStatus = prev ? { ...prev, sync: prog } : null;
    if (nextStatus) {
      this.writeStorageSnapshot(nextStatus);
    }

    if (prog.running) {
      this.emit({
        status: nextStatus,
        lastNotice:
          this.snapshot.lastNotice?.tone === "info"
            ? null
            : this.snapshot.lastNotice,
      });
      return;
    }

    if (prog.stage === "done") {
      const bumpedVersion =
        prog.stageLabel !== "索引已是最新"
          ? this.snapshot.dataVersion + 1
          : this.snapshot.dataVersion;
      this.emit({
        status: nextStatus,
        dataVersion: bumpedVersion,
        lastNotice: this.makeNotice("ok", prog.detail || "图谱同步完成"),
      });
      void this.refresh(false);
    } else if (prog.stage === "error") {
      this.emit({
        status: nextStatus,
        lastNotice: this.makeNotice(
          "err",
          prog.lastError || prog.detail || "图谱同步失败",
        ),
      });
      void this.refresh(false);
    } else if (prog.stage === "paused") {
      this.emit({
        status: nextStatus,
        lastNotice: this.makeNotice("info", "已暂停，当前进度已保存，可随时继续"),
      });
      void this.refresh(false);
    } else if (prog.stage === "canceled") {
      this.emit({
        status: nextStatus,
        lastNotice: this.makeNotice("info", "已暂停"),
      });
      void this.refresh(false);
    } else {
      this.emit({ status: nextStatus });
    }
  }

  private handleLocalInstall(prog: LocalAIInstallProgress): void {
    const prev = this.snapshot.status;
    const nextStatus =
      prev && prev.localAi
        ? { ...prev, localAi: { ...prev.localAi, install: prog } }
        : prev;

    if (prog.running) {
      this.emit({ status: nextStatus });
      return;
    }

    if (prog.stage === "done") {
      this.emit({
        status: nextStatus,
        lastNotice: this.makeNotice("ok", "本地模型已就绪"),
      });
      void this.refresh(false);
    } else if (prog.stage === "error") {
      this.emit({
        status: nextStatus,
        lastNotice: this.makeNotice("err", prog.error || "本地模型下载失败"),
      });
      void this.refresh(false);
    } else if (prog.stage === "canceled") {
      this.emit({
        status: nextStatus,
        lastNotice: this.makeNotice("info", "已暂停下载，下次可继续"),
      });
      void this.refresh(false);
    } else {
      this.emit({ status: nextStatus });
    }
  }

  resetForTest(): void {
    this.activeProfileHash = "";
    this.hydrated = false;
    this.inflightNonProbe = null;
    this.statusSeq = 0;
    this.noticeSeq = 0;
    this.snapshot = {
      status: null,
      derived: deriveKGIndexState(null),
      loading: false,
      dataVersion: 0,
      lastNotice: null,
    };
  }
}

export function createKGIndexPort(): KGIndexPort {
  return {
    status: (probe) => KnowledgeService.status(probe),
    saveConfig: (cfg) => KnowledgeService.saveConfig(cfg),
    startSync: (full) => KnowledgeService.startSync(full),
    cancelSync: () => KnowledgeService.cancelSync(),
    clearStore: () => KnowledgeService.clearStore(),
    rotateMCPToken: () => KnowledgeService.rotateMCPToken(),
    startLocalAIInstall: () => KnowledgeService.startLocalAIInstall(),
    cancelLocalAIInstall: () => KnowledgeService.cancelLocalAIInstall(),
    clearLocalAI: (del) => KnowledgeService.clearLocalAI(del),
    onProgress: (cb) => events.kgProgress.on(cb),
    onLocalInstall: (cb) => events.kgLocalInstall.on(cb),
  };
}

export function createKGIndexStore(
  port: KGIndexPort,
  getStorage?: () => Storage | null,
): KGIndexStore {
  return new KGIndexStore(port, getStorage);
}

export const kgIndexStore = createKGIndexStore(createKGIndexPort());

export function useKGIndex(): KGIndexSnapshot {
  return useSyncExternalStore(
    kgIndexStore.subscribe,
    kgIndexStore.getSnapshot,
    kgIndexStore.getSnapshot,
  );
}

export function setActiveKGProfile(profileHash?: string): void {
  kgIndexStore.setActiveProfile(profileHash);
}

export function getCachedKGStatus(): KGStatus | null {
  return kgIndexStore.getCachedStatus();
}

export function setCachedKGStatus(st: KGStatus): void {
  kgIndexStore.setCachedStatus(st);
}

export function preloadKGStatus(profileHash?: string): Promise<KGStatus | null> {
  return kgIndexStore.preload(profileHash);
}

export function resetKGStatusCacheForTest(): void {
  kgIndexStore.resetForTest();
}
