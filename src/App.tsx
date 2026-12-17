import { lazy, memo, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  Archive,
  BarChart3,
  BellOff,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Copy,
  ExternalLink,
  FolderOpen,
  HardDrive,
  HardDriveDownload,
  Info,
  KeyRound,
  Loader2,
  Menu,
  Pin,
  QrCode,
  RefreshCw,
  RotateCw,
  Search,
  ShieldAlert,
  ShieldCheck,
  SlidersHorizontal,
  Terminal,
  X,
} from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { Panel, PanelGroup, PanelResizeHandle } from "react-resizable-panels";
import { Virtuoso } from "react-virtuoso";

import {
  events,
  NativeService,
  type AppStatus,
  type ConvSummary,
  type ConvTabCounts,
  type ExportProgress,
  type FilterMeta,
  type KeyExtractActionResult,
  type MacPermissionsStatus,
  type SearchHit,
} from "./mygo";
import type { LightboxTarget, PreviewTarget } from "./lib/previewTypes";
import { formatConvTime, hasId, isOfficeDocument } from "./lib/format";
import { useDataSourceActions } from "./lib/useDataSourceActions";
import {
  bumpMessageWindowCacheGen,
  clearMessageWindowCache,
  prefetchMessageWindow,
  warmTopConversations,
} from "./lib/windowCache";
import { replaceWecomEmojisPlain } from "./lib/wecomEmoji";
import { Avatar } from "./components/Avatar";
import { ChatStage } from "./components/ChatStage";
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
import { TrafficLights } from "./components/TrafficLights";
import {
  AboutModal,
  APP_AUTHOR,
  APP_AUTHOR_EMAIL,
  APP_DISCLAIMER_ZH,
  APP_REPO_DISPLAY,
  APP_REPO_NAME,
  APP_REPO_URL,
} from "./components/AboutModal";
import { OfflineBundleModal } from "./components/OfflineBundleModal";
import { UserProfileModal } from "./components/UserProfileModal";

const DocumentPreviewPanel = lazy(() =>
  import("./components/DocumentPreviewPanel").then((m) => ({ default: m.DocumentPreviewPanel })),
);
const GlimmerView = lazy(() =>
  import("./glimmer/GlimmerView").then((m) => ({ default: m.GlimmerView })),
);

type WorkspaceKey = "messages" | "contacts" | "favorites";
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

const WORKSPACE_ORDER: WorkspaceKey[] = ["messages", "contacts", "favorites"];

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

function formatConvPreview(conv: ConvSummary): string {
  const raw = replaceWecomEmojisPlain(conv.lastPreview || "").trim();
  if (!raw) return "";
  if (conv.category === "group" && conv.lastSenderName) {
    const sender = conv.lastSenderName.trim();
    if (sender && !raw.startsWith(sender)) {
      return `${sender}: ${raw}`;
    }
  }
  return raw;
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
  const [previewTarget, setPreviewTarget] = useState<PreviewTarget | null>(null);
  const [lightboxTarget, setLightboxTarget] = useState<LightboxTarget | null>(null);
  const [offlineModalOpen, setOfflineModalOpen] = useState(false);
  const [aboutModalOpen, setAboutModalOpen] = useState(false);
  const [moreMenuOpen, setMoreMenuOpen] = useState(false);
  const [showGlimmer, setShowGlimmer] = useState(false);
  const [exportProgress, setExportProgress] = useState<ExportProgress | null>(null);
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
  const convSeqRef = useRef(0);
  const searchSeqRef = useRef(0);
  const statusSeqRef = useRef(0);
  const jumpSeqRef = useRef(0);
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
    const seq = ++statusSeqRef.current;
    try {
      const [next] = await Promise.all([NativeService.getAppStatus(), loadMacPermissions()]);
      if (seq !== statusSeqRef.current) return null;
      setStatus(next);
      setExportProgress(next.exportProgress ?? null);
      return next;
    } catch {
      return null;
    } finally {
      if (seq === statusSeqRef.current) setLoading(false);
    }
  }, [loadMacPermissions]);

  // Initial status fetch
  useEffect(() => {
    void loadStatus();
  }, [loadStatus]);

  const isReady = Boolean(status?.ready && !status?.needsKey);
  const needsOnboarding = !loading && Boolean(!status || status.needsKey || !status.ready);
  const isOfflineMode = status?.dataSourceMode === "offline";
  const isExportingOffline = Boolean(
    status?.exportingOffline ||
      (exportProgress &&
        exportProgress.stage !== "" &&
        exportProgress.stage !== "done" &&
        exportProgress.stage !== "error" &&
        exportProgress.stage !== "canceled"),
  );
  const isSearchActive = searchQuery !== "" || hasDateYmd(globalDate) || globalSender !== "";

  // Debounce sidebar search input
  useEffect(() => {
    const timer = setTimeout(() => setSearchQuery(searchInput.trim()), 150);
    return () => clearTimeout(timer);
  }, [searchInput]);

  // Fetch conversation page (initial, tab change, search filter, or refresh preserving loaded length)
  const fetchConversations = useCallback(
    async (tab: ConvTabKey, query: string, keepLoadedCount: boolean) => {
      const seq = ++convSeqRef.current;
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
        if (seq !== convSeqRef.current) return;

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
        if (seq === convSeqRef.current) setLoadingConvs(false);
      }
    },
    [],
  );

  // Incremental load-more for Virtuoso endReached
  const loadMoreConversations = useCallback(async () => {
    if (!convHasMore || loadingMoreRef.current || isSearchActive) return;
    loadingMoreRef.current = true;
    const seq = convSeqRef.current;
    const offset = convsRef.current.length;
    try {
      const res = await NativeService.listConversations({
        tab: convTab,
        query: "",
        includeHidden: convTab === "archived",
        offset,
        limit: CONV_PAGE_SIZE,
      });
      if (seq !== convSeqRef.current) return;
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
  }, [convHasMore, convTab, isSearchActive]);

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
    const seq = ++searchSeqRef.current;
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
        if (seq !== searchSeqRef.current) return;
        setSearchHits(hits || []);
      })
      .catch(() => {
        if (seq !== searchSeqRef.current) return;
        setSearchHits([]);
      })
      .finally(() => {
        if (seq === searchSeqRef.current) setSearchingHits(false);
      });
  }, [isReady, isSearchActive, convTab, searchQuery, globalSender, globalDate.year, globalDate.month, globalDate.day, refreshNonce]);

  // Jump deterministically to any conversation (even beyond page 1 / hidden / archived) and optional message
  const handleJumpToChat = useCallback(async (convLid: string, msgLid?: string) => {
    if (!hasId(convLid)) return;
    const seq = ++jumpSeqRef.current;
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
      if (seq !== jumpSeqRef.current) return;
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
  }, []);

  const handleJumpToMessage = useCallback(
    (convLid: string, msgLid: string) => {
      void handleJumpToChat(convLid, msgLid);
    },
    [handleJumpToChat],
  );

  const handleToggleInspector = useCallback(() => {
    setInspectorOpen((v) => !v);
  }, []);

  const handleSelectUser = useCallback((uid: string) => {
    setProfileUid(uid);
  }, []);

  const handleOpenLightbox = useCallback((target: LightboxTarget) => {
    setLightboxTarget(target);
  }, []);

  const handleDataSourceChanged = useCallback(
    (next: AppStatus) => {
      statusSeqRef.current += 1;
      jumpSeqRef.current += 1;
      clearMessageWindowCache();
      setStatus(next);
      setExportProgress(next.exportProgress ?? null);
      setPreviewTarget(null);
      setLightboxTarget(null);
      setProfileUid(null);
      setInspectorOpen(false);
      setSearchInput("");
      setSearchQuery("");
      setGlobalDate(EMPTY_DATE_YMD);
      setGlobalSender("");
      activeConvRef.current = null;
      setActiveConv(null);
      setJumpTarget(null);
      setRefreshNonce((n) => n + 1);
      if (next.ready && !next.needsKey) {
        void fetchConversations(convTab, "", false);
      }
    },
    [convTab, fetchConversations],
  );

  const {
    switching: switchingSource,
    switchToLive: handleSwitchBackToLive,
    switchToOffline,
    pickAndSwitchOffline: handleOpenOfflineFromOnboarding,
  } = useDataSourceActions({
    disabled: isExportingOffline,
    onStatusChanged: handleDataSourceChanged,
    onNotify: showToast,
  });

  const handleLoadLocalOfflineBundle = useCallback(
    () => switchToOffline("", "已加载本机离线副本"),
    [switchToOffline],
  );

  // Manual RefreshLive (from rail button, onboarding CTA, or ⌘R)
  const handleRefreshLive = useCallback(
    async (fromOnboarding = false) => {
      if (!fromOnboarding && status?.dataSourceMode === "offline") {
        showToast("info", "当前为离线副本只读模式，未连接实时行云", {
          label: "管理数据源",
          onClick: () => setOfflineModalOpen(true),
        });
        return;
      }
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
    [status?.dataSourceMode, refreshing, loadStatus, fetchConversations, convTab, searchQuery, showToast],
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
    setShowGlimmer(true);
  }, []);

  const handleOpenContainerDir = useCallback(async () => {
    try {
      if (status?.dataSourceMode === "offline") {
        await NativeService.openOfflineBundleDir(status.offlineBundleDir || "");
      } else {
        await NativeService.openWeComContainerDir();
      }
    } catch (e) {
      showToast("err", e instanceof Error ? e.message : String(e));
    }
  }, [status?.dataSourceMode, status?.offlineBundleDir, showToast]);

  // Open PDF and office documents (pdf, docx, xlsx, pptx, etc.) directly with the OS default app.
  const handlePreviewFile = useCallback(
    (target: PreviewTarget) => {
      if (isOfficeDocument(target.fileName, target.localPath, target.ext, target.mediaMime)) {
        if (target.localPath) {
          void NativeService.openLocalFile(target.localPath).catch((e) => {
            showToast("err", e instanceof Error ? e.message : "调用系统默认程序打开失败");
          });
        } else {
          showToast("warn", "原文件未缓存到本地，无法打开");
        }
        return;
      }
      setPreviewTarget(target);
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

  // Listen to macOS permission guide state updates and auto-refresh once Full Disk Access is granted.
  useEffect(() => {
    const off = events.permissionsChanged.on((next) => {
      setMacPerms(next);
      if (next.fullDiskAccess === "granted") {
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
    const onFocus = () => {
      void loadMacPermissions().then((next) => {
        if (next?.fullDiskAccess === "granted") {
          void handleRefreshLive(true);
        }
      });
    };
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [needsOnboarding, loadMacPermissions, handleRefreshLive]);

  // Subscribe to MyGo Go->JS live events (silent 30s background sync + nav:jump + offline:progress)
  useEffect(() => {
    const offLive = events.liveUpdated.on((payload) => {
      if (payload.changedDbs?.includes("datasource")) {
        clearMessageWindowCache();
        void loadStatus();
        return;
      }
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

    const offOffline = events.offlineProgress.on((prog) => {
      if (!prog) return;
      setExportProgress(prog);
      const isTerminal =
        prog.stage === "done" || prog.stage === "error" || prog.stage === "canceled";
      setStatus((prev) =>
        prev
          ? {
              ...prev,
              exportingOffline: !isTerminal,
              exportProgress: prog,
            }
          : prev,
      );
      if (prog.stage === "done") {
        void loadStatus();
        showToast("ok", "离线副本已生成，可随时切换查看");
      } else if (prog.stage === "error") {
        void loadStatus();
        showToast("err", prog.error || prog.detail || "离线副本导出失败");
      } else if (prog.stage === "canceled") {
        void loadStatus();
      }
    });

    return () => {
      offLive();
      offJump();
      offOffline();
    };
  }, [isReady, convTab, searchQuery, fetchConversations, handleJumpToChat, loadStatus, showToast]);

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
        if (showGlimmer || offlineModalOpen || aboutModalOpen) {
          return;
        }
        if (lightboxTarget) {
          e.preventDefault();
          setLightboxTarget(null);
        } else if (profileUid !== null) {
          e.preventDefault();
          setProfileUid(null);
        } else if (previewTarget) {
          e.preventDefault();
          setPreviewTarget(null);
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
        setShowGlimmer((v) => !v);
        return;
      }

      if (showGlimmer) return;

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

      if (!e.shiftKey && e.key >= "1" && e.key <= "3") {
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
    showGlimmer,
    offlineModalOpen,
    aboutModalOpen,
    lightboxTarget,
    profileUid,
    previewTarget,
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
    };
  }, [counts]);

  const exportPercent = Math.max(0, Math.min(100, Math.round(exportProgress?.percent ?? 0)));

  const offlineButtonTooltip = useMemo(() => {
    if (isExportingOffline) {
      return `正在生成离线副本 (${exportPercent}%) · 点击查看进度`;
    }
    if (isOfflineMode) {
      const dirLine = status?.offlineBundleDir ? `\n${status.offlineBundleDir}` : "";
      return `当前处于离线副本只读模式${dirLine}\n点击管理离线副本或切回实时直读`;
    }
    return "一键转为离线副本或切换离线数据";
  }, [isExportingOffline, exportPercent, isOfflineMode, status?.offlineBundleDir]);

  const refreshTooltip = useMemo(() => {
    if (isOfflineMode) {
      return "当前为离线副本只读模式\n点击打开数据源管理";
    }
    const stateText = clientLoggedIn
      ? "三峡行云运行中（已登录 · 每 30 秒后台静默同步）"
      : clientRunning
        ? "三峡行云运行中（待登录）"
        : "离线直读本地镜像";
    const timePart = status?.lastRefreshText ? ` · 上次刷新 ${status.lastRefreshText}` : "";
    return `立即刷新数据 (⌘R)\n${stateText}${timePart}`;
  }, [isOfflineMode, clientLoggedIn, clientRunning, status?.lastRefreshText]);

  const handleSelectConv = useCallback((conv: ConvSummary) => {
    jumpSeqRef.current += 1;
    setActiveConv(conv);
    setJumpTarget(null);
  }, []);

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
              <span>正在连接本地三峡行云数据库…</span>
            </div>
          </div>
        </div>
      ) : needsOnboarding ? (
        <OnboardingStage
          status={status}
          macPerms={macPerms}
          refreshing={refreshing}
          launchingClient={launchingClient}
          switchingOffline={switchingSource}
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
          onOpenOfflineBundle={() => void handleOpenOfflineFromOnboarding()}
          onLoadLocalOffline={() => void handleLoadLocalOfflineBundle()}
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

            {/* Subtle Divider + Glimmer (拾光) Trigger */}
            <div className="w-7 h-px bg-[#D5DEE9] my-2.5 shrink-0 no-drag" />

            <div className="w-full px-1.5 no-drag">
              <RailButton
                active={false}
                label="拾光"
                title="拾光 (⌘Y)"
                icon={<WeComInsightsIcon />}
                onClick={() => void handleOpenGlimmer()}
              />
            </div>

            <div className="flex-1" />

            {/* Bottom Collapsed Data Menu: Refresh + Offline Bundle + Data Directory */}
            <div ref={moreMenuRef} className="relative w-full px-1.5 flex flex-col items-center no-drag">
              <button
                type="button"
                onClick={() => setMoreMenuOpen((v) => !v)}
                aria-expanded={moreMenuOpen}
                aria-label="数据与更多选项"
                title={isOfflineMode ? offlineButtonTooltip : refreshTooltip}
                className={`relative w-full py-1.5 rounded-[8px] flex flex-col items-center justify-center gap-0.5 transition-all duration-150 cursor-pointer ${
                  moreMenuOpen || isExportingOffline || isOfflineMode
                    ? "bg-[#DCE4F0] text-[#2181F6] shadow-[0_1px_4px_rgba(15,23,42,0.08)]"
                    : "text-[#7B889B] hover:bg-[#DCE4F0]/85 hover:text-[#2181F6] hover:shadow-[0_1px_4px_rgba(15,23,42,0.08)]"
                }`}
              >
                <div className="relative">
                  {isExportingOffline || refreshing ? (
                    <Loader2 className="w-[17px] h-[17px] animate-spin" strokeWidth={1.9} />
                  ) : (
                    <Menu className="w-[17px] h-[17px]" strokeWidth={1.9} />
                  )}
                  {!isExportingOffline && !refreshing && (
                    <span className="absolute -top-0.5 -right-1 flex h-[6.5px] w-[6.5px]">
                      <span
                        className={`relative inline-flex rounded-full h-[6.5px] w-[6.5px] ring-[1.5px] ${
                          moreMenuOpen || isOfflineMode ? "ring-[#DCE9FB]" : "ring-[#E9EEF5]"
                        } ${
                          isOfflineMode
                            ? "bg-[#2683F5]"
                            : clientRunning && clientLoggedIn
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
                  {isExportingOffline ? `${exportPercent}%` : "更多"}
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
                            isOfflineMode
                              ? "bg-[#2683F5]"
                              : clientRunning && clientLoggedIn
                                ? "bg-emerald-500"
                                : clientRunning
                                  ? "bg-amber-400"
                                  : "bg-[#98A4B3]"
                          }`}
                        />
                        <span className="truncate">
                          {isOfflineMode
                            ? "离线副本模式"
                            : clientRunning && clientLoggedIn
                              ? "实时直读 · 已连接"
                              : "实时直读"}
                        </span>
                      </span>
                      {status?.lastRefreshText && !isOfflineMode && (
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
                        setOfflineModalOpen(true);
                      }}
                      title={offlineButtonTooltip}
                      className="w-full px-2.5 py-2 rounded-[7px] flex items-center justify-between gap-2 text-[12.5px] text-[#1F2329] hover:bg-[#F3F6FA] transition cursor-pointer"
                    >
                      <span className="inline-flex items-center gap-2.5 min-w-0">
                        {isExportingOffline ? (
                          <Loader2 className="w-[15px] h-[15px] animate-spin text-[#2683F5] shrink-0" strokeWidth={1.9} />
                        ) : (
                          <HardDriveDownload
                            className={`w-[15px] h-[15px] shrink-0 ${isOfflineMode ? "text-[#2683F5]" : "text-[#5C6470]"}`}
                            strokeWidth={1.85}
                          />
                        )}
                        <span className="truncate">离线数据副本</span>
                      </span>
                      {(isExportingOffline || isOfflineMode) && (
                        <span className="px-1.5 py-0.5 rounded bg-[#EBF3FE] text-[#2683F5] text-[10px] font-medium tabular-nums shrink-0">
                          {isExportingOffline ? `${exportPercent}%` : "使用中"}
                        </span>
                      )}
                    </button>

                    <button
                      type="button"
                      onClick={() => {
                        setMoreMenuOpen(false);
                        void handleOpenContainerDir();
                      }}
                      title={isOfflineMode ? "打开当前离线副本目录" : "在访达中打开三峡行云只读数据目录"}
                      className="w-full px-2.5 py-2 rounded-[7px] flex items-center justify-between gap-2 text-[12.5px] text-[#1F2329] hover:bg-[#F3F6FA] transition cursor-pointer"
                    >
                      <span className="inline-flex items-center gap-2.5 min-w-0">
                        <FolderOpen className="w-[15px] h-[15px] text-[#5C6470] shrink-0" strokeWidth={1.85} />
                        <span className="truncate">{isOfflineMode ? "打开离线副本目录" : "打开数据目录"}</span>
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
                    {isOfflineMode && (
                      <div className="h-[26px] shrink-0 px-2.5 bg-[#EEF5FF] border-b border-[#DCE9FA] flex items-center justify-between gap-1.5 text-[11px]">
                        <button
                          type="button"
                          onClick={() => setOfflineModalOpen(true)}
                          title={status?.offlineBundleDir || "查看离线副本详情"}
                          className="inline-flex items-center gap-1.5 min-w-0 text-[#1D6FD8] hover:text-[#1557B0] font-medium truncate cursor-pointer transition"
                        >
                          <span className="w-1.5 h-1.5 rounded-full bg-[#2683F5] shrink-0" />
                          <span className="truncate">离线副本只读模式</span>
                        </button>
                        <button
                          type="button"
                          onClick={() => void handleSwitchBackToLive()}
                          disabled={switchingSource || isExportingOffline}
                          className="shrink-0 text-[#2683F5] hover:text-[#1458B5] font-medium hover:underline underline-offset-2 disabled:opacity-50 cursor-pointer transition"
                        >
                          {switchingSource ? "切换中…" : "切回实时"}
                        </button>
                      </div>
                    )}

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

                {/* Right Chat Area: Resizable ChatStage + Optional DocumentPreview + Optional 320px GroupInspector */}
                <div className="flex-1 min-w-0 h-full flex overflow-hidden">
                  <PanelGroup direction="horizontal" className="flex-1 min-w-0 h-full">
                    <Panel id="chat-stage" order={1} minSize={35} className="min-w-0 h-full">
                      <ChatStage
                        conv={activeConv}
                        jumpTarget={jumpTarget}
                        refreshNonce={refreshNonce}
                        inspectorOpen={inspectorOpen}
                        showMembersRail={Boolean(activeConv && activeConv.category === "group" && !inspectorOpen && !previewTarget)}
                        onToggleInspector={handleToggleInspector}
                        onSelectUser={handleSelectUser}
                        onJumpToMessage={handleJumpToMessage}
                        onPreviewFile={handlePreviewFile}
                        onOpenLightbox={handleOpenLightbox}
                      />
                    </Panel>

                    {previewTarget && (
                      <>
                        <PanelResizeHandle className="w-px bg-[#E6EAF0] hover:bg-[#2683F5] transition-colors cursor-col-resize" />
                        <Panel id="messages-doc-preview" order={2} defaultSize={38} minSize={24} maxSize={58} className="min-w-0 h-full">
                          <Suspense fallback={<PreviewPanelFallback />}>
                            <DocumentPreviewPanel
                              target={previewTarget}
                              onClose={() => setPreviewTarget(null)}
                            />
                          </Suspense>
                        </Panel>
                      </>
                    )}
                  </PanelGroup>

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
              /* Secondary Workspaces (Contacts / Favorites) sharing global DocumentPreviewPanel */
              <PanelGroup direction="horizontal" className="flex-1 min-w-0 h-full">
                <Panel id="secondary-workspace" order={1} minSize={40} className="min-w-0 h-full">
                  <motion.div
                    key={`${workspace}-${status?.dataSourceMode || "live"}-${status?.offlineBundleDir || ""}`}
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
                </Panel>

                {previewTarget && (
                  <>
                    <PanelResizeHandle className="w-px bg-[#E6EAF0] hover:bg-[#2683F5] transition-colors cursor-col-resize" />
                    <Panel id="workspace-doc-preview" order={2} defaultSize={38} minSize={24} maxSize={58} className="min-w-0 h-full">
                      <Suspense fallback={<PreviewPanelFallback />}>
                        <DocumentPreviewPanel
                          target={previewTarget}
                          onClose={() => setPreviewTarget(null)}
                        />
                      </Suspense>
                    </Panel>
                  </>
                )}
              </PanelGroup>
            )}
          </div>
        </>
      )}

      {/* Global About & Author Info Modal */}
      <AboutModal open={aboutModalOpen} onClose={() => setAboutModalOpen(false)} />

      {/* Global Offline Bundle Management Modal */}
      <OfflineBundleModal
        open={offlineModalOpen}
        status={status}
        exportProgress={exportProgress}
        onClose={() => setOfflineModalOpen(false)}
        onStatusChanged={handleDataSourceChanged}
        onNotify={showToast}
      />

      {/* Global Colleague Profile Modal */}
      <UserProfileModal
        uid={profileUid}
        onClose={() => setProfileUid(null)}
        onJumpToChat={(convLid: string, msgLid?: string) => void handleJumpToChat(convLid, msgLid)}
      />

      {/* Global Fullscreen Media Lightbox */}
      <MediaLightbox target={lightboxTarget} onClose={() => setLightboxTarget(null)} />

      {/* In-Window Glimmer (拾光) View */}
      <AnimatePresence>
        {showGlimmer && (
          <motion.div
            key="in-window-glimmer"
            initial={{ opacity: 0, scale: 0.99 }}
            animate={{ opacity: 1, scale: 1 }}
            exit={{ opacity: 0, scale: 0.99 }}
            transition={{ duration: 0.18, ease: "easeOut" }}
            className="fixed inset-0 z-[55] bg-[#faf6ef]"
          >
            <Suspense
              fallback={
                <div className="h-full w-full bg-[#faf6ef] flex items-center justify-center gap-2 text-[12.5px] text-[#7a6f63]">
                  <Loader2 className="w-4 h-4 animate-spin text-[#d97757]" />
                  <span>正在加载拾光…</span>
                </div>
              }
            >
              <GlimmerView
                onBack={() => setShowGlimmer(false)}
                onJumpToChat={(convLid, msgLid) => {
                  setShowGlimmer(false);
                  void handleJumpToChat(convLid, msgLid);
                }}
              />
            </Suspense>
          </motion.div>
        )}
      </AnimatePresence>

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

function WeComMsgIcon() {
  return (
    <svg viewBox="0 0 20 20" fill="currentColor" className="w-[20px] h-[20px]" aria-hidden="true">
      <path d="M10 2.5C5.44 2.5 1.8 5.65 1.8 9.55C1.8 11.55 2.77 13.36 4.35 14.63C4.47 14.73 4.53 14.9 4.49 15.06L3.93 17.16C3.85 17.46 4.15 17.71 4.43 17.58L6.86 16.45C7.01 16.38 7.18 16.37 7.34 16.41C8.19 16.54 9.08 16.6 10 16.6C14.56 16.6 18.2 13.45 18.2 9.55C18.2 5.65 14.56 2.5 10 2.5Z" />
    </svg>
  );
}

function WeComContactsIcon() {
  return (
    <svg viewBox="0 0 20 20" fill="currentColor" className="w-[20px] h-[20px]" aria-hidden="true">
      <rect x="7.6" y="2.4" width="4.8" height="4.8" rx="1.15" />
      <rect x="9.25" y="7.0" width="1.5" height="3.3" />
      <rect x="3.35" y="9.55" width="13.3" height="1.5" rx="0.75" />
      <rect x="3.35" y="10.2" width="1.5" height="2.7" />
      <rect x="9.25" y="10.2" width="1.5" height="2.7" />
      <rect x="15.15" y="10.2" width="1.5" height="2.7" />
      <rect x="2.0" y="12.6" width="4.2" height="4.2" rx="1.05" />
      <rect x="7.9" y="12.6" width="4.2" height="4.2" rx="1.05" />
      <rect x="13.8" y="12.6" width="4.2" height="4.2" rx="1.05" />
    </svg>
  );
}

function WeComFavoritesIcon() {
  return (
    <svg viewBox="0 0 20 20" fill="currentColor" className="w-[20px] h-[20px]" aria-hidden="true">
      <path
        fillRule="evenodd"
        clipRule="evenodd"
        d="M5.3 2.4H14.7C15.58 2.4 16.3 3.12 16.3 4V16.85C16.3 17.42 15.66 17.76 15.18 17.44L10.38 14.24C10.15 14.09 9.85 14.09 9.62 14.24L4.82 17.44C4.34 17.76 3.7 17.42 3.7 16.85V4C3.7 3.12 4.42 2.4 5.3 2.4ZM10 5.4L10.74 7.29L12.76 7.4L11.19 8.69L11.71 10.65L10 9.55L8.29 10.65L8.81 8.69L7.24 7.4L9.26 7.29L10 5.4Z"
      />
    </svg>
  );
}

function WeComInsightsIcon() {
  return (
    <svg viewBox="0 0 20 20" fill="currentColor" className="w-[20px] h-[20px]" aria-hidden="true">
      <rect x="2.6" y="9.4" width="3.8" height="7.8" rx="1.1" />
      <rect x="8.1" y="3.2" width="3.8" height="14.0" rx="1.1" />
      <rect x="13.6" y="6.6" width="3.8" height="10.6" rx="1.1" />
    </svg>
  );
}

function RailButton({
  active,
  label,
  title,
  icon,
  onClick,
}: {
  active: boolean;
  label: string;
  title: string;
  icon: React.ReactNode;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      title={title}
      className={`w-full py-1.5 rounded-[8px] flex flex-col items-center justify-center gap-1 transition-all duration-150 cursor-pointer ${
        active
          ? "bg-[#DCE4F0] text-[#2181F6] shadow-[0_1px_4px_rgba(15,23,42,0.08)]"
          : "text-[#7B889B] hover:text-[#2181F6] hover:bg-[#DCE4F0]/85 hover:shadow-[0_1px_4px_rgba(15,23,42,0.08)]"
      }`}
    >
      {icon}
      <span className="text-[10.5px] leading-tight font-medium">{label}</span>
    </button>
  );
}

const ConversationRow = memo(function ConversationRow({
  conv,
  active,
  isLastPinned = false,
  nextActive = false,
  isLast = false,
  onClick,
}: {
  conv: ConvSummary;
  active: boolean;
  isLastPinned?: boolean;
  nextActive?: boolean;
  isLast?: boolean;
  onClick: () => void;
}) {
  const hoverTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const selectedOnMouseDownRef = useRef(false);

  useEffect(() => {
    return () => {
      if (hoverTimerRef.current) clearTimeout(hoverTimerRef.current);
    };
  }, []);

  const previewText = formatConvPreview(conv);
  const draftText = conv.draft ? replaceWecomEmojisPlain(conv.draft).trim() : "";
  const hasMention = Boolean(conv.mentionCount && conv.mentionCount > 0);
  const timeLabel = formatConvTime(conv.sortTime, conv.lastTimeText);
  const showRowDivider = !conv.isSticky && !active && !nextActive && !isLast;

  return (
    <div
      className={`relative ${conv.isSticky ? "bg-[#F2F4F7]" : "bg-white"} ${
        isLastPinned ? "border-b border-[#E6E9EF]" : ""
      }`}
    >
      <div className={active ? "px-1.5 py-[2px]" : ""}>
        <button
          type="button"
          onMouseEnter={() => {
            if (active) return;
            if (hoverTimerRef.current) clearTimeout(hoverTimerRef.current);
            hoverTimerRef.current = setTimeout(() => {
              hoverTimerRef.current = null;
              void prefetchMessageWindow(conv.lid).catch(() => {});
            }, 25);
          }}
          onMouseLeave={() => {
            if (hoverTimerRef.current) {
              clearTimeout(hoverTimerRef.current);
              hoverTimerRef.current = null;
            }
          }}
          onMouseDown={(e) => {
            if (e.button === 0 && !active) {
              selectedOnMouseDownRef.current = true;
              onClick();
            }
          }}
          onClick={() => {
            if (selectedOnMouseDownRef.current) {
              selectedOnMouseDownRef.current = false;
              return;
            }
            onClick();
          }}
          className={`w-full flex items-center gap-2.5 text-left transition cursor-pointer ${
            active
              ? "px-[8px] py-[8px] rounded-[7px] bg-[#2683F5] text-white conv-active"
              : conv.isSticky
                ? "px-[14px] py-[10px] hover:bg-[#E9EDF3] text-[#1F2329]"
                : "px-[14px] py-[10px] hover:bg-[#F5F7FA] text-[#1F2329]"
          }`}
        >
          <Avatar
            name={conv.title}
            avatarUrl={conv.avatarUrl}
            memberAvatarUrls={conv.memberAvatarUrls}
            memberNames={conv.memberNames}
            isGroup={conv.category === "group"}
            isApp={conv.category === "app" || conv.category === "system"}
            isFileHelper={conv.category === "filehelper"}
            isWeDoc={conv.category === "wedoc"}
            size={38}
          />
          <div className="flex-1 min-w-0">
            <div className="flex items-center justify-between gap-1.5">
              <span
                className={`text-[13px] font-medium truncate flex-1 min-w-0 ${
                  active ? "text-white" : "text-[#1F2329]"
                }`}
              >
                {conv.title}
              </span>
              <div className="flex items-center gap-1 shrink-0">
                {conv.isExited && (
                  <span
                    className={`text-[9.5px] px-1 py-px rounded ${
                      active ? "bg-white/20 text-white" : "bg-[#ECEFF4] text-[#8F959E]"
                    }`}
                  >
                    已退出
                  </span>
                )}
                {conv.isMuted && (
                  <BellOff
                    className={`w-3 h-3 shrink-0 ${active ? "text-white/75" : "text-[#B5BDC8]"}`}
                  />
                )}
              </div>
            </div>

            <div className="flex items-center justify-between gap-2 mt-0.5">
              <div
                className={`text-[11.5px] truncate flex-1 min-w-0 ${
                  active ? "text-white/85" : "text-[#8F959E]"
                }`}
              >
                {draftText ? (
                  <>
                    <span className={`font-medium mr-1 ${active ? "text-amber-200" : "text-[#E5484D]"}`}>
                      [草稿]
                    </span>
                    <span>{draftText}</span>
                  </>
                ) : (
                  <>
                    {hasMention && (
                      <span className={`font-medium mr-1 ${active ? "text-amber-200" : "text-[#E5484D]"}`}>
                        [有人@我]
                      </span>
                    )}
                    <span>{previewText || " "}</span>
                  </>
                )}
              </div>

              {timeLabel && (
                <span
                  className={`text-[11px] shrink-0 tabular-nums ${
                    active ? "text-white/80" : "text-[#A0A7B3]"
                  }`}
                >
                  {timeLabel}
                </span>
              )}
            </div>
          </div>
        </button>
      </div>
      {showRowDivider && (
        <span
          aria-hidden="true"
          className="pointer-events-none absolute bottom-0 left-[62px] right-0 border-b border-[#F2F4F7]"
        />
      )}
    </div>
  );
});

function PreviewPanelFallback() {
  return (
    <div className="h-full w-full bg-[#FAFBFD] flex items-center justify-center gap-2 text-[12px] text-[#98A1AE]">
      <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5]" />
      <span>正在加载预览组件…</span>
    </div>
  );
}

function CopyableCmdRow({
  label,
  cmd,
  badge,
}: {
  label: string;
  cmd: string;
  badge?: string;
}) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(cmd);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
      // ignore clipboard errors
    }
  };

  return (
    <div className="space-y-1">
      <div className="flex items-center gap-1.5 text-[11px] text-[#7A5435]">
        <span>{label}</span>
        {badge && (
          <span className="px-1.5 py-px rounded bg-[#FBEBD9] text-[#A4511B] text-[10px] font-medium">
            {badge}
          </span>
        )}
      </div>
      <div className="flex items-center justify-between gap-2 bg-[#FCF8F3] border border-[#EED9C2] rounded-md px-2.5 py-1.5">
        <code className="text-[12px] font-mono text-[#1F2329] truncate select-text">{cmd}</code>
        <button
          type="button"
          onClick={() => void handleCopy()}
          className="px-2 py-0.5 rounded bg-white hover:bg-[#F5ECE0] border border-[#E5D3BE] text-[#6B4223] text-[11px] inline-flex items-center gap-1 shrink-0 transition cursor-pointer"
          title={`复制命令：${cmd}`}
        >
          {copied ? (
            <>
              <Check className="w-3 h-3 text-emerald-600" />
              <span className="text-emerald-700">已复制</span>
            </>
          ) : (
            <>
              <Copy className="w-3 h-3" />
              <span>复制</span>
            </>
          )}
        </button>
      </div>
    </div>
  );
}

function OnboardingStage({
  status,
  macPerms,
  refreshing,
  launchingClient,
  switchingOffline,
  extractingKeys,
  extractResult,
  fdaGuideOpened,
  copiedCmd,
  onRefresh,
  onLaunchClient,
  onCopyCmd,
  onGuideFullDiskAccess,
  onRevealCurrentApp,
  onRelaunchApp,
  onExtractKeysInApp,
  onOpenContainerDir,
  onOpenGlimmer,
  onOpenOfflineBundle,
  onLoadLocalOffline,
  onOpenAbout,
}: {
  status: AppStatus | null;
  macPerms: MacPermissionsStatus | null;
  refreshing: boolean;
  launchingClient: boolean;
  switchingOffline: boolean;
  extractingKeys: boolean;
  extractResult: KeyExtractActionResult | null;
  fdaGuideOpened: boolean;
  copiedCmd: boolean;
  onRefresh: () => void;
  onLaunchClient: () => void;
  onCopyCmd: (cmd: string) => void;
  onGuideFullDiskAccess: () => void;
  onRevealCurrentApp: () => void;
  onRelaunchApp: () => void;
  onExtractKeysInApp: () => void;
  onOpenContainerDir: () => void;
  onOpenGlimmer: () => void;
  onOpenOfflineBundle: () => void;
  onLoadLocalOffline: () => void;
  onOpenAbout: () => void;
}) {
  const [showManualCmd, setShowManualCmd] = useState(false);

  const client = status?.client;
  const state = client?.state || "not_running";
  const loggedIn = Boolean(client?.loggedIn);
  const keyCmd = status?.keyExtractCmd || "sudo ./wememo --key-extract";
  const localManifest = status?.offlineManifest ?? null;

  const platformOs = macPerms?.platformOs || (macPerms?.supported ? "darwin" : "");
  const isMac = platformOs === "darwin" || Boolean(macPerms?.supported);
  const isWindows = platformOs === "windows";
  const isLinux = platformOs === "linux";
  const fdaGranted = macPerms?.fullDiskAccess === "granted";
  const needsFullDiskAccess = isMac && !fdaGranted && (macPerms?.fullDiskAccess === "denied" || Boolean(macPerms?.containerBlocked));
  const sipBlocking = Boolean(
    isMac && (status?.sipBlocking || extractResult?.sipBlocked || (status?.needsKey && macPerms?.sipBlocking)),
  );
  const activeProtectionKind = sipBlocking
    ? "macos_sip"
    : extractResult?.protectionKind || (macPerms?.protectionBlocking ? macPerms.protectionKind : "");
  const canElevateInApp = Boolean(macPerms?.canElevateInApp ?? (isMac || isWindows));

  const pillMeta =
    state === "logged_in"
      ? { dot: "bg-emerald-500", bg: "bg-emerald-50 text-emerald-700 border-emerald-200/70", text: "三峡行云 · 已登录" }
      : state === "not_logged_in"
        ? { dot: "bg-[#2683F5] animate-pulse", bg: "bg-[#EEF5FF] text-[#2683F5] border-[#C9DFFA]", text: "三峡行云 · 未登录" }
        : state === "not_installed"
          ? { dot: "bg-red-500", bg: "bg-red-50 text-red-600 border-red-200/70", text: "未检测到三峡行云客户端" }
          : { dot: "bg-amber-500", bg: "bg-amber-50 text-amber-700 border-amber-200/70", text: "三峡行云 · 未启动" };

  return (
    <main className="h-full w-full flex flex-col bg-white">
      <div className="h-[52px] shrink-0 px-4 flex items-center drag-region">
        <TrafficLights />
      </div>

      <div className="flex-1 min-h-0 overflow-y-auto thin-scroll flex flex-col items-center justify-center px-8 py-4 text-center">
        <img
          src="/icon.png"
          alt="企微拾光"
          className="w-[68px] h-[68px] mb-3 select-none pointer-events-none shrink-0"
        />
        <div className="flex items-center gap-2 mb-2">
          <h1 className="text-[20px] font-semibold tracking-tight text-[#1F2329]">企微拾光</h1>
          <span className="px-2 py-0.5 rounded-full bg-[#EEF5FF] text-[#2683F5] text-[11px] font-medium">
            原生直读
          </span>
        </div>

        {/* Client Status Pill + Quick Launch */}
        <div className="flex flex-wrap items-center justify-center gap-2 mb-3.5">
          <span
            className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-full border text-[12px] font-medium ${pillMeta.bg}`}
          >
            <span className={`w-1.5 h-1.5 rounded-full ${pillMeta.dot}`} />
            <span>{pillMeta.text}</span>
          </span>

          {!loggedIn && state !== "not_installed" && (
            <button
              type="button"
              onClick={onLaunchClient}
              disabled={launchingClient}
              className="h-[28px] px-3 rounded-full border border-[#D4E3FA] bg-white hover:bg-[#F3F8FF] text-[#2683F5] text-[12px] font-medium inline-flex items-center gap-1.5 transition cursor-pointer disabled:opacity-50"
            >
              {state === "not_logged_in" ? (
                <QrCode className="w-3.5 h-3.5" />
              ) : (
                <ExternalLink className="w-3.5 h-3.5" />
              )}
              <span>
                {launchingClient
                  ? "正在启动…"
                  : state === "not_logged_in"
                    ? "前往扫码登录"
                    : "启动三峡行云"}
              </span>
            </button>
          )}
        </div>

        {!needsFullDiskAccess && !status?.needsKey && (
          <p className="text-[13px] text-[#6E7684] max-w-md leading-relaxed mb-4">
            {status?.lastError || "请先确保三峡行云已登录并完成本地数据库初始化，然后点击下方按钮重新检测连接。"}
          </p>
        )}

        {/* Step 1 (macOS): Guided Full Disk Access with Floating Drag Companion */}
        {needsFullDiskAccess && (
          <div className="w-full max-w-lg rounded-xl border border-[#CFE0FA] bg-[#F5F9FF] p-4 mb-3.5 text-left">
            <div className="flex items-center justify-between gap-2 mb-1.5">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#1A4B96]">
                <ShieldCheck className="w-4 h-4 text-[#2683F5] shrink-0" />
                <span>需要授予「完全磁盘访问权限」</span>
              </div>
              <span
                className={`px-2 py-0.5 rounded-full text-[10.5px] font-medium shrink-0 ${
                  macPerms?.guideActive
                    ? "bg-[#E2EEFF] text-[#1D6FD8]"
                    : "bg-amber-50 text-amber-700 border border-amber-200/80"
                }`}
              >
                {macPerms?.guideActive ? "拖拽引导已开启" : "待授权"}
              </span>
            </div>
            <p className="text-[12px] text-[#4A6182] leading-relaxed mb-2">
              macOS 默认阻止读取三峡行云本地容器目录。点击下方按钮将打开系统设置并弹出中文置顶拖拽浮窗，请按以下 3 步授权：
            </p>
            <div className="rounded-lg bg-white/90 border border-[#D8E5F8] px-3 py-2 mb-3 text-[11.5px] text-[#324D73] leading-relaxed space-y-1">
              <div><strong>①</strong> 若系统设置停在「隐私与安全」，先点进 <strong>「完全磁盘访问权限」</strong>；</div>
              <div><strong>②</strong> 点击列表左下角 <code className="font-mono px-1 py-0.5 rounded bg-[#EDF3FC] text-[#1D5BB8] font-semibold">+</code> 按钮展开访达文件选框（macOS 27+ 已不允许直接向列表拖拽）；</div>
              <div><strong>③</strong> 将浮窗中的 <strong>「{macPerms?.appBundleName || "企微拾光.app"}」</strong> 拖进弹出的访达选框并点「打开」（旧版 macOS 也可直接拖入列表）。</div>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <button
                type="button"
                onClick={onGuideFullDiskAccess}
                className="h-8.5 px-3.5 rounded-[8px] bg-[#2683F5] hover:bg-[#1A73E8] text-white text-[12.5px] font-medium inline-flex items-center gap-1.5 shadow-2xs transition cursor-pointer"
              >
                <ExternalLink className="w-3.5 h-3.5" />
                <span>{macPerms?.guideActive || fdaGuideOpened ? "重新打开拖拽引导" : "前往授权（弹出拖拽引导）"}</span>
              </button>
              <button
                type="button"
                onClick={onRevealCurrentApp}
                className="h-8.5 px-3 rounded-[8px] border border-[#C8D9F4] bg-white hover:bg-[#EEF5FF] text-[#1D5BB8] text-[12px] font-medium inline-flex items-center gap-1.5 transition cursor-pointer"
              >
                <FolderOpen className="w-3.5 h-3.5" />
                <span>在访达中显示应用</span>
              </button>
              {(fdaGuideOpened || macPerms?.guideActive) && (
                <button
                  type="button"
                  onClick={onRelaunchApp}
                  className="h-8.5 px-3 rounded-[8px] border border-[#C8D9F4] bg-white hover:bg-[#EEF5FF] text-[#1D5BB8] text-[12px] font-medium inline-flex items-center gap-1.5 transition cursor-pointer"
                >
                  <RotateCw className="w-3.5 h-3.5" />
                  <span>授权后重启生效</span>
                </button>
              )}
            </div>
          </div>
        )}

        {/* Granted Full Disk Access Confirmation Badge when proceeding to Key Extraction */}
        {isMac && fdaGranted && status?.needsKey && (
          <div className="w-full max-w-lg rounded-lg border border-emerald-200/80 bg-emerald-50/70 px-3.5 py-2 mb-3 flex items-center gap-2 text-left text-[12px] text-emerald-800">
            <CheckCircle2 className="w-4 h-4 text-emerald-600 shrink-0" />
            <span>已获得完全磁盘访问权限，继续完成下方一次性密钥提取即可。</span>
          </div>
        )}

        {/* Step 2: Key Extraction (OS Security Protection Guidance OR In-App One-Click Auth + Collapsible CLI) */}
        {status?.needsKey && !needsFullDiskAccess && (
          activeProtectionKind === "macos_sip" ? (
            <div className="w-full max-w-lg rounded-xl border border-[#F3D7B6] bg-[#FFF9F2] p-4 mb-4 text-left">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#9A4E1C] mb-1.5">
                <ShieldAlert className="w-4 h-4 text-[#D97736] shrink-0" />
                <span>当前 Mac 已开启 SIP 防护，请按以下 3 步临时关闭调试保护</span>
              </div>
              <p className="text-[12px] text-[#7A4B28] leading-relaxed mb-2.5">
                三峡行云启用了 macOS Hardened Runtime，开启 SIP（系统完整性保护）时内核会拦截所有进程内存读取（<code className="font-mono text-[11px]">task_for_pid kr=5</code>）。完成一次性密钥缓存后，可随时恢复 SIP。
              </p>
              <div className="rounded-lg bg-white/90 border border-[#F1DEC8] p-3 mb-3 text-[11.5px] text-[#6B4223] space-y-2.5">
                <div className="rounded-lg bg-[#FFF3E0] border border-[#F0BC7A] p-2.5 space-y-2 shadow-[0_1px_2px_rgba(180,83,9,0.06)]">
                  <div className="flex items-center gap-1.5 text-[12px] font-semibold text-[#9A3412]">
                    <span className="inline-flex items-center justify-center w-4 h-4 rounded-full bg-[#EA580C] text-white text-[10.5px] font-bold shrink-0">1</span>
                    <span>如何进入 macOS 恢复模式并打开终端（关键步骤）</span>
                  </div>
                  <div className="space-y-1.5 text-[11.5px] text-[#7C2D12] leading-relaxed">
                    <div className="rounded-md bg-white/85 border border-[#F5D3A6] px-2.5 py-1.5">
                      <div className="font-semibold text-[#9A3412] mb-0.5">Apple 芯片（M 系列 Mac）</div>
                      <div>
                        <strong>先彻底关机</strong>（不要点重启）→ <strong>一直长按开机键不松手</strong>，直到屏幕出现「<strong>正在载入启动选项</strong>」再松开 → 点「<strong>选项 → 继续</strong>」→ 顶部菜单栏打开「<strong>实用工具 → 终端</strong>」。
                      </div>
                    </div>
                    <div className="rounded-md bg-white/75 border border-[#F5D3A6] px-2.5 py-1.5">
                      <div className="font-semibold text-[#9A3412] mb-0.5">Intel 芯片 Mac</div>
                      <div>
                        重启电脑并<strong>立即长按 <code className="font-mono px-1 rounded bg-[#FFF0DB]">⌘ + R</code></strong>，直到出现 Apple 标志或旋转地球 → 顶部菜单栏打开「<strong>实用工具 → 终端</strong>」。
                      </div>
                    </div>
                  </div>
                </div>

                <div className="space-y-2 pt-1 border-t border-[#F4E6D6]">
                  <div className="font-medium text-[#7A3F16]">第 2 步 · 在恢复模式终端输入以下命令并回车</div>
                  <CopyableCmdRow
                    label="仅关闭调试限制（保留其余 SIP 系统安全保护）"
                    badge="推荐"
                    cmd="csrutil enable --without debug"
                  />
                  <CopyableCmdRow
                    label="或完整关闭 SIP（如上面命令提示不支持时使用）"
                    cmd="csrutil disable"
                  />
                  <CopyableCmdRow label="执行成功后重启回到 macOS" cmd="reboot" />
                </div>

                <div className="space-y-1.5 pt-1 border-t border-[#F4E6D6]">
                  <div className="font-medium text-[#7A3F16]">第 3 步 · 缓存密钥后随时恢复保护（可选）</div>
                  <div>回到桌面点击下方一键提取并成功进入主界面后，密钥会永久缓存；之后随时可再进恢复模式执行：</div>
                  <CopyableCmdRow label="重新开启完整 SIP 防护" cmd="csrutil enable" />
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={onExtractKeysInApp}
                  disabled={extractingKeys}
                  className="h-8.5 px-3.5 rounded-[8px] bg-[#D97736] hover:bg-[#C36527] text-white text-[12px] font-medium inline-flex items-center gap-1.5 shadow-2xs transition cursor-pointer disabled:opacity-55"
                >
                  {extractingKeys ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <KeyRound className="w-3.5 h-3.5" />}
                  <span>{extractingKeys ? "正在验证提取…" : "已放行 SIP，立即管理员密码提取"}</span>
                </button>
                <span className="text-[11px] text-[#9A6A42]">不想改动 SIP？也可直接打开其他设备导出的离线副本</span>
              </div>
            </div>
          ) : activeProtectionKind === "windows_uac_or_av" ? (
            <div className="w-full max-w-lg rounded-xl border border-[#F3D7B6] bg-[#FFF9F2] p-4 mb-4 text-left">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#9A4E1C] mb-1.5">
                <ShieldAlert className="w-4 h-4 text-[#D97736] shrink-0" />
                <span>Windows 进程内存读取被安全策略拦截</span>
              </div>
              <p className="text-[12px] text-[#7A4B28] leading-relaxed mb-2.5">
                {extractResult?.message || "Windows 普通模式下通常无需额外配置即可自动提取；当前读取被拒绝，常见原因是三峡行云以管理员身份运行或被安全软件拦截。"}
              </p>
              <div className="rounded-lg bg-white/90 border border-[#F1DEC8] p-3 mb-3 text-[11.5px] text-[#6B4223] space-y-1.5">
                <div>1. 确认已允许应用内弹出的 <strong>Windows 管理员 UAC 授权提示</strong>。</div>
                <div>2. 或退出三峡行云并以<strong>普通用户身份</strong>重新启动后再重试一键提取。</div>
                <div>3. 若安装了 Windows 安全中心 / 火绒 / 360 / 企业 EDR，请将「企微拾光」临时加入白名单，待密钥缓存后即可恢复防护。</div>
              </div>
              <button
                type="button"
                onClick={onExtractKeysInApp}
                disabled={extractingKeys}
                className="h-8.5 px-3.5 rounded-[8px] bg-[#2683F5] hover:bg-[#1A73E8] text-white text-[12px] font-medium inline-flex items-center gap-1.5 transition cursor-pointer disabled:opacity-55"
              >
                {extractingKeys ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <KeyRound className="w-3.5 h-3.5" />}
                <span>{extractingKeys ? "正在尝试提取…" : "重新一键提取（必要时自动弹出 UAC）"}</span>
              </button>
            </div>
          ) : activeProtectionKind === "linux_yama" || activeProtectionKind === "linux_uos" ? (
            <div className="w-full max-w-lg rounded-xl border border-[#F3D7B6] bg-[#FFF9F2] p-4 mb-4 text-left">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#9A4E1C] mb-1.5">
                <ShieldAlert className="w-4 h-4 text-[#D97736] shrink-0" />
                <span>
                  {activeProtectionKind === "linux_uos"
                    ? "统信 UOS / Linux 进程读取受安全策略限制"
                    : "Linux Yama ptrace 保护限制了进程内存读取"}
                </span>
              </div>
              <p className="text-[12px] text-[#7A4B28] leading-relaxed mb-2.5">
                {extractResult?.message || macPerms?.protectionSummary || "当前 Linux 内核限制了普通用户读取同用户进程内存（/proc/<pid>/mem）。"}
              </p>
              <div className="rounded-lg bg-white/90 border border-[#F1DEC8] p-3 mb-3 text-[11.5px] text-[#6B4223] space-y-2.5">
                {activeProtectionKind === "linux_uos" && (
                  <div>· <strong>统信 UOS 用户</strong>：请先在「控制中心 → 通用 → 开发者模式」中开启开发者模式。</div>
                )}
                <CopyableCmdRow
                  label="方式一 · 临时放行 yama/ptrace_scope（重启自动恢复）"
                  badge="推荐"
                  cmd="sudo sysctl -w kernel.yama.ptrace_scope=0"
                />
                <CopyableCmdRow
                  label="方式二 · 直接在终端一次性提权缓存密钥"
                  cmd={keyCmd}
                />
              </div>
              {canElevateInApp && (
                <button
                  type="button"
                  onClick={onExtractKeysInApp}
                  disabled={extractingKeys}
                  className="h-8.5 px-3.5 rounded-[8px] bg-[#2683F5] hover:bg-[#1A73E8] text-white text-[12px] font-medium inline-flex items-center gap-1.5 transition cursor-pointer disabled:opacity-55"
                >
                  {extractingKeys ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <KeyRound className="w-3.5 h-3.5" />}
                  <span>{extractingKeys ? "正在等待系统密码验证…" : "弹出系统管理员密码验证并提取"}</span>
                </button>
              )}
            </div>
          ) : (
            <div className="w-full max-w-lg rounded-xl border border-[#DCE6F5] bg-[#F8FAFD] p-4 mb-4 text-left">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#1F2329] mb-1">
                <KeyRound className="w-4 h-4 text-[#2683F5] shrink-0" />
                <span>一次性只读提取本机数据库密钥</span>
              </div>
              <p className="text-[12px] text-[#5B6777] leading-relaxed mb-3">
                {isMac
                  ? "点击下方按钮将在应用内弹出系统管理员密码验证，自动提取并缓存本地密钥，无需打开终端，之后日常浏览永久免密。"
                  : isWindows
                    ? "Windows 普通用户下可直接只读提取（若行云以管理员运行则会自动呼出系统 UAC 授权提示），完成后永久免密。"
                    : isLinux && canElevateInApp
                      ? "点击下方按钮将通过系统 Polkit 管理员密码弹窗自动完成只读密钥提取，无需手动打开终端。"
                      : "点击下方按钮将直接以只读方式提取并缓存本地数据库密钥，完成后自动载入全部聊天记录。"}
              </p>

              {isLinux && macPerms?.protectionSummary && (
                <div className="rounded-lg border border-[#E2EAF5] bg-white px-3 py-1.5 mb-2.5 text-[11.5px] text-[#5B6777]">
                  {macPerms.protectionSummary}
                </div>
              )}

              {canElevateInApp && (
                <div className="flex flex-wrap items-center gap-2 mb-2.5">
                  <button
                    type="button"
                    onClick={onExtractKeysInApp}
                    disabled={extractingKeys || refreshing || switchingOffline}
                    className="h-9 px-4 rounded-[8px] bg-[#2683F5] hover:bg-[#1A73E8] disabled:bg-[#93C0FA] text-white text-[13px] font-medium inline-flex items-center gap-2 shadow-2xs transition cursor-pointer disabled:cursor-default"
                  >
                    {extractingKeys ? (
                      <Loader2 className="w-4 h-4 animate-spin" />
                    ) : (
                      <KeyRound className="w-4 h-4" />
                    )}
                    <span>
                      {extractingKeys
                        ? "正在等待系统验证并提取密钥…"
                        : isMac
                          ? "管理员密码验证并提取密钥"
                          : isLinux && !macPerms?.isRoot
                            ? "管理员密码验证并提取密钥"
                            : "一键提取本地密钥"}
                    </span>
                  </button>
                </div>
              )}

              {extractResult && !extractResult.ok && !extractResult.canceled && (
                <div className="rounded-lg border border-amber-200 bg-amber-50/80 px-3 py-2 mb-2.5 text-[11.5px] text-amber-800 leading-relaxed">
                  {extractResult.message}
                </div>
              )}

              {/* Optional Collapsible Manual Terminal Fallback */}
              <div>
                <button
                  type="button"
                  onClick={() => setShowManualCmd((v) => !v)}
                  className="inline-flex items-center gap-1 text-[11.5px] text-[#7A828F] hover:text-[#2683F5] transition cursor-pointer"
                >
                  <Terminal className="w-3 h-3" />
                  <span>{showManualCmd ? "收起手动终端命令" : "改用手动终端命令（高级）"}</span>
                  {showManualCmd ? <ChevronUp className="w-3 h-3" /> : <ChevronDown className="w-3 h-3" />}
                </button>
                {showManualCmd && (
                  <div className="mt-2 flex items-center justify-between gap-2 bg-white border border-[#E1E6EE] rounded-lg px-3 py-2">
                    <code className="text-[11.5px] font-mono text-[#1F2329] truncate select-text">{keyCmd}</code>
                    <button
                      type="button"
                      onClick={() => onCopyCmd(keyCmd)}
                      className="px-2 py-1 rounded-md bg-[#F2F4F7] hover:bg-[#E7ECF4] text-[#4E5969] hover:text-[#1F2329] text-[11.5px] inline-flex items-center gap-1 shrink-0 transition cursor-pointer"
                      title="复制命令"
                    >
                      {copiedCmd ? (
                        <>
                          <Check className="w-3.5 h-3.5 text-emerald-600" />
                          <span className="text-emerald-700">已复制</span>
                        </>
                      ) : (
                        <>
                          <Copy className="w-3.5 h-3.5" />
                          <span>复制</span>
                        </>
                      )}
                    </button>
                  </div>
                )}
              </div>
            </div>
          )
        )}

        {/* Detected Local Offline Bundle 1-Click Shortcut */}
        {localManifest && (
          <div className="w-full max-w-lg rounded-xl border border-[#CFE0FA] bg-[#F3F8FF] px-3.5 py-3 mb-3.5 flex items-center justify-between gap-3 text-left">
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5 text-[12px] font-semibold text-[#1C4D99]">
                <HardDrive className="w-3.5 h-3.5 text-[#2683F5] shrink-0" />
                <span>已检测到本机离线副本</span>
              </div>
              <div className="text-[11.5px] text-[#45638D] truncate mt-0.5 tabular-nums">
                {localManifest.messages.toLocaleString()} 条消息 · {localManifest.mediaCount.toLocaleString()} 项媒体
                {localManifest.updatedAtText ? ` · 更新于 ${localManifest.updatedAtText}` : ""}
              </div>
            </div>
            <button
              type="button"
              onClick={onLoadLocalOffline}
              disabled={switchingOffline}
              className="h-8 px-3 rounded-[7px] bg-[#2683F5] hover:bg-[#1A73E8] disabled:bg-[#93C0FA] text-white text-[12px] font-medium shrink-0 inline-flex items-center gap-1.5 shadow-2xs transition cursor-pointer disabled:cursor-default"
            >
              {switchingOffline && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
              <span>{switchingOffline ? "加载中…" : "直接加载本机离线副本"}</span>
            </button>
          </div>
        )}

        {/* Secondary Reconnect CTA + Open Existing Offline Bundle */}
        <div className="flex flex-wrap items-center justify-center gap-2.5">
          <button
            type="button"
            onClick={onRefresh}
            disabled={refreshing || switchingOffline || extractingKeys}
            className={`h-9.5 px-5 rounded-[8px] text-[13px] font-medium inline-flex items-center gap-2 transition cursor-pointer disabled:cursor-default ${
              needsFullDiskAccess || status?.needsKey
                ? "border border-[#D4DCE8] bg-white hover:bg-[#F5F8FC] hover:border-[#BAC8DC] disabled:opacity-55 text-[#1F2329]"
                : "bg-[#2683F5] hover:bg-[#1A73E8] disabled:bg-[#93C0FA] text-white shadow-xs"
            }`}
          >
            <RefreshCw className={`w-4 h-4 ${refreshing ? "animate-spin" : ""}`} />
            <span>{refreshing ? "正在检测连接…" : "重新检测连接"}</span>
          </button>

          <button
            type="button"
            onClick={onOpenOfflineBundle}
            disabled={switchingOffline || refreshing || extractingKeys}
            className="h-9.5 px-5 rounded-[8px] border border-[#D4DCE8] bg-white hover:bg-[#F5F8FC] hover:border-[#BAC8DC] disabled:opacity-55 text-[#1F2329] text-[13px] font-medium inline-flex items-center gap-2 transition cursor-pointer disabled:cursor-default"
          >
            {switchingOffline ? (
              <Loader2 className="w-4 h-4 animate-spin text-[#2683F5]" />
            ) : (
              <HardDriveDownload className="w-4 h-4 text-[#2683F5]" />
            )}
            <span>打开已有离线副本</span>
          </button>
        </div>
      </div>

      {/* Subtle Footer Utilities + Author Attribution */}
      <div className="pt-2 pb-5 shrink-0 flex flex-col items-center gap-2.5">
        <div className="flex items-center justify-center gap-3">
          <button
            type="button"
            onClick={onOpenContainerDir}
            className="px-3.5 py-1.5 rounded-full border border-[#E6EBF2] hover:border-[#CBD6E6] bg-[#FAFBFD] hover:bg-[#F2F5FA] text-[12px] text-[#646A73] hover:text-[#1F2329] inline-flex items-center gap-1.5 transition cursor-pointer"
          >
            <FolderOpen className="w-3.5 h-3.5" />
            <span>查看行云目录</span>
          </button>
          <button
            type="button"
            onClick={onOpenGlimmer}
            className="px-3.5 py-1.5 rounded-full border border-[#E6EBF2] hover:border-[#CBD6E6] bg-[#FAFBFD] hover:bg-[#F2F5FA] text-[12px] text-[#646A73] hover:text-[#1F2329] inline-flex items-center gap-1.5 transition cursor-pointer"
          >
            <BarChart3 className="w-3.5 h-3.5" />
            <span>预览拾光</span>
          </button>
          <button
            type="button"
            onClick={onOpenAbout}
            className="px-3.5 py-1.5 rounded-full border border-[#E6EBF2] hover:border-[#CBD6E6] bg-[#FAFBFD] hover:bg-[#F2F5FA] text-[12px] text-[#646A73] hover:text-[#1F2329] inline-flex items-center gap-1.5 transition cursor-pointer"
          >
            <Info className="w-3.5 h-3.5" />
            <span>关于 {APP_REPO_NAME}</span>
          </button>
        </div>
        <div className="text-[11px] text-[#98A1AE] select-text">
          {APP_REPO_NAME} · 作者：{APP_AUTHOR} ({APP_AUTHOR_EMAIL}) ·{" "}
          <a
            href={APP_REPO_URL}
            target="_blank"
            rel="noopener noreferrer"
            className="text-[#6D8AB8] hover:text-[#2683F5] hover:underline transition"
          >
            {APP_REPO_DISPLAY}
          </a>{" "}
          · {APP_DISCLAIMER_ZH}
        </div>
      </div>
    </main>
  );
}
