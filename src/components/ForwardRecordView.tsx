import { useEffect, useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  Cloud,
  ExternalLink,
  FileText,
  Film,
  Image as ImageIcon,
  Layers,
  Link2,
  Loader2,
  Phone,
} from "lucide-react";

import { NativeService, type ForwardDetail, type ForwardEntryItem } from "../mygo";
import { baseName, extOf, fileBadgeMeta, formatBytes, hasId, IMG_EXT, isOfficeDocument } from "../lib/format";
import type { LightboxTarget, PreviewTarget } from "../lib/previewTypes";
import { safeExternalUrl } from "../lib/sanitize";
import { Avatar } from "./Avatar";
import { DocumentPreviewPanel } from "./DocumentPreviewPanel";
import { FileTypeIcon } from "./FileTypeIcon";
import { MediaLightbox } from "./MediaLightbox";
import { ContactCardBlock, LocationCardBlock, RichCardMarkupLines } from "./message/MessageCards";
import { renderRichMessageText } from "./message/richText";
import { TrafficLights } from "./TrafficLights";
import { VideoPlayer } from "./VideoPlayer";
import { VoiceMessagePlayer } from "./VoiceMessagePlayer";

function ForwardEntryRow({
  item,
  depth = 0,
  onOpenLightbox,
  onPreviewFile,
}: {
  item: ForwardEntryItem;
  depth?: number;
  onOpenLightbox: (target: LightboxTarget) => void;
  onPreviewFile: (target: PreviewTarget) => void;
}) {
  const [subExpanded, setSubExpanded] = useState(false);
  const media = item.media;
  const imgSrc = media?.mediaUrl || media?.thumbUrl || media?.externalUrl || "";
  const isImageKind =
    item.kind === "图片" ||
    item.kind === "表情" ||
    Boolean(media?.mediaMime?.startsWith("image/")) ||
    Boolean(media?.fileName && IMG_EXT.has(extOf(media.fileName)));

  const renderBody = () => {
    // Nested merged-forward sub-record
    if ((item.subItems && item.subItems.length > 0) || item.kind === "合并转发") {
      const subItems = item.subItems || [];
      return (
        <div className="mt-1">
          <button
            type="button"
            onClick={() => subItems.length > 0 && setSubExpanded((v) => !v)}
            className="w-[300px] max-w-full text-left bg-[#fafbfc] hover:bg-[#f4f7fc] border border-[#e5e7eb] hover:border-[#2683f5]/50 rounded-[8px] px-3.5 py-2.5 transition cursor-pointer"
          >
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 min-w-0">
                <Layers className="w-3.5 h-3.5 text-[#2683f5] shrink-0" />
                <span className="text-[13.5px] font-medium text-[#1f2329] truncate">
                  {item.forwardTitle || "聊天记录"}
                </span>
              </div>
              {subItems.length > 0 &&
                (subExpanded ? (
                  <ChevronDown className="w-3.5 h-3.5 text-[#8f959e] shrink-0" />
                ) : (
                  <ChevronRight className="w-3.5 h-3.5 text-[#8f959e] shrink-0" />
                ))}
            </div>
            <div className="mt-1 text-[11.5px] text-[#8f959e]">
              {item.forwardCount ? `包含 ${item.forwardCount} 条嵌套记录` : "嵌套聊天记录"}
              {subItems.length > 0 ? (subExpanded ? " · 点击收起" : " · 点击展开") : ""}
            </div>
          </button>

          {subExpanded && subItems.length > 0 && (
            <div className="mt-2 ml-3 pl-3.5 border-l-2 border-[#dce7f7] divide-y divide-[#f2f4f7]">
              {subItems.map((sub, si) => (
                <ForwardEntryRow
                  key={si}
                  item={sub}
                  depth={depth + 1}
                  onOpenLightbox={onOpenLightbox}
                  onPreviewFile={onPreviewFile}
                />
              ))}
            </div>
          )}
        </div>
      );
    }

    // Image / Sticker
    if (isImageKind && (item.kind === "图片" || item.kind === "表情")) {
      if (imgSrc) {
        const title = media?.fileName || (media?.localPath ? baseName(media.localPath) : "转发图片");
        return (
          <button
            type="button"
            onClick={() => onOpenLightbox({ src: imgSrc, title, localPath: media?.localPath })}
            className="inline-block w-fit rounded-[6px] overflow-hidden border border-[#eaecef] hover:border-[#cfd6df] transition cursor-zoom-in bg-[#fafbfc]"
          >
            <img
              src={imgSrc}
              alt={title}
              loading="lazy"
              className="block max-w-[340px] max-h-[280px] object-contain"
            />
          </button>
        );
      }
      return (
        <div className="inline-flex items-center gap-2 px-3 py-2 rounded-[7px] border border-[#eaecef] bg-[#fafbfc] text-[12.5px] text-[#8f959e]">
          <ImageIcon className="w-4 h-4 shrink-0 text-[#aeb6c2]" />
          <span>{item.kind === "表情" ? "表情未缓存到本地" : "图片未缓存到本地"}</span>
        </div>
      );
    }

    // Voice
    if (item.kind === "语音") {
      return (
        <VoiceMessagePlayer
          mediaUrl={media?.mediaUrl}
          audioWavUrl={media?.audioWavUrl}
          duration={media?.duration}
          mediaExists={media?.mediaExists}
        />
      );
    }

    // Video
    if (item.kind === "视频") {
      if (media?.mediaExists && media.mediaUrl) {
        return (
          <VideoPlayer
            src={media.mediaUrl}
            localPath={media.localPath}
            fileName={media.fileName || "视频消息"}
            mediaMime={media.mediaMime}
            isPosterOnly={media.isPosterOnly}
            duration={media.duration}
            variant="bubble"
            onOpenLightbox={onOpenLightbox}
          />
        );
      }
      return (
        <div className="inline-flex items-center gap-2 px-3 py-2 rounded-[7px] border border-[#eaecef] bg-[#fafbfc] text-[12.5px] text-[#8f959e]">
          <Film className="w-4 h-4 shrink-0 text-[#2683f5]" />
          <span>{media?.fileName || "视频消息"} · 未缓存到本地</span>
        </div>
      );
    }

    // File / Cloud File
    if (item.kind === "文件" || item.kind === "云文件" || (media?.fileName && !isImageKind)) {
      const fname = media?.fileName || item.text || "未命名文件";
      const badge = fileBadgeMeta(fname);
      const canOpen = Boolean(media?.mediaUrl || media?.localPath);
      const target: PreviewTarget = {
        fileName: fname,
        mediaUrl: media?.mediaUrl,
        localPath: media?.localPath,
        fileSize: media?.fileSize,
        mediaMime: media?.mediaMime,
        ext: extOf(fname),
      };
      return (
        <div className="inline-flex items-center gap-2 max-w-full">
          <button
            type="button"
            disabled={!canOpen}
            onClick={() => canOpen && onPreviewFile(target)}
            className={`w-[280px] max-w-full bg-white border rounded-[8px] px-3.5 py-2.5 flex items-center justify-between gap-3 text-left transition ${
              canOpen
                ? "border-[#e5e7eb] hover:border-[#2683f5]/60 cursor-pointer"
                : "border-[#eceef2] opacity-80 cursor-default"
            }`}
          >
            <div className="min-w-0 flex-1">
              <div className="text-[13px] text-[#1f2329] line-clamp-2 break-all">{fname}</div>
              <div className="text-[11px] text-[#8f959e] mt-1 flex items-center gap-1.5">
                {media?.fileSize ? <span className="tabular-nums">{formatBytes(media.fileSize)}</span> : null}
                <span>{canOpen ? badge.desc : "原文件未缓存到本地"}</span>
              </div>
            </div>
            <FileTypeIcon fileName={fname} mimeType={media?.mediaMime} size={38} />
          </button>
          {media?.localPath && (
            <button
              type="button"
              onClick={() => void NativeService.openLocalFile(media.localPath!)}
              className="p-2 rounded-lg border border-[#e5e7eb] text-[#646a73] hover:text-[#2683f5] hover:border-[#2683f5]/50 transition cursor-pointer"
              title="用系统默认应用打开"
            >
              <ExternalLink className="w-3.5 h-3.5" />
            </button>
          )}
        </div>
      );
    }

    // Contact Card
    if (item.contactCard) {
      return <ContactCardBlock card={item.contactCard} compact />;
    }

    // Location
    if (item.location) {
      return <LocationCardBlock location={item.location} variant="compact" />;
    }

    // Rich Card (Link / OA / WeDoc / WeDrive / Call)
    if (item.card) {
      const card = item.card;
      if (card.cardKind === "call") {
        return (
          <div className="inline-flex items-center gap-2 rounded-[7px] bg-[#f4f6f9] px-3 py-1.5 text-[13px] text-[#1f2329]">
            <Phone className="w-3.5 h-3.5 text-[#2683f5]" />
            <span>{item.text || card.title || "语音/视频通话"}</span>
          </div>
        );
      }
      const href = safeExternalUrl(card.url) || safeExternalUrl(card.weDriveLink);
      return (
        <div className="w-[340px] max-w-full bg-white border border-[#e5e7eb] rounded-[8px] overflow-hidden">
          <div className="px-3.5 py-2.5">
            <div className="flex items-start justify-between gap-2">
              <div className="text-[13.5px] font-medium text-[#1f2329] leading-snug break-words">
                {href ? (
                  <a href={href} target="_blank" rel="noopener noreferrer" className="hover:text-[#2683f5] transition">
                    {card.title || item.text || "分享卡片"}
                  </a>
                ) : (
                  card.title || item.text || "分享卡片"
                )}
              </div>
              <div className="w-7 h-7 rounded-[6px] bg-[#eef5ff] text-[#2683f5] flex items-center justify-center shrink-0">
                {card.cardKind === "wedrive" ? (
                  <Cloud className="w-3.5 h-3.5" />
                ) : card.cardKind === "wedoc" ? (
                  <FileText className="w-3.5 h-3.5" />
                ) : (
                  <Link2 className="w-3.5 h-3.5" />
                )}
              </div>
            </div>
            <RichCardMarkupLines desc={card.desc} />
          </div>
          {href && (
            <a
              href={href}
              target="_blank"
              rel="noopener noreferrer"
              className="px-3.5 py-1.5 border-t border-[#f0f1f4] flex items-center justify-between text-[11.5px] text-[#5c6470] hover:text-[#2683f5] hover:bg-[#fafbfc] transition"
            >
              <span>{card.actionText || "查看详情"}</span>
              <ChevronRight className="w-3.5 h-3.5" />
            </a>
          )}
        </div>
      );
    }

    // Default text content
    if (item.text) {
      return (
        <div className="text-[14px] leading-[1.6] text-[#1f2329] whitespace-pre-wrap break-words select-text">
          {renderRichMessageText(item.text)}
        </div>
      );
    }

    return <div className="text-[12.5px] text-[#9aa1ac]">[{item.kind || "消息"}]</div>;
  };

  return (
    <article className={depth === 0 ? "py-3.5" : "py-2.5"}>
      <div className="flex items-center gap-2 mb-1.5 select-text">
        <Avatar name={item.senderName || "成员"} avatarUrl={item.senderAvatarUrl} size={depth === 0 ? 22 : 18} />
        <span className="text-[12.5px] font-medium text-[#4e5969] truncate">{item.senderName || "未知发送人"}</span>
        {item.corpName && (
          <span className="text-[10.5px] px-1.5 py-0.25 rounded bg-[#f2f4f7] text-[#78808c] truncate max-w-[160px]">
            {item.corpName}
          </span>
        )}
        {item.timeLabel && (
          <span className="text-[11.5px] text-[#9aa1ac] tabular-nums ml-auto shrink-0">{item.timeLabel}</span>
        )}
      </div>
      <div className="pl-[30px]">{renderBody()}</div>
    </article>
  );
}

export interface ForwardRecordViewProps {
  msgLid?: string;
  favLocalId?: string;
}

export function ForwardRecordView({ msgLid, favLocalId }: ForwardRecordViewProps) {
  const params = new URLSearchParams(window.location.search);
  const resolvedFavId = hasId(favLocalId) ? favLocalId : (params.get("fav") || "").trim();
  const resolvedLid = hasId(msgLid) ? msgLid : (params.get("msg") || "").trim();

  const [record, setRecord] = useState<ForwardDetail | null>(null);
  const [error, setError] = useState("");
  const [lightbox, setLightbox] = useState<LightboxTarget | null>(null);
  const [previewTarget, setPreviewTarget] = useState<PreviewTarget | null>(null);

  const handlePreviewFile = (target: PreviewTarget) => {
    if (isOfficeDocument(target.fileName, target.localPath, target.ext, target.mediaMime)) {
      if (target.localPath) {
        void NativeService.openLocalFile(target.localPath).catch(() => {});
      }
      return;
    }
    setPreviewTarget(target);
  };

  useEffect(() => {
    const useFav = hasId(resolvedFavId);
    if (!useFav && !hasId(resolvedLid)) {
      setError("缺少合并转发消息编号");
      return;
    }
    let active = true;
    setRecord(null);
    setError("");
    const req = useFav
      ? NativeService.getFavoriteForwardDetail(resolvedFavId)
      : NativeService.getForwardDetail(resolvedLid);
    void req
      .then((res) => {
        if (!active) return;
        setRecord(res);
        document.title = res.title || "聊天记录";
      })
      .catch((e) => {
        if (!active) return;
        setError(e instanceof Error ? e.message : String(e));
      });
    return () => {
      active = false;
    };
  }, [resolvedFavId, resolvedLid]);

  return (
    <div className="h-screen w-screen flex flex-col bg-white text-[#1f2329] overflow-hidden">
      {/* macOS Hidden Title Bar */}
      <header className="relative h-[44px] shrink-0 flex items-center justify-center px-24 drag-region bg-white border-b border-[#f0f1f4] select-none">
        <div className="absolute left-3.5 top-1/2 -translate-y-1/2">
          <TrafficLights />
        </div>
        <div className="flex items-baseline gap-2 min-w-0">
          <h1 className="text-[14px] font-medium text-[#1f2329] truncate">{record?.title || "聊天记录"}</h1>
          {record && record.totalCount > 0 && (
            <span className="text-[11.5px] text-[#9aa1ac] shrink-0 tabular-nums">共 {record.totalCount} 条</span>
          )}
        </div>
      </header>

      {/* Main split body (timeline + optional inline file previewer) */}
      <div className="flex-1 flex min-h-0 overflow-hidden">
        <main className="flex-1 overflow-y-auto thin-scroll px-6 pb-8 min-w-0">
          {!record && !error && (
            <div className="h-full flex items-center justify-center gap-2 text-xs text-[#8f959e]">
              <Loader2 className="w-4 h-4 animate-spin text-[#2683f5]" />
              <span>正在加载聊天记录…</span>
            </div>
          )}
          {error && <div className="py-12 text-center text-xs text-red-500">{error}</div>}

          {record && record.groups.length === 0 && (
            <div className="py-12 text-center text-xs text-[#9aa1ac]">该合并转发记录内容为空</div>
          )}

          {record &&
            record.groups.map((group, gi) => (
              <section key={`${group.dateHeader}-${gi}`} className={gi > 0 ? "mt-5" : "mt-2"}>
                {group.dateHeader && (
                  <div className="flex items-center gap-3 my-2.5 select-none">
                    <div className="flex-1 h-px bg-[#f0f1f4]" />
                    <span className="text-[12px] text-[#7f8794] tabular-nums">{group.dateHeader}</span>
                    <div className="flex-1 h-px bg-[#f0f1f4]" />
                  </div>
                )}

                <div className="divide-y divide-[#f0f1f4]">
                  {group.items.map((item, ii) => (
                    <ForwardEntryRow
                      key={ii}
                      item={item}
                      onOpenLightbox={setLightbox}
                      onPreviewFile={handlePreviewFile}
                    />
                  ))}
                </div>
              </section>
            ))}
        </main>

        {previewTarget && (
          <div className="w-[46%] min-w-[320px] max-w-[560px] h-full shrink-0 border-l border-[#eaecef]">
            <DocumentPreviewPanel target={previewTarget} onClose={() => setPreviewTarget(null)} />
          </div>
        )}
      </div>

      <MediaLightbox target={lightbox} onClose={() => setLightbox(null)} />
    </div>
  );
}
