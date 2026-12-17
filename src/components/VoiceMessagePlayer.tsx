import { useCallback, useEffect, useRef, useState } from "react";
import { AlertCircle, Loader2, Mic, Pause, Play } from "lucide-react";

// Shared Web Audio context + decoded AudioBuffer LRU cache + single-active-player coordinator
let sharedAudioCtx: AudioContext | null = null;
const decodedBufferCache = new Map<string, AudioBuffer>();
let stopCurrentPlayer: (() => void) | null = null;

function getAudioContext(): AudioContext {
  if (!sharedAudioCtx) {
    const Ctor =
      window.AudioContext ||
      (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext;
    sharedAudioCtx = new Ctor();
  }
  return sharedAudioCtx;
}

function isSilkPayload(u8: Uint8Array): boolean {
  if (u8.byteLength < 9) return false;
  let head = "";
  const len = Math.min(12, u8.byteLength);
  for (let i = 0; i < len; i++) {
    head += String.fromCharCode(u8[i]);
  }
  return head.includes("#!SILK");
}

function cacheBuffer(key: string, buf: AudioBuffer) {
  if (decodedBufferCache.size >= 36) {
    const oldest = decodedBufferCache.keys().next().value;
    if (oldest !== undefined) decodedBufferCache.delete(oldest);
  }
  decodedBufferCache.set(key, buf);
}

async function loadAndDecodeAudioUrl(url: string): Promise<AudioBuffer> {
  const cached = decodedBufferCache.get(url);
  if (cached) return cached;

  const resp = await fetch(url);
  if (!resp.ok) {
    throw new Error(`无法读取语音文件 (${resp.status})`);
  }
  const rawBuf = await resp.arrayBuffer();
  const u8 = new Uint8Array(rawBuf);
  const ctx = getAudioContext();

  if (isSilkPayload(u8)) {
    const { decode } = await import("silk-wasm");
    const sampleRate = 24000;
    const { data: pcm } = await decode(u8, sampleRate);
    if (!pcm || pcm.byteLength < 2) {
      throw new Error("SILK 语音解码结果为空");
    }
    const sampleCount = Math.floor(pcm.byteLength / 2);
    const view = new DataView(pcm.buffer, pcm.byteOffset, sampleCount * 2);
    const audioBuf = ctx.createBuffer(1, sampleCount, sampleRate);
    const ch = audioBuf.getChannelData(0);
    for (let i = 0; i < sampleCount; i++) {
      ch[i] = view.getInt16(i * 2, true) / 32768;
    }
    cacheBuffer(url, audioBuf);
    return audioBuf;
  }

  // Standard audio formats (WAV / MP3 / M4A / AAC / OGG) via native CoreAudio WebAudio decoder
  const audioBuf = await ctx.decodeAudioData(rawBuf.slice(0));
  cacheBuffer(url, audioBuf);
  return audioBuf;
}

function formatClock(sec: number): string {
  const s = Math.max(0, Math.round(sec));
  const m = Math.floor(s / 60);
  const r = s % 60;
  return `${m}:${String(r).padStart(2, "0")}`;
}

function VoiceWaveIcon({ playing, flip }: { playing: boolean; flip?: boolean }) {
  return (
    <svg
      width="17"
      height="17"
      viewBox="0 0 24 24"
      fill="none"
      className={`shrink-0 ${flip ? "rotate-180" : ""}`}
      aria-hidden="true"
    >
      <circle cx="5.5" cy="12" r="1.8" fill="currentColor" />
      <path
        d="M9.6 8.6a4.8 4.8 0 0 1 0 6.8"
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
        className={playing ? "animate-pulse" : ""}
      />
      <path
        d="M13.4 5.8a8.8 8.8 0 0 1 0 12.4"
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
        style={playing ? { animation: "pulse 1s cubic-bezier(0.4,0,0.6,1) 180ms infinite" } : undefined}
      />
    </svg>
  );
}

export interface VoiceMessagePlayerProps {
  mediaUrl?: string;
  audioWavUrl?: string;
  duration?: number;
  transcript?: string;
  isSelf?: boolean;
  mediaExists?: boolean;
  label?: string;
  variant?: "bubble" | "panel";
}

export function VoiceMessagePlayer({
  mediaUrl,
  audioWavUrl,
  duration: initialDuration,
  transcript,
  isSelf = false,
  mediaExists,
  label,
  variant = "bubble",
}: VoiceMessagePlayerProps) {
  const initialSec =
    typeof initialDuration === "number" && Number.isFinite(initialDuration) && initialDuration > 0
      ? initialDuration
      : 0;

  const canPlay = Boolean(audioWavUrl || (mediaUrl && mediaExists !== false));

  const [loading, setLoading] = useState(false);
  const [playing, setPlaying] = useState(false);
  const [error, setError] = useState("");
  const [duration, setDuration] = useState<number>(initialSec);
  const [progress, setProgress] = useState(0);

  // Refs for HTML5 Audio fast-path (.silk.wav)
  const htmlAudioRef = useRef<HTMLAudioElement | null>(null);
  // Refs for WebAudio fallback path (.silk / silk-wasm)
  const sourceRef = useRef<AudioBufferSourceNode | null>(null);
  const bufferRef = useRef<AudioBuffer | null>(null);
  const startedAtRef = useRef(0);
  const offsetRef = useRef(0);
  const rafRef = useRef<number | null>(null);
  const mountedRef = useRef(true);
  const playGenRef = useRef(0);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    setDuration(initialSec);
  }, [initialSec]);

  const stopRaf = useCallback(() => {
    if (rafRef.current !== null) {
      cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
    }
  }, []);

  const cleanupHtmlAudio = useCallback(() => {
    const el = htmlAudioRef.current;
    htmlAudioRef.current = null;
    if (el) {
      el.onended = null;
      el.onerror = null;
      el.onloadedmetadata = null;
      try {
        el.pause();
      } catch {
        // ignore
      }
      el.src = "";
    }
  }, []);

  const stopPlayback = useCallback(
    (resetOffset: boolean) => {
      playGenRef.current += 1;
      stopRaf();

      // Stop HTML5 Audio if active
      const el = htmlAudioRef.current;
      if (el) {
        try {
          el.pause();
          if (resetOffset) {
            el.currentTime = 0;
          }
        } catch {
          // ignore
        }
      }

      // Stop WebAudio node if active
      const src = sourceRef.current;
      sourceRef.current = null;
      if (src) {
        src.onended = null;
        try {
          src.stop();
        } catch {
          // already stopped
        }
        src.disconnect();
      }

      if (resetOffset) {
        offsetRef.current = 0;
        if (mountedRef.current) setProgress(0);
      } else if (bufferRef.current && sharedAudioCtx) {
        const elapsed = Math.max(0, sharedAudioCtx.currentTime - startedAtRef.current);
        offsetRef.current = Math.min(bufferRef.current.duration, offsetRef.current + elapsed);
      }

      if (mountedRef.current) {
        setLoading(false);
        setPlaying(false);
      }
    },
    [stopRaf],
  );

  const stopThis = useCallback(() => {
    stopPlayback(true);
  }, [stopPlayback]);

  // Clean up on unmount or source URL change
  useEffect(() => {
    stopPlayback(true);
    cleanupHtmlAudio();
    if (stopCurrentPlayer === stopThis) {
      stopCurrentPlayer = null;
    }
    bufferRef.current = null;
    offsetRef.current = 0;
    setPlaying(false);
    setProgress(0);
    setError("");
    setLoading(false);

    return () => {
      stopPlayback(true);
      cleanupHtmlAudio();
      if (stopCurrentPlayer === stopThis) {
        stopCurrentPlayer = null;
      }
    };
  }, [audioWavUrl, mediaUrl, stopPlayback, cleanupHtmlAudio, stopThis]);

  const playViaWebAudio = async (url: string, gen: number) => {
    let audioBuf = bufferRef.current;
    if (!audioBuf) {
      setLoading(true);
      audioBuf = await loadAndDecodeAudioUrl(url);
      if (!mountedRef.current || gen !== playGenRef.current) return;
      bufferRef.current = audioBuf;
      if (audioBuf.duration > 0) setDuration(audioBuf.duration);
      setLoading(false);
    }

    const ctx = getAudioContext();
    if (ctx.state === "suspended") {
      await ctx.resume();
      if (!mountedRef.current || gen !== playGenRef.current) return;
    }

    if (offsetRef.current >= audioBuf.duration - 0.05) {
      offsetRef.current = 0;
    }

    const src = ctx.createBufferSource();
    src.buffer = audioBuf;
    src.connect(ctx.destination);

    const startOffset = offsetRef.current;
    const totalDur = Math.max(0.1, audioBuf.duration);
    startedAtRef.current = ctx.currentTime;
    sourceRef.current = src;
    stopCurrentPlayer = stopThis;
    setPlaying(true);

    src.onended = () => {
      if (sourceRef.current !== src) return;
      sourceRef.current = null;
      stopRaf();
      offsetRef.current = 0;
      if (stopCurrentPlayer === stopThis) stopCurrentPlayer = null;
      if (mountedRef.current) {
        setPlaying(false);
        setProgress(0);
      }
    };

    src.start(0, startOffset);

    const tick = () => {
      if (!mountedRef.current || gen !== playGenRef.current || sourceRef.current !== src) return;
      const pos = startOffset + (ctx.currentTime - startedAtRef.current);
      setProgress(Math.min(1, Math.max(0, pos / totalDur)));
      rafRef.current = requestAnimationFrame(tick);
    };
    rafRef.current = requestAnimationFrame(tick);
  };

  const playViaHtmlAudio = async (wavUrl: string, gen: number) => {
    let existing = htmlAudioRef.current;
    if (!existing) {
      const created = new Audio(wavUrl);
      created.preload = "auto";
      htmlAudioRef.current = created;

      created.onloadedmetadata = () => {
        if (!mountedRef.current || htmlAudioRef.current !== created) return;
        if (Number.isFinite(created.duration) && created.duration > 0) {
          setDuration(created.duration);
        }
      };

      created.onended = () => {
        if (htmlAudioRef.current !== created) return;
        stopRaf();
        if (stopCurrentPlayer === stopThis) stopCurrentPlayer = null;
        if (mountedRef.current) {
          setPlaying(false);
          setProgress(0);
        }
      };
      existing = created;
    }
    const audio = existing;

    if (Number.isFinite(audio.duration) && audio.duration > 0 && audio.currentTime >= audio.duration - 0.05) {
      audio.currentTime = 0;
    }

    setLoading(true);
    try {
      stopCurrentPlayer = stopThis;
      await audio.play();
      if (!mountedRef.current || gen !== playGenRef.current || htmlAudioRef.current !== audio) {
        audio.pause();
        return;
      }
      if (Number.isFinite(audio.duration) && audio.duration > 0) {
        setDuration(audio.duration);
      }
      setLoading(false);
      setPlaying(true);

      const tick = () => {
        if (!mountedRef.current || gen !== playGenRef.current || htmlAudioRef.current !== audio || audio.paused) {
          return;
        }
        const total = Number.isFinite(audio.duration) && audio.duration > 0 ? audio.duration : Math.max(0.1, duration || 1);
        setProgress(Math.min(1, Math.max(0, audio.currentTime / total)));
        rafRef.current = requestAnimationFrame(tick);
      };
      rafRef.current = requestAnimationFrame(tick);
    } catch (err) {
      cleanupHtmlAudio();
      if (!mountedRef.current || gen !== playGenRef.current) return;
      setLoading(false);
      // Gracefully fall back to WebAudio/silk-wasm if mediaUrl exists
      if (mediaUrl) {
        await playViaWebAudio(mediaUrl, gen);
        return;
      }
      if (stopCurrentPlayer === stopThis) stopCurrentPlayer = null;
      throw err;
    }
  };

  const togglePlay = async () => {
    if (loading || !canPlay) return;
    if (playing) {
      stopPlayback(false);
      if (stopCurrentPlayer === stopThis) stopCurrentPlayer = null;
      return;
    }

    setError("");
    if (stopCurrentPlayer && stopCurrentPlayer !== stopThis) {
      stopCurrentPlayer();
    }

    const gen = ++playGenRef.current;
    stopCurrentPlayer = stopThis;

    try {
      if (audioWavUrl) {
        await playViaHtmlAudio(audioWavUrl, gen);
      } else if (mediaUrl) {
        await playViaWebAudio(mediaUrl, gen);
      }
    } catch (e) {
      if (mountedRef.current && gen === playGenRef.current) {
        setLoading(false);
        setPlaying(false);
        setError(e instanceof Error ? e.message : "语音解码失败");
      }
    }
  };

  const cleanTranscript = (transcript || "").trim();

  if (variant === "panel") {
    const curSec = duration * progress;
    return (
      <div className="w-full max-w-sm rounded-2xl border border-[#e5e7eb] bg-white p-5 shadow-xs">
        <div className="flex items-center gap-3.5">
          <button
            type="button"
            onClick={() => void togglePlay()}
            disabled={loading || !canPlay}
            className="w-11 h-11 rounded-full bg-[#2683f5] hover:bg-[#1a73e8] disabled:opacity-50 text-white flex items-center justify-center shrink-0 transition cursor-pointer disabled:cursor-not-allowed"
            title={playing ? "暂停" : "播放"}
          >
            {loading ? (
              <Loader2 className="w-5 h-5 animate-spin" />
            ) : playing ? (
              <Pause className="w-5 h-5" />
            ) : (
              <Play className="w-5 h-5 ml-0.5" />
            )}
          </button>
          <div className="flex-1 min-w-0">
            <div className="text-[13px] font-medium text-[#1f2329] truncate">{label || "语音消息"}</div>
            <div className="mt-2 h-1.5 rounded-full bg-[#eef1f6] overflow-hidden">
              <div
                className="h-full rounded-full bg-[#2683f5] transition-[width] duration-75"
                style={{ width: `${Math.round(progress * 100)}%` }}
              />
            </div>
            <div className="mt-1 flex items-center justify-between text-[11px] text-[#8f959e] tabular-nums">
              <span>{formatClock(curSec)}</span>
              <span>{duration > 0 ? formatClock(duration) : "--:--"}</span>
            </div>
          </div>
        </div>
        {cleanTranscript && (
          <div className="mt-3.5 pt-3 border-t border-[#f0f1f4] text-[12.5px] leading-[1.55] text-[#4e5969] select-text">
            {cleanTranscript}
          </div>
        )}
        {error && (
          <div className="mt-3 text-[11.5px] text-red-500 flex items-center gap-1.5">
            <AlertCircle className="w-3.5 h-3.5 shrink-0" />
            <span>{error}</span>
          </div>
        )}
      </div>
    );
  }

  const displaySec = duration > 0 ? Math.max(1, Math.round(duration)) : null;
  const bubbleWidth = Math.min(232, Math.max(108, 96 + (displaySec ?? 5) * 4));

  return (
    <div className={`flex flex-col gap-1.5 ${isSelf ? "items-end" : "items-start"}`}>
      {canPlay ? (
        <button
          type="button"
          onClick={() => void togglePlay()}
          disabled={loading}
          style={{ width: `${bubbleWidth}px` }}
          title={playing ? "点击暂停" : "点击播放语音"}
          className={`relative overflow-hidden rounded-[8px] px-3 py-2 flex items-center justify-between gap-2 text-[13px] transition cursor-pointer select-none ${
            isSelf
              ? "flex-row-reverse bg-[#a9d2fb] hover:bg-[#99c8f9] text-[#111926]"
              : "bg-[#eceef1] hover:bg-[#e3e6eb] text-[#1f2329]"
          }`}
        >
          {progress > 0 && (
            <span
              className={`pointer-events-none absolute inset-y-0 ${
                isSelf ? "right-0 bg-[#2683f5]/16" : "left-0 bg-[#2683f5]/12"
              }`}
              style={{ width: `${Math.round(progress * 100)}%` }}
            />
          )}

          <span className={`relative z-10 flex items-center gap-2 ${isSelf ? "flex-row-reverse" : ""}`}>
            {loading ? (
              <Loader2 className="w-4 h-4 animate-spin text-[#2683f5] shrink-0" />
            ) : (
              <span className={playing ? "text-[#2683f5]" : isSelf ? "text-[#1d4e89]" : "text-[#4b5563]"}>
                <VoiceWaveIcon playing={playing} flip={isSelf} />
              </span>
            )}
            <span className="font-medium tabular-nums">
              {displaySec ? `${displaySec}"` : playing ? "播放中" : "语音"}
            </span>
          </span>

          {playing && <Pause className="relative z-10 w-3.5 h-3.5 opacity-60 shrink-0" />}
        </button>
      ) : (
        <div
          className={`inline-flex items-center gap-2 rounded-[8px] px-3 py-2 text-[13px] select-none ${
            isSelf ? "bg-[#a9d2fb]/75 text-[#2c4a70]" : "bg-[#f3f4f6] text-[#646a73]"
          }`}
          title="该条语音未在本机三峡行云客户端缓存下载"
        >
          <Mic className="w-3.5 h-3.5 opacity-60 shrink-0" />
          <span className="tabular-nums">{displaySec ? `语音 ${displaySec}"` : "语音消息"}</span>
          <span className="text-[11px] opacity-65">· 未缓存</span>
        </div>
      )}

      {cleanTranscript && (
        <div className="max-w-[300px] rounded-[7px] border border-[#e8ebf0] bg-[#f8f9fb] px-2.5 py-1.5 text-[12.5px] leading-[1.52] text-[#374151] select-text">
          <span className="text-[10.5px] text-[#8f959e] mr-1.5 select-none">转文字</span>
          <span className="whitespace-pre-wrap break-words">{cleanTranscript}</span>
        </div>
      )}

      {error && (
        <span className="text-[11px] text-red-500 inline-flex items-center gap-1 px-0.5">
          <AlertCircle className="w-3 h-3 shrink-0" />
          <span>{error}</span>
        </span>
      )}
    </div>
  );
}
