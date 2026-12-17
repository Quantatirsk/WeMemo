import { useEffect, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { Check, Copy, ExternalLink, Globe, Mail, ShieldAlert, User, X } from "lucide-react";

export const APP_AUTHOR = "Quant";
export const APP_AUTHOR_EMAIL = "pengzhia@gmail.com";
export const APP_REPO_NAME = "WeMemo";
export const APP_REPO_URL = "https://github.com/Quantatirsk/WeMemo";
export const APP_REPO_DISPLAY = "github.com/Quantatirsk/WeMemo";
export const APP_VERSION = "0.0.1";
export const APP_DISCLAIMER_ZH = "仅供学习研究使用，严禁作为商业用途";
export const APP_DISCLAIMER_EN = "For learning and research purposes only. Commercial use is strictly prohibited.";

export interface AboutModalProps {
  open: boolean;
  onClose: () => void;
}

export function AboutModal({ open, onClose }: AboutModalProps) {
  const [copiedKey, setCopiedKey] = useState<"email" | "repo" | null>(null);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, onClose]);

  const handleCopy = async (key: "email" | "repo", text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      setTimeout(() => setCopiedKey((prev) => (prev === key ? null : prev)), 1600);
    } catch {
      // ignore clipboard errors
    }
  };

  return (
    <AnimatePresence>
      {open && (
        <motion.div
          key="about-modal-backdrop"
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: 0.14 }}
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) onClose();
          }}
          className="fixed inset-0 z-50 bg-black/30 backdrop-blur-[2px] flex items-center justify-center p-4 select-none"
        >
          <motion.div
            key="about-modal-dialog"
            role="dialog"
            aria-modal="true"
            aria-labelledby="about-modal-title"
            initial={{ opacity: 0, scale: 0.96, y: 6 }}
            animate={{ opacity: 1, scale: 1, y: 0 }}
            exit={{ opacity: 0, scale: 0.97, y: 4 }}
            transition={{ duration: 0.16, ease: "easeOut" }}
            className="relative w-full max-w-[392px] rounded-[14px] bg-white border border-[#E3E6EC] shadow-[0_24px_60px_rgba(15,23,42,0.22)] overflow-hidden"
          >
            <button
              type="button"
              onClick={onClose}
              aria-label="关闭关于窗口"
              className="absolute top-3 right-3 w-7 h-7 rounded-lg text-[#8F959E] hover:text-[#1F2329] hover:bg-[#F2F4F7] flex items-center justify-center transition cursor-pointer"
            >
              <X className="w-4 h-4" />
            </button>

            <div className="px-6 pt-6 pb-5">
              {/* Brand Header */}
              <div className="flex flex-col items-center text-center">
                <img
                  src="/icon.png"
                  alt="WeMemo"
                  className="w-[56px] h-[56px] rounded-[14px] mb-3 shadow-xs pointer-events-none"
                />
                <div className="flex items-center gap-2">
                  <h2 id="about-modal-title" className="text-[17px] font-semibold tracking-tight text-[#1F2329]">
                    企微拾光 · {APP_REPO_NAME}
                  </h2>
                  <span className="px-2 py-0.5 rounded-full bg-[#EEF5FF] text-[#2683F5] text-[10.5px] font-medium tabular-nums">
                    v{APP_VERSION}
                  </span>
                </div>
                <p className="text-[12px] text-[#7A828F] mt-1">
                  本地离线只读消息浏览、便携归档与「拾光」桌面端
                </p>
              </div>

              {/* Author & Contact Card */}
              <div className="mt-5 rounded-[10px] bg-[#FAFBFD] border border-[#EAEFF5] divide-y divide-[#EEF2F7]">
                <div className="px-3.5 py-2.5 flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-2 text-[12px] text-[#7A828F]">
                    <User className="w-3.5 h-3.5 text-[#8F959E]" />
                    <span>作者</span>
                  </span>
                  <span className="text-[12.5px] font-medium text-[#1F2329] select-text">
                    {APP_AUTHOR}
                  </span>
                </div>

                <div className="px-3.5 py-2.5 flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-2 text-[12px] text-[#7A828F] shrink-0">
                    <Mail className="w-3.5 h-3.5 text-[#8F959E]" />
                    <span>邮箱</span>
                  </span>
                  <div className="flex items-center gap-1.5 min-w-0">
                    <span className="text-[12.5px] font-mono text-[#1F2329] truncate select-text">
                      {APP_AUTHOR_EMAIL}
                    </span>
                    <button
                      type="button"
                      onClick={() => void handleCopy("email", APP_AUTHOR_EMAIL)}
                      title="复制邮箱"
                      className={`shrink-0 px-1.5 py-0.5 rounded text-[11px] inline-flex items-center gap-1 transition cursor-pointer ${
                        copiedKey === "email"
                          ? "bg-emerald-50 text-emerald-700"
                          : "bg-[#EEF2F7] text-[#5C6470] hover:bg-[#E2E9F2] hover:text-[#1F2329]"
                      }`}
                    >
                      {copiedKey === "email" ? (
                        <>
                          <Check className="w-3 h-3" />
                          <span>已复制</span>
                        </>
                      ) : (
                        <>
                          <Copy className="w-3 h-3" />
                          <span>复制</span>
                        </>
                      )}
                    </button>
                  </div>
                </div>

                <div className="px-3.5 py-2.5 flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-2 text-[12px] text-[#7A828F] shrink-0">
                    <Globe className="w-3.5 h-3.5 text-[#8F959E]" />
                    <span>GitHub</span>
                  </span>
                  <div className="flex items-center gap-1.5 min-w-0">
                    <a
                      href={APP_REPO_URL}
                      target="_blank"
                      rel="noopener noreferrer"
                      title={APP_REPO_URL}
                      className="inline-flex items-center gap-1 text-[12px] font-mono text-[#2683F5] hover:underline truncate select-text"
                    >
                      <span className="truncate">{APP_REPO_DISPLAY}</span>
                      <ExternalLink className="w-3 h-3 shrink-0" />
                    </a>
                    <button
                      type="button"
                      onClick={() => void handleCopy("repo", APP_REPO_URL)}
                      title="复制仓库地址"
                      className={`shrink-0 px-1.5 py-0.5 rounded text-[11px] inline-flex items-center gap-1 transition cursor-pointer ${
                        copiedKey === "repo"
                          ? "bg-emerald-50 text-emerald-700"
                          : "bg-[#EEF2F7] text-[#5C6470] hover:bg-[#E2E9F2] hover:text-[#1F2329]"
                      }`}
                    >
                      {copiedKey === "repo" ? (
                        <>
                          <Check className="w-3 h-3" />
                          <span>已复制</span>
                        </>
                      ) : (
                        <>
                          <Copy className="w-3 h-3" />
                          <span>复制</span>
                        </>
                      )}
                    </button>
                  </div>
                </div>
              </div>

              {/* Non-Commercial Research Disclaimer */}
              <div className="mt-3.5 rounded-[10px] bg-[#FFF9F2] border border-[#F4DEC4] px-3.5 py-2.5 text-left">
                <div className="flex items-center gap-1.5 text-[11.5px] font-semibold text-[#9A4E1C] mb-1">
                  <ShieldAlert className="w-3.5 h-3.5 shrink-0 text-[#D97736]" />
                  <span>使用声明</span>
                </div>
                <p className="text-[11.5px] leading-[1.55] text-[#7C4A26]">
                  本项目（{APP_REPO_NAME}）{APP_DISCLAIMER_ZH}。数据全程仅在本地只读处理，不上传任何云端服务。
                </p>
                <p className="text-[10.5px] leading-[1.45] text-[#9B7253] mt-1">
                  {APP_DISCLAIMER_EN}
                </p>
              </div>
            </div>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
