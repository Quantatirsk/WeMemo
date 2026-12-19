import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { ArrowLeft, ArrowUpRight, Loader2, RefreshCw, Search, X } from "lucide-react";

import { SessionService, DesktopShell, ArchiveService, events, type Archive, type SearchHit } from "../mygo";
import type { LightboxTarget } from "../lib/previewTypes";
import { TrafficLights } from "../components/TrafficLights";
import { PersonCollabDrawer } from "../components/knowledge/PersonCollabDrawer";
import { ErasChapter, RhythmChapter } from "./chapters/ErasRhythm";
import { OrgChapter, RelationsChapter } from "./chapters/RelationsOrg";
import { ArchetypesChapter, TopicsChapter } from "./chapters/TopicsArchetypes";
import { AssetsChapter, LexiconChapter, MomentsChapter } from "./chapters/AssetsLexiconMoments";
import { SignatureChapter } from "./chapters/SignatureChapter";
import { ALMANAC, CHAPTER_DEFS, MONO, SERIF, capabilitySummary, fmtNum } from "./theme";

export interface GlimmerViewProps {
  active?: boolean;
  backLabel?: string;
  onBack?: () => void;
  onJumpToChat?: (convLid: string, msgLid?: string) => void;
  onOpenKnowledge?: () => void;
  onOpenLightbox?: (target: LightboxTarget) => void;
  onSelectUser?: (uid: string) => void;
}

interface WordDrilldown {
  word: string;
  count: number;
  loading: boolean;
  hits: SearchHit[];
}

export function GlimmerView({
  active = true,
  backLabel = "返回拾光印记",
  onBack,
  onJumpToChat,
  onOpenKnowledge,
  onOpenLightbox,
  onSelectUser,
}: GlimmerViewProps = {}) {
  const [scope, setScope] = useState<string>("all");
  const [archive, setArchive] = useState<Archive | null>(null);
  const [loading, setLoading] = useState<boolean>(true);
  const [refreshing, setRefreshing] = useState<boolean>(false);
  const [activeChapter, setActiveChapter] = useState<number>(0);
  const [drawerPerson, setDrawerPerson] = useState<{ uid: string; name: string; chatId?: string } | null>(null);
  const [drilldown, setDrilldown] = useState<WordDrilldown | null>(null);

  const scrollerRef = useRef<HTMLDivElement>(null);
  const savedScrollTopRef = useRef<number>(0);
  const activeRef = useRef(active);
  activeRef.current = active;
  const scopeRef = useRef(scope);
  scopeRef.current = scope;
  const isStandalone = !onBack;

  const loadArchive = useCallback(async (targetScope: string, force: boolean) => {
    if (force) setRefreshing(true);
    else setLoading(true);
    try {
      const res = await SessionService.getGlimmerArchive(targetScope, force);
      if (scopeRef.current === targetScope) {
        setArchive(res);
      }
    } catch {
      // Keep previous archive if transient error occurs
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void loadArchive(scope, false);
  }, [scope, loadArchive]);

  // Subscribe to background semantic enrichment pushes (L1 fast-return -> seamless L2/L3 upgrade)
  useEffect(() => {
    const off = events.glimmerEnriched.on((enriched) => {
      if (enriched && enriched.hasData && enriched.scope === scopeRef.current) {
        setArchive(enriched);
      }
    });
    return () => {
      if (typeof off === "function") off();
    };
  }, []);

  const scrollToChapter = useCallback((idx: number) => {
    const def = CHAPTER_DEFS[idx];
    if (!def) return;
    setActiveChapter(idx);
    const el = document.getElementById(def.id);
    if (el) {
      el.scrollIntoView({ behavior: "smooth", block: "start" });
    }
  }, []);

  useLayoutEffect(() => {
    if (!active) return;
    const root = scrollerRef.current;
    if (root) {
      root.scrollTop = savedScrollTopRef.current;
    }
  }, [active]);

  // Scroll-spy for left Table of Contents
  useEffect(() => {
    const root = scrollerRef.current;
    if (!root || !archive?.hasData) return;
    const handleScroll = () => {
      if (!activeRef.current) return;
      savedScrollTopRef.current = root.scrollTop;
      const top = root.getBoundingClientRect().top + 110;
      let current = 0;
      for (let i = 0; i < CHAPTER_DEFS.length; i++) {
        const el = document.getElementById(CHAPTER_DEFS[i].id);
        if (el && el.getBoundingClientRect().top <= top) {
          current = i;
        }
      }
      setActiveChapter(current);
    };
    root.addEventListener("scroll", handleScroll, { passive: true });
    return () => root.removeEventListener("scroll", handleScroll);
  }, [archive?.hasData]);

  // Keyboard shortcuts: 1..9 jump to chapters 1..9, 0 jumps to chapter 10, Escape closes drawers
  useEffect(() => {
    if (!active) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) return;
      if (e.key === "Escape") {
        if (drilldown) setDrilldown(null);
        else if (drawerPerson) setDrawerPerson(null);
        else if (onBack) onBack();
        return;
      }
      if (!e.metaKey && !e.ctrlKey && !e.altKey) {
        if (e.key >= "1" && e.key <= "9") {
          scrollToChapter(Number(e.key) - 1);
        } else if (e.key === "0") {
          scrollToChapter(9);
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [active, drilldown, drawerPerson, onBack, scrollToChapter]);

  const handleJumpToChat = useCallback(
    (convLid: string, msgLid?: string) => {
      if (!convLid) return;
      if (onJumpToChat) {
        onJumpToChat(convLid, msgLid);
      } else {
        void DesktopShell.jumpToChatWindow(convLid, msgLid ?? "");
      }
    },
    [onJumpToChat],
  );

  const handleOpenFile = useCallback((localPath: string) => {
    if (!localPath) return;
    void SessionService.openLocalFile(localPath);
  }, []);

  const handleSearchWord = useCallback(
    async (word: string, count: number) => {
      setDrilldown({ word, count, loading: true, hits: [] });
      try {
        const hits = await ArchiveService.searchMessages({
          query: word,
          year: scope === "all" ? undefined : Number(scope) || undefined,
          limit: 30,
        });
        setDrilldown({ word, count, loading: false, hits: hits ?? [] });
      } catch {
        setDrilldown({ word, count, loading: false, hits: [] });
      }
    },
    [scope],
  );

  const cap = capabilitySummary(archive?.capability?.level);

  return (
    <div
      className="h-full w-full flex overflow-hidden select-text"
      style={{ background: ALMANAC.paper, color: ALMANAC.ink }}
    >
      {/* Left Sticky Almanac Directory */}
      <aside
        className="w-[236px] shrink-0 h-full flex flex-col border-r select-none"
        style={{ borderColor: ALMANAC.rule, background: ALMANAC.paper }}
      >
        {/* Top window controls / back button */}
        <div
          className={`px-6 pt-4 pb-2 flex items-center justify-between ${isStandalone ? "drag-region" : ""}`}
        >
          {isStandalone ? (
            <TrafficLights />
          ) : (
            <button
              type="button"
              onClick={onBack}
              className="no-drag inline-flex items-center gap-1.5 text-[12px] hover:opacity-75 cursor-pointer"
              style={{ color: ALMANAC.muted, fontFamily: SERIF }}
            >
              <ArrowLeft className="w-3.5 h-3.5" />
              {backLabel}
            </button>
          )}
          <button
            type="button"
            disabled={refreshing || loading}
            onClick={() => void loadArchive(scope, true)}
            title="重新计算当前档案"
            className="no-drag p-1 rounded hover:bg-[#EDE4D1] disabled:opacity-40 cursor-pointer"
            style={{ color: ALMANAC.muted }}
          >
            <RefreshCw className={`w-3.5 h-3.5 ${refreshing ? "animate-spin" : ""}`} />
          </button>
        </div>

        <div className="px-7 pt-3 pb-6 flex-1 flex flex-col overflow-y-auto thin-scroll">
          <div style={{ fontFamily: SERIF }} className="text-[38px] leading-none font-semibold">
            拾光
          </div>
          <div className="mt-1 text-[9.5px] tracking-[0.4em]" style={{ color: ALMANAC.muted }}>
            GLIMMER ALMANAC
          </div>

          {/* Scope Switcher */}
          <div className="mt-7 text-[10px] tracking-[0.3em]" style={{ color: ALMANAC.muted }}>
            卷 帙
          </div>
          <div className="mt-2 flex flex-wrap gap-x-3 gap-y-1.5 text-[13px]" style={{ fontFamily: SERIF }}>
            {["all", ...(archive?.years ?? [])].map((s) => {
              const active = scope === s;
              const label = s === "all" ? "全部历史" : s;
              return (
                <button
                  key={s}
                  type="button"
                  onClick={() => setScope(s)}
                  className="pb-0.5 cursor-pointer transition-colors"
                  style={{
                    borderBottom: active ? `1.5px solid ${ALMANAC.red}` : "1.5px solid transparent",
                    color: active ? ALMANAC.red : ALMANAC.ink,
                    fontWeight: active ? 600 : 400,
                  }}
                >
                  {label}
                </button>
              );
            })}
          </div>

          {/* Ten-Chapter Table of Contents */}
          <nav className="mt-7 space-y-[7px]" style={{ fontFamily: SERIF }}>
            {CHAPTER_DEFS.map((ch, idx) => {
              const isAct = activeChapter === idx;
              return (
                <button
                  key={ch.id}
                  type="button"
                  onClick={() => scrollToChapter(idx)}
                  className="w-full flex items-baseline gap-2 text-[13.5px] text-left cursor-pointer hover:opacity-80 transition-colors"
                  style={{ color: isAct ? ALMANAC.red : ALMANAC.ink, fontWeight: isAct ? 600 : 400 }}
                >
                  <span className="w-6 text-[10.5px]" style={{ color: isAct ? ALMANAC.red : ALMANAC.muted }}>
                    {ch.roman}
                  </span>
                  <span>{ch.name}</span>
                  <span
                    className="flex-1 border-b border-dotted translate-y-[-3px]"
                    style={{ borderColor: ALMANAC.rule }}
                  />
                  <span className="text-[10px] tabular-nums" style={{ fontFamily: MONO, color: ALMANAC.muted }}>
                    {ch.code}
                  </span>
                </button>
              );
            })}
          </nav>

          {/* Capability Status Footer */}
          <div
            className="mt-auto pt-6 border-t text-[11px] leading-5 space-y-1.5"
            style={{ borderColor: ALMANAC.ruleSoft, color: ALMANAC.muted, fontFamily: SERIF }}
          >
            <div className="flex items-center gap-1.5">
              <span className="w-2 h-2 rounded-full shrink-0" style={{ background: cap.dot }} />
              <span style={{ color: ALMANAC.inkSoft }}>{cap.title}</span>
            </div>
            {archive?.capability?.note && (
              <div className="italic text-[10.5px] leading-4">{archive.capability.note}</div>
            )}
            {archive?.capability?.level !== "semantic" && onOpenKnowledge && (
              <button
                type="button"
                onClick={onOpenKnowledge}
                className="mt-1 inline-flex items-center gap-1 text-[11px] underline underline-offset-2 cursor-pointer"
                style={{ color: ALMANAC.red }}
              >
                前往开启深度分析 →
              </button>
            )}
            <div className="text-[9.5px] pt-1" style={{ fontFamily: MONO }}>
              快捷键 1–9 / 0 跳章
            </div>
          </div>
        </div>
      </aside>

      {/* Right Long-Scroll Reading Canvas */}
      <div ref={scrollerRef} className="flex-1 h-full overflow-y-auto thin-scroll">
        {isStandalone && <div className="h-4 drag-region shrink-0" />}

        {loading && !archive ? (
          <div className="h-[80%] flex flex-col items-center justify-center gap-3" style={{ fontFamily: SERIF }}>
            <Loader2 className="w-6 h-6 animate-spin" style={{ color: ALMANAC.red }} />
            <div className="text-[15px]">正在翻开时光档案馆…</div>
            <div className="text-[12px]" style={{ color: ALMANAC.muted }}>
              首次打开正在整理本地历史记录
            </div>
          </div>
        ) : !archive || !archive.hasData ? (
          <div className="h-[80%] flex flex-col items-center justify-center gap-3 px-8 text-center" style={{ fontFamily: SERIF }}>
            <div className="text-[24px] font-semibold">尚无可用的聊天档案</div>
            <p className="text-[13.5px] max-w-[420px] leading-7" style={{ color: ALMANAC.muted }}>
              {archive?.capability?.note || "请先在主界面完成本地连接后，再回来打开拾光档案馆。"}
            </p>
            {onBack && (
              <button
                type="button"
                onClick={onBack}
                className="mt-2 px-4 py-2 border text-[13px] cursor-pointer"
                style={{ borderColor: ALMANAC.ink }}
              >
                返回主界面
              </button>
            )}
          </div>
        ) : (
          <main className="px-8 lg:px-12 xl:px-14 py-9 max-w-[1160px] mx-auto">
            {/* Double-Rule Editorial Masthead */}
            <header
              className="border-y-[3px] border-double py-2.5 flex flex-wrap items-baseline justify-between gap-2 mb-11"
              style={{ borderColor: ALMANAC.ink, fontFamily: SERIF }}
            >
              <span className="text-[12.5px] tracking-[0.28em]">
                企微拾光 · 职业年鉴 · {archive.scope === "all" ? "全卷" : `${archive.scope} 卷`}
              </span>
              <span className="text-[12.5px] italic" style={{ color: ALMANAC.inkSoft }}>
                {archive.overview.first} — {archive.overview.last} · 共 {fmtNum(archive.overview.spanDays)} 日
                {refreshing ? " · 更新中…" : ""}
              </span>
            </header>

            <ErasChapter
              archive={archive}
              onSelectYear={(yr) => setScope(yr)}
              onUpgrade={onOpenKnowledge}
            />
            <RhythmChapter archive={archive} onUpgrade={onOpenKnowledge} />
            <RelationsChapter
              archive={archive}
              onSelectPerson={(p) => setDrawerPerson(p)}
              onJumpToChat={handleJumpToChat}
              onUpgrade={onOpenKnowledge}
            />
            <OrgChapter
              archive={archive}
              onJumpToChat={handleJumpToChat}
              onUpgrade={onOpenKnowledge}
            />
            <TopicsChapter
              archive={archive}
              onJumpToChat={handleJumpToChat}
              onOpenFile={handleOpenFile}
              onUpgrade={onOpenKnowledge}
            />
            <ArchetypesChapter
              archive={archive}
              onJumpToChat={handleJumpToChat}
              onUpgrade={onOpenKnowledge}
            />
            <AssetsChapter
              archive={archive}
              onJumpToChat={handleJumpToChat}
              onUpgrade={onOpenKnowledge}
            />
            <LexiconChapter
              archive={archive}
              onSearchWord={handleSearchWord}
              onUpgrade={onOpenKnowledge}
            />
            <MomentsChapter archive={archive} onUpgrade={onOpenKnowledge} />
            <SignatureChapter archive={archive} onUpgrade={onOpenKnowledge} />
          </main>
        )}
      </div>

      {/* Colleague Relationship Intelligence Slide-Over */}
      <PersonCollabDrawer
        uid={drawerPerson?.uid ?? null}
        year={scope === "all" ? "" : scope}
        parentActive={active}
        kgAvailable={archive ? archive.capability.level !== "base" : false}
        fallbackPerson={
          drawerPerson
            ? (archive?.relations.people.find((p) => p.uid === drawerPerson.uid) ?? drawerPerson)
            : null
        }
        onClose={() => setDrawerPerson(null)}
        onJumpToMessage={(convLid, msgLid) => handleJumpToChat(convLid, msgLid)}
        onOpenUserProfile={onSelectUser}
        onPreviewFile={(t) => {
          if (t.localPath) handleOpenFile(t.localPath);
        }}
        onOpenLightbox={onOpenLightbox}
      />

      {/* Lexicon Word Drilldown Sheet */}
      {drilldown && (
        <div
          className="fixed inset-0 z-50 bg-black/35 flex items-center justify-center p-6"
          onClick={() => setDrilldown(null)}
        >
          <div
            className="w-full max-w-[640px] max-h-[78vh] flex flex-col border shadow-2xl"
            style={{ background: ALMANAC.paper, borderColor: ALMANAC.ink }}
            onClick={(e) => e.stopPropagation()}
          >
            <div
              className="px-5 py-3.5 border-b flex items-center justify-between"
              style={{ borderColor: ALMANAC.rule }}
            >
              <div className="flex items-center gap-2" style={{ fontFamily: SERIF }}>
                <Search className="w-4 h-4" style={{ color: ALMANAC.red }} />
                <span className="text-[16px] font-semibold">「{drilldown.word}」原文检索</span>
                <span className="text-[11.5px]" style={{ color: ALMANAC.muted }}>
                  历史出现 {fmtNum(drilldown.count)} 次
                </span>
              </div>
              <button
                type="button"
                onClick={() => setDrilldown(null)}
                className="p-1 hover:bg-[#EDE4D1] cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="flex-1 overflow-y-auto thin-scroll p-4 space-y-2">
              {drilldown.loading ? (
                <div className="py-12 flex items-center justify-center gap-2 text-[13px]" style={{ color: ALMANAC.muted }}>
                  <Loader2 className="w-4 h-4 animate-spin" />
                  检索历史记录…
                </div>
              ) : drilldown.hits.length === 0 ? (
                <div className="py-12 text-center text-[13px] italic" style={{ color: ALMANAC.muted }}>
                  未检索到匹配的消息原文。
                </div>
              ) : (
                drilldown.hits.map((h, i) => (
                  <button
                    key={`${h.convLid}-${h.msgLid}-${i}`}
                    type="button"
                    onClick={() => {
                      setDrilldown(null);
                      handleJumpToChat(h.convLid, h.msgLid);
                    }}
                    className="w-full text-left p-3 border hover:bg-[#EDE4D1] transition-colors cursor-pointer"
                    style={{ background: ALMANAC.card, borderColor: ALMANAC.ruleSoft }}
                  >
                    <div className="flex items-baseline justify-between gap-2 text-[11px]" style={{ color: ALMANAC.muted }}>
                      <span className="font-medium truncate" style={{ color: ALMANAC.ink, fontFamily: SERIF }}>
                        {h.title} · {h.sender}
                      </span>
                      <span className="shrink-0 whitespace-nowrap" style={{ fontFamily: MONO }}>
                        {h.timeText}
                        <ArrowUpRight className="inline w-3 h-3 ml-1" style={{ color: ALMANAC.red }} />
                      </span>
                    </div>
                    <div className="mt-1 text-[12.5px] leading-6" style={{ fontFamily: SERIF, color: ALMANAC.inkSoft }}>
                      {h.text}
                    </div>
                  </button>
                ))
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
