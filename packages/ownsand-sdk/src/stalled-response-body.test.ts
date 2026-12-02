// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { DataPathError } from "./errors.ts";
import { Timing } from "./relay/context.ts";
import { AttemptDeadlineError } from "./relay/stream.ts";
import type { WriteFileRequest } from "@delino/ownsand-protos/v1/data_frame_pb";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import { SANDBOX, setup } from "./testing/harness.ts";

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
