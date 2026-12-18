import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  AlertCircle,
  Check,
  CheckCircle2,
  Database,
  ExternalLink,
  FileJson,
  FileSpreadsheet,
  FolderOpen,
  Globe,
  Loader2,
  Search,
  X,
} from "lucide-react";

import {
  NativeService,
  type ConvSummary,
  type OpenExportProgress,
} from "../mygo";
import { formatBytes } from "../lib/format";

export interface OpenExportModalProps {
  open: boolean;
  progress: OpenExportProgress | null;
  onClose: () => void;
  onNotify: (tone: "ok" | "info" | "warn" | "err", text: string) => void;
}

type MediaMode = "none" | "light" | "full";
type ScopeMode = "all" | "selected";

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

export function OpenExportModal({ open, progress, onClose, onNotify }: OpenExportModalProps) {
  const [targetDir, setTargetDir] = useState("");
  const [dirEditedByUser, setDirEditedByUser] = useState(false);
  const [scopeMode, setScopeMode] = useState<ScopeMode>("all");
  const [selectedConvIds, setSelectedConvIds] = useState<string[]>([]);
  const [convSearch, setConvSearch] = useState("");
  const [debouncedConvSearch, setDebouncedConvSearch] = useState("");
  const [convOptions, setConvOptions] = useState<ConvSummary[]>([]);
  const [loadingConvs, setLoadingConvs] = useState(false);

  const [startDate, setStartDate] = useState("");
  const [endDate, setEndDate] = useState("");

  const [includeCsv, setIncludeCsv] = useState(true);
  const [includeSqlite, setIncludeSqlite] = useState(true);
  const [includeHtml, setIncludeHtml] = useState(true);
  const [mediaMode, setMediaMode] = useState<MediaMode>("light");

  const [pickingDir, setPickingDir] = useState(false);
  const [starting, setStarting] = useState(false);
  const [canceling, setCanceling] = useState(false);

  const stage = progress?.stage || "";
  const isTerminal = stage === "done" || stage === "error" || stage === "canceled";
  const isRunning = Boolean(starting || progress?.running || (stage !== "" && stage !== "idle" && !isTerminal));
  const showProgressBlock = Boolean(isRunning || (progress && isTerminal));
  const percent = Math.max(0, Math.min(100, Math.round(progress?.percent ?? 0)));

  const prevOpenRef = useRef(false);

  // Populate a fresh timestamped default output directory only on the closed -> open
  // transition when no path is currently set (never clobber user clearing or finished export dir).
  useEffect(() => {
    const justOpened = open && !prevOpenRef.current;
    prevOpenRef.current = open;
    if (!justOpened || isRunning) return;
    if (dirEditedByUser && targetDir.trim() !== "") return;
    let active = true;
    void NativeService.getOpenExportDefaultDir()
      .then((dir) => {
        if (active && dir) setTargetDir(dir);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [open, dirEditedByUser, isRunning, targetDir]);

  // Debounce conversation search input for backend querying across all conversations.
  useEffect(() => {
    const timer = setTimeout(() => setDebouncedConvSearch(convSearch.trim()), 150);
    return () => clearTimeout(timer);
  }, [convSearch]);

  // Query backend conversations whenever user opens "指定会话" or searches (no 500-item blind spot).
  useEffect(() => {
    if (!open || scopeMode !== "selected") return;
    let active = true;
    setLoadingConvs(true);
    void NativeService.listConversations({
      tab: "all",
      query: debouncedConvSearch,
      includeHidden: true,
      offset: 0,
      limit: 200,
    })
      .then((page) => {
        if (active) setConvOptions(page.items || []);
      })
      .catch(() => {})
      .finally(() => {
        if (active) setLoadingConvs(false);
      });
    return () => {
      active = false;
    };
  }, [open, scopeMode, debouncedConvSearch]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, onClose]);

  const filteredConvs = convOptions;

  const selectedSet = useMemo(() => new Set(selectedConvIds), [selectedConvIds]);

  const toggleConv = useCallback((lid: string) => {
    setSelectedConvIds((prev) =>
      prev.includes(lid) ? prev.filter((id) => id !== lid) : [...prev, lid],
    );
  }, []);

  const handlePickDir = useCallback(async () => {
    if (pickingDir || isRunning) return;
    setPickingDir(true);
    try {
      const picked = await NativeService.pickOpenExportDirectory();
      if (picked && picked.trim()) {
        setTargetDir(picked.trim());
        setDirEditedByUser(true);
      }
    } catch (e) {
      onNotify("err", errMsg(e, "打开目录选择器失败"));
    } finally {
      setPickingDir(false);
    }
  }, [pickingDir, isRunning, onNotify]);

  const handleStartExport = useCallback(async () => {
    if (isRunning) return;
    if (scopeMode === "selected" && selectedConvIds.length === 0) {
      onNotify("warn", "请至少选择一个要导出的会话");
      return;
    }
    if (startDate && endDate && startDate > endDate) {
      onNotify("warn", "开始日期不能晚于结束日期");
      return;
    }
    setStarting(true);
    try {
      let outDir = targetDir.trim();
      // If using an auto-generated directory that was already written by a prior export,
      // mint a fresh timestamped folder so re-exporting never overwrites the previous export.
      if (!dirEditedByUser && (!outDir || (progress?.outputDir && outDir === progress.outputDir))) {
        const freshDir = await NativeService.getOpenExportDefaultDir().catch(() => "");
        if (freshDir) {
          outDir = freshDir;
          setTargetDir(freshDir);
        }
      }
      await NativeService.startOpenExport({
        targetDir: outDir,
        convLids: scopeMode === "selected" ? selectedConvIds : [],
        startDate: startDate.trim(),
        endDate: endDate.trim(),
        includeCsv,
        includeSqlite,
        includeHtml,
        mediaMode,
      });
    } catch (e) {
      onNotify("err", errMsg(e, "启动开放数据导出失败"));
    } finally {
      setStarting(false);
    }
  }, [
    isRunning,
    scopeMode,
    selectedConvIds,
    startDate,
    endDate,
    targetDir,
    dirEditedByUser,
    progress?.outputDir,
    includeCsv,
    includeSqlite,
    includeHtml,
    mediaMode,
    onNotify,
  ]);

  const handleCancelExport = useCallback(async () => {
    if (canceling) return;
    setCanceling(true);
    try {
      await NativeService.cancelOpenExport();
    } catch (e) {
      onNotify("err", errMsg(e, "取消导出失败"));
    } finally {
      setCanceling(false);
    }
  }, [canceling, onNotify]);

  const handleOpenResult = useCallback(
    async (openViewer: boolean) => {
      const dir = progress?.outputDir || targetDir.trim();
      if (!dir) return;
      try {
        await NativeService.openExportedPath(dir, openViewer);
      } catch (e) {
        onNotify("err", errMsg(e, openViewer ? "打开 viewer.html 失败" : "打开导出目录失败"));
      }
    },
    [progress?.outputDir, targetDir, onNotify],
  );

  const hasViewerInResult = Boolean(progress?.files?.includes("viewer.html"));

  return (
    <AnimatePresence>
      {open && (
        <motion.div
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: 0.14 }}
          onClick={onClose}
          className="fixed inset-0 z-[70] bg-black/30 backdrop-blur-[1px] flex items-center justify-center p-4 select-none"
        >
          <motion.div
            initial={{ opacity: 0, scale: 0.96, y: 6 }}
            animate={{ opacity: 1, scale: 1, y: 0 }}
            exit={{ opacity: 0, scale: 0.97, y: 4 }}
            transition={{ duration: 0.16, ease: "easeOut" }}
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-[600px] max-h-[88vh] flex flex-col rounded-[14px] bg-white border border-[#E3E7EE] shadow-[0_24px_64px_rgba(15,23,42,0.22)] overflow-hidden"
          >
            {/* Header */}
            <div className="px-5 py-3.5 border-b border-[#EEF1F5] flex items-center justify-between gap-3 shrink-0">
              <div>
                <h2 className="text-[15px] font-semibold text-[#1F2329]">开放数据导出</h2>
                <p className="text-[11.5px] text-[#7A8494] mt-0.5">
                  将聊天记录解码为通用开放结构，便于 Python / DuckDB / BI 分析或单文件网页离线查看
                </p>
              </div>
              <button
                type="button"
                onClick={onClose}
                aria-label="关闭"
                className="w-7 h-7 rounded-[7px] flex items-center justify-center text-[#7A8494] hover:bg-[#F2F4F8] hover:text-[#1F2329] transition cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            {/* Body */}
            <div className="flex-1 overflow-y-auto thin-scroll px-5 py-4 space-y-4">
              {/* 1. Scope & Date Range */}
              <div className="space-y-2.5">
                <div className="flex items-center justify-between">
                  <label className="text-[12.5px] font-semibold text-[#1F2329]">1. 导出范围</label>
                  <div className="inline-flex rounded-[7px] bg-[#F2F4F8] p-0.5 text-[11.5px]">
                    <button
                      type="button"
                      disabled={isRunning}
                      onClick={() => setScopeMode("all")}
                      className={`px-2.5 py-1 rounded-[6px] transition cursor-pointer ${
                        scopeMode === "all"
                          ? "bg-white text-[#2683F5] font-medium shadow-2xs"
                          : "text-[#646A73] hover:text-[#1F2329]"
                      }`}
                    >
                      全部会话
                    </button>
                    <button
                      type="button"
                      disabled={isRunning}
                      onClick={() => setScopeMode("selected")}
                      className={`px-2.5 py-1 rounded-[6px] transition cursor-pointer ${
                        scopeMode === "selected"
                          ? "bg-white text-[#2683F5] font-medium shadow-2xs"
                          : "text-[#646A73] hover:text-[#1F2329]"
                      }`}
                    >
                      指定会话{selectedConvIds.length > 0 ? ` (${selectedConvIds.length})` : ""}
                    </button>
                  </div>
                </div>

                {scopeMode === "selected" && (
                  <div className="rounded-[9px] border border-[#E5E8EF] bg-[#FAFBFD] p-2.5 space-y-2">
                    <div className="flex items-center gap-2">
                      <div className="relative flex-1">
                        <Search className="w-3.5 h-3.5 text-[#98A1AE] absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
                        <input
                          type="text"
                          value={convSearch}
                          onChange={(e) => setConvSearch(e.target.value)}
                          disabled={isRunning}
                          placeholder="搜索要导出的会话名称…"
                          className="w-full h-7 pl-7 pr-2.5 rounded-[6px] border border-[#E3E7EE] bg-white text-[12px] outline-none focus:border-[#2683F5]"
                        />
                      </div>
                      <button
                        type="button"
                        disabled={isRunning || filteredConvs.length === 0}
                        onClick={() =>
                          setSelectedConvIds(Array.from(new Set([...selectedConvIds, ...filteredConvs.map((c) => c.lid)])))
                        }
                        className="px-2 h-7 rounded-[6px] border border-[#E3E7EE] bg-white text-[11.5px] text-[#5C6470] hover:bg-[#F3F6FA] cursor-pointer"
                      >
                        全选筛选
                      </button>
                      <button
                        type="button"
                        disabled={isRunning || selectedConvIds.length === 0}
                        onClick={() => setSelectedConvIds([])}
                        className="px-2 h-7 rounded-[6px] border border-[#E3E7EE] bg-white text-[11.5px] text-[#5C6470] hover:bg-[#F3F6FA] cursor-pointer"
                      >
                        清空
                      </button>
                    </div>
                    <div className="max-h-[136px] overflow-y-auto thin-scroll divide-y divide-[#EEF1F5] rounded-[6px] border border-[#EEF1F5] bg-white">
                      {loadingConvs ? (
                        <div className="py-5 flex items-center justify-center gap-1.5 text-[12px] text-[#8F959E]">
                          <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5]" />
                          <span>正在加载会话列表…</span>
                        </div>
                      ) : filteredConvs.length === 0 ? (
                        <div className="py-5 text-center text-[12px] text-[#8F959E]">无匹配会话</div>
                      ) : (
                        filteredConvs.map((c) => {
                          const checked = selectedSet.has(c.lid);
                          return (
                            <label
                              key={c.lid}
                              className="flex items-center justify-between gap-2 px-2.5 py-1.5 hover:bg-[#F6F8FB] cursor-pointer text-[12px]"
                            >
                              <span className="inline-flex items-center gap-2 min-w-0">
                                <input
                                  type="checkbox"
                                  checked={checked}
                                  disabled={isRunning}
                                  onChange={() => toggleConv(c.lid)}
                                  className="rounded border-[#CDD4DF] text-[#2683F5] focus:ring-[#2683F5]"
                                />
                                <span className="truncate text-[#1F2329]">{c.title}</span>
                              </span>
                              <span className="text-[10.5px] text-[#98A1AE] shrink-0">
                                {c.category === "group" ? "群聊" : c.category === "dm" ? "单聊" : c.category}
                              </span>
                            </label>
                          );
                        })
                      )}
                    </div>
                  </div>
                )}

                <div className="flex items-center gap-2 text-[12px]">
                  <span className="text-[#646A73] shrink-0">时间范围（可选）：</span>
                  <input
                    type="date"
                    value={startDate}
                    disabled={isRunning}
                    onChange={(e) => setStartDate(e.target.value)}
                    className="h-7 px-2 rounded-[6px] border border-[#E3E7EE] bg-white text-[12px] text-[#1F2329] outline-none focus:border-[#2683F5]"
                  />
                  <span className="text-[#98A1AE]">至</span>
                  <input
                    type="date"
                    value={endDate}
                    disabled={isRunning}
                    onChange={(e) => setEndDate(e.target.value)}
                    className="h-7 px-2 rounded-[6px] border border-[#E3E7EE] bg-white text-[12px] text-[#1F2329] outline-none focus:border-[#2683F5]"
                  />
                  {(startDate || endDate) && (
                    <button
                      type="button"
                      disabled={isRunning}
                      onClick={() => {
                        setStartDate("");
                        setEndDate("");
                      }}
                      className="text-[11.5px] text-[#2683F5] hover:underline cursor-pointer"
                    >
                      不限时间
                    </button>
                  )}
                </div>
              </div>

              {/* 2. Output Formats */}
              <div className="space-y-2">
                <label className="text-[12.5px] font-semibold text-[#1F2329]">2. 输出格式组合</label>
                <div className="grid grid-cols-2 gap-2">
                  <div className="rounded-[9px] border border-[#CFE2FD] bg-[#F4F8FF] p-2.5 flex items-start gap-2.5">
                    <FileJson className="w-4 h-4 text-[#2683F5] mt-0.5 shrink-0" />
                    <div className="min-w-0">
                      <div className="text-[12.5px] font-medium text-[#1F2329] flex items-center gap-1.5">
                        <span>messages.jsonl</span>
                        <span className="text-[10px] px-1.5 py-0.2 rounded bg-[#2683F5]/12 text-[#2683F5]">必选</span>
                      </div>
                      <div className="text-[11px] text-[#646A73] mt-0.5">
                        含 users / conversations / manifest，适合 Python / DuckDB
                      </div>
                    </div>
                  </div>

                  <label className="rounded-[9px] border border-[#E5E8EF] hover:border-[#C8D3E3] bg-white p-2.5 flex items-start gap-2.5 cursor-pointer transition">
                    <input
                      type="checkbox"
                      checked={includeCsv}
                      disabled={isRunning}
                      onChange={(e) => setIncludeCsv(e.target.checked)}
                      className="mt-1 rounded border-[#CDD4DF] text-[#2683F5]"
                    />
                    <div className="min-w-0">
                      <div className="text-[12.5px] font-medium text-[#1F2329] flex items-center gap-1.5">
                        <FileSpreadsheet className="w-3.5 h-3.5 text-emerald-600" />
                        <span>messages.csv</span>
                      </div>
                      <div className="text-[11px] text-[#646A73] mt-0.5">UTF-8 BOM 宽表，Excel / BI 直接打开</div>
                    </div>
                  </label>

                  <label className="rounded-[9px] border border-[#E5E8EF] hover:border-[#C8D3E3] bg-white p-2.5 flex items-start gap-2.5 cursor-pointer transition">
                    <input
                      type="checkbox"
                      checked={includeSqlite}
                      disabled={isRunning}
                      onChange={(e) => setIncludeSqlite(e.target.checked)}
                      className="mt-1 rounded border-[#CDD4DF] text-[#2683F5]"
                    />
                    <div className="min-w-0">
                      <div className="text-[12.5px] font-medium text-[#1F2329] flex items-center gap-1.5">
                        <Database className="w-3.5 h-3.5 text-indigo-600" />
                        <span>archive.sqlite</span>
                      </div>
                      <div className="text-[11px] text-[#646A73] mt-0.5">4 张扁平索引表，SQL / Metabase 即开即查</div>
                    </div>
                  </label>

                  <label className="rounded-[9px] border border-[#E5E8EF] hover:border-[#C8D3E3] bg-white p-2.5 flex items-start gap-2.5 cursor-pointer transition">
                    <input
                      type="checkbox"
                      checked={includeHtml}
                      disabled={isRunning}
                      onChange={(e) => setIncludeHtml(e.target.checked)}
                      className="mt-1 rounded border-[#CDD4DF] text-[#2683F5]"
                    />
                    <div className="min-w-0">
                      <div className="text-[12.5px] font-medium text-[#1F2329] flex items-center gap-1.5">
                        <Globe className="w-3.5 h-3.5 text-amber-600" />
                        <span>viewer.html</span>
                      </div>
                      <div className="text-[11px] text-[#646A73] mt-0.5">单文件离线网页，双击浏览器还原聊天视图</div>
                    </div>
                  </label>
                </div>
              </div>

              {/* 3. Media Mode */}
              <div className="space-y-2">
                <label className="text-[12.5px] font-semibold text-[#1F2329]">3. 媒体附件归档策略</label>
                <div className="grid grid-cols-3 gap-2">
                  {(
                    [
                      { key: "light", title: "轻量附件（推荐）", desc: "图片 / 文档 / WAV 语音，跳过视频" },
                      { key: "full", title: "完整附件", desc: "全部本地媒体含视频，SHA-256 去重" },
                      { key: "none", title: "仅文本与元信息", desc: "不复制附件，导出最快体积最小" },
                    ] as const
                  ).map((opt) => {
                    const active = mediaMode === opt.key;
                    return (
                      <button
                        key={opt.key}
                        type="button"
                        disabled={isRunning}
                        onClick={() => setMediaMode(opt.key)}
                        className={`text-left rounded-[9px] border p-2.5 transition cursor-pointer ${
                          active
                            ? "border-[#2683F5] bg-[#F2F7FF]"
                            : "border-[#E5E8EF] bg-white hover:border-[#C8D3E3]"
                        }`}
                      >
                        <div className={`text-[12px] font-medium ${active ? "text-[#2683F5]" : "text-[#1F2329]"}`}>
                          {opt.title}
                        </div>
                        <div className="text-[10.5px] text-[#646A73] mt-0.5 leading-snug">{opt.desc}</div>
                      </button>
                    );
                  })}
                </div>
              </div>

              {/* 4. Target Directory */}
              <div className="space-y-1.5">
                <label className="text-[12.5px] font-semibold text-[#1F2329]">4. 输出目录</label>
                <div className="flex items-center gap-2">
                  <input
                    type="text"
                    value={targetDir}
                    disabled={isRunning}
                    onChange={(e) => {
                      setTargetDir(e.target.value);
                      setDirEditedByUser(true);
                    }}
                    placeholder="留空则自动创建带时间戳的导出目录"
                    className="flex-1 h-8 px-2.5 rounded-[7px] border border-[#E3E7EE] bg-white text-[12px] text-[#1F2329] font-mono outline-none focus:border-[#2683F5]"
                  />
                  <button
                    type="button"
                    disabled={isRunning || pickingDir}
                    onClick={() => void handlePickDir()}
                    className="h-8 px-3 rounded-[7px] border border-[#DCE2EC] bg-[#F8F9FB] hover:bg-[#EFF2F7] text-[12px] text-[#1F2329] inline-flex items-center gap-1.5 shrink-0 cursor-pointer"
                  >
                    <FolderOpen className="w-3.5 h-3.5 text-[#5C6470]" />
                    <span>选择目录</span>
                  </button>
                </div>
              </div>

              {/* 5. Live Progress / Result */}
              {showProgressBlock && progress && (
                <div
                  className={`rounded-[10px] border p-3.5 space-y-2.5 ${
                    stage === "done"
                      ? "border-emerald-200 bg-emerald-50/60"
                      : stage === "error"
                        ? "border-red-200 bg-red-50/60"
                        : stage === "canceled"
                          ? "border-amber-200 bg-amber-50/60"
                          : "border-[#CFE2FD] bg-[#F4F8FF]"
                  }`}
                >
                  <div className="flex items-center justify-between gap-2">
                    <div className="inline-flex items-center gap-2 text-[12.5px] font-medium text-[#1F2329]">
                      {stage === "done" ? (
                        <CheckCircle2 className="w-4 h-4 text-emerald-600 shrink-0" />
                      ) : stage === "error" || stage === "canceled" ? (
                        <AlertCircle className="w-4 h-4 text-red-500 shrink-0" />
                      ) : (
                        <Loader2 className="w-4 h-4 animate-spin text-[#2683F5] shrink-0" />
                      )}
                      <span>{progress.stageLabel || "正在导出"}</span>
                    </div>
                    <span className="text-[11.5px] text-[#646A73] tabular-nums">
                      {isRunning ? `${percent}%` : formatElapsed(progress.elapsedMs)}
                    </span>
                  </div>

                  {isRunning && (
                    <div className="h-1.5 w-full rounded-full bg-white/90 overflow-hidden">
                      <div
                        className="h-full bg-[#2683F5] rounded-full transition-all duration-200"
                        style={{ width: `${Math.max(4, percent)}%` }}
                      />
                    </div>
                  )}

                  {progress.detail && (
                    <div className="text-[11.5px] text-[#5C6470] break-all">{progress.detail}</div>
                  )}

                  {stage === "done" && (
                    <div className="pt-1 space-y-2">
                      <div className="flex flex-wrap gap-1.5">
                        {(progress.files || []).map((f) => (
                          <span
                            key={f}
                            className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-white border border-emerald-200/80 text-[11px] font-mono text-emerald-800"
                          >
                            <Check className="w-3 h-3 text-emerald-600" />
                            {f}
                          </span>
                        ))}
                        {progress.mediaBytes > 0 && (
                          <span className="px-2 py-0.5 rounded bg-white/80 border border-emerald-200/70 text-[11px] text-[#5C6470]">
                            附件 {formatBytes(progress.mediaBytes)}
                          </span>
                        )}
                      </div>
                      <div className="flex items-center gap-2 pt-0.5">
                        {hasViewerInResult && (
                          <button
                            type="button"
                            onClick={() => void handleOpenResult(true)}
                            className="h-7 px-3 rounded-[7px] bg-[#2683F5] hover:bg-[#1B74E4] text-white text-[12px] font-medium inline-flex items-center gap-1.5 cursor-pointer"
                          >
                            <ExternalLink className="w-3.5 h-3.5" />
                            <span>浏览器打开 viewer.html</span>
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => void handleOpenResult(false)}
                          className="h-7 px-3 rounded-[7px] border border-[#D4DBE6] bg-white hover:bg-[#F5F7FA] text-[#1F2329] text-[12px] inline-flex items-center gap-1.5 cursor-pointer"
                        >
                          <FolderOpen className="w-3.5 h-3.5 text-[#5C6470]" />
                          <span>打开导出目录</span>
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              )}
            </div>

            {/* Footer */}
            <div className="px-5 py-3 border-t border-[#EEF1F5] bg-[#FAFBFD] flex items-center justify-between gap-3 shrink-0">
              <div className="text-[11px] text-[#8F959E]">
                纯本地只读解码导出，原始行云数据零修改
              </div>
              <div className="flex items-center gap-2">
                {isRunning ? (
                  <button
                    type="button"
                    disabled={canceling}
                    onClick={() => void handleCancelExport()}
                    className="h-8 px-3.5 rounded-[7px] border border-red-200 bg-white hover:bg-red-50 text-red-600 text-[12.5px] font-medium cursor-pointer"
                  >
                    {canceling ? "正在取消…" : "取消导出"}
                  </button>
                ) : (
                  <>
                    <button
                      type="button"
                      onClick={onClose}
                      className="h-8 px-3.5 rounded-[7px] border border-[#DCE2EC] bg-white hover:bg-[#F3F5F8] text-[#4E5969] text-[12.5px] cursor-pointer"
                    >
                      关闭
                    </button>
                    <button
                      type="button"
                      onClick={() => void handleStartExport()}
                      className="h-8 px-4 rounded-[7px] bg-[#2683F5] hover:bg-[#1B74E4] text-white text-[12.5px] font-medium shadow-xs cursor-pointer"
                    >
                      开始导出
                    </button>
                  </>
                )}
              </div>
            </div>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
