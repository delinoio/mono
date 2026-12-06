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

  test("rounds a fractional delay up to the next whole millisecond", async () => {
    rstest.useFakeTimers();
    const state = track(systemClock.sleep(20.9));
    await rstest.advanceTimersByTimeAsync(20);
    expect(state.done).toBe(false);
    await rstest.advanceTimersByTimeAsync(1);
    expect(state.done).toBe(true);
  });

  test("keeps waiting when the timer fires before the monotonic deadline", async () => {
    rstest.useFakeTimers();
    const state = track(systemClock.sleep(10));
    // The timer fires on schedule, but from now on the monotonic clock reads
    // 0.5 ms less than the timer clock, as when a native timer wakes early.
    const realNow = performance.now.bind(performance);
    rstest.spyOn(performance, "now").mockImplementation(() => realNow() - 0.5);
    await rstest.advanceTimersByTimeAsync(10);
    // The first timer fired, but the deadline is not reached: a new timer
    // waits for the rest.
    expect(state.done).toBe(false);
    expect(rstest.getTimerCount()).toBe(1);
    await rstest.advanceTimersByTimeAsync(1);
    expect(state.done).toBe(true);
    expect(rstest.getTimerCount()).toBe(0);
  });

  test("does not resolve before the deadline across repeated early wakes", async () => {
    rstest.useFakeTimers();
    const state = track(systemClock.sleep(3));
    // The monotonic clock reads 2 ms less than the timer clock, so the first
    // timer and the re-armed one both wake before the deadline.
    const realNow = performance.now.bind(performance);
    rstest.spyOn(performance, "now").mockImplementation(() => realNow() - 2);
    await rstest.advanceTimersByTimeAsync(3);
    expect(state.done).toBe(false);
    await rstest.advanceTimersByTimeAsync(1);
    expect(state.done).toBe(false);
    await rstest.advanceTimersByTimeAsync(1);
    expect(state.done).toBe(true);
  });

  test("resolves a zero delay without waiting for a later deadline", async () => {
    rstest.useFakeTimers();
    const state = track(systemClock.sleep(0));
    await rstest.advanceTimersByTimeAsync(0);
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
