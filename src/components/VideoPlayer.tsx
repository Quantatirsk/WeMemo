import { useEffect, useMemo, useRef, useState } from "react";
import { AlertCircle, ExternalLink, Film, Loader2, Play } from "lucide-react";

import { SessionService } from "../mygo";
import { extOf } from "../lib/format";
import type { LightboxTarget } from "../lib/previewTypes";

const NEEDS_COMPAT_EXT = new Set([
  "avi",
  "mkv",
  "flv",
  "wmv",
  "webm",
  "ts",
  "mts",
  "m2ts",
  "mpg",
  "mpeg",
  "3gp",
  "rm",
  "rmvb",
  "vob",
  "asf",
  "ogv",
]);

function appendCompatParam(rawUrl: string): string {
  if (!rawUrl) return "";
  try {
    const u = new URL(rawUrl, window.location.origin);
    u.searchParams.set("compat", "1");
    return u.toString();
  } catch {
    return rawUrl.includes("?") ? `${rawUrl}&compat=1` : `${rawUrl}?compat=1`;
  }
}

export interface VideoPlayerProps {
  src: string;
  localPath?: string;
  fileName?: string;
  mediaMime?: string;
  isPosterOnly?: boolean;
  duration?: number;
  variant?: "panel" | "bubble";
  onOpenLightbox?: (target: LightboxTarget) => void;
}

export function VideoPlayer({
  src,
  localPath,
  fileName,
  mediaMime,
  isPosterOnly = false,
  duration,
  variant = "bubble",
  onOpenLightbox,
}: VideoPlayerProps) {
  const effectivePosterOnly = isPosterOnly || Boolean(mediaMime?.toLowerCase().startsWith("image/"));

  const shouldPreferCompat = useMemo(() => {
    const ext = extOf(fileName || localPath || "").toLowerCase();
    return Boolean(ext && NEEDS_COMPAT_EXT.has(ext));
  }, [fileName, localPath]);

  const [mode, setMode] = useState<"direct" | "compat" | "failed">(() =>
    shouldPreferCompat ? "compat" : "direct",
  );
  const [compatStarted, setCompatStarted] = useState(false);
  const [transcoding, setTranscoding] = useState(false);
  const userPlayedRef = useRef(false);

  useEffect(() => {
    userPlayedRef.current = false;
    setMode(shouldPreferCompat ? "compat" : "direct");
    setCompatStarted(false);
    setTranscoding(false);
  }, [src, shouldPreferCompat]);

  if (effectivePosterOnly) {
    if (variant === "panel") {
      return (
        <div className="flex-1 w-full h-full flex flex-col items-center justify-center bg-[#0f172a] p-6 gap-4">
          {src && (
            <img
              src={src}
              alt={fileName || "视频封面"}
              className="max-w-full max-h-[68vh] rounded-lg border border-white/10 object-contain shadow-lg"
            />
          )}
          <div className="flex flex-col items-center gap-2 text-center">
            <div className="inline-flex items-center gap-1.5 px-3 py-1 rounded-full bg-white/10 text-white/90 text-[12px]">
              <Film className="w-3.5 h-3.5 text-amber-400 shrink-0" />
              <span>原视频尚未缓存在本地（当前仅本地封面图）</span>
            </div>
            <p className="text-[11.5px] text-white/55 max-w-sm">
              请先在三峡行云客户端中点击下载/播放该视频，完成后刷新即可直接播放。
            </p>
          </div>
        </div>
      );
    }

    const posterContent = (
      <div className="relative inline-block w-fit rounded-[8px] overflow-hidden border border-[#eaecef] bg-[#fafbfc]">
        <img
          src={src}
          alt={fileName || "视频封面"}
          loading="lazy"
          className="block max-w-[280px] max-h-[220px] object-contain opacity-92"
        />
        <div className="absolute inset-x-0 bottom-0 bg-black/60 backdrop-blur-[2px] px-2.5 py-1 text-[11px] text-white/95 flex items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1.5 truncate">
            <Film className="w-3 h-3 shrink-0" />
            <span className="truncate">原视频未缓存（仅封面）</span>
          </span>
          {duration ? <span className="tabular-nums shrink-0">{duration}"</span> : null}
        </div>
      </div>
    );

    if (onOpenLightbox && src) {
      return (
        <button
          type="button"
          onClick={() => onOpenLightbox({ src, title: fileName || "视频封面", localPath })}
          className="cursor-zoom-in text-left"
        >
          {posterContent}
        </button>
      );
    }
    return posterContent;
  }

  const activeSrc = mode === "compat" ? appendCompatParam(src) : src;

  const handleVideoError = () => {
    if (mode === "direct" && src) {
      setMode("compat");
      if (userPlayedRef.current) {
        setCompatStarted(true);
        setTranscoding(true);
      } else {
        setCompatStarted(false);
        setTranscoding(false);
      }
    } else {
      setTranscoding(false);
      setMode("failed");
    }
  };

  if (mode === "compat" && !compatStarted) {
    if (variant === "panel") {
      return (
        <div className="flex-1 w-full h-full flex flex-col items-center justify-center bg-[#0f172a] p-6 gap-4 text-center">
          <button
            type="button"
            onClick={() => {
              userPlayedRef.current = true;
              setCompatStarted(true);
              setTranscoding(true);
            }}
            className="group flex flex-col items-center gap-3 cursor-pointer"
          >
            <span className="w-16 h-16 rounded-full bg-[#2683f5]/90 group-hover:bg-[#2683f5] text-white flex items-center justify-center shadow-lg transition-transform group-hover:scale-105">
              <Play className="w-7 h-7 ml-0.5 fill-current" />
            </span>
            <div className="text-[13.5px] font-medium text-white/90 max-w-xs truncate">
              {fileName || "视频消息"}
            </div>
            <div className="text-[11.5px] text-white/60">
              点击开始兼容转码并播放{duration ? ` · ${duration}"` : ""}
            </div>
          </button>
        </div>
      );
    }

    return (
      <button
        type="button"
        onClick={() => {
          userPlayedRef.current = true;
          setCompatStarted(true);
          setTranscoding(true);
        }}
        className="group relative w-[260px] max-w-full h-[148px] rounded-[9px] overflow-hidden border border-[#eaecef] bg-gradient-to-br from-[#141b29] to-[#0b0f17] text-white flex flex-col items-center justify-center gap-2 px-4 cursor-pointer text-center"
        title="点击转码播放视频"
      >
        <span className="w-11 h-11 rounded-full bg-white/16 group-hover:bg-[#2683f5] text-white flex items-center justify-center backdrop-blur-xs transition-all group-hover:scale-105">
          <Play className="w-5 h-5 ml-0.5 fill-current" />
        </span>
        <div className="text-[12px] font-medium text-white/90 truncate max-w-full">
          {fileName || "视频消息"}
        </div>
        <div className="inline-flex items-center gap-1.5 text-[10.5px] text-white/65">
          <Film className="w-3 h-3 shrink-0" />
          <span>点击转码播放</span>
          {duration ? <span className="tabular-nums">· {duration}"</span> : null}
        </div>
      </button>
    );
  }

  if (mode === "failed") {
    if (variant === "panel") {
      return (
        <div className="flex-1 w-full h-full flex flex-col items-center justify-center bg-[#0f172a] p-6 gap-3 text-center text-white/85">
          <AlertCircle className="w-8 h-8 text-amber-400" />
          <p className="text-xs text-white/75 max-w-xs">当前视频文件解码失败或文件已损坏，可尝试用系统播放器打开</p>
          {localPath && (
            <button
              type="button"
              onClick={() => void SessionService.openLocalFile(localPath)}
              className="px-4 py-1.5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-xs font-medium inline-flex items-center gap-1.5 cursor-pointer"
            >
              <ExternalLink className="w-3.5 h-3.5" />
              <span>用系统播放器打开</span>
            </button>
          )}
        </div>
      );
    }

    return (
      <div className="w-[260px] max-w-full bg-white border border-[#e5e7eb] rounded-[9px] px-3.5 py-2.5 flex items-center justify-between gap-2.5">
        <div className="flex items-center gap-2.5 min-w-0">
          <div className="w-8 h-8 rounded-[6px] bg-amber-50 text-amber-600 flex items-center justify-center shrink-0">
            <Film className="w-4 h-4" />
          </div>
          <div className="min-w-0">
            <div className="text-[12.5px] font-medium text-[#1f2329] truncate">{fileName || "视频消息"}</div>
            <div className="text-[11px] text-[#8f959e]">解码失败</div>
          </div>
        </div>
        {localPath && (
          <button
            type="button"
            onClick={() => void SessionService.openLocalFile(localPath)}
            className="px-2.5 py-1 rounded-md bg-[#eef5ff] hover:bg-[#2683f5] text-[#2683f5] hover:text-white text-[11.5px] font-medium transition cursor-pointer shrink-0"
          >
            外部打开
          </button>
        )}
      </div>
    );
  }

  if (variant === "panel") {
    return (
      <div className="relative flex-1 w-full h-full flex flex-col items-center justify-center bg-[#0f172a] p-4 gap-3 overflow-hidden">
        {transcoding && (
          <div className="absolute inset-0 z-10 flex flex-col items-center justify-center gap-2.5 bg-[#0f172a]/85 backdrop-blur-xs text-white/85 pointer-events-none">
            <Loader2 className="w-6 h-6 animate-spin text-[#2683f5]" />
            <span className="text-[12.5px]">正在解码转码为兼容格式…</span>
          </div>
        )}
        <video
          key={`${mode}:${activeSrc}`}
          src={activeSrc}
          controls
          playsInline
          autoPlay={mode === "compat" && compatStarted}
          preload={mode === "compat" ? (compatStarted ? "metadata" : "none") : "metadata"}
          onPlay={() => {
            userPlayedRef.current = true;
          }}
          onLoadedMetadata={() => setTranscoding(false)}
          onCanPlay={() => setTranscoding(false)}
          onError={handleVideoError}
          className="max-w-full max-h-full rounded bg-black"
        />
      </div>
    );
  }

  return (
    <div className="relative rounded-[9px] overflow-hidden border border-[#eaecef] bg-black w-fit max-w-[340px]">
      {transcoding && (
        <div className="absolute inset-0 z-10 min-w-[200px] min-h-[120px] flex flex-col items-center justify-center gap-1.5 bg-black/75 text-white/90 text-[11.5px] pointer-events-none px-4">
          <Loader2 className="w-4 h-4 animate-spin text-[#2683f5]" />
          <span>正在解码转码…</span>
        </div>
      )}
      <video
        key={`${mode}:${activeSrc}`}
        src={activeSrc}
        controls
        playsInline
        autoPlay={mode === "compat" && compatStarted}
        preload={mode === "compat" ? (compatStarted ? "metadata" : "none") : "metadata"}
        onPlay={() => {
          userPlayedRef.current = true;
        }}
        onLoadedMetadata={() => setTranscoding(false)}
        onCanPlay={() => setTranscoding(false)}
        onError={handleVideoError}
        className="block max-w-[340px] max-h-[260px]"
      />
    </div>
  );
}
