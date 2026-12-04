// SPDX-License-Identifier: Apache-2.0

/**
 * An upstream stream that models a native async generator: after its initial
 * values, `next()` waits on one deferred, and `return()` queues behind that
 * same deferred, so cleanup cannot finish until the pending read settles.
 * `return()` then fails with `cleanupError` when given. Releasing the read
 * with a value or a failure settles `next()`; `return()` ignores that failure.
 */
export function queuedCleanupStream<T>(
  initial: readonly T[],
  cleanupError?: unknown,
) {
  const held = Promise.withResolvers<IteratorResult<T>>();
  const reading = Promise.withResolvers<void>();
  const counts = { reads: 0, closes: 0 };
  const stream: AsyncIterable<T> = {
    [Symbol.asyncIterator]() {
      let index = 0;
      return {
        next() {
          counts.reads++;
          if (index < initial.length) {
            return Promise.resolve({ done: false, value: initial[index++]! });
          }
          reading.resolve();
          return held.promise;
        },
        async return() {
          counts.closes++;
          await held.promise.catch(() => undefined);
          if (cleanupError !== undefined) {
            throw cleanupError;
          }
          return { done: true, value: undefined };
        },
      };
    },
  };
  return {
    stream,
    counts,
    /** Resolves once the stream has a read pending on the deferred. */
    reading: reading.promise,
    releaseRead: (value: T) => held.resolve({ done: false, value }),
    failRead: (reason: unknown) => held.reject(reason),
  };
}

/**
 * Runs `body` and returns the unhandled rejections that Node reported until a
 * short while after it finished.
 */
export async function collectUnhandledRejections(
  body: () => Promise<void>,
): Promise<unknown[]> {
  const unhandled: unknown[] = [];
  const record = (reason: unknown) => unhandled.push(reason);
  process.on("unhandledRejection", record);
  try {
    await body();
    await new Promise((resolve) => setTimeout(resolve, 20));
  } finally {
    process.off("unhandledRejection", record);
  }
  return unhandled;
}
