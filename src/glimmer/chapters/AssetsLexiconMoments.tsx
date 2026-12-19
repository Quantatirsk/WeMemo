import { useState } from "react";
import { ArrowRight, Flame, GitBranch, Sparkles } from "lucide-react";
import type { Archive } from "../../mygo";
import { ChapterFrame } from "../ChapterFrame";
import { ALMANAC, EARTH_PALETTE, MONO, SERIF, fmtNum } from "../theme";

interface CommonProps {
  archive: Archive;
  onJumpToChat?: (convLid: string, msgLid?: string) => void;
  onUpgrade?: () => void;
}

export function AssetsChapter({ archive, onJumpToChat, onUpgrade }: CommonProps) {
  const ast = archive.assets;
  const yearly = ast.yearly ?? [];
  const [visIdx, setVisIdx] = useState(0);
  const maxYearAssets = Math.max(1, ...yearly.map((y) => y.files + y.images + y.voice + y.videos));

  const visualBuckets = ast.visual ?? [];
  const activeVisual = visualBuckets[Math.min(visIdx, Math.max(0, visualBuckets.length - 1))];

  return (
    <ChapterFrame
      id="ch-assets"
      index={6}
      title="知识资产"
      en="KNOWLEDGE ASSETS"
      source={archive.sources.assets}
      onUpgrade={onUpgrade}
    >
      {/* Yearly multimodal output + File extension mix */}
      <div className="grid grid-cols-1 lg:grid-cols-[1.2fr_1fr] gap-8 mb-8">
        <div>
          <div className="text-[12px] font-semibold mb-3" style={{ fontFamily: SERIF }}>
            逐年多模态资产流转（文件 / 图片 / 语音视频）
          </div>
          <div className="space-y-2.5">
            {yearly.map((y) => {
              const tot = y.files + y.images + y.voice + y.videos;
              return (
                <div key={y.year} className="text-[11.5px]">
                  <div className="flex justify-between mb-1">
                    <span style={{ fontFamily: SERIF, fontWeight: 600 }}>{y.year}</span>
                    <span style={{ fontFamily: MONO, color: ALMANAC.muted }}>
                      文件 {fmtNum(y.files)} · 图片 {fmtNum(y.images)} · 音视频 {fmtNum(y.voice + y.videos)}
                    </span>
                  </div>
                  <div className="h-3 flex overflow-hidden rounded-[1px]" style={{ background: ALMANAC.paper2 }}>
                    <div style={{ width: `${(y.files / maxYearAssets) * 100}%`, background: ALMANAC.red }} />
                    <div style={{ width: `${(y.images / maxYearAssets) * 100}%`, background: ALMANAC.teal }} />
                    <div style={{ width: `${((y.voice + y.videos) / maxYearAssets) * 100}%`, background: ALMANAC.ochre }} />
                  </div>
                  {tot === 0 && <div className="text-[10px]" style={{ color: ALMANAC.muted }}>暂无媒体流转</div>}
                </div>
              );
            })}
          </div>
          <div className="mt-3 flex flex-wrap gap-2">
            {(ast.fileTypes ?? []).map((ft) => (
              <span
                key={ft.word}
                className="text-[11px] px-2 py-0.5 border uppercase"
                style={{ borderColor: ALMANAC.rule, background: ALMANAC.card, fontFamily: MONO }}
              >
                .{ft.word} <span style={{ color: ALMANAC.muted }}>{fmtNum(ft.count)}</span>
              </span>
            ))}
          </div>
        </div>

        {/* High-Resonance Document Hall of Fame */}
        <div>
          <div className="text-[12px] font-semibold mb-3 flex items-center gap-1.5" style={{ fontFamily: SERIF }}>
            <Flame className="w-3.5 h-3.5" style={{ color: ALMANAC.red }} />
            高共振文档名人堂（引发最多跨群讨论的文档）
          </div>
          {(ast.resonance ?? []).length === 0 ? (
            <div className="text-[12px] italic" style={{ color: ALMANAC.muted }}>
              当前范围暂无高共振文档记录。
            </div>
          ) : (
            <div className="space-y-2">
              {(ast.resonance ?? []).slice(0, 6).map((d, i) => (
                <button
                  key={i}
                  type="button"
                  onClick={() => d.convLid && onJumpToChat?.(d.convLid, d.msgLid)}
                  className="w-full text-left px-3 py-2 border hover:bg-[#EDE4D1] transition-colors cursor-pointer"
                  style={{ borderColor: ALMANAC.ruleSoft, background: ALMANAC.card }}
                >
                  <div className="flex items-baseline gap-2">
                    <span className="text-[11px] tabular-nums" style={{ fontFamily: MONO, color: ALMANAC.red }}>
                      #{i + 1}
                    </span>
                    <span className="text-[13px] font-medium truncate flex-1" style={{ fontFamily: SERIF }}>
                      {d.name}
                    </span>
                    <span className="text-[10.5px] shrink-0" style={{ fontFamily: MONO, color: ALMANAC.teal }}>
                      {d.replies} 讨论 · {d.convs} 群
                    </span>
                  </div>
                  <div className="mt-0.5 text-[11px]" style={{ color: ALMANAC.muted }}>
                    {d.sender ? `${d.sender} · ` : ""}
                    {d.convTitle} · {d.time}
                  </div>
                </button>
              ))}
            </div>
          )}
        </div>
      </div>

      {/* Document Version Lineages + Multi-Sender Cascades */}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-8 pt-6 border-t" style={{ borderColor: ALMANAC.rule }}>
        <div>
          <div className="text-[12px] font-semibold mb-3 flex items-center gap-1.5" style={{ fontFamily: SERIF }}>
            <GitBranch className="w-3.5 h-3.5" style={{ color: ALMANAC.teal }} />
            文档演化血缘（跨版本 / 跨格式演进链）
          </div>
          {(ast.lineages ?? []).length === 0 ? (
            <div className="text-[12px] italic" style={{ color: ALMANAC.muted }}>
              当前范围未检测到多版本演化文档。
            </div>
          ) : (
            <div className="space-y-3">
              {(ast.lineages ?? []).slice(0, 5).map((lin, i) => (
                <div key={i} className="p-3 border" style={{ borderColor: ALMANAC.ruleSoft, background: ALMANAC.card }}>
                  <div className="flex items-baseline gap-2">
                    <span className="text-[13px] font-semibold truncate flex-1" style={{ fontFamily: SERIF }}>
                      {lin.title}
                    </span>
                    {lin.crossFormat && (
                      <span
                        className="text-[10px] px-1.5 py-0.5 border shrink-0"
                        style={{ borderColor: ALMANAC.red, color: ALMANAC.red }}
                      >
                        跨格式
                      </span>
                    )}
                    <span className="text-[10.5px] shrink-0" style={{ fontFamily: MONO, color: ALMANAC.muted }}>
                      {lin.versions?.length ?? 0} 版
                    </span>
                  </div>
                  <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[11px]">
                    {(lin.versions ?? []).slice(0, 5).map((v, vi) => (
                      <span key={vi} className="inline-flex items-center gap-1">
                        {vi > 0 && <ArrowRight className="w-3 h-3" style={{ color: ALMANAC.muted }} />}
                        <button
                          type="button"
                          onClick={() => v.convLid && onJumpToChat?.(v.convLid, v.msgLid)}
                          className="px-1.5 py-0.5 border hover:bg-[#EDE4D1] cursor-pointer max-w-[170px] truncate"
                          style={{ borderColor: ALMANAC.rule, background: ALMANAC.paper }}
                          title={`${v.name} · ${v.sender || ""} · ${v.time}`}
                        >
                          {v.name}
                        </button>
                      </span>
                    ))}
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>

        <div>
          <div className="text-[12px] font-semibold mb-3" style={{ fontFamily: SERIF }}>
            文件跨群传播链（多人接力 vs 单人广播）
          </div>
          {(ast.cascades ?? []).length === 0 ? (
            <div className="text-[12px] italic" style={{ color: ALMANAC.muted }}>
              当前范围未检测到跨会话流转的同 MD5 文件。
            </div>
          ) : (
            <div className="space-y-3">
              {(ast.cascades ?? []).slice(0, 5).map((c, i) => (
                <div key={i} className="p-3 border" style={{ borderColor: ALMANAC.ruleSoft, background: ALMANAC.card }}>
                  <div className="flex items-baseline gap-2">
                    <span
                      className="text-[10px] px-1.5 py-0.5 border shrink-0"
                      style={{
                        borderColor: c.kind === "cascade" ? ALMANAC.red : ALMANAC.muted,
                        color: c.kind === "cascade" ? ALMANAC.red : ALMANAC.muted,
                      }}
                    >
                      {c.kind === "cascade" ? "多人接力" : "单人广播"}
                    </span>
                    <span className="text-[13px] font-medium truncate flex-1" style={{ fontFamily: SERIF }}>
                      {c.name}
                    </span>
                    <span className="text-[10.5px] shrink-0" style={{ fontFamily: MONO, color: ALMANAC.muted }}>
                      {c.convs} 会话 · {c.span}
                    </span>
                  </div>
                  <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[11px]" style={{ color: ALMANAC.inkSoft }}>
                    {(c.hops ?? []).slice(0, 4).map((h, hi) => (
                      <span key={hi} className="inline-flex items-center gap-1">
                        {hi > 0 && <ArrowRight className="w-3 h-3" style={{ color: ALMANAC.muted }} />}
                        <button
                          type="button"
                          onClick={() => h.convLid && onJumpToChat?.(h.convLid, h.msgLid)}
                          className="underline decoration-dotted hover:text-[#B23A1E] cursor-pointer"
                        >
                          {h.sender}→{h.convTitle}
                        </button>
                      </span>
                    ))}
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      {/* Zero-OCR Visual Taxonomy Gallery */}
      <div className="mt-7 pt-6 border-t" style={{ borderColor: ALMANAC.rule }}>
        <div className="flex flex-wrap items-baseline justify-between gap-2 mb-3">
          <span className="text-[12px] font-semibold" style={{ fontFamily: SERIF }}>
            零 OCR 视觉资产分类画廊
            {ast.classified > 0 && (
              <span className="ml-2 font-normal text-[11px]" style={{ color: ALMANAC.muted }}>
                已分类 {fmtNum(ast.classified)} / {fmtNum(ast.images)} 张图片
              </span>
            )}
          </span>
          {ast.visualNote && (
            <span className="text-[11px] italic" style={{ color: ALMANAC.muted, fontFamily: SERIF }}>
              {ast.visualNote}
            </span>
          )}
        </div>
        {visualBuckets.length > 0 && (
          <>
            <div className="flex flex-wrap gap-2 mb-3">
              {visualBuckets.map((vb, i) => (
                <button
                  key={vb.key}
                  type="button"
                  onClick={() => setVisIdx(i)}
                  className="px-2.5 py-1 text-[11.5px] border cursor-pointer"
                  style={{
                    fontFamily: SERIF,
                    borderColor: i === visIdx ? ALMANAC.red : ALMANAC.rule,
                    background: i === visIdx ? ALMANAC.card : "transparent",
                    color: i === visIdx ? ALMANAC.red : ALMANAC.inkSoft,
                  }}
                >
                  {vb.label} · {fmtNum(vb.count)} ({Math.round(vb.share * 100)}%)
                </button>
              ))}
            </div>
            {activeVisual && (activeVisual.samples ?? []).length > 0 && (
              <div className="grid grid-cols-4 sm:grid-cols-8 gap-2">
                {activeVisual.samples.slice(0, 8).map((sm, i) => (
                  <button
                    key={i}
                    type="button"
                    onClick={() => sm.convLid && onJumpToChat?.(sm.convLid, sm.msgLid)}
                    className="aspect-square border overflow-hidden hover:opacity-85 cursor-pointer"
                    style={{ borderColor: ALMANAC.rule, background: ALMANAC.paper2 }}
                    title={`${sm.convTitle || ""} · ${sm.sender || ""} · ${sm.time || ""}`}
                  >
                    {sm.mediaUrl ? (
                      <img src={sm.mediaUrl} alt="" className="w-full h-full object-cover" loading="lazy" />
                    ) : (
                      <div className="w-full h-full flex items-center justify-center text-[10px]" style={{ color: ALMANAC.muted }}>
                        图片
                      </div>
                    )}
                  </button>
                ))}
              </div>
            )}
          </>
        )}
      </div>
    </ChapterFrame>
  );
}

export function LexiconChapter({
  archive,
  onSearchWord,
  onUpgrade,
}: {
  archive: Archive;
  onSearchWord: (word: string, count: number) => void;
  onUpgrade?: () => void;
}) {
  const lex = archive.lexicon;
  const maxW = Math.max(1, ...(lex.cloud ?? []).map((w) => w.count));

  return (
    <ChapterFrame
      id="ch-lexicon"
      index={7}
      title="语言指纹"
      en="LEXICON & VOICE"
      source={archive.sources.lexicon}
      onUpgrade={onUpgrade}
    >
      <div className="grid grid-cols-1 lg:grid-cols-[1.25fr_1fr] gap-9">
        {/* Clickable Word Cloud */}
        <div>
          <div className="text-[12px] italic mb-3" style={{ color: ALMANAC.muted, fontFamily: SERIF }}>
            点击任意高频词可检索历史原文上下文。
          </div>
          <div
            className="p-5 border flex flex-wrap items-baseline gap-x-4 gap-y-2.5"
            style={{ background: ALMANAC.card, borderColor: ALMANAC.rule }}
          >
            {(lex.cloud ?? []).slice(0, 42).map((w, i) => {
              const ratio = w.count / maxW;
              const size = 12 + Math.round(ratio * 18);
              return (
                <button
                  key={w.word}
                  type="button"
                  onClick={() => onSearchWord(w.word, w.count)}
                  className="hover:underline cursor-pointer transition-opacity hover:opacity-80"
                  style={{
                    fontFamily: SERIF,
                    fontSize: `${size}px`,
                    fontWeight: ratio > 0.55 ? 700 : 400,
                    color: i < 3 ? ALMANAC.red : EARTH_PALETTE[i % EARTH_PALETTE.length],
                  }}
                  title={`${w.word} · 出现 ${w.count} 次`}
                >
                  {w.word}
                </button>
              );
            })}
          </div>

          {/* Vocabulary Shift (Rising / Fading / Steady) */}
          {((lex.rising ?? []).length > 0 || (lex.fading ?? []).length > 0) && (
            <div className="mt-5 grid grid-cols-3 gap-4 pt-4 border-t" style={{ borderColor: ALMANAC.ruleSoft }}>
              {[
                { title: "近期新词 ↗", items: lex.rising ?? [], color: ALMANAC.red },
                { title: "渐行渐远 ↘", items: lex.fading ?? [], color: ALMANAC.muted },
                { title: "一以贯之 ·", items: lex.steady ?? [], color: ALMANAC.teal },
              ].map((col) => (
                <div key={col.title}>
                  <div className="text-[11px] font-semibold mb-2" style={{ color: col.color, fontFamily: SERIF }}>
                    {col.title}
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {col.items.slice(0, 6).map((w) => (
                      <button
                        key={w.word}
                        type="button"
                        onClick={() => onSearchWord(w.word, w.count)}
                        className="text-[11.5px] px-2 py-0.5 border hover:bg-[#EDE4D1] cursor-pointer"
                        style={{ borderColor: ALMANAC.rule, background: ALMANAC.card, fontFamily: SERIF }}
                      >
                        {w.word}
                      </button>
                    ))}
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>

        {/* Yearly Voice Evolution Table + Quick Replies & Emojis */}
        <div className="space-y-5">
          <table className="w-full text-[12px]" style={{ fontFamily: SERIF }}>
            <thead>
              <tr className="border-b text-[10px]" style={{ borderColor: ALMANAC.ink, color: ALMANAC.muted }}>
                <th className="text-left py-1.5 font-normal">年份</th>
                <th className="text-right font-normal">均长(字)</th>
                <th className="text-right font-normal">笑声/千条</th>
                <th className="text-right font-normal">礼貌/千条</th>
                <th className="text-right font-normal">提问/千条</th>
              </tr>
            </thead>
            <tbody>
              {(lex.years ?? []).map((ly) => (
                <tr key={ly.year} className="border-b" style={{ borderColor: ALMANAC.ruleSoft }}>
                  <td className="py-1.5 font-medium">{ly.year}</td>
                  <td className="text-right tabular-nums" style={{ fontFamily: MONO }}>
                    {ly.avgLen}
                  </td>
                  <td className="text-right tabular-nums" style={{ fontFamily: MONO, color: ALMANAC.red }}>
                    {ly.laughPer1k}
                  </td>
                  <td className="text-right tabular-nums" style={{ fontFamily: MONO, color: ALMANAC.teal }}>
                    {ly.politePer1k}
                  </td>
                  <td className="text-right tabular-nums" style={{ fontFamily: MONO, color: ALMANAC.muted }}>
                    {ly.questionPer1k}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>

          <div className="grid grid-cols-2 gap-4">
            <div className="p-3.5 border" style={{ background: ALMANAC.card, borderColor: ALMANAC.ruleSoft }}>
              <div className="text-[11px] font-semibold mb-2" style={{ fontFamily: SERIF }}>
                最常用的快捷口头禅
              </div>
              <div className="space-y-1 text-[12px]">
                {(lex.quick ?? []).slice(0, 6).map((q) => (
                  <div key={q.word} className="flex justify-between">
                    <span style={{ fontFamily: SERIF }}>「{q.word}」</span>
                    <span className="tabular-nums" style={{ fontFamily: MONO, color: ALMANAC.muted }}>
                      {fmtNum(q.count)}
                    </span>
                  </div>
                ))}
              </div>
            </div>
            <div className="p-3.5 border" style={{ background: ALMANAC.card, borderColor: ALMANAC.ruleSoft }}>
              <div className="text-[11px] font-semibold mb-2" style={{ fontFamily: SERIF }}>
                企微高频表情
              </div>
              <div className="space-y-1 text-[12px]">
                {(lex.faces ?? []).slice(0, 6).map((f) => (
                  <div key={f.word} className="flex justify-between">
                    <span style={{ fontFamily: SERIF }}>[{f.word}]</span>
                    <span className="tabular-nums" style={{ fontFamily: MONO, color: ALMANAC.muted }}>
                      {fmtNum(f.count)}
                    </span>
                  </div>
                ))}
              </div>
            </div>
          </div>
        </div>
      </div>
    </ChapterFrame>
  );
}

export function MomentsChapter({ archive, onUpgrade }: Omit<CommonProps, "onJumpToChat">) {
  const mom = archive.moments;
  return (
    <ChapterFrame
      id="ch-moments"
      index={8}
      title="高光时刻"
      en="MOMENTS & MILESTONES"
      source={archive.sources.moments}
      onUpgrade={onUpgrade}
    >
      <div className="grid grid-cols-1 lg:grid-cols-[1.2fr_1fr] gap-9">
        {/* Chronological Milestones */}
        <div>
          <div className="text-[12px] font-semibold mb-3" style={{ fontFamily: SERIF }}>
            历史大事记（起点 · 峰值 · 深夜 · 时期转折 · 初识）
          </div>
          <div className="border-l pl-5 space-y-4" style={{ borderColor: ALMANAC.rule }}>
            {(mom.milestones ?? []).slice(0, 8).map((m, i) => (
              <div key={i} className="relative">
                <span
                  className="absolute -left-[25px] top-1.5 w-2.5 h-2.5 rounded-full border-2"
                  style={{ borderColor: ALMANAC.red, background: ALMANAC.paper }}
                />
                <div className="flex items-baseline gap-2.5">
                  <span className="text-[11px] tabular-nums" style={{ fontFamily: MONO, color: ALMANAC.red }}>
                    {m.date}
                  </span>
                  <span
                    className="text-[10px] px-1.5 py-0.5 border"
                    style={{ borderColor: ALMANAC.rule, color: ALMANAC.muted }}
                  >
                    {m.kind}
                  </span>
                  <span className="text-[14px] font-semibold" style={{ fontFamily: SERIF }}>
                    {m.title}
                  </span>
                </div>
                <p className="mt-1 text-[12.5px] leading-6" style={{ fontFamily: SERIF, color: ALMANAC.inkSoft }}>
                  {m.desc}
                </p>
              </div>
            ))}
          </div>
        </div>

        {/* Peak Days + On This Day */}
        <div className="space-y-6">
          <div>
            <div className="text-[12px] font-semibold mb-3" style={{ fontFamily: SERIF }}>
              爆发峰值日（相对平日中位数的异常放大倍数）
            </div>
            <div className="space-y-2">
              {(mom.peakDays ?? []).slice(0, 5).map((d) => (
                <div
                  key={d.date}
                  className="p-3 border"
                  style={{ background: ALMANAC.card, borderColor: ALMANAC.ruleSoft }}
                >
                  <div className="flex items-baseline justify-between">
                    <span className="text-[12.5px] font-semibold tabular-nums" style={{ fontFamily: MONO }}>
                      {d.date}
                    </span>
                    <span className="text-[11.5px] tabular-nums" style={{ color: ALMANAC.red, fontFamily: MONO }}>
                      {fmtNum(d.count)} 条 · {d.ratio}×
                    </span>
                  </div>
                  <div className="mt-1 text-[11.5px]" style={{ color: ALMANAC.muted, fontFamily: SERIF }}>
                    活跃 {d.chats} 个会话 · 主场「{d.topConv || "多个工作群"}」
                  </div>
                  {d.snippet && (
                    <div className="mt-1 text-[11.5px] italic truncate" style={{ color: ALMANAC.inkSoft, fontFamily: SERIF }}>
                      「{d.snippet}」
                    </div>
                  )}
                </div>
              ))}
            </div>
          </div>

          {(mom.onThisDay ?? []).length > 0 && (
            <div>
              <div className="text-[12px] font-semibold mb-2.5 flex items-center gap-1.5" style={{ fontFamily: SERIF }}>
                <Sparkles className="w-3.5 h-3.5" style={{ color: ALMANAC.ochre }} />
                那年今日
              </div>
              <div className="space-y-2">
                {mom.onThisDay.slice(0, 4).map((o) => (
                  <div
                    key={o.date}
                    className="px-3 py-2 border-l-2"
                    style={{ borderColor: ALMANAC.ochre, background: ALMANAC.card }}
                  >
                    <div className="flex justify-between text-[11.5px]">
                      <span className="font-semibold" style={{ fontFamily: SERIF }}>
                        {o.date}
                      </span>
                      <span style={{ fontFamily: MONO, color: ALMANAC.muted }}>{fmtNum(o.count)} 条</span>
                    </div>
                    <div className="text-[12px] truncate mt-0.5" style={{ fontFamily: SERIF, color: ALMANAC.inkSoft }}>
                      {o.snippet || `主要在「${o.topConv}」活跃`}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      </div>
    </ChapterFrame>
  );
}
