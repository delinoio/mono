// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, rs, test } from "@rstest/core";
import { getEventListeners } from "node:events";
import { DataPathError, OwnSandError } from "./errors.ts";
import { ExecResultKind } from "./operations/exec.ts";

import { Disconnect } from "./testing/fake-api.ts";
import {
  ev,
  execMsg,
  SANDBOX,
  setup,
  type Harness,
} from "./testing/harness.ts";
import { expectTransportInterruption } from "./testing/recovery-assert.ts";
import {
  SandboxEndReason,
  SandboxState,
} from "@delino/ownsand-protos/v1/common_pb";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import {
  GetSandboxResponseSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";

const MIN = 60_000;

/** Runs fn after ms of virtual time. */
function after(h: Harness, ms: number, fn: () => void): void {
  void h.clock.sleep(ms).then(fn);
}

function runExec(h: Harness, signal?: AbortSignal) {
  return h.client
    .sandbox(SANDBOX)
    .exec({ command: ["x"], signal })
    .wait();
}

/** Holds the selected lookup at the fetch boundary, even after abort. */
function observeStateLookups(holdLookup?: number) {
  const reply = Promise.withResolvers<Response>();
  const lookups: {
    fetchSignal: AbortSignal | null | undefined;
    lookupSignal: AbortSignal | undefined;
    timerSignal: AbortSignal | undefined;
    otherRequests: number;
  }[] = [];
  const h = setup({
    fetch(input, init) {
      if (String(input).endsWith("/GetSandbox")) {
        lookups.push({
          fetchSignal: init?.signal,
          lookupSignal: getSandbox.mock.calls.at(-1)?.[1]?.signal,
          timerSignal: sleep.mock.calls.at(-1)?.[1],
          otherRequests: h.api.fetchedUrls.length,
        });
        if (lookups.length === holdLookup) return reply.promise;
      }
      return h.api.fetch(input, init);
    },
  });
  const getSandbox = rs.spyOn(h.client.sandboxes, "getSandbox");
  const sleep = rs.spyOn(h.clock, "sleep");
  return { h, lookups, reply };
}

function expectLookupCleanedUp(
  lookup: ReturnType<typeof observeStateLookups>["lookups"][number],
): void {
  expect(lookup.timerSignal?.aborted).toBe(true);
  expect(lookup.lookupSignal).toBeDefined();
  expect(getEventListeners(lookup.lookupSignal!, "abort")).toHaveLength(0);
}

function sandboxStateReply(state = SandboxState.PAUSED): Response {
  return new Response(
    toBinary(
      GetSandboxResponseSchema,
      create(GetSandboxResponseSchema, {
        sandbox: { sandboxId: SANDBOX, state },
      }),
    ),
    { headers: { "content-type": "application/proto" } },
  );
}

function attachWithoutRecord(h: Harness): void {
  h.api.stream(RelayService, "AttachExec", async function* () {
    throw new ConnectError("no exec record", Code.NotFound);
  });
}

/** An exec whose first send disconnects and whose AttachExec has no record. */
function disconnectThenNoRecord(h: Harness): void {
  h.api.stream(RelayService, "Exec", async function* (_req, call) {
    if (call.index === 0) {
      yield new Disconnect();
      return;
    }
    yield execMsg(ev.accepted());
    yield execMsg(ev.started());
    yield execMsg(ev.exited(0));
  });
  attachWithoutRecord(h);
}

/** Clean rotation before started leaves the recovery window inactive. */
function rotateThenNoRecord(h: Harness): void {
  h.api.stream(RelayService, "Exec", async function* (_req, call) {
    yield execMsg(ev.accepted());
    if (call.index === 0) return;
    yield execMsg(ev.started());
    yield execMsg(ev.exited(0));
  });
  attachWithoutRecord(h);
}

/**
 * A clock for a timer that wakes early. The first sleep of `remainingMs` is
 * truncated to whole milliseconds, as `setTimeout` truncates a fractional
 * delay, and `leaveRemaining` shifts the monotonic time so that the recovery
 * window has `remainingMs` left when the next state lookup starts. The
 * lookup `lookupIndex` replies `DELETED` after `replyAfterMs` of virtual time.
 */
function earlyWakeLookup(
  lookupIndex: number,
  remainingMs: number,
  replyAfterMs: number,
) {
  let monotonicOffset = 0;
  const h = setup((clock) => ({
    clock: {
      now: () => clock.now() + monotonicOffset,
      wallNow: () => clock.wallNow(),
      sleep: (ms, signal) =>
        clock.sleep(ms === remainingMs ? Math.floor(ms) : ms, signal),
    },
  }));
  const lookup = { liveAtReply: undefined as boolean | undefined };
  h.api.unary(SandboxService, "GetSandbox", async (req, call) => {
    if (call.index !== lookupIndex) {
      return {
        sandbox: { sandboxId: req.sandboxId, state: SandboxState.RUNNING },
      };
    }
    await h.clock.sleep(replyAfterMs);
    lookup.liveAtReply = !call.signal.aborted;
    return {
      sandbox: {
        sandboxId: req.sandboxId,
        state: SandboxState.DELETED,
        endReason: SandboxEndReason.IDLE_TTL_EXPIRED,
      },
    };
  });
  return {
    h,
    lookup,
    leaveRemaining: () => {
      monotonicOffset = MIN - remainingMs - h.clock.now();
    },
  };
}

/** Lets a state lookup settle after the deadline but before the timer runs. */
function lateLookup(
  replyAt: number,
  lookupIndex = 0,
  error?: ConnectError,
): Harness {
  let monotonicOffset = 0;
  const h = setup((clock) => ({
    clock: {
      now: () => clock.now() + monotonicOffset,
      wallNow: () => clock.wallNow(),
      sleep: (ms, signal) => clock.sleep(ms, signal),
    },
  }));
  h.api.unary(SandboxService, "GetSandbox", (req, call) => {
    const late = call.index === lookupIndex;
    if (late) {
      expect(call.signal.aborted).toBe(false);
      monotonicOffset = replyAt - h.clock.now();
      if (error !== undefined) throw error;
    }
    return {
      sandbox: {
        sandboxId: req.sandboxId,
        state: late ? SandboxState.PAUSED : SandboxState.RUNNING,
      },
    };
  });
  return h;
}

describe("the pre-start state lookup after AttachExec not_found", () => {
  test("caller cancellation ends a held lookup outside the recovery window", async () => {
    const { h, lookups, reply } = observeStateLookups(1);
    rotateThenNoRecord(h);
    const caller = new AbortController();
    const reason = new Error("caller gave up");
    const outcome = runExec(h, caller.signal).catch((error) => error);
    await h.clock.advance(0);
    expect(lookups).toHaveLength(1);
    expect(lookups[0]!.fetchSignal?.aborted).toBe(false);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(1);

    caller.abort(reason);
    try {
      expect(await h.clock.run(outcome, 0)).toBe(reason);
      expect(lookups[0]!.fetchSignal?.reason).toBe(reason);
    } finally {
      reply.resolve(sandboxStateReply(SandboxState.RUNNING));
      await h.clock.advance(MIN);
    }
    expect(lookups).toHaveLength(1);
    expect(h.api.fetchedUrls).toHaveLength(lookups[0]!.otherRequests);
  });

  test("a live caller can resend the same request after a lookup longer than a recovery window", async () => {
    const { h, lookups, reply } = observeStateLookups(1);
    rotateThenNoRecord(h);
    const caller = new AbortController();
    const outcome = runExec(h, caller.signal);
    await h.clock.advance(2 * MIN);
    expect(lookups).toHaveLength(1);
    expect(lookups[0]!.fetchSignal?.aborted).toBe(false);
    expect(h.api.callsOf("Exec")).toHaveLength(1);

    reply.resolve(sandboxStateReply(SandboxState.RUNNING));
    expect((await h.clock.run(outcome)).kind).toBe(ExecResultKind.Exited);
    const execs = h.api.callsOf("Exec");
    expect(execs).toHaveLength(2);
    expect(execs[1]!.request).toEqual(execs[0]!.request);
    expect(h.api.callsOf("AttachExec")).toHaveLength(1);
  });

  test("a stalled GetSandbox ends at the recovery deadline with the last relay failure and sends no further Exec", async () => {
    const h = setup();
    disconnectThenNoRecord(h);
    let lookupSignal: AbortSignal | undefined;
    h.api.unary(SandboxService, "GetSandbox", (_req, call) => {
      lookupSignal = call.signal;
      return new Promise<never>(() => {});
    });
    const error = await h.clock.run(runExec(h)).catch((e) => e);
    expectTransportInterruption(error);
    expect(h.clock.now()).toBe(MIN);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
    expect(lookupSignal?.aborted).toBe(true);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
  });

  test.each(["late PAUSED reply", "late rejection"])(
    "a fetch that ignores abort ends at the deadline and discards a %s",
    async (lateOutcome) => {
      const { h, lookups, reply } = observeStateLookups(1);
      disconnectThenNoRecord(h);
      const caller = new AbortController();
      const error = await h.clock
        .run(runExec(h, caller.signal))
        .catch((e) => e);
      expectTransportInterruption(error);
      expect(h.clock.now()).toBe(MIN);
      expect(lookups).toHaveLength(1);
      expect(lookups[0]!.fetchSignal?.aborted).toBe(true);
      expectLookupCleanedUp(lookups[0]!);
      expect(getEventListeners(caller.signal, "abort")).toHaveLength(0);
      expect(h.api.callsOf("Exec")).toHaveLength(1);
      expect(h.api.callsOf("AttachExec")).toHaveLength(1);
      expect(h.api.fetchedUrls).toHaveLength(lookups[0]!.otherRequests);

      if (lateOutcome === "late rejection") {
        reply.reject(new TypeError("lookup transport failed"));
      } else {
        reply.resolve(sandboxStateReply());
      }
      await h.clock.advance(MIN);
      expect(lookups).toHaveLength(1);
      expect(h.api.fetchedUrls).toHaveLength(lookups[0]!.otherRequests);
    },
  );

  test.each([MIN, MIN + 1])(
    "a PAUSED reply at %i ms returns the last relay failure",
    async (replyAt) => {
      const h = lateLookup(replyAt);
      disconnectThenNoRecord(h);
      const error = await h.clock.run(runExec(h)).catch((e) => e);
      expectTransportInterruption(error);
      expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
      expect(h.api.callsOf("AttachExec")).toHaveLength(1);
      expect(h.api.callsOf("Exec")).toHaveLength(1);
    },
  );

  test("a lookup error at expiry keeps the last relay failure before the timer runs", async () => {
    const h = lateLookup(
      MIN,
      0,
      new ConnectError("lookup failed", Code.Unavailable),
    );
    disconnectThenNoRecord(h);
    const error = await h.clock.run(runExec(h)).catch((e) => e);
    expectTransportInterruption(error);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(1);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
  });

  test("a timer that wakes early leaves the lookup live and a DELETED reply ends exec", async () => {
    const { h, lookup, leaveRemaining } = earlyWakeLookup(0, 100.75, 100.5);
    h.api.stream(RelayService, "Exec", async function* (_req, call) {
      if (call.index === 0) {
        yield new Disconnect();
        return;
      }
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      leaveRemaining();
      throw new ConnectError("no exec record", Code.NotFound);
    });
    const result = await h.clock.run(runExec(h));
    expect(lookup.liveAtReply).toBe(true);
    expect(result).toMatchObject({
      kind: ExecResultKind.SandboxEnded,
      reason: SandboxEndReason.IDLE_TTL_EXPIRED,
    });
    expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(1);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
  });

  test("a caller abort before the deadline cancels the lookup and returns the caller's reason exactly", async () => {
    const h = setup();
    disconnectThenNoRecord(h);
    let lookupSignal: AbortSignal | undefined;
    h.api.unary(SandboxService, "GetSandbox", (_req, call) => {
      lookupSignal = call.signal;
      return new Promise<never>(() => {});
    });
    const caller = new AbortController();
    const reason = new Error("caller gave up");
    const outcome = runExec(h, caller.signal).catch((e) => e);
    await h.clock.advance(30_000);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
    caller.abort(reason);
    expect(await outcome).toBe(reason);
    expect(h.clock.now()).toBe(30_000);
    expect(lookupSignal?.aborted).toBe(true);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
  });

  test("caller cancellation ends a fetch that ignores abort with the caller's exact reason", async () => {
    const { h, lookups, reply } = observeStateLookups(1);
    disconnectThenNoRecord(h);
    const caller = new AbortController();
    const reason = new Error("caller gave up");
    const outcome = runExec(h, caller.signal).catch((error) => error);
    await h.clock.advance(30_000);
    expect(lookups).toHaveLength(1);
    expect(lookups[0]!.fetchSignal?.aborted).toBe(false);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(1);
    caller.abort(reason);

    expect(await h.clock.run(outcome)).toBe(reason);
    expect(h.clock.now()).toBe(30_000);
    expect(lookups[0]!.fetchSignal?.reason).toBe(reason);
    expectLookupCleanedUp(lookups[0]!);
    expect(getEventListeners(caller.signal, "abort")).toHaveLength(0);
    expect(h.api.fetchedUrls).toHaveLength(lookups[0]!.otherRequests);
    reply.resolve(sandboxStateReply());
    await h.clock.advance(MIN);
    expect(lookups).toHaveLength(1);
    expect(h.api.fetchedUrls).toHaveLength(lookups[0]!.otherRequests);
  });

  test("a prompt RUNNING result resends the original request with the same exec ID", async () => {
    const { h, lookups } = observeStateLookups();
    disconnectThenNoRecord(h);
    const caller = new AbortController();
    const result = await h.clock.run(runExec(h, caller.signal));
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(lookups).toHaveLength(1);
    expectLookupCleanedUp(lookups[0]!);
    expect(getEventListeners(caller.signal, "abort")).toHaveLength(0);
    const execs = h.api.callsOf("Exec").map((c) => c.request as any);
    expect(execs).toHaveLength(2);
    expect(execs[1]).toEqual(execs[0]);
    expect(execs[1].execId).not.toBe("");
  });

  test("a prompt PAUSED result still waits for the resume past the deadline", async () => {
    const h = setup();
    disconnectThenNoRecord(h);
    h.state.value = SandboxState.PAUSED;
    h.api.unary(SandboxService, "GetSandbox", (req, call) => {
      if (call.index === 1) {
        throw new ConnectError("lookup failed", Code.Unavailable);
      }
      return {
        sandbox: {
          sandboxId: req.sandboxId,
          state: call.index === 2 ? SandboxState.UNREACHABLE : h.state.value,
        },
      };
    });
    after(h, 3 * MIN, () => {
      h.state.value = SandboxState.RUNNING;
    });
    const result = await h.clock.run(runExec(h));
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(h.clock.now()).toBeGreaterThan(MIN);
    const execs = h.api.callsOf("Exec");
    expect(execs).toHaveLength(2);
    expect(execs[1]?.request).toEqual(execs[0]?.request);
  });

  test("rejects a missing sandbox on the first resume poll", async () => {
    const h = setup();
    disconnectThenNoRecord(h);
    h.api.unary(SandboxService, "GetSandbox", (req, call) => {
      if (call.index === 1) return {};
      return {
        sandbox: {
          sandboxId: req.sandboxId,
          state: call.index === 0 ? SandboxState.PAUSED : SandboxState.RUNNING,
        },
      };
    });
    const error = await h.clock.run(runExec(h)).catch((e) => e);
    expect(error).toBeInstanceOf(OwnSandError);
    expect(error.message).toBe("the response carried no sandbox");
    expect(h.api.callsOf("GetSandbox")).toHaveLength(2);
    expect(h.api.callsOf("AttachExec")).toHaveLength(1);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
  });

  test("a missing sandbox in the advisory lookup still allows the resend", async () => {
    const h = setup();
    disconnectThenNoRecord(h);
    h.api.unary(SandboxService, "GetSandbox", () => ({}));
    const result = await h.clock.run(runExec(h));
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
    expect(h.api.callsOf("Exec")).toHaveLength(2);
  });

  test("a prompt lookup failure still resends the request while budget remains", async () => {
    const h = setup();
    disconnectThenNoRecord(h);
    h.api.unary(SandboxService, "GetSandbox", () => {
      throw new ConnectError("lookup failed", Code.Unavailable);
    });
    const result = await h.clock.run(runExec(h));
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(h.api.callsOf("Exec")).toHaveLength(2);
  });
});

describe("the sandbox state lookup while exec is paused", () => {
  test.each(["late RUNNING reply", "late rejection"])(
    "caller cancellation ends a held lookup and discards a %s",
    async (lateOutcome) => {
      const { h, lookups, reply } = observeStateLookups(1);
      h.api.stream(RelayService, "Exec", async function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.started());
        yield execMsg(ev.paused());
      });
      const caller = new AbortController();
      const reason = new Error("caller gave up");
      const outcome = runExec(h, caller.signal).catch((error) => error);
      await h.clock.advance(1_999);
      expect(lookups).toHaveLength(0);
      await h.clock.advance(1);
      expect(lookups).toHaveLength(1);
      expect(lookups[0]!.fetchSignal?.aborted).toBe(false);
      expect(h.api.callsOf("Exec")).toHaveLength(1);
      expect(h.api.callsOf("AttachExec")).toHaveLength(0);

      caller.abort(reason);
      try {
        expect(await h.clock.run(outcome, 0)).toBe(reason);
        expect(lookups[0]!.fetchSignal?.reason).toBe(reason);
      } finally {
        if (lateOutcome === "late rejection") {
          reply.reject(new TypeError("lookup transport failed"));
        } else {
          reply.resolve(sandboxStateReply(SandboxState.RUNNING));
        }
        await h.clock.advance(MIN);
      }
      expect(lookups).toHaveLength(1);
      expect(h.api.fetchedUrls).toHaveLength(lookups[0]!.otherRequests);
    },
  );
});

describe("a resent ExecRequest that the agent rejects with failed_precondition", () => {
  /** The resend (second Exec call) is rejected; later sends succeed. */
  function rejectedResend(h: Harness, onReject: () => void): void {
    h.api.stream(RelayService, "Exec", async function* (_req, call) {
      if (call.index === 0) {
        yield new Disconnect();
        return;
      }
      if (call.index === 1) {
        onReject();
        throw new ConnectError("sandbox is paused", Code.FailedPrecondition);
      }
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      throw new ConnectError("no exec record", Code.NotFound);
    });
  }

  test("a second lookup whose fetch ignores abort returns the original failed_precondition at the deadline", async () => {
    const { h, lookups, reply } = observeStateLookups(2);
    rejectedResend(h, () => {});
    const error = await h.clock.run(runExec(h)).catch((e) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect(error).toMatchObject({
      code: Code.FailedPrecondition,
      rawMessage: "sandbox is paused",
    });
    expect(h.clock.now()).toBe(MIN);
    expect(lookups).toHaveLength(2);
    expect(lookups[1]!.fetchSignal?.aborted).toBe(true);
    expectLookupCleanedUp(lookups[1]!);
    expect(h.api.callsOf("AttachExec")).toHaveLength(1);
    const execs = h.api.callsOf("Exec");
    expect(execs).toHaveLength(2);
    expect(execs[1]?.request).toEqual(execs[0]?.request);
    expect(h.api.fetchedUrls).toHaveLength(lookups[1]!.otherRequests);

    reply.resolve(sandboxStateReply());
    await h.clock.advance(MIN);
    expect(lookups).toHaveLength(2);
    expect(h.api.fetchedUrls).toHaveLength(lookups[1]!.otherRequests);
  });

  test.each([MIN, MIN + 1])(
    "a PAUSED reply at %i ms returns the original failed_precondition",
    async (replyAt) => {
      const h = lateLookup(replyAt, 1);
      rejectedResend(h, () => {});
      const error = await h.clock.run(runExec(h)).catch((e) => e);
      expect(error).toBeInstanceOf(ConnectError);
      expect(error).toMatchObject({
        code: Code.FailedPrecondition,
        rawMessage: "sandbox is paused",
      });
      expect(h.api.callsOf("GetSandbox")).toHaveLength(2);
      expect(h.api.callsOf("AttachExec")).toHaveLength(1);
      expect(h.api.callsOf("Exec")).toHaveLength(2);
    },
  );

  test("a timer that wakes early leaves the second lookup live and a DELETED reply ends exec", async () => {
    const { h, lookup, leaveRemaining } = earlyWakeLookup(1, 100.75, 100.5);
    rejectedResend(h, leaveRemaining);
    const result = await h.clock.run(runExec(h));
    expect(lookup.liveAtReply).toBe(true);
    expect(result).toMatchObject({
      kind: ExecResultKind.SandboxEnded,
      reason: SandboxEndReason.IDLE_TTL_EXPIRED,
    });
    expect(h.api.callsOf("GetSandbox")).toHaveLength(2);
    expect(h.api.callsOf("AttachExec")).toHaveLength(1);
    expect(h.api.callsOf("Exec")).toHaveLength(2);
  });

  test("waits for a pause that outlasts the 60-second window and resends the identical request", async () => {
    const h = setup();
    rejectedResend(h, () => {
      h.state.value = SandboxState.PAUSED;
      after(h, 3 * MIN, () => {
        h.state.value = SandboxState.RUNNING;
      });
    });
    const result = await h.clock.run(runExec(h));
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(h.clock.now()).toBeGreaterThan(3 * MIN);
    const execs = h.api.callsOf("Exec").map((c) => c.request as any);
    expect(execs).toHaveLength(3);
    expect(execs[1]).toEqual(execs[0]);
    expect(execs[2]).toEqual(execs[0]);
  });

  test("returns the sandbox end result when the sandbox ends during the pause", async () => {
    const h = setup();
    let ended = false;
    rejectedResend(h, () => {
      h.state.value = SandboxState.PAUSED;
      after(h, 2 * MIN, () => {
        ended = true;
      });
    });
    h.api.unary(SandboxService, "GetSandbox", (req) => ({
      sandbox: {
        sandboxId: req.sandboxId,
        state: ended ? SandboxState.DELETED : h.state.value,
        endReason: ended ? SandboxEndReason.IDLE_TTL_EXPIRED : undefined,
      },
    }));
    const result = await h.clock.run(runExec(h));
    expect(result).toMatchObject({
      kind: ExecResultKind.SandboxEnded,
      reason: SandboxEndReason.IDLE_TTL_EXPIRED,
    });
    expect(h.api.callsOf("Exec")).toHaveLength(2);
  });

  test("returns the sandbox end result when the state read already shows an ended sandbox", async () => {
    const h = setup();
    rejectedResend(h, () => {
      h.state.value = SandboxState.DELETED;
    });
    const result = await h.clock.run(runExec(h));
    expect(result.kind).toBe(ExecResultKind.SandboxEnded);
    expect(h.api.callsOf("Exec")).toHaveLength(2);
  });

  test("a caller abort during the pause returns the caller's reason and sends no further Exec", async () => {
    const h = setup();
    rejectedResend(h, () => {
      h.state.value = SandboxState.PAUSED;
    });
    const caller = new AbortController();
    const reason = new Error("caller gave up");
    const outcome = runExec(h, caller.signal).catch((e) => e);
    await h.clock.advance(5 * MIN);
    expect(h.api.callsOf("Exec")).toHaveLength(2);
    caller.abort(reason);
    expect(await outcome).toBe(reason);
    expect(h.api.callsOf("Exec")).toHaveLength(2);
  });

  test("stops with a deadline_exceeded DataPathError when the exec ID expires during the pause", async () => {
    const h = setup();
    rejectedResend(h, () => {
      h.state.value = SandboxState.PAUSED;
      after(h, 16 * MIN, () => {
        h.state.value = SandboxState.RUNNING;
      });
    });
    const error = await h.clock.run(runExec(h)).catch((e) => e);
    expect(error).toBeInstanceOf(DataPathError);
    expect(error.code).toBe(Code.DeadlineExceeded);
    expect(h.api.callsOf("Exec")).toHaveLength(2);
  });

  test("rethrows the original error without a resend when the sandbox is running", async () => {
    const h = setup();
    rejectedResend(h, () => {});
    const error = await h.clock.run(runExec(h)).catch((e) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect(error.code).toBe(Code.FailedPrecondition);
    expect(h.api.callsOf("Exec")).toHaveLength(2);
  });

  test("rethrows the original error without a resend when the state lookup fails after the rejection", async () => {
    const h = setup();
    rejectedResend(h, () => {
      h.api.unary(SandboxService, "GetSandbox", () => {
        throw new ConnectError("lookup failed", Code.Unavailable);
      });
    });
    const error = await h.clock.run(runExec(h)).catch((e) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect(error.code).toBe(Code.FailedPrecondition);
    expect(h.api.callsOf("Exec")).toHaveLength(2);
  });

  test("a failed_precondition from the first send is not a recovery resend and reads no state", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      throw new ConnectError("rejected", Code.FailedPrecondition);
    });
    h.state.value = SandboxState.PAUSED;
    const error = await h.clock.run(runExec(h)).catch((e) => e);
    expect(error.code).toBe(Code.FailedPrecondition);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(0);
  });

  test("an attach-only exec keeps its failed_precondition", async () => {
    const h = setup();
    h.api.stream(RelayService, "AttachExec", async function* () {
      throw new ConnectError("rejected", Code.FailedPrecondition);
    });
    h.state.value = SandboxState.PAUSED;
    const error = await h.clock
      .run(
        h.client
          .sandbox(SANDBOX)
          .attachExec("0192f4b6-7c3a-7def-8abc-0123456789cd")
          .wait(),
      )
      .catch((e) => e);
    expect(error.code).toBe(Code.FailedPrecondition);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(0);
  });
});
