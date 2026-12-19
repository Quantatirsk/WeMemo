import { useEffect, useRef, useState } from "react";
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
import type { LightboxTarget, PreviewTarget } from "../../lib/previewTypes";
import { VideoPlayer } from "../VideoPlayer";
import { MODALITY_OPTIONS, modalityLabel, type ModalityFilter, type SearchMode } from "./helpers";

const IMAGE_EXTS = new Set(["jpg", "jpeg", "png", "gif", "webp", "bmp", "heic", "avif", "svg"]);
const VIDEO_EXTS = new Set(["mp4", "mov", "m4v", "webm", "mkv", "avi", "flv", "wmv", "3gp"]);

function normExt(hit: KGSearchHit): string {
  const raw = (hit.fileExt || "").trim().toLowerCase().replace(/^\./, "");
  if (raw) return raw;
  const name = hit.fileName || hit.localPath || "";
  const dot = name.lastIndexOf(".");
  return dot >= 0 ? name.slice(dot + 1).toLowerCase() : "";
}

export interface SearchPanelProps {
  status: KGStatus | null;
  onJumpToMessage: (convLid: string, msgLid: string) => void;
  onPreviewFile?: (target: PreviewTarget) => void;
  onOpenLightbox?: (target: LightboxTarget) => void;
  onOpenSettings: () => void;
  onStartSync: () => void;
  onNotice: (notice: { tone: "ok" | "err" | "info"; text: string } | null) => void;
}

export function SearchPanel({
  status,
  onJumpToMessage,
  onPreviewFile,
  onOpenLightbox,
  onOpenSettings,
  onStartSync,
  onNotice,
}: SearchPanelProps) {
  const [query, setQuery] = useState("");
  const [modality, setModality] = useState<ModalityFilter>("all");
  const [searchMode, setSearchMode] = useState<SearchMode>("hybrid");
  const [yearFilter, setYearFilter] = useState("");
  const [egoOnly, setEgoOnly] = useState(false);
  const [searching, setSearching] = useState(false);
  const [searchRes, setSearchRes] = useState<SearchResult | null>(null);
  const [videoModal, setVideoModal] = useState<{ src: string; localPath?: string; title: string } | null>(null);
  const searchSeqRef = useRef(0);

  useEffect(() => {
    if (!videoModal) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setVideoModal(null);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [videoModal]);

  const isReady = status?.state === "ready";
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

  const handleSearch = async () => {
    const q = query.trim();
    if (!q) return;
    const seq = ++searchSeqRef.current;
    setSearching(true);
    onNotice(null);
    try {
      const res = await NativeService.searchKG({
        query: q,
        modality,
        mode: searchMode,
        year: yearFilter.trim() || undefined,
        egoOnly,
        limit: 30,
      });
      if (seq === searchSeqRef.current) {
        setSearchRes(res);
      }
    } catch (e) {
      if (seq === searchSeqRef.current) {
        onNotice({ tone: "err", text: `检索失败: ${String(e)}` });
      }
    } finally {
      if (seq === searchSeqRef.current) {
        setSearching(false);
      }
    }
  };

  const openWithSystemApp = (hit: KGSearchHit) => {
    if (!hit.localPath) {
      onNotice({ tone: "info", text: "该文件尚未缓存到本地，已为你定位到原消息" });
      onJumpToMessage(hit.convLid, hit.msgLid);
      return;
    }
    if (onPreviewFile) {
      onPreviewFile({
        fileName: hit.fileName || "文件",
        ext: normExt(hit),
        localPath: hit.localPath,
        mediaUrl: hit.mediaUrl || "",
      });
    } else {
      void NativeService.openLocalFile(hit.localPath).catch((e) => {
        onNotice({ tone: "err", text: `打开文件失败: ${String(e)}` });
      });
    }
  };

  const isMediaOrFileHit = (hit: KGSearchHit) =>
    hit.modality === "image" ||
    hit.modality === "video" ||
    hit.modality === "audio" ||
    hit.modality === "file" ||
    hit.kind === "doc_unit" ||
    Boolean(hit.localPath);

  const handleOpenHit = (hit: KGSearchHit) => {
    const ext = normExt(hit);

    // 1. Images -> open in built-in fullscreen lightbox (fallback to OS default app).
    if (hit.modality === "image" || IMAGE_EXTS.has(ext)) {
      if (hit.mediaUrl && onOpenLightbox) {
        onOpenLightbox({
          src: hit.mediaUrl,
          localPath: hit.localPath || "",
          title: hit.fileName || "图片",
        });
        return;
      }
      if (hit.localPath) {
        openWithSystemApp(hit);
        return;
      }
    }

    // 2. Videos -> open in built-in video player overlay (fallback to OS default app).
    if (hit.modality === "video" || VIDEO_EXTS.has(ext)) {
      if (hit.mediaUrl) {
        setVideoModal({
          src: hit.mediaUrl,
          localPath: hit.localPath || undefined,
          title: hit.fileName || "视频",
        });
        return;
      }
      if (hit.localPath) {
        openWithSystemApp(hit);
        return;
      }
    }

    // 3. Any other file / document / audio -> open with OS default app.
    if (hit.localPath) {
      openWithSystemApp(hit);
      return;
    }

    // 4. Plain chat message (or uncached item) -> jump to original message.
    onJumpToMessage(hit.convLid, hit.msgLid);
  };

  return (
    <div className="max-w-5xl mx-auto px-6 py-5 space-y-4">
      {!hasIndexed ? (
        <div className="rounded-xl border border-[#e5e7eb] bg-white px-8 py-14 text-center space-y-3.5 max-w-xl mx-auto mt-6">
          <div className="w-11 h-11 mx-auto rounded-full bg-[#eff6ff] text-[#2683f5] flex items-center justify-center">
            <Search className="w-5 h-5" />
          </div>
          <div className="text-[15px] font-semibold text-[#111827]">
            {!isModelConfigured ? "先完成配置，开启智能搜索" : "尚未建立搜索索引"}
          </div>
          <p className="text-[12.5px] text-[#6b7280] max-w-sm mx-auto leading-relaxed">
            {!isModelConfigured
              ? "默认支持本地离线模型，配置完成后即可搜索聊天记录、截图和文档。"
              : "配置已就绪，开始同步后即可按语义快速找到历史聊天、图片和文件。"}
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
                  开始同步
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
                    onClick={() => setModality(opt.key)}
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
                  onClick={() => setEgoOnly((v) => !v)}
                  className={`h-7 px-2.5 rounded-md border text-[11.5px] font-medium transition-colors cursor-pointer ${
                    egoOnly
                      ? "border-[#2683f5] bg-[#eff6ff] text-[#2683f5]"
                      : "border-[#e5e7eb] bg-white text-[#4b5563] hover:bg-[#f3f4f6]"
                  }`}
                  title="仅在自己参与过的对话中查找"
                >
                  {egoOnly ? "✓ 仅我参与" : "仅我参与"}
                </button>
                <input
                  type="text"
                  value={yearFilter}
                  onChange={(e) => setYearFilter(e.target.value)}
                  placeholder="年份 (如 2026)"
                  className="w-28 h-7 px-2 rounded-md border border-[#e5e7eb] text-[11.5px] text-[#374151] focus:outline-none focus:border-[#2683f5]"
                />
                <select
                  value={searchMode}
                  onChange={(e) => setSearchMode(e.target.value as SearchMode)}
                  className="h-7 px-2 rounded-md border border-[#e5e7eb] bg-white text-[11.5px] text-[#374151] focus:outline-none focus:border-[#2683f5]"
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
                {hasVectors ? "试试这样搜：" : "索引已就绪，试试搜索关键词："}
              </div>
              <div className="flex flex-wrap items-center justify-center gap-2 pt-1">
                {["最近讨论的方案评审", "架构图截图", "合同与预算 PDF", "昨天说的语音安排"].map((sample) => (
                  <button
                    key={sample}
                    type="button"
                    onClick={() => setQuery(sample)}
                    className="px-3 py-1 rounded-full bg-[#f3f4f6] hover:bg-[#e5e7eb] text-[12px] text-[#4b5563] transition-colors cursor-pointer"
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
                          const canOpenAsset = isMediaOrFileHit(hit) && Boolean(hit.mediaUrl || hit.localPath);
                          const isImage = hit.modality === "image" || IMAGE_EXTS.has(normExt(hit));
                          const isVideo = hit.modality === "video" || VIDEO_EXTS.has(normExt(hit));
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

                                <p className="mt-1 text-[12.5px] text-[#374151] leading-relaxed line-clamp-3">
                                  {hit.snippet || hit.fileName || "[媒体消息]"}
                                </p>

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
