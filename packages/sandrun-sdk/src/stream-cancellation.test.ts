// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { collectUnhandledRejections } from "./testing/queued-cleanup.ts";
import { withStreamCancellation } from "./stream-cancellation.ts";

/**
 * An upstream whose pending next() settles inside the abort dispatch, as a
 * transport does when its abort listener ends the response body, while
 * return() stays stalled on `gate` until the test releases it.
 */
function transportUpstream(signal: AbortSignal) {
  const gate = Promise.withResolvers<void>();
  const reading = Promise.withResolvers<void>();
  const counts = { reads: 0, closes: 0 };
  const stream: AsyncIterable<string> = {
    [Symbol.asyncIterator]() {
      return {
        next() {
          counts.reads++;
          reading.resolve();
          return new Promise<IteratorResult<string>>((resolve) => {
            signal.addEventListener(
              "abort",
              () => resolve({ done: true, value: undefined }),
              { once: true },
            );
          });
        },
        async return() {
          counts.closes++;
          await gate.promise;
          return { done: true, value: undefined };
        },
      };
    },
  };
  return { stream, counts, gate, reading: reading.promise };
}

describe("withStreamCancellation read", () => {
  test("finishes an interrupted read when the upstream read settles during the abort and cleanup stalls", async () => {
    const abort = new AbortController();
    let upstream!: ReturnType<typeof transportUpstream>;
    const events = withStreamCancellation<string>(
      abort.signal,
      async function* ({ signal, read }) {
        upstream = transportUpstream(signal);
        yield* read(upstream.stream);
      },
    );
    const unhandled = await collectUnhandledRejections(async () => {
      const pending = events.next();
      await upstream.reading;
      abort.abort(new Error("stop"));
      // The cleanup gate is still closed, so this settles only when the
      // generator stops waiting for the stalled return().
      const outcome = await Promise.race([
        pending,
        new Promise<"stalled">((resolve) =>
          setTimeout(() => resolve("stalled"), 200),
        ),
      ]);
      expect(outcome).toEqual({ done: true, value: undefined });
      expect(upstream.counts.closes).toBe(1);
      // A cleanup failure after the consumer finished stays observed.
      upstream.gate.reject(new Error("late cleanup failure"));
      await new Promise((resolve) => setTimeout(resolve, 20));
      expect(await events.next()).toEqual({ done: true, value: undefined });
      expect(upstream.counts.closes).toBe(1);
    });
    expect(unhandled).toEqual([]);
  });

  test("waits for cleanup and reports its failure on an explicit return", async () => {
    const abort = new AbortController();
    let upstream!: ReturnType<typeof transportUpstream>;
    const events = withStreamCancellation<string>(
      abort.signal,
      async function* ({ signal, read }) {
        upstream = transportUpstream(signal);
        yield* read(upstream.stream, () => false);
      },
    );
    const pending = events.next();
    await upstream.reading;
    let returned = false;
    const closing = events.return().then(
      () => {
        returned = true;
      },
      (error: unknown) => {
        returned = true;
        throw error;
      },
    );
    const failure = closing.catch((error: unknown) => error);
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(returned).toBe(false);
    expect(await pending).toEqual({ done: true, value: undefined });
    const cleanupError = new Error("cleanup failed");
    upstream.gate.reject(cleanupError);
    expect(await failure).toBe(cleanupError);
    expect(upstream.counts.closes).toBe(1);
  });

  test("completes an explicit return after cleanup finishes", async () => {
    const abort = new AbortController();
    let upstream!: ReturnType<typeof transportUpstream>;
    const events = withStreamCancellation<string>(
      abort.signal,
      async function* ({ signal, read }) {
        upstream = transportUpstream(signal);
        yield* read(upstream.stream);
      },
    );
    const pending = events.next();
    await upstream.reading;
    const closing = events.return();
    upstream.gate.resolve();
    expect(await closing).toEqual({ done: true, value: undefined });
    expect(await pending).toEqual({ done: true, value: undefined });
    expect(upstream.counts.closes).toBe(1);
  });
});
