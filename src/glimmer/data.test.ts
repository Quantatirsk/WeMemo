import { describe, expect, test } from "bun:test";

import type { GlimmerPayload, YearGlimmer } from "../mygo";
import { normalizeGlimmerPayload } from "./data";

function sampleYearGlimmer(): YearGlimmer {
  return {
    heat: [{ chatId: "1001", name: "林知夏", monthly: new Array<number>(12).fill(10), laugh: new Array<number>(12).fill(1) }],
    cloud: [{ word: "架构", count: 42 }],
    late: "23:55",
    nextAfter: "08:05",
    lateType: "text",
    firstSent: "08:00",
    early: "07:10",
    quick: [{ word: "收到", count: 66 }],
    dmRank: [{ chatId: "1001", name: "林知夏", total: 320, sent: 150, sharedDays: 90, monthly: new Array<number>(12).fill(25) }],
    peakChats: 12,
    peakHr: "22:00",
    peakHrN: 300,
    burstAt: "2026-03-10 22:15",
    burstN: 24,
    total: 1200,
    allDays: 365,
    count: 40,
    first: "2026-01-01",
    last: "2026-12-31",
    sent: 500,
    chars: 42000,
    active: 180,
    peak: [{ date: "2026-03-10", count: 88, chats: 12 }],
    streak: { days: 14, start: "2026-01-02", end: "2026-01-15" },
    hours: Array.from({ length: 24 }, (_, h) => (h === 22 ? 300 : 10)),
    months: Array.from({ length: 12 }, (_, m) => (m === 2 ? 400 : 50)),
    words: [
      { word: "架构", count: 42 },
      { word: "好", count: 99 }, // single-char should be filtered out
    ],
    faces: [{ word: "[微笑]", count: 15 }],
    night: 120,
    dm: 24,
    groups: 16,
    friends: [{ chatId: "1001", name: "林知夏", total: 320, sent: 150, sharedDays: 90, monthly: new Array<number>(12).fill(25) }],
    rooms: [{ chatId: "2001", name: "架构评审群", total: 480, sent: 180, activeDays: 110, monthly: new Array<number>(12).fill(40) }],
    text: 900,
    photos: 40,
    files: 25,
    emoji: 33,
    voice: 12,
    videos: 5,
    inFiles: 30,
    inPhotos: 55,
    allDM: 24,
    allRooms: 16,
    weekdays: [100, 200, 250, 220, 290, 80, 60],
    hourDayGrid: Array.from({ length: 7 }, () => new Array<number>(24).fill(2)),
    dayCalendar: { "2026-03-10": 88 },
  };
}

describe("normalizeGlimmerPayload (strongly typed YearGlimmer contract)", () => {
  test("falls back to demo dataset when payload has no real data", () => {
    const ds = normalizeGlimmerPayload({ hasRealData: false });
    expect(ds.isRealData).toBe(false);
    expect(ds.years.length).toBeGreaterThan(0);
  });

  test("normalizes strongly typed YearGlimmer without loss and sorts years descending", () => {
    const payload: GlimmerPayload = {
      hasRealData: true,
      stats: {
        version: 4,
        total: 1800,
        chats: 40,
        undated: 0,
        first: "2025-01-01",
        last: "2026-12-31",
        span: 730,
        links: true,
        years: {
          "2025": { ...sampleYearGlimmer(), total: 600 },
          "2026": sampleYearGlimmer(),
        },
      },
    };
    const ds = normalizeGlimmerPayload(payload);
    expect(ds.isRealData).toBe(true);
    expect(ds.years).toEqual(["2026", "2025"]);

    const y2026 = ds.byYear["2026"];
    expect(y2026.total).toBe(1200);
    expect(y2026.sent).toBe(500);
    expect(y2026.received).toBe(700);
    expect(y2026.peakHour).toBe(22);
    expect(y2026.peakMonth).toBe(3);
    expect(y2026.streakDays).toBe(14);
    expect(y2026.keywords).toEqual([{ word: "架构", count: 42 }]);
    expect(y2026.quickReplies).toEqual([{ word: "收到", count: 66 }]);
    expect(y2026.topContacts[0].name).toBe("林知夏");
    expect(y2026.topGroups[0].name).toBe("架构评审群");
    expect(y2026.persona.code).toBe("ARC-01 · NOCTURNE");
  });
});
