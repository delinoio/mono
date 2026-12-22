// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { describe, expect, test } from "@rstest/core";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { FAKE_ORIGIN, fakeServer } from "./fake-server.ts";

const ORG = "0193a000-0000-7000-8000-000000000001";
const WATCH_URL = `${FAKE_ORIGIN}/${WorkService.typeName}/WatchQueue`;

/** A Connect streaming request envelope that holds one JSON message. */
function streamingBody(message: unknown): Uint8Array<ArrayBuffer> {
  const json = new TextEncoder().encode(JSON.stringify(message));
  const envelope = new Uint8Array(new ArrayBuffer(5 + json.length));
  new DataView(envelope.buffer).setUint32(1, json.length);
  envelope.set(json, 5);
  return envelope;
}

/**
 * A WatchQueue server whose stream sends one keepalive, then waits on the
 * request signal that the handler sees. `events` records what the handler
 * observed, and the signal abort ends the stream like a real server.
 */
function holdingServer() {
  const events = { started: 0, aborted: 0, cleanups: 0 };
  const server = fakeServer((router) => {
    router.service(WorkService, {
      async *watchQueue(_req, ctx) {
        events.started++;
        try {
          yield { event: { case: "keepalive", value: {} } };
          await new Promise<void>((resolve) => {
            if (ctx.signal.aborted) {
              resolve();
              return;
            }
            ctx.signal.addEventListener("abort", () => resolve(), {
              once: true,
            });
          });
          if (ctx.signal.aborted) {
            events.aborted++;
          }
        } finally {
          events.cleanups++;
        }
      },
    });
  });
  return { server, events };
}

function watchRequest(signal?: AbortSignal): Request {
  return new Request(WATCH_URL, {
    method: "POST",
    headers: { "content-type": "application/connect+json" },
    body: streamingBody({ organizationId: ORG }),
    signal,
  });
}

/** Resolves true when `promise` settles within `ms`, otherwise false. */
async function settlesWithin(
  promise: Promise<unknown>,
  ms: number,
): Promise<boolean> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<boolean>((resolve) => {
    timer = setTimeout(() => resolve(false), ms);
  });
  try {
    return await Promise.race([
      promise.then(
        () => true,
        () => true,
      ),
      timeout,
    ]);
  } finally {
    clearTimeout(timer);
  }
}

describe("fakeServer response body", () => {
  test("canceling the response reader aborts the handler and runs cleanup once", async () => {
    const { server, events } = holdingServer();
    const response = await server.fetch(watchRequest());
    const reader = response.body!.getReader();
    const first = await reader.read();
    expect(first.done).toBe(false);
    // Leave the next read pending on the handler's signal.
    const pending = reader.read();
    await new Promise((resolve) => setTimeout(resolve, 10));
    expect(events).toEqual({ started: 1, aborted: 0, cleanups: 0 });

    const canceled = reader.cancel(new Error("reader canceled"));
    expect(await settlesWithin(canceled, 1000)).toBe(true);
    expect(await settlesWithin(pending, 1000)).toBe(true);
    await canceled;
    expect(events).toEqual({ started: 1, aborted: 1, cleanups: 1 });

    // A second cancel is a no-op and does not run the cleanup again.
    await reader.cancel();
    expect(events.cleanups).toBe(1);
  });

  test("aborting the caller signal still aborts the handler", async () => {
    const { server, events } = holdingServer();
    const caller = new AbortController();
    const response = await server.fetch(watchRequest(caller.signal));
    const reader = response.body!.getReader();
    expect((await reader.read()).done).toBe(false);
    const pending = reader.read().then(
      (result) => result,
      () => undefined,
    );
    await new Promise((resolve) => setTimeout(resolve, 10));
    expect(events.aborted).toBe(0);

    caller.abort(new Error("caller aborted"));
    expect(await settlesWithin(pending, 1000)).toBe(true);
    expect(events).toEqual({ started: 1, aborted: 1, cleanups: 1 });
  });

  test("an init signal aborts the handler like a request signal", async () => {
    const { server, events } = holdingServer();
    const caller = new AbortController();
    const response = await server.fetch(WATCH_URL, {
      method: "POST",
      headers: { "content-type": "application/connect+json" },
      body: streamingBody({ organizationId: ORG }),
      signal: caller.signal,
    });
    const reader = response.body!.getReader();
    expect((await reader.read()).done).toBe(false);
    const pending = reader.read().then(
      () => undefined,
      () => undefined,
    );
    caller.abort();
    expect(await settlesWithin(pending, 1000)).toBe(true);
    expect(events).toEqual({ started: 1, aborted: 1, cleanups: 1 });
  });

  test("a body that ends normally does not abort the handler", async () => {
    const events = { aborted: 0, cleanups: 0 };
    const server = fakeServer((router) => {
      router.service(WorkService, {
        async *watchQueue(_req, ctx) {
          try {
            yield { event: { case: "keepalive", value: {} } };
            yield { event: { case: "snapshotComplete", value: {} } };
          } finally {
            events.cleanups++;
            if (ctx.signal.aborted) {
              events.aborted++;
            }
          }
        },
      });
    });
    const response = await server.fetch(watchRequest());
    const reader = response.body!.getReader();
    let chunks = 0;
    for (;;) {
      const result = await reader.read();
      if (result.done) {
        break;
      }
      chunks++;
    }
    // Two messages plus the end-of-stream envelope.
    expect(chunks).toBeGreaterThanOrEqual(3);
    expect(events).toEqual({ aborted: 0, cleanups: 1 });
    // Canceling after the normal end does not abort anything.
    await reader.cancel();
    expect(events).toEqual({ aborted: 0, cleanups: 1 });
  });

  test("canceling one response does not abort another request", async () => {
    const { server, events } = holdingServer();
    const first = await server.fetch(watchRequest());
    const second = await server.fetch(watchRequest());
    const firstReader = first.body!.getReader();
    const secondReader = second.body!.getReader();
    await firstReader.read();
    await secondReader.read();
    const secondPending = secondReader.read().then(
      () => "settled",
      () => "settled",
    );
    await new Promise((resolve) => setTimeout(resolve, 10));

    await firstReader.cancel();
    expect(events).toEqual({ started: 2, aborted: 1, cleanups: 1 });
    expect(await settlesWithin(secondPending, 20)).toBe(false);

    await secondReader.cancel();
    expect(await settlesWithin(secondPending, 1000)).toBe(true);
    expect(events).toEqual({ started: 2, aborted: 2, cleanups: 2 });
  });
});

describe("fakeServer pre-aborted requests", () => {
  const LIST_URL = `${FAKE_ORIGIN}/${OrganizationService.typeName}/ListOrganizations`;

  /** A unary server that counts handler invocations. */
  function countingServer() {
    const invocations = { count: 0 };
    const server = fakeServer((router) => {
      router.service(OrganizationService, {
        listOrganizations: () => {
          invocations.count++;
          return {};
        },
      });
    });
    return { server, invocations };
  }

  const unaryInit = {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: "{}",
  };

  test("rejects with the caller's reason for a pre-aborted input Request", async () => {
    const { server, invocations } = countingServer();
    const reason = new Error("aborted before dispatch");
    const request = new Request(LIST_URL, {
      ...unaryInit,
      signal: AbortSignal.abort(reason),
    });
    await expect(server.fetch(request)).rejects.toBe(reason);
    expect(server.calls).toHaveLength(0);
    expect(invocations.count).toBe(0);
  });

  test("rejects with the caller's reason for a pre-aborted init signal", async () => {
    const { server, invocations } = countingServer();
    const reason = new Error("aborted before dispatch");
    await expect(
      server.fetch(LIST_URL, {
        ...unaryInit,
        signal: AbortSignal.abort(reason),
      }),
    ).rejects.toBe(reason);
    expect(server.calls).toHaveLength(0);
    expect(invocations.count).toBe(0);
  });

  test("checks the abort before a simulated fetch failure", async () => {
    let failChecks = 0;
    const server = fakeServer(() => {}, {
      failFetch: () => {
        failChecks++;
        return true;
      },
    });
    const reason = new Error("aborted before dispatch");
    await expect(
      server.fetch(LIST_URL, {
        ...unaryInit,
        signal: AbortSignal.abort(reason),
      }),
    ).rejects.toBe(reason);
    expect(failChecks).toBe(0);
    expect(server.calls).toHaveLength(0);
  });

  test("a bare Connect-Web unary client reports cancellation", async () => {
    const { server, invocations } = countingServer();
    const client = createClient(
      OrganizationService,
      createConnectTransport({ baseUrl: FAKE_ORIGIN, fetch: server.fetch }),
    );
    const error = await client
      .listOrganizations({}, { signal: AbortSignal.abort() })
      .then(
        () => undefined,
        (e: unknown) => e,
      );
    expect(error).toBeInstanceOf(ConnectError);
    expect(ConnectError.from(error).code).toBe(Code.Canceled);
    expect(server.calls).toHaveLength(0);
    expect(invocations.count).toBe(0);
  });

  test("a live signal still dispatches the call", async () => {
    const { server, invocations } = countingServer();
    const caller = new AbortController();
    const client = createClient(
      OrganizationService,
      createConnectTransport({ baseUrl: FAKE_ORIGIN, fetch: server.fetch }),
    );
    await client.listOrganizations({}, { signal: caller.signal });
    expect(server.calls).toHaveLength(1);
    expect(invocations.count).toBe(1);
  });
});
