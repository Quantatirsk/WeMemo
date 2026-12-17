import { useEffect, useMemo, useState } from "react";
import {
  AlertCircle,
  Check,
  Copy,
  ExternalLink,
  FileArchive,
  FileText,
  FolderOpen,
  Loader2,
  Search,
  X,
} from "lucide-react";

import { NativeService, type ZipListing } from "../mygo";
import { decodeSmartText, sliceAtNewline } from "../lib/encoding";
import { baseName, classifyPreviewKind, fileBadgeMeta, formatBytes, type PreviewKind } from "../lib/format";
import type { PreviewTarget } from "../lib/previewTypes";
import { sanitizeHtml } from "../lib/sanitize";
import { FileTypeIcon } from "./FileTypeIcon";
import { VideoPlayer } from "./VideoPlayer";
import { VoiceMessagePlayer } from "./VoiceMessagePlayer";

function resolvePreviewKind(target: PreviewTarget): PreviewKind {
  const mime = (target.mediaMime || "").toLowerCase();
  // Honor actual sniffed image MIME / poster-only flag BEFORE extension so JPEG thumbnails
  // saved by WeCom with .MOV/.MP4 filenames are never fed into <video>.
  if (target.isPosterOnly) return "video";
  if (mime.startsWith("image/")) return "image";

  const hint = target.ext ? `file.${target.ext.replace(/^\./, "")}` : "";
  const fromExt = classifyPreviewKind(target.localPath || hint, target.fileName || hint);
  if (fromExt !== "other") return fromExt;

  if (mime === "text/markdown") return "markdown";
  if (mime === "text/html") return "html";
  if (mime === "application/zip" || mime === "application/x-zip-compressed") return "zip";
  if (mime.startsWith("video/")) return "video";
  if (mime.startsWith("audio/")) return "audio";
  if (mime.startsWith("text/") || mime === "application/json" || mime === "application/xml") return "text";
  return "other";
}

export function DocumentPreviewPanel({ target, onClose }: { target: PreviewTarget; onClose: () => void }) {
  const name = target.fileName || (target.localPath ? baseName(target.localPath) : "本地文件");
  const kind: PreviewKind = resolvePreviewKind(target);
  const badge = fileBadgeMeta(name || (target.ext ? `file.${target.ext}` : ""));
  const url = target.mediaUrl || "";
  const localPath = target.localPath || "";

  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [bytes, setBytes] = useState<Uint8Array | null>(null);
  const [textContent, setTextContent] = useState("");
  const [textEncoding, setTextEncoding] = useState("");
  const [textTruncated, setTextTruncated] = useState(false);
  const [mdHtml, setMdHtml] = useState("");
  const [zipListing, setZipListing] = useState<ZipListing | null>(null);
  const [zipQuery, setZipQuery] = useState("");
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    let canceled = false;
    setLoading(true);
    setError("");
    setBytes(null);
    setTextContent("");
    setTextEncoding("");
    setTextTruncated(false);
    setMdHtml("");
    setZipListing(null);
    setZipQuery("");

    if (kind === "zip") {
      if (!localPath) {
        setError("压缩包未缓存在本地，无法读取目录");
        setLoading(false);
        return;
      }
      void (async () => {
        try {
          const listing = await NativeService.inspectZip(localPath);
          if (!canceled) setZipListing(listing);
        } catch (e) {
          if (!canceled) setError(e instanceof Error ? e.message : String(e));
        } finally {
          if (!canceled) setLoading(false);
        }
      })();
      return () => {
        canceled = true;
      };
    }

    if (kind === "other" || kind === "image" || kind === "video" || kind === "audio") {
      setLoading(false);
      return;
    }

    if (!url) {
      setError("原文件未缓存到本地，无法预览");
      setLoading(false);
      return;
    }

    const controller = new AbortController();
    void (async () => {
      try {
        const resp = await fetch(url, { signal: controller.signal });
        if (!resp.ok) throw new Error(`无法读取文件 (${resp.status})`);
        const buf = new Uint8Array(await resp.arrayBuffer());
        if (canceled) return;
        setBytes(buf);

        if (kind === "markdown" || kind === "text" || kind === "html") {
          const { slice, truncated } = sliceAtNewline(buf, 2 * 1024 * 1024);
          const { text: decoded, encoding } = decodeSmartText(slice);
          setTextContent(decoded);
          setTextEncoding(encoding);
          setTextTruncated(truncated);
          if (kind === "markdown") {
            const { marked } = await import("marked");
            const rendered = await marked.parse(decoded, { gfm: true, breaks: true });
            if (!canceled) setMdHtml(sanitizeHtml(rendered));
          }
        }
      } catch (e) {
        if (!canceled && !(e instanceof DOMException && e.name === "AbortError")) {
          setError(e instanceof Error ? e.message : String(e));
        }
      } finally {
        if (!canceled) setLoading(false);
      }
    })();

    return () => {
      canceled = true;
      controller.abort();
    };
  }, [url, localPath, kind, name, target.ext]);

  const filteredZipEntries = useMemo(() => {
    if (!zipListing) return [];
    const files = zipListing.entries.filter((e) => !e.isDir);
    const q = zipQuery.trim().toLowerCase();
    if (!q) return files;
    return files.filter((e) => e.name.toLowerCase().includes(q));
  }, [zipListing, zipQuery]);

  const copyText = async () => {
    if (!textContent) return;
    try {
      await navigator.clipboard.writeText(textContent);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      // ignore clipboard errors
    }
  };

  const sizeLabel =
    typeof target.fileSize === "number" && target.fileSize > 0
      ? formatBytes(target.fileSize)
      : bytes
        ? formatBytes(bytes.byteLength)
        : "";

  return (
    <div className="h-full flex flex-col bg-white min-w-0">
      {/* Header bar */}
      <div className="h-[52px] shrink-0 px-3.5 border-b border-[#E6EAF0] flex items-center justify-between gap-2 drag-region bg-white">
        <div className="flex items-center gap-2 min-w-0">
          <FileTypeIcon fileName={name || (target.ext ? `file.${target.ext}` : "")} mimeType={target.mediaMime} size={24} />
          <div className="min-w-0 flex items-baseline gap-1.5">
            <span className="text-[13px] font-medium text-[#1f2329] truncate" title={name}>
              {name}
            </span>
            {sizeLabel && (
              <span className="text-[11px] text-[#9aa1ac] shrink-0 tabular-nums">{sizeLabel}</span>
            )}
            {textEncoding && textEncoding !== "UTF-8" && (
              <span className="text-[10px] px-1.5 py-0.5 rounded bg-[#f2f4f7] text-[#646a73] shrink-0">
                {textEncoding}
              </span>
            )}
          </div>
        </div>

        <div className="flex items-center gap-1 shrink-0 no-drag">
          {(kind === "text" || kind === "markdown") && textContent && (
            <button
              type="button"
              onClick={() => void copyText()}
              className="p-1.5 rounded-md text-[#646a73] hover:bg-[#f2f4f7] hover:text-[#1f2329] cursor-pointer"
              title="复制全文"
            >
              {copied ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
            </button>
          )}
          {localPath && (
            <>
              <button
                type="button"
                onClick={() => void NativeService.openLocalFile(localPath)}
                className="px-2 py-1 rounded-md text-[12px] text-[#5c6470] hover:bg-[#f2f4f7] hover:text-[#1f2329] inline-flex items-center gap-1 cursor-pointer"
                title="用系统默认应用打开"
              >
                <ExternalLink className="w-3.5 h-3.5" />
                <span>打开</span>
              </button>
              <button
                type="button"
                onClick={() => void NativeService.revealLocalFile(localPath)}
                className="p-1.5 rounded-md text-[#646a73] hover:bg-[#f2f4f7] hover:text-[#1f2329] cursor-pointer"
                title="在访达中显示"
              >
                <FolderOpen className="w-3.5 h-3.5" />
              </button>
            </>
          )}
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-md text-[#8f959e] hover:bg-[#f2f4f7] hover:text-[#1f2329] cursor-pointer"
            title="关闭预览"
          >
            <X className="w-4 h-4" />
          </button>
        </div>
      </div>

      {/* Body */}
      {loading ? (
        <div className="flex-1 flex flex-col items-center justify-center gap-2 text-xs text-[#8f959e]">
          <Loader2 className="w-5 h-5 animate-spin text-[#2683f5]" />
          <span>正在加载文档预览…</span>
        </div>
      ) : error ? (
        <div className="flex-1 flex flex-col items-center justify-center gap-3 p-6 text-center">
          <AlertCircle className="w-8 h-8 text-amber-500" />
          <p className="text-xs text-[#646a73] max-w-xs">{error}</p>
          {localPath && (
            <button
              type="button"
              onClick={() => void NativeService.openLocalFile(localPath)}
              className="px-3.5 py-1.5 rounded-lg bg-[#2683f5] text-white text-xs font-medium hover:bg-[#1a73e8] cursor-pointer"
            >
              用系统默认应用打开
            </button>
          )}
        </div>
      ) : kind === "markdown" ? (
        <div className="flex-1 flex flex-col min-h-0">
          <div
            className="flex-1 overflow-auto thin-scroll p-6 md-prose text-[13.5px] text-[#1f2329] select-text"
            dangerouslySetInnerHTML={{ __html: mdHtml }}
          />
          {textTruncated && (
            <div className="py-2 text-center text-[11.5px] text-[#8f959e] border-t border-[#eaecef] bg-white shrink-0">
              文件较大，已预览前 2 MB 内容；点击右上角「打开」查看完整文件
            </div>
          )}
        </div>
      ) : kind === "text" ? (
        <div className="flex-1 flex flex-col min-h-0 bg-[#fafbfc]">
          <pre className="flex-1 overflow-auto thin-scroll p-4 text-[12px] leading-relaxed font-mono text-[#1f2329] whitespace-pre-wrap break-words select-text">
            {textContent}
          </pre>
          {textTruncated && (
            <div className="py-2 text-center text-[11.5px] text-[#8f959e] border-t border-[#eaecef] bg-white">
              文件较大，已预览前 2 MB 内容；点击右上角「打开」查看完整文件
            </div>
          )}
        </div>
      ) : kind === "html" ? (
        <div className="flex-1 flex flex-col min-h-0">
          <iframe title={name} srcDoc={textContent} sandbox="" className="flex-1 w-full border-0 bg-white" />
          {textTruncated && (
            <div className="py-2 text-center text-[11.5px] text-[#8f959e] border-t border-[#eaecef] bg-white shrink-0">
              文件较大，已预览前 2 MB 内容；点击右上角「打开」查看完整文件
            </div>
          )}
        </div>
      ) : kind === "zip" && zipListing ? (
        <div className="flex-1 flex flex-col min-h-0 p-4">
          <div className="text-xs text-[#8f959e] mb-2.5 flex items-center justify-between gap-2 shrink-0">
            <span className="inline-flex items-center gap-1.5">
              <FileArchive className="w-3.5 h-3.5 text-[#7c5cfa]" />
              <span>
                共 {zipListing.totalFiles} 个文件 · {formatBytes(zipListing.totalSize)}
              </span>
              {zipListing.hiddenMetaCount > 0 && (
                <span className="text-[11px] text-[#9aa1ac]">（已忽略 {zipListing.hiddenMetaCount} 个系统隐藏项）</span>
              )}
            </span>
          </div>
          {zipListing.totalFiles > 12 && (
            <div className="relative mb-2.5 shrink-0">
              <Search className="w-3.5 h-3.5 text-[#9aa1ac] absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                type="text"
                value={zipQuery}
                onChange={(e) => setZipQuery(e.target.value)}
                placeholder="筛选压缩包内文件名…"
                className="w-full h-[28px] pl-7 pr-6 rounded-md bg-[#f4f5f7] text-[12px] text-[#1f2329] placeholder:text-[#9aa1ac] outline-none focus:ring-1 focus:ring-[#2683f5]/40"
              />
              {zipQuery && (
                <button
                  type="button"
                  onClick={() => setZipQuery("")}
                  className="absolute right-2 top-1/2 -translate-y-1/2 text-[#9aa1ac] hover:text-[#646a73] cursor-pointer"
                >
                  <X className="w-3 h-3" />
                </button>
              )}
            </div>
          )}
          <div className="flex-1 overflow-auto thin-scroll border border-[#eaecef] rounded-lg divide-y divide-[#f2f4f7]">
            {filteredZipEntries.length === 0 ? (
              <div className="py-8 text-center text-xs text-[#9aa1ac]">无匹配文件</div>
            ) : (
              <>
                {filteredZipEntries.slice(0, 600).map((entry) => (
                  <div key={entry.name} className="px-3 py-2 flex items-center justify-between gap-3 text-xs hover:bg-[#f8f9fb]">
                    <span className="truncate text-[#1f2329] select-text" title={entry.name}>
                      {entry.name}
                    </span>
                    <span className="text-[#8f959e] shrink-0 tabular-nums">{formatBytes(entry.size)}</span>
                  </div>
                ))}
                {filteredZipEntries.length > 600 && (
                  <div className="py-2.5 px-3 text-center text-[11.5px] text-[#8f959e] bg-[#fafbfc]">
                    仅展示前 600 项（共匹配 {filteredZipEntries.length.toLocaleString()} 项），可输入关键词筛选或点击右上角「打开」查看完整压缩包
                  </div>
                )}
              </>
            )}
          </div>
        </div>
      ) : kind === "image" && url ? (
        <div className="flex-1 overflow-auto thin-scroll flex items-center justify-center bg-[#f6f7f9] p-4">
          <img src={url} alt={name} className="max-w-full max-h-full rounded-md shadow-xs object-contain" />
        </div>
      ) : kind === "video" && url ? (
        <VideoPlayer
          src={url}
          localPath={localPath}
          fileName={name}
          mediaMime={target.mediaMime}
          isPosterOnly={target.isPosterOnly}
          duration={target.duration}
          variant="panel"
        />
      ) : kind === "audio" && url ? (
        <div className="flex-1 flex items-center justify-center bg-[#f6f7f9] p-6">
          <VoiceMessagePlayer key={url} mediaUrl={url} mediaExists={true} label={name} variant="panel" />
        </div>
      ) : (
        <div className="flex-1 flex flex-col items-center justify-center gap-3 p-8 text-center">
          <FileTypeIcon fileName={name || (target.ext ? `file.${target.ext}` : "")} mimeType={target.mediaMime} size={56} />
          <div className="text-[13.5px] font-medium text-[#1f2329] max-w-xs break-all">{name}</div>
          {sizeLabel && <div className="text-[12px] text-[#8f959e] tabular-nums">{sizeLabel}</div>}
          <p className="text-xs text-[#8f959e] max-w-xs">
            {localPath
              ? `当前格式（${badge.desc}）暂不支持内嵌渲染，可直接调用系统应用打开。`
              : "原文件尚未缓存到本地磁盘，可在行云客户端中下载后重新同步。"}
          </p>
          {localPath && (
            <div className="flex items-center gap-2 mt-1">
              <button
                type="button"
                onClick={() => void NativeService.openLocalFile(localPath)}
                className="px-4 py-1.5 rounded-lg bg-[#2683f5] text-white text-xs font-medium hover:bg-[#1a73e8] inline-flex items-center gap-1.5 cursor-pointer"
              >
                <FileText className="w-3.5 h-3.5" />
                <span>用系统默认应用打开</span>
              </button>
              <button
                type="button"
                onClick={() => void NativeService.revealLocalFile(localPath)}
                className="px-3 py-1.5 rounded-lg border border-[#dcdfe6] text-[#5c6470] text-xs hover:bg-[#f4f5f7] cursor-pointer"
              >
                在访达中显示
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
