import {
  area,
  curveBasis,
  curveCatmullRom,
  curveMonotoneX,
  line,
  stack,
  stackOffsetExpand,
  stackOffsetWiggle,
  stackOrderInsideOut,
  stackOrderNone,
} from "d3-shape";
import { scaleLinear } from "d3-scale";
import { max } from "d3-array";

export interface StreamLayer {
  key: number;
  path: string;
  labelX: number;
  labelY: number;
  thickness: number;
}

/** Streamgraph geometry (wiggle offset + inside-out order) with per-layer label anchor at its thickest month. */
export function streamLayers(series: number[][], width: number, height: number, pad = 0): StreamLayer[] {
  const n = series[0]?.length ?? 0;
  if (n === 0 || series.length === 0) return [];
  if (n === 1) {
    // Single-month safe fallback: draw horizontal bands
    const sum = series.reduce((a, s) => a + (s[0] || 0), 0) || 1;
    let cur = 0;
    return series.map((s, k) => {
      const h = ((s[0] || 0) / sum) * height;
      const y0 = cur;
      const y1 = cur + h;
      cur = y1;
      return {
        key: k,
        path: `M${pad},${y0}L${width - pad},${y0}L${width - pad},${y1}L${pad},${y1}Z`,
        labelX: width / 2,
        labelY: (y0 + y1) / 2,
        thickness: h,
      };
    });
  }
  const rows = Array.from({ length: n }, (_, i) => {
    const r: Record<string, number> = {};
    series.forEach((s, k) => {
      r[k] = Math.max(0, s[i] ?? 0);
    });
    return r;
  });
  const keys = series.map((_, k) => String(k));
  const stacked = stack<Record<string, number>>()
    .keys(keys)
    .offset(stackOffsetWiggle)
    .order(stackOrderInsideOut)(rows);

  let lo = Infinity;
  let hi = -Infinity;
  for (const layer of stacked) {
    for (const p of layer) {
      lo = Math.min(lo, p[0]);
      hi = Math.max(hi, p[1]);
    }
  }
  if (!Number.isFinite(lo) || !Number.isFinite(hi) || hi <= lo) {
    lo = 0;
    hi = 1;
  }
  const x = scaleLinear().domain([0, n - 1]).range([pad, width - pad]);
  const y = scaleLinear().domain([lo, hi]).range([height, 0]);
  const gen = area<[number, number]>()
    .x((_, i) => x(i))
    .y0((d) => y(d[0]))
    .y1((d) => y(d[1]))
    .curve(curveBasis);

  return stacked.map((layer) => {
    let best = Math.floor(n / 2);
    let bestT = -1;
    layer.forEach((p, i) => {
      const t = y(p[0]) - y(p[1]);
      if (t > bestT && (n <= 6 || (i > 0 && i < n - 1))) {
        bestT = t;
        best = i;
      }
    });
    const p = layer[best];
    return {
      key: Number(layer.key),
      path: gen(layer as unknown as [number, number][]) ?? "",
      labelX: x(best),
      labelY: (y(p[0]) + y(p[1])) / 2,
      thickness: bestT,
    };
  });
}

/** 100%-stacked area geometry (for L2-department share evolution). */
export function expandLayers(series: number[][], width: number, height: number) {
  const n = series[0]?.length ?? 0;
  if (n === 0 || series.length === 0) return [];
  if (n === 1) {
    const sum = series.reduce((a, s) => a + (s[0] || 0), 0) || 1;
    let cur = height;
    return series.map((s, k) => {
      const h = ((s[0] || 0) / sum) * height;
      const y1 = cur - h;
      const y0 = cur;
      cur = y1;
      return {
        key: k,
        path: `M0,${y1}L${width},${y1}L${width},${y0}L0,${y0}Z`,
        startY: (y0 + y1) / 2,
        endY: (y0 + y1) / 2,
      };
    });
  }
  const rows = Array.from({ length: n }, (_, i) => {
    const r: Record<string, number> = {};
    series.forEach((s, k) => {
      r[k] = Math.max(0, s[i] ?? 0);
    });
    return r;
  });
  const stacked = stack<Record<string, number>>()
    .keys(series.map((_, k) => String(k)))
    .offset(stackOffsetExpand)
    .order(stackOrderNone)(rows);

  const x = scaleLinear().domain([0, n - 1]).range([0, width]);
  const y = scaleLinear().domain([0, 1]).range([height, 0]);
  const gen = area<[number, number]>()
    .x((_, i) => x(i))
    .y0((d) => y(d[0]))
    .y1((d) => y(d[1]))
    .curve(curveMonotoneX);

  return stacked.map((layer) => ({
    key: Number(layer.key),
    path: gen(layer as unknown as [number, number][]) ?? "",
    startY: (y(layer[0][0]) + y(layer[0][1])) / 2,
    endY: (y(layer[n - 1][0]) + y(layer[n - 1][1])) / 2,
  }));
}

/** Single-series area/line path helpers. */
export function seriesPaths(
  values: number[],
  width: number,
  height: number,
  opts: { maxV?: number; curve?: "basis" | "catmull" | "monotone"; baseline?: number } = {},
) {
  const n = values.length;
  const mv = opts.maxV ?? (max(values) || 1);
  const x = scaleLinear().domain([0, Math.max(1, n - 1)]).range([0, width]);
  const y = scaleLinear().domain([0, mv]).range([height, 0]);
  const curve =
    opts.curve === "basis"
      ? curveBasis
      : opts.curve === "monotone"
        ? curveMonotoneX
        : curveCatmullRom.alpha(0.5);
  const base = opts.baseline ?? height;
  if (n === 0) return { area: "", line: "", x, y };
  if (n === 1) {
    const yv = y(values[0]);
    return {
      area: `M0,${base}L0,${yv}L${width},${yv}L${width},${base}Z`,
      line: `M0,${yv}L${width},${yv}`,
      x,
      y,
    };
  }
  const a =
    area<number>()
      .x((_, i) => x(i))
      .y0(base)
      .y1((d) => y(d))
      .curve(curve)(values) ?? "";
  const l =
    line<number>()
      .x((_, i) => x(i))
      .y((d) => y(d))
      .curve(curve)(values) ?? "";
  return { area: a, line: l, x, y };
}

/** Radar polygon points for values in [0,100]. */
export function radarPoints(values: number[], r: number, cx: number, cy: number): string {
  const n = Math.max(1, values.length);
  return values
    .map((v, i) => {
      const a = -Math.PI / 2 + (i * 2 * Math.PI) / n;
      const rr = (Math.max(0, Math.min(100, v)) / 100) * r;
      return `${(cx + rr * Math.cos(a)).toFixed(1)},${(cy + rr * Math.sin(a)).toFixed(1)}`;
    })
    .join(" ");
}

export function radarAxis(i: number, n: number, r: number, cx: number, cy: number) {
  const a = -Math.PI / 2 + (i * 2 * Math.PI) / Math.max(1, n);
  return { x: cx + r * Math.cos(a), y: cy + r * Math.sin(a), a };
}

/** Tree-ring geometry: one ring per year, thickness proportional to yearly message volume. */
export function yearRings(volByYear: number[], innerR: number, outerR: number) {
  const total = volByYear.reduce((a, b) => a + Math.max(1, b), 0) || 1;
  let r = innerR;
  return volByYear.map((v) => {
    const t = ((outerR - innerR) * Math.max(1, v)) / total;
    const ring = { r0: r, r1: r + t };
    r += t;
    return ring;
  });
}

/** Organic deterministic wobbly circle path for tree rings. */
export function wobblyCircle(r: number, seed: number, amp = 2.0, steps = 140): string {
  const pts: string[] = [];
  for (let i = 0; i <= steps; i++) {
    const a = (i / steps) * Math.PI * 2;
    const wob =
      amp *
      (Math.sin(a * 3 + seed) * 0.6 +
        Math.sin(a * 7 + seed * 1.7) * 0.3 +
        Math.sin(a * 13 + seed * 0.4) * 0.1);
    const rr = r + wob;
    pts.push(`${(rr * Math.cos(a)).toFixed(2)},${(rr * Math.sin(a)).toFixed(2)}`);
  }
  return `M${pts.join("L")}Z`;
}

/** Ego constellation layout: self at (0,0), peers radially grouped by department & weighted by intimacy. */
export function constellationLayout<T extends { uid: string; weight: number; dept?: string; isSelf: boolean }>(
  nodes: T[],
  innerR: number,
  outerR: number,
): (T & { x: number; y: number; normW: number })[] {
  const peers = nodes.filter((n) => !n.isSelf);
  const maxW = Math.max(1, ...peers.map((p) => p.weight || 1));
  const sortedPeers = [...peers].sort((a, b) => (a.dept || "").localeCompare(b.dept || "", "zh"));
  const pos = new Map<string, { x: number; y: number; normW: number }>();

  sortedPeers.forEach((p, i) => {
    const a = -Math.PI / 2 + (i / Math.max(1, sortedPeers.length)) * Math.PI * 2 + 0.18;
    const nw = Math.max(0.12, (p.weight || 1) / maxW);
    const rr = outerR - nw * (outerR - innerR);
    pos.set(p.uid, { x: rr * Math.cos(a), y: rr * Math.sin(a), normW: nw });
  });

  return nodes.map((n) => {
    if (n.isSelf) return { ...n, x: 0, y: 0, normW: 1 };
    const p = pos.get(n.uid) ?? { x: outerR, y: 0, normW: 0.2 };
    return { ...n, ...p };
  });
}

/** Build 53-week GitHub-style calendar columns for a single year. */
export function buildYearCalendarGrid(yearStr: string, dayCalendar: Record<string, number>) {
  const y = Number(yearStr) || new Date().getFullYear();
  const jan1 = new Date(Date.UTC(y, 0, 1));
  const dec31 = new Date(Date.UTC(y, 11, 31));
  const startOffset = (jan1.getUTCDay() + 6) % 7;
  const cursor = new Date(jan1);
  cursor.setUTCDate(jan1.getUTCDate() - startOffset);

  const weeks: { date: string; count: number; inYear: boolean }[][] = [];
  let maxDay = 1;
  for (const v of Object.values(dayCalendar)) {
    if (v > maxDay) maxDay = v;
  }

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

export interface PlacedCloudWord {
  word: string;
  count: number;
  rank: number;
  norm: number;
  x: number;
  y: number;
  width: number;
  height: number;
  fontSize: number;
  fontWeight: number;
}

export interface WordCloudResult {
  words: PlacedCloudWord[];
  halfW: number;
  halfH: number;
}

function estimateWordWidth(text: string, fontSize: number): number {
  let units = 0;
  for (const ch of Array.from(text)) {
    const cp = ch.codePointAt(0) ?? 0;
    if (cp > 0x2e7f) {
      units += 1.04;
    } else if (/[A-Z]/.test(ch)) {
      units += 0.68;
    } else {
      units += 0.56;
    }
  }
  return Math.max(fontSize * 0.92, units * fontSize);
}

/**
 * Deterministic center-outward Archimedean elliptical spiral word-cloud layout.
 * Places the highest-frequency word at (0, 0) with the largest font size, and spirals
 * remaining words outward in golden-angle phase order without bounding-box overlap.
 */
export function wordCloudLayout(
  items: ReadonlyArray<{ word: string; count: number }>,
  opts: { maxWords?: number; minFont?: number; maxFont?: number; aspect?: number } = {},
): WordCloudResult {
  const maxWords = opts.maxWords ?? 44;
  const minFont = opts.minFont ?? 13;
  const maxFont = opts.maxFont ?? 48;
  const aspect = opts.aspect ?? 1.92;

  const cleaned = items
    .filter((it) => Boolean(it?.word?.trim()) && (it.count ?? 0) > 0)
    .slice()
    .sort((a, b) => b.count - a.count || a.word.localeCompare(b.word, "zh"))
    .slice(0, maxWords);

  if (cleaned.length === 0) {
    return { words: [], halfW: 260, halfH: 135 };
  }

  const maxC = cleaned[0].count;
  const minC = cleaned[cleaned.length - 1].count;
  const span = Math.max(1, maxC - minC);

  const boxes: Array<{ x0: number; y0: number; x1: number; y1: number }> = [];
  const placed: PlacedCloudWord[] = [];
  let frontierR = 0;

  const collides = (x0: number, y0: number, x1: number, y1: number) => {
    for (let i = 0; i < boxes.length; i++) {
      const b = boxes[i];
      if (x0 < b.x1 && x1 > b.x0 && y0 < b.y1 && y1 > b.y0) {
        return true;
      }
    }
    return false;
  };

  cleaned.forEach((item, rank) => {
    const linear = cleaned.length === 1 || maxC === minC ? 1 : (item.count - minC) / span;
    const rankDecay = Math.pow(1 - rank / Math.max(1, cleaned.length), 1.55);
    const norm = rank === 0 ? 1 : Math.min(0.74, Math.pow(linear, 0.82) * 0.56 + rankDecay * 0.22);
    const fontSize = +(minFont + norm * (maxFont - minFont)).toFixed(1);
    const fontWeight = rank === 0 ? 700 : rank <= 3 || norm >= 0.48 ? 600 : 400;

    const w = estimateWordWidth(item.word, fontSize);
    const h = fontSize * 1.12;
    const padX = 5.5 + fontSize * 0.1;
    const padY = 3 + fontSize * 0.07;
    const hw = w / 2 + padX;
    const hh = h / 2 + padY;

    let chosenX = 0;
    let chosenY = 0;
    let placedR = 0;

    if (rank > 0) {
      // Golden-angle phase distributes words evenly around all 360° while monotonic frontierR
      // prevents smaller later words from sneaking back into inner pockets near the center word.
      const startAngle = rank * 2.39996323;
      const spiralB = 4.6 / (2 * Math.PI);
      const r0 = Math.max(6, frontierR);
      let deltaTheta = 0;
      for (let step = 0; step < 4000; step++) {
        const r = r0 + spiralB * deltaTheta;
        const theta = startAngle + deltaTheta;
        const cx = r * aspect * Math.cos(theta);
        const cy = r * Math.sin(theta);
        if (!collides(cx - hw, cy - hh, cx + hw, cy + hh)) {
          chosenX = cx;
          chosenY = cy;
          placedR = r;
          break;
        }
        deltaTheta += 3.4 / Math.max(10, r);
      }
      frontierR = Math.max(frontierR, placedR * 0.86);
    } else {
      frontierR = hh * 0.9;
    }

    boxes.push({
      x0: chosenX - hw,
      y0: chosenY - hh,
      x1: chosenX + hw,
      y1: chosenY + hh,
    });

    placed.push({
      word: item.word,
      count: item.count,
      rank,
      norm,
      x: +chosenX.toFixed(1),
      y: +chosenY.toFixed(1),
      width: +w.toFixed(1),
      height: +h.toFixed(1),
      fontSize,
      fontWeight,
    });
  });

  let maxAbsX = 180;
  let maxAbsY = 95;
  for (const p of placed) {
    maxAbsX = Math.max(maxAbsX, Math.abs(p.x) + p.width / 2);
    maxAbsY = Math.max(maxAbsY, Math.abs(p.y) + p.height / 2);
  }

  return {
    words: placed,
    halfW: Math.ceil(maxAbsX + 18),
    halfH: Math.ceil(maxAbsY + 16),
  };
}
