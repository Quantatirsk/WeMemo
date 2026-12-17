import { NativeService, type ConvSidecar, type MessageWindowResp } from "../mygo";
import { hasId } from "./format";

export const CHAT_WINDOW_SIZE = 40;
export const CHAT_LOAD_PAGE_SIZE = 60;
const MAX_CACHED_CONVS = 48;
const MAX_CACHED_SIDECARS = 64;

interface WindowCacheEntry {
  resp: MessageWindowResp;
  gen: number;
}

interface SidecarCacheEntry {
  sidecar: ConvSidecar;
  gen: number;
}

const windowLRU = new Map<string, WindowCacheEntry>();
const windowInflight = new Map<string, Promise<MessageWindowResp>>();

const sidecarLRU = new Map<string, SidecarCacheEntry>();
const sidecarInflight = new Map<string, Promise<ConvSidecar>>();

let cacheGen = 1;

export function getCachedMessageWindow(
  convLid: string,
): { resp: MessageWindowResp; fresh: boolean } | null {
  if (!hasId(convLid)) return null;
  const entry = windowLRU.get(convLid);
  if (!entry) return null;
  windowLRU.delete(convLid);
  windowLRU.set(convLid, entry);
  return { resp: entry.resp, fresh: entry.gen === cacheGen };
}

export function setCachedMessageWindow(convLid: string, resp: MessageWindowResp): void {
  if (!hasId(convLid)) return;
  windowLRU.delete(convLid);
  windowLRU.set(convLid, { resp, gen: cacheGen });
  if (windowLRU.size > MAX_CACHED_CONVS) {
    const oldest = windowLRU.keys().next().value;
    if (oldest !== undefined) windowLRU.delete(oldest);
  }
}

export function prefetchMessageWindow(convLid: string): Promise<MessageWindowResp> {
  const cached = getCachedMessageWindow(convLid);
  if (cached && cached.fresh) {
    return Promise.resolve(cached.resp);
  }
  const existing = windowInflight.get(convLid);
  if (existing) return existing;

  const genAtStart = cacheGen;
  const req = NativeService.getMessageWindow({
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
      if (genAtStart === cacheGen) {
        setCachedMessageWindow(convLid, res);
      }
      return res;
    })
    .finally(() => {
      if (windowInflight.get(convLid) === req) {
        windowInflight.delete(convLid);
      }
    });

  windowInflight.set(convLid, req);
  return req;
}

export function getCachedConvSidecar(
  convLid: string,
): { sidecar: ConvSidecar; fresh: boolean } | null {
  if (!hasId(convLid)) return null;
  const entry = sidecarLRU.get(convLid);
  if (!entry) return null;
  sidecarLRU.delete(convLid);
  sidecarLRU.set(convLid, entry);
  return { sidecar: entry.sidecar, fresh: entry.gen === cacheGen };
}

export function prefetchConvSidecar(convLid: string): Promise<ConvSidecar> {
  const cached = getCachedConvSidecar(convLid);
  if (cached && cached.fresh) {
    return Promise.resolve(cached.sidecar);
  }
  const existing = sidecarInflight.get(convLid);
  if (existing) return existing;

  const genAtStart = cacheGen;
  const req = NativeService.getConversationSidecar(convLid)
    .then((res) => {
      if (genAtStart === cacheGen) {
        sidecarLRU.delete(convLid);
        sidecarLRU.set(convLid, { sidecar: res, gen: cacheGen });
        if (sidecarLRU.size > MAX_CACHED_SIDECARS) {
          const oldest = sidecarLRU.keys().next().value;
          if (oldest !== undefined) sidecarLRU.delete(oldest);
        }
      }
      return res;
    })
    .finally(() => {
      if (sidecarInflight.get(convLid) === req) {
        sidecarInflight.delete(convLid);
      }
    });

  sidecarInflight.set(convLid, req);
  return req;
}

/** Quietly warms the top visible conversations in small background batches so first clicks hit RAM in 0ms. */
export function warmTopConversations(convLids: string[]): void {
  const targets = convLids.filter((lid) => {
    if (!hasId(lid)) return false;
    const hit = windowLRU.get(lid);
    return !hit || hit.gen !== cacheGen;
  });
  if (targets.length === 0) return;

  const genAtStart = cacheGen;
  let cursor = 0;
  const concurrency = 3;

  const pump = () => {
    if (genAtStart !== cacheGen || cursor >= targets.length) return;
    const lid = targets[cursor++];
    void prefetchMessageWindow(lid)
      .catch(() => {})
      .finally(() => {
        if (genAtStart === cacheGen && cursor < targets.length) {
          window.setTimeout(pump, 8);
        }
      });
  };

  window.setTimeout(() => {
    for (let i = 0; i < Math.min(concurrency, targets.length); i++) {
      pump();
    }
  }, 60);
}

export function bumpMessageWindowCacheGen(): void {
  cacheGen += 1;
  windowInflight.clear();
  sidecarInflight.clear();
}

export function clearMessageWindowCache(): void {
  cacheGen += 1;
  windowLRU.clear();
  windowInflight.clear();
  sidecarLRU.clear();
  sidecarInflight.clear();
}
