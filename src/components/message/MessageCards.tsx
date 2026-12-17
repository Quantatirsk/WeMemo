import { MapPin, UserSquare2 } from "lucide-react";

import type { ContactCardItem, LocationMeta } from "../../mygo";
import { cardToneClass, parseCardMarkup } from "../../lib/cardMarkup";
import { hasId } from "../../lib/format";
import { Avatar } from "../Avatar";

export interface ContactCardBlockProps {
  card?: ContactCardItem;
  fallbackName?: string;
  compact?: boolean;
  onSelectUser?: (uid: string) => void;
}

export function ContactCardBlock({
  card,
  fallbackName,
  compact = false,
  onSelectUser,
}: ContactCardBlockProps) {
  const personName = card?.name || fallbackName || "个人名片";
  const sub = [card?.job, card?.corpName].filter(Boolean).join(" · ");
  const clickable = Boolean(onSelectUser && hasId(card?.uid));

  const inner = (
    <>
      <div className={compact ? "px-3 py-2.5 flex items-center gap-2.5" : "px-3.5 py-3 flex items-center gap-3"}>
        <Avatar name={personName} avatarUrl={card?.avatarUrl} size={compact ? 36 : 42} />
        <div className="min-w-0 flex-1">
          <div
            className={`${
              compact ? "text-[13.5px]" : "text-[14px]"
            } font-medium text-[#1f2329] ${clickable ? "group-hover:text-[#2683f5]" : ""} truncate transition-colors`}
          >
            {personName}
          </div>
          {sub && (
            <div className={`${compact ? "text-[11px]" : "text-[11.5px]"} text-[#8f959e] truncate mt-0.5`}>
              {sub}
            </div>
          )}
        </div>
      </div>
      <div
        className={`${
          compact ? "px-3 py-1 text-[10.5px]" : "px-3.5 py-1.5 text-[11px]"
        } border-t border-[#f0f1f4] flex items-center justify-between text-[#9aa1ac]`}
      >
        <span className="inline-flex items-center gap-1">
          <UserSquare2 className="w-3 h-3" />
          个人名片
        </span>
        {clickable && <span className="text-[#2683f5] opacity-0 group-hover:opacity-100 transition">查看名片</span>}
      </div>
    </>
  );

  if (clickable) {
    return (
      <button
        type="button"
        onClick={() => onSelectUser!(card!.uid!)}
        className={`${
          compact ? "w-[248px] rounded-[8px]" : "w-[258px] rounded-[9px] shadow-[0_1px_2px_rgba(15,23,42,0.03)]"
        } max-w-full text-left bg-white border border-[#e5e7eb] hover:border-[#2683f5]/60 overflow-hidden transition cursor-pointer group`}
      >
        {inner}
      </button>
    );
  }

  return (
    <div
      className={`${
        compact ? "w-[248px] rounded-[8px]" : "w-[258px] rounded-[9px] shadow-[0_1px_2px_rgba(15,23,42,0.03)]"
      } max-w-full text-left bg-white border border-[#e5e7eb] overflow-hidden`}
    >
      {inner}
    </div>
  );
}

export interface LocationCardBlockProps {
  location?: LocationMeta;
  fallbackTitle?: string;
  variant?: "chat" | "compact" | "favorite";
}

export function LocationCardBlock({
  location,
  fallbackTitle,
  variant = "chat",
}: LocationCardBlockProps) {
  const hasCoord = Boolean(location && (location.latitude !== 0 || location.longitude !== 0));
  const title = location?.poiName || fallbackTitle || (variant === "favorite" ? "位置收藏" : "位置信息");

  if (variant === "favorite") {
    return (
      <div className="flex items-start gap-3 p-3 rounded-xl border border-[#E5E8EE] bg-[#FAFBFD]">
        <div className="w-9 h-9 rounded-lg bg-[#FFE4E6] text-[#E11D48] flex items-center justify-center shrink-0">
          <MapPin className="w-4.5 h-4.5" />
        </div>
        <div className="min-w-0 flex-1">
          <div className="text-[13.5px] font-medium text-[#1F2329]">{title}</div>
          {location?.address && <div className="text-[12px] text-[#646A73] mt-0.5">{location.address}</div>}
          {hasCoord && location && (
            <div className="text-[11px] text-[#8F959E] font-mono mt-1">
              {location.latitude.toFixed(5)}, {location.longitude.toFixed(5)}
            </div>
          )}
        </div>
      </div>
    );
  }

  const isCompact = variant === "compact";
  return (
    <div
      className={`${
        isCompact ? "w-[264px] rounded-[8px]" : "w-[274px] rounded-[9px] shadow-[0_1px_2px_rgba(15,23,42,0.03)]"
      } max-w-full bg-white border border-[#e5e7eb] overflow-hidden`}
    >
      <div className={`${isCompact ? "px-3 py-2.5" : "px-3.5 py-3"} flex items-start gap-2.5`}>
        <div
          className={`w-8 h-8 rounded-[6px] bg-emerald-50 text-emerald-600 flex items-center justify-center shrink-0${
            isCompact ? "" : " mt-0.5"
          }`}
        >
          <MapPin className="w-4 h-4" />
        </div>
        <div className="min-w-0 flex-1">
          <div className={`${isCompact ? "text-[13px]" : "text-[13.5px]"} font-medium text-[#1f2329] line-clamp-2`}>
            {title}
          </div>
          {location?.address && (
            <div className={`${isCompact ? "text-[11px] text-[#8f959e]" : "text-[11.5px] text-[#78808c]"} line-clamp-2 mt-0.5`}>
              {location.address}
            </div>
          )}
          {!isCompact && hasCoord && location && (
            <div className="text-[10.5px] text-[#9aa1ac] mt-1 tabular-nums">
              {location.latitude.toFixed(5)}, {location.longitude.toFixed(5)}
            </div>
          )}
        </div>
      </div>
      {!isCompact && (
        <div className="px-3.5 py-1.5 border-t border-[#f0f1f4] text-[11px] text-[#9aa1ac]">位置信息</div>
      )}
    </div>
  );
}

export function RichCardMarkupLines({ desc, className = "" }: { desc?: string; className?: string }) {
  if (!desc) return null;
  const parsed = parseCardMarkup(desc);
  if (parsed.length === 0) return null;
  return (
    <div className={className || "mt-1.5 space-y-0.5 text-[12px] leading-[1.55]"}>
      {parsed.map((line, li) => (
        <div key={li}>
          {line.runs.map((r, ri) => (
            <span key={ri} className={`${cardToneClass(r.tone)}${r.bold ? " font-medium" : ""}`}>
              {r.text}
            </span>
          ))}
        </div>
      ))}
    </div>
  );
}
