import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import {
  Archive,
  Briefcase,
  CheckCircle2,
  ChevronDown,
  FileText,
  Folder,
  Image as ImageIcon,
  Loader2,
  Phone,
  Scissors,
  Smile,
  Sparkles,
  X,
} from "lucide-react";

import { ArchiveService, type MentionItem, type MessageItem, type ReadReceiptDetail } from "../../mygo";
import { hasId } from "../../lib/format";
import { sanitizeHtml } from "../../lib/sanitize";
import { Avatar } from "../Avatar";
import { renderRichMessageText } from "../message/richText";

const MEMBER_NOTICE_RE = /^相关成员[\s\u3000:：]+([\s\S]+)$/;
const COMPOSER_MIN_HEIGHT = 128;
const COMPOSER_MAX_HEIGHT = 360;
const COMPOSER_DEFAULT_HEIGHT = 168;

export function renderTextWithEmojisAndMentions(
  text: string,
  query: string,
  mentions: MentionItem[] | undefined,
  isSelf: boolean,
  onSelectUser: (uid: string) => void,
): ReactNode {
  return renderRichMessageText(text, { query, mentions, isSelf, onSelectUser });
}

export function AiMarkdownBlock({ markdown }: { markdown: string }) {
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

export function formatCallDuration(sec?: number): string {
  if (!sec || sec <= 0) return "";
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  if (h > 0) return `${h}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
  return `${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}

export function ReadReceiptPill({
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
      void ArchiveService.getReadReceipts(msgLid)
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

export function renderSystemNotice(msg: MessageItem, onSelectUser?: (uid: string) => void): ReactNode {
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

export function ReadOnlyComposer({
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
