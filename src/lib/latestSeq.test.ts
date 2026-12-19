import { describe, expect, test } from "bun:test";
import { createLatestSeq } from "./latestSeq";

describe("createLatestSeq", () => {
  test("keeps only the newest issued ticket current", () => {
    const seq = createLatestSeq();
    const first = seq.next();
    expect(first.isCurrent()).toBe(true);

    const second = seq.next();
    expect(first.isCurrent()).toBe(false);
    expect(second.isCurrent()).toBe(true);
  });

  test("allows snapshot pagination under the same generation and invalidates on supersede", () => {
    const seq = createLatestSeq();
    const page1 = seq.next();
    const loadMore = seq.snapshot();
    expect(page1.isCurrent()).toBe(true);
    expect(loadMore.isCurrent()).toBe(true);

    seq.invalidate();
    expect(page1.isCurrent()).toBe(false);
    expect(loadMore.isCurrent()).toBe(false);
  });
});
