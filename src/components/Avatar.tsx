import { useEffect, useMemo, useState } from "react";
import { Bell, FileText, LayoutGrid, Users } from "lucide-react";

import { hashColor } from "../lib/format";

export interface AvatarProps {
  name: string;
  avatarUrl?: string;
  memberAvatarUrls?: string[];
  memberNames?: string[];
  isGroup?: boolean;
  isApp?: boolean;
  isFileHelper?: boolean;
  isWeDoc?: boolean;
  size?: number;
  className?: string;
  onClick?: () => void;
}

const SYSTEM_APP_RE = /(通知|提醒|助手|安全|服务|审批|公告|会议|日程|打卡|汇报|邮件|系统|客服|微盘|文档)/;

function CollageTile({
  url,
  fallbackName,
  idx,
  size,
  squareAuto = false,
}: {
  url: string;
  fallbackName: string;
  idx: number;
  size: number;
  squareAuto?: boolean;
}) {
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    setFailed(false);
  }, [url]);

  const shapeClass = squareAuto ? "w-full aspect-square" : "w-full h-full";

  if (!failed && url) {
    return (
      <img
        src={url}
        alt={fallbackName}
        loading="lazy"
        draggable={false}
        onError={() => setFailed(true)}
        className={`block ${shapeClass} object-cover object-center rounded-[1.5px] bg-[#dfe4ec] min-w-0 min-h-0`}
      />
    );
  }

  const clean = (fallbackName || "").trim() || "群";
  const ch = Array.from(clean.replace(/[\s\[\]【】()（）\-_·•]+/g, ""))[0] || "群";
  const fontSize = Math.max(6, Math.round(size * 0.56));

  return (
    <span
      className={`${shapeClass} rounded-[1.5px] flex items-center justify-center text-white font-semibold leading-none overflow-hidden min-w-0 min-h-0`}
      style={{
        background: hashColor(`${clean}:${idx}:${ch}`),
        fontSize: `${fontSize}px`,
      }}
    >
      {ch}
    </span>
  );
}

export function Avatar({
  name,
  avatarUrl,
  memberAvatarUrls,
  memberNames,
  isGroup = false,
  isApp = false,
  isFileHelper = false,
  isWeDoc = false,
  size = 40,
  className = "",
  onClick,
}: AvatarProps) {
  const [imgFailed, setImgFailed] = useState(false);
  const [singleCollageFailed, setSingleCollageFailed] = useState(false);

  useEffect(() => {
    setImgFailed(false);
  }, [avatarUrl]);

  const cleanName = (name || "").trim() || "?";

  const collageEntries = useMemo(() => {
    if (!isGroup || !memberAvatarUrls || memberAvatarUrls.length === 0) return [];
    const out: { url: string; name: string }[] = [];
    for (let i = 0; i < memberAvatarUrls.length && out.length < 9; i++) {
      const u = (memberAvatarUrls[i] || "").trim();
      if (!u) continue;
      out.push({ url: u, name: memberNames?.[i] || cleanName });
    }
    return out;
  }, [isGroup, memberAvatarUrls, memberNames, cleanName]);

  const singleCollageUrl = collageEntries.length === 1 ? collageEntries[0].url : "";
  useEffect(() => {
    setSingleCollageFailed(false);
  }, [singleCollageUrl]);

  const defaultRadius = size >= 44 ? "rounded-[8px]" : size >= 32 ? "rounded-[6px]" : "rounded-[5px]";
  const radiusClass = /\brounded(?:-[^\s]+)?\b/.test(className) ? "" : defaultRadius;
  const ringClass = /\bring-/.test(className) ? "" : "ring-1 ring-black/[0.05]";
  const interactiveClass = onClick
    ? "cursor-pointer hover:brightness-[0.96] active:scale-[0.97] transition focus:outline-none focus-visible:ring-2 focus-visible:ring-[#2683f5]/50"
    : "";
  const baseClass = `shrink-0 relative overflow-hidden inline-flex items-center justify-center select-none ${radiusClass} ${interactiveClass} ${className}`;
  const dimStyle = { width: `${size}px`, height: `${size}px` };

  const renderContent = () => {
    if (avatarUrl && !imgFailed) {
      return (
        <img
          src={avatarUrl}
          alt={cleanName}
          loading="lazy"
          draggable={false}
          onError={() => setImgFailed(true)}
          className="block w-full h-full object-cover object-center bg-[#eef1f6]"
        />
      );
    }

    const iconPx = Math.max(12, Math.round(size * 0.48));

    if (isFileHelper || cleanName === "文件传输助手") {
      return (
        <span className="w-full h-full bg-[#00C028] flex items-center justify-center overflow-hidden">
          <svg viewBox="0 0 40 40" className="w-full h-full block" aria-hidden="true">
            <path
              d="M10.6 9.2H16.4C17.5 9.2 18.2 9.7 18.9 10.7L20 12.2C20.5 12.9 21.1 13.2 21.9 13.2H29.4C30.8 13.2 32 14.4 32 15.8V27.4C32 28.8 30.8 30 29.4 30H10.6C9.2 30 8 28.8 8 27.4V11.8C8 10.4 9.2 9.2 10.6 9.2Z"
              fill="#FFFFFF"
            />
            <path
              d="M14.2 20H21V17.7C21 17.2 21.6 17 22 17.3L25.5 20.9C25.8 21.2 25.8 21.6 25.5 21.9L22 25.5C21.6 25.8 21 25.6 21 25.1V22.8H14.2C13.9 22.8 13.7 22.6 13.7 22.3V20.5C13.7 20.2 13.9 20 14.2 20Z"
              fill="#00C028"
            />
          </svg>
        </span>
      );
    }

    if (isWeDoc) {
      return (
        <span className="w-full h-full flex items-center justify-center text-white bg-gradient-to-br from-[#2683f5] to-[#4f46e5]">
          <FileText style={{ width: iconPx, height: iconPx }} strokeWidth={2} />
        </span>
      );
    }

    if (isApp) {
      const Icon = SYSTEM_APP_RE.test(cleanName) ? Bell : LayoutGrid;
      return (
        <span className="w-full h-full flex items-center justify-center text-white bg-gradient-to-br from-[#2683f5] to-[#4ea0ff]">
          <Icon style={{ width: iconPx, height: iconPx }} strokeWidth={2} />
        </span>
      );
    }

    if (isGroup) {
      if (collageEntries.length === 1 && !singleCollageFailed) {
        return (
          <img
            src={collageEntries[0].url}
            alt={collageEntries[0].name || cleanName}
            loading="lazy"
            draggable={false}
            onError={() => setSingleCollageFailed(true)}
            className="block w-full h-full object-cover object-center bg-[#eef1f6]"
          />
        );
      }

      if (collageEntries.length >= 2) {
        const is3x3 = collageEntries.length >= 5;
        const tiles = is3x3 ? collageEntries.slice(0, 9) : collageEntries.slice(0, 4);
        const tileSize = is3x3
          ? Math.max(8, Math.floor((size - 6) / 3))
          : Math.max(10, Math.floor((size - 4.5) / 2));
        const useAutoSquare = tiles.length === 2 || tiles.length === 5 || tiles.length === 6;
        const gridClass = is3x3
          ? useAutoSquare
            ? "grid-cols-3 content-center"
            : "grid-cols-3 grid-rows-3"
          : useAutoSquare
            ? "grid-cols-2 content-center"
            : "grid-cols-2 grid-rows-2";

        return (
          <span className={`w-full h-full bg-[#e4e8ee] p-[1.5px] grid gap-[1.5px] ${gridClass}`}>
            {tiles.map((tile, idx) => (
              <CollageTile
                key={`${tile.url}:${idx}`}
                url={tile.url}
                fallbackName={tile.name}
                idx={idx}
                size={tileSize}
                squareAuto={useAutoSquare}
              />
            ))}
          </span>
        );
      }

      const seedChars = Array.from(cleanName.replace(/[\s\[\]【】()（）\-_·•]+/g, ""));
      if (size >= 34 && seedChars.length >= 2) {
        const tiles = [
          seedChars[0] || "群",
          seedChars[1] || seedChars[0] || "聊",
          seedChars[2] || seedChars[0] || "组",
          seedChars[3] || seedChars[1] || "群",
        ];
        const tileFont = Math.max(7, Math.round(size * 0.2));
        return (
          <span className="w-full h-full bg-[#e8edf5] p-[2px] grid grid-cols-2 grid-rows-2 gap-[1.5px]">
            {tiles.map((ch, idx) => (
              <span
                key={idx}
                className="rounded-[2.5px] flex items-center justify-center text-white font-semibold leading-none overflow-hidden"
                style={{
                  background: hashColor(`${cleanName}:${idx}:${ch}`),
                  fontSize: `${tileFont}px`,
                }}
              >
                {ch}
              </span>
            ))}
          </span>
        );
      }

      return (
        <span
          className="w-full h-full flex items-center justify-center text-white"
          style={{ background: hashColor(`group:${cleanName}`) }}
        >
          <Users style={{ width: iconPx, height: iconPx }} strokeWidth={2} />
        </span>
      );
    }

    return (
      <span className="w-full h-full bg-[#57A4F9] flex items-center justify-center overflow-hidden">
        <svg viewBox="0 0 40 40" className="w-full h-full block" aria-hidden="true">
          <circle cx="20" cy="15.2" r="6.3" fill="#FFFFFF" />
          <path
            d="M6.5 40.5C6.9 30.6 12.4 24.8 20 24.8C27.6 24.8 33.1 30.6 33.5 40.5Z"
            fill="#FFFFFF"
          />
        </svg>
      </span>
    );
  };

  if (onClick) {
    return (
      <button
        type="button"
        onClick={(e) => {
          e.stopPropagation();
          onClick();
        }}
        style={dimStyle}
        title={cleanName}
        aria-label={cleanName}
        className={`${baseClass} border-0 p-0 ${ringClass}`}
      >
        {renderContent()}
      </button>
    );
  }

  return (
    <div style={dimStyle} title={cleanName} className={`${baseClass} ${ringClass}`}>
      {renderContent()}
    </div>
  );
}
