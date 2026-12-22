// SPDX-License-Identifier: Apache-2.0
import { type ConnectRouter, createConnectRouter } from "@connectrpc/connect";
import { createFetchHandler } from "@connectrpc/connect/protocol";
import type { Clock } from "../clock.ts";

/** The API origin of the fake server. */
export const FAKE_ORIGIN = "https://sandrun.test";

export interface RecordedCall {
  url: string;
  /** `/<service>/<method>`. */
  path: string;
  headers: Headers;
}

export interface FakeServer {
  /** A fetch that serves the routes in memory with the Connect protocol. */
  fetch: typeof globalThis.fetch;
  calls: RecordedCall[];
  /** The recorded calls of one method name, for example `ListRequests`. */
  callsOf(method: string): RecordedCall[];
}

/**
 * A fake SandRun control plane: a Connect router with the test's service
 * implementations behind a fetch function, so the SDK runs its real
 * Connect-Web transport, headers and error decoding against it.
 * `failFetch` makes the fetch of the given call reject, like a network
 * failure, before the server sees the call.
 */
export function fakeServer(
  routes: (router: ConnectRouter) => void,
  options: { failFetch?: (call: RecordedCall, index: number) => boolean } = {},
): FakeServer {
  const router = createConnectRouter();
  routes(router);
  const handlers = new Map(
    router.handlers.map((handler) => [
      handler.requestPath,
      createFetchHandler(handler),
    ]),
  );
  const calls: RecordedCall[] = [];
  const fetch: typeof globalThis.fetch = async (input, init) => {
    const original = new Request(input, init);
    // Like Fetch, reject with the abort reason before anything happens when
    // the effective signal (request or init) is already aborted, so no call is
    // recorded and no handler runs.
    original.signal.throwIfAborted();
    const url = new URL(original.url);
    const call = {
      url: original.url,
      path: url.pathname,
      headers: new Headers(original.headers),
    };
    calls.push(call);
    if (options.failFetch?.(call, calls.length - 1)) {
      throw new TypeError("fetch failed");
    }
    const handler = handlers.get(url.pathname);
    if (handler === undefined) {
      return new Response(null, { status: 404 });
    }
    // Give the handler its own abort signal, as a real connection has one
    // that closes with the response reader. `original.signal` already
    // follows `init.signal`, so a caller abort still reaches the handler.
    const requestAbort = new AbortController();
    const request = new Request(original, {
      signal: AbortSignal.any([original.signal, requestAbort.signal]),
      ...(original.body === null ? {} : { duplex: "half" }),
    } as RequestInit);
    const response = await handler(request);
    return abortRequestOnBodyCancel(response, requestAbort);
  };
  return {
    fetch,
    calls,
    callsOf: (method) => calls.filter((c) => c.path.endsWith(`/${method}`)),
  };
}

/**
 * Wraps the response body so that canceling its reader aborts the request
 * signal that the handler sees, and then cancels the inner body once. The
 * abort comes first because the Connect handler queues the cancellation of
 * its response iterator behind a pending read, and only the abort settles
 * that read. Chunks pass through one at a time without read-ahead, so
 * streaming and the normal end of the body behave as before.
 */
function abortRequestOnBodyCancel(
  response: Response,
  requestAbort: AbortController,
): Response {
  if (response.body === null) {
    return response;
  }
  const reader = response.body.getReader();
  const body = new ReadableStream<Uint8Array>(
    {
      async pull(controller) {
        const result = await reader.read();
        if (result.done) {
          controller.close();
        } else {
          controller.enqueue(result.value);
        }
      },
      async cancel(reason) {
        requestAbort.abort(reason);
        await reader.cancel(reason);
      },
    },
    { highWaterMark: 0 },
  );
  return new Response(body, {
    status: response.status,
    statusText: response.statusText,
    headers: response.headers,
  });
}

/**
 * A clock whose sleeps return at once and are recorded, so reconnect tests
 * check the backoff delays without waiting.
 */
export class RecordingClock implements Clock {
  readonly sleeps: number[] = [];
  #now = Date.UTC(2026, 0, 1);
  #onNow: (() => void) | undefined;

  now(): number {
    this.#onNow?.();
    this.#onNow = undefined;
    return this.#now;
  }

  nextNow(): Promise<void> {
    return new Promise((resolve) => {
      this.#onNow = resolve;
    });
  }

  advance(ms: number): void {
    this.#now += ms;
  }

  async sleep(ms: number, signal?: AbortSignal): Promise<void> {
    signal?.throwIfAborted();
    this.sleeps.push(ms);
    this.advance(ms);
  }
}
