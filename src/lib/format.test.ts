import { describe, expect, test } from "bun:test";
import { formatDividerTime, formatHoverTime } from "./format";

describe("formatDividerTime and formatHoverTime", () => {
  test("always preserves month and day for historical dividers even when previous message is on the same date", () => {
    const now = new Date();
    const curYear = now.getUTCFullYear();
    // Pick a fixed historical date in a previous month (or previous year if Jan 1-2)
    const targetYear = now.getUTCMonth() >= 2 ? curYear : curYear - 1;
    const msg1 = Math.floor(Date.UTC(targetYear, 0, 15, 8, 23, 0) / 1000); // 16:23 BJT
    const msg2 = Math.floor(Date.UTC(targetYear, 0, 15, 8, 35, 0) / 1000); // 16:35 BJT on same day

    const d1 = formatDividerTime(msg1);
    const d2 = formatDividerTime(msg2);
    expect(d1).toContain("1月15日 16:23");
    expect(d2).toContain("1月15日 16:35");
  });

  test("includes explicit year prefix for messages from earlier years", () => {
    const oldTs = Math.floor(Date.UTC(2023, 6, 27, 8, 24, 0) / 1000); // 2023-07-27 16:24 BJT
    expect(formatDividerTime(oldTs)).toBe("2023年7月27日 16:24");
    expect(formatHoverTime(oldTs)).toBe("2023年7月27日 16:24");
  });
});
