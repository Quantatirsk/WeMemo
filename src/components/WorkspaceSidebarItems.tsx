import { memo, useEffect, useRef, type ReactNode } from "react";
import { BellOff, Loader2 } from "lucide-react";

import type { ConvSummary } from "../mygo";
import { formatConvTime } from "../lib/format";
import { replaceWecomEmojisPlain } from "../lib/wecomEmoji";
import { prefetchMessageWindow } from "../lib/chatWindowController";
import { Avatar } from "./Avatar";

export function formatConvPreview(conv: ConvSummary): string {
  const raw = replaceWecomEmojisPlain(conv.lastPreview || "").trim();
  if (!raw) return "";
  if (conv.category === "group" && conv.lastSenderName) {
    const sender = conv.lastSenderName.trim();
    if (sender && !raw.startsWith(sender)) {
      return `${sender}: ${raw}`;
    }
  }
  return raw;
}

export function WeComMsgIcon() {
  return (
    <svg viewBox="0 0 20 20" fill="currentColor" className="w-[20px] h-[20px]" aria-hidden="true">
      <path d="M10 2.5C5.44 2.5 1.8 5.65 1.8 9.55C1.8 11.55 2.77 13.36 4.35 14.63C4.47 14.73 4.53 14.9 4.49 15.06L3.93 17.16C3.85 17.46 4.15 17.71 4.43 17.58L6.86 16.45C7.01 16.38 7.18 16.37 7.34 16.41C8.19 16.54 9.08 16.6 10 16.6C14.56 16.6 18.2 13.45 18.2 9.55C18.2 5.65 14.56 2.5 10 2.5Z" />
    </svg>
  );
}

export function WeComContactsIcon() {
  return (
    <svg viewBox="0 0 20 20" fill="currentColor" className="w-[20px] h-[20px]" aria-hidden="true">
      <rect x="7.6" y="2.4" width="4.8" height="4.8" rx="1.15" />
      <rect x="9.25" y="7.0" width="1.5" height="3.3" />
      <rect x="3.35" y="9.55" width="13.3" height="1.5" rx="0.75" />
      <rect x="3.35" y="10.2" width="1.5" height="2.7" />
      <rect x="9.25" y="10.2" width="1.5" height="2.7" />
      <rect x="15.15" y="10.2" width="1.5" height="2.7" />
      <rect x="2.0" y="12.6" width="4.2" height="4.2" rx="1.05" />
      <rect x="7.9" y="12.6" width="4.2" height="4.2" rx="1.05" />
      <rect x="13.8" y="12.6" width="4.2" height="4.2" rx="1.05" />
    </svg>
  );
}

export function WeComFavoritesIcon() {
  return (
    <svg viewBox="0 0 20 20" fill="currentColor" className="w-[20px] h-[20px]" aria-hidden="true">
      <path
        fillRule="evenodd"
        clipRule="evenodd"
        d="M5.3 2.4H14.7C15.58 2.4 16.3 3.12 16.3 4V16.85C16.3 17.42 15.66 17.76 15.18 17.44L10.38 14.24C10.15 14.09 9.85 14.09 9.62 14.24L4.82 17.44C4.34 17.76 3.7 17.42 3.7 16.85V4C3.7 3.12 4.42 2.4 5.3 2.4ZM10 5.4L10.74 7.29L12.76 7.4L11.19 8.69L11.71 10.65L10 9.55L8.29 10.65L8.81 8.69L7.24 7.4L9.26 7.29L10 5.4Z"
      />
    </svg>
  );
}

export function WeComInsightsIcon() {
  return (
    <svg viewBox="0 0 20 20" fill="currentColor" className="w-[20px] h-[20px]" aria-hidden="true">
      <rect x="2.6" y="9.4" width="3.8" height="7.8" rx="1.1" />
      <rect x="8.1" y="3.2" width="3.8" height="14.0" rx="1.1" />
      <rect x="13.6" y="6.6" width="3.8" height="10.6" rx="1.1" />
    </svg>
  );
}

export function WeComAssistantIcon() {
  return (
    <svg viewBox="0 0 20 20" fill="currentColor" className="w-[20px] h-[20px]" aria-hidden="true">
      <path d="M10.2 2.2c.35 0 .66.22.77.55l1.3 3.92 3.92 1.3a.81.81 0 0 1 0 1.54l-3.92 1.3-1.3 3.92a.81.81 0 0 1-1.54 0l-1.3-3.92-3.92-1.3a.81.81 0 0 1 0-1.54l3.92-1.3 1.3-3.92a.81.81 0 0 1 .77-.55Z" />
      <path d="M15.8 12.6c.22 0 .41.14.48.35l.52 1.55 1.55.52a.5.5 0 0 1 0 .96l-1.55.52-.52 1.55a.5.5 0 0 1-.96 0l-.52-1.55-1.55-.52a.5.5 0 0 1 0-.96l1.55-.52.52-1.55a.5.5 0 0 1 .48-.35Z" />
    </svg>
  );
}

/** Colorful gradient sparkle icon used when a header Copilot trigger is active. */
export function ColorfulSparklesIcon({ className = "w-4 h-4" }: { className?: string }) {
  return (
    <svg viewBox="0 0 20 20" fill="none" className={className} aria-hidden="true">
      <defs>
        <linearGradient id="wememo-active-sparkle-1" x1="3.5" y1="2" x2="16" y2="15.5" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#38BDF8" />
          <stop offset="50%" stopColor="#3B82F6" />
          <stop offset="100%" stopColor="#7C3AED" />
        </linearGradient>
        <linearGradient id="wememo-active-sparkle-2" x1="13" y1="12.5" x2="18.2" y2="17.8" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#A855F7" />
          <stop offset="100%" stopColor="#EC4899" />
        </linearGradient>
      </defs>
      <path
        fill="url(#wememo-active-sparkle-1)"
        d="M9.6 2.2c.35 0 .66.22.77.55l1.3 3.92 3.92 1.3a.81.81 0 0 1 0 1.54l-3.92 1.3-1.3 3.92a.81.81 0 0 1-1.54 0l-1.3-3.92-3.92-1.3a.81.81 0 0 1 0-1.54l3.92-1.3 1.3-3.92a.81.81 0 0 1 .77-.55Z"
      />
      <path
        fill="url(#wememo-active-sparkle-2)"
        d="M15.6 12.6c.22 0 .41.14.48.35l.52 1.55 1.55.52a.5.5 0 0 1 0 .96l-1.55.52-.52 1.55a.5.5 0 0 1-.96 0l-.52-1.55-1.55-.52a.5.5 0 0 1 0-.96l1.55-.52.52-1.55a.5.5 0 0 1 .48-.35Z"
      />
    </svg>
  );
}

export function RailButton({
  active,
  label,
  title,
  icon,
  onClick,
}: {
  active: boolean;
  label: string;
  title: string;
  icon: ReactNode;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      title={title}
      className={`w-full py-1.5 rounded-[8px] flex flex-col items-center justify-center gap-1 transition-all duration-150 cursor-pointer ${
        active
          ? "bg-[#DCE4F0] text-[#2181F6] shadow-[0_1px_4px_rgba(15,23,42,0.08)]"
          : "text-[#7B889B] hover:text-[#2181F6] hover:bg-[#DCE4F0]/85 hover:shadow-[0_1px_4px_rgba(15,23,42,0.08)]"
      }`}
    >
      {icon}
      <span className="text-[10.5px] leading-tight font-medium">{label}</span>
    </button>
  );
}

export const ConversationRow = memo(function ConversationRow({
  conv,
  active,
  isLastPinned = false,
  nextActive = false,
  isLast = false,
  onClick,
}: {
  conv: ConvSummary;
  active: boolean;
  isLastPinned?: boolean;
  nextActive?: boolean;
  isLast?: boolean;
  onClick: () => void;
}) {
  const hoverTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const selectedOnMouseDownRef = useRef(false);

  useEffect(() => {
    return () => {
      if (hoverTimerRef.current) clearTimeout(hoverTimerRef.current);
    };
  }, []);

  const previewText = formatConvPreview(conv);
  const draftText = conv.draft ? replaceWecomEmojisPlain(conv.draft).trim() : "";
  const hasMention = Boolean(conv.mentionCount && conv.mentionCount > 0);
  const timeLabel = formatConvTime(conv.sortTime, conv.lastTimeText);
  const showPinnedDivider = Boolean(isLastPinned);
  const showRowDivider = !conv.isSticky && !active && !nextActive && !isLast;

  return (
    <div className={`relative px-[4px] py-[1px] ${conv.isSticky ? "bg-[#F2F4F7]" : "bg-white"}`}>
      <button
        type="button"
        onMouseEnter={() => {
          if (active) return;
          if (hoverTimerRef.current) clearTimeout(hoverTimerRef.current);
          hoverTimerRef.current = setTimeout(() => {
            hoverTimerRef.current = null;
            void prefetchMessageWindow(conv.lid).catch(() => {});
          }, 25);
        }}
        onMouseLeave={() => {
          if (hoverTimerRef.current) {
            clearTimeout(hoverTimerRef.current);
            hoverTimerRef.current = null;
          }
        }}
        onMouseDown={(e) => {
          if (e.button === 0 && !active) {
            selectedOnMouseDownRef.current = true;
            onClick();
          }
        }}
        onClick={() => {
          if (selectedOnMouseDownRef.current) {
            selectedOnMouseDownRef.current = false;
            return;
          }
          onClick();
        }}
        className={`w-full px-[10px] py-[9px] rounded-[7px] flex items-center gap-2.5 text-left transition-colors duration-100 cursor-pointer ${
          active
            ? "bg-[#2683F5] text-white conv-active"
            : conv.isSticky
              ? "hover:bg-[#E7ECF2] text-[#1F2329]"
              : "hover:bg-[#F3F5F8] text-[#1F2329]"
        }`}
      >
        <Avatar
          name={conv.title}
          avatarUrl={conv.avatarUrl}
          memberAvatarUrls={conv.memberAvatarUrls}
          memberNames={conv.memberNames}
          isGroup={conv.category === "group"}
          isApp={conv.category === "app" || conv.category === "system"}
          isFileHelper={conv.category === "filehelper"}
          isWeDoc={conv.category === "wedoc"}
          size={38}
        />
        <div className="flex-1 min-w-0">
          <div className="flex items-center justify-between gap-1.5">
            <span
              className={`text-[13px] font-medium truncate flex-1 min-w-0 ${
                active ? "text-white" : "text-[#1F2329]"
              }`}
            >
              {conv.title}
            </span>
            <div className="flex items-center gap-1 shrink-0">
              {conv.isExited && (
                <span
                  className={`text-[9.5px] px-1 py-px rounded ${
                    active ? "bg-white/20 text-white" : "bg-[#ECEFF4] text-[#8F959E]"
                  }`}
                >
                  已退出
                </span>
              )}
              {conv.isMuted && (
                <BellOff className={`w-3 h-3 shrink-0 ${active ? "text-white/75" : "text-[#B5BDC8]"}`} />
              )}
            </div>
          </div>

          <div className="flex items-center justify-between gap-2 mt-0.5">
            <div
              className={`text-[11.5px] truncate flex-1 min-w-0 ${
                active ? "text-white/85" : "text-[#8F959E]"
              }`}
            >
              {draftText ? (
                <>
                  <span className={`font-medium mr-1 ${active ? "text-amber-200" : "text-[#E5484D]"}`}>
                    [草稿]
                  </span>
                  <span>{draftText}</span>
                </>
              ) : (
                <>
                  {hasMention && (
                    <span className={`font-medium mr-1 ${active ? "text-amber-200" : "text-[#E5484D]"}`}>
                      [有人@我]
                    </span>
                  )}
                  <span>{previewText || " "}</span>
                </>
              )}
            </div>

            {timeLabel && (
              <span
                className={`text-[11px] shrink-0 tabular-nums ${
                  active ? "text-white/80" : "text-[#A0A7B3]"
                }`}
              >
                {timeLabel}
              </span>
            )}
          </div>
        </div>
      </button>
      {showPinnedDivider && (
        <span
          aria-hidden="true"
          className="pointer-events-none absolute bottom-0 inset-x-0 border-b border-[#E6E9EF]"
        />
      )}
      {showRowDivider && (
        <span
          aria-hidden="true"
          className="pointer-events-none absolute bottom-0 left-[62px] right-[14px] border-b border-[#F2F4F7]"
        />
      )}
    </div>
  );
});

export function PreviewPanelFallback() {
  return (
    <div className="h-full w-full bg-[#FAFBFD] flex items-center justify-center gap-2 text-[12px] text-[#98A1AE]">
      <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5]" />
      <span>正在加载模块…</span>
    </div>
  );
}
