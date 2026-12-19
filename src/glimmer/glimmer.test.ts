import { describe, expect, test } from "bun:test";
import {
  buildYearCalendarGrid,
  constellationLayout,
  expandLayers,
  radarPoints,
  seriesPaths,
  streamLayers,
  wobblyCircle,
  yearRings,
} from "./charts";
import { capabilitySummary, fmtSecDuration, sourceMeta } from "./theme";

describe("glimmer v5 chart geometry & theme helpers", () => {
  test("computes streamLayers for multi-month and single-month series safely", () => {
    const multi = streamLayers(
      [
        [10, 20, 15, 5],
        [5, 10, 25, 30],
      ],
      600,
      200,
    );
    expect(multi.length).toBe(2);
    expect(multi[0].path.startsWith("M")).toBe(true);

    const single = streamLayers([[10], [30]], 600, 200);
    expect(single.length).toBe(2);
    expect(Math.round(single[0].thickness)).toBe(50);
  });

  test("computes 100% expandLayers, tree rings, radar points and constellation layout", () => {
    const exp = expandLayers(
      [
        [40, 30, 20],
        [60, 70, 80],
      ],
      400,
      160,
    );
    expect(exp.length).toBe(2);
    expect(exp[0].path.startsWith("M")).toBe(true);

    const rings = yearRings([100, 200, 300], 30, 180);
    expect(rings.length).toBe(3);
    expect(Math.round(rings[2].r1)).toBe(180);
    expect(wobblyCircle(100, 1.5).startsWith("M")).toBe(true);

    const pts = radarPoints([80, 60, 40, 70, 90, 50], 100, 120, 120);
    expect(pts.split(" ").length).toBe(6);

    const sp = seriesPaths([10, 40, 20], 300, 100);
    expect(sp.line.startsWith("M")).toBe(true);

    const nodes = constellationLayout(
      [
        { uid: "self", weight: 100, isSelf: true },
        { uid: "a", weight: 80, dept: "审计管理处", isSelf: false },
        { uid: "b", weight: 40, dept: "信息中心", isSelf: false },
      ],
      50,
      150,
    );
    expect(nodes[0].x).toBe(0);
    expect(nodes[0].y).toBe(0);
    expect(Math.hypot(nodes[2].x, nodes[2].y)).toBeGreaterThan(Math.hypot(nodes[1].x, nodes[1].y));

    const cal = buildYearCalendarGrid("2026", { "2026-03-02": 42 });
    expect(cal.weeks.length).toBeGreaterThan(51);
    expect(cal.maxDay).toBe(42);
  });

  test("maps L3/L2/L1 capability and source badges accurately", () => {
    expect(capabilitySummary("semantic").badge).toBe("L3");
    expect(capabilitySummary("graph").badge).toBe("L2");
    expect(capabilitySummary("base").badge).toBe("L1");
    expect(sourceMeta("semantic").degraded).toBe(false);
    expect(sourceMeta("approx").label).toBe("词典近似");
    expect(fmtSecDuration(185)).toBe("3分");
  });
});
