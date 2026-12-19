import { useEffect, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import {
  ArrowUpRight,
  AtSign,
  Briefcase,
  Building2,
  Check,
  ChevronRight,
  Clock,
  Copy,
  Layers,
  Loader2,
  Mail,
  MessageSquare,
  MessageSquareText,
  Phone,
  Smartphone,
  Sparkles,
  Tag,
  Users,
  X,
} from "lucide-react";

import { KnowledgeService, ArchiveService, type PersonCollabResp, type UserProfile } from "../mygo";
import { hasId } from "../lib/format";
import { Avatar } from "./Avatar";
import { DialogueSnippet } from "./DialogueSnippet";

export interface UserProfileModalProps {
  uid: string | null;
  onClose: () => void;
  onJumpToChat: (convLid: string, msgLid?: string) => void;
}

function CopyableRow({
  icon,
  label,
  value,
  mono = false,
  spanFull = false,
}: {
  icon: React.ReactNode;
  label: string;
  value: string;
  mono?: boolean;
  spanFull?: boolean;
}) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      setTimeout(() => setCopied(false), 1400);
    } catch {
      // ignore clipboard errors
    }
  };

  return (
    <div
      className={`group flex items-center justify-between gap-2.5 px-3 py-2 rounded-[8px] bg-[#fafbfc] border border-[#eff1f5] hover:bg-[#f4f7fc] hover:border-[#dfe8f6] transition ${
        spanFull ? "sm:col-span-2" : ""
      }`}
    >
      <div className="flex items-start gap-2 min-w-0 flex-1">
        <span className="text-[#8f959e] mt-0.5 shrink-0">{icon}</span>
        <div className="min-w-0 flex-1">
          <div className="text-[11px] text-[#8f959e] leading-tight">{label}</div>
          <div
            className={`text-[13px] text-[#1f2329] break-all select-text mt-0.5 leading-snug ${
              mono ? "font-mono text-[12.5px]" : ""
            }`}
          >
            {value}
          </div>
        </div>
      </div>
      <button
        type="button"
        onClick={() => void handleCopy()}
        title={`复制${label}`}
        className={`shrink-0 p-1.5 rounded-md transition cursor-pointer ${
          copied
            ? "text-emerald-600 bg-emerald-50 opacity-100"
            : "text-[#8f959e] hover:text-[#2683f5] hover:bg-[#eef5ff] opacity-0 group-hover:opacity-100 focus:opacity-100"
        }`}
      >
        {copied ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
      </button>
    </div>
  );
}

function formatAccountHandle(acctId?: string, alias?: string): string {
  const stripDomain = (v: string) => {
    const t = v.trim();
    const at = t.indexOf("@");
    return at > 0 ? t.slice(0, at) : t;
  };
  const acct = stripDomain(acctId || "");
  const rawAlias = (alias || "").trim();
  const cleanAlias = rawAlias && !rawAlias.includes("@") ? rawAlias : "";

  if (acct && cleanAlias && cleanAlias.toLowerCase() !== acct.toLowerCase()) {
    return `${acct} / ${cleanAlias}`;
  }
  if (acct) return acct;
  if (cleanAlias) return cleanAlias;
  return stripDomain(rawAlias);
}

function formatDeptChain(path: string): string {
  return path
    .split(/[/>›]+/)
    .map((s) => s.trim())
    .filter(Boolean)
    .join(" › ");
}

export function UserProfileModal({ uid, onClose, onJumpToChat }: UserProfileModalProps) {
  const [profile, setProfile] = useState<UserProfile | null>(null);
  const [collab, setCollab] = useState<PersonCollabResp | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  const isOpen = hasId(uid);

  useEffect(() => {
    if (!isOpen || !uid) {
      setProfile(null);
      setCollab(null);
      setError("");
      return;
    }
    let active = true;
    setLoading(true);
    setError("");
    void ArchiveService.getUserProfile(uid)
      .then((res) => {
        if (!active) return;
        setProfile(res);
      })
      .catch((e) => {
        if (!active) return;
        setError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    // Non-blocking enrichment: fetch live KG semantic workstreams & reply speed if KG is active.
    void KnowledgeService.personCollab(uid, "")
      .then((res) => {
        if (active && res?.ready) setCollab(res);
      })
      .catch(() => {
        // Silently omit when KG is disabled or not yet synced
      });
    return () => {
      active = false;
    };
  }, [uid, isOpen]);

  useEffect(() => {
    if (!isOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [isOpen, onClose]);

  const accountHandle = profile ? formatAccountHandle(profile.acctId, profile.alias) : "";

  const contactEntries = profile
    ? [
        profile.email
          ? { key: "email", icon: <Mail className="w-3.5 h-3.5" />, label: "邮箱", value: profile.email, mono: true }
          : null,
        accountHandle
          ? {
              key: "alias",
              icon: <AtSign className="w-3.5 h-3.5" />,
              label: "账号 / 别名",
              value: accountHandle,
              mono: true,
            }
          : null,
        profile.mobile
          ? {
              key: "mobile",
              icon: <Smartphone className="w-3.5 h-3.5" />,
              label: "手机",
              value: profile.mobile,
              mono: true,
            }
          : null,
        profile.phone
          ? {
              key: "phone",
              icon: <Phone className="w-3.5 h-3.5" />,
              label: "座机",
              value: profile.phone,
              mono: true,
            }
          : null,
        ...(profile.customFields || [])
          .filter((f) => f.value && f.value.trim())
          .map((f, i) => ({
            key: `cf-${f.fieldId || i}`,
            icon: <Tag className="w-3.5 h-3.5" />,
            label: f.label || "扩展信息",
            value: f.value,
            mono: false,
          })),
      ].filter((x): x is NonNullable<typeof x> => x !== null)
    : [];

  return (
    <AnimatePresence>
      {isOpen && (
        <motion.div
          key="user-profile-backdrop"
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: 0.15, ease: "easeOut" }}
          className="fixed inset-0 z-[72] flex items-center justify-center bg-black/32 backdrop-blur-[2px] p-4"
          onClick={onClose}
        >
          <motion.div
            key={`user-profile-card-${uid}`}
            initial={{ opacity: 0, scale: 0.96, y: 8 }}
            animate={{ opacity: 1, scale: 1, y: 0 }}
            exit={{ opacity: 0, scale: 0.96, y: 6 }}
            transition={{ duration: 0.17, ease: [0.22, 1, 0.36, 1] }}
            onClick={(e) => e.stopPropagation()}
            className="w-[560px] max-w-[92vw] max-h-[82vh] flex flex-col rounded-[14px] bg-white border border-[#e3e6ed] shadow-[0_24px_60px_rgba(15,23,42,0.22)] overflow-hidden"
          >
            {loading && !profile ? (
              <div className="py-16 flex flex-col items-center justify-center gap-2.5 text-xs text-[#8f959e]">
                <Loader2 className="w-5 h-5 animate-spin text-[#2683f5]" />
                <span>正在加载同事名片…</span>
              </div>
            ) : error ? (
              <div className="p-6 text-center">
                <div className="text-xs text-red-500 mb-4">{error}</div>
                <button
                  type="button"
                  onClick={onClose}
                  className="px-4 py-1.5 rounded-lg bg-[#f2f4f7] hover:bg-[#e7eaef] text-xs text-[#4e5969] cursor-pointer"
                >
                  关闭
                </button>
              </div>
            ) : profile ? (
              <>
                {/* Header card */}
                <div className="relative px-6 pt-5 pb-4 bg-gradient-to-b from-[#f6f9fe] to-white border-b border-[#eff1f5] shrink-0">
                  <button
                    type="button"
                    onClick={onClose}
                    title="关闭 (Esc)"
                    aria-label="关闭"
                    className="absolute top-3.5 right-3.5 w-7 h-7 rounded-full flex items-center justify-center text-[#8f959e] hover:text-[#1f2329] hover:bg-black/[0.05] transition cursor-pointer"
                  >
                    <X className="w-4 h-4" />
                  </button>

                  <div className="flex items-start gap-4 pr-8">
                    <Avatar name={profile.name} avatarUrl={profile.avatarUrl} size={60} className="shadow-xs" />
                    <div className="min-w-0 flex-1 pt-0.5">
                      <div className="flex items-center gap-2 flex-wrap">
                        <h3 className="text-[18px] font-semibold text-[#1f2329] leading-tight truncate select-text">
                          {profile.name}
                        </h3>
                        {profile.gender === 1 && (
                          <span
                            title="男"
                            className="inline-block w-2 h-2 rounded-full bg-[#2683f5] ring-2 ring-[#2683f5]/20 shrink-0"
                          />
                        )}
                        {profile.gender === 2 && (
                          <span
                            title="女"
                            className="inline-block w-2 h-2 rounded-full bg-[#ec4899] ring-2 ring-[#ec4899]/20 shrink-0"
                          />
                        )}
                        {profile.remark && profile.remark !== profile.name && (
                          <span className="inline-flex items-center px-2 py-0.5 rounded-full bg-[#eef5ff] text-[#1a6fd8] text-[11px] font-medium">
                            备注: {profile.remark}
                          </span>
                        )}
                      </div>

                      {profile.job && (
                        <div className="mt-1 flex items-center gap-1.5 text-[12.5px] text-[#5c6470]">
                          <Briefcase className="w-3.5 h-3.5 text-[#8f959e] shrink-0" />
                          <span className="truncate select-text">{profile.job}</span>
                        </div>
                      )}

                      {profile.workStatus?.text && (
                        <div className="mt-2 inline-flex items-center gap-1 px-2.5 py-0.5 rounded-full bg-emerald-50 border border-emerald-200/70 text-emerald-700 text-[11.5px] font-medium">
                          <Sparkles className="w-3 h-3 shrink-0" />
                          <span>{profile.workStatus.text}</span>
                        </div>
                      )}
                    </div>
                  </div>
                </div>

                {/* Scrollable body */}
                <div className="flex-1 overflow-y-auto thin-scroll px-6 py-4 space-y-4">
                  {/* Interaction telemetry bar (single crisp row on wider modal) */}
                  <div className="rounded-[9px] bg-[#f7f8fa] border border-[#edf0f5] px-3.5 py-2.5 flex flex-wrap items-center justify-between gap-x-4 gap-y-1 text-[12px] text-[#5c6470]">
                    <div className="flex items-center gap-x-2.5 flex-wrap">
                      <span className="inline-flex items-center gap-1.5 font-medium text-[#1f2329] tabular-nums">
                        <MessageSquare className="w-3.5 h-3.5 text-[#2683f5]" />
                        共 {profile.messageStats.total.toLocaleString()} 条消息
                      </span>
                      <span className="text-[#d0d5dd]">·</span>
                      <span className="tabular-nums">我发出 {profile.messageStats.sent.toLocaleString()}</span>
                      <span className="text-[#d0d5dd]">·</span>
                      <span className="tabular-nums">收到 {profile.messageStats.received.toLocaleString()}</span>
                    </div>
                    {profile.messageStats.lastActiveText && (
                      <span className="inline-flex items-center gap-1 text-[11.5px] text-[#8f959e] tabular-nums shrink-0">
                        <Clock className="w-3 h-3 shrink-0" />
                        <span>最近活跃 {profile.messageStats.lastActiveText}</span>
                      </span>
                    )}
                  </div>

                  {/* Live KG Semantic Collaboration Enrichment (when KG ready) */}
                  {collab && collab.workstreams && collab.workstreams.length > 0 && (
                    <div className="rounded-[9px] border border-[#dce8fc] bg-[#f7faff] p-3 space-y-2">
                      <div className="flex items-center justify-between text-[11.5px]">
                        <span className="inline-flex items-center gap-1.5 font-medium text-[#1a5fd6]">
                          <Layers className="w-3.5 h-3.5" />
                          <span>共同语义工作流 · {collab.directionLabel}</span>
                        </span>
                        {(collab.replyTurns ?? 0) > 0 && (
                          <span className="text-[10.5px] font-mono text-[#5c6470] tabular-nums">
                            中位回复 {collab.selfReplyMedSec ?? 0}s / {collab.peerReplyMedSec ?? 0}s
                          </span>
                        )}
                      </div>
                      <div className="space-y-1.5">
                        {collab.workstreams.slice(0, 3).map((ws) => (
                          <button
                            key={ws.id}
                            type="button"
                            onClick={() => {
                              if (ws.sampleConvLid) {
                                onJumpToChat(ws.sampleConvLid, ws.sampleMsgLid);
                                onClose();
                              }
                            }}
                            className="w-full text-left px-2.5 py-1.5 rounded-[7px] bg-white border border-[#e6eefb] hover:border-[#2683f5] transition cursor-pointer"
                          >
                            <div className="flex items-center justify-between gap-2 text-[11.5px]">
                              <span className="font-medium text-[#1f2329] truncate">{ws.label}</span>
                              <span className="inline-flex items-center gap-0.5 text-[10.5px] font-mono text-[#2683f5] shrink-0">
                                {ws.count}段
                                <ArrowUpRight className="w-3 h-3" />
                              </span>
                            </div>
                            {ws.sampleSnippet && (
                              <DialogueSnippet
                                text={ws.sampleSnippet}
                                maxTurns={2}
                                compact
                                className="text-[11px] text-[#5c6470] mt-1 leading-snug"
                              />
                            )}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  {/* Organization / Department Paths */}
                  {profile.deptPaths && profile.deptPaths.length > 0 && (
                    <div>
                      <div className="text-[11.5px] font-medium text-[#8f959e] mb-1.5 flex items-center gap-1.5">
                        <Building2 className="w-3.5 h-3.5" />
                        <span>所属部门</span>
                      </div>
                      <div className="space-y-1.5">
                        {profile.deptPaths.map((p, idx) => (
                          <div
                            key={idx}
                            className="text-[12.5px] text-[#1f2329] bg-[#fafbfc] border border-[#eff1f5] rounded-[8px] px-3 py-2 leading-relaxed select-text"
                          >
                            {formatDeptChain(p)}
                          </div>
                        ))}
                      </div>
                    </div>
                  )}

                  {/* Contact Info & Custom Fields — balanced 2-column grid */}
                  {contactEntries.length > 0 && (
                    <div>
                      <div className="text-[11.5px] font-medium text-[#8f959e] mb-1.5">联系信息</div>
                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                        {contactEntries.map((item) => (
                          <CopyableRow
                            key={item.key}
                            icon={item.icon}
                            label={item.label}
                            value={item.value}
                            mono={item.mono}
                            spanFull={item.value.length > 34}
                          />
                        ))}
                      </div>
                    </div>
                  )}

                  {/* Shared Groups */}
                  {profile.sharedGroups && profile.sharedGroups.length > 0 && (
                    <div>
                      <div className="text-[11.5px] font-medium text-[#8f959e] mb-1.5 flex items-center justify-between">
                        <span className="inline-flex items-center gap-1.5">
                          <Users className="w-3.5 h-3.5" />
                          <span>共同群聊</span>
                        </span>
                        <span className="tabular-nums text-[11px]">{profile.sharedGroups.length} 个</span>
                      </div>
                      <div className="max-h-[192px] overflow-y-auto thin-scroll rounded-[9px] border border-[#edf0f5] divide-y divide-[#f3f4f7]">
                        {profile.sharedGroups.map((g) => (
                          <button
                            key={g.lid}
                            type="button"
                            onClick={() => {
                              onJumpToChat(g.lid);
                              onClose();
                            }}
                            className="w-full px-3.5 py-2 flex items-center gap-2.5 text-left hover:bg-[#f5f8ff] transition cursor-pointer group"
                          >
                            <Avatar
                              name={g.title}
                              avatarUrl={g.avatarUrl}
                              memberAvatarUrls={g.memberAvatarUrls}
                              memberNames={g.memberNames}
                              isGroup
                              size={28}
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
                            <ChevronRight className="w-3.5 h-3.5 text-[#c0c6d0] group-hover:text-[#2683f5] shrink-0 transition" />
                          </button>
                        ))}
                      </div>
                    </div>
                  )}
                </div>

                {/* Footer CTA */}
                <div className="px-6 py-3 border-t border-[#eff1f5] bg-[#fafbfc] flex items-center justify-end gap-2 shrink-0">
                  <button
                    type="button"
                    onClick={onClose}
                    className="px-3.5 py-1.5 rounded-[8px] border border-[#dcdfe6] bg-white hover:bg-[#f4f5f7] text-[12.5px] text-[#4e5969] transition cursor-pointer"
                  >
                    关闭
                  </button>
                  {hasId(profile.dmConvLid) ? (
                    <button
                      type="button"
                      onClick={() => {
                        onJumpToChat(profile.dmConvLid!);
                        onClose();
                      }}
                      className="px-4 py-1.5 rounded-[8px] bg-[#2683f5] hover:bg-[#1a73e8] text-white text-[12.5px] font-medium inline-flex items-center gap-1.5 shadow-xs transition cursor-pointer"
                    >
                      <MessageSquareText className="w-3.5 h-3.5" />
                      <span>进入单聊记录</span>
                    </button>
                  ) : null}
                </div>
              </>
            ) : null}
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
