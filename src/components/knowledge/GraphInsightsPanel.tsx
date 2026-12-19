import { useMemo, useRef, useState } from "react";
import {
	ArrowUpRight,
	Building2,
	ChevronDown,
	ChevronRight,
	FileText,
	Film,
	Flame,
	GitBranch,
	Image as ImageIcon,
	Layers,
	Loader2,
	Mic,
	Moon,
	Network,
	RefreshCw,
	Share2,
	Sparkles,
	TrendingDown,
	TrendingUp,
	Users,
	X,
} from "lucide-react";

import {
	NativeService,
	type IntelligenceResp,
	type Status as KGStatus,
	type TopicDossierResp,
} from "../../mygo";
import { useLatestSeq } from "../../lib/latestSeq";
import type { LightboxTarget, PreviewTarget } from "../../lib/previewTypes";
import { DialogueSnippet } from "../DialogueSnippet";
import { PersonCollabDrawer } from "./PersonCollabDrawer";

type InsightSubTab = "sna" | "assets" | "dossiers";

export interface GraphInsightsPanelProps {
	active?: boolean;
	status: KGStatus | null;
	intel: IntelligenceResp | null;
	year: string;
	scope: "ego" | "all";
	loading: boolean;
	onChangeYear: (year: string) => void;
	onChangeScope: (scope: "ego" | "all") => void;
	onRefresh: (force: boolean) => void;
	onOpenSettings: () => void;
	onStartSync: () => void;
	onCancelSync: () => void;
	onJumpToMessage: (convLid: string, msgLid: string) => void;
	onPreviewFile?: (target: PreviewTarget) => void;
	onOpenLightbox?: (target: LightboxTarget) => void;
	onSelectUser?: (uid: string) => void;
	onNotice: (notice: { tone: "ok" | "err" | "info"; text: string } | null) => void;
}

const ROLE_BADGE: Record<string, string> = {
	output: "bg-[#ecfdf5] text-[#059669] border-[#a7f3d0]",
	dual: "bg-[#eff6ff] text-[#2563eb] border-[#bfdbfe]",
	discuss: "bg-[#f3f4f6] text-[#4b5563] border-[#e5e7eb]",
};

const TREND_BADGE: Record<string, { cls: string; icon: "up" | "down" | "flat" }> = {
	heating: { cls: "bg-[#fef2f2] text-[#dc2626]", icon: "up" },
	new: { cls: "bg-[#fffbeb] text-[#d97706]", icon: "up" },
	cooling: { cls: "bg-[#f3f4f6] text-[#6b7280]", icon: "down" },
	stable: { cls: "bg-[#f8fafc] text-[#64748b]", icon: "flat" },
};

const TOPIC_ACCENTS = ["#2683f5", "#059669", "#d97706", "#7c3aed", "#0284c7", "#db2777", "#ea580c", "#0f766e", "#4f46e5"];

export function GraphInsightsPanel({
	active = true,
	status,
	intel,
	year,
	scope,
	loading,
	onChangeYear,
	onChangeScope,
	onRefresh,
	onOpenSettings,
	onStartSync,
	onCancelSync,
	onJumpToMessage,
	onPreviewFile,
	onOpenLightbox,
	onSelectUser,
	onNotice,
}: GraphInsightsPanelProps) {
	const [subTab, setSubTab] = useState<InsightSubTab>("sna");
	const [dossierQuery, setDossierQuery] = useState("");
	const [loadingDossier, setLoadingDossier] = useState(false);
	const [liveDossier, setLiveDossier] = useState<TopicDossierResp | null>(null);
	const dossierSeq = useLatestSeq();

	const [expandedTopicId, setExpandedTopicId] = useState<number>(0);
	const [selectedVisKey, setSelectedVisKey] = useState<string>("");
	const [expandedResId, setExpandedResId] = useState<string>("");
	const [propMode, setPropMode] = useState<"cascades" | "broadcasts">("cascades");
	const [drawerUid, setDrawerUid] = useState<string | null>(null);

	const handleQueryDossier = async () => {
		const q = dossierQuery.trim();
		if (!q) return;
		const ticket = dossierSeq.next();
		setLoadingDossier(true);
		try {
			const res = await NativeService.queryKGTopicDossier({
				query: q,
				year: year || undefined,
				scope,
				limit: 16,
			});
			if (!ticket.isCurrent()) return;
			setLiveDossier(res);
		} catch (e) {
			if (ticket.isCurrent()) {
				onNotice({ tone: "err", text: `主题查询失败: ${String(e)}` });
			}
		} finally {
			if (ticket.isCurrent()) {
				setLoadingDossier(false);
			}
		}
	};

	const activeVisBucket = useMemo(() => {
		const list = intel?.assets?.visualTaxonomy ?? [];
		if (list.length === 0) return null;
		return list.find((b) => b.key === selectedVisKey) ?? list[0];
	}, [intel?.assets?.visualTaxonomy, selectedVisKey]);

	// Radial ego-anchored + broker collaboration constellation geometry
	const constellation = useMemo(() => {
		const net = intel?.sna?.network;
		if (!net || !net.nodes || net.nodes.length === 0) return null;
		const w = 640;
		const h = 248;
		const cx = w / 2;
		const cy = h / 2;

		const selfNode = net.nodes.find((n) => n.isSelf);
		const peers = net.nodes.filter((n) => !n.isSelf);
		const maxW = Math.max(1, ...peers.map((n) => n.weight));
		const maxE = Math.max(1, ...(net.edges ?? []).map((e) => e.weight));

		const positioned: Array<(typeof net.nodes)[number] & { x: number; y: number; r: number }> = [];
		if (selfNode) {
			positioned.push({ ...selfNode, x: cx, y: cy, r: 17 });
		}
		peers.forEach((p, idx) => {
			const isOuterBroker = p.role === "broker";
			const rx = isOuterBroker ? 255 : 182;
			const ry = isOuterBroker ? 98 : 76;
			const angle = -Math.PI / 2 + (idx * 2 * Math.PI) / Math.max(1, peers.length);
			positioned.push({
				...p,
				x: cx + Math.cos(angle) * rx,
				y: cy + Math.sin(angle) * ry,
				r: 9 + (p.weight / maxW) * 6,
			});
		});
		const byUid = new Map(positioned.map((n) => [n.uid, n]));
		const edges = (net.edges ?? [])
			.map((e) => {
				const s = byUid.get(e.source);
				const t = byUid.get(e.target);
				if (!s || !t) return null;
				const isEgoEdge = s.isSelf || t.isSelf;
				return {
					key: `${e.source}-${e.target}`,
					x1: s.x,
					y1: s.y,
					x2: t.x,
					y2: t.y,
					isEgoEdge,
					width: isEgoEdge ? 1.2 + (e.weight / maxE) * 2.6 : 0.9 + (e.weight / maxE) * 1.4,
					opacity: isEgoEdge ? 0.35 + (e.weight / maxE) * 0.5 : 0.18 + (e.weight / maxE) * 0.25,
				};
			})
			.filter((x): x is NonNullable<typeof x> => x !== null);
		return { w, h, nodes: positioned, edges };
	}, [intel?.sna?.network]);

	const years = intel?.availableYears ?? [];
	const propChains = propMode === "cascades" ? (intel?.assets?.cascades ?? []) : (intel?.assets?.broadcasts ?? []);
	const isModelConfigured = Boolean(
		status?.config?.enabled &&
			((status.config.embedMode || "local") === "local"
				? status.localAi?.ready
				: Boolean(status.config.endpoint)),
	);
	const hasIndexed = status?.state === "ready" && (status?.counts.episodes ?? 0) > 0;
	const isSyncing = Boolean(status?.sync?.running);
	const isPaused = !isSyncing && status?.sync?.stage === "paused";

	if (status === null) {
		return (
			<div className="max-w-5xl mx-auto px-6 py-16 flex items-center justify-center gap-2 text-[12.5px] text-[#6b7280]">
				<Loader2 className="w-4 h-4 animate-spin text-[#2683f5]" />
				<span>正在加载洞察…</span>
			</div>
		);
	}

	if (!hasIndexed) {
		return (
			<div className="max-w-5xl mx-auto px-6 py-5">
				{isSyncing ? (
					<div className="rounded-xl border border-[#e5e7eb] bg-white px-8 py-14 text-center space-y-4 max-w-xl mx-auto mt-6">
						<div className="w-11 h-11 mx-auto rounded-full bg-[#eff6ff] text-[#2683f5] flex items-center justify-center">
							<Loader2 className="w-5 h-5 animate-spin" />
						</div>
						<div className="space-y-1">
							<div className="text-[15px] font-semibold text-[#111827]">正在构建洞察数据…</div>
							<p className="text-[12.5px] text-[#6b7280]">
								{status?.sync.stageLabel || "正在构建索引"}
								{status?.sync.detail ? ` · ${status.sync.detail}` : ""}
							</p>
						</div>
						<div className="max-w-xs mx-auto space-y-1.5">
							<div className="h-2 rounded-full bg-[#e5e7eb] overflow-hidden">
								<div
									className="h-full bg-[#2683f5] transition-all duration-300"
									style={{ width: `${Math.max(4, Math.min(100, status?.sync.percent ?? 0))}%` }}
								/>
							</div>
							<div className="text-[11.5px] text-[#6b7280] tabular-nums">
								{status?.sync.total ? `${status.sync.done} / ${status.sync.total} · ` : ""}
								{status?.sync.percent ?? 0}%
								{status?.sync.etaText ? ` · ${status.sync.etaText}` : ""}
							</div>
						</div>
						<div className="pt-1">
							<button
								type="button"
								onClick={onCancelSync}
								className="h-8 px-4 rounded-lg border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[#4b5563] text-[12.5px] cursor-pointer"
							>
								暂停构建
							</button>
						</div>
					</div>
				) : (
				<div className="rounded-xl border border-[#e5e7eb] bg-white px-8 py-14 text-center space-y-3.5 max-w-xl mx-auto mt-6">
					<div className="w-11 h-11 mx-auto rounded-full bg-[#eff6ff] text-[#2683f5] flex items-center justify-center">
						<Network className="w-5 h-5" />
					</div>
					<div className="text-[15px] font-semibold text-[#111827]">
						{!isModelConfigured ? "先完成配置，解锁对话洞察" : isPaused ? "洞察构建已暂停" : "尚未构建洞察数据"}
					</div>
					<p className="text-[12.5px] text-[#6b7280] max-w-sm mx-auto leading-relaxed">
						{!isModelConfigured
							? "默认支持本地离线模型，配置完成后即可自动整理热门主题、图片文档与协作关系。"
							: isPaused
								? "当前进度已保存，点击继续构建即可从上次断点恢复。"
								: "配置已就绪，开始构建后即可查看你的主题脉络、文件汇总与协作网络。"}
					</p>
					<div className="flex items-center justify-center gap-2.5 pt-1">
						{!isModelConfigured ? (
							<button
								type="button"
								onClick={onOpenSettings}
								className="h-9 px-5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[13px] font-medium cursor-pointer"
							>
								前往配置
							</button>
						) : (
							<>
								<button
									type="button"
									onClick={onStartSync}
									className="h-9 px-5 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[13px] font-medium cursor-pointer"
								>
									{isPaused ? "继续构建" : "开始构建"}
								</button>
								<button
									type="button"
									onClick={onOpenSettings}
									className="h-9 px-4 rounded-lg border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[#374151] text-[13px] cursor-pointer"
								>
									前往配置
								</button>
							</>
						)}
					</div>
				</div>
				)}
			</div>
		);
	}

	return (
		<div className="max-w-5xl mx-auto px-6 py-5 space-y-4">
			{/* Top Control Bar: Scope + Year + Sub-Tabs */}
			<div className="rounded-xl border border-[#e5e7eb] bg-white px-4 py-3 flex flex-wrap items-center justify-between gap-3">
				<div className="flex items-center gap-2 flex-wrap">
					<div className="inline-flex items-center bg-[#f3f4f6] p-0.5 rounded-lg text-[12px]">
						{(
							[
								{ id: "sna", label: "协作关系", icon: Network },
								{ id: "assets", label: "图片与文件", icon: ImageIcon },
								{ id: "dossiers", label: "主题与专家", icon: Layers },
							] as const
						).map((tab) => {
							const Icon = tab.icon;
							const active = subTab === tab.id;
							return (
								<button
									key={tab.id}
									type="button"
									onClick={() => setSubTab(tab.id)}
									className={`px-2.5 py-1 rounded-md flex items-center gap-1.5 transition cursor-pointer ${
										active ? "bg-white text-[#111827] font-medium shadow-2xs" : "text-[#6b7280] hover:text-[#111827]"
									}`}
								>
									<Icon className="w-3.5 h-3.5" />
									<span>{tab.label}</span>
								</button>
							);
						})}
					</div>

					{/* Perspective Switcher */}
					<div className="inline-flex items-center rounded-lg border border-[#e5e7eb] overflow-hidden text-[11.5px]">
						<button
							type="button"
							onClick={() => onChangeScope("ego")}
							className={`px-2.5 py-1 transition cursor-pointer ${
								scope === "ego" ? "bg-[#2683f5] text-white font-medium" : "bg-white text-[#4b5563] hover:bg-[#f9fafb]"
							}`}
						>
							我的视角
						</button>
						<button
							type="button"
							onClick={() => onChangeScope("all")}
							className={`px-2.5 py-1 transition cursor-pointer ${
								scope === "all" ? "bg-[#2683f5] text-white font-medium" : "bg-white text-[#4b5563] hover:bg-[#f9fafb]"
							}`}
						>
							全局视角
						</button>
					</div>

					{/* Year Selector */}
					<select
						value={year}
						onChange={(e) => onChangeYear(e.target.value)}
						className="h-7 px-2.5 rounded-lg border border-[#e5e7eb] bg-white text-[11.5px] text-[#374151] focus:outline-none focus:border-[#2683f5] cursor-pointer"
					>
						<option value="">全部年份</option>
						{years.map((yr) => (
							<option key={yr} value={yr}>
								{yr} 年
							</option>
						))}
					</select>
				</div>

				<div className="flex items-center gap-2 text-[11px] text-[#6b7280]">
					{intel?.ready && (
						<span className="px-2 py-0.5 rounded-full bg-[#f3f4f6] font-mono tabular-nums">
							已整理 {intel.analyzedEpisodes} 段对话
						</span>
					)}
					<button
						type="button"
						onClick={() => onRefresh(true)}
						disabled={loading}
						className="h-7 px-2.5 rounded-lg border border-[#e5e7eb] hover:border-[#2683f5] text-[#4b5563] hover:text-[#2683f5] inline-flex items-center gap-1 transition cursor-pointer"
					>
						<RefreshCw className={`w-3 h-3 ${loading ? "animate-spin" : ""}`} />
						重算
					</button>
				</div>
			</div>

			{loading && !intel ? (
				<div className="rounded-xl border border-[#e5e7eb] bg-white py-20 flex flex-col items-center justify-center gap-2.5 text-[12.5px] text-[#6b7280]">
					<Loader2 className="w-5 h-5 animate-spin text-[#2683f5]" />
					<span>正在生成洞察报告…</span>
				</div>
			) : !intel || !intel.ready ? (
				<div className="rounded-xl border border-[#e5e7eb] bg-white py-14 px-6 text-center space-y-3 text-[13px] text-[#6b7280]">
					<div>当前范围暂无足够的洞察数据，可尝试切换年份或重新同步。</div>
					<div className="flex items-center justify-center gap-2">
						<button
							type="button"
							onClick={onStartSync}
							className="h-8 px-4 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[12.5px] font-medium cursor-pointer"
						>
							同步数据
						</button>
						<button
							type="button"
							onClick={onOpenSettings}
							className="h-8 px-3.5 rounded-lg border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] text-[#374151] text-[12.5px] cursor-pointer"
						>
							前往配置
						</button>
					</div>
				</div>
			) : (
				<>
					{/* ================================================================
					    TAB 1: 议题卷宗与全模态专家
					   ================================================================ */}
					{subTab === "dossiers" && (
						<div className="space-y-4">
							{/* On-Demand Cross-Modal Topic Dossier + 3-Modality Expert Finder */}
							<div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-3">
								<div className="flex items-center justify-between gap-2">
									<div>
										<div className="text-[13.5px] font-semibold text-[#111827] flex items-center gap-1.5">
											<Sparkles className="w-4 h-4 text-[#2683f5]" />
											按主题查资料与相关人
										</div>
										<div className="text-[11.5px] text-[#6b7280]">
											输入项目名或关键词，汇总相关聊天、文档、图片及主要负责人
										</div>
									</div>
								</div>

								<div className="flex items-center gap-2">
									<input
										type="text"
										value={dossierQuery}
										onChange={(e) => setDossierQuery(e.target.value)}
										onKeyDown={(e) => {
											if (e.key === "Enter") void handleQueryDossier();
										}}
										placeholder="例如：数智化审计平台二期、第五届论坛、大模型部署、审计整改报告…"
										className="flex-1 h-9 px-3 rounded-lg bg-[#f3f4f6] text-[12.5px] text-[#111827] focus:outline-none focus:bg-white focus:ring-1 focus:ring-[#2683f5]"
									/>
									<button
										type="button"
										onClick={() => void handleQueryDossier()}
										disabled={loadingDossier || !dossierQuery.trim()}
										className="h-9 px-4 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[12.5px] font-medium flex items-center gap-1.5 cursor-pointer"
									>
										{loadingDossier ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Layers className="w-3.5 h-3.5" />}
										生成卷宗
									</button>
									{liveDossier && (
										<button
											type="button"
											onClick={() => setLiveDossier(null)}
											className="h-9 px-2.5 rounded-lg border border-[#e5e7eb] text-[#6b7280] hover:text-[#111827] cursor-pointer"
											title="收起卷宗"
										>
											<X className="w-4 h-4" />
										</button>
									)}
								</div>

								{/* Live Cross-Modal Dossier Result */}
								{liveDossier && (
									<div className="pt-2 border-t border-[#f1f5f9] space-y-4">
										<div className="flex flex-wrap items-center justify-between gap-2 text-[11.5px]">
											<span className="font-semibold text-[#111827]">
												「{liveDossier.query}」主题汇总
												<span className="font-normal text-[#6b7280] ml-2">
													{liveDossier.episodeCount} 段对话 · {liveDossier.docs.length} 份文档 · {liveDossier.images.length} 张图 · {liveDossier.experts.length} 位核心专家
												</span>
											</span>
											<span className="font-mono text-[11px] text-[#9ca3af]">{liveDossier.elapsedMs}ms</span>
										</div>

										{/* 3-Modality Experts Grid */}
										{liveDossier.experts.length > 0 && (
											<div className="space-y-1.5">
												<div className="text-[11.5px] font-medium text-[#4b5563]">相关专家（点击查看协作画像）</div>
												<div className="grid grid-cols-1 md:grid-cols-2 gap-2">
													{liveDossier.experts.map((ex, idx) => (
														<div
															key={ex.uid}
															className="rounded-lg border border-[#e5e7eb] bg-[#fafbfd] p-2.5 space-y-1.5"
														>
															<div className="flex items-center justify-between gap-2">
																<div className="flex items-center gap-2 min-w-0">
																	<span className="w-5 h-5 rounded-full bg-[#2683f5]/10 text-[#2683f5] text-[11px] font-bold flex items-center justify-center shrink-0">
																		{idx + 1}
																	</span>
																	<button
																		type="button"
																		onClick={() => setDrawerUid(ex.uid)}
																		className="text-[12.5px] font-semibold text-[#111827] hover:text-[#2683f5] truncate cursor-pointer"
																	>
																		{ex.name}
																	</button>
																	{(ex.l2Dept || ex.dept) && (
																		<span className="text-[10.5px] text-[#6b7280] truncate">{ex.dept || ex.l2Dept}</span>
																	)}
																</div>
																<span
																	className={`px-1.5 py-0.5 rounded border text-[10px] font-medium shrink-0 ${
																		ROLE_BADGE[ex.role] || ROLE_BADGE.discuss
																	}`}
																>
																	{ex.roleLabel}
																</span>
															</div>
															<div className="text-[11px] text-[#6b7280] flex items-center gap-2 flex-wrap tabular-nums">
																<span>{ex.episodeHits} 段讨论</span>
																<span>·</span>
																<span>{ex.docHits} 份文档</span>
																{ex.topConvTitle && <span className="truncate">· {ex.topConvTitle}</span>}
															</div>
															{ex.evidence && ex.evidence.length > 0 && (
																<div className="flex flex-wrap gap-1">
																	{ex.evidence.slice(0, 2).map((ev, eIdx) => (
																		<button
																			key={eIdx}
																			type="button"
																			onClick={() => onJumpToMessage(ev.convLid, ev.msgLid)}
																			className="max-w-full px-2 py-0.5 rounded bg-white border border-[#e5e7eb] hover:border-[#2683f5] text-[10.5px] text-[#374151] truncate cursor-pointer"
																		>
																			{ev.kind === "doc" ? "📄 " : "💬 "}
																			{ev.title}
																		</button>
																	))}
																</div>
															)}
														</div>
													))}
												</div>
											</div>
										)}

										{/* Linked Docs & Images side by side */}
										<div className="grid grid-cols-1 lg:grid-cols-2 gap-3">
											{liveDossier.docs.length > 0 && (
												<div className="rounded-lg border border-[#edf0f5] p-3 space-y-1.5">
													<div className="text-[11.5px] font-semibold text-[#374151] flex items-center gap-1.5">
														<FileText className="w-3.5 h-3.5 text-[#d97706]" />
														关联文档与扫描页 ({liveDossier.docs.length})
													</div>
													{liveDossier.docs.slice(0, 5).map((doc) => (
														<div key={doc.assetId} className="flex items-center justify-between gap-2 text-[11.5px] py-1 border-b border-[#f3f4f6] last:border-0">
															<div className="min-w-0 flex-1">
																<div className="font-medium text-[#1f2937] truncate">{doc.fileName}</div>
																<div className="text-[10.5px] text-[#6b7280] truncate">
																	{doc.convTitle} · {doc.timeText}
																	{doc.unitKind === "visual_page" ? ` · PDF 第${doc.pageNum}页` : ""}
																</div>
															</div>
															<div className="flex items-center gap-2 shrink-0">
																{doc.localPath && onPreviewFile && (
																	<button
																		type="button"
																		onClick={() =>
																			onPreviewFile({
																				fileName: doc.fileName,
																				ext: doc.fileExt || "",
																				localPath: doc.localPath!,
																				mediaUrl: doc.mediaUrl || "",
																			})
																		}
																		className="text-[11px] text-[#059669] hover:underline cursor-pointer"
																	>
																		打开
																	</button>
																)}
																<button
																	type="button"
																	onClick={() => onJumpToMessage(doc.convLid, doc.msgLid)}
																	className="text-[11px] text-[#2683f5] hover:underline cursor-pointer"
																>
																	定位
																</button>
															</div>
														</div>
													))}
												</div>
											)}

											{liveDossier.images.length > 0 && (
												<div className="rounded-lg border border-[#edf0f5] p-3 space-y-2">
													<div className="text-[11.5px] font-semibold text-[#374151] flex items-center gap-1.5">
														<ImageIcon className="w-3.5 h-3.5 text-[#0284c7]" />
														相关图片 ({liveDossier.images.length})
													</div>
													<div className="grid grid-cols-4 gap-2">
														{liveDossier.images.slice(0, 8).map((im) =>
															im.mediaUrl ? (
																<button
																	key={im.assetId}
																	type="button"
																	onClick={() =>
																		onOpenLightbox?.({
																			src: im.mediaUrl!,
																			localPath: im.localPath || "",
																			title: `${im.convTitle} · ${im.timeText}`,
																		})
																	}
																	className="aspect-square rounded-lg overflow-hidden border border-[#e5e7eb] hover:border-[#2683f5] cursor-pointer bg-[#f3f4f6]"
																>
																	<img src={im.mediaUrl} alt="" className="w-full h-full object-cover" />
																</button>
															) : null,
														)}
													</div>
												</div>
											)}
										</div>

										{/* Chronological Timeline */}
										{liveDossier.timeline.length > 0 && (
											<div className="space-y-1.5">
												<div className="text-[11.5px] font-semibold text-[#374151]">关键讨论时间轴</div>
												<div className="space-y-1.5 max-h-[260px] overflow-y-auto thin-scroll pr-1">
													{liveDossier.timeline.slice(0, 8).map((it) => (
														<button
															key={it.epId}
															type="button"
															onClick={() => onJumpToMessage(it.convLid, it.msgLid)}
															className="w-full text-left rounded-lg border border-[#edf0f5] hover:border-[#bfdbfe] bg-[#fafbfd] px-3 py-2 transition cursor-pointer"
														>
															<div className="flex items-center justify-between text-[10.5px] text-[#6b7280] mb-0.5">
																<span className="font-medium text-[#1f2937] truncate">{it.convTitle}</span>
																<span className="font-mono shrink-0">{it.timeText}</span>
															</div>
															<DialogueSnippet
																text={it.snippet}
																maxTurns={3}
																compact
																className="text-[11.5px] leading-relaxed"
															/>
														</button>
													))}
												</div>
											</div>
										)}
									</div>
								)}
							</div>

							{/* Auto-Discovered Louvain Cross-Group Topic Dossiers */}
							<div className="space-y-2.5">
								<div className="flex items-center justify-between px-1">
									<div className="text-[13px] font-semibold text-[#111827]">
										热门主题脉络
									</div>
									<span className="text-[11px] text-[#6b7280]">
										共 {intel.topics.length} 个主题 · 点击展开详情
									</span>
								</div>

								<div className="grid grid-cols-1 gap-3">
									{intel.topics.map((t, idx) => {
										const open = expandedTopicId === t.id;
										const accent = TOPIC_ACCENTS[idx % TOPIC_ACCENTS.length];
										const maxM = Math.max(1, ...(t.monthly ?? []).map((m) => m.count));
										return (
											<div
												key={t.id}
												className="rounded-xl border border-[#e5e7eb] bg-white overflow-hidden transition"
											>
												<button
													type="button"
													onClick={() => setExpandedTopicId(open ? -1 : t.id)}
													className="w-full px-4 py-3 flex items-center justify-between gap-3 hover:bg-[#fafbfd] text-left cursor-pointer"
												>
													<div className="flex items-center gap-3 min-w-0 flex-1">
														<span className="w-2.5 h-8 rounded-full shrink-0" style={{ backgroundColor: accent }} />
														<div className="min-w-0 flex-1">
															<div className="flex items-center gap-2 flex-wrap">
																<span className="text-[13.5px] font-semibold text-[#111827] truncate">{t.label}</span>
																<span className="px-1.5 py-0.5 rounded bg-[#f3f4f6] text-[10.5px] font-mono text-[#4b5563] tabular-nums">
																	{t.count} 段 ({Math.round(t.share * 100)}%)
																</span>
																{t.peakMonth && (
																	<span className="text-[10.5px] text-[#6b7280] font-mono">
																		峰值 {t.peakMonth}
																	</span>
																)}
																{t.nightCount > 0 && (
																	<span className="inline-flex items-center gap-0.5 text-[10.5px] text-[#6366f1]">
																		<Moon className="w-3 h-3" />
																		夜航 {t.nightCount}
																	</span>
																)}
															</div>
															<div className="mt-1 flex items-center gap-2 text-[11px] text-[#6b7280] flex-wrap">
																<span>跨 {t.convCount} 会话</span>
																{t.topConvTitle && <span>· 核心群：{t.topConvTitle}</span>}
																<span>· 文档 {t.topDocs.length}</span>
																<span>· 截图 {t.topImages.length}</span>
															</div>
														</div>
													</div>

													{/* Mini Sparkline */}
													{t.monthly && t.monthly.length > 1 && (
														<div className="hidden sm:flex items-end gap-0.5 h-7 w-28 shrink-0">
															{t.monthly.map((m) => (
																<div
																	key={m.ym}
																	title={`${m.ym}: ${m.count} 段`}
																	className="flex-1 rounded-t-xs"
																	style={{
																		height: `${Math.max(12, Math.round((m.count / maxM) * 100))}%`,
																		backgroundColor: accent,
																		opacity: 0.28 + (m.count / maxM) * 0.72,
																	}}
																/>
															))}
														</div>
													)}

													{open ? (
														<ChevronDown className="w-4 h-4 text-[#9ca3af] shrink-0" />
													) : (
														<ChevronRight className="w-4 h-4 text-[#9ca3af] shrink-0" />
													)}
												</button>

												{open && (
													<div className="px-4 pb-4 pt-2 border-t border-[#f1f5f9] bg-[#fafbfd]/60 space-y-3">
														{/* Drivers + Sample quote */}
														<div className="flex flex-wrap items-center justify-between gap-2">
															<div className="flex items-center gap-1.5 flex-wrap text-[11.5px]">
																<span className="text-[#6b7280]">核心推进人：</span>
																{t.drivers.length === 0 ? (
																	<span className="text-[#9ca3af]">仅个人/单向记录</span>
																) : (
																	t.drivers.map((dr) => (
																		<button
																			key={dr.uid}
																			type="button"
																			onClick={() => setDrawerUid(dr.uid)}
																			className="px-2 py-0.5 rounded-full bg-white border border-[#e5e7eb] hover:border-[#2683f5] text-[#1f2937] hover:text-[#2683f5] transition cursor-pointer"
																		>
																			{dr.name}
																			<span className="text-[#9ca3af] ml-1 text-[10.5px] font-mono">{dr.episodeCount}</span>
																		</button>
																	))
																)}
															</div>
															{t.sampleConvLid && t.sampleMsgLid && (
																<button
																	type="button"
																	onClick={() => onJumpToMessage(t.sampleConvLid!, t.sampleMsgLid!)}
																	className="text-[11.5px] text-[#2683f5] hover:underline inline-flex items-center gap-0.5 cursor-pointer"
																>
																	定位代表原话
																	<ArrowUpRight className="w-3.5 h-3.5" />
																</button>
															)}
														</div>

														{t.sampleSnippet && (
															<div className="text-[12px] bg-white rounded-lg border border-[#edf0f5] px-3 py-2 leading-relaxed">
																<DialogueSnippet text={t.sampleSnippet} maxTurns={4} />
															</div>
														)}

														{/* Cross-modal Docs & Images & Media */}
														<div className="grid grid-cols-1 lg:grid-cols-2 gap-3">
															<div className="rounded-lg border border-[#edf0f5] bg-white p-3 space-y-1.5">
																<div className="text-[11.5px] font-semibold text-[#374151] flex items-center gap-1.5">
																	<FileText className="w-3.5 h-3.5 text-[#d97706]" />
																	语义挂载文档 ({t.topDocs.length})
																</div>
																{t.topDocs.length === 0 ? (
																	<div className="text-[11px] text-[#9ca3af] py-2">该议题偏向口头沟通，无高置信度关联文档</div>
																) : (
																	t.topDocs.map((doc) => (
																		<div key={doc.assetId} className="flex items-center justify-between gap-2 text-[11.5px] py-1 border-b border-[#f3f4f6] last:border-0">
																			<div className="min-w-0 flex-1">
																				<div className="font-medium text-[#1f2937] truncate">{doc.fileName}</div>
																				<div className="text-[10.5px] text-[#6b7280] truncate">
																					{doc.convTitle} · {doc.timeText}
																				</div>
																			</div>
																			<div className="flex items-center gap-2 shrink-0">
																				{doc.localPath && onPreviewFile && (
																					<button
																						type="button"
																						onClick={() =>
																							onPreviewFile({
																								fileName: doc.fileName,
																								ext: doc.fileExt || "",
																								localPath: doc.localPath!,
																								mediaUrl: doc.mediaUrl || "",
																							})
																						}
																						className="text-[11px] text-[#059669] hover:underline cursor-pointer"
																					>
																						打开
																					</button>
																				)}
																				<button
																					type="button"
																					onClick={() => onJumpToMessage(doc.convLid, doc.msgLid)}
																					className="text-[11px] text-[#2683f5] hover:underline cursor-pointer"
																				>
																					定位
																				</button>
																			</div>
																		</div>
																	))
																)}
															</div>

															<div className="rounded-lg border border-[#edf0f5] bg-white p-3 space-y-2">
																<div className="text-[11.5px] font-semibold text-[#374151] flex items-center gap-1.5">
																	<ImageIcon className="w-3.5 h-3.5 text-[#0284c7]" />
																	语义挂载图片与音视频 ({t.topImages.length + t.topMedia.length})
																</div>
																{t.topImages.length === 0 && t.topMedia.length === 0 ? (
																	<div className="text-[11px] text-[#9ca3af] py-2">暂无高置信度视觉或音视频资产</div>
																) : (
																	<div className="space-y-2">
																		{t.topImages.length > 0 && (
																			<div className="grid grid-cols-4 gap-2">
																				{t.topImages.map((im) =>
																					im.mediaUrl ? (
																						<button
																							key={im.assetId}
																							type="button"
																							onClick={() =>
																								onOpenLightbox?.({
																									src: im.mediaUrl!,
																									localPath: im.localPath || "",
																									title: `${im.convTitle} · ${im.timeText}`,
																								})
																							}
																							className="aspect-square rounded-lg overflow-hidden border border-[#e5e7eb] hover:border-[#2683f5] cursor-pointer bg-[#f3f4f6]"
																						>
																							<img src={im.mediaUrl} alt="" className="w-full h-full object-cover" />
																						</button>
																					) : null,
																				)}
																			</div>
																		)}
																		{t.topMedia.map((md) => (
																			<button
																				key={md.assetId}
																				type="button"
																				onClick={() => onJumpToMessage(md.convLid, md.msgLid)}
																				className="w-full text-left flex items-center gap-2 px-2 py-1 rounded bg-[#f9fafb] hover:bg-[#eff6ff] text-[11px] text-[#374151] cursor-pointer"
																			>
																				{md.modality === "audio" ? (
																					<Mic className="w-3.5 h-3.5 text-[#059669] shrink-0" />
																				) : (
																					<Film className="w-3.5 h-3.5 text-[#7c3aed] shrink-0" />
																				)}
																				<span className="truncate flex-1">{md.fileName || md.convTitle}</span>
																				<span className="font-mono text-[10px] text-[#9ca3af]">{md.timeText}</span>
																			</button>
																		))}
																	</div>
																)}
															</div>
														</div>
													</div>
												)}
											</div>
										);
									})}
								</div>
							</div>
						</div>
					)}

					{/* ================================================================
					    TAB 2: 多模态资产透视（零 OCR 视觉分类 + 文档共振 + 语义谱系 + 接力传播链）
					   ================================================================ */}
					{subTab === "assets" && (
						<div className="space-y-4">
							{/* Zero-OCR Image Semantic Taxonomy */}
							<div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-3">
								<div className="flex flex-wrap items-center justify-between gap-2">
									<div>
										<div className="text-[13.5px] font-semibold text-[#111827] flex items-center gap-1.5">
											<ImageIcon className="w-4 h-4 text-[#0284c7]" />
											图片智能分类
										</div>
										<div className="text-[11.5px] text-[#6b7280]">
											共 {intel.assets.totalImages} 张图片，已自动归类 {intel.assets.classifiedImages} 张
										</div>
									</div>
								</div>

								{!intel.assets.visualAvailable ? (
									<div className="text-[12px] text-[#6b7280] py-4">{intel.assets.visualNote || "智能模型未运行"}</div>
								) : intel.assets.visualTaxonomy.length === 0 ? (
									<div className="text-[12px] text-[#9ca3af] py-4">当前范围暂无已归类图片</div>
								) : (
									<>
										<div className="flex flex-wrap gap-1.5">
											{intel.assets.visualTaxonomy.map((b) => {
												const active = activeVisBucket?.key === b.key;
												return (
													<button
														key={b.key}
														type="button"
														onClick={() => setSelectedVisKey(b.key)}
														className={`px-3 py-1.5 rounded-lg border text-[11.5px] inline-flex items-center gap-1.5 transition cursor-pointer ${
															active
																? "border-[#2683f5] bg-[#eff6ff] text-[#1d4ed8] font-medium"
																: "border-[#e5e7eb] bg-[#fafbfd] text-[#4b5563] hover:border-[#bfdbfe]"
														}`}
													>
														<span>{b.label}</span>
														<span className="font-mono text-[10.5px] opacity-80 tabular-nums">
															{b.count} ({Math.round(b.share * 100)}%)
														</span>
													</button>
												);
											})}
										</div>

										{activeVisBucket && (
											<div className="pt-2 border-t border-[#f1f5f9] space-y-2">
												<div className="text-[11.5px] text-[#6b7280]">
													<strong className="text-[#111827]">{activeVisBucket.label}</strong> · {activeVisBucket.subtitle}
												</div>
												<div className="grid grid-cols-2 sm:grid-cols-4 gap-2.5">
													{activeVisBucket.samples.map((sm) => (
														<div
															key={sm.assetId}
															className="rounded-lg border border-[#e5e7eb] overflow-hidden bg-[#fafbfd] flex flex-col"
														>
															{sm.mediaUrl ? (
																<button
																	type="button"
																	onClick={() =>
																		onOpenLightbox?.({
																			src: sm.mediaUrl!,
																			localPath: sm.localPath || "",
																			title: `${activeVisBucket.label} · ${sm.convTitle}`,
																		})
																	}
																	className="h-28 w-full overflow-hidden bg-[#f3f4f6] cursor-pointer"
																>
																	<img src={sm.mediaUrl} alt="" className="w-full h-full object-cover hover:scale-105 transition" />
																</button>
															) : (
																<div className="h-28 bg-[#f3f4f6] flex items-center justify-center text-[#9ca3af]">
																	<ImageIcon className="w-5 h-5" />
																</div>
															)}
															<div className="p-2 text-[10.5px] space-y-0.5">
																<div className="font-medium text-[#1f2937] truncate">{sm.convTitle}</div>
																<div className="flex items-center justify-between text-[#9ca3af]">
																	<span className="font-mono">{sm.timeText.slice(0, 10)}</span>
																	<button
																		type="button"
																		onClick={() => onJumpToMessage(sm.convLid, sm.msgLid)}
																		className="text-[#2683f5] hover:underline cursor-pointer"
																	>
																		定位
																	</button>
																</div>
															</div>
														</div>
													))}
												</div>
											</div>
										)}
									</>
								)}
							</div>

							{/* Document Resonance (DocUnit <-> Episode Cross-Modal Alignment) */}
							<div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-3">
								<div className="flex flex-wrap items-center justify-between gap-2">
									<div>
										<div className="text-[13.5px] font-semibold text-[#111827] flex items-center gap-1.5">
											<Flame className="w-4 h-4 text-[#ea580c]" />
											热门讨论文档
										</div>
										<div className="text-[11.5px] text-[#6b7280]">
											按文档发出前后 14 天内的相关讨论热度排序
										</div>
									</div>
									{intel.assets.resonanceSummary.totalDocs > 0 && (
										<div className="flex items-center gap-2 text-[11px] tabular-nums">
											<span className="px-2 py-0.5 rounded-full bg-[#fff7ed] text-[#c2410c] font-medium">
												热门讨论 {intel.assets.resonanceSummary.highCount}
											</span>
											<span className="px-2 py-0.5 rounded-full bg-[#eff6ff] text-[#2563eb]">
												小组讨论 {intel.assets.resonanceSummary.localCount}
											</span>
											<span className="px-2 py-0.5 rounded-full bg-[#f3f4f6] text-[#6b7280]">
												资料备案 {intel.assets.resonanceSummary.silentCount}
											</span>
										</div>
									)}
								</div>

								{intel.assets.docResonances.length === 0 ? (
									<div className="text-[12px] text-[#9ca3af] py-4 text-center">当前范围暂无热门讨论文档</div>
								) : (
									<div className="space-y-2">
										{intel.assets.docResonances.slice(0, 10).map((doc) => {
											const expanded = expandedResId === doc.assetId;
											return (
												<div key={doc.assetId} className="rounded-lg border border-[#edf0f5] bg-[#fafbfd] overflow-hidden">
													<button
														type="button"
														onClick={() => setExpandedResId(expanded ? "" : doc.assetId)}
														className="w-full px-3.5 py-2.5 flex items-center justify-between gap-3 text-left hover:bg-[#f3f6fb] cursor-pointer"
													>
														<div className="min-w-0 flex-1">
															<div className="flex items-center gap-2 flex-wrap">
																<span
																	className={`px-1.5 py-0.5 rounded text-[10px] font-medium ${
																		doc.tier === "high"
																			? "bg-[#ffedd5] text-[#c2410c]"
																			: "bg-[#dbeafe] text-[#1d4ed8]"
																	}`}
																>
																	{doc.tier === "high" ? "热门文档" : "小组讨论"}
																</span>
																<span className="text-[12.5px] font-medium text-[#111827] truncate">{doc.fileName}</span>
																{doc.versionCount > 1 && (
																	<span className="text-[10.5px] text-[#7c3aed] font-mono">
																		{doc.versionCount} 版合并
																	</span>
																)}
															</div>
															<div className="mt-0.5 text-[11px] text-[#6b7280] truncate">
																首发：{doc.convTitle} · {doc.senderName} · {doc.timeText}
															</div>
														</div>
														<div className="text-right shrink-0">
															<div className="text-[11.5px] font-semibold text-[#c2410c] tabular-nums">
																引发 {doc.episodeCount} 段讨论
															</div>
															<div className="text-[10.5px] text-[#6b7280] tabular-nums">跨 {doc.convCount} 个会话</div>
														</div>
													</button>
													{expanded && (
														<div className="px-3.5 pb-3 pt-2 border-t border-[#edf0f5] bg-white space-y-2">
															<div className="flex items-center justify-between text-[11px]">
																<span className="font-medium text-[#4b5563]">相关讨论记录：</span>
																<div className="flex items-center gap-2.5">
																	{doc.localPath && onPreviewFile && (
																		<button
																			type="button"
																			onClick={() =>
																				onPreviewFile({
																					fileName: doc.fileName,
																					ext: doc.fileExt || "",
																					localPath: doc.localPath!,
																					mediaUrl: doc.mediaUrl || "",
																				})
																			}
																			className="text-[#059669] hover:underline cursor-pointer"
																		>
																			打开原文档
																		</button>
																	)}
																	<button
																		type="button"
																		onClick={() => onJumpToMessage(doc.convLid, doc.msgLid)}
																		className="text-[#2683f5] hover:underline cursor-pointer"
																	>
																		定位文档消息
																	</button>
																</div>
															</div>
															{doc.topEpisodes.map((ep) => (
																<button
																	key={ep.epId}
																	type="button"
																	onClick={() => onJumpToMessage(ep.convLid, ep.msgLid)}
																	className="w-full text-left p-2 rounded-lg border border-[#f1f5f9] hover:border-[#bfdbfe] bg-[#fafbfd] text-[11.5px] cursor-pointer"
																>
																	<div className="flex items-center justify-between text-[10.5px] text-[#6b7280] mb-0.5">
																		<span className="font-medium text-[#1f2937]">{ep.convTitle}</span>
																		<span className="font-mono">{ep.timeText} · 相关度 {(ep.score * 100).toFixed(0)}%</span>
																	</div>
																	<DialogueSnippet
																		text={ep.snippet}
																		maxTurns={3}
																		compact
																		className="text-[11.5px] leading-relaxed"
																	/>
																</button>
															))}
														</div>
													)}
												</div>
											);
										})}
									</div>
								)}
							</div>

							{/* DocUnit Semantic Lineages & Multi-Sender File Propagation Chains */}
							<div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
								{/* Semantic Document Lineage */}
								<div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-2.5">
									<div className="flex items-center justify-between">
										<div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
											<GitBranch className="w-4 h-4 text-[#7c3aed]" />
											文档版本演进
										</div>
										<span className="text-[11px] text-[#6b7280]">{intel.assets.semanticLineages.length} 条</span>
									</div>
									{intel.assets.semanticLineages.length === 0 ? (
										<div className="text-[12px] text-[#9ca3af] py-6 text-center">暂未检测到多版本迭代文档</div>
									) : (
										<div className="space-y-2">
											{intel.assets.semanticLineages.slice(0, 10).map((vl) => (
												<div key={vl.id} className="rounded-lg bg-[#fafbfd] border border-[#edf0f5] p-2.5 text-[11.5px] space-y-1.5">
													<div className="flex items-center justify-between gap-2">
														<span className="font-medium text-[#111827] truncate">{vl.title}</span>
														<div className="flex items-center gap-1 shrink-0">
															{vl.hasCrossFormat && (
																<span className="px-1.5 py-0.5 rounded bg-[#f3e8ff] text-[#7c3aed] text-[10px] font-medium">
																	跨格式
																</span>
															)}
															<span className="text-[10.5px] font-mono text-[#7c3aed]">
																{vl.versionCount} 版 · {vl.convCount} 群
															</span>
														</div>
													</div>
													<div className="space-y-0.5">
														{vl.files.slice(-4).map((f) => (
															<button
																key={f.assetId}
																type="button"
																onClick={() => onJumpToMessage(f.convLid, f.msgLid)}
																className="w-full text-left flex items-center justify-between gap-2 text-[11px] text-[#4b5563] hover:text-[#2683f5] cursor-pointer"
															>
																<span className="truncate">→ {f.fileName}</span>
																<span className="font-mono text-[10px] text-[#9ca3af] shrink-0">
																	{f.timeText.slice(5, 10)}
																	{f.similarity ? ` (${(f.similarity * 100).toFixed(0)}%)` : ""}
																</span>
															</button>
														))}
													</div>
												</div>
											))}
										</div>
									)}
								</div>

								{/* File Propagation Chains: Cascades vs Broadcasts */}
								<div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-2.5">
									<div className="flex items-center justify-between gap-2">
										<div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
											<Share2 className="w-4 h-4 text-[#d97706]" />
											文件传播链路
										</div>
										<div className="inline-flex rounded-md border border-[#e5e7eb] text-[11px] overflow-hidden">
											<button
												type="button"
												onClick={() => setPropMode("cascades")}
												className={`px-2 py-0.5 cursor-pointer ${
													propMode === "cascades" ? "bg-[#d97706] text-white font-medium" : "bg-white text-[#4b5563]"
												}`}
											>
												多人接力 ({intel.assets.cascades.length})
											</button>
											<button
												type="button"
												onClick={() => setPropMode("broadcasts")}
												className={`px-2 py-0.5 cursor-pointer ${
													propMode === "broadcasts" ? "bg-[#d97706] text-white font-medium" : "bg-white text-[#4b5563]"
												}`}
											>
												单人群发 ({intel.assets.broadcasts.length})
											</button>
										</div>
									</div>

									{propChains.length === 0 ? (
										<div className="text-[12px] text-[#9ca3af] py-6 text-center">暂无对应类型的跨群文件传播链</div>
									) : (
										<div className="space-y-2">
											{propChains.slice(0, 8).map((ap) => (
												<div key={ap.md5} className="rounded-lg bg-[#fafbfd] border border-[#edf0f5] p-2.5 text-[11.5px] space-y-1.5">
													<div className="flex items-center justify-between gap-2">
														<span className="font-medium text-[#111827] truncate">{ap.fileName}</span>
														<div className="flex items-center gap-1 shrink-0">
															{ap.hasRename && (
																<span className="px-1.5 py-0.5 rounded bg-[#fef3c7] text-[#b45309] text-[10px]">
																	曾改名
																</span>
															)}
															<span className="text-[10.5px] font-mono text-[#d97706]">
																{ap.senderCount}人 · {ap.convCount}群 · {ap.spanText}
															</span>
														</div>
													</div>
													<div className="space-y-1 pl-2 border-l-2 border-[#fde68a]">
														{ap.hops.slice(0, 5).map((hop, hIdx) => (
															<div key={`${ap.md5}-${hIdx}`} className="flex items-center justify-between gap-2 text-[10.5px]">
																<button
																	type="button"
																	onClick={() => onJumpToMessage(hop.convLid, hop.msgLid)}
																	className="text-left text-[#4b5563] hover:text-[#2683f5] truncate cursor-pointer"
																>
																	<span className="font-medium text-[#1f2937]">
																		{hop.senderName}
																		{hop.isSelf ? "(我)" : ""}
																	</span>
																	{hop.senderL2Dept && <span className="text-[#9ca3af]">[{hop.senderL2Dept}]</span>}
																	<span> → {hop.convTitle}</span>
																	{hop.renamed && <span className="text-[#b45309] ml-1">({hop.fileName})</span>}
																</button>
																<span className="font-mono text-[#9ca3af] shrink-0">
																	{hop.deltaText || hop.timeText.slice(5, 10)}
																</span>
															</div>
														))}
													</div>
												</div>
											))}
										</div>
									)}
								</div>
							</div>
						</div>
					)}

					{/* ================================================================
					    TAB 3: 组织与协作网络（Ego SNA + 结构洞桥梁 + L2 部门矩阵）
					   ================================================================ */}
					{subTab === "sna" && (
						<div className="space-y-4">
							{/* Interactive Ego + Broker Constellation SVG */}
							{constellation && (
								<div className="rounded-xl border border-[#e5e7eb] bg-white p-4">
									<div className="flex flex-wrap items-center justify-between gap-2 mb-2">
										<div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
											<Network className="w-4 h-4 text-[#2683f5]" />
											以我为中心的协作星图（点击任意同事查看共同事项与互传文档）
										</div>
										<div className="flex items-center gap-3 text-[10.5px] text-[#6b7280]">
											<span className="inline-flex items-center gap-1">
												<span className="w-2.5 h-2.5 rounded-full bg-[#2683f5]" /> 我
											</span>
											<span className="inline-flex items-center gap-1">
												<span className="w-2.5 h-2.5 rounded-full border-2 border-[#2683f5] bg-white" /> 核心协作者
											</span>
											<span className="inline-flex items-center gap-1">
												<span className="w-2.5 h-2.5 rounded-full border-2 border-[#059669] bg-[#ecfdf5]" /> 跨部枢纽桥梁
											</span>
										</div>
									</div>

									<svg
										viewBox={`0 0 ${constellation.w} ${constellation.h}`}
										className="w-full h-[248px] bg-[#fafbfd] rounded-lg border border-[#f1f5f9]"
									>
										{constellation.edges.map((e) => (
											<line
												key={e.key}
												x1={e.x1}
												y1={e.y1}
												x2={e.x2}
												y2={e.y2}
												stroke={e.isEgoEdge ? "#2683f5" : "#94a3b8"}
												strokeWidth={e.width}
												strokeOpacity={e.opacity}
											/>
										))}
										{constellation.nodes.map((n) => {
											const isBroker = n.role === "broker" || (n.brokerScore ?? 0) >= 65;
											return (
												<g
													key={n.uid}
													className={n.isSelf ? "" : "cursor-pointer"}
													onClick={() => {
														if (!n.isSelf) setDrawerUid(n.uid);
													}}
												>
													<circle
														cx={n.x}
														cy={n.y}
														r={n.r}
														fill={n.isSelf ? "#2683f5" : isBroker ? "#ecfdf5" : "#ffffff"}
														stroke={n.isSelf ? "#1d4ed8" : isBroker ? "#059669" : "#2683f5"}
														strokeWidth={n.isSelf ? 2 : 2}
													/>
													<text
														x={n.x}
														y={n.y + n.r + 12}
														textAnchor="middle"
														fontSize="11"
														fontWeight={n.isSelf ? 700 : 500}
														fill="#1f2937"
													>
														{n.name}
													</text>
													{n.l2Dept && !n.isSelf && (
														<text
															x={n.x}
															y={n.y + n.r + 23}
															textAnchor="middle"
															fontSize="9"
															fill="#9ca3af"
														>
															{n.l2Dept.slice(0, 7)}
														</text>
													)}
												</g>
											);
										})}
									</svg>
								</div>
							)}

							{/* Ego Collaborators & Structural Brokers */}
							<div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
								{/* Ego Collaborators */}
								<div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-2.5">
									<div className="flex items-center justify-between">
										<div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
											<Users className="w-4 h-4 text-[#2683f5]" />
											我的核心协作同事（近期活跃优先）
										</div>
										<span className="text-[11px] text-[#6b7280]">点击查看详情</span>
									</div>
									{intel.sna.collaborators.length === 0 ? (
										<div className="text-[12px] text-[#9ca3af] py-4 text-center">暂无足够个人协作记录</div>
									) : (
										<div className="divide-y divide-[#f3f4f6]">
											{intel.sna.collaborators.slice(0, 12).map((c) => {
												const tb = TREND_BADGE[c.trend] || TREND_BADGE.stable;
												return (
													<button
														key={c.uid}
														type="button"
														onClick={() => setDrawerUid(c.uid)}
														className="w-full py-2 flex items-center justify-between gap-2 text-left hover:bg-[#f9fafb] rounded px-1.5 -mx-1.5 transition cursor-pointer"
													>
														<div className="min-w-0 flex-1">
															<div className="flex items-center gap-1.5 flex-wrap">
																<span className="text-[12.5px] font-semibold text-[#111827]">{c.name}</span>
																{(c.dept || c.l2Dept) && (
																	<span className="text-[10.5px] text-[#6b7280] truncate">{c.dept || c.l2Dept}</span>
																)}
																<span className={`px-1.5 py-0.5 rounded text-[10px] inline-flex items-center gap-0.5 ${tb.cls}`}>
																	{tb.icon === "up" && <TrendingUp className="w-2.5 h-2.5" />}
																	{tb.icon === "down" && <TrendingDown className="w-2.5 h-2.5" />}
																	{c.trendLabel}
																</span>
															</div>
															<div className="text-[10.5px] text-[#6b7280] mt-0.5 tabular-nums">
																{c.directionLabel} · 共事 {c.sharedEpisodes} 段 (私聊 {c.dmBiEpisodes} · 群 {c.smallGroupEps}) · 资料 {c.inboundAssets + c.outboundAssets}
															</div>
														</div>
														<span className="text-[11px] font-mono text-[#2683f5] shrink-0 tabular-nums">
															{c.recencyScore.toFixed(0)}分
														</span>
													</button>
												);
											})}
										</div>
									)}
								</div>

								{/* Cross-Department Structural Brokers */}
								<div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-2.5">
									<div className="flex items-center justify-between">
										<div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
											<Network className="w-4 h-4 text-[#059669]" />
											跨部门关键联系人
										</div>
										<span className="text-[11px] text-[#6b7280]">已除本人与大广播群</span>
									</div>
									{intel.sna.brokers.length === 0 ? (
										<div className="text-[12px] text-[#9ca3af] py-4 text-center">暂无足够跨部门工作群数据</div>
									) : (
										<div className="divide-y divide-[#f3f4f6]">
											{intel.sna.brokers.slice(0, 10).map((b) => (
												<button
													key={b.uid}
													type="button"
													onClick={() => setDrawerUid(b.uid)}
													className="w-full py-2 text-left hover:bg-[#f9fafb] rounded px-1.5 -mx-1.5 transition cursor-pointer space-y-1"
												>
													<div className="flex items-center justify-between gap-2">
														<div className="min-w-0 flex items-center gap-1.5">
															<span className="text-[12.5px] font-semibold text-[#111827]">{b.name}</span>
															<span className="text-[10.5px] text-[#6b7280] truncate">{b.dept || b.l2Dept}</span>
														</div>
														<span className="text-[11px] font-mono text-[#059669] shrink-0 tabular-nums">
															枢纽分 {b.brokerScore.toFixed(0)} · 连 {b.extDeptCount} 单位
														</span>
													</div>
													<div className="flex items-center gap-1 flex-wrap">
														{b.bridgedDepts.slice(0, 4).map((d) => (
															<span key={d} className="px-1.5 py-0.5 rounded bg-[#ecfdf5] text-[#047857] text-[10px]">
																{d}
															</span>
														))}
													</div>
												</button>
											))}
										</div>
									)}
								</div>
							</div>

							{/* L2 Organizational Collaboration Matrix */}
							<div className="rounded-xl border border-[#e5e7eb] bg-white p-4 space-y-3">
								<div className="flex items-center justify-between">
									<div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#111827]">
										<Building2 className="w-4 h-4 text-[#7c3aed]" />
										跨部门协作概览（{intel.sna.selfDept || intel.sna.selfL2Dept || "我"} ↔ 其他部门）
									</div>
									<span className="text-[11px] text-[#6b7280]">按组织架构自动汇总</span>
								</div>
								{intel.sna.deptMatrix.length === 0 ? (
									<div className="text-[12px] text-[#9ca3af] py-4 text-center">暂无跨单位协作数据</div>
								) : (
									<div className="grid grid-cols-1 md:grid-cols-2 gap-2.5">
										{intel.sna.deptMatrix.map((d) => (
											<div key={d.l2Dept} className="rounded-lg border border-[#edf0f5] bg-[#fafbfd] p-3 space-y-1.5">
												<div className="flex items-center justify-between gap-2">
													<span className="text-[12.5px] font-semibold text-[#111827] truncate">{d.l2Dept}</span>
													<span className="text-[11px] font-mono text-[#7c3aed] shrink-0 tabular-nums">
														{d.sharedEpisodes} 段 · {d.extPeopleCount} 人
													</span>
												</div>
												<div className="text-[10.5px] text-[#6b7280] flex items-center gap-2 flex-wrap">
													<span>单聊 {d.dmEpisodes} / 群聊 {d.groupEpisodes}</span>
													{d.topPeople.length > 0 && <span>· 主要接口人：{d.topPeople.slice(0, 3).join("、")}</span>}
												</div>
												{d.topConvs.length > 0 && (
													<div className="text-[10.5px] text-[#4b5563] truncate">
														高频群：{d.topConvs.join(" · ")}
													</div>
												)}
												{d.sampleFiles.length > 0 && (
													<div className="text-[10.5px] text-[#059669] truncate">
														文档：{d.sampleFiles.slice(0, 2).join(" / ")}
													</div>
												)}
											</div>
										))}
									</div>
								)}
							</div>
						</div>
					)}
				</>
			)}

			{/* Real-Time Colleague Semantic Drilldown Drawer */}
			<PersonCollabDrawer
				uid={drawerUid}
				year={year}
				parentActive={active}
				onClose={() => setDrawerUid(null)}
				onJumpToMessage={onJumpToMessage}
				onOpenUserProfile={onSelectUser}
				onPreviewFile={onPreviewFile}
				onOpenLightbox={onOpenLightbox}
			/>
		</div>
	);
}
