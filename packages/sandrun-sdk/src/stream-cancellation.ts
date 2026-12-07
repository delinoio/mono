// SPDX-License-Identifier: Apache-2.0

export interface StreamCancellation {
  signal: AbortSignal;
  wait<T>(operation: () => Promise<T>): Promise<T | undefined>;
  read<T>(
    stream: AsyncIterable<T>,
    ignoreCloseError?: () => boolean,
  ): AsyncIterable<T>;
}

type CloseFailure = { cause: unknown };

interface ExplicitClose {
  cleanup?: Promise<CloseFailure | undefined>;
}

export function withStreamCancellation<T>(
  callerSignal: AbortSignal | undefined,
  run: (cancellation: StreamCancellation) => AsyncGenerator<T, void, undefined>,
): AsyncGenerator<T, void, undefined> {
  const controller = new AbortController();
  const signal = callerSignal
    ? AbortSignal.any([callerSignal, controller.signal])
    : controller.signal;
  let explicitClose: ExplicitClose | undefined;

  async function wait<T>(operation: () => Promise<T>): Promise<T | undefined> {
    if (signal.aborted) {
      return;
    }
    // Promise.withResolvers is not in the ES library target that the console
    // apps use when they compile this source, so create the deferred by hand.
    let resolve!: (value: T | undefined) => void;
    let reject!: (reason?: unknown) => void;
    const promise = new Promise<T | undefined>((res, rej) => {
      resolve = res;
      reject = rej;
    });
    const onAbort = () => resolve(undefined);
    signal.addEventListener("abort", onAbort, { once: true });
    try {
      // Observe a rejection even when the abort has already settled the wait.
      Promise.resolve(operation()).then(resolve, reject);
      return await promise;
    } finally {
      signal.removeEventListener("abort", onAbort);
    }
  }

  async function* read<T>(
    stream: AsyncIterable<T>,
    ignoreCloseError?: () => boolean,
  ): AsyncGenerator<T, void, undefined> {
    const upstream = stream[Symbol.asyncIterator]();
    let needsClose = true;
    // True once an external abort ended the wait while the consumer's upstream
    // next() call was outstanding. The decision is recorded when the wait ends
    // because the upstream read can settle inside the abort dispatch (for
    // example from a transport abort listener) before this generator resumes.
    let readInterrupted = false;
    try {
      while (!signal.aborted) {
        let message: IteratorResult<T> | undefined;
        try {
          let started = false;
          message = await wait(() => {
            started = true;
            return Promise.resolve(upstream.next());
          });
          readInterrupted = started && message === undefined;
        } catch (error) {
          // A regular read failure ends the attempt. Abort still owns cleanup.
          needsClose = signal.aborted;
          throw error;
        }
        if (signal.aborted || message === undefined) {
          return;
        }
        if (message.done) {
          needsClose = false;
          return;
        }
        yield message.value;
      }
    } finally {
      if (needsClose) {
        const closing = explicitClose;
        const cleanup = closeUpstream(closing);
        if (closing === undefined) {
          // An external abort that interrupted a pending read must not wait
          // for cleanup: a native async generator queues return() behind the
          // unsettled next(), and a transport may settle that next() during
          // the abort yet still stall return(). The call above is the only
          // attempt, and closeUpstream never rejects after an abort without
          // an explicit close, so a late failure stays observed.
          if (!(signal.aborted && readInterrupted)) {
            await cleanup;
          }
        } else {
          // A pending next() can settle while return() waits for cleanup.
          closing.cleanup = cleanup;
        }
      }
    }

    async function closeUpstream(closing?: ExplicitClose) {
      try {
        await upstream.return?.();
      } catch (cause) {
        if (!signal.aborted) {
          throw cause;
        }
        if (closing !== undefined && !ignoreCloseError?.()) {
          return { cause };
        }
      }
    }
  }

  const iterator = run({ signal, wait, read });
  const finish = iterator.return.bind(iterator);
  iterator.return = async (value) => {
    if (signal.aborted) {
      const closing = explicitClose;
      const result = await finish(value);
      await closing?.cleanup;
      return result;
    }
    // Signal the RPC and the pending read before the generator queues return().
    const close: ExplicitClose = {};
    explicitClose = close;
    controller.abort();
    try {
      const result = await finish(value);
      const failure = await close.cleanup;
      if (failure !== undefined) {
        throw failure.cause;
      }
      return result;
    } finally {
      explicitClose = undefined;
    }
  };
  return iterator;
}
