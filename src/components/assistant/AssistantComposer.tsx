import * as React from "react";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  ArrowUp,
  AtSign,
  ChevronDown,
  FileText,
  FolderOpen,
  Loader2,
  MessageSquare,
  Search,
  Square,
  User,
  X,
} from "lucide-react";

import {
  ArchiveService,
  type CompactionState,
  type ContextBinding,
  type ContextUsage,
  type GenerationMetrics,
} from "../../mygo";
import { ContextUsageIndicator } from "./ContextUsageIndicator";
import "./agent.css";

type MentionTab = "conv" | "person" | "doc";

interface MentionOption {
  binding: ContextBinding;
  sublabel?: string;
}

export interface AssistantComposerProps {
  bindings: ContextBinding[];
  onChangeBindings: (next: ContextBinding[]) => void;
  isStreaming: boolean;
  compact?: boolean;
  placeholder?: string;
  contextUsage?: ContextUsage | null;
  generationMetrics?: GenerationMetrics | null;
  compaction?: CompactionState | null;
  isCompacting?: boolean;
  modelLabel?: string;
  modelReady?: boolean;
  onOpenModelSettings?: () => void;
  onSend: (text: string) => void;
  onAbort: () => void;
}

export function bindingIcon(kind: string) {
  switch (kind) {
    case "conv":
      return <MessageSquare className="size-3 shrink-0" />;
    case "person":
      return <User className="size-3 shrink-0" />;
    case "doc":
      return <FileText className="size-3 shrink-0" />;
    default:
      return <FolderOpen className="size-3 shrink-0" />;
  }
}

/**
 * Modeled after MetaAgent's `TaskComposer` + `FreeFormInput` + `InputContainer`:
 * borderless floating rounded surface with multi-layer hairline elevation,
 * auto-growing textarea, subtle tinted context chips, right-aligned context/tok/s
 * & model trigger controls, and circular ink-navy send / soft-surface stop buttons.
 */
export function AssistantComposer({
  bindings,
  onChangeBindings,
  isStreaming,
  compact = false,
  placeholder = "输入问题，或键入 @ 精准指定群聊、同事、文档…",
  contextUsage,
  generationMetrics,
  compaction,
  isCompacting = false,
  modelLabel,
  modelReady = true,
  onOpenModelSettings,
  onSend,
  onAbort,
}: AssistantComposerProps) {
  const [text, setText] = useState("");
  const [mentionOpen, setMentionOpen] = useState(false);
  const [mentionTab, setMentionTab] = useState<MentionTab>("conv");
  const [mentionQuery, setMentionQuery] = useState("");
  const [mentionItems, setMentionItems] = useState<MentionOption[]>([]);
  const [mentionActiveIdx, setMentionActiveIdx] = useState(0);
  const [loadingMentions, setLoadingMentions] = useState(false);

  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const popoverRef = useRef<HTMLDivElement>(null);

  // Auto-grow textarea height smoothly like MetaAgent's TaskComposer.
  useLayoutEffect(() => {
    const el = textareaRef.current;
    if (!el) return;
    const minH = compact ? 40 : 66;
    const maxH = compact ? 156 : 220;
    el.style.height = "auto";
    const nextH = Math.min(maxH, Math.max(minH, el.scrollHeight));
    el.style.height = `${nextH}px`;
    el.style.overflowY = el.scrollHeight > maxH ? "auto" : "hidden";
  }, [text, compact]);

  useEffect(() => {
    if (!mentionOpen) return;
    const onDown = (e: MouseEvent) => {
      if (popoverRef.current && !popoverRef.current.contains(e.target as Node)) {
        setMentionOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setMentionOpen(false);
        textareaRef.current?.focus();
      }
    };
    window.addEventListener("mousedown", onDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("mousedown", onDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [mentionOpen]);

  useEffect(() => {
    if (!mentionOpen) return;
    let cancelled = false;
    setLoadingMentions(true);
    setMentionActiveIdx(0);
    const timer = window.setTimeout(async () => {
      try {
        const q = mentionQuery.trim();
        if (mentionTab === "conv") {
          const page = await ArchiveService.listConversations({
            tab: "all",
            query: q,
            offset: 0,
            limit: 18,
          });
          if (cancelled) return;
          setMentionItems(
            (page.items ?? []).map((c) => ({
              binding: {
                kind: "conv",
                id: c.lid,
                convLid: c.lid,
                label: c.title,
                meta: c.category === "group" ? `${c.memberCount || ""}人群聊` : "单聊",
              },
              sublabel: c.category === "group" ? "群聊" : "单聊",
            })),
          );
        } else if (mentionTab === "person") {
          if (q) {
            const res = await ArchiveService.searchContacts(q, 18);
            if (cancelled) return;
            setMentionItems(
              (res.users ?? []).map((u) => ({
                binding: {
                  kind: "person",
                  id: u.uid,
                  label: u.name,
                  meta: u.deptShort || u.job || "",
                },
                sublabel: u.deptShort || u.job || "同事",
              })),
            );
          } else {
            const hot = await ArchiveService.getHotContacts(18);
            if (cancelled) return;
            setMentionItems(
              (hot ?? []).map((u) => ({
                binding: {
                  kind: "person",
                  id: u.uid,
                  label: u.name,
                  meta: u.deptShort || u.job || "",
                },
                sublabel: u.deptShort || u.job || "常联系同事",
              })),
            );
          }
        } else {
          const docs = await ArchiveService.listCachedDocuments(q, 24).catch(() => []);
          if (cancelled) return;
          const opts: MentionOption[] = (docs ?? []).map((it) => ({
            binding: {
              kind: "doc",
              id: it.msgLid,
              convLid: it.convLid,
              msgLid: it.msgLid,
              label: it.fileName,
              meta: it.convTitle,
            },
            sublabel: it.convTitle || it.senderName || "已缓存文档",
          }));
          setMentionItems(opts);
        }
      } catch {
        if (!cancelled) setMentionItems([]);
      } finally {
        if (!cancelled) setLoadingMentions(false);
      }
    }, 120);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [mentionOpen, mentionTab, mentionQuery]);

  const addBinding = (b: ContextBinding) => {
    const exists = bindings.some((x) => x.kind === b.kind && x.id === b.id);
    if (!exists) {
      onChangeBindings([...bindings, b]);
    }
    setMentionOpen(false);
    setMentionQuery("");
    setText((prev) => (prev.endsWith("@") ? prev.slice(0, -1) : prev));
    textareaRef.current?.focus();
  };

  const removeBinding = (kind: string, id: string) => {
    onChangeBindings(bindings.filter((x) => !(x.kind === kind && x.id === id)));
  };

  const hasContent = text.trim().length > 0;

  const submit = () => {
    const trimmed = text.trim();
    if (!trimmed || isStreaming) return;
    setText("");
    setMentionOpen(false);
    onSend(trimmed);
  };

  return (
    <div className="relative" ref={popoverRef} data-chat-composer="true">
      {/* MetaAgent-style Floating @ Reference Popover */}
      {mentionOpen && (
        <div className="ma-composer-popover absolute bottom-full left-0 mb-2 w-[320px] max-w-[calc(100vw-32px)] rounded-2xl overflow-hidden z-30">
          <div className="flex items-center gap-1 border-b border-[#16283D]/[0.06] px-2 pt-2 pb-1.5">
            {(
              [
                { id: "conv", label: "群聊/会话" },
                { id: "person", label: "同事" },
                { id: "doc", label: "文档" },
              ] as const
            ).map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => setMentionTab(t.id)}
                className={`rounded-lg px-2.5 py-1 text-[11.5px] font-medium cursor-pointer transition-colors ${
                  mentionTab === t.id
                    ? "bg-[#16283D]/[0.07] text-[#16283D]"
                    : "text-[#16283D]/55 hover:bg-[#16283D]/[0.04] hover:text-[#16283D]"
                }`}
              >
                {t.label}
              </button>
            ))}
          </div>
          <div className="border-b border-[#16283D]/[0.06] px-2.5 py-1.5">
            <div className="flex items-center gap-1.5 rounded-lg bg-[#16283D]/[0.03] px-2 py-1 text-[12px]">
              <Search className="size-3.5 text-[#16283D]/40 shrink-0" />
              <input
                type="text"
                autoFocus
                value={mentionQuery}
                onChange={(e) => setMentionQuery(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "ArrowDown" && mentionItems.length > 0) {
                    e.preventDefault();
                    setMentionActiveIdx((i) => (i + 1) % mentionItems.length);
                  } else if (e.key === "ArrowUp" && mentionItems.length > 0) {
                    e.preventDefault();
                    setMentionActiveIdx((i) => (i - 1 + mentionItems.length) % mentionItems.length);
                  } else if (
                    e.key === "Enter" &&
                    !e.nativeEvent.isComposing &&
                    mentionItems[mentionActiveIdx]
                  ) {
                    e.preventDefault();
                    addBinding(mentionItems[mentionActiveIdx]!.binding);
                  }
                }}
                placeholder={
                  mentionTab === "conv"
                    ? "筛选群聊或联系人会话…"
                    : mentionTab === "person"
                      ? "搜索同事姓名…"
                      : "搜索本机已缓存文档名或所在群聊…"
                }
                className="w-full bg-transparent text-[#16283D] outline-none placeholder:text-[#16283D]/40"
              />
            </div>
          </div>
          <div className="max-h-[216px] overflow-y-auto p-1.5 thin-scroll">
            {loadingMentions ? (
              <div className="flex items-center justify-center gap-1.5 py-6 text-[11.5px] text-[#16283D]/45">
                <Loader2 className="size-3.5 animate-spin" />
                <span>正在检索…</span>
              </div>
            ) : mentionItems.length === 0 ? (
              <div className="py-6 text-center text-[11.5px] text-[#16283D]/45">
                {mentionTab === "doc"
                  ? "未找到本机已缓存的可读文档（需先在企业微信中下载或打开）"
                  : "未找到匹配项"}
              </div>
            ) : (
              mentionItems.map((opt, idx) => (
                <button
                  key={`${opt.binding.kind}:${opt.binding.id}`}
                  type="button"
                  onMouseEnter={() => setMentionActiveIdx(idx)}
                  onClick={() => addBinding(opt.binding)}
                  className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left cursor-pointer transition-colors ${
                    idx === mentionActiveIdx
                      ? "bg-[#16283D]/[0.06]"
                      : "hover:bg-[#16283D]/[0.04]"
                  }`}
                >
                  <span className="text-[#16283D]/55">{bindingIcon(opt.binding.kind)}</span>
                  <span className="min-w-0 flex-1 truncate text-[12px] font-medium text-[#16283D]">
                    {opt.binding.label}
                  </span>
                  {opt.sublabel && (
                    <span className="shrink-0 max-w-[100px] truncate text-[10.5px] text-[#16283D]/45">
                      {opt.sublabel}
                    </span>
                  )}
                </button>
              ))
            )}
          </div>
        </div>
      )}

      {/* MetaAgent Floating Input Card */}
      <div
        className={`relative flex flex-col ${
          compact ? "ma-composer-card-compact" : "ma-composer-card"
        }`}
      >
        {/* Subtle MetaAgent-style context reference chips */}
        {bindings.length > 0 && (
          <div
            data-composer-context="true"
            className={`flex flex-wrap items-center gap-1.5 ${
              compact ? "px-3 pt-2.5 pb-0" : "px-3.5 pt-3 pb-0"
            }`}
          >
            {bindings.map((b) => (
              <span
                key={`${b.kind}:${b.id}`}
                title={b.meta ? `${b.label} · ${b.meta}` : b.label}
                className={`inline-flex max-w-[200px] items-center gap-1.5 overflow-hidden rounded-md bg-[#16283D]/[0.045] text-[#16283D]/80 select-none ${
                  compact ? "pl-1.5 pr-1 py-0.5 text-[11px]" : "pl-2 pr-1 py-1 text-[11.5px]"
                }`}
              >
                <span className="text-[#2683F5]">{bindingIcon(b.kind)}</span>
                <span className="min-w-0 truncate">{b.label}</span>
                <button
                  type="button"
                  aria-label={`移除 ${b.label}`}
                  onClick={() => removeBinding(b.kind, b.id)}
                  className="shrink-0 rounded p-0.5 text-[#16283D]/40 transition-colors hover:bg-[#16283D]/[0.08] hover:text-[#16283D] cursor-pointer"
                >
                  <X className="size-3" />
                </button>
              </span>
            ))}
          </div>
        )}

        {/* Auto-growing Editor */}
        <textarea
          ref={textareaRef}
          rows={1}
          value={text}
          onChange={(e) => {
            const val = e.target.value;
            setText(val);
            if (val.endsWith("@") && (val.length === 1 || /\s/.test(val[val.length - 2] ?? ""))) {
              setMentionOpen(true);
            }
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault();
              submit();
            }
          }}
          placeholder={placeholder}
          className={`w-full resize-none bg-transparent outline-none text-[#16283D] placeholder:text-[#16283D]/40 thin-scroll ${
            compact
              ? "px-3.5 pt-2.5 pb-1 text-[12.5px] leading-[1.52]"
              : "px-4 pt-3.5 pb-1.5 text-[13.5px] leading-[1.58]"
          }`}
        />

        {/* MetaAgent Action Toolbar Row */}
        <div
          data-composer-actions="true"
          className={`flex min-w-0 items-center gap-0.5 ${
            compact ? "px-2.5 pt-0.5 pb-2" : "px-2.5 pt-1 pb-2"
          }`}
        >
          {/* Left Controls: @ Context Binding */}
          <button
            type="button"
            onClick={() => setMentionOpen((v) => !v)}
            title="指定群聊、同事或文档范围（可键入 @ 触发）"
            className={`inline-flex shrink-0 items-center gap-1 rounded-lg font-normal cursor-pointer transition-colors ${
              compact ? "h-7 px-1.5 text-[11px]" : "h-7 px-2 text-[12px]"
            } ${
              mentionOpen
                ? "bg-[#16283D]/[0.08] text-[#16283D]"
                : "text-[#16283D]/60 hover:bg-[#16283D]/[0.05] hover:text-[#16283D]"
            }`}
          >
            <AtSign className="size-3.5" />
            <span>范围</span>
          </button>

          {/* Flexible Spacer */}
          <div className="min-w-0 flex-1" />

          {/* Right Cluster: Context Usage + tok/s, Model Trigger, Circular Send / Stop */}
          <div className="flex min-w-0 shrink items-center gap-0.5">
            <ContextUsageIndicator
              contextUsage={contextUsage}
              generationMetrics={generationMetrics}
              compaction={compaction}
              isCompacting={isCompacting}
              compact={compact}
            />

            {!compact && modelLabel && onOpenModelSettings && (
              <button
                type="button"
                data-model-picker-trigger="true"
                onClick={onOpenModelSettings}
                title={`对话模型：${modelLabel}（点击配置）`}
                className="inline-flex h-7 max-w-[172px] min-w-0 shrink items-center gap-1 rounded-lg px-2 text-[11.5px] font-normal text-[#16283D]/70 hover:bg-[#16283D]/[0.05] hover:text-[#16283D] cursor-pointer transition-colors"
              >
                <span
                  className={`size-1.5 shrink-0 rounded-full ${
                    modelReady ? "bg-[#10B981]" : "bg-[#F59E0B]"
                  }`}
                />
                <span className="min-w-0 truncate">{modelLabel}</span>
                <ChevronDown className="size-3 shrink-0 opacity-50" />
              </button>
            )}

            {isStreaming ? (
              <button
                type="button"
                onClick={onAbort}
                title="停止生成"
                aria-label="停止生成"
                className="ml-1.5 inline-flex size-7 shrink-0 items-center justify-center rounded-full bg-[#16283D]/[0.08] text-[#16283D] hover:bg-[#16283D]/[0.15] active:scale-[0.96] cursor-pointer transition-all"
              >
                <Square className="size-2.5 fill-current" />
              </button>
            ) : (
              <button
                type="button"
                disabled={!hasContent}
                onClick={submit}
                title="发送（Enter 发送 · Shift+Enter 换行）"
                aria-label="发送消息"
                className="ml-1.5 inline-flex size-7 shrink-0 items-center justify-center rounded-full bg-[#16283D] text-white hover:bg-[#16283D]/88 active:scale-[0.96] disabled:pointer-events-none disabled:bg-[#16283D]/15 disabled:text-[#16283D]/35 cursor-pointer transition-all"
              >
                <ArrowUp className="size-4" />
              </button>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
