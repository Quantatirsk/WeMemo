import { useMemo, useRef, useState } from "react";
import {
  Copy,
  GitBranch,
  Loader2,
  Network,
  RefreshCw,
  Share2,
  Sparkles,
  Users,
} from "lucide-react";

import {
  NativeService,
  type ExpertResp,
  type InsightsResp,
  type SemanticInsightsResp,
} from "../../mygo";
import type { LightboxTarget } from "../../lib/previewTypes";

export interface GraphInsightsPanelProps {
  insights: InsightsResp | null;
  semantic: SemanticInsightsResp | null;
  loading: boolean;
  onRefresh: () => void;
  onJumpToMessage: (convLid: string, msgLid: string) => void;
  onOpenLightbox?: (target: LightboxTarget) => void;
  onSelectUser?: (uid: string) => void;
  onNotice: (notice: { tone: "ok" | "err" | "info"; text: string } | null) => void;
}

export function GraphInsightsPanel({
  insights,
  semantic,
  loading,
  onRefresh,
  onJumpToMessage,
  onOpenLightbox,
  onSelectUser,
  onNotice,
}: GraphInsightsPanelProps) {
  const [expertTopic, setExpertTopic] = useState("");
  const [searchingExperts, setSearchingExperts] = useState(false);
  const [expertRes, setExpertRes] = useState<ExpertResp | null>(null);
  const expertSeqRef = useRef(0);

  const handleFindExperts = async () => {
    const t = expertTopic.trim();
    if (!t) return;
    const seq = ++expertSeqRef.current;
    setSearchingExperts(true);
    try {
      const res = await NativeService.findKGExperts(t, 10);
      if (seq !== expertSeqRef.current) return;
      setExpertRes(res);
    } catch (e) {
      if (seq === expertSeqRef.current) {
        onNotice({ tone: "err", text: `主题专家检索失败: ${String(e)}` });
      }
    } finally {
      if (seq === expertSeqRef.current) {
        setSearchingExperts(false);
      }
    }
  };

  // Compute clean circular collaboration constellation SVG from TopPairs
  const collabGraph = useMemo(() => {
    const pairs = (insights?.topPairs ?? []).slice(0, 12);
    if (pairs.length === 0) return null;
    const nodeMap = new Map<string, { uid: string; name: string; weight: number }>();
    for (const p of pairs) {
      const a = nodeMap.get(p.uid1) ?? { uid: p.uid1, name: p.name1, weight: 0 };
      a.weight += p.score;
      nodeMap.set(p.uid1, a);
      const b = nodeMap.get(p.uid2) ?? { uid: p.uid2, name: p.name2, weight: 0 };
      b.weight += p.score;
      nodeMap.set(p.uid2, b);
    }
    const nodes = [...nodeMap.values()].sort((a, b) => b.weight - a.weight).slice(0, 10);
    const maxW = Math.max(1, ...nodes.map((n) => n.weight));
    const maxEdge = Math.max(1, ...pairs.map((p) => p.score));
    const w = 520;
    const h = 210;
    const cx = w / 2;
    const cy = h / 2;
    const rx = 185;
    const ry = 76;

    const positioned = nodes.map((n, i) => {
      if (i === 0 && nodes.length >= 4) {
        return { ...n, x: cx, y: cy, r: 16 };
      }
      const ringIdx = nodes.length >= 4 ? i - 1 : i;
      const ringCount = nodes.length >= 4 ? nodes.length - 1 : nodes.length;
      const angle = -Math.PI / 2 + (ringIdx * 2 * Math.PI) / Math.max(1, ringCount);
      return {
        ...n,
        x: cx + Math.cos(angle) * rx,
        y: cy + Math.sin(angle) * ry,
        r: 9 + (n.weight / maxW) * 6,
      };
    });
    const byUid = new Map(positioned.map((n) => [n.uid, n]));
    const edges = pairs
      .map((p) => {
        const s = byUid.get(p.uid1);
        const t = byUid.get(p.uid2);
        if (!s || !t) return null;
        return {
          key: `${p.uid1}-${p.uid2}`,
          x1: s.x,
          y1: s.y,
          x2: t.x,
          y2: t.y,
          width: 1 + (p.score / maxEdge) * 2.5,
          opacity: 0.25 + (p.score / maxEdge) * 0.6,
        };
      })
      .filter((e): e is NonNullable<typeof e> => e !== null);

    return { w, h, nodes: positioned, edges };
  }, [insights?.topPairs]);

  return (
    <div className="max-w-5xl mx-auto px-6 py-5 space-y-5">
      {/* Topic Expert Finder */}
      <div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-3">
        <div className="flex items-center justify-between">
          <div>
            <div className="text-[13.5px] font-semibold text-[#111827]">
              主题专家定位（语义向量 × 图谱参与度）
            </div>
            <div className="text-[11.5px] text-[#6b7280]">
              输入任意业务话题或技术名词，自动定位高频参与讨论并输出资料的关键同事
            </div>
          </div>
          <button
            type="button"
            onClick={onRefresh}
            disabled={loading}
            className="h-7 px-2.5 rounded-md border border-[#e5e7eb] text-[11.5px] text-[#4b5563] hover:bg-[#f3f4f6] flex items-center gap-1 cursor-pointer"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? "animate-spin" : ""}`} />
            刷新图谱分析
          </button>
        </div>

        <div className="flex items-center gap-2">
          <input
            type="text"
            value={expertTopic}
            onChange={(e) => setExpertTopic(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") void handleFindExperts();
            }}
            placeholder="例如：数智化审计、大模型部署、招标采购、数据库加密…"
            className="flex-1 h-9 px-3 rounded-lg bg-[#f3f4f6] text-[12.5px] text-[#111827] focus:outline-none focus:bg-white focus:ring-1 focus:ring-[#2683f5]"
          />
          <button
            type="button"
            onClick={() => void handleFindExperts()}
            disabled={searchingExperts || !expertTopic.trim()}
            className="h-9 px-4 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[12.5px] font-medium flex items-center gap-1.5 cursor-pointer"
          >
            {searchingExperts ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Sparkles className="w-3.5 h-3.5" />}
            找专家
          </button>
        </div>

        {expertRes && (
          <div className="pt-1 grid grid-cols-1 md:grid-cols-2 gap-2">
            {expertRes.experts.length === 0 ? (
              <div className="text-[12px] text-[#6b7280] col-span-2 py-2">
                暂未找到与「{expertRes.topic}」高度相关的核心贡献者。
              </div>
            ) : (
              expertRes.experts.map((ex, idx) => (
                <div
                  key={ex.uid}
                  className="rounded-lg border border-[#e5e7eb] bg-[#f9fafb] p-2.5 flex items-center gap-2.5"
                >
                  <div className="w-7 h-7 rounded-full bg-[#2683f5]/10 text-[#2683f5] text-[12px] font-bold flex items-center justify-center shrink-0">
                    {idx + 1}
                  </div>
                  <div className="flex-1 min-w-0">
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        onClick={() => onSelectUser?.(ex.uid)}
                        className="text-[12.5px] font-semibold text-[#111827] hover:text-[#2683f5] truncate cursor-pointer"
                      >
                        {ex.name}
                      </button>
                      {ex.dept && <span className="text-[11px] text-[#6b7280] truncate">{ex.dept}</span>}
                    </div>
                    <div className="text-[11px] text-[#6b7280] truncate">
                      {ex.episodeHits} 段相关讨论 · {ex.assetHits} 份资料 · {ex.topConvTitle}
                    </div>
                  </div>
                  {ex.sampleConvLid && ex.sampleMsgLid && (
                    <button
                      type="button"
                      onClick={() => onJumpToMessage(ex.sampleConvLid!, ex.sampleMsgLid!)}
                      className="text-[11px] text-[#2683f5] hover:underline shrink-0 cursor-pointer"
                    >
                      查看
                    </button>
                  )}
                </div>
              ))
            )}
          </div>
        )}
      </div>

      {/* Interactive SVG Collaboration Constellation */}
      {collabGraph && (
        <div className="rounded-xl border border-[#e5e7eb] bg-white p-4">
          <div className="flex items-center justify-between mb-2">
            <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
              <Network className="w-4 h-4 text-[#2683f5]" />
              核心协作星轨图（点击人物查看名片）
            </div>
            <span className="text-[11px] text-[#6b7280]">
              {collabGraph.nodes.length} 位核心节点 · {collabGraph.edges.length} 条强协作边
            </span>
          </div>
          <svg viewBox={`0 0 ${collabGraph.w} ${collabGraph.h}`} className="w-full h-[210px] bg-[#fafbfd] rounded-lg border border-[#f1f5f9]">
            {collabGraph.edges.map((e) => (
              <line
                key={e.key}
                x1={e.x1}
                y1={e.y1}
                x2={e.x2}
                y2={e.y2}
                stroke="#2683f5"
                strokeWidth={e.width}
                strokeOpacity={e.opacity}
              />
            ))}
            {collabGraph.nodes.map((n, idx) => (
              <g
                key={n.uid}
                className="cursor-pointer"
                onClick={() => onSelectUser?.(n.uid)}
              >
                <circle
                  cx={n.x}
                  cy={n.y}
                  r={n.r}
                  fill={idx === 0 ? "#2683f5" : "#ffffff"}
                  stroke="#2683f5"
                  strokeWidth={idx === 0 ? 0 : 2}
                />
                <text
                  x={n.x}
                  y={n.y + n.r + 13}
                  textAnchor="middle"
                  fontSize="11"
                  fontWeight={idx === 0 ? 600 : 500}
                  fill="#1f2937"
                >
                  {n.name}
                </text>
              </g>
            ))}
          </svg>
        </div>
      )}

      {/* SNA Pairs & Cross-Group Bridges */}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-2.5">
          <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
            <Users className="w-4 h-4 text-[#2683f5]" />
            高密协作关系 Top（小群共现 + @ + 回复）
          </div>
          {!insights || insights.topPairs.length === 0 ? (
            <div className="text-[12px] text-[#9ca3af] py-4 text-center">暂无足够协同边数据</div>
          ) : (
            <div className="divide-y divide-[#f3f4f6]">
              {insights.topPairs.slice(0, 10).map((p) => (
                <div key={`${p.uid1}-${p.uid2}`} className="py-2 flex items-center justify-between text-[12px]">
                  <div className="flex items-center gap-1.5 min-w-0">
                    <button
                      type="button"
                      onClick={() => onSelectUser?.(p.uid1)}
                      className="font-medium text-[#111827] hover:text-[#2683f5] truncate cursor-pointer"
                    >
                      {p.name1}
                    </button>
                    <span className="text-[#9ca3af]">↔</span>
                    <button
                      type="button"
                      onClick={() => onSelectUser?.(p.uid2)}
                      className="font-medium text-[#111827] hover:text-[#2683f5] truncate cursor-pointer"
                    >
                      {p.name2}
                    </button>
                  </div>
                  <div className="text-[11px] text-[#6b7280] shrink-0">
                    共现 {p.sharedEpisodes} · @{p.mentions} · 回复 {p.replies}
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-2.5">
          <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
            <Network className="w-4 h-4 text-[#059669]" />
            跨群桥梁人物（跨会话活跃枢纽）
          </div>
          {!insights || insights.bridges.length === 0 ? (
            <div className="text-[12px] text-[#9ca3af] py-4 text-center">暂无跨群桥梁数据</div>
          ) : (
            <div className="divide-y divide-[#f3f4f6]">
              {insights.bridges.slice(0, 10).map((b) => (
                <div key={b.uid} className="py-2 flex items-center justify-between text-[12px]">
                  <div className="min-w-0">
                    <button
                      type="button"
                      onClick={() => onSelectUser?.(b.uid)}
                      className="font-medium text-[#111827] hover:text-[#2683f5] cursor-pointer"
                    >
                      {b.name}
                    </button>
                    {b.dept && <span className="ml-1.5 text-[11px] text-[#6b7280]">{b.dept}</span>}
                  </div>
                  <div className="text-[11px] text-[#6b7280] shrink-0">
                    跨 {b.convCount} 群 · {b.episodeCount} 段 · {b.assetCount} 资产
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      {/* Cross-MD5 Visual Near-Duplicates (Track 2E: cos >= 0.90) */}
      {semantic && semantic.nearDuplicates && semantic.nearDuplicates.length > 0 && (
        <div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-2.5">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
              <Copy className="w-4 h-4 text-[#0284c7]" />
              跨 MD5 视觉近重复截图发现（WeMM-Omni 余弦 ≥ 0.90）
            </div>
            <span className="text-[11px] text-[#6b7280]">
              识别二次压缩 / 裁剪后不同 MD5 的相似图片
            </span>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-2.5">
            {semantic.nearDuplicates.slice(0, 6).map((pair) => (
              <div
                key={`${pair.assetId1}-${pair.assetId2}`}
                className="rounded-lg border border-[#f1f5f9] bg-[#f9fafb] p-2.5 flex items-center gap-2.5"
              >
                <div className="flex items-center gap-1 shrink-0">
                  {pair.mediaUrl1 && (
                    <button
                      type="button"
                      onClick={() =>
                        onOpenLightbox?.({ src: pair.mediaUrl1!, localPath: "", title: pair.fileName1 || "图片A" })
                      }
                      className="w-11 h-11 rounded overflow-hidden border border-[#e5e7eb] cursor-pointer"
                    >
                      <img src={pair.mediaUrl1} alt="" className="w-full h-full object-cover" />
                    </button>
                  )}
                  {pair.mediaUrl2 && (
                    <button
                      type="button"
                      onClick={() =>
                        onOpenLightbox?.({ src: pair.mediaUrl2!, localPath: "", title: pair.fileName2 || "图片B" })
                      }
                      className="w-11 h-11 rounded overflow-hidden border border-[#e5e7eb] cursor-pointer"
                    >
                      <img src={pair.mediaUrl2} alt="" className="w-full h-full object-cover" />
                    </button>
                  )}
                </div>
                <div className="flex-1 min-w-0 text-[11px]">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-semibold text-[#0284c7]">
                      视觉相似度 {(pair.similarity * 100).toFixed(1)}%
                    </span>
                    <button
                      type="button"
                      onClick={() => onJumpToMessage(pair.convLid1, pair.msgLid1)}
                      className="text-[#2683f5] hover:underline cursor-pointer"
                    >
                      定位
                    </button>
                  </div>
                  <div className="text-[#4b5563] truncate mt-0.5">
                    {pair.convTitle1} ({pair.timeText1})
                  </div>
                  <div className="text-[#6b7280] truncate">
                    ↔ {pair.convTitle2} ({pair.timeText2})
                  </div>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Asset Propagation & Document Version Lineage */}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-2.5">
          <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
            <Share2 className="w-4 h-4 text-[#d97706]" />
            同 MD5 跨群传播链
          </div>
          {!insights || insights.assetPropagations.length === 0 ? (
            <div className="text-[12px] text-[#9ca3af] py-4 text-center">暂未检测到跨群转发资产</div>
          ) : (
            <div className="space-y-2">
              {insights.assetPropagations.map((ap) => (
                <div key={ap.md5} className="rounded-lg bg-[#f9fafb] border border-[#f3f4f6] p-2.5 text-[12px]">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-medium text-[#111827] truncate">{ap.fileName || "未命名媒体"}</span>
                    <span className="text-[11px] text-[#d97706] shrink-0">
                      跨 {ap.convCount} 群 · {ap.shareCount} 次
                    </span>
                  </div>
                  <div className="text-[11px] text-[#6b7280] mt-1">
                    首发：{ap.originConv} → {ap.targetConvs.slice(0, 3).join("、")}
                  </div>
                  {ap.sampleConvLid && ap.sampleMsgLid && (
                    <button
                      type="button"
                      onClick={() => onJumpToMessage(ap.sampleConvLid!, ap.sampleMsgLid!)}
                      className="mt-1 text-[11px] text-[#2683f5] hover:underline cursor-pointer"
                    >
                      定位首发消息 →
                    </button>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-2.5">
          <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
            <GitBranch className="w-4 h-4 text-[#7c3aed]" />
            文档版本演化谱系（V1 → Vn）
          </div>
          {!insights || insights.versionLineages.length === 0 ? (
            <div className="text-[12px] text-[#9ca3af] py-4 text-center">暂未检测到多版本迭代文档</div>
          ) : (
            <div className="space-y-2">
              {insights.versionLineages.map((vl) => (
                <div
                  key={`${vl.stem}-${vl.fileExt}`}
                  className="rounded-lg bg-[#f9fafb] border border-[#f3f4f6] p-2.5 text-[12px]"
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-medium text-[#111827] truncate">
                      {vl.stem}
                      {vl.fileExt}
                    </span>
                    <span className="text-[11px] text-[#7c3aed] shrink-0">
                      {vl.versionCount} 个版本 · {vl.convCount} 群
                    </span>
                  </div>
                  <div className="text-[11px] text-[#6b7280] mt-1 line-clamp-2">{vl.files.join(" → ")}</div>
                  {vl.latestConvLid && vl.latestMsgLid && (
                    <button
                      type="button"
                      onClick={() => onJumpToMessage(vl.latestConvLid!, vl.latestMsgLid!)}
                      className="mt-1 text-[11px] text-[#2683f5] hover:underline cursor-pointer"
                    >
                      跳转最新版 →
                    </button>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
