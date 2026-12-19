export const SERIF = '"Songti SC", "STSong", "Noto Serif SC", Georgia, "Times New Roman", serif';
export const MONO = '"SF Mono", ui-monospace, Menlo, Monaco, Consolas, monospace';

export const ALMANAC = {
  paper: "#F5EFE3",
  paper2: "#EDE4D1",
  card: "#FBF7EE",
  ink: "#221D17",
  inkSoft: "#3E362C",
  muted: "#6E6457",
  rule: "#CBBDA3",
  ruleSoft: "#DFD5C2",
  red: "#B23A1E",
  ochre: "#C08A2B",
  teal: "#2E5E5A",
  plum: "#6B4A6E",
  olive: "#7A8442",
  slate: "#4A5A72",
} as const;

export const EARTH_PALETTE = [
  "#B23A1E",
  "#C08A2B",
  "#2E5E5A",
  "#6B4A6E",
  "#7A8442",
  "#4A5A72",
  "#9A5B2C",
  "#A8545F",
  "#8C7A5B",
] as const;

export const ERA_TINTS = ["#E9DFC9", "#E6D6C0", "#DCE2D6", "#E8D9D6", "#E0DFEC"] as const;

export const ROMAN = ["I", "II", "III", "IV", "V", "VI", "VII", "VIII", "IX", "X"] as const;
export const VOL_ZH = ["卷一", "卷二", "卷三", "卷四", "卷五", "卷六", "卷七", "卷八", "卷九", "卷十"] as const;
export const WEEKDAYS_ZH = ["周一", "周二", "周三", "周四", "周五", "周六", "周日"] as const;

export const CHAPTER_DEFS = [
  { id: "ch-eras", idx: 0, code: "01", roman: "I", name: "职业年轮", en: "CAREER RINGS" },
  { id: "ch-rhythm", idx: 1, code: "02", roman: "II", name: "时间节律", en: "RHYTHM" },
  { id: "ch-relations", idx: 2, code: "03", roman: "III", name: "人际星图", en: "CONSTELLATION" },
  { id: "ch-org", idx: 3, code: "04", roman: "IV", name: "组织版图", en: "ORG ATLAS" },
  { id: "ch-topics", idx: 4, code: "05", roman: "V", name: "议题长河", en: "TOPIC RIVER" },
  { id: "ch-archetypes", idx: 5, code: "06", roman: "VI", name: "工作原型", en: "ARCHETYPES" },
  { id: "ch-assets", idx: 6, code: "07", roman: "VII", name: "知识资产", en: "KNOWLEDGE ASSETS" },
  { id: "ch-lexicon", idx: 7, code: "08", roman: "VIII", name: "语言指纹", en: "LEXICON" },
  { id: "ch-moments", idx: 8, code: "09", roman: "IX", name: "高光时刻", en: "MOMENTS" },
  { id: "ch-signature", idx: 9, code: "10", roman: "X", name: "拾光印记", en: "SIGNATURE" },
] as const;

export function fmtNum(n: number | undefined | null): string {
  return (n ?? 0).toLocaleString("zh-CN");
}

export function fmtSecDuration(sec: number | undefined | null): string {
  const s = Math.round(sec ?? 0);
  if (s <= 0) return "--";
  if (s < 60) return `${s}秒`;
  if (s < 3600) return `${Math.round(s / 60)}分`;
  const h = Math.floor(s / 3600);
  const m = Math.round((s % 3600) / 60);
  return m > 0 ? `${h}时${m}分` : `${h}小时`;
}

export function sourceMeta(src: string | undefined): {
  label: string;
  color: string;
  degraded: boolean;
} {
  switch (src) {
    case "semantic":
      return { label: "语义完整", color: ALMANAC.teal, degraded: false };
    case "graph":
      return { label: "图谱离线", color: ALMANAC.ochre, degraded: true };
    case "approx":
      return { label: "词典近似", color: ALMANAC.plum, degraded: true };
    default:
      return { label: "基础统计", color: ALMANAC.muted, degraded: true };
  }
}

export function capabilitySummary(level: string | undefined): {
  title: string;
  dot: string;
  badge: string;
} {
  switch (level) {
    case "semantic":
      return { title: "语义完整 · 图谱与向量在线", dot: ALMANAC.teal, badge: "L3" };
    case "graph":
      return { title: "图谱离线 · 已存向量与本地锚点", dot: ALMANAC.ochre, badge: "L2" };
    default:
      return { title: "基础统计 · 纯本地 SQLite 引擎", dot: ALMANAC.muted, badge: "L1" };
  }
}
