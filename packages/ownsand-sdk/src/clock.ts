// SPDX-License-Identifier: Apache-2.0

/**
 * Time source of the SDK. `now` is a monotonic clock in milliseconds; grant
 * lifetimes, recovery windows and stream idle timers use it, so a wall clock
 * offset does not change them. `sleep` resolves after `ms` milliseconds or
 * rejects with the signal's reason when the signal aborts.
 */
export interface Clock {
  now(): number;
  sleep(ms: number, signal?: AbortSignal): Promise<void>;
  /** Wall clock in Unix milliseconds, used only for UUID v7 timestamps. */
  wallNow(): number;
}

/**
 * Largest delay that `setTimeout` accepts. Node and browsers store the delay
 * as a signed 32-bit integer; a larger value fires after about 1 ms instead.
 */
export const MAX_TIMER_DELAY_MS = 2_147_483_647;

/** The real clock: `performance.now()` and `setTimeout`. */
export const systemClock: Clock = {
  now: () => performance.now(),
  wallNow: () => Date.now(),
  sleep(ms, signal) {
    return new Promise((resolve, reject) => {
      if (signal?.aborted) {
        reject(signal.reason);
        return;
      }
      // Wait in chunks of at most MAX_TIMER_DELAY_MS so a longer delay is kept
      // and never wraps to the minimum timer delay.
      let remaining = Math.max(0, ms);
      let timer: ReturnType<typeof setTimeout>;
      const arm = () => {
        const chunk = Math.min(remaining, MAX_TIMER_DELAY_MS);
        remaining -= chunk;
        timer = setTimeout(() => {
          if (remaining > 0) {
            arm();
            return;
          }
          signal?.removeEventListener("abort", onAbort);
          resolve();
        }, chunk);
      };
      const onAbort = () => {
        clearTimeout(timer);
        reject(signal?.reason);
      };
      signal?.addEventListener("abort", onAbort, { once: true });
      arm();
    });
  },
};
