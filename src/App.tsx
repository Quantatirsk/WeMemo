import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  Check,
  FileOutput,
  FolderOpen,
  Info,
  Loader2,
  Menu,
  RefreshCw,
  ShieldCheck,
  X,
} from "lucide-react";
import { AnimatePresence, motion } from "motion/react";

import {
  ArchiveService,
  DesktopShell,
  events,
  SessionService,
  type AppStatus,
  type ContextBinding,
  type ConvSummary,
  type FilterMeta,
  type MacPermissionsStatus,
  type OpenExportProgress,
} from "./mygo";
import { bumpMessageWindowCacheGen } from "./lib/chatWindowController";
import { hasId } from "./lib/format";
import { preloadKGStatus, setActiveKGProfile } from "./lib/kgStatusCache";
import { useLatestSeq } from "./lib/latestSeq";
import type { LightboxTarget, PreviewTarget } from "./lib/previewTypes";
import {
  useWorkspaceNav,
  WORKSPACE_ORDER,
  workspaceNavStore,
  type JumpToChatOptions,
} from "./lib/workspaceNavStore";
import {
  AboutModal,
  APP_AUTHOR,
  APP_AUTHOR_EMAIL,
  APP_REPO_NAME,
} from "./components/AboutModal";
import { Avatar } from "./components/Avatar";
import { ChatStage, type KnowledgeReturnBanner } from "./components/ChatStage";
import { ContactsView } from "./components/ContactsView";
import { FavoritesView } from "./components/FavoritesView";
import { GroupInspector } from "./components/GroupInspector";
import { MediaLightbox } from "./components/MediaLightbox";
import { MessagesSidebar, type MessagesSidebarHandle } from "./components/MessagesSidebar";
import { OnboardingStage } from "./components/OnboardingStage";
import { OpenExportModal } from "./components/OpenExportModal";
import { TrafficLights } from "./components/TrafficLights";
import { UserProfileModal } from "./components/UserProfileModal";
import {
  PreviewPanelFallback,
  RailButton,
  WeComAssistantIcon,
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
const AssistantView = lazy(() =>
  import("./components/assistant/AssistantView").then((m) => ({ default: m.AssistantView })),
);
const CopilotDrawer = lazy(() =>
  import("./components/assistant/CopilotDrawer").then((m) => ({ default: m.CopilotDrawer })),
);

interface ToastState {
  id: number;
  tone: "ok" | "info" | "warn" | "err";
  text: string;
  actionLabel?: string;
  onAction?: () => void;
}

export function App() {
  const nav = useWorkspaceNav();
  const [status, setStatus] = useState<AppStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [refreshNonce, setRefreshNonce] = useState(0);
  const [globalFilterMeta, setGlobalFilterMeta] = useState<FilterMeta>({ years: [], senders: [] });
  const [moreMenuOpen, setMoreMenuOpen] = useState(false);
  const [openExportProgress, setOpenExportProgress] = useState<OpenExportProgress | null>(null);
  const [macPerms, setMacPerms] = useState<MacPermissionsStatus | null>(null);
  const [toast, setToast] = useState<ToastState | null>(null);

  const sidebarRef = useRef<MessagesSidebarHandle | null>(null);
  const moreMenuRef = useRef<HTMLDivElement>(null);
  const statusSeq = useLatestSeq();
  const toastIdRef = useRef(0);
  const refreshingRef = useRef(false);
  refreshingRef.current = refreshing;
  const prevFdaStateRef = useRef<string | undefined>(undefined);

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
      const next = await DesktopShell.getMacPermissions();
      prevFdaStateRef.current = next.fullDiskAccess;
      setMacPerms(next);
      return next;
    } catch {
      return null;
    }
  }, []);

  const loadStatus = useCallback(async () => {
    const ticket = statusSeq.next();
    try {
      const [next] = await Promise.all([SessionService.getAppStatus(), loadMacPermissions()]);
      if (!ticket.isCurrent()) return null;
      setStatus(next);
      return next;
    } catch {
      return null;
    } finally {
      if (ticket.isCurrent()) setLoading(false);
    }
  }, [loadMacPermissions, statusSeq]);

  // Initial status fetch + hydrate any in-flight/last open data export state.
  useEffect(() => {
    void loadStatus();
    void SessionService.openExportState()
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
  const isGlimmerActive = needsOnboarding
    ? nav.onboardingGlimmerOpen
    : nav.workspace === "knowledge" && nav.knowledgeViewMode === "glimmer";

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

  // Load global date/sender filter metadata once ready and whenever data refreshes.
  useEffect(() => {
    if (!isReady) return;
    let alive = true;
    void ArchiveService.getGlobalFilterMeta()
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

  const jumpToChat = useCallback(
    (convLid: string, msgLid?: string, opts?: Omit<JumpToChatOptions, "knownConvs">) =>
      workspaceNavStore.jumpToChat(convLid, msgLid, {
        ...opts,
        knownConvs: sidebarRef.current?.getConversations(),
      }),
    [],
  );

  const handleJumpToMessage = useCallback(
    (convLid: string, msgLid: string) => {
      void jumpToChat(convLid, msgLid);
    },
    [jumpToChat],
  );

  const handleRefreshLive = useCallback(
    async (fromOnboarding = false) => {
      if (refreshingRef.current) return;
      refreshingRef.current = true;
      setRefreshing(true);
      try {
        const res = await SessionService.refreshLive();
        const freshStatus = await loadStatus();
        setRefreshNonce((n) => n + 1);
        if (freshStatus?.ready && !freshStatus.needsKey) {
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
        refreshingRef.current = false;
        setRefreshing(false);
      }
    },
    [loadStatus, showToast],
  );

  const handleKeysExtracted = useCallback(async () => {
    const fresh = await loadStatus();
    setRefreshNonce((n) => n + 1);
    return fresh;
  }, [loadStatus]);

  const handleOpenContainerDir = useCallback(async () => {
    try {
      await SessionService.openWeComContainerDir();
    } catch (e) {
      showToast("err", e instanceof Error ? e.message : String(e));
    }
  }, [showToast]);

  const handleGuideFullDiskAccess = useCallback(async () => {
    try {
      await DesktopShell.guideFullDiskAccess();
      showToast(
        "info",
        "已打开系统设置与中文浮窗：进入「完全磁盘访问权限」→ 点左下角「+」→ 将浮窗中的「企微拾光」拖进访达选框即可",
      );
    } catch (e) {
      showToast("err", e instanceof Error ? e.message : "打开系统设置授权引导失败");
    }
  }, [showToast]);

  // Always open files with the OS default application.
  const handlePreviewFile = useCallback(
    (target: PreviewTarget) => {
      if (target.localPath) {
        void SessionService.openLocalFile(target.localPath).catch((e) => {
          showToast("err", e instanceof Error ? e.message : "调用系统默认程序打开失败");
        });
      } else {
        showToast("warn", "原文件未缓存到本地，无法打开");
      }
    },
    [showToast],
  );

  // Subscribe ONCE to global Go->JS IPC events (never tears down on sidebar search/tab keystrokes).
  useEffect(() => {
    const offPerms = events.permissionsChanged.on((next) => {
      const prev = prevFdaStateRef.current;
      prevFdaStateRef.current = next.fullDiskAccess;
      setMacPerms(next);
      if (next.fullDiskAccess === "granted" && prev !== "granted") {
        void handleRefreshLive(true);
      }
    });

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
    });

    const offJump = events.navJump.on((target) => {
      if (!target || !hasId(target.convLid)) return;
      sidebarRef.current?.clearSearch();
      void jumpToChat(target.convLid, hasId(target.msgLid) ? target.msgLid : "");
    });

    const offOpenExport = events.openexportProgress.on((prog) => {
      if (!prog) return;
      setOpenExportProgress(prog);
      if (prog.stage === "done") {
        showToast("ok", `离线归档已导出 (${prog.messageCount.toLocaleString()} 条消息)`, {
          label: "打开目录",
          onClick: () => {
            if (prog.outputDir) {
              void SessionService.openExportedPath(prog.outputDir, false);
            }
          },
        });
      } else if (prog.stage === "error") {
        showToast("err", prog.error || prog.detail || "离线归档导出失败");
      }
    });

    return () => {
      offPerms();
      offLive();
      offJump();
      offOpenExport();
    };
  }, [handleRefreshLive, jumpToChat, showToast]);

  // Refresh client status on window focus.
  useEffect(() => {
    const onFocus = () => {
      void loadStatus();
    };
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [loadStatus]);

  // Global macOS desktop keyboard shortcuts (⌘Y, ⌘R, ⌘1..5, ⌘K, Escape).
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const mod = e.metaKey || e.ctrlKey;

      if (e.key === "Escape") {
        if (workspaceNavStore.handleEscape(isGlimmerActive)) {
          e.preventDefault();
        }
        return;
      }

      if (!mod || e.altKey) return;
      const lower = e.key.toLowerCase();

      if (lower === "y") {
        e.preventDefault();
        workspaceNavStore.toggleGlimmer(needsOnboarding);
        return;
      }

      if (isGlimmerActive) return;

      if (lower === "r") {
        e.preventDefault();
        void handleRefreshLive(needsOnboarding);
        return;
      }

      if (!isReady) return;

      if (lower === "k" && nav.workspace === "messages") {
        e.preventDefault();
        sidebarRef.current?.focusSearch();
        return;
      }

      if (!e.shiftKey && e.key >= "1" && e.key <= "5") {
        const targetWs = WORKSPACE_ORDER[Number(e.key) - 1];
        if (targetWs) {
          e.preventDefault();
          workspaceNavStore.setWorkspace(targetWs);
        }
      }
    };

    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [isReady, needsOnboarding, nav.workspace, isGlimmerActive, handleRefreshLive]);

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

  const chatReturnBanner = useMemo<KnowledgeReturnBanner | null>(() => {
    if (!nav.knowledgeReturn) return null;
    return {
      origin: nav.knowledgeReturn.origin,
      anchorConvLid: nav.knowledgeReturn.convLid,
      anchorMsgLid: nav.knowledgeReturn.msgLid,
      onReturn: () => workspaceNavStore.returnToOrigin(),
      onDismiss: () => workspaceNavStore.dismissKnowledgeReturn(),
    };
  }, [nav.knowledgeReturn]);

  const chatCopilotDefaultBinding = useMemo<ContextBinding | null>(
    () =>
      nav.activeConv
        ? {
            kind: "conv",
            id: nav.activeConv.lid,
            convLid: nav.activeConv.lid,
            label: nav.activeConv.title,
            meta: nav.activeConv.category === "group" ? "群聊" : "单聊",
          }
        : null,
    [nav.activeConv?.lid, nav.activeConv?.title, nav.activeConv?.category],
  );

  const handleSelectConv = useCallback((conv: ConvSummary) => {
    workspaceNavStore.selectConversation(conv);
  }, []);

  const handleSyncActiveConv = useCallback((conv: ConvSummary) => {
    workspaceNavStore.syncActiveConversation(conv);
  }, []);

  const handleSelectUser = useCallback((uid: string) => {
    workspaceNavStore.setProfileUid(uid);
  }, []);

  const handleOpenLightbox = useCallback((target: LightboxTarget) => {
    workspaceNavStore.setLightboxTarget(target);
  }, []);

  const handlePromoteToAssistant = useCallback((threadId: string) => {
    workspaceNavStore.promoteToAssistant(threadId);
  }, []);

  const handleOpenGlimmer = useCallback(() => {
    setMoreMenuOpen(false);
    workspaceNavStore.openGlimmer(needsOnboarding);
  }, [needsOnboarding]);

  const counts = status?.counts;
  const clientRunning = Boolean(status?.client.running);
  const clientLoggedIn = Boolean(status?.client.loggedIn);

  const railTooltips = useMemo(
    () => ({
      messages: counts
        ? `消息 · ${counts.conversations.toLocaleString()} 个会话 · ${counts.messages.toLocaleString()} 条消息 (⌘1)`
        : "消息 (⌘1)",
      contacts: counts
        ? `通讯录 · ${counts.users.toLocaleString()} 位同事 · ${counts.departments.toLocaleString()} 个部门 (⌘2)`
        : "通讯录 (⌘2)",
      favorites: counts ? `收藏 · ${counts.favorites.toLocaleString()} 条收藏 (⌘3)` : "收藏 (⌘3)",
      knowledge: "拾光印记与多维洞察 (⌘5)",
      assistant: "拾光智能助手 · 本地只读问答 (⌘4)",
    }),
    [counts],
  );

  const refreshTooltip = useMemo(() => {
    const stateText = clientLoggedIn
      ? "三峡行云运行中（已登录 · 每 30 秒后台静默同步）"
      : clientRunning
        ? "三峡行云运行中（待登录）"
        : "离线直读本地镜像";
    const timePart = status?.lastRefreshText ? ` · 上次刷新 ${status.lastRefreshText}` : "";
    return `立即刷新 (⌘R)\n${stateText}${timePart}`;
  }, [clientLoggedIn, clientRunning, status?.lastRefreshText]);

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
          onRefreshLive={() => void handleRefreshLive(true)}
          onStatusRefresh={loadStatus}
          onKeysExtracted={handleKeysExtracted}
          onOpenGlimmer={handleOpenGlimmer}
          onOpenAbout={() => workspaceNavStore.setAboutModalOpen(true)}
          onNotify={showToast}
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
                  onClick={() => workspaceNavStore.setProfileUid(status.selfUser!.uid)}
                />
              </div>
            )}

            {/* 3 Core Native Workspaces */}
            <div className="w-full px-1.5 flex flex-col items-center gap-1.5 no-drag">
              <RailButton
                active={nav.workspace === "messages"}
                label="消息"
                title={railTooltips.messages}
                icon={<WeComMsgIcon />}
                onClick={() => workspaceNavStore.setWorkspace("messages")}
              />
              <RailButton
                active={nav.workspace === "contacts"}
                label="通讯录"
                title={railTooltips.contacts}
                icon={<WeComContactsIcon />}
                onClick={() => workspaceNavStore.setWorkspace("contacts")}
              />
              <RailButton
                active={nav.workspace === "favorites"}
                label="收藏"
                title={railTooltips.favorites}
                icon={<WeComFavoritesIcon />}
                onClick={() => workspaceNavStore.setWorkspace("favorites")}
              />
            </div>

            <div className="flex-1" />

            {/* Bottom-Anchored Assistant (助手) & Glimmer (拾光) Entries */}
            <div className="relative w-full px-1.5 flex flex-col items-center gap-1.5 no-drag">
              <RailButton
                active={nav.workspace === "assistant"}
                label="助手"
                title={railTooltips.assistant}
                icon={<WeComAssistantIcon />}
                onClick={() => workspaceNavStore.setWorkspace("assistant")}
              />
              <RailButton
                active={nav.workspace === "knowledge"}
                label="拾光"
                title={railTooltips.knowledge}
                icon={<WeComInsightsIcon />}
                onClick={() => workspaceNavStore.setWorkspace("knowledge")}
              />
            </div>

            <div className="w-7 h-px bg-[#D5DEE9] my-2 shrink-0 no-drag" />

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
                        <span className="truncate">{refreshing ? "正在刷新…" : "立即刷新"}</span>
                      </span>
                      <span className="text-[10.5px] text-[#98A1AE] shrink-0">⌘R</span>
                    </button>

                    <button
                      type="button"
                      onClick={() => {
                        setMoreMenuOpen(false);
                        workspaceNavStore.setOpenExportModalOpen(true);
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
                        <span className="truncate">数据导出</span>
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
                        <span className="truncate">数据目录</span>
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
                        workspaceNavStore.setAboutModalOpen(true);
                      }}
                      className="w-full px-2.5 py-2 rounded-[7px] flex items-center justify-between gap-2 text-[12.5px] text-[#1F2329] hover:bg-[#F3F6FA] transition cursor-pointer"
                    >
                      <span className="inline-flex items-center gap-2.5 min-w-0">
                        <Info className="w-[15px] h-[15px] text-[#5C6470] shrink-0" strokeWidth={1.85} />
                        <span className="truncate">关于 {APP_REPO_NAME}</span>
                      </span>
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
            {nav.workspace === "messages" ? (
              <div className="flex-1 min-w-0 h-full flex overflow-hidden">
                <MessagesSidebar
                  ref={sidebarRef}
                  isReady={isReady}
                  activeConv={nav.activeConv}
                  refreshNonce={refreshNonce}
                  globalFilterMeta={globalFilterMeta}
                  onSelectConv={handleSelectConv}
                  onSyncActiveConv={handleSyncActiveConv}
                  onJumpToMessage={handleJumpToMessage}
                />

                {/* Right Chat Area: ChatStage + Optional 320px GroupInspector / CopilotDrawer */}
                <div className="flex-1 min-w-0 h-full flex overflow-hidden">
                  <div className="flex-1 min-w-0 h-full">
                    <ChatStage
                      conv={nav.activeConv}
                      jumpTarget={nav.jumpTarget}
                      returnBanner={chatReturnBanner}
                      refreshNonce={refreshNonce}
                      inspectorOpen={nav.inspectorOpen}
                      copilotOpen={nav.chatCopilotOpen}
                      showMembersRail={Boolean(
                        nav.activeConv &&
                          nav.activeConv.category === "group" &&
                          !nav.inspectorOpen &&
                          !nav.chatCopilotOpen,
                      )}
                      onToggleInspector={() => workspaceNavStore.toggleInspector()}
                      onToggleCopilot={() => workspaceNavStore.toggleChatCopilot()}
                      onSelectUser={handleSelectUser}
                      onJumpToMessage={handleJumpToMessage}
                      onPreviewFile={handlePreviewFile}
                      onOpenLightbox={handleOpenLightbox}
                    />
                  </div>

                  {nav.inspectorOpen && nav.activeConv && (
                    <aside className="w-[320px] shrink-0 h-full border-l border-[#E6EAF0] bg-white overflow-hidden">
                      <GroupInspector
                        convLid={nav.activeConv.lid}
                        onClose={() => workspaceNavStore.closeInspector()}
                        onSelectUser={handleSelectUser}
                        onJumpToMessage={handleJumpToMessage}
                        onPreviewFile={handlePreviewFile}
                        onOpenLightbox={handleOpenLightbox}
                      />
                    </aside>
                  )}

                  {nav.chatCopilotOpen && (
                    <Suspense
                      fallback={
                        <div className="w-[372px] max-w-[44vw] shrink-0 border-l border-[#E6EAF0] bg-white" />
                      }
                    >
                      <CopilotDrawer
                        slot="chatCopilot"
                        open={nav.chatCopilotOpen}
                        defaultBinding={chatCopilotDefaultBinding}
                        onClose={() => workspaceNavStore.closeChatCopilot()}
                        onPromoteToFull={handlePromoteToAssistant}
                        onOpenKnowledge={() => workspaceNavStore.openKnowledgeGraph()}
                        onCitationClick={(cite) => {
                          if (cite.convLid && cite.msgLid) {
                            handleJumpToMessage(cite.convLid, cite.msgLid);
                          }
                        }}
                      />
                    </Suspense>
                  )}
                </div>
              </div>
            ) : nav.workspace !== "knowledge" && nav.workspace !== "assistant" ? (
              /* Secondary Workspaces (Contacts / Favorites) */
              <div className="flex-1 min-w-0 h-full">
                <motion.div
                  key={nav.workspace}
                  initial={{ opacity: 0 }}
                  animate={{ opacity: 1 }}
                  transition={{ duration: 0.14 }}
                  className="h-full w-full overflow-hidden"
                >
                  {nav.workspace === "contacts" && (
                    <ContactsView
                      onJumpToChat={(convLid: string, msgLid?: string) => void jumpToChat(convLid, msgLid)}
                      onSelectUser={handleSelectUser}
                    />
                  )}
                  {nav.workspace === "favorites" && (
                    <FavoritesView
                      onPreviewFile={handlePreviewFile}
                      onOpenLightbox={handleOpenLightbox}
                      onJumpToMessage={handleJumpToMessage}
                      onSelectUser={handleSelectUser}
                    />
                  )}
                </motion.div>
              </div>
            ) : null}

            {/* Persistent Knowledge Workspace */}
            {nav.knowledgeMounted && (
              <div
                className={
                  nav.workspace === "knowledge"
                    ? "flex-1 min-w-0 h-full overflow-hidden"
                    : "hidden"
                }
              >
                <Suspense fallback={<PreviewPanelFallback />}>
                  <KnowledgeView
                    active={nav.workspace === "knowledge" && nav.knowledgeViewMode === "graph"}
                    fallbackYears={globalFilterMeta.years}
                    onJumpToMessage={(convLid, msgLid) => {
                      void jumpToChat(convLid, msgLid, { returnOrigin: "graph" });
                    }}
                    onPreviewFile={handlePreviewFile}
                    onOpenLightbox={handleOpenLightbox}
                    onSelectUser={handleSelectUser}
                    onOpenGlimmer={handleOpenGlimmer}
                    onPromoteAssistantThread={handlePromoteToAssistant}
                  />
                </Suspense>
              </div>
            )}

            {/* Persistent Assistant Workspace */}
            {nav.assistantMounted && (
              <div
                className={
                  nav.workspace === "assistant"
                    ? "flex-1 min-w-0 h-full overflow-hidden"
                    : "hidden"
                }
              >
                <Suspense fallback={<PreviewPanelFallback />}>
                  <AssistantView
                    active={nav.workspace === "assistant"}
                    onOpenKnowledge={() => workspaceNavStore.openKnowledgeGraph()}
                    onJumpToMessage={(convLid, msgLid, threadId) => {
                      void jumpToChat(convLid, msgLid, {
                        returnOrigin: "assistant",
                        threadId,
                        openCopilot: true,
                      });
                    }}
                  />
                </Suspense>
              </div>
            )}
          </div>
        </>
      )}

      {/* Global About & Author Info Modal */}
      <AboutModal
        open={nav.aboutModalOpen}
        onClose={() => workspaceNavStore.setAboutModalOpen(false)}
      />

      {/* Global Open Data & Offline HTML Viewer Export Modal */}
      <OpenExportModal
        open={nav.openExportModalOpen}
        progress={openExportProgress}
        onClose={() => workspaceNavStore.setOpenExportModalOpen(false)}
        onNotify={showToast}
      />

      {/* Global Colleague Profile Modal */}
      <UserProfileModal
        uid={nav.profileUid}
        onClose={() => workspaceNavStore.setProfileUid(null)}
        onJumpToChat={(convLid: string, msgLid?: string) => {
          void jumpToChat(convLid, msgLid, {
            returnOrigin: nav.workspace === "knowledge" ? nav.knowledgeViewMode : undefined,
          });
        }}
      />

      {/* Global Fullscreen Media Lightbox */}
      <MediaLightbox
        target={nav.lightboxTarget}
        onClose={() => workspaceNavStore.setLightboxTarget(null)}
      />

      {/* In-Window Glimmer (拾光年鉴) View */}
      {nav.glimmerMounted && (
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
              backLabel={needsOnboarding ? "返回引导页" : "返回拾光印记"}
              onBack={() => workspaceNavStore.closeGlimmer()}
              onJumpToChat={(convLid, msgLid) => {
                void jumpToChat(convLid, msgLid, {
                  returnOrigin: needsOnboarding ? undefined : "glimmer",
                });
              }}
              onOpenKnowledge={() => workspaceNavStore.openKnowledgeGraph()}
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
