import { useEffect, useMemo, useState } from "react";
import {
  ArrowUpRight,
  BellOff,
  ChevronRight,
  Crown,
  ExternalLink,
  FileText,
  Image as ImageIcon,
  Link2,
  Loader2,
  Megaphone,
  Pin,
  Search,
  Shield,
  Sparkles,
  Users,
  X,
} from "lucide-react";

import { ArchiveService, type ConvInspector, type MemberItem, type SharedMediaItem } from "../mygo";
import { extOf, formatBytes, hasId } from "../lib/format";
import type { LightboxTarget, PreviewTarget } from "../lib/previewTypes";
import { safeExternalUrl } from "../lib/sanitize";
import { Avatar } from "./Avatar";
import { FileTypeIcon } from "./FileTypeIcon";

export interface GroupInspectorProps {
  convLid: string;
  onClose: () => void;
  onSelectUser: (uid: string) => void;
  onJumpToMessage: (convLid: string, msgLid: string) => void;
  onPreviewFile: (target: PreviewTarget) => void;
  onOpenLightbox: (target: LightboxTarget) => void;
}

type InspectorTab = "overview" | "files" | "images" | "links";

function buildMemberTooltip(m: MemberItem): string {
  const parts: string[] = [];
  if (m.deptShort) parts.push(m.deptShort);
  if (m.job) parts.push(m.job);
  if (m.inviterName && m.joinTimeText) {
    parts.push(`由 ${m.inviterName} 于 ${m.joinTimeText} 邀请加入`);
  } else if (m.joinTimeText) {
    parts.push(`加入时间：${m.joinTimeText}`);
  }
  return parts.join(" · ");
}

export function GroupInspector({
  convLid,
  onClose,
  onSelectUser,
  onJumpToMessage,
  onPreviewFile,
  onOpenLightbox,
}: GroupInspectorProps) {
  const [data, setData] = useState<ConvInspector | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [tab, setTab] = useState<InspectorTab>("overview");
  const [memberQuery, setMemberQuery] = useState("");
  const [annExpanded, setAnnExpanded] = useState(false);

  useEffect(() => {
    if (!hasId(convLid)) {
      setData(null);
      setLoading(false);
      setError("");
      return;
    }
    let active = true;
    setLoading(true);
    setError("");
    setTab("overview");
    setMemberQuery("");
    setAnnExpanded(false);

    void ArchiveService.getConversationInspector(convLid)
      .then((res) => {
        if (!active) return;
        setData(res);
      })
      .catch((e) => {
        if (!active) return;
        setError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => {
        if (active) setLoading(false);
      });

    return () => {
      active = false;
    };
  }, [convLid]);

  const filteredMembers = useMemo(() => {
    const list = data?.members || [];
    const q = memberQuery.trim().toLowerCase();
    if (!q) return list;
    return list.filter(
      (m) =>
        m.name.toLowerCase().includes(q) ||
        (m.remark || "").toLowerCase().includes(q) ||
        (m.deptShort || "").toLowerCase().includes(q) ||
        (m.job || "").toLowerCase().includes(q),
    );
  }, [data?.members, memberQuery]);

  const conv = data?.conv;
  const isGroup = conv ? conv.category === "group" || conv.convType === 1 : false;

  const tabs: { id: InspectorTab; label: string; count?: number }[] = [
    { id: "overview", label: "概览" },
    { id: "files", label: "文件", count: data?.sharedFiles?.length || 0 },
    { id: "images", label: "图片", count: data?.sharedImages?.length || 0 },
    { id: "links", label: "链接", count: data?.sharedLinks?.length || 0 },
  ];

  const handleOpenFile = (item: SharedMediaItem) => {
    const fileName = item.fileName || item.title || "本地文件";
    onPreviewFile({
      fileName,
      mediaUrl: item.mediaUrl,
      localPath: item.localPath,
      fileSize: item.fileSize,
      mediaMime: item.mediaMime,
      ext: item.ext || extOf(fileName),
    });
  };

  return (
    <div className="w-full h-full flex flex-col bg-white select-none">
      {/* Header aligned with ChatStage 52px header */}
      <header className="h-[52px] shrink-0 px-4 border-b border-[#E6EAF0] flex items-center justify-between gap-2 drag-region bg-white">
        <h3 className="text-[14px] font-semibold text-[#1f2329] truncate">
          {isGroup ? "群聊信息" : "聊天信息"}
        </h3>
        <button
          type="button"
          onClick={onClose}
          title="收起详情面板"
          className="no-drag p-1.5 rounded-md text-[#8f959e] hover:text-[#1f2329] hover:bg-[#f2f4f7] transition cursor-pointer"
        >
          <X className="w-4 h-4" />
        </button>
      </header>

      {/* Segmented Tabs aligned with ChatStage 40px filter strip */}
      <div className="h-[40px] shrink-0 px-3 border-b border-[#ECEFF4] bg-[#FAFBFC] flex items-center">
        <div className="w-full grid grid-cols-4 bg-[#EFF1F4] p-0.5 rounded-[6px] gap-0.5">
          {tabs.map((t) => {
            const active = tab === t.id;
            return (
              <button
                key={t.id}
                type="button"
                onClick={() => setTab(t.id)}
                className={`h-[24px] rounded-[5px] text-[11.5px] transition cursor-pointer flex items-center justify-center gap-1 ${
                  active
                    ? "bg-white text-[#2683F5] font-medium shadow-2xs"
                    : "text-[#646A73] hover:text-[#1F2329]"
                }`}
              >
                <span>{t.label}</span>
                {typeof t.count === "number" && t.count > 0 && (
                  <span className={`text-[10px] tabular-nums ${active ? "text-[#2683f5]/80" : "text-[#9aa1ac]"}`}>
                    {t.count}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      </div>

      {/* Panel Body */}
      {loading ? (
        <div className="flex-1 flex items-center justify-center gap-2 text-xs text-[#8f959e]">
          <Loader2 className="w-4 h-4 animate-spin text-[#2683f5]" />
          <span>正在加载详情…</span>
        </div>
      ) : error || !data || !conv ? (
        <div className="flex-1 flex items-center justify-center p-6 text-center text-xs text-[#8f959e]">
          {error || "无法加载会话详情"}
        </div>
      ) : tab === "overview" ? (
        <div className="flex-1 overflow-y-auto thin-scroll p-3.5 space-y-4">
          {/* Identity Card: Group vs DM */}
          {isGroup ? (
            <div className="flex items-start gap-3 pb-3 border-b border-[#f0f1f4]">
              <Avatar
                name={conv.title}
                avatarUrl={conv.avatarUrl}
                memberAvatarUrls={
                  conv.memberAvatarUrls && conv.memberAvatarUrls.length > 0
                    ? conv.memberAvatarUrls
                    : data.members.map((m) => m.avatarUrl || "").filter(Boolean).slice(0, 9)
                }
                memberNames={
                  conv.memberAvatarUrls && conv.memberAvatarUrls.length > 0
                    ? conv.memberNames
                    : data.members
                        .filter((m) => Boolean(m.avatarUrl))
                        .map((m) => m.name)
                        .slice(0, 9)
                }
                isGroup
                size={42}
              />
              <div className="min-w-0 flex-1">
                <div className="text-[13.5px] font-semibold text-[#1f2329] leading-snug break-words select-text">
                  {conv.title}
                </div>
                <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-[#8f959e] tabular-nums">
                  <span>{data.members.length || conv.memberCount} 名成员</span>
                  <span>·</span>
                  <span>{conv.messageCount.toLocaleString()} 条消息</span>
                  {conv.isMuted && (
                    <span className="inline-flex items-center gap-0.5 text-[#8f959e]" title="消息免打扰">
                      <BellOff className="w-3 h-3" />
                    </span>
                  )}
                  {conv.isExited && (
                    <span className="px-1.5 py-0.25 rounded bg-[#f2f3f5] text-[#8f959e]">已退出</span>
                  )}
                </div>
              </div>
            </div>
          ) : data.peerProfile ? (
            <button
              type="button"
              onClick={() => onSelectUser(data.peerProfile!.uid)}
              className="w-full text-left rounded-[10px] border border-[#eaecef] hover:border-[#2683f5]/50 bg-[#fafbfc] hover:bg-[#f5f9ff] p-3 transition cursor-pointer group"
            >
              <div className="flex items-start gap-3">
                <Avatar name={data.peerProfile.name} avatarUrl={data.peerProfile.avatarUrl || conv.avatarUrl} size={44} />
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <span className="text-[14px] font-semibold text-[#1f2329] group-hover:text-[#2683f5] truncate transition-colors">
                      {data.peerProfile.name}
                    </span>
                    {data.peerProfile.remark && data.peerProfile.remark !== data.peerProfile.name && (
                      <span className="text-[10.5px] px-1.5 py-0.25 rounded bg-[#eef5ff] text-[#1a6fd8] truncate">
                        {data.peerProfile.remark}
                      </span>
                    )}
                  </div>
                  {(data.peerProfile.job || data.peerProfile.deptShort) && (
                    <div className="text-[11.5px] text-[#646a73] truncate mt-0.5">
                      {[data.peerProfile.deptShort, data.peerProfile.job].filter(Boolean).join(" · ")}
                    </div>
                  )}
                  {data.peerProfile.workStatus?.text && (
                    <div className="mt-1.5 inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-emerald-50 border border-emerald-200/70 text-emerald-700 text-[10.5px]">
                      <Sparkles className="w-2.5 h-2.5 shrink-0" />
                      <span className="truncate max-w-[160px]">{data.peerProfile.workStatus.text}</span>
                    </div>
                  )}
                </div>
                <ChevronRight className="w-4 h-4 text-[#c0c6d0] group-hover:text-[#2683f5] mt-1 shrink-0 transition" />
              </div>
              <div className="mt-2.5 pt-2 border-t border-[#edf0f5] flex items-center justify-between text-[11px] text-[#8f959e]">
                <span className="tabular-nums">共 {data.peerProfile.messageStats.total.toLocaleString()} 条消息</span>
                <span className="text-[#2683f5]">查看完整名片</span>
              </div>
            </button>
          ) : (
            <div className="flex items-center gap-3 pb-3 border-b border-[#f0f1f4]">
              <Avatar
                name={conv.title}
                avatarUrl={conv.avatarUrl}
                isApp={conv.category === "app" || conv.category === "system"}
                isFileHelper={conv.category === "filehelper"}
                isWeDoc={conv.category === "wedoc"}
                size={40}
              />
              <div className="min-w-0 flex-1">
                <div className="text-[13.5px] font-semibold text-[#1f2329] truncate">{conv.title}</div>
                <div className="text-[11px] text-[#8f959e] mt-0.5 tabular-nums">
                  {conv.messageCount.toLocaleString()} 条消息
                </div>
              </div>
            </div>
          )}

          {/* Group Announcement */}
          {data.announcement && (data.announcement.text || data.announcement.timeText) && (
            <div className="rounded-[9px] border border-[#fde4c4] bg-[#fffaf3] p-3">
              <div className="flex items-center justify-between gap-2 mb-1.5">
                <span className="inline-flex items-center gap-1.5 text-[12px] font-semibold text-[#c26311]">
                  <Megaphone className="w-3.5 h-3.5" />
                  <span>群公告</span>
                </span>
                {data.announcement.timeText && (
                  <span className="text-[10.5px] text-[#a67c52] tabular-nums">{data.announcement.timeText}</span>
                )}
              </div>
              <div
                className={`text-[12.5px] leading-[1.6] text-[#3f3832] whitespace-pre-wrap break-words select-text ${
                  !annExpanded ? "line-clamp-4" : ""
                }`}
              >
                {data.announcement.text}
              </div>
              <div className="mt-2 flex items-center justify-between text-[11px]">
                {data.announcement.publisherName ? (
                  <button
                    type="button"
                    onClick={() =>
                      hasId(data.announcement?.publisherUid)
                        ? onSelectUser(data.announcement.publisherUid)
                        : undefined
                    }
                    className={`text-[#9c7a56] ${
                      hasId(data.announcement.publisherUid) ? "hover:text-[#2683f5] cursor-pointer" : "cursor-default"
                    }`}
                  >
                    发布人：{data.announcement.publisherName}
                  </button>
                ) : (
                  <span />
                )}
                {data.announcement.text.length > 90 && (
                  <button
                    type="button"
                    onClick={() => setAnnExpanded((v) => !v)}
                    className="text-[#2683f5] hover:underline cursor-pointer"
                  >
                    {annExpanded ? "收起" : "展开全文"}
                  </button>
                )}
              </div>
            </div>
          )}

          {/* Pinned Messages */}
          {data.pinnedMessages && data.pinnedMessages.length > 0 && (
            <div>
              <div className="flex items-center justify-between mb-1.5">
                <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-[#4e5969]">
                  <Pin className="w-3.5 h-3.5 text-[#2683f5]" />
                  <span>置顶消息</span>
                </span>
                <span className="text-[11px] text-[#9aa1ac] tabular-nums">{data.pinnedMessages.length} 条</span>
              </div>
              <div className="space-y-1.5">
                {data.pinnedMessages.map((pm, idx) => {
                  const canJump = hasId(pm.targetLid);
                  return (
                    <button
                      key={`${pm.targetLid || pm.appInfo || idx}`}
                      type="button"
                      disabled={!canJump}
                      onClick={() =>
                        canJump &&
                        onJumpToMessage(hasId(pm.targetConvLid) ? pm.targetConvLid : convLid, pm.targetLid!)
                      }
                      className={`w-full text-left rounded-[8px] border border-[#eaecef] bg-[#fafbfc] px-2.5 py-2 transition ${
                        canJump
                          ? "hover:border-[#2683f5]/50 hover:bg-[#f4f8ff] cursor-pointer group"
                          : "opacity-75 cursor-default"
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2 text-[11px] text-[#8f959e]">
                        <span className="truncate font-medium text-[#5c6470]">
                          {pm.senderName || pm.pinnerName || "置顶内容"}
                        </span>
                        <span className="tabular-nums shrink-0">{pm.sendTimeText || pm.pinTimeText}</span>
                      </div>
                      <div className="mt-1 text-[12px] text-[#1f2329] line-clamp-2 break-words">
                        {pm.preview || (pm.kind ? `[${pm.kind}]` : "点击定位该消息")}
                      </div>
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          {/* Group Member Roster */}
          {isGroup && (
            <div>
              <div className="flex items-center justify-between mb-2">
                <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-[#4e5969]">
                  <Users className="w-3.5 h-3.5 text-[#646a73]" />
                  <span>群成员</span>
                </span>
                <span className="px-1.5 py-0.5 rounded bg-[#f2f4f7] text-[10.5px] text-[#646a73] tabular-nums">
                  {data.members.length}
                </span>
              </div>

              {data.members.length > 6 && (
                <div className="relative mb-2">
                  <Search className="w-3.5 h-3.5 text-[#9aa1ac] absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
                  <input
                    type="text"
                    value={memberQuery}
                    onChange={(e) => setMemberQuery(e.target.value)}
                    placeholder="搜索成员姓名、备注或部门…"
                    className="w-full h-[28px] pl-7 pr-6 rounded-[6px] bg-[#f4f5f7] text-[12px] text-[#1f2329] placeholder:text-[#9aa1ac] outline-none focus:ring-1 focus:ring-[#2683f5]/45"
                  />
                  {memberQuery && (
                    <button
                      type="button"
                      onClick={() => setMemberQuery("")}
                      className="absolute right-2 top-1/2 -translate-y-1/2 text-[#9aa1ac] hover:text-[#646a73] cursor-pointer"
                    >
                      <X className="w-3 h-3" />
                    </button>
                  )}
                </div>
              )}

              <div className="space-y-0.5">
                {filteredMembers.length === 0 ? (
                  <div className="py-5 text-center text-[11.5px] text-[#9aa1ac]">无匹配成员</div>
                ) : (
                  filteredMembers.map((m) => (
                    <button
                      key={m.uid}
                      type="button"
                      onClick={() => onSelectUser(m.uid)}
                      title={buildMemberTooltip(m)}
                      className="w-full px-2 py-1.5 rounded-[7px] flex items-center gap-2.5 text-left hover:bg-[#f4f7fc] transition cursor-pointer group"
                    >
                      <Avatar name={m.name} avatarUrl={m.avatarUrl} size={30} />
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5 min-w-0">
                          <span className="text-[12.5px] text-[#1f2329] group-hover:text-[#2683f5] truncate font-medium transition-colors">
                            {m.name}
                          </span>
                          {m.isCreator && (
                            <span className="inline-flex items-center gap-0.5 px-1.5 py-0.25 rounded bg-amber-50 text-amber-700 border border-amber-200/70 text-[10px] shrink-0">
                              <Crown className="w-2.5 h-2.5" />
                              群主
                            </span>
                          )}
                          {!m.isCreator && m.isAdmin && (
                            <span className="inline-flex items-center gap-0.5 px-1.5 py-0.25 rounded bg-[#eef5ff] text-[#1a6fd8] border border-[#cde0fc] text-[10px] shrink-0">
                              <Shield className="w-2.5 h-2.5" />
                              管理员
                            </span>
                          )}
                        </div>
                        {(m.deptShort || m.job || m.workStatus) && (
                          <div className="flex items-center gap-1.5 text-[11px] text-[#8f959e] truncate mt-0.5">
                            <span className="truncate">{[m.deptShort, m.job].filter(Boolean).join(" · ")}</span>
                            {m.workStatus && (
                              <span className="text-emerald-600 shrink-0">· {m.workStatus}</span>
                            )}
                          </div>
                        )}
                      </div>
                    </button>
                  ))
                )}
              </div>
            </div>
          )}

          {/* DM Shared Groups */}
          {!isGroup && data.sharedGroups && data.sharedGroups.length > 0 && (
            <div>
              <div className="flex items-center justify-between mb-1.5">
                <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-[#4e5969]">
                  <Users className="w-3.5 h-3.5 text-[#646a73]" />
                  <span>共同群聊</span>
                </span>
                <span className="text-[11px] text-[#9aa1ac] tabular-nums">{data.sharedGroups.length} 个</span>
              </div>
              <div className="space-y-1">
                {data.sharedGroups.map((g) => (
                  <button
                    key={g.lid}
                    type="button"
                    onClick={() => onJumpToMessage(g.lid, "")}
                    className="w-full px-2.5 py-2 rounded-[8px] border border-transparent hover:border-[#e3e8f0] hover:bg-[#f6f9fe] flex items-center gap-2.5 text-left transition cursor-pointer group"
                  >
                    <Avatar
                      name={g.title}
                      avatarUrl={g.avatarUrl}
                      memberAvatarUrls={g.memberAvatarUrls}
                      memberNames={g.memberNames}
                      isGroup
                      size={30}
                    />
                    <div className="min-w-0 flex-1">
                      <div className="text-[12.5px] text-[#1f2329] group-hover:text-[#2683f5] truncate font-medium transition-colors">
                        {g.title}
                      </div>
                      <div className="text-[11px] text-[#8f959e] tabular-nums">
                        {g.memberCount > 0 ? `${g.memberCount}人 · ` : ""}
                        {g.messageCount.toLocaleString()} 条消息
                      </div>
                    </div>
                    <ChevronRight className="w-3.5 h-3.5 text-[#c0c6d0] group-hover:text-[#2683f5] shrink-0" />
                  </button>
                ))}
              </div>
            </div>
          )}
        </div>
      ) : tab === "files" ? (
        <div className="flex-1 overflow-y-auto thin-scroll p-3">
          {data.sharedFiles.length === 0 ? (
            <div className="h-full flex flex-col items-center justify-center gap-2 text-[#9aa1ac]">
              <FileText className="w-6 h-6 opacity-40" />
              <span className="text-xs">暂无共享文件</span>
            </div>
          ) : (
            <div className="space-y-2">
              {data.sharedFiles.map((f) => {
                const name = f.fileName || f.title || "未命名文件";
                return (
                  <div
                    key={f.msgLid}
                    className="rounded-[9px] border border-[#eaecef] hover:border-[#2683f5]/50 bg-white p-2.5 transition group"
                  >
                    <div className="flex items-start gap-2.5">
                      <button
                        type="button"
                        onClick={() => handleOpenFile(f)}
                        className="shrink-0 flex items-center justify-center cursor-pointer"
                        title="预览文件"
                      >
                        <FileTypeIcon fileName={name} mimeType={f.mediaMime} size={34} />
                      </button>
                      <button
                        type="button"
                        onClick={() => handleOpenFile(f)}
                        className="min-w-0 flex-1 text-left cursor-pointer"
                      >
                        <div className="text-[12.5px] text-[#1f2329] group-hover:text-[#2683f5] line-clamp-2 break-all leading-snug transition-colors">
                          {name}
                        </div>
                        <div className="mt-1 flex items-center gap-1.5 text-[10.5px] text-[#8f959e] tabular-nums">
                          {f.fileSize ? <span>{formatBytes(f.fileSize)}</span> : null}
                          {!f.exists && <span className="text-amber-600">未缓存</span>}
                        </div>
                      </button>
                      <button
                        type="button"
                        onClick={() => onJumpToMessage(convLid, f.msgLid)}
                        title="定位到消息"
                        className="p-1 rounded text-[#9aa1ac] hover:text-[#2683f5] hover:bg-[#eef5ff] shrink-0 cursor-pointer"
                      >
                        <ArrowUpRight className="w-3.5 h-3.5" />
                      </button>
                    </div>
                    <div className="mt-1.5 pt-1.5 border-t border-[#f4f5f8] flex items-center justify-between text-[10.5px] text-[#9aa1ac]">
                      <span className="truncate max-w-[140px]">{f.senderName}</span>
                      <span className="tabular-nums shrink-0">{f.timeText}</span>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      ) : tab === "images" ? (
        <div className="flex-1 overflow-y-auto thin-scroll p-3">
          {data.sharedImages.length === 0 ? (
            <div className="h-full flex flex-col items-center justify-center gap-2 text-[#9aa1ac]">
              <ImageIcon className="w-6 h-6 opacity-40" />
              <span className="text-xs">暂无共享图片</span>
            </div>
          ) : (
            <div className="grid grid-cols-3 gap-1.5">
              {data.sharedImages.map((img) => (
                <div
                  key={img.msgLid}
                  className="relative aspect-square rounded-[6px] overflow-hidden border border-[#eaecef] bg-[#f6f7f9] group"
                >
                  {img.exists && img.mediaUrl ? (
                    <button
                      type="button"
                      onClick={() =>
                        onOpenLightbox({
                          src: img.mediaUrl!,
                          title: img.fileName || img.title || `${img.senderName} · ${img.timeText}`,
                          localPath: img.localPath,
                        })
                      }
                      className="w-full h-full block cursor-zoom-in"
                    >
                      <img
                        src={img.mediaUrl}
                        alt={img.fileName || "图片"}
                        loading="lazy"
                        className="w-full h-full object-cover group-hover:scale-[1.04] transition-transform duration-150"
                      />
                    </button>
                  ) : (
                    <button
                      type="button"
                      onClick={() => onJumpToMessage(convLid, img.msgLid)}
                      title="图片未缓存，点击定位原消息"
                      className="w-full h-full flex flex-col items-center justify-center gap-1 text-[#9aa1ac] hover:text-[#2683f5] cursor-pointer"
                    >
                      <ImageIcon className="w-4 h-4 opacity-50" />
                      <span className="text-[9.5px]">未缓存</span>
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      onJumpToMessage(convLid, img.msgLid);
                    }}
                    title="定位到消息"
                    className="absolute top-1 right-1 w-5 h-5 rounded bg-black/55 hover:bg-[#2683f5] text-white flex items-center justify-center opacity-0 group-hover:opacity-100 transition cursor-pointer"
                  >
                    <ArrowUpRight className="w-3 h-3" />
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      ) : (
        <div className="flex-1 overflow-y-auto thin-scroll p-3">
          {data.sharedLinks.length === 0 ? (
            <div className="h-full flex flex-col items-center justify-center gap-2 text-[#9aa1ac]">
              <Link2 className="w-6 h-6 opacity-40" />
              <span className="text-xs">暂无链接与卡片</span>
            </div>
          ) : (
            <div className="space-y-2">
              {data.sharedLinks.map((lk) => {
                const safeHref = safeExternalUrl(lk.url);
                return (
                <div
                  key={lk.msgLid}
                  className="rounded-[9px] border border-[#eaecef] hover:border-[#2683f5]/50 bg-white p-2.5 transition"
                >
                  <div className="flex items-start gap-2">
                    <div className="w-7 h-7 rounded-[6px] bg-[#eef5ff] text-[#2683f5] flex items-center justify-center shrink-0 mt-0.5">
                      <Link2 className="w-3.5 h-3.5" />
                    </div>
                    <div className="min-w-0 flex-1">
                      {safeHref ? (
                        <a
                          href={safeHref}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="text-[12.5px] font-medium text-[#1f2329] hover:text-[#2683f5] line-clamp-2 break-words leading-snug inline-flex items-start gap-1"
                        >
                          <span>{lk.title || safeHref}</span>
                          <ExternalLink className="w-3 h-3 shrink-0 mt-0.5 opacity-60" />
                        </a>
                      ) : (
                        <div className="text-[12.5px] font-medium text-[#1f2329] line-clamp-2 break-words leading-snug">
                          {lk.title || `[${lk.kind}]`}
                        </div>
                      )}
                      {lk.desc && (
                        <div className="mt-0.5 text-[11px] text-[#78808c] line-clamp-2 break-words">
                          {lk.desc.replace(/<[^>]+>/g, " ").trim()}
                        </div>
                      )}
                    </div>
                    <button
                      type="button"
                      onClick={() => onJumpToMessage(convLid, lk.msgLid)}
                      title="定位到消息"
                      className="p-1 rounded text-[#9aa1ac] hover:text-[#2683f5] hover:bg-[#eef5ff] shrink-0 cursor-pointer"
                    >
                      <ArrowUpRight className="w-3.5 h-3.5" />
                    </button>
                  </div>
                  <div className="mt-1.5 pt-1.5 border-t border-[#f4f5f8] flex items-center justify-between text-[10.5px] text-[#9aa1ac]">
                    <span className="truncate max-w-[140px]">{lk.senderName}</span>
                    <span className="tabular-nums shrink-0">{lk.timeText}</span>
                  </div>
                </div>
                );
              })}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
