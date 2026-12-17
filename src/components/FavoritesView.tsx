import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Bookmark,
  Check,
  Copy,
  ExternalLink,
  Eye,
  FileText,
  Film,
  FolderOpen,
  Image as ImageIcon,
  Layers,
  Link2,
  Loader2,
  MessageSquare,
  Mic,
  Search,
  Sparkles,
  User,
  Video,
  X,
} from "lucide-react";

import { events, NativeService, type FavoriteItem } from "../mygo";
import { extOf, formatBytes, hasId, hashColor, initials, isOfficeDocument } from "../lib/format";
import type { LightboxTarget, PreviewTarget } from "../lib/previewTypes";
import { replaceWecomEmojisPlain } from "../lib/wecomEmoji";
import { FileTypeIcon } from "./FileTypeIcon";
import { LocationCardBlock } from "./message/MessageCards";
import { VideoPlayer } from "./VideoPlayer";

export interface FavoritesViewProps {
  onPreviewFile: (target: PreviewTarget) => void;
  onOpenLightbox: (target: LightboxTarget) => void;
  onJumpToMessage: (convLid: string, msgLid: string) => void;
  onSelectUser: (uid: string) => void;
}

type FavCategoryId = "all" | "text" | "image" | "file" | "link" | "forward" | "media";

const FAV_CATEGORIES: { id: FavCategoryId; label: string; icon: React.ReactNode }[] = [
  { id: "all", label: "全部", icon: <Bookmark className="w-3.5 h-3.5" /> },
  { id: "text", label: "文字", icon: <FileText className="w-3.5 h-3.5" /> },
  { id: "image", label: "图片", icon: <ImageIcon className="w-3.5 h-3.5" /> },
  { id: "file", label: "文件", icon: <FolderOpen className="w-3.5 h-3.5" /> },
  { id: "link", label: "链接", icon: <Link2 className="w-3.5 h-3.5" /> },
  { id: "forward", label: "聊天记录", icon: <Layers className="w-3.5 h-3.5" /> },
  { id: "media", label: "语音与视频", icon: <Film className="w-3.5 h-3.5" /> },
];

function matchesFavCategory(item: FavoriteItem, cat: FavCategoryId): boolean {
  if (cat === "all") return true;
  if (cat === "media") {
    return (
      item.category === "voice" ||
      item.category === "video" ||
      item.category === "media" ||
      item.kind === "语音" ||
      item.kind === "视频"
    );
  }
  return item.category === cat;
}

function formatDuration(sec?: number): string {
  if (!sec || sec <= 0) return "";
  const s = Math.round(sec);
  if (s < 60) return `${s}"`;
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return `${m}:${rem < 10 ? "0" : ""}${rem}`;
}

function favKindBadge(item: FavoriteItem): { label: string; cls: string } {
  if (item.category === "image") return { label: item.kind || "图片", cls: "bg-[#E0F2FE] text-[#0284C7]" };
  if (item.category === "file") return { label: "文件", cls: "bg-[#EDF5FF] text-[#2683F5]" };
  if (item.category === "link") return { label: item.kind || "链接", cls: "bg-[#EEF2FF] text-[#4F46E5]" };
  if (item.category === "forward") return { label: "聊天记录", cls: "bg-[#F3E8FF] text-[#7E22CE]" };
  if (item.category === "voice" || item.kind === "语音") {
    return { label: "语音", cls: "bg-[#ECFDF5] text-[#059669]" };
  }
  if (item.category === "video" || item.kind === "视频") {
    return { label: "视频", cls: "bg-[#FEF3C7] text-[#B45309]" };
  }
  if (item.category === "location" || item.location) {
    return { label: "位置", cls: "bg-[#FFE4E6] text-[#E11D48]" };
  }
  return { label: item.kind || "文字", cls: "bg-[#F2F4F7] text-[#4E5969]" };
}

function extractDomain(url?: string): string {
  if (!url) return "";
  try {
    return new URL(url).hostname;
  } catch {
    return url.slice(0, 42);
  }
}

export function FavoritesView({
  onPreviewFile,
  onOpenLightbox,
  onJumpToMessage,
  onSelectUser,
}: FavoritesViewProps) {
  const [items, setItems] = useState<FavoriteItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [category, setCategory] = useState<FavCategoryId>("all");
  const [searchInput, setSearchInput] = useState("");
  const [copiedKey, setCopiedKey] = useState("");
  const [expandedTextIds, setExpandedTextIds] = useState<Record<string, boolean>>({});
  const [brokenImgIds, setBrokenImgIds] = useState<Record<string, boolean>>({});

  const loadSeqRef = useRef(0);

  const loadFavorites = useCallback(async (silent = false) => {
    const seq = ++loadSeqRef.current;
    if (!silent) setLoading(true);
    try {
      const list = await NativeService.listFavorites("all", "");
      if (seq !== loadSeqRef.current) return;
      setItems(list || []);
    } catch {
      if (seq !== loadSeqRef.current) return;
      if (!silent) setItems([]);
    } finally {
      if (!silent && seq === loadSeqRef.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadFavorites(false);
  }, [loadFavorites]);

  useEffect(() => {
    return events.liveUpdated.on((payload) => {
      if (payload.changedDbs?.some((db) => /collection|info/i.test(db))) {
        void loadFavorites(true);
      }
    });
  }, [loadFavorites]);

  const queryLower = searchInput.trim().toLowerCase();

  // Compute counts across query-filtered items so badges stay honest while typing
  const queryFilteredItems = useMemo(() => {
    if (!queryLower) return items;
    return items.filter((it) => {
      const hay = [
        it.title,
        it.text,
        it.senderName,
        it.convName,
        it.media?.fileName,
        it.card?.title,
        it.card?.desc,
        it.card?.url,
        it.location?.poiName,
        it.location?.address,
      ]
        .filter(Boolean)
        .join(" ")
        .toLowerCase();
      return hay.includes(queryLower);
    });
  }, [items, queryLower]);

  const categoryCounts = useMemo(() => {
    const counts: Record<FavCategoryId, number> = {
      all: queryFilteredItems.length,
      text: 0,
      image: 0,
      file: 0,
      link: 0,
      forward: 0,
      media: 0,
    };
    for (const it of queryFilteredItems) {
      if (matchesFavCategory(it, "text")) counts.text += 1;
      else if (matchesFavCategory(it, "image")) counts.image += 1;
      else if (matchesFavCategory(it, "file")) counts.file += 1;
      else if (matchesFavCategory(it, "link")) counts.link += 1;
      else if (matchesFavCategory(it, "forward")) counts.forward += 1;
      else if (matchesFavCategory(it, "media")) counts.media += 1;
    }
    return counts;
  }, [queryFilteredItems]);

  const visibleItems = useMemo(() => {
    return queryFilteredItems.filter((it) => matchesFavCategory(it, category));
  }, [queryFilteredItems, category]);

  const copyValue = (key: string, text: string) => {
    if (!text) return;
    void navigator.clipboard?.writeText(text).then(() => {
      setCopiedKey(key);
      window.setTimeout(() => setCopiedKey((prev) => (prev === key ? "" : prev)), 1500);
    });
  };

  const handleOpenMediaPreview = (item: FavoriteItem) => {
    const media = item.media;
    if (!media || !media.mediaExists) return;
    const fileName = media.fileName || item.title || `收藏文件_${item.localId}`;
    onPreviewFile({
      fileName,
      mediaUrl: media.mediaUrl,
      localPath: media.localPath,
      fileSize: media.fileSize || item.size,
      mediaMime: media.mediaMime,
      ext: extOf(fileName),
      isPosterOnly: media.isPosterOnly,
      duration: media.duration,
    });
  };

  const handleOpenForwardFavorite = (item: FavoriteItem) => {
    if (hasId(item.localId)) {
      void NativeService.openFavoriteForwardWindow(item.localId).catch(() => {
        if (hasId(item.targetMsgLid)) {
          void NativeService.openForwardWindow(item.targetMsgLid!).catch(() => {});
        }
      });
    } else if (hasId(item.targetMsgLid)) {
      void NativeService.openForwardWindow(item.targetMsgLid!).catch(() => {});
    }
  };

  const activeCategoryLabel =
    FAV_CATEGORIES.find((c) => c.id === category)?.label || "全部";

  return (
    <div className="flex-1 flex w-full h-full min-w-0 bg-white overflow-hidden">
      {/* Left Category Rail (200px) */}
      <aside className="w-[200px] shrink-0 bg-[#F7F8FA] border-r border-[#E5E8EE] flex flex-col min-h-0">
        {/* Search header */}
        <div className="h-[52px] shrink-0 drag-region px-3 flex items-center border-b border-[#E5E8EE]">
          <div className="relative flex-1 no-drag">
            <Search className="w-3.5 h-3.5 text-[#8F959E] absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              type="text"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              placeholder="搜索收藏..."
              className="w-full h-[30px] pl-8 pr-6 rounded-[7px] bg-[#ECEFF4] focus:bg-white border border-transparent focus:border-[#2683F5] text-[12.5px] text-[#1F2329] placeholder:text-[#8F959E] outline-none transition-all"
            />
            {searchInput && (
              <button
                type="button"
                onClick={() => setSearchInput("")}
                aria-label="清空收藏搜索"
                className="absolute right-2 top-1/2 -translate-y-1/2 text-[#8F959E] hover:text-[#1F2329] cursor-pointer"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            )}
          </div>
        </div>

        {/* Categories */}
        <nav className="flex-1 overflow-y-auto thin-scroll p-2 space-y-0.5">
          <div className="px-2.5 py-1.5 text-[11px] font-semibold text-[#8F959E]">
            收藏分类
          </div>
          {FAV_CATEGORIES.map((cat) => {
            const active = category === cat.id;
            const count = categoryCounts[cat.id];
            return (
              <button
                key={cat.id}
                type="button"
                onClick={() => setCategory(cat.id)}
                className={`w-full flex items-center justify-between px-2.5 py-2 rounded-lg text-[13px] transition-all cursor-pointer ${
                  active
                    ? "bg-[#EDF5FF] text-[#2683F5] font-medium"
                    : "text-[#4E5969] hover:bg-[#ECEFF4]/70 hover:text-[#1F2329]"
                }`}
              >
                <span className="flex items-center gap-2 min-w-0">
                  <span className={active ? "text-[#2683F5]" : "text-[#8F959E]"}>
                    {cat.icon}
                  </span>
                  <span className="truncate">{cat.label}</span>
                </span>
                <span
                  className={`text-[11px] px-1.5 py-[1px] rounded-full tabular-nums ${
                    active ? "bg-[#2683F5]/12 text-[#2683F5]" : "text-[#8F959E]"
                  }`}
                >
                  {count}
                </span>
              </button>
            );
          })}
        </nav>

        <div className="px-3.5 py-2.5 border-t border-[#E5E8EE] text-[11px] text-[#8F959E] flex items-center justify-between">
          <span>本地收藏库</span>
          <span className="tabular-nums font-medium text-[#646A73]">{items.length} 条</span>
        </div>
      </aside>

      {/* Right Feed */}
      <main className="flex-1 flex flex-col min-w-0 bg-[#FAFBFD] overflow-hidden">
        {/* Top Header */}
        <header className="h-[52px] shrink-0 drag-region px-6 border-b border-[#E5E8EE] bg-white flex items-center justify-between gap-3">
          <div className="flex items-center gap-2.5 min-w-0">
            <h1 className="text-[14.5px] font-semibold text-[#1F2329] truncate">
              我的收藏 · {activeCategoryLabel}
            </h1>
            <span className="text-[11.5px] px-2 py-0.5 rounded-full bg-[#F2F4F7] text-[#646A73] tabular-nums">
              {visibleItems.length} 项
            </span>
          </div>
          {searchInput.trim() && (
            <div className="no-drag inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full bg-[#EDF5FF] text-[#2683F5] text-[12px]">
              <span>筛选：{searchInput.trim()}</span>
              <button
                type="button"
                onClick={() => setSearchInput("")}
                className="hover:opacity-75 cursor-pointer"
              >
                <X className="w-3 h-3" />
              </button>
            </div>
          )}
        </header>

        {/* Scrollable Card Feed */}
        <div className="flex-1 overflow-y-auto thin-scroll px-6 py-5">
          {loading ? (
            <div className="h-full flex flex-col items-center justify-center gap-2 text-[#8F959E]">
              <Loader2 className="w-5 h-5 animate-spin text-[#2683F5]" />
              <span className="text-[12.5px]">正在读取本地收藏...</span>
            </div>
          ) : visibleItems.length === 0 ? (
            <div className="h-full flex flex-col items-center justify-center text-center px-8">
              <div className="w-12 h-12 rounded-2xl bg-[#EEF2F7] flex items-center justify-center text-[#98A2B3] mb-3">
                <Bookmark className="w-6 h-6" />
              </div>
              <div className="text-[14px] font-medium text-[#1F2329]">
                {searchInput.trim() ? "没有匹配的收藏内容" : "该分类下暂无收藏"}
              </div>
              <p className="text-[12.5px] text-[#8F959E] mt-1">
                {searchInput.trim()
                  ? "请尝试更换关键词或切换到「全部」查看。"
                  : "你在行云中收藏的文字、图片、文件与聊天记录会展示在这里。"}
              </p>
            </div>
          ) : (
            <div className="max-w-[820px] mx-auto space-y-3">
              {visibleItems.map((item) => {
                const badge = favKindBadge(item);
                const isImage = item.category === "image" || item.kind === "图片" || item.kind === "表情";
                const isFile = item.category === "file" || item.kind === "文件";
                const isForward = item.category === "forward" || item.kind === "合并转发";
                const isVoice = item.category === "voice" || item.kind === "语音";
                const isVideo = item.category === "video" || item.kind === "视频";
                const isLink = Boolean(item.card) || item.category === "link";
                const isLocation = Boolean(item.location) || item.category === "location";

                const imgSrc = item.media?.mediaUrl || item.media?.thumbUrl || "";
                const canJump = hasId(item.targetConvLid) && hasId(item.targetMsgLid);
                const isExpanded = Boolean(expandedTextIds[item.localId]);
                const textVal = item.text || "";
                const isLongText = textVal.length > 260 || textVal.split("\n").length > 6;

                return (
                  <article
                    key={item.localId}
                    className="rounded-xl bg-white border border-[#E5E8EE] hover:border-[#CFD7E3] shadow-[0_1px_2px_rgba(15,23,42,0.03)] transition-all overflow-hidden"
                  >
                    {/* Card Body */}
                    <div className="p-4">
                      {/* Top mini meta row */}
                      <div className="flex items-center justify-between gap-2 mb-2.5">
                        <span
                          className={`inline-flex items-center px-2 py-0.5 rounded-md text-[11px] font-medium ${badge.cls}`}
                        >
                          {badge.label}
                        </span>
                        <div className="flex items-center gap-1.5">
                          {textVal && (
                            <button
                              type="button"
                              onClick={() => copyValue(`txt-${item.localId}`, textVal)}
                              title="复制文本"
                              className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[11px] transition-colors cursor-pointer ${
                                copiedKey === `txt-${item.localId}`
                                  ? "text-[#059669] bg-[#ECFDF5]"
                                  : "text-[#8F959E] hover:text-[#2683F5] hover:bg-[#EDF5FF]"
                              }`}
                            >
                              {copiedKey === `txt-${item.localId}` ? (
                                <>
                                  <Check className="w-3 h-3" />
                                  <span>已复制</span>
                                </>
                              ) : (
                                <Copy className="w-3 h-3" />
                              )}
                            </button>
                          )}
                        </div>
                      </div>

                      {/* Image Favorite */}
                      {isImage && (
                        <div className="space-y-2">
                          {imgSrc && !brokenImgIds[item.localId] ? (
                            <button
                              type="button"
                              onClick={() =>
                                onOpenLightbox({
                                  src: item.media?.mediaUrl || imgSrc,
                                  title: item.title || item.media?.fileName || "收藏图片",
                                  localPath: item.media?.localPath,
                                })
                              }
                              className="group relative inline-block rounded-lg overflow-hidden border border-[#E5E8EE] bg-[#F5F7FA] cursor-zoom-in"
                            >
                              <img
                                src={imgSrc}
                                alt={item.title || "收藏图片"}
                                loading="lazy"
                                onError={() =>
                                  setBrokenImgIds((prev) => ({ ...prev, [item.localId]: true }))
                                }
                                className="max-h-[260px] max-w-full object-contain block group-hover:brightness-95 transition-all"
                              />
                            </button>
                          ) : (
                            <div className="inline-flex items-center gap-2.5 px-3.5 py-2.5 rounded-lg bg-[#F7F8FA] border border-[#E5E8EE] text-[#646A73] text-[12.5px]">
                              <ImageIcon className="w-4 h-4 text-[#8F959E]" />
                              <span>{item.title || item.media?.fileName || "图片未缓存到本地"}</span>
                            </div>
                          )}
                          {textVal && textVal !== "[图片]" && (
                            <p className="text-[13px] text-[#4E5969] whitespace-pre-wrap break-words">
                              {textVal}
                            </p>
                          )}
                        </div>
                      )}

                      {/* File Attachment Favorite */}
                      {isFile && (() => {
                        const fName = item.media?.fileName || item.title || "未命名文件";
                        const openDirect = isOfficeDocument(fName, item.media?.localPath, extOf(fName), item.media?.mediaMime);
                        return (
                          <div
                            onClick={() => item.media?.mediaExists && handleOpenMediaPreview(item)}
                            className={`flex items-center gap-3 p-3 rounded-xl border border-[#E5E8EE] bg-[#FAFBFD] transition-all ${
                              item.media?.mediaExists
                                ? "hover:border-[#2683F5] hover:bg-[#F5F9FF] cursor-pointer"
                                : ""
                            }`}
                          >
                            <FileTypeIcon fileName={fName} mimeType={item.media?.mediaMime} size={40} />
                            <div className="flex-1 min-w-0">
                              <div className="text-[13.5px] font-medium text-[#1F2329] truncate">
                                {fName}
                              </div>
                              <div className="flex items-center gap-2 mt-0.5 text-[11.5px] text-[#8F959E]">
                                {(item.media?.fileSize || item.size || 0) > 0 && (
                                  <span>{formatBytes(item.media?.fileSize || item.size || 0)}</span>
                                )}
                                <span>
                                  {item.media?.mediaExists
                                    ? openDirect
                                      ? "本地已缓存 · 点击用默认程序打开"
                                      : "本地已缓存 · 点击预览"
                                    : "本地未缓存"}
                                </span>
                              </div>
                            </div>
                            <div
                              className="flex items-center gap-1 shrink-0"
                              onClick={(e) => e.stopPropagation()}
                            >
                              {item.media?.mediaExists && (
                                <button
                                  type="button"
                                  onClick={() => handleOpenMediaPreview(item)}
                                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md bg-[#EDF5FF] hover:bg-[#2683F5] text-[#2683F5] hover:text-white text-[12px] font-medium transition-colors cursor-pointer"
                                >
                                  {openDirect ? <ExternalLink className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
                                  <span>{openDirect ? "打开" : "预览"}</span>
                                </button>
                              )}
                              {item.media?.mediaExists && item.media.localPath && (
                                <button
                                  type="button"
                                  onClick={() =>
                                    void NativeService.revealLocalFile(item.media!.localPath!).catch(
                                      () => {}
                                    )
                                  }
                                  title="在访达中显示"
                                  className="p-1.5 rounded-md text-[#646A73] hover:text-[#1F2329] hover:bg-[#ECEFF4] cursor-pointer"
                                >
                                  <FolderOpen className="w-3.5 h-3.5" />
                                </button>
                              )}
                            </div>
                          </div>
                        );
                      })()}

                      {/* Link / WeDoc / Card Favorite */}
                      {!isImage && !isFile && isLink && (
                        <div className="rounded-xl border border-[#E5E8EE] bg-[#FAFBFD] p-3.5 space-y-2">
                          <div className="flex items-start justify-between gap-3">
                            <div className="min-w-0 flex-1">
                              <div className="flex items-center gap-1.5 text-[13.5px] font-semibold text-[#1F2329]">
                                {item.card?.weDocId ? (
                                  <Sparkles className="w-3.5 h-3.5 text-[#2683F5] shrink-0" />
                                ) : (
                                  <Link2 className="w-3.5 h-3.5 text-[#2683F5] shrink-0" />
                                )}
                                <span className="break-words">
                                  {item.card?.title || item.title || "收藏链接"}
                                </span>
                              </div>
                              {(item.card?.desc || textVal) && (
                                <p className="text-[12.5px] text-[#646A73] mt-1 line-clamp-3 leading-relaxed">
                                  {item.card?.desc || textVal}
                                </p>
                              )}
                            </div>
                            {(item.card?.url || item.card?.weDriveLink) && (
                              <button
                                type="button"
                                onClick={() =>
                                  copyValue(
                                    `url-${item.localId}`,
                                    item.card?.url || item.card?.weDriveLink || ""
                                  )
                                }
                                className={`shrink-0 inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-[11.5px] font-medium transition-colors cursor-pointer ${
                                  copiedKey === `url-${item.localId}`
                                    ? "bg-[#ECFDF5] text-[#059669]"
                                    : "bg-white border border-[#E5E8EE] text-[#4E5969] hover:border-[#2683F5] hover:text-[#2683F5]"
                                }`}
                              >
                                {copiedKey === `url-${item.localId}` ? (
                                  <>
                                    <Check className="w-3 h-3" />
                                    <span>已复制</span>
                                  </>
                                ) : (
                                  <>
                                    <Copy className="w-3 h-3" />
                                    <span>复制链接</span>
                                  </>
                                )}
                              </button>
                            )}
                          </div>
                          {(item.card?.source || item.card?.url) && (
                            <div className="text-[11px] text-[#8F959E] flex items-center gap-2 truncate pt-1 border-t border-[#ECEEF2]">
                              {item.card?.source && <span>{item.card.source}</span>}
                              {item.card?.url && (
                                <span className="truncate font-mono">
                                  {extractDomain(item.card.url)}
                                </span>
                              )}
                            </div>
                          )}
                          {item.card?.articles && item.card.articles.length > 0 && (
                            <div className="pt-1.5 space-y-1 border-t border-[#ECEEF2]">
                              {item.card.articles.slice(0, 4).map((art, i) => (
                                <div key={i} className="text-[12px] text-[#4E5969] truncate">
                                  · {art.title || art.desc || "推文"}
                                </div>
                              ))}
                            </div>
                          )}
                        </div>
                      )}

                      {/* Location Favorite */}
                      {!isImage && !isFile && !isLink && isLocation && item.location && (
                        <LocationCardBlock
                          location={item.location}
                          fallbackTitle={item.title}
                          variant="favorite"
                        />
                      )}

                      {/* Merged Forward Favorite (exact same card shape & interaction as ChatStage ct=4) */}
                      {!isImage && !isFile && !isLink && !isLocation && isForward && (() => {
                        const forwardTitle = (item.title || "聊天记录").trim();
                        const rawLines = textVal
                          .split(/\r?\n/)
                          .map((l) => l.trim())
                          .filter(Boolean);
                        const previewLines = (rawLines[0] === forwardTitle ? rawLines.slice(1) : rawLines).slice(0, 4);
                        return (
                          <button
                            type="button"
                            onClick={() => handleOpenForwardFavorite(item)}
                            className="w-[296px] max-w-full text-left bg-white border border-[#e5e7eb] hover:border-[#2683f5]/60 rounded-[9px] px-3.5 py-3 shadow-[0_1px_2px_rgba(15,23,42,0.03)] transition cursor-pointer group"
                          >
                            <div className="flex items-center gap-1.5 mb-1.5">
                              <Layers className="w-3.5 h-3.5 text-[#2683f5] shrink-0" />
                              <span className="text-[14px] font-medium text-[#1f2329] truncate group-hover:text-[#2683f5] transition-colors">
                                {forwardTitle}
                              </span>
                            </div>
                            {previewLines.length > 0 && (
                              <div className="space-y-0.5 text-[12.5px] leading-[1.55] text-[#7f8794]">
                                {previewLines.map((line, idx) => (
                                  <div key={idx} className="truncate">
                                    {replaceWecomEmojisPlain(line)}
                                  </div>
                                ))}
                              </div>
                            )}
                            <div className="mt-2.5 pt-1.5 border-t border-[#f0f1f4] flex items-center justify-between text-[11px] text-[#9aa1ac]">
                              <span>聊天记录</span>
                              <span className="tabular-nums">
                                {item.forwardCount && item.forwardCount > 0
                                  ? `共 ${item.forwardCount} 条`
                                  : "点击查看"}
                              </span>
                            </div>
                          </button>
                        );
                      })()}

                      {/* Voice / Video Favorite */}
                      {!isImage && !isFile && !isLink && !isLocation && !isForward && (isVoice || isVideo) && (
                        isVideo && item.media?.mediaExists && item.media.mediaUrl ? (
                          <div className="space-y-2">
                            <VideoPlayer
                              src={item.media.mediaUrl}
                              localPath={item.media.localPath}
                              fileName={item.media.fileName || item.title || "收藏视频"}
                              mediaMime={item.media.mediaMime}
                              isPosterOnly={item.media.isPosterOnly}
                              duration={item.media.duration}
                              variant="bubble"
                              onOpenLightbox={onOpenLightbox}
                            />
                            <div className="flex items-center justify-between gap-2 text-[11.5px] text-[#8F959E]">
                              <div className="flex items-center gap-2 min-w-0">
                                <span className="truncate text-[#4E5969] font-medium">
                                  {item.media.fileName || item.title || "收藏视频"}
                                </span>
                                {item.media.duration ? (
                                  <span className="shrink-0 tabular-nums">时长 {formatDuration(item.media.duration)}</span>
                                ) : null}
                                {(item.media.fileSize || item.size || 0) > 0 && (
                                  <span className="shrink-0 tabular-nums">
                                    {formatBytes(item.media.fileSize || item.size || 0)}
                                  </span>
                                )}
                              </div>
                              {!item.media.isPosterOnly && (
                                <button
                                  type="button"
                                  onClick={() => handleOpenMediaPreview(item)}
                                  className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md bg-[#EDF5FF] hover:bg-[#2683F5] text-[#2683F5] hover:text-white text-[11.5px] font-medium transition-colors cursor-pointer shrink-0"
                                >
                                  <Eye className="w-3.5 h-3.5" />
                                  <span>大图播放</span>
                                </button>
                              )}
                            </div>
                          </div>
                        ) : (
                          <div className="flex items-center gap-3 p-3 rounded-xl border border-[#E5E8EE] bg-[#FAFBFD]">
                            <div
                              className={`w-10 h-10 rounded-lg flex items-center justify-center shrink-0 ${
                                isVoice
                                  ? "bg-[#ECFDF5] text-[#059669]"
                                  : "bg-[#FEF3C7] text-[#B45309]"
                              }`}
                            >
                              {isVoice ? <Mic className="w-4.5 h-4.5" /> : <Video className="w-4.5 h-4.5" />}
                            </div>
                            <div className="flex-1 min-w-0">
                              <div className="text-[13px] font-medium text-[#1F2329] truncate">
                                {item.media?.fileName || item.title || (isVoice ? "收藏语音" : "收藏视频")}
                              </div>
                              <div className="text-[11.5px] text-[#8F959E] flex items-center gap-2 mt-0.5">
                                {item.media?.duration ? (
                                  <span>时长 {formatDuration(item.media.duration)}</span>
                                ) : null}
                                {(item.media?.fileSize || item.size || 0) > 0 && (
                                  <span>{formatBytes(item.media?.fileSize || item.size || 0)}</span>
                                )}
                                <span>{item.media?.mediaExists ? "已缓存" : "仅索引 · 未缓存到本地"}</span>
                              </div>
                              {isVoice && (item.media?.audioWavUrl || item.media?.mediaUrl) && (
                                <audio
                                  controls
                                  preload="none"
                                  src={item.media?.audioWavUrl || item.media?.mediaUrl}
                                  className="mt-2 h-8 w-full max-w-[320px]"
                                />
                              )}
                            </div>
                            {item.media?.mediaExists && !item.media?.isPosterOnly && (
                              <button
                                type="button"
                                onClick={() => handleOpenMediaPreview(item)}
                                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md bg-[#EDF5FF] hover:bg-[#2683F5] text-[#2683F5] hover:text-white text-[12px] font-medium transition-colors cursor-pointer shrink-0"
                              >
                                <Eye className="w-3.5 h-3.5" />
                                <span>播放</span>
                              </button>
                            )}
                          </div>
                        )
                      )}

                      {/* Plain Text / Default Favorite */}
                      {!isImage &&
                        !isFile &&
                        !isLink &&
                        !isLocation &&
                        !isForward &&
                        !isVoice &&
                        !isVideo && (
                          <div>
                            {item.title && item.title !== textVal && (
                              <div className="text-[14px] font-semibold text-[#1F2329] mb-1">
                                {item.title}
                              </div>
                            )}
                            <p
                              className={`text-[13.5px] text-[#1F2329] leading-[1.65] whitespace-pre-wrap break-words select-text ${
                                isLongText && !isExpanded ? "line-clamp-6" : ""
                              }`}
                            >
                              {textVal || "（无文本摘要）"}
                            </p>
                            {isLongText && (
                              <button
                                type="button"
                                onClick={() =>
                                  setExpandedTextIds((prev) => ({
                                    ...prev,
                                    [item.localId]: !prev[item.localId],
                                  }))
                                }
                                className="mt-1.5 text-[12px] text-[#2683F5] hover:underline cursor-pointer"
                              >
                                {isExpanded ? "收起全文" : "展开全文"}
                              </button>
                            )}
                          </div>
                        )}
                    </div>

                    {/* Card Footer */}
                    <footer className="px-4 py-2.5 bg-[#FAFBFD] border-t border-[#F0F2F5] flex items-center justify-between gap-3 flex-wrap text-[12px]">
                      <div className="flex items-center gap-2 min-w-0 flex-wrap">
                        {/* Clickable sender */}
                        {item.senderName ? (
                          hasId(item.senderUid) ? (
                            <button
                              type="button"
                              onClick={() => onSelectUser(item.senderUid!)}
                              className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-white border border-[#E5E8EE] hover:border-[#2683F5] hover:text-[#2683F5] text-[#4E5969] transition-colors cursor-pointer"
                            >
                              <span
                                style={{ backgroundColor: hashColor(item.senderName) }}
                                className="w-4 h-4 rounded-full text-[9px] text-white font-semibold inline-flex items-center justify-center shrink-0"
                              >
                                {initials(item.senderName).slice(0, 1)}
                              </span>
                              <span className="truncate max-w-[140px]">{item.senderName}</span>
                            </button>
                          ) : (
                            <span className="inline-flex items-center gap-1 text-[#646A73]">
                              <User className="w-3.5 h-3.5 text-[#8F959E]" />
                              <span>{item.senderName}</span>
                            </span>
                          )
                        ) : null}

                        {item.convName && (
                          <span
                            className="text-[#8F959E] truncate max-w-[240px]"
                            title={`来源会话：${item.convName}`}
                          >
                            来自「{item.convName}」
                          </span>
                        )}

                        {item.favTimeText && (
                          <span className="text-[#98A2B3] tabular-nums">
                            · 收藏于 {item.favTimeText}
                          </span>
                        )}
                      </div>

                      {canJump && (
                        <button
                          type="button"
                          onClick={() =>
                            onJumpToMessage(item.targetConvLid!, item.targetMsgLid!)
                          }
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md bg-[#EDF5FF] hover:bg-[#2683F5] text-[#2683F5] hover:text-white text-[11.5px] font-medium transition-colors cursor-pointer shrink-0"
                        >
                          <MessageSquare className="w-3 h-3" />
                          <span>定位原消息</span>
                        </button>
                      )}
                    </footer>
                  </article>
                );
              })}
            </div>
          )}
        </div>
      </main>
    </div>
  );
}
