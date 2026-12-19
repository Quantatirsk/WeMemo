import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  Archive,
  BellOff,
  Check,
  FileOutput,
  FolderOpen,
  Info,
  KeyRound,
  Loader2,
  Menu,
  Pin,
  RefreshCw,
  Search,
  ShieldCheck,
  SlidersHorizontal,
  X,
} from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { Virtuoso } from "react-virtuoso";

import {
  events,
  NativeService,
  type AppStatus,
  type ConvSummary,
  type ConvTabCounts,
  type FilterMeta,
  type KeyExtractActionResult,
  type MacPermissionsStatus,
  type OpenExportProgress,
  type SearchHit,
} from "./mygo";
import type { LightboxTarget, PreviewTarget } from "./lib/previewTypes";
import { hasId } from "./lib/format";
import { useLatestSeq } from "./lib/latestSeq";
import { preloadKGStatus, setActiveKGProfile } from "./lib/kgStatusCache";
import {
  bumpMessageWindowCacheGen,
  clearMessageWindowCache,
  warmTopConversations,
} from "./lib/windowCache";
import { replaceWecomEmojisPlain } from "./lib/wecomEmoji";
import { Avatar } from "./components/Avatar";
import { ChatStage, type KnowledgeReturnBanner } from "./components/ChatStage";
import { ContactsView } from "./components/ContactsView";
import { FavoritesView } from "./components/FavoritesView";
import { GroupInspector } from "./components/GroupInspector";
import { MediaLightbox } from "./components/MediaLightbox";
import {
  DateYmdPicker,
  EMPTY_DATE_YMD,
  formatDateYmdLabel,
  hasDateYmd,
  SenderPicker,
  type DateYmdValue,
} from "./components/MessageFilterControls";
import { OnboardingStage } from "./components/OnboardingStage";
import { TrafficLights } from "./components/TrafficLights";
import {
  AboutModal,
  APP_AUTHOR,
  APP_AUTHOR_EMAIL,
  APP_REPO_NAME,
} from "./components/AboutModal";
import { OpenExportModal } from "./components/OpenExportModal";
import { UserProfileModal } from "./components/UserProfileModal";
import {
  ConversationRow,
  PreviewPanelFallback,
  RailButton,
  WeComContactsIcon,
  WeComFavoritesIcon,
  WeComInsightsIcon,
  WeComMsgIcon,
} from "./components/WorkspaceSidebarItems";

const GlimmerView = lazy(() =>
  import("./glimmer/GlimmerView").then((m) => ({ default: m.GlimmerView })),
);
const KnowledgeView = lazy(() =>
  import("./components/KnowledgeView").then((m) => ({ default: m.KnowledgeView })),
);

type WorkspaceKey = "messages" | "contacts" | "favorites" | "knowledge";
type ConvTabKey = "all" | "dm" | "group" | "app" | "wedoc" | "pinned" | "muted" | "archived";

const CONV_PAGE_SIZE = 150;

const EMPTY_COUNTS: ConvTabCounts = {
  all: 0,
  dm: 0,
  group: 0,
  app: 0,
  weDoc: 0,
  pinned: 0,
  muted: 0,
  archived: 0,
};

const PRIMARY_CONV_TABS: { key: ConvTabKey; label: string; countKey: keyof ConvTabCounts }[] = [
  { key: "all", label: "全部", countKey: "all" },
  { key: "dm", label: "单聊", countKey: "dm" },
  { key: "group", label: "群聊", countKey: "group" },
  { key: "app", label: "应用", countKey: "app" },
  { key: "wedoc", label: "文档", countKey: "weDoc" },
];

const STATUS_CONV_TABS: { key: ConvTabKey; label: string; countKey: keyof ConvTabCounts }[] = [
  { key: "pinned", label: "置顶", countKey: "pinned" },
  { key: "muted", label: "免打扰", countKey: "muted" },
  { key: "archived", label: "已归档", countKey: "archived" },
];

const WORKSPACE_ORDER: WorkspaceKey[] = ["messages", "contacts", "favorites", "knowledge"];

const CONV_LIST_COMPONENTS = {
  Footer: () => <div className="h-2" />,
};

interface JumpState {
  convLid: string;
  msgLid: string;
  nonce: number;
}

interface ToastState {
  id: number;
  tone: "ok" | "info" | "warn" | "err";
  text: string;
  actionLabel?: string;
  onAction?: () => void;
}

export function App() {
  const [status, setStatus] = useState<AppStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [launchingClient, setLaunchingClient] = useState(false);
  const [copiedCmd, setCopiedCmd] = useState(false);

  const [workspace, setWorkspace] = useState<WorkspaceKey>("messages");
  const [convTab, setConvTab] = useState<ConvTabKey>("all");
  const [searchInput, setSearchInput] = useState("");
  const [searchQuery, setSearchQuery] = useState("");
  const [showGlobalFilters, setShowGlobalFilters] = useState(false);
  const [globalDate, setGlobalDate] = useState<DateYmdValue>(EMPTY_DATE_YMD);
  const [globalSender, setGlobalSender] = useState("");
  const [globalFilterMeta, setGlobalFilterMeta] = useState<FilterMeta>({ years: [], senders: [] });

  const [conversations, setConversations] = useState<ConvSummary[]>([]);
  const [convCounts, setConvCounts] = useState<ConvTabCounts>(EMPTY_COUNTS);
  const [convHasMore, setConvHasMore] = useState(false);
  const [loadingConvs, setLoadingConvs] = useState(false);
  const [searchHits, setSearchHits] = useState<SearchHit[]>([]);
  const [searchingHits, setSearchingHits] = useState(false);

  const [activeConv, setActiveConv] = useState<ConvSummary | null>(null);
  const [jumpTarget, setJumpTarget] = useState<JumpState | null>(null);
  const [refreshNonce, setRefreshNonce] = useState(0);

  const [inspectorOpen, setInspectorOpen] = useState(false);
  const [profileUid, setProfileUid] = useState<string | null>(null);
  const [lightboxTarget, setLightboxTarget] = useState<LightboxTarget | null>(null);
  const [openExportModalOpen, setOpenExportModalOpen] = useState(false);
  const [aboutModalOpen, setAboutModalOpen] = useState(false);
  const [moreMenuOpen, setMoreMenuOpen] = useState(false);
  const [knowledgeViewMode, setKnowledgeViewMode] = useState<"graph" | "glimmer">("graph");
  const [onboardingGlimmerOpen, setOnboardingGlimmerOpen] = useState(false);
  const [knowledgeReturn, setKnowledgeReturn] = useState<{
    origin: "graph" | "glimmer";
    convLid?: string;
    msgLid?: string;
  } | null>(null);
  const [knowledgeMounted, setKnowledgeMounted] = useState(false);
  const [glimmerMounted, setGlimmerMounted] = useState(false);
  const [openExportProgress, setOpenExportProgress] = useState<OpenExportProgress | null>(null);
  const [macPerms, setMacPerms] = useState<MacPermissionsStatus | null>(null);
  const [extractingKeys, setExtractingKeys] = useState(false);
  const [extractResult, setExtractResult] = useState<KeyExtractActionResult | null>(null);
  const [fdaGuideOpened, setFdaGuideOpened] = useState(false);
  const [toast, setToast] = useState<ToastState | null>(null);

  const searchInputRef = useRef<HTMLInputElement>(null);
  const leftFilterPopoverRef = useRef<HTMLDivElement>(null);
  const moreMenuRef = useRef<HTMLDivElement>(null);
  const convsRef = useRef<ConvSummary[]>([]);
  convsRef.current = conversations;
  const activeConvRef = useRef<ConvSummary | null>(null);
  activeConvRef.current = activeConv;
  const loadingMoreRef = useRef(false);
  const convSeq = useLatestSeq();
  const searchSeq = useLatestSeq();
  const statusSeq = useLatestSeq();
  const jumpSeq = useLatestSeq();
  const jumpNonceRef = useRef(0);
  const toastIdRef = useRef(0);

  const showToast = useCallback(
    (tone: ToastState["tone"], text: string, action?: { label: string; onClick: () => void }) => {
      toastIdRef.current += 1;
      setToast({
        id: toastIdRef.current,
        tone,
        text,
        actionLabel: action?.label,
        onAction: action?.onClick,
      });
    },
    [],
  );

  useEffect(() => {
    if (!toast) return;
    const ms = toast.actionLabel ? 7500 : toast.tone === "err" || toast.tone === "warn" ? 5000 : 2800;
    const timer = setTimeout(() => setToast(null), ms);
    return () => clearTimeout(timer);
  }, [toast]);

  const loadMacPermissions = useCallback(async () => {
    try {
      const next = await NativeService.getMacPermissions();
      setMacPerms(next);
      return next;
    } catch {
      return null;
    }
  }, []);

  const loadStatus = useCallback(async () => {
    const ticket = statusSeq.next();
    try {
      const [next] = await Promise.all([NativeService.getAppStatus(), loadMacPermissions()]);
      if (!ticket.isCurrent()) return null;
      setStatus(next);
      return next;
    } catch {
      return null;
    } finally {
      if (ticket.isCurrent()) setLoading(false);
    }
  }, [loadMacPermissions, statusSeq]);

  // Initial status fetch + hydrate any in-flight/last open data export state
  useEffect(() => {
    void loadStatus();
    void NativeService.getOpenExportState()
      .then((st) => {
        if (st && st.stage && st.stage !== "idle") {
          setOpenExportProgress(st);
        }
      })
      .catch(() => {});
  }, [loadStatus]);

  const isReady = Boolean(status?.ready && !status?.needsKey);
  const needsOnboarding = !loading && Boolean(!status || status.needsKey || !status.ready);
  const isExportingOpen = Boolean(
    openExportProgress &&
      (openExportProgress.running ||
        (openExportProgress.stage !== "" &&
          openExportProgress.stage !== "idle" &&
          openExportProgress.stage !== "done" &&
          openExportProgress.stage !== "error" &&
          openExportProgress.stage !== "canceled")),
  );
  const openExportPercent = Math.max(0, Math.min(100, Math.round(openExportProgress?.percent ?? 0)));
  const isSearchActive = searchQuery !== "" || hasDateYmd(globalDate) || globalSender !== "";

  const isGlimmerActive = needsOnboarding
    ? onboardingGlimmerOpen
    : workspace === "knowledge" && knowledgeViewMode === "glimmer";

  useEffect(() => {
    if (status?.profileHash) {
      setActiveKGProfile(status.profileHash);
    }
  }, [status?.profileHash]);

  useEffect(() => {
    if (!isReady) return;
    const timer = window.setTimeout(() => {
      void import("./components/KnowledgeView");
      void preloadKGStatus(status?.profileHash);
    }, 80);
    return () => window.clearTimeout(timer);
  }, [isReady, status?.profileHash]);

  useEffect(() => {
    if (workspace === "knowledge") {
      setKnowledgeMounted(true);
      setKnowledgeReturn(null);
    }
  }, [workspace]);

  useEffect(() => {
    if (isGlimmerActive) {
      setGlimmerMounted(true);
    }
  }, [isGlimmerActive]);

  // Debounce sidebar search input
  useEffect(() => {
    const timer = setTimeout(() => setSearchQuery(searchInput.trim()), 150);
    return () => clearTimeout(timer);
  }, [searchInput]);

  // Fetch conversation page (initial, tab change, search filter, or refresh preserving loaded length)
  const fetchConversations = useCallback(
    async (tab: ConvTabKey, query: string, keepLoadedCount: boolean) => {
      const ticket = convSeq.next();
      const limit = keepLoadedCount
        ? Math.min(1000, Math.max(CONV_PAGE_SIZE, convsRef.current.length))
        : query !== ""
          ? 80
          : CONV_PAGE_SIZE;

      if (!keepLoadedCount) setLoadingConvs(true);
      try {
        const res = await NativeService.listConversations({
          tab,
          query,
          includeHidden: tab === "archived",
          offset: 0,
          limit,
        });
        if (!ticket.isCurrent()) return;

        const items = res.items || [];
        setConversations(items);
        setConvCounts(res.counts || EMPTY_COUNTS);
        setConvHasMore(Boolean(res.hasMore));
        if (query === "" && items.length > 0) {
          warmTopConversations(items.slice(0, 12).map((c) => c.lid));
        }

        // Keep active conversation metadata fresh or select first conversation on initial load
        const current = activeConvRef.current;
        if (current) {
          const updated = items.find((c) => c.lid === current.lid);
          if (updated) {
            setActiveConv(updated);
          }
        } else if (items.length > 0 && query === "") {
          setActiveConv(items[0]);
        }
      } catch {
        // ignore transient refresh races
      } finally {
        if (ticket.isCurrent()) setLoadingConvs(false);
      }
    },
    [convSeq],
  );

  // Incremental load-more for Virtuoso endReached
  const loadMoreConversations = useCallback(async () => {
    if (!convHasMore || loadingMoreRef.current || isSearchActive) return;
    loadingMoreRef.current = true;
    const ticket = convSeq.snapshot();
    const offset = convsRef.current.length;
    try {
      const res = await NativeService.listConversations({
        tab: convTab,
        query: "",
        includeHidden: convTab === "archived",
        offset,
        limit: CONV_PAGE_SIZE,
      });
      if (!ticket.isCurrent()) return;
      const nextItems = res.items || [];
      setConvHasMore(Boolean(res.hasMore));
      if (res.counts) setConvCounts(res.counts);
      if (nextItems.length > 0) {
        setConversations((prev) => {
          const seen = new Set(prev.map((c) => c.lid));
          const merged = [...prev];
          for (const item of nextItems) {
            if (!seen.has(item.lid)) {
              seen.add(item.lid);
              merged.push(item);
            }
          }
          return merged;
        });
      }
    } catch {
      // ignore transient errors
    } finally {
      loadingMoreRef.current = false;
    }
  }, [convHasMore, convTab, isSearchActive, convSeq]);

  // Load conversations whenever ready state, tab, or search query changes
  useEffect(() => {
    if (!isReady) return;
    void fetchConversations(convTab, searchQuery, false);
  }, [isReady, convTab, searchQuery, fetchConversations]);

  // Load global date/sender filter metadata once ready and whenever data refreshes
  useEffect(() => {
    if (!isReady) return;
    let alive = true;
    void NativeService.getGlobalFilterMeta()
      .then((meta) => {
        if (alive) {
          setGlobalFilterMeta({
            years: meta.years || [],
            senders: meta.senders || [],
          });
        }
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [isReady, refreshNonce]);

  // Run global message search when query, date, or sender filter is active
  useEffect(() => {
    if (!isReady || !isSearchActive) {
      setSearchHits([]);
      setSearchingHits(false);
      return;
    }
    const ticket = searchSeq.next();
    setSearchingHits(true);
    void NativeService.searchMessages({
      tab: convTab,
      query: searchQuery,
      sender: globalSender,
      year: globalDate.year,
      month: globalDate.month,
      day: globalDate.day,
      limit: 150,
    })
      .then((hits) => {
        if (!ticket.isCurrent()) return;
        setSearchHits(hits || []);
      })
      .catch(() => {
        if (!ticket.isCurrent()) return;
        setSearchHits([]);
      })
      .finally(() => {
        if (ticket.isCurrent()) setSearchingHits(false);
      });
  }, [isReady, isSearchActive, convTab, searchQuery, globalSender, globalDate.year, globalDate.month, globalDate.day, refreshNonce, searchSeq]);

  // Jump deterministically to any conversation (even beyond page 1 / hidden / archived) and optional message
  const handleJumpToChat = useCallback(async (convLid: string, msgLid?: string) => {
    if (!hasId(convLid)) return;
    const ticket = jumpSeq.next();
    setProfileUid(null);
    setWorkspace("messages");

    const targetMsg = hasId(msgLid) ? msgLid : "";
    const found =
      activeConvRef.current?.lid === convLid
        ? activeConvRef.current
        : convsRef.current.find((c) => c.lid === convLid);

    if (found) {
      setActiveConv(found);
      if (targetMsg) {
        jumpNonceRef.current += 1;
        setJumpTarget({ convLid, msgLid: targetMsg, nonce: jumpNonceRef.current });
      } else {
        setJumpTarget(null);
      }
      return;
    }

    // Look up conversation metadata directly from Info.db via GetMessageWindow
    try {
      const resp = await NativeService.getMessageWindow({
        convLid,
        anchorLid: "",
        offset: -1,
        limit: 1,
      });
      if (!ticket.isCurrent()) return;
      if (resp.conv && hasId(resp.conv.lid)) {
        setActiveConv(resp.conv);
        if (targetMsg) {
          jumpNonceRef.current += 1;
          setJumpTarget({ convLid, msgLid: targetMsg, nonce: jumpNonceRef.current });
        } else {
          setJumpTarget(null);
        }
      }
    } catch {
      // ignore invalid convLid
    }
  }, [jumpSeq]);

  const handleJumpToMessage = useCallback(
    (convLid: string, msgLid: string) => {
      void handleJumpToChat(convLid, msgLid);
    },
    [handleJumpToChat],
  );

  const handleReturnToKnowledge = useCallback(() => {
    if (!knowledgeReturn) return;
    setKnowledgeViewMode(knowledgeReturn.origin);
    setKnowledgeReturn(null);
    setWorkspace("knowledge");
  }, [knowledgeReturn]);

  const handleDismissKnowledgeReturn = useCallback(() => {
    setKnowledgeReturn(null);
  }, []);

  const chatReturnBanner = useMemo<KnowledgeReturnBanner | null>(() => {
    if (!knowledgeReturn) return null;
    return {
      origin: knowledgeReturn.origin,
      anchorConvLid: knowledgeReturn.convLid,
      anchorMsgLid: knowledgeReturn.msgLid,
      onReturn: handleReturnToKnowledge,
      onDismiss: handleDismissKnowledgeReturn,
    };
  }, [knowledgeReturn, handleReturnToKnowledge, handleDismissKnowledgeReturn]);

  const handleToggleInspector = useCallback(() => {
    setInspectorOpen((v) => !v);
  }, []);

  const handleSelectUser = useCallback((uid: string) => {
    setProfileUid(uid);
  }, []);

  const handleOpenLightbox = useCallback((target: LightboxTarget) => {
    setLightboxTarget(target);
  }, []);

  // Manual RefreshLive (from rail button, onboarding CTA, or ⌘R)
  const handleRefreshLive = useCallback(
    async (fromOnboarding = false) => {
      if (refreshing) return;
      setRefreshing(true);
      try {
        const res = await NativeService.refreshLive();
        const freshStatus = await loadStatus();
        setRefreshNonce((n) => n + 1);
        if (freshStatus?.ready && !freshStatus.needsKey) {
          void fetchConversations(convTab, searchQuery, !fromOnboarding);
          const changedCount = res.changed?.length ?? 0;
          if (fromOnboarding) {
            showToast("ok", `已连接本地行云数据 · ${res.elapsedMs}ms`);
          } else if (changedCount > 0) {
            showToast("ok", `实时数据已更新 (${changedCount} 项) · ${res.elapsedMs}ms`);
          } else {
            showToast("info", `已是最新数据 · ${res.elapsedMs}ms`);
          }
        } else if (freshStatus?.needsKey) {
          showToast("warn", "尚未检测到有效密钥缓存，可直接在当前页面一键授权提取");
        } else if (freshStatus) {
          showToast("warn", freshStatus.lastError || "暂未检测到可读的行云数据库");
        }
      } catch (e) {
        const msg = e instanceof Error ? e.message : String(e);
        await loadStatus();
        showToast("err", msg || "刷新实时数据失败");
      } finally {
        setRefreshing(false);
      }
    },
    [refreshing, loadStatus, fetchConversations, convTab, searchQuery, showToast],
  );

  const handleLaunchXingyun = useCallback(async () => {
    setLaunchingClient(true);
    try {
      await NativeService.launchXingyun();
      showToast("info", "正在唤醒三峡行云客户端…");
      setTimeout(() => void loadStatus(), 1200);
    } catch (e) {
      showToast("err", e instanceof Error ? e.message : String(e));
    } finally {
      setLaunchingClient(false);
    }
  }, [loadStatus, showToast]);

  const handleOpenGlimmer = useCallback(() => {
    setMoreMenuOpen(false);
    if (needsOnboarding) {
      setOnboardingGlimmerOpen(true);
    } else {
      setKnowledgeViewMode("glimmer");
      setWorkspace("knowledge");
    }
  }, [needsOnboarding]);

  const handleOpenContainerDir = useCallback(async () => {
    try {
      await NativeService.openWeComContainerDir();
    } catch (e) {
      showToast("err", e instanceof Error ? e.message : String(e));
    }
  }, [showToast]);

  // Always open files with the OS default application (never render an in-app right-side preview panel).
  const handlePreviewFile = useCallback(
    (target: PreviewTarget) => {
      if (target.localPath) {
        void NativeService.openLocalFile(target.localPath).catch((e) => {
          showToast("err", e instanceof Error ? e.message : "调用系统默认程序打开失败");
        });
      } else {
        showToast("warn", "原文件未缓存到本地，无法打开");
      }
    },
    [showToast],
  );

  const handleCopyKeyCmd = useCallback(async (cmd: string) => {
    try {
      await navigator.clipboard.writeText(cmd);
      setCopiedCmd(true);
      setTimeout(() => setCopiedCmd(false), 1800);
    } catch {
      showToast("warn", "剪贴板不可用，请手动选中命令复制");
    }
  }, [showToast]);

  const handleGuideFullDiskAccess = useCallback(async () => {
    try {
      setFdaGuideOpened(true);
      await NativeService.guideFullDiskAccess();
      showToast("info", "已打开系统设置与中文浮窗：进入「完全磁盘访问权限」→ 点左下角「+」→ 将浮窗中的「企微拾光」拖进访达选框即可");
    } catch (e) {
      showToast("err", e instanceof Error ? e.message : "打开系统设置授权引导失败");
    }
  }, [showToast]);

  const handleRevealCurrentApp = useCallback(async () => {
    try {
      await NativeService.revealCurrentApp();
      showToast("info", "已在访达中定位应用，可直接拖入列表或在系统设置中点击「+」选择");
    } catch (e) {
      showToast("err", e instanceof Error ? e.message : "无法在访达中显示当前应用");
    }
  }, [showToast]);

  const handleRelaunchApp = useCallback(async () => {
    try {
      await NativeService.relaunchApp();
    } catch (e) {
      showToast("err", e instanceof Error ? e.message : "重启应用失败");
    }
  }, [showToast]);

  const handleExtractKeysInApp = useCallback(async () => {
    if (extractingKeys) return;
    setExtractingKeys(true);
    setExtractResult(null);
    try {
      const res = await NativeService.extractKeysInApp();
      setExtractResult(res);
      if (res.ok) {
        clearMessageWindowCache();
        const fresh = await loadStatus();
        setRefreshNonce((n) => n + 1);
        if (fresh?.ready && !fresh.needsKey) {
          showToast("ok", res.message || "密钥提取成功，已进入主界面");
        } else {
          showToast("info", res.message || "密钥已提取，正在重新检测连接…");
        }
      } else if (res.canceled) {
        showToast("info", res.message || "已取消管理员身份验证");
      } else if (res.sipBlocked) {
        await loadStatus();
        showToast("warn", "当前 Mac 已开启 SIP 调试保护，请查看下方恢复模式指引");
      } else {
        await loadStatus();
        showToast("warn", res.message || "密钥提取未完成，请检查客户端登录状态");
      }
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setExtractResult({ ok: false, canceled: false, sipBlocked: false, elevatedAttempted: false, matched: 0, total: 0, message: msg });
      showToast("err", msg || "应用内提取密钥失败");
    } finally {
      setExtractingKeys(false);
    }
  }, [extractingKeys, loadStatus, showToast]);

  const prevFdaStateRef = useRef<string | undefined>(undefined);

  // Listen to macOS permission guide state updates and auto-refresh once Full Disk Access transitions to granted.
  useEffect(() => {
    const off = events.permissionsChanged.on((next) => {
      const prev = prevFdaStateRef.current;
      prevFdaStateRef.current = next.fullDiskAccess;
      setMacPerms(next);
      if (next.fullDiskAccess === "granted" && prev !== "granted") {
        void handleRefreshLive(true);
      }
    });
    return () => {
      off();
    };
  }, [handleRefreshLive]);

  // Re-probe macOS permissions whenever the onboarding window regains focus from System Settings.
  useEffect(() => {
    if (!needsOnboarding) return;
    prevFdaStateRef.current = macPerms?.fullDiskAccess;
    const onFocus = () => {
      void loadMacPermissions().then((next) => {
        const prev = prevFdaStateRef.current;
        prevFdaStateRef.current = next?.fullDiskAccess;
        if (next?.fullDiskAccess === "granted" && prev !== "granted") {
          void handleRefreshLive(true);
        }
      });
    };
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [needsOnboarding, macPerms?.fullDiskAccess, loadMacPermissions, handleRefreshLive]);

  // Subscribe to MyGo Go->JS live events (silent 30s background sync + nav:jump + openexport:progress)
  useEffect(() => {
    const offLive = events.liveUpdated.on((payload) => {
      bumpMessageWindowCacheGen();
      setStatus((prev) =>
        prev
          ? {
              ...prev,
              lastRefreshUnix: payload.lastRefreshUnix,
              lastRefreshText: payload.lastRefreshText,
              counts: payload.counts || prev.counts,
            }
          : prev,
      );
      setRefreshNonce((n) => n + 1);
      if (isReady) {
        void fetchConversations(convTab, searchQuery, true);
      }
    });

    const offJump = events.navJump.on((target) => {
      if (!target || !hasId(target.convLid)) return;
      setSearchInput("");
      setSearchQuery("");
      setGlobalDate(EMPTY_DATE_YMD);
      setGlobalSender("");
      void handleJumpToChat(target.convLid, hasId(target.msgLid) ? target.msgLid : "");
    });

    const offOpenExport = events.openexportProgress.on((prog) => {
      if (!prog) return;
      setOpenExportProgress(prog);
      if (prog.stage === "done") {
        showToast("ok", `离线归档已导出 (${prog.messageCount.toLocaleString()} 条消息)`, {
          label: "打开目录",
          onClick: () => {
            if (prog.outputDir) {
              void NativeService.openExportedPath(prog.outputDir, false);
            }
          },
        });
      } else if (prog.stage === "error") {
        showToast("err", prog.error || prog.detail || "离线归档导出失败");
      }
    });

    return () => {
      offLive();
      offJump();
      offOpenExport();
    };
  }, [isReady, convTab, searchQuery, fetchConversations, handleJumpToChat, showToast]);

  // Refresh client status on window focus, and gently poll while on onboarding screen
  useEffect(() => {
    const onFocus = () => {
      void loadStatus();
    };
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [loadStatus]);

  useEffect(() => {
    if (!needsOnboarding) return;
    const timer = setInterval(() => {
      void loadStatus();
    }, 3000);
    return () => clearInterval(timer);
  }, [needsOnboarding, loadStatus]);

  // Global macOS desktop keyboard shortcuts (⌘Y, ⌘R, ⌘1..3, ⌘K, Escape)
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const mod = e.metaKey || e.ctrlKey;

      if (e.key === "Escape") {
        if (isGlimmerActive || openExportModalOpen || aboutModalOpen) {
          return;
        }
        if (lightboxTarget) {
          e.preventDefault();
          setLightboxTarget(null);
        } else if (profileUid !== null) {
          e.preventDefault();
          setProfileUid(null);
        } else if (inspectorOpen) {
          e.preventDefault();
          setInspectorOpen(false);
        }
        return;
      }

      if (!mod || e.altKey) return;
      const lower = e.key.toLowerCase();

      if (lower === "y") {
        e.preventDefault();
        if (needsOnboarding) {
          setOnboardingGlimmerOpen((v) => !v);
        } else if (workspace === "knowledge" && knowledgeViewMode === "glimmer") {
          setKnowledgeViewMode("graph");
        } else {
          setKnowledgeViewMode("glimmer");
          setWorkspace("knowledge");
        }
        return;
      }

      if (isGlimmerActive) return;

      if (lower === "r") {
        e.preventDefault();
        void handleRefreshLive(needsOnboarding);
        return;
      }

      if (!isReady) return;

      if (lower === "k" && workspace === "messages") {
        e.preventDefault();
        searchInputRef.current?.focus();
        searchInputRef.current?.select();
        return;
      }

      if (!e.shiftKey && e.key >= "1" && e.key <= "4") {
        const idx = Number(e.key) - 1;
        const targetWs = WORKSPACE_ORDER[idx];
        if (targetWs) {
          e.preventDefault();
          setWorkspace(targetWs);
        }
      }
    };

    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    isReady,
    needsOnboarding,
    workspace,
    knowledgeViewMode,
    isGlimmerActive,
    openExportModalOpen,
    aboutModalOpen,
    lightboxTarget,
    profileUid,
    inspectorOpen,
    handleRefreshLive,
  ]);

  const counts = status?.counts;
  const clientRunning = Boolean(status?.client.running);
  const clientLoggedIn = Boolean(status?.client.loggedIn);

  const railTooltips = useMemo(() => {
    return {
      messages: counts
        ? `消息 · ${counts.conversations.toLocaleString()} 个会话 · ${counts.messages.toLocaleString()} 条消息 (⌘1)`
        : "消息 (⌘1)",
      contacts: counts
        ? `通讯录 · ${counts.users.toLocaleString()} 位同事 · ${counts.departments.toLocaleString()} 个部门 (⌘2)`
        : "通讯录 (⌘2)",
      favorites: counts ? `收藏 · ${counts.favorites.toLocaleString()} 条收藏 (⌘3)` : "收藏 (⌘3)",
      knowledge: "拾光图谱与多维洞察 (⌘4)",
    };
  }, [counts]);

  const refreshTooltip = useMemo(() => {
    const stateText = clientLoggedIn
      ? "三峡行云运行中（已登录 · 每 30 秒后台静默同步）"
      : clientRunning
        ? "三峡行云运行中（待登录）"
        : "离线直读本地镜像";
    const timePart = status?.lastRefreshText ? ` · 上次刷新 ${status.lastRefreshText}` : "";
    return `立即刷新数据 (⌘R)\n${stateText}${timePart}`;
  }, [clientLoggedIn, clientRunning, status?.lastRefreshText]);

  const handleSelectConv = useCallback((conv: ConvSummary) => {
    jumpSeq.invalidate();
    setActiveConv(conv);
    setJumpTarget(null);
    setKnowledgeReturn(null);
  }, [jumpSeq]);

  const handleSelectSecondaryTab = useCallback((tab: ConvTabKey) => {
    setConvTab((prev) => (prev === tab ? "all" : tab));
  }, []);

  const clearAllFilters = useCallback(() => {
    setConvTab("all");
    setGlobalDate(EMPTY_DATE_YMD);
    setGlobalSender("");
  }, []);

  const hasSidebarFilter = convTab !== "all" || hasDateYmd(globalDate) || globalSender !== "";
  const activeConvTabLabel = useMemo(() => {
    if (convTab === "all") return "";
    return [...PRIMARY_CONV_TABS, ...STATUS_CONV_TABS].find((t) => t.key === convTab)?.label || "";
  }, [convTab]);

  useEffect(() => {
    if (!showGlobalFilters) return;
    const onPointerDown = (e: MouseEvent) => {
      if (leftFilterPopoverRef.current && !leftFilterPopoverRef.current.contains(e.target as Node)) {
        setShowGlobalFilters(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setShowGlobalFilters(false);
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [showGlobalFilters]);

  useEffect(() => {
    if (!moreMenuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (moreMenuRef.current && !moreMenuRef.current.contains(e.target as Node)) {
        setMoreMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setMoreMenuOpen(false);
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [moreMenuOpen]);

  return (
    <div className="h-screen w-screen flex overflow-hidden bg-white text-[#1F2329] select-none">
      {/* Initial connecting splash before first GetAppStatus resolves */}
      {loading && !status ? (
        <div className="h-full w-full flex flex-col bg-white">
          <div className="h-[52px] shrink-0 px-4 flex items-center drag-region">
            <TrafficLights />
          </div>
          <div className="flex-1 flex flex-col items-center justify-center gap-3 pb-12">
            <img src="/icon.png" alt="企微拾光" className="w-[64px] h-[64px] select-none pointer-events-none" />
            <div className="inline-flex items-center gap-2 text-[12.5px] text-[#7F8794]">
              <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5]" />
              <span>正在连接本地三峡行云…</span>
            </div>
          </div>
        </div>
      ) : needsOnboarding ? (
        <OnboardingStage
          status={status}
          macPerms={macPerms}
          refreshing={refreshing}
          launchingClient={launchingClient}
          extractingKeys={extractingKeys}
          extractResult={extractResult}
          fdaGuideOpened={fdaGuideOpened}
          copiedCmd={copiedCmd}
          onRefresh={() => void handleRefreshLive(true)}
          onLaunchClient={() => void handleLaunchXingyun()}
          onCopyCmd={(cmd) => void handleCopyKeyCmd(cmd)}
          onGuideFullDiskAccess={() => void handleGuideFullDiskAccess()}
          onRevealCurrentApp={() => void handleRevealCurrentApp()}
          onRelaunchApp={() => void handleRelaunchApp()}
          onExtractKeysInApp={() => void handleExtractKeysInApp()}
          onOpenContainerDir={() => void handleOpenContainerDir()}
          onOpenGlimmer={() => void handleOpenGlimmer()}
          onOpenAbout={() => setAboutModalOpen(true)}
        />
      ) : (
        <>
          {/* 1. Left Primary Navigation Rail (60px, #E9EEF5, macOS frameless traffic lights) */}
          <nav
            aria-label="主工作区导航"
            className="relative z-30 w-[60px] shrink-0 bg-[#E9EEF5] border-r border-[#DCE3EC] flex flex-col items-center pb-2.5 drag-region"
          >
            <div className="pt-[10px] pb-[6px] w-full shrink-0 flex items-center justify-center">
              <TrafficLights />
            </div>

            {status?.selfUser && (
              <div className="mt-3 mb-4 no-drag">
                <Avatar
                  name={status.selfUser.name}
                  avatarUrl={status.selfUser.avatarUrl}
                  size={36}
                  className="rounded-[5px] ring-1 ring-black/[0.08] shadow-2xs"
                  onClick={() => setProfileUid(status.selfUser!.uid)}
                />
              </div>
            )}

            {/* 3 Core Native Workspaces */}
            <div className="w-full px-1.5 flex flex-col items-center gap-1.5 no-drag">
              <RailButton
                active={workspace === "messages"}
                label="消息"
                title={railTooltips.messages}
                icon={<WeComMsgIcon />}
                onClick={() => setWorkspace("messages")}
              />
              <RailButton
                active={workspace === "contacts"}
                label="通讯录"
                title={railTooltips.contacts}
                icon={<WeComContactsIcon />}
                onClick={() => setWorkspace("contacts")}
              />
              <RailButton
                active={workspace === "favorites"}
                label="收藏"
                title={railTooltips.favorites}
                icon={<WeComFavoritesIcon />}
                onClick={() => setWorkspace("favorites")}
              />
            </div>

            {/* Subtle Divider + Unified Glimmer (拾光) Entry */}
            <div className="w-7 h-px bg-[#D5DEE9] my-2.5 shrink-0 no-drag" />

            <div className="relative w-full px-1.5 flex flex-col items-center gap-1.5 no-drag">
              <RailButton
                active={workspace === "knowledge"}
                label="拾光"
                title={railTooltips.knowledge}
                icon={<WeComInsightsIcon />}
                onClick={() => setWorkspace("knowledge")}
              />
            </div>

            <div className="flex-1" />

            {/* Bottom Collapsed Data Menu: Refresh + Open HTML Export + Data Directory */}
            <div ref={moreMenuRef} className="relative w-full px-1.5 flex flex-col items-center no-drag">
              <button
                type="button"
                onClick={() => setMoreMenuOpen((v) => !v)}
                aria-expanded={moreMenuOpen}
                aria-label="数据与更多选项"
                title={refreshTooltip}
                className={`relative w-full py-1.5 rounded-[8px] flex flex-col items-center justify-center gap-0.5 transition-all duration-150 cursor-pointer ${
                  moreMenuOpen || isExportingOpen
                    ? "bg-[#DCE4F0] text-[#2181F6] shadow-[0_1px_4px_rgba(15,23,42,0.08)]"
                    : "text-[#7B889B] hover:bg-[#DCE4F0]/85 hover:text-[#2181F6] hover:shadow-[0_1px_4px_rgba(15,23,42,0.08)]"
                }`}
              >
                <div className="relative">
                  {isExportingOpen || refreshing ? (
                    <Loader2 className="w-[17px] h-[17px] animate-spin" strokeWidth={1.9} />
                  ) : (
                    <Menu className="w-[17px] h-[17px]" strokeWidth={1.9} />
                  )}
                  {!isExportingOpen && !refreshing && (
                    <span className="absolute -top-0.5 -right-1 flex h-[6.5px] w-[6.5px]">
                      <span
                        className={`relative inline-flex rounded-full h-[6.5px] w-[6.5px] ring-[1.5px] ${
                          moreMenuOpen ? "ring-[#DCE9FB]" : "ring-[#E9EEF5]"
                        } ${
                          clientRunning && clientLoggedIn
                            ? "bg-emerald-500"
                            : clientRunning
                              ? "bg-amber-400"
                              : "bg-[#98A4B3]"
                        }`}
                      />
                    </span>
                  )}
                </div>
                <span className="text-[10px] leading-tight font-medium tabular-nums">
                  {isExportingOpen ? `${openExportPercent}%` : "更多"}
                </span>
              </button>

              <AnimatePresence>
                {moreMenuOpen && (
                  <motion.div
                    initial={{ opacity: 0, x: -6, scale: 0.97 }}
                    animate={{ opacity: 1, x: 0, scale: 1 }}
                    exit={{ opacity: 0, x: -4, scale: 0.97 }}
                    transition={{ duration: 0.14, ease: "easeOut" }}
                    className="absolute left-full bottom-0 ml-2 z-50 w-[216px] rounded-[11px] bg-white border border-[#E3E6EC] shadow-[0_14px_36px_rgba(15,23,42,0.14)] p-1.5 text-left select-none"
                  >
                    <div className="px-2.5 py-1.5 mb-1 border-b border-[#F0F2F6] flex items-center justify-between gap-2">
                      <span className="inline-flex items-center gap-1.5 text-[11px] font-medium text-[#5C6470] truncate">
                        <span
                          className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                            clientRunning && clientLoggedIn
                              ? "bg-emerald-500"
                              : clientRunning
                                ? "bg-amber-400"
                                : "bg-[#98A4B3]"
                          }`}
                        />
                        <span className="truncate">
                          {clientRunning && clientLoggedIn ? "实时直读 · 已连接" : "实时直读"}
                        </span>
                      </span>
                      {status?.lastRefreshText && (
                        <span className="text-[10px] text-[#98A1AE] tabular-nums shrink-0">
                          {status.lastRefreshText.slice(11, 16) || status.lastRefreshText}
                        </span>
                      )}
                    </div>

                    <button
                      type="button"
                      onClick={() => {
                        setMoreMenuOpen(false);
                        void handleRefreshLive(false);
                      }}
                      title={refreshTooltip}
                      className="w-full px-2.5 py-2 rounded-[7px] flex items-center justify-between gap-2 text-[12.5px] text-[#1F2329] hover:bg-[#F3F6FA] transition cursor-pointer"
                    >
                      <span className="inline-flex items-center gap-2.5 min-w-0">
                        <RefreshCw
                          className={`w-[15px] h-[15px] text-[#5C6470] shrink-0 ${refreshing ? "animate-spin text-[#2683F5]" : ""}`}
                          strokeWidth={1.85}
                        />
                        <span className="truncate">{refreshing ? "正在刷新…" : "立即刷新数据"}</span>
                      </span>
                      <span className="text-[10.5px] text-[#98A1AE] shrink-0">⌘R</span>
                    </button>

                    <button
                      type="button"
                      onClick={() => {
                        setMoreMenuOpen(false);
                        setOpenExportModalOpen(true);
                      }}
                      title="导出离线网页查看器与备份数据文件"
                      className="w-full px-2.5 py-2 rounded-[7px] flex items-center justify-between gap-2 text-[12.5px] text-[#1F2329] hover:bg-[#F3F6FA] transition cursor-pointer"
                    >
                      <span className="inline-flex items-center gap-2.5 min-w-0">
                        {isExportingOpen ? (
                          <Loader2 className="w-[15px] h-[15px] animate-spin text-[#2683F5] shrink-0" strokeWidth={1.9} />
                        ) : (
                          <FileOutput className="w-[15px] h-[15px] text-[#5C6470] shrink-0" strokeWidth={1.85} />
                        )}
                        <span className="truncate">离线归档与数据导出</span>
                      </span>
                      {isExportingOpen && (
                        <span className="px-1.5 py-0.5 rounded bg-[#EBF3FE] text-[#2683F5] text-[10px] font-medium tabular-nums shrink-0">
                          {openExportPercent}%
                        </span>
                      )}
                    </button>

                    <button
                      type="button"
                      onClick={() => {
                        setMoreMenuOpen(false);
                        void handleOpenContainerDir();
                      }}
                      title="在文件管理器中打开三峡行云只读数据目录"
                      className="w-full px-2.5 py-2 rounded-[7px] flex items-center justify-between gap-2 text-[12.5px] text-[#1F2329] hover:bg-[#F3F6FA] transition cursor-pointer"
                    >
                      <span className="inline-flex items-center gap-2.5 min-w-0">
                        <FolderOpen className="w-[15px] h-[15px] text-[#5C6470] shrink-0" strokeWidth={1.85} />
                        <span className="truncate">打开数据目录</span>
                      </span>
                    </button>

                    {macPerms?.supported && macPerms.fullDiskAccess !== "granted" && (
                      <button
                        type="button"
                        onClick={() => {
                          setMoreMenuOpen(false);
                          void handleGuideFullDiskAccess();
                        }}
                        title="打开系统设置并弹出拖拽引导浮窗授予完全磁盘访问权限"
                        className="w-full px-2.5 py-2 rounded-[7px] flex items-center justify-between gap-2 text-[12.5px] text-[#1F2329] hover:bg-[#F3F6FA] transition cursor-pointer"
                      >
                        <span className="inline-flex items-center gap-2.5 min-w-0">
                          <ShieldCheck className="w-[15px] h-[15px] text-[#2683F5] shrink-0" strokeWidth={1.85} />
                          <span className="truncate">完全磁盘访问授权</span>
                        </span>
                        <span className="px-1.5 py-0.5 rounded bg-amber-50 text-amber-700 text-[10px] font-medium shrink-0">
                          待授权
                        </span>
                      </button>
                    )}

                    <div className="my-1 border-t border-[#F0F2F6]" />

                    <button
                      type="button"
                      onClick={() => {
                        setMoreMenuOpen(false);
                        setAboutModalOpen(true);
                      }}
                      className="w-full px-2.5 py-2 rounded-[7px] flex items-center justify-between gap-2 text-[12.5px] text-[#1F2329] hover:bg-[#F3F6FA] transition cursor-pointer"
                    >
                      <span className="inline-flex items-center gap-2.5 min-w-0">
                        <Info className="w-[15px] h-[15px] text-[#5C6470] shrink-0" strokeWidth={1.85} />
                        <span className="truncate">关于 {APP_REPO_NAME}</span>
                      </span>
                      <span className="text-[10.5px] text-[#98A1AE] shrink-0">{APP_AUTHOR}</span>
                    </button>

                    <div className="px-2.5 pt-1 pb-0.5 text-[10px] text-[#98A1AE] truncate select-text">
                      {APP_AUTHOR} · {APP_AUTHOR_EMAIL}
                    </div>
                  </motion.div>
                )}
              </AnimatePresence>
            </div>
          </nav>

          {/* 2. Main Desktop Workspace Area */}
          <div className="flex-1 min-w-0 h-full flex overflow-hidden">
            {workspace === "messages" ? (
              <div className="flex-1 min-w-0 h-full flex overflow-hidden">
                {/* Middle Conversation Sidebar (278px, native macOS list) */}
                <aside className="w-[278px] shrink-0 h-full border-r border-[#E6EAF0] bg-white flex flex-col">
                  {/* Top 52px Drag-Region Search Bar (aligned with ChatStage 52px header) */}
                  <div className="h-[52px] shrink-0 px-2.5 border-b border-[#E6EAF0] bg-white flex items-center gap-1.5 drag-region">
                    <div className="relative flex-1 flex items-center no-drag">
                      <Search className="w-3.5 h-3.5 text-[#98A1AE] absolute left-2.5 pointer-events-none" />
                      <input
                        ref={searchInputRef}
                        type="text"
                        value={searchInput}
                        onChange={(e) => setSearchInput(e.target.value)}
                        placeholder="搜索消息或会话"
                        className="w-full h-[30px] pl-7 pr-6 rounded-[6px] bg-[#F2F4F7] text-[12px] text-[#1F2329] placeholder:text-[#98A1AE] outline-none focus:bg-white focus:ring-1 focus:ring-[#2683F5]/55 transition"
                      />
                      {searchInput && (
                        <button
                          type="button"
                          onClick={() => setSearchInput("")}
                          aria-label="清空搜索"
                          className="absolute right-1.5 text-[#98A1AE] hover:text-[#5B6777] p-0.5 cursor-pointer"
                        >
                          <X className="w-3 h-3" />
                        </button>
                      )}
                    </div>
                    <div ref={leftFilterPopoverRef} className="relative shrink-0 no-drag">
                      <button
                        type="button"
                        onClick={() => setShowGlobalFilters((v) => !v)}
                        title="筛选会话分类、状态、日期与发送人"
                        aria-label="筛选会话与消息"
                        className={`relative h-[30px] w-[30px] rounded-[6px] flex items-center justify-center transition cursor-pointer ${
                          showGlobalFilters || hasSidebarFilter
                            ? "bg-[#EBF3FE] text-[#2683F5]"
                            : "bg-[#F2F4F7] text-[#646A73] hover:bg-[#E7EAF0] hover:text-[#1F2329]"
                        }`}
                      >
                        <SlidersHorizontal className="w-3.5 h-3.5" />
                        {hasSidebarFilter && (
                          <span className="absolute top-1 right-1 w-1.5 h-1.5 rounded-full bg-[#2683F5]" />
                        )}
                      </button>

                      {showGlobalFilters && (
                        <div className="absolute right-0 top-full mt-1.5 z-40 w-[258px] rounded-[12px] bg-white border border-[#E3E6EC] shadow-[0_14px_36px_rgba(15,23,42,0.14)] p-3 text-left select-none space-y-3">
                          <div className="flex items-center justify-between">
                            <span className="text-[12px] font-semibold text-[#1F2329]">筛选会话与消息</span>
                            {hasSidebarFilter && (
                              <button
                                type="button"
                                onClick={clearAllFilters}
                                className="text-[11px] text-[#2683F5] hover:underline cursor-pointer"
                              >
                                重置
                              </button>
                            )}
                          </div>

                          {/* Primary Category Tabs */}
                          <div>
                            <div className="text-[11px] text-[#8F959E] mb-1.5">会话分类</div>
                            <div className="flex flex-wrap gap-1.5">
                              {PRIMARY_CONV_TABS.map((t) => {
                                const active = convTab === t.key;
                                const cnt = convCounts[t.countKey] ?? 0;
                                return (
                                  <button
                                    key={t.key}
                                    type="button"
                                    onClick={() => setConvTab(t.key)}
                                    className={`h-[24px] px-2.5 rounded-[6px] text-[11.5px] inline-flex items-center gap-1 transition cursor-pointer tabular-nums ${
                                      active
                                        ? "bg-[#2683F5] text-white font-medium"
                                        : "bg-[#F3F5F8] text-[#4E5969] hover:bg-[#E8EDF4] hover:text-[#1F2329]"
                                    }`}
                                  >
                                    <span>{t.label}</span>
                                    {cnt > 0 && (
                                      <span className={`text-[10.5px] ${active ? "text-white/80" : "text-[#959DA8]"}`}>
                                        {cnt}
                                      </span>
                                    )}
                                  </button>
                                );
                              })}
                            </div>
                          </div>

                          {/* Status Filter Chips */}
                          <div className="pt-2.5 border-t border-[#F0F2F5]">
                            <div className="text-[11px] text-[#8F959E] mb-1.5">状态视图</div>
                            <div className="flex flex-wrap gap-1.5">
                              {STATUS_CONV_TABS.map((t) => {
                                const active = convTab === t.key;
                                const cnt = convCounts[t.countKey] ?? 0;
                                return (
                                  <button
                                    key={t.key}
                                    type="button"
                                    onClick={() => handleSelectSecondaryTab(t.key)}
                                    className={`h-[24px] px-2.5 rounded-[6px] text-[11.5px] inline-flex items-center gap-1 transition cursor-pointer tabular-nums ${
                                      active
                                        ? "bg-[#2683F5] text-white font-medium"
                                        : "bg-[#F3F5F8] text-[#4E5969] hover:bg-[#E8EDF4] hover:text-[#1F2329]"
                                    }`}
                                  >
                                    {t.key === "pinned" && <Pin className="w-3 h-3 shrink-0" />}
                                    {t.key === "muted" && <BellOff className="w-3 h-3 shrink-0" />}
                                    {t.key === "archived" && <Archive className="w-3 h-3 shrink-0" />}
                                    <span>{t.label}</span>
                                    {cnt > 0 && (
                                      <span className={`text-[10.5px] ${active ? "text-white/80" : "text-[#959DA8]"}`}>
                                        {cnt}
                                      </span>
                                    )}
                                  </button>
                                );
                              })}
                            </div>
                          </div>

                          {/* Global Date + Sender Filters */}
                          <div className="pt-2.5 border-t border-[#F0F2F5]">
                            <div className="text-[11px] text-[#8F959E] mb-1.5">按时间 / 发送人检索全库</div>
                            <div className="flex items-center gap-1.5 flex-wrap">
                              <DateYmdPicker
                                years={globalFilterMeta.years}
                                value={globalDate}
                                onChange={setGlobalDate}
                                align="left"
                                compact
                              />
                              {globalFilterMeta.senders.length > 0 && (
                                <SenderPicker
                                  senders={globalFilterMeta.senders}
                                  value={globalSender}
                                  onChange={setGlobalSender}
                                  align="right"
                                  compact
                                />
                              )}
                            </div>
                          </div>
                        </div>
                      )}
                    </div>
                  </div>

                  {/* Conversation List OR Global Search Results */}
                  <div className="flex-1 min-h-0 flex flex-col bg-white">
                    {/* Lightweight Active Filter Chips (only rendered when a filter is active) */}
                    {hasSidebarFilter && (
                      <div className="shrink-0 px-2.5 py-1.5 border-b border-[#F0F2F5] bg-[#FAFBFD] flex items-center gap-1.5 flex-wrap">
                        {activeConvTabLabel && (
                          <span className="inline-flex items-center gap-1 h-[21px] pl-2 pr-1 rounded-full bg-[#EBF3FE] text-[#1A6FD8] text-[11px] font-medium">
                            <span>{activeConvTabLabel}</span>
                            <button
                              type="button"
                              onClick={() => setConvTab("all")}
                              aria-label="清除分类筛选"
                              className="p-0.5 rounded-full hover:bg-[#D5E6FD] cursor-pointer"
                            >
                              <X className="w-2.5 h-2.5" />
                            </button>
                          </span>
                        )}
                        {hasDateYmd(globalDate) && (
                          <span className="inline-flex items-center gap-1 h-[21px] pl-2 pr-1 rounded-full bg-[#EBF3FE] text-[#1A6FD8] text-[11px] font-medium tabular-nums">
                            <span>{formatDateYmdLabel(globalDate)}</span>
                            <button
                              type="button"
                              onClick={() => setGlobalDate(EMPTY_DATE_YMD)}
                              aria-label="清除日期筛选"
                              className="p-0.5 rounded-full hover:bg-[#D5E6FD] cursor-pointer"
                            >
                              <X className="w-2.5 h-2.5" />
                            </button>
                          </span>
                        )}
                        {globalSender && (
                          <span className="inline-flex items-center gap-1 h-[21px] pl-2 pr-1 rounded-full bg-[#EBF3FE] text-[#1A6FD8] text-[11px] font-medium max-w-[120px]">
                            <span className="truncate">{globalSender}</span>
                            <button
                              type="button"
                              onClick={() => setGlobalSender("")}
                              aria-label="清除发送人筛选"
                              className="p-0.5 rounded-full hover:bg-[#D5E6FD] cursor-pointer shrink-0"
                            >
                              <X className="w-2.5 h-2.5" />
                            </button>
                          </span>
                        )}
                        <button
                          type="button"
                          onClick={clearAllFilters}
                          className="ml-auto text-[11px] text-[#8F959E] hover:text-[#2683F5] cursor-pointer shrink-0"
                        >
                          重置
                        </button>
                      </div>
                    )}
                    {isSearchActive ? (
                      <div className="flex-1 overflow-y-auto thin-scroll py-1.5">
                        {searchQuery !== "" && !hasDateYmd(globalDate) && globalSender === "" && conversations.length > 0 && (
                          <div className="mb-2">
                            <div className="px-3 py-1 text-[11px] font-medium text-[#8F959E] flex items-center justify-between">
                              <span>匹配会话</span>
                              <span className="tabular-nums">{conversations.length}</span>
                            </div>
                            {conversations.slice(0, 30).map((c, idx, arr) => {
                              const nextConv = arr[idx + 1];
                              return (
                                <ConversationRow
                                  key={c.lid}
                                  conv={c}
                                  active={activeConv?.lid === c.lid}
                                  isLastPinned={c.isSticky && Boolean(nextConv && !nextConv.isSticky)}
                                  nextActive={Boolean(nextConv && activeConv?.lid === nextConv.lid)}
                                  isLast={idx === arr.length - 1}
                                  onClick={() => handleSelectConv(c)}
                                />
                              );
                            })}
                          </div>
                        )}

                        <div className="px-3 py-1 text-[11px] font-medium text-[#8F959E] flex items-center justify-between">
                          <span>聊天记录</span>
                          <span className="tabular-nums">
                            {searchingHits ? "检索中…" : `${searchHits.length}`}
                          </span>
                        </div>

                        {searchingHits && searchHits.length === 0 ? (
                          <div className="py-10 flex items-center justify-center gap-1.5 text-[12px] text-[#98A1AE]">
                            <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5]" />
                            <span>正在全库检索…</span>
                          </div>
                        ) : searchHits.length === 0 ? (
                          <div className="py-10 px-4 text-center text-[12px] text-[#98A1AE]">
                            没有匹配的聊天记录
                          </div>
                        ) : (
                          searchHits.map((hit, idx) => (
                            <button
                              key={`${hit.convLid}-${hit.msgLid}-${idx}`}
                              type="button"
                              onClick={() => handleJumpToMessage(hit.convLid, hit.msgLid)}
                              className="w-[calc(100%-12px)] mx-1.5 my-0.5 px-2.5 py-2 rounded-[7px] hover:bg-[#F3F5F8] text-left transition cursor-pointer"
                            >
                              <div className="flex items-baseline justify-between gap-2">
                                <span className="text-[12.5px] font-medium text-[#1F2329] truncate">
                                  {hit.title}
                                </span>
                                <span className="text-[10.5px] text-[#98A1AE] shrink-0 tabular-nums">
                                  {hit.timeText}
                                </span>
                              </div>
                              <div className="text-[11.5px] text-[#646A73] truncate mt-0.5">
                                {hit.sender ? `${hit.sender}: ` : ""}
                                {replaceWecomEmojisPlain(hit.text)}
                              </div>
                            </button>
                          ))
                        )}
                      </div>
                    ) : loadingConvs && conversations.length === 0 ? (
                      <div className="flex-1 flex items-center justify-center gap-1.5 text-[12px] text-[#98A1AE]">
                        <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5]" />
                        <span>正在加载会话…</span>
                      </div>
                    ) : conversations.length === 0 ? (
                      <div className="flex-1 flex items-center justify-center text-[12px] text-[#98A1AE] px-4 text-center">
                        暂无该分类下的会话
                      </div>
                    ) : (
                      <Virtuoso
                        className="flex-1 thin-scroll"
                        data={conversations}
                        computeItemKey={(_, item) => item.lid}
                        endReached={() => void loadMoreConversations()}
                        overscan={200}
                        components={CONV_LIST_COMPONENTS}
                        itemContent={(idx, conv) => {
                          const nextConv = conversations[idx + 1];
                          return (
                            <ConversationRow
                              conv={conv}
                              active={activeConv?.lid === conv.lid}
                              isLastPinned={conv.isSticky && Boolean(nextConv && !nextConv.isSticky)}
                              nextActive={Boolean(nextConv && activeConv?.lid === nextConv.lid)}
                              isLast={idx === conversations.length - 1}
                              onClick={() => handleSelectConv(conv)}
                            />
                          );
                        }}
                      />
                    )}
                  </div>
                </aside>

                {/* Right Chat Area: ChatStage + Optional 320px GroupInspector */}
                <div className="flex-1 min-w-0 h-full flex overflow-hidden">
                  <div className="flex-1 min-w-0 h-full">
                    <ChatStage
                      conv={activeConv}
                      jumpTarget={jumpTarget}
                      returnBanner={chatReturnBanner}
                      refreshNonce={refreshNonce}
                      inspectorOpen={inspectorOpen}
                      showMembersRail={Boolean(activeConv && activeConv.category === "group" && !inspectorOpen)}
                      onToggleInspector={handleToggleInspector}
                      onSelectUser={handleSelectUser}
                      onJumpToMessage={handleJumpToMessage}
                      onPreviewFile={handlePreviewFile}
                      onOpenLightbox={handleOpenLightbox}
                    />
                  </div>

                  {inspectorOpen && activeConv && (
                    <aside className="w-[320px] shrink-0 h-full border-l border-[#E6EAF0] bg-white overflow-hidden">
                      <GroupInspector
                        convLid={activeConv.lid}
                        onClose={() => setInspectorOpen(false)}
                        onSelectUser={(uid: string) => setProfileUid(uid)}
                        onJumpToMessage={handleJumpToMessage}
                        onPreviewFile={handlePreviewFile}
                        onOpenLightbox={(target: LightboxTarget) => setLightboxTarget(target)}
                      />
                    </aside>
                  )}
                </div>
              </div>
            ) : (
              /* Secondary Workspaces (Contacts / Favorites) */
              workspace !== "knowledge" ? (
                <div className="flex-1 min-w-0 h-full">
                  <motion.div
                    key={workspace}
                    initial={{ opacity: 0 }}
                    animate={{ opacity: 1 }}
                    transition={{ duration: 0.14 }}
                    className="h-full w-full overflow-hidden"
                  >
                    {workspace === "contacts" && (
                      <ContactsView
                        onJumpToChat={(convLid: string, msgLid?: string) => void handleJumpToChat(convLid, msgLid)}
                        onSelectUser={(uid: string) => setProfileUid(uid)}
                      />
                    )}
                    {workspace === "favorites" && (
                      <FavoritesView
                        onPreviewFile={handlePreviewFile}
                        onOpenLightbox={(target: LightboxTarget) => setLightboxTarget(target)}
                        onJumpToMessage={handleJumpToMessage}
                        onSelectUser={(uid: string) => setProfileUid(uid)}
                      />
                    )}
                  </motion.div>
                </div>
              ) : null
            )}

            {/* Persistent Knowledge Workspace (preserves search query, results & scroll position across chat jumps) */}
            {knowledgeMounted && (
              <div
                className={
                  workspace === "knowledge"
                    ? "flex-1 min-w-0 h-full overflow-hidden"
                    : "hidden"
                }
              >
                <Suspense fallback={<PreviewPanelFallback />}>
                  <KnowledgeView
                    active={workspace === "knowledge" && knowledgeViewMode === "graph"}
                    fallbackYears={globalFilterMeta.years}
                    onJumpToMessage={(convLid, msgLid) => {
                      setKnowledgeReturn({ origin: "graph", convLid, msgLid });
                      void handleJumpToChat(convLid, msgLid);
                    }}
                    onPreviewFile={handlePreviewFile}
                    onOpenLightbox={(target: LightboxTarget) => setLightboxTarget(target)}
                    onSelectUser={(uid: string) => setProfileUid(uid)}
                    onOpenGlimmer={() => void handleOpenGlimmer()}
                  />
                </Suspense>
              </div>
            )}
          </div>
        </>
      )}

      {/* Global About & Author Info Modal */}
      <AboutModal open={aboutModalOpen} onClose={() => setAboutModalOpen(false)} />

      {/* Global Open Data & Offline HTML Viewer Export Modal */}
      <OpenExportModal
        open={openExportModalOpen}
        progress={openExportProgress}
        onClose={() => setOpenExportModalOpen(false)}
        onNotify={showToast}
      />

      {/* Global Colleague Profile Modal */}
      <UserProfileModal
        uid={profileUid}
        onClose={() => setProfileUid(null)}
        onJumpToChat={(convLid: string, msgLid?: string) => {
          if (workspace === "knowledge") {
            setKnowledgeReturn({ origin: knowledgeViewMode, convLid, msgLid });
          }
          void handleJumpToChat(convLid, msgLid);
        }}
      />

      {/* Global Fullscreen Media Lightbox */}
      <MediaLightbox target={lightboxTarget} onClose={() => setLightboxTarget(null)} />

      {/* In-Window Glimmer (拾光印记) View (kept mounted & remembered inside the 拾光 workspace across chat jumps) */}
      {glimmerMounted && (
        <div className={isGlimmerActive ? "fixed inset-0 z-[55] bg-[#faf6ef]" : "hidden"}>
          <Suspense
            fallback={
              <div className="h-full w-full bg-[#faf6ef] flex items-center justify-center gap-2 text-[12.5px] text-[#7a6f63]">
                <Loader2 className="w-4 h-4 animate-spin text-[#d97757]" />
                <span>正在加载拾光…</span>
              </div>
            }
          >
            <GlimmerView
              active={isGlimmerActive}
              backLabel={needsOnboarding ? "返回引导页" : "返回拾光图谱"}
              onBack={() => {
                setOnboardingGlimmerOpen(false);
                setKnowledgeViewMode("graph");
              }}
              onJumpToChat={(convLid, msgLid) => {
                setOnboardingGlimmerOpen(false);
                if (!needsOnboarding) {
                  setKnowledgeReturn({ origin: "glimmer", convLid, msgLid });
                }
                void handleJumpToChat(convLid, msgLid);
              }}
              onOpenKnowledge={() => {
                setOnboardingGlimmerOpen(false);
                setKnowledgeViewMode("graph");
                setWorkspace("knowledge");
              }}
              onOpenLightbox={handleOpenLightbox}
              onSelectUser={handleSelectUser}
            />
          </Suspense>
        </div>
      )}

      {/* Top-Right Floating Status Toast (strictly fixed top-3 right-3 z-[60]) */}
      <AnimatePresence>
        {toast && (
          <motion.div
            key={toast.id}
            initial={{ opacity: 0, x: 20, scale: 0.96 }}
            animate={{ opacity: 1, x: 0, scale: 1 }}
            exit={{ opacity: 0, x: 16, scale: 0.97 }}
            transition={{ type: "spring", stiffness: 400, damping: 32 }}
            className={`fixed top-3 right-3 z-[60] max-w-sm px-3.5 py-2 rounded-full shadow-[0_10px_28px_rgba(15,23,42,0.13)] border text-[12px] flex items-center gap-2 backdrop-blur-md ${
              toast.tone === "err"
                ? "bg-white/92 border-red-200 text-red-600"
                : toast.tone === "warn"
                  ? "bg-white/92 border-amber-200 text-[#1F2329]"
                  : toast.tone === "ok"
                    ? "bg-[#1F2329]/92 border-white/10 text-white"
                    : "bg-white/92 border-[#E3E7EE] text-[#1F2329]"
            }`}
          >
            {(toast.tone === "err" || toast.tone === "warn") && (
              <AlertCircle
                className={`w-3.5 h-3.5 shrink-0 ${toast.tone === "warn" ? "text-amber-500" : "text-red-500"}`}
              />
            )}
            {toast.tone === "ok" && <Check className="w-3.5 h-3.5 text-emerald-400 shrink-0" />}
            <span className="leading-snug truncate">{toast.text}</span>
            {toast.actionLabel && toast.onAction && (
              <button
                type="button"
                onClick={() => {
                  const fn = toast.onAction;
                  setToast(null);
                  fn?.();
                }}
                className="px-2 py-0.5 rounded-full bg-[#2683F5] hover:bg-[#1A73E8] text-white text-[11px] font-medium shrink-0 transition cursor-pointer"
              >
                {toast.actionLabel}
              </button>
            )}
            <button
              type="button"
              onClick={() => setToast(null)}
              aria-label="关闭提示"
              className="opacity-55 hover:opacity-100 cursor-pointer shrink-0"
            >
              <X className="w-3 h-3" />
            </button>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  );
}

