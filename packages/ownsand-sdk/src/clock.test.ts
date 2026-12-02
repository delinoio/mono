// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rstest, test } from "@rstest/core";
import { MAX_TIMER_DELAY_MS, systemClock } from "./clock.ts";

afterEach(() => {
  rstest.useRealTimers();
});

/** Tracks whether a sleep promise has settled. */
function track(promise: Promise<void>) {
  const state = { done: false, error: undefined as unknown };
  promise.then(
    () => {
      state.done = true;
    },
    (error: unknown) => {
      state.done = true;
      state.error = error;
    },
  );
  return state;
}

describe("systemClock.sleep", () => {
  test("waits the requested time for the default poll interval", async () => {
    rstest.useFakeTimers();
    const state = track(systemClock.sleep(1000));
    await rstest.advanceTimersByTimeAsync(999);
    expect(state.done).toBe(false);
    await rstest.advanceTimersByTimeAsync(1);
    expect(state.done).toBe(true);
  });

  test("waits the largest native timer delay in one timer", async () => {
    rstest.useFakeTimers();
    const state = track(systemClock.sleep(MAX_TIMER_DELAY_MS));
    await rstest.advanceTimersByTimeAsync(MAX_TIMER_DELAY_MS - 1);
    expect(state.done).toBe(false);
    await rstest.advanceTimersByTimeAsync(1);
    expect(state.done).toBe(true);
  });

  test("keeps a delay one above the native limit", async () => {
    rstest.useFakeTimers();
    const state = track(systemClock.sleep(MAX_TIMER_DELAY_MS + 1));
    // A wrapped delay would settle after about 1 ms.
    await rstest.advanceTimersByTimeAsync(10);
    expect(state.done).toBe(false);
    await rstest.advanceTimersByTimeAsync(MAX_TIMER_DELAY_MS - 10);
    expect(state.done).toBe(false);
    await rstest.advanceTimersByTimeAsync(1);
    expect(state.done).toBe(true);
  });

  test("keeps a delay of several chunks", async () => {
    rstest.useFakeTimers();
    const total = MAX_TIMER_DELAY_MS * 2 + 5;
    const state = track(systemClock.sleep(total));
    await rstest.advanceTimersByTimeAsync(total - 1);
    expect(state.done).toBe(false);
    await rstest.advanceTimersByTimeAsync(1);
    expect(state.done).toBe(true);
  });

  test("rejects and clears its timer when aborted during a later chunk", async () => {
    rstest.useFakeTimers();
    const abort = new AbortController();
    const state = track(
      systemClock.sleep(MAX_TIMER_DELAY_MS + 1, abort.signal),
    );
    await rstest.advanceTimersByTimeAsync(MAX_TIMER_DELAY_MS);
    expect(rstest.getTimerCount()).toBe(1);
    abort.abort(new Error("stop"));
    await rstest.advanceTimersByTimeAsync(0);
    expect(state.done).toBe(true);
    expect((state.error as Error).message).toBe("stop");
    expect(rstest.getTimerCount()).toBe(0);
  });

  test("rejects at once when the signal is already aborted", async () => {
    const abort = new AbortController();
    abort.abort(new Error("early"));
    await expect(systemClock.sleep(1000, abort.signal)).rejects.toThrow(
      "early",
    );
  });
});
