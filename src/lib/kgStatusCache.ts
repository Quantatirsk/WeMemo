import { NativeService, type Status as KGStatus } from "../mygo";

const STORAGE_KEY = "wememo.kg.status.v1";

interface PersistedKGStatusEnvelope {
  v: 1;
  profileHash: string;
  status: KGStatus;
}

let activeProfileHash = "";
let memStatus: KGStatus | null = null;
let hydrated = false;
let inflight: Promise<KGStatus | null> | null = null;

function extractProfileFromStorePath(storePath?: string): string {
  if (!storePath) return "";
  const normalized = storePath.replace(/\\/g, "/").replace(/\/+$/, "");
  const marker = "/live/";
  const idx = normalized.lastIndexOf(marker);
  if (idx < 0) return "";
  const tail = normalized.slice(idx + marker.length);
  return tail.includes("/") ? "" : tail.trim();
}

function matchesActiveProfile(envProfile: string, storePath?: string): boolean {
  if (!activeProfileHash) return true;
  if (envProfile && envProfile !== activeProfileHash) return false;
  const pathProfile = extractProfileFromStorePath(storePath);
  if (pathProfile && pathProfile !== activeProfileHash) return false;
  return true;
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

function readStorageSnapshot(): KGStatus | null {
  try {
    if (typeof localStorage === "undefined") return null;
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<PersistedKGStatusEnvelope> | null;
    if (!parsed || parsed.v !== 1 || !isValidStatusShape(parsed.status)) {
      return null;
    }
    const envProfile = typeof parsed.profileHash === "string" ? parsed.profileHash.trim() : "";
    if (!matchesActiveProfile(envProfile, parsed.status.storePath)) {
      return null;
    }
    return parsed.status;
  } catch {
    return null;
  }
}

function writeStorageSnapshot(st: KGStatus): void {
  try {
    if (typeof localStorage === "undefined") return;
    const profileHash = activeProfileHash || extractProfileFromStorePath(st.storePath);
    const envelope: PersistedKGStatusEnvelope = {
      v: 1,
      profileHash,
      status: sanitizeStatusForStorage(st),
    };
    localStorage.setItem(STORAGE_KEY, JSON.stringify(envelope));
  } catch {
    // ignore storage unavailable or quota errors
  }
}

export function setActiveKGProfile(profileHash?: string): void {
  const next = (profileHash ?? "").trim();
  if (!next || next === activeProfileHash) return;
  const hadPrevious = activeProfileHash !== "";
  activeProfileHash = next;
  if (hadPrevious || (memStatus && !matchesActiveProfile("", memStatus.storePath))) {
    memStatus = null;
    hydrated = false;
    inflight = null;
  }
}

export function getCachedKGStatus(): KGStatus | null {
  if (memStatus) return memStatus;
  if (!hydrated) {
    hydrated = true;
    memStatus = readStorageSnapshot();
  }
  return memStatus;
}

export function setCachedKGStatus(st: KGStatus): void {
  memStatus = st;
  hydrated = true;
  writeStorageSnapshot(st);
}

export function preloadKGStatus(profileHash?: string): Promise<KGStatus | null> {
  if (profileHash) {
    setActiveKGProfile(profileHash);
  }
  if (inflight) return inflight;
  const profileAtStart = activeProfileHash;
  const req = NativeService.getKGStatus(false)
    .then((st) => {
      if (profileAtStart === activeProfileHash) {
        setCachedKGStatus(st);
      }
      return st;
    })
    .catch(() => getCachedKGStatus())
    .finally(() => {
      if (inflight === req) {
        inflight = null;
      }
    });
  inflight = req;
  return req;
}

export function resetKGStatusCacheForTest(): void {
  activeProfileHash = "";
  memStatus = null;
  hydrated = false;
  inflight = null;
}
