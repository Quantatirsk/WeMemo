import { useMemo, useState } from "react";
import type { Archive, PersonLife } from "../../mygo";
import { ChapterFrame } from "../ChapterFrame";
import { constellationLayout, expandLayers, seriesPaths } from "../charts";
import { ALMANAC, EARTH_PALETTE, ERA_TINTS, MONO, SERIF, fmtNum } from "../theme";

interface Props {
  archive: Archive;
  onSelectPerson: (p: { uid: string; name: string; chatId?: string }) => void;
  onJumpToChat?: (convLid: string, msgLid?: string) => void;
  onUpgrade?: () => void;
}

export function RelationsChapter({ archive, onSelectPerson, onUpgrade }: Props) {
  const rel = archive.relations;
  const months = archive.timeline.months ?? [];
  const eras = archive.eras ?? [];
  const people = (rel.people ?? []).slice(0, 12);
  const [hoverUid, setHoverUid] = useState<string | null>(null);

  const W = 720;
  const RH = 36;
  const n = Math.max(1, months.length);
  const xAt = (i: number) => (i / Math.max(1, n - 1)) * W;
  const yearsTick = Array.from(new Set(months.map((m) => m.slice(0, 4))));

  const maxPersonMonth = useMemo(() => {
    let m = 1;
    for (const p of people) {
      for (const v of p.monthly ?? []) if (v > m) m = v;
    }
    return m;
  }, [people]);

  const nodes = useMemo(() => constellationLayout(rel.nodes ?? [], 56, 152), [rel.nodes]);
  const nodePos = useMemo(() => new Map(nodes.map((nd) => [nd.uid, nd])), [nodes]);

  const statusTag = (p: PersonLife) => {
    if (p.trend === "heating") return { text: `${p.direction || "协作"} ↗`, color: ALMANAC.red };
    if (p.status === "new") return { text: "近期新识", color: ALMANAC.teal };
    if (p.status === "dormant") return { text: "已沉寂", color: ALMANAC.muted };
    if (p.trend === "cooling") return { text: "近期回落 ↘", color: ALMANAC.muted };
    return { text: p.direction || "持续稳定", color: ALMANAC.inkSoft };
  };

  return (
    <ChapterFrame
      id="ch-relations"
      index={2}
      title="人际星图"
      en="RELATIONSHIP LIFELINES"
      source={archive.sources.relations}
      onUpgrade={onUpgrade}
    >
      <div className="flex flex-wrap items-baseline justify-between gap-4 mb-5">
        <p className="text-[14.5px] leading-7 max-w-[740px]" style={{ fontFamily: SERIF, color: ALMANAC.inkSoft }}>
          每一条曲线是一段工作关系的一生：<span style={{ color: ALMANAC.muted }}>○ 初识</span>、
          <span style={{ color: ALMANAC.red }}>● 高峰</span>、× 沉寂。
          {rel.longestName && (
            <>
              最久的同行者是 <b style={{ color: ALMANAC.ink }}>{rel.longestName}</b>（共 {fmtNum(rel.longestDays)} 天），
            </>
          )}
          双向私聊主动发起占比 <b>{Math.round((rel.reciprocity ?? 0.5) * 100)}%</b>。点击任意姓名可展开同事协作画像。
        </p>
        <div className="flex gap-5 text-[12px]" style={{ fontFamily: SERIF }}>
          <span>
            活跃 <b>{rel.activeTies}</b>
          </span>
          <span style={{ color: ALMANAC.teal }}>
            新识 <b>{rel.newTies}</b>
          </span>
          <span style={{ color: ALMANAC.muted }}>
            沉寂 <b>{rel.dormantTies}</b>
          </span>
        </div>
      </div>

      {/* Relationship Lifelines */}
      {people.length > 0 && (
        <svg viewBox={`0 0 ${W + 360} ${people.length * RH + 32}`} className="w-full h-auto">
          {eras.map((e, i) => (
            <rect
              key={e.index}
              x={196 + xAt(e.startIdx)}
              y={22}
              width={Math.max(8, xAt(e.endIdx) - xAt(e.startIdx))}
              height={people.length * RH}
              fill={ERA_TINTS[i % ERA_TINTS.length]}
              opacity={0.55}
            />
          ))}
          {yearsTick.map((yr) => {
            const idx = months.findIndex((m) => m.startsWith(yr));
            return (
              <text
                key={yr}
                x={196 + xAt(Math.max(0, idx))}
                y={14}
                fontSize={10.5}
                fill={ALMANAC.muted}
                fontFamily={SERIF}
              >
                {yr}
              </text>
            );
          })}
          {people.map((p, r) => {
            const series = p.monthly ?? [];
            const localMax = Math.max(4, ...series, maxPersonMonth * 0.28);
            const { area } = seriesPaths(series, W, RH - 10, { maxV: localMax, curve: "basis" });
            const firstIdx = Math.max(0, months.indexOf(p.first));
            const peakIdx = Math.max(0, months.indexOf(p.peakYm));
            const lastIdx = Math.max(0, months.indexOf(p.last));
            const tag = statusTag(p);
            const isHover = hoverUid === p.uid;
            return (
              <g
                key={p.uid}
                transform={`translate(0, ${22 + r * RH})`}
                onClick={() => onSelectPerson({ uid: p.uid, name: p.name, chatId: p.chatId })}
                onMouseEnter={() => setHoverUid(p.uid)}
                onMouseLeave={() => setHoverUid(null)}
                className="cursor-pointer"
              >
                {isHover && <rect x={0} y={0} width={W + 360} height={RH} fill={ALMANAC.paper2} opacity={0.7} />}
                <text
                  x={4}
                  y={RH / 2 + 4}
                  fontFamily={SERIF}
                  fontSize={14}
                  fontWeight={isHover ? 700 : 500}
                  fill={isHover ? ALMANAC.red : ALMANAC.ink}
                >
                  {p.name}
                </text>
                <text x={72} y={RH / 2 + 4} fontSize={10} fill={ALMANAC.muted}>
                  {(p.l2Dept || p.dept || "").slice(0, 8)}
                </text>
                <g transform="translate(196, 5)">
                  <line x1={0} x2={W} y1={RH - 10} y2={RH - 10} stroke={ALMANAC.rule} strokeWidth={0.6} />
                  <path
                    d={area}
                    fill={p.status === "dormant" ? "#9C9080" : isHover ? ALMANAC.red : ALMANAC.ink}
                    opacity={p.status === "dormant" ? 0.52 : 0.84}
                  />
                  <circle cx={xAt(firstIdx)} cy={RH - 10} r={2.8} fill={ALMANAC.paper} stroke={ALMANAC.ink} />
                  <circle cx={xAt(peakIdx)} cy={3} r={2.6} fill={ALMANAC.red} />
                  {p.status === "dormant" && (
                    <text x={xAt(lastIdx) + 5} y={RH - 10} fontSize={10} fill={ALMANAC.muted}>
                      ×
                    </text>
                  )}
                </g>
                <text
                  x={196 + W + 14}
                  y={RH / 2 + 4}
                  fontFamily={SERIF}
                  fontStyle="italic"
                  fontSize={11.5}
                  fill={tag.color}
                >
                  {tag.text} · {fmtNum(p.scopeTotal)}
                </text>
              </g>
            );
          })}
        </svg>
      )}

      {/* Lower 3-column insight strip: Annual Tie Flow | Structural Brokers | Ego Constellation */}
      <div
        className="mt-9 grid grid-cols-1 lg:grid-cols-[260px_minmax(0,1fr)_340px] gap-7 pt-6 border-t"
        style={{ borderColor: ALMANAC.rule }}
      >
        {/* Annual Tie Flow */}
        <div>
          <div className="text-[12px] font-semibold mb-3" style={{ fontFamily: SERIF }}>
            逐年关系流转（新增 / 延续 / 沉寂）
          </div>
          <div className="space-y-2.5">
            {(rel.yearFlow ?? []).map((f) => {
              const mx = Math.max(1, ...(rel.yearFlow ?? []).map((t) => t.active));
              return (
                <div key={f.year} className="text-[11.5px]">
                  <div className="flex justify-between mb-0.5" style={{ fontFamily: MONO }}>
                    <span style={{ fontFamily: SERIF, fontWeight: 600 }}>{f.year}</span>
                    <span style={{ color: ALMANAC.muted }}>
                      +{f.new}新 / {f.continued}续 / -{f.lost}淡
                    </span>
                  </div>
                  <div className="h-2.5 flex rounded-[1px] overflow-hidden" style={{ background: ALMANAC.paper2 }}>
                    <div style={{ width: `${(f.continued / mx) * 100}%`, background: ALMANAC.ink }} />
                    <div style={{ width: `${(f.new / mx) * 100}%`, background: ALMANAC.teal }} />
                  </div>
                </div>
              );
            })}
          </div>
        </div>

        {/* Structural Brokers */}
        <div className="min-w-0">
          <div className="text-[12px] font-semibold mb-3" style={{ fontFamily: SERIF }}>
            跨部门关键桥梁人物
          </div>
          {(rel.brokers ?? []).length === 0 ? (
            <div className="text-[12px] italic" style={{ color: ALMANAC.muted, fontFamily: SERIF }}>
              当前范围暂无足够的跨部门协作记录。
            </div>
          ) : (
            <div className="space-y-2">
              {(rel.brokers ?? []).slice(0, 6).map((b, i) => {
                const bridgedText = `连接 ${(b.bridged ?? []).slice(0, 3).join(" · ")}`;
                return (
                  <button
                    key={b.uid}
                    type="button"
                    onClick={() => onSelectPerson({ uid: b.uid, name: b.name })}
                    className="w-full min-w-0 text-left flex items-center gap-2.5 py-1.5 border-b hover:opacity-75 cursor-pointer"
                    style={{ borderColor: ALMANAC.ruleSoft }}
                  >
                    <span
                      className="text-[11px] w-4 shrink-0 whitespace-nowrap tabular-nums"
                      style={{ fontFamily: MONO, color: ALMANAC.red }}
                    >
                      {i + 1}
                    </span>
                    <span className="text-[13.5px] font-medium shrink-0 whitespace-nowrap" style={{ fontFamily: SERIF }}>
                      {b.name}
                    </span>
                    {b.dept && (
                      <span
                        className="text-[11px] shrink-0 max-w-[112px] truncate whitespace-nowrap"
                        style={{ color: ALMANAC.muted }}
                        title={b.dept}
                      >
                        {b.dept}
                      </span>
                    )}
                    <span
                      className="min-w-0 flex-1 text-right text-[11px] truncate whitespace-nowrap"
                      style={{ color: ALMANAC.inkSoft }}
                      title={bridgedText}
                    >
                      {bridgedText}
                    </span>
                    <span
                      className="text-[11px] tabular-nums shrink-0 whitespace-nowrap w-7 text-right"
                      style={{ fontFamily: MONO, color: ALMANAC.red }}
                    >
                      {Math.round(b.score)}
                    </span>
                  </button>
                );
              })}
            </div>
          )}
        </div>

        {/* Ego Constellation */}
        <div className="border p-3" style={{ background: ALMANAC.card, borderColor: ALMANAC.rule }}>
          <div className="text-[11px] tracking-[0.18em] mb-1" style={{ color: ALMANAC.muted, fontFamily: SERIF }}>
            核心协作星图 · 点击查看画像
          </div>
          <svg viewBox="-185 -180 370 360" className="w-full h-auto">
            {[62, 110, 154].map((r) => (
              <circle
                key={r}
                r={r}
                fill="none"
                stroke={ALMANAC.rule}
                strokeWidth={0.6}
                strokeDasharray="2 4"
              />
            ))}
            {(rel.edges ?? []).map((ed, idx) => {
              const a = nodePos.get(ed.source);
              const b = nodePos.get(ed.target);
              if (!a || !b) return null;
              const isSelfEdge = a.isSelf || b.isSelf;
              return (
                <line
                  key={idx}
                  x1={a.x}
                  y1={a.y}
                  x2={b.x}
                  y2={b.y}
                  stroke={isSelfEdge ? ALMANAC.ink : ALMANAC.rule}
                  strokeOpacity={isSelfEdge ? 0.32 : 0.45}
                  strokeWidth={isSelfEdge ? 1.1 : 0.6}
                />
              );
            })}
            {nodes.map((nd) => (
              <g
                key={nd.uid}
                transform={`translate(${nd.x},${nd.y})`}
                onClick={() => !nd.isSelf && onSelectPerson({ uid: nd.uid, name: nd.name })}
                className={nd.isSelf ? undefined : "cursor-pointer"}
              >
                <circle
                  r={nd.isSelf ? 12 : 4 + nd.normW * 6.5}
                  fill={nd.isSelf ? ALMANAC.red : nd.role === "broker" ? ALMANAC.teal : ALMANAC.ink}
                  stroke={ALMANAC.card}
                  strokeWidth={1.5}
                />
                <text
                  y={nd.isSelf ? 24 : -9 - nd.normW * 5}
                  textAnchor="middle"
                  fontSize={nd.isSelf ? 11 : 10}
                  fontFamily={SERIF}
                  fill={nd.isSelf ? ALMANAC.red : ALMANAC.ink}
                  fontWeight={nd.isSelf ? 700 : 400}
                >
                  {nd.name}
                </text>
              </g>
            ))}
          </svg>
        </div>
      </div>
    </ChapterFrame>
  );
}

export function OrgChapter({ archive, onJumpToChat, onUpgrade }: Omit<Props, "onSelectPerson">) {
  const org = archive.org;
  const depts = org.depts ?? [];
  const yearShare = org.yearShare ?? [];

  const W = 580;
  const H = 200;
  const stacked = useMemo(() => {
    if (depts.length === 0 || yearShare.length === 0) return [];
    const series = depts.map((_, di) => yearShare.map((ys) => ys.values?.[di] ?? 0));
    return expandLayers(series, W, H);
  }, [depts, yearShare]);

  return (
    <ChapterFrame
      id="ch-org"
      index={3}
      title="组织版图"
      en="ORG ATLAS"
      source={archive.sources.org}
      onUpgrade={onUpgrade}
    >
      <div className="grid grid-cols-1 lg:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)] gap-10">
        {/* Stacked Area: L2 Dept Share Evolution */}
        <div className="min-w-0">
          <div className="text-[12.5px] italic mb-3" style={{ color: ALMANAC.muted, fontFamily: SERIF }}>
            各部门协作占比逐年变化（呈现跨部门协作范围如何拓展）
          </div>
          {stacked.length > 0 ? (
            <svg viewBox={`0 0 ${W + 130} ${H + 28}`} className="w-full h-auto">
              {stacked.map((l) => (
                <path
                  key={l.key}
                  d={l.path}
                  fill={EARTH_PALETTE[l.key % EARTH_PALETTE.length]}
                  opacity={0.86}
                  stroke={ALMANAC.paper}
                  strokeWidth={0.9}
                />
              ))}
              {stacked.map((l) => (
                <text
                  key={l.key}
                  x={W + 8}
                  y={l.endY + 4}
                  fontSize={11}
                  fontFamily={SERIF}
                  fill={EARTH_PALETTE[l.key % EARTH_PALETTE.length]}
                >
                  {depts[l.key]}
                </text>
              ))}
              {yearShare.map((ys, i) => {
                const xPos = yearShare.length === 1 ? W / 2 : (i / (yearShare.length - 1)) * W;
                return (
                  <text
                    key={ys.year}
                    x={xPos}
                    y={H + 18}
                    textAnchor={i === 0 ? "start" : i === yearShare.length - 1 ? "end" : "middle"}
                    fontSize={11}
                    fontFamily={SERIF}
                    fill={ALMANAC.muted}
                  >
                    {ys.year}
                  </text>
                );
              })}
            </svg>
          ) : (
            <div className="p-6 border text-[13px] italic" style={{ borderColor: ALMANAC.rule, color: ALMANAC.muted }}>
              当前通讯录未包含部门层级信息，已自动保留下方群聊版图。
            </div>
          )}

          {/* Dept Matrix Table */}
          {(org.matrix ?? []).length > 0 && (
            <div className="mt-5">
              <table className="w-full text-[12.5px] table-fixed" style={{ fontFamily: SERIF }}>
                <thead>
                  <tr className="border-b text-[10px] whitespace-nowrap" style={{ borderColor: ALMANAC.ink, color: ALMANAC.muted }}>
                    <th className="w-[34%] text-left py-1.5 pr-2 font-normal">协同单位</th>
                    <th className="w-[14%] text-right px-2 font-normal">人数</th>
                    <th className="w-[18%] text-right px-2 font-normal">互动占比</th>
                    <th className="w-[34%] text-right pl-2 font-normal">核心接口人</th>
                  </tr>
                </thead>
                <tbody>
                  {(org.matrix ?? []).slice(0, 7).map((row) => {
                    const topPeopleText = (row.topPeople ?? []).slice(0, 3).join("、");
                    return (
                      <tr key={row.dept} className="border-b" style={{ borderColor: ALMANAC.ruleSoft }}>
                        <td className="py-1.5 pr-2 font-medium truncate whitespace-nowrap" title={row.dept}>
                          {row.dept}
                        </td>
                        <td className="px-2 text-right tabular-nums whitespace-nowrap" style={{ fontFamily: MONO }}>
                          {row.people}
                        </td>
                        <td className="px-2 text-right tabular-nums whitespace-nowrap" style={{ color: ALMANAC.red, fontFamily: MONO }}>
                          {Math.round(row.share * 100)}%
                        </td>
                        <td
                          className="pl-2 text-right text-[11.5px] truncate whitespace-nowrap"
                          style={{ color: ALMANAC.muted }}
                          title={topPeopleText}
                        >
                          {topPeopleText}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>

        {/* Group Lifecycles & Owner Role */}
        <div className="min-w-0">
          <div className="flex flex-wrap items-baseline justify-between gap-2 mb-3">
            <span className="text-[12.5px] font-semibold" style={{ fontFamily: SERIF }}>
              重点群聊生命周期与我在群里的角色
            </span>
            <div className="flex gap-2 text-[10.5px]">
              {(org.roleMix ?? []).map((rm) => (
                <span
                  key={rm.word}
                  className="px-1.5 py-0.5 border"
                  style={{ borderColor: ALMANAC.rule, background: ALMANAC.card }}
                >
                  {rm.word} {rm.count}
                </span>
              ))}
            </div>
          </div>

          <div className="space-y-2">
            {(org.groups ?? []).slice(0, 9).map((g) => (
              <button
                key={g.chatId}
                type="button"
                onClick={() => onJumpToChat?.(g.chatId)}
                className="w-full text-left px-3 py-2 border hover:bg-[#EDE4D1] transition-colors cursor-pointer"
                style={{ borderColor: ALMANAC.ruleSoft, background: ALMANAC.card }}
              >
                <div className="flex items-baseline gap-2">
                  <span className="text-[13.5px] font-medium truncate flex-1" style={{ fontFamily: SERIF }}>
                    {g.name}
                  </span>
                  <span
                    className="text-[10px] px-1.5 py-0.5 border shrink-0"
                    style={{
                      borderColor: g.role === "发起者" || g.role === "核心" ? ALMANAC.red : ALMANAC.rule,
                      color: g.role === "发起者" || g.role === "核心" ? ALMANAC.red : ALMANAC.muted,
                    }}
                  >
                    {g.role}
                  </span>
                  <span className="text-[11px] tabular-nums shrink-0" style={{ fontFamily: MONO, color: ALMANAC.muted }}>
                    {fmtNum(g.scopeTotal)} 条
                  </span>
                </div>
                <div className="mt-1 flex items-center justify-between text-[11px]" style={{ color: ALMANAC.muted }}>
                  <span>
                    {g.first} — {g.last} · 活跃 {g.activeMonths} 个月 · 约 {g.members} 人
                  </span>
                  <span>我的发言 {Math.round(g.myShare * 100)}%</span>
                </div>
              </button>
            ))}
          </div>
        </div>
      </div>
    </ChapterFrame>
  );
}
