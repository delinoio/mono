// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef } from "react";

/**
 * The longest delay that `setTimeout` supports. A larger delay overflows a
 * signed 32-bit integer and fires at once, so a longer wait is split into
 * several timers.
 */
export const MAX_TIMER_DELAY_MS = 2 ** 31 - 1;

/** The start of the UTC calendar month that contains the instant `nowMs`. */
export function utcMonthStartMs(nowMs: number): number {
  const now = new Date(nowMs);
  return Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1);
}

/** The start of the next UTC calendar month after the instant `nowMs`. */
export function nextUtcMonthStartMs(nowMs: number): number {
  const now = new Date(nowMs);
  return Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 1);
}

/**
 * The delay of the next timer that waits for the UTC month boundary: the time
 * to the boundary, at least 1 ms and at most the `setTimeout` limit.
 */
export function rolloverTimerDelayMs(nowMs: number, boundaryMs: number) {
  return Math.min(Math.max(boundaryMs - nowMs, 1), MAX_TIMER_DELAY_MS);
}

/**
 * Calls `onRollover` each time the clock crosses into a new UTC calendar
 * month while `enabled` is true and the component stays mounted. It starts no
 * timer while `enabled` is false, and it clears the timer on cleanup.
 *
 * A timer that fires before the boundary (the delay was capped, or the clock
 * moved) re-arms for the remaining time and does not call `onRollover`.
 */
export function useUtcMonthRollover(enabled: boolean, onRollover: () => void) {
  const latest = useRef(onRollover);
  latest.current = onRollover;
  useEffect(() => {
    if (!enabled) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const arm = () => {
      const boundary = nextUtcMonthStartMs(Date.now());
      timer = setTimeout(
        () => {
          if (Date.now() >= boundary) latest.current();
          arm();
        },
        rolloverTimerDelayMs(Date.now(), boundary),
      );
    };
    arm();
    return () => clearTimeout(timer);
  }, [enabled]);
}
