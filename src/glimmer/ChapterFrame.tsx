import type { ReactNode } from "react";
import { motion } from "motion/react";
import { ALMANAC, SERIF, VOL_ZH, sourceMeta } from "./theme";

export interface ChapterFrameProps {
  id: string;
  index: number;
  title: string;
  en: string;
  source?: string;
  onUpgrade?: () => void;
  children: ReactNode;
}

export function ChapterFrame({ id, index, title, en, source, onUpgrade, children }: ChapterFrameProps) {
  const meta = sourceMeta(source);
  return (
    <motion.section
      id={id}
      initial={{ opacity: 0, y: 16 }}
      whileInView={{ opacity: 1, y: 0 }}
      viewport={{ once: true, margin: "-60px" }}
      transition={{ duration: 0.55, ease: [0.22, 1, 0.36, 1] }}
      className="mb-20 scroll-mt-10"
    >
      <div
        className="flex flex-wrap items-baseline gap-x-4 gap-y-1 border-b pb-3 mb-7"
        style={{ borderColor: ALMANAC.ink }}
      >
        <span
          style={{ fontFamily: SERIF, color: ALMANAC.red }}
          className="text-[13px] tracking-[0.28em] font-medium"
        >
          {VOL_ZH[index] ?? `卷${index + 1}`}
        </span>
        <h2 style={{ fontFamily: SERIF }} className="text-[28px] leading-none font-semibold">
          {title}
        </h2>
        <span className="text-[10.5px] tracking-[0.3em] uppercase" style={{ color: ALMANAC.muted }}>
          {en}
        </span>
        <div className="ml-auto flex items-center gap-2.5 text-[11px]" style={{ fontFamily: SERIF }}>
          <span className="inline-flex items-center gap-1.5 italic" style={{ color: meta.color }}>
            <span className="w-1.5 h-1.5 rounded-full" style={{ background: meta.color }} />
            数据源 · {meta.label}
          </span>
          {meta.degraded && onUpgrade && (
            <button
              type="button"
              onClick={onUpgrade}
              className="px-2 py-0.5 text-[10.5px] border rounded-sm hover:opacity-80 cursor-pointer transition-opacity"
              style={{ borderColor: ALMANAC.rule, color: ALMANAC.inkSoft, background: ALMANAC.card }}
            >
              升级图谱 →
            </button>
          )}
        </div>
      </div>
      {children}
    </motion.section>
  );
}
