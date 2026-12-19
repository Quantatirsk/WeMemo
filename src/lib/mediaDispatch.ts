import { SessionService } from "../mygo";
import type { LightboxTarget, PreviewTarget } from "./previewTypes";

export const MEDIA_IMAGE_EXTS = new Set([
  "jpg",
  "jpeg",
  "png",
  "gif",
  "webp",
  "bmp",
  "heic",
  "avif",
  "svg",
]);

export const MEDIA_VIDEO_EXTS = new Set([
  "mp4",
  "mov",
  "m4v",
  "webm",
  "mkv",
  "avi",
  "flv",
  "wmv",
  "3gp",
]);

export interface MediaOpenInput {
  modality?: string;
  kind?: string;
  fileExt?: string;
  fileName?: string;
  localPath?: string;
  mediaUrl?: string;
  convLid: string;
  msgLid: string;
}

export interface VideoModalTarget {
  src: string;
  localPath?: string;
  title: string;
}

export type MediaOpenAction =
  | { kind: "lightbox"; target: LightboxTarget }
  | { kind: "video"; target: VideoModalTarget }
  | { kind: "system_file"; target: PreviewTarget }
  | { kind: "jump_message"; convLid: string; msgLid: string; uncachedFile: boolean };

export function normalizeMediaExt(item: Pick<MediaOpenInput, "fileExt" | "fileName" | "localPath">): string {
  const raw = (item.fileExt || "").trim().toLowerCase().replace(/^\./, "");
  if (raw) return raw;
  const name = item.fileName || item.localPath || "";
  const dot = name.lastIndexOf(".");
  return dot >= 0 ? name.slice(dot + 1).toLowerCase() : "";
}

export function isImageMediaItem(item: Pick<MediaOpenInput, "modality" | "fileExt" | "fileName" | "localPath">): boolean {
  return item.modality === "image" || MEDIA_IMAGE_EXTS.has(normalizeMediaExt(item));
}

export function isVideoMediaItem(item: Pick<MediaOpenInput, "modality" | "fileExt" | "fileName" | "localPath">): boolean {
  return item.modality === "video" || MEDIA_VIDEO_EXTS.has(normalizeMediaExt(item));
}

export function isMediaOrFileItem(item: MediaOpenInput): boolean {
  return (
    item.modality === "image" ||
    item.modality === "video" ||
    item.modality === "audio" ||
    item.modality === "file" ||
    item.kind === "doc_unit" ||
    Boolean(item.localPath)
  );
}

/**
 * Pure decision function classifying how any search hit, asset, or attachment should open:
 *   1. Images with mediaUrl (& lightbox capability) -> fullscreen lightbox (fallback to OS default app)
 *   2. Videos with mediaUrl (& video player capability) -> built-in video overlay (fallback to OS default app)
 *   3. Any other cached local file / document / audio -> OS default application
 *   4. Plain message or uncached file -> jump to original conversation message
 */
export function classifyMediaOpenAction(
  item: MediaOpenInput,
  caps: { canLightbox?: boolean; canVideoOverlay?: boolean } = {},
): MediaOpenAction {
  const ext = normalizeMediaExt(item);
  const localPath = (item.localPath || "").trim();
  const mediaUrl = (item.mediaUrl || "").trim();

  if (isImageMediaItem(item)) {
    if (mediaUrl && caps.canLightbox !== false) {
      return {
        kind: "lightbox",
        target: {
          src: mediaUrl,
          localPath,
          title: item.fileName || "图片",
        },
      };
    }
    if (localPath) {
      return {
        kind: "system_file",
        target: {
          fileName: item.fileName || "图片",
          ext,
          localPath,
          mediaUrl,
        },
      };
    }
  }

  if (isVideoMediaItem(item)) {
    if (mediaUrl && caps.canVideoOverlay !== false) {
      return {
        kind: "video",
        target: {
          src: mediaUrl,
          localPath: localPath || undefined,
          title: item.fileName || "视频",
        },
      };
    }
    if (localPath) {
      return {
        kind: "system_file",
        target: {
          fileName: item.fileName || "视频",
          ext,
          localPath,
          mediaUrl,
        },
      };
    }
  }

  if (localPath) {
    return {
      kind: "system_file",
      target: {
        fileName: item.fileName || "文件",
        ext,
        localPath,
        mediaUrl,
      },
    };
  }

  return {
    kind: "jump_message",
    convLid: item.convLid,
    msgLid: item.msgLid,
    uncachedFile: isMediaOrFileItem(item),
  };
}

export interface MediaDispatchHandlers {
  onOpenLightbox?: (target: LightboxTarget) => void;
  onOpenVideo?: (target: VideoModalTarget) => void;
  onPreviewFile?: (target: PreviewTarget) => void;
  onJumpToMessage: (convLid: string, msgLid: string) => void;
  onError?: (errText: string) => void;
  onUncachedNotice?: () => void;
}

export function dispatchMediaOpen(item: MediaOpenInput, handlers: MediaDispatchHandlers): void {
  const action = classifyMediaOpenAction(item, {
    canLightbox: Boolean(handlers.onOpenLightbox),
    canVideoOverlay: Boolean(handlers.onOpenVideo),
  });

  switch (action.kind) {
    case "lightbox":
      handlers.onOpenLightbox?.(action.target);
      return;
    case "video":
      handlers.onOpenVideo?.(action.target);
      return;
    case "system_file":
      if (handlers.onPreviewFile) {
        handlers.onPreviewFile(action.target);
      } else if (action.target.localPath) {
        void SessionService.openLocalFile(action.target.localPath).catch((e) => {
          handlers.onError?.(`打开文件失败: ${String(e)}`);
        });
      }
      return;
    case "jump_message":
      if (action.uncachedFile) {
        handlers.onUncachedNotice?.();
      }
      handlers.onJumpToMessage(action.convLid, action.msgLid);
  }
}
