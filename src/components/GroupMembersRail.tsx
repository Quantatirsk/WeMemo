import { memo, useEffect, useMemo, useRef, useState } from "react";
import { Loader2, MoreHorizontal, Search, X } from "lucide-react";
import { Virtuoso } from "react-virtuoso";

import { type MemberItem } from "../mygo";
import { hasId } from "../lib/format";
import { getCachedConvSidecar, prefetchConvSidecar } from "../lib/chatWindowController";
import { Avatar } from "./Avatar";

export interface GroupMembersRailProps {
  convLid: string;
  memberCount: number;
  refreshNonce?: number;
  onSelectUser: (uid: string) => void;
  onOpenInspector: () => void;
}

function buildMemberTitle(m: MemberItem): string {
  const parts: string[] = [m.name];
  if (m.isCreator) parts.push("群主");
  else if (m.isAdmin) parts.push("管理员");
  if (m.deptShort) parts.push(m.deptShort);
  if (m.job) parts.push(m.job);
  if (m.remark && m.remark !== m.name) parts.push(`备注：${m.remark}`);
  return parts.join(" · ");
}

export const GroupMembersRail = memo(function GroupMembersRail({
  convLid,
  memberCount,
  refreshNonce = 0,
  onSelectUser,
  onOpenInspector,
}: GroupMembersRailProps) {
  const initialHit = getCachedConvSidecar(convLid);
  const [members, setMembers] = useState<MemberItem[]>(() => initialHit?.sidecar.members ?? []);
  const [loading, setLoading] = useState<boolean>(() => !initialHit);
  const [searchOpen, setSearchOpen] = useState(false);
  const [query, setQuery] = useState("");
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    setSearchOpen(false);
    setQuery("");
  }, [convLid]);

  useEffect(() => {
    if (searchOpen) {
      inputRef.current?.focus();
    }
  }, [searchOpen]);

  useEffect(() => {
    if (!hasId(convLid)) {
      setMembers([]);
      setLoading(false);
      return;
    }

    const hit = getCachedConvSidecar(convLid);
    if (hit) {
      setMembers(hit.sidecar.members || []);
      setLoading(false);
      if (hit.fresh) {
        return;
      }
    } else {
      setMembers([]);
      setLoading(true);
    }

    let active = true;
    // Defer uncached sidecar fetch by 1 frame so chat messages always paint first
    const raf = window.requestAnimationFrame(() => {
      if (!active) return;
      void prefetchConvSidecar(convLid)
        .then((res) => {
          if (!active) return;
          setMembers(res.members || []);
        })
        .catch(() => {
          if (!active) return;
          if (!hit) setMembers([]);
        })
        .finally(() => {
          if (active) setLoading(false);
        });
    });

    return () => {
      active = false;
      window.cancelAnimationFrame(raf);
    };
  }, [convLid, refreshNonce]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return members;
    return members.filter(
      (m) =>
        m.name.toLowerCase().includes(q) ||
        (m.remark || "").toLowerCase().includes(q) ||
        (m.job || "").toLowerCase().includes(q) ||
        (m.deptShort || "").toLowerCase().includes(q),
    );
  }, [members, query]);

  const displayCount = members.length || memberCount;
  const showSearchToggle = members.length > 10;

  const renderMemberRow = (m: MemberItem) => (
    <button
      key={m.uid}
      type="button"
      onClick={() => hasId(m.uid) && onSelectUser(m.uid)}
      title={buildMemberTitle(m)}
      className="h-[32px] px-3 flex items-center gap-2 hover:bg-[#F5F7FA] transition cursor-pointer text-left w-full"
    >
      <Avatar name={m.name} avatarUrl={m.avatarUrl} size={20} className="rounded-[4px]" />
      <span className="text-[12.5px] text-[#1F2329] truncate flex-1">{m.name}</span>
      {m.isCreator ? (
        <span className="px-1.5 py-[2px] rounded-[3px] bg-[#F3F4F6] border border-[#E5E8EE] text-[#8F959E] text-[10px] leading-none shrink-0">
          群主
        </span>
      ) : m.isAdmin ? (
        <span className="px-1.5 py-[2px] rounded-[3px] bg-[#F3F4F6] border border-[#E5E8EE] text-[#8F959E] text-[10px] leading-none shrink-0">
          管理员
        </span>
      ) : null}
    </button>
  );

  return (
    <aside className="w-[204px] shrink-0 h-full border-l border-[#ECEEF2] bg-white flex flex-col select-none">
      {/* Rail Header */}
      <div className="px-3.5 pt-3 pb-2 flex items-center justify-between gap-2 shrink-0 drag-region">
        <span className="text-[12.5px] font-medium text-[#1F2329] tabular-nums truncate">
          群成员 · {displayCount}
        </span>
        <div className="flex items-center gap-0.5 shrink-0 no-drag">
          {showSearchToggle && (
            <button
              type="button"
              onClick={() => {
                setSearchOpen((prev) => {
                  if (prev) setQuery("");
                  return !prev;
                });
              }}
              title={searchOpen ? "收起搜索" : "搜索群成员"}
              aria-label="搜索群成员"
              className={`w-[22px] h-[22px] rounded-[5px] flex items-center justify-center transition cursor-pointer ${
                searchOpen
                  ? "bg-[#EBF3FE] text-[#2683F5]"
                  : "text-[#8F959E] hover:bg-[#F2F4F7] hover:text-[#1F2329]"
              }`}
            >
              <Search className="w-3.5 h-3.5" />
            </button>
          )}
          <button
            type="button"
            onClick={onOpenInspector}
            title="查看群公告、置顶与共享文件"
            aria-label="查看群公告、置顶与共享文件"
            className="w-[22px] h-[22px] rounded-[5px] flex items-center justify-center text-[#8F959E] hover:bg-[#F2F4F7] hover:text-[#1F2329] transition cursor-pointer"
          >
            <MoreHorizontal className="w-3.5 h-3.5" />
          </button>
        </div>
      </div>

      {/* Optional Compact Member Search */}
      {searchOpen && (
        <div className="px-3 pb-2 shrink-0 no-drag">
          <div className="relative flex items-center">
            <Search className="w-3 h-3 text-[#98A1AE] absolute left-2 pointer-events-none" />
            <input
              ref={inputRef}
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Escape") {
                  if (query) {
                    setQuery("");
                  } else {
                    setSearchOpen(false);
                  }
                }
              }}
              placeholder="搜索成员"
              className="w-full h-[26px] pl-6 pr-5 rounded-[5px] bg-[#F2F4F7] text-[11.5px] text-[#1F2329] placeholder:text-[#98A1AE] outline-none focus:bg-white focus:ring-1 focus:ring-[#2683F5]/50 transition"
            />
            {query && (
              <button
                type="button"
                onClick={() => setQuery("")}
                aria-label="清空成员搜索"
                className="absolute right-1.5 text-[#98A1AE] hover:text-[#5B6777] cursor-pointer"
              >
                <X className="w-3 h-3" />
              </button>
            )}
          </div>
        </div>
      )}

      {/* Member List (Virtualized for large groups > 40, direct render for small groups) */}
      <div className="flex-1 min-h-0 flex flex-col">
        {loading && members.length === 0 ? (
          <div className="py-8 flex items-center justify-center gap-1.5 text-[11.5px] text-[#98A1AE]">
            <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5]" />
            <span>加载成员…</span>
          </div>
        ) : filtered.length === 0 ? (
          <div className="py-8 px-3 text-center text-[11.5px] text-[#98A1AE]">
            {query.trim() ? "未找到匹配成员" : "暂无成员信息"}
          </div>
        ) : filtered.length > 40 ? (
          <Virtuoso
            className="flex-1 thin-scroll"
            data={filtered}
            computeItemKey={(_, m) => m.uid}
            overscan={200}
            components={{
              Footer: () => <div className="h-2" />,
            }}
            itemContent={(_, m) => renderMemberRow(m)}
          />
        ) : (
          <div className="flex-1 overflow-y-auto thin-scroll pb-2">
            {filtered.map((m) => renderMemberRow(m))}
          </div>
        )}
      </div>
    </aside>
  );
});
