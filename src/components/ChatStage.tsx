import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import {
  AppWindow,
  Archive,
  ArrowDown,
  Briefcase,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  Cloud,
  FileSpreadsheet,
  FileText,
  Film,
  Folder,
  Image as ImageIcon,
  Layers,
  Link2,
  Loader2,
  Megaphone,
  MessageSquare,
  Mic,
  MoreHorizontal,
  Phone,
  Scissors,
  Search,
  SlidersHorizontal,
  Smile,
  Sparkles,
  X,
} from "lucide-react";

import {
  NativeService,
  type AnnouncementInfo,
  type ConvSummary,
  type FilterMeta,
  type MentionItem,
  type MessageItem,
  type MessageWindowResp,
  type ReadReceiptDetail,
} from "../mygo";
import { cardToneClass, parseCardMarkup } from "../lib/cardMarkup";
import {
  baseName,
  extOf,
  fileBadgeMeta,
  formatBytes,
  formatDividerTime,
  formatHoverTime,
  hasId,
  IMG_EXT,
  sameBeijingDay,
} from "../lib/format";
import {
  appendNewerWindow,
  applyInitialWindow,
  DEFAULT_MAX_DOM_MESSAGES,
  hasWindowChanged,
  mergeLiveTailWindow,
  prependOlderWindow,
} from "../lib/messageWindow";
import type { LightboxTarget, PreviewTarget } from "../lib/previewTypes";
import { safeExternalUrl, sanitizeHtml } from "../lib/sanitize";
import {
  CHAT_LOAD_PAGE_SIZE,
  CHAT_WINDOW_SIZE,
  getCachedConvSidecar,
  getCachedMessageWindow,
  prefetchConvSidecar,
  prefetchMessageWindow,
  setCachedMessageWindow,
} from "../lib/windowCache";
import { Avatar } from "./Avatar";
import { FileTypeIcon } from "./FileTypeIcon";
import { GroupMembersRail } from "./GroupMembersRail";
import { ContactCardBlock, LocationCardBlock } from "./message/MessageCards";
import { renderRichMessageText } from "./message/richText";
import {
  DateYmdPicker,
  EMPTY_DATE_YMD,
  formatDateYmdLabel,
  hasDateYmd,
  SenderPicker,
  type DateYmdValue,
} from "./MessageFilterControls";
import { VideoPlayer } from "./VideoPlayer";
import { VoiceMessagePlayer } from "./VoiceMessagePlayer";

export interface ChatStageProps {
  conv: ConvSummary | null;
  jumpTarget?: { convLid: string; msgLid: string; nonce: number } | null;
  refreshNonce?: number;
  inspectorOpen: boolean;
  showMembersRail?: boolean;
  onToggleInspector: () => void;
  onSelectUser: (uid: string) => void;
  onJumpToMessage: (convLid: string, msgLid: string) => void;
  onPreviewFile: (target: PreviewTarget) => void;
  onOpenLightbox: (target: LightboxTarget) => void;
}

const KIND_FILTERS = [
  { id: "", label: "全部" },
  { id: "图片", label: "图片" },
  { id: "文件", label: "文件" },
  { id: "语音", label: "语音" },
  { id: "视频", label: "视频" },
  { id: "链接", label: "链接" },
  { id: "合并转发", label: "转发" },
  { id: "群公告", label: "公告" },
  { id: "@我", label: "@我" },
] as const;

type KindFilterId = (typeof KIND_FILTERS)[number]["id"];

const MEMBER_NOTICE_RE = /^相关成员[\s\u3000:：]+([\s\S]+)$/;
const WINDOW_SIZE = CHAT_WINDOW_SIZE;
const PAGE_LOAD_SIZE = CHAT_LOAD_PAGE_SIZE;
const MAX_DOM_MESSAGES = DEFAULT_MAX_DOM_MESSAGES;

type PendingScrollAction =
  | { kind: "bottom" }
  | { kind: "anchor"; msgLid: string }
  | { kind: "prepend"; prevScrollHeight: number; prevScrollTop: number }
  | null;

function renderTextWithEmojisAndMentions(
  text: string,
  query: string,
  mentions: MentionItem[] | undefined,
  isSelf: boolean,
  onSelectUser: (uid: string) => void,
): ReactNode {
  return renderRichMessageText(text, { query, mentions, isSelf, onSelectUser });
}

function AiMarkdownBlock({ markdown }: { markdown: string }) {
  const [html, setHtml] = useState("");

  useEffect(() => {
    let active = true;
    void import("marked")
      .then(({ marked }) => marked.parse(markdown, { gfm: true, breaks: true }))
      .then((rendered) => {
        if (active) setHtml(sanitizeHtml(rendered));
      })
      .catch(() => {
        if (active) setHtml("");
      });
    return () => {
      active = false;
    };
  }, [markdown]);

  return (
    <div className="w-[460px] max-w-full bg-white border border-[#e3e8f2] rounded-[10px] shadow-[0_1px_4px_rgba(15,23,42,0.04)] overflow-hidden">
      <div className="px-3.5 py-2 bg-gradient-to-r from-[#f4f8ff] to-white border-b border-[#edf1f8] flex items-center gap-1.5 text-[11.5px] font-medium text-[#2683f5]">
        <Sparkles className="w-3.5 h-3.5" />
        <span>AI 助手回复</span>
      </div>
      {html ? (
        <div
          className="px-4 py-3 md-prose text-[13.5px] leading-[1.65] text-[#1f2329] select-text break-words"
          dangerouslySetInnerHTML={{ __html: html }}
        />
      ) : (
        <div className="px-4 py-3 text-[13.5px] leading-[1.65] text-[#1f2329] whitespace-pre-wrap break-words select-text">
          {markdown}
        </div>
      )}
    </div>
  );
}

function formatCallDuration(sec?: number): string {
  if (!sec || sec <= 0) return "";
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  if (h > 0) return `${h}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
  return `${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}

function ReadReceiptPill({
  msgLid,
  readCount,
  unreadCount,
  isGroup,
  onSelectUser,
}: {
  msgLid: string;
  readCount: number;
  unreadCount: number;
  isGroup: boolean;
  onSelectUser: (uid: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  const [detail, setDetail] = useState<ReadReceiptDetail | null>(null);
  const [tab, setTab] = useState<"unread" | "read">(unreadCount > 0 ? "unread" : "read");
  const rootRef = useRef<HTMLDivElement>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  const toggle = () => {
    if (open) {
      setOpen(false);
      return;
    }
    setOpen(true);
    setTab(unreadCount > 0 ? "unread" : "read");
    if (!detail) {
      setLoading(true);
      void NativeService.getReadReceipts(msgLid)
        .then((res) => {
          if (!mountedRef.current) return;
          setDetail(res);
          if (res.unreadUsers.length === 0 && res.readUsers.length > 0) {
            setTab("read");
          }
        })
        .catch(() => {})
        .finally(() => {
          if (mountedRef.current) setLoading(false);
        });
    }
  };

  const allRead = isGroup ? unreadCount === 0 : readCount > 0;
  const unreadLabel = isGroup ? `${unreadCount}人未读` : "未读";

  const activeList = detail ? (tab === "unread" ? detail.unreadUsers : detail.readUsers) : [];

  return (
    <div ref={rootRef} className="relative shrink-0 mb-1">
      {allRead ? (
        <button
          type="button"
          onClick={toggle}
          title="全部已读 · 点击查看详情"
          aria-label="全部已读"
          className="inline-flex items-center justify-center p-0.5 rounded-full text-[#B5BDC8] hover:text-[#646A73] hover:bg-[#F2F4F7] transition cursor-pointer select-none"
        >
          <CheckCircle2 className="w-[14px] h-[14px] shrink-0" strokeWidth={1.8} />
        </button>
      ) : (
        <button
          type="button"
          onClick={toggle}
          title="查看消息已读 / 未读详情"
          className="inline-flex items-center text-[11px] leading-none px-1 py-0.5 rounded text-[#2683F5] hover:bg-[#EEF5FF] transition cursor-pointer select-none whitespace-nowrap tabular-nums"
        >
          {unreadLabel}
        </button>
      )}

      {open && (
        <div className="absolute right-0 bottom-full mb-1.5 z-40 w-[264px] rounded-[11px] bg-white border border-[#e3e6ed] shadow-[0_14px_36px_rgba(15,23,42,0.16)] overflow-hidden text-left select-none">
          <div className="px-3 py-2 border-b border-[#f0f1f4] bg-[#fafbfc] flex items-center justify-between gap-2">
            <div className="flex items-center gap-1 bg-[#eff1f4] p-0.5 rounded-[6px] text-[11.5px]">
              <button
                type="button"
                onClick={() => setTab("unread")}
                className={`px-2 py-0.5 rounded-[4px] transition cursor-pointer tabular-nums ${
                  tab === "unread" ? "bg-white text-[#2683f5] font-medium shadow-2xs" : "text-[#646a73]"
                }`}
              >
                未读 ({detail ? detail.unreadCount : unreadCount})
              </button>
              <button
                type="button"
                onClick={() => setTab("read")}
                className={`px-2 py-0.5 rounded-[4px] transition cursor-pointer tabular-nums ${
                  tab === "read" ? "bg-white text-[#2683f5] font-medium shadow-2xs" : "text-[#646a73]"
                }`}
              >
                已读 ({detail ? detail.readCount : readCount})
              </button>
            </div>
            <button
              type="button"
              onClick={() => setOpen(false)}
              className="p-0.5 rounded text-[#9aa1ac] hover:text-[#1f2329] cursor-pointer"
            >
              <X className="w-3.5 h-3.5" />
            </button>
          </div>

          <div className="max-h-[210px] overflow-y-auto thin-scroll p-2">
            {loading ? (
              <div className="py-6 flex items-center justify-center gap-1.5 text-[11.5px] text-[#8f959e]">
                <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683f5]" />
                <span>加载中…</span>
              </div>
            ) : activeList.length === 0 ? (
              <div className="py-6 text-center text-[11.5px] text-[#9aa1ac]">
                {tab === "unread" ? "暂无未读人员" : "暂无已读人员"}
              </div>
            ) : (
              <div className="flex flex-wrap gap-1.5">
                {activeList.map((u) => (
                  <button
                    key={u.uid}
                    type="button"
                    onClick={() => {
                      setOpen(false);
                      onSelectUser(u.uid);
                    }}
                    title={[u.name, u.deptShort, u.job].filter(Boolean).join(" · ")}
                    className="inline-flex items-center gap-1.5 pl-1 pr-2 py-1 rounded-full bg-[#f5f7fa] hover:bg-[#eef5ff] border border-transparent hover:border-[#cde0fc] text-[11.5px] text-[#1f2329] hover:text-[#1a6fd8] transition cursor-pointer max-w-full"
                  >
                    <Avatar name={u.name} avatarUrl={u.avatarUrl} size={18} />
                    <span className="truncate max-w-[120px]">{u.name}</span>
                  </button>
                ))}
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

function renderSystemNotice(msg: MessageItem, onSelectUser?: (uid: string) => void): ReactNode {
  const raw = (msg.systemText || msg.text || "").trim();
  const isGenericRevoked =
    !raw || raw === "该消息已被撤回" || raw === "消息已撤回" || raw === "撤回了一条消息";
  const displayText =
    msg.isRevoked && isGenericRevoked
      ? `${msg.isSelf ? "你" : msg.senderName || "对方"}撤回了一条消息`
      : raw;
  const memberMatch = displayText ? MEMBER_NOTICE_RE.exec(displayText) : null;

  if (memberMatch) {
    const rawList = memberMatch[1].trim();
    const members = rawList
      .split("、")
      .map((s) => s.trim())
      .filter(Boolean);
    return (
      <div className="flex justify-center my-2.5">
        <div className="max-w-[min(78%,700px)] rounded-[10px] bg-[#f5f6f8] border border-[#ebedf2] px-4 py-2.5 text-center select-text">
          <div className="text-[11px] font-medium text-[#646a73] mb-1">
            {members.length > 1 ? `相关成员（${members.length}人）` : "相关成员"}
          </div>
          <div className="text-[12px] leading-[1.7] text-[#7a828e] break-words">
            {members.length > 1
              ? members.map((name, idx) => (
                  <span key={idx} className={name.length <= 20 ? "inline-block" : "inline break-words"}>
                    {name}
                    {idx < members.length - 1 ? "、" : ""}
                  </span>
                ))
              : rawList}
          </div>
        </div>
      </div>
    );
  }

  const canClickRevoker =
    msg.isRevoked &&
    !msg.isSelf &&
    Boolean(msg.senderName) &&
    hasId(msg.senderUid) &&
    Boolean(onSelectUser) &&
    displayText.startsWith(msg.senderName);

  return (
    <div className="flex justify-center my-2 px-4">
      <div className="inline-flex items-center justify-center gap-1.5 max-w-[min(78%,700px)] text-[12px] leading-[1.6] text-[#9AA1AC] text-center break-words select-text">
        {canClickRevoker ? (
          <span>
            <button
              type="button"
              onClick={() => onSelectUser!(msg.senderUid)}
              className="text-[#8F959E] hover:text-[#2683F5] transition-colors cursor-pointer"
            >
              {msg.senderName}
            </button>
            {displayText.slice(msg.senderName.length)}
          </span>
        ) : displayText ? (
          <span>{displayText}</span>
        ) : (
          <>
            <Archive className="w-3 h-3 opacity-60 shrink-0" />
            <span>{msg.kind ? `[${msg.kind}]` : "系统提示"}</span>
          </>
        )}
      </div>
    </div>
  );
}

const COMPOSER_MIN_HEIGHT = 128;
const COMPOSER_MAX_HEIGHT = 360;
const COMPOSER_DEFAULT_HEIGHT = 168;

function ReadOnlyComposer({
  convLid,
  inspectorOpen,
  onToggleInspector,
  scrollContainerRef,
}: {
  convLid: string;
  inspectorOpen: boolean;
  onToggleInspector: () => void;
  scrollContainerRef: React.RefObject<HTMLElement | null>;
}) {
  const draftsByConvRef = useRef<Map<string, string>>(new Map());
  const [draft, setDraft] = useState("");
  const [hint, setHint] = useState<string | null>(null);
  const [composerHeight, setComposerHeight] = useState(COMPOSER_DEFAULT_HEIGHT);
  const [resizing, setResizing] = useState(false);
  const hintTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const resizeCleanupRef = useRef<(() => void) | null>(null);
  const heightRef = useRef(composerHeight);
  heightRef.current = composerHeight;
  const pendingBottomDistRef = useRef<number | null>(null);

  const updateHeightAnchored = useCallback(
    (next: number) => {
      if (heightRef.current === next) return;
      const el = scrollContainerRef.current;
      if (el && pendingBottomDistRef.current === null) {
        pendingBottomDistRef.current = Math.max(0, el.scrollHeight - el.clientHeight - el.scrollTop);
      }
      heightRef.current = next;
      setComposerHeight(next);
    },
    [scrollContainerRef],
  );

  useLayoutEffect(() => {
    const dist = pendingBottomDistRef.current;
    if (dist === null) return;
    pendingBottomDistRef.current = null;
    const el = scrollContainerRef.current;
    if (!el) return;
    const maxScroll = Math.max(0, el.scrollHeight - el.clientHeight);
    el.scrollTop = Math.max(0, Math.min(maxScroll, maxScroll - dist));
  }, [composerHeight, scrollContainerRef]);

  useEffect(() => {
    setDraft(draftsByConvRef.current.get(convLid) ?? "");
    setHint(null);
  }, [convLid]);

  useEffect(() => {
    return () => {
      if (hintTimerRef.current) clearTimeout(hintTimerRef.current);
      resizeCleanupRef.current?.();
    };
  }, []);

  const handleResizeStart = useCallback(
    (e: React.MouseEvent<HTMLDivElement>) => {
      e.preventDefault();
      resizeCleanupRef.current?.();
      const startY = e.clientY;
      const startH = composerHeight;
      setResizing(true);
      const prevCursor = document.body.style.cursor;
      const prevSelect = document.body.style.userSelect;
      document.body.style.cursor = "row-resize";
      document.body.style.userSelect = "none";

      const onMove = (ev: MouseEvent) => {
        const next = Math.min(
          COMPOSER_MAX_HEIGHT,
          Math.max(COMPOSER_MIN_HEIGHT, Math.round(startH + (startY - ev.clientY))),
        );
        updateHeightAnchored(next);
      };

      let cleaned = false;
      const stopDrag = (updateState: boolean) => {
        if (cleaned) return;
        cleaned = true;
        resizeCleanupRef.current = null;
        if (updateState) setResizing(false);
        document.body.style.cursor = prevCursor;
        document.body.style.userSelect = prevSelect;
        window.removeEventListener("mousemove", onMove);
        window.removeEventListener("mouseup", onEnd);
        window.removeEventListener("blur", onEnd);
      };

      const onEnd = () => stopDrag(true);
      resizeCleanupRef.current = () => stopDrag(false);

      window.addEventListener("mousemove", onMove);
      window.addEventListener("mouseup", onEnd);
      window.addEventListener("blur", onEnd);
    },
    [composerHeight, updateHeightAnchored],
  );

  const flashHint = useCallback((msg: string) => {
    setHint(msg);
    if (hintTimerRef.current) clearTimeout(hintTimerRef.current);
    hintTimerRef.current = setTimeout(() => {
      setHint(null);
      hintTimerRef.current = null;
    }, 2200);
  }, []);

  const handleChange = (val: string) => {
    setDraft(val);
    if (val) {
      draftsByConvRef.current.set(convLid, val);
    } else {
      draftsByConvRef.current.delete(convLid);
    }
  };

  const handleAttemptSend = () => {
    if (!draft.trim()) {
      textareaRef.current?.focus();
      flashHint("只读归档模式，无法发送消息");
      return;
    }
    flashHint("只读归档模式，无法发送消息");
  };

  const hasContent = draft.trim().length > 0;
  const toolBtnClass =
    "inline-flex items-center gap-0.5 p-1 -m-1 rounded-[5px] text-[#5C6470] hover:text-[#1F2329] hover:bg-[#F3F5F8] transition cursor-pointer";

  return (
    <div className="shrink-0 bg-white px-4 pb-3.5 pt-1 relative">
      {/* Top Drag-to-Resize Handle */}
      <div
        role="separator"
        aria-orientation="horizontal"
        aria-label="上下拖动调整输入框高度（双击恢复默认）"
        title="上下拖动调整高度，双击恢复默认"
        onMouseDown={handleResizeStart}
        onDoubleClick={() => updateHeightAnchored(COMPOSER_DEFAULT_HEIGHT)}
        className="group/resize absolute -top-[3px] inset-x-4 h-[10px] z-10 flex items-center justify-center cursor-row-resize select-none"
      >
        <span
          className={`w-9 h-[3px] rounded-full transition-all duration-150 ${
            resizing
              ? "bg-[#2683F5]/70 opacity-100 w-12"
              : "bg-[#CBD3DF] opacity-0 group-hover/resize:opacity-100"
          }`}
        />
      </div>

      <div
        style={{ height: `${composerHeight}px` }}
        className={`rounded-[8px] border bg-white flex flex-col transition-colors ${
          resizing ? "border-[#9DC2F7]" : "border-[#E3E7EE] focus-within:border-[#C7D6EC]"
        }`}
      >
        {/* Top Toolbar Icons (native WeCom layout) */}
        <div className="shrink-0 px-3 pt-2.5 pb-1 flex items-center justify-between select-none">
          <div className="flex items-center gap-3.5">
            <button
              type="button"
              title="表情"
              onClick={() => flashHint("只读归档模式，无法发送消息")}
              className={toolBtnClass}
            >
              <Smile className="w-[17px] h-[17px]" strokeWidth={1.65} />
            </button>
            <button
              type="button"
              title="截图"
              onClick={() => flashHint("只读归档模式，无法发送消息")}
              className={toolBtnClass}
            >
              <Scissors className="w-[17px] h-[17px]" strokeWidth={1.65} />
              <ChevronDown className="w-2.5 h-2.5 opacity-75" strokeWidth={2} />
            </button>
            <button
              type="button"
              title="发送图片"
              onClick={() => flashHint("只读归档模式，无法发送消息")}
              className={toolBtnClass}
            >
              <ImageIcon className="w-[17px] h-[17px]" strokeWidth={1.65} />
            </button>
            <button
              type="button"
              title="文档"
              onClick={() => flashHint("只读归档模式，无法发送消息")}
              className={toolBtnClass}
            >
              <FileText className="w-[17px] h-[17px]" strokeWidth={1.65} />
            </button>
            <button
              type="button"
              title="发送文件"
              onClick={() => flashHint("只读归档模式，无法发送消息")}
              className={toolBtnClass}
            >
              <Folder className="w-[17px] h-[17px]" strokeWidth={1.65} />
              <ChevronDown className="w-2.5 h-2.5 opacity-75" strokeWidth={2} />
            </button>
            <button
              type="button"
              title="语音/视频通话"
              onClick={() => flashHint("只读归档模式，无法发起通话")}
              className={toolBtnClass}
            >
              <Phone className="w-[16px] h-[16px]" strokeWidth={1.65} />
              <ChevronDown className="w-2.5 h-2.5 opacity-75" strokeWidth={2} />
            </button>
            <button
              type="button"
              title="更多工具"
              onClick={() => flashHint("只读归档模式，无法发送消息")}
              className={toolBtnClass}
            >
              <Briefcase className="w-[16.5px] h-[16.5px]" strokeWidth={1.65} />
            </button>
          </div>
          <button
            type="button"
            title={inspectorOpen ? "收起会话详情" : "查看会话详情与聊天记录"}
            aria-label={inspectorOpen ? "收起会话详情" : "查看会话详情与聊天记录"}
            onClick={onToggleInspector}
            className={`inline-flex items-center gap-0.5 p-1 -m-1 rounded-[5px] transition cursor-pointer ${
              inspectorOpen
                ? "text-[#2683F5] bg-[#EEF5FF]"
                : "text-[#5C6470] hover:text-[#1F2329] hover:bg-[#F3F5F8]"
            }`}
          >
            <svg viewBox="0 0 20 20" className="w-[17px] h-[17px]" fill="none" aria-hidden="true">
              <path
                d="M3.2 4.5C3.2 3.7 3.85 3.1 4.65 3.1H15.35C16.15 3.1 16.8 3.7 16.8 4.5V12.5C16.8 13.3 16.15 13.9 15.35 13.9H8.1L5.1 16.6V13.9H4.65C3.85 13.9 3.2 13.3 3.2 12.5V4.5Z"
                stroke="currentColor"
                strokeWidth="1.5"
                strokeLinejoin="round"
              />
              <path
                d="M10 6.1V8.9L12.1 9.9"
                stroke="currentColor"
                strokeWidth="1.5"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </svg>
          </button>
        </div>

        {/* Interactive input area (local typing supported; send is read-only blocked) */}
        <div
          className="flex-1 min-h-0 px-3.5 py-1 cursor-text"
          onClick={() => textareaRef.current?.focus()}
        >
          <textarea
            ref={textareaRef}
            aria-label="消息输入框"
            value={draft}
            onChange={(e) => handleChange(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault();
                handleAttemptSend();
              }
            }}
            className="w-full h-full resize-none bg-transparent text-[13px] leading-relaxed text-[#1F2329] placeholder:text-[#C5CBD3] focus:outline-none thin-scroll"
          />
        </div>

        {/* Bottom-right Send(S) + subtle read-only notice */}
        <div className="shrink-0 px-3 pb-2 flex items-center justify-between gap-2 select-none">
          <div className="min-w-0 text-[11px] text-[#98A1AE] truncate pl-0.5 transition-opacity">
            {hint ? <span>{hint}</span> : null}
          </div>
          <button
            type="button"
            onClick={handleAttemptSend}
            title="只读归档模式，无法发送消息"
            className={`px-2.5 py-0.5 rounded-[5px] text-[12.5px] transition shrink-0 ${
              hasContent
                ? "text-[#2683F5] hover:bg-[#EEF5FF] font-medium cursor-pointer"
                : "text-[#C2C8D1] hover:text-[#98A1AE] cursor-pointer"
            }`}
          >
            发送(S)
          </button>
        </div>
      </div>
    </div>
  );
}

export const ChatStage = memo(function ChatStage({
  conv,
  jumpTarget,
  refreshNonce = 0,
  inspectorOpen,
  showMembersRail = false,
  onToggleInspector,
  onSelectUser,
  onJumpToMessage,
  onPreviewFile,
  onOpenLightbox,
}: ChatStageProps) {
  const convLid = conv?.lid ?? "";
  const isGroup = conv ? conv.category === "group" || conv.convType === 1 : false;
  const isDM = conv ? conv.category === "dm" || conv.convType === 0 : false;

  const [kindFilter, setKindFilter] = useState<KindFilterId>("");
  const [queryInput, setQueryInput] = useState("");
  const [query, setQuery] = useState("");
  const [senderFilter, setSenderFilter] = useState("");
  const [dateFilter, setDateFilter] = useState<DateYmdValue>(EMPTY_DATE_YMD);
  const [advancedFiltersOpen, setAdvancedFiltersOpen] = useState(false);
  const [filterMeta, setFilterMeta] = useState<FilterMeta>({ years: [], senders: [] });

  // Banner state (group announcement)
  const [bannerAnnouncement, setBannerAnnouncement] = useState<AnnouncementInfo | null>(null);
  const [dismissedAnnConvs, setDismissedAnnConvs] = useState<Set<string>>(() => new Set());
  const [annBannerExpanded, setAnnBannerExpanded] = useState(false);

  // Native bottom-anchored bidirectional message window state
  const [messages, setMessages] = useState<MessageItem[]>([]);
  const [totalFiltered, setTotalFiltered] = useState(0);
  const [loadedConvLid, setLoadedConvLid] = useState("");
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [loadingNewer, setLoadingNewer] = useState(false);
  const [hasBefore, setHasBefore] = useState(false);
  const [hasAfter, setHasAfter] = useState(false);
  const [atBottom, setAtBottom] = useState(true);
  const [highlightLid, setHighlightLid] = useState<string | null>(null);
  const [reloadNonce, setReloadNonce] = useState(0);
  const [copiedContact, setCopiedContact] = useState(false);

  const scrollerElRef = useRef<HTMLDivElement | null>(null);
  const chatFilterPopoverRef = useRef<HTMLDivElement>(null);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const loadedConvLidRef = useRef("");
  const convLidRef = useRef(convLid);
  convLidRef.current = convLid;
  const convJustSwitchedRef = useRef(false);
  const pendingAnchorRef = useRef<string | null>(null);
  const pendingScrollActionRef = useRef<PendingScrollAction>(null);
  const queryRef = useRef("");
  const hasAnyFilterRef = useRef(false);
  hasAnyFilterRef.current = kindFilter !== "" || query !== "" || senderFilter !== "" || hasDateYmd(dateFilter);
  const loadTokenRef = useRef(0);
  const windowStartRef = useRef(0);
  const windowEndRef = useRef(0);
  const hasBeforeRef = useRef(false);
  const hasAfterRef = useRef(false);
  const atBottomRef = useRef(true);
  const loadingOlderRef = useRef(false);
  const loadingNewerRef = useRef(false);
  const messagesRef = useRef<MessageItem[]>([]);
  messagesRef.current = messages;
  const filterMetaLoadedConvRef = useRef("");

  const scrollToMessageDom = useCallback((msgLid: string, behavior: ScrollBehavior) => {
    const el = scrollerElRef.current;
    if (!el) return false;
    const targetEl = el.querySelector<HTMLElement>(`[data-msg-lid="${msgLid}"]`);
    if (!targetEl) return false;
    const elRect = el.getBoundingClientRect();
    const targetRect = targetEl.getBoundingClientRect();
    const nextTop = el.scrollTop + (targetRect.top - elRect.top) - (el.clientHeight - targetRect.height) / 2;
    if (behavior === "auto") {
      el.scrollTop = Math.max(0, nextTop);
    } else {
      el.scrollTo({ top: Math.max(0, nextTop), behavior });
    }
    return true;
  }, []);

  const applyWindowResponse = useCallback(
    (targetConvLid: string, res: MessageWindowResp, anchorLid: string | null) => {
      const next = applyInitialWindow(res);
      windowStartRef.current = next.windowStart;
      windowEndRef.current = next.windowEnd;
      hasBeforeRef.current = next.hasBefore;
      hasAfterRef.current = next.hasAfter;
      atBottomRef.current = !next.hasAfter;

      pendingScrollActionRef.current =
        hasId(anchorLid) && res.anchorIndex >= 0
          ? { kind: "anchor", msgLid: anchorLid }
          : { kind: "bottom" };

      loadedConvLidRef.current = targetConvLid;
      setLoadedConvLid(targetConvLid);
      setTotalFiltered(next.total);
      setMessages(next.items);
      setHasBefore(next.hasBefore);
      setHasAfter(next.hasAfter);
      setAtBottom(!next.hasAfter);

      if (hasId(anchorLid) && res.anchorIndex >= 0) {
        setHighlightLid(anchorLid);
      }
    },
    [],
  );

  // Reset filters when switching conversation (zero skeleton, instant cache hydration if warm)
  useLayoutEffect(() => {
    convJustSwitchedRef.current = true;
    setKindFilter("");
    setQueryInput("");
    setQuery("");
    queryRef.current = "";
    setSenderFilter("");
    setDateFilter(EMPTY_DATE_YMD);
    setAdvancedFiltersOpen(false);
    setFilterMeta({ years: [], senders: [] });
    filterMetaLoadedConvRef.current = "";
    setHighlightLid(null);
    setAnnBannerExpanded(false);
    setBannerAnnouncement(null);
    setCopiedContact(false);
    if (copyTimerRef.current) {
      clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }

    const hasJumpAnchor = Boolean(jumpTarget && jumpTarget.convLid === convLid && hasId(jumpTarget.msgLid));
    if (!hasJumpAnchor) {
      pendingAnchorRef.current = null;
    }

    if (!hasId(convLid)) {
      loadedConvLidRef.current = "";
      setLoadedConvLid("");
      setMessages([]);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [convLid]);

  // Handle external jumpTarget updates
  useLayoutEffect(() => {
    const convSwitched = convJustSwitchedRef.current;
    convJustSwitchedRef.current = false;

    if (!jumpTarget || jumpTarget.convLid !== convLid || !hasId(jumpTarget.msgLid)) return;

    const hasFilter = kindFilter !== "" || query !== "" || senderFilter !== "" || hasDateYmd(dateFilter);

    if (!convSwitched) {
      const existingIdx = messagesRef.current.findIndex((m) => m.lid === jumpTarget.msgLid);
      if (existingIdx >= 0 && !hasFilter) {
        scrollToMessageDom(jumpTarget.msgLid, "smooth");
        setHighlightLid(jumpTarget.msgLid);
        return;
      }
    }

    setKindFilter("");
    setQueryInput("");
    setQuery("");
    queryRef.current = "";
    setSenderFilter("");
    setDateFilter(EMPTY_DATE_YMD);
    pendingAnchorRef.current = jumpTarget.msgLid;
    if (!convSwitched) {
      setReloadNonce((n) => n + 1);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [jumpTarget?.convLid, jumpTarget?.msgLid, jumpTarget?.nonce, convLid]);

  // Auto-clear amber highlight after 2.4s
  useEffect(() => {
    if (highlightLid === null) return;
    const timer = setTimeout(() => setHighlightLid(null), 2400);
    return () => clearTimeout(timer);
  }, [highlightLid]);

  // Lazy-load per-conversation filter metadata (years + senders) only when the filter popover is opened
  useEffect(() => {
    if (!hasId(convLid) || !advancedFiltersOpen) return;
    if (filterMetaLoadedConvRef.current === `${convLid}:${refreshNonce}`) return;
    let active = true;
    void NativeService.getConvFilterMeta(convLid)
      .then((meta) => {
        if (!active) return;
        filterMetaLoadedConvRef.current = `${convLid}:${refreshNonce}`;
        setFilterMeta({ years: meta.years || [], senders: meta.senders || [] });
      })
      .catch(() => {
        if (active) setFilterMeta({ years: [], senders: [] });
      });
    return () => {
      active = false;
    };
  }, [convLid, advancedFiltersOpen, refreshNonce]);

  // Fetch lightweight group announcement banner details via shared in-memory sidecar (zero SQLite/disk I/O)
  useEffect(() => {
    if (!conv || !conv.hasAnnouncement) {
      setBannerAnnouncement(null);
      return;
    }
    const hit = getCachedConvSidecar(conv.lid);
    if (hit) {
      setBannerAnnouncement(hit.sidecar.announcement || null);
      if (hit.fresh) return;
    }
    let active = true;
    const raf = window.requestAnimationFrame(() => {
      if (!active) return;
      void prefetchConvSidecar(conv.lid)
        .then((res) => {
          if (!active) return;
          setBannerAnnouncement(res.announcement || null);
        })
        .catch(() => {
          if (!active) return;
          if (!hit) setBannerAnnouncement(null);
        });
    });
    return () => {
      active = false;
      window.cancelAnimationFrame(raf);
    };
  }, [conv?.lid, conv?.hasAnnouncement, refreshNonce]);

  // Debounce in-chat text search
  useEffect(() => {
    const timer = setTimeout(() => {
      const next = queryInput.trim();
      if (next !== queryRef.current) {
        queryRef.current = next;
        setQuery(next);
      }
    }, 180);
    return () => clearTimeout(timer);
  }, [queryInput]);

  // Fetch initial / filter-changed / anchored message window (instant LRU cache hit when unfiltered)
  useLayoutEffect(() => {
    if (!hasId(convLid)) {
      setMessages([]);
      setTotalFiltered(0);
      setHasBefore(false);
      setHasAfter(false);
      return;
    }

    const isConvSwitch = loadedConvLidRef.current !== convLid;
    const hasActiveFilters = kindFilter !== "" || query !== "" || senderFilter !== "" || hasDateYmd(dateFilter);
    if (isConvSwitch && hasActiveFilters) {
      return;
    }

    const token = ++loadTokenRef.current;
    loadingOlderRef.current = false;
    loadingNewerRef.current = false;
    setLoadingOlder(false);
    setLoadingNewer(false);

    const anchorLid = pendingAnchorRef.current;
    pendingAnchorRef.current = null;

    const isUnfilteredLatest = !hasActiveFilters && !hasId(anchorLid);
    if (isUnfilteredLatest) {
      const cached = getCachedMessageWindow(convLid);
      if (cached) {
        applyWindowResponse(convLid, cached.resp, null);
        if (cached.fresh) {
          return;
        }
        // Cached window is from before a live sync: show instantly, revalidate quietly in background
        void prefetchMessageWindow(convLid)
          .then((res) => {
            if (token !== loadTokenRef.current || convLidRef.current !== convLid) return;
            if (hasWindowChanged(cached.resp, res)) {
              applyWindowResponse(convLid, res, null);
            }
          })
          .catch(() => {});
        return;
      }
    }

    const reqPromise = isUnfilteredLatest
      ? prefetchMessageWindow(convLid)
      : NativeService.getMessageWindow({
          convLid,
          kind: kindFilter,
          query,
          sender: senderFilter,
          year: dateFilter.year,
          month: dateFilter.month,
          day: dateFilter.day,
          anchorLid: anchorLid ?? "",
          offset: -1,
          limit: WINDOW_SIZE,
        });

    void reqPromise
      .then((res) => {
        if (token !== loadTokenRef.current) return;
        if (isUnfilteredLatest) {
          setCachedMessageWindow(convLid, res);
        }
        applyWindowResponse(convLid, res, anchorLid);
      })
      .catch(() => {
        if (token !== loadTokenRef.current) return;
        loadedConvLidRef.current = convLid;
        setLoadedConvLid(convLid);
      });
  }, [
    convLid,
    kindFilter,
    query,
    senderFilter,
    dateFilter.year,
    dateFilter.month,
    dateFilter.day,
    reloadNonce,
    applyWindowResponse,
  ]);

  // Quietly merge newly arrived messages on live background sync without resetting scroll or remounting Virtuoso
  useEffect(() => {
    if (refreshNonce === 0) return;
    const targetConv = convLidRef.current;
    if (!hasId(targetConv) || loadedConvLidRef.current !== targetConv) return;
    if (hasAnyFilterRef.current) return;

    const token = loadTokenRef.current;
    let alive = true;
    void NativeService.getMessageWindow({
      convLid: targetConv,
      kind: "",
      query: "",
      sender: "",
      year: 0,
      month: 0,
      day: 0,
      anchorLid: "",
      offset: -1,
      limit: 30,
    })
      .then((res) => {
        if (!alive || token !== loadTokenRef.current || convLidRef.current !== targetConv || hasAnyFilterRef.current) {
          return;
        }
        const { next, appendedCount, shouldScrollBottom } = mergeLiveTailWindow(
          {
            items: messagesRef.current,
            windowStart: windowStartRef.current,
            windowEnd: windowEndRef.current,
            total: res.total,
            hasBefore: hasBeforeRef.current,
            hasAfter: hasAfterRef.current,
          },
          res,
          atBottomRef.current,
        );
        setTotalFiltered(next.total);
        windowStartRef.current = next.windowStart;
        windowEndRef.current = next.windowEnd;
        hasBeforeRef.current = next.hasBefore;
        hasAfterRef.current = next.hasAfter;
        setHasBefore(next.hasBefore);
        setHasAfter(next.hasAfter);
        if (shouldScrollBottom) {
          pendingScrollActionRef.current = { kind: "bottom" };
        }
        if (appendedCount > 0) {
          setMessages(next.items);
        }
      })
      .catch(() => {});

    return () => {
      alive = false;
    };
  }, [refreshNonce]);

  const loadOlder = useCallback(async () => {
    if (!hasId(convLid) || loadingOlderRef.current || !hasBeforeRef.current || windowStartRef.current <= 0) return;
    const token = loadTokenRef.current;
    loadingOlderRef.current = true;
    setLoadingOlder(true);

    const nextStart = Math.max(0, windowStartRef.current - PAGE_LOAD_SIZE);
    const count = windowStartRef.current - nextStart;
    try {
      const res = await NativeService.getMessageWindow({
        convLid,
        kind: kindFilter,
        query,
        sender: senderFilter,
        year: dateFilter.year,
        month: dateFilter.month,
        day: dateFilter.day,
        anchorLid: "",
        offset: nextStart,
        limit: count,
      });
      if (token !== loadTokenRef.current) return;
      const { next, prependedCount } = prependOlderWindow(
        {
          items: messagesRef.current,
          windowStart: windowStartRef.current,
          windowEnd: windowEndRef.current,
          total: totalFiltered,
          hasBefore: hasBeforeRef.current,
          hasAfter: hasAfterRef.current,
        },
        res,
        MAX_DOM_MESSAGES,
      );
      windowStartRef.current = next.windowStart;
      windowEndRef.current = next.windowEnd;
      hasBeforeRef.current = next.hasBefore;
      hasAfterRef.current = next.hasAfter;
      setHasBefore(next.hasBefore);
      setHasAfter(next.hasAfter);
      if (prependedCount > 0) {
        const el = scrollerElRef.current;
        if (el) {
          pendingScrollActionRef.current = {
            kind: "prepend",
            prevScrollHeight: el.scrollHeight,
            prevScrollTop: el.scrollTop,
          };
        }
        setMessages(next.items);
      }
    } catch {
      // ignore transient errors
    } finally {
      if (token === loadTokenRef.current) {
        loadingOlderRef.current = false;
        setLoadingOlder(false);
      }
    }
  }, [convLid, kindFilter, query, senderFilter, dateFilter.year, dateFilter.month, dateFilter.day]);

  const loadNewer = useCallback(async () => {
    if (!hasId(convLid) || loadingNewerRef.current || !hasAfterRef.current) return;
    const token = loadTokenRef.current;
    loadingNewerRef.current = true;
    setLoadingNewer(true);

    const nextOffset = windowEndRef.current;
    try {
      const res = await NativeService.getMessageWindow({
        convLid,
        kind: kindFilter,
        query,
        sender: senderFilter,
        year: dateFilter.year,
        month: dateFilter.month,
        day: dateFilter.day,
        anchorLid: "",
        offset: nextOffset,
        limit: PAGE_LOAD_SIZE,
      });
      if (token !== loadTokenRef.current) return;
      const { next, appendedCount } = appendNewerWindow(
        {
          items: messagesRef.current,
          windowStart: windowStartRef.current,
          windowEnd: windowEndRef.current,
          total: totalFiltered,
          hasBefore: hasBeforeRef.current,
          hasAfter: hasAfterRef.current,
        },
        res,
      );
      windowEndRef.current = next.windowEnd;
      hasAfterRef.current = next.hasAfter;
      setHasAfter(next.hasAfter);
      if (appendedCount > 0) {
        setMessages(next.items);
      }
    } catch {
      // ignore transient errors
    } finally {
      if (token === loadTokenRef.current) {
        loadingNewerRef.current = false;
        setLoadingNewer(false);
      }
    }
  }, [convLid, kindFilter, query, senderFilter, dateFilter.year, dateFilter.month, dateFilter.day]);

  const jumpInsideOrAcross = useCallback(
    (targetConvLid: string, targetMsgLid: string) => {
      if (!hasId(targetMsgLid)) return;
      if (hasId(targetConvLid) && targetConvLid !== convLid) {
        onJumpToMessage(targetConvLid, targetMsgLid);
        return;
      }
      const existingIdx = messagesRef.current.findIndex((m) => m.lid === targetMsgLid);
      if (existingIdx >= 0) {
        scrollToMessageDom(targetMsgLid, "smooth");
        setHighlightLid(targetMsgLid);
        return;
      }
      setKindFilter("");
      setQueryInput("");
      setQuery("");
      queryRef.current = "";
      setSenderFilter("");
      setDateFilter(EMPTY_DATE_YMD);
      pendingAnchorRef.current = targetMsgLid;
      setReloadNonce((n) => n + 1);
    },
    [convLid, onJumpToMessage],
  );

  const scrollToLatest = useCallback(() => {
    if (hasAfterRef.current) {
      pendingAnchorRef.current = null;
      setReloadNonce((n) => n + 1);
      return;
    }
    const el = scrollerElRef.current;
    if (el && messages.length > 0) {
      el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
    }
  }, [messages.length]);

  const handleStreamScroll = useCallback(() => {
    const el = scrollerElRef.current;
    if (!el) return;
    const distFromBottom = el.scrollHeight - el.clientHeight - el.scrollTop;
    const nearBottom = distFromBottom <= 96;
    if (nearBottom !== atBottomRef.current) {
      atBottomRef.current = nearBottom;
      setAtBottom(nearBottom);
    }
    if (el.scrollTop <= 260 && hasBeforeRef.current && !loadingOlderRef.current) {
      void loadOlder();
    } else if (distFromBottom <= 260 && hasAfterRef.current && !loadingNewerRef.current) {
      void loadNewer();
    }
  }, [loadOlder, loadNewer]);

  // Synchronous scroll anchoring before first paint: zero visibility:hidden blackout, zero Virtuoso rAF lag
  const isSwitchPending = loadedConvLid !== convLid;
  const hasJumpForConv = Boolean(jumpTarget && jumpTarget.convLid === convLid && hasId(jumpTarget.msgLid));
  const syncCacheHit = isSwitchPending && !hasJumpForConv ? getCachedMessageWindow(convLid) : null;
  const activeMessages = isSwitchPending ? (syncCacheHit ? syncCacheHit.resp.items || [] : null) : messages;
  const activeHasAfter = isSwitchPending ? Boolean(syncCacheHit?.resp.hasAfter) : hasAfter;
  const activeHasBefore = isSwitchPending ? Boolean(syncCacheHit?.resp.hasBefore) : hasBefore;
  const activeAtBottom = isSwitchPending ? !activeHasAfter : atBottom;

  if (isSwitchPending && syncCacheHit && pendingScrollActionRef.current === null) {
    pendingScrollActionRef.current = { kind: "bottom" };
  }

  useLayoutEffect(() => {
    const action = pendingScrollActionRef.current;
    const el = scrollerElRef.current;
    if (!action || !el || !activeMessages || activeMessages.length === 0) return;
    pendingScrollActionRef.current = null;

    if (action.kind === "bottom") {
      el.scrollTop = el.scrollHeight;
      atBottomRef.current = true;
      setAtBottom(true);
    } else if (action.kind === "anchor") {
      if (!scrollToMessageDom(action.msgLid, "auto")) {
        el.scrollTop = el.scrollHeight;
      }
      const nearBottom = el.scrollHeight - el.clientHeight - el.scrollTop <= 96;
      atBottomRef.current = nearBottom;
      setAtBottom(nearBottom);
    } else if (action.kind === "prepend") {
      const delta = el.scrollHeight - action.prevScrollHeight;
      el.scrollTop = action.prevScrollTop + delta;
    }
  }, [convLid, activeMessages, scrollToMessageDom]);

  const hasAdvancedFilter = senderFilter !== "" || hasDateYmd(dateFilter);
  const hasChatPopoverFilter = kindFilter !== "" || hasAdvancedFilter;
  const hasAnyFilter = hasChatPopoverFilter || query !== "";
  const activeKindLabel = KIND_FILTERS.find((f) => f.id === kindFilter)?.label || "";

  useEffect(() => {
    if (!advancedFiltersOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (chatFilterPopoverRef.current && !chatFilterPopoverRef.current.contains(e.target as Node)) {
        setAdvancedFiltersOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setAdvancedFiltersOpen(false);
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [advancedFiltersOpen]);

  const resetFilters = () => {
    setKindFilter("");
    setQueryInput("");
    setQuery("");
    queryRef.current = "";
    setSenderFilter("");
    setDateFilter(EMPTY_DATE_YMD);
  };

  const latestTs = useMemo(() => {
    const lastMsgTs = messages.length > 0 ? messages[messages.length - 1].sendTime : 0;
    return Math.max(conv?.sortTime || 0, lastMsgTs || 0);
  }, [conv?.sortTime, messages]);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current) {
        clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const peerPrimaryContact = !isGroup ? conv?.peerMobile || conv?.peerPhone || "" : "";
  const peerContactTooltip = useMemo(() => {
    if (!conv || isGroup) return "";
    if (conv.peerMobile && conv.peerPhone) {
      return `点击复制手机号 ${conv.peerMobile}（座机：${conv.peerPhone}）`;
    }
    if (conv.peerMobile) return `点击复制手机号 ${conv.peerMobile}`;
    if (conv.peerPhone) return `点击复制座机 ${conv.peerPhone}`;
    return "";
  }, [conv, isGroup]);

  const handleCopyPeerContact = useCallback(async (num: string) => {
    if (!num) return;
    let copied = false;
    try {
      await navigator.clipboard.writeText(num);
      copied = true;
    } catch {
      try {
        const ta = document.createElement("textarea");
        ta.value = num;
        ta.style.position = "fixed";
        ta.style.opacity = "0";
        document.body.appendChild(ta);
        ta.focus();
        ta.select();
        copied = document.execCommand("copy");
        document.body.removeChild(ta);
      } catch {
        copied = false;
      }
    }
    if (!copied) return;
    setCopiedContact(true);
    if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
    copyTimerRef.current = setTimeout(() => {
      setCopiedContact(false);
      copyTimerRef.current = null;
    }, 1400);
  }, []);

  const showAnnBanner =
    Boolean(bannerAnnouncement && bannerAnnouncement.text) && !dismissedAnnConvs.has(convLid);

  if (!conv) {
    return (
      <section className="relative h-full flex-1 flex flex-col items-center justify-center bg-[#fafbfc] text-[#8f959e] select-none px-8">
        <div className="w-14 h-14 rounded-2xl bg-[#eef4fd] text-[#2683f5] flex items-center justify-center mb-3.5 shadow-2xs">
          <MessageSquare className="w-7 h-7" strokeWidth={1.75} />
        </div>
        <div className="text-[14px] font-medium text-[#4e5969]">选择一个会话开始浏览</div>
        <p className="text-[12px] text-[#9aa1ac] mt-1">支持全文检索、时间与发送人筛选、媒体与文档内嵌预览</p>
        <div className="absolute bottom-4 inset-x-0 text-center text-[11px] text-[#adb4bf] select-text">
          WeMemo · Quant (pengzhia@gmail.com) ·{" "}
          <a
            href="https://github.com/Quantatirsk/WeMemo"
            target="_blank"
            rel="noopener noreferrer"
            className="hover:text-[#2683f5] hover:underline transition"
          >
            github.com/Quantatirsk/WeMemo
          </a>{" "}
          · 仅供学习研究使用，严禁作为商业用途
        </div>
      </section>
    );
  }

  const renderQuoteBlock = (msg: MessageItem) => {
    if (!msg.quote) return null;
    const q = msg.quote;
    const canJump = hasId(q.targetLid);
    const previewBody = q.preview || (q.previewKind ? `[${q.previewKind}]` : "原消息");
    const inner = (
      <div
        className={`mb-2 pl-2.5 pr-1.5 py-1 border-l-2 rounded-r-[4px] text-[12px] leading-[1.45] transition ${
          msg.isSelf
            ? "border-[#1d5fb8]/35 bg-black/[0.045] text-[#26466d]"
            : "border-[#2683f5]/45 bg-black/[0.035] text-[#5c6470]"
        } ${canJump ? "hover:bg-black/[0.08] cursor-pointer" : ""}`}
      >
        <div className="flex items-center gap-1.5 font-medium text-[11.5px] opacity-90">
          <span className="truncate">{q.senderName || "引用消息"}</span>
          {canJump && <span className="text-[10px] opacity-65 shrink-0">· 定位</span>}
        </div>
        <div className="line-clamp-3 whitespace-pre-wrap break-words mt-0.5">
          {renderTextWithEmojisAndMentions(previewBody, query, undefined, msg.isSelf, onSelectUser)}
        </div>
      </div>
    );

    if (canJump) {
      return (
        <button
          type="button"
          onClick={() => jumpInsideOrAcross(hasId(q.targetConvLid) ? q.targetConvLid : conv.lid, q.targetLid!)}
          title="点击定位原消息"
          className="block w-full text-left"
        >
          {inner}
        </button>
      );
    }
    return inner;
  };

  const renderMessageBody = (msg: MessageItem) => {
    const media = msg.media;
    const card = msg.card;
    const ct = msg.contentType;
    const bubbleBg = msg.isSelf ? "bg-[#A4D2FF]" : "bg-[#EFF1F4]";

    // 1. AI Assistant Markdown reply
    if (msg.aiMarkdown && msg.aiMarkdown.trim()) {
      return <AiMarkdownBlock markdown={msg.aiMarkdown} />;
    }

    // 2. Group Announcement (ct=570 / isAnnouncement / cardKind=announcement)
    if (msg.isAnnouncement || ct === 570 || card?.cardKind === "announcement") {
      const title = card?.title || "群公告";
      const body = card?.desc || msg.text || "";
      const imgUrl = media?.mediaUrl || media?.thumbUrl;
      return (
        <div className="w-[420px] max-w-full bg-white border border-[#e5e7eb] rounded-[9px] shadow-[0_1px_3px_rgba(15,23,42,0.04)] overflow-hidden">
          <div className="px-4 py-2.5 bg-gradient-to-r from-[#fff8ee] to-white border-b border-[#f5e5cf] flex items-center gap-2">
            <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-[#f59e0b]/15 text-[#c26311] text-[11px] font-semibold">
              <Megaphone className="w-3 h-3" />
              群公告
            </span>
            {title !== "群公告" && (
              <span className="text-[13.5px] font-semibold text-[#1f2329] truncate">{title}</span>
            )}
          </div>
          <div className="px-4 py-3 space-y-2.5">
            {body && (
              <div className="text-[13.5px] leading-[1.68] text-[#1f2329] whitespace-pre-wrap break-words select-text">
                {renderTextWithEmojisAndMentions(body, query, msg.mentions, false, onSelectUser)}
              </div>
            )}
            {imgUrl && (
              <button
                type="button"
                onClick={() =>
                  onOpenLightbox({
                    src: imgUrl,
                    title: media?.fileName || "群公告附图",
                    localPath: media?.localPath,
                  })
                }
                className="inline-block w-fit rounded-[6px] overflow-hidden border border-[#eaecef] cursor-zoom-in bg-[#fafbfc]"
              >
                <img src={imgUrl} alt="群公告附图" loading="lazy" className="block max-w-full max-h-[300px] object-contain" />
              </button>
            )}
          </div>
        </div>
      );
    }

    // 3. Merged Forward Record (ct=4)
    if (ct === 4 || msg.kind === "合并转发") {
      const forwardTitle = (msg.forwardTitle || "聊天记录").trim();
      const rawLines = (msg.text || "")
        .split(/\r?\n/)
        .map((l) => l.trim())
        .filter(Boolean);
      const previewLines = (rawLines[0] === forwardTitle ? rawLines.slice(1) : rawLines).slice(0, 4);
      return (
        <button
          type="button"
          onClick={() => void NativeService.openForwardWindow(msg.lid)}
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
                  {renderTextWithEmojisAndMentions(line, query, undefined, false, onSelectUser)}
                </div>
              ))}
            </div>
          )}
          <div className="mt-2.5 pt-1.5 border-t border-[#f0f1f4] flex items-center justify-between text-[11px] text-[#9aa1ac]">
            <span>聊天记录</span>
            <span className="tabular-nums">
              {msg.forwardCount && msg.forwardCount > 0 ? `共 ${msg.forwardCount} 条` : "点击查看"}
            </span>
          </div>
        </button>
      );
    }

    // 4. Mixed Graphic + Text (ct=123)
    if (ct === 123 || (msg.mixedItems && msg.mixedItems.length > 0)) {
      const segments = msg.mixedItems || [];
      return (
        <div className={`${bubbleBg} rounded-[6px] px-3 py-2 text-[14px] leading-[1.58] text-[#1f2329] max-w-full space-y-2 select-text`}>
          {renderQuoteBlock(msg)}
          {segments.map((seg, idx) => {
            if (seg.type === "image" || seg.media?.mediaMime?.startsWith("image/")) {
              const src = seg.media?.mediaUrl || seg.media?.thumbUrl || seg.media?.externalUrl;
              if (src) {
                return (
                  <button
                    key={idx}
                    type="button"
                    onClick={() =>
                      onOpenLightbox({
                        src,
                        title: seg.media?.fileName || "图文消息图片",
                        localPath: seg.media?.localPath,
                      })
                    }
                    className="block rounded-[6px] overflow-hidden border border-black/[0.08] bg-white cursor-zoom-in"
                  >
                    <img src={src} alt={seg.media?.fileName || "图片"} loading="lazy" className="block max-w-[300px] max-h-[240px] object-contain" />
                  </button>
                );
              }
              return (
                <div key={idx} className="inline-flex items-center gap-1.5 text-[12px] text-[#646a73] bg-white/70 rounded px-2 py-1">
                  <ImageIcon className="w-3.5 h-3.5" />
                  <span>图片未缓存到本地</span>
                </div>
              );
            }
            if (seg.type === "file" && seg.media) {
              const fname = seg.media.fileName || "文件";
              return (
                <button
                  key={idx}
                  type="button"
                  onClick={() =>
                    onPreviewFile({
                      fileName: fname,
                      mediaUrl: seg.media?.mediaUrl,
                      localPath: seg.media?.localPath,
                      fileSize: seg.media?.fileSize,
                      mediaMime: seg.media?.mediaMime,
                      ext: extOf(fname),
                    })
                  }
                  className="w-[252px] max-w-full bg-white rounded-[7px] px-3 py-2 flex items-center justify-between gap-2.5 text-left border border-black/[0.08] hover:border-[#2683f5]/60 transition cursor-pointer"
                >
                  <span className="text-[12.5px] text-[#1f2329] truncate">{fname}</span>
                  <FileTypeIcon fileName={fname} mimeType={seg.media.mediaMime} size={24} />
                </button>
              );
            }
            if (seg.text) {
              return (
                <div key={idx} className="whitespace-pre-wrap break-words">
                  {renderTextWithEmojisAndMentions(seg.text, query, seg.mentions || msg.mentions, msg.isSelf, onSelectUser)}
                </div>
              );
            }
            return null;
          })}
        </div>
      );
    }

    // 5. Image / Sticker (ct=48/14/7/101/29)
    if (ct === 48 || ct === 14 || ct === 7 || ct === 101 || ct === 29 || msg.kind === "图片" || msg.kind === "表情") {
      const src = media?.mediaUrl || media?.thumbUrl || media?.externalUrl || "";
      const isSticker = ct === 29 || msg.kind === "表情";
      if (src) {
        const title = media?.fileName || (media?.localPath ? baseName(media.localPath) : isSticker ? "表情" : "图片");
        return (
          <div className="flex flex-col gap-1">
            {msg.quote && <div className={`${bubbleBg} rounded-[6px] px-3 pt-2 pb-0.5`}>{renderQuoteBlock(msg)}</div>}
            <button
              type="button"
              onClick={() => onOpenLightbox({ src, title, localPath: media?.localPath })}
              className={`inline-block w-fit rounded-[8px] overflow-hidden cursor-zoom-in transition ${
                isSticker
                  ? "bg-transparent hover:brightness-95"
                  : "border border-[#eaecef] hover:border-[#cfd6df] bg-[#fafbfc]"
              }`}
            >
              <img
                src={src}
                alt={title}
                loading="lazy"
                className={
                  isSticker
                    ? "block max-w-[144px] max-h-[144px] object-contain"
                    : "block max-w-[320px] max-h-[260px] object-contain"
                }
              />
            </button>
          </div>
        );
      }
      return (
        <div className="inline-flex items-center gap-2 px-3 py-2 rounded-[8px] border border-[#eaecef] bg-[#fafbfc] text-[12.5px] text-[#8f959e]">
          <ImageIcon className="w-4 h-4 shrink-0 text-[#aeb6c2]" />
          <span>{isSticker ? "表情图片未缓存到本地" : "图片未缓存到本地"}</span>
        </div>
      );
    }

    // 6. Voice (ct=16)
    if (ct === 16 || msg.kind === "语音") {
      return (
        <VoiceMessagePlayer
          mediaUrl={media?.mediaUrl}
          audioWavUrl={media?.audioWavUrl}
          duration={media?.duration}
          transcript={msg.voiceTranscript}
          isSelf={msg.isSelf}
          mediaExists={media?.mediaExists}
        />
      );
    }

    // 7. Video (ct=17)
    if (ct === 17 || msg.kind === "视频") {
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
        <div className="w-[238px] max-w-full bg-white border border-[#e5e7eb] rounded-[8px] px-3.5 py-2.5 flex items-center gap-3 shadow-[0_1px_2px_rgba(15,23,42,0.03)]">
          <div className="w-9 h-9 rounded-[6px] bg-[#eef5ff] text-[#2683f5] flex items-center justify-center shrink-0">
            <Film className="w-4 h-4" />
          </div>
          <div className="min-w-0">
            <div className="text-[13px] font-medium text-[#1f2329] truncate">
              {media?.fileName || "视频消息"}
              {media?.duration ? ` · ${media.duration}"` : ""}
            </div>
            <div className="text-[11px] text-[#8f959e]">原视频未缓存到本地</div>
          </div>
        </div>
      );
    }

    // 8. File / Cloud File (ct=15/221/8/102)
    if (ct === 15 || ct === 221 || ct === 8 || ct === 102 || msg.kind === "文件" || msg.kind === "云文件") {
      const fname = media?.fileName || (msg.text || "").replace(/^\[?文件\]?[:：\s]*/i, "").trim() || "未命名文件";
      const badge = fileBadgeMeta(fname);
      const isWeDrive = ct === 221 || Boolean(media?.weDriveKey);
      const hasFile = Boolean(media?.mediaExists && (media?.mediaUrl || media?.localPath));
      const fileTarget: PreviewTarget = {
        fileName: fname,
        mediaUrl: media?.mediaUrl,
        localPath: media?.localPath,
        fileSize: media?.fileSize,
        mediaMime: media?.mediaMime,
        ext: extOf(fname),
        isPosterOnly: media?.isPosterOnly,
        duration: media?.duration,
      };

      return (
        <button
          type="button"
          onClick={() => {
            if (hasFile && media?.mediaUrl && IMG_EXT.has(extOf(fname))) {
              onOpenLightbox({ src: media.mediaUrl, title: fname, localPath: media.localPath });
            } else {
              onPreviewFile(fileTarget);
            }
          }}
          className={`w-[280px] max-w-full bg-white rounded-[9px] px-3.5 py-3 flex items-center justify-between gap-3 text-left transition shadow-[0_1px_2px_rgba(15,23,42,0.03)] border cursor-pointer ${
            hasFile
              ? "border-[#e5e7eb] hover:border-[#2683f5]/60"
              : "border-[#eceef2] hover:border-[#cfd6df]"
          }`}
        >
          <div className="min-w-0 flex-1">
            <div className="text-[13.5px] leading-[1.4] text-[#1f2329] line-clamp-2 break-all">{fname}</div>
            <div className="mt-1.5 flex items-center gap-1.5 text-[11px] text-[#8f959e] flex-wrap">
              {isWeDrive && (
                <span className="inline-flex items-center gap-0.5 px-1.5 py-0.25 rounded bg-[#eef5ff] text-[#2683f5] font-medium">
                  <Cloud className="w-2.5 h-2.5" />
                  微盘
                </span>
              )}
              {media?.fileSize && media.fileSize > 0 ? (
                <span className="tabular-nums">{formatBytes(media.fileSize)}</span>
              ) : null}
              <span>{hasFile ? badge.desc : "未缓存到本地"}</span>
            </div>
          </div>
          <FileTypeIcon fileName={fname} mimeType={media?.mediaMime} size={40} />
        </button>
      );
    }

    // 9. Contact Business Card (ct=41 / msg.contactCard)
    if (msg.contactCard || ct === 41 || msg.kind === "名片") {
      return (
        <ContactCardBlock
          card={msg.contactCard}
          fallbackName={msg.text}
          onSelectUser={onSelectUser}
        />
      );
    }

    // 10. Location Card (ct=6 / msg.location)
    if (msg.location || ct === 6 || msg.kind === "位置") {
      return (
        <LocationCardBlock
          location={msg.location}
          fallbackTitle={msg.text || "位置分享"}
          variant="chat"
        />
      );
    }

    // 11. Call Record (ct=40/503/1018)
    if (ct === 40 || ct === 503 || ct === 1018 || card?.cardKind === "call" || msg.kind === "通话记录") {
      const durText = formatCallDuration(card?.callDuration);
      const countText =
        card?.callParticipants && card.callParticipants.length > 0 ? `${card.callParticipants.length}人参与` : "";
      return (
        <div
          className={`inline-flex items-center gap-2 rounded-[6px] px-3 py-2 text-[13.5px] text-[#1f2329] ${bubbleBg}`}
        >
          <Phone className="w-3.5 h-3.5 text-[#2683f5] shrink-0" />
          <span>{msg.text || card?.title || "语音/视频通话"}</span>
          {durText && <span className="text-[12px] opacity-75 tabular-nums">{durText}</span>}
          {countText && <span className="text-[11px] opacity-65">· {countText}</span>}
        </div>
      );
    }

    // 12. Multi-Article Card (ct=35 or card.articles)
    if (card?.articles && card.articles.length > 0) {
      const [first, ...rest] = card.articles;
      const firstHref = safeExternalUrl(first?.url);
      const firstBody = first ? (
        first.coverUrl ? (
          <div className="relative h-[150px] bg-[#eef1f6] overflow-hidden">
            <img
              src={first.coverUrl}
              alt={first.title || ""}
              loading="lazy"
              onError={(e) => {
                e.currentTarget.style.display = "none";
              }}
              className="w-full h-full object-cover group-hover:scale-[1.02] transition-transform duration-200"
            />
            <div className="absolute inset-x-0 bottom-0 bg-gradient-to-t from-black/75 via-black/35 to-transparent px-3.5 pt-6 pb-2.5">
              <div className="text-[14px] font-medium text-white line-clamp-2 leading-snug">
                {first.title || "企业资讯"}
              </div>
            </div>
          </div>
        ) : (
          <div className={`px-4 py-3 ${firstHref ? "hover:bg-[#f9fafc] transition" : ""}`}>
            <div className={`text-[14px] font-medium text-[#1f2329] leading-snug ${firstHref ? "group-hover:text-[#2683f5]" : ""}`}>
              {first.title || "企业资讯"}
            </div>
            {first.desc && <div className="mt-1 text-[12px] text-[#78808c] line-clamp-2">{first.desc}</div>}
          </div>
        )
      ) : null;
      return (
        <div className="w-[348px] max-w-full bg-white border border-[#dfe3ea] rounded-[9px] shadow-[0_1px_4px_rgba(15,23,42,0.05)] overflow-hidden">
          {first &&
            (firstHref ? (
              <a
                href={firstHref}
                target="_blank"
                rel="noopener noreferrer"
                className="block group"
              >
                {firstBody}
              </a>
            ) : (
              <div className="block">{firstBody}</div>
            ))}
          {rest.length > 0 && (
            <div className="divide-y divide-[#f0f1f4] border-t border-[#f0f1f4]">
              {rest.map((art, i) => {
                const artHref = safeExternalUrl(art.url);
                const artContent = (
                  <>
                    <div className="min-w-0 flex-1">
                      <div className={`text-[13px] text-[#1f2329] line-clamp-2 leading-snug ${artHref ? "group-hover:text-[#2683f5]" : ""}`}>
                        {art.title || "文章"}
                      </div>
                      {art.desc && <div className="text-[11px] text-[#8f959e] truncate mt-0.5">{art.desc}</div>}
                    </div>
                    {art.coverUrl && (
                      <img
                        src={art.coverUrl}
                        alt=""
                        loading="lazy"
                        onError={(e) => {
                          e.currentTarget.style.display = "none";
                        }}
                        className="w-11 h-11 rounded-[5px] object-cover shrink-0 bg-[#f2f4f7]"
                      />
                    )}
                  </>
                );
                return artHref ? (
                  <a
                    key={i}
                    href={artHref}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="px-3.5 py-2.5 flex items-center justify-between gap-3 hover:bg-[#f8f9fc] transition group"
                  >
                    {artContent}
                  </a>
                ) : (
                  <div key={i} className="px-3.5 py-2.5 flex items-center justify-between gap-3">
                    {artContent}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      );
    }

    // 13. WeDoc Card (ct=13 wedoc / msg.weDocPreview / ct=526 / ct=120)
    if (msg.weDocPreview || ct === 526 || ct === 120 || card?.cardKind === "wedoc") {
      const title = msg.weDocPreview?.title || card?.title || msg.text || "在线文档";
      const href = safeExternalUrl(msg.weDocPreview?.url) || safeExternalUrl(card?.url);
      const desc = card?.desc || (card?.creator ? `创建人：${card.creator}` : "");
      return (
        <div className="w-[320px] max-w-full bg-white border border-[#dfe4ee] rounded-[9px] shadow-[0_1px_3px_rgba(15,23,42,0.04)] overflow-hidden">
          <div className="px-3.5 py-3 flex items-start gap-3">
            <div className="w-9 h-9 rounded-[7px] bg-gradient-to-br from-[#2683f5] to-[#4f46e5] text-white flex items-center justify-center shrink-0">
              <FileSpreadsheet className="w-4 h-4" />
            </div>
            <div className="min-w-0 flex-1">
              <div className="text-[13.5px] font-medium text-[#1f2329] leading-snug line-clamp-2 break-words">
                {title}
              </div>
              {desc && <div className="text-[11.5px] text-[#78808c] line-clamp-2 mt-1">{desc}</div>}
            </div>
          </div>
          {href ? (
            <a
              href={href}
              target="_blank"
              rel="noopener noreferrer"
              className="px-3.5 py-2 border-t border-[#f0f1f4] flex items-center justify-between text-[11.5px] text-[#5c6470] hover:text-[#2683f5] hover:bg-[#f9fafc] transition"
            >
              <span>行云在线文档</span>
              <span className="inline-flex items-center gap-0.5">
                打开文档
                <ChevronRight className="w-3.5 h-3.5" />
              </span>
            </a>
          ) : (
            <div className="px-3.5 py-1.5 border-t border-[#f0f1f4] text-[11px] text-[#9aa1ac]">行云在线文档</div>
          )}
        </div>
      );
    }

    // 14. WeDrive Card (ct=565 / ct=520 / cardKind=wedrive)
    if (ct === 565 || ct === 520 || card?.cardKind === "wedrive") {
      const href = safeExternalUrl(card?.weDriveLink) || safeExternalUrl(card?.url);
      return (
        <div className="w-[320px] max-w-full bg-white border border-[#dfe4ee] rounded-[9px] shadow-[0_1px_3px_rgba(15,23,42,0.04)] overflow-hidden">
          <div className="px-3.5 py-3 flex items-start gap-3">
            <div className="w-9 h-9 rounded-[7px] bg-[#eef5ff] text-[#2683f5] flex items-center justify-center shrink-0">
              <Cloud className="w-4 h-4" />
            </div>
            <div className="min-w-0 flex-1">
              <div className="text-[13.5px] font-medium text-[#1f2329] leading-snug line-clamp-2 break-words">
                {card?.title || msg.text || "微盘文件"}
              </div>
              {card?.desc && <div className="text-[11.5px] text-[#78808c] line-clamp-2 mt-1">{card.desc}</div>}
            </div>
          </div>
          {href ? (
            <a
              href={href}
              target="_blank"
              rel="noopener noreferrer"
              className="px-3.5 py-2 border-t border-[#f0f1f4] flex items-center justify-between text-[11.5px] text-[#5c6470] hover:text-[#2683f5] hover:bg-[#f9fafc] transition"
            >
              <span>微盘共享</span>
              <ChevronRight className="w-3.5 h-3.5" />
            </a>
          ) : (
            <div className="px-3.5 py-1.5 border-t border-[#f0f1f4] text-[11px] text-[#9aa1ac]">微盘通知</div>
          )}
        </div>
      );
    }

    // 15. MiniProgram Card (ct=78 / cardKind=miniprogram)
    if (ct === 78 || card?.cardKind === "miniprogram" || msg.kind === "小程序") {
      const previewImg = media?.mediaUrl || media?.thumbUrl;
      return (
        <div className="w-[276px] max-w-full bg-white border border-[#dfe3ea] rounded-[9px] shadow-[0_1px_3px_rgba(15,23,42,0.04)] overflow-hidden">
          <div className="px-3.5 pt-2.5 pb-2">
            {card?.source && (
              <div className="flex items-center gap-1.5 text-[11px] text-[#8f959e] mb-1.5">
                <AppWindow className="w-3 h-3 text-[#10b981]" />
                <span className="truncate">{card.source}</span>
              </div>
            )}
            <div className="text-[13.5px] font-medium text-[#1f2329] leading-snug line-clamp-2">
              {card?.title || msg.text || "小程序卡片"}
            </div>
            {card?.desc && <div className="text-[11.5px] text-[#78808c] line-clamp-2 mt-1">{card.desc}</div>}
            {previewImg && (
              <img
                src={previewImg}
                alt={card?.title || "小程序封面"}
                loading="lazy"
                className="mt-2 w-full max-h-[160px] object-cover rounded-[5px] border border-[#f0f1f4]"
              />
            )}
          </div>
          <div className="px-3.5 py-1.5 border-t border-[#f0f1f4] flex items-center gap-1 text-[11px] text-[#8f959e]">
            <AppWindow className="w-3 h-3 text-[#10b981]" />
            <span>小程序</span>
          </div>
        </div>
      );
    }

    // 16. OA / App / Dynamic / Link Card (ct=38/31/531/573/13 or msg.card)
    if (card || ct === 38 || ct === 31 || ct === 531 || ct === 573 || ct === 13) {
      const title = card?.title || msg.text || msg.kind || "应用卡片";
      const parsedBody = card?.desc ? parseCardMarkup(card.desc) : [];
      const firstSafeRunHref = parsedBody
        .flatMap((l) => l.runs)
        .map((r) => safeExternalUrl(r.href))
        .find(Boolean);
      const href = safeExternalUrl(card?.url) || safeExternalUrl(card?.weDriveLink) || firstSafeRunHref || "";
      const isLinkCard = ct === 13 || msg.kind === "链接";
      return (
        <div
          className={`${
            isLinkCard ? "w-[336px]" : "w-[410px]"
          } max-w-full bg-white border border-[#dbe0e8] rounded-[9px] shadow-[0_2px_6px_rgba(15,23,42,0.05)] overflow-hidden`}
        >
          <div className="px-4 pt-3.5 pb-3">
            <div className="flex items-start justify-between gap-2.5">
              <div className="text-[14.5px] font-medium text-[#111827] leading-[1.45] break-words select-text">
                {href ? (
                  <a href={href} target="_blank" rel="noopener noreferrer" className="hover:text-[#2683f5] transition">
                    {renderTextWithEmojisAndMentions(title, query, undefined, false, onSelectUser)}
                  </a>
                ) : (
                  renderTextWithEmojisAndMentions(title, query, undefined, false, onSelectUser)
                )}
              </div>
              {card?.iconUrl ? (
                <img
                  src={card.iconUrl}
                  alt=""
                  loading="lazy"
                  onError={(e) => {
                    e.currentTarget.style.display = "none";
                  }}
                  className="w-9 h-9 rounded-[6px] object-cover shrink-0 bg-[#f2f4f7]"
                />
              ) : isLinkCard ? (
                <div className="w-8 h-8 rounded-[6px] bg-[#eef5ff] text-[#2683f5] flex items-center justify-center shrink-0">
                  <Link2 className="w-4 h-4" />
                </div>
              ) : null}
            </div>

            {parsedBody.length > 0 && (
              <div className="mt-2 space-y-1 text-[13px] leading-[1.6] break-words select-text">
                {parsedBody.map((line, li) => (
                  <div key={li}>
                    {line.runs.map((run, ri) => {
                      const cls = `${cardToneClass(run.tone)}${run.bold ? " font-semibold" : ""}`;
                      const style = run.color ? { color: run.color } : undefined;
                      const runHref = safeExternalUrl(run.href);
                      if (runHref) {
                        return (
                          <a
                            key={ri}
                            href={runHref}
                            target="_blank"
                            rel="noopener noreferrer"
                            className={`${cls} underline decoration-current/40 hover:decoration-current`}
                            style={style}
                          >
                            {renderTextWithEmojisAndMentions(run.text, query, undefined, false, onSelectUser)}
                          </a>
                        );
                      }
                      return (
                        <span key={ri} className={cls} style={style}>
                          {renderTextWithEmojisAndMentions(run.text, query, undefined, false, onSelectUser)}
                        </span>
                      );
                    })}
                  </div>
                ))}
              </div>
            )}
          </div>
          <div className="mx-4 border-t border-[#eef0f4]" />
          {href ? (
            <a
              href={href}
              target="_blank"
              rel="noopener noreferrer"
              className="px-4 py-2 flex items-center justify-between text-[12.5px] text-[#374151] hover:text-[#2683f5] hover:bg-[#f9fafc] transition group"
            >
              <span>{card?.actionText || (isLinkCard ? "打开链接" : "立即查看")}</span>
              <ChevronRight className="w-4 h-4 text-[#9aa1ac] group-hover:text-[#2683f5] transition" />
            </a>
          ) : (
            <div className="px-4 py-2 flex items-center justify-between text-[11.5px] text-[#8f959e]">
              <span>{card?.source || (isLinkCard ? "链接分享" : "应用通知")}</span>
            </div>
          )}
        </div>
      );
    }

    // 17. Standard Text Bubble (ct=0/2 and fallback)
    return (
      <div
        className={`${bubbleBg} rounded-[6px] px-3 py-2 text-[14px] leading-[1.58] text-[#1f2329] whitespace-pre-wrap break-words select-text max-w-full`}
      >
        {renderQuoteBlock(msg)}
        <div>
          {msg.text
            ? renderTextWithEmojisAndMentions(msg.text, query, msg.mentions, msg.isSelf, onSelectUser)
            : `[${msg.kind || "消息"}]`}
        </div>
      </div>
    );
  };

  return (
    <section className="h-full flex-1 flex flex-col bg-white min-w-0 relative">
      {/* Native Chat Header */}
      <header className="h-[52px] shrink-0 px-5 border-b border-[#E6EAF0] flex items-center justify-between gap-3 drag-region bg-white">
        <div className="flex items-center gap-2 min-w-0 flex-1 overflow-hidden">
          {!isGroup && hasId(conv.peerUid) ? (
            <button
              type="button"
              onClick={() => onSelectUser(conv.peerUid!)}
              className="no-drag text-[16px] font-semibold text-[#1F2329] hover:text-[#2683F5] whitespace-nowrap shrink-0 transition-colors cursor-pointer text-left"
              title="查看同事名片"
            >
              {conv.title}
            </button>
          ) : (
            <h2 className="text-[16px] font-semibold text-[#1F2329] truncate">{conv.title}</h2>
          )}

          {!isGroup && peerPrimaryContact && (
            <button
              type="button"
              onClick={() => void handleCopyPeerContact(peerPrimaryContact)}
              title={copiedContact ? "已复制到剪贴板" : peerContactTooltip}
              className={`no-drag inline-flex items-center gap-1 text-[12px] tabular-nums transition-colors cursor-pointer shrink-0 select-text ${
                copiedContact ? "text-emerald-600" : "text-[#8f959e] hover:text-[#2683f5]"
              }`}
            >
              <span>{peerPrimaryContact}</span>
              {copiedContact && (
                <span className="inline-flex items-center gap-0.5 text-[11px] text-emerald-600">
                  <Check className="w-3 h-3 shrink-0" />
                  <span>已复制</span>
                </span>
              )}
            </button>
          )}

          {!isGroup && conv.peerWorkStatus && (
            <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-emerald-50 border border-emerald-200/70 text-emerald-700 text-[11px] whitespace-nowrap shrink-0">
              <Sparkles className="w-2.5 h-2.5 shrink-0" />
              <span>{conv.peerWorkStatus}</span>
            </span>
          )}

          {!isGroup && (conv.peerJob || conv.peerDeptShort) && (
            <span className="text-[11.5px] text-[#8f959e] whitespace-nowrap shrink-0">
              {[conv.peerDeptShort, conv.peerJob].filter(Boolean).join(" · ")}
            </span>
          )}

          {conv.isExited && (
            <span className="px-1.5 py-0.5 rounded bg-[#f2f3f5] text-[#8f959e] text-[10.5px] shrink-0">已退出</span>
          )}
          {conv.category === "wedoc" && (
            <span className="px-1.5 py-0.5 rounded bg-[#eef5ff] text-[#2683f5] text-[10.5px] shrink-0">文档</span>
          )}

          {hasAnyFilter && (
            <span className="px-2 py-0.5 rounded-full bg-[#ebf3fe] text-[#1a6fd8] text-[11px] font-medium shrink-0 tabular-nums">
              命中 {totalFiltered.toLocaleString()} / {conv.messageCount.toLocaleString()} 条
            </span>
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0 no-drag">
          <div className="relative flex items-center">
            <Search className="w-3.5 h-3.5 text-[#9aa1ac] absolute left-2.5 pointer-events-none" />
            <input
              type="text"
              value={queryInput}
              onChange={(e) => setQueryInput(e.target.value)}
              placeholder="搜本会话"
              className="w-[144px] focus:w-[196px] transition-all h-[30px] pl-7 pr-6 rounded-[6px] bg-[#f2f3f5] text-[12px] text-[#1f2329] placeholder:text-[#9aa1ac] outline-none focus:ring-1 focus:ring-[#2683f5]/50"
            />
            {queryInput && (
              <button
                type="button"
                onClick={() => setQueryInput("")}
                className="absolute right-1.5 text-[#9aa1ac] hover:text-[#646a73] cursor-pointer"
              >
                <X className="w-3 h-3" />
              </button>
            )}
          </div>

          <div ref={chatFilterPopoverRef} className="relative shrink-0">
            <button
              type="button"
              onClick={() => setAdvancedFiltersOpen((v) => !v)}
              title="按类型、日期与发送人筛选本会话"
              aria-label="筛选本会话消息"
              className={`relative h-[30px] w-[30px] rounded-[6px] flex items-center justify-center transition cursor-pointer ${
                advancedFiltersOpen || hasChatPopoverFilter
                  ? "bg-[#eef5ff] text-[#2683f5]"
                  : "text-[#646a73] hover:bg-[#f2f4f7] hover:text-[#1f2329]"
              }`}
            >
              <SlidersHorizontal className="w-3.5 h-3.5" />
              {hasChatPopoverFilter && (
                <span className="absolute top-1 right-1 w-1.5 h-1.5 rounded-full bg-[#2683f5]" />
              )}
            </button>

            {advancedFiltersOpen && (
              <div className="absolute right-0 top-full mt-1.5 z-40 w-[292px] rounded-[12px] bg-white border border-[#e3e6ec] shadow-[0_14px_36px_rgba(15,23,42,0.14)] p-3 text-left select-none space-y-3">
                <div className="flex items-center justify-between">
                  <span className="text-[12px] font-semibold text-[#1f2329]">筛选本会话</span>
                  {hasChatPopoverFilter && (
                    <button
                      type="button"
                      onClick={() => {
                        setKindFilter("");
                        setSenderFilter("");
                        setDateFilter(EMPTY_DATE_YMD);
                      }}
                      className="text-[11px] text-[#2683f5] hover:underline cursor-pointer"
                    >
                      重置
                    </button>
                  )}
                </div>

                {/* Message Kind Pills */}
                <div>
                  <div className="text-[11px] text-[#8f959e] mb-1.5">消息类型</div>
                  <div className="flex flex-wrap gap-1.5">
                    {KIND_FILTERS.map((f) => {
                      const active = kindFilter === f.id;
                      return (
                        <button
                          key={f.label}
                          type="button"
                          onClick={() => setKindFilter(f.id)}
                          className={`h-[24px] px-2.5 rounded-[6px] text-[11.5px] whitespace-nowrap transition cursor-pointer ${
                            active
                              ? "bg-[#2683f5] text-white font-medium"
                              : "bg-[#f3f5f8] text-[#4e5969] hover:bg-[#e8edf4] hover:text-[#1f2329]"
                          }`}
                        >
                          {f.label}
                        </button>
                      );
                    })}
                  </div>
                </div>

                {/* Date + Sender Filters */}
                <div className="pt-2.5 border-t border-[#f0f2f5]">
                  <div className="text-[11px] text-[#8f959e] mb-1.5">时间与发送人</div>
                  <div className="flex items-center gap-1.5 flex-wrap">
                    <DateYmdPicker
                      years={filterMeta.years}
                      value={dateFilter}
                      onChange={setDateFilter}
                      align="left"
                      compact
                    />
                    {filterMeta.senders.length > 0 && (
                      <SenderPicker
                        senders={filterMeta.senders}
                        value={senderFilter}
                        onChange={setSenderFilter}
                        align="right"
                        compact
                      />
                    )}
                  </div>
                </div>

                {hasAnyFilter && (
                  <div className="pt-2 border-t border-[#f0f2f5] flex items-center justify-between text-[11px] text-[#8f959e] tabular-nums">
                    <span>共匹配 {totalFiltered.toLocaleString()} / {conv.messageCount.toLocaleString()} 条</span>
                    <button
                      type="button"
                      onClick={resetFilters}
                      className="text-[#2683f5] hover:underline cursor-pointer"
                    >
                      清空全部
                    </button>
                  </div>
                )}
              </div>
            )}
          </div>

          <button
            type="button"
            onClick={onToggleInspector}
            title={inspectorOpen ? "收起会话详情" : "查看会话详情"}
            aria-label="会话详情"
            className={`h-[30px] w-[30px] rounded-[6px] flex items-center justify-center transition cursor-pointer ${
              inspectorOpen
                ? "bg-[#eef5ff] text-[#2683f5]"
                : "text-[#646a73] hover:bg-[#f2f4f7] hover:text-[#1f2329]"
            }`}
          >
            <MoreHorizontal className="w-4 h-4" />
          </button>
        </div>
      </header>

      <div className="flex-1 min-h-0 flex overflow-hidden">
        <div className="flex-1 min-w-0 h-full flex flex-col overflow-hidden">
      {/* Lightweight Active Filter Chips (only rendered while filters are active) */}
      {hasChatPopoverFilter && (
        <div className="shrink-0 px-5 py-1.5 border-b border-[#f0f1f4] bg-[#fafbfd] flex items-center justify-between gap-2 no-drag">
          <div className="flex items-center gap-1.5 flex-wrap min-w-0">
            {activeKindLabel && (
              <span className="inline-flex items-center gap-1 h-[22px] pl-2.5 pr-1 rounded-full bg-[#ebf3fe] text-[#1a6fd8] text-[11px] font-medium">
                <span>{activeKindLabel}</span>
                <button
                  type="button"
                  onClick={() => setKindFilter("")}
                  aria-label="清除消息类型筛选"
                  className="p-0.5 rounded-full hover:bg-[#d5e6fd] cursor-pointer"
                >
                  <X className="w-2.5 h-2.5" />
                </button>
              </span>
            )}
            {hasDateYmd(dateFilter) && (
              <span className="inline-flex items-center gap-1 h-[22px] pl-2.5 pr-1 rounded-full bg-[#ebf3fe] text-[#1a6fd8] text-[11px] font-medium tabular-nums">
                <span>{formatDateYmdLabel(dateFilter)}</span>
                <button
                  type="button"
                  onClick={() => setDateFilter(EMPTY_DATE_YMD)}
                  aria-label="清除日期筛选"
                  className="p-0.5 rounded-full hover:bg-[#d5e6fd] cursor-pointer"
                >
                  <X className="w-2.5 h-2.5" />
                </button>
              </span>
            )}
            {senderFilter && (
              <span className="inline-flex items-center gap-1 h-[22px] pl-2.5 pr-1 rounded-full bg-[#ebf3fe] text-[#1a6fd8] text-[11px] font-medium max-w-[160px]">
                <span className="truncate">{senderFilter}</span>
                <button
                  type="button"
                  onClick={() => setSenderFilter("")}
                  aria-label="清除发送人筛选"
                  className="p-0.5 rounded-full hover:bg-[#d5e6fd] cursor-pointer shrink-0"
                >
                  <X className="w-2.5 h-2.5" />
                </button>
              </span>
            )}
          </div>
          <div className="flex items-center gap-2.5 shrink-0 text-[11px]">
            <span className="text-[#8f959e] tabular-nums">命中 {totalFiltered.toLocaleString()} 条</span>
            <button
              type="button"
              onClick={resetFilters}
              className="text-[#2683f5] hover:underline cursor-pointer"
            >
              重置
            </button>
          </div>
        </div>
      )}

      {/* Dismissible Group Announcement Banner */}
      {showAnnBanner && bannerAnnouncement && (
        <div className="shrink-0 px-5 py-2 bg-[#fffaf2] border-b border-[#f5e3c6] flex items-start justify-between gap-3 select-none">
          <button
            type="button"
            onClick={() => setAnnBannerExpanded((v) => !v)}
            className="min-w-0 flex-1 flex items-start gap-2 text-left cursor-pointer"
          >
            <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-[#f59e0b]/15 text-[#c26311] text-[10.5px] font-semibold shrink-0 mt-0.5">
              <Megaphone className="w-3 h-3" />
              群公告
            </span>
            <div className="min-w-0 flex-1">
              <div
                className={`text-[12px] text-[#4a3b2c] leading-relaxed ${
                  annBannerExpanded ? "whitespace-pre-wrap break-words select-text" : "truncate"
                }`}
              >
                {bannerAnnouncement.text}
              </div>
              {annBannerExpanded && (bannerAnnouncement.publisherName || bannerAnnouncement.timeText) && (
                <div className="mt-1 text-[11px] text-[#9c7a56] tabular-nums">
                  {[bannerAnnouncement.publisherName, bannerAnnouncement.timeText].filter(Boolean).join(" · ")}
                </div>
              )}
            </div>
          </button>
          <button
            type="button"
            onClick={() =>
              setDismissedAnnConvs((prev) => {
                const next = new Set(prev);
                next.add(convLid);
                return next;
              })
            }
            title="暂时收起公告条"
            className="p-0.5 rounded text-[#b0895c] hover:text-[#7c562c] hover:bg-[#f7e7cf] shrink-0 cursor-pointer"
          >
            <X className="w-3.5 h-3.5" />
          </button>
        </div>
      )}

      {/* Native Zero-Delay Bidirectional Message Stream (paints on Frame 1 with zero visibility:hidden) */}
      <div className="flex-1 min-h-0 bg-white relative">
        {activeMessages === null ? (
          <div className="h-full w-full bg-white" />
        ) : activeMessages.length === 0 ? (
          <div className="h-full flex flex-col items-center justify-center gap-2 text-[#9aa1ac]">
            {kindFilter === "图片" ? (
              <ImageIcon className="w-7 h-7 opacity-40" />
            ) : kindFilter === "文件" ? (
              <FileText className="w-7 h-7 opacity-40" />
            ) : kindFilter === "视频" ? (
              <Film className="w-7 h-7 opacity-40" />
            ) : kindFilter === "语音" ? (
              <Mic className="w-7 h-7 opacity-40" />
            ) : kindFilter === "链接" ? (
              <Link2 className="w-7 h-7 opacity-40" />
            ) : (
              <MessageSquare className="w-7 h-7 opacity-40" />
            )}
            <span className="text-xs">
              {hasAnyFilter ? "当前筛选条件下没有匹配的消息" : "该会话暂无可显示的消息记录"}
            </span>
            {hasAnyFilter && (
              <button
                type="button"
                onClick={resetFilters}
                className="mt-1 px-3 py-1 rounded-md bg-[#eef5ff] text-[#2683f5] text-[11.5px] hover:bg-[#dceafb] transition cursor-pointer"
              >
                清除筛选条件
              </button>
            )}
          </div>
        ) : (
          <div
            ref={scrollerElRef}
            onScroll={handleStreamScroll}
            onLoadCapture={() => {
              const el = scrollerElRef.current;
              if (el && atBottomRef.current && !hasAfterRef.current) {
                el.scrollTop = el.scrollHeight;
              }
            }}
            style={{ overflowAnchor: "none" }}
            className="h-full overflow-y-auto thin-scroll"
          >
            <div className="w-full px-5 pt-3 pb-1 text-center text-[11.5px] text-[#9aa1ac] select-none">
              {loadingOlder ? (
                <span className="inline-flex items-center gap-1.5">
                  <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683f5]" />
                  <span>正在加载更早消息…</span>
                </span>
              ) : !activeHasBefore ? (
                <span>已到最早一条消息</span>
              ) : (
                <span className="h-3 block" />
              )}
            </div>

            {activeMessages.map((msg, localIdx) => {
              const prev = localIdx > 0 ? activeMessages[localIdx - 1] : null;
              const needDivider =
                !prev ||
                Math.abs(msg.sendTime - prev.sendTime) > 300 ||
                !sameBeijingDay(msg.sendTime, prev.sendTime);
              const isHighlighted = highlightLid === msg.lid;
              const hoverTime = formatHoverTime(msg.sendTime, latestTs);

              const isCallRecord = msg.contentType === 1018 || msg.kind === "通话记录";
              const isSystemRow =
                msg.isRevoked ||
                (!msg.isAnnouncement &&
                  !isCallRecord &&
                  (Boolean(msg.systemText) ||
                    msg.kind === "系统消息" ||
                    msg.contentType >= 1000));

              const hasReceipts = (msg.readCount || 0) > 0 || (msg.unreadCount || 0) > 0;

              return (
                <div
                  key={msg.lid}
                  className={`w-full px-5 py-0.5 transition-colors duration-500 ${
                    isHighlighted ? "bg-amber-50/75" : ""
                  }`}
                  data-msg-lid={msg.lid}
                >
                  {needDivider && (
                    <div className="text-center mt-4 mb-1.5 select-none">
                      <span className="text-[11.5px] text-[#9aa1ac] tabular-nums">
                        {formatDividerTime(msg.sendTime, prev?.sendTime || 0, latestTs)}
                      </span>
                    </div>
                  )}

                  {isSystemRow ? (
                    renderSystemNotice(msg, onSelectUser)
                  ) : msg.isSelf ? (
                    <div className="flex justify-end px-1 my-1">
                      <div className="group/msg max-w-[min(74%,720px)] flex flex-col items-end">
                        <div className="h-[16px] mb-0.5 mr-0.5 flex items-center gap-2 text-[11px] text-[#8f959e] select-none">
                          {msg.isScheduled && (
                            <span className="inline-flex items-center gap-0.5 text-[#2683f5]">
                              <Clock className="w-3 h-3" />
                              定时
                            </span>
                          )}
                          {hoverTime && (
                            <span
                              className="tabular-nums whitespace-nowrap opacity-0 group-hover/msg:opacity-100 transition-opacity duration-150"
                              title={msg.timeText}
                            >
                              {hoverTime}
                            </span>
                          )}
                        </div>
                        <div className="flex items-end justify-end gap-1.5 max-w-full">
                          {hasReceipts && (
                            <ReadReceiptPill
                              msgLid={msg.lid}
                              readCount={msg.readCount || 0}
                              unreadCount={msg.unreadCount || 0}
                              isGroup={isGroup}
                              onSelectUser={onSelectUser}
                            />
                          )}
                          <div
                            className={`max-w-full flex flex-col items-end rounded-[7px] transition-shadow duration-300 ${
                              isHighlighted ? "ring-2 ring-amber-400/80 ring-offset-2" : ""
                            }`}
                          >
                            {renderMessageBody(msg)}
                          </div>
                        </div>
                      </div>
                    </div>
                  ) : (
                    <div className="flex justify-start px-1 my-1">
                      <div className="group/msg max-w-[min(74%,720px)] flex items-start gap-2.5 min-w-0">
                        {!isDM && !isGroup && (
                          <div className="pt-0.5 shrink-0">
                            <Avatar
                              name={msg.senderName || conv.title}
                              avatarUrl={msg.senderAvatarUrl || conv.avatarUrl}
                              isApp={conv.category === "app" || conv.category === "system"}
                              isFileHelper={conv.category === "filehelper"}
                              isWeDoc={conv.category === "wedoc"}
                              size={32}
                              onClick={hasId(msg.senderUid) ? () => onSelectUser(msg.senderUid) : undefined}
                            />
                          </div>
                        )}
                        <div className="flex flex-col items-start min-w-0 max-w-full">
                          <div className="h-[18px] mb-0.5 ml-0.5 flex items-center gap-1.5 max-w-full select-none">
                            {isGroup && msg.senderName && (
                              <button
                                type="button"
                                onClick={() => hasId(msg.senderUid) && onSelectUser(msg.senderUid)}
                                className={`text-[12px] text-[#8F959E] truncate ${
                                  hasId(msg.senderUid) ? "hover:text-[#2683F5] cursor-pointer" : "cursor-default"
                                }`}
                              >
                                {msg.senderName}
                              </button>
                            )}
                            {msg.hasMentionMe && (
                              <span className="px-1 py-0.25 rounded bg-amber-100/90 text-amber-700 text-[10px] font-medium shrink-0">
                                @我
                              </span>
                            )}
                            {hoverTime && (
                              <span
                                className="text-[11px] text-[#9aa1ac] tabular-nums whitespace-nowrap opacity-0 group-hover/msg:opacity-100 transition-opacity duration-150"
                                title={msg.timeText}
                              >
                                {hoverTime}
                              </span>
                            )}
                          </div>
                          <div
                            className={`max-w-full rounded-[7px] transition-shadow duration-300 ${
                              isHighlighted ? "ring-2 ring-amber-400/80 ring-offset-2" : ""
                            }`}
                          >
                            {renderMessageBody(msg)}
                          </div>
                        </div>
                      </div>
                    </div>
                  )}
                </div>
              );
            })}

            <div className="w-full px-5 pt-1 pb-5 text-center text-[11.5px] text-[#9aa1ac] select-none">
              {loadingNewer && (
                <span className="inline-flex items-center gap-1.5">
                  <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683f5]" />
                  <span>正在加载后续消息…</span>
                </span>
              )}
            </div>
          </div>
        )}

        {/* Floating Jump-to-Latest Pill */}
        {!isSwitchPending &&
          activeMessages &&
          activeMessages.length > 0 &&
          (!activeAtBottom || activeHasAfter) && (
            <button
              type="button"
              onClick={scrollToLatest}
              className="absolute left-1/2 -translate-x-1/2 bottom-4 z-20 px-3.5 py-1.5 rounded-full bg-white/95 hover:bg-white border border-[#dfe4ec] shadow-[0_6px_18px_rgba(15,23,42,0.1)] text-[12px] text-[#2683f5] font-medium inline-flex items-center gap-1 transition cursor-pointer"
            >
              <ArrowDown className="w-3.5 h-3.5" />
              <span>回到最新</span>
            </button>
          )}
      </div>

      {/* Native-style Interactive Read-Only Chat Composer */}
      <ReadOnlyComposer
        convLid={conv.lid}
        inspectorOpen={inspectorOpen}
        onToggleInspector={onToggleInspector}
        scrollContainerRef={scrollerElRef}
      />
        </div>

        {showMembersRail && isGroup && (
          <GroupMembersRail
            convLid={conv.lid}
            memberCount={conv.memberCount}
            refreshNonce={refreshNonce}
            onSelectUser={onSelectUser}
            onOpenInspector={onToggleInspector}
          />
        )}
      </div>
    </section>
  );
});
