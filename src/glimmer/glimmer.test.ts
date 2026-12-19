import { describe, expect, test } from "bun:test";
import {
  buildYearCalendarGrid,
  constellationLayout,
  expandLayers,
  radarPoints,
  seriesPaths,
  streamLayers,
  wobblyCircle,
  wordCloudLayout,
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
    expect(sourceMeta("approx").label).toBe("关键词估算");
    expect(fmtSecDuration(185)).toBe("3分");
  });

  test("places word cloud radially from largest centered word outward without overlaps", () => {
    const sample = [
      "审计", "李处", "主任", "问题", "项目", "郭处", "系统", "资料",
      "三峡", "工作", "集团", "公司", "中心", "会议", "管理", "领导", "提供",
      "单位", "报告", "文件", "联系", "意见", "时间", "信息", "业务", "材料", "要求",
      "反馈", "平台", "模型", "需求", "帮忙", "整改", "沟通", "流程", "人员",
    ].map((word, idx) => ({ word, count: 500 - idx * 12 }));

    const res = wordCloudLayout(sample);
    expect(res.words.length).toBe(sample.length);
    // Highest-frequency word sits dead-center at (0, 0) with largest font
    expect(res.words[0].word).toBe("审计");
    expect(res.words[0].x).toBe(0);
    expect(res.words[0].y).toBe(0);
    expect(res.words[0].fontSize).toBeGreaterThan(res.words[1].fontSize);
    expect(res.words[1].fontSize).toBeGreaterThan(res.words[res.words.length - 1].fontSize);

    // Outer words sit further from center than inner words
    const innerDist =
      res.words.slice(1, 6).reduce((acc, w) => acc + Math.hypot(w.x, w.y), 0) / 5;
    const outerDist =
      res.words.slice(-6).reduce((acc, w) => acc + Math.hypot(w.x, w.y), 0) / 6;
    expect(outerDist).toBeGreaterThan(innerDist);

    // Pairwise glyph bounding boxes never overlap
    for (let i = 0; i < res.words.length; i++) {
      const a = res.words[i];
      for (let j = i + 1; j < res.words.length; j++) {
        const b = res.words[j];
        const overlapX = Math.abs(a.x - b.x) < (a.width + b.width) / 2;
        const overlapY = Math.abs(a.y - b.y) < (a.height + b.height) / 2;
        expect(overlapX && overlapY).toBe(false);
      }
    }
  });
});
