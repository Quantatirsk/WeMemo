import { useRef } from "react";

export interface SeqTicket {
  /** Returns true iff no newer sequence ticket or invalidation has occurred since this ticket was issued. */
  isCurrent(): boolean;
}

export interface LatestSeq {
  /** Advances the sequence generation, invalidating all earlier tickets, and returns the active ticket. */
  next(): SeqTicket;
  /** Observes the active sequence generation without advancing it (e.g. pagination under an active query). */
  snapshot(): SeqTicket;
  /** Invalidates any in-flight tickets without issuing a new active task. */
  invalidate(): void;
}

/**
 * Creates a pure latest-only async task sequencer so stale out-of-order promises
 * never overwrite newer state transitions.
 */
export function createLatestSeq(): LatestSeq {
  let gen = 0;
  return {
    next(): SeqTicket {
      const issued = ++gen;
      return {
        isCurrent: () => issued === gen,
      };
    },
    snapshot(): SeqTicket {
      const observed = gen;
      return {
        isCurrent: () => observed === gen,
      };
    },
    invalidate(): void {
      gen += 1;
    },
  };
}

/**
 * React hook returning a stable LatestSeq instance across renders.
 */
export function useLatestSeq(): LatestSeq {
  const ref = useRef<LatestSeq | null>(null);
  if (ref.current === null) {
    ref.current = createLatestSeq();
  }
  return ref.current;
}
