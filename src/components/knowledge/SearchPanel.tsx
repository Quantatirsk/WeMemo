import { useEffect, useMemo, useState } from "react";
import {
  ExternalLink,
  FileText,
  Film,
  Image as ImageIcon,
  Loader2,
  MessageSquare,
  Mic,
  Play,
  Search,
  Sparkles,
  X,
} from "lucide-react";

import {
  NativeService,
  type Hit as KGSearchHit,
  type SearchResult,
  type Status as KGStatus,
} from "../../mygo";
import { useLatestSeq } from "../../lib/latestSeq";
import {
  dispatchMediaOpen,
  isImageMediaItem,
  isMediaOrFileItem,
  isVideoMediaItem,
  type VideoModalTarget,
} from "../../lib/mediaDispatch";
import type { LightboxTarget, PreviewTarget } from "../../lib/previewTypes";
import { DialogueSnippet } from "../DialogueSnippet";
import { VideoPlayer } from "../VideoPlayer";
import { MODALITY_OPTIONS, modalityLabel, type ModalityFilter, type SearchMode } from "./helpers";

export interface SearchPanelProps {
  status: KGStatus | null;
  fallbackYears?: number[];
  onJumpToMessage: (convLid: string, msgLid: string) => void;
  onPreviewFile?: (target: PreviewTarget) => void;
  onOpenLightbox?: (target: LightboxTarget) => void;
  onOpenSettings: () => void;
  onStartSync: () => void;
  onCancelSync: () => void;
  onNotice: (notice: { tone: "ok" | "err" | "info"; text: string } | null) => void;
}

export function SearchPanel({
  status,
  fallbackYears,
  onJumpToMessage,
  onPreviewFile,
  onOpenLightbox,
  onOpenSettings,
  onStartSync,
  onCancelSync,
  onNotice,
}: SearchPanelProps) {
  const [query, setQuery] = useState("");
  const [modality, setModality] = useState<ModalityFilter>("all");
  const [searchMode, setSearchMode] = useState<SearchMode>("hybrid");
  const [yearFilter, setYearFilter] = useState("");
  const [egoOnly, setEgoOnly] = useState(false);
  const [searching, setSearching] = useState(false);
  const [searchRes, setSearchRes] = useState<SearchResult | null>(null);
  const [videoModal, setVideoModal] = useState<VideoModalTarget | null>(null);
  const searchSeq = useLatestSeq();

  useEffect(() => {
    if (!videoModal) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setVideoModal(null);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [videoModal]);

  const isHydrating = status === null;
  const isReady = status?.state === "ready";
  const isSyncing = Boolean(status?.sync?.running);
  const isPaused = !isSyncing && status?.sync?.stage === "paused";
  const hasIndexed = isReady && (status?.counts.episodes ?? 0) > 0;
  const isModelConfigured = Boolean(
    status?.config?.enabled &&
      ((status.config.embedMode || "local") === "local"
        ? status.localAi?.ready
        : Boolean(status.config.endpoint)),
  );
  const hasVectors =
    (status?.counts.embeddedEpisodes ?? 0) +
      (status?.counts.embeddedImages ?? 0) +
      (status?.counts.embeddedAudios ?? 0) +
      (status?.counts.embeddedVideos ?? 0) +
      (status?.counts.docUnits ?? 0) >
    0;

  const yearOptions = useMemo(() => {
    const set = new Set<string>();
    for (const y of status?.availableYears ?? []) {
      const trimmed = y.trim();
      if (/^\d{4}$/.test(trimmed)) set.add(trimmed);
    }
    for (const y of fallbackYears ?? []) {
      if (Number.isInteger(y) && y >= 2000 && y <= 2100) set.add(String(y));
    }
    if (set.size === 0) {
      const cur = new Date().getFullYear();
      for (let y = cur; y >= cur - 4; y--) {
        set.add(String(y));
      }
    }
    if (yearFilter && /^\d{4}$/.test(yearFilter)) {
      set.add(yearFilter);
    }
    return Array.from(set).sort((a, b) => b.localeCompare(a));
  }, [status?.availableYears, fallbackYears, yearFilter]);

  const runSearch = async (overrides?: {
    query?: string;
    modality?: ModalityFilter;
    mode?: SearchMode;
    year?: string;
    egoOnly?: boolean;
  }) => {
    const q = (overrides?.query ?? query).trim();
    if (!q) return;
    const ticket = searchSeq.next();
    setSearching(true);
    onNotice(null);
    const effModality = overrides?.modality ?? modality;
    const effMode = overrides?.mode ?? searchMode;
    const effYear = (overrides?.year ?? yearFilter).trim();
    const effEgo = overrides?.egoOnly ?? egoOnly;
    try {
      const res = await NativeService.searchKG({
        query: q,
        modality: effModality,
        mode: effMode,
        year: effYear || undefined,
        egoOnly: effEgo,
        limit: 30,
      });
      if (ticket.isCurrent()) {
        setSearchRes(res);
      }
    } catch (e) {
      if (ticket.isCurrent()) {
        onNotice({ tone: "err", text: `检索失败: ${String(e)}` });
      }
    } finally {
      if (ticket.isCurrent()) {
        setSearching(false);
      }
    }
  };

  const handleSearch = () => runSearch();

  const handleOpenHit = (hit: KGSearchHit) => {
    dispatchMediaOpen(hit, {
      onOpenLightbox,
      onOpenVideo: setVideoModal,
      onPreviewFile,
      onJumpToMessage,
      onError: (text) => onNotice({ tone: "err", text }),
      onUncachedNotice: () =>
        onNotice({ tone: "info", text: "该文件尚未缓存到本地，已为你定位到原消息" }),
    });
  };

  return (
    <div className="max-w-5xl mx-auto px-6 py-5 space-y-4">
      {!isHydrating && !hasIndexed ? (
        isSyncing ? (
          <div className="rounded-xl border border-[#e5e7eb] bg-white px-8 py-14 text-center space-y-4 max-w-xl mx-auto mt-6">
            <div className="w-11 h-11 mx-auto rounded-full bg-[#eff6ff] text-[#2683f5] flex items-center justify-center">
              <Loader2 className="w-5 h-5 animate-spin" />
            </div>
            <div className="space-y-1">
              <div className="text-[15px] font-semibold text-[#111827]">正在构建搜索索引…</div>
              <p className="text-[12.5px] text-[#6b7280]">
                {status?.sync.stageLabel || "正在构建索引"}
                {status?.sync.detail ? ` · ${status.sync.detail}` : ""}
              </p>
            </div>
            <div className="max-w-xs mx-auto space-y-1.5">
              <div className="h-2 rounded-full bg-[#e5e7eb] overflow-hidden">
                <div
                  className="h-full bg-[#2683f5] transition-all duration-300"
                  style={{ width: `${Math.max(4, Math.min(100, status?.sync.percent ?? 0))}%` }}
                />
              </div>
              <div className="text-[11.5px] text-[#6b7280] tabular-nums">
                {status?.sync.total ? `${status.sync.done} / ${status.sync.total} · ` : ""}
                {status?.sync.percent ?? 0}%
                {status?.sync.etaText ? ` · ${status.sync.etaText}` : ""}
              </div>
            </div>
            <div className="pt-1">
              <button
                type="button"
                onClick={onCancelSync}
                className="h-8 px-4 rounded-lg border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[#4b5563] text-[12.5px] cursor-pointer"
              >
                暂停构建
              </button>
            </div>
          </div>
        ) : (
        <div className="rounded-xl border border-[#e5e7eb] bg-white px-8 py-14 text-center space-y-3.5 max-w-xl mx-auto mt-6">
          <div className="w-11 h-11 mx-auto rounded-full bg-[#eff6ff] text-[#2683f5] flex items-center justify-center">
            <Search className="w-5 h-5" />
          </div>
          <div className="text-[15px] font-semibold text-[#111827]">
            {!isModelConfigured ? "先完成配置，开启智能搜索" : isPaused ? "索引构建已暂停" : "尚未构建搜索索引"}
          </div>
          <p className="text-[12.5px] text-[#6b7280] max-w-sm mx-auto leading-relaxed">
            {!isModelConfigured
              ? "默认支持本地离线模型，配置完成后即可搜索聊天记录、截图和文档。"
              : isPaused
                ? "当前进度已保存，点击继续构建即可从上次断点恢复。"
                : "配置已就绪，开始构建后即可按语义快速找到历史聊天、图片和文件。"}
          </p>
          <div className="flex items-center justify-center gap-2.5 pt-1">
            {!isModelConfigured ? (
              <button
                type="button"
                onClick={onOpenSettings}
                className="h-9 px-5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[13px] font-medium cursor-pointer"
              >
                前往配置
              </button>
            ) : (
              <>
                <button
                  type="button"
                  onClick={onStartSync}
                  className="h-9 px-5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[13px] font-medium cursor-pointer"
                >
                  {isPaused ? "继续构建" : "开始构建"}
                </button>
                <button
                  type="button"
                  onClick={onOpenSettings}
                  className="h-9 px-4 rounded-lg border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[#374151] text-[13px] cursor-pointer"
                >
                  前往配置
                </button>
              </>
            )}
          </div>
        </div>
        )
      ) : (
        <>
          <div className="rounded-xl border border-[#e5e7eb] bg-white p-4 shadow-[0_1px_2px_rgba(15,23,42,0.03)] space-y-3">
            <div className="flex items-center gap-2">
              <div className="flex-1 flex items-center gap-2 h-10 px-3 rounded-lg bg-[#f3f4f6] border border-transparent focus-within:border-[#2683f5] focus-within:bg-white transition-colors">
                <Search className="w-4 h-4 text-[#9ca3af] shrink-0" />
                <input
                  type="text"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void handleSearch();
                  }}
                  placeholder="搜索聊天记录、截图、图片或文档内容…"
                  className="flex-1 bg-transparent text-[13px] text-[#111827] placeholder-[#9ca3af] focus:outline-none"
                />
                {query && (
                  <button
                    type="button"
                    onClick={() => setQuery("")}
                    className="text-[#9ca3af] hover:text-[#374151] cursor-pointer"
                  >
                    <X className="w-3.5 h-3.5" />
                  </button>
                )}
              </div>

              <button
                type="button"
                onClick={() => void handleSearch()}
                disabled={searching || !query.trim()}
                className="h-10 px-4 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[12.5px] font-medium flex items-center gap-1.5 transition-colors cursor-pointer"
              >
                {searching ? <Loader2 className="w-4 h-4 animate-spin" /> : <Sparkles className="w-4 h-4" />}
                搜索
              </button>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
              <div className="flex items-center gap-1">
                {MODALITY_OPTIONS.map((opt) => (
                  <button
                    key={opt.key}
                    type="button"
                    onClick={() => {
                      setModality(opt.key);
                      if (searchRes && query.trim()) {
                        void runSearch({ modality: opt.key });
                      }
                    }}
                    className={`px-2.5 py-1 rounded-md text-[11.5px] font-medium transition-colors cursor-pointer ${
                      modality === opt.key
                        ? "bg-[#2683f5] text-white"
                        : "bg-[#f3f4f6] text-[#4b5563] hover:bg-[#e5e7eb]"
                    }`}
                  >
                    {opt.label}
                  </button>
                ))}
              </div>

              <div className="flex items-center gap-2 text-[11.5px]">
                <button
                  type="button"
                  onClick={() => {
                    const next = !egoOnly;
                    setEgoOnly(next);
                    if (searchRes && query.trim()) {
                      void runSearch({ egoOnly: next });
                    }
                  }}
                  className={`h-7 px-2.5 rounded-md border text-[11.5px] font-medium transition-colors cursor-pointer ${
                    egoOnly
                      ? "border-[#2683f5] bg-[#eff6ff] text-[#2683f5]"
                      : "border-[#e5e7eb] bg-white text-[#4b5563] hover:bg-[#f3f4f6]"
                  }`}
                  title="仅在自己参与过的对话中查找"
                >
                  {egoOnly ? "✓ 仅我参与" : "仅我参与"}
                </button>
                <select
                  aria-label="选择检索年份"
                  value={yearFilter}
                  onChange={(e) => {
                    const nextYr = e.target.value;
                    setYearFilter(nextYr);
                    if (searchRes && query.trim()) {
                      void runSearch({ year: nextYr });
                    }
                  }}
                  className="h-7 px-2 rounded-md border border-[#e5e7eb] bg-white text-[11.5px] text-[#374151] focus:outline-none focus:border-[#2683f5] cursor-pointer"
                >
                  <option value="">全部年份</option>
                  {yearOptions.map((yr) => (
                    <option key={yr} value={yr}>
                      {yr} 年
                    </option>
                  ))}
                </select>
                <select
                  aria-label="选择检索模式"
                  value={searchMode}
                  onChange={(e) => {
                    const nextMode = e.target.value as SearchMode;
                    setSearchMode(nextMode);
                    if (searchRes && query.trim()) {
                      void runSearch({ mode: nextMode });
                    }
                  }}
                  className="h-7 px-2 rounded-md border border-[#e5e7eb] bg-white text-[11.5px] text-[#374151] focus:outline-none focus:border-[#2683f5] cursor-pointer"
                >
                  <option value="hybrid">智能混合</option>
                  <option value="vector">语义搜索</option>
                  <option value="fulltext">关键词</option>
                </select>
              </div>
            </div>
          </div>

          {!searchRes ? (
            <div className="rounded-xl border border-[#e5e7eb] bg-white p-6 text-center space-y-2.5">
              <div className="text-[13px] font-medium text-[#374151]">
                {hasVectors || isHydrating ? "试试这样搜：" : "索引已就绪，试试搜索关键词："}
              </div>
              <div className="flex flex-wrap items-center justify-center gap-2 pt-1">
                {["最近讨论的方案评审", "架构图截图", "合同与预算 PDF", "昨天说的语音安排"].map((sample) => (
                  <button
                    key={sample}
                    type="button"
                    disabled={searching}
                    onClick={() => {
                      setQuery(sample);
                      void runSearch({ query: sample });
                    }}
                    className="px-3 py-1 rounded-full bg-[#f3f4f6] hover:bg-[#e5e7eb] disabled:opacity-50 text-[12px] text-[#4b5563] transition-colors cursor-pointer"
                  >
                    {sample}
                  </button>
                ))}
              </div>
            </div>
          ) : (
            <div className="space-y-2.5">
              {(() => {
                const items = searchRes.items ?? [];
                return (
                  <>
                    <div className="flex items-center justify-between text-[12px] text-[#6b7280] px-1">
                      <span>
                        共找到 <strong className="text-[#111827]">{items.length}</strong> 条 ·{" "}
                        <strong className="text-[#111827]">{searchRes.elapsedMs} ms</strong>
                      </span>
                      {searchRes.fallbackNote && (
                        <span className="text-[#b45309] bg-[#fffbeb] px-2 py-0.5 rounded border border-[#fde68a]">
                          {searchRes.fallbackNote}
                        </span>
                      )}
                    </div>

                    {items.length === 0 ? (
                      <div className="rounded-xl border border-[#e5e7eb] bg-white p-8 text-center text-[13px] text-[#6b7280]">
                        未找到匹配结果，可以尝试切换「全部」分类或放宽年份筛选。
                      </div>
                    ) : (
                      <div className="space-y-2">
                        {items.map((hit: KGSearchHit) => {
                          const canOpenAsset = isMediaOrFileItem(hit) && Boolean(hit.mediaUrl || hit.localPath);
                          const isImage = isImageMediaItem(hit);
                          const isVideo = isVideoMediaItem(hit);
                          return (
                            <div
                              key={`${hit.kind}-${hit.id}`}
                              onClick={() => handleOpenHit(hit)}
                              className="rounded-xl border border-[#e5e7eb] bg-white hover:border-[#bfdbfe] p-3.5 transition-colors flex items-start gap-3 cursor-pointer"
                            >
                              {isImage && hit.mediaUrl ? (
                                <div className="w-16 h-16 rounded-lg overflow-hidden border border-[#e5e7eb] shrink-0 bg-[#f3f4f6]">
                                  <img
                                    src={hit.mediaUrl}
                                    alt={hit.fileName || "图片"}
                                    className="w-full h-full object-cover"
                                  />
                                </div>
                              ) : (
                                <div className="w-10 h-10 rounded-lg bg-[#f3f4f6] text-[#4b5563] flex items-center justify-center shrink-0 mt-0.5">
                                  {hit.modality === "audio" ? (
                                    <Mic className="w-4 h-4 text-[#059669]" />
                                  ) : isVideo ? (
                                    <Film className="w-4 h-4 text-[#7c3aed]" />
                                  ) : hit.modality === "file" || hit.kind === "doc_unit" ? (
                                    <FileText className="w-4 h-4 text-[#d97706]" />
                                  ) : isImage ? (
                                    <ImageIcon className="w-4 h-4 text-[#2683f5]" />
                                  ) : (
                                    <MessageSquare className="w-4 h-4 text-[#2683f5]" />
                                  )}
                                </div>
                              )}

                              <div className="flex-1 min-w-0">
                                <div className="flex items-center gap-2 flex-wrap">
                                  <span className="px-1.5 py-0.5 rounded bg-[#eff6ff] text-[#2683f5] text-[10.5px] font-medium">
                                    {modalityLabel(hit.modality)}
                                  </span>
                                  {hit.isFavorited && (
                                    <span className="px-1.5 py-0.5 rounded bg-[#fef3c7] text-[#b45309] text-[10.5px] font-medium">
                                      ★ 收藏
                                    </span>
                                  )}
                                  {hit.kind === "doc_unit" && hit.unitKind === "visual_page" && (
                                    <span className="px-1.5 py-0.5 rounded text-[10.5px] font-medium bg-[#fef3c7] text-[#92400e]">
                                      第 {hit.pageNum ?? 1} 页
                                    </span>
                                  )}
                                  <span className="text-[12.5px] font-semibold text-[#111827] truncate">
                                    {hit.convTitle || `会话 ${hit.convLid}`}
                                  </span>
                                  {hit.senderName && (
                                    <span className="text-[11.5px] text-[#6b7280]">· {hit.senderName}</span>
                                  )}
                                  <span className="text-[11px] text-[#9ca3af] ml-auto">{hit.timeText}</span>
                                </div>

                                {hit.fileName && (hit.modality === "file" || hit.kind === "doc_unit" || isVideo) && (
                                  <div className="mt-1 text-[12px] font-medium text-[#1f2937] truncate">
                                    {hit.fileName}
                                  </div>
                                )}

                                <DialogueSnippet
                                  text={hit.snippet || hit.fileName || "[媒体消息]"}
                                  maxTurns={4}
                                  className="mt-1 text-[12.5px] text-[#374151] leading-relaxed"
                                />

                                {hit.modality === "audio" && hit.mediaUrl && (
                                  <div className="mt-2" onClick={(e) => e.stopPropagation()}>
                                    <audio controls preload="none" src={hit.mediaUrl} className="h-8 w-64 max-w-full" />
                                  </div>
                                )}

                                <div className="mt-2 flex items-center gap-2 text-[11px] text-[#9ca3af]">
                                  <span>相关度 {(hit.score * 100).toFixed(0)}%</span>
                                  <div
                                    className="ml-auto flex items-center gap-3"
                                    onClick={(e) => e.stopPropagation()}
                                  >
                                    {canOpenAsset && (
                                      <button
                                        type="button"
                                        onClick={() => handleOpenHit(hit)}
                                        className="text-[#059669] hover:underline font-medium inline-flex items-center gap-1 cursor-pointer"
                                      >
                                        {isVideo ? (
                                          <>
                                            <Play className="w-3 h-3" />
                                            播放视频
                                          </>
                                        ) : isImage ? (
                                          "查看大图"
                                        ) : (
                                          <>
                                            <ExternalLink className="w-3 h-3" />
                                            打开文件
                                          </>
                                        )}
                                      </button>
                                    )}
                                    <button
                                      type="button"
                                      onClick={() => onJumpToMessage(hit.convLid, hit.msgLid)}
                                      className="text-[#2683f5] hover:underline font-medium cursor-pointer"
                                    >
                                      查看原消息 →
                                    </button>
                                  </div>
                                </div>
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </>
                );
              })()}
            </div>
          )}
        </>
      )}

      {/* Built-in Video Player Modal */}
      {videoModal && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-sm p-6"
          onClick={() => setVideoModal(null)}
        >
          <div
            className="w-full max-w-3xl rounded-xl overflow-hidden bg-black border border-white/15 shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="h-11 px-4 flex items-center justify-between bg-neutral-950 text-white/90 text-[12.5px] border-b border-white/10">
              <span className="truncate font-medium">{videoModal.title}</span>
              <div className="flex items-center gap-2 shrink-0">
                {videoModal.localPath && (
                  <button
                    type="button"
                    onClick={() => {
                      void NativeService.openLocalFile(videoModal.localPath!).catch((e) => {
                        onNotice({ tone: "err", text: `打开视频失败: ${String(e)}` });
                      });
                    }}
                    className="h-7 px-2.5 rounded-md bg-white/10 hover:bg-white/20 text-[11.5px] inline-flex items-center gap-1 cursor-pointer"
                  >
                    <ExternalLink className="w-3.5 h-3.5" />
                    默认程序打开
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => setVideoModal(null)}
                  className="w-7 h-7 rounded-full flex items-center justify-center bg-white/10 hover:bg-white/20 cursor-pointer"
                >
                  <X className="w-4 h-4" />
                </button>
              </div>
            </div>
            <div className="p-3 bg-black">
              <VideoPlayer
                src={videoModal.src}
                localPath={videoModal.localPath}
                fileName={videoModal.title}
                variant="panel"
              />
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
