import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
} from "react";
import { Archive, BellOff, Loader2, Pin, Search, SlidersHorizontal, X } from "lucide-react";
import { Virtuoso } from "react-virtuoso";

import {
  ArchiveService,
  type ConvSummary,
  type ConvTabCounts,
  type FilterMeta,
  type SearchHit,
} from "../mygo";
import { warmTopConversations } from "../lib/chatWindowController";
import { useLatestSeq } from "../lib/latestSeq";
import { replaceWecomEmojisPlain } from "../lib/wecomEmoji";
import {
  DateYmdPicker,
  EMPTY_DATE_YMD,
  formatDateYmdLabel,
  hasDateYmd,
  SenderPicker,
  type DateYmdValue,
} from "./MessageFilterControls";
import { ConversationRow } from "./WorkspaceSidebarItems";

export type ConvTabKey = "all" | "dm" | "group" | "app" | "wedoc" | "pinned" | "muted" | "archived";

const CONV_PAGE_SIZE = 150;

const EMPTY_COUNTS: ConvTabCounts = {
  all: 0,
  dm: 0,
  group: 0,
  app: 0,
  weDoc: 0,
  pinned: 0,
  muted: 0,
  archived: 0,
};

const PRIMARY_CONV_TABS: { key: ConvTabKey; label: string; countKey: keyof ConvTabCounts }[] = [
  { key: "all", label: "全部", countKey: "all" },
  { key: "dm", label: "单聊", countKey: "dm" },
  { key: "group", label: "群聊", countKey: "group" },
  { key: "app", label: "应用", countKey: "app" },
  { key: "wedoc", label: "文档", countKey: "weDoc" },
];

const STATUS_CONV_TABS: { key: ConvTabKey; label: string; countKey: keyof ConvTabCounts }[] = [
  { key: "pinned", label: "置顶", countKey: "pinned" },
  { key: "muted", label: "免打扰", countKey: "muted" },
  { key: "archived", label: "已归档", countKey: "archived" },
];

const CONV_LIST_COMPONENTS = {
  Footer: () => <div className="h-2" />,
};

export interface MessagesSidebarHandle {
  focusSearch(): void;
  clearSearch(): void;
  getConversations(): ConvSummary[];
}

export interface MessagesSidebarProps {
  isReady: boolean;
  activeConv: ConvSummary | null;
  refreshNonce: number;
  globalFilterMeta: FilterMeta;
  onSelectConv: (conv: ConvSummary) => void;
  onSyncActiveConv: (conv: ConvSummary) => void;
  onJumpToMessage: (convLid: string, msgLid: string) => void;
}

/**
 * Self-contained conversation list, category/status filter popover, and global message search sidebar.
 * Isolates sidebar search/tab state from `App.tsx` so global IPC listeners never tear down on typing.
 */
export const MessagesSidebar = forwardRef<MessagesSidebarHandle, MessagesSidebarProps>(
  function MessagesSidebar(
    {
      isReady,
      activeConv,
      refreshNonce,
      globalFilterMeta,
      onSelectConv,
      onSyncActiveConv,
      onJumpToMessage,
    },
    ref,
  ) {
    const [convTab, setConvTab] = useState<ConvTabKey>("all");
    const [searchInput, setSearchInput] = useState("");
    const [searchQuery, setSearchQuery] = useState("");
    const [showGlobalFilters, setShowGlobalFilters] = useState(false);
    const [globalDate, setGlobalDate] = useState<DateYmdValue>(EMPTY_DATE_YMD);
    const [globalSender, setGlobalSender] = useState("");

    const [conversations, setConversations] = useState<ConvSummary[]>([]);
    const [convCounts, setConvCounts] = useState<ConvTabCounts>(EMPTY_COUNTS);
    const [convHasMore, setConvHasMore] = useState(false);
    const [loadingConvs, setLoadingConvs] = useState(false);
    const [searchHits, setSearchHits] = useState<SearchHit[]>([]);
    const [searchingHits, setSearchingHits] = useState(false);

    const searchInputRef = useRef<HTMLInputElement>(null);
    const leftFilterPopoverRef = useRef<HTMLDivElement>(null);
    const convsRef = useRef<ConvSummary[]>([]);
    convsRef.current = conversations;
    const activeConvRef = useRef<ConvSummary | null>(activeConv);
    activeConvRef.current = activeConv;
    const loadingMoreRef = useRef(false);
    const convSeq = useLatestSeq();
    const searchSeq = useLatestSeq();
    const lastRefreshNonceRef = useRef(refreshNonce);

    const isSearchActive = searchQuery !== "" || hasDateYmd(globalDate) || globalSender !== "";

    useImperativeHandle(
      ref,
      () => ({
        focusSearch() {
          searchInputRef.current?.focus();
          searchInputRef.current?.select();
        },
        clearSearch() {
          setSearchInput("");
          setSearchQuery("");
          setGlobalDate(EMPTY_DATE_YMD);
          setGlobalSender("");
        },
        getConversations() {
          return convsRef.current;
        },
      }),
      [],
    );

    // Debounce sidebar search input.
    useEffect(() => {
      const timer = setTimeout(() => setSearchQuery(searchInput.trim()), 150);
      return () => clearTimeout(timer);
    }, [searchInput]);

    const fetchConversations = useCallback(
      async (tab: ConvTabKey, query: string, keepLoadedCount: boolean) => {
        const ticket = convSeq.next();
        const limit = keepLoadedCount
          ? Math.min(1000, Math.max(CONV_PAGE_SIZE, convsRef.current.length))
          : query !== ""
            ? 80
            : CONV_PAGE_SIZE;

        if (!keepLoadedCount) setLoadingConvs(true);
        try {
          const res = await ArchiveService.listConversations({
            tab,
            query,
            includeHidden: tab === "archived",
            offset: 0,
            limit,
          });
          if (!ticket.isCurrent()) return;

          const items = res.items || [];
          setConversations(items);
          setConvCounts(res.counts || EMPTY_COUNTS);
          setConvHasMore(Boolean(res.hasMore));
          if (query === "" && items.length > 0) {
            warmTopConversations(items.slice(0, 12).map((c) => c.lid));
          }

          const current = activeConvRef.current;
          if (current) {
            const updated = items.find((c) => c.lid === current.lid);
            if (updated) {
              onSyncActiveConv(updated);
            }
          } else if (items.length > 0 && query === "") {
            onSyncActiveConv(items[0]!);
          }
        } catch {
          // ignore transient refresh races
        } finally {
          if (ticket.isCurrent()) setLoadingConvs(false);
        }
      },
      [convSeq, onSyncActiveConv],
    );

    const loadMoreConversations = useCallback(async () => {
      if (!convHasMore || loadingMoreRef.current || isSearchActive) return;
      loadingMoreRef.current = true;
      const ticket = convSeq.snapshot();
      const offset = convsRef.current.length;
      try {
        const res = await ArchiveService.listConversations({
          tab: convTab,
          query: "",
          includeHidden: convTab === "archived",
          offset,
          limit: CONV_PAGE_SIZE,
        });
        if (!ticket.isCurrent()) return;
        const nextItems = res.items || [];
        setConvHasMore(Boolean(res.hasMore));
        if (res.counts) setConvCounts(res.counts);
        if (nextItems.length > 0) {
          setConversations((prev) => {
            const seen = new Set(prev.map((c) => c.lid));
            const merged = [...prev];
            for (const item of nextItems) {
              if (!seen.has(item.lid)) {
                seen.add(item.lid);
                merged.push(item);
              }
            }
            return merged;
          });
        }
      } catch {
        // ignore transient errors
      } finally {
        loadingMoreRef.current = false;
      }
    }, [convHasMore, convTab, isSearchActive, convSeq]);

    // Load conversations whenever ready state, tab, or search query changes.
    useEffect(() => {
      if (!isReady) return;
      void fetchConversations(convTab, searchQuery, false);
    }, [isReady, convTab, searchQuery, fetchConversations]);

    // Silently keep loaded count fresh on live sync / manual refresh ticks.
    useEffect(() => {
      if (!isReady || refreshNonce === lastRefreshNonceRef.current) return;
      lastRefreshNonceRef.current = refreshNonce;
      void fetchConversations(convTab, searchQuery, true);
    }, [isReady, refreshNonce, convTab, searchQuery, fetchConversations]);

    // Run global message search when query, date, or sender filter is active.
    useEffect(() => {
      if (!isReady || !isSearchActive) {
        setSearchHits([]);
        setSearchingHits(false);
        return;
      }
      const ticket = searchSeq.next();
      setSearchingHits(true);
      void ArchiveService.searchMessages({
        tab: convTab,
        query: searchQuery,
        sender: globalSender,
        year: globalDate.year,
        month: globalDate.month,
        day: globalDate.day,
        limit: 150,
      })
        .then((hits) => {
          if (!ticket.isCurrent()) return;
          setSearchHits(hits || []);
        })
        .catch(() => {
          if (!ticket.isCurrent()) return;
          setSearchHits([]);
        })
        .finally(() => {
          if (ticket.isCurrent()) setSearchingHits(false);
        });
    }, [
      isReady,
      isSearchActive,
      convTab,
      searchQuery,
      globalSender,
      globalDate.year,
      globalDate.month,
      globalDate.day,
      refreshNonce,
      searchSeq,
    ]);

    const handleSelectSecondaryTab = useCallback((tab: ConvTabKey) => {
      setConvTab((prev) => (prev === tab ? "all" : tab));
    }, []);

    const clearAllFilters = useCallback(() => {
      setConvTab("all");
      setGlobalDate(EMPTY_DATE_YMD);
      setGlobalSender("");
    }, []);

    const hasSidebarFilter = convTab !== "all" || hasDateYmd(globalDate) || globalSender !== "";
    const activeConvTabLabel = useMemo(() => {
      if (convTab === "all") return "";
      return [...PRIMARY_CONV_TABS, ...STATUS_CONV_TABS].find((t) => t.key === convTab)?.label || "";
    }, [convTab]);

    useEffect(() => {
      if (!showGlobalFilters) return;
      const onPointerDown = (e: MouseEvent) => {
        if (leftFilterPopoverRef.current && !leftFilterPopoverRef.current.contains(e.target as Node)) {
          setShowGlobalFilters(false);
        }
      };
      const onKeyDown = (e: KeyboardEvent) => {
        if (e.key === "Escape") setShowGlobalFilters(false);
      };
      document.addEventListener("mousedown", onPointerDown);
      document.addEventListener("keydown", onKeyDown);
      return () => {
        document.removeEventListener("mousedown", onPointerDown);
        document.removeEventListener("keydown", onKeyDown);
      };
    }, [showGlobalFilters]);

    return (
      <aside className="w-[278px] shrink-0 h-full border-r border-[#E6EAF0] bg-white flex flex-col">
        {/* Top 52px Drag-Region Search Bar (aligned with ChatStage 52px header) */}
        <div className="h-[52px] shrink-0 px-2.5 border-b border-[#E6EAF0] bg-white flex items-center gap-1.5 drag-region">
          <div className="relative flex-1 flex items-center no-drag">
            <Search className="w-3.5 h-3.5 text-[#98A1AE] absolute left-2.5 pointer-events-none" />
            <input
              ref={searchInputRef}
              type="text"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              placeholder="搜索消息或会话"
              className="w-full h-[30px] pl-7 pr-6 rounded-[6px] bg-[#F2F4F7] text-[12px] text-[#1F2329] placeholder:text-[#98A1AE] outline-none focus:bg-white focus:ring-1 focus:ring-[#2683F5]/55 transition"
            />
            {searchInput && (
              <button
                type="button"
                onClick={() => setSearchInput("")}
                aria-label="清空搜索"
                className="absolute right-1.5 text-[#98A1AE] hover:text-[#5B6777] p-0.5 cursor-pointer"
              >
                <X className="w-3 h-3" />
              </button>
            )}
          </div>
          <div ref={leftFilterPopoverRef} className="relative shrink-0 no-drag">
            <button
              type="button"
              onClick={() => setShowGlobalFilters((v) => !v)}
              title="筛选会话分类、状态、日期与发送人"
              aria-label="筛选会话与消息"
              className={`relative h-[30px] w-[30px] rounded-[6px] flex items-center justify-center transition cursor-pointer ${
                showGlobalFilters || hasSidebarFilter
                  ? "bg-[#EBF3FE] text-[#2683F5]"
                  : "bg-[#F2F4F7] text-[#646A73] hover:bg-[#E7EAF0] hover:text-[#1F2329]"
              }`}
            >
              <SlidersHorizontal className="w-3.5 h-3.5" />
              {hasSidebarFilter && (
                <span className="absolute top-1 right-1 w-1.5 h-1.5 rounded-full bg-[#2683F5]" />
              )}
            </button>

            {showGlobalFilters && (
              <div className="absolute right-0 top-full mt-1.5 z-40 w-[258px] rounded-[12px] bg-white border border-[#E3E6EC] shadow-[0_14px_36px_rgba(15,23,42,0.14)] p-3 text-left select-none space-y-3">
                <div className="flex items-center justify-between">
                  <span className="text-[12px] font-semibold text-[#1F2329]">筛选会话与消息</span>
                  {hasSidebarFilter && (
                    <button
                      type="button"
                      onClick={clearAllFilters}
                      className="text-[11px] text-[#2683F5] hover:underline cursor-pointer"
                    >
                      重置
                    </button>
                  )}
                </div>

                <div>
                  <div className="text-[11px] text-[#8F959E] mb-1.5">会话分类</div>
                  <div className="flex flex-wrap gap-1.5">
                    {PRIMARY_CONV_TABS.map((t) => {
                      const active = convTab === t.key;
                      const cnt = convCounts[t.countKey] ?? 0;
                      return (
                        <button
                          key={t.key}
                          type="button"
                          onClick={() => setConvTab(t.key)}
                          className={`h-[24px] px-2.5 rounded-[6px] text-[11.5px] inline-flex items-center gap-1 transition cursor-pointer tabular-nums ${
                            active
                              ? "bg-[#2683F5] text-white font-medium"
                              : "bg-[#F3F5F8] text-[#4E5969] hover:bg-[#E8EDF4] hover:text-[#1F2329]"
                          }`}
                        >
                          <span>{t.label}</span>
                          {cnt > 0 && (
                            <span className={`text-[10.5px] ${active ? "text-white/80" : "text-[#959DA8]"}`}>
                              {cnt}
                            </span>
                          )}
                        </button>
                      );
                    })}
                  </div>
                </div>

                <div className="pt-2.5 border-t border-[#F0F2F5]">
                  <div className="text-[11px] text-[#8F959E] mb-1.5">状态视图</div>
                  <div className="flex flex-wrap gap-1.5">
                    {STATUS_CONV_TABS.map((t) => {
                      const active = convTab === t.key;
                      const cnt = convCounts[t.countKey] ?? 0;
                      return (
                        <button
                          key={t.key}
                          type="button"
                          onClick={() => handleSelectSecondaryTab(t.key)}
                          className={`h-[24px] px-2.5 rounded-[6px] text-[11.5px] inline-flex items-center gap-1 transition cursor-pointer tabular-nums ${
                            active
                              ? "bg-[#2683F5] text-white font-medium"
                              : "bg-[#F3F5F8] text-[#4E5969] hover:bg-[#E8EDF4] hover:text-[#1F2329]"
                          }`}
                        >
                          {t.key === "pinned" && <Pin className="w-3 h-3 shrink-0" />}
                          {t.key === "muted" && <BellOff className="w-3 h-3 shrink-0" />}
                          {t.key === "archived" && <Archive className="w-3 h-3 shrink-0" />}
                          <span>{t.label}</span>
                          {cnt > 0 && (
                            <span className={`text-[10.5px] ${active ? "text-white/80" : "text-[#959DA8]"}`}>
                              {cnt}
                            </span>
                          )}
                        </button>
                      );
                    })}
                  </div>
                </div>

                <div className="pt-2.5 border-t border-[#F0F2F5]">
                  <div className="text-[11px] text-[#8F959E] mb-1.5">按时间 / 发送人检索全库</div>
                  <div className="flex items-center gap-1.5 flex-wrap">
                    <DateYmdPicker
                      years={globalFilterMeta.years}
                      value={globalDate}
                      onChange={setGlobalDate}
                      align="left"
                      compact
                    />
                    {globalFilterMeta.senders.length > 0 && (
                      <SenderPicker
                        senders={globalFilterMeta.senders}
                        value={globalSender}
                        onChange={setGlobalSender}
                        align="right"
                        compact
                      />
                    )}
                  </div>
                </div>
              </div>
            )}
          </div>
        </div>

        {/* Conversation List OR Global Search Results */}
        <div className="flex-1 min-h-0 flex flex-col bg-white">
          {hasSidebarFilter && (
            <div className="shrink-0 px-2.5 py-1.5 border-b border-[#F0F2F5] bg-[#FAFBFD] flex items-center gap-1.5 flex-wrap">
              {activeConvTabLabel && (
                <span className="inline-flex items-center gap-1 h-[21px] pl-2 pr-1 rounded-full bg-[#EBF3FE] text-[#1A6FD8] text-[11px] font-medium">
                  <span>{activeConvTabLabel}</span>
                  <button
                    type="button"
                    onClick={() => setConvTab("all")}
                    aria-label="清除分类筛选"
                    className="p-0.5 rounded-full hover:bg-[#D5E6FD] cursor-pointer"
                  >
                    <X className="w-2.5 h-2.5" />
                  </button>
                </span>
              )}
              {hasDateYmd(globalDate) && (
                <span className="inline-flex items-center gap-1 h-[21px] pl-2 pr-1 rounded-full bg-[#EBF3FE] text-[#1A6FD8] text-[11px] font-medium tabular-nums">
                  <span>{formatDateYmdLabel(globalDate)}</span>
                  <button
                    type="button"
                    onClick={() => setGlobalDate(EMPTY_DATE_YMD)}
                    aria-label="清除日期筛选"
                    className="p-0.5 rounded-full hover:bg-[#D5E6FD] cursor-pointer"
                  >
                    <X className="w-2.5 h-2.5" />
                  </button>
                </span>
              )}
              {globalSender && (
                <span className="inline-flex items-center gap-1 h-[21px] pl-2 pr-1 rounded-full bg-[#EBF3FE] text-[#1A6FD8] text-[11px] font-medium max-w-[120px]">
                  <span className="truncate">{globalSender}</span>
                  <button
                    type="button"
                    onClick={() => setGlobalSender("")}
                    aria-label="清除发送人筛选"
                    className="p-0.5 rounded-full hover:bg-[#D5E6FD] cursor-pointer shrink-0"
                  >
                    <X className="w-2.5 h-2.5" />
                  </button>
                </span>
              )}
              <button
                type="button"
                onClick={clearAllFilters}
                className="ml-auto text-[11px] text-[#8F959E] hover:text-[#2683F5] cursor-pointer shrink-0"
              >
                重置
              </button>
            </div>
          )}

          {isSearchActive ? (
            <div className="flex-1 overflow-y-auto thin-scroll py-1.5">
              {searchQuery !== "" && !hasDateYmd(globalDate) && globalSender === "" && conversations.length > 0 && (
                <div className="mb-2">
                  <div className="px-3 py-1 text-[11px] font-medium text-[#8F959E] flex items-center justify-between">
                    <span>匹配会话</span>
                    <span className="tabular-nums">{conversations.length}</span>
                  </div>
                  {conversations.slice(0, 30).map((c, idx, arr) => {
                    const nextConv = arr[idx + 1];
                    return (
                      <ConversationRow
                        key={c.lid}
                        conv={c}
                        active={activeConv?.lid === c.lid}
                        isLastPinned={c.isSticky && Boolean(nextConv && !nextConv.isSticky)}
                        nextActive={Boolean(nextConv && activeConv?.lid === nextConv.lid)}
                        isLast={idx === arr.length - 1}
                        onClick={() => onSelectConv(c)}
                      />
                    );
                  })}
                </div>
              )}

              <div className="px-3 py-1 text-[11px] font-medium text-[#8F959E] flex items-center justify-between">
                <span>聊天记录</span>
                <span className="tabular-nums">
                  {searchingHits ? "检索中…" : `${searchHits.length}`}
                </span>
              </div>

              {searchingHits && searchHits.length === 0 ? (
                <div className="py-10 flex items-center justify-center gap-1.5 text-[12px] text-[#98A1AE]">
                  <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5]" />
                  <span>正在全库检索…</span>
                </div>
              ) : searchHits.length === 0 ? (
                <div className="py-10 px-4 text-center text-[12px] text-[#98A1AE]">
                  没有匹配的聊天记录
                </div>
              ) : (
                searchHits.map((hit, idx) => (
                  <button
                    key={`${hit.convLid}-${hit.msgLid}-${idx}`}
                    type="button"
                    onClick={() => onJumpToMessage(hit.convLid, hit.msgLid)}
                    className="w-[calc(100%-12px)] mx-1.5 my-0.5 px-2.5 py-2 rounded-[7px] hover:bg-[#F3F5F8] text-left transition cursor-pointer"
                  >
                    <div className="flex items-baseline justify-between gap-2">
                      <span className="text-[12.5px] font-medium text-[#1F2329] truncate">
                        {hit.title}
                      </span>
                      <span className="text-[10.5px] text-[#98A1AE] shrink-0 tabular-nums">
                        {hit.timeText}
                      </span>
                    </div>
                    <div className="text-[11.5px] text-[#646A73] truncate mt-0.5">
                      {hit.sender ? `${hit.sender}: ` : ""}
                      {replaceWecomEmojisPlain(hit.text)}
                    </div>
                  </button>
                ))
              )}
            </div>
          ) : loadingConvs && conversations.length === 0 ? (
            <div className="flex-1 flex items-center justify-center gap-1.5 text-[12px] text-[#98A1AE]">
              <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5]" />
              <span>正在加载会话…</span>
            </div>
          ) : conversations.length === 0 ? (
            <div className="flex-1 flex items-center justify-center text-[12px] text-[#98A1AE] px-4 text-center">
              暂无该分类下的会话
            </div>
          ) : (
            <Virtuoso
              className="flex-1 thin-scroll"
              data={conversations}
              computeItemKey={(_, item) => item.lid}
              endReached={() => void loadMoreConversations()}
              overscan={200}
              components={CONV_LIST_COMPONENTS}
              itemContent={(idx, conv) => {
                const nextConv = conversations[idx + 1];
                return (
                  <ConversationRow
                    conv={conv}
                    active={activeConv?.lid === conv.lid}
                    isLastPinned={conv.isSticky && Boolean(nextConv && !nextConv.isSticky)}
                    nextActive={Boolean(nextConv && activeConv?.lid === nextConv.lid)}
                    isLast={idx === conversations.length - 1}
                    onClick={() => onSelectConv(conv)}
                  />
                );
              }}
            />
          )}
        </div>
      </aside>
    );
  },
);
