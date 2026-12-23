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
      // Wait for a monotonic deadline, not for a sum of timer delays. A
      // timer may fire up to 1 ms early (`setTimeout` truncates a fractional
      // delay and its clock differs from `performance.now()`), so each wake
      // re-checks the deadline and re-arms the timer when it is not reached.
      // A positive delay is rounded up and kept within MAX_TIMER_DELAY_MS, so
      // a longer wait never wraps to the minimum timer delay.
      const target = performance.now() + Math.max(0, ms);
      // Observe a dependent signal, not the caller's own listener list. An
      // earlier abort listener on the caller's signal may call
      // `stopImmediatePropagation()`, which would skip a later listener there;
      // a dependent signal made by `AbortSignal.any` is signaled outside that
      // list. Remove this wrapper when `stopImmediatePropagation()` can no
      // longer hide an abort from later listeners.
      const observed =
        signal === undefined ? undefined : AbortSignal.any([signal]);
      let timer: ReturnType<typeof setTimeout>;
      const arm = () => {
        const delay = Math.min(
          Math.ceil(Math.max(0, target - performance.now())),
          MAX_TIMER_DELAY_MS,
        );
        timer = setTimeout(() => {
          if (performance.now() < target) {
            arm();
            return;
          }
          observed?.removeEventListener("abort", onAbort);
          // Safety net: reject when the abort event was missed.
          if (signal?.aborted) {
            reject(signal.reason);
            return;
          }
          resolve();
        }, delay);
      };
      const onAbort = () => {
        clearTimeout(timer);
        reject(signal?.reason);
      };
      observed?.addEventListener("abort", onAbort, { once: true });
      arm();
    });
  },
};
