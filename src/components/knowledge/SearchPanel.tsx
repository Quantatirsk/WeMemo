import { useRef, useState } from "react";
import {
  Camera,
  FileText,
  Film,
  Image as ImageIcon,
  Loader2,
  MessageSquare,
  Mic,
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
import { MODALITY_OPTIONS, modalityLabel, type ModalityFilter, type SearchMode } from "./helpers";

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
  const [imagePreview, setImagePreview] = useState<string>("");
  const [searching, setSearching] = useState(false);
  const [searchRes, setSearchRes] = useState<SearchResult | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const searchSeqRef = useRef(0);

  const isReady = status?.state === "ready";
  const hasVectors =
    (status?.counts.embeddedEpisodes ?? 0) +
      (status?.counts.embeddedImages ?? 0) +
      (status?.counts.embeddedAudios ?? 0) +
      (status?.counts.embeddedVideos ?? 0) +
      (status?.counts.docUnits ?? 0) >
    0;

  const handleSearch = async () => {
    const q = query.trim();
    if (!q && !imagePreview) return;
    const seq = ++searchSeqRef.current;
    setSearching(true);
    onNotice(null);
    try {
      const res = await NativeService.searchKG({
        query: q,
        imageBase64: imagePreview || undefined,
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

  const handleImagePick = (file: File | null) => {
    if (!file) return;
    if (file.size > 20 * 1024 * 1024) {
      onNotice({ tone: "err", text: "参考图片不能超过 20 MB，请选择更小的图片" });
      if (fileInputRef.current) fileInputRef.current.value = "";
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") {
        setImagePreview(reader.result);
      }
    };
    reader.readAsDataURL(file);
  };

  return (
    <div className="max-w-5xl mx-auto px-6 py-5 space-y-4">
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
              placeholder="输入自然语言描述搜聊天、零 OCR 搜截图、零 ASR 搜语音、搜音视频、或跨 PDF 扫描页与 Word 正文…"
              className="flex-1 bg-transparent text-[13px] text-[#111827] placeholder-[#9ca3af] focus:outline-none"
            />
            {query && (
              <button
                type="button"
                onClick={() => setQuery("")}
                className="text-[#9ca3af] hover:text-[#374151]"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            )}
          </div>

          <input
            ref={fileInputRef}
            type="file"
            accept="image/*"
            className="hidden"
            onChange={(e) => handleImagePick(e.target.files?.[0] ?? null)}
          />
          <button
            type="button"
            onClick={() => fileInputRef.current?.click()}
            title="上传参考图片以图搜图 / 以图搜聊天"
            className={`h-10 px-3 rounded-lg border text-[12px] font-medium flex items-center gap-1.5 transition-colors cursor-pointer ${
              imagePreview
                ? "border-[#2683f5] bg-[#eff6ff] text-[#2683f5]"
                : "border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[#374151]"
            }`}
          >
            <Camera className="w-4 h-4" />
            以图搜
          </button>

          <button
            type="button"
            onClick={() => void handleSearch()}
            disabled={searching || (!query.trim() && !imagePreview)}
            className="h-10 px-4 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[12.5px] font-medium flex items-center gap-1.5 transition-colors cursor-pointer"
          >
            {searching ? <Loader2 className="w-4 h-4 animate-spin" /> : <Sparkles className="w-4 h-4" />}
            跨模态搜索
          </button>
        </div>

        {imagePreview && (
          <div className="flex items-center gap-2.5 px-2.5 py-2 rounded-lg bg-[#f8fafc] border border-[#e5e7eb]">
            <img
              src={imagePreview}
              alt="查询图片"
              className="w-11 h-11 rounded-md object-cover border border-[#e5e7eb]"
            />
            <div className="flex-1 min-w-0 text-[12px]">
              <div className="font-medium text-[#111827]">已附加视觉查询图片</div>
              <div className="text-[#6b7280] text-[11px]">
                可单独以图搜图，也可同时输入文字进行图文融合检索
              </div>
            </div>
            <button
              type="button"
              onClick={() => {
                setImagePreview("");
                if (fileInputRef.current) fileInputRef.current.value = "";
              }}
              className="p-1 text-[#9ca3af] hover:text-[#374151]"
            >
              <X className="w-4 h-4" />
            </button>
          </div>
        )}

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
              title="仅在自己参与过的对话段中检索"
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
              <option value="hybrid">混合 WRRF (推荐)</option>
              <option value="vector">纯语义向量</option>
              <option value="fulltext">纯全文关键词</option>
            </select>
          </div>
        </div>
      </div>

      {!isReady ? (
        <div className="rounded-xl border border-dashed border-[#d1d5db] bg-white p-8 text-center space-y-3">
          <div className="w-11 h-11 mx-auto rounded-full bg-[#eff6ff] text-[#2683f5] flex items-center justify-center">
            <Sparkles className="w-5 h-5" />
          </div>
          <div className="text-[14px] font-semibold text-[#111827]">
            尚未启用本地知识图谱与全模态向量索引
          </div>
          <p className="text-[12.5px] text-[#6b7280] max-w-lg mx-auto leading-relaxed">
            底层内置官方 <strong>RelateDB v1.7.0</strong> 轻量图数据库与{" "}
            <strong>wememo-anydoc</strong> 文档解析引擎，并直连{" "}
            <strong>WeMM-Embedding-Omni-3B</strong>（512d FLOAT16），支持文/图/语音/音视频与扫描 PDF 统一跨模态检索。
          </p>
          <div className="flex items-center justify-center gap-2 pt-1">
            <button
              type="button"
              onClick={onStartSync}
              className="h-8 px-4 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[12.5px] font-medium cursor-pointer"
            >
              一键开启并首次同步
            </button>
            <button
              type="button"
              onClick={onOpenSettings}
              className="h-8 px-3.5 rounded-lg border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[#374151] text-[12.5px] font-medium cursor-pointer"
            >
              查看配置与 MCP
            </button>
          </div>
        </div>
      ) : !searchRes ? (
        <div className="rounded-xl border border-[#e5e7eb] bg-white p-6 text-center space-y-2.5">
          <div className="text-[13px] font-medium text-[#374151]">
            {hasVectors
              ? "知识图谱已就绪，试试这些全模态与文档跨模态查询："
              : "图谱尚未同步，点击右上角「开始同步」构建多模态向量索引"}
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
                    共命中 <strong className="text-[#111827]">{items.length}</strong> 条 · 耗时{" "}
                    <strong className="text-[#111827]">{searchRes.elapsedMs} ms</strong>
                    {searchRes.usedVector && " · 向量"}
                    {searchRes.usedFulltext && " + 全文"}
                  </span>
                  {searchRes.fallbackNote && (
                    <span className="text-[#b45309] bg-[#fffbeb] px-2 py-0.5 rounded border border-[#fde68a]">
                      {searchRes.fallbackNote}
                    </span>
                  )}
                </div>

                {items.length === 0 ? (
                  <div className="rounded-xl border border-[#e5e7eb] bg-white p-8 text-center text-[13px] text-[#6b7280]">
                    未找到匹配结果，可以尝试切换「全部」模态或放宽年份筛选。
                  </div>
                ) : (
                  <div className="space-y-2">
                    {items.map((hit: KGSearchHit) => (
                <div
                  key={`${hit.kind}-${hit.id}`}
                  className="rounded-xl border border-[#e5e7eb] bg-white hover:border-[#bfdbfe] p-3.5 transition-colors flex items-start gap-3"
                >
                  {hit.modality === "image" && hit.mediaUrl ? (
                    <button
                      type="button"
                      onClick={() =>
                        onOpenLightbox?.({
                          src: hit.mediaUrl!,
                          localPath: hit.localPath || "",
                          title: hit.fileName || "图片",
                        })
                      }
                      className="w-16 h-16 rounded-lg overflow-hidden border border-[#e5e7eb] shrink-0 bg-[#f3f4f6] cursor-pointer"
                    >
                      <img src={hit.mediaUrl} alt={hit.fileName || "图片"} className="w-full h-full object-cover" />
                    </button>
                  ) : (
                    <div className="w-10 h-10 rounded-lg bg-[#f3f4f6] text-[#4b5563] flex items-center justify-center shrink-0 mt-0.5">
                      {hit.modality === "audio" ? (
                        <Mic className="w-4 h-4 text-[#059669]" />
                      ) : hit.modality === "video" ? (
                        <Film className="w-4 h-4 text-[#7c3aed]" />
                      ) : hit.modality === "file" ? (
                        <FileText className="w-4 h-4 text-[#d97706]" />
                      ) : hit.modality === "image" ? (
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
                      {hit.kind === "doc_unit" && (
                        <span
                          className={`px-1.5 py-0.5 rounded text-[10.5px] font-medium ${
                            hit.unitKind === "visual_page"
                              ? "bg-[#fef3c7] text-[#92400e]"
                              : hit.unitKind === "embedded_image"
                                ? "bg-[#f3e8ff] text-[#6b21a8]"
                                : "bg-[#ecfdf5] text-[#065f46]"
                          }`}
                        >
                          {hit.unitKind === "visual_page"
                            ? `PDF 第 ${hit.pageNum ?? 1} 页视觉`
                            : hit.unitKind === "embedded_image"
                              ? "文档内嵌图表"
                              : "文档正文"}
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

                    {hit.fileName && hit.modality === "file" && (
                      <div className="mt-1 text-[12px] font-medium text-[#1f2937] truncate">
                        {hit.fileName}
                      </div>
                    )}

                    <p className="mt-1 text-[12.5px] text-[#374151] leading-relaxed line-clamp-3">
                      {hit.snippet || hit.fileName || "[多模态消息]"}
                    </p>

                    {hit.modality === "audio" && hit.mediaUrl && (
                      <audio controls preload="none" src={hit.mediaUrl} className="mt-2 h-8 w-64 max-w-full" />
                    )}

                    <div className="mt-2 flex items-center gap-2 text-[11px] text-[#9ca3af]">
                      <span>{hit.matchReason}</span>
                      <span>· 相关度 {(hit.score * 100).toFixed(1)}%</span>
                      <div className="ml-auto flex items-center gap-3">
                        {hit.modality === "file" && hit.localPath && onPreviewFile && (
                          <button
                            type="button"
                            onClick={() =>
                              onPreviewFile({
                                fileName: hit.fileName || "文档",
                                ext: hit.fileExt || "",
                                localPath: hit.localPath!,
                                mediaUrl: hit.mediaUrl || "",
                              })
                            }
                            className="text-[#059669] hover:underline font-medium cursor-pointer"
                          >
                            用默认程序打开
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => onJumpToMessage(hit.convLid, hit.msgLid)}
                          className="text-[#2683f5] hover:underline font-medium cursor-pointer"
                        >
                          跳转到原消息 →
                        </button>
                      </div>
                    </div>
                  </div>
                </div>
              ))}
            </div>
          )}
              </>
            );
          })()}
        </div>
      )}
    </div>
  );
}
