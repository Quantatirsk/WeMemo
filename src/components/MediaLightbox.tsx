import { useEffect, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { ExternalLink, FolderOpen, RotateCw, Scan, X, ZoomIn, ZoomOut } from "lucide-react";

import { SessionService } from "../mygo";
import { baseName } from "../lib/format";
import type { LightboxTarget } from "../lib/previewTypes";

export function MediaLightbox({ target, onClose }: { target: LightboxTarget | null; onClose: () => void }) {
  const [scale, setScale] = useState(1);
  const [rotate, setRotate] = useState(0);
  const [offset, setOffset] = useState({ x: 0, y: 0 });
  const [dragging, setDragging] = useState(false);
  const [dragStart, setDragStart] = useState({ x: 0, y: 0 });
  const stageRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    setScale(1);
    setRotate(0);
    setOffset({ x: 0, y: 0 });
    setDragging(false);
  }, [target?.src]);

  useEffect(() => {
    if (!target) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopImmediatePropagation();
        onClose();
        return;
      }
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      if (e.key === "+" || e.key === "=") setScale((s) => Math.min(5, +(s + 0.25).toFixed(2)));
      else if (e.key === "-") setScale((s) => Math.max(0.25, +(s - 0.25).toFixed(2)));
      else if (e.key === "r" || e.key === "R") setRotate((r) => (r + 90) % 360);
      else if (e.key === "0") {
        setScale(1);
        setRotate(0);
        setOffset({ x: 0, y: 0 });
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [target, onClose]);

  useEffect(() => {
    const el = stageRef.current;
    if (!target || !el) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const delta = e.deltaY < 0 ? 0.15 : -0.15;
      setScale((s) => Math.max(0.25, Math.min(5, +(s + delta).toFixed(2))));
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [target]);

  const reset = () => {
    setScale(1);
    setRotate(0);
    setOffset({ x: 0, y: 0 });
  };

  return (
    <AnimatePresence>
      {target && (
        <motion.div
          ref={stageRef}
          key="media-lightbox"
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: 0.16, ease: "easeOut" }}
          className="fixed inset-0 z-[75] flex flex-col items-center justify-center bg-black/84 backdrop-blur-md select-none"
          onClick={onClose}
        >
          {/* Top bar */}
          <div
            className="absolute top-0 inset-x-0 h-12 px-5 flex items-center justify-between text-white/85 text-xs bg-gradient-to-b from-black/55 to-transparent"
            onClick={(e) => e.stopPropagation()}
          >
            <span className="truncate max-w-[75%] font-medium">
              {target.title || (target.localPath ? baseName(target.localPath) : "图片预览")}
            </span>
            <button
              type="button"
              onClick={onClose}
              className="w-8 h-8 rounded-full flex items-center justify-center bg-white/10 hover:bg-white/20 text-white transition cursor-pointer"
              title="关闭 (Esc)"
            >
              <X className="w-4 h-4" />
            </button>
          </div>

          {/* Image stage */}
          <div
            className="flex-1 w-full flex items-center justify-center overflow-hidden p-10"
            onClick={(e) => e.stopPropagation()}
            onDoubleClick={() => {
              if (scale > 1.05) {
                reset();
              } else {
                setScale(2);
              }
            }}
            onMouseDown={(e) => {
              if (scale <= 1) return;
              setDragging(true);
              setDragStart({ x: e.clientX - offset.x, y: e.clientY - offset.y });
            }}
            onMouseMove={(e) => {
              if (!dragging) return;
              setOffset({ x: e.clientX - dragStart.x, y: e.clientY - dragStart.y });
            }}
            onMouseUp={() => setDragging(false)}
            onMouseLeave={() => setDragging(false)}
          >
            <img
              src={target.src}
              alt={target.title || "图片预览"}
              draggable={false}
              style={{
                transform: `translate(${offset.x}px, ${offset.y}px) scale(${scale}) rotate(${rotate}deg)`,
                cursor: scale > 1 ? (dragging ? "grabbing" : "grab") : "zoom-in",
              }}
              className={`max-w-[88vw] max-h-[78vh] rounded-md shadow-2xl object-contain ${
                dragging ? "" : "transition-transform duration-100 ease-out"
              }`}
            />
          </div>

          {/* Bottom floating frosted glass toolbar */}
          <div
            className="mb-5 px-3 py-1.5 rounded-full bg-neutral-900/82 border border-white/15 backdrop-blur-md flex items-center gap-1 text-white/90 text-xs shadow-xl"
            onClick={(e) => e.stopPropagation()}
          >
            <button
              type="button"
              onClick={() => setScale((s) => Math.max(0.25, +(s - 0.25).toFixed(2)))}
              className="p-1.5 rounded-full hover:bg-white/15 transition cursor-pointer"
              title="缩小 (-)"
            >
              <ZoomOut className="w-4 h-4" />
            </button>
            <span className="w-12 text-center tabular-nums">{Math.round(scale * 100)}%</span>
            <button
              type="button"
              onClick={() => setScale((s) => Math.min(5, +(s + 0.25).toFixed(2)))}
              className="p-1.5 rounded-full hover:bg-white/15 transition cursor-pointer"
              title="放大 (+)"
            >
              <ZoomIn className="w-4 h-4" />
            </button>
            <button
              type="button"
              onClick={reset}
              className="p-1.5 rounded-full hover:bg-white/15 transition cursor-pointer"
              title="适应窗口 (0)"
            >
              <Scan className="w-4 h-4" />
            </button>
            <button
              type="button"
              onClick={() => setRotate((r) => (r + 90) % 360)}
              className="p-1.5 rounded-full hover:bg-white/15 transition cursor-pointer"
              title="顺时针旋转 90° (R)"
            >
              <RotateCw className="w-4 h-4" />
            </button>
            {target.localPath && (
              <>
                <div className="w-px h-4 bg-white/20 mx-1" />
                <button
                  type="button"
                  onClick={() => void SessionService.openLocalFile(target.localPath!)}
                  className="px-2.5 py-1 rounded-full hover:bg-white/15 flex items-center gap-1 transition cursor-pointer"
                  title="用系统默认应用打开"
                >
                  <ExternalLink className="w-3.5 h-3.5" />
                  <span>打开</span>
                </button>
                <button
                  type="button"
                  onClick={() => void SessionService.revealLocalFile(target.localPath!)}
                  className="px-2.5 py-1 rounded-full hover:bg-white/15 flex items-center gap-1 transition cursor-pointer"
                  title="在访达中显示"
                >
                  <FolderOpen className="w-3.5 h-3.5" />
                  <span>访达</span>
                </button>
              </>
            )}
          </div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
