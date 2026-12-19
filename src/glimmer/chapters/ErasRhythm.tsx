import { useMemo, useState } from "react";
import type { Archive } from "../../mygo";
import { ChapterFrame } from "../ChapterFrame";
import { buildYearCalendarGrid, seriesPaths, wobblyCircle, yearRings } from "../charts";
import { ALMANAC, ERA_TINTS, MONO, ROMAN, SERIF, WEEKDAYS_ZH, fmtNum, fmtSecDuration } from "../theme";

interface Props {
  archive: Archive;
  onSelectYear: (y: string) => void;
  onUpgrade?: () => void;
}

function TreeRingsSVG({ archive, onSelectYear }: { archive: Archive; onSelectYear: (y: string) => void }) {
  const chrono = archive.rhythm.chrono ?? [];
  const yearsAsc = chrono.map((c) => c.year);
  const vols = chrono.map((c) => Math.max(1, c.messages));
  const rings = useMemo(() => yearRings(vols, 28, 188), [vols]);
  const [hoverYr, setHoverYr] = useState<string | null>(null);

  const eraTintForYear = (yr: string) => {
    const eras = archive.eras ?? [];
    for (let i = 0; i < eras.length; i++) {
      if (yr >= eras[i].startYm.slice(0, 4) && yr <= eras[i].endYm.slice(0, 4)) {
        return ERA_TINTS[i % ERA_TINTS.length];
      }
    }
    return ERA_TINTS[0];
  };

  if (yearsAsc.length === 0) return null;

  return (
    <svg viewBox="-210 -208 485 416" className="w-full h-auto select-none">
      <defs>
        <pattern id="almanac-grain" width="4" height="4" patternUnits="userSpaceOnUse">
          <circle cx="1" cy="1" r="0.5" fill={ALMANAC.ink} opacity="0.055" />
        </pattern>
      </defs>
      {rings
        .slice()
        .reverse()
        .map((rg, revIdx) => {
          const i = rings.length - 1 - revIdx;
          const yr = yearsAsc[i];
          const isSelected = archive.scope === yr || hoverYr === yr;
          return (
            <g
              key={yr}
              onClick={() => onSelectYear(yr)}
              onMouseEnter={() => setHoverYr(yr)}
              onMouseLeave={() => setHoverYr(null)}
              className="cursor-pointer"
            >
              <path
                d={wobblyCircle(rg.r1, i * 1.7 + 0.5, 1.5 + i * 0.45)}
                fill={eraTintForYear(yr)}
                stroke={isSelected ? ALMANAC.red : ALMANAC.ink}
                strokeWidth={isSelected ? 1.8 : 0.85}
                style={{ transition: "stroke 0.2s" }}
              />
              {[1, 2, 3].map((k) => (
                <path
                  key={k}
                  d={wobblyCircle(rg.r0 + ((rg.r1 - rg.r0) * k) / 4, i * 1.7 + k, 0.9 + i * 0.3)}
                  fill="none"
                  stroke={ALMANAC.ink}
                  strokeOpacity={0.13}
                  strokeWidth={0.45}
                />
              ))}
            </g>
          );
        })}
      <circle r={rings[0].r0} fill={ALMANAC.paper} stroke={ALMANAC.ink} strokeWidth={0.85} />
      <rect x={-210} y={-208} width={485} height={416} fill="url(#almanac-grain)" pointerEvents="none" />
      <text textAnchor="middle" y={4} fontSize={10.5} fontFamily={SERIF} fill={ALMANAC.muted}>
        起点
      </text>
      {rings.map((rg, i) => {
        const yr = yearsAsc[i];
        const a = -0.58 + i * (0.28 / Math.max(1, rings.length - 1));
        const r = (rg.r0 + rg.r1) / 2;
        const x = r * Math.cos(a);
        const y = r * Math.sin(a);
        const ly = -125 + i * Math.min(34, 240 / Math.max(1, rings.length));
        const active = archive.scope === yr || hoverYr === yr;
        return (
          <g
            key={yr}
            onClick={() => onSelectYear(yr)}
            onMouseEnter={() => setHoverYr(yr)}
            onMouseLeave={() => setHoverYr(null)}
            className="cursor-pointer"
          >
            <line
              x1={x}
              y1={y}
              x2={208}
              y2={ly}
              stroke={active ? ALMANAC.red : ALMANAC.ink}
              strokeWidth={active ? 1.0 : 0.5}
              strokeOpacity={active ? 0.9 : 0.55}
            />
            <circle cx={x} cy={y} r={active ? 3 : 2} fill={ALMANAC.red} />
            <text
              x={214}
              y={ly + 4}
              fontSize={11.5}
              fontFamily={SERIF}
              fontWeight={active ? 700 : 400}
              fill={active ? ALMANAC.red : ALMANAC.ink}
            >
              {yr}
            </text>
            <text x={246} y={ly + 3.5} fontSize={9.5} fontFamily={MONO} fill={ALMANAC.muted}>
              {fmtNum(vols[i])}
            </text>
          </g>
        );
      })}
    </svg>
  );
}

function EraTimeline({ archive }: { archive: Archive }) {
  const months = archive.timeline.months ?? [];
  const totals = archive.timeline.totals ?? [];
  const eras = archive.eras ?? [];
  const W = 1040;
  const H = 148;
  const { area, line, x } = useMemo(() => seriesPaths(totals, W, H, { curve: "basis" }), [totals]);

  if (months.length === 0) return null;

  const yearsTick = Array.from(new Set(months.map((m) => m.slice(0, 4))));

  return (
    <div>
      <svg viewBox={`0 0 ${W} ${H + 46}`} className="w-full h-auto">
        <defs>
          <pattern id="almanac-hatch" width="5" height="5" patternTransform="rotate(45)" patternUnits="userSpaceOnUse">
            <line x1="0" y1="0" x2="0" y2="5" stroke={ALMANAC.ink} strokeWidth="0.7" opacity="0.45" />
          </pattern>
        </defs>
        {eras.map((e, i) => {
          const x0 = x(e.startIdx);
          const x1 = e.endIdx >= months.length - 1 ? W : x(e.endIdx + 1);
          const w = Math.max(24, x1 - x0);
          return (
            <g key={e.index}>
              <rect x={x0} y={0} width={w} height={H} fill={ERA_TINTS[i % ERA_TINTS.length]} />
              {w >= 80 && (
                <>
                  <text x={x0 + 10} y={22} fontFamily={SERIF} fontSize={15.5} fontWeight={600} fill={ALMANAC.ink}>
                    {e.label}
                  </text>
                  {e.subtitle && (
                    <text x={x0 + 10} y={39} fontFamily={SERIF} fontSize={10.5} fontStyle="italic" fill={ALMANAC.muted}>
                      {e.subtitle}
                    </text>
                  )}
                </>
              )}
              {i > 0 && (
                <g>
                  <line x1={x0} y1={0} x2={x0} y2={H + 8} stroke={ALMANAC.red} strokeDasharray="2 3" />
                  {e.drift > 0 && (
                    <text x={x0} y={H + 22} textAnchor="middle" fontSize={10} fill={ALMANAC.red} fontFamily={SERIF}>
                      重心变化 {Math.round(e.drift)}%
                    </text>
                  )}
                </g>
              )}
            </g>
          );
        })}
        {/* Highlight single-year slice when scope != all */}
        {archive.scope !== "all" && (
          <rect
            x={x(archive.scopeStart)}
            y={0}
            width={Math.max(12, x(archive.scopeEnd) - x(archive.scopeStart))}
            height={H}
            fill="none"
            stroke={ALMANAC.red}
            strokeWidth={1.6}
          />
        )}
        <path d={area} fill="url(#almanac-hatch)" />
        <path d={line} fill="none" stroke={ALMANAC.ink} strokeWidth={1.35} />
        {yearsTick.map((yr) => {
          const idx = months.findIndex((m) => m.startsWith(yr));
          if (idx < 0) return null;
          return (
            <text key={yr} x={x(idx) + 2} y={H + 40} fontSize={11} fontFamily={SERIF} fill={ALMANAC.muted}>
              {yr}
            </text>
          );
        })}
      </svg>

      {eras.length > 0 && (
        <div
          className="grid gap-0 mt-3 border-t"
          style={{
            borderColor: ALMANAC.rule,
            gridTemplateColumns: `repeat(${Math.min(4, eras.length)}, minmax(0, 1fr))`,
          }}
        >
          {eras.slice(0, 4).map((e, i) => (
            <div
              key={e.index}
              className="pt-4 pr-4"
              style={{
                borderRight: i < Math.min(4, eras.length) - 1 ? `1px solid ${ALMANAC.rule}` : undefined,
                paddingLeft: i > 0 ? 18 : 0,
              }}
            >
              <div className="text-[10px] tracking-[0.22em]" style={{ color: ALMANAC.red, fontFamily: MONO }}>
                第 {ROMAN[i] ?? e.index} 期 · {e.startYm.replace("-", ".")}—{e.endYm.replace("-", ".")}
              </div>
              <div className="mt-1.5 text-[15px] font-semibold" style={{ fontFamily: SERIF }}>
                {e.label}
                <span className="ml-2 text-[11px] font-normal" style={{ color: ALMANAC.muted }}>
                  {Math.round(e.share * 100)}%
                </span>
              </div>
              <div className="mt-1.5 text-[12.5px] leading-6" style={{ fontFamily: SERIF, color: ALMANAC.inkSoft }}>
                {e.topics?.length > 0 && (
                  <div>
                    主线 <b style={{ color: ALMANAC.ink }}>{e.topics.slice(0, 2).join("、")}</b>
                  </div>
                )}
                {e.partners?.length > 0 && <div>同行 {e.partners.slice(0, 3).join("、")}</div>}
                {e.docs?.length > 0 && (
                  <div className="italic truncate" style={{ color: ALMANAC.muted }} title={e.docs[0]}>
                    代表作《{e.docs[0].replace(/\.[^.]+$/, "")}》
                  </div>
                )}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

export function ErasChapter({ archive, onSelectYear, onUpgrade }: Props) {
  const ov = archive.overview;
  const firstChar = ov.narrative ? ov.narrative.slice(0, 1) : "";
  const restNarrative = ov.narrative ? ov.narrative.slice(1) : "";

  return (
    <ChapterFrame
      id="ch-eras"
      index={0}
      title="职业年轮"
      en="CAREER RINGS"
      source={archive.sources.eras}
      onUpgrade={onUpgrade}
    >
      <div className="grid grid-cols-1 lg:grid-cols-[minmax(0,1fr)_410px] gap-10 items-center">
        <div className="min-w-0">
          <h1
            style={{ fontFamily: SERIF }}
            className="text-[44px] xl:text-[52px] leading-[1.14] font-semibold tracking-tight"
          >
            {ov.headline || `${fmtNum(ov.spanDays)} 天的工作年轮。`}
          </h1>
          {ov.narrative && (
            <p
              className="mt-5 text-[15px] leading-8 max-w-[560px]"
              style={{ fontFamily: SERIF, color: ALMANAC.inkSoft }}
            >
              <span
                className="float-left text-[52px] leading-[0.88] mr-2 mt-1 font-semibold"
                style={{ color: ALMANAC.red }}
              >
                {firstChar}
              </span>
              {restNarrative}
            </p>
          )}

          <div
            className="mt-7 grid grid-cols-2 sm:grid-cols-4 gap-y-4 border-t pt-5"
            style={{ borderColor: ALMANAC.ink }}
          >
            {[
              ["条消息", fmtNum(ov.messages)],
              ["位同事", fmtNum(ov.people)],
              ["份文件", fmtNum(ov.files)],
              ["个活跃日", fmtNum(ov.activeDays)],
            ].map(([label, val]) => (
              <div key={label}>
                <div style={{ fontFamily: SERIF }} className="text-[28px] leading-none tabular-nums">
                  {val}
                </div>
                <div className="mt-1.5 text-[11px] tracking-[0.2em]" style={{ color: ALMANAC.muted }}>
                  {label}
                </div>
              </div>
            ))}
          </div>
        </div>
        <TreeRingsSVG archive={archive} onSelectYear={onSelectYear} />
      </div>

      <div className="mt-11">
        <EraTimeline archive={archive} />
      </div>
    </ChapterFrame>
  );
}

export function RhythmChapter({ archive, onUpgrade }: Omit<Props, "onSelectYear">) {
  const rh = archive.rhythm;
  const chrono = rh.chrono ?? [];
  const isAll = archive.scope === "all";
  const [hoverDay, setHoverDay] = useState<{ date: string; count: number } | null>(null);

  const dayColor = (c: number, maxV: number) => {
    if (c <= 0) return "#E6DCC8";
    const t = Math.min(1, c / Math.max(1, maxV));
    if (t < 0.22) return "#DCC59A";
    if (t < 0.45) return "#C9A35C";
    if (t < 0.72) return "#B0702F";
    return "#8E2F17";
  };

  const ribbonData = useMemo(() => {
    const byYr: Record<string, { date: string; doy: number; count: number }[]> = {};
    let maxV = 1;
    const cal = rh.dayCalendar ?? {};
    for (const [date, count] of Object.entries(cal)) {
      if (count > maxV) maxV = count;
      const yr = date.slice(0, 4);
      const jan1 = Date.UTC(Number(yr), 0, 1);
      const cur = Date.UTC(Number(yr), Number(date.slice(5, 7)) - 1, Number(date.slice(8, 10)));
      const doy = Math.max(0, Math.min(365, Math.round((cur - jan1) / 86400000)));
      (byYr[yr] ??= []).push({ date, doy, count });
    }
    return { byYr, maxV: Math.max(10, Math.min(maxV, maxV * 0.72)) };
  }, [rh.dayCalendar]);

  const singleYearGrid = useMemo(
    () => (isAll ? null : buildYearCalendarGrid(archive.scope, rh.dayCalendar ?? {})),
    [isAll, archive.scope, rh.dayCalendar],
  );

  const maxHW = useMemo(() => {
    let m = 1;
    for (const row of rh.hourWeek ?? []) {
      for (const v of row) if (v > m) m = v;
    }
    return m;
  }, [rh.hourWeek]);

  return (
    <ChapterFrame
      id="ch-rhythm"
      index={1}
      title="时间节律"
      en="RHYTHM"
      source={archive.sources.rhythm}
      onUpgrade={onUpgrade}
    >
      <div className="grid grid-cols-1 lg:grid-cols-[minmax(0,1fr)_340px] gap-9">
        <div className="min-w-0">
          <div className="flex items-baseline justify-between mb-3">
            <div className="text-[12.5px] italic" style={{ color: ALMANAC.muted, fontFamily: SERIF }}>
              {isAll
                ? "每一竖线是一天，颜色越深消息越多——全历史工作日历，一卷看尽。"
                : `${archive.scope} 年 53 周日历热力图，最长连续活跃 ${rh.streak.days} 天。`}
            </div>
            {hoverDay && (
              <div className="text-[11.5px] tabular-nums" style={{ fontFamily: MONO, color: ALMANAC.red }}>
                {hoverDay.date} · {fmtNum(hoverDay.count)} 条
              </div>
            )}
          </div>

          {isAll ? (
            <svg viewBox={`0 0 1000 ${Math.max(1, chrono.length) * 30 + 12}`} className="w-full h-auto">
              {chrono.map((c, yi) => {
                const days = ribbonData.byYr[c.year] ?? [];
                return (
                  <g key={c.year} transform={`translate(0, ${yi * 30})`}>
                    <text x={0} y={17} fontSize={12} fontFamily={SERIF} fill={ALMANAC.ink}>
                      {c.year}
                    </text>
                    <rect x={44} y={4} width={950} height={18} fill="#E8DFCD" rx={1} />
                    {days.map((d) => (
                      <rect
                        key={d.date}
                        x={44 + d.doy * 2.6}
                        y={4}
                        width={2.2}
                        height={18}
                        fill={dayColor(d.count, ribbonData.maxV)}
                        onMouseEnter={() => setHoverDay({ date: d.date, count: d.count })}
                        onMouseLeave={() => setHoverDay(null)}
                      />
                    ))}
                  </g>
                );
              })}
            </svg>
          ) : (
            singleYearGrid && (
              <svg viewBox="0 0 800 120" className="w-full h-auto">
                {singleYearGrid.weeks.map((col, wi) =>
                  col.map((cell, ri) => (
                    <rect
                      key={cell.date}
                      x={wi * 14.6}
                      y={ri * 15}
                      width={12}
                      height={12}
                      rx={2}
                      fill={cell.inYear ? dayColor(cell.count, singleYearGrid.maxDay * 0.75) : "transparent"}
                      onMouseEnter={() => cell.inYear && setHoverDay({ date: cell.date, count: cell.count })}
                      onMouseLeave={() => setHoverDay(null)}
                    />
                  )),
                )}
              </svg>
            )
          )}

          {/* 7x24 Circadian Matrix */}
          <div className="mt-7 pt-5 border-t" style={{ borderColor: ALMANAC.ruleSoft }}>
            <div className="flex items-baseline justify-between mb-2.5">
              <span className="text-[12px] font-medium" style={{ fontFamily: SERIF }}>
                星期 × 24 小时作息光谱
              </span>
              <span className="text-[11px]" style={{ color: ALMANAC.muted }}>
                高峰时段 {String(rh.peakHour).padStart(2, "0")}:00 · 夜间占比 {rh.nightShare}% · 周末占比 {rh.weekendShare}%
              </span>
            </div>
            <div className="grid gap-[2px]" style={{ gridTemplateColumns: "34px repeat(24, minmax(0, 1fr))" }}>
              <div />
              {Array.from({ length: 24 }, (_, h) => (
                <div key={h} className="text-[9px] text-center" style={{ fontFamily: MONO, color: ALMANAC.muted }}>
                  {h % 3 === 0 ? String(h).padStart(2, "0") : ""}
                </div>
              ))}
              {WEEKDAYS_ZH.map((wd, wi) => (
                <div key={wd} className="contents">
                  <div className="text-[10px] flex items-center" style={{ color: ALMANAC.muted, fontFamily: SERIF }}>
                    {wd}
                  </div>
                  {Array.from({ length: 24 }, (_, h) => {
                    const v = rh.hourWeek?.[wi]?.[h] ?? 0;
                    const ratio = v / maxHW;
                    const night = h >= 22 || h < 5;
                    return (
                      <div
                        key={h}
                        title={`${wd} ${String(h).padStart(2, "0")}:00 · ${fmtNum(v)} 条`}
                        className="h-[15px] rounded-[1px]"
                        style={{
                          background: night && ratio > 0.08 ? ALMANAC.red : ALMANAC.ink,
                          opacity: v === 0 ? 0.05 : 0.14 + ratio * 0.84,
                        }}
                      />
                    );
                  })}
                </div>
              ))}
            </div>
          </div>
        </div>

        {/* Yearly Chronotype Table + Extremes */}
        <div className="space-y-5">
          <table className="w-full text-[12.5px]" style={{ fontFamily: SERIF }}>
            <thead>
              <tr
                className="border-b text-[10px] tracking-[0.16em]"
                style={{ borderColor: ALMANAC.ink, color: ALMANAC.muted }}
              >
                <th className="text-left py-1.5 font-normal">年份</th>
                <th className="font-normal">首条</th>
                <th className="font-normal">末条</th>
                <th className="font-normal">夜间</th>
                <th className="text-right font-normal">回复中位</th>
              </tr>
            </thead>
            <tbody>
              {chrono.map((c) => {
                const hi = archive.scope === c.year;
                return (
                  <tr
                    key={c.year}
                    className="border-b"
                    style={{
                      borderColor: ALMANAC.ruleSoft,
                      background: hi ? "#ECE1CC" : undefined,
                    }}
                  >
                    <td className="py-1.5 font-medium">{c.year}</td>
                    <td className="text-center tabular-nums" style={{ fontFamily: MONO }}>
                      {c.firstMedian}
                    </td>
                    <td
                      className="text-center tabular-nums"
                      style={{
                        fontFamily: MONO,
                        color: c.lastMedian >= "21:00" ? ALMANAC.red : undefined,
                      }}
                    >
                      {c.lastMedian}
                    </td>
                    <td className="text-center tabular-nums">{c.nightShare}%</td>
                    <td className="text-right tabular-nums" style={{ color: ALMANAC.muted }}>
                      {fmtSecDuration(c.replyMedianSec)}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>

          <div
            className="grid grid-cols-2 gap-3 p-3.5 border"
            style={{ background: ALMANAC.card, borderColor: ALMANAC.rule }}
          >
            <div>
              <div className="text-[10px] tracking-[0.2em]" style={{ color: ALMANAC.red }}>
                最晚一夜
              </div>
              <div style={{ fontFamily: SERIF }} className="text-[22px] mt-0.5 tabular-nums">
                {rh.latestNight?.time || "--:--"}
              </div>
              <div className="text-[11px] truncate" style={{ color: ALMANAC.muted }}>
                {rh.latestNight?.date || "暂无记录"}
                {rh.latestNight?.convTitle ? ` · ${rh.latestNight.convTitle}` : ""}
              </div>
            </div>
            <div>
              <div className="text-[10px] tracking-[0.2em]" style={{ color: ALMANAC.teal }}>
                最长连续活跃
              </div>
              <div style={{ fontFamily: SERIF }} className="text-[22px] mt-0.5 tabular-nums">
                {rh.streak?.days || 0} 天
              </div>
              <div className="text-[11px] truncate" style={{ color: ALMANAC.muted }}>
                {rh.streak?.start ? `${rh.streak.start} 至 ${rh.streak.end}` : "暂无记录"}
              </div>
            </div>
          </div>
        </div>
      </div>
    </ChapterFrame>
  );
}
