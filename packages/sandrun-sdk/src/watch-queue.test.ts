// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, rs, test } from "@rstest/core";
import { RequestState, RunnerState } from "@delino/sandrun-protos/v1/common_pb";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  WorkService,
  type WatchQueueResponse,
  WatchQueueResponseSchema,
} from "@delino/sandrun-protos/v1/work_pb";
import { SandRunClient } from "./client.ts";
import { SandRunConfigError } from "./errors.ts";
import {
  FAKE_ORIGIN,
  fakeServer,
  RecordingClock,
} from "./testing/fake-server.ts";
import {
  collectUnhandledRejections,
  queuedCleanupStream,
} from "./testing/queued-cleanup.ts";
import {
  watchQueue,
  type WatchQueueCaller,
  type WatchQueueEvent,
  WatchQueueEventKind,
  type WatchQueueOptions,
} from "./watch-queue.ts";

const ORG = "0193a000-0000-7000-8000-000000000001";

type Step = "snapshot" | "change" | "keepalive" | "unavailable" | "hang";

/** A WatchQueue server whose stream number `n` runs `scripts[n]`. */
function watchServer(scripts: Step[][], options = {}) {
  let stream = 0;
  return fakeServer((router) => {
    router.service(WorkService, {
      async *watchQueue(
        req,
        ctx,
      ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
        expect(req.organizationId).toBe(ORG);
        const script = scripts[stream++] ?? ["hang"];
        for (const step of script) {
          switch (step) {
            case "snapshot":
              yield {
                event: {
                  case: "request",
                  value: { requestId: "q1", state: RequestState.QUEUED },
                },
              };
              yield {
                event: {
                  case: "runner",
                  value: { runnerId: "w1", state: RunnerState.WARM },
                },
              };
              yield { event: { case: "snapshotComplete", value: {} } };
              break;
            case "change":
              yield {
                event: {
                  case: "request",
                  value: { requestId: "q1", state: RequestState.RUNNING },
                },
              };
              break;
            case "keepalive":
              yield { event: { case: "keepalive", value: {} } };
              break;
            case "unavailable":
              throw new ConnectError("restarting", Code.Unavailable);
            case "hang":
              await new Promise((_, reject) =>
                ctx.signal.addEventListener("abort", () =>
                  reject(ctx.signal.reason),
                ),
              );
          }
        }
      },
    });
  }, options);
}

function summarize(event: WatchQueueEvent): string {
  switch (event.kind) {
    case WatchQueueEventKind.Request:
      return `request ${event.request.requestId} ${RequestState[event.request.state]}`;
    case WatchQueueEventKind.Runner:
      return `runner ${event.runner.runnerId} ${RunnerState[event.runner.state]}`;
    case WatchQueueEventKind.SnapshotComplete:
      return "snapshot complete";
    case WatchQueueEventKind.Gap:
      return `gap ${event.failures} ${event.delayMs}`;
  }
}

async function take(
  events: AsyncIterable<WatchQueueEvent>,
  count: number,
  abort: AbortController,
): Promise<string[]> {
  const out: string[] = [];
  for await (const event of events) {
    out.push(summarize(event));
    if (out.length === count) {
      abort.abort();
    }
  }
  return out;
}

describe("watchQueue", () => {
  test("reconnects after each stream end and reports a gap", async () => {
    const server = watchServer([
      ["snapshot", "keepalive", "change"],
      ["unavailable"],
      ["keepalive", "unavailable"],
      ["snapshot"],
    ]);
    const clock = new RecordingClock();
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: "test-token",
      clock,
    });
    const abort = new AbortController();
    const events = await take(
      client.watchQueue({ organizationId: ORG, signal: abort.signal }),
      10,
      abort,
    );
    expect(events).toEqual([
      "request q1 QUEUED",
      "runner w1 WARM",
      "snapshot complete",
      "request q1 RUNNING",
      // A clean end after a complete snapshot waits the first delay.
      "gap 0 1000",
      // Streams that end before their snapshot double the delay.
      "gap 1 1000",
      "gap 2 2000",
      "request q1 QUEUED",
      "runner w1 WARM",
      "snapshot complete",
    ]);
    expect(clock.sleeps).toEqual([1000, 1000, 2000]);
    expect(server.callsOf("WatchQueue").length).toBe(4);
  });

  test("resets the backoff after a complete snapshot and caps it at 30 seconds", async () => {
    const failures: Step[][] = Array.from({ length: 8 }, () => ["unavailable"]);
    const server = watchServer([
      ...failures,
      ["snapshot", "unavailable"],
      ["hang"],
    ]);
    const clock = new RecordingClock();
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: "test-token",
      clock,
    });
    const abort = new AbortController();
    await take(
      client.watchQueue({ organizationId: ORG, signal: abort.signal }),
      8 + 3 + 1,
      abort,
    );
    expect(clock.sleeps).toEqual([
      1000, 2000, 4000, 8000, 16000, 30_000, 30_000, 30_000, 1000,
    ]);
  });

  test("reconnects after a network failure", async () => {
    const server = watchServer([["snapshot"], ["snapshot"]], {
      failFetch: (_call: unknown, index: number) => index === 0,
    });
    const clock = new RecordingClock();
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: "test-token",
      clock,
    });
    const abort = new AbortController();
    const events = await take(
      client.watchQueue({ organizationId: ORG, signal: abort.signal }),
      4,
      abort,
    );
    expect(events).toEqual([
      "gap 1 1000",
      "request q1 QUEUED",
      "runner w1 WARM",
      "snapshot complete",
    ]);
  });

  test.each([
    { name: "inside the payload", bytes: [0, 0, 0, 0, 10, 1, 2, 3] },
    { name: "inside the envelope header", bytes: [0, 0, 0] },
  ])(
    "reconnects after the body ends $name without a server status",
    async ({ bytes }) => {
      const server = watchServer([["snapshot"]]);
      let opened = 0;
      const clock = new RecordingClock();
      const client = new SandRunClient({
        origin: FAKE_ORIGIN,
        token: "test-token",
        clock,
        fetch: async (input, init) => {
          if (opened++ > 0) {
            return server.fetch(input, init);
          }
          // A frame that the body cuts short, then EOF with no server status.
          return new Response(new Uint8Array(bytes), {
            headers: { "content-type": "application/connect+proto" },
          });
        },
      });
      const abort = new AbortController();
      const events: WatchQueueEvent[] = [];
      for await (const event of client.watchQueue({
        organizationId: ORG,
        signal: abort.signal,
      })) {
        events.push(event);
        if (event.kind === WatchQueueEventKind.SnapshotComplete) {
          abort.abort();
        }
      }
      expect(events.map(summarize)).toEqual([
        "gap 1 1000",
        "request q1 QUEUED",
        "runner w1 WARM",
        "snapshot complete",
      ]);
      const gap = events[0];
      expect(gap?.kind).toBe(WatchQueueEventKind.Gap);
      if (gap?.kind === WatchQueueEventKind.Gap) {
        expect(gap.cause).toBeInstanceOf(ConnectError);
        expect((gap.cause as ConnectError).rawMessage).toBe(
          "protocol error: incomplete envelope",
        );
      }
      expect(clock.sleeps).toEqual([1000]);
      expect(opened).toBe(2);
    },
  );

  test.each([
    "no access",
    "protocol error: missing EndStreamResponse",
    "protocol error: incomplete envelope",
  ])(
    "stops on a terminal wire status with diagnostic %s",
    async (diagnostic) => {
      const server = fakeServer((router) => {
        router.service(WorkService, {
          async *watchQueue(_req, ctx) {
            yield { event: { case: "snapshotComplete", value: {} } };
            const auth = ctx.requestHeader.get("authorization");
            throw new ConnectError(
              `${diagnostic} with ${auth}`,
              Code.PermissionDenied,
              {
                "x-sandrun-test": "rejected",
              },
            );
          },
        });
      });
      const clock = new RecordingClock();
      const client = new SandRunClient({
        origin: FAKE_ORIGIN,
        fetch: server.fetch,
        token: "secret-access-token\r\n",
        clock,
      });
      const stream = client.watchQueue({ organizationId: ORG });
      expect((await stream.next()).value).toEqual({
        kind: WatchQueueEventKind.SnapshotComplete,
      });
      const error = (await stream
        .next()
        .catch((e: unknown) => e)) as ConnectError;
      expect(server.calls[0]?.headers.get("authorization")).toBe(
        "Bearer secret-access-token",
      );
      expect(error).toBeInstanceOf(ConnectError);
      expect(error.code).toBe(Code.PermissionDenied);
      expect(error.metadata.get("x-sandrun-test")).toBe("rejected");
      expect(error.message).toBe(
        `[permission_denied] ${diagnostic} with Bearer [redacted]`,
      );
      expect(error.rawMessage).toBe(`${diagnostic} with Bearer [redacted]`);
      expect(server.callsOf("WatchQueue")).toHaveLength(1);
      expect(clock.sleeps).toEqual([]);
    },
  );

  test("redacts the retained cause of a stream body read error", async () => {
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      token: () => "secret-access-token ",
      fetch: async (_input, init) => {
        const auth = new Headers(init?.headers).get("authorization");
        const body = new ReadableStream({
          start(controller) {
            controller.error(new TypeError(`body read failed with ${auth}`));
          },
        });
        return new Response(body, {
          headers: { "content-type": "application/connect+proto" },
        });
      },
    });
    const stream = client.work
      .watchQueue({ organizationId: ORG })
      [Symbol.asyncIterator]();
    const error = (await stream
      .next()
      .catch((e: unknown) => e)) as ConnectError;
    expect(error).toBeInstanceOf(ConnectError);
    expect(error.code).toBe(Code.Unknown);
    const message = "body read failed with Bearer [redacted]";
    expect(error.message).toBe(`[unknown] ${message}`);
    expect(error.rawMessage).toBe(message);
    expect(error.cause).toBeInstanceOf(TypeError);
    expect((error.cause as TypeError).message).toBe(message);
  });

  test("ends with the configuration error of a token source that returns no token", async () => {
    const server = watchServer([["snapshot"]]);
    const clock = new RecordingClock();
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: async () => "",
      clock,
    });
    const error = await (async () => {
      for await (const _ of client.watchQueue({ organizationId: ORG })) {
        // No events.
      }
    })().catch((e: unknown) => e);
    expect((error as ConnectError).cause).toBeInstanceOf(SandRunConfigError);
    expect(clock.sleeps).toEqual([]);
    expect(server.calls).toEqual([]);
  });

  test.each(["throws", "rejects"])(
    "ends the first read when the token source %s",
    async (failure) => {
      const server = watchServer([["snapshot"]]);
      const clock = new RecordingClock();
      const providerError = new Error("fixture token failure");
      let providerCalls = 0;
      const client = new SandRunClient({
        origin: FAKE_ORIGIN,
        fetch: server.fetch,
        clock,
        token: () => {
          providerCalls++;
          if (failure === "throws") {
            throw providerError;
          }
          return Promise.reject(providerError);
        },
      });
      const stream = client.watchQueue({
        organizationId: ORG,
        signal: new AbortController().signal,
      });
      const error = (await stream
        .next()
        .catch((error: unknown) => error)) as ConnectError;
      expect(error.cause).toBeInstanceOf(SandRunConfigError);
      expect((error.cause as SandRunConfigError).cause).toBe(providerError);
      expect(providerCalls).toBe(1);
      expect(server.calls).toEqual([]);
      expect(clock.sleeps).toEqual([]);
    },
  );

  test("stops reconnecting when the token source fails after a clean stream end", async () => {
    const server = watchServer([["change"]]);
    const clock = new RecordingClock();
    const providerError = new Error("fixture token failure");
    let providerCalls = 0;
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      clock,
      token: () =>
        ++providerCalls === 1 ? "test-token" : Promise.reject(providerError),
    });
    const stream = client.watchQueue({ organizationId: ORG });
    expect((await stream.next()).value).toMatchObject({
      kind: WatchQueueEventKind.Request,
    });
    expect((await stream.next()).value).toMatchObject({
      kind: WatchQueueEventKind.Gap,
    });
    const error = (await stream
      .next()
      .catch((error: unknown) => error)) as ConnectError;
    expect(error.cause).toBeInstanceOf(SandRunConfigError);
    expect((error.cause as SandRunConfigError).cause).toBe(providerError);
    expect(providerCalls).toBe(2);
    expect(server.calls).toHaveLength(1);
    expect(clock.sleeps).toEqual([1000]);
  });

  test("ends without an error when the signal aborts a pending token source", async () => {
    const server = watchServer([["snapshot"]]);
    const abort = new AbortController();
    let asked = 0;
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: () => {
        asked++;
        // Abort while the interceptor waits for the token.
        setTimeout(() => abort.abort(), 0);
        return new Promise<string>(() => {});
      },
      clock: new RecordingClock(),
    });
    const events = await take(
      client.watchQueue({ organizationId: ORG, signal: abort.signal }),
      1,
      abort,
    );
    expect(events).toEqual([]);
    expect(asked).toBe(1);
    expect(server.calls).toEqual([]);
  });

  const firstRequest = create(WatchQueueResponseSchema, {
    event: { case: "request", value: { requestId: "first" } },
  });
  const bufferedRequest = create(WatchQueueResponseSchema, {
    event: { case: "request", value: { requestId: "buffered" } },
  });
  const firstRunner = create(WatchQueueResponseSchema, {
    event: { case: "runner", value: { runnerId: "first" } },
  });
  const firstSnapshot = create(WatchQueueResponseSchema, {
    event: { case: "snapshotComplete", value: {} },
  });

  function recordingCaller(
    first: WatchQueueResponse,
    second: () => WatchQueueResponse | Promise<WatchQueueResponse>,
    onClose?: () => void,
  ) {
    const counts = { reads: 0, closes: 0, streams: 0 };
    const caller: WatchQueueCaller = {
      watchQueue() {
        counts.streams++;
        let reads = 0;
        return {
          [Symbol.asyncIterator](): AsyncIterator<WatchQueueResponse> {
            return {
              async next() {
                counts.reads++;
                switch (reads++) {
                  case 0:
                    return { done: false, value: first };
                  case 1:
                    return { done: false, value: await second() };
                  default:
                    return { done: true, value: undefined };
                }
              },
              async return() {
                counts.closes++;
                onClose?.();
                return { done: true, value: undefined };
              },
            };
          },
        };
      },
    };
    return { caller, counts };
  }

  test.each([
    ["request", firstRequest, "request first UNSPECIFIED"],
    ["runner", firstRunner, "runner first UNSPECIFIED"],
    ["snapshot completion", firstSnapshot, "snapshot complete"],
  ] as const)(
    "closes the stream without another read when aborted after a %s",
    async (_name, response, expected) => {
      const clock = new RecordingClock();
      const abort = new AbortController();
      const { caller, counts } = recordingCaller(
        response,
        () => bufferedRequest,
      );
      const events = watchQueue(caller, {
        organizationId: ORG,
        signal: abort.signal,
        clock,
      });
      expect(summarize((await events.next()).value!)).toBe(expected);
      abort.abort(new Error("stop the watch"));
      expect(await events.next()).toEqual({ done: true, value: undefined });
      expect(counts).toEqual({ reads: 1, closes: 1, streams: 1 });
      expect(clock.sleeps).toEqual([]);
    },
  );

  test("keeps the original organization across reconnects after the options change", async () => {
    const clock = new RecordingClock();
    const organizations: string[] = [];
    const caller: WatchQueueCaller = {
      watchQueue(request) {
        organizations.push(request.organizationId ?? "");
        const stream = organizations.length;
        return (async function* () {
          if (stream <= 2) {
            yield firstSnapshot;
          }
        })();
      },
    };
    const abort = new AbortController();
    const options = { organizationId: ORG, signal: abort.signal, clock };
    const events = watchQueue(caller, options);
    expect(summarize((await events.next()).value!)).toBe("snapshot complete");
    options.organizationId = "0193a000-0000-7000-8000-000000000002";
    expect(summarize((await events.next()).value!)).toMatch(/^gap/);
    expect(summarize((await events.next()).value!)).toBe("snapshot complete");
    expect(summarize((await events.next()).value!)).toMatch(/^gap/);
    // The third stream ends without a snapshot, which yields one more gap.
    expect(summarize((await events.next()).value!)).toMatch(/^gap/);
    abort.abort();
    expect(await events.next()).toEqual({ done: true, value: undefined });
    expect(organizations).toEqual([ORG, ORG, ORG]);
  });

  describe.each(["standalone", "client"] as const)(
    "reads the organization at the first next() (%s)",
    (entry) => {
      const ORG_B = "0193a000-0000-7000-8000-000000000002";
      const ORG_C = "0193a000-0000-7000-8000-000000000003";

      /** Starts a watch whose streams each send a snapshot and then end. */
      function startWatch(options: WatchQueueOptions, organizations: string[]) {
        const clock = new RecordingClock();
        if (entry === "standalone") {
          const caller: WatchQueueCaller = {
            watchQueue(request) {
              organizations.push(request.organizationId ?? "");
              return (async function* () {
                yield firstSnapshot;
              })();
            },
          };
          // Pass the caller's object itself so that its edits stay visible.
          options.clock = clock;
          return watchQueue(caller, options);
        }
        const server = fakeServer((router) => {
          router.service(WorkService, {
            // oxlint-disable-next-line require-yield
            async *watchQueue(req) {
              organizations.push(req.organizationId);
              yield { event: { case: "snapshotComplete", value: {} } };
            },
          });
        });
        const client = new SandRunClient({
          origin: FAKE_ORIGIN,
          token: "test-token",
          fetch: server.fetch,
          clock,
        });
        return client.watchQueue(options);
      }

      test("applies an edit before the first read and keeps it across reconnects", async () => {
        const organizations: string[] = [];
        const abort = new AbortController();
        const options = { organizationId: ORG, signal: abort.signal };
        const events = startWatch(options, organizations);
        // The watch has not read the organization yet.
        options.organizationId = ORG_B;
        expect(summarize((await events.next()).value!)).toBe(
          "snapshot complete",
        );
        // An edit after the stream opened does not affect any reconnect.
        options.organizationId = ORG_C;
        expect(summarize((await events.next()).value!)).toMatch(/^gap/);
        expect(summarize((await events.next()).value!)).toBe(
          "snapshot complete",
        );
        expect(summarize((await events.next()).value!)).toMatch(/^gap/);
        abort.abort();
        expect(await events.next()).toEqual({ done: true, value: undefined });
        expect(organizations).toEqual([ORG_B, ORG_B]);
      });

      test("an abort before the first read skips the request", async () => {
        const organizations: string[] = [];
        const abort = new AbortController();
        const events = startWatch(
          { organizationId: ORG, signal: abort.signal },
          organizations,
        );
        abort.abort();
        expect(await events.next()).toEqual({ done: true, value: undefined });
        expect(organizations).toEqual([]);
      });
    },
  );

  test("ends after a successful consumer return", async () => {
    const clock = new RecordingClock();
    const { caller, counts } = recordingCaller(
      firstRequest,
      () => bufferedRequest,
    );
    const events = watchQueue(caller, { organizationId: ORG, clock });

    expect((await events.next()).value).toMatchObject({
      kind: WatchQueueEventKind.Request,
    });
    expect(await events.return()).toEqual({ done: true, value: undefined });
    expect(await events.next()).toEqual({ done: true, value: undefined });
    expect(counts).toEqual({ reads: 1, closes: 1, streams: 1 });
    expect(clock.sleeps).toEqual([]);
  });

  test("rejects with the upstream close error on consumer return", async () => {
    const clock = new RecordingClock();
    const error = new ConnectError("close failed", Code.Unavailable);
    const { caller, counts } = recordingCaller(
      firstRequest,
      () => bufferedRequest,
      () => {
        throw error;
      },
    );
    const events = watchQueue(caller, { organizationId: ORG, clock });

    expect((await events.next()).value).toMatchObject({
      kind: WatchQueueEventKind.Request,
    });
    await expect(events.return()).rejects.toBe(error);
    expect(await events.next()).toEqual({ done: true, value: undefined });
    expect(counts).toEqual({ reads: 1, closes: 1, streams: 1 });
    expect(clock.sleeps).toEqual([]);
  });

  test(
    "discards a pending response when consumer return fails to close the queue stream",
    { timeout: 5_000 },
    async () => {
      const clock = new RecordingClock();
      const reading = Promise.withResolvers<void>();
      const pendingResponse = Promise.withResolvers<WatchQueueResponse>();
      const cleanupError = new ConnectError("close failed", Code.Unavailable);
      const { caller, counts } = recordingCaller(
        firstSnapshot,
        () => {
          reading.resolve();
          return pendingResponse.promise;
        },
        () => {
          throw cleanupError;
        },
      );
      const events = watchQueue(caller, { organizationId: ORG, clock });
      expect((await events.next()).value?.kind).toBe(
        WatchQueueEventKind.SnapshotComplete,
      );
      const pending = events.next();
      await reading.promise;
      await expect(events.return()).rejects.toBe(cleanupError);
      expect(await pending).toEqual({ done: true, value: undefined });
      pendingResponse.resolve(bufferedRequest);
      expect(await events.next()).toEqual({ done: true, value: undefined });
      expect(counts).toEqual({ reads: 2, closes: 1, streams: 1 });
      expect(clock.sleeps).toEqual([]);
    },
  );

  test("rejects with the upstream close error on early loop exit", async () => {
    const clock = new RecordingClock();
    const error = new ConnectError("close failed", Code.Unavailable);
    const { caller, counts } = recordingCaller(
      firstSnapshot,
      () => bufferedRequest,
      () => {
        throw error;
      },
    );
    const events = watchQueue(caller, { organizationId: ORG, clock });

    const consumeFirstEvent = async () => {
      for await (const event of events) {
        expect(event.kind).toBe(WatchQueueEventKind.SnapshotComplete);
        break;
      }
    };
    await expect(consumeFirstEvent()).rejects.toBe(error);
    expect(await events.next()).toEqual({ done: true, value: undefined });
    expect(counts).toEqual({ reads: 1, closes: 1, streams: 1 });
    expect(clock.sleeps).toEqual([]);
  });

  test.each(
    [
      { response: firstRequest, kind: WatchQueueEventKind.Request },
      { response: firstRunner, kind: WatchQueueEventKind.Runner },
      { response: firstSnapshot, kind: WatchQueueEventKind.SnapshotComplete },
    ].flatMap((event) => [
      { ...event, error: new Error("consumer failed"), errorType: "Error" },
      {
        ...event,
        error: new ConnectError("consumer failed", Code.Unavailable),
        errorType: "ConnectError",
      },
    ]),
  )(
    "propagates a consumer $errorType at $kind without reconnecting",
    async ({ response, kind, error }) => {
      const clock = new RecordingClock();
      const { caller, counts } = recordingCaller(
        response,
        () => bufferedRequest,
      );
      const events = watchQueue(caller, { organizationId: ORG, clock });

      expect((await events.next()).value).toMatchObject({ kind });
      await expect(events.throw(error)).rejects.toBe(error);
      expect(await events.next()).toEqual({ done: true, value: undefined });
      expect(counts).toEqual({ reads: 1, closes: 1, streams: 1 });
      expect(clock.sleeps).toEqual([]);
    },
  );

  test("rejects with an injected undefined when abort and close failure also occur", async () => {
    const clock = new RecordingClock();
    const abort = new AbortController();
    const { caller, counts } = recordingCaller(
      firstRequest,
      () => bufferedRequest,
      () => {
        abort.abort();
        throw new Error("close failed");
      },
    );
    const events = watchQueue(caller, {
      organizationId: ORG,
      signal: abort.signal,
      clock,
    });

    expect((await events.next()).value).toMatchObject({
      kind: WatchQueueEventKind.Request,
    });
    await expect(events.throw(undefined)).rejects.toBe(undefined);
    expect(await events.next()).toEqual({ done: true, value: undefined });
    expect(counts).toEqual({ reads: 1, closes: 1, streams: 1 });
    expect(clock.sleeps).toEqual([]);
  });

  test("reconnects and reports the upstream error when a read fails", async () => {
    const clock = new RecordingClock();
    const error = new ConnectError("upstream unavailable", Code.Unavailable);
    const { caller, counts } = recordingCaller(firstRequest, () => {
      throw error;
    });
    const events = watchQueue(caller, { organizationId: ORG, clock });

    expect((await events.next()).value).toMatchObject({
      kind: WatchQueueEventKind.Request,
    });
    const gap = (await events.next()).value;
    expect(gap).toMatchObject({
      kind: WatchQueueEventKind.Gap,
      failures: 1,
      delayMs: 1000,
    });
    expect(gap?.kind === WatchQueueEventKind.Gap && gap.cause).toBe(error);
    expect(clock.sleeps).toEqual([1000]);
    expect(counts.streams).toBe(1);
    expect((await events.next()).value).toMatchObject({
      kind: WatchQueueEventKind.Request,
    });
    expect(counts.streams).toBe(2);
    await events.return();
  });

  /** A caller whose stream number `n` fails its first read with `errors[n]`. */
  function failingCaller(errors: unknown[], counts = { streams: 0 }) {
    const caller: WatchQueueCaller = {
      watchQueue() {
        const error = errors[counts.streams++];
        let reads = 0;
        return {
          [Symbol.asyncIterator](): AsyncIterator<WatchQueueResponse> {
            return {
              async next() {
                if (reads++ === 0 && error !== undefined) {
                  throw error;
                }
                return { done: false, value: firstRequest };
              },
              async return() {
                return { done: true, value: undefined };
              },
            };
          },
        };
      },
    };
    return { caller, counts };
  }

  function throwingCause<T extends Error>(error: T): T {
    Object.defineProperty(error, "cause", {
      get() {
        throw new Error("cause getter failed");
      },
    });
    return error;
  }

  test.each([
    [
      "a throwing cause getter",
      () => throwingCause(new ConnectError("restarting", Code.Unavailable)),
    ],
    [
      "a nested throwing cause getter",
      () =>
        new ConnectError(
          "restarting",
          Code.Unavailable,
          undefined,
          undefined,
          throwingCause(new Error("inner")),
        ),
    ],
  ])(
    "reconnects with the original error as the gap cause after %s",
    async (_name, makeError) => {
      const clock = new RecordingClock();
      const error = makeError();
      const { caller, counts } = failingCaller([error]);
      const events = watchQueue(caller, { organizationId: ORG, clock });

      const gap = (await events.next()).value;
      expect(gap).toMatchObject({
        kind: WatchQueueEventKind.Gap,
        failures: 1,
        delayMs: 1000,
      });
      expect(gap?.kind === WatchQueueEventKind.Gap && gap.cause).toBe(error);
      expect(clock.sleeps).toEqual([1000]);
      expect((await events.next()).value).toMatchObject({
        kind: WatchQueueEventKind.Request,
      });
      expect(counts.streams).toBe(2);
      await events.return();
    },
  );

  test("stops on a terminal status whose cause getter throws", async () => {
    const clock = new RecordingClock();
    const error = throwingCause(
      new ConnectError("no access", Code.PermissionDenied),
    );
    const { caller, counts } = failingCaller([error]);
    const events = watchQueue(caller, { organizationId: ORG, clock });

    await expect(events.next()).rejects.toBe(error);
    expect(clock.sleeps).toEqual([]);
    expect(counts.streams).toBe(1);
  });

  test("stops on a readable wrapped configuration error", async () => {
    const clock = new RecordingClock();
    const error = new ConnectError(
      "no token",
      Code.Unavailable,
      undefined,
      undefined,
      new Error("interceptor failed", {
        cause: new SandRunConfigError("no token"),
      }),
    );
    const { caller, counts } = failingCaller([error]);
    const events = watchQueue(caller, { organizationId: ORG, clock });

    await expect(events.next()).rejects.toBe(error);
    expect(clock.sleeps).toEqual([]);
    expect(counts.streams).toBe(1);
  });

  test("reads both responses in order when the signal stays active", async () => {
    const { caller } = recordingCaller(firstRequest, () => bufferedRequest);
    const events = watchQueue(caller, {
      organizationId: ORG,
      signal: new AbortController().signal,
      clock: new RecordingClock(),
    });
    expect(summarize((await events.next()).value!)).toBe(
      "request first UNSPECIFIED",
    );
    expect(summarize((await events.next()).value!)).toBe(
      "request buffered UNSPECIFIED",
    );
    await events.return();
  });

  test("discards a response from a read that was pending at abort", async () => {
    const clock = new RecordingClock();
    const abort = new AbortController();
    const readStarted = Promise.withResolvers<void>();
    const response = Promise.withResolvers<WatchQueueResponse>();
    const { caller, counts } = recordingCaller(firstRequest, () => {
      readStarted.resolve();
      return response.promise;
    });
    const events = watchQueue(caller, {
      organizationId: ORG,
      signal: abort.signal,
      clock,
    });
    expect(summarize((await events.next()).value!)).toBe(
      "request first UNSPECIFIED",
    );
    const pending = events.next();
    await readStarted.promise;
    abort.abort();
    response.resolve(bufferedRequest);

    expect(await pending).toEqual({ done: true, value: undefined });
    expect(counts).toEqual({ reads: 2, closes: 1, streams: 1 });
    expect(clock.sleeps).toEqual([]);
  });

  test("ends without a gap if the signal aborts as the backoff ends", async () => {
    const abort = new AbortController();
    let streams = 0;
    const events = watchQueue(
      {
        async *watchQueue() {
          streams++;
        },
      },
      {
        organizationId: ORG,
        signal: abort.signal,
        clock: {
          now: () => 0,
          sleep: () => {
            const wait = Promise.withResolvers<void>();
            wait.resolve();
            abort.abort();
            return wait.promise;
          },
        },
      },
    );
    expect(await events.next()).toEqual({ done: true, value: undefined });
    expect(streams).toBe(1);
  });

  test("ends without reconnecting if the signal aborts after a gap", async () => {
    const abort = new AbortController();
    let streams = 0;
    const events = watchQueue(
      {
        async *watchQueue() {
          streams++;
        },
      },
      {
        organizationId: ORG,
        signal: abort.signal,
        clock: new RecordingClock(),
      },
    );
    expect(summarize((await events.next()).value!)).toBe("gap 1 1000");
    abort.abort();
    expect(await events.next()).toEqual({ done: true, value: undefined });
    expect(streams).toBe(1);
  });

  test.each(["abort", "return"] as const)(
    "ends without an error when %s interrupts a pending queue read",
    { timeout: 5_000 },
    async (stop) => {
      const pendingBodyRead = Promise.withResolvers<void>();
      const handlerWaiting = Promise.withResolvers<void>();
      const handlerClosed = Promise.withResolvers<void>();
      const server = fakeServer((router) => {
        router.service(WorkService, {
          async *watchQueue(req, ctx) {
            expect(req.organizationId).toBe(ORG);
            try {
              yield { event: { case: "snapshotComplete", value: {} } };
              // Fill Connect-Web's prefetch slot until the reader asks for
              // the next queue event. The SDK skips keepalives.
              yield { event: { case: "keepalive", value: {} } };
              await new Promise<never>((_, reject) => {
                ctx.signal.throwIfAborted();
                ctx.signal.addEventListener(
                  "abort",
                  () => reject(ctx.signal.reason),
                  { once: true },
                );
                handlerWaiting.resolve();
              });
            } finally {
              handlerClosed.resolve();
            }
          },
        });
      });

      const abort = new AbortController();
      const clock = new RecordingClock();
      const sleep = rs.spyOn(clock, "sleep");
      let bodyReads = 0;
      const client = new SandRunClient({
        origin: FAKE_ORIGIN,
        fetch: async (input, init) => {
          const response = await server.fetch(input, init);
          const reader = response.body!.getReader();
          const body = new ReadableStream<Uint8Array>(
            {
              async pull(controller) {
                const read = reader.read();
                // The first two chunks carry the snapshot and the keepalive.
                if (++bodyReads === 3) {
                  pendingBodyRead.resolve();
                }
                const chunk = await read;
                if (chunk.done) {
                  controller.close();
                } else {
                  controller.enqueue(chunk.value);
                }
              },
              cancel: (reason) => reader.cancel(reason),
            },
            { highWaterMark: 0 },
          );
          return new Response(body, response);
        },
        token: "test-token",
        clock,
      });
      const stream = client.watchQueue({
        organizationId: ORG,
        signal: stop === "abort" ? abort.signal : undefined,
      });
      expect(await stream.next()).toEqual({
        done: false,
        value: { kind: WatchQueueEventKind.SnapshotComplete },
      });
      expect(bodyReads).toBeLessThan(3);

      const pending = stream.next();
      await Promise.race([
        Promise.all([pendingBodyRead.promise, handlerWaiting.promise]),
        pending.then(() => {
          throw new Error("Queue read finished before abort");
        }),
      ]);
      if (stop === "abort") {
        abort.abort();
      } else {
        expect(await stream.return()).toEqual({ done: true, value: undefined });
      }

      expect(await pending).toEqual({ done: true, value: undefined });
      await handlerClosed.promise;
      expect(server.callsOf("WatchQueue")).toHaveLength(1);
      expect(sleep).not.toHaveBeenCalled();
    },
  );

  test("ends an aborted watch while a custom fetch holds the response headers", async () => {
    const held = Promise.withResolvers<Response>();
    let requests = 0;
    const abort = new AbortController();
    const clock = new RecordingClock();
    const sandrun = new SandRunClient({
      origin: FAKE_ORIGIN,
      token: "sandrun_personal_key",
      clock,
      fetch: async () => {
        requests++;
        return held.promise;
      },
    });
    const events = sandrun.watchQueue({
      organizationId: ORG,
      signal: abort.signal,
    });
    const next = events.next();
    await new Promise((resolve) => setTimeout(resolve, 20));
    abort.abort();
    expect(await next).toEqual({ done: true, value: undefined });
    let canceled = false;
    held.resolve(
      new Response(
        new ReadableStream({
          cancel() {
            canceled = true;
          },
        }),
      ),
    );
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(canceled).toBe(true);
    expect(requests).toBe(1);
    expect(clock.sleeps).toEqual([]);
  });
});

describe("watchQueue abort with cleanup queued behind a pending read", () => {
  test.each([
    { late: "read value" },
    { late: "read failure" },
    { late: "cleanup failure" },
  ] as const)(
    "ends without waiting for the queued cleanup (late $late)",
    { timeout: 5_000 },
    async ({ late }) => {
      const snapshot = create(WatchQueueResponseSchema, {
        event: { case: "snapshotComplete", value: {} },
      });
      const cleanupError = new ConnectError("close failed", Code.Unavailable);
      const upstream = queuedCleanupStream(
        [snapshot],
        late === "cleanup failure" ? cleanupError : undefined,
      );
      let streams = 0;
      const caller: WatchQueueCaller = {
        watchQueue() {
          streams++;
          return upstream.stream;
        },
      };
      const clock = new RecordingClock();
      const abort = new AbortController();
      const events = watchQueue(caller, {
        organizationId: ORG,
        signal: abort.signal,
        clock,
      });
      const unhandled = await collectUnhandledRejections(async () => {
        expect((await events.next()).value?.kind).toBe(
          WatchQueueEventKind.SnapshotComplete,
        );
        const pending = events.next();
        await upstream.reading;
        abort.abort(new Error("stop the watch"));
        // The upstream read and cleanup are both still unsettled here.
        expect(await pending).toEqual({ done: true, value: undefined });
        expect(upstream.counts.closes).toBe(1);
        if (late === "read failure") {
          upstream.failRead(new ConnectError("late failure", Code.Internal));
        } else {
          upstream.releaseRead(
            create(WatchQueueResponseSchema, {
              event: { case: "runner", value: { runnerId: "late" } },
            }),
          );
        }
        await new Promise((resolve) => setTimeout(resolve, 20));
        expect(await events.next()).toEqual({ done: true, value: undefined });
      });
      expect(unhandled).toEqual([]);
      expect(upstream.counts).toEqual({ reads: 2, closes: 1 });
      expect(streams).toBe(1);
      expect(clock.sleeps).toEqual([]);
    },
  );
});
