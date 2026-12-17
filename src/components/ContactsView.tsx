import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Briefcase,
  Building2,
  Check,
  ChevronRight,
  ChevronsDownUp,
  Copy,
  ExternalLink,
  Folder,
  Hash,
  Loader2,
  Mail,
  MessageSquare,
  Phone,
  Search,
  Smartphone,
  Sparkles,
  Tag,
  User,
  Users,
  X,
} from "lucide-react";

import {
  events,
  NativeService,
  type ContactItem,
  type ContactSearchResp,
  type DeptNode,
  type OrgChildrenResp,
  type UserProfile,
} from "../mygo";
import { hasId } from "../lib/format";
import { Avatar } from "./Avatar";

export interface ContactsViewProps {
  onJumpToChat: (convLid: string, msgLid?: string) => void;
  onSelectUser?: (uid: string) => void;
}

type ContactsMode = "org" | "hot";

const INITIAL_VISIBLE_MEMBERS = 120;

function workStatusPillClass(status: string): string {
  const s = status.trim();
  if (/会议|出差|外勤|培训|学习|专注|忙碌|勿扰/.test(s)) {
    return "bg-[#EEF2FF] text-[#4338CA] border-[#C7D2FE]";
  }
  if (/休假|年假|请假|病假|调休|放假/.test(s)) {
    return "bg-[#FFFBEB] text-[#B45309] border-[#FDE68A]";
  }
  return "bg-[#ECFDF5] text-[#047857] border-[#A7F3D0]";
}

/** Native macOS WeCom solid corporate building badge icon */
function OrgEntryBadge({ active }: { active: boolean }) {
  return (
    <span
      className={`w-[24px] h-[24px] rounded-[5px] inline-flex items-center justify-center shrink-0 transition-colors ${
        active ? "bg-white text-[#2683F5]" : "bg-[#2683F5] text-white"
      }`}
    >
      <svg viewBox="0 0 18 18" className="w-[14px] h-[14px]" fill="currentColor" aria-hidden="true">
        <path d="M2.5 15.5V4.2c0-.66.54-1.2 1.2-1.2h5.1c.66 0 1.2.54 1.2 1.2v11.3H2.5zm2-9.5v1.5h1.5V6H4.5zm2.5 0v1.5h1.5V6H7zm-2.5 3v1.5h1.5V9H4.5zm2.5 0v1.5h1.5V9H7zm-2.5 3v1.5h1.5V12H4.5zm6.5 3.5V7.2c0-.66.54-1.2 1.2-1.2h2.6c.66 0 1.2.54 1.2 1.2v8.3H11zm1.8-6.5v1.4h1.4V9h-1.4zm0 2.8v1.4h1.4v-1.4h-1.4z" />
      </svg>
    </span>
  );
}

/** Native macOS WeCom solid hot-contacts badge icon */
function HotContactsBadge({ active }: { active: boolean }) {
  return (
    <span
      className={`w-[24px] h-[24px] rounded-[5px] inline-flex items-center justify-center shrink-0 transition-colors ${
        active ? "bg-white text-[#2683F5]" : "bg-[#3B93F7] text-white"
      }`}
    >
      <Users className="w-[13.5px] h-[13.5px]" strokeWidth={2.2} />
    </span>
  );
}

/** Native WeCom solid blue folder icon for progressive org tree */
function WecomFolderIcon({ selected }: { selected: boolean }) {
  return (
    <svg
      viewBox="0 0 20 16"
      className={`w-[17px] h-[14px] shrink-0 transition-colors ${
        selected ? "text-white/90" : "text-[#338DF8]"
      }`}
      fill="currentColor"
      aria-hidden="true"
    >
      <path d="M1.8 1.5h5.25c.46 0 .9.2 1.2.55l1.15 1.35h8.8c.99 0 1.8.81 1.8 1.8v8.5c0 .99-.81 1.8-1.8 1.8H1.8c-.99 0-1.8-.81-1.8-1.8V3.3c0-.99.81-1.8 1.8-1.8z" />
    </svg>
  );
}

/** Native macOS solid small disclosure triangle */
function DisclosureTriangle({
  expanded,
  selected,
}: {
  expanded: boolean;
  selected: boolean;
}) {
  return (
    <svg
      viewBox="0 0 8 8"
      className={`w-[7px] h-[7px] transition-transform duration-150 ${
        expanded ? "rotate-90" : ""
      } ${selected ? "text-white/95" : "text-[#8F959E]"}`}
      fill="currentColor"
      aria-hidden="true"
    >
      <path d="M1.8 1.1L6.6 4 1.8 6.9V1.1z" />
    </svg>
  );
}

function CopyableRow({
  icon,
  label,
  value,
  mono = false,
}: {
  icon: React.ReactNode;
  label: string;
  value: string;
  mono?: boolean;
}) {
  const [copied, setCopied] = useState(false);

  const onCopy = () => {
    if (!value) return;
    void navigator.clipboard?.writeText(value).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    });
  };

  return (
    <div className="group flex items-start gap-2.5 py-2 px-2.5 rounded-lg hover:bg-[#F7F8FA] transition-colors">
      <div className="mt-0.5 text-[#8F959E] shrink-0">{icon}</div>
      <div className="flex-1 min-w-0">
        <div className="text-[11px] text-[#8F959E] leading-tight mb-0.5">{label}</div>
        <div
          className={`text-[13px] text-[#1F2329] break-all leading-snug select-text ${
            mono ? "font-mono text-[12.5px]" : ""
          }`}
        >
          {value}
        </div>
      </div>
      <button
        type="button"
        onClick={onCopy}
        title={`复制${label}`}
        className={`shrink-0 mt-1 inline-flex items-center gap-1 px-1.5 py-1 rounded text-[11px] transition-all cursor-pointer ${
          copied
            ? "text-[#059669] bg-[#ECFDF5] opacity-100"
            : "text-[#8F959E] hover:text-[#2683F5] hover:bg-[#EDF5FF] opacity-0 group-hover:opacity-100 focus:opacity-100"
        }`}
      >
        {copied ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
        {copied && <span>已复制</span>}
      </button>
    </div>
  );
}

/** Compact colleague list row for Hot Contacts & Search results inside Column 2 */
function CompactContactRow({
  contact,
  selected,
  onClick,
  onJumpToChat,
}: {
  contact: ContactItem;
  selected: boolean;
  onClick: () => void;
  onJumpToChat: (convLid: string) => void;
}) {
  return (
    <div
      role="button"
      tabIndex={0}
      onClick={onClick}
      onKeyDown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          onClick();
        }
      }}
      className={`group flex items-center gap-2.5 px-2.5 py-2 rounded-[7px] transition-colors cursor-pointer select-none ${
        selected
          ? "bg-[#2683F5] text-white"
          : "hover:bg-[#F2F4F8] text-[#1F2329]"
      }`}
    >
      <Avatar
        name={contact.name}
        avatarUrl={contact.avatarUrl}
        size={34}
        className="rounded-[5px]"
      />
      <div className="flex-1 min-w-0">
        <div className="flex items-center gap-1.5 min-w-0">
          <span
            className={`text-[13.5px] font-medium truncate ${
              selected ? "text-white" : "text-[#1F2329]"
            }`}
          >
            {contact.name || `用户 ${contact.uid}`}
          </span>
          {contact.remark && contact.remark !== contact.name && (
            <span
              className={`text-[11px] truncate max-w-[90px] ${
                selected ? "text-white/80" : "text-[#646A73]"
              }`}
            >
              ({contact.remark})
            </span>
          )}
          {contact.workStatus && (
            <span
              className={`inline-flex items-center gap-1 px-1.5 py-[0.5px] rounded-full text-[10px] font-medium border shrink-0 max-w-[84px] truncate ${
                selected
                  ? "bg-white/20 text-white border-white/25"
                  : workStatusPillClass(contact.workStatus)
              }`}
              title={contact.workStatus}
            >
              <span className="truncate">{contact.workStatus}</span>
            </span>
          )}
        </div>
        <div
          className={`flex items-center gap-1.5 mt-0.5 text-[11.5px] min-w-0 ${
            selected ? "text-white/80" : "text-[#8F959E]"
          }`}
        >
          {contact.job && <span className="truncate max-w-[120px]">{contact.job}</span>}
          {contact.job && contact.deptShort && <span className="opacity-50">·</span>}
          {contact.deptShort && (
            <span className="truncate" title={contact.deptPath || contact.deptShort}>
              {contact.deptShort}
            </span>
          )}
          {!contact.job && !contact.deptShort && contact.acctId && (
            <span className="truncate font-mono text-[11px]">{contact.acctId}</span>
          )}
        </div>
      </div>

      {hasId(contact.dmConvLid) && (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onJumpToChat(contact.dmConvLid!);
          }}
          title="直达私聊记录"
          className={`shrink-0 inline-flex items-center gap-1 px-1.5 py-1 rounded-[5px] text-[11px] font-medium transition-all cursor-pointer ${
            selected
              ? "bg-white/20 text-white hover:bg-white/30"
              : "opacity-0 group-hover:opacity-100 focus:opacity-100 bg-[#EDF5FF] text-[#2683F5] hover:bg-[#DCEBFF]"
          }`}
        >
          <MessageSquare className="w-3 h-3" />
          <span>私聊</span>
        </button>
      )}
    </div>
  );
}

export function ContactsView({ onJumpToChat, onSelectUser }: ContactsViewProps) {
  // Priority: Organization Architecture FIRST, Hot Contacts SECOND
  const [mode, setMode] = useState<ContactsMode>("org");
  const [searchInput, setSearchInput] = useState("");
  const [searchQuery, setSearchQuery] = useState("");

  // Progressive Organization Tree state
  const [rootDepts, setRootDepts] = useState<DeptNode[]>([]);
  const [rootLoading, setRootLoading] = useState(true);
  const [orgCache, setOrgCache] = useState<Record<string, OrgChildrenResp>>({});
  const orgCacheRef = useRef<Record<string, OrgChildrenResp>>({});
  const [expandedDepts, setExpandedDepts] = useState<Set<string>>(() => new Set());
  const expandedDeptsRef = useRef<Set<string>>(expandedDepts);
  const [loadingDepts, setLoadingDepts] = useState<Set<string>>(() => new Set());
  const [memberLimits, setMemberLimits] = useState<Record<string, number>>({});
  const [selectedDept, setSelectedDept] = useState<DeptNode | null>(null);
  const [copiedDeptHeaderPath, setCopiedDeptHeaderPath] = useState(false);

  // Hot contacts state
  const [hotContacts, setHotContacts] = useState<ContactItem[]>([]);
  const [hotLoading, setHotLoading] = useState(true);
  const [hotDeptFilter, setHotDeptFilter] = useState<string>("all");
  const [hotOnlyWithDm, setHotOnlyWithDm] = useState(false);

  // Search state
  const [searchRes, setSearchRes] = useState<ContactSearchResp | null>(null);
  const [searchLoading, setSearchLoading] = useState(false);

  // Selected colleague profile state
  const [selectedUid, setSelectedUid] = useState<string>("");
  const [profile, setProfile] = useState<UserProfile | null>(null);
  const [profileLoading, setProfileLoading] = useState(false);
  const [profileError, setProfileError] = useState("");
  const [copiedDeptIdx, setCopiedDeptIdx] = useState<number | null>(null);

  // Refs for smooth scroll-into-view when jumping to a searched department & async race guards
  const deptRowRefs = useRef<Record<string, HTMLDivElement | null>>({});
  const mountedRef = useRef(true);
  const hotSeqRef = useRef(0);
  const searchSeqRef = useRef(0);
  const expandDeptSeqRef = useRef(0);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    orgCacheRef.current = orgCache;
  }, [orgCache]);

  useEffect(() => {
    expandedDeptsRef.current = expandedDepts;
  }, [expandedDepts]);

  const singleRootDept = rootDepts.length === 1 ? rootDepts[0] : null;
  const orgEntryTitle = singleRootDept?.name || "组织架构";

  const fetchOrgNode = useCallback(async (deptRid: string, force = false): Promise<OrgChildrenResp> => {
    if (!force && orgCacheRef.current[deptRid]) {
      return orgCacheRef.current[deptRid];
    }
    setLoadingDepts((prev) => {
      const next = new Set(prev);
      next.add(deptRid);
      return next;
    });
    try {
      const resp = await NativeService.getOrgChildren(deptRid);
      setOrgCache((prev) => {
        const next = { ...prev, [deptRid]: resp };
        orgCacheRef.current = next;
        return next;
      });
      return resp;
    } catch {
      return { breadcrumbs: [], departments: [], members: [] };
    } finally {
      setLoadingDepts((prev) => {
        const next = new Set(prev);
        next.delete(deptRid);
        return next;
      });
    }
  }, []);

  const loadOrgRoot = useCallback(
    async (force = false) => {
      if (!force) setRootLoading(true);
      try {
        const rootResp = await NativeService.getOrgChildren("");
        const roots = rootResp.departments || [];
        setRootDepts(roots);
        if (roots.length === 1) {
          const r = roots[0];
          await fetchOrgNode(r.rid, force);
          setSelectedDept((prev) => prev ?? r);
        }
      } catch {
        setRootDepts([]);
      } finally {
        setRootLoading(false);
      }
    },
    [fetchOrgNode]
  );

  const loadHotContacts = useCallback(async (silent = false) => {
    const seq = ++hotSeqRef.current;
    if (!silent) setHotLoading(true);
    try {
      const items = await NativeService.getHotContacts(80);
      if (!mountedRef.current || seq !== hotSeqRef.current) return;
      setHotContacts(items || []);
    } catch {
      if (!mountedRef.current || seq !== hotSeqRef.current) return;
      if (!silent) setHotContacts([]);
    } finally {
      if (!silent && mountedRef.current && seq === hotSeqRef.current) {
        setHotLoading(false);
      }
    }
  }, []);

  // Initial parallel load: Org Tree root (priority) + Hot Contacts (ready for instant switch)
  useEffect(() => {
    void loadOrgRoot(false);
    void loadHotContacts(false);
  }, [loadOrgRoot, loadHotContacts]);

  // Subscribe to live DB refreshes (preserve user's expanded branches cleanly)
  useEffect(() => {
    return events.liveUpdated.on((payload) => {
      if (payload.changedDbs?.some((db) => /session|info/i.test(db))) {
        void loadHotContacts(true);
        void loadOrgRoot(true);
        for (const rid of expandedDeptsRef.current) {
          void fetchOrgNode(rid, true);
        }
      }
    });
  }, [loadHotContacts, loadOrgRoot, fetchOrgNode]);

  // Debounced search (180ms)
  useEffect(() => {
    const trimmed = searchInput.trim();
    const seq = ++searchSeqRef.current;
    if (!trimmed) {
      setSearchQuery("");
      setSearchRes(null);
      setSearchLoading(false);
      return;
    }
    setSearchLoading(true);
    let canceled = false;
    const timer = window.setTimeout(() => {
      if (canceled || seq !== searchSeqRef.current) return;
      setSearchQuery(trimmed);
      void NativeService.searchContacts(trimmed, 50)
        .then((res) => {
          if (canceled || seq !== searchSeqRef.current) return;
          setSearchRes(res);
        })
        .catch(() => {
          if (canceled || seq !== searchSeqRef.current) return;
          setSearchRes({ users: [], departments: [] });
        })
        .finally(() => {
          if (!canceled && seq === searchSeqRef.current) {
            setSearchLoading(false);
          }
        });
    }, 180);
    return () => {
      canceled = true;
      window.clearTimeout(timer);
    };
  }, [searchInput]);

  // Fetch full colleague profile whenever selectedUid changes
  useEffect(() => {
    if (!hasId(selectedUid)) {
      setProfile(null);
      setProfileError("");
      setProfileLoading(false);
      return;
    }
    let canceled = false;
    setProfileLoading(true);
    setProfileError("");
    void NativeService.getUserProfile(selectedUid)
      .then((p) => {
        if (!canceled) setProfile(p);
      })
      .catch((err) => {
        if (!canceled) {
          setProfile(null);
          setProfileError(err instanceof Error ? err.message : "加载联系人名片失败");
        }
      })
      .finally(() => {
        if (!canceled) setProfileLoading(false);
      });
    return () => {
      canceled = true;
    };
  }, [selectedUid]);

  const isSearching = searchInput.trim().length > 0;

  // Derive top departments among hot contacts for sidebar filtering in Hot mode
  const hotDeptBuckets = useMemo(() => {
    const map = new Map<string, number>();
    for (const c of hotContacts) {
      const key = c.deptShort?.trim() || "未分类部门";
      map.set(key, (map.get(key) || 0) + 1);
    }
    return Array.from(map.entries())
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0], "zh-Hans-CN"))
      .slice(0, 24);
  }, [hotContacts]);

  const filteredHotContacts = useMemo(() => {
    return hotContacts.filter((c) => {
      if (hotOnlyWithDm && !hasId(c.dmConvLid)) return false;
      if (hotDeptFilter !== "all") {
        const key = c.deptShort?.trim() || "未分类部门";
        if (key !== hotDeptFilter) return false;
      }
      return true;
    });
  }, [hotContacts, hotDeptFilter, hotOnlyWithDm]);

  // Auto-select first hot contact when entering Hot mode with no colleague selected
  useEffect(() => {
    if (!isSearching && mode === "hot" && !hasId(selectedUid) && filteredHotContacts.length > 0) {
      setSelectedUid(filteredHotContacts[0].uid);
    }
  }, [isSearching, mode, selectedUid, filteredHotContacts]);

  // Toggle expand/collapse for a department triangle button
  const toggleDeptExpand = useCallback(
    (dept: DeptNode) => {
      const isExpanded = expandedDeptsRef.current.has(dept.rid);
      if (isExpanded) {
        setExpandedDepts((prev) => {
          const next = new Set(prev);
          next.delete(dept.rid);
          return next;
        });
      } else {
        setExpandedDepts((prev) => {
          const next = new Set(prev);
          next.add(dept.rid);
          return next;
        });
        void fetchOrgNode(dept.rid);
      }
    },
    [fetchOrgNode]
  );

  // Clicking a department row selects it AND expands inline (or collapses if clicking already-selected expanded dept)
  const handleDeptRowClick = useCallback(
    (dept: DeptNode) => {
      expandDeptSeqRef.current += 1;
      const wasSelected = !hasId(selectedUid) && selectedDept?.rid === dept.rid;
      const isExpanded = expandedDeptsRef.current.has(dept.rid);
      setSelectedUid("");
      setSelectedDept(dept);

      if (wasSelected && isExpanded) {
        setExpandedDepts((prev) => {
          const next = new Set(prev);
          next.delete(dept.rid);
          return next;
        });
      } else {
        setExpandedDepts((prev) => {
          const next = new Set(prev);
          next.add(dept.rid);
          return next;
        });
        void fetchOrgNode(dept.rid);
      }
    },
    [selectedUid, selectedDept, fetchOrgNode]
  );

  // Jump straight to any department (from search result or Column 3 breadcrumb), expanding all ancestors
  const expandAndSelectDepartment = useCallback(
    async (dept: DeptNode) => {
      const seq = ++expandDeptSeqRef.current;
      setSearchInput("");
      setSearchQuery("");
      setSearchRes(null);
      setMode("org");
      setSelectedUid("");
      setSelectedDept(dept);

      const resp = await fetchOrgNode(dept.rid);
      if (!mountedRef.current || seq !== expandDeptSeqRef.current) return;
      const crumbs = resp.breadcrumbs ?? [];

      // Fetch any uncached ancestor nodes in parallel so the full progressive chain renders immediately
      const ancestorRids = crumbs
        .map((c) => c.rid)
        .filter((rid) => hasId(rid) && rid !== dept.rid);
      await Promise.all(ancestorRids.map((rid) => fetchOrgNode(rid)));
      if (!mountedRef.current || seq !== expandDeptSeqRef.current) return;

      setExpandedDepts((prev) => {
        const next = new Set(prev);
        for (const c of crumbs) {
          if (hasId(c.rid) && (!singleRootDept || c.rid !== singleRootDept.rid)) {
            next.add(c.rid);
          }
        }
        if (!singleRootDept || dept.rid !== singleRootDept.rid) {
          next.add(dept.rid);
        }
        return next;
      });

      if (resp.parentDept) {
        setSelectedDept(resp.parentDept);
      }

      window.requestAnimationFrame(() => {
        if (!mountedRef.current || seq !== expandDeptSeqRef.current) return;
        const el = deptRowRefs.current[dept.rid];
        el?.scrollIntoView({ block: "center", behavior: "smooth" });
      });
    },
    [fetchOrgNode, singleRootDept]
  );

  const handleCollapseAll = () => {
    setExpandedDepts(new Set());
  };

  const copyDeptPath = (path: string, idx: number) => {
    void navigator.clipboard?.writeText(path).then(() => {
      setCopiedDeptIdx(idx);
      window.setTimeout(() => setCopiedDeptIdx(null), 1500);
    });
  };

  const copySelectedDeptPath = (path: string) => {
    void navigator.clipboard?.writeText(path).then(() => {
      setCopiedDeptHeaderPath(true);
      window.setTimeout(() => setCopiedDeptHeaderPath(false), 1500);
    });
  };

  // Top-level org children displayed in Column 2
  const topLevelOrgResp = singleRootDept ? orgCache[singleRootDept.rid] : undefined;
  const topLevelDepts: DeptNode[] = singleRootDept
    ? topLevelOrgResp?.departments ?? []
    : rootDepts;
  const topLevelMembers: ContactItem[] = singleRootDept
    ? topLevelOrgResp?.members ?? []
    : [];

  // Details for the currently selected department in Column 3
  const selectedDeptCache = selectedDept ? orgCache[selectedDept.rid] : undefined;
  const selectedDeptBreadcrumbs = useMemo(() => {
    if (!selectedDept) return [];
    const crumbs = selectedDeptCache?.breadcrumbs ?? [];
    if (crumbs.length > 1) {
      return crumbs.slice(0, -1);
    }
    return [];
  }, [selectedDept, selectedDeptCache]);

  const workspaceHeaderTitle = useMemo(() => {
    if (isSearching) {
      return `搜索 “${searchQuery || searchInput.trim()}”`;
    }
    if (mode === "hot") {
      return hotDeptFilter === "all" ? "常用联系人" : hotDeptFilter;
    }
    return orgEntryTitle;
  }, [isSearching, searchQuery, searchInput, mode, hotDeptFilter, orgEntryTitle]);

  // Recursive inline progressive tree renderer (Column 2, Org mode)
  const renderDeptBranch = (dept: DeptNode, depth: number): React.ReactNode => {
    const cached = orgCache[dept.rid];
    const isExpanded = expandedDepts.has(dept.rid);
    const isLoading = loadingDepts.has(dept.rid);
    const isSelected = !hasId(selectedUid) && selectedDept?.rid === dept.rid;

    const knownEmpty =
      cached !== undefined && cached.departments.length === 0 && cached.members.length === 0;
    const canExpand = !knownEmpty && (dept.hasChild || dept.userCount > 0 || cached === undefined);

    const rowPaddingLeft = 10 + depth * 18;
    const memberPaddingLeft = 10 + (depth + 1) * 18 + 4;
    const visibleMemberCount = memberLimits[dept.rid] ?? INITIAL_VISIBLE_MEMBERS;

    return (
      <div key={dept.rid}>
        <div
          ref={(el) => {
            deptRowRefs.current[dept.rid] = el;
          }}
          role="button"
          tabIndex={0}
          onClick={() => handleDeptRowClick(dept)}
          onKeyDown={(e) => {
            if (e.key === "Enter" || e.key === " ") {
              e.preventDefault();
              handleDeptRowClick(dept);
            } else if (e.key === "ArrowRight" && !isExpanded && canExpand) {
              e.preventDefault();
              toggleDeptExpand(dept);
            } else if (e.key === "ArrowLeft" && isExpanded) {
              e.preventDefault();
              toggleDeptExpand(dept);
            }
          }}
          style={{ paddingLeft: `${rowPaddingLeft}px` }}
          className={`group flex items-center gap-1.5 pr-2.5 h-[34px] mx-1.5 rounded-[6px] transition-colors cursor-pointer select-none ${
            isSelected
              ? "bg-[#2683F5] text-white"
              : "text-[#1F2329] hover:bg-[#F2F4F8]"
          }`}
          title={dept.fullPath || dept.name}
        >
          <button
            type="button"
            tabIndex={-1}
            aria-label={isExpanded ? "收起部门" : "展开部门"}
            onClick={(e) => {
              e.stopPropagation();
              if (canExpand) toggleDeptExpand(dept);
            }}
            className={`w-[16px] h-[16px] inline-flex items-center justify-center shrink-0 rounded transition-opacity ${
              canExpand ? "cursor-pointer" : "opacity-0 pointer-events-none"
            }`}
          >
            {isLoading ? (
              <Loader2
                className={`w-3 h-3 animate-spin ${
                  isSelected ? "text-white" : "text-[#2683F5]"
                }`}
              />
            ) : (
              <DisclosureTriangle expanded={isExpanded} selected={isSelected} />
            )}
          </button>

          <WecomFolderIcon selected={isSelected} />

          <span
            className={`flex-1 text-[13.5px] leading-none truncate ml-0.5 ${
              isSelected ? "text-white font-medium" : "text-[#1F2329]"
            }`}
          >
            {dept.name}
          </span>

          {dept.userCount > 0 && (
            <span
              className={`text-[11px] tabular-nums shrink-0 ${
                isSelected
                  ? "text-white/80"
                  : "text-[#A0A8B3] opacity-0 group-hover:opacity-100 transition-opacity"
              }`}
            >
              {dept.userCount}
            </span>
          )}
        </div>

        {/* Expanded Progressive Children: Direct Members FIRST, then Sub-Departments (native WeCom order) */}
        {isExpanded && (
          <div>
            {isLoading && !cached ? (
              <div
                style={{ paddingLeft: `${memberPaddingLeft}px` }}
                className="flex items-center gap-1.5 h-[30px] text-[12px] text-[#8F959E]"
              >
                <Loader2 className="w-3 h-3 animate-spin text-[#2683F5]" />
                <span>加载中...</span>
              </div>
            ) : (
              <>
                {cached && cached.members.length > 0 && (
                  <div>
                    {cached.members.slice(0, visibleMemberCount).map((m) => {
                      const mSelected = selectedUid === m.uid;
                      return (
                        <div
                          key={`${dept.rid}-u-${m.uid}`}
                          role="button"
                          tabIndex={0}
                          onClick={() => {
                            setSelectedDept(dept);
                            setSelectedUid(m.uid);
                          }}
                          onKeyDown={(e) => {
                            if (e.key === "Enter" || e.key === " ") {
                              e.preventDefault();
                              setSelectedDept(dept);
                              setSelectedUid(m.uid);
                            }
                          }}
                          style={{ paddingLeft: `${memberPaddingLeft}px` }}
                          className={`group flex items-center gap-2 pr-2.5 h-[36px] mx-1.5 rounded-[6px] transition-colors cursor-pointer select-none ${
                            mSelected
                              ? "bg-[#2683F5] text-white"
                              : "text-[#1F2329] hover:bg-[#F2F4F8]"
                          }`}
                          title={m.job ? `${m.name} · ${m.job}` : m.name}
                        >
                          <Avatar
                            name={m.name}
                            avatarUrl={m.avatarUrl}
                            size={24}
                            className="rounded-[4px]"
                          />
                          <span
                            className={`text-[13.5px] leading-none truncate ${
                              mSelected ? "text-white font-medium" : "text-[#1F2329]"
                            }`}
                          >
                            {m.name || `用户 ${m.uid}`}
                          </span>
                          {m.workStatus && (
                            <span
                              className={`text-[10px] px-1.5 py-[1px] rounded-full truncate max-w-[74px] shrink-0 ${
                                mSelected
                                  ? "bg-white/20 text-white"
                                  : "bg-[#F2F4F7] text-[#646A73]"
                              }`}
                              title={m.workStatus}
                            >
                              {m.workStatus}
                            </span>
                          )}
                          {hasId(m.dmConvLid) && (
                            <span
                              title="有私聊记录"
                              className={`ml-auto w-1.5 h-1.5 rounded-full shrink-0 ${
                                mSelected
                                  ? "bg-white/80"
                                  : "bg-[#2683F5]/45 opacity-0 group-hover:opacity-100 transition-opacity"
                              }`}
                            />
                          )}
                        </div>
                      );
                    })}
                    {cached.members.length > visibleMemberCount && (
                      <button
                        type="button"
                        onClick={() =>
                          setMemberLimits((prev) => ({
                            ...prev,
                            [dept.rid]: visibleMemberCount + 200,
                          }))
                        }
                        style={{ paddingLeft: `${memberPaddingLeft}px` }}
                        className="w-full text-left h-[30px] text-[12px] text-[#2683F5] hover:underline cursor-pointer"
                      >
                        展开其余 {cached.members.length - visibleMemberCount} 位成员…
                      </button>
                    )}
                  </div>
                )}

                {cached &&
                  cached.departments.map((child) => renderDeptBranch(child, depth + 1))}
              </>
            )}
          </div>
        )}
      </div>
    );
  };

  return (
    <div className="flex-1 flex w-full h-full min-w-0 bg-white overflow-hidden">
      {/* Column 1: Left Directory Navigation Rail (Native WeCom 228px) */}
      <aside className="w-[228px] shrink-0 bg-[#F5F7FA] border-r border-[#E6EAF0] flex flex-col min-h-0">
        {/* Top Search Bar */}
        <div className="h-[52px] shrink-0 drag-region px-2.5 flex items-center">
          <div className="relative flex-1 no-drag">
            <Search className="w-3.5 h-3.5 text-[#8F959E] absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              type="text"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              placeholder="搜索姓名、部门、账号..."
              className="w-full h-[30px] pl-8 pr-7 rounded-[6px] bg-[#E8ECF2] focus:bg-white border border-transparent focus:border-[#2683F5] text-[12.5px] text-[#1F2329] placeholder:text-[#8F959E] outline-none transition-all"
            />
            {searchInput && (
              <button
                type="button"
                onClick={() => setSearchInput("")}
                aria-label="清空搜索"
                className="absolute right-2 top-1/2 -translate-y-1/2 text-[#8F959E] hover:text-[#1F2329] cursor-pointer"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            )}
          </div>
        </div>

        {/* Column 1 Body */}
        <div className="flex-1 overflow-y-auto thin-scroll px-2 pb-3">
          {isSearching ? (
            <div className="pt-1 space-y-2.5">
              <div className="flex items-center justify-between px-1.5 text-[11.5px] text-[#646A73]">
                <span>匹配部门 ({searchRes?.departments.length ?? 0})</span>
                {searchLoading && <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2683F5]" />}
              </div>
              {searchRes && searchRes.departments.length > 0 ? (
                <div className="space-y-1">
                  {searchRes.departments.map((dept) => (
                    <button
                      key={dept.rid}
                      type="button"
                      onClick={() => void expandAndSelectDepartment(dept)}
                      className="w-full text-left flex items-start gap-2 px-2 py-2 rounded-[7px] hover:bg-white hover:shadow-[0_1px_2px_rgba(15,23,42,0.05)] border border-transparent hover:border-[#E5E8EE] transition-all cursor-pointer"
                    >
                      <Folder className="w-3.5 h-3.5 text-[#338DF8] mt-0.5 shrink-0" />
                      <div className="flex-1 min-w-0">
                        <div className="text-[12.5px] font-medium text-[#1F2329] truncate">
                          {dept.name}
                        </div>
                        {dept.fullPath && dept.fullPath !== dept.name && (
                          <div className="text-[10.5px] text-[#8F959E] truncate mt-0.5">
                            {dept.fullPath}
                          </div>
                        )}
                      </div>
                      {dept.userCount > 0 && (
                        <span className="text-[10.5px] px-1.5 py-0.5 rounded bg-[#EDF5FF] text-[#2683F5] font-medium shrink-0">
                          {dept.userCount}
                        </span>
                      )}
                    </button>
                  ))}
                </div>
              ) : !searchLoading ? (
                <div className="px-2 py-4 text-[12px] text-[#8F959E] text-center">
                  未匹配到相关部门
                </div>
              ) : null}

              <div className="pt-2 border-t border-[#E6EAF0] px-1.5 text-[11px] leading-relaxed text-[#8F959E]">
                右侧已展示 {searchRes?.users.length ?? 0} 位匹配同事，点击部门将在组织树中定位展开。
              </div>
            </div>
          ) : (
            <div className="space-y-1">
              {/* Entry #1 (Priority): Corporate Organization Architecture */}
              <button
                type="button"
                onClick={() => {
                  setMode("org");
                  setSelectedUid("");
                  if (mode === "org" && singleRootDept) {
                    setSelectedDept(singleRootDept);
                  } else if (!selectedDept && singleRootDept) {
                    setSelectedDept(singleRootDept);
                  }
                }}
                className={`w-full flex items-center gap-2.5 px-2.5 h-[40px] rounded-[7px] transition-colors cursor-pointer select-none ${
                  mode === "org"
                    ? "bg-[#2683F5] text-white shadow-[0_1px_2px_rgba(38,131,245,0.2)]"
                    : "text-[#1F2329] hover:bg-[#E9ECF2]"
                }`}
              >
                <OrgEntryBadge active={mode === "org"} />
                <span className="flex-1 text-left text-[13.5px] font-medium truncate">
                  {orgEntryTitle}
                </span>
                <ChevronRight
                  className={`w-3.5 h-3.5 shrink-0 ${
                    mode === "org" ? "text-white/80" : "text-[#B4BCC8]"
                  }`}
                />
              </button>

              {/* Entry #2: Hot Contacts */}
              <button
                type="button"
                onClick={() => setMode("hot")}
                className={`w-full flex items-center gap-2.5 px-2.5 h-[40px] rounded-[7px] transition-colors cursor-pointer select-none ${
                  mode === "hot"
                    ? "bg-[#2683F5] text-white shadow-[0_1px_2px_rgba(38,131,245,0.2)]"
                    : "text-[#1F2329] hover:bg-[#E9ECF2]"
                }`}
              >
                <HotContactsBadge active={mode === "hot"} />
                <span className="flex-1 text-left text-[13.5px] font-medium truncate">
                  常用联系人
                </span>
                {hotContacts.length > 0 && (
                  <span
                    className={`text-[11px] tabular-nums shrink-0 ${
                      mode === "hot" ? "text-white/85" : "text-[#8F959E]"
                    }`}
                  >
                    {hotContacts.length}
                  </span>
                )}
                <ChevronRight
                  className={`w-3.5 h-3.5 shrink-0 ${
                    mode === "hot" ? "text-white/80" : "text-[#B4BCC8]"
                  }`}
                />
              </button>

              {/* Preserved Department Filter & DM Toggle when browsing Hot Contacts */}
              {mode === "hot" && (
                <div className="pt-3 mt-2 border-t border-[#E6EAF0] space-y-1.5">
                  <div className="flex items-center justify-between px-1.5 py-0.5">
                    <span className="text-[11px] font-medium text-[#8F959E]">按部门筛选</span>
                    <label className="inline-flex items-center gap-1 text-[11px] text-[#646A73] cursor-pointer select-none">
                      <input
                        type="checkbox"
                        checked={hotOnlyWithDm}
                        onChange={(e) => setHotOnlyWithDm(e.target.checked)}
                        className="rounded border-[#C5CBD3] accent-[#2683F5]"
                      />
                      <span>仅看有私聊</span>
                    </label>
                  </div>

                  <button
                    type="button"
                    onClick={() => setHotDeptFilter("all")}
                    className={`w-full flex items-center justify-between px-2 py-1.5 rounded-[6px] text-[12px] transition-colors cursor-pointer ${
                      hotDeptFilter === "all"
                        ? "bg-[#E6F0FE] text-[#2683F5] font-medium"
                        : "text-[#4E5969] hover:bg-[#E9ECF2]"
                    }`}
                  >
                    <span className="flex items-center gap-1.5 truncate">
                      <Sparkles className="w-3 h-3 shrink-0" />
                      <span className="truncate">全部常用联系人</span>
                    </span>
                    <span className="text-[11px] opacity-75 tabular-nums">
                      {hotContacts.length}
                    </span>
                  </button>

                  <div className="space-y-0.5">
                    {hotDeptBuckets.map(([deptName, count]) => (
                      <button
                        key={deptName}
                        type="button"
                        onClick={() => setHotDeptFilter(deptName)}
                        className={`w-full flex items-center justify-between px-2 py-1.5 rounded-[6px] text-[12px] transition-colors cursor-pointer ${
                          hotDeptFilter === deptName
                            ? "bg-[#E6F0FE] text-[#2683F5] font-medium"
                            : "text-[#4E5969] hover:bg-[#E9ECF2]"
                        }`}
                      >
                        <span className="flex items-center gap-1.5 min-w-0">
                          <Building2 className="w-3 h-3 shrink-0 opacity-65" />
                          <span className="truncate">{deptName}</span>
                        </span>
                        <span className="text-[10.5px] text-[#8F959E] shrink-0 ml-1.5 tabular-nums">
                          {count}
                        </span>
                      </button>
                    ))}
                  </div>
                </div>
              )}
            </div>
          )}
        </div>
      </aside>

      {/* Right Workspace (Header + Column 2 Progressive Tree/List + Column 3 Detail Canvas) */}
      <main className="flex-1 flex flex-col min-w-0 bg-white overflow-hidden">
        {/* Unified Top Header spanning Column 2 & Column 3 (matches native macOS WeCom) */}
        <header className="h-[52px] shrink-0 drag-region px-5 border-b border-[#ECEEF2] flex items-center justify-between gap-3 bg-white">
          <div className="min-w-0 flex items-center gap-2.5">
            <h1
              className="text-[15.5px] font-semibold text-[#1F2329] truncate"
              title={workspaceHeaderTitle}
            >
              {workspaceHeaderTitle}
            </h1>
            {isSearching && (
              <span className="text-[11.5px] px-2 py-0.5 rounded-full bg-[#EDF5FF] text-[#2683F5] shrink-0">
                {searchRes?.users.length ?? 0} 位同事
              </span>
            )}
            {!isSearching && mode === "hot" && (
              <span className="text-[11.5px] px-2 py-0.5 rounded-full bg-[#F2F4F7] text-[#646A73] shrink-0 tabular-nums">
                {filteredHotContacts.length} 人
              </span>
            )}
          </div>

          {!isSearching && mode === "org" && expandedDepts.size > 0 && (
            <button
              type="button"
              onClick={handleCollapseAll}
              title="折叠所有已展开的部门"
              className="no-drag inline-flex items-center gap-1 px-2 py-1 rounded-[6px] text-[12px] text-[#646A73] hover:text-[#1F2329] hover:bg-[#F2F4F7] transition-colors cursor-pointer"
            >
              <ChevronsDownUp className="w-3.5 h-3.5" />
              <span>全部收起</span>
            </button>
          )}
        </header>

        {/* Progressive Split Below Header */}
        <div className="flex-1 flex min-h-0 overflow-hidden">
          {/* Column 2: Progressive Indented Org Tree OR Hot Contacts / Search List */}
          <section className="w-[292px] xl:w-[314px] shrink-0 border-r border-[#ECEEF2] bg-white overflow-y-auto thin-scroll py-2">
            {isSearching ? (
              searchLoading ? (
                <div className="h-full flex flex-col items-center justify-center text-[#8F959E] gap-2">
                  <Loader2 className="w-4 h-4 animate-spin text-[#2683F5]" />
                  <span className="text-[12px]">正在搜索同事...</span>
                </div>
              ) : searchRes && searchRes.users.length > 0 ? (
                <div className="px-1.5 space-y-0.5">
                  {searchRes.users.map((c) => (
                    <CompactContactRow
                      key={c.uid}
                      contact={c}
                      selected={selectedUid === c.uid}
                      onClick={() => setSelectedUid(c.uid)}
                      onJumpToChat={(convLid) => onJumpToChat(convLid)}
                    />
                  ))}
                </div>
              ) : (
                <div className="h-full flex flex-col items-center justify-center text-center px-6 text-[#8F959E]">
                  <Users className="w-7 h-7 mb-2 opacity-40" />
                  <div className="text-[13px] text-[#646A73]">未找到匹配的同事</div>
                  <p className="text-[11.5px] mt-1">试试输入姓名、账号、手机号或邮箱</p>
                </div>
              )
            ) : mode === "org" ? (
              rootLoading ? (
                <div className="h-full flex flex-col items-center justify-center text-[#8F959E] gap-2">
                  <Loader2 className="w-4 h-4 animate-spin text-[#2683F5]" />
                  <span className="text-[12px]">正在加载组织架构...</span>
                </div>
              ) : topLevelDepts.length > 0 || topLevelMembers.length > 0 ? (
                <div className="space-y-[1px]">
                  {/* Root-level direct members if any */}
                  {topLevelMembers.map((m) => {
                    const mSelected = selectedUid === m.uid;
                    return (
                      <div
                        key={`root-u-${m.uid}`}
                        role="button"
                        tabIndex={0}
                        onClick={() => setSelectedUid(m.uid)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" || e.key === " ") {
                            e.preventDefault();
                            setSelectedUid(m.uid);
                          }
                        }}
                        className={`flex items-center gap-2 pl-[28px] pr-2.5 h-[36px] mx-1.5 rounded-[6px] transition-colors cursor-pointer select-none ${
                          mSelected
                            ? "bg-[#2683F5] text-white"
                            : "text-[#1F2329] hover:bg-[#F2F4F8]"
                        }`}
                      >
                        <Avatar
                          name={m.name}
                          avatarUrl={m.avatarUrl}
                          size={24}
                          className="rounded-[4px]"
                        />
                        <span className="text-[13.5px] truncate">{m.name}</span>
                      </div>
                    );
                  })}

                  {/* Progressive expandable department tree */}
                  {topLevelDepts.map((dept) => renderDeptBranch(dept, 0))}
                </div>
              ) : (
                <div className="h-full flex flex-col items-center justify-center text-center px-6 text-[#8F959E]">
                  <Building2 className="w-7 h-7 mb-2 opacity-40" />
                  <div className="text-[13px] text-[#646A73]">暂无组织架构数据</div>
                </div>
              )
            ) : hotLoading ? (
              <div className="h-full flex flex-col items-center justify-center text-[#8F959E] gap-2">
                <Loader2 className="w-4 h-4 animate-spin text-[#2683F5]" />
                <span className="text-[12px]">正在读取常用联系人...</span>
              </div>
            ) : filteredHotContacts.length > 0 ? (
              <div className="px-1.5 space-y-0.5">
                {filteredHotContacts.map((c) => (
                  <CompactContactRow
                    key={c.uid}
                    contact={c}
                    selected={selectedUid === c.uid}
                    onClick={() => setSelectedUid(c.uid)}
                    onJumpToChat={(convLid) => onJumpToChat(convLid)}
                  />
                ))}
              </div>
            ) : (
              <div className="h-full flex flex-col items-center justify-center text-center px-6 text-[#8F959E]">
                <Users className="w-7 h-7 mb-2 opacity-40" />
                <div className="text-[13px] text-[#646A73]">暂无符合条件的常用联系人</div>
                <p className="text-[11.5px] mt-1">可取消左侧部门或私聊筛选条件</p>
              </div>
            )}
          </section>

          {/* Column 3: Right Detail Canvas (Full Colleague Profile Card OR Serene Native Department View) */}
          <section className="flex-1 min-w-0 bg-white flex flex-col min-h-0 overflow-hidden">
            {hasId(selectedUid) ? (
              profileLoading ? (
                <div className="flex-1 flex flex-col items-center justify-center gap-2 text-[#8F959E]">
                  <Loader2 className="w-5 h-5 animate-spin text-[#2683F5]" />
                  <span className="text-[12.5px]">正在加载联系人详情...</span>
                </div>
              ) : profileError || !profile ? (
                <div className="flex-1 flex flex-col items-center justify-center px-8 text-center">
                  <div className="text-[13.5px] text-[#646A73]">
                    {profileError || "无法读取该联系人名片"}
                  </div>
                </div>
              ) : (
                <div className="flex-1 overflow-y-auto thin-scroll">
                  <div className="max-w-[540px] mx-auto">
                    {/* Profile Hero Header */}
                    <div className="px-7 pt-6 pb-5 border-b border-[#ECEEF2]">
                      <div className="flex items-start gap-4">
                        <Avatar
                          name={profile.name}
                          avatarUrl={profile.avatarUrl}
                          size={62}
                          className="rounded-[10px]"
                        />
                        <div className="flex-1 min-w-0 pt-0.5">
                          <div className="flex items-center gap-2">
                            <h2 className="text-[18px] font-semibold text-[#1F2329] truncate select-text">
                              {profile.name}
                            </h2>
                            {profile.gender === 1 && (
                              <span className="text-[11px] px-1.5 py-[1px] rounded bg-[#EDF5FF] text-[#2683F5] font-medium shrink-0">
                                男
                              </span>
                            )}
                            {profile.gender === 2 && (
                              <span className="text-[11px] px-1.5 py-[1px] rounded bg-[#FFF0F6] text-[#D9468F] font-medium shrink-0">
                                女
                              </span>
                            )}
                            {onSelectUser && (
                              <button
                                type="button"
                                onClick={() => onSelectUser(profile.uid)}
                                title="在弹窗中打开名片"
                                className="ml-auto p-1.5 rounded-md text-[#8F959E] hover:text-[#2683F5] hover:bg-[#EDF5FF] transition-colors cursor-pointer shrink-0"
                              >
                                <ExternalLink className="w-3.5 h-3.5" />
                              </button>
                            )}
                          </div>

                          {(() => {
                            const cleanAlias =
                              profile.alias &&
                              !profile.alias.includes("@") &&
                              profile.alias !== profile.email
                                ? profile.alias
                                : "";
                            if (!profile.remark && !cleanAlias) return null;
                            return (
                              <div className="text-[12px] text-[#646A73] mt-0.5 truncate">
                                {profile.remark && <span>备注：{profile.remark}</span>}
                                {profile.remark && cleanAlias && (
                                  <span className="mx-1.5 text-[#D0D5DD]">·</span>
                                )}
                                {cleanAlias && <span>别名：{cleanAlias}</span>}
                              </div>
                            );
                          })()}

                          {profile.job && (
                            <div className="flex items-center gap-1.5 mt-1.5 text-[12.5px] text-[#4E5969]">
                              <Briefcase className="w-3.5 h-3.5 text-[#8F959E] shrink-0" />
                              <span className="truncate select-text">{profile.job}</span>
                            </div>
                          )}

                          {profile.workStatus?.text && (
                            <div className="mt-2">
                              <span
                                className={`inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-[11.5px] font-medium border ${workStatusPillClass(
                                  profile.workStatus.text
                                )}`}
                              >
                                <span className="w-1.5 h-1.5 rounded-full bg-current" />
                                <span>{profile.workStatus.text}</span>
                              </span>
                            </div>
                          )}
                        </div>
                      </div>

                      {/* Primary Action CTA + Interaction Stats */}
                      <div className="mt-5 flex items-center gap-2.5">
                        {hasId(profile.dmConvLid) ? (
                          <button
                            type="button"
                            onClick={() => onJumpToChat(profile.dmConvLid!)}
                            className="flex-1 h-[36px] rounded-[8px] bg-[#2683F5] hover:bg-[#1C73E0] active:bg-[#1664C4] text-white text-[13px] font-medium inline-flex items-center justify-center gap-1.5 shadow-[0_1px_3px_rgba(38,131,245,0.28)] transition-colors cursor-pointer"
                          >
                            <MessageSquare className="w-4 h-4" />
                            <span>查看聊天记录</span>
                          </button>
                        ) : (
                          <div className="flex-1 h-[36px] rounded-[8px] bg-[#F2F4F7] text-[#8F959E] text-[12.5px] inline-flex items-center justify-center gap-1.5 select-none">
                            <MessageSquare className="w-3.5 h-3.5" />
                            <span>暂无私聊会话记录</span>
                          </div>
                        )}
                      </div>

                      {/* Message interaction statistics strip */}
                      <div className="mt-3 px-3 py-2 rounded-lg bg-[#F7F8FA] border border-[#ECEEF2] flex items-center justify-between text-[12px]">
                        <span className="text-[#4E5969] font-medium">
                          共{" "}
                          <span className="text-[#2683F5] font-semibold">
                            {profile.messageStats.total.toLocaleString()}
                          </span>{" "}
                          条往来
                          <span className="text-[#8F959E] font-normal">
                            {" "}
                            · 我发 {profile.messageStats.sent.toLocaleString()} · 收到{" "}
                            {profile.messageStats.received.toLocaleString()}
                          </span>
                        </span>
                        {profile.messageStats.lastActiveText && (
                          <span
                            className="text-[11px] text-[#8F959E] shrink-0 ml-2"
                            title="最近互动时间"
                          >
                            {profile.messageStats.lastActiveText.slice(0, 10)}
                          </span>
                        )}
                      </div>
                    </div>

                    {/* Corporate Organization Chains */}
                    {profile.deptPaths && profile.deptPaths.length > 0 && (
                      <div className="px-7 py-4 border-b border-[#ECEEF2]">
                        <div className="text-[11.5px] font-semibold text-[#646A73] mb-2 flex items-center gap-1.5">
                          <Building2 className="w-3.5 h-3.5 text-[#2683F5]" />
                          <span>所属组织架构</span>
                        </div>
                        <div className="space-y-1.5">
                          {profile.deptPaths.map((path, idx) => (
                            <div
                              key={`${path}-${idx}`}
                              className="group flex items-start gap-2 px-2.5 py-2 rounded-lg bg-[#F7F8FA] border border-[#ECEEF2]"
                            >
                              <div className="flex-1 text-[12.5px] text-[#1F2329] leading-relaxed break-words select-text">
                                {path}
                              </div>
                              <button
                                type="button"
                                onClick={() => copyDeptPath(path, idx)}
                                title="复制部门路径"
                                className={`shrink-0 p-1 rounded transition-colors cursor-pointer ${
                                  copiedDeptIdx === idx
                                    ? "text-[#059669] bg-[#ECFDF5]"
                                    : "text-[#8F959E] hover:text-[#2683F5] hover:bg-white opacity-0 group-hover:opacity-100"
                                }`}
                              >
                                {copiedDeptIdx === idx ? (
                                  <Check className="w-3.5 h-3.5" />
                                ) : (
                                  <Copy className="w-3.5 h-3.5" />
                                )}
                              </button>
                            </div>
                          ))}
                        </div>
                      </div>
                    )}

                    {/* Contact Info & Enterprise Custom Fields */}
                    <div className="px-5 py-3.5 border-b border-[#ECEEF2]">
                      <div className="px-2 text-[11.5px] font-semibold text-[#646A73] mb-1">
                        企业通讯信息
                      </div>
                      <div className="space-y-0.5">
                        {profile.email && (
                          <CopyableRow
                            icon={<Mail className="w-4 h-4" />}
                            label="企业邮箱"
                            value={profile.email}
                            mono
                          />
                        )}
                        {profile.acctId && (
                          <CopyableRow
                            icon={<Hash className="w-4 h-4" />}
                            label="成员账号"
                            value={profile.acctId}
                            mono
                          />
                        )}
                        {profile.mobile && (
                          <CopyableRow
                            icon={<Smartphone className="w-4 h-4" />}
                            label="手机号码"
                            value={profile.mobile}
                            mono
                          />
                        )}
                        {profile.phone && (
                          <CopyableRow
                            icon={<Phone className="w-4 h-4" />}
                            label="办公座机"
                            value={profile.phone}
                            mono
                          />
                        )}
                        {(profile.customFields ?? []).map((cf, idx) =>
                          cf.value ? (
                            <CopyableRow
                              key={`${cf.fieldId || cf.label}-${idx}`}
                              icon={<Tag className="w-4 h-4" />}
                              label={cf.label || "扩展属性"}
                              value={cf.value}
                            />
                          ) : null
                        )}
                        {!profile.email &&
                          !profile.acctId &&
                          !profile.mobile &&
                          !profile.phone &&
                          (!profile.customFields || profile.customFields.length === 0) && (
                            <div className="px-2.5 py-2 text-[12px] text-[#8F959E]">
                              本地通讯录未记录其他联系方式
                            </div>
                          )}
                      </div>
                    </div>

                    {/* Shared Groups */}
                    <div className="px-7 py-4">
                      <div className="text-[11.5px] font-semibold text-[#646A73] mb-2.5 flex items-center justify-between">
                        <span className="flex items-center gap-1.5">
                          <Users className="w-3.5 h-3.5 text-[#2683F5]" />
                          <span>共同群聊</span>
                        </span>
                        <span className="text-[11px] font-normal text-[#8F959E]">
                          {profile.sharedGroups.length} 个
                        </span>
                      </div>

                      {profile.sharedGroups.length > 0 ? (
                        <div className="flex flex-wrap gap-1.5">
                          {profile.sharedGroups.map((g) => (
                            <button
                              key={g.lid}
                              type="button"
                              onClick={() => onJumpToChat(g.lid)}
                              title={`${g.title}（${g.memberCount}人 · ${g.messageCount}条消息）`}
                              className="group inline-flex items-center gap-1.5 max-w-full px-2.5 py-1.5 rounded-lg bg-[#F7F8FA] hover:bg-[#EDF5FF] border border-[#E5E8EE] hover:border-[#B6D6FE] text-left transition-all cursor-pointer"
                            >
                              <Avatar
                                name={g.title}
                                avatarUrl={g.avatarUrl}
                                memberAvatarUrls={g.memberAvatarUrls}
                                memberNames={g.memberNames}
                                isGroup
                                size={22}
                                className="rounded-[5px]"
                              />
                              <span className="text-[12px] text-[#1F2329] group-hover:text-[#2683F5] truncate max-w-[210px]">
                                {g.title}
                              </span>
                              <span className="text-[10.5px] text-[#8F959E] shrink-0">
                                {g.memberCount}人
                              </span>
                            </button>
                          ))}
                        </div>
                      ) : (
                        <div className="text-[12px] text-[#8F959E]">暂无共同群聊</div>
                      )}
                    </div>
                  </div>
                </div>
              )
            ) : !isSearching && mode === "org" && selectedDept ? (
              /* Serene Native macOS WeCom Department Overview */
              <div className="flex-1 flex flex-col items-center justify-center text-center px-10 select-none">
                {selectedDeptBreadcrumbs.length > 0 && (
                  <div className="flex items-center justify-center flex-wrap gap-1 text-[13.5px] text-[#646A73] mb-2 max-w-[520px]">
                    {selectedDeptBreadcrumbs.map((crumb, idx) => (
                      <span key={crumb.rid} className="inline-flex items-center gap-1">
                        {idx > 0 && <ChevronRight className="w-3.5 h-3.5 text-[#C5CBD3]" />}
                        <button
                          type="button"
                          onClick={() => void expandAndSelectDepartment(crumb)}
                          className="hover:text-[#2683F5] transition-colors cursor-pointer"
                        >
                          {crumb.name}
                        </button>
                      </span>
                    ))}
                  </div>
                )}

                <h2 className="text-[22px] font-semibold text-[#1F2329] tracking-tight select-text">
                  {selectedDept.name}
                </h2>

                <div className="mt-3 flex items-center justify-center flex-wrap gap-x-3 gap-y-1 text-[12.5px] text-[#8F959E]">
                  {selectedDeptCache && (
                    <>
                      {selectedDeptCache.members.length > 0 && (
                        <span>直属成员 {selectedDeptCache.members.length} 人</span>
                      )}
                      {selectedDeptCache.departments.length > 0 && (
                        <span>下级部门 {selectedDeptCache.departments.length} 个</span>
                      )}
                    </>
                  )}
                  {selectedDept.userCount > 0 && (
                    <span>部门共 {selectedDept.userCount.toLocaleString()} 人</span>
                  )}
                </div>

                {selectedDept.fullPath && selectedDept.fullPath !== selectedDept.name && (
                  <button
                    type="button"
                    onClick={() => copySelectedDeptPath(selectedDept.fullPath)}
                    className="mt-5 inline-flex items-center gap-1.5 px-3 py-1 rounded-full bg-[#F5F7FA] hover:bg-[#EDF5FF] text-[11.5px] text-[#646A73] hover:text-[#2683F5] transition-colors cursor-pointer"
                    title="复制完整组织路径"
                  >
                    {copiedDeptHeaderPath ? (
                      <>
                        <Check className="w-3 h-3 text-[#059669]" />
                        <span className="text-[#059669]">已复制组织路径</span>
                      </>
                    ) : (
                      <>
                        <Copy className="w-3 h-3 opacity-70" />
                        <span>复制组织路径</span>
                      </>
                    )}
                  </button>
                )}
              </div>
            ) : (
              <div className="flex-1 flex flex-col items-center justify-center text-center px-8 text-[#8F959E]">
                <div className="w-12 h-12 rounded-2xl bg-[#F5F7FA] flex items-center justify-center mb-3">
                  <User className="w-5 h-5 text-[#A0A8B3]" />
                </div>
                <div className="text-[13.5px] font-medium text-[#646A73]">选择同事查看完整名片</div>
                <p className="text-[12px] text-[#8F959E] mt-1">
                  可查看完整企业组织链路、职务、联系方式、往来消息统计及共同群聊
                </p>
              </div>
            )}
          </section>
        </div>
      </main>
    </div>
  );
}
