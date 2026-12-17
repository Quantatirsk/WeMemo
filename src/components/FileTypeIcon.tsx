import { fileTypeAssets } from "./icons/file-types/assets";
import { AUD_EXT, extOf, fileBadgeMeta, IMG_EXT, VID_EXT } from "../lib/format";

type FileIconKey = keyof typeof fileTypeAssets;

const EXTENSION_ICONS: Record<string, FileIconKey> = {
  // Word / rich document
  doc: "docx",
  docx: "docx",
  docm: "docx",
  wps: "docx",
  pages: "docx",
  // Excel / spreadsheet
  xls: "xlsx",
  xlsx: "xlsx",
  xlsm: "xlsx",
  xlsb: "xlsx",
  et: "xlsx",
  tsv: "spreadsheet",
  ods: "spreadsheet",
  numbers: "spreadsheet",
  csv: "csv",
  // PowerPoint / presentation
  ppt: "pptx",
  pptx: "pptx",
  pptm: "pptx",
  pps: "pptx",
  ppsx: "pptx",
  dps: "pptx",
  odp: "presentation",
  key: "presentation",
  // PDF
  pdf: "pdf",
  // Other document / web formats included in MetaAgent's file-types set
  rtf: "rtf",
  odt: "rtf",
  md: "md",
  mdx: "md",
  markdown: "md",
  html: "html",
  htm: "html",
};

const MIME_ICONS: Record<string, FileIconKey> = {
  "application/pdf": "pdf",
  "application/msword": "docx",
  "application/vnd.openxmlformats-officedocument.wordprocessingml.document": "docx",
  "application/vnd.ms-word.document.macroenabled.12": "docx",
  "application/vnd.ms-excel": "xlsx",
  "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": "xlsx",
  "application/vnd.ms-excel.sheet.macroenabled.12": "xlsx",
  "application/vnd.ms-powerpoint": "pptx",
  "application/vnd.openxmlformats-officedocument.presentationml.presentation": "pptx",
  "application/vnd.ms-powerpoint.presentation.macroenabled.12": "pptx",
  "application/vnd.oasis.opendocument.spreadsheet": "spreadsheet",
  "application/vnd.oasis.opendocument.presentation": "presentation",
  "application/vnd.oasis.opendocument.text": "rtf",
  "application/rtf": "rtf",
  "text/rtf": "rtf",
  "text/csv": "csv",
  "text/tab-separated-values": "spreadsheet",
  "text/html": "html",
  "text/markdown": "md",
};

function resolveFileIconKey(fileName: string, mimeType?: string): FileIconKey | null {
  const mime = (mimeType || "").split(";")[0]?.trim().toLowerCase() || "";
  if (mime && MIME_ICONS[mime]) {
    return MIME_ICONS[mime];
  }

  const ext = extOf(fileName);
  if (ext && EXTENSION_ICONS[ext]) {
    return EXTENSION_ICONS[ext];
  }

  if (mime.startsWith("image/") || (ext && IMG_EXT.has(ext))) return "photo";
  if (mime.startsWith("audio/") || (ext && AUD_EXT.has(ext))) return "audio";
  if (mime.startsWith("video/") || (ext && VID_EXT.has(ext))) return "video";

  return null;
}

export interface FileTypeIconProps {
  fileName: string;
  mimeType?: string;
  size?: number;
  className?: string;
}

/**
 * Renders the vscode-icons file-type SVG set (matching MetaAgent's artifact cards)
 * for Office, PDF, CSV, Markdown, HTML, and media files, falling back to a compact
 * colored extension badge for archives and arbitrary formats.
 */
export function FileTypeIcon({ fileName, mimeType, size = 40, className = "" }: FileTypeIconProps) {
  const iconKey = resolveFileIconKey(fileName, mimeType);
  if (iconKey) {
    return (
      <img
        src={fileTypeAssets[iconKey]}
        data-file-icon={iconKey}
        alt=""
        aria-hidden="true"
        draggable={false}
        width={size}
        height={size}
        style={{ width: size, height: size }}
        className={`shrink-0 object-contain select-none ${className}`}
      />
    );
  }

  const badge = fileBadgeMeta(fileName);
  const label = size <= 28 ? badge.label.slice(0, 3) : badge.label;
  const radius = size <= 26 ? 5 : size <= 36 ? 6 : size <= 44 ? 7 : 10;
  const fontSize = size <= 26 ? 9 : size <= 36 ? 9.5 : size <= 44 ? 10.5 : 13;

  return (
    <span
      aria-hidden="true"
      style={{
        width: size,
        height: size,
        borderRadius: radius,
        fontSize,
        background: badge.bg,
      }}
      className={`inline-flex items-center justify-center shrink-0 text-white font-bold tracking-tight select-none leading-none ${className}`}
    >
      {label}
    </span>
  );
}
