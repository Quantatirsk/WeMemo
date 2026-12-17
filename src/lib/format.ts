const PALETTE = [
  "#3b82f6",
  "#2563eb",
  "#0ea5e9",
  "#14b8a6",
  "#10b981",
  "#6366f1",
  "#8b5cf6",
  "#ec4899",
  "#f59e0b",
  "#ef4444",
  "#64748b",
  "#0284c7",
];

export const IMG_EXT = new Set(["jpg", "jpeg", "png", "gif", "webp", "bmp", "svg", "heic", "avif", "jfif", "tif", "tiff"]);
export const AUD_EXT = new Set(["mp3", "wav", "m4a", "ogg", "aac", "amr", "silk", "opus", "flac", "wma"]);
export const VID_EXT = new Set(["mp4", "mov", "mkv", "avi", "webm", "flv", "wmv", "3gp", "m4v"]);
export const OFFICE_EXT = new Set([
  "pdf",
  "doc", "docx", "wps", "rtf", "odt", "pages",
  "xls", "xlsx", "xlsm", "xlsb", "csv", "tsv", "et", "ods", "numbers",
  "ppt", "pptx", "pps", "ppsx", "dps", "odp", "key",
]);
const TEXT_EXT = new Set([
  "txt", "log", "json", "xml", "yaml", "yml", "toml", "ini", "conf", "cfg",
  "sql", "sh", "bash", "zsh", "py", "go", "ts", "tsx", "js", "jsx", "css",
  "java", "c", "h", "cpp", "rs", "rb", "php", "swift", "kt", "vue", "env",
]);

export type PreviewKind =
  | "markdown"
  | "html"
  | "text"
  | "zip"
  | "image"
  | "video"
  | "audio"
  | "other";

export function isOfficeDocument(fileName?: string, localPath?: string, ext?: string, mediaMime?: string): boolean {
  const e = (ext || "").replace(/^\./, "").toLowerCase() || extOf(fileName || "") || extOf(localPath || "");
  if (e && OFFICE_EXT.has(e)) return true;
  const mime = (mediaMime || "").toLowerCase();
  return (
    mime === "application/pdf" ||
    mime.includes("wordprocessingml") ||
    mime.includes("msword") ||
    mime.includes("spreadsheetml") ||
    mime.includes("ms-excel") ||
    mime.includes("presentationml") ||
    mime.includes("ms-powerpoint") ||
    mime.includes("opendocument") ||
    mime === "text/csv" ||
    mime === "text/tab-separated-values"
  );
}

export function extOf(path: string): string {
  const clean = (path || "").split("?")[0].split("#")[0];
  const dot = clean.lastIndexOf(".");
  const sep = Math.max(clean.lastIndexOf("/"), clean.lastIndexOf("\\"));
  return dot > sep ? clean.slice(dot + 1).toLowerCase() : "";
}

export function baseName(path: string): string {
  const clean = (path || "").replace(/\\/g, "/");
  const name = clean.slice(clean.lastIndexOf("/") + 1);
  return name.replace(/^\d{6}_/, "") || name;
}

export function classifyPreviewKind(relPath: string, displayName?: string): PreviewKind {
  const ext = extOf(displayName || relPath) || extOf(relPath);
  if (ext === "md" || ext === "markdown") return "markdown";
  if (ext === "html" || ext === "htm") return "html";
  if (ext === "zip") return "zip";
  if (IMG_EXT.has(ext)) return "image";
  if (VID_EXT.has(ext)) return "video";
  if (AUD_EXT.has(ext)) return "audio";
  if (TEXT_EXT.has(ext)) return "text";
  return "other";
}

export interface FileBadgeMeta {
  bg: string;
  label: string;
  desc: string;
}

export function fileBadgeMeta(name: string): FileBadgeMeta {
  const ext = extOf(name);
  if (ext === "pdf") return { bg: "#e53935", label: "PDF", desc: "PDF 文档" };
  if (["doc", "docx", "docm", "wps", "pages"].includes(ext)) return { bg: "#2b72e6", label: "W", desc: "Word 文档" };
  if (ext === "rtf" || ext === "odt") return { bg: "#2b72e6", label: ext.toUpperCase(), desc: "文本文档" };
  if (ext === "csv") return { bg: "#21a366", label: "CSV", desc: "CSV 表格" };
  if (["xls", "xlsx", "xlsm", "xlsb", "tsv", "et", "ods", "numbers"].includes(ext)) return { bg: "#21a366", label: "X", desc: "Excel 表格" };
  if (["ppt", "pptx", "pptm", "pps", "ppsx", "dps", "odp", "key"].includes(ext)) return { bg: "#e56b2d", label: "P", desc: "PPT 演示" };
  if (["zip", "rar", "7z", "tar", "gz", "tgz", "bz2"].includes(ext)) return { bg: "#7c5cfa", label: "ZIP", desc: "压缩包" };
  if (VID_EXT.has(ext)) return { bg: "#3b82f6", label: "MP4", desc: "视频文件" };
  if (AUD_EXT.has(ext)) return { bg: "#0ea5a4", label: "AUD", desc: "音频文件" };
  if (ext === "md" || ext === "mdx" || ext === "markdown") return { bg: "#475569", label: "MD", desc: "Markdown 文档" };
  if (ext === "html" || ext === "htm") return { bg: "#e44f26", label: "HTML", desc: "HTML 网页" };
  if (ext === "txt") return { bg: "#475569", label: "TXT", desc: "文本文档" };
  return { bg: "#64748b", label: (ext || "FILE").slice(0, 4).toUpperCase(), desc: ext ? `${ext.toUpperCase()} 文件` : "本地文件" };
}

export function hashColor(seed: string): string {
  let h = 2166136261;
  for (let i = 0; i < seed.length; i++) {
    h ^= seed.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return PALETTE[Math.abs(h) % PALETTE.length];
}

export function initials(name: string): string {
  const s = (name || "").trim().replace(/^[\[【(（]+/, "");
  if (!s) return "?";
  const chars = Array.from(s);
  if (/[\u4e00-\u9fff]/.test(chars[0])) {
    return chars.length >= 2 ? chars.slice(-2).join("") : chars[0];
  }
  return chars.slice(0, 2).join("").toUpperCase();
}

function pad2(n: number): string {
  return n < 10 ? "0" + n : String(n);
}

function bjDate(ts: number): Date {
  return new Date((ts + 8 * 3600) * 1000);
}

function bjDayNumber(ts: number): number {
  return Math.floor((ts + 8 * 3600) / 86400);
}

export function formatConvTime(ts?: number, fallback?: string): string {
  if (!ts || ts <= 900_000_000) return fallback || "";
  const sec = ts > 1e12 ? Math.floor(ts / 1000) : ts;
  const nowSec = Math.floor(Date.now() / 1000);
  const d = bjDate(sec);
  const nowD = bjDate(nowSec);
  const day = bjDayNumber(sec);
  const today = bjDayNumber(nowSec);

  if (day === today) {
    return `${pad2(d.getUTCHours())}:${pad2(d.getUTCMinutes())}`;
  }
  if (day === today - 1) {
    return "昨天";
  }
  if (d.getUTCFullYear() === nowD.getUTCFullYear()) {
    return `${d.getUTCMonth() + 1}/${d.getUTCDate()}`;
  }
  return `${d.getUTCFullYear()}/${d.getUTCMonth() + 1}/${d.getUTCDate()}`;
}

export function formatDividerTime(ts: number, prevTs: number, latestArchiveTs: number): string {
  if (!ts || ts <= 900_000_000) return "时间未知";
  const sec = ts > 1e12 ? Math.floor(ts / 1000) : ts;
  const nowSec = Math.floor(Date.now() / 1000);
  const d = bjDate(sec);
  const hm = `${pad2(d.getUTCHours())}:${pad2(d.getUTCMinutes())}`;
  const msgDay = bjDayNumber(sec);
  const todayDay = bjDayNumber(nowSec);

  if (msgDay === todayDay) {
    return hm;
  }
  if (msgDay === todayDay - 1) {
    return `昨天 ${hm}`;
  }
  if (prevTs && prevTs > 900_000_000) {
    const prevSec = prevTs > 1e12 ? Math.floor(prevTs / 1000) : prevTs;
    if (bjDayNumber(sec) === bjDayNumber(prevSec)) {
      return hm;
    }
  }
  const ref = bjDate(Math.max(nowSec, latestArchiveTs || 0));
  if (d.getUTCFullYear() === ref.getUTCFullYear()) {
    return `${d.getUTCMonth() + 1}月${d.getUTCDate()}日 ${hm}`;
  }
  return `${d.getUTCFullYear()}年${d.getUTCMonth() + 1}月${d.getUTCDate()}日 ${hm}`;
}

export function formatHoverTime(ts: number, latestArchiveTs: number): string {
  if (!ts || ts <= 900_000_000) return "";
  const d = bjDate(ts);
  const hm = `${pad2(d.getUTCHours())}:${pad2(d.getUTCMinutes())}`;
  const ref = bjDate(latestArchiveTs || ts);
  if (d.getUTCFullYear() === ref.getUTCFullYear()) {
    return `${d.getUTCMonth() + 1}月${d.getUTCDate()}日 ${hm}`;
  }
  return `${d.getUTCFullYear()}年${d.getUTCMonth() + 1}月${d.getUTCDate()}日 ${hm}`;
}

export function sameBeijingDay(a: number, b: number): boolean {
  if (!a || !b) return false;
  return Math.floor((a + 8 * 3600) / 86400) === Math.floor((b + 8 * 3600) / 86400);
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

/** Returns true when a lossless string 64-bit ID is present and not an unset sentinel. */
export function hasId(id?: string | null): id is string {
  return Boolean(id && id !== "0" && id !== "-1");
}
