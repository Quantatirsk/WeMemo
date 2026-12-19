import * as React from "react";
import { Block, type BlockProps, type ExtraProps } from "streamdown";
import { useIsPresent } from "motion/react";
import "./agent.css";

const segmenter = new Intl.Segmenter(undefined, { granularity: "grapheme" });
type Timeline = { starts: Map<string, number>; next: number; scopes: Map<string, Timeline> };

const CHAR_STAGGER_MS = 12;
const MAX_WAVE_LEAD_MS = 180;
const SETTLE_MS = 520;

const FadeContext = React.createContext<{
  timeline: Timeline;
  enabled: boolean;
  liveRef: React.MutableRefObject<boolean>;
  settlingInitialRef: React.MutableRefObject<boolean>;
  receivedAt?: number;
} | null>(null);
const BlockIndex = React.createContext(0);

/**
 * Ported directly from MetaAgent `StreamingText.tsx` + `streaming-reveal.ts`:
 * owns one monotonic reveal timeline per live streaming response so Streamdown
 * reparenting never replays already-settled characters.
 */
export function useStreamingAnswer(content: string, isStreaming: boolean) {
  const isPresent = useIsPresent();
  const target = content.replace(/^(?:[ \t]*\r?\n)+/, "");
  const hasStreamed = React.useRef(isStreaming);
  if (isStreaming) hasStreamed.current = true;
  return {
    visibleContent: target,
    isRevealing: isStreaming && isPresent,
    hasStreamed: hasStreamed.current,
  };
}

export function StreamingTextProvider({
  streaming = false,
  live,
  settleInitial = false,
  children,
  scope,
  receivedAt,
}: {
  streaming?: boolean;
  /** Whether new tokens are actively arriving. When false after streaming, in-flight animations finish smoothly without re-animating post-EOF rewrites. */
  live?: boolean;
  /** When re-attaching mid-stream to an already-populated message, render existing chars immediately settled and animate only subsequent appends. */
  settleInitial?: boolean;
  children: React.ReactNode;
  scope?: string;
  receivedAt?: number;
}) {
  const parent = React.useContext(FadeContext);
  const present = useIsPresent();
  const hasStreamed = React.useRef(streaming);
  if (streaming) hasStreamed.current = true;
  const timeline = React.useRef<Timeline>({ starts: new Map(), next: 0, scopes: new Map() });
  let scopedTimeline = timeline.current;
  if (parent && scope !== undefined) {
    scopedTimeline = parent.timeline.scopes.get(scope) ?? scopedTimeline;
    parent.timeline.scopes.set(scope, scopedTimeline);
  }
  const enabled = present;
  const liveRef = React.useRef(live ?? streaming);
  liveRef.current = live ?? streaming;
  const settlingInitialRef = React.useRef(settleInitial);
  React.useEffect(() => {
    settlingInitialRef.current = false;
  }, []);
  const value = React.useMemo(
    () => ({ timeline: scopedTimeline, enabled, liveRef, settlingInitialRef, receivedAt }),
    [scopedTimeline, enabled, receivedAt],
  );
  return (
    <FadeContext.Provider value={parent && scope === undefined ? parent : hasStreamed.current ? value : null}>
      {children}
    </FadeContext.Provider>
  );
}

export function StreamingMarkdownBlock(props: BlockProps) {
  return (
    <BlockIndex.Provider value={props.index}>
      <Block {...props} />
    </BlockIndex.Provider>
  );
}

function claimCharacterStart(
  fade: {
    timeline: Timeline;
    enabled: boolean;
    liveRef: React.MutableRefObject<boolean>;
    settlingInitialRef: React.MutableRefObject<boolean>;
    receivedAt?: number;
  },
  block: number,
  identity: string,
  now: number,
  receivedAt?: number,
): number {
  const key = `${block}:${identity}`;
  let start = fade.timeline.starts.get(key);
  if (start === undefined) {
    if (!fade.enabled || !fade.liveRef.current || fade.settlingInitialRef.current) {
      start = now - SETTLE_MS;
    } else {
      const arrival = receivedAt ?? fade.receivedAt ?? now;
      start = Math.max(arrival, Math.min(fade.timeline.next, arrival + MAX_WAVE_LEAD_MS));
      fade.timeline.next = Math.max(fade.timeline.next, start + CHAR_STAGGER_MS);
    }
    fade.timeline.starts.set(key, start);
  }
  return start;
}

function useCharacterRef<T extends HTMLElement>(identity?: string, receivedAt?: number) {
  const fade = React.useContext(FadeContext);
  const block = React.useContext(BlockIndex);
  const ref = React.useRef<T>(null);
  React.useLayoutEffect(() => {
    if (!fade || !identity || !ref.current) return;
    const now = performance.now();
    const start = claimCharacterStart(fade, block, identity, now, receivedAt);
    ref.current.style.setProperty("--stream-delay", `${Math.round(start - now)}ms`);
  }, [fade, block, identity, receivedAt]);
  return ref;
}

export function StreamingSpan({ node, ...props }: React.ComponentProps<"span"> & ExtraProps) {
  const keys = node?.properties?.["data-stream-keys"] as string[] | undefined;
  if (keys) return <StreamingText text={String(props.children ?? "")} characterKeys={keys} />;
  return <StreamingCharacter {...props} />;
}

function StreamingCharacter({
  receivedAt,
  initialDelayMs,
  style,
  ...props
}: React.ComponentProps<"span"> & { receivedAt?: number; initialDelayMs?: number }) {
  const identity = (props as Record<string, unknown>)["data-stream-character"] as string | undefined;
  const ref = useCharacterRef<HTMLSpanElement>(identity, receivedAt);
  // Set --stream-delay on first paint so WebKit (WKWebView) starts the CSS keyframe with exact stagger immediately.
  const mergedStyle =
    initialDelayMs !== undefined
      ? ({ ...style, "--stream-delay": `${Math.round(initialDelayMs)}ms` } as React.CSSProperties)
      : style;
  return <span key={identity} {...props} style={mergedStyle} ref={ref} />;
}

export function StreamingListItem({ node: _node, className, ...props }: React.ComponentProps<"li"> & ExtraProps) {
  const identity = (props as Record<string, unknown>)["data-stream-marker"] as string | undefined;
  const ref = useCharacterRef<HTMLLIElement>(identity);
  return <li {...props} className={className} ref={ref} />;
}

export const StreamingText = React.memo(function StreamingText({
  text,
  identity = "text",
  startOffset = 0,
  characterKeys,
  receivedAt,
}: {
  text: string;
  identity?: string;
  startOffset?: number;
  characterKeys?: string[];
  receivedAt?: number;
}) {
  const fade = React.useContext(FadeContext);
  const block = React.useContext(BlockIndex);
  const [, refresh] = React.useReducer((n: number) => n + 1, 0);
  const timer = React.useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const settledSnapshot = React.useRef<{
    text: string;
    block: number;
    identity: string;
    startOffset: number;
    timeline: Timeline;
  } | null>(null);
  let pending = false;

  React.useEffect(() => {
    if (pending && !timer.current) {
      timer.current = setTimeout(() => {
        timer.current = undefined;
        refresh();
      }, SETTLE_MS + 60);
    }
  });
  React.useEffect(
    () => () => {
      clearTimeout(timer.current);
      timer.current = undefined;
    },
    [],
  );

  if (!fade) return <>{text}</>;
  const prevSettled = settledSnapshot.current;
  if (
    prevSettled &&
    prevSettled.timeline === fade.timeline &&
    prevSettled.block === block &&
    prevSettled.identity === identity &&
    prevSettled.startOffset === startOffset &&
    prevSettled.text === text
  ) {
    return <>{text}</>;
  }

  const now = performance.now();
  const children: React.ReactNode[] = [];
  let settled = "";
  let characterIndex = 0;

  const flush = () => {
    if (!settled) return;
    children.push(settled);
    settled = "";
  };

  for (const { segment, index } of segmenter.segment(text)) {
    const key = characterKeys?.[characterIndex++] ?? `${identity}:${startOffset + index}:${segment}`;
    const start = claimCharacterStart(fade, block, key, now, receivedAt);
    if (now - start >= SETTLE_MS) {
      settled += segment;
    } else {
      flush();
      pending = true;
      children.push(
        <StreamingCharacter
          key={key}
          data-stream-character={key}
          receivedAt={receivedAt}
          initialDelayMs={start - now}
        >
          {segment}
        </StreamingCharacter>,
      );
    }
  }
  flush();
  if (!pending) {
    settledSnapshot.current = { text, block, identity, startOffset, timeline: fade.timeline };
  }
  return <>{children}</>;
});
