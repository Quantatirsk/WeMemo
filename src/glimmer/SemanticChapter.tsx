import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { motion } from "motion/react";
import {
  ArrowUpRight,
  GitBranch,
  Loader2,
  Network,
  RefreshCw,
  Share2,
  Sparkles,
  TrendingUp,
} from "lucide-react";

import {
  NativeService,
  type InsightsResp,
  type SemanticInsightsResp,
} from "../mygo";

const SERIF_FONT = 'Georgia, "Songti SC", "STSong", "Noto Serif SC", "PingFang SC", serif';
const TOPIC_COLORS = ["#d97757", "#3d7a68", "#d4953f", "#4b6e8c", "#8c5e7a", "#b45309"];

export interface SemanticChapterProps {
  year: string;
  onJumpToChat: (convLid: string, msgLid?: string) => void;
  onOpenKnowledge?: () => void;
}

export function SemanticChapter({ year, onJumpToChat, onOpenKnowledge }: SemanticChapterProps) {
  const [semantic, setSemantic] = useState<SemanticInsightsResp | null>(null);
  const [graph, setGraph] = useState<InsightsResp | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [selectedArchKey, setSelectedArchKey] = useState<string>("incident");
  const [selectedTopicId, setSelectedTopicId] = useState<number>(0);
  const loadSeqRef = useRef(0);

  const load = useCallback(async () => {
    const seq = ++loadSeqRef.current;
    setLoading(true);
    setError("");
    try {
      const yearArg = /^\d{4}$/.test(year) ? year : "";
      const [sem, ins] = await Promise.all([
        NativeService.getKGSemanticInsights(yearArg),
        NativeService.getKGInsights().catch(() => null),
      ]);
      if (seq !== loadSeqRef.current) return;
      setSemantic(sem);
      setGraph(ins);
      if (sem.archetypes && sem.archetypes.length > 0) {
        const best = [...sem.archetypes].sort((a, b) => b.score - a.score)[0];
        setSelectedArchKey(best.key);
      }
      setSelectedTopicId(0);
    } catch (e) {
      if (seq === loadSeqRef.current) {
        setError(String(e));
      }
    } finally {
      if (seq === loadSeqRef.current) {
        setLoading(false);
      }
    }
  }, [year]);

  useEffect(() => {
    void load();
  }, [load]);

  const activeArchetype = useMemo(() => {
    if (!semantic?.archetypes?.length) return null;
    return semantic.archetypes.find((a) => a.key === selectedArchKey) ?? semantic.archetypes[0];
  }, [semantic, selectedArchKey]);

  const activeTopic = useMemo(() => {
    if (!semantic?.topics?.length) return null;
    return semantic.topics.find((t) => t.id === selectedTopicId) ?? semantic.topics[0];
  }, [semantic, selectedTopicId]);

  const maxDrift = useMemo(() => {
    if (!semantic?.drifts?.length) return null;
    return [...semantic.drifts].sort((a, b) => b.driftPct - a.driftPct)[0];
  }, [semantic]);

  // Precompute 5-axis SVG Radar geometry
  const radarGeo = useMemo(() => {
    const cx = 132;
    const cy = 122;
    const radius = 78;
    const axes = semantic?.archetypes ?? [];
    const n = Math.max(5, axes.length);
    const pointAt = (idx: number, ratio: number) => {
      const angle = -Math.PI / 2 + (idx * 2 * Math.PI) / n;
      return {
        x: cx + Math.cos(angle) * radius * ratio,
        y: cy + Math.sin(angle) * radius * ratio,
        lx: cx + Math.cos(angle) * (radius + 26),
        ly: cy + Math.sin(angle) * (radius + 22),
      };
    };
    const rings = [0.25, 0.5, 0.75, 1.0].map((r) =>
      Array.from({ length: n }, (_, i) => pointAt(i, r))
        .map((p) => `${p.x.toFixed(1)},${p.y.toFixed(1)}`)
        .join(" "),
    );
    const valuePts = axes.map((a, i) => pointAt(i, Math.max(0.12, Math.min(1, a.score / 100))));
    const poly = valuePts.map((p) => `${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(" ");
    const labels = axes.map((a, i) => ({
      key: a.key,
      label: a.label,
      score: a.score,
      ...pointAt(i, 1),
    }));
    return { cx, cy, rings, valuePts, poly, labels };
  }, [semantic?.archetypes]);

  // Precompute Stacked Topic Evolution River SVG paths
  const riverGeo = useMemo(() => {
    const months = semantic?.months ?? [];
    const topics = (semantic?.topics ?? []).slice(0, 6);
    if (months.length === 0 || topics.length === 0) return null;
    const w = 520;
    const h = 128;
    const padX = 20;
    const padTop = 10;
    const padBot = 22;
    const usableW = w - padX * 2;
    const usableH = h - padTop - padBot;
    const xAt = (mi: number) =>
      months.length === 1 ? w / 2 : padX + (mi / (months.length - 1)) * usableW;

    const cumBottom = months.map(() => 0);
    const layers = topics.map((topic, ti) => {
      const lower: { x: number; y: number }[] = [];
      const upper: { x: number; y: number }[] = [];
      months.forEach((ym, mi) => {
        const pt = topic.monthly?.find((m) => m.ym === ym);
        const share = pt?.share ?? 0;
        const b0 = cumBottom[mi];
        const b1 = Math.min(1, b0 + share);
        cumBottom[mi] = b1;
        const x = xAt(mi);
        lower.push({ x, y: padTop + usableH * (1 - b0) });
        upper.push({ x, y: padTop + usableH * (1 - b1) });
      });

      let d = "";
      if (months.length === 1) {
        const x0 = w / 2 - 48;
        const x1 = w / 2 + 48;
        d = `M ${x0} ${upper[0].y} L ${x1} ${upper[0].y} L ${x1} ${lower[0].y} L ${x0} ${lower[0].y} Z`;
      } else {
        d = `M ${upper[0].x.toFixed(1)} ${upper[0].y.toFixed(1)}`;
        for (let i = 0; i < upper.length - 1; i++) {
          const midX = (upper[i].x + upper[i + 1].x) / 2;
          d += ` C ${midX.toFixed(1)} ${upper[i].y.toFixed(1)}, ${midX.toFixed(1)} ${upper[i + 1].y.toFixed(1)}, ${upper[i + 1].x.toFixed(1)} ${upper[i + 1].y.toFixed(1)}`;
        }
        d += ` L ${lower[lower.length - 1].x.toFixed(1)} ${lower[lower.length - 1].y.toFixed(1)}`;
        for (let i = lower.length - 1; i > 0; i--) {
          const midX = (lower[i].x + lower[i - 1].x) / 2;
          d += ` C ${midX.toFixed(1)} ${lower[i].y.toFixed(1)}, ${midX.toFixed(1)} ${lower[i - 1].y.toFixed(1)}, ${lower[i - 1].x.toFixed(1)} ${lower[i - 1].y.toFixed(1)}`;
        }
        d += " Z";
      }
      return {
        id: topic.id,
        label: topic.label,
        color: TOPIC_COLORS[ti % TOPIC_COLORS.length],
        d,
      };
    });

    const ticks = months.map((ym, mi) => ({
      ym,
      label: ym.slice(5) + "月",
      x: xAt(mi),
    }));

    return { w, h, layers, ticks };
  }, [semantic?.months, semantic?.topics]);

  return (
    <div className="min-h-full w-full max-w-6xl mx-auto px-8 py-5 flex flex-col justify-center">
      <div className="flex flex-wrap items-end justify-between gap-4 mb-4">
        <div>
          <div className="text-[11px] font-mono tracking-[0.22em] text-[#c86240] mb-1">
            06 / SEMANTIC INTELLIGENCE
          </div>
          <h2 className="text-3xl font-bold text-[#1f1b16]" style={{ fontFamily: SERIF_FONT }}>
            语义演化与工作原型透视
          </h2>
        </div>
        <div className="flex items-center gap-2">
          {semantic?.ready && (
            <span className="text-[11.5px] font-mono text-[#7a6f63] px-2.5 py-1 rounded-full bg-[#fffdf8] border border-[#e6ddd0] tabular-nums">
              {semantic.episodeCount} 段向量 · {semantic.topics.length} 个主题簇 · {semantic.elapsedMs}ms
            </span>
          )}
          <button
            type="button"
            onClick={() => void load()}
            disabled={loading}
            className="h-7 px-2.5 rounded-full border border-[#e6ddd0] bg-[#fffdf8] hover:border-[#d97757] text-[11.5px] text-[#5e5449] inline-flex items-center gap-1 transition cursor-pointer"
          >
            <RefreshCw className={`w-3 h-3 ${loading ? "animate-spin" : ""}`} />
            刷新
          </button>
          {onOpenKnowledge && (
            <button
              type="button"
              onClick={onOpenKnowledge}
              className="h-7 px-3 rounded-full bg-[#1f1b16] hover:bg-[#3a3128] text-[#faf6ef] text-[11.5px] font-medium inline-flex items-center gap-1 transition cursor-pointer"
            >
              <Network className="w-3 h-3" />
              完整图谱
            </button>
          )}
        </div>
      </div>

      {loading ? (
        <div className="rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 py-20 flex flex-col items-center justify-center gap-2.5 text-[#7a6f63]">
          <Loader2 className="w-5 h-5 animate-spin text-[#d97757]" />
          <span className="text-[13px]">正在基于 RelateDB FLOAT16 向量计算主题聚类与原型雷达…</span>
        </div>
      ) : error ? (
        <div className="rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 py-16 px-8 text-center">
          <p className="text-[13px] text-[#b44d2d] mb-3">语义透视计算失败：{error}</p>
          <button
            type="button"
            onClick={() => void load()}
            className="px-4 py-1.5 rounded-full border border-[#d97757] text-[#c86240] text-[12px] cursor-pointer"
          >
            重试
          </button>
        </div>
      ) : !semantic?.ready ? (
        <motion.div
          initial={{ opacity: 0, y: 12 }}
          animate={{ opacity: 1, y: 0 }}
          className="rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-10 flex flex-col items-center text-center shadow-[0_10px_30px_rgba(92,68,42,0.05)]"
        >
          <div className="w-12 h-12 rounded-2xl bg-[#fbece5] text-[#c86240] flex items-center justify-center mb-4">
            <Sparkles className="w-6 h-6" />
          </div>
          <h3 className="text-[18px] font-bold text-[#1f1b16] mb-2" style={{ fontFamily: SERIF_FONT }}>
            开启多模态知识图谱，解锁拾光语义透视
          </h3>
          <p className="text-[12.5px] text-[#7a6f63] max-w-lg leading-relaxed mb-5">
            完成一次 WeMM-Embedding-Omni-3B 向量同步后，拾光将自动从词频统计升级为语义认知复盘：
            呈现月度主题演化河、5 维工作原型雷达（排障/决策/交付/协同/沉淀）以及跨群协作引力图。
          </p>
          {onOpenKnowledge && (
            <button
              type="button"
              onClick={onOpenKnowledge}
              className="px-5 py-2 rounded-full bg-[#d97757] hover:bg-[#c46445] text-white text-[12.5px] font-medium inline-flex items-center gap-1.5 shadow-sm transition cursor-pointer"
            >
              <Network className="w-3.5 h-3.5" />
              前往「图谱与搜索」开启并同步
            </button>
          )}
        </motion.div>
      ) : (
        <div className="grid grid-cols-1 lg:grid-cols-12 gap-5 items-stretch">
          {/* Left 5 cols: 5-Axis Operational Archetype Radar */}
          <motion.div
            initial={{ opacity: 0, y: 12 }}
            animate={{ opacity: 1, y: 0 }}
            className="lg:col-span-5 rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-5 flex flex-col justify-between shadow-[0_10px_30px_rgba(92,68,42,0.05)]"
          >
            <div>
              <div className="flex items-center justify-between text-[11px] font-mono text-[#8e8275] mb-1">
                <span>OPERATIONAL ARCHETYPE RADAR</span>
                <span>5 维零样本原型</span>
              </div>

              {!semantic.archetypesAvailable ? (
                <div className="py-8 text-center text-[12px] text-[#8e8275]">
                  {semantic.archetypesNote || "向量服务暂不可达，无法计算原型锚点雷达"}
                </div>
              ) : (
                <>
                  <div className="flex justify-center">
                    <svg viewBox="0 0 264 244" className="w-full max-w-[264px] h-auto overflow-visible">
                      {radarGeo.rings.map((pts, i) => (
                        <polygon
                          key={i}
                          points={pts}
                          fill={i === radarGeo.rings.length - 1 ? "rgba(217,119,87,0.03)" : "none"}
                          stroke="#e6ddd0"
                          strokeWidth="1"
                        />
                      ))}
                      {radarGeo.labels.map((lb) => (
                        <line
                          key={lb.key}
                          x1={radarGeo.cx}
                          y1={radarGeo.cy}
                          x2={lb.x}
                          y2={lb.y}
                          stroke="#ebe2d5"
                          strokeWidth="1"
                        />
                      ))}
                      <polygon
                        points={radarGeo.poly}
                        fill="rgba(217, 119, 87, 0.22)"
                        stroke="#d97757"
                        strokeWidth="2"
                      />
                      {radarGeo.valuePts.map((p, i) => {
                        const key = semantic.archetypes[i]?.key;
                        const active = key === activeArchetype?.key;
                        return (
                          <circle
                            key={key || i}
                            cx={p.x}
                            cy={p.y}
                            r={active ? 5 : 3.5}
                            fill={active ? "#b44d2d" : "#d97757"}
                            stroke="#fffdf8"
                            strokeWidth="1.5"
                            className="cursor-pointer"
                            onClick={() => key && setSelectedArchKey(key)}
                          />
                        );
                      })}
                      {radarGeo.labels.map((lb) => {
                        const active = lb.key === activeArchetype?.key;
                        return (
                          <g
                            key={lb.key}
                            className="cursor-pointer"
                            onClick={() => setSelectedArchKey(lb.key)}
                          >
                            <text
                              x={lb.lx}
                              y={lb.ly}
                              textAnchor="middle"
                              dominantBaseline="middle"
                              fontSize="11"
                              fontWeight={active ? 700 : 500}
                              fill={active ? "#b44d2d" : "#5e5449"}
                            >
                              {lb.label}
                            </text>
                            <text
                              x={lb.lx}
                              y={lb.ly + 12}
                              textAnchor="middle"
                              dominantBaseline="middle"
                              fontSize="9.5"
                              fontFamily="ui-monospace, SFMono-Regular, monospace"
                              fill="#9a8d7f"
                            >
                              {Math.round(lb.score)}
                            </text>
                          </g>
                        );
                      })}
                    </svg>
                  </div>

                  {activeArchetype && (
                    <div className="mt-2 pt-3 border-t border-[#eee5d8]">
                      <div className="flex items-center justify-between mb-2">
                        <div>
                          <span className="text-[13px] font-semibold text-[#1f1b16]">
                            {activeArchetype.label}
                          </span>
                          <span className="text-[11px] text-[#8e8275] ml-2">
                            {activeArchetype.subtitle}
                          </span>
                        </div>
                        <span className="text-[11px] font-mono text-[#c86240] tabular-nums">
                          {activeArchetype.hitCount} 段命中
                        </span>
                      </div>
                      <div className="space-y-1.5" data-allow-scroll="true">
                        {activeArchetype.topEpisodes.slice(0, 2).map((ep) => (
                          <button
                            key={ep.epId}
                            type="button"
                            onClick={() => onJumpToChat(ep.convLid, ep.msgLid)}
                            className="w-full text-left p-2 rounded-xl border border-[#ece3d6] hover:border-[#d97757] bg-[#faf6ef]/70 hover:bg-[#fbece5]/70 transition cursor-pointer"
                          >
                            <div className="flex items-center justify-between gap-2 text-[10.5px] text-[#8e8275] mb-0.5">
                              <span className="font-medium text-[#5e5449] truncate">{ep.convTitle}</span>
                              <span className="font-mono shrink-0">{ep.timeText}</span>
                            </div>
                            <p className="text-[11.5px] text-[#3a3128] line-clamp-2 leading-snug">
                              {ep.snippet}
                            </p>
                          </button>
                        ))}
                      </div>
                    </div>
                  )}
                </>
              )}
            </div>
          </motion.div>

          {/* Right 7 cols: Topic Evolution River + Collaboration & Asset Lineage Strip */}
          <div className="lg:col-span-7 flex flex-col gap-4">
            <motion.div
              initial={{ opacity: 0, y: 12 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ delay: 0.05 }}
              className="rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-5 shadow-[0_10px_30px_rgba(92,68,42,0.05)]"
            >
              <div className="flex flex-wrap items-center justify-between gap-2 mb-2.5">
                <div className="text-[11px] font-mono text-[#8e8275]">
                  TOPIC EVOLUTION RIVER · 月度语义主题演化河
                </div>
                {maxDrift && (
                  <span className="inline-flex items-center gap-1 px-2.5 py-0.5 rounded-full bg-[#fbece5] text-[#b44d2d] text-[10.5px] font-mono">
                    <TrendingUp className="w-3 h-3" />
                    最大漂移 {maxDrift.fromYm.slice(5)}→{maxDrift.toYm.slice(5)}月 ({maxDrift.driftPct}%)
                  </span>
                )}
              </div>

              {riverGeo && (
                <svg viewBox={`0 0 ${riverGeo.w} ${riverGeo.h}`} className="w-full h-[126px]">
                  {riverGeo.layers.map((layer) => {
                    const active = activeTopic?.id === layer.id;
                    return (
                      <path
                        key={layer.id}
                        d={layer.d}
                        fill={layer.color}
                        fillOpacity={active ? 0.88 : 0.45}
                        stroke="#fffdf8"
                        strokeWidth={active ? 1.4 : 0.6}
                        className="transition-opacity cursor-pointer"
                        onClick={() => setSelectedTopicId(layer.id)}
                      />
                    );
                  })}
                  {riverGeo.ticks.map((tk) => (
                    <text
                      key={tk.ym}
                      x={tk.x}
                      y={riverGeo.h - 5}
                      textAnchor="middle"
                      fontSize="9.5"
                      fontFamily="ui-monospace, SFMono-Regular, monospace"
                      fill="#8e8275"
                    >
                      {tk.label}
                    </text>
                  ))}
                </svg>
              )}

              <div className="flex flex-wrap gap-1.5 mt-2">
                {semantic.topics.map((t, i) => {
                  const active = activeTopic?.id === t.id;
                  const color = TOPIC_COLORS[i % TOPIC_COLORS.length];
                  return (
                    <button
                      key={t.id}
                      type="button"
                      onClick={() => setSelectedTopicId(t.id)}
                      className={`px-2.5 py-1 rounded-full text-[11px] inline-flex items-center gap-1.5 border transition cursor-pointer ${
                        active
                          ? "border-[#1f1b16] bg-[#1f1b16] text-[#faf6ef]"
                          : "border-[#e6ddd0] bg-[#faf6ef] text-[#4a4138] hover:border-[#d97757]"
                      }`}
                    >
                      <span
                        className="w-2 h-2 rounded-full shrink-0"
                        style={{ backgroundColor: color }}
                      />
                      <span className="truncate max-w-[140px]">{t.label}</span>
                      <span className="font-mono opacity-75 text-[10px]">
                        {Math.round(t.share * 100)}%
                      </span>
                    </button>
                  );
                })}
              </div>

              {activeTopic && (
                <div className="mt-3 pt-3 border-t border-[#eee5d8] flex items-start justify-between gap-3">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-[#8e8275] mb-1">
                      <span className="font-semibold text-[#1f1b16]">{activeTopic.label}</span>
                      <span>· {activeTopic.count} 段对话</span>
                      {activeTopic.topConvTitle && <span>· 核心群：{activeTopic.topConvTitle}</span>}
                    </div>
                    <p className="text-[11.5px] text-[#4a4138] line-clamp-2 leading-relaxed">
                      {activeTopic.sampleSnippet}
                    </p>
                  </div>
                  {activeTopic.sampleConvLid && (
                    <button
                      type="button"
                      onClick={() => onJumpToChat(activeTopic.sampleConvLid!, activeTopic.sampleMsgLid)}
                      className="shrink-0 px-2.5 py-1 rounded-full border border-[#e3d9ca] hover:border-[#d97757] text-[11px] text-[#c86240] inline-flex items-center gap-1 cursor-pointer"
                    >
                      查看原话
                      <ArrowUpRight className="w-3 h-3" />
                    </button>
                  )}
                </div>
              )}
            </motion.div>

            {/* Bottom strip: Collaboration Pairs + Asset Propagation / Version Lineage */}
            <motion.div
              initial={{ opacity: 0, y: 12 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ delay: 0.1 }}
              className="grid grid-cols-1 sm:grid-cols-2 gap-4 flex-1"
            >
              <div className="rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-4 shadow-[0_8px_24px_rgba(92,68,42,0.04)]">
                <div className="flex items-center justify-between text-[10.5px] font-mono text-[#8e8275] mb-2.5">
                  <span className="inline-flex items-center gap-1">
                    <Network className="w-3 h-3 text-[#d97757]" />
                    真实协作对 TOP 3
                  </span>
                  <span>共现 / @ / 回复</span>
                </div>
                {!graph?.topPairs?.length ? (
                  <p className="text-[11.5px] text-[#9a8d7f] py-3">暂无足够小群协同数据</p>
                ) : (
                  <div className="space-y-1.5">
                    {graph.topPairs.slice(0, 3).map((pair) => (
                      <div
                        key={`${pair.uid1}-${pair.uid2}`}
                        className="flex items-center justify-between px-2.5 py-1.5 rounded-xl bg-[#faf6ef] border border-[#eee5d8] text-[11.5px]"
                      >
                        <span className="font-medium text-[#1f1b16] truncate">
                          {pair.name1} ↔ {pair.name2}
                        </span>
                        <span className="font-mono text-[10.5px] text-[#c86240] shrink-0 ml-2">
                          {pair.sharedEpisodes}段 · 分{pair.score}
                        </span>
                      </div>
                    ))}
                  </div>
                )}
              </div>

              <div className="rounded-3xl border border-[#e6ddd0] bg-[#fffdf8]/95 p-4 shadow-[0_8px_24px_rgba(92,68,42,0.04)]">
                <div className="flex items-center justify-between text-[10.5px] font-mono text-[#8e8275] mb-2.5">
                  <span className="inline-flex items-center gap-1">
                    <Share2 className="w-3 h-3 text-[#3d7a68]" />
                    资产传播与版本演化
                  </span>
                  <span>
                    {(graph?.assetPropagations?.length ?? 0) + (graph?.versionLineages?.length ?? 0)} 条链
                  </span>
                </div>
                {!graph?.versionLineages?.length && !graph?.assetPropagations?.length ? (
                  <p className="text-[11.5px] text-[#9a8d7f] py-3">暂未检测到跨群转发或迭代文档</p>
                ) : (
                  <div className="space-y-1.5">
                    {graph?.versionLineages?.slice(0, 2).map((vl) => (
                      <button
                        key={vl.stem + vl.fileExt}
                        type="button"
                        onClick={() => vl.latestConvLid && onJumpToChat(vl.latestConvLid, vl.latestMsgLid)}
                        className="w-full text-left flex items-center justify-between px-2.5 py-1.5 rounded-xl bg-[#faf6ef] hover:bg-[#fbece5]/70 border border-[#eee5d8] text-[11.5px] transition cursor-pointer"
                      >
                        <span className="inline-flex items-center gap-1.5 min-w-0">
                          <GitBranch className="w-3 h-3 text-[#3d7a68] shrink-0" />
                          <span className="truncate text-[#1f1b16]">{vl.stem}{vl.fileExt}</span>
                        </span>
                        <span className="font-mono text-[10.5px] text-[#3d7a68] shrink-0 ml-2">
                          {vl.versionCount} 版
                        </span>
                      </button>
                    ))}
                    {graph?.assetPropagations?.slice(0, 1).map((ap) => (
                      <button
                        key={ap.md5}
                        type="button"
                        onClick={() => ap.sampleConvLid && onJumpToChat(ap.sampleConvLid, ap.sampleMsgLid)}
                        className="w-full text-left flex items-center justify-between px-2.5 py-1.5 rounded-xl bg-[#faf6ef] hover:bg-[#fbece5]/70 border border-[#eee5d8] text-[11.5px] transition cursor-pointer"
                      >
                        <span className="truncate text-[#1f1b16]">{ap.fileName || "跨群媒体"}</span>
                        <span className="font-mono text-[10.5px] text-[#c86240] shrink-0 ml-2">
                          跨 {ap.convCount} 群
                        </span>
                      </button>
                    ))}
                  </div>
                )}
              </div>
            </motion.div>
          </div>
        </div>
      )}
    </div>
  );
}
