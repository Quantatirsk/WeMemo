import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import {
	AlertTriangle,
	ArrowUpRight,
	Compass,
	Loader2,
	Network,
	Pause,
	Play,
	PlugZap,
	RefreshCw,
	Search,
	Settings2,
	Sparkles,
	Trash2,
	X,
} from "lucide-react";

import {
  KnowledgeService,
  type ContextBinding,
  type IntelligenceResp,
  type Config as KGConfig,
} from "../mygo";
import { assistantSessionStore } from "../lib/assistantStore";
import { useLatestSeq } from "../lib/latestSeq";
import { kgIndexStore, useKGIndex } from "../lib/kgStatusCache";
import type { LightboxTarget, PreviewTarget } from "../lib/previewTypes";
import { GraphInsightsPanel } from "./knowledge/GraphInsightsPanel";
import { MCPPanel } from "./knowledge/MCPPanel";
import { SearchPanel } from "./knowledge/SearchPanel";
import { SettingsPanel } from "./knowledge/SettingsPanel";
import { ColorfulSparklesIcon } from "./WorkspaceSidebarItems";

const GraphExplorerPanel = lazy(() =>
	import("./knowledge/graph/GraphExplorerPanel").then((m) => ({ default: m.GraphExplorerPanel })),
);
const CopilotDrawer = lazy(() =>
	import("./assistant/CopilotDrawer").then((m) => ({ default: m.CopilotDrawer })),
);

type SubTab = "insights" | "graph" | "search" | "mcp" | "settings";

export function KnowledgeView({
	active = true,
	fallbackYears,
	onJumpToMessage,
	onPreviewFile,
	onOpenLightbox,
	onSelectUser,
	onOpenGlimmer,
	onPromoteAssistantThread,
}: {
	active?: boolean;
	fallbackYears?: number[];
	onJumpToMessage: (convLid: string, msgLid: string) => void;
	onPreviewFile?: (target: PreviewTarget) => void;
	onOpenLightbox?: (target: LightboxTarget) => void;
	onSelectUser?: (uid: string) => void;
	onOpenGlimmer?: () => void;
	onPromoteAssistantThread?: (threadId: string) => void;
}) {
	const [subTab, setSubTab] = useState<SubTab>("insights");
	const [graphMounted, setGraphMounted] = useState(false);
	const [copilotOpen, setCopilotOpen] = useState(false);
	const [copilotBinding, setCopilotBinding] = useState<ContextBinding | null>(null);

	const handleAskAssistant = useCallback((binding: ContextBinding, prompt?: string) => {
		setCopilotBinding(binding);
		setCopilotOpen(true);
		if (prompt) {
			void assistantSessionStore.askWithBinding("knowledgeCopilot", prompt, binding);
		}
	}, []);
	const mainScrollRef = useRef<HTMLDivElement>(null);
	const scrollByTabRef = useRef<Record<SubTab, number>>({
		insights: 0,
		graph: 0,
		search: 0,
		mcp: 0,
		settings: 0,
	});
	const {
		status,
		derived,
		loading: loadingStatus,
		dataVersion,
		lastNotice,
	} = useKGIndex();
	const [savingCfg, setSavingCfg] = useState(false);
	const [clearingStore, setClearingStore] = useState(false);
	const [cfgDraft, setCfgDraft] = useState<KGConfig | null>(() => status?.config ?? null);
	const draftDirtyRef = useRef(false);
	const wasActiveRef = useRef(active);
	const lastSeenNoticeIdRef = useRef(0);
	const lastSeenDataVersionRef = useRef(dataVersion);
	const [notice, setNotice] = useState<{ tone: "ok" | "err" | "info"; text: string } | null>(null);

	const [intel, setIntel] = useState<IntelligenceResp | null>(null);
	const [intelYear, setIntelYear] = useState<string>(String(new Date().getFullYear()));
	const [intelScope, setIntelScope] = useState<"ego" | "all">("ego");
	const [loadingIntel, setLoadingIntel] = useState(false);
	const intelSeq = useLatestSeq();
	const intelLoadedKeyRef = useRef("");

	const handleChangeDraft = useCallback((next: KGConfig) => {
		draftDirtyRef.current = true;
		setCfgDraft(next);
	}, []);

	// Sync non-dirty config draft when store refreshes status.
	useEffect(() => {
		if (!status?.config) return;
		setCfgDraft((prev) => (draftDirtyRef.current && prev ? prev : status.config));
	}, [status?.config]);

	// Surface store lifecycle notices (sync done / paused / error / local AI download) into banner.
	useEffect(() => {
		if (!lastNotice) {
			setNotice((prev) => (prev?.tone === "info" && derived.isSyncing ? null : prev));
			return;
		}
		if (lastNotice.id === lastSeenNoticeIdRef.current) return;
		lastSeenNoticeIdRef.current = lastNotice.id;
		setNotice({ tone: lastNotice.tone, text: lastNotice.text });
	}, [lastNotice, derived.isSyncing]);

	// Invalidate cached intelligence report whenever underlying index data version advances.
	useEffect(() => {
		if (dataVersion === lastSeenDataVersionRef.current) return;
		lastSeenDataVersionRef.current = dataVersion;
		intelLoadedKeyRef.current = "";
	}, [dataVersion]);

	useEffect(() => {
		void kgIndexStore.refresh(false);
	}, []);

	useEffect(() => {
		if (active && !wasActiveRef.current) {
			void kgIndexStore.refresh(false);
		}
		wasActiveRef.current = active;
	}, [active]);

	useLayoutEffect(() => {
		if (!active) return;
		const el = mainScrollRef.current;
		if (el) {
			el.scrollTop = scrollByTabRef.current[subTab] ?? 0;
		}
	}, [active, subTab]);

	const loadIntelligence = useCallback(async (yr: string, sc: "ego" | "all", force = false) => {
		const ticket = intelSeq.next();
		setLoadingIntel(true);
		try {
			let res = await KnowledgeService.intelligence(yr, sc, force);
			// If the initial default year has 0 episodes but archive has other years, auto-fallback smoothly.
			if (ticket.isCurrent() && !res.ready && yr !== "" && res.availableYears && res.availableYears.length > 0 && !res.availableYears.includes(yr)) {
				const fallbackYr = res.availableYears[0];
				setIntelYear(fallbackYr);
				res = await KnowledgeService.intelligence(fallbackYr, sc, force);
				intelLoadedKeyRef.current = `${fallbackYr}|${sc}`;
			} else {
				intelLoadedKeyRef.current = `${yr}|${sc}`;
			}
			if (!ticket.isCurrent()) return;
			setIntel(res);
		} catch (e) {
			if (ticket.isCurrent()) {
				setNotice({ tone: "err", text: `加载知识洞察失败: ${String(e)}` });
			}
		} finally {
			if (ticket.isCurrent()) {
				setLoadingIntel(false);
			}
		}
	}, [intelSeq]);

	useEffect(() => {
		if (subTab !== "insights" || status?.state !== "ready") return;
		const key = `${intelYear}|${intelScope}|${dataVersion}`;
		if (intelLoadedKeyRef.current !== key) {
			void loadIntelligence(intelYear, intelScope, false);
		}
	}, [subTab, status?.state, intelYear, intelScope, dataVersion, loadIntelligence]);

	const handleSaveConfig = async (override?: KGConfig) => {
		const target = override ?? cfgDraft;
		if (!target) return;
		setSavingCfg(true);
		setNotice(null);
		try {
			const next = await kgIndexStore.saveConfig(target);
			draftDirtyRef.current = false;
			setCfgDraft(next.config);
			if (next.indexMismatch) {
				setNotice({
					tone: "err",
					text: "配置已保存，现有索引与新模型不兼容，请清空或重建后使用",
				});
			} else {
				setNotice({
					tone: "ok",
					text: next.config.enabled
						? next.state === "empty" || (next.counts?.episodes ?? 0) === 0
							? next.endpointHealthy
								? "配置已保存，点击「开始构建」即可建立索引"
								: "配置已保存，请先确认模型就绪后再开始构建"
							: next.endpointHealthy
								? `配置已保存 · 连接正常 (${next.endpointLatencyMs ?? 0}ms)`
								: "配置已保存（模型暂不可用，将使用关键词检索）"
						: "已关闭智能搜索与洞察",
				});
			}
		} catch (e) {
			setNotice({ tone: "err", text: `保存配置失败: ${String(e)}` });
		} finally {
			setSavingCfg(false);
		}
	};

	const handleRotateMCPToken = async () => {
		setSavingCfg(true);
		setNotice(null);
		try {
			const next = await kgIndexStore.rotateMCPToken();
			draftDirtyRef.current = false;
			setCfgDraft(next.config);
			setNotice({ tone: "ok", text: "已重置访问令牌，请同步更新外部 AI 工具配置" });
		} catch (e) {
			setNotice({ tone: "err", text: `重置 MCP Token 失败: ${String(e)}` });
		} finally {
			setSavingCfg(false);
		}
	};

	const handleStartSync = async (fullRebuild = false) => {
		if (derived.isSyncing && !fullRebuild) return;
		const initialBuild = !derived.hasIndexData;
		setNotice({
			tone: "info",
			text: fullRebuild ? "正在重建索引…" : initialBuild ? "正在构建索引…" : "正在同步数据…",
		});
		try {
			if (fullRebuild) {
				setIntel(null);
				intelLoadedKeyRef.current = "";
			}
			await kgIndexStore.startSync(fullRebuild, cfgDraft);
			draftDirtyRef.current = false;
		} catch (e) {
			setNotice({
				tone: "err",
				text: `${fullRebuild ? "全量重建" : initialBuild ? "启动构建" : "启动同步"}失败: ${String(e)}`,
			});
		}
	};

	const handleClearStore = async () => {
		setClearingStore(true);
		setNotice({ tone: "info", text: "正在清空索引数据…" });
		try {
			const next = await kgIndexStore.clearStore();
			draftDirtyRef.current = false;
			setCfgDraft(next.config);
			setIntel(null);
			intelLoadedKeyRef.current = "";
			setNotice({
				tone: "ok",
				text: "已清空索引数据，聊天原文与已下载模型均已保留",
			});
		} catch (e) {
			setNotice({ tone: "err", text: `清空失败: ${String(e)}` });
		} finally {
			setClearingStore(false);
		}
	};

	const handleCancelSync = async () => {
		await kgIndexStore.cancelSync();
	};

	const {
		isHydrating,
		isSyncing,
		isReady,
		hasIndexData,
		pendingEpisodes,
		embeddedEpisodes,
		isPaused,
		initialBuildDone,
		mediaCount,
	} = derived;

	return (
		<div className="flex-1 flex flex-col h-full bg-[#f7f8fa] min-w-0 select-text">
			{/* Header Bar: 3-Zone Balanced Layout (Left Status+Sync | Center Tabs | Right Hero Portal) */}
			<header className="h-[56px] px-5 border-b border-[#e5e7eb] bg-white grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] items-center gap-3 shrink-0 drag-region select-none">
				<div className="flex items-center gap-3 min-w-0">
					<div className="w-8 h-8 rounded-lg bg-gradient-to-br from-[#2683f5] to-[#1a5fd6] text-white flex items-center justify-center shrink-0 shadow-sm">
						<Sparkles className="w-4 h-4" />
					</div>
					<div className="min-w-0">
						<div className="flex items-center gap-1.5 min-w-0">
							<h2 className="text-[14px] font-semibold text-[#111827] shrink-0">拾光印记</h2>
							<span
								className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] font-medium shrink-0 ${
									status?.indexMismatch || status?.state === "error" || isPaused
										? "bg-[#fffbeb] text-[#b45309]"
										: isSyncing
											? "bg-[#eff6ff] text-[#2563eb]"
											: isReady && hasIndexData
												? "bg-[#ecfdf5] text-[#059669]"
												: "bg-[#f3f4f6] text-[#6b7280]"
								}`}
							>
								<span
									className={`w-1.5 h-1.5 rounded-full ${
										status?.indexMismatch || status?.state === "error" || isPaused
											? "bg-[#f59e0b]"
											: isSyncing
												? "bg-[#2683f5]"
												: isReady && hasIndexData
													? "bg-[#10b981]"
													: "bg-[#9ca3af]"
									}`}
								/>
								{isHydrating
									? "加载中"
									: status?.indexMismatch || status?.state === "error"
										? "需重建"
										: isSyncing
											? initialBuildDone
												? "同步中"
												: "构建中"
											: isPaused
												? "已暂停"
												: isReady && hasIndexData
													? "已就绪"
													: status?.state === "empty"
														? "已清空"
														: status?.config?.enabled
															? "待构建"
															: "未启用"}
							</span>

							{/* Subtle Status-Paired Data Action Pill */}
							{!isHydrating && (
								<div className="no-drag shrink-0 flex items-center">
									{isSyncing ? (
										<button
											type="button"
											onClick={() => void handleCancelSync()}
											title="暂停当前构建/同步任务"
											className="h-[22px] px-2 rounded-full bg-[#fff7ed] hover:bg-[#ffedd5] border border-[#fed7aa] text-[#c2410c] text-[11px] font-medium inline-flex items-center gap-1 transition-colors cursor-pointer tabular-nums"
										>
											<Pause className="w-2.5 h-2.5" />
											<span>暂停 {status?.sync.percent ?? 0}%</span>
										</button>
									) : status?.indexMismatch ? (
										<button
											type="button"
											disabled={clearingStore}
											onClick={() => void handleStartSync(true)}
											title="模型已变更，点击重新构建索引"
											className="h-[22px] px-2 rounded-full bg-[#d97706] hover:bg-[#b45309] disabled:opacity-50 text-white text-[11px] font-medium inline-flex items-center gap-1 transition-colors cursor-pointer"
										>
											<RefreshCw className="w-2.5 h-2.5" />
											<span>重建</span>
										</button>
									) : isPaused ? (
										<button
											type="button"
											disabled={clearingStore}
											onClick={() => void handleStartSync(false)}
											title="从上次断点继续"
											className="h-[22px] px-2 rounded-full bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[11px] font-medium inline-flex items-center gap-1 transition-colors cursor-pointer"
										>
											<Play className="w-2.5 h-2.5 fill-current" />
											<span>继续</span>
										</button>
									) : !hasIndexData ? (
										<button
											type="button"
											disabled={clearingStore}
											onClick={() => void handleStartSync(false)}
											title="开始构建图谱与搜索索引"
											className="h-[22px] px-2.5 rounded-full bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[11px] font-medium inline-flex items-center gap-1 transition-colors cursor-pointer"
										>
											<Play className="w-2.5 h-2.5 fill-current" />
											<span>开始构建</span>
										</button>
									) : (
										<button
											type="button"
											disabled={clearingStore}
											onClick={() => void handleStartSync(false)}
											title="同步最新聊天记录与文件"
											className="h-[22px] px-2 rounded-full border border-[#e5e7eb] bg-white hover:bg-[#f3f4f6] hover:border-[#d1d5db] disabled:opacity-50 text-[#4b5563] hover:text-[#111827] text-[11px] font-medium inline-flex items-center gap-1 transition-colors cursor-pointer"
										>
											<RefreshCw className="w-2.5 h-2.5" />
											<span>同步</span>
										</button>
									)}
								</div>
							)}
						</div>
						<div className="text-[11px] text-[#6b7280] truncate">
							{hasIndexData && status?.counts
								? `${status.counts.persons} 位联系人 · ${status.counts.episodes} 段对话${mediaCount > 0 ? ` · ${mediaCount} 个媒体` : ""}${status.counts.docUnits > 0 ? ` · ${status.counts.docUnits} 份文档` : ""}`
								: isHydrating || loadingStatus
									? "正在加载…"
									: "尚未建立索引"}
						</div>
					</div>
				</div>

				{/* Center Segmented View Tabs */}
				<div className="justify-self-center flex items-center bg-[#f3f4f6] p-0.5 rounded-lg text-[12px] shrink-0 no-drag">
					{(
						[
							{ id: "insights", label: "洞察", icon: Compass },
							{ id: "graph", label: "图谱", icon: Network },
							{ id: "search", label: "搜索", icon: Search },
							{ id: "mcp", label: "MCP", icon: PlugZap },
							{ id: "settings", label: "配置", icon: Settings2 },
						] as const
					).map((t) => {
						const Icon = t.icon;
						const active = subTab === t.id;
						return (
							<button
								key={t.id}
								type="button"
								onClick={() => {
									if (t.id === "graph") setGraphMounted(true);
									setSubTab(t.id);
								}}
								className={`flex items-center gap-1.5 px-2.5 py-1 rounded-md transition-colors cursor-pointer whitespace-nowrap ${
									active ? "bg-white text-[#111827] font-medium shadow-xs" : "text-[#6b7280] hover:text-[#111827]"
								}`}
							>
								<Icon className="w-3.5 h-3.5" />
								<span>{t.label}</span>
							</button>
						);
					})}
				</div>

				{/* Far-Right Controls: 随行助手 + 拾光年鉴 */}
				<div className="justify-self-end flex items-center gap-2 shrink-0 no-drag">
					<button
						type="button"
						onClick={() => {
							setCopilotOpen((v) => !v);
						}}
						title={copilotOpen ? "收起随行助手" : "结合拾光印记与洞察提问"}
						aria-label="随行助手"
						className={`h-8 w-8 rounded-lg inline-flex items-center justify-center transition-colors cursor-pointer ${
							copilotOpen
								? "bg-[#eef5ff]"
								: "text-[#646a73] hover:bg-[#f2f4f7] hover:text-[#1f2329]"
						}`}
					>
						{copilotOpen ? (
							<ColorfulSparklesIcon className="w-4 h-4 shrink-0" />
						) : (
							<Sparkles className="w-4 h-4 shrink-0" />
						)}
					</button>
					{onOpenGlimmer && (
						<button
							type="button"
							onClick={onOpenGlimmer}
							title="打开全屏拾光年鉴 (⌘Y)"
							className="group relative h-8 px-3.5 rounded-lg bg-[linear-gradient(135deg,#1c1917_0%,#2b231d_52%,#3d2e22_100%)] hover:brightness-110 active:scale-[0.985] text-[#faf6ef] text-[12px] font-medium tracking-[0.02em] inline-flex items-center gap-1.5 shadow-[inset_0_1px_0_rgba(255,255,255,0.16),0_1px_3px_rgba(28,25,23,0.16)] ring-1 ring-[#1c1917]/80 transition-all duration-150 cursor-pointer whitespace-nowrap"
						>
							<Sparkles className="w-3.5 h-3.5 text-[#f3be8a] shrink-0 transition-transform duration-200 group-hover:rotate-12" />
							<span>拾光年鉴</span>
							<ArrowUpRight className="w-3 h-3 text-[#d6c3b0] shrink-0 transition-transform duration-150 group-hover:translate-x-0.5 group-hover:-translate-y-0.5" />
						</button>
					)}
				</div>
			</header>

			{/* Paused Banner (shown when paused with partial data already queryable) */}
			{isPaused && hasIndexData && !status?.indexMismatch && (
				<div className="px-5 py-2 bg-[#fffbeb] border-b border-[#fde68a] flex flex-wrap items-center justify-between gap-3 text-[12px] text-[#92400e]">
					<div className="flex items-center gap-2 min-w-0">
						<Pause className="w-3.5 h-3.5 text-[#d97706] shrink-0" />
						<span className="truncate">
							{pendingEpisodes > 0
								? `已暂停 · 已完成 ${embeddedEpisodes} / ${embeddedEpisodes + pendingEpisodes} 段对话索引（已建内容可正常检索）`
								: "任务已暂停，已保存当前进度（已建内容可正常检索）"}
						</span>
					</div>
					<button
						type="button"
						disabled={clearingStore}
						onClick={() => void handleStartSync(false)}
						className="h-7 px-3 rounded-md bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[11.5px] font-medium inline-flex items-center gap-1 shrink-0 cursor-pointer"
					>
						<Play className="w-3 h-3 fill-current" />
						{!initialBuildDone ? "继续构建" : "继续同步"}
					</button>
				</div>
			)}

			{/* Sync Progress Bar (hidden when Search/Insights/Graph already shows the centered first-sync card) */}
			{isSyncing && status?.sync && (hasIndexData || (subTab !== "search" && subTab !== "insights" && subTab !== "graph")) && (
				<div className="px-5 py-2 bg-[#eff6ff] border-b border-[#dbeafe] flex items-center gap-3 text-[12px] text-[#1e40af]">
					<Loader2 className="w-3.5 h-3.5 animate-spin shrink-0" />
					<span className="font-medium shrink-0">{status.sync.stageLabel}</span>
					<span className="text-[#3b82f6] truncate flex-1">{status.sync.detail}</span>
					{status.sync.etaText && (
						<span className="text-[11.5px] text-[#1d4ed8] bg-white/75 border border-[#bfdbfe] px-2 py-0.5 rounded-full shrink-0 tabular-nums">
							{status.sync.etaText}
						</span>
					)}
					<div className="w-32 h-1.5 rounded-full bg-[#bfdbfe] overflow-hidden shrink-0">
						<div
							className="h-full bg-[#2563eb] transition-all duration-300"
							style={{ width: `${Math.max(4, Math.min(100, status.sync.percent))}%` }}
						/>
					</div>
					<span className="tabular-nums font-medium shrink-0">
						{status.sync.total > 0 ? `${status.sync.done}/${status.sync.total} · ` : ""}
						{status.sync.percent}%
					</span>
				</div>
			)}

			{/* Vector Index Mismatch Banner */}
			{status?.indexMismatch && !isSyncing && (
				<div className="px-5 py-2.5 bg-[#fffbeb] border-b border-[#fde68a] flex flex-wrap items-center justify-between gap-3 text-[12px] text-[#92400e]">
					<div className="flex items-center gap-2 min-w-0 flex-1">
						<AlertTriangle className="w-4 h-4 text-[#d97706] shrink-0" />
						<span className="font-medium text-[#78350f]">
							模型已变更，现有索引需清空或重建后才能继续使用
						</span>
					</div>
					<div className="flex items-center gap-2 shrink-0">
						<button
							type="button"
							disabled={clearingStore}
							onClick={() => void handleClearStore()}
							className="h-7 px-2.5 rounded-md border border-[#f59e0b] bg-white hover:bg-[#fef3c7] disabled:opacity-50 text-[#92400e] text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
						>
							{clearingStore ? <Loader2 className="w-3 h-3 animate-spin" /> : <Trash2 className="w-3 h-3" />}
							清空数据
						</button>
						<button
							type="button"
							disabled={clearingStore}
							onClick={() => void handleStartSync(true)}
							className="h-7 px-3 rounded-md bg-[#d97706] hover:bg-[#b45309] disabled:opacity-50 text-white text-[11.5px] font-medium inline-flex items-center gap-1 cursor-pointer"
						>
							<RefreshCw className="w-3 h-3" />
							重建索引
						</button>
					</div>
				</div>
			)}

			{/* Notice Banner */}
			{notice && (
				<div
					className={`px-5 py-2 text-[12px] flex items-center justify-between border-b ${
						notice.tone === "err"
							? "bg-[#fef2f2] text-[#b91c1c] border-[#fecaca]"
							: notice.tone === "ok"
								? "bg-[#ecfdf5] text-[#047857] border-[#a7f3d0]"
								: "bg-[#eff6ff] text-[#1d4ed8] border-[#bfdbfe]"
					}`}
				>
					<span>{notice.text}</span>
					<button type="button" onClick={() => setNotice(null)} className="opacity-70 hover:opacity-100 cursor-pointer">
						<X className="w-3.5 h-3.5" />
					</button>
				</div>
			)}

			{/* Main Content + Optional Right Copilot Drawer */}
			<div className="flex-1 min-h-0 flex overflow-hidden">
				<div
					ref={mainScrollRef}
					onScroll={(e) => {
						if (!active) return;
						scrollByTabRef.current[subTab] = e.currentTarget.scrollTop;
					}}
					className={`flex-1 min-w-0 min-h-0 ${subTab === "graph" ? "overflow-hidden" : "overflow-y-auto"}`}
				>
					{graphMounted && (
						<div className={subTab === "graph" ? "h-full w-full" : "hidden"}>
							<Suspense
								fallback={
									<div className="h-full w-full flex items-center justify-center gap-2 text-[12.5px] text-[#6b7280]">
										<Loader2 className="w-4 h-4 animate-spin text-[#2683f5]" />
										<span>正在加载图谱引擎…</span>
									</div>
								}
							>
								<GraphExplorerPanel
									active={active && subTab === "graph"}
									status={status}
									refreshTick={dataVersion}
									onOpenSettings={() => setSubTab("settings")}
									onStartSync={() => void handleStartSync(false)}
									onCancelSync={() => void handleCancelSync()}
									onJumpToMessage={onJumpToMessage}
									onPreviewFile={onPreviewFile}
									onSelectUser={onSelectUser}
									onAskAssistant={handleAskAssistant}
									onNotice={setNotice}
								/>
							</Suspense>
						</div>
					)}

					<div className={subTab === "search" ? "" : "hidden"}>
						<SearchPanel
							status={status}
							fallbackYears={fallbackYears}
							onJumpToMessage={onJumpToMessage}
							onPreviewFile={onPreviewFile}
							onOpenLightbox={onOpenLightbox}
							onOpenSettings={() => setSubTab("settings")}
							onStartSync={() => void handleStartSync(false)}
							onCancelSync={() => void handleCancelSync()}
							onNotice={setNotice}
						/>
					</div>

					{subTab === "insights" && (
						<GraphInsightsPanel
							active={active}
							status={status}
							intel={intel}
							year={intelYear}
							scope={intelScope}
							loading={loadingIntel}
							onChangeYear={setIntelYear}
							onChangeScope={setIntelScope}
							onRefresh={(force) => void loadIntelligence(intelYear, intelScope, force)}
							onOpenSettings={() => setSubTab("settings")}
							onStartSync={() => void handleStartSync(false)}
							onCancelSync={() => void handleCancelSync()}
							onJumpToMessage={onJumpToMessage}
							onPreviewFile={onPreviewFile}
							onOpenLightbox={onOpenLightbox}
							onSelectUser={onSelectUser}
							onAskAssistant={handleAskAssistant}
							onNotice={setNotice}
						/>
					)}

					{subTab === "mcp" && (
						<MCPPanel
							status={status}
							cfgDraft={cfgDraft}
							savingCfg={savingCfg}
							onChangeDraft={handleChangeDraft}
							onSaveConfig={(ov) => void handleSaveConfig(ov)}
							onRotateMCPToken={() => void handleRotateMCPToken()}
							onOpenSettings={() => setSubTab("settings")}
							onNotice={setNotice}
						/>
					)}

					{subTab === "settings" && (
						<SettingsPanel
							status={status}
							cfgDraft={cfgDraft}
							savingCfg={savingCfg}
							clearingStore={clearingStore}
							onChangeDraft={handleChangeDraft}
							onSaveConfig={(ov) => void handleSaveConfig(ov)}
							onClearStore={() => void handleClearStore()}
							onSyncData={() => void handleStartSync(false)}
							onFullRebuild={() => void handleStartSync(true)}
							onRefreshStatus={() => void kgIndexStore.refresh(false)}
							onNotice={setNotice}
						/>
					)}
				</div>

				{copilotOpen && (
					<Suspense fallback={<div className="w-[372px] max-w-[44vw] shrink-0 border-l border-[#eaecef] bg-white" />}>
						<CopilotDrawer
							slot="knowledgeCopilot"
							open={copilotOpen}
							defaultBinding={copilotBinding}
							onClose={() => setCopilotOpen(false)}
							onPromoteToFull={onPromoteAssistantThread}
							onOpenKnowledge={() => setSubTab("settings")}
							onCitationClick={(cite) => {
								if (cite.convLid && cite.msgLid) {
									onJumpToMessage(cite.convLid, cite.msgLid);
								}
							}}
						/>
					</Suspense>
				)}
			</div>
		</div>
	);
}
