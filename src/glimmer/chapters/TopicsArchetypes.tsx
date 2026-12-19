import { useMemo, useState } from "react";
import { ArrowUpRight, FileText, Image as ImageIcon } from "lucide-react";
import type { Archive } from "../../mygo";
import { ChapterFrame } from "../ChapterFrame";
import { DialogueSnippet } from "../../components/DialogueSnippet";
import { radarAxis, radarPoints, streamLayers } from "../charts";
import { ALMANAC, EARTH_PALETTE, MONO, SERIF } from "../theme";

interface Props {
  archive: Archive;
  onJumpToChat?: (convLid: string, msgLid?: string) => void;
  onOpenFile?: (localPath: string) => void;
  onUpgrade?: () => void;
}

export function TopicsChapter({ archive, onJumpToChat, onOpenFile, onUpgrade }: Props) {
  const tr = archive.topics;
  const topics = tr.topics ?? [];
  const months = tr.months ?? [];
  const [activeIdx, setActiveIdx] = useState<number>(0);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const W = 1040;
  const H = 280;
  const layers = useMemo(() => {
    if (topics.length === 0 || months.length === 0) return [];
    const series = topics.map((t) =>
      months.map((_, i) => Math.max(0.2, t.monthly?.[i] ?? 0)),
    );
    return streamLayers(series, W, H);
  }, [topics, months]);

  const selectedIdx = Math.min(activeIdx, Math.max(0, topics.length - 1));
  const focused = topics[selectedIdx];
  const yearsTick = Array.from(new Set(months.map((m) => m.slice(0, 4))));

  const visibleRiverLabels = useMemo(() => {
    const placed: Array<{ x: number; y: number }> = [];
    const ordered = [...layers].sort((a, b) => {
      if (a.key === selectedIdx) return -1;
      if (b.key === selectedIdx) return 1;
      return b.thickness - a.thickness;
    });
    const keep = new Set<number>();
    for (const l of ordered) {
      const minThick = l.key === selectedIdx ? 12 : 20;
      if (l.thickness <= minThick) continue;
      if (l.key !== selectedIdx && placed.some((p) => Math.abs(p.x - l.labelX) < 125 && Math.abs(p.y - l.labelY) < 16)) {
        continue;
      }
      keep.add(l.key);
      placed.push({ x: l.labelX, y: l.labelY });
    }
    return keep;
  }, [layers, selectedIdx]);

  const statusColor = (st: string) => {
    switch (st) {
      case "主线":
        return ALMANAC.red;
      case "复燃":
        return ALMANAC.ochre;
      case "新兴":
        return ALMANAC.teal;
      case "休眠":
        return ALMANAC.muted;
      default:
        return ALMANAC.inkSoft;
    }
  };

  return (
    <ChapterFrame
      id="ch-topics"
      index={4}
      title="议题长河"
      en="TOPIC RIVER"
      source={archive.sources.topics}
      onUpgrade={onUpgrade}
    >
      {tr.note && (
        <div
          className="mb-4 px-3.5 py-2 border-l-2 text-[12px]"
          style={{ borderColor: ALMANAC.ochre, background: ALMANAC.card, color: ALMANAC.muted, fontFamily: SERIF }}
        >
          {tr.note}
        </div>
      )}

      {topics.length === 0 ? (
        <div className="p-8 border text-center text-[13.5px] italic" style={{ borderColor: ALMANAC.rule, color: ALMANAC.muted }}>
          当前时间范围内暂无足够规模的重点议题。
        </div>
      ) : (
        <>
          <svg viewBox={`0 0 ${W} ${H + 30}`} className="w-full h-auto select-none">
            {layers.map((l) => {
              const isSelected = l.key === selectedIdx;
              const isHovered = hoverIdx === l.key;
              return (
                <path
                  key={l.key}
                  d={l.path}
                  fill={EARTH_PALETTE[l.key % EARTH_PALETTE.length]}
                  opacity={isSelected ? 0.98 : isHovered ? 0.86 : 0.54}
                  stroke={isSelected ? ALMANAC.ink : ALMANAC.paper}
                  strokeWidth={isSelected ? 1.6 : isHovered ? 1.1 : 0.8}
                  onMouseEnter={() => setHoverIdx(l.key)}
                  onMouseLeave={() => setHoverIdx(null)}
                  onClick={() => setActiveIdx(l.key)}
                  className="cursor-pointer"
                  style={{ transition: "opacity 0.18s, stroke-width 0.18s" }}
                >
                  <title>{`${topics[l.key]?.label ?? ""}（点击选中）`}</title>
                </path>
              );
            })}
            {layers
              .filter((l) => visibleRiverLabels.has(l.key))
              .map((l) => {
                const isSelected = l.key === selectedIdx;
                return (
                  <text
                    key={l.key}
                    x={l.labelX}
                    y={l.labelY + 4}
                    textAnchor="middle"
                    fontFamily={SERIF}
                    fontSize={isSelected ? 13 : 12}
                    fontWeight={isSelected ? 700 : 500}
                    fill="#FBF6EC"
                    stroke="rgba(31, 27, 22, 0.42)"
                    strokeWidth={2.2}
                    strokeLinejoin="round"
                    style={{ paintOrder: "stroke" }}
                    pointerEvents="none"
                  >
                    {topics[l.key]?.label}
                  </text>
                );
              })}
            {yearsTick.map((yr) => {
              const idx = months.findIndex((m) => m.startsWith(yr));
              const xi = (Math.max(0, idx) / Math.max(1, months.length - 1)) * W;
              return (
                <g key={yr}>
                  <line x1={xi} x2={xi} y1={0} y2={H} stroke={ALMANAC.ink} strokeOpacity={0.14} />
                  <text x={xi + 3} y={H + 20} fontSize={11} fontFamily={SERIF} fill={ALMANAC.muted}>
                    {yr}
                  </text>
                </g>
              );
            })}
          </svg>

          {/* Topic Selector Pills */}
          <div className="mt-4 flex flex-wrap gap-2">
            {topics.map((t, idx) => {
              const sel = idx === selectedIdx;
              const color = EARTH_PALETTE[idx % EARTH_PALETTE.length];
              return (
                <button
                  key={t.id}
                  type="button"
                  aria-pressed={sel}
                  onClick={() => setActiveIdx(idx)}
                  className={`px-2.5 py-1 text-[12px] border inline-flex items-center gap-1.5 cursor-pointer transition-colors ${
                    sel ? "" : "hover:bg-[#F1E8D6]"
                  }`}
                  style={{
                    fontFamily: SERIF,
                    borderWidth: sel ? 1.5 : 1,
                    borderColor: sel ? color : ALMANAC.rule,
                    background: sel ? "#EFE5D0" : "transparent",
                    color: sel ? ALMANAC.ink : ALMANAC.inkSoft,
                    fontWeight: sel ? 600 : 400,
                  }}
                >
                  <span
                    className="w-2 h-2 rounded-full shrink-0"
                    style={{ background: color }}
                  />
                  <span className="whitespace-nowrap">{t.label}</span>
                  <span className="text-[10px] whitespace-nowrap" style={{ color: statusColor(t.status) }}>
                    {t.status}
                  </span>
                </button>
              );
            })}
          </div>

          {/* Focused Topic Cross-Modal Dossier Card */}
          {focused && (
            <div
              className="mt-5 p-5 border grid grid-cols-1 lg:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)] gap-6"
              style={{ background: ALMANAC.card, borderColor: ALMANAC.rule }}
            >
              <div className="min-w-0">
                <div className="flex flex-wrap items-baseline gap-2.5">
                  <span
                    className="text-[10.5px] px-1.5 py-0.5 border"
                    style={{ borderColor: statusColor(focused.status), color: statusColor(focused.status) }}
                  >
                    {focused.status}
                  </span>
                  <h3 style={{ fontFamily: SERIF }} className="text-[20px] font-semibold">
                    {focused.label}
                  </h3>
                  <span className="text-[11.5px]" style={{ fontFamily: MONO, color: ALMANAC.muted }}>
                    占比 {Math.round(focused.share * 100)}% · {focused.firstYm || focused.peakYm}—{focused.lastYm || focused.peakYm}
                    {focused.spanMonths > 0 ? `（跨 ${focused.spanMonths} 月）` : ""}
                  </span>
                </div>

                {focused.keywords?.length > 0 && (
                  <div className="mt-2.5 flex flex-wrap gap-1.5">
                    {focused.keywords.map((kw) => (
                      <span
                        key={kw}
                        className="text-[11px] px-2 py-0.5"
                        style={{ background: ALMANAC.paper2, color: ALMANAC.inkSoft }}
                      >
                        {kw}
                      </span>
                    ))}
                  </div>
                )}

                {focused.drivers?.length > 0 && (
                  <div className="mt-3 text-[12.5px]" style={{ fontFamily: SERIF, color: ALMANAC.muted }}>
                    核心推进者：<span style={{ color: ALMANAC.ink }}>{focused.drivers.join("、")}</span>
                    {focused.topConv ? ` · 主阵地「${focused.topConv}」` : ""}
                  </div>
                )}

                {focused.sample && (
                  <button
                    type="button"
                    onClick={() => focused.sampleConvLid && onJumpToChat?.(focused.sampleConvLid, focused.sampleMsgLid)}
                    className="mt-3 w-full text-left p-3 border-l-2 text-[12.5px] leading-6 hover:opacity-85 cursor-pointer"
                    style={{ borderColor: ALMANAC.red, background: ALMANAC.paper, fontFamily: SERIF }}
                  >
                    <div className="flex items-center justify-between text-[11px] mb-1" style={{ color: ALMANAC.muted }}>
                      <span>代表片段</span>
                      {focused.sampleConvLid && (
                        <span className="inline-flex items-center gap-0.5" style={{ color: ALMANAC.red }}>
                          定位原文
                          <ArrowUpRight className="w-3 h-3" />
                        </span>
                      )}
                    </div>
                    <DialogueSnippet text={focused.sample} tone="almanac" maxTurns={4} />
                  </button>
                )}
              </div>

              {/* Attached Cross-Modal Docs & Images */}
              <div className="min-w-0 space-y-3">
                <div className="text-[11.5px] font-semibold flex items-center gap-1.5" style={{ fontFamily: SERIF }}>
                  <FileText className="w-3.5 h-3.5" style={{ color: ALMANAC.red }} />
                  卷宗挂接文档（{focused.docs?.length ?? 0}）
                </div>
                {(focused.docs ?? []).length === 0 ? (
                  <div className="text-[12px] italic" style={{ color: ALMANAC.muted }}>
                    本议题暂无高置信度关联文档。
                  </div>
                ) : (
                  <div className="space-y-1.5">
                    {(focused.docs ?? []).slice(0, 4).map((d, i) => (
                      <button
                        key={i}
                        type="button"
                        onClick={() => {
                          if (d.localPath && onOpenFile) onOpenFile(d.localPath);
                          else if (d.convLid) onJumpToChat?.(d.convLid, d.msgLid);
                        }}
                        className="w-full text-left px-2.5 py-1.5 border hover:bg-[#EDE4D1] transition-colors flex items-baseline gap-2 cursor-pointer"
                        style={{ borderColor: ALMANAC.ruleSoft, background: ALMANAC.paper }}
                      >
                        <span className="text-[12.5px] truncate flex-1" style={{ fontFamily: SERIF }}>
                          {d.name}
                        </span>
                        <span className="text-[10.5px] shrink-0 whitespace-nowrap" style={{ color: ALMANAC.muted }}>
                          {d.sender || d.time}
                        </span>
                      </button>
                    ))}
                  </div>
                )}

                {(focused.images ?? []).length > 0 && (
                  <div className="pt-2">
                    <div className="text-[11.5px] font-semibold flex items-center gap-1.5 mb-2" style={{ fontFamily: SERIF }}>
                      <ImageIcon className="w-3.5 h-3.5" style={{ color: ALMANAC.teal }} />
                      相关图片（{focused.images.length}）
                    </div>
                    <div className="grid grid-cols-4 gap-2">
                      {focused.images.slice(0, 4).map((im, i) => (
                        <button
                          key={i}
                          type="button"
                          onClick={() => im.convLid && onJumpToChat?.(im.convLid, im.msgLid)}
                          className="aspect-square border overflow-hidden cursor-pointer hover:opacity-85"
                          style={{ borderColor: ALMANAC.rule, background: ALMANAC.paper2 }}
                          title={`${im.convTitle || ""} · ${im.time || ""}`}
                        >
                          {im.mediaUrl ? (
                            <img src={im.mediaUrl} alt="" className="w-full h-full object-cover" loading="lazy" />
                          ) : (
                            <div className="w-full h-full flex items-center justify-center text-[10px]" style={{ color: ALMANAC.muted }}>
                              图片
                            </div>
                          )}
                        </button>
                      ))}
                    </div>
                  </div>
                )}
              </div>
            </div>
          )}
        </>
      )}
    </ChapterFrame>
  );
}

export function ArchetypesChapter({ archive, onJumpToChat, onUpgrade }: Omit<Props, "onOpenFile">) {
  const arch = archive.archetypes;
  const axes = arch.axes ?? [];
  const years = arch.years ?? [];
  const monthly = arch.monthly ?? [];

  const axisColor = (key: string) => {
    const idx = axes.findIndex((a) => a.key === key);
    return EARTH_PALETTE[(idx >= 0 ? idx : 0) % EARTH_PALETTE.length];
  };

  return (
    <ChapterFrame
      id="ch-archetypes"
      index={5}
      title="工作原型"
      en="ARCHETYPES"
      source={archive.sources.archetypes}
      onUpgrade={onUpgrade}
    >
      {arch.note && (
        <div
          className="mb-5 px-3.5 py-2 border-l-2 text-[12px]"
          style={{
            borderColor: archive.sources.archetypes === "approx" ? ALMANAC.plum : ALMANAC.ochre,
            background: ALMANAC.card,
            color: ALMANAC.muted,
            fontFamily: SERIF,
          }}
        >
          {arch.note}
        </div>
      )}

      {/* Small-multiple yearly radars (or single large radar for single-year scope) */}
      {years.length > 1 ? (
        <div
          className="grid gap-3"
          style={{ gridTemplateColumns: `repeat(${Math.min(6, years.length)}, minmax(0, 1fr))` }}
        >
          {years.map((yr, i) => {
            const prev = i > 0 ? years[i - 1] : null;
            const S = 156;
            const r = 52;
            const c = S / 2;
            return (
              <div key={yr.year} className="text-center">
                <svg viewBox={`0 0 ${S} ${S + 18}`} className="w-full h-auto">
                  {[0.33, 0.66, 1].map((k) => (
                    <polygon
                      key={k}
                      points={radarPoints(axes.map(() => 100 * k), r, c, c)}
                      fill="none"
                      stroke={ALMANAC.rule}
                      strokeWidth={0.6}
                    />
                  ))}
                  {axes.map((ax, ai) => {
                    const p = radarAxis(ai, axes.length, r + 14, c, c);
                    return (
                      <text key={ax.key} x={p.x} y={p.y + 3} textAnchor="middle" fontSize={7.5} fill={ALMANAC.muted}>
                        {ax.label}
                      </text>
                    );
                  })}
                  {prev && (
                    <polygon
                      points={radarPoints(prev.values ?? [], r, c, c)}
                      fill="none"
                      stroke={ALMANAC.ink}
                      strokeOpacity={0.28}
                      strokeDasharray="2 2"
                    />
                  )}
                  <polygon
                    points={radarPoints(yr.values ?? [], r, c, c)}
                    fill={ALMANAC.red}
                    fillOpacity={0.17}
                    stroke={ALMANAC.red}
                    strokeWidth={1.4}
                  />
                  <text x={c} y={S + 12} textAnchor="middle" fontSize={13} fontFamily={SERIF} fill={ALMANAC.ink}>
                    {yr.year}
                  </text>
                </svg>
              </div>
            );
          })}
        </div>
      ) : years.length === 1 ? (
        <div className="grid grid-cols-1 md:grid-cols-[260px_minmax(0,1fr)] gap-8 items-center">
          <svg viewBox="0 0 240 240" className="w-full max-w-[240px] mx-auto">
            {[0.25, 0.5, 0.75, 1].map((k) => (
              <polygon
                key={k}
                points={radarPoints(axes.map(() => 100 * k), 82, 120, 120)}
                fill="none"
                stroke={ALMANAC.rule}
                strokeWidth={0.7}
              />
            ))}
            {axes.map((ax, ai) => {
              const p = radarAxis(ai, axes.length, 102, 120, 120);
              const q = radarAxis(ai, axes.length, 82, 120, 120);
              return (
                <g key={ax.key}>
                  <line x1={120} y1={120} x2={q.x} y2={q.y} stroke={ALMANAC.ruleSoft} strokeWidth={0.6} />
                  <text x={p.x} y={p.y + 4} textAnchor="middle" fontSize={10.5} fontFamily={SERIF} fill={ALMANAC.ink}>
                    {ax.label}
                  </text>
                </g>
              );
            })}
            <polygon
              points={radarPoints(years[0].values ?? [], 82, 120, 120)}
              fill={ALMANAC.red}
              fillOpacity={0.2}
              stroke={ALMANAC.red}
              strokeWidth={1.8}
            />
          </svg>
          <div className="grid grid-cols-2 sm:grid-cols-3 gap-3">
            {axes.map((ax, ai) => (
              <div
                key={ax.key}
                className="p-3 border"
                style={{ background: ALMANAC.card, borderColor: ALMANAC.ruleSoft }}
              >
                <div className="text-[12.5px] font-semibold" style={{ fontFamily: SERIF }}>
                  {ax.label}
                </div>
                <div className="text-[10.5px] mt-0.5" style={{ color: ALMANAC.muted }}>
                  {ax.subtitle}
                </div>
                <div
                  className="mt-2 text-[22px] tabular-nums"
                  style={{ fontFamily: SERIF, color: EARTH_PALETTE[ai % EARTH_PALETTE.length] }}
                >
                  {Math.round(years[0].values?.[ai] ?? 0)}
                </div>
              </div>
            ))}
          </div>
        </div>
      ) : null}

      {arch.shift && (
        <p className="mt-4 text-[14.5px] leading-7" style={{ fontFamily: SERIF, color: ALMANAC.inkSoft }}>
          {arch.shift}
        </p>
      )}

      {/* Monthly Dominant Archetype Ribbon */}
      {monthly.length > 0 && (
        <div className="mt-5 pt-4 border-t" style={{ borderColor: ALMANAC.ruleSoft }}>
          <div className="flex flex-wrap items-center justify-between gap-2 mb-2">
            <span className="text-[11.5px]" style={{ fontFamily: SERIF, color: ALMANAC.muted }}>
              月度主导原型色带（共 {monthly.length} 月）
            </span>
            <div className="flex flex-wrap gap-3 text-[10.5px]" style={{ color: ALMANAC.muted }}>
              {axes.map((ax, i) => (
                <span key={ax.key} className="inline-flex items-center gap-1">
                  <span className="w-2 h-2 rounded-[1px]" style={{ background: EARTH_PALETTE[i % EARTH_PALETTE.length] }} />
                  {ax.label}
                </span>
              ))}
            </div>
          </div>
          <div className="flex h-4 gap-[1px]">
            {monthly.map((m) => (
              <div
                key={m.ym}
                className="flex-1 rounded-[1px]"
                style={{ background: axisColor(m.dominant), opacity: 0.85 }}
                title={`${m.ym} · 主导：${axes.find((a) => a.key === m.dominant)?.label || m.dominant}`}
              />
            ))}
          </div>
        </div>
      )}

      {/* Representative Archetype Examples */}
      {(arch.examples ?? []).length > 0 && (
        <div className="mt-5 grid grid-cols-1 md:grid-cols-3 gap-3">
          {arch.examples.slice(0, 6).map((ex, i) => {
            const axLabel = axes.find((a) => a.key === ex.axis)?.label || ex.axis;
            return (
              <button
                key={i}
                type="button"
                onClick={() => ex.convLid && onJumpToChat?.(ex.convLid, ex.msgLid)}
                className="text-left p-3 border hover:bg-[#EDE4D1] transition-colors cursor-pointer"
                style={{ borderColor: ALMANAC.ruleSoft, background: ALMANAC.card }}
              >
                <div className="flex items-center justify-between text-[10.5px]">
                  <span className="font-semibold" style={{ color: axisColor(ex.axis), fontFamily: SERIF }}>
                    {axLabel}
                  </span>
                  <span style={{ fontFamily: MONO, color: ALMANAC.muted }}>{ex.time?.slice(0, 10)}</span>
                </div>
                <div className="mt-1.5 text-[12px] leading-5" style={{ fontFamily: SERIF, color: ALMANAC.inkSoft }}>
                  <DialogueSnippet text={ex.snippet} tone="almanac" maxTurns={3} compact />
                </div>
              </button>
            );
          })}
        </div>
      )}
    </ChapterFrame>
  );
}
