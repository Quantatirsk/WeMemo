import { useEffect, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  ArrowDownLeft,
  ArrowUpRight,
  Building2,
  Clock,
  FileText,
  Image as ImageIcon,
  Layers,
  Loader2,
  MessageSquare,
  Sparkles,
  User,
  X,
} from "lucide-react";

import { KnowledgeService, type ContextBinding, type PersonCollabResp, type PersonLife } from "../../mygo";
import type { LightboxTarget, PreviewTarget } from "../../lib/previewTypes";
import { DialogueSnippet } from "../DialogueSnippet";

export type FallbackPersonSummary = Partial<PersonLife> & {
  uid: string;
  name: string;
};

export interface PersonCollabDrawerProps {
  uid: string | null;
  year?: string;
  parentActive?: boolean;
  kgAvailable?: boolean;
  fallbackPerson?: FallbackPersonSummary | null;
  onClose: () => void;
  onJumpToMessage: (convLid: string, msgLid: string) => void;
  onOpenUserProfile?: (uid: string) => void;
  onPreviewFile?: (target: PreviewTarget) => void;
  onOpenLightbox?: (target: LightboxTarget) => void;
  onAskAssistant?: (binding: ContextBinding, prompt?: string) => void;
}

function formatSecShort(sec?: number): string {
	if (!sec || sec <= 0) return "—";
	if (sec < 60) return `${sec}秒`;
	if (sec < 3600) return `${Math.round(sec / 60)}分钟`;
	return `${(sec / 3600).toFixed(1)}小时`;
}

export function PersonCollabDrawer({
	uid,
	year = "",
	parentActive = true,
	kgAvailable = true,
	fallbackPerson = null,
	onClose,
	onJumpToMessage,
	onOpenUserProfile,
	onPreviewFile,
	onOpenLightbox,
	onAskAssistant,
}: PersonCollabDrawerProps) {
	const [data, setData] = useState<PersonCollabResp | null>(null);
	const [loading, setLoading] = useState(false);
	const [error, setError] = useState("");
	const isOpen = Boolean(uid && uid.trim());

	useEffect(() => {
		if (!isOpen || !uid) {
			setData(null);
			setError("");
			return;
		}
		if (!kgAvailable) {
			setData(null);
			setError("");
			setLoading(false);
			return;
		}
		let active = true;
		setLoading(true);
		setError("");
		void KnowledgeService.personCollab(uid, year)
			.then((res) => {
				if (active) setData(res);
			})
			.catch((e) => {
				if (active) setError(String(e));
			})
			.finally(() => {
				if (active) setLoading(false);
			});
		return () => {
			active = false;
		};
	}, [uid, year, isOpen, kgAvailable]);

	useEffect(() => {
		if (!isOpen || !parentActive) return;
		const onKey = (e: KeyboardEvent) => {
			if (e.key === "Escape") {
				e.stopImmediatePropagation();
				onClose();
			}
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, [isOpen, parentActive, onClose]);

	const maxMonth = Math.max(1, ...(data?.monthly ?? []).map((m) => m.count));

	return (
		<AnimatePresence>
			{isOpen && (
				<motion.div
					key="person-collab-backdrop"
					initial={{ opacity: 0 }}
					animate={{ opacity: 1 }}
					exit={{ opacity: 0 }}
					transition={{ duration: 0.16 }}
					className="fixed inset-0 z-50 flex justify-end bg-black/28 backdrop-blur-[2px]"
					onClick={onClose}
				>
					<motion.div
						key={`person-collab-panel-${uid}`}
						initial={{ x: 420, opacity: 0.6 }}
						animate={{ x: 0, opacity: 1 }}
						exit={{ x: 420, opacity: 0.6 }}
						transition={{ type: "spring", stiffness: 320, damping: 32 }}
						onClick={(e) => e.stopPropagation()}
						className="w-[560px] max-w-[94vw] h-full bg-white border-l border-[#e5e7eb] shadow-[-16px_0_48px_rgba(15,23,42,0.16)] flex flex-col overflow-hidden"
					>
						{/* Header */}
						<div className="px-5 py-4 border-b border-[#edf0f5] bg-gradient-to-r from-[#f6f9fe] to-white flex items-start justify-between gap-3 shrink-0">
							<div className="min-w-0">
								<div className="flex items-center gap-2 flex-wrap">
									<h3 className="text-[16px] font-semibold text-[#111827] truncate">
										{data?.name || fallbackPerson?.name || "同事协作画像"}
									</h3>
									{(data?.directionLabel || fallbackPerson?.direction) && (
										<span className="px-2 py-0.5 rounded-full text-[11px] font-medium bg-[#eff6ff] text-[#2563eb]">
											{data?.directionLabel || fallbackPerson?.direction}
										</span>
									)}
									{year && (
										<span className="px-2 py-0.5 rounded-full text-[10.5px] font-mono bg-[#f3f4f6] text-[#4b5563]">
											{year} 年
										</span>
									)}
								</div>
								<div className="mt-1 flex items-center gap-2 text-[11.5px] text-[#6b7280] flex-wrap">
									{(data?.l2Dept || data?.dept || fallbackPerson?.l2Dept || fallbackPerson?.dept) && (
										<span className="inline-flex items-center gap-1">
											<Building2 className="w-3 h-3" />
											{(() => {
												const l2 = data?.l2Dept || fallbackPerson?.l2Dept || "";
												const leaf = data?.dept || fallbackPerson?.dept || "";
												return l2 && leaf && l2 !== leaf ? `${l2} · ${leaf}` : leaf || l2;
											})()}
										</span>
									)}
									{data?.job && <span>· {data.job}</span>}
									{data && <span className="font-mono text-[10.5px] text-[#9ca3af]">{data.elapsedMs}ms</span>}
								</div>
							</div>

							<div className="flex items-center gap-1.5 shrink-0">
								{onAskAssistant && uid && (
									<button
										type="button"
										onClick={() => {
											const personName = data?.name || fallbackPerson?.name || "该同事";
											onClose();
											onAskAssistant(
												{
													kind: "person",
													id: uid,
													label: personName,
													meta: data?.l2Dept || data?.dept || fallbackPerson?.dept || "",
												},
												`帮我梳理我和${personName}${year ? `在 ${year} 年` : ""}共同推进了哪些重点事项，以及互传过哪些关键文档？`,
											);
										}}
										className="h-7 px-2.5 rounded-lg border border-[#bfdbfe] bg-[#eff6ff] hover:bg-[#2683f5] text-[11.5px] font-medium text-[#2563eb] hover:text-white inline-flex items-center gap-1 transition cursor-pointer"
									>
										<Sparkles className="w-3 h-3" />
										问助手
									</button>
								)}
								{onOpenUserProfile && uid && (
									<button
										type="button"
										onClick={() => {
											onClose();
											onOpenUserProfile(uid);
										}}
										className="h-7 px-2.5 rounded-lg border border-[#e5e7eb] hover:border-[#2683f5] text-[11.5px] text-[#374151] hover:text-[#2683f5] inline-flex items-center gap-1 transition cursor-pointer"
									>
										<User className="w-3 h-3" />
										名片
									</button>
								)}
								<button
									type="button"
									onClick={onClose}
									aria-label="关闭"
									className="w-7 h-7 rounded-lg flex items-center justify-center text-[#6b7280] hover:text-[#111827] hover:bg-[#f3f4f6] cursor-pointer"
								>
									<X className="w-4 h-4" />
								</button>
							</div>
						</div>

						{/* Body */}
						<div className="flex-1 overflow-y-auto thin-scroll px-5 py-4 space-y-4">
							{loading ? (
								<div className="py-20 flex flex-col items-center justify-center gap-2 text-[12.5px] text-[#6b7280]">
									<Loader2 className="w-5 h-5 animate-spin text-[#2683f5]" />
									<span>正在实时聚合共同语义工作流与互传资料…</span>
								</div>
							) : (!kgAvailable || error) && fallbackPerson ? (
								<div className="space-y-4">
									<div className="rounded-xl border border-[#e5e7eb] bg-[#f8fafc] px-3.5 py-2.5 text-[11.5px] text-[#475569]">
										当前处于本地基础统计模式（未启用知识图谱），以下展示该同事的本地往来摘要。开启并同步知识图谱后可解锁共同语义工作流、回复速度与互传资料。
									</div>
									<div className="grid grid-cols-2 gap-2.5">
										<div className="rounded-xl border border-[#edf0f5] bg-[#fafbfd] p-3">
											<div className="text-[11px] text-[#6b7280] flex items-center gap-1">
												<MessageSquare className="w-3 h-3 text-[#2683f5]" />
												往来互动总量
											</div>
											<div className="mt-1 text-[20px] font-semibold text-[#111827] tabular-nums">
												{fallbackPerson.scopeTotal ?? fallbackPerson.total ?? "—"}
											</div>
											{(fallbackPerson.dmSent !== undefined || fallbackPerson.groupInt !== undefined) && (
												<div className="text-[10.5px] text-[#6b7280] mt-0.5 tabular-nums">
													私聊发 {fallbackPerson.dmSent ?? 0} · 收 {fallbackPerson.dmRecv ?? 0} · 同群 {fallbackPerson.groupInt ?? 0}
												</div>
											)}
										</div>
										<div className="rounded-xl border border-[#edf0f5] bg-[#fafbfd] p-3">
											<div className="text-[11px] text-[#6b7280] flex items-center gap-1">
												<Clock className="w-3 h-3 text-[#d97706]" />
												相识跨度
											</div>
											<div className="mt-1 text-[20px] font-semibold text-[#111827] tabular-nums">
												{fallbackPerson.spanDays ? `${fallbackPerson.spanDays} 天` : "—"}
											</div>
											{fallbackPerson.first && (
												<div className="text-[10.5px] text-[#6b7280] mt-0.5 tabular-nums">
													{fallbackPerson.first} ~ {fallbackPerson.last || fallbackPerson.first} · 活跃 {fallbackPerson.activeMonths ?? 0} 月
												</div>
											)}
										</div>
									</div>
									{fallbackPerson.firstSnippet && (
										<div className="rounded-xl border border-[#edf0f5] bg-[#fafbfd] p-3.5">
											<div className="text-[11px] text-[#6b7280] mb-1">
												初遇印象{fallbackPerson.firstDate ? ` · ${fallbackPerson.firstDate}` : ""}
											</div>
											<p className="text-[12.5px] text-[#1f2937] leading-relaxed">
												「{fallbackPerson.firstSnippet}」
											</p>
										</div>
									)}
									{fallbackPerson.chatId && (
										<button
											type="button"
											onClick={() => {
												onJumpToMessage(fallbackPerson.chatId!, "");
											}}
											className="w-full h-9 rounded-lg bg-[#2683f5] hover:bg-[#1d72de] text-white text-[12.5px] font-medium inline-flex items-center justify-center gap-1.5 transition cursor-pointer"
										>
											<MessageSquare className="w-3.5 h-3.5" />
											跳转到与 {fallbackPerson.name} 的私聊
										</button>
									)}
								</div>
							) : error ? (
								<div className="py-12 text-center text-[12.5px] text-[#b91c1c]">{error}</div>
							) : !data || !data.ready ? (
								<div className="py-12 text-center text-[12.5px] text-[#6b7280]">
									该时间范围内暂无足够协作记录。
								</div>
							) : (
								<>
									{/* 4-card telemetry */}
									<div className="grid grid-cols-2 gap-2.5">
										<div className="rounded-xl border border-[#edf0f5] bg-[#fafbfd] p-3">
											<div className="text-[11px] text-[#6b7280] flex items-center gap-1">
												<MessageSquare className="w-3 h-3 text-[#2683f5]" />
												共事对话段
											</div>
											<div className="mt-1 text-[20px] font-semibold text-[#111827] tabular-nums">
												{data.sharedEpisodes}
											</div>
											<div className="text-[10.5px] text-[#6b7280] mt-0.5 tabular-nums">
												双向私聊 {data.dmBiEpisodes} · 小群 {data.smallGroupEps} · 单向 {data.dmInOnly + data.dmOutOnly}
											</div>
										</div>

										<div className="rounded-xl border border-[#edf0f5] bg-[#fafbfd] p-3">
											<div className="text-[11px] text-[#6b7280] flex items-center gap-1">
												<Sparkles className="w-3 h-3 text-[#d97706]" />
												显式互动方向
											</div>
											<div className="mt-1 text-[13px] font-semibold text-[#111827] tabular-nums">
												<span className="text-[#059669]">收 {data.inboundAt}@ / {data.inboundReply}回</span>
												<span className="text-[#d1d5db] mx-1.5">|</span>
												<span className="text-[#2563eb]">发 {data.outboundAt}@ / {data.outboundReply}回</span>
											</div>
											<div className="text-[10.5px] text-[#6b7280] mt-1 tabular-nums">
												互传资料：收到 {data.inboundAssets} · 发出 {data.outboundAssets}
											</div>
										</div>

										<div className="col-span-2 rounded-xl border border-[#edf0f5] bg-[#fafbfd] px-3.5 py-2.5 flex items-center justify-between text-[11.5px]">
											<span className="inline-flex items-center gap-1.5 text-[#4b5563]">
												<Clock className="w-3.5 h-3.5 text-[#2683f5]" />
												私聊响应默契度（中位回复速度）
											</span>
											{(data.replyTurns ?? 0) > 0 ? (
												<span className="font-mono text-[11.5px] text-[#111827] tabular-nums">
													我回复 {formatSecShort(data.selfReplyMedSec)} · 对方回复 {formatSecShort(data.peerReplyMedSec)}
													<span className="text-[#9ca3af] ml-1.5">({data.replyTurns} 轮)</span>
												</span>
											) : (
												<span className="text-[#9ca3af]">暂无足够私聊轮次</span>
											)}
										</div>
									</div>

									{/* Monthly Curve */}
									{data.monthly && data.monthly.length > 0 && (
										<div className="rounded-xl border border-[#e5e7eb] p-3.5">
											<div className="flex items-center justify-between text-[11.5px] font-medium text-[#374151] mb-2.5">
												<span>月度协作热度走势</span>
												<span className="text-[10.5px] font-mono text-[#6b7280]">
													{data.monthly[0].ym} ~ {data.monthly[data.monthly.length - 1].ym}
												</span>
											</div>
											<div className="flex items-end gap-1.5 h-[72px] pt-2">
												{data.monthly.map((m) => {
													const pct = Math.max(8, Math.round((m.count / maxMonth) * 100));
													return (
														<div key={m.ym} className="flex-1 flex flex-col items-center gap-1 min-w-0 group">
															<span className="text-[9.5px] font-mono text-[#6b7280] opacity-80 group-hover:text-[#2683f5] tabular-nums">
																{m.count}
															</span>
															<div className="w-full bg-[#eff6ff] rounded-t-sm h-[44px] flex items-end overflow-hidden">
																<div
																	className="w-full bg-[#2683f5] group-hover:bg-[#1d4ed8] rounded-t-sm transition-all"
																	style={{ height: `${pct}%` }}
																/>
															</div>
															<span className="text-[9.5px] font-mono text-[#9ca3af] truncate">
																{m.ym.slice(5)}
															</span>
														</div>
													);
												})}
											</div>
										</div>
									)}

									{/* Semantic Shared Workstreams */}
									{data.workstreams && data.workstreams.length > 0 && (
										<div className="space-y-2">
											<div className="flex items-center justify-between text-[12px] font-semibold text-[#111827]">
												<span className="inline-flex items-center gap-1.5">
													<Layers className="w-3.5 h-3.5 text-[#2683f5]" />
													共同推进的重点事项
												</span>
												<span className="text-[11px] font-normal text-[#6b7280]">
													{data.workstreams.length} 条主线
												</span>
											</div>
											<div className="space-y-2">
												{data.workstreams.map((ws) => (
													<div
														key={ws.id}
														className="rounded-xl border border-[#e5e7eb] hover:border-[#bfdbfe] bg-[#fafbfd] p-3 transition"
													>
														<div className="flex items-center justify-between gap-2">
															<span className="text-[12.5px] font-semibold text-[#111827] truncate">
																{ws.label}
															</span>
															<span className="text-[10.5px] font-mono text-[#2563eb] shrink-0 tabular-nums">
																{ws.count} 段对话 · 相关度 {(ws.cohesion * 100).toFixed(0)}%
															</span>
														</div>
														<div className="mt-1 flex items-center gap-2 text-[10.5px] text-[#6b7280]">
															{ws.timeSpan && <span className="font-mono">{ws.timeSpan}</span>}
															{ws.topConvTitle && <span className="truncate">· {ws.topConvTitle}</span>}
														</div>
														{ws.sampleSnippet && (
															<DialogueSnippet
																text={ws.sampleSnippet}
																maxTurns={3}
																className="mt-1.5 text-[11.5px] leading-relaxed"
															/>
														)}
														{ws.sampleConvLid && ws.sampleMsgLid && (
															<button
																type="button"
																onClick={() => {
																	onJumpToMessage(ws.sampleConvLid!, ws.sampleMsgLid!);
																}}
																className="mt-1.5 text-[11px] text-[#2683f5] hover:underline inline-flex items-center gap-0.5 cursor-pointer"
															>
																定位代表原话
																<ArrowUpRight className="w-3 h-3" />
															</button>
														)}
													</div>
												))}
											</div>
										</div>
									)}

									{/* Exchanged Files */}
									{data.exchangedFiles && data.exchangedFiles.length > 0 && (
										<div className="space-y-2">
											<div className="flex items-center justify-between text-[12px] font-semibold text-[#111827]">
												<span className="inline-flex items-center gap-1.5">
													<FileText className="w-3.5 h-3.5 text-[#d97706]" />
													近期互传文档
												</span>
												<span className="text-[11px] font-normal text-[#6b7280]">
													{data.exchangedFiles.length} 份
												</span>
											</div>
											<div className="space-y-1.5">
												{data.exchangedFiles.map((f) => (
													<div
														key={f.assetId}
														className="rounded-lg border border-[#edf0f5] bg-white px-3 py-2 flex items-center gap-2.5 text-[11.5px]"
													>
														<span
															className={`px-1.5 py-0.5 rounded text-[10px] font-medium shrink-0 inline-flex items-center gap-0.5 ${
																f.direction === "out"
																	? "bg-[#eff6ff] text-[#2563eb]"
																	: "bg-[#ecfdf5] text-[#059669]"
															}`}
														>
															{f.direction === "out" ? (
																<ArrowUpRight className="w-2.5 h-2.5" />
															) : (
																<ArrowDownLeft className="w-2.5 h-2.5" />
															)}
															{f.direction === "out" ? "我发" : "对方"}
														</span>
														<div className="min-w-0 flex-1">
															<div className="font-medium text-[#1f2937] truncate">{f.fileName}</div>
															<div className="text-[10.5px] text-[#9ca3af] font-mono">{f.timeText}</div>
														</div>
														<div className="flex items-center gap-2 shrink-0">
															{f.localPath && onPreviewFile && (
																<button
																	type="button"
																	onClick={() =>
																		onPreviewFile({
																			fileName: f.fileName,
																			ext: f.fileExt || "",
																			localPath: f.localPath!,
																			mediaUrl: f.mediaUrl || "",
																		})
																	}
																	className="text-[11px] text-[#059669] hover:underline cursor-pointer"
																>
																	打开
																</button>
															)}
															<button
																type="button"
																onClick={() => {
																	onJumpToMessage(f.convLid, f.msgLid);
																}}
																className="text-[11px] text-[#2683f5] hover:underline cursor-pointer"
															>
																定位
															</button>
														</div>
													</div>
												))}
											</div>
										</div>
									)}

									{/* Exchanged Images */}
									{data.exchangedImages && data.exchangedImages.length > 0 && (
										<div className="space-y-2">
											<div className="flex items-center gap-1.5 text-[12px] font-semibold text-[#111827]">
												<ImageIcon className="w-3.5 h-3.5 text-[#0284c7]" />
												近期互传图片
											</div>
											<div className="grid grid-cols-4 gap-2">
												{data.exchangedImages.map((im) =>
													im.mediaUrl ? (
														<button
															key={im.assetId}
															type="button"
															onClick={() =>
																onOpenLightbox?.({
																	src: im.mediaUrl!,
																	localPath: im.localPath || "",
																	title: im.fileName || "聊天图片",
																})
															}
															className="aspect-square rounded-lg overflow-hidden border border-[#e5e7eb] hover:border-[#2683f5] bg-[#f3f4f6] cursor-pointer relative group"
														>
															<img src={im.mediaUrl} alt="" className="w-full h-full object-cover" />
															<span className="absolute bottom-1 left-1 px-1 py-0.2 rounded bg-black/55 text-white text-[9px]">
																{im.direction === "out" ? "我发" : "对方"}
															</span>
														</button>
													) : null,
												)}
											</div>
										</div>
									)}
								</>
							)}
						</div>
					</motion.div>
				</motion.div>
			)}
		</AnimatePresence>
	);
}
