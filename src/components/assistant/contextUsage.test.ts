import { describe, expect, test } from "bun:test";

import {
  computeTokensPerSecond,
  formatContextTokenCount,
  formatTokensPerSecond,
} from "./ContextUsageIndicator";

describe("ContextUsageIndicator helpers", () => {
  test("formatContextTokenCount formats small, K, and M token counts", () => {
    expect(formatContextTokenCount(null)).toBe("—");
    expect(formatContextTokenCount(850)).toBe("850");
    expect(formatContextTokenCount(18400)).toBe("18.4K");
    expect(formatContextTokenCount(98000)).toBe("98K");
    expect(formatContextTokenCount(1_250_000)).toBe("1.3M");
  });

  test("formatTokensPerSecond computes clean tok/s and guards very short intervals", () => {
    expect(computeTokensPerSecond(null)).toBe(null);
    expect(formatTokensPerSecond({ outputTokens: 10, elapsedMs: 100 })).toBe(null);
    expect(formatTokensPerSecond({ outputTokens: 0, elapsedMs: 1000 })).toBe(null);
    expect(formatTokensPerSecond({ outputTokens: 120, elapsedMs: 2000 })).toBe("60.0 tok/s");
    expect(formatTokensPerSecond({ outputTokens: 1163, elapsedMs: 6000 })).toBe("193.8 tok/s");
  });
});
