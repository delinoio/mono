// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import type { Clock } from "./clock.ts";
import { Timing } from "./relay/context.ts";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import { ownsandError } from "./testing/fake-api.ts";
import {
  attachMsg,
  ev,
  execMsg,
  file,
  SANDBOX,
  setup,
} from "./testing/harness.ts";
import type { VirtualClock } from "./testing/virtual-clock.ts";

const RELAY_FAILURE = "relay lost: distinct failure message";
const ATTACH_EXEC_ID = "0192f4b6-7c3a-7def-8abc-0123456789ac";

/** The wake of the first back-off sleep that lands exactly at window expiry. */
const WAKE_AT_EXPIRY_MS = Timing.recoveryWindowMs - Timing.backoffInitialMs;

interface LateWake {
  clock: Clock;
  /** Runs after the first back-off sleep resolved and before its caller resumes. */
  afterFirstSleep: { run?: () => void };
}

/**
 * A clock whose first back-off sleep wakes `lateByMs` after its time, as a
 * suspended process or a starved event loop does: the monotonic time jumps
 * when the sleep resolves.
 */
function lateWakeClock(clock: VirtualClock, lateByMs: number): LateWake {
  let skew = 0;
  let slept = false;
  const afterFirstSleep: LateWake["afterFirstSleep"] = {};
  return {
    afterFirstSleep,
    clock: {
      now: () => clock.now() + skew,
      wallNow: () => clock.wallNow() + skew,
      async sleep(ms, signal) {
        await clock.sleep(ms, signal);
        if (!slept) {
          slept = true;
          skew += lateByMs;
          afterFirstSleep.run?.();
        }
      },
    },
  };
}

function setupLate(lateByMs: number) {
  let late!: LateWake;
  const h = setup((clock) => {
    late = lateWakeClock(clock, lateByMs);
    return { clock: late.clock };
  });
  return { h, late };
}

const RELAY_METHODS = ["Exec", "AttachExec", "ReadFile", "WriteFile"] as const;

/** The number of relay RPCs of any kind that the fake API received. */
function relayCalls(h: ReturnType<typeof setup>): number {
  return RELAY_METHODS.reduce((n, m) => n + h.api.callsOf(m).length, 0);
}

/**
 * The first relay RPC of the operation fails with a retryable `unavailable`.
 * An exec continues with `AttachExec` after that failure, so the attach
 * handler fails only for an operation that starts with it.
 */
function failFirstRelayCall(
  h: ReturnType<typeof setup>,
  attachFails: boolean,
): void {
  // Unavailable discards the grant, so the next relay call needs a renewal.
  h.api.stream(RelayService, "Exec", async function* (_req, call) {
    if (call.index === 0) throw ownsandError(Code.Unavailable, RELAY_FAILURE);
    yield execMsg(ev.accepted());
    yield execMsg(ev.started());
    yield execMsg(ev.exited(0));
  });
  h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
    if (attachFails && call.index === 0)
      throw ownsandError(Code.Unavailable, RELAY_FAILURE);
    yield attachMsg(ev.accepted());
    yield attachMsg(ev.started());
    yield attachMsg(ev.exited(0));
  });
  h.api.stream(RelayService, "ReadFile", function* (_req, call) {
    if (call.index === 0) throw ownsandError(Code.Unavailable, RELAY_FAILURE);
    yield file.accepted();
    yield file.chunk(0, "abc");
    yield file.end(3);
  });
  h.api.unary(RelayService, "WriteFile", (req, call) => {
    if (call.index === 0) throw ownsandError(Code.Unavailable, RELAY_FAILURE);
    return {
      writeId: req.writeId,
      offset: req.offset,
      length: BigInt(req.data.length),
      finished: true,
      sizeBytes: req.finish?.sizeBytes ?? 0n,
    };
  });
}

type Operation = (
  h: ReturnType<typeof setup>,
  signal?: AbortSignal,
) => Promise<unknown>;

const OPERATIONS: Record<string, { run: Operation; attachFails?: true }> = {
  exec: {
    run: (h, signal) =>
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"], signal })
        .wait(),
  },
  attachExec: {
    attachFails: true,
    run: (h, signal) =>
      h.client.sandbox(SANDBOX).attachExec(ATTACH_EXEC_ID, { signal }).wait(),
  },
  readFile: {
    run: async (h, signal) => {
      for await (const chunk of h.client
        .sandbox(SANDBOX)
        .readFile("/f", { signal })) {
        void chunk;
      }
    },
  },
  readFileBytes: {
    run: (h, signal) =>
      h.client.sandbox(SANDBOX).readFileBytes("/f", { signal }),
  },
  writeFile: {
    run: (h, signal) =>
      h.client.sandbox(SANDBOX).writeFile("/f", "hello", { signal }),
  },
};

describe("a relay back-off that wakes at or after the recovery deadline", () => {
  describe.each(Object.entries(OPERATIONS))("%s", (_name, op) => {
    test.each([
      ["exactly at expiry", WAKE_AT_EXPIRY_MS],
      ["after expiry", WAKE_AT_EXPIRY_MS + 1],
      ["long after expiry", 10 * Timing.recoveryWindowMs],
    ])(
      "keeps the original relay failure when it wakes %s",
      async (_when, lateByMs) => {
        const { h } = setupLate(lateByMs);
        failFirstRelayCall(h, op.attachFails === true);
        const error = await h.clock.run(op.run(h)).catch((e: unknown) => e);
        expect(error).toBeInstanceOf(ConnectError);
        expect(error).toMatchObject({
          code: Code.Unavailable,
          rawMessage: RELAY_FAILURE,
        });
        // One authorization, one relay attempt, and no renewal after expiry.
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
        expect(relayCalls(h)).toBe(1);
      },
    );

    test("renews the discarded grant and retries when it wakes inside the window", async () => {
      const { h } = setupLate(30_000);
      failFirstRelayCall(h, op.attachFails === true);
      await h.clock.run(op.run(h));
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(2);
      expect(relayCalls(h)).toBe(2);
    });

    test("returns the caller's abort reason when the caller cancels before the sleep continuation runs", async () => {
      const { h, late } = setupLate(WAKE_AT_EXPIRY_MS);
      failFirstRelayCall(h, op.attachFails === true);
      const caller = new AbortController();
      const reason = new Error("caller gave up");
      // The sleep already resolved, so only the post-sleep check can see this.
      late.afterFirstSleep.run = () => caller.abort(reason);
      const error = await h.clock
        .run(op.run(h, caller.signal))
        .catch((e: unknown) => e);
      expect(error).toBe(reason);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
      expect(relayCalls(h)).toBe(1);
    });
  });
});
