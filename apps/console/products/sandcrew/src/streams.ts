// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { useEffect, useRef, useState, useSyncExternalStore } from "react";

/** The state of a long-running server stream. */
export enum StreamStatus {
  Connecting = "connecting",
  Live = "live",
  /** The page is hidden, so the stream is closed until it is visible. */
  Paused = "paused",
  /** A retryable failure; the stream connects again after a delay. */
  Reconnecting = "reconnecting",
  /** A terminal failure; the stream stays closed. */
  Failed = "failed",
}

/** Errors after which a reconnect cannot succeed. */
export function isTerminalStreamError(error: unknown): boolean {
  return (
    error instanceof ConnectError &&
    (error.code === Code.NotFound ||
      error.code === Code.PermissionDenied ||
      error.code === Code.Unauthenticated ||
      error.code === Code.InvalidArgument ||
      error.code === Code.FailedPrecondition)
  );
}

/**
 * How long a stream may stay silent before the console closes it and connects
 * again. The server sends a keepalive at least every 30 s, so a silence of
 * twice that is a connection that no longer delivers frames, for example after
 * a network change or a proxy that holds the response open.
 */
export const STREAM_IDLE_TIMEOUT_MS = 60_000;

/** The delay before reconnect attempt `n` (from 0): 1 s doubling up to 30 s. */
export function reconnectDelayMs(attempt: number): number {
  return Math.min(30_000, 1_000 * 2 ** attempt);
}

function subscribeToPageVisibility(onChange: () => void): () => void {
  document.addEventListener("visibilitychange", onChange);
  return () => document.removeEventListener("visibilitychange", onChange);
}

const pageVisibleSnapshot = () => document.visibilityState !== "hidden";

/**
 * Whether the page is visible, from the Page Visibility API. The store is
 * read again when the subscription starts, so a change between the first
 * render and the subscription is not lost.
 */
export function usePageVisible(): boolean {
  return useSyncExternalStore(
    subscribeToPageVisibility,
    pageVisibleSnapshot,
    () => true,
  );
}

/**
 * Keeps a server stream open: `open` starts one stream and resolves when it
 * ends cleanly (the server rotates streams before 14 minutes); the hook then
 * opens it again at once. After a retryable error it waits with backoff;
 * after a terminal error it stops and reports the error. `retry` starts it
 * again after a terminal error.
 *
 * `open` calls `onActivity` for every frame it receives, including keepalives.
 * A stream that shows no activity for `STREAM_IDLE_TIMEOUT_MS`, counted from
 * its start, is cancelled through the signal and handled like a retryable
 * failure: status `Reconnecting`, then backoff and a new stream. The idle
 * timer stops when the stream ends, the page is hidden or the owner leaves.
 * After a live stream ends cleanly, status returns to `Connecting` until the
 * replacement stream receives its first frame and calls `onLive`.
 */
export function useStream(
  open: (
    signal: AbortSignal,
    onLive: () => void,
    onActivity: () => void,
  ) => Promise<void>,
  options: { enabled: boolean; key: string },
) {
  const [status, setStatus] = useState(StreamStatus.Connecting);
  const [error, setError] = useState<unknown>();
  const [generation, setGeneration] = useState(0);
  const openRef = useRef(open);
  openRef.current = open;

  useEffect(() => {
    if (!options.enabled) {
      setStatus(StreamStatus.Paused);
      return;
    }
    const controller = new AbortController();
    const { signal } = controller;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const wait = (ms: number) =>
      new Promise<void>((resolve) => {
        timer = setTimeout(resolve, ms);
      });
    void (async () => {
      let attempt = 0;
      setError(undefined);
      setStatus(StreamStatus.Connecting);
      while (!signal.aborted) {
        const started = Date.now();
        // Each attempt has its own signal, so an idle stream can be cancelled
        // without ending the loop.
        const attemptController = new AbortController();
        const abortAttempt = () => attemptController.abort();
        signal.addEventListener("abort", abortAttempt, { once: true });
        let idle = false;
        let idleTimer: ReturnType<typeof setTimeout> | undefined;
        const armIdleTimer = () => {
          clearTimeout(idleTimer);
          idleTimer = setTimeout(() => {
            idle = true;
            attemptController.abort();
          }, STREAM_IDLE_TIMEOUT_MS);
        };
        armIdleTimer();
        try {
          try {
            await openRef.current(
              attemptController.signal,
              () => {
                attempt = 0;
                setError(undefined);
                setStatus(StreamStatus.Live);
              },
              armIdleTimer,
            );
          } finally {
            // The stream is over. Stop its idle timer before any wait below:
            // the cleanup cancels a wait without settling it, so no code after
            // a wait is sure to run.
            clearTimeout(idleTimer);
            signal.removeEventListener("abort", abortAttempt);
          }
          // A callback usually returns quietly when it sees the abort, so the
          // cancelled attempt is not a clean end.
          if (idle) throw new ConnectError("stream idle", Code.Unavailable);
          // The owner left or the page was hidden: no timer may outlive it.
          if (signal.aborted) return;
          // The old stream is gone and the replacement has not confirmed its
          // subscription yet, so an open Live indicator would be false.
          setStatus((current) =>
            current === StreamStatus.Live ? StreamStatus.Connecting : current,
          );
          // A clean end: connect again at once, but not in a tight loop
          // when a server ends every stream right away.
          if (Date.now() - started < 1_000) await wait(1_000);
        } catch (e) {
          if (signal.aborted) return;
          // The abort that the idle timer caused surfaces as an abort error.
          if (idle) e = new ConnectError("stream idle", Code.Unavailable);
          if (isTerminalStreamError(e)) {
            setError(e);
            setStatus(StreamStatus.Failed);
            return;
          }
          setError(e);
          setStatus(StreamStatus.Reconnecting);
          await wait(reconnectDelayMs(attempt));
          attempt++;
        }
      }
    })();
    return () => {
      controller.abort();
      if (timer !== undefined) clearTimeout(timer);
    };
  }, [options.enabled, options.key, generation]);

  return {
    status,
    error,
    retry: () => setGeneration((g) => g + 1),
  };
}
