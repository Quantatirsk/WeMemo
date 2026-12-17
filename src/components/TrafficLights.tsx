import { currentWindow, isMyGo } from "mygo-runtime";

/**
 * Compact, pixel-faithful macOS window control buttons designed to fit symmetrically
 * inside a slim 58px navigation rail (3 × 10.5px circles + 5.5px gap = 42.5px span).
 */
export function TrafficLights() {
  const onClose = () => {
    if (isMyGo()) void currentWindow.close();
  };
  const onMinimize = () => {
    if (isMyGo()) void currentWindow.minimize();
  };
  const onZoom = (e: React.MouseEvent) => {
    if (!isMyGo()) return;
    if (e.altKey) {
      void currentWindow.toggleMaximize();
    } else {
      void currentWindow.toggleFullScreen();
    }
  };

  return (
    <div className="tl-group group inline-flex items-center gap-[5.5px] no-drag" role="group" aria-label="窗口控制">
      <button
        type="button"
        onClick={onClose}
        title="关闭窗口"
        aria-label="关闭窗口"
        className="tl-dot w-[10.5px] h-[10.5px] rounded-full bg-[#ff5f57] border border-black/[0.12] flex items-center justify-center transition-opacity active:brightness-90 cursor-default"
      >
        <svg viewBox="0 0 8 8" className="w-[6px] h-[6px] opacity-0 group-hover:opacity-100 transition-opacity text-[#4d0000]">
          <path d="M1.6 1.6L6.4 6.4M6.4 1.6L1.6 6.4" stroke="currentColor" strokeWidth="1.25" strokeLinecap="round" />
        </svg>
      </button>

      <button
        type="button"
        onClick={onMinimize}
        title="最小化"
        aria-label="最小化"
        className="tl-dot w-[10.5px] h-[10.5px] rounded-full bg-[#febc2e] border border-black/[0.12] flex items-center justify-center transition-opacity active:brightness-90 cursor-default"
      >
        <svg viewBox="0 0 8 8" className="w-[6px] h-[6px] opacity-0 group-hover:opacity-100 transition-opacity text-[#7a4b00]">
          <path d="M1.5 4H6.5" stroke="currentColor" strokeWidth="1.25" strokeLinecap="round" />
        </svg>
      </button>

      <button
        type="button"
        onClick={onZoom}
        title="全屏（按住 Option 点击最大化）"
        aria-label="全屏"
        className="tl-dot w-[10.5px] h-[10.5px] rounded-full bg-[#28c840] border border-black/[0.12] flex items-center justify-center transition-opacity active:brightness-90 cursor-default"
      >
        <svg viewBox="0 0 8 8" className="w-[6px] h-[6px] opacity-0 group-hover:opacity-100 transition-opacity text-[#004d0c]">
          <path d="M2 5.4V2H5.4M6 2.6V6H2.6" stroke="currentColor" strokeWidth="1.15" strokeLinecap="round" strokeLinejoin="round" fill="none" />
        </svg>
      </button>
    </div>
  );
}
