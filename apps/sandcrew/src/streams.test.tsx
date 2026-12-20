// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { act, cleanup, renderHook } from "@testing-library/react";
import {
  reconnectDelayMs,
  STREAM_IDLE_TIMEOUT_MS,
  StreamStatus,
  useStream,
} from "./streams.ts";

type Open = Parameters<typeof useStream>[0];

/** One open stream attempt: it holds until the signal aborts. */
function holdUntilAborted(signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    signal.addEventListener("abort", () => resolve(), { once: true });
  });
}

describe("useStream idle detection", () => {
  beforeEach(() => {
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  });
  afterEach(() => {
    cleanup();
    rs.useRealTimers();
  });

  const advance = (ms: number) =>
    act(async () => {
      await rs.advanceTimersByTimeAsync(ms);
    });

  test("cancels a silent stream and connects again after the backoff", async () => {
    const signals: AbortSignal[] = [];
    const open: Open = async (signal, onLive) => {
      signals.push(signal);
      if (signals.length === 1) onLive();
      await holdUntilAborted(signal);
    };
    const { result } = renderHook(() =>
      useStream(open, { enabled: true, key: "a" }),
    );
    await advance(0);
    expect(signals).toHaveLength(1);
    expect(result.current.status).toBe(StreamStatus.Live);

    await advance(STREAM_IDLE_TIMEOUT_MS - 1);
    expect(signals[0].aborted).toBe(false);
    expect(result.current.status).toBe(StreamStatus.Live);

    await advance(1);
    expect(signals[0].aborted).toBe(true);
    expect(result.current.status).toBe(StreamStatus.Reconnecting);
    expect(signals).toHaveLength(1);

    await advance(reconnectDelayMs(0));
    expect(signals).toHaveLength(2);
    expect(signals[1].aborted).toBe(false);
  });

  test("counts a stream that never shows activity from its start", async () => {
    let opens = 0;
    const open: Open = async (signal) => {
      opens++;
      await holdUntilAborted(signal);
    };
    const { result } = renderHook(() =>
      useStream(open, { enabled: true, key: "a" }),
    );
    await advance(STREAM_IDLE_TIMEOUT_MS);
    expect(result.current.status).toBe(StreamStatus.Reconnecting);
    // The stream never became live, so the backoff keeps growing.
    await advance(reconnectDelayMs(0));
    expect(opens).toBe(2);
    await advance(STREAM_IDLE_TIMEOUT_MS + reconnectDelayMs(1) - 1);
    expect(opens).toBe(2);
    await advance(1);
    expect(opens).toBe(3);
  });

  test("keeps a stream with keepalives open", async () => {
    const signals: AbortSignal[] = [];
    // Only setTimeout is faked, so the keepalives run on timeouts.
    const open: Open = async (signal, onLive, onActivity) => {
      signals.push(signal);
      onLive();
      let timer: ReturnType<typeof setTimeout>;
      const tick = () => {
        onActivity();
        timer = setTimeout(tick, 20_000);
      };
      timer = setTimeout(tick, 20_000);
      await holdUntilAborted(signal);
      clearTimeout(timer);
    };
    const { result } = renderHook(() =>
      useStream(open, { enabled: true, key: "a" }),
    );
    await advance(STREAM_IDLE_TIMEOUT_MS * 5);
    expect(signals).toHaveLength(1);
    expect(signals[0].aborted).toBe(false);
    expect(result.current.status).toBe(StreamStatus.Live);
  });

  test("clears the idle timer when the page is hidden or the owner leaves", async () => {
    const signals: AbortSignal[] = [];
    const open: Open = async (signal) => {
      signals.push(signal);
      await holdUntilAborted(signal);
    };
    const { result, rerender, unmount } = renderHook(
      ({ enabled }) => useStream(open, { enabled, key: "a" }),
      { initialProps: { enabled: true } },
    );
    await advance(STREAM_IDLE_TIMEOUT_MS - 1);
    rerender({ enabled: false });
    await advance(0);
    expect(signals[0].aborted).toBe(true);
    expect(result.current.status).toBe(StreamStatus.Paused);
    // A leftover timer would reconnect and report Reconnecting.
    await advance(STREAM_IDLE_TIMEOUT_MS * 3);
    expect(signals).toHaveLength(1);
    expect(result.current.status).toBe(StreamStatus.Paused);
    expect(rs.getTimerCount()).toBe(0);

    rerender({ enabled: true });
    await advance(0);
    expect(signals).toHaveLength(2);
    unmount();
    await advance(0);
    expect(signals[1].aborted).toBe(true);
    expect(rs.getTimerCount()).toBe(0);
  });
});
