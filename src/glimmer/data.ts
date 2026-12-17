import type { GlimmerPayload, WordCount, YearGlimmer } from "../mygo";
import type { GlimmerDataset, GlimmerSnapshot, KeywordItem, PeakDay, PersonaArchetype, TopContact, TopGroup } from "./types";

function fixedLen(arr: number[] | null | undefined, expectedLen: number): number[] {
  if (!arr || arr.length === 0) return new Array<number>(expectedLen).fill(0);
  if (arr.length === expectedLen) return arr;
  return Array.from({ length: expectedLen }, (_, i) => arr[i] ?? 0);
}

function normalizeGrid7x24(grid: number[][] | null | undefined): number[][] {
  if (!grid || grid.length !== 7) {
    return Array.from({ length: 7 }, () => new Array<number>(24).fill(0));
  }
  return Array.from({ length: 7 }, (_, d) => fixedLen(grid[d], 24));
}

function filterWordCounts(items: WordCount[] | null | undefined): KeywordItem[] {
  if (!items || items.length === 0) return [];
  const out: KeywordItem[] = [];
  for (const row of items) {
    const word = (row.word || "").trim();
    if (word && Array.from(word).length >= 2 && row.count > 0) {
      out.push({ word, count: row.count });
    }
  }
  return out;
}

function clampScore(v: number): number {
  return Math.max(18, Math.min(99, Math.round(v)));
}

function derivePersona(snap: Omit<GlimmerSnapshot, "persona">): PersonaArchetype {
  const nightRatio = snap.total > 0 ? snap.nightCount / snap.total : 0;
  const fileTotal = snap.media.files + snap.media.inFiles;
  const fileRatio = snap.total > 0 ? fileTotal / snap.total : 0;
  const groupShare = snap.dmCount + snap.groupCount > 0 ? snap.groupCount / (snap.dmCount + snap.groupCount) : 0;

  const scores = {
    breadth: clampScore((snap.chatCount / 220) * 85 + 15),
    rhythm: clampScore((snap.activeDays / 300) * 82 + (snap.streakDays / 60) * 18),
    artifacts: clampScore(fileRatio * 900 + Math.min(40, fileTotal / 80)),
    nocturne: clampScore(nightRatio * 750 + Math.min(35, snap.nightCount / 140)),
  };

  if (nightRatio >= 0.08 || snap.peakHour >= 21 || snap.peakHour <= 1) {
    return {
      code: "ARC-01 · NOCTURNE",
      title: "星夜建筑师",
      subtitle: "当城市归于静默，你的信号依然在频道深处保持高精度脉动。",
      traits: ["深夜高频专注", `全年夜航 ${snap.nightCount.toLocaleString()} 次`, `最长连线 ${snap.streakDays} 天`],
      scores,
    };
  }
  if (fileRatio >= 0.05 || fileTotal >= 400) {
    return {
      code: "ARC-02 · ARTIFACT",
      title: "文档枢纽官",
      subtitle: "复杂方案、表格与报告在你手中流转成清晰有序的协作骨架。",
      traits: [`流转文件 ${fileTotal.toLocaleString()} 份`, `${snap.chars.toLocaleString()} 字输入`, "高密度信息交付"],
      scores,
    };
  }
  if (groupShare >= 0.45) {
    return {
      code: "ARC-03 · NEXUS",
      title: "多维协同引擎",
      subtitle: "横跨多个项目群组与业务条线，以极低延迟对齐每一次关键决策。",
      traits: [`活跃于 ${snap.groupCount} 个群组`, `单日最高触达 ${snap.peakChats} 个会话`, `峰值时点 ${snap.peakHour}:00`],
      scores,
    };
  }
  return {
    code: "ARC-04 · RESONANCE",
    title: "高频共振者",
    subtitle: "每一次及时回应都在悄然建立信任，让团队节奏始终同频在线。",
    traits: [`活跃 ${snap.activeDays} 天`, `最长连续 ${snap.streakDays} 天`, `全年 ${snap.total.toLocaleString()} 条消息`],
    scores,
  };
}

function mapYearGlimmer(year: string, rep: YearGlimmer): GlimmerSnapshot {
  const total = rep.total || 0;
  const sent = rep.sent || 0;
  const received = Math.max(0, total - sent);
  const hours = fixedLen(rep.hours, 24);
  const months = fixedLen(rep.months, 12);
  const weekdays = fixedLen(rep.weekdays, 7);
  const hourDayGrid = normalizeGrid7x24(rep.hourDayGrid);
  const dayCalendar: Record<string, number> = {};
  if (rep.dayCalendar) {
    for (const [k, v] of Object.entries(rep.dayCalendar)) {
      if (v > 0) dayCalendar[k] = v;
    }
  }

  let peakHour = 10;
  let peakHourVal = -1;
  hours.forEach((v, i) => {
    if (v > peakHourVal) {
      peakHourVal = v;
      peakHour = i;
    }
  });

  let peakMonth = 1;
  let peakMonthVal = -1;
  months.forEach((v, i) => {
    if (v > peakMonthVal) {
      peakMonthVal = v;
      peakMonth = i + 1;
    }
  });

  const streakDays = rep.streak?.days || 0;
  const streakStart = rep.streak?.start || "";
  const streakEnd = rep.streak?.end || "";

  const peakDays: PeakDay[] = (rep.peak || []).map((p) => ({
    date: p.date || "",
    count: p.count || 0,
    chats: p.chats || rep.peakChats || 0,
  }));
  const peakDay = peakDays[0] || { date: "", count: 0, chats: rep.peakChats || 0 };

  const dmSource = rep.dmRank && rep.dmRank.length > 0 ? rep.dmRank : rep.friends || [];
  const topContacts: TopContact[] = dmSource.map((item) => ({
    sharedDays: item.sharedDays || 0,
    total: item.total || 0,
    chatIdx: item.chatId || "",
    name: item.name || "联系人",
    sent: item.sent || 0,
    received: Math.max(0, (item.total || 0) - (item.sent || 0)),
    monthly: fixedLen(item.monthly, 12),
  }));

  const topGroups: TopGroup[] = (rep.rooms || []).map((item) => ({
    activeDays: item.activeDays || 0,
    sent: item.sent || 0,
    chatIdx: item.chatId || "",
    total: item.total || 0,
    name: item.name || "工作群",
    monthly: fixedLen(item.monthly, 12),
  }));

  const seenW = new Set<string>();
  const keywords: KeywordItem[] = [];
  for (const kw of [...filterWordCounts(rep.cloud), ...filterWordCounts(rep.words)]) {
    if (!seenW.has(kw.word)) {
      seenW.add(kw.word);
      keywords.push(kw);
    }
    if (keywords.length >= 16) break;
  }
  const quickReplies = filterWordCounts(rep.quick).slice(0, 6);

  const base: Omit<GlimmerSnapshot, "persona"> = {
    year,
    total,
    sent,
    received,
    chars: rep.chars || 0,
    activeDays: rep.active || 0,
    allDays: rep.allDays || 0,
    chatCount: rep.count || 0,
    dmCount: rep.dm || 0,
    groupCount: rep.groups || 0,
    firstDate: rep.first || `${year}-01-01`,
    lastDate: rep.last || `${year}-12-31`,
    streakDays,
    streakStart,
    streakEnd,
    hours,
    months,
    weekdays,
    hourDayGrid,
    dayCalendar,
    peakHour,
    peakMonth,
    nightCount: rep.night || 0,
    latestTime: rep.late || "23:42",
    earliestTime: rep.early || "07:18",
    burstAt: rep.burstAt || "",
    burstCount: rep.burstN || 0,
    peakDays,
    peakDay,
    peakChats: rep.peakChats || 0,
    topContacts,
    topGroups,
    keywords,
    quickReplies,
    media: {
      text: rep.text || 0,
      photos: rep.photos || 0,
      inPhotos: rep.inPhotos || 0,
      files: rep.files || 0,
      inFiles: rep.inFiles || 0,
      voice: rep.voice || 0,
      videos: rep.videos || 0,
      emoji: rep.emoji || 0,
    },
  };

  return { ...base, persona: derivePersona(base) };
}

function generateDemoCalendar(year: number, peakDays: PeakDay[], streakStart: string, streakEnd: string): Record<string, number> {
  const cal: Record<string, number> = {};
  const peakMap = new Map(peakDays.map((p) => [p.date, p.count]));
  const start = new Date(Date.UTC(year, 0, 1));
  const end = new Date(Date.UTC(year, 11, 16));
  let seed = 1337;
  const nextRand = () => {
    seed = (seed * 16807) % 2147483647;
    return (seed - 1) / 2147483646;
  };
  for (let d = new Date(start); d <= end; d.setUTCDate(d.getUTCDate() + 1)) {
    const key = d.toISOString().slice(0, 10);
    if (peakMap.has(key)) {
      cal[key] = peakMap.get(key)!;
      continue;
    }
    const wd = (d.getUTCDay() + 6) % 7;
    const isWeekend = wd >= 5;
    const inStreak = key >= streakStart && key <= streakEnd;
    if (isWeekend && !inStreak && nextRand() < 0.45) continue;
    const base = isWeekend ? 85 : 390;
    const wave = 0.72 + 0.48 * Math.sin((d.getUTCMonth() / 11) * Math.PI);
    const val = Math.max(18, Math.round(base * wave * (0.45 + nextRand() * 1.15) * (inStreak ? 1.25 : 1)));
    cal[key] = val;
  }
  return cal;
}

export function buildDemoDataset(): GlimmerDataset {
  const hours = [
    180, 95, 42, 18, 12, 24, 110, 460,
    2840, 8920, 12460, 10820, 4210, 6180, 11950, 13480,
    14210, 12890, 9640, 7420, 6120, 4890, 3140, 1120,
  ];
  const weekdayWeights = [0.185, 0.196, 0.204, 0.189, 0.158, 0.039, 0.029];
  const total = 138420;
  const weekdays = weekdayWeights.map((w) => Math.round(total * w));
  const hourDayGrid = weekdayWeights.map((w, d) =>
    hours.map((hv, h) => {
      const weekendShift = d >= 5 ? (h >= 19 || h <= 1 ? 1.5 : 0.65) : 1;
      const midweekBoost = d === 2 && h >= 14 && h <= 17 ? 1.25 : 1;
      return Math.round(hv * w * weekendShift * midweekBoost);
    }),
  );

  const peakDays: PeakDay[] = [
    { date: "2026-10-22", count: 1486, chats: 43 },
    { date: "2026-09-17", count: 1312, chats: 38 },
    { date: "2026-06-25", count: 1198, chats: 35 },
    { date: "2026-04-14", count: 1084, chats: 31 },
    { date: "2026-11-05", count: 1026, chats: 29 },
  ];

  const dayCalendar = generateDemoCalendar(2026, peakDays, "2026-09-02", "2026-10-18");

  const base: Omit<GlimmerSnapshot, "persona"> = {
    year: "2026",
    total,
    sent: 54680,
    received: 83740,
    chars: 1284900,
    activeDays: 312,
    allDays: 348,
    chatCount: 286,
    dmCount: 142,
    groupCount: 144,
    firstDate: "2026-01-02",
    lastDate: "2026-12-16",
    streakDays: 47,
    streakStart: "2026-09-02",
    streakEnd: "2026-10-18",
    hours,
    months: [9240, 7610, 11850, 12420, 11380, 13690, 12140, 10960, 13920, 14880, 12650, 7680],
    weekdays,
    hourDayGrid,
    dayCalendar,
    peakHour: 16,
    peakMonth: 10,
    nightCount: 4410,
    latestTime: "01:46",
    earliestTime: "06:54",
    burstAt: "2026-10-22 15:18",
    burstCount: 34,
    peakDays,
    peakDay: peakDays[0],
    peakChats: 43,
    topContacts: [
      { chatIdx: "1", name: "林知夏", total: 6842, sent: 3120, received: 3722, sharedDays: 218, monthly: [420, 380, 560, 610, 540, 690, 620, 510, 680, 740, 640, 452] },
      { chatIdx: "2", name: "周明远", total: 4916, sent: 2290, received: 2626, sharedDays: 184, monthly: [310, 290, 410, 460, 430, 480, 420, 390, 510, 540, 416, 260] },
      { chatIdx: "3", name: "陈思齐", total: 3654, sent: 1710, received: 1944, sharedDays: 149, monthly: [220, 180, 310, 340, 320, 360, 340, 290, 380, 410, 314, 190] },
      { chatIdx: "4", name: "沈若琳", total: 2890, sent: 1405, received: 1485, sharedDays: 121, monthly: [160, 140, 240, 270, 250, 290, 260, 230, 310, 340, 250, 150] },
      { chatIdx: "5", name: "陆景川", total: 2214, sent: 1060, received: 1154, sharedDays: 98, monthly: [110, 100, 190, 210, 180, 220, 200, 190, 240, 264, 190, 120] },
      { chatIdx: "6", name: "许清禾", total: 1860, sent: 910, received: 950, sharedDays: 84, monthly: [95, 85, 160, 175, 155, 185, 170, 160, 195, 210, 165, 105] },
    ],
    topGroups: [
      { chatIdx: "7", name: "数智化核心架构推进组", total: 18420, sent: 4210, activeDays: 246, monthly: [1120, 980, 1540, 1680, 1590, 1820, 1640, 1490, 1890, 2040, 1620, 1010] },
      { chatIdx: "8", name: "年度专项攻坚协同群", total: 14190, sent: 3180, activeDays: 198, monthly: [840, 720, 1210, 1320, 1180, 1410, 1290, 1160, 1480, 1590, 1240, 750] },
      { chatIdx: "9", name: "产品设计评审与体验坊", total: 9860, sent: 2640, activeDays: 162, monthly: [580, 510, 840, 920, 860, 990, 880, 790, 1010, 1090, 870, 520] },
      { chatIdx: "10", name: "数据治理与合规审计联席群", total: 7420, sent: 1920, activeDays: 138, monthly: [460, 390, 640, 690, 610, 740, 670, 620, 760, 820, 640, 380] },
      { chatIdx: "11", name: "基础设施与安全值守频道", total: 5640, sent: 1480, activeDays: 121, monthly: [340, 310, 490, 520, 480, 560, 510, 470, 580, 610, 490, 280] },
    ],
    keywords: [
      { word: "方案", count: 1420 },
      { word: "收到", count: 1286 },
      { word: "确认", count: 984 },
      { word: "推进", count: 876 },
      { word: "评审", count: 742 },
      { word: "对齐", count: 695 },
      { word: "数据", count: 648 },
      { word: "架构", count: 590 },
      { word: "上线", count: 542 },
      { word: "附件", count: 498 },
      { word: "复盘", count: 436 },
      { word: "搞定", count: 388 },
    ],
    quickReplies: [
      { word: "收到", count: 892 },
      { word: "好的", count: 648 },
      { word: "没问题", count: 412 },
      { word: "辛苦了", count: 365 },
      { word: "马上", count: 294 },
      { word: "搞定", count: 218 },
    ],
    media: {
      text: 98420,
      photos: 8420,
      inPhotos: 11220,
      files: 2940,
      inFiles: 3880,
      voice: 2140,
      videos: 1480,
      emoji: 9920,
    },
  };
  const snap: GlimmerSnapshot = { ...base, persona: derivePersona(base) };
  return { isRealData: false, years: ["2026"], byYear: { "2026": snap } };
}

export function normalizeGlimmerPayload(payload: GlimmerPayload | null | undefined): GlimmerDataset {
  if (!payload || !payload.hasRealData || !payload.stats || !payload.stats.years) {
    return buildDemoDataset();
  }
  const entries = Object.entries(payload.stats.years);
  if (entries.length === 0) {
    return buildDemoDataset();
  }
  const byYear: Record<string, GlimmerSnapshot> = {};
  const years: string[] = [];
  for (const [yr, rep] of entries) {
    if (rep) {
      byYear[yr] = mapYearGlimmer(yr, rep);
      years.push(yr);
    }
  }
  if (years.length === 0) return buildDemoDataset();
  years.sort((a, b) => Number(b) - Number(a));
  return { isRealData: true, years, byYear };
}
