// SPDX-License-Identifier: Apache-2.0
import { getEventListeners } from "node:events";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { ACTIVITY_HEADER, ActivityRegistry } from "../connection.ts";
import { RelayStreamCompletedError } from "../errors.ts";
import { VirtualClock } from "../testing/virtual-clock.ts";
import { type OperationContext, Timing } from "./context.ts";
import { RecoveryWindow } from "./recovery.ts";
import {
  AcceptanceDeadlineError,
  AttemptDeadlineError,
  type CallOptions,
  ConsumerHold,
  relayCallWithDeadline,
  StreamIdleError,
  watchedRelayStream,
} from "./stream.ts";

function setup() {
  const clock = new VirtualClock();
  const ctx = {
    clock,
    activity: new ActivityRegistry(),
  } as unknown as OperationContext;
  return { clock, ctx };
}

const count = (signal: AbortSignal) =>
  getEventListeners(signal, "abort").length;

// Documented SDK-side write attempt deadline (5 minutes 30 seconds). Kept as a
// literal so the expectations do not follow Timing.writeAttemptDeadlineMs.
const DOCUMENTED_WRITE_ATTEMPT_DEADLINE_MS = 330_000;

describe("relayCallWithDeadline caller signal listeners", () => {
  test("uses the documented write attempt deadline", () => {
    expect(Timing.writeAttemptDeadlineMs).toBe(
      DOCUMENTED_WRITE_ATTEMPT_DEADLINE_MS,
    );
  });

  test.each([
    { elapsed: 329_999, canceled: false },
    { elapsed: 330_000, canceled: false },
    { elapsed: 330_001, canceled: false },
    { elapsed: 330_000, canceled: true },
  ])(
    "handles a fulfilled call at $elapsed ms (canceled: $canceled)",
    async ({ elapsed, canceled }) => {
      const { clock, ctx: baseContext } = setup();
      const caller = new AbortController();
      const reason = new Error("caller stop");
      const reply = Promise.withResolvers<string>();
      let now = 0;
      // Move the monotonic clock independently of the pending timer.
      let timerSignal: AbortSignal | undefined;
      const ctx: OperationContext = {
        ...baseContext,
        clock: {
          now: () => now,
          wallNow: () => clock.wallNow(),
          sleep(ms, signal) {
            timerSignal = signal;
            return clock.sleep(ms, signal);
          },
        },
      };
      let attemptSignal: AbortSignal | undefined;
      const result = relayCallWithDeadline(
        ctx,
        "g",
        caller.signal,
        Timing.writeAttemptDeadlineMs,
        ({ signal }) => {
          attemptSignal = signal;
          return reply.promise;
        },
      );
      now = elapsed;
      if (canceled) caller.abort(reason);
      expect(timerSignal?.aborted).toBe(false);
      reply.resolve("acknowledged");

      if (canceled) {
        await expect(result).rejects.toBe(reason);
        expect(attemptSignal?.reason).toBe(reason);
      } else if (elapsed >= DOCUMENTED_WRITE_ATTEMPT_DEADLINE_MS) {
        await expect(result).rejects.toBeInstanceOf(AttemptDeadlineError);
        expect(attemptSignal?.reason).toBeInstanceOf(AttemptDeadlineError);
      } else {
        await expect(result).resolves.toBe("acknowledged");
        expect(attemptSignal?.aborted).toBe(false);
      }
      expect(timerSignal?.aborted).toBe(true);
      expect(count(timerSignal!)).toBe(0);
      expect(count(caller.signal)).toBe(0);
    },
  );

  test("rejects with the caller reason when the caller aborts as the attempt timer stops", async () => {
    const { clock, ctx: baseContext } = setup();
    const caller = new AbortController();
    const reason = new Error("caller stop");
    // The caller cancels at the moment the attempt timer is stopped, which is
    // after the response arrived and before the call returns it.
    const ctx: OperationContext = {
      ...baseContext,
      clock: {
        now: () => clock.now(),
        wallNow: () => clock.wallNow(),
        sleep(ms, signal) {
          signal?.addEventListener("abort", () => caller.abort(reason), {
            once: true,
          });
          return clock.sleep(ms, signal);
        },
      },
    };
    await expect(
      relayCallWithDeadline(
        ctx,
        "g",
        caller.signal,
        Timing.writeAttemptDeadlineMs,
        async () => "acknowledged",
      ),
    ).rejects.toBe(reason);
    expect(count(caller.signal)).toBe(0);
  });

  test("leaves no listener after 12 sequential calls", async () => {
    const { ctx } = setup();
    const caller = new AbortController();
    for (let i = 0; i < 12; i++) {
      await relayCallWithDeadline(ctx, "g", caller.signal, 1000, async () => i);
      expect(count(caller.signal)).toBe(0);
    }
  });

  test("leaves no listener after a rejected call", async () => {
    const { ctx } = setup();
    const caller = new AbortController();
    await expect(
      relayCallWithDeadline(ctx, "g", caller.signal, 1000, async () => {
        throw new Error("boom");
      }),
    ).rejects.toThrow("boom");
    expect(count(caller.signal)).toBe(0);
  });

  test("leaves no listener after the deadline", async () => {
    const { ctx, clock } = setup();
    const caller = new AbortController();
    const result = relayCallWithDeadline(
      ctx,
      "g",
      caller.signal,
      1000,
      (options) =>
        new Promise((_, reject) => {
          options.signal.addEventListener("abort", () =>
            reject(options.signal.reason),
          );
        }),
    ).catch((error) => error);
    await clock.advance(1000);
    expect(await result).toBeInstanceOf(AttemptDeadlineError);
    expect(count(caller.signal)).toBe(0);
  });

  test("a caller abort during the call aborts it with the caller reason", async () => {
    const { ctx } = setup();
    const caller = new AbortController();
    const reason = new Error("caller stop");
    const result = relayCallWithDeadline(
      ctx,
      "g",
      caller.signal,
      1000,
      (options) =>
        new Promise((_, reject) => {
          options.signal.addEventListener("abort", () =>
            reject(options.signal.reason),
          );
        }),
    ).catch((error) => error);
    caller.abort(reason);
    expect(await result).toBe(reason);
    expect(count(caller.signal)).toBe(0);
  });

  test("an already aborted signal aborts the call at once", async () => {
    const { ctx } = setup();
    const caller = new AbortController();
    const reason = new Error("early");
    caller.abort(reason);
    await expect(
      relayCallWithDeadline(ctx, "g", caller.signal, 1000, async (options) => {
        throw options.signal.reason;
      }),
    ).rejects.toBe(reason);
    expect(count(caller.signal)).toBe(0);
  });

  test("a later caller abort after the call ended does not throw", async () => {
    const { ctx } = setup();
    const caller = new AbortController();
    await relayCallWithDeadline(ctx, "g", caller.signal, 1000, async () => 1);
    expect(() => caller.abort(new Error("late"))).not.toThrow();
  });
});

describe("watchedRelayStream acceptance deadline", () => {
  const frames = ["accepted", "keepalive", "data", "terminal"];
  test.each([
    { frame: "accepted", elapsed: 59_999, canceled: false },
    { frame: "terminal", elapsed: 59_999, canceled: false },
    ...frames.flatMap((frame) => [
      { frame, elapsed: 60_000, canceled: false },
      { frame, elapsed: 60_001, canceled: false },
      { frame, elapsed: 60_000, canceled: true },
    ]),
  ])(
    "handles $frame at $elapsed ms before timer dispatch (canceled: $canceled)",
    async ({ frame, elapsed, canceled }) => {
      const { clock, ctx } = setup();
      let now = 0;
      const clockWithoutTimerDispatch = {
        now: () => now,
        wallNow: () => clock.wallNow(),
        sleep: (ms: number, signal?: AbortSignal) => clock.sleep(ms, signal),
      };
      const window = new RecoveryWindow(clockWithoutTimerDispatch);
      window.fail();
      const caller = new AbortController();
      const reason = new Error("caller stop");
      const reply = Promise.withResolvers<string>();
      let callSignal: AbortSignal | undefined;
      const stream = watchedRelayStream(
        { ...ctx, clock: clockWithoutTimerDispatch },
        "g",
        caller.signal,
        async function* ({ signal }) {
          callSignal = signal;
          yield await reply.promise;
          yield "data";
        },
        {
          window,
          isAccepted: (value) => value === "accepted",
        },
        undefined,
        (value) => value === "terminal",
      );
      const first = stream.next();
      now = elapsed;
      if (canceled) caller.abort(reason);
      expect(clock.now()).toBe(0);
      reply.resolve(frame);

      if (canceled) {
        await expect(first).rejects.toBe(reason);
        expect(callSignal?.reason).toBe(reason);
      } else if (elapsed >= Timing.recoveryWindowMs) {
        const error = await first.catch((error: unknown) => error);
        expect(error).toBeInstanceOf(AcceptanceDeadlineError);
        expect(error).toMatchObject({ code: Code.Unavailable });
        expect(callSignal?.reason).toBe(error);
      } else if (frame === "terminal") {
        // A terminal frame inside the deadline reaches the consumer. Returning
        // right after it completes the stream instead of abandoning it.
        await expect(first).resolves.toMatchObject({ value: "terminal" });
        await expect(stream.return(undefined)).resolves.toMatchObject({
          done: true,
        });
        expect(callSignal?.reason).toBeInstanceOf(RelayStreamCompletedError);
      } else {
        await expect(first).resolves.toMatchObject({ value: "accepted" });
        now = Timing.recoveryWindowMs + 1;
        await expect(stream.next()).resolves.toMatchObject({ value: "data" });
        expect(callSignal?.aborted).toBe(false);
      }
      await expect(stream.next()).resolves.toMatchObject({ done: true });
      expect(count(caller.signal)).toBe(0);
    },
  );
});

describe("watchedRelayStream caller signal listeners", () => {
  async function* items(n: number) {
    for (let i = 0; i < n; i++) yield i;
  }

  test("leaves no listener when the stream completes", async () => {
    const { ctx } = setup();
    const caller = new AbortController();
    const seen: number[] = [];
    for (let i = 0; i < 12; i++) {
      for await (const v of watchedRelayStream(ctx, "g", caller.signal, () =>
        items(2),
      )) {
        seen.push(v);
      }
      expect(count(caller.signal)).toBe(0);
    }
    expect(seen.length).toBe(24);
  });

  test("leaves no listener when the stream throws", async () => {
    const { ctx } = setup();
    const caller = new AbortController();
    async function* failing() {
      yield 1;
      throw new Error("stream boom");
    }
    await expect(
      (async () => {
        for await (const _ of watchedRelayStream(ctx, "g", caller.signal, () =>
          failing(),
        )) {
          // drain
        }
      })(),
    ).rejects.toThrow("stream boom");
    expect(count(caller.signal)).toBe(0);
  });

  test("leaves no listener after an early return", async () => {
    const { ctx } = setup();
    const caller = new AbortController();
    const stream = watchedRelayStream(ctx, "g", caller.signal, () => items(5));
    await stream.next();
    expect(count(caller.signal)).toBe(1);
    await stream.return(undefined);
    expect(count(caller.signal)).toBe(0);
  });
});

describe("watchedRelayStream caller abort while an event is held", () => {
  async function* items(n: number) {
    for (let i = 0; i < n; i++) yield i;
  }

  /** Counts activity registrations that are still registered. */
  function trackRegistrations(ctx: OperationContext) {
    const state = { live: 0, registered: 0 };
    const register = ctx.activity.register.bind(ctx.activity);
    ctx.activity.register = (listener) => {
      const registration = register(listener);
      state.live++;
      state.registered++;
      let disposed = false;
      return {
        id: registration.id,
        dispose: () => {
          if (!disposed) {
            disposed = true;
            state.live--;
          }
          registration.dispose();
        },
      };
    };
    return state;
  }

  test("releases the registration and listener without resuming the generator", async () => {
    const { ctx, clock } = setup();
    const registrations = trackRegistrations(ctx);
    const caller = new AbortController();
    const hold = new ConsumerHold();
    const stream = watchedRelayStream(
      ctx,
      "g",
      caller.signal,
      () => items(5),
      undefined,
      hold,
    );
    // The consumer reads one event and abandons the iteration without
    // resuming the generator, which stays suspended at its `yield`.
    expect((await stream.next()).value).toBe(0);
    hold.release();
    expect(registrations.live).toBe(1);
    expect(count(caller.signal)).toBe(1);
    // Cancel the caller well before the idle deadline.
    await clock.advance(1000);
    caller.abort(new Error("caller stop"));
    await clock.advance(0);
    expect(registrations.live).toBe(0);
    expect(count(caller.signal)).toBe(0);
    // Resuming later still finishes cleanly and repeats the release.
    await stream.return(undefined);
    expect(registrations.live).toBe(0);
    expect(count(caller.signal)).toBe(0);
  });

  test("releases the registration and listener while the hold is still active", async () => {
    const { ctx, clock } = setup();
    const registrations = trackRegistrations(ctx);
    const caller = new AbortController();
    const hold = new ConsumerHold();
    const stream = watchedRelayStream(
      ctx,
      "g",
      caller.signal,
      () => items(5),
      undefined,
      hold,
    );
    // The consumer reads one event and keeps holding it: the hold is never
    // released before the caller aborts.
    expect((await stream.next()).value).toBe(0);
    expect(hold.active).toBe(true);
    expect(registrations.live).toBe(1);
    expect(count(caller.signal)).toBe(1);
    caller.abort(new Error("caller stop"));
    await clock.advance(0);
    expect(registrations.live).toBe(0);
    expect(count(caller.signal)).toBe(0);
    // Closing the stream later repeats the release harmlessly.
    await stream.return(undefined);
    expect(registrations.live).toBe(0);
    expect(count(caller.signal)).toBe(0);
  });

  test("a normal completion still releases the registration", async () => {
    const { ctx } = setup();
    const registrations = trackRegistrations(ctx);
    const caller = new AbortController();
    for await (const _ of watchedRelayStream(ctx, "g", caller.signal, () =>
      items(2),
    )) {
      // drain
    }
    expect(registrations.registered).toBe(1);
    expect(registrations.live).toBe(0);
    expect(count(caller.signal)).toBe(0);
  });
});

describe("watchedRelayStream pause point of timely acceptance", () => {
  test("a delay before the consumer processes accepted does not consume budget", async () => {
    const { clock, ctx } = setup();
    const window = new RecoveryWindow(clock);
    window.fail();
    // Leave 1,500 ms of the 60,000 ms window before the agent accepts.
    await clock.advance(Timing.recoveryWindowMs - 1_500);
    const interrupt = Promise.withResolvers<void>();
    const stream = watchedRelayStream(
      ctx,
      "g",
      undefined,
      async function* () {
        yield "accepted";
        await interrupt.promise;
        throw new Error("connection lost");
      },
      { window, isAccepted: (v) => v === "accepted" },
    );
    await expect(stream.next()).resolves.toMatchObject({ value: "accepted" });
    // Scheduling delay between the reader's check and the consumer's handler.
    await clock.advance(600);
    window.pause();
    expect(window.remainingMs()).toBe(1_500);
    // The interrupted continuation resumes the same window: the 1,000 ms
    // back-off fits the saved budget.
    interrupt.resolve();
    await expect(stream.next()).rejects.toThrow("connection lost");
    window.fail();
    expect(window.remainingMs()).toBe(1_500);
    expect(window.remainingMs()).toBeGreaterThanOrEqual(1_000);
  });

  test("acceptance at the cutoff still ends with AcceptanceDeadlineError", async () => {
    const { clock, ctx } = setup();
    const window = new RecoveryWindow(clock);
    window.fail();
    await clock.advance(Timing.recoveryWindowMs);
    const stream = watchedRelayStream(
      ctx,
      "g",
      undefined,
      async function* () {
        yield "accepted";
      },
      { window, isAccepted: (v) => v === "accepted" },
    );
    await expect(stream.next()).rejects.toBeInstanceOf(AcceptanceDeadlineError);
  });
});

describe("watchedRelayStream caller cancellation before a delivered frame", () => {
  test.each([
    { name: "a normal relay stream", bound: false },
    { name: "a stream awaiting acceptance", bound: true },
    { name: "an accepted continuation", bound: true, accepted: true },
  ])("discards a late frame on $name", async ({ bound, accepted }) => {
    const { clock, ctx } = setup();
    const window = new RecoveryWindow(clock);
    if (bound) window.fail();
    const caller = new AbortController();
    const reason = new Error("caller stop");
    const gate = Promise.withResolvers<string>();
    let callSignal: AbortSignal | undefined;
    const stream = watchedRelayStream(
      ctx,
      "g",
      caller.signal,
      async function* ({ signal }) {
        callSignal = signal;
        if (accepted) yield "accepted";
        yield await gate.promise;
      },
      bound ? { window, isAccepted: (v) => v === "accepted" } : undefined,
    );
    if (accepted) {
      await expect(stream.next()).resolves.toMatchObject({ value: "accepted" });
    }
    const pending = stream.next();
    await clock.advance(0);
    caller.abort(reason);
    gate.resolve("late");
    await expect(pending).rejects.toBe(reason);
    expect(callSignal?.reason).toBe(reason);
    expect(count(caller.signal)).toBe(0);
    await expect(stream.next()).resolves.toMatchObject({ done: true });
  });

  test("a live caller still receives data and terminal frames", async () => {
    const { ctx } = setup();
    const caller = new AbortController();
    const seen: string[] = [];
    for await (const v of watchedRelayStream(
      ctx,
      "g",
      caller.signal,
      async function* () {
        yield "data";
        yield "terminal";
      },
    )) {
      seen.push(v);
    }
    expect(seen).toEqual(["data", "terminal"]);
  });
});

describe("watchedRelayStream acceptance deadline for a stream that ends", () => {
  // The clock does not dispatch timers, so the deadline timer callback never
  // runs and only the end-of-stream check can enforce the cutoff.
  test.each([
    { end: "error", elapsed: 59_999, expired: false, canceled: false },
    { end: "clean", elapsed: 59_999, expired: false, canceled: false },
    { end: "error", elapsed: 60_000, expired: true, canceled: false },
    { end: "clean", elapsed: 60_000, expired: true, canceled: false },
    { end: "error", elapsed: 60_001, expired: true, canceled: false },
    { end: "clean", elapsed: 60_001, expired: true, canceled: false },
    { end: "error", elapsed: 60_000, expired: false, canceled: true },
    { end: "clean", elapsed: 60_000, expired: false, canceled: true },
  ])(
    "handles a $end end at $elapsed ms before timer dispatch (canceled: $canceled)",
    async ({ end, elapsed, expired, canceled }) => {
      const { clock, ctx } = setup();
      let now = 0;
      const clockWithoutTimerDispatch = {
        now: () => now,
        wallNow: () => clock.wallNow(),
        sleep: (ms: number, signal?: AbortSignal) => clock.sleep(ms, signal),
      };
      const window = new RecoveryWindow(clockWithoutTimerDispatch);
      window.fail();
      const caller = new AbortController();
      const reason = new Error("caller stop");
      const wire = new ConnectError("not found", Code.NotFound);
      const settle = Promise.withResolvers<void>();
      let callSignal: AbortSignal | undefined;
      const stream = watchedRelayStream(
        { ...ctx, clock: clockWithoutTimerDispatch },
        "g",
        caller.signal,
        async function* ({ signal }) {
          callSignal = signal;
          await settle.promise;
          if (end === "error") throw wire;
        },
        { window, isAccepted: (value) => value === "accepted" },
      );
      const first = stream.next();
      now = elapsed;
      if (canceled) caller.abort(reason);
      expect(clock.now()).toBe(0);
      settle.resolve();

      if (canceled) {
        // Caller cancellation keeps precedence over the acceptance deadline.
        const error = await first.then(
          () => undefined,
          (e: unknown) => e,
        );
        if (end === "error") {
          expect(error).not.toBeInstanceOf(AcceptanceDeadlineError);
        }
        expect(callSignal?.reason).toBe(reason);
      } else if (expired) {
        const error = await first.catch((e: unknown) => e);
        expect(error).toBeInstanceOf(AcceptanceDeadlineError);
        expect(error).toMatchObject({ code: Code.Unavailable });
        if (end === "error") {
          expect((error as AcceptanceDeadlineError).cause).toBe(wire);
        }
        expect(callSignal?.reason).toBe(error);
      } else if (end === "error") {
        // A valid Connect error just before the cutoff keeps its classification.
        await expect(first).rejects.toBe(wire);
        expect(callSignal?.reason).not.toBeInstanceOf(AcceptanceDeadlineError);
      } else {
        await expect(first).resolves.toMatchObject({ done: true });
      }
      expect(count(caller.signal)).toBe(0);
    },
  );

  test("an accepted stream that ends after the cutoff is not an expired continuation", async () => {
    const { ctx } = setup();
    let now = 0;
    const clockWithoutTimerDispatch = {
      now: () => now,
      wallNow: () => ctx.clock.wallNow(),
      sleep: (ms: number, signal?: AbortSignal) => ctx.clock.sleep(ms, signal),
    };
    const window = new RecoveryWindow(clockWithoutTimerDispatch);
    window.fail();
    const stream = watchedRelayStream(
      { ...ctx, clock: clockWithoutTimerDispatch },
      "g",
      undefined,
      async function* () {
        yield "accepted";
      },
      { window, isAccepted: (value) => value === "accepted" },
    );
    await expect(stream.next()).resolves.toMatchObject({ value: "accepted" });
    now = Timing.recoveryWindowMs + 1;
    await expect(stream.next()).resolves.toMatchObject({ done: true });
  });
});

describe("watchedRelayStream idle cutoff after the hold is released", () => {
  /** Yields one item, then waits for the call to abort, like a silent agent. */
  function silentAfterFirst() {
    const seen: { signal?: AbortSignal; activityId?: string } = {};
    const open = (options: CallOptions) => {
      seen.signal = options.signal;
      seen.activityId = new Headers(options.headers).get(ACTIVITY_HEADER) ?? "";
      return (async function* () {
        yield 0;
        await new Promise<never>((_, reject) => {
          options.signal?.addEventListener("abort", () =>
            reject(options.signal?.reason),
          );
        });
      })();
    };
    return { seen, open };
  }

  test("resuming after the release does not move the cutoff past the idle limit", async () => {
    const { ctx, clock } = setup();
    const { seen, open } = silentAfterFirst();
    const hold = new ConsumerHold();
    const stream = watchedRelayStream(
      ctx,
      "g",
      undefined,
      open,
      undefined,
      hold,
    );
    expect((await stream.next()).value).toBe(0);
    hold.release();
    await clock.advance(Timing.streamIdleMs - 1_000);
    expect(seen.signal?.aborted).toBe(false);
    // The caller resumes the generator one second before the cutoff.
    const resumed = stream.next().catch((error) => error);
    await clock.advance(999);
    expect(seen.signal?.aborted).toBe(false);
    await clock.advance(1);
    expect(seen.signal?.aborted).toBe(true);
    expect(await resumed).toBeInstanceOf(StreamIdleError);
  });

  test("a byte after the release extends the cutoff", async () => {
    const { ctx, clock } = setup();
    const { seen, open } = silentAfterFirst();
    const hold = new ConsumerHold();
    const stream = watchedRelayStream(
      ctx,
      "g",
      undefined,
      open,
      undefined,
      hold,
    );
    expect((await stream.next()).value).toBe(0);
    hold.release();
    await clock.advance(60_000);
    ctx.activity.notify(seen.activityId!);
    const resumed = stream.next().catch((error) => error);
    await clock.advance(Timing.streamIdleMs - 1);
    expect(seen.signal?.aborted).toBe(false);
    await clock.advance(1);
    expect(seen.signal?.aborted).toBe(true);
    expect(await resumed).toBeInstanceOf(StreamIdleError);
  });

  test("a still-held event never times out and resuming restarts the clock", async () => {
    const { ctx, clock } = setup();
    const { seen, open } = silentAfterFirst();
    const hold = new ConsumerHold();
    const stream = watchedRelayStream(
      ctx,
      "g",
      undefined,
      open,
      undefined,
      hold,
    );
    expect((await stream.next()).value).toBe(0);
    await clock.advance(10 * Timing.streamIdleMs);
    expect(seen.signal?.aborted).toBe(false);
    const resumed = stream.next().catch((error) => error);
    await clock.advance(Timing.streamIdleMs - 1);
    expect(seen.signal?.aborted).toBe(false);
    await clock.advance(1);
    expect(seen.signal?.aborted).toBe(true);
    expect(await resumed).toBeInstanceOf(StreamIdleError);
  });

  test("a stream without a hold restarts the clock when resumed", async () => {
    const { ctx, clock } = setup();
    const { seen, open } = silentAfterFirst();
    const stream = watchedRelayStream(ctx, "g", undefined, open);
    expect((await stream.next()).value).toBe(0);
    await clock.advance(Timing.streamIdleMs - 1_000);
    const resumed = stream.next().catch((error) => error);
    await clock.advance(Timing.streamIdleMs - 1);
    expect(seen.signal?.aborted).toBe(false);
    await clock.advance(1);
    expect(seen.signal?.aborted).toBe(true);
    expect(await resumed).toBeInstanceOf(StreamIdleError);
  });
});

describe("watchedRelayStream activity at the idle cutoff", () => {
  /**
   * A context whose monotonic time runs ahead of the virtual timers by
   * `skew.ms`. Timers fire only when the virtual clock advances, so a skewed
   * moment models bytes that arrive after the cutoff but before the overdue
   * watcher callback runs.
   */
  function skewed() {
    const { clock, ctx } = setup();
    const skew = { ms: 0 };
    const skewedCtx: OperationContext = {
      ...ctx,
      clock: {
        now: () => clock.now() + skew.ms,
        wallNow: () => clock.wallNow() + skew.ms,
        sleep: (ms, signal) => clock.sleep(ms, signal),
      },
    };
    return { clock, ctx: skewedCtx, skew };
  }

  /** Yields one item, then stays silent until the call aborts. */
  function silentAfterFirst() {
    const seen: { signal?: AbortSignal; activityId?: string } = {};
    const open = (options: CallOptions) => {
      seen.signal = options.signal;
      seen.activityId = new Headers(options.headers).get(ACTIVITY_HEADER) ?? "";
      return (async function* () {
        yield 0;
        await new Promise<never>((_, reject) => {
          // The call can already be aborted when the consumer resumes.
          if (options.signal?.aborted) {
            reject(options.signal.reason);
            return;
          }
          options.signal?.addEventListener("abort", () =>
            reject(options.signal?.reason),
          );
        });
      })();
    };
    return { seen, open };
  }

  /** Starts the stream waiting for the next frame after the first item. */
  async function waiting(
    ctx: OperationContext,
    clock: VirtualClock,
    hold?: ConsumerHold,
  ) {
    const { seen, open } = silentAfterFirst();
    const stream = watchedRelayStream(
      ctx,
      "g",
      undefined,
      open,
      undefined,
      hold,
    );
    expect((await stream.next()).value).toBe(0);
    const resumed = stream.next().catch((error) => error);
    await clock.settle();
    return { seen, stream, resumed };
  }

  test.each([{ late: 0 }, { late: 1 }, { late: 5_000 }])(
    "bytes $late ms past the cutoff end the attempt instead of extending it",
    async ({ late }) => {
      const { clock, ctx, skew } = skewed();
      const { seen, resumed } = await waiting(ctx, clock);
      skew.ms = Timing.streamIdleMs + late;
      ctx.activity.notify(seen.activityId!);
      // The attempt ends at the notification, before any timer callback runs.
      expect(seen.signal?.aborted).toBe(true);
      expect(seen.signal?.reason).toBeInstanceOf(StreamIdleError);
      expect(await resumed).toBeInstanceOf(StreamIdleError);
    },
  );

  test("bytes one millisecond before the cutoff still extend the stream", async () => {
    const { clock, ctx, skew } = skewed();
    const { seen, resumed } = await waiting(ctx, clock);
    skew.ms = Timing.streamIdleMs - 1;
    ctx.activity.notify(seen.activityId!);
    expect(seen.signal?.aborted).toBe(false);
    // The new cutoff is one idle period after the extending byte.
    skew.ms += Timing.streamIdleMs - 1;
    ctx.activity.notify(seen.activityId!);
    expect(seen.signal?.aborted).toBe(false);
    skew.ms += Timing.streamIdleMs;
    ctx.activity.notify(seen.activityId!);
    expect(seen.signal?.aborted).toBe(true);
    expect(await resumed).toBeInstanceOf(StreamIdleError);
  });

  test("bytes while the consumer holds an event never end the attempt", async () => {
    const { clock, ctx, skew } = skewed();
    const { seen, open } = silentAfterFirst();
    const stream = watchedRelayStream(ctx, "g", undefined, open);
    expect((await stream.next()).value).toBe(0);
    skew.ms = 10 * Timing.streamIdleMs;
    ctx.activity.notify(seen.activityId!);
    expect(seen.signal?.aborted).toBe(false);
    // Resuming restarts the idle clock; the late bytes did not end the call.
    const resumed = stream.next().catch((error) => error);
    await clock.settle();
    skew.ms += Timing.streamIdleMs - 1;
    ctx.activity.notify(seen.activityId!);
    expect(seen.signal?.aborted).toBe(false);
    skew.ms += Timing.streamIdleMs;
    ctx.activity.notify(seen.activityId!);
    expect(seen.signal?.aborted).toBe(true);
    expect(await resumed).toBeInstanceOf(StreamIdleError);
  });

  test("bytes past the cutoff after the hold is released end the attempt", async () => {
    const { clock, ctx, skew } = skewed();
    const { seen, open } = silentAfterFirst();
    const hold = new ConsumerHold();
    const stream = watchedRelayStream(
      ctx,
      "g",
      undefined,
      open,
      undefined,
      hold,
    );
    expect((await stream.next()).value).toBe(0);
    hold.release();
    skew.ms = Timing.streamIdleMs;
    ctx.activity.notify(seen.activityId!);
    expect(seen.signal?.aborted).toBe(true);
    expect(seen.signal?.reason).toBeInstanceOf(StreamIdleError);
    // The consumer left the iteration, so resuming reports the idle end.
    expect(await stream.next().catch((error) => error)).toBeInstanceOf(
      StreamIdleError,
    );
    await clock.settle();
  });
  /**
   * A receive that does not observe the call signal, like a response body read
   * that was already in progress when the SDK cancelled the call: it yields
   * what `rest` yields after `gate` settles.
   */
  async function deaf(
    ctx: OperationContext,
    rest: string[],
    options: { caller?: AbortSignal; terminal?: string } = {},
  ) {
    const seen: { signal?: AbortSignal; activityId?: string } = {};
    const gate = Promise.withResolvers<void>();
    const stream = watchedRelayStream(
      ctx,
      "g",
      options.caller,
      (call) => {
        seen.signal = call.signal;
        seen.activityId = new Headers(call.headers).get(ACTIVITY_HEADER) ?? "";
        return (async function* () {
          yield "first";
          await gate.promise;
          yield* rest;
        })();
      },
      undefined,
      undefined,
      (value) => value === options.terminal,
    );
    expect((await stream.next()).value).toBe("first");
    return { seen, gate, stream };
  }

  test.each([{ late: 0 }, { late: 1 }, { late: 5_000 }])(
    "a frame whose bytes arrive $late ms past the cutoff is discarded",
    async ({ late }) => {
      const { ctx, skew } = skewed();
      const { seen, gate, stream } = await deaf(ctx, ["late"]);
      const next = stream.next().catch((error) => error);
      skew.ms = Timing.streamIdleMs + late;
      ctx.activity.notify(seen.activityId!);
      gate.resolve();
      expect(await next).toBeInstanceOf(StreamIdleError);
    },
  );

  test("a frame whose bytes arrive one millisecond before the cutoff is delivered", async () => {
    const { ctx, skew } = skewed();
    const { seen, gate, stream } = await deaf(ctx, ["timely"]);
    const next = stream.next();
    skew.ms = Timing.streamIdleMs - 1;
    ctx.activity.notify(seen.activityId!);
    gate.resolve();
    expect(await next).toEqual({ done: false, value: "timely" });
    expect(seen.signal?.aborted).toBe(false);
    await stream.return(undefined);
  });

  test.each([{ trigger: "bytes" }, { trigger: "timer" }])(
    "a clean end after the idle limit cancelled the call ($trigger) is an idle error",
    async ({ trigger }) => {
      const { clock, ctx, skew } = skewed();
      const { seen, gate, stream } = await deaf(ctx, []);
      const next = stream.next().catch((error) => error);
      if (trigger === "bytes") {
        skew.ms = Timing.streamIdleMs;
        ctx.activity.notify(seen.activityId!);
      } else {
        await clock.advance(Timing.streamIdleMs);
      }
      expect(seen.signal?.reason).toBeInstanceOf(StreamIdleError);
      gate.resolve();
      expect(await next).toBeInstanceOf(StreamIdleError);
    },
  );

  test("a clean end after a delivered terminal event stays a normal end", async () => {
    const { clock, ctx } = skewed();
    const seen: { signal?: AbortSignal } = {};
    const hold = new ConsumerHold();
    const stream = watchedRelayStream(
      ctx,
      "g",
      undefined,
      (call) => {
        seen.signal = call.signal;
        return (async function* () {
          yield "terminal";
        })();
      },
      undefined,
      hold,
      () => true,
    );
    expect((await stream.next()).value).toBe("terminal");
    hold.release();
    await clock.advance(Timing.streamIdleMs);
    expect(seen.signal?.reason).toBeInstanceOf(StreamIdleError);
    expect(await stream.next()).toEqual({ done: true, value: undefined });
  });

  test.each([{ rest: ["late"] }, { rest: [] }])(
    "caller cancellation keeps precedence over the idle limit for $rest",
    async ({ rest }) => {
      const { ctx, skew } = skewed();
      const caller = new AbortController();
      const reason = new Error("caller stop");
      const { seen, gate, stream } = await deaf(ctx, rest, {
        caller: caller.signal,
      });
      const next = stream.next().catch((error) => error);
      caller.abort(reason);
      skew.ms = Timing.streamIdleMs;
      ctx.activity.notify(seen.activityId!);
      gate.resolve();
      const outcome = await next;
      // A clean end stays a clean end; the operation checks its own signal.
      if (rest.length === 0) {
        expect(outcome).toEqual({ done: true, value: undefined });
      } else {
        expect(outcome).toBe(reason);
      }
      expect(seen.signal?.reason).toBe(reason);
    },
  );

  describe("the first claim of an unclaimed hold", () => {
    /** A stream that yielded its first item ahead of any reader. */
    async function unread() {
      const harness = skewed();
      const { seen, open } = silentAfterFirst();
      const hold = new ConsumerHold({ claimed: false });
      const stream = watchedRelayStream(
        harness.ctx,
        "g",
        undefined,
        open,
        undefined,
        hold,
      );
      expect((await stream.next()).value).toBe(0);
      return { ...harness, seen, hold, stream };
    }

    test.each([{ late: 0 }, { late: 1 }, { late: 5_000 }])(
      "a claim $late ms past the cutoff ends the attempt before the timer callback runs",
      async ({ late }) => {
        const { clock, seen, hold, stream, skew } = await unread();
        skew.ms = Timing.streamIdleMs + late;
        hold.claim();
        expect(seen.signal?.aborted).toBe(true);
        expect(seen.signal?.reason).toBeInstanceOf(StreamIdleError);
        // The watcher must not sleep another idle period for the claimed event.
        // Resuming does not restart the idle clock, so the read reports the
        // idle end at once.
        expect(await stream.next().catch((error) => error)).toBeInstanceOf(
          StreamIdleError,
        );
        await clock.settle();
      },
    );

    test("a claim one millisecond before the cutoff pauses the idle clock", async () => {
      const { clock, ctx, seen, hold, stream, skew } = await unread();
      skew.ms = Timing.streamIdleMs - 1;
      hold.claim();
      expect(seen.signal?.aborted).toBe(false);
      await clock.advance(10 * Timing.streamIdleMs);
      expect(seen.signal?.aborted).toBe(false);
      // Resuming restarts the idle clock from the resume.
      const resumed = stream.next().catch((error) => error);
      await clock.settle();
      skew.ms += Timing.streamIdleMs - 1;
      ctx.activity.notify(seen.activityId!);
      expect(seen.signal?.aborted).toBe(false);
      skew.ms += Timing.streamIdleMs;
      ctx.activity.notify(seen.activityId!);
      expect(seen.signal?.aborted).toBe(true);
      expect(await resumed).toBeInstanceOf(StreamIdleError);
    });

    test("a claim after the watcher ended the attempt keeps the idle error", async () => {
      const { clock, seen, hold, stream } = await unread();
      await clock.advance(Timing.streamIdleMs + 1);
      expect(seen.signal?.aborted).toBe(true);
      expect(seen.signal?.reason).toBeInstanceOf(StreamIdleError);
      hold.claim();
      expect(await stream.next().catch((error) => error)).toBeInstanceOf(
        StreamIdleError,
      );
    });

    test("a claim of a hold that was claimed at creation changes nothing", async () => {
      const { clock, ctx, skew } = skewed();
      const { seen, open } = silentAfterFirst();
      const hold = new ConsumerHold();
      const stream = watchedRelayStream(
        ctx,
        "g",
        undefined,
        open,
        undefined,
        hold,
      );
      expect((await stream.next()).value).toBe(0);
      skew.ms = 10 * Timing.streamIdleMs;
      hold.claim();
      expect(seen.signal?.aborted).toBe(false);
      await clock.advance(10 * Timing.streamIdleMs);
      expect(seen.signal?.aborted).toBe(false);
      await stream.return(undefined);
    });
  });
});
