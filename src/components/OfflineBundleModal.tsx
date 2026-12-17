import { useCallback, useEffect, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  AlertCircle,
  ArrowLeftRight,
  Check,
  CheckCircle2,
  FolderOpen,
  HardDrive,
  HardDriveDownload,
  Loader2,
  Radio,
  X,
} from "lucide-react";

import {
  NativeService,
  type AppStatus,
  type ExportProgress,
  type Manifest,
} from "../mygo";
import { formatBytes } from "../lib/format";
import { useDataSourceActions } from "../lib/useDataSourceActions";

export interface OfflineBundleModalProps {
  open: boolean;
  status: AppStatus | null;
  exportProgress: ExportProgress | null;
  onClose: () => void;
  onStatusChanged: (next: AppStatus) => void;
  onNotify: (tone: "ok" | "info" | "warn" | "err", text: string) => void;
}

function formatElapsed(ms?: number): string {
  if (!ms || ms <= 0) return "";
  if (ms < 1000) return `${ms}ms`;
  const sec = ms / 1000;
  if (sec < 60) return `${sec.toFixed(1)}s`;
  const mins = Math.floor(sec / 60);
  const rem = Math.round(sec % 60);
  return rem > 0 ? `${mins}分${rem}秒` : `${mins}分钟`;
}

function errMsg(e: unknown, fallback: string): string {
  if (e instanceof Error && e.message) return e.message;
  const s = typeof e === "string" ? e.trim() : "";
  return s || fallback;
}

export function OfflineBundleModal({
  open,
  status,
  exportProgress,
  onClose,
  onStatusChanged,
  onNotify,
}: OfflineBundleModalProps) {
  const defaultDir =
    status?.lastExportDir || status?.defaultOfflineDir || status?.offlineBundleDir || "";

  const [targetDir, setTargetDir] = useState(defaultDir);
  const [includeLargeFiles, setIncludeLargeFiles] = useState(true);
  const [skipNetworkAvatars, setSkipNetworkAvatars] = useState(false);
  const [existingManifest, setExistingManifest] = useState<Manifest | null>(null);
  const [inspecting, setInspecting] = useState(false);
  const [startingExport, setStartingExport] = useState(false);
  const [cancelingExport, setCancelingExport] = useState(false);

  const inspectSeqRef = useRef(0);

  const isOfflineMode = status?.dataSourceMode === "offline";
  const activeProgress = exportProgress ?? status?.exportProgress ?? null;
  const progressStage = activeProgress?.stage || "";
  const isTerminalStage =
    progressStage === "done" || progressStage === "error" || progressStage === "canceled";
  const isExporting = Boolean(
    startingExport ||
      status?.exportingOffline ||
      (activeProgress && progressStage !== "" && !isTerminalStage),
  );
  const {
    switching,
    pickingDir,
    setPickingDir,
    switchToLive: handleSwitchToLive,
    switchToOffline: handleSwitchToOffline,
    pickAndSwitchOffline,
  } = useDataSourceActions({
    disabled: isExporting,
    onStatusChanged,
    onNotify,
    onAfterOfflineSwitch: onClose,
  });
  const showProgressBlock = Boolean(isExporting || (activeProgress && isTerminalStage));
  const liveReady = Boolean(!isOfflineMode && status?.ready && !status?.needsKey);
  const canClose = !switching;

  // Initialize targetDir when modal opens or defaultDir becomes available
  useEffect(() => {
    if (!open) return;
    setTargetDir((prev) => {
      if (prev.trim()) return prev;
      return status?.lastExportDir || status?.defaultOfflineDir || status?.offlineBundleDir || "";
    });
  }, [open, status?.lastExportDir, status?.defaultOfflineDir, status?.offlineBundleDir]);

  // Auto-inspect targetDir whenever it changes or an export finishes
  useEffect(() => {
    if (!open) return;
    const dir = targetDir.trim();
    if (!dir) {
      setExistingManifest(null);
      setInspecting(false);
      return;
    }

    const seq = ++inspectSeqRef.current;
    setInspecting(true);
    void NativeService.inspectOfflineBundle(dir)
      .then((manifest) => {
        if (seq !== inspectSeqRef.current) return;
        setExistingManifest(manifest ?? null);
      })
      .catch(() => {
        if (seq !== inspectSeqRef.current) return;
        setExistingManifest(null);
      })
      .finally(() => {
        if (seq === inspectSeqRef.current) {
          setInspecting(false);
        }
      });
  }, [open, targetDir, progressStage]);

  // Escape key closes modal unless actively switching data sources
  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        if (canClose) onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, canClose, onClose]);

  const handlePickExportDir = useCallback(async () => {
    if (pickingDir || isExporting || switching || isOfflineMode) return;
    setPickingDir(true);
    try {
      const picked = await NativeService.pickOfflineDirectory("export");
      if (picked && picked.trim()) {
        setTargetDir(picked.trim());
      }
    } catch (e) {
      onNotify("err", errMsg(e, "打开目录选择器失败"));
    } finally {
      setPickingDir(false);
    }
  }, [pickingDir, isExporting, switching, isOfflineMode, onNotify]);

  const handleStartExport = useCallback(async () => {
    const dir = targetDir.trim();
    if (!dir || isExporting || switching || isOfflineMode || !liveReady) return;
    setStartingExport(true);
    try {
      await NativeService.startOfflineExport({
        targetDir: dir,
        includeLargeFiles,
        skipNetworkAvatars,
      });
    } catch (e) {
      onNotify("err", errMsg(e, "启动离线副本导出失败"));
    } finally {
      setStartingExport(false);
    }
  }, [targetDir, includeLargeFiles, skipNetworkAvatars, isExporting, switching, isOfflineMode, liveReady, onNotify]);

  const handleCancelExport = useCallback(async () => {
    if (cancelingExport) return;
    setCancelingExport(true);
    try {
      await NativeService.cancelOfflineExport();
    } catch (e) {
      onNotify("err", errMsg(e, "取消导出失败"));
    } finally {
      setCancelingExport(false);
    }
  }, [cancelingExport, onNotify]);

  const handleOpenBundleDir = useCallback(
    async (dir: string) => {
      try {
        await NativeService.openOfflineBundleDir(dir);
      } catch (e) {
        onNotify("err", errMsg(e, "无法打开离线副本目录"));
      }
    },
    [onNotify],
  );

  const handlePickAndMountOffline = useCallback(
    () => pickAndSwitchOffline("已挂载离线数据副本"),
    [pickAndSwitchOffline],
  );

  const percent = Math.max(0, Math.min(100, Math.round(activeProgress?.percent ?? 0)));
  const doneBundleDir = activeProgress?.bundleDir || targetDir;
  const alreadyMountedDoneDir = Boolean(
    isOfflineMode &&
      status?.offlineBundleDir &&
      doneBundleDir &&
      status.offlineBundleDir === doneBundleDir,
  );
  const activeManifest = isOfflineMode ? status?.offlineManifest : null;

  return (
    <AnimatePresence>
      {open && (
        <motion.div
          key="offline-bundle-backdrop"
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: 0.15, ease: "easeOut" }}
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/32 backdrop-blur-[2px] p-4"
          onClick={() => {
            if (canClose) onClose();
          }}
        >
          <motion.div
            key="offline-bundle-card"
            initial={{ opacity: 0, scale: 0.96, y: 8 }}
            animate={{ opacity: 1, scale: 1, y: 0 }}
            exit={{ opacity: 0, scale: 0.96, y: 6 }}
            transition={{ duration: 0.17, ease: [0.22, 1, 0.36, 1] }}
            onClick={(e) => e.stopPropagation()}
            className="w-[540px] max-w-[94vw] max-h-[88vh] flex flex-col rounded-[14px] bg-white border border-[#E5E8EE] shadow-[0_24px_60px_rgba(15,23,42,0.22)] overflow-hidden"
          >
            {/* Header */}
            <div className="relative px-5 pt-4 pb-3.5 bg-gradient-to-b from-[#F7FAFF] to-white border-b border-[#EDF0F5] shrink-0">
              <div className="flex items-start gap-3 pr-8">
                <div className="w-8 h-8 rounded-[9px] bg-[#EBF3FE] text-[#2683F5] flex items-center justify-center shrink-0 mt-0.5">
                  <HardDriveDownload className="w-[17px] h-[17px]" strokeWidth={2} />
                </div>
                <div className="min-w-0">
                  <h2 className="text-[15.5px] font-semibold text-[#1F2329] leading-snug">
                    离线数据副本
                  </h2>
                  <p className="text-[12px] text-[#6E7684] leading-relaxed mt-0.5">
                    生成跨平台明文副本（macOS / Windows / Linux 通用），脱离行云登录与联网亦可永久查看
                  </p>
                </div>
              </div>

              <button
                type="button"
                onClick={onClose}
                disabled={!canClose}
                title={canClose ? "关闭 (Esc)" : "正在切换数据源…"}
                aria-label="关闭"
                className="absolute top-3.5 right-3.5 w-7 h-7 rounded-full flex items-center justify-center text-[#8F959E] hover:text-[#1F2329] hover:bg-black/[0.05] disabled:opacity-40 disabled:cursor-not-allowed transition cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            {/* Scrollable Content */}
            <div className="flex-1 overflow-y-auto thin-scroll px-5 py-4 space-y-4">
              {/* Current Data Source Status Bar */}
              {isOfflineMode ? (
                <div className="rounded-[10px] border border-[#CFE0FA] bg-[#F2F7FF] p-3.5 space-y-2">
                  <div className="flex items-center justify-between gap-2 flex-wrap">
                    <div className="inline-flex items-center gap-2 min-w-0">
                      <span className="w-2 h-2 rounded-full bg-[#2683F5] ring-2 ring-[#2683F5]/20 shrink-0" />
                      <span className="text-[12.5px] font-semibold text-[#1C4D99]">
                        当前模式：离线副本只读
                      </span>
                    </div>
                    <div className="flex items-center gap-1.5 shrink-0">
                      <button
                        type="button"
                        onClick={() => void handleOpenBundleDir(status?.offlineBundleDir || "")}
                        disabled={switching}
                        className="h-[26px] px-2.5 rounded-[6px] border border-[#C9DDF9] bg-white hover:bg-[#EAF2FF] text-[#1D6FD8] text-[11.5px] font-medium inline-flex items-center gap-1 transition cursor-pointer disabled:opacity-50"
                      >
                        <FolderOpen className="w-3 h-3" />
                        <span>打开目录</span>
                      </button>
                      <button
                        type="button"
                        onClick={() => void handleSwitchToLive()}
                        disabled={switching || isExporting}
                        className="h-[26px] px-2.5 rounded-[6px] bg-[#2683F5] hover:bg-[#1A73E8] text-white text-[11.5px] font-medium inline-flex items-center gap-1 transition cursor-pointer disabled:opacity-50"
                      >
                        {switching ? (
                          <Loader2 className="w-3 h-3 animate-spin" />
                        ) : (
                          <ArrowLeftRight className="w-3 h-3" />
                        )}
                        <span>{switching ? "切换中…" : "切回实时直读"}</span>
                      </button>
                    </div>
                  </div>

                  {status?.offlineBundleDir && (
                    <div
                      title={status.offlineBundleDir}
                      className="px-2.5 py-1.5 rounded-[7px] bg-white/80 border border-[#DCE9FC] font-mono text-[11px] text-[#3B557A] truncate select-text"
                    >
                      {status.offlineBundleDir}
                    </div>
                  )}

                  {activeManifest && (
                    <div className="flex items-center gap-x-2 gap-y-1 flex-wrap text-[11.5px] text-[#45638D] tabular-nums">
                      <span>{activeManifest.messages.toLocaleString()} 条消息</span>
                      <span className="text-[#B4C8E6]">·</span>
                      <span>{activeManifest.mediaCount.toLocaleString()} 项媒体</span>
                      <span className="text-[#B4C8E6]">·</span>
                      <span>{activeManifest.avatarCount.toLocaleString()} 个头像</span>
                      {activeManifest.mediaBytes > 0 && (
                        <>
                          <span className="text-[#B4C8E6]">·</span>
                          <span>{formatBytes(activeManifest.mediaBytes)}</span>
                        </>
                      )}
                      {activeManifest.updatedAtText && (
                        <>
                          <span className="text-[#B4C8E6]">·</span>
                          <span>更新于 {activeManifest.updatedAtText}</span>
                        </>
                      )}
                    </div>
                  )}
                </div>
              ) : (
                <div className="rounded-[10px] border border-[#D8EFE2] bg-[#F3FBF6] px-3.5 py-2.5 flex items-center justify-between gap-2">
                  <div className="inline-flex items-center gap-2 min-w-0">
                    <span className="w-2 h-2 rounded-full bg-emerald-500 ring-2 ring-emerald-500/20 shrink-0" />
                    <span className="text-[12.5px] font-medium text-[#1E4631] truncate">
                      当前模式：实时直读本地行云（每 30 秒静默同步）
                    </span>
                  </div>
                  {status?.lastRefreshText && (
                    <span className="text-[11px] text-[#567C67] shrink-0 tabular-nums inline-flex items-center gap-1">
                      <Radio className="w-3 h-3" />
                      <span>{status.lastRefreshText}</span>
                    </span>
                  )}
                </div>
              )}

              {/* Section A: Export / Incremental Update */}
              <section className="rounded-[11px] border border-[#E5E8EE] bg-white p-4 space-y-3.5">
                <div className="flex items-center justify-between gap-2">
                  <h3 className="text-[13.5px] font-semibold text-[#1F2329]">
                    {existingManifest ? "增量更新离线副本" : "一键转为离线副本"}
                  </h3>
                  {isOfflineMode && (
                    <span className="px-2 py-0.5 rounded-full bg-[#F2F4F8] text-[#6E7684] text-[11px] font-medium">
                      切回实时后可更新副本
                    </span>
                  )}
                </div>

                {/* Target Directory Picker Row */}
                <div>
                  <div className="text-[11.5px] font-medium text-[#6E7684] mb-1.5">保存目录</div>
                  <div className="flex items-center gap-2">
                    <div
                      title={targetDir}
                      className={`flex-1 min-w-0 h-[34px] px-2.5 rounded-[8px] border border-[#E5E8EE] bg-[#FAFBFD] flex items-center ${
                        isOfflineMode ? "opacity-65" : ""
                      }`}
                    >
                      <span className="font-mono text-[11.5px] text-[#2C3440] truncate select-text">
                        {targetDir || "尚未指定导出目录"}
                      </span>
                    </div>
                    <button
                      type="button"
                      onClick={() => void handlePickExportDir()}
                      disabled={isOfflineMode || isExporting || switching || pickingDir}
                      className="h-[34px] px-3 rounded-[8px] border border-[#DCE1EA] bg-white hover:bg-[#F4F6FA] hover:border-[#C5CFDF] text-[12px] font-medium text-[#374151] shrink-0 transition cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
                    >
                      {pickingDir ? "选择中…" : "更改位置"}
                    </button>
                  </div>

                  {/* Existing Bundle Inspection Meta Strip */}
                  {inspecting ? (
                    <div className="mt-2 inline-flex items-center gap-1.5 text-[11px] text-[#8F959E]">
                      <Loader2 className="w-3 h-3 animate-spin text-[#2683F5]" />
                      <span>正在检查目录中是否已有副本…</span>
                    </div>
                  ) : existingManifest ? (
                    <div className="mt-2 rounded-[8px] bg-[#F6F8FC] border border-[#E7ECF4] px-2.5 py-1.5 text-[11.5px] text-[#4E5969] leading-relaxed tabular-nums">
                      已有副本 · 更新于 {existingManifest.updatedAtText || "未知"} ·{" "}
                      {existingManifest.messages.toLocaleString()} 条消息 ·{" "}
                      {existingManifest.mediaCount.toLocaleString()} 项媒体 ·{" "}
                      {existingManifest.avatarCount.toLocaleString()} 个头像
                      {existingManifest.mediaBytes > 0
                        ? ` · ${formatBytes(existingManifest.mediaBytes)}`
                        : ""}
                    </div>
                  ) : null}
                </div>

                {/* 2-Card Mode Selector */}
                <div className="grid grid-cols-2 gap-2.5">
                  <button
                    type="button"
                    disabled={isOfflineMode || isExporting || switching}
                    onClick={() => setIncludeLargeFiles(true)}
                    className={`relative p-3 rounded-[10px] border text-left transition cursor-pointer disabled:opacity-55 disabled:cursor-not-allowed ${
                      includeLargeFiles
                        ? "border-[#2683F5] bg-[#F5F9FF] ring-1 ring-[#2683F5]/20"
                        : "border-[#E5E8EE] bg-white hover:border-[#C7D3E4] hover:bg-[#FAFBFD]"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2 mb-1">
                      <span className="text-[12.5px] font-semibold text-[#1F2329]">
                        完整副本（推荐）
                      </span>
                      <span
                        className={`w-4 h-4 rounded-full flex items-center justify-center shrink-0 transition ${
                          includeLargeFiles
                            ? "bg-[#2683F5] text-white"
                            : "border border-[#D0D7E2] bg-white"
                        }`}
                      >
                        {includeLargeFiles && <Check className="w-2.5 h-2.5" strokeWidth={3} />}
                      </span>
                    </div>
                    <p className="text-[11px] text-[#6E7684] leading-[1.55]">
                      包含全部消息、联系人、收藏、真实头像与聊天文件；macOS 同盘自动写时复制几乎零额外空间。
                    </p>
                  </button>

                  <button
                    type="button"
                    disabled={isOfflineMode || isExporting || switching}
                    onClick={() => setIncludeLargeFiles(false)}
                    className={`relative p-3 rounded-[10px] border text-left transition cursor-pointer disabled:opacity-55 disabled:cursor-not-allowed ${
                      !includeLargeFiles
                        ? "border-[#2683F5] bg-[#F5F9FF] ring-1 ring-[#2683F5]/20"
                        : "border-[#E5E8EE] bg-white hover:border-[#C7D3E4] hover:bg-[#FAFBFD]"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2 mb-1">
                      <span className="text-[12.5px] font-semibold text-[#1F2329]">
                        轻量副本（≤ 20MB）
                      </span>
                      <span
                        className={`w-4 h-4 rounded-full flex items-center justify-center shrink-0 transition ${
                          !includeLargeFiles
                            ? "bg-[#2683F5] text-white"
                            : "border border-[#D0D7E2] bg-white"
                        }`}
                      >
                        {!includeLargeFiles && <Check className="w-2.5 h-2.5" strokeWidth={3} />}
                      </span>
                    </div>
                    <p className="text-[11px] text-[#6E7684] leading-[1.55]">
                      保留全部消息、图片、语音、头像与中小文档，跳过超大文件，适合 U 盘/跨机携带。
                    </p>
                  </button>
                </div>

                {/* Fast Avatar Toggle */}
                <label
                  className={`flex items-start gap-2.5 rounded-[9px] border border-[#E7ECF4] bg-[#FAFBFD] px-3 py-2.5 transition ${
                    isOfflineMode || isExporting || switching
                      ? "opacity-55 cursor-not-allowed"
                      : "hover:border-[#CBD7E8] cursor-pointer"
                  }`}
                >
                  <input
                    type="checkbox"
                    checked={skipNetworkAvatars}
                    disabled={isOfflineMode || isExporting || switching}
                    onChange={(e) => setSkipNetworkAvatars(e.target.checked)}
                    className="mt-0.5 h-3.5 w-3.5 rounded border-[#C6D0DF] text-[#2683F5] focus:ring-[#2683F5]/30 cursor-pointer disabled:cursor-not-allowed"
                  />
                  <div className="min-w-0">
                    <div className="text-[12px] font-medium text-[#1F2329] leading-snug">
                      极速导出：跳过联网下载未缓存头像
                    </div>
                    <p className="text-[11px] text-[#6E7684] leading-snug mt-0.5">
                      默认已开启 32 并发 HTTP/2 加速与增量复用；若处于断网/弱网环境，勾选后仅打包本地已有头像与群图标，秒级完成。
                    </p>
                  </div>
                </label>

                {/* Live Progress / Outcome Block */}
                {showProgressBlock && activeProgress && (
                  <>
                    {isExporting ? (
                      <div className="rounded-[10px] border border-[#CFE0FA] bg-[#F5F9FF] p-3.5 space-y-2">
                        <div className="flex items-center justify-between gap-2">
                          <div className="inline-flex items-center gap-1.5 min-w-0">
                            <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5] shrink-0" />
                            <span className="text-[12.5px] font-medium text-[#1F2329] truncate">
                              {activeProgress.stageLabel || "正在生成离线副本…"}
                            </span>
                          </div>
                          <div className="flex items-center gap-2 shrink-0">
                            <span className="text-[12px] font-semibold text-[#2683F5] tabular-nums">
                              {percent}%
                            </span>
                            <button
                              type="button"
                              onClick={() => void handleCancelExport()}
                              disabled={cancelingExport}
                              className="h-[24px] px-2 rounded-[6px] border border-[#D3DCE8] bg-white hover:bg-[#F3F5F8] text-[11px] font-medium text-[#4E5969] transition cursor-pointer disabled:opacity-50"
                            >
                              {cancelingExport ? "取消中…" : "取消"}
                            </button>
                          </div>
                        </div>

                        <div className="h-[6px] w-full rounded-full bg-[#DCE8FA] overflow-hidden">
                          <div
                            className="h-full rounded-full bg-[#2683F5] transition-[width] duration-200 ease-out"
                            style={{ width: `${percent}%` }}
                          />
                        </div>

                        <div className="flex items-center justify-between gap-2 text-[11.5px] text-[#5B6777]">
                          <span className="truncate">{activeProgress.detail || "请稍候…"}</span>
                          {activeProgress.total > 0 && (
                            <span className="shrink-0 tabular-nums text-[#6E7684]">
                              {activeProgress.done.toLocaleString()} /{" "}
                              {activeProgress.total.toLocaleString()}
                            </span>
                          )}
                        </div>
                      </div>
                    ) : progressStage === "done" ? (
                      <div className="rounded-[10px] border border-emerald-200/90 bg-emerald-50/75 p-3.5 space-y-2.5">
                        <div className="flex items-start justify-between gap-2">
                          <div className="flex items-start gap-2 min-w-0">
                            <CheckCircle2 className="w-4 h-4 text-emerald-600 shrink-0 mt-0.5" />
                            <div className="min-w-0">
                              <div className="text-[12.5px] font-semibold text-emerald-900 flex items-center gap-1.5 flex-wrap">
                                <span>{activeProgress.stageLabel || "离线副本导出完成"}</span>
                                {activeProgress.elapsedMs > 0 && (
                                  <span className="text-[11px] font-normal text-emerald-700/85 tabular-nums">
                                    耗时 {formatElapsed(activeProgress.elapsedMs)}
                                  </span>
                                )}
                              </div>
                              {activeProgress.detail && (
                                <p className="text-[11.5px] text-emerald-800/85 mt-0.5 leading-snug">
                                  {activeProgress.detail}
                                </p>
                              )}
                            </div>
                          </div>
                        </div>

                        <div className="flex flex-wrap items-center gap-2 pt-0.5">
                          {!alreadyMountedDoneDir && (
                            <button
                              type="button"
                              onClick={() => void handleSwitchToOffline(doneBundleDir)}
                              disabled={switching}
                              className="h-[30px] px-3 rounded-[7px] bg-[#2683F5] hover:bg-[#1A73E8] text-white text-[12px] font-medium inline-flex items-center gap-1.5 shadow-2xs transition cursor-pointer disabled:opacity-50"
                            >
                              {switching ? (
                                <Loader2 className="w-3.5 h-3.5 animate-spin" />
                              ) : (
                                <HardDrive className="w-3.5 h-3.5" />
                              )}
                              <span>{switching ? "切换中…" : "立即切换至离线副本"}</span>
                            </button>
                          )}
                          <button
                            type="button"
                            onClick={() => void handleOpenBundleDir(doneBundleDir)}
                            className="h-[30px] px-3 rounded-[7px] border border-emerald-300/80 bg-white hover:bg-emerald-50 text-emerald-800 text-[12px] font-medium inline-flex items-center gap-1.5 transition cursor-pointer"
                          >
                            <FolderOpen className="w-3.5 h-3.5" />
                            <span>打开副本目录</span>
                          </button>
                        </div>
                      </div>
                    ) : progressStage === "error" ? (
                      <div className="rounded-[10px] border border-red-200 bg-red-50/75 p-3 flex items-start gap-2 text-[12px] text-red-700">
                        <AlertCircle className="w-4 h-4 text-red-500 shrink-0 mt-0.5" />
                        <div className="min-w-0 leading-snug">
                          <div className="font-medium">
                            {activeProgress.stageLabel || "导出离线副本失败"}
                          </div>
                          <div className="text-[11.5px] text-red-600/90 mt-0.5 break-all">
                            {activeProgress.error || activeProgress.detail || "请检查目录权限与剩余空间后重试"}
                          </div>
                        </div>
                      </div>
                    ) : progressStage === "canceled" ? (
                      <div className="rounded-[10px] border border-amber-200/85 bg-amber-50/75 p-3 flex items-center gap-2 text-[12px] text-amber-800">
                        <AlertCircle className="w-4 h-4 text-amber-500 shrink-0" />
                        <span>{activeProgress.detail || "已取消离线副本导出"}</span>
                      </div>
                    ) : null}
                  </>
                )}

                {/* Primary Export CTA */}
                {!isExporting && (
                  <div className="space-y-1.5">
                    <button
                      type="button"
                      onClick={() => void handleStartExport()}
                      disabled={isOfflineMode || !liveReady || switching || !targetDir.trim()}
                      className="w-full h-[38px] rounded-[8px] bg-[#2683F5] hover:bg-[#1A73E8] disabled:bg-[#BFD6F7] text-white text-[13px] font-medium inline-flex items-center justify-center gap-2 shadow-2xs transition cursor-pointer disabled:cursor-not-allowed"
                    >
                      <HardDriveDownload className="w-4 h-4" />
                      <span>{existingManifest ? "增量更新离线副本" : "一键转为离线副本"}</span>
                    </button>
                    {isOfflineMode ? (
                      <p className="text-[11px] text-[#8F959E] text-center">
                        切回实时直读后，可基于最新本地行云数据生成或增量更新此离线副本
                      </p>
                    ) : !liveReady ? (
                      <p className="text-[11px] text-[#8F959E] text-center">
                        实时行云数据库尚未就绪，完成连接后即可一键导出离线副本
                      </p>
                    ) : null}
                  </div>
                )}
              </section>

              {/* Section B: Open / Mount Existing Offline Bundle */}
              <section className="rounded-[11px] border border-[#E5E8EE] bg-[#FAFBFD] p-3.5 space-y-2.5">
                <div>
                  <h3 className="text-[12.5px] font-semibold text-[#1F2329]">
                    打开 / 挂载已有离线副本（支持跨机迁移）
                  </h3>
                  <p className="text-[11.5px] text-[#6E7684] mt-0.5 leading-snug">
                    将副本目录拷贝到另一台 macOS / Windows / Linux 电脑后，选择该目录即可直接离线浏览。
                  </p>
                </div>

                <div className="flex flex-wrap items-center gap-2">
                  <button
                    type="button"
                    onClick={() => void handlePickAndMountOffline()}
                    disabled={switching || isExporting || pickingDir}
                    className="h-[33px] px-3.5 rounded-[8px] border border-[#D4DCE8] bg-white hover:bg-[#F2F5FA] hover:border-[#BCC9DC] text-[12px] font-medium text-[#1F2329] inline-flex items-center gap-1.5 transition cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
                  >
                    {switching ? (
                      <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5]" />
                    ) : (
                      <FolderOpen className="w-3.5 h-3.5 text-[#5B6777]" />
                    )}
                    <span>选择离线副本目录…</span>
                  </button>

                  {existingManifest && !isOfflineMode && (
                    <button
                      type="button"
                      onClick={() => void handleSwitchToOffline(targetDir.trim())}
                      disabled={switching || isExporting}
                      className="h-[33px] px-3.5 rounded-[8px] border border-[#C6DDFB] bg-[#EEF5FF] hover:bg-[#E1EEFF] text-[12px] font-medium text-[#1D6FD8] inline-flex items-center gap-1.5 transition cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
                    >
                      <HardDrive className="w-3.5 h-3.5" />
                      <span>直接切入此离线副本</span>
                    </button>
                  )}
                </div>
              </section>
            </div>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
