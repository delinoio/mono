// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import {
  ACTIVITY_HEADER,
  ActivityRegistry,
  guardedFetch,
} from "./connection.ts";
import { DataPathError } from "./errors.ts";
import { Timing } from "./relay/context.ts";
import { AttemptDeadlineError, StreamIdleError } from "./relay/stream.ts";
import type { WriteFileRequest } from "@delino/ownsand-protos/v1/data_frame_pb";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import {
  attachMsg,
  ev,
  execMsg,
  SANDBOX,
  setup,
  text,
} from "./testing/harness.ts";
import { Hang } from "./testing/fake-api.ts";

/**
 * A response whose headers arrived and whose body never delivers data and
 * ignores the request signal, like a custom fetch that does not wire the
 * signal to its body.
 */
function stalledResponse(onCancel: () => void): Response {
  return new Response(
    new ReadableStream<Uint8Array>({
      pull: () => new Promise<void>(() => {}),
      cancel: () => onCancel(),
    }),
    { status: 200, headers: { "content-type": "application/proto" } },
  );
}

function acknowledge(req: WriteFileRequest) {
  return {
    writeId: req.writeId,
    offset: req.offset,
    length: BigInt(req.data.length),
    finished: true,
    sizeBytes: req.finish?.sizeBytes ?? 0n,
  };
}

describe("a relay response body that stalls after its headers", () => {
  function stallingHarness(path: string, stallFirst = 1) {
    const state = { calls: 0, cancels: 0, signals: [] as AbortSignal[] };
    const h = setup({
      fetch: (input, init): Promise<Response> => {
        if (String(input).endsWith(path)) {
          state.calls++;
          if (init?.signal) state.signals.push(init.signal);
          if (state.calls <= stallFirst) {
            return Promise.resolve(stalledResponse(() => state.cancels++));
          }
        }
        return h.api.fetch(input, init);
      },
    });
    h.api.unary(RelayService, "WriteFile", acknowledge);
    return { h, state };
  }

  test("ends a WriteFile attempt at its deadline and retries the chunk", async () => {
    const { h, state } = stallingHarness("/WriteFile");
    const outcome = h.client.sandbox(SANDBOX).writeFile("/f", "x");
    await h.clock.advance(Timing.writeAttemptDeadlineMs - 1);
    expect(state.calls).toBe(1);
    expect(state.cancels).toBe(0);

    await expect(h.clock.run(outcome)).resolves.toMatchObject({
      sizeBytes: 1n,
    });
    expect(state.calls).toBe(2);
    expect(state.cancels).toBe(1);
    expect(state.signals[0]?.reason).toBeInstanceOf(AttemptDeadlineError);
    const writes = h.api.callsOf("WriteFile");
    expect(writes).toHaveLength(1);
  });

  test("ends a WriteFile with the caller's reason on caller abort", async () => {
    const { h, state } = stallingHarness("/WriteFile", Infinity);
    const controller = new AbortController();
    const reason = new Error("caller stopped");
    const outcome = h.client
      .sandbox(SANDBOX)
      .writeFile("/f", "x", { signal: controller.signal })
      .catch((error: unknown) => error);
    await h.clock.advance(1_000);
    expect(state.calls).toBe(1);
    controller.abort(reason);
    expect(await outcome).toBe(reason);
    expect(state.calls).toBe(1);
    expect(state.cancels).toBe(1);
  });

  test("ends AuthorizeRelay at the authorization deadline without an Exec request", async () => {
    const { h, state } = stallingHarness("/AuthorizeRelay", Infinity);
    const outcome = h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"] })
      .wait();
    await expect(h.clock.run(outcome)).rejects.toMatchObject({
      code: Code.Unavailable,
      message: "AuthorizeRelay got no response within the window",
    });
    await expect(h.clock.run(outcome)).rejects.toBeInstanceOf(DataPathError);
    expect(h.clock.now()).toBe(Timing.recoveryWindowMs);
    expect(state.calls).toBe(1);
    expect(state.cancels).toBe(1);
    expect(h.api.callsOf("Exec")).toHaveLength(0);
  });

  test("ends AuthorizeRelay with the caller's reason on caller abort", async () => {
    const { h, state } = stallingHarness("/AuthorizeRelay", Infinity);
    const controller = new AbortController();
    const reason = new Error("caller stopped");
    const outcome = h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"], signal: controller.signal })
      .wait()
      .catch((error: unknown) => error);
    await h.clock.advance(1_000);
    expect(state.calls).toBe(1);
    controller.abort(reason);
    expect(await outcome).toBe(reason);
    expect(state.cancels).toBe(1);
    expect(h.api.callsOf("Exec")).toHaveLength(0);
  });

  test("keeps the pre-header cancellation and ordinary acknowledgement paths", async () => {
    const h = setup();
    h.api.unary(RelayService, "WriteFile", acknowledge);
    await expect(
      h.clock.run(h.client.sandbox(SANDBOX).writeFile("/f", "hello")),
    ).resolves.toMatchObject({ sizeBytes: 5n });
    expect(h.api.callsOf("WriteFile")).toHaveLength(1);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
  });
});

describe("a relay response body that only supplies empty chunks", () => {
  /**
   * Passes every chunk of `source` through and, after `source` has no chunk
   * left for now, supplies an empty chunk every 10 virtual seconds. Like a
   * custom fetch that does not wire the request signal to its body.
   */
  function padded(
    source: ReadableStream<Uint8Array>,
    sleep: (ms: number) => Promise<void>,
    chunks: number,
    state: { emptyChunks: number; cancels: number },
  ): Response {
    const reader = source.getReader();
    let left = chunks;
    return new Response(
      new ReadableStream<Uint8Array>({
        async pull(controller) {
          if (left > 0) {
            left--;
            const { value } = await reader.read();
            controller.enqueue(value!);
            return;
          }
          await sleep(10_000);
          if (state.cancels > 0) return;
          state.emptyChunks++;
          controller.enqueue(new Uint8Array(0));
        },
        cancel: () => {
          state.cancels++;
          void reader.cancel().catch(() => {});
        },
      }),
      { status: 200, headers: { "content-type": "application/connect+proto" } },
    );
  }

  test("ends the silent attempt at the idle limit and continues from the delivered offset", async () => {
    const state = { emptyChunks: 0, cancels: 0 };
    const h = setup({
      fetch: async (input, init): Promise<Response> => {
        const response = await h.api.fetch(input, init);
        if (!String(input).endsWith("/Exec")) return response;
        // The fake relay sends `started` and `stdout`, then stays silent.
        return padded(response.body!, (ms) => h.clock.sleep(ms), 2, state);
      },
    });
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.started());
      yield execMsg(ev.stdout(0, "one"));
      yield new Hang();
    });
    h.api.stream(RelayService, "AttachExec", function* () {
      yield attachMsg(ev.stdout(3, "two"));
      yield attachMsg(ev.exited(0));
    });

    const outcome = h.client.sandbox(SANDBOX).run({ command: ["x"] });
    await h.clock.advance(Timing.streamIdleMs - 1);
    expect(state.emptyChunks).toBeGreaterThan(0);
    expect(state.cancels).toBe(0);
    expect(h.api.callsOf("AttachExec")).toHaveLength(0);

    await h.clock.advance(1);
    expect(state.cancels).toBe(1);

    const result = await h.clock.run(outcome);
    expect(text(result.stdout)).toBe("onetwo");
    const attaches = h.api.callsOf("AttachExec");
    expect(attaches).toHaveLength(1);
    expect(attaches[0]!.request).toMatchObject({ stdoutOffset: 3n });
  });
});

const ORIGIN = "https://api.example.test";

/**
 * A stalled response whose source `cancel()` never settles, so a test proves
 * that the abort neither waits for it nor keeps the original body locked.
 * `body` is the original body, as the fetch implementation returned it.
 */
function stalledStream(contentType: string) {
  const state = { cancels: 0, reasons: [] as unknown[] };
  const response = new Response(
    new ReadableStream<Uint8Array>({
      pull: () => new Promise<void>(() => {}),
      cancel: (reason) => {
        state.cancels++;
        state.reasons.push(reason);
        return new Promise<void>(() => {});
      },
    }),
    { status: 200, headers: { "content-type": contentType } },
  );
  return { state, response, body: response.body! };
}

function counted(signal: AbortSignal) {
  const counts = { added: 0, removed: 0 };
  const add = signal.addEventListener.bind(signal);
  const remove = signal.removeEventListener.bind(signal);
  signal.addEventListener = ((type: string, ...rest: [never, never]) => {
    if (type === "abort") counts.added++;
    return (add as Function)(type, ...rest);
  }) as typeof signal.addEventListener;
  signal.removeEventListener = ((type: string, ...rest: [never, never]) => {
    if (type === "abort") counts.removed++;
    return (remove as Function)(type, ...rest);
  }) as typeof signal.removeEventListener;
  return counts;
}

describe("a relay server stream whose body stalls", () => {
  function streamingHarness() {
    const stalled = stalledStream("application/connect+proto");
    const state = { calls: 0, signals: [] as AbortSignal[] };
    const h = setup({
      fetch: (input, init): Promise<Response> => {
        if (String(input).endsWith("/Exec")) {
          state.calls++;
          if (init?.signal) state.signals.push(init.signal);
          return Promise.resolve(stalled.response);
        }
        return h.api.fetch(input, init);
      },
    });
    return { h, state, stalled };
  }

  test("a caller abort cancels the source once and unlocks the original body", async () => {
    const { h, state, stalled } = streamingHarness();
    const controller = new AbortController();
    const reason = new Error("caller stopped");
    const outcome = h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"], signal: controller.signal })
      .wait()
      .catch((error: unknown) => error);
    await h.clock.advance(1_000);
    expect(state.calls).toBe(1);
    expect(stalled.body.locked).toBe(true);

    controller.abort(reason);
    expect(await outcome).toBe(reason);
    expect(stalled.state.cancels).toBe(1);
    expect(stalled.state.reasons[0]).toBe(reason);
    expect(stalled.body.locked).toBe(false);
    expect(state.calls).toBe(1);
  });

  test("the byte-idle abort cancels the source once and unlocks the original body", async () => {
    const { h, state, stalled } = streamingHarness();
    const settled = h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"] })
      .wait()
      .catch((error: unknown) => error);
    await h.clock.advance(Timing.streamIdleMs - 1);
    expect(stalled.state.cancels).toBe(0);
    expect(stalled.body.locked).toBe(true);

    await h.clock.advance(1);
    expect(stalled.state.cancels).toBe(1);
    expect(stalled.state.reasons[0]).toBeInstanceOf(StreamIdleError);
    expect(state.signals[0]?.reason).toBeInstanceOf(StreamIdleError);
    expect(stalled.body.locked).toBe(false);
    await h.clock.run(settled);
    expect(stalled.state.cancels).toBe(1);
  });
});

describe("guardedFetch body ownership", () => {
  function connection(fetch: typeof globalThis.fetch) {
    return { origin: ORIGIN, fetch, activity: new ActivityRegistry() } as never;
  }
  const STREAM_URL = `${ORIGIN}/${RelayService.typeName}/Exec`;

  test("releases the abort listener when the body ends normally", async () => {
    const controller = new AbortController();
    const counts = counted(controller.signal);
    const fetch = guardedFetch(
      connection(async () => new Response("hello", { status: 200 })),
    );
    const response = await fetch(STREAM_URL, { signal: controller.signal });
    // The pre-header race has removed its own listener; the body holds one.
    expect(counts.added - counts.removed).toBe(1);
    expect(await response.text()).toBe("hello");
    expect(counts.added - counts.removed).toBe(0);
    controller.abort(new Error("after the end"));
  });

  test("keeps byte activity counting while the body flows", async () => {
    const registry = new ActivityRegistry();
    let notified = 0;
    const { id } = registry.register(() => notified++);
    const fetch = guardedFetch({
      origin: ORIGIN,
      fetch: async () =>
        new Response(
          new ReadableStream<Uint8Array>({
            start(controller) {
              controller.enqueue(new Uint8Array([1]));
              controller.enqueue(new Uint8Array([2]));
              controller.close();
            },
          }),
        ),
      activity: registry,
    } as never);
    const response = await fetch(STREAM_URL, {
      signal: new AbortController().signal,
      headers: { [ACTIVITY_HEADER]: id },
    });
    await response.arrayBuffer();
    expect(notified).toBe(2);
  });

  test("does not count an empty chunk as byte activity", async () => {
    const registry = new ActivityRegistry();
    let notified = 0;
    const { id } = registry.register(() => notified++);
    const fetch = guardedFetch({
      origin: ORIGIN,
      fetch: async () =>
        new Response(
          new ReadableStream<Uint8Array>({
            start(controller) {
              controller.enqueue(new Uint8Array(0));
              controller.enqueue(new Uint8Array([1]));
              controller.enqueue(new Uint8Array(0));
              controller.close();
            },
          }),
        ),
      activity: registry,
    } as never);
    const response = await fetch(STREAM_URL, {
      signal: new AbortController().signal,
      headers: { [ACTIVITY_HEADER]: id },
    });
    expect((await response.arrayBuffer()).byteLength).toBe(1);
    expect(notified).toBe(1);
  });

  test("the end of the body delivers it in full and unlocks the source", async () => {
    const source = new Response(
      new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(new TextEncoder().encode("hello "));
          controller.enqueue(new TextEncoder().encode("world"));
          controller.close();
        },
      }),
    );
    const original = source.body!;
    const fetch = guardedFetch(connection(async () => source));
    const response = await fetch(STREAM_URL, {
      signal: new AbortController().signal,
    });
    expect(original.locked).toBe(true);
    expect(await response.text()).toBe("hello world");
    expect(original.locked).toBe(false);
  });

  test("a failed source read reports the original error and unlocks the source", async () => {
    const failure = new Error("source failed");
    const source = new Response(
      new ReadableStream<Uint8Array>({
        pull(controller) {
          controller.error(failure);
        },
      }),
    );
    const original = source.body!;
    const fetch = guardedFetch(connection(async () => source));
    const response = await fetch(STREAM_URL, {
      signal: new AbortController().signal,
    });
    expect(original.locked).toBe(true);
    expect(await response.arrayBuffer().catch((error: unknown) => error)).toBe(
      failure,
    );
    expect(original.locked).toBe(false);
  });

  test("a cancel of the response body cancels the source with the reason and unlocks it", async () => {
    const reasons: unknown[] = [];
    const source = new Response(
      new ReadableStream<Uint8Array>({
        pull: () => new Promise<void>(() => {}),
        cancel: (reason) => {
          reasons.push(reason);
        },
      }),
    );
    const original = source.body!;
    const reason = new Error("consumer stopped");
    const fetch = guardedFetch(connection(async () => source));
    const response = await fetch(STREAM_URL, {
      signal: new AbortController().signal,
    });
    expect(original.locked).toBe(true);
    await response.body!.cancel(reason);
    expect(reasons).toEqual([reason]);
    expect(original.locked).toBe(false);
  });

  test("a cancel of the response body does not wait for the source cancel", async () => {
    const stalled = stalledStream("application/proto");
    const reason = new Error("consumer stopped");
    const fetch = guardedFetch(connection(async () => stalled.response));
    const response = await fetch(STREAM_URL, {
      signal: new AbortController().signal,
    });
    let settled = false;
    void response.body!.cancel(reason).then(() => {
      settled = true;
    });
    // One macrotask is enough for a cancel that does not wait for the source.
    await new Promise<void>((resolve) => setTimeout(resolve, 0));
    expect(settled).toBe(true);
    expect(stalled.state.cancels).toBe(1);
    expect(stalled.state.reasons[0]).toBe(reason);
    expect(stalled.body.locked).toBe(false);
  });

  test("a cancel of the response body ignores a failed source cancel", async () => {
    let cancels = 0;
    const source = new Response(
      new ReadableStream<Uint8Array>({
        pull: () => new Promise<void>(() => {}),
        cancel: () => {
          cancels++;
          return Promise.reject(new Error("source cancel failed"));
        },
      }),
    );
    const original = source.body!;
    const fetch = guardedFetch(connection(async () => source));
    const response = await fetch(STREAM_URL, {
      signal: new AbortController().signal,
    });
    await expect(
      response.body!.cancel(new Error("consumer stopped")),
    ).resolves.toBeUndefined();
    expect(cancels).toBe(1);
    expect(original.locked).toBe(false);
  });

  test("an abort in the middle of a body settles the read and unlocks the source", async () => {
    const stalled = stalledStream("application/connect+proto");
    const controller = new AbortController();
    const reason = new Error("caller stopped");
    const fetch = guardedFetch(connection(async () => stalled.response));
    const response = await fetch(STREAM_URL, { signal: controller.signal });
    const read = response.arrayBuffer().catch((error: unknown) => error);
    controller.abort(reason);
    expect(await read).toBe(reason);
    expect(stalled.state.cancels).toBe(1);
    expect(stalled.body.locked).toBe(false);
  });
});
