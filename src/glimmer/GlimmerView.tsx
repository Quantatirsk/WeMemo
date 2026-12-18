import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AnimatePresence,
  motion,
  useMotionTemplate,
  useMotionValue,
  useSpring,
  useTransform,
} from "motion/react";
import {
  ArrowLeft,
  ArrowUp,
  ArrowUpRight,
  Calendar,
  ChevronLeft,
  ChevronRight,
  FileText,
  Flame,
  Image as ImageIcon,
  Layers,
  Loader2,
  MessageSquare,
  Moon,
  Search,
  Sparkles,
  Sun,
  Users,
  X,
  Zap,
} from "lucide-react";

import { NativeService, type SearchHit } from "../mygo";
import { hasId } from "../lib/format";
import { TrafficLights } from "../components/TrafficLights";
import { KineticNumber } from "./KineticNumber";
import { SemanticChapter } from "./SemanticChapter";
import { buildDemoDataset, normalizeGlimmerPayload } from "./data";
import type { GlimmerDataset, GlimmerSnapshot } from "./types";

const MONTHS_ZH = ["1月", "2月", "3月", "4月", "5月", "6月", "7月", "8月", "9月", "10月", "11月", "12月"];
const WEEKDAYS_ZH = ["周一", "周二", "周三", "周四", "周五", "周六", "周日"];

const CHAPTERS = [
  { id: 0, code: "01", nav: "全景", short: "全景启幕", en: "OVERVIEW" },
  { id: 1, code: "02", nav: "时段", short: "时间光谱", en: "CIRCADIAN & MATRIX" },
  { id: 2, code: "03", nav: "波形", short: "拾光波形", en: "TEMPORAL CALENDAR" },
  { id: 3, code: "04", nav: "关系", short: "引力网络", en: "GRAVITY NETWORK" },
  { id: 4, code: "05", nav: "词频", short: "介质词频", en: "MEDIA & LEXICON" },
  { id: 5, code: "06", nav: "语义", short: "语义透视", en: "SEMANTIC INTELLIGENCE" },
  { id: 6, code: "07", nav: "印记", short: "拾光印记", en: "GLIMMER SIGNATURE" },
] as const;

const AURA_STATES = [
  { x: 0, y: -12, scale: 1.08, rotate: 0 },
  { x: 110, y: 18, scale: 0.92, rotate: 38 },
  { x: -95, y: -24, scale: 1.12, rotate: 76 },
  { x: 90, y: 28, scale: 0.96, rotate: 118 },
  { x: -105, y: 12, scale: 1.04, rotate: 154 },
  { x: 75, y: -20, scale: 1.06, rotate: 175 },
  { x: 16, y: -16, scale: 1.14, rotate: 192 },
] as const;

const SERIF_FONT = 'Georgia, "Songti SC", "STSong", "Noto Serif SC", "PingFang SC", serif';

const STAGE_VARIANTS = {
  enter: (dir: number) => ({
    opacity: 0,
    x: dir >= 0 ? 52 : -52,
    scale: 0.985,
    filter: "blur(3px)",
  }),
  center: {
    opacity: 1,
    x: 0,
    scale: 1,
    filter: "blur(0px)",
    transition: {
      type: "spring" as const,
      stiffness: 290,
      damping: 30,
      mass: 0.85,
    },
  },
  exit: (dir: number) => ({
    opacity: 0,
    x: dir >= 0 ? -52 : 52,
    scale: 0.985,
    filter: "blur(3px)",
    transition: {
      duration: 0.22,
      ease: [0.4, 0, 0.2, 1] as const,
    },
  }),
};

interface DrilldownState {
  word: string;
  count: number;
  loading: boolean;
  hits: SearchHit[];
}

function buildCalendarWeeks(yearStr: string, dayCalendar: Record<string, number>) {
  const y = Number(yearStr) || 2026;
  const jan1 = new Date(Date.UTC(y, 0, 1));
  const dec31 = new Date(Date.UTC(y, 11, 31));
  const startOffset = (jan1.getUTCDay() + 6) % 7;
  const gridStart = new Date(jan1);
  gridStart.setUTCDate(jan1.getUTCDate() - startOffset);

  const weeks: { date: string; count: number; inYear: boolean }[][] = [];
  let maxDay = 1;
  for (const v of Object.values(dayCalendar)) {
    if (v > maxDay) maxDay = v;
  }

  const cursor = new Date(gridStart);
  while (cursor <= dec31 || weeks.length < 52) {
    const col: { date: string; count: number; inYear: boolean }[] = [];
    for (let r = 0; r < 7; r++) {
      const iso = cursor.toISOString().slice(0, 10);
      const inYear = cursor.getUTCFullYear() === y;
      col.push({ date: iso, count: inYear ? dayCalendar[iso] || 0 : 0, inYear });
      cursor.setUTCDate(cursor.getUTCDate() + 1);
    }
    weeks.push(col);
    if (weeks.length >= 54) break;
  }
  return { weeks, maxDay };
}

function demoHitsForWord(word: string, data: GlimmerSnapshot): SearchHit[] {
  const names = data.topContacts.map((c) => c.name);
  const groups = data.topGroups.map((g) => g.name);
  const templates = [
    `最新一版「${word}」已整理上传，麻烦下午评审前抽空核对一下关键指标。`,
    `收到，关于「${word}」的调整项我这边已经同步更新完毕，可以按此推进。`,
    `刚刚和项目组对齐了「${word}」细节，今晚前把最终稿发到群里确认。`,
    `「${word}」这部分的数据口径已经二次复核无误，附件已附在上一条消息。`,
    `明白，明天上午 10 点我们围绕「${word}」快速过一遍交付清单。`,
  ];
  return templates.map((text, idx) => ({
    convLid: String(idx + 1),
    msgLid: String(100 + idx * 17),
    title: idx % 2 === 0 ? names[idx % Math.max(1, names.length)] || "林知夏" : groups[idx % Math.max(1, groups.length)] || "专项工作群",
    category: idx % 2 === 0 ? "dm" : "group",
    senderUid: String(idx + 1),
    sender: idx % 2 === 0 ? "我" : names[(idx + 1) % Math.max(1, names.length)] || "周明远",
    kind: "text",
    text,
    sendTime: 0,
    timeText: `${data.year}-${String(Math.min(12, 3 + idx * 2)).padStart(2, "0")}-${String(10 + idx * 3).padStart(2, "0")} ${String(10 + idx * 2).padStart(2, "0")}:24`,
  }));
}

function hourPhaseLabel(h: number): string {
  if (h >= 22 || h <= 4) return "深夜专注";
  if (h <= 7) return "清晨启程";
  if (h <= 11) return "上午波段";
  if (h <= 13) return "午间间隙";
  if (h <= 18) return "午后高峰";
  return "傍晚收尾";
}

function isInsideScrollableArea(el: HTMLElement | null, deltaY: number): boolean {
  let cur: HTMLElement | null = el;
  while (cur && cur !== document.body) {
    if (cur.dataset.allowScroll === "true") {
      const canUp = cur.scrollTop > 0;
      const canDown = cur.scrollTop + cur.clientHeight < cur.scrollHeight - 1;
      if ((deltaY < 0 && canUp) || (deltaY > 0 && canDown)) {
        return true;
      }
    }
    cur = cur.parentElement;
  }
  return false;
}

export interface GlimmerViewProps {
  onBack?: () => void;
  onJumpToChat?: (convLid: string, msgLid?: string) => void;
  onOpenKnowledge?: () => void;
}

export function GlimmerView({ onBack, onJumpToChat, onOpenKnowledge }: GlimmerViewProps = {}) {
  const [dataset, setDataset] = useState<GlimmerDataset>(() => buildDemoDataset());
  const [selectedYear, setSelectedYear] = useState<string>("2026");

  useEffect(() => {
    let active = true;
    void NativeService.getGlimmerData()
      .then((payload) => {
        if (!active) return;
        const normalized = normalizeGlimmerPayload(payload);
        setDataset(normalized);
        setSelectedYear(normalized.years[0]);
      })
      .catch(() => {
        // Fallback smoothly to demo dataset when previewed outside archive
      });
    return () => {
      active = false;
    };
  }, []);

  const currentYear = dataset.byYear[selectedYear] || dataset.byYear[dataset.years[0]];

  return (
    <WarmInsightStudio
      data={currentYear}
      isRealData={dataset.isRealData}
      years={dataset.years}
      selectedYear={selectedYear}
      onSelectYear={setSelectedYear}
      onBack={onBack}
      onJumpToChat={onJumpToChat}
      onOpenKnowledge={onOpenKnowledge}
    />
  );
}

function WarmInsightStudio({
  data,
  isRealData,
  years,
  selectedYear,
  onSelectYear,
  onBack,
  onJumpToChat,
  onOpenKnowledge,
}: {
  data: GlimmerSnapshot;
  isRealData: boolean;
  years: string[];
  selectedYear: string;
  onSelectYear: (y: string) => void;
  onBack?: () => void;
  onJumpToChat?: (convLid: string, msgLid?: string) => void;
  onOpenKnowledge?: () => void;
}) {
  const [[activeChapter, direction], setSlide] = useState<[number, number]>([0, 1]);
  const [hoverHour, setHoverHour] = useState<number>(data.peakHour);
  const [focusCell, setFocusCell] = useState<{ day: number; hour: number }>({ day: 2, hour: data.peakHour });
  const [selectedMonth, setSelectedMonth] = useState<number>(data.peakMonth - 1);
  const [hoverCalDay, setHoverCalDay] = useState<{ date: string; count: number } | null>(
    data.peakDay.date ? { date: data.peakDay.date, count: data.peakDay.count } : null,
  );
  const [calendarMode, setCalendarMode] = useState<"peak" | "streak">("peak");
  const [highlightPeakDate, setHighlightPeakDate] = useState<string>(data.peakDay.date);
  const [networkTab, setNetworkTab] = useState<"dm" | "group">("dm");
  const [selectedIdx, setSelectedIdx] = useState(0);
  const [selectedMediaKey, setSelectedMediaKey] = useState<string>("files");
  const [drilldown, setDrilldown] = useState<DrilldownState | null>(null);

  const wheelLockUntilRef = useRef(0);
  const wheelAccumRef = useRef(0);
  const wheelResetTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const drilldownSeqRef = useRef(0);

  const closeDrilldown = useCallback(() => {
    drilldownSeqRef.current += 1;
    setDrilldown(null);
  }, []);

  // Sync year-scoped interactive cursors in-place while preserving active view tab
  useEffect(() => {
    setHoverHour(data.peakHour);
    setFocusCell({ day: 2, hour: data.peakHour });
    setSelectedMonth(Math.max(0, data.peakMonth - 1));
    setHoverCalDay(data.peakDay.date ? { date: data.peakDay.date, count: data.peakDay.count } : null);
    setHighlightPeakDate(data.peakDay.date);
    setSelectedIdx(0);
    closeDrilldown();
  }, [data.year, isRealData, data.peakHour, data.peakMonth, data.peakDay.date, data.peakDay.count, closeDrilldown]);

  useEffect(() => {
    return () => {
      if (wheelResetTimerRef.current) clearTimeout(wheelResetTimerRef.current);
    };
  }, []);

  // Switch cleanly in-place with explicit direction (supports circular wrap 01 ↔ 06)
  const goToChapter = useCallback((rawIdx: number, explicitDir?: number) => {
    const total = CHAPTERS.length;
    const next = ((rawIdx % total) + total) % total;
    setSlide(([prev]) => {
      if (next === prev) return [prev, explicitDir ?? 1];
      const dir = explicitDir ?? (next > prev ? 1 : -1);
      return [next, dir];
    });
  }, []);

  const stepChapter = useCallback((delta: number) => {
    const total = CHAPTERS.length;
    setSlide(([prev]) => [((prev + delta) % total + total) % total, delta >= 0 ? 1 : -1]);
  }, []);

  const handleJump = useCallback(
    (convLid: string, msgLid = "") => {
      if (onJumpToChat) {
        onJumpToChat(convLid, msgLid);
        return;
      }
      void NativeService.jumpToChatWindow(convLid, msgLid);
    },
    [onJumpToChat],
  );

  // Silent circular keyboard control: ↑ ↓ ← → wrap seamlessly across 01..06
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const tag = (e.target as HTMLElement | null)?.tagName;
      if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return;

      if (e.key === "Escape") {
        if (drilldown) {
          e.preventDefault();
          closeDrilldown();
        } else if (onBack) {
          e.preventDefault();
          onBack();
        }
        return;
      }
      if (drilldown) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;

      if (e.key === "ArrowRight" || e.key === "ArrowDown" || e.key === "PageDown" || e.key === " ") {
        e.preventDefault();
        stepChapter(1);
      } else if (e.key === "ArrowLeft" || e.key === "ArrowUp" || e.key === "PageUp") {
        e.preventDefault();
        stepChapter(-1);
      } else if (e.key === "Home") {
        e.preventDefault();
        goToChapter(0, -1);
      } else if (e.key === "End") {
        e.preventDefault();
        goToChapter(CHAPTERS.length - 1, 1);
      } else if (e.key >= "1" && e.key <= "7") {
        e.preventDefault();
        goToChapter(Number(e.key) - 1);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [drilldown, closeDrilldown, onBack, stepChapter, goToChapter]);

  // Gentle momentum-debounced trackpad/wheel switch so users never get stuck scrolling
  const handleStageWheel = useCallback(
    (e: React.WheelEvent<HTMLDivElement>) => {
      if (drilldown) return;
      const dominant = Math.abs(e.deltaX) > Math.abs(e.deltaY) ? e.deltaX : e.deltaY;
      if (Math.abs(dominant) < 6) return;
      if (Math.abs(e.deltaY) >= Math.abs(e.deltaX) && isInsideScrollableArea(e.target as HTMLElement | null, e.deltaY)) {
        return;
      }

      const now = Date.now();
      if (now < wheelLockUntilRef.current) return;

      wheelAccumRef.current += dominant;
      if (wheelResetTimerRef.current) clearTimeout(wheelResetTimerRef.current);
      wheelResetTimerRef.current = setTimeout(() => {
        wheelAccumRef.current = 0;
      }, 160);

      if (Math.abs(wheelAccumRef.current) >= 48) {
        const dir = wheelAccumRef.current > 0 ? 1 : -1;
        wheelAccumRef.current = 0;
        wheelLockUntilRef.current = now + 520;
        stepChapter(dir);
      }
    },
    [drilldown, stepChapter],
  );

  // Keyword live penetration loader (scoped cleanly to selectedYear when real data)
  const openKeywordDrilldown = useCallback(
    async (word: string, count: number) => {
      const seq = ++drilldownSeqRef.current;
      if (!isRealData) {
        setDrilldown({ word, count, loading: false, hits: demoHitsForWord(word, data) });
        return;
      }
      setDrilldown({ word, count, loading: true, hits: [] });
      try {
        const yr = Number(selectedYear) || 0;
        const hits = await NativeService.searchMessages({
          tab: "all",
          query: word,
          sender: "",
          year: yr,
          month: 0,
          day: 0,
          limit: 60,
        });
        if (seq !== drilldownSeqRef.current) return;
        setDrilldown({ word, count, loading: false, hits: hits || [] });
      } catch {
        if (seq !== drilldownSeqRef.current) return;
        setDrilldown({ word, count, loading: false, hits: [] });
      }
    },
    [isRealData, data, selectedYear],
  );

  // Derived analytics
  const maxHourVal = useMemo(() => Math.max(1, ...data.hours), [data.hours]);
  const totalHourSum = useMemo(() => Math.max(1, data.hours.reduce((a, b) => a + b, 0)), [data.hours]);
  const maxMonthVal = useMemo(() => Math.max(1, ...data.months), [data.months]);
  const totalMonthSum = useMemo(() => Math.max(1, data.months.reduce((a, b) => a + b, 0)), [data.months]);
  const avgMonthVal = totalMonthSum / 12;

  const maxGridCell = useMemo(() => {
    let m = 1;
    for (const row of data.hourDayGrid) {
      for (const v of row) if (v > m) m = v;
    }
    return m;
  }, [data.hourDayGrid]);

  const workdaySum = useMemo(() => data.weekdays.slice(0, 5).reduce((a, b) => a + b, 0), [data.weekdays]);
  const weekendSum = useMemo(() => data.weekdays.slice(5, 7).reduce((a, b) => a + b, 0), [data.weekdays]);
  const workdayPct = Math.round((workdaySum / Math.max(1, workdaySum + weekendSum)) * 100);

  const monthPath = useMemo(() => {
    const w = 780;
    const h = 136;
    const pts = data.months.map((v, i) => ({
      x: (i / 11) * (w - 56) + 28,
      y: h - 20 - (v / maxMonthVal) * (h - 38),
    }));
    let d = `M ${pts[0].x} ${pts[0].y}`;
    for (let i = 0; i < pts.length - 1; i++) {
      const midX = (pts[i].x + pts[i + 1].x) / 2;
      d += ` C ${midX} ${pts[i].y}, ${midX} ${pts[i + 1].y}, ${pts[i + 1].x} ${pts[i + 1].y}`;
    }
    const areaD = `${d} L ${pts[pts.length - 1].x} ${h - 12} L ${pts[0].x} ${h - 12} Z`;
    return { d, areaD, pts, w, h };
  }, [data.months, maxMonthVal]);

  const calendar = useMemo(() => buildCalendarWeeks(data.year, data.dayCalendar), [data.year, data.dayCalendar]);

  const networkItems = useMemo(() => {
    if (networkTab === "dm") {
      return data.topContacts.map((c) => ({
        chatIdx: c.chatIdx,
        name: c.name,
        total: c.total,
        sent: c.sent,
        received: c.received,
        days: c.sharedDays,
        daysLabel: "同行天数",
        monthly: c.monthly,
      }));
    }
    return data.topGroups.map((g) => ({
      chatIdx: g.chatIdx,
      name: g.name,
      total: g.total,
      sent: g.sent,
      received: Math.max(0, g.total - g.sent),
      days: g.activeDays,
      daysLabel: "活跃天数",
      monthly: g.monthly,
    }));
  }, [networkTab, data.topContacts, data.topGroups]);

  const activeEntity = networkItems[selectedIdx] || networkItems[0];
  const entityMaxMonth = useMemo(() => Math.max(1, ...(activeEntity?.monthly || [1])), [activeEntity]);

  const mediaItems = useMemo(() => {
    const totalFiles = data.media.files + data.media.inFiles;
    const totalPhotos = data.media.photos + data.media.inPhotos;
    const rows = [
      { key: "text", label: "文字消息", total: data.media.text, sent: data.media.text, received: 0, color: "#d97757", icon: MessageSquare },
      { key: "photos", label: "图片影像", total: totalPhotos, sent: data.media.photos, received: data.media.inPhotos, color: "#d4953f", icon: ImageIcon },
      { key: "files", label: "文件文档", total: totalFiles, sent: data.media.files, received: data.media.inFiles, color: "#3d7a68", icon: FileText },
      { key: "emoji", label: "表情互动", total: data.media.emoji, sent: data.media.emoji, received: 0, color: "#8c5e7a", icon: Sparkles },
      { key: "av", label: "语音与视频", total: data.media.voice + data.media.videos, sent: data.media.voice + data.media.videos, received: 0, color: "#4b6e8c", icon: Layers },
    ];
    const sum = Math.max(1, rows.reduce((a, r) => a + r.total, 0));
    return rows.map((r) => ({ ...r, pct: Math.round((r.total / sum) * 1000) / 10 }));
  }, [data.media]);

  const activeMedia = mediaItems.find((m) => m.key === selectedMediaKey) || mediaItems[0];
  const maxKeywordCount = useMemo(() => Math.max(1, ...data.keywords.map((k) => k.count)), [data.keywords]);

  // 3D pointer-tilt physics for View 06 Warm Espresso-Gold Foil Seal
  const cardRef = useRef<HTMLDivElement>(null);
  const mx = useMotionValue(0.5);
  const my = useMotionValue(0.5);
  const tiltX = useSpring(useTransform(my, [0, 1], [10, -10]), { stiffness: 220, damping: 24 });
  const tiltY = useSpring(useTransform(mx, [0, 1], [-11, 11]), { stiffness: 220, damping: 24 });
  const glareX = useTransform(mx, [0, 1], ["0%", "100%"]);
  const glareY = useTransform(my, [0, 1], ["0%", "100%"]);
  const glareBg = useMotionTemplate`radial-gradient(440px circle at ${glareX} ${glareY}, rgba(235, 168, 126, 0.28), transparent 65%)`;

  const selectedMonthVal = data.months[selectedMonth] || 0;
  const selectedMonthDelta = Math.round(((selectedMonthVal - avgMonthVal) / Math.max(1, avgMonthVal)) * 100);
  const focusCellVal = data.hourDayGrid[focusCell.day]?.[focusCell.hour] ?? 0;
  const focusDayTotal = Math.max(1, data.weekdays[focusCell.day] || 1);
  const aura = AURA_STATES[activeChapter] || AURA_STATES[0];

  return (
    <div
      className="relative h-screen w-screen overflow-hidden flex flex-col bg-[#faf6ef] text-[#1f1b16] select-none"
      style={{ backgroundImage: "radial-gradient(circle at 18% 0%, #fffdf8 0%, #faf6ef 48%, #f3ebe0 100%)" }}
    >
      {/* Persistent Morphing Warm Ambient Canvas */}
      <div className="pointer-events-none fixed inset-0 overflow-hidden">
        <div
          className="absolute inset-0 opacity-[0.38]"
          style={{
            backgroundImage: "radial-gradient(rgba(145, 118, 88, 0.14) 0.8px, transparent 0.8px)",
            backgroundSize: "24px 24px",
          }}
        />
        <motion.div
          animate={{ x: aura.x, y: aura.y, scale: aura.scale, rotate: aura.rotate }}
          transition={{ type: "spring", stiffness: 65, damping: 22, mass: 1.2 }}
          className="absolute left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2 w-[780px] h-[780px]"
        >
          <div className="absolute inset-0 rounded-full bg-[radial-gradient(circle_at_35%_35%,rgba(217,119,87,0.14),rgba(212,149,63,0.08)_46%,transparent_72%)] blur-3xl" />
          <div className="absolute inset-20 rounded-full border border-[#d97757]/[0.11]" />
          <div className="absolute inset-40 rounded-full border border-[#c98a3e]/[0.12] border-dashed" />
        </motion.div>
      </div>

      {/* Top Native Title Bar (Minimalist: Back + Year & Stepper) */}
      <header className="relative z-40 h-[52px] shrink-0 flex items-center justify-between gap-3 px-4 drag-region bg-[#faf6ef]/85 backdrop-blur-xl border-b border-[#e6ddd0]">
        <div className="flex items-center gap-2.5 no-drag shrink-0">
          {!onBack && <TrafficLights />}
          {onBack && (
            <button
              type="button"
              onClick={onBack}
              title="返回主界面 (Esc)"
              className="inline-flex items-center gap-1 h-7 px-2.5 rounded-full bg-[#fffdf8] hover:bg-[#f2eae0] border border-[#dfd4c4] text-[12px] font-medium text-[#4a4239] hover:text-[#1f1b16] transition cursor-pointer shadow-2xs"
            >
              <ArrowLeft className="w-3.5 h-3.5" />
              <span>返回</span>
            </button>
          )}
          <span className="text-[12.5px] font-semibold tracking-wide text-[#1f1b16] ml-0.5">拾光</span>
          {!isRealData && (
            <span className="hidden sm:inline-block px-2 py-0.5 rounded-full text-[10.5px] border border-[#e3d9ca] bg-[#fffdf8] text-[#7a6f63]">
              演示数据
            </span>
          )}
        </div>

        {/* Center Flat Year Switcher */}
        {years.length > 0 && (
          <nav
            aria-label="年度切换"
            className="no-drag flex items-center gap-0.5 p-1 rounded-full bg-[#efe7da]/90 border border-[#e3d9ca] shadow-2xs overflow-x-auto no-scrollbar max-w-[60vw]"
          >
            {years.map((y) => {
              const active = selectedYear === y;
              return (
                <button
                  key={y}
                  type="button"
                  onClick={() => onSelectYear(y)}
                  className={`relative px-3 py-1 rounded-full text-[12px] tabular-nums transition-colors cursor-pointer whitespace-nowrap ${
                    active ? "text-[#fffdf8] font-medium" : "text-[#6e655b] hover:text-[#1f1b16]"
                  }`}
                >
                  {active && (
                    <motion.span
                      layoutId="glimmerYearCapsule"
                      transition={{ type: "spring", stiffness: 380, damping: 32 }}
                      className="absolute inset-0 rounded-full bg-[#d97757] shadow-xs"
                    />
                  )}
                  <span className="relative z-10">{y} 年</span>
                </button>
              );
            })}
          </nav>
        )}

        <div className="flex items-center gap-2 no-drag shrink-0">
          <div className="flex items-center gap-0.5 rounded-full bg-[#fffdf8] border border-[#e3d9ca] p-0.5 shadow-2xs">
            <button
              type="button"
              onClick={() => stepChapter(-1)}
              className="p-1 rounded-full text-[#6e655b] hover:text-[#1f1b16] hover:bg-[#f2eae0] transition cursor-pointer"
              title="上一视图"
            >
              <ChevronLeft className="w-3.5 h-3.5" />
            </button>
            <span className="text-[11px] font-mono text-[#5c5248] px-1.5 tabular-nums">
              {String(activeChapter + 1).padStart(2, "0")} / {String(CHAPTERS.length).padStart(2, "0")}
            </span>
            <button
              type="button"
              onClick={() => stepChapter(1)}
              className="p-1 rounded-full text-[#6e655b] hover:text-[#1f1b16] hover:bg-[#f2eae0] transition cursor-pointer"
              title="下一视图"
            >
              <ChevronRight className="w-3.5 h-3.5" />
            </button>
          </div>
        </div>
      </header>

      {/* Single-Screen In-Place Morphing Stage */}
      <main onWheel={handleStageWheel} className="relative z-10 flex-1 min-h-0 w-full overflow-hidden">
        <AnimatePresence mode="popLayout" custom={direction} initial={false}>
          <motion.div
            key={activeChapter}
            custom={direction}
            variants={STAGE_VARIANTS}
            initial="enter"
            animate="center"
            exit="exit"
            data-allow-scroll="true"
            className="absolute inset-0 w-full h-full overflow-y-auto thin-scroll"
          >
            {/* ============================================================
                VIEW 01 — 全景启幕
               ============================================================ */}
            {activeChapter === 0 && (
              <div className="min-h-full w-full max-w-5xl mx-auto px-8 py-6 flex flex-col items-center justify-center text-center">
                <div className="inline-flex items-center gap-2 px-3.5 py-1 rounded-full border border-[#e4d9c9] bg-[#fffdf8]/90 text-[11px] font-mono tracking-[0.2em] text-[#c86240] uppercase mb-5 shadow-2xs">
                  <span className="w-1.5 h-1.5 rounded-full bg-[#d97757]" />
                  <span>01 / ANNUAL OVERVIEW · {data.year}</span>
                </div>

                <div
                  className="text-[88px] sm:text-[124px] font-semibold tracking-[-0.05em] leading-[0.9] text-[#1f1b16]"
                  style={{ fontFamily: SERIF_FONT }}
                >
                  <KineticNumber value={data.total} duration={1.15} />
                </div>
                <div className="mt-4 text-[14.5px] tracking-[0.1em] text-[#6e655b]">
                  条协作回响贯穿了你的 {data.year} 年（{data.firstDate} — {data.lastDate}）
                </div>

                {/* Sent vs Received Warm Terracotta Beam */}
                <div className="mt-7 w-full max-w-xl mx-auto">
                  <div className="flex justify-between text-[12px] text-[#6e655b] mb-2 tabular-nums">
                    <span>
                      你主动发出 · {data.sent.toLocaleString()} 条 ({Math.round((data.sent / Math.max(1, data.total)) * 100)}%)
                    </span>
                    <span>收到回应 · {data.received.toLocaleString()} 条</span>
                  </div>
                  <div className="h-2.5 rounded-full bg-[#ebe2d5] overflow-hidden flex">
                    <motion.div
                      initial={{ width: 0 }}
                      animate={{ width: `${Math.round((data.sent / Math.max(1, data.total)) * 100)}%` }}
                      transition={{ duration: 0.85, ease: [0.16, 1, 0.3, 1], delay: 0.1 }}
                      className="h-full bg-gradient-to-r from-[#d97757] via-[#df8e5e] to-[#d4953f]"
                    />
                  </div>
                </div>

                {/* 4-column surgical warm ivory telemetry strip */}
                <div className="mt-8 grid grid-cols-2 sm:grid-cols-4 gap-3 w-full max-w-3xl mx-auto">
                  {[
                    { label: "累计键入字数", value: data.chars, suffix: "", sub: `约 ${Math.max(1, Math.round(data.chars / 60000))} 本中篇著作`, accent: "#d97757" },
                    { label: "全年活跃天数", value: data.activeDays, suffix: " 天", sub: `年度覆盖 ${Math.min(100, Math.round((data.activeDays / 365) * 100))}%`, accent: "#3d7a68" },
                    { label: "连接会话通道", value: data.chatCount, suffix: " 个", sub: `单聊 ${data.dmCount} · 群聊 ${data.groupCount}`, accent: "#4b6e8c" },
                    { label: "活跃日均信号", value: Math.round(data.total / Math.max(1, data.activeDays)), suffix: " 条", sub: `最长连续 ${data.streakDays} 天`, accent: "#c98a3e" },
                  ].map((m, idx) => (
                    <motion.div
                      key={m.label}
                      initial={{ opacity: 0, y: 14 }}
                      animate={{ opacity: 1, y: 0 }}
                      transition={{ duration: 0.42, delay: 0.08 + idx * 0.05, ease: [0.16, 1, 0.3, 1] }}
                      className="rounded-2xl border border-[#e6ddd0] bg-[#fffdf8]/95 px-4 py-4 text-left shadow-[0_6px_22px_rgba(92,68,42,0.04)]"
                    >
                      <div className="text-[11px] text-[#8e8275] mb-1">{m.label}</div>
                      <div className="text-[22px] font-semibold text-[#1f1b16]">
                        <KineticNumber value={m.value} duration={1.05} suffix={m.suffix} />
                      </div>
                      <div className="text-[11px] mt-1 font-medium" style={{ color: m.accent }}>
                        {m.sub}
                      </div>
                    </motion.div>
                  ))}
                </div>
              </div>
            )}

            {/* ============================================================
                VIEW 02 — 时间光谱 (24h 表盘 + 7×24 星期热力穿透)
               ============================================================ */}
            {activeChapter === 1 && (
              <div className="min-h-full w-full max-w-6xl mx-auto px-8 py-6 flex flex-col justify-center">
                <div className="mb-6 flex flex-wrap items-end justify-between gap-4">
                  <div>
                    <div className="text-[11px] font-mono tracking-[0.22em] text-[#c86240] mb-1">02 / CIRCADIAN & HEATMAP</div>
                    <h2 className="text-[30px] font-semibold tracking-[-0.02em] text-[#1f1b16]" style={{ fontFamily: SERIF_FONT }}>
                      24h 节律与 7×24 星期热力穿透
                    </h2>
                  </div>
                  <p className="text-[13px] text-[#6e655b] max-w-md">
                    能量峰值落于 <strong className="text-[#c86240]">{String(data.peakHour).padStart(2, "0")}:00</strong>；
                    悬停或点击任意刻度与热力格即可穿透查看精确分布。
                  </p>
                </div>

                <div className="grid grid-cols-1 lg:grid-cols-12 gap-5 items-stretch">
                  <motion.div
                    initial={{ opacity: 0, y: 12 }}
                    animate={{ opacity: 1, y: 0 }}
                    transition={{ duration: 0.38 }}
                    className="lg:col-span-5 rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-6 flex flex-col items-center justify-between shadow-[0_10px_30px_rgba(92,68,42,0.05)]"
                  >
                    <div className="w-full flex items-center justify-between text-[11px] font-mono text-[#8e8275]">
                      <span>24H RADIAL SPECTRUM</span>
                      <span className="text-[#c86240] font-sans font-medium">{hourPhaseLabel(hoverHour)}</span>
                    </div>

                    <div className="relative w-[240px] h-[240px] my-2 flex items-center justify-center">
                      <svg viewBox="0 0 280 280" className="w-full h-full overflow-visible">
                        <motion.circle
                          cx="140"
                          cy="140"
                          r="60"
                          fill="none"
                          stroke="rgba(217,119,87,0.28)"
                          strokeWidth="1.2"
                          initial={{ pathLength: 0 }}
                          animate={{ pathLength: 1 }}
                          transition={{ duration: 0.75, ease: [0.16, 1, 0.3, 1] }}
                        />
                        {data.hours.map((cnt, h) => {
                          const angle = (h / 24) * Math.PI * 2 - Math.PI / 2;
                          const norm = cnt / maxHourVal;
                          const r1 = 66;
                          const r2 = 74 + norm * 52;
                          const x1 = 140 + Math.cos(angle) * r1;
                          const y1 = 140 + Math.sin(angle) * r1;
                          const x2 = 140 + Math.cos(angle) * r2;
                          const y2 = 140 + Math.sin(angle) * r2;
                          const isActive = h === hoverHour;
                          const isNight = h >= 22 || h <= 5;
                          return (
                            <g
                              key={h}
                              onMouseEnter={() => {
                                setHoverHour(h);
                                setFocusCell((prev) => ({ ...prev, hour: h }));
                              }}
                              className="cursor-pointer"
                            >
                              <line
                                x1={x1}
                                y1={y1}
                                x2={x2}
                                y2={y2}
                                stroke={isActive ? "#1f1b16" : isNight ? "#6b5b8e" : norm > 0.72 ? "#c85a38" : "#d97757"}
                                strokeOpacity={isActive ? 1 : 0.28 + norm * 0.72}
                                strokeWidth={isActive ? 5.5 : 3.6}
                                strokeLinecap="round"
                                style={{ transition: "all 160ms ease" }}
                              />
                            </g>
                          );
                        })}
                      </svg>

                      <div className="absolute inset-0 flex flex-col items-center justify-center pointer-events-none">
                        <div className="text-[11px] font-mono text-[#8e8275]">{String(hoverHour).padStart(2, "0")}:00</div>
                        <div className="text-[22px] font-semibold text-[#1f1b16] tabular-nums mt-0.5">
                          {(data.hours[hoverHour] || 0).toLocaleString()}
                        </div>
                        <div className="text-[10.5px] text-[#c86240] mt-0.5 tabular-nums">
                          占全天 {(((data.hours[hoverHour] || 0) / totalHourSum) * 100).toFixed(1)}%
                        </div>
                      </div>
                    </div>

                    <div className="w-full grid grid-cols-3 gap-2 pt-3.5 border-t border-[#eee5d8] text-[11.5px] text-[#5c5248]">
                      <div className="flex items-center gap-1.5">
                        <Sun className="w-3.5 h-3.5 text-[#d4953f] shrink-0" />
                        <span>最早 {data.earliestTime}</span>
                      </div>
                      <div className="flex items-center justify-center gap-1.5">
                        <Moon className="w-3.5 h-3.5 text-[#6b5b8e] shrink-0" />
                        <span>最晚 {data.latestTime}</span>
                      </div>
                      <div className="flex items-center justify-end gap-1.5">
                        <Zap className="w-3.5 h-3.5 text-[#d97757] shrink-0" />
                        <span>夜航 {data.nightCount.toLocaleString()}</span>
                      </div>
                    </div>
                  </motion.div>

                  <motion.div
                    initial={{ opacity: 0, y: 14 }}
                    animate={{ opacity: 1, y: 0 }}
                    transition={{ duration: 0.42, delay: 0.06 }}
                    className="lg:col-span-7 rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-6 flex flex-col justify-between shadow-[0_10px_30px_rgba(92,68,42,0.05)]"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2 mb-3">
                      <span className="text-[11px] font-mono text-[#8e8275]">7 × 24 WEEKDAY × HOUR MATRIX</span>
                      <div className="px-3 py-1 rounded-full bg-[#fbece5] border border-[#f2d0c1] text-[11.5px] text-[#a54b2c] tabular-nums">
                        {WEEKDAYS_ZH[focusCell.day]} {String(focusCell.hour).padStart(2, "0")}:00 ·{" "}
                        <strong>{focusCellVal.toLocaleString()}</strong> 条（占{WEEKDAYS_ZH[focusCell.day]}{" "}
                        {((focusCellVal / focusDayTotal) * 100).toFixed(1)}%）
                      </div>
                    </div>

                    <div className="space-y-1.5 my-1">
                      <div className="grid grid-cols-[36px_1fr] items-center gap-2 text-[9.5px] font-mono text-[#9a8f82]">
                        <span />
                        <div className="grid grid-cols-24 gap-[3px]">
                          {Array.from({ length: 24 }, (_, h) => (
                            <span key={h} className="text-center">
                              {h % 3 === 0 ? String(h).padStart(2, "0") : ""}
                            </span>
                          ))}
                        </div>
                      </div>
                      {WEEKDAYS_ZH.map((wdLabel, dIdx) => (
                        <div key={wdLabel} className="grid grid-cols-[36px_1fr] items-center gap-2">
                          <span className={`text-[11px] ${dIdx >= 5 ? "text-[#3d7a68] font-medium" : "text-[#6e655b]"}`}>{wdLabel}</span>
                          <div className="grid grid-cols-24 gap-[3px]">
                            {Array.from({ length: 24 }, (_, h) => {
                              const val = data.hourDayGrid[dIdx]?.[h] ?? 0;
                              const ratio = val / maxGridCell;
                              const isFocused = focusCell.day === dIdx && focusCell.hour === h;
                              const bg =
                                ratio === 0
                                  ? "#f1e9dd"
                                  : ratio > 0.78
                                    ? "#bf4e2c"
                                    : ratio > 0.5
                                      ? `rgba(217,119,87,${0.62 + ratio * 0.35})`
                                      : `rgba(212,149,63,${0.2 + ratio * 0.75})`;
                              return (
                                <button
                                  key={h}
                                  type="button"
                                  onMouseEnter={() => {
                                    setFocusCell({ day: dIdx, hour: h });
                                    setHoverHour(h);
                                  }}
                                  onClick={() => {
                                    setFocusCell({ day: dIdx, hour: h });
                                    setHoverHour(h);
                                  }}
                                  style={{ background: bg }}
                                  className={`h-[21px] rounded-[4px] transition-transform cursor-pointer ${
                                    isFocused ? "ring-2 ring-[#1f1b16] scale-110 z-10" : "hover:scale-105"
                                  }`}
                                  title={`${wdLabel} ${String(h).padStart(2, "0")}:00 · ${val.toLocaleString()} 条`}
                                />
                              );
                            })}
                          </div>
                        </div>
                      ))}
                    </div>

                    <div className="pt-3.5 mt-3 border-t border-[#eee5d8]">
                      <div className="flex justify-between text-xs text-[#6e655b] mb-1.5 tabular-nums">
                        <span>工作日（周一至周五）· {workdaySum.toLocaleString()} 条 ({workdayPct}%)</span>
                        <span>周末（周六至周日）· {weekendSum.toLocaleString()} 条 ({100 - workdayPct}%)</span>
                      </div>
                      <div className="h-2 rounded-full bg-[#dce9e3] overflow-hidden">
                        <div className="h-full bg-gradient-to-r from-[#d97757] to-[#d4953f]" style={{ width: `${workdayPct}%` }} />
                      </div>
                    </div>
                  </motion.div>
                </div>
              </div>
            )}

            {/* ============================================================
                VIEW 03 — 拾光波形与 365 天日历
               ============================================================ */}
            {activeChapter === 2 && (
              <div className="min-h-full w-full max-w-6xl mx-auto px-8 py-6 flex flex-col justify-center">
                <div className="mb-5 flex flex-wrap items-end justify-between gap-4">
                  <div>
                    <div className="text-[11px] font-mono tracking-[0.22em] text-[#c86240] mb-1">03 / TEMPORAL CONTINUUM</div>
                    <h2 className="text-[30px] font-semibold tracking-[-0.02em] text-[#1f1b16]" style={{ fontFamily: SERIF_FONT }}>
                      拾光波形与 365 天协作日历
                    </h2>
                  </div>
                  <div className="flex items-center gap-2 text-xs">
                    <button
                      type="button"
                      onClick={() => setCalendarMode("peak")}
                      className={`px-3 py-1 rounded-full border transition cursor-pointer ${
                        calendarMode === "peak"
                          ? "border-[#d97757] bg-[#fbece5] text-[#b44d2d] font-medium"
                          : "border-[#dfd4c4] bg-[#fffdf8] text-[#6e655b] hover:text-[#1f1b16]"
                      }`}
                    >
                      高亮巅峰单日
                    </button>
                    <button
                      type="button"
                      onClick={() => setCalendarMode("streak")}
                      className={`px-3 py-1 rounded-full border transition cursor-pointer ${
                        calendarMode === "streak"
                          ? "border-[#3d7a68] bg-[#e6f2ed] text-[#285e4e] font-medium"
                          : "border-[#dfd4c4] bg-[#fffdf8] text-[#6e655b] hover:text-[#1f1b16]"
                      }`}
                    >
                      高亮最长连线 ({data.streakDays}天)
                    </button>
                  </div>
                </div>

                <motion.div
                  initial={{ opacity: 0, y: 12 }}
                  animate={{ opacity: 1, y: 0 }}
                  transition={{ duration: 0.36 }}
                  className="rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-5 mb-4 shadow-[0_8px_26px_rgba(92,68,42,0.04)]"
                >
                  <div className="flex flex-wrap items-center justify-between gap-3 mb-2">
                    <span className="text-[11px] font-mono text-[#8e8275]">12-MONTH RIBBON · 点击任意月份穿透</span>
                    <div className="flex items-center gap-4 text-xs tabular-nums">
                      <span className="text-[#1f1b16] font-semibold">
                        {MONTHS_ZH[selectedMonth]}：{selectedMonthVal.toLocaleString()} 条
                      </span>
                      <span className="text-[#7a6f63]">占全年 {((selectedMonthVal / totalMonthSum) * 100).toFixed(1)}%</span>
                      <span className={selectedMonthDelta >= 0 ? "text-[#c86240] font-medium" : "text-[#3d7a68] font-medium"}>
                        较月均 {selectedMonthDelta >= 0 ? "+" : ""}
                        {selectedMonthDelta}%
                      </span>
                    </div>
                  </div>

                  <svg viewBox={`0 0 ${monthPath.w} ${monthPath.h}`} className="w-full h-[130px] overflow-visible">
                    <defs>
                      <linearGradient id="warmWaveGrad" x1="0" y1="0" x2="1" y2="0">
                        <stop offset="0%" stopColor="#d4953f" />
                        <stop offset="55%" stopColor="#d97757" />
                        <stop offset="100%" stopColor="#3d7a68" />
                      </linearGradient>
                      <linearGradient id="warmWaveFill" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="0%" stopColor="rgba(217,119,87,0.22)" />
                        <stop offset="100%" stopColor="rgba(217,119,87,0.0)" />
                      </linearGradient>
                    </defs>
                    <path d={monthPath.areaD} fill="url(#warmWaveFill)" />
                    <motion.path
                      d={monthPath.d}
                      fill="none"
                      stroke="url(#warmWaveGrad)"
                      strokeWidth="3"
                      strokeLinecap="round"
                      initial={{ pathLength: 0 }}
                      animate={{ pathLength: 1 }}
                      transition={{ duration: 0.75, ease: [0.16, 1, 0.3, 1] }}
                    />
                    {monthPath.pts.map((pt, i) => {
                      const isSel = i === selectedMonth;
                      const isPeak = i + 1 === data.peakMonth;
                      return (
                        <g key={i} onClick={() => setSelectedMonth(i)} className="cursor-pointer">
                          <circle cx={pt.x} cy={pt.y} r="14" fill="transparent" />
                          {isSel && <circle cx={pt.x} cy={pt.y} r="10" fill="rgba(217,119,87,0.18)" />}
                          <circle
                            cx={pt.x}
                            cy={pt.y}
                            r={isSel ? 6 : isPeak ? 5 : 3.5}
                            fill={isPeak ? "#3d7a68" : isSel ? "#1f1b16" : "#d97757"}
                            stroke="#fffdf8"
                            strokeWidth="2"
                          />
                          <text
                            x={pt.x}
                            y={monthPath.h + 4}
                            textAnchor="middle"
                            fill={isSel ? "#1f1b16" : isPeak ? "#2f6f5e" : "#8e8275"}
                            fontSize="11"
                            fontWeight={isSel ? 600 : 400}
                          >
                            {MONTHS_ZH[i]}
                          </text>
                        </g>
                      );
                    })}
                  </svg>
                </motion.div>

                <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
                  <motion.div
                    initial={{ opacity: 0, y: 14 }}
                    animate={{ opacity: 1, y: 0 }}
                    transition={{ duration: 0.4, delay: 0.06 }}
                    className="lg:col-span-8 rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-5 flex flex-col justify-between shadow-[0_8px_26px_rgba(92,68,42,0.04)]"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2 mb-3">
                      <div className="flex items-center gap-2 text-[11px] font-mono text-[#8e8275]">
                        <Calendar className="w-3.5 h-3.5 text-[#d97757]" />
                        <span>365-DAY CONTRIBUTION MATRIX</span>
                      </div>
                      <div className="text-xs text-[#b44d2d] font-mono font-medium tabular-nums">
                        {hoverCalDay ? `${hoverCalDay.date} · ${hoverCalDay.count.toLocaleString()} 条消息` : "悬停日期探测"}
                      </div>
                    </div>

                    <div className="overflow-x-auto pb-1 thin-scroll">
                      <div className="inline-grid grid-flow-col gap-[3px]" style={{ gridTemplateRows: "repeat(7, 11px)" }}>
                        {calendar.weeks.flatMap((col, wi) =>
                          col.map((cell, di) => {
                            const ratio = cell.count / calendar.maxDay;
                            const isPeakMark = calendarMode === "peak" && cell.date === highlightPeakDate;
                            const isInStreak =
                              calendarMode === "streak" &&
                              Boolean(data.streakStart && data.streakEnd && cell.date >= data.streakStart && cell.date <= data.streakEnd);
                            const bg = !cell.inYear
                              ? "transparent"
                              : cell.count === 0
                                ? "#efe7da"
                                : isPeakMark
                                  ? "#1f1b16"
                                  : isInStreak
                                    ? `rgba(61,122,104,${0.45 + ratio * 0.55})`
                                    : ratio > 0.72
                                      ? "#c14e2c"
                                      : `rgba(217,119,87,${0.2 + ratio * 0.75})`;
                            return (
                              <button
                                key={`${wi}-${di}`}
                                type="button"
                                disabled={!cell.inYear}
                                onMouseEnter={() => cell.inYear && setHoverCalDay({ date: cell.date, count: cell.count })}
                                onClick={() => cell.inYear && setHoverCalDay({ date: cell.date, count: cell.count })}
                                style={{ background: bg }}
                                className={`w-[11px] h-[11px] rounded-[2.5px] transition-transform ${
                                  isPeakMark ? "ring-2 ring-[#d97757] scale-125 z-10" : cell.inYear ? "hover:scale-125 cursor-pointer" : ""
                                }`}
                              />
                            );
                          }),
                        )}
                      </div>
                    </div>

                    <div className="mt-3 pt-3 border-t border-[#eee5d8] flex flex-wrap items-center justify-between gap-2 text-[11px] text-[#7a6f63]">
                      <span>
                        最长连线：{data.streakDays} 天{data.streakStart ? `（${data.streakStart} ~ ${data.streakEnd}）` : ""}
                      </span>
                      {data.burstCount > 0 && (
                        <span>
                          瞬时高燃：{data.burstCount} 条/分{data.burstAt ? `（${data.burstAt}）` : ""}
                        </span>
                      )}
                    </div>
                  </motion.div>

                  <motion.div
                    initial={{ opacity: 0, y: 16 }}
                    animate={{ opacity: 1, y: 0 }}
                    transition={{ duration: 0.42, delay: 0.1 }}
                    className="lg:col-span-4 rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-5 flex flex-col justify-between shadow-[0_8px_26px_rgba(92,68,42,0.04)]"
                  >
                    <div className="text-[11px] font-mono text-[#8e8275] mb-2">TOP 5 PEAK DAYS · 点击定位</div>
                    <div className="space-y-1.5 flex-1">
                      {data.peakDays.slice(0, 5).map((pd, i) => {
                        const active = calendarMode === "peak" && highlightPeakDate === pd.date;
                        return (
                          <button
                            key={pd.date + i}
                            type="button"
                            onClick={() => {
                              setCalendarMode("peak");
                              setHighlightPeakDate(pd.date);
                              setHoverCalDay({ date: pd.date, count: pd.count });
                            }}
                            className={`w-full px-3 py-1.5 rounded-xl border text-left flex items-center justify-between transition cursor-pointer ${
                              active
                                ? "border-[#d97757] bg-[#fbece5]"
                                : "border-[#ece3d6] bg-[#faf6ef]/70 hover:bg-[#f5ede0]"
                            }`}
                          >
                            <div>
                              <div className="text-[12px] font-mono font-medium text-[#1f1b16]">{pd.date}</div>
                              <div className="text-[10.5px] text-[#8e8275]">触达 {pd.chats || data.peakChats} 个会话</div>
                            </div>
                            <div className="text-right">
                              <div className="text-[13.5px] font-semibold text-[#c86240] tabular-nums">{pd.count.toLocaleString()}</div>
                              <div className="text-[10px] text-[#8e8275]">条</div>
                            </div>
                          </button>
                        );
                      })}
                    </div>
                  </motion.div>
                </div>
              </div>
            )}

            {/* ============================================================
                VIEW 04 — 引力网络 (Top 单聊 & 群组 + 12月曲线穿透)
               ============================================================ */}
            {activeChapter === 3 && (
              <div className="min-h-full w-full max-w-6xl mx-auto px-8 py-6 flex flex-col justify-center">
                <div className="mb-6 flex flex-wrap items-end justify-between gap-4">
                  <div>
                    <div className="text-[11px] font-mono tracking-[0.22em] text-[#c86240] mb-1">04 / GRAVITY NETWORK</div>
                    <h2 className="text-[30px] font-semibold tracking-[-0.02em] text-[#1f1b16]" style={{ fontFamily: SERIF_FONT }}>
                      核心单聊与群组引力穿透
                    </h2>
                  </div>

                  <div className="flex items-center gap-1 p-1 rounded-full bg-[#efe7da] border border-[#e3d9ca]">
                    {(
                      [
                        { id: "dm", label: `核心单聊 (${data.topContacts.length})` },
                        { id: "group", label: `活跃群组 (${data.topGroups.length})` },
                      ] as const
                    ).map((tab) => {
                      const active = networkTab === tab.id;
                      return (
                        <button
                          key={tab.id}
                          type="button"
                          onClick={() => {
                            setNetworkTab(tab.id);
                            setSelectedIdx(0);
                          }}
                          className={`relative px-4 py-1.5 rounded-full text-xs transition cursor-pointer ${
                            active ? "text-[#fffdf8] font-medium" : "text-[#6e655b] hover:text-[#1f1b16]"
                          }`}
                        >
                          {active && (
                            <motion.div
                              layoutId="warmGravityTab"
                              transition={{ type: "spring", stiffness: 380, damping: 30 }}
                              className="absolute inset-0 rounded-full bg-[#d97757]"
                            />
                          )}
                          <span className="relative z-10">{tab.label}</span>
                        </button>
                      );
                    })}
                  </div>
                </div>

                <div className="grid grid-cols-1 lg:grid-cols-12 gap-5">
                  <div
                    data-allow-scroll="true"
                    className="lg:col-span-5 flex flex-col gap-2 max-h-[430px] overflow-y-auto thin-scroll pr-1"
                  >
                    {networkItems.map((item, idx) => {
                      const active = idx === selectedIdx;
                      return (
                        <button
                          key={networkTab + item.name + idx}
                          type="button"
                          onClick={() => setSelectedIdx(idx)}
                          className="relative text-left rounded-2xl px-4 py-3.5 border border-[#e6ddd0] bg-[#fffdf8]/95 hover:bg-[#fdf7ee] transition cursor-pointer overflow-hidden shrink-0"
                        >
                          {active && (
                            <motion.div
                              layoutId="warmContactGlow"
                              transition={{ type: "spring", stiffness: 360, damping: 32 }}
                              className="absolute inset-0 rounded-2xl border border-[#d97757] bg-[#fbece5]/85"
                            />
                          )}
                          <div className="relative z-10 flex items-center justify-between gap-3">
                            <div className="flex items-center gap-3 min-w-0">
                              <span className={`font-mono text-xs w-5 ${active ? "text-[#c86240] font-semibold" : "text-[#9a8f82]"}`}>
                                {String(idx + 1).padStart(2, "0")}
                              </span>
                              <div className="min-w-0">
                                <div className="text-[14px] font-medium text-[#1f1b16] truncate">{item.name}</div>
                                <div className="text-[11px] text-[#7a6f63] mt-0.5">
                                  {item.daysLabel} {item.days} 天
                                </div>
                              </div>
                            </div>
                            <div className="text-right shrink-0">
                              <div className="text-[15.5px] font-semibold text-[#1f1b16] tabular-nums">{item.total.toLocaleString()}</div>
                              <div className="text-[10px] text-[#c86240]">条消息</div>
                            </div>
                          </div>
                        </button>
                      );
                    })}
                  </div>

                  <div className="lg:col-span-7 rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-7 flex flex-col justify-between min-h-[430px] shadow-[0_10px_30px_rgba(92,68,42,0.05)]">
                    <AnimatePresence mode="wait">
                      {activeEntity && (
                        <motion.div
                          key={networkTab + activeEntity.name}
                          initial={{ opacity: 0, y: 8 }}
                          animate={{ opacity: 1, y: 0 }}
                          exit={{ opacity: 0, y: -8 }}
                          transition={{ duration: 0.24, ease: [0.16, 1, 0.3, 1] }}
                          className="flex-1 flex flex-col justify-between"
                        >
                          <div className="flex items-start justify-between gap-4">
                            <div className="min-w-0">
                              <span className="inline-flex items-center gap-1.5 text-[11px] font-mono text-[#c86240] tracking-widest uppercase">
                                {networkTab === "group" ? <Users className="w-3.5 h-3.5" /> : <Flame className="w-3.5 h-3.5" />}
                                <span>RANK #{selectedIdx + 1} · {networkTab === "dm" ? "DIRECT CHANNEL" : "GROUP CHANNEL"}</span>
                              </span>
                              <h3 className="text-[28px] font-semibold text-[#1f1b16] mt-1 truncate" style={{ fontFamily: SERIF_FONT }}>
                                {activeEntity.name}
                              </h3>
                              <p className="text-[12.5px] text-[#6e655b] mt-1">
                                {activeEntity.daysLabel} <strong className="text-[#1f1b16]">{activeEntity.days}</strong> 天 · 活跃日均{" "}
                                <strong className="text-[#c86240]">
                                  {Math.max(1, Math.round(activeEntity.total / Math.max(1, activeEntity.days)))}
                                </strong>{" "}
                                条往来
                              </p>
                            </div>

                            {isRealData && hasId(activeEntity.chatIdx) && (
                              <button
                                type="button"
                                onClick={() => handleJump(activeEntity.chatIdx, "")}
                                className="px-3.5 py-2 rounded-full border border-[#d97757]/50 bg-[#fbece5] hover:bg-[#d97757] text-[#b44d2d] hover:text-white text-xs font-medium inline-flex items-center gap-1 shrink-0 transition cursor-pointer"
                              >
                                <span>穿透打开对话</span>
                                <ArrowUpRight className="w-3.5 h-3.5" />
                              </button>
                            )}
                          </div>

                          <div className="my-5">
                            <div className="flex justify-between text-xs text-[#6e655b] mb-2 tabular-nums">
                              <span>
                                你发出 · {activeEntity.sent.toLocaleString()} 条 ({Math.round((activeEntity.sent / Math.max(1, activeEntity.total)) * 100)}%)
                              </span>
                              <span>对方/群成员 · {activeEntity.received.toLocaleString()} 条</span>
                            </div>
                            <div className="h-2.5 rounded-full bg-[#ebe2d5] overflow-hidden">
                              <motion.div
                                initial={{ width: 0 }}
                                animate={{ width: `${Math.round((activeEntity.sent / Math.max(1, activeEntity.total)) * 100)}%` }}
                                transition={{ duration: 0.55, ease: [0.16, 1, 0.3, 1] }}
                                className="h-full bg-gradient-to-r from-[#d97757] to-[#d4953f]"
                              />
                            </div>
                          </div>

                          <div className="pt-4 border-t border-[#eee5d8]">
                            <div className="flex items-center justify-between text-[11px] font-mono text-[#8e8275] mb-3">
                              <span>12-MONTH TRAJECTORY</span>
                              <span>该通道各月互动曲线</span>
                            </div>
                            <div className="grid grid-cols-12 gap-2 items-end h-[108px]">
                              {activeEntity.monthly.map((mv, mi) => {
                                const pct = Math.max(6, Math.round((mv / entityMaxMonth) * 100));
                                const isTopM = mv === entityMaxMonth && mv > 0;
                                return (
                                  <div key={mi} className="h-full flex flex-col items-center justify-end gap-1 group">
                                    <span className="text-[9.5px] font-mono text-[#8e8275]/0 group-hover:text-[#c86240] transition tabular-nums">
                                      {mv}
                                    </span>
                                    <motion.div
                                      initial={{ height: 0 }}
                                      animate={{ height: `${pct}%` }}
                                      transition={{ duration: 0.44, delay: mi * 0.02 }}
                                      className={`w-full rounded-t-md ${
                                        isTopM
                                          ? "bg-gradient-to-t from-[#2f6f5e] to-[#4fa089]"
                                          : "bg-gradient-to-t from-[#d97757]/70 to-[#e8a07a] group-hover:from-[#c86240] group-hover:to-[#d97757]"
                                      }`}
                                    />
                                    <span className="text-[10px] text-[#8e8275]">{mi + 1}月</span>
                                  </div>
                                );
                              })}
                            </div>
                          </div>
                        </motion.div>
                      )}
                    </AnimatePresence>
                  </div>
                </div>
              </div>
            )}

            {/* ============================================================
                VIEW 05 — 介质构成与高频词汇穿透（纯多字词汇，排除单字）
               ============================================================ */}
            {activeChapter === 4 && (
              <div className="min-h-full w-full max-w-6xl mx-auto px-8 py-6 flex flex-col justify-center">
                <div className="mb-6 flex flex-wrap items-end justify-between gap-4">
                  <div>
                    <div className="text-[11px] font-mono tracking-[0.22em] text-[#c86240] mb-1">05 / MEDIA & LEXICON</div>
                    <h2 className="text-[30px] font-semibold tracking-[-0.02em] text-[#1f1b16]" style={{ fontFamily: SERIF_FONT }}>
                      介质构成与高频词汇穿透
                    </h2>
                  </div>
                  <span className="inline-flex items-center gap-1.5 text-xs text-[#b44d2d]">
                    <Search className="w-3.5 h-3.5" />
                    <span>点击任意词汇，穿透检索对应原始聊天记录</span>
                  </span>
                </div>

                <div className="grid grid-cols-1 lg:grid-cols-12 gap-5">
                  <motion.div
                    initial={{ opacity: 0, y: 12 }}
                    animate={{ opacity: 1, y: 0 }}
                    transition={{ duration: 0.36 }}
                    className="lg:col-span-5 rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-6 flex flex-col justify-between shadow-[0_10px_30px_rgba(92,68,42,0.05)]"
                  >
                    <div className="text-[11px] font-mono text-[#8e8275] mb-3.5">CONTENT MEDIUM DISTRIBUTION</div>

                    <div className="space-y-2.5">
                      {mediaItems.map((m) => {
                        const Icon = m.icon;
                        const active = m.key === selectedMediaKey;
                        return (
                          <button
                            key={m.key}
                            type="button"
                            onClick={() => setSelectedMediaKey(m.key)}
                            className={`w-full text-left p-3 rounded-2xl border transition cursor-pointer ${
                              active
                                ? "border-[#d97757] bg-[#fdf6ef]"
                                : "border-[#ece3d6] bg-[#faf6ef]/70 hover:bg-[#f5ede0]"
                            }`}
                          >
                            <div className="flex items-center justify-between text-xs mb-1.5">
                              <span className="inline-flex items-center gap-2 text-[#1f1b16] font-medium">
                                <Icon className="w-3.5 h-3.5" style={{ color: m.color }} />
                                <span>{m.label}</span>
                              </span>
                              <span className="tabular-nums text-[#5c5248]">
                                {m.total.toLocaleString()} <span className="text-[#8e8275]">({m.pct}%)</span>
                              </span>
                            </div>
                            <div className="h-1.5 rounded-full bg-[#ebe2d5] overflow-hidden">
                              <div className="h-full rounded-full" style={{ width: `${Math.max(3, m.pct)}%`, background: m.color }} />
                            </div>
                          </button>
                        );
                      })}
                    </div>

                    <div className="mt-4 pt-3.5 border-t border-[#eee5d8] text-xs text-[#6e655b]">
                      <div className="flex items-center justify-between">
                        <span>当前聚焦：{activeMedia.label}</span>
                        <span className="text-[#c86240] tabular-nums font-semibold">{activeMedia.total.toLocaleString()} 条</span>
                      </div>
                      {(activeMedia.key === "files" || activeMedia.key === "photos") && (
                        <div className="mt-1.5 flex justify-between text-[11.5px] text-[#8e8275] tabular-nums">
                          <span>我发出 {activeMedia.sent.toLocaleString()}</span>
                          <span>收到 {activeMedia.received.toLocaleString()}</span>
                        </div>
                      )}
                    </div>
                  </motion.div>

                  <motion.div
                    initial={{ opacity: 0, y: 14 }}
                    animate={{ opacity: 1, y: 0 }}
                    transition={{ duration: 0.4, delay: 0.06 }}
                    className="lg:col-span-7 rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-6 flex flex-col justify-between shadow-[0_10px_30px_rgba(92,68,42,0.05)]"
                  >
                    <div>
                      <div className="flex items-center justify-between text-[11px] font-mono text-[#8e8275] mb-3">
                        <span>HIGH-FREQUENCY VOCABULARY · CLICK TO DRILL DOWN</span>
                        <span>TOP {Math.min(16, data.keywords.length)}</span>
                      </div>

                      {data.keywords.length === 0 ? (
                        <div className="py-10 text-center text-xs text-[#8e8275]">暂无高频词汇统计</div>
                      ) : (
                        <div className="grid grid-cols-2 sm:grid-cols-4 gap-2">
                          {data.keywords.slice(0, 16).map((kw, i) => {
                            const ratio = Math.max(14, Math.round((kw.count / maxKeywordCount) * 100));
                            return (
                              <motion.button
                                key={kw.word + i}
                                type="button"
                                whileHover={{ y: -2, scale: 1.02 }}
                                whileTap={{ scale: 0.98 }}
                                onClick={() => void openKeywordDrilldown(kw.word, kw.count)}
                                className="group text-left p-2.5 rounded-2xl border border-[#ece3d6] hover:border-[#d97757] bg-[#faf6ef]/70 hover:bg-[#fbece5]/75 transition cursor-pointer"
                              >
                                <div className="flex items-baseline justify-between gap-1.5 mb-1">
                                  <span className="text-[15px] font-semibold text-[#1f1b16] group-hover:text-[#b44d2d] truncate">
                                    {kw.word}
                                  </span>
                                  <ArrowUpRight className="w-3 h-3 text-[#b5a99b] group-hover:text-[#c86240] shrink-0 transition" />
                                </div>
                                <div className="flex items-center justify-between text-[10.5px] font-mono text-[#8e8275] mb-1.5 tabular-nums">
                                  <span>#{String(i + 1).padStart(2, "0")}</span>
                                  <span>×{kw.count}</span>
                                </div>
                                <div className="h-[2.5px] rounded-full bg-[#e8dfd1] overflow-hidden">
                                  <div className="h-full bg-gradient-to-r from-[#d97757] to-[#d4953f]" style={{ width: `${ratio}%` }} />
                                </div>
                              </motion.button>
                            );
                          })}
                        </div>
                      )}
                    </div>

                    {data.quickReplies.length > 0 && (
                      <div className="mt-4 pt-3.5 border-t border-[#eee5d8]">
                        <div className="text-[11px] font-mono text-[#8e8275] mb-2">INSTANT SIGNATURES · 高频快捷回复</div>
                        <div className="flex flex-wrap gap-2">
                          {data.quickReplies.map((q) => (
                            <button
                              key={q.word}
                              type="button"
                              onClick={() => void openKeywordDrilldown(q.word, q.count)}
                              className="px-3 py-1 rounded-full border border-[#e3d9ca] hover:border-[#d97757] bg-[#faf6ef] hover:bg-[#fbece5] text-xs text-[#4a4138] inline-flex items-center gap-1.5 transition cursor-pointer"
                            >
                              <span>「{q.word}」</span>
                              <span className="text-[10.5px] font-mono text-[#c86240] tabular-nums">{q.count}</span>
                            </button>
                          ))}
                        </div>
                      </div>
                    )}
                  </motion.div>
                </div>
              </div>
            )}

            {/* ============================================================
                VIEW 06 — 语义透视 (Phase 3: 运营原型雷达 + 主题演化河 + 协作谱系)
               ============================================================ */}
            {activeChapter === 5 && (
              <SemanticChapter
                year={data.year}
                onJumpToChat={handleJump}
                onOpenKnowledge={onOpenKnowledge}
              />
            )}

            {/* ============================================================
                VIEW 07 — 拾光印记 (3D 暖金黑曜铭牌 + 四维遥测)
               ============================================================ */}
            {activeChapter === 6 && (
              <div className="min-h-full w-full max-w-5xl mx-auto px-8 py-6 flex flex-col items-center justify-center">
                <div className="text-[11px] font-mono tracking-[0.22em] text-[#c86240] mb-6">07 / GLIMMER SIGNATURE</div>

                <div className="w-full grid grid-cols-1 lg:grid-cols-12 gap-8 items-center">
                  <div style={{ perspective: 1100 }} className="lg:col-span-7 flex justify-center">
                    <motion.div
                      ref={cardRef}
                      onMouseMove={(e) => {
                        const rect = cardRef.current?.getBoundingClientRect();
                        if (!rect) return;
                        mx.set((e.clientX - rect.left) / rect.width);
                        my.set((e.clientY - rect.top) / rect.height);
                      }}
                      onMouseLeave={() => {
                        mx.set(0.5);
                        my.set(0.5);
                      }}
                      style={{ rotateX: tiltX, rotateY: tiltY, transformStyle: "preserve-3d" }}
                      className="relative w-full max-w-[460px] rounded-[28px] border border-[#3d332a] bg-gradient-to-br from-[#2b231d] via-[#211b16] to-[#17120e] p-9 shadow-[0_28px_72px_rgba(45,30,16,0.28)] overflow-hidden text-[#faf6ef]"
                    >
                      <motion.div style={{ background: glareBg }} className="pointer-events-none absolute inset-0" />
                      <div className="relative z-10">
                        <div className="flex items-center justify-between text-[11px] font-mono text-[#c9b8a3] mb-7">
                          <span>{data.persona.code}</span>
                          <Sparkles className="w-4 h-4 text-[#e89b6e]" />
                        </div>
                        <div className="text-[12px] tracking-[0.18em] text-[#e89b6e] mb-2">企微拾光 · {data.year} 拾光印记</div>
                        <h3 className="text-[42px] font-semibold tracking-[-0.02em] text-[#fffdf8] mb-4" style={{ fontFamily: SERIF_FONT }}>
                          {data.persona.title}
                        </h3>
                        <p className="text-[13.5px] leading-relaxed text-[#cfc3b4] mb-7">{data.persona.subtitle}</p>
                        <div className="flex flex-wrap gap-2 pt-5 border-t border-white/10">
                          {data.persona.traits.map((t) => (
                            <span key={t} className="px-3 py-1 rounded-full bg-white/[0.08] text-[11.5px] text-[#f4ebe0]">
                              {t}
                            </span>
                          ))}
                        </div>
                      </div>
                    </motion.div>
                  </div>

                  <motion.div
                    initial={{ opacity: 0, x: 18 }}
                    animate={{ opacity: 1, x: 0 }}
                    transition={{ duration: 0.42, delay: 0.06 }}
                    className="lg:col-span-5 rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-7 space-y-5 shadow-[0_10px_30px_rgba(92,68,42,0.05)]"
                  >
                    <div className="text-[11px] font-mono text-[#8e8275]">DIMENSION SCORES</div>
                    {[
                      { label: "协作广度", val: data.persona.scores.breadth, color: "#d97757", desc: `${data.chatCount} 个会话通道` },
                      { label: "节律稳定", val: data.persona.scores.rhythm, color: "#3d7a68", desc: `活跃 ${data.activeDays} 天 · 连线 ${data.streakDays} 天` },
                      { label: "文档密度", val: data.persona.scores.artifacts, color: "#d4953f", desc: `流转 ${(data.media.files + data.media.inFiles).toLocaleString()} 份文件` },
                      { label: "深夜专注", val: data.persona.scores.nocturne, color: "#6b5b8e", desc: `最晚坐标 ${data.latestTime}` },
                    ].map((d) => (
                      <div key={d.label}>
                        <div className="flex items-baseline justify-between text-xs mb-1.5">
                          <span className="text-[#1f1b16] font-medium">{d.label}</span>
                          <span className="text-[#8e8275] text-[11px]">{d.desc}</span>
                          <span className="font-mono font-semibold text-[#c86240] tabular-nums">{d.val}</span>
                        </div>
                        <div className="h-2 rounded-full bg-[#ebe2d5] overflow-hidden">
                          <motion.div
                            initial={{ width: 0 }}
                            animate={{ width: `${d.val}%` }}
                            transition={{ duration: 0.75, ease: [0.16, 1, 0.3, 1] }}
                            className="h-full rounded-full"
                            style={{ background: d.color }}
                          />
                        </div>
                      </div>
                    ))}

                    <div className="pt-4 border-t border-[#eee5d8] flex items-center justify-end">
                      <button
                        type="button"
                        onClick={() => goToChapter(0, 1)}
                        className="px-3.5 py-1.5 rounded-full border border-[#dfd4c4] hover:border-[#d97757] bg-[#faf6ef] hover:bg-[#fbece5] text-xs text-[#4a4138] hover:text-[#b44d2d] inline-flex items-center gap-1.5 transition cursor-pointer"
                      >
                        <ArrowUp className="w-3.5 h-3.5" />
                        <span>回到全景</span>
                      </button>
                    </div>
                  </motion.div>
                </div>
              </div>
            )}
          </motion.div>
        </AnimatePresence>
      </main>

      {/* Warm Editorial Data Penetration Drawer (词汇消息穿透抽屉) */}
      <AnimatePresence>
        {drilldown && (
          <>
            <motion.div
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              onClick={closeDrilldown}
              className="fixed inset-0 z-40 bg-[#1f1b16]/30 backdrop-blur-[2px]"
            />
            <motion.aside
              initial={{ x: "100%" }}
              animate={{ x: 0 }}
              exit={{ x: "100%" }}
              transition={{ type: "spring", stiffness: 340, damping: 32 }}
              className="fixed top-[52px] right-0 bottom-0 w-[440px] max-w-[92vw] z-50 bg-[#fffdf8]/98 border-l border-[#e3d9ca] backdrop-blur-2xl flex flex-col shadow-2xl"
            >
              <div className="px-5 py-4 border-b border-[#ece3d6] flex items-center justify-between gap-3">
                <div className="min-w-0">
                  <div className="text-[10.5px] font-mono text-[#c86240] tracking-widest uppercase">
                    LEXICON DATA PENETRATION
                  </div>
                  <div className="text-[17px] font-semibold text-[#1f1b16] truncate mt-0.5">
                    「{drilldown.word}」{" "}
                    <span className="text-xs font-normal text-[#8e8275]">{data.year} 年出现 {drilldown.count} 次</span>
                  </div>
                </div>
                <button
                  type="button"
                  onClick={closeDrilldown}
                  className="p-1.5 rounded-full bg-[#f4ece0] hover:bg-[#ebe0cf] text-[#6e655b] hover:text-[#1f1b16] transition cursor-pointer"
                  title="关闭"
                >
                  <X className="w-4 h-4" />
                </button>
              </div>

              <div data-allow-scroll="true" className="flex-1 overflow-y-auto thin-scroll p-4 space-y-2.5">
                {drilldown.loading ? (
                  <div className="h-48 flex items-center justify-center gap-2 text-xs text-[#7a6f63]">
                    <Loader2 className="w-4 h-4 animate-spin text-[#d97757]" />
                    <span>正在穿透检索原始消息…</span>
                  </div>
                ) : drilldown.hits.length === 0 ? (
                  <div className="py-16 text-center text-xs text-[#8e8275]">
                    {data.year} 年归档中暂未检索到包含「{drilldown.word}」的聊天片段
                  </div>
                ) : (
                  drilldown.hits.map((hit, idx) => (
                    <button
                      key={`${hit.convLid}-${hit.msgLid}-${idx}`}
                      type="button"
                      onClick={() => {
                        if (isRealData) {
                          handleJump(hit.convLid, hit.msgLid);
                        }
                      }}
                      className={`w-full text-left p-3.5 rounded-2xl border border-[#ece3d6] bg-[#faf6ef]/70 transition ${
                        isRealData
                          ? "hover:border-[#d97757] hover:bg-[#fbece5]/70 cursor-pointer"
                          : "cursor-default"
                      }`}
                    >
                      <div className="flex items-baseline justify-between gap-2 mb-1.5">
                        <span className="text-[13px] font-semibold text-[#b44d2d] truncate">{hit.title}</span>
                        <span className="text-[10.5px] font-mono text-[#8e8275] shrink-0 tabular-nums">{hit.timeText}</span>
                      </div>
                      <p className="text-[12.5px] leading-relaxed text-[#3a332b] break-words line-clamp-3">
                        {hit.sender ? <span className="text-[#8e8275] mr-1">{hit.sender}:</span> : null}
                        {hit.text}
                      </p>
                      {isRealData && (
                        <div className="mt-2 inline-flex items-center gap-1 text-[11px] text-[#c86240] font-medium">
                          <span>定位至主窗口原消息</span>
                          <ArrowUpRight className="w-3 h-3" />
                        </div>
                      )}
                    </button>
                  ))
                )}
              </div>

              <div className="px-5 py-3 border-t border-[#ece3d6] text-[11px] text-[#8e8275]">
                <span>{isRealData ? "点击条目定位至主窗口原消息" : "演示数据 · 同步后可直达原消息"}</span>
              </div>
            </motion.aside>
          </>
        )}
      </AnimatePresence>
    </div>
  );
}
