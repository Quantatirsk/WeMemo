import { lazy, StrictMode, Suspense } from "react";
import { createRoot } from "react-dom/client";
import "./style.css";
import { App } from "./App";

const GlimmerView = lazy(() =>
  import("./glimmer/GlimmerView").then((m) => ({ default: m.GlimmerView })),
);
const ForwardRecordView = lazy(() =>
  import("./components/ForwardRecordView").then((m) => ({ default: m.ForwardRecordView })),
);

// Auto-reveal .thin-scroll scrollbars only during active user scrolling (never on idle or conversation switch)
if (typeof window !== "undefined") {
  const scrollTimers = new WeakMap<HTMLElement, ReturnType<typeof setTimeout>>();
  const SCROLL_KEYS = new Set(["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " "]);
  let lastUserScrollAt = 0;

  const markScrollIntent = () => {
    lastUserScrollAt = Date.now();
  };

  window.addEventListener("wheel", markScrollIntent, { capture: true, passive: true });
  window.addEventListener("touchmove", markScrollIntent, { capture: true, passive: true });
  window.addEventListener(
    "keydown",
    (e) => {
      if (SCROLL_KEYS.has(e.key)) markScrollIntent();
    },
    { capture: true, passive: true },
  );
  window.addEventListener(
    "pointerdown",
    (e) => {
      const el = e.target;
      if (!(el instanceof HTMLElement)) return;
      const scroller = el.closest(".thin-scroll") as HTMLElement | null;
      if (!scroller) return;
      const rect = scroller.getBoundingClientRect();
      if (rect.right - e.clientX <= 12 || rect.bottom - e.clientY <= 12) {
        markScrollIntent();
      }
    },
    { capture: true, passive: true },
  );

  window.addEventListener(
    "scroll",
    (e) => {
      const el = e.target;
      if (!(el instanceof HTMLElement) || !el.classList.contains("thin-scroll")) return;
      if (Date.now() - lastUserScrollAt > 1200) return;

      el.classList.add("is-scrolling");
      const prev = scrollTimers.get(el);
      if (prev) clearTimeout(prev);
      scrollTimers.set(
        el,
        setTimeout(() => {
          el.classList.remove("is-scrolling");
          scrollTimers.delete(el);
        }, 750),
      );
    },
    { capture: true, passive: true },
  );
}

function RootView() {
  const view = new URLSearchParams(window.location.search).get("view");

  if (view === "glimmer") {
    return (
      <Suspense fallback={<div className="h-screen w-screen bg-[#faf6ef]" />}>
        <GlimmerView />
      </Suspense>
    );
  }

  if (view === "forward") {
    return (
      <Suspense fallback={<div className="h-screen w-screen bg-white" />}>
        <ForwardRecordView />
      </Suspense>
    );
  }

  return <App />;
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <RootView />
  </StrictMode>,
);
