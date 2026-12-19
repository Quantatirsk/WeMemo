import { useCallback, useEffect, useRef, useState } from "react";
import {
	AlertTriangle,
	Loader2,
	Network,
	PlugZap,
	RefreshCw,
	Search,
	Settings2,
	Sparkles,
	Square,
	Trash2,
	X,
} from "lucide-react";

import {
	events,
	NativeService,
	type IntelligenceResp,
	type KGConfig,
	type LocalAIInstallProgress,
	type Status as KGStatus,
	type SyncProgress,
} from "../mygo";
import type { LightboxTarget, PreviewTarget } from "../lib/previewTypes";
import { GraphInsightsPanel } from "./knowledge/GraphInsightsPanel";
import { MCPPanel } from "./knowledge/MCPPanel";
import { SearchPanel } from "./knowledge/SearchPanel";
import { SettingsPanel } from "./knowledge/SettingsPanel";

type SubTab = "search" | "insights" | "mcp" | "settings";

export function KnowledgeView({
	onJumpToMessage,
	onPreviewFile,
	onOpenLightbox,
	onSelectUser,
}: {
	onJumpToMessage: (convLid: string, msgLid: string) => void;
	onPreviewFile?: (target: PreviewTarget) => void;
	onOpenLightbox?: (target: LightboxTarget) => void;
	onSelectUser?: (uid: string) => void;
}) {
	const [subTab, setSubTab] = useState<SubTab>("search");
	const [status, setStatus] = useState<KGStatus | null>(null);
	const [loadingStatus, setLoadingStatus] = useState(true);
	const [savingCfg, setSavingCfg] = useState(false);
	const [clearingStore, setClearingStore] = useState(false);
	const [cfgDraft, setCfgDraft] = useState<KGConfig | null>(null);
	const [notice, setNotice] = useState<{ tone: "ok" | "err" | "info"; text: string } | null>(null);

	const [intel, setIntel] = useState<IntelligenceResp | null>(null);
	const [intelYear, setIntelYear] = useState<string>(String(new Date().getFullYear()));
	const [intelScope, setIntelScope] = useState<"ego" | "all">("ego");
	const [loadingIntel, setLoadingIntel] = useState(false);
	const intelSeqRef = useRef(0);
	const intelLoadedKeyRef = useRef("");
	const statusSeqRef = useRef(0);

	const loadStatus = useCallback(async (probeEndpoint = true) => {
		const seq = ++statusSeqRef.current;
		setLoadingStatus(true);
		try {
			const st = await NativeService.getKGStatus(probeEndpoint);
			if (seq !== statusSeqRef.current) return;
			setStatus((prev) => {
				if (!probeEndpoint && prev) {
					return {
						...st,
						endpointHealthy: prev.endpointHealthy,
						endpointModel: prev.endpointModel,
						endpointLatencyMs: prev.endpointLatencyMs,
						endpointError: prev.endpointError,
					};
				}
				return st;
			});
			setCfgDraft((prev) => prev ?? st.config);
		} catch (e) {
			if (seq === statusSeqRef.current) {
				setNotice({ tone: "err", text: `读取知识图谱状态失败: ${String(e)}` });
			}
		} finally {
			if (seq === statusSeqRef.current) {
				setLoadingStatus(false);
			}
		}
	}, []);

	useEffect(() => {
		void loadStatus(true);
		const unsub = events.kgProgress.on((prog: SyncProgress) => {
			setStatus((prev) => (prev ? { ...prev, sync: prog } : prev));
			if (prog.running) {
				setNotice((prev) => (prev?.tone === "info" ? null : prev));
				return;
			}
			if (prog.stage === "done") {
				setNotice({ tone: "ok", text: prog.detail || "图谱同步完成" });
				setIntel(null);
				intelLoadedKeyRef.current = "";
				void loadStatus(false);
			} else if (prog.stage === "error") {
				setNotice({ tone: "err", text: prog.lastError || prog.detail || "图谱同步失败" });
				void loadStatus(false);
			} else if (prog.stage === "canceled") {
				setNotice({ tone: "info", text: "已取消同步" });
				void loadStatus(false);
			}
		});
		const unsubLocal = events.kgLocalInstall.on((prog: LocalAIInstallProgress) => {
			setStatus((prev) =>
				prev && prev.localAi
					? { ...prev, localAi: { ...prev.localAi, install: prog } }
					: prev,
			);
			if (prog.running) return;
			if (prog.stage === "done") {
				setNotice({ tone: "ok", text: "本地模型已就绪" });
				void loadStatus(true);
			} else if (prog.stage === "error") {
				setNotice({ tone: "err", text: prog.error || "本地模型下载失败" });
				void loadStatus(false);
			} else if (prog.stage === "canceled") {
				setNotice({ tone: "info", text: "已暂停下载，下次可继续" });
				void loadStatus(false);
			}
		});
		return () => {
			unsub();
			unsubLocal();
		};
	}, [loadStatus]);

	const loadIntelligence = useCallback(async (yr: string, sc: "ego" | "all", force = false) => {
		const seq = ++intelSeqRef.current;
		setLoadingIntel(true);
		try {
			let res = await NativeService.getKGIntelligence(yr, sc, force);
			// If the initial default year has 0 episodes but archive has other years, auto-fallback smoothly.
			if (seq === intelSeqRef.current && !res.ready && yr !== "" && res.availableYears && res.availableYears.length > 0 && !res.availableYears.includes(yr)) {
				const fallbackYr = res.availableYears[0];
				setIntelYear(fallbackYr);
				res = await NativeService.getKGIntelligence(fallbackYr, sc, force);
				intelLoadedKeyRef.current = `${fallbackYr}|${sc}`;
			} else {
				intelLoadedKeyRef.current = `${yr}|${sc}`;
			}
			if (seq !== intelSeqRef.current) return;
			setIntel(res);
		} catch (e) {
			if (seq === intelSeqRef.current) {
				setNotice({ tone: "err", text: `加载知识洞察失败: ${String(e)}` });
			}
		} finally {
			if (seq === intelSeqRef.current) {
				setLoadingIntel(false);
			}
		}
	}, []);

	useEffect(() => {
		if (subTab !== "insights" || status?.state !== "ready") return;
		const key = `${intelYear}|${intelScope}`;
		if (intelLoadedKeyRef.current !== key) {
			void loadIntelligence(intelYear, intelScope, false);
		}
	}, [subTab, status?.state, intelYear, intelScope, loadIntelligence]);

	const handleSaveConfig = async (override?: KGConfig) => {
		const target = override ?? cfgDraft;
		if (!target) return;
		const seq = ++statusSeqRef.current;
		setSavingCfg(true);
		setNotice(null);
		try {
			const next = await NativeService.saveKGConfig(target);
			if (seq !== statusSeqRef.current) return;
			setStatus(next);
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
						? next.state === "empty"
							? next.endpointHealthy
								? "配置已保存，点击「开始同步」即可建立索引"
								: "配置已保存，请先确认模型就绪后再开始同步"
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
			const next = await NativeService.rotateKGMCPToken();
			setStatus((prev) =>
				prev
					? {
							...next,
							endpointHealthy: prev.endpointHealthy,
							endpointModel: prev.endpointModel,
							endpointLatencyMs: prev.endpointLatencyMs,
							endpointError: prev.endpointError,
						}
					: next,
			);
			setCfgDraft(next.config);
			setNotice({ tone: "ok", text: "已重置访问令牌，请同步更新外部 AI 工具配置" });
		} catch (e) {
			setNotice({ tone: "err", text: `重置 MCP Token 失败: ${String(e)}` });
		} finally {
			setSavingCfg(false);
		}
	};

	const handleStartSync = async (fullRebuild = false) => {
		setNotice({ tone: "info", text: fullRebuild ? "正在重建索引…" : "正在同步数据…" });
		try {
			const shouldPersistDraft = fullRebuild || status?.state === "empty" || status?.state === "disabled";
			if (shouldPersistDraft && cfgDraft) {
				const saved = await NativeService.saveKGConfig({ ...cfgDraft, enabled: true });
				setStatus(saved);
				setCfgDraft(saved.config);
			}
			if (fullRebuild) {
				setIntel(null);
				intelLoadedKeyRef.current = "";
			}
			await NativeService.startKGSync(fullRebuild);
			if (shouldPersistDraft) {
				void loadStatus(false);
			}
		} catch (e) {
			setNotice({ tone: "err", text: `${fullRebuild ? "全量重建" : "启动同步"}失败: ${String(e)}` });
		}
	};

	const handleClearStore = async () => {
		setClearingStore(true);
		setNotice({ tone: "info", text: "正在清空索引数据…" });
		try {
			const next = await NativeService.clearKGStore();
			setStatus(next);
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
		try {
			await NativeService.cancelKGSync();
		} catch {
			// ignore
		}
	};

	const isSyncing = Boolean(status?.sync?.running);
	const isReady = status?.state === "ready";
	const hasIndexData = (status?.counts?.episodes ?? 0) > 0;
	const mediaCount =
		(status?.counts?.embeddedImages ?? 0) +
		(status?.counts?.embeddedAudios ?? 0) +
		(status?.counts?.embeddedVideos ?? 0);

	return (
		<div className="flex-1 flex flex-col h-full bg-[#f7f8fa] min-w-0 select-text">
			{/* Header Bar */}
			<header className="h-[56px] px-5 border-b border-[#e5e7eb] bg-white flex items-center justify-between gap-3 shrink-0 drag-region select-none">
				<div className="flex items-center gap-3 min-w-0">
					<div className="w-8 h-8 rounded-lg bg-gradient-to-br from-[#2683f5] to-[#1a5fd6] text-white flex items-center justify-center shrink-0 shadow-sm">
						<Sparkles className="w-4 h-4" />
					</div>
					<div className="min-w-0">
						<div className="flex items-center gap-2">
							<h2 className="text-[14px] font-semibold text-[#111827] truncate">知识图谱</h2>
							<span
								className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] font-medium ${
									status?.indexMismatch || status?.state === "error"
										? "bg-[#fffbeb] text-[#b45309]"
										: isReady && hasIndexData
											? "bg-[#ecfdf5] text-[#059669]"
											: "bg-[#f3f4f6] text-[#6b7280]"
								}`}
							>
								<span
									className={`w-1.5 h-1.5 rounded-full ${
										status?.indexMismatch || status?.state === "error"
											? "bg-[#f59e0b]"
											: isReady && hasIndexData
												? "bg-[#10b981]"
												: "bg-[#9ca3af]"
									}`}
								/>
								{status?.indexMismatch || status?.state === "error"
									? "需重建"
									: isSyncing
										? "同步中"
										: isReady && hasIndexData
											? "已就绪"
											: status?.state === "empty"
												? "已清空"
												: status?.config?.enabled
													? "待同步"
													: "未启用"}
							</span>
						</div>
						<div className="text-[11px] text-[#6b7280] truncate">
							{hasIndexData && status?.counts
								? `${status.counts.persons} 位联系人 · ${status.counts.episodes} 段对话${mediaCount > 0 ? ` · ${mediaCount} 个媒体` : ""}${status.counts.docUnits > 0 ? ` · ${status.counts.docUnits} 份文档` : ""}`
								: loadingStatus
									? "正在加载…"
									: "尚未建立索引"}
						</div>
					</div>
				</div>

				{/* Sub-Tabs & Sync Controls */}
				<div className="flex items-center gap-2 shrink-0 no-drag">
					<div className="flex items-center bg-[#f3f4f6] p-0.5 rounded-lg text-[12px]">
						{(
							[
								{ id: "search", label: "搜索", icon: Search },
								{ id: "insights", label: "洞察", icon: Network },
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
									onClick={() => setSubTab(t.id)}
									className={`flex items-center gap-1.5 px-2.5 py-1 rounded-md transition-colors cursor-pointer ${
										active ? "bg-white text-[#111827] font-medium shadow-xs" : "text-[#6b7280] hover:text-[#111827]"
									}`}
								>
									<Icon className="w-3.5 h-3.5" />
									<span>{t.label}</span>
								</button>
							);
						})}
					</div>

					{isSyncing ? (
						<button
							type="button"
							onClick={() => void handleCancelSync()}
							className="h-8 px-3 rounded-lg bg-[#fee2e2] hover:bg-[#fecaca] text-[#b91c1c] text-[12px] font-medium flex items-center gap-1.5 transition-colors cursor-pointer"
						>
							<Square className="w-3 h-3 fill-current" />
							停止 ({status?.sync.percent ?? 0}%)
						</button>
					) : status?.indexMismatch ? (
						<button
							type="button"
							disabled={clearingStore}
							onClick={() => void handleStartSync(true)}
							className="h-8 px-3 rounded-lg bg-[#d97706] hover:bg-[#b45309] disabled:opacity-50 text-white text-[12px] font-medium flex items-center gap-1.5 transition-colors shadow-xs cursor-pointer"
						>
							<RefreshCw className="w-3.5 h-3.5" />
							重建索引
						</button>
					) : (
						<button
							type="button"
							disabled={clearingStore}
							onClick={() => void handleStartSync(false)}
							className="h-8 px-3 rounded-lg bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white text-[12px] font-medium flex items-center gap-1.5 transition-colors shadow-xs cursor-pointer"
						>
							<RefreshCw className="w-3.5 h-3.5" />
							{!hasIndexData ? "开始同步" : "同步"}
						</button>
					)}
				</div>
			</header>

			{/* Sync Progress Bar */}
			{isSyncing && status?.sync && (
				<div className="px-5 py-2 bg-[#eff6ff] border-b border-[#dbeafe] flex items-center gap-3 text-[12px] text-[#1e40af]">
					<Loader2 className="w-3.5 h-3.5 animate-spin shrink-0" />
					<span className="font-medium shrink-0">{status.sync.stageLabel}</span>
					<span className="text-[#3b82f6] truncate flex-1">{status.sync.detail}</span>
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

			{/* Main Content */}
			<div className="flex-1 overflow-y-auto">
				{subTab === "search" && (
					<SearchPanel
						status={status}
						onJumpToMessage={onJumpToMessage}
						onPreviewFile={onPreviewFile}
						onOpenLightbox={onOpenLightbox}
						onOpenSettings={() => setSubTab("settings")}
						onStartSync={() => void handleStartSync(false)}
						onNotice={setNotice}
					/>
				)}

				{subTab === "insights" && (
					<GraphInsightsPanel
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
						onJumpToMessage={onJumpToMessage}
						onPreviewFile={onPreviewFile}
						onOpenLightbox={onOpenLightbox}
						onSelectUser={onSelectUser}
						onNotice={setNotice}
					/>
				)}

				{subTab === "mcp" && (
					<MCPPanel
						status={status}
						cfgDraft={cfgDraft}
						savingCfg={savingCfg}
						onChangeDraft={setCfgDraft}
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
						onChangeDraft={setCfgDraft}
						onSaveConfig={(ov) => void handleSaveConfig(ov)}
						onClearStore={() => void handleClearStore()}
						onFullRebuild={() => void handleStartSync(true)}
						onRefreshStatus={() => void loadStatus(false)}
						onNotice={setNotice}
					/>
				)}
			</div>
		</div>
	);
}
