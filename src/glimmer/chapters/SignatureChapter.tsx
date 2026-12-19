import { useEffect, useRef, useState } from "react";
import { Check, Copy, Loader2 } from "lucide-react";
import { toPng } from "html-to-image";
import { NativeService, type Archive } from "../../mygo";
import { ChapterFrame } from "../ChapterFrame";
import { ALMANAC, MONO, SERIF } from "../theme";

interface Props {
  archive: Archive;
  onUpgrade?: () => void;
}

export function SignatureChapter({ archive, onUpgrade }: Props) {
  const sig = archive.signature;
  const cardRef = useRef<HTMLDivElement>(null);
  const [copying, setCopying] = useState(false);
  const [copied, setCopied] = useState(false);
  const [copyErr, setCopyErr] = useState("");
  const resetTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (resetTimerRef.current) clearTimeout(resetTimerRef.current);
    };
  }, []);

  const handleCopyPng = async () => {
    if (!cardRef.current || copying) return;
    setCopying(true);
    setCopyErr("");
    try {
      const dataUrl = await toPng(cardRef.current, {
        pixelRatio: 2,
        backgroundColor: ALMANAC.card,
        cacheBust: true,
      });
      await NativeService.copyImageToClipboard(dataUrl);
      setCopied(true);
      if (resetTimerRef.current) clearTimeout(resetTimerRef.current);
      resetTimerRef.current = setTimeout(() => setCopied(false), 2400);
    } catch (e) {
      setCopied(false);
      setCopyErr(`复制失败：${e instanceof Error ? e.message : String(e)}`);
    } finally {
      setCopying(false);
    }
  };

  const spanStamp =
    archive.scope === "all" && archive.years?.length >= 2
      ? `${archive.years[archive.years.length - 1]}—${archive.years[0]}`
      : archive.scope === "all"
        ? archive.years?.[0] || "ARCHIVE"
        : archive.scope;

  return (
    <ChapterFrame
      id="ch-signature"
      index={9}
      title="拾光印记"
      en="EX-LIBRIS SIGNATURE"
      source={archive.capability.level}
      onUpgrade={onUpgrade}
    >
      <div className="flex flex-col lg:flex-row items-start gap-10">
        {/* Copyable Ex-Libris Archival Card */}
        <div
          ref={cardRef}
          className="relative w-full max-w-[540px] p-9 border-[1.5px] shrink-0"
          style={{ background: ALMANAC.card, borderColor: ALMANAC.ink, fontFamily: SERIF }}
        >
          <div className="absolute inset-2 border pointer-events-none" style={{ borderColor: ALMANAC.rule }} />
          <div className="relative">
            <div className="text-[11px] tracking-[0.38em]" style={{ color: ALMANAC.red }}>
              拾光 · 职业档案卡
            </div>
            <div className="mt-3 text-[32px] font-semibold leading-tight" style={{ color: ALMANAC.ink }}>
              {sig.title || "企微拾光"}
            </div>
            <div className="mt-1 italic text-[13px]" style={{ color: ALMANAC.muted }}>
              {sig.subtitle}
            </div>

            <div className="mt-6 grid grid-cols-3 gap-y-4 gap-x-4 text-[12px]">
              {(sig.stats ?? []).map((st) => (
                <div key={st.label}>
                  <div className="text-[10px] tracking-[0.2em]" style={{ color: ALMANAC.muted }}>
                    {st.label}
                  </div>
                  <div className="text-[20px] mt-0.5 tabular-nums" style={{ color: ALMANAC.ink }}>
                    {st.value}
                  </div>
                </div>
              ))}
            </div>

            {(sig.lines ?? []).length > 0 && (
              <div
                className="mt-6 pt-4 border-t text-[13px] leading-6 pr-24"
                style={{ borderColor: ALMANAC.rule, color: ALMANAC.inkSoft }}
              >
                {sig.lines.map((line, i) => (
                  <div key={i}>{line}</div>
                ))}
              </div>
            )}

            <div className="mt-5 text-[10px] tracking-[0.2em]" style={{ fontFamily: MONO, color: ALMANAC.muted }}>
              WEMEMO GLIMMER ALMANAC · {archive.generatedAt}
            </div>
          </div>

          {/* Vermilion Archival Seal */}
          <div
            className="absolute right-8 bottom-8 w-[84px] h-[84px] rounded-full border-2 flex items-center justify-center rotate-[-14deg] text-center text-[11px] leading-4 select-none"
            style={{ borderColor: ALMANAC.red, color: ALMANAC.red }}
          >
            企微拾光
            <br />
            {spanStamp}
            <br />
            珍藏
          </div>
        </div>

        <div className="pt-2 max-w-[360px] text-[14px] leading-7" style={{ fontFamily: SERIF, color: ALMANAC.inkSoft }}>
          <p>
            档案卡以藏书票为母题：双线边框、朱红印章与衬线数字。顶部切换「全部历史」或任意单年后，可一键复制对应的全历史年鉴卡或年度印记卡，直接粘贴至聊天或文档。
          </p>
          <button
            type="button"
            disabled={copying}
            onClick={() => void handleCopyPng()}
            className={`mt-5 px-5 py-2.5 text-[13px] tracking-[0.16em] border-[1.5px] inline-flex items-center gap-2 transition-all duration-150 cursor-pointer select-none active:scale-[0.98] disabled:opacity-55 ${
              copied
                ? "border-[#2A6F68] bg-[#E6EFEA] text-[#1F5A54]"
                : "border-[#2A241D] bg-[#FBF6EC] text-[#1F1B16] hover:bg-[#EDE3CF] active:bg-[#E1D4BA]"
            }`}
          >
            {copying ? (
              <Loader2 className="w-4 h-4 animate-spin" />
            ) : copied ? (
              <Check className="w-4 h-4" />
            ) : (
              <Copy className="w-4 h-4" />
            )}
            {copying ? "正在复制图片…" : copied ? "已复制高清图片" : "复制高清图片"}
          </button>
          {copyErr && (
            <div className="mt-2.5 text-[12px]" style={{ color: ALMANAC.red }}>
              {copyErr}
            </div>
          )}
        </div>
      </div>
    </ChapterFrame>
  );
}
