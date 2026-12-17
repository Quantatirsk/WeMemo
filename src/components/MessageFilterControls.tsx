import { useEffect, useMemo, useRef, useState } from "react";
import { Calendar, Check, Search, User, X } from "lucide-react";

import type { SenderOption } from "../mygo";

export interface DateYmdValue {
  year: number;  // 0 = any
  month: number; // 0 = any (1..12)
  day: number;   // 0 = any (1..31)
}

export const EMPTY_DATE_YMD: DateYmdValue = { year: 0, month: 0, day: 0 };

export function hasDateYmd(v: DateYmdValue): boolean {
  return v.year > 0 || v.month > 0 || v.day > 0;
}

export function formatDateYmdLabel(v: DateYmdValue): string {
  if (v.year > 0 && v.month > 0 && v.day > 0) {
    return `${v.year}-${String(v.month).padStart(2, "0")}-${String(v.day).padStart(2, "0")}`;
  }
  if (v.year > 0 && v.month > 0) {
    return `${v.year}年${v.month}月`;
  }
  if (v.year > 0) {
    return `${v.year}年`;
  }
  if (v.month > 0 && v.day > 0) {
    return `${v.month}月${v.day}日`;
  }
  if (v.month > 0) {
    return `${v.month}月`;
  }
  if (v.day > 0) {
    return `${v.day}日`;
  }
  return "日期";
}

function daysInMonth(year: number, month: number): number {
  if (month < 1 || month > 12) return 31;
  const y = year > 0 ? year : 2024;
  return new Date(y, month, 0).getDate();
}

function useClickOutside(ref: React.RefObject<HTMLElement | null>, open: boolean, onClose: () => void) {
  useEffect(() => {
    if (!open) return;
    const onPointerDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) {
        onClose();
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [ref, open, onClose]);
}

export type DateYmdPickerProps =
  | {
      years: number[];
      value: DateYmdValue;
      year?: undefined;
      month?: undefined;
      day?: undefined;
      onChange: (next: DateYmdValue) => void;
      align?: "left" | "right";
      compact?: boolean;
    }
  | {
      years: number[];
      value?: undefined;
      year: number;
      month: number;
      day: number;
      onChange: (year: number, month: number, day: number) => void;
      align?: "left" | "right";
      compact?: boolean;
    };

export function DateYmdPicker(props: DateYmdPickerProps) {
  const { years, align = "right", compact = false } = props;
  const value: DateYmdValue =
    props.value !== undefined
      ? props.value
      : { year: props.year, month: props.month, day: props.day };

  const emitChange = (next: DateYmdValue) => {
    if (props.value !== undefined) {
      props.onChange(next);
    } else {
      props.onChange(next.year, next.month, next.day);
    }
  };

  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  useClickOutside(rootRef, open, () => setOpen(false));

  const yearChoices = useMemo(() => {
    if (years.length > 0) return years;
    const cur = new Date().getFullYear();
    return [cur, cur - 1, cur - 2];
  }, [years]);

  const active = hasDateYmd(value);
  const maxDay = daysInMonth(value.year, value.month);
  const label = formatDateYmdLabel(value);

  const pickYear = (y: number) => {
    if (y === 0) {
      emitChange({ year: 0, month: 0, day: 0 });
      return;
    }
    const clampedDay = value.day > 0 ? Math.min(value.day, daysInMonth(y, value.month)) : 0;
    emitChange({ year: y, month: value.month, day: clampedDay });
  };

  const pickMonth = (m: number) => {
    if (m === 0) {
      emitChange({ year: value.year, month: 0, day: 0 });
      return;
    }
    const y = value.year > 0 ? value.year : yearChoices[0] || new Date().getFullYear();
    const clampedDay = value.day > 0 ? Math.min(value.day, daysInMonth(y, m)) : 0;
    emitChange({ year: y, month: m, day: clampedDay });
  };

  const pickDay = (d: number) => {
    const y = value.year > 0 ? value.year : yearChoices[0] || new Date().getFullYear();
    const m = value.month > 0 ? value.month : 1;
    emitChange({ year: y, month: m, day: d });
    if (d > 0) setOpen(false);
  };

  return (
    <div ref={rootRef} className="relative">
      <div
        className={`inline-flex items-center rounded-[6px] border transition ${
          active
            ? "bg-[#eef5ff] border-[#b7d6fb] text-[#1a6fd8]"
            : "bg-[#f2f3f5] border-transparent text-[#5c6470] hover:bg-[#e8eaee] hover:text-[#1f2329]"
        }`}
      >
        <button
          type="button"
          onClick={() => setOpen((o) => !o)}
          className={`inline-flex items-center gap-1 ${compact ? "h-[26px] px-2 text-[11.5px]" : "h-[28px] px-2 text-[11.5px]"} cursor-pointer`}
          title="按年 / 月 / 日筛选消息"
        >
          <Calendar className="w-3.5 h-3.5 shrink-0" />
          <span className="max-w-[92px] truncate tabular-nums">{label}</span>
        </button>
        {active && (
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              emitChange(EMPTY_DATE_YMD);
            }}
            className="pr-1.5 pl-0.5 text-[#1a6fd8]/70 hover:text-[#1a6fd8] cursor-pointer"
            title="清除日期筛选"
          >
            <X className="w-3 h-3" />
          </button>
        )}
      </div>

      {open && (
        <div
          className={`absolute top-full mt-1.5 z-50 w-[268px] rounded-xl bg-white border border-[#e3e6ec] shadow-[0_12px_32px_rgba(15,23,42,0.14)] p-3 text-left select-none ${
            align === "left" ? "left-0" : "right-0"
          }`}
        >
          {/* Year selector */}
          <div className="mb-2.5">
            <div className="flex items-center justify-between text-[11px] text-[#8f959e] mb-1.5">
              <span>年份</span>
              {active && (
                <button
                  type="button"
                  onClick={() => {
                    emitChange(EMPTY_DATE_YMD);
                    setOpen(false);
                  }}
                  className="text-[#2683f5] hover:underline cursor-pointer"
                >
                  清空
                </button>
              )}
            </div>
            <div className="flex flex-wrap gap-1">
              <button
                type="button"
                onClick={() => pickYear(0)}
                className={`px-2 py-1 rounded-md text-[11.5px] transition cursor-pointer ${
                  value.year === 0 ? "bg-[#2683f5] text-white font-medium" : "bg-[#f4f5f7] text-[#4e5969] hover:bg-[#e8ecf2]"
                }`}
              >
                全部
              </button>
              {yearChoices.map((y) => (
                <button
                  key={y}
                  type="button"
                  onClick={() => pickYear(y)}
                  className={`px-2 py-1 rounded-md text-[11.5px] tabular-nums transition cursor-pointer ${
                    value.year === y ? "bg-[#2683f5] text-white font-medium" : "bg-[#f4f5f7] text-[#4e5969] hover:bg-[#e8ecf2]"
                  }`}
                >
                  {y}
                </button>
              ))}
            </div>
          </div>

          {/* Month selector */}
          <div className="mb-2.5 pt-2 border-t border-[#f0f1f4]">
            <div className="flex items-center justify-between text-[11px] text-[#8f959e] mb-1.5">
              <span>月份</span>
              {value.month > 0 && (
                <button
                  type="button"
                  onClick={() => pickMonth(0)}
                  className="text-[#646a73] hover:text-[#2683f5] cursor-pointer"
                >
                  全年
                </button>
              )}
            </div>
            <div className="grid grid-cols-6 gap-1">
              {Array.from({ length: 12 }, (_, idx) => idx + 1).map((m) => (
                <button
                  key={m}
                  type="button"
                  onClick={() => pickMonth(value.month === m ? 0 : m)}
                  className={`py-1 rounded-md text-[11.5px] tabular-nums transition cursor-pointer ${
                    value.month === m ? "bg-[#2683f5] text-white font-medium" : "bg-[#f6f7f9] text-[#4e5969] hover:bg-[#e8ecf2]"
                  }`}
                >
                  {m}月
                </button>
              ))}
            </div>
          </div>

          {/* Day selector */}
          {value.month > 0 && (
            <div className="pt-2 border-t border-[#f0f1f4]">
              <div className="flex items-center justify-between text-[11px] text-[#8f959e] mb-1.5">
                <span>
                  日期（{value.year}年{value.month}月）
                </span>
                {value.day > 0 && (
                  <button
                    type="button"
                    onClick={() => emitChange({ ...value, day: 0 })}
                    className="text-[#646a73] hover:text-[#2683f5] cursor-pointer"
                  >
                    整月
                  </button>
                )}
              </div>
              <div className="grid grid-cols-7 gap-1">
                {Array.from({ length: maxDay }, (_, idx) => idx + 1).map((d) => (
                  <button
                    key={d}
                    type="button"
                    onClick={() => pickDay(value.day === d ? 0 : d)}
                    className={`py-1 rounded-md text-[11.5px] tabular-nums transition cursor-pointer ${
                      value.day === d
                        ? "bg-[#2683f5] text-white font-medium"
                        : "text-[#4e5969] hover:bg-[#eef5ff] hover:text-[#2683f5]"
                    }`}
                  >
                    {d}
                  </button>
                ))}
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

export interface SenderPickerProps {
  senders: SenderOption[];
  value: string;
  onChange: (name: string) => void;
  align?: "left" | "right";
  compact?: boolean;
}

export function SenderPicker({
  senders,
  value,
  onChange,
  align = "right",
  compact = false,
}: SenderPickerProps) {
  const [open, setOpen] = useState(false);
  const [kw, setKw] = useState("");
  const rootRef = useRef<HTMLDivElement>(null);
  useClickOutside(rootRef, open, () => setOpen(false));

  const filtered = useMemo(() => {
    const q = kw.trim().toLowerCase();
    if (!q) return senders;
    return senders.filter((s) => s.name.toLowerCase().includes(q));
  }, [senders, kw]);

  const active = value !== "";

  return (
    <div ref={rootRef} className="relative">
      <div
        className={`inline-flex items-center rounded-[6px] border transition ${
          active
            ? "bg-[#eef5ff] border-[#b7d6fb] text-[#1a6fd8]"
            : "bg-[#f2f3f5] border-transparent text-[#5c6470] hover:bg-[#e8eaee] hover:text-[#1f2329]"
        }`}
      >
        <button
          type="button"
          onClick={() => {
            setKw("");
            setOpen((o) => !o);
          }}
          className={`inline-flex items-center gap-1 ${compact ? "h-[26px] px-2 text-[11.5px]" : "h-[28px] px-2 text-[11.5px]"} cursor-pointer`}
          title="按发送人筛选消息"
        >
          <User className="w-3.5 h-3.5 shrink-0" />
          <span className="max-w-[78px] truncate">{active ? value : "发送人"}</span>
        </button>
        {active && (
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              onChange("");
            }}
            className="pr-1.5 pl-0.5 text-[#1a6fd8]/70 hover:text-[#1a6fd8] cursor-pointer"
            title="清除发送人筛选"
          >
            <X className="w-3 h-3" />
          </button>
        )}
      </div>

      {open && (
        <div
          className={`absolute top-full mt-1.5 z-50 w-[220px] rounded-xl bg-white border border-[#e3e6ec] shadow-[0_12px_32px_rgba(15,23,42,0.14)] overflow-hidden text-left select-none ${
            align === "left" ? "left-0" : "right-0"
          }`}
        >
          {senders.length > 6 && (
            <div className="p-2 border-b border-[#f0f1f4]">
              <div className="relative flex items-center">
                <Search className="w-3 h-3 text-[#9aa1ac] absolute left-2 pointer-events-none" />
                <input
                  type="text"
                  value={kw}
                  onChange={(e) => setKw(e.target.value)}
                  placeholder="搜索发送人…"
                  autoFocus
                  className="w-full h-[26px] pl-6 pr-2 rounded-md bg-[#f4f5f7] text-[11.5px] text-[#1f2329] placeholder:text-[#9aa1ac] outline-none"
                />
              </div>
            </div>
          )}

          <div className="max-h-[240px] overflow-y-auto thin-scroll py-1">
            <button
              type="button"
              onClick={() => {
                onChange("");
                setOpen(false);
              }}
              className={`w-full px-3 py-1.5 text-[12px] flex items-center justify-between hover:bg-[#f5f7fa] transition cursor-pointer ${
                !active ? "text-[#2683f5] font-medium" : "text-[#4e5969]"
              }`}
            >
              <span>全部发送人</span>
              {!active && <Check className="w-3.5 h-3.5 shrink-0" />}
            </button>
            {filtered.length === 0 ? (
              <div className="py-4 text-center text-[11.5px] text-[#9aa1ac]">无匹配发送人</div>
            ) : (
              filtered.map((s) => {
                const isSel = value === s.name;
                return (
                  <button
                    key={`${s.uid}-${s.name}`}
                    type="button"
                    onClick={() => {
                      onChange(isSel ? "" : s.name);
                      setOpen(false);
                    }}
                    className={`w-full px-3 py-1.5 text-[12px] flex items-center justify-between gap-2 hover:bg-[#f5f7fa] transition cursor-pointer ${
                      isSel ? "text-[#2683f5] font-medium bg-[#f4f8ff]" : "text-[#1f2329]"
                    }`}
                  >
                    <span className="truncate">{s.name}</span>
                    <span className="text-[11px] text-[#9aa1ac] shrink-0 tabular-nums">{s.count.toLocaleString()}</span>
                  </button>
                );
              })
            )}
          </div>
        </div>
      )}
    </div>
  );
}
