import { useRef, useState } from "react";
import { Download, Loader2 } from "lucide-react";
import { toPng } from "html-to-image";
import type { Archive } from "../../mygo";
import { ChapterFrame } from "../ChapterFrame";
import { ALMANAC, MONO, SERIF } from "../theme";

interface Props {
  archive: Archive;
  onUpgrade?: () => void;
}

export function SignatureChapter({ archive, onUpgrade }: Props) {
  const sig = archive.signature;
  const cardRef = useRef<HTMLDivElement>(null);
  const [exporting, setExporting] = useState(false);
  const [exportedHint, setExportedHint] = useState("");

  const handleExportPng = async () => {
    if (!cardRef.current || exporting) return;
    setExporting(true);
    setExportedHint("");
    try {
      const dataUrl = await toPng(cardRef.current, {
        pixelRatio: 2,
        backgroundColor: ALMANAC.card,
        cacheBust: true,
      });
      const a = document.createElement("a");
      a.href = dataUrl;
      a.download = `企微拾光-${archive.scope === "all" ? "全历史档案" : archive.scope}.png`;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      setExportedHint("已生成高清 PNG（2×）");
    } catch (e) {
      setExportedHint(`导出失败：${String(e)}`);
    } finally {
      setExporting(false);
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
        {/* Exportable Ex-Libris Archival Card */}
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
            档案卡以藏书票为母题：双线边框、朱红印章与衬线数字。顶部切换「全部历史」或任意单年后，可分别导出对应的全历史年鉴卡或年度印记卡。
          </p>
          <button
            type="button"
            disabled={exporting}
            onClick={() => void handleExportPng()}
            className="mt-5 px-5 py-2.5 text-[13px] tracking-[0.18em] border-[1.5px] inline-flex items-center gap-2 hover:bg-[#221D17] hover:text-[#F5EFE3] disabled:opacity-50 transition-colors cursor-pointer"
            style={{ borderColor: ALMANAC.ink, color: ALMANAC.ink }}
          >
            {exporting ? <Loader2 className="w-4 h-4 animate-spin" /> : <Download className="w-4 h-4" />}
            导出高清 PNG
          </button>
          {exportedHint && (
            <div className="mt-2.5 text-[12px]" style={{ color: ALMANAC.teal }}>
              {exportedHint}
            </div>
          )}
        </div>
      </div>
    </ChapterFrame>
  );
}
