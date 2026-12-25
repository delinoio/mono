// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  SandboxState,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  BillingControlStatus,
  CLEANUP_STEP_TIMEOUT_MS,
  type CleanupStep,
  createSandboxWithinBudget,
  runCleanup,
  type SnapshotStatus,
  transitionBilling,
  waitForSandboxStartup,
  waitForSnapshotReady,
  withBillingCleanup,
  withCleanup,
} from "./e2e-support.ts";
import { VirtualClock } from "./virtual-clock.ts";

const snap = (state: SnapshotState): SnapshotStatus => ({ state });

describe("waitForSandboxStartup", () => {
  test("returns when the sandbox reaches RUNNING before the deadline", async () => {
    const clock = new VirtualClock();
    const get = rs.fn(async () => ({ state: SandboxState.RUNNING }));
    get.mockResolvedValueOnce({ state: SandboxState.CREATING });

    await clock.run(waitForSandboxStartup({ get }, { clock }));

    expect(get).toHaveBeenCalledTimes(2);
    expect(clock.now()).toBe(200);
  });

  test("aborts a stalled first read and reaches lifecycle cleanup", async () => {
    const clock = new VirtualClock();
    const reply = Promise.withResolvers<{ state: SandboxState }>();
    const get = rs.fn((_signal: AbortSignal) => reply.promise);
    const steps: string[] = [];
    const reported: unknown[] = [];
    const deleteError = new Error("sandbox delete failed");
    const wait = withCleanup(
      () => waitForSandboxStartup({ get }, { clock }),
      [
        () => {
          steps.push("delete");
          throw deleteError;
        },
        () => void steps.push("close"),
      ],
      {
        clock,
        stepTimeoutMs: CLEANUP_STEP_TIMEOUT_MS,
        onCleanupError: (error) => reported.push(error),
      },
    );

    await expect(clock.run(wait)).rejects.toThrow(
      "sandbox startup did not reach RUNNING within 60000 ms: last state unknown",
    );
    expect(clock.now()).toBe(60_000);
    expect(get.mock.calls[0]?.[0].aborted).toBe(true);
    expect(steps).toEqual(["delete", "close"]);
    expect(reported).toEqual([deleteError]);

    reply.resolve({ state: SandboxState.RUNNING });
    await clock.advance(200);
    expect(get).toHaveBeenCalledOnce();
  });

  test.each([60_000, 500])(
    "stops polling at %s ms and reports the last state",
    async (timeoutMs) => {
      const clock = new VirtualClock();
      const get = rs.fn(async () => ({ state: SandboxState.CREATING }));
      const wait = waitForSandboxStartup(
        { get },
        {
          clock,
          timeoutMs,
        },
      );

      await expect(clock.run(wait)).rejects.toThrow(
        `sandbox startup did not reach RUNNING within ${timeoutMs} ms: last state CREATING`,
      );
      expect(clock.now()).toBe(timeoutMs);
      const expectedReads = Math.ceil(timeoutMs / 200);
      expect(get).toHaveBeenCalledTimes(expectedReads);
      await clock.advance(200);
      expect(get).toHaveBeenCalledTimes(expectedReads);
    },
  );

  test.each(["success", "error"])(
    "rejects an RPC %s at the deadline before the timer callback runs",
    async (outcome) => {
      const clock = new VirtualClock();
      const sleep = clock.sleep.bind(clock);
      rs.spyOn(clock, "sleep").mockImplementation((ms, signal) =>
        sleep(ms + 1, signal),
      );
      const get = rs.fn(async (signal: AbortSignal) => {
        await sleep(60_000, signal);
        if (outcome === "error") throw new Error("late RPC error");
        return { state: SandboxState.RUNNING };
      });

      await expect(
        clock.run(waitForSandboxStartup({ get }, { clock })),
      ).rejects.toThrow(
        "sandbox startup did not reach RUNNING within 60000 ms: last state unknown",
      );
      expect(clock.now()).toBe(60_000);
      expect(get.mock.calls[0]?.[0].aborted).toBe(true);
    },
  );

  test.each([SandboxState.PAUSED, SandboxState.DELETED, SandboxState.FAILED])(
    "fails promptly on unexpected stable state %s",
    async (state) => {
      const clock = new VirtualClock();
      const get = rs.fn(async () => ({ state }));

      await expect(
        clock.run(waitForSandboxStartup({ get }, { clock })),
      ).rejects.toThrow(
        `sandbox startup reached ${SandboxState[state]} while waiting for RUNNING`,
      );
      expect(get).toHaveBeenCalledOnce();
      expect(clock.now()).toBe(0);
    },
  );

  test("preserves an RPC error that arrives before the deadline", async () => {
    const clock = new VirtualClock();
    const failure = new Error("GetSandbox failed");
    const get = rs.fn(async () => {
      throw failure;
    });

    await expect(
      clock.run(waitForSandboxStartup({ get }, { clock })),
    ).rejects.toBe(failure);
    expect(get).toHaveBeenCalledOnce();
    expect(clock.now()).toBe(0);
  });
});

describe("waitForSnapshotReady", () => {
  test.each([10, 11])(
    "retains the snapshot ID for cleanup when creation replies at %s ms before the timer callback",
    async (replyAt) => {
      const clock = new VirtualClock();
      const sleep = clock.sleep.bind(clock);
      rs.spyOn(clock, "sleep").mockImplementationOnce((_, signal) =>
        sleep(replyAt + 1, signal),
      );
      const request = rs.fn(async (signal: AbortSignal) => {
        await sleep(replyAt, signal);
        return { snapshotId: "snapshot" };
      });
      const getSnapshot = rs.fn(async () => snap(SnapshotState.READY));
      const ran: string[] = [];
      let snapshotId = "";
      const wait = withCleanup(
        () =>
          waitForSnapshotReady(getSnapshot, {
            timeoutMs: 10,
            pollMs: 200,
            clock,
            creation: {
              request,
              recordId: (id) => {
                snapshotId = id;
              },
            },
          }),
        [
          () => {
            if (snapshotId !== "") ran.push(`deleteSnapshot:${snapshotId}`);
          },
          () => void ran.push("deleteSandbox"),
          () => void ran.push("close"),
        ],
        { stepTimeoutMs: CLEANUP_STEP_TIMEOUT_MS, clock },
      );

      await expect(clock.run(wait)).rejects.toThrow(
        "snapshot creation timed out after 10 ms",
      );
      expect(clock.now()).toBe(replyAt);
      expect(request.mock.calls[0]?.[0].aborted).toBe(true);
      expect(getSnapshot).not.toHaveBeenCalled();
      expect(ran).toEqual([
        "deleteSnapshot:snapshot",
        "deleteSandbox",
        "close",
      ]);
    },
  );

  test("abandons stalled creation and cleans up without a snapshot ID", async () => {
    const clock = new VirtualClock();
    const reply = Promise.withResolvers<{ snapshotId: string }>();
    const request = rs.fn((_signal: AbortSignal) => reply.promise);
    const recordId = rs.fn();
    const getSnapshot = rs.fn(async () => snap(SnapshotState.READY));
    const ran: string[] = [];
    const deletionError = new Error("sandbox deletion failed");
    const onCleanupError = rs.fn();

    const wait = withCleanup(
      () =>
        waitForSnapshotReady(getSnapshot, {
          timeoutMs: 60_000,
          pollMs: 200,
          clock,
          creation: { request, recordId },
        }),
      [
        () => {
          ran.push("deleteSandbox");
          throw deletionError;
        },
        () => {
          ran.push("close");
        },
      ],
      { stepTimeoutMs: CLEANUP_STEP_TIMEOUT_MS, clock, onCleanupError },
    );

    await expect(clock.run(wait)).rejects.toThrow(
      "snapshot creation timed out after 60000 ms",
    );
    expect(clock.now()).toBe(60_000);
    expect(request.mock.calls[0]?.[0].aborted).toBe(true);
    expect(ran).toEqual(["deleteSandbox", "close"]);
    expect(onCleanupError).toHaveBeenCalledWith(deletionError);

    reply.resolve({ snapshotId: "late-snapshot" });
    await clock.settle();
    expect(recordId).not.toHaveBeenCalled();
    expect(getSnapshot).not.toHaveBeenCalled();
    expect(ran).toEqual(["deleteSandbox", "close"]);
  });

  test.each([
    { outcome: "READY", finishedAt: 45_000 },
    { outcome: "stalled", finishedAt: 60_000 },
  ])(
    "uses the creation deadline for a $outcome readiness request",
    async ({ outcome, finishedAt }) => {
      const clock = new VirtualClock();
      const ran: string[] = [];
      let snapshotId = "";
      const getSnapshot = rs.fn(async (signal: AbortSignal) => {
        expect(clock.now()).toBe(40_000);
        expect(snapshotId).toBe("snapshot");
        if (outcome === "stalled") return new Promise<SnapshotStatus>(() => {});
        await clock.sleep(5_000, signal);
        return snap(SnapshotState.READY);
      });
      const wait = withCleanup(
        () =>
          waitForSnapshotReady(getSnapshot, {
            timeoutMs: 60_000,
            pollMs: 200,
            clock,
            creation: {
              async request(signal) {
                await clock.sleep(40_000, signal);
                return { snapshotId: "snapshot" };
              },
              recordId(id) {
                snapshotId = id;
              },
            },
          }),
        [
          (signal) => {
            expect(signal.aborted).toBe(false);
            ran.push(`deleteSnapshot:${snapshotId}`);
          },
          (signal) => {
            expect(signal.aborted).toBe(false);
            ran.push("deleteSandbox");
          },
          () => {
            ran.push("close");
          },
        ],
        { stepTimeoutMs: CLEANUP_STEP_TIMEOUT_MS, clock },
      );

      if (outcome === "stalled") {
        await expect(clock.run(wait)).rejects.toThrow(
          "snapshot did not become READY within 60000 ms",
        );
        expect(getSnapshot.mock.calls[0]?.[0].aborted).toBe(true);
      } else {
        await clock.run(wait);
      }
      expect(clock.now()).toBe(finishedAt);
      expect(getSnapshot).toHaveBeenCalledOnce();
      expect(ran).toEqual([
        "deleteSnapshot:snapshot",
        "deleteSandbox",
        "close",
      ]);
    },
  );

  test("returns once the snapshot is READY", async () => {
    const clock = new VirtualClock();
    const states = [
      SnapshotState.CREATING,
      SnapshotState.CREATING,
      SnapshotState.READY,
    ];
    let calls = 0;
    await clock.run(
      waitForSnapshotReady(async () => snap(states[calls++]!), {
        timeoutMs: 60_000,
        pollMs: 200,
        clock,
      }),
    );
    expect(calls).toBe(3);
    expect(clock.now()).toBe(400);
  });

  test("fails at the deadline of a snapshot that stays CREATING", async () => {
    const clock = new VirtualClock();
    let calls = 0;
    const wait = waitForSnapshotReady(
      async () => {
        calls++;
        return snap(SnapshotState.CREATING);
      },
      { timeoutMs: 1_000, pollMs: 200, clock },
    );
    await expect(clock.run(wait)).rejects.toThrow(
      "did not become READY within 1000 ms: last state CREATING",
    );
    expect(calls).toBeGreaterThan(1);
    expect(clock.now()).toBe(1_000);
  });

  test.each([
    { replyAt: 1_000, outcome: "READY" },
    { replyAt: 1_001, outcome: "READY" },
    { replyAt: 1_000, outcome: "RPC error" },
    { replyAt: 1_000, outcome: "FAILED" },
  ])(
    "times out when $outcome arrives at $replyAt ms before the timer callback",
    async ({ replyAt, outcome }) => {
      const clock = new VirtualClock();
      const sleep = clock.sleep.bind(clock);
      rs.spyOn(clock, "sleep").mockImplementationOnce((_, signal) =>
        sleep(replyAt + 1, signal),
      );
      const getSnapshot = rs.fn(async (signal: AbortSignal) => {
        await sleep(replyAt, signal);
        if (outcome === "RPC error") throw new Error("late RPC error");
        return snap(
          outcome === "FAILED" ? SnapshotState.FAILED : SnapshotState.READY,
        );
      });
      const wait = waitForSnapshotReady(getSnapshot, {
        timeoutMs: 1_000,
        pollMs: 200,
        clock,
      });

      await expect(clock.run(wait)).rejects.toThrow(
        "did not become READY within 1000 ms: last state unknown",
      );
      expect(clock.now()).toBe(replyAt);
      expect(getSnapshot.mock.calls[0]?.[0].aborted).toBe(true);
      expect(getSnapshot).toHaveBeenCalledOnce();
    },
  );

  test("reports the last timely state without polling after the deadline", async () => {
    const clock = new VirtualClock();
    const sleep = clock.sleep.bind(clock);
    rs.spyOn(clock, "sleep").mockImplementationOnce((_, signal) =>
      sleep(1_101, signal),
    );
    const getSnapshot = rs.fn(async (signal: AbortSignal) => {
      await sleep(900, signal);
      return snap(SnapshotState.CREATING);
    });
    const wait = waitForSnapshotReady(getSnapshot, {
      timeoutMs: 1_000,
      pollMs: 200,
      clock,
    });

    await expect(clock.run(wait)).rejects.toThrow(
      "did not become READY within 1000 ms: last state CREATING",
    );
    expect(clock.now()).toBe(1_100);
    expect(getSnapshot.mock.calls[0]?.[0].aborted).toBe(true);
    expect(getSnapshot).toHaveBeenCalledOnce();
  });

  test("accepts READY one millisecond before the deadline", async () => {
    const clock = new VirtualClock();
    const wait = waitForSnapshotReady(
      async (signal) => {
        await clock.sleep(999, signal);
        return snap(SnapshotState.READY);
      },
      { timeoutMs: 1_000, pollMs: 200, clock },
    );

    await clock.run(wait);
    expect(clock.now()).toBe(999);
  });

  test("cancels a poll that hangs at the deadline", async () => {
    const clock = new VirtualClock();
    let signalSeen: AbortSignal | undefined;
    const wait = waitForSnapshotReady(
      (signal) => {
        signalSeen = signal;
        // Ignores the signal on purpose: the wait must still end.
        return new Promise<SnapshotStatus>(() => {});
      },
      { timeoutMs: 500, pollMs: 200, clock },
    );
    await expect(clock.run(wait)).rejects.toThrow("did not become READY");
    expect(signalSeen?.aborted).toBe(true);
  });

  test("rejects with the error of a failed poll", async () => {
    const clock = new VirtualClock();
    const failure = new Error("poll failed");
    const wait = waitForSnapshotReady(
      async () => {
        throw failure;
      },
      { timeoutMs: 60_000, pollMs: 200, clock },
    );
    await expect(clock.run(wait)).rejects.toBe(failure);
  });

  test("fails on a FAILED snapshot", async () => {
    const clock = new VirtualClock();
    const wait = waitForSnapshotReady(async () => snap(SnapshotState.FAILED), {
      timeoutMs: 60_000,
      pollMs: 200,
      clock,
    });
    await expect(clock.run(wait)).rejects.toThrow("FAILED");
  });

  test("rejects an already-aborted signal before polling or sleeping", async () => {
    const clock = new VirtualClock();
    const sleep = rs.spyOn(clock, "sleep");
    const caller = new AbortController();
    const reason = new Error("caller gave up");
    caller.abort(reason);
    const getSnapshot = rs.fn(() => Promise.resolve(snap(SnapshotState.READY)));

    await expect(
      waitForSnapshotReady(getSnapshot, {
        timeoutMs: 1_000,
        pollMs: 200,
        clock,
        signal: caller.signal,
      }),
    ).rejects.toBe(reason);
    expect(getSnapshot).not.toHaveBeenCalled();
    expect(sleep).not.toHaveBeenCalled();
  });

  test("stops when the caller aborts", async () => {
    const clock = new VirtualClock();
    const caller = new AbortController();
    const reason = new Error("caller gave up");
    const wait = waitForSnapshotReady(
      async () => snap(SnapshotState.CREATING),
      { timeoutMs: 60_000, pollMs: 200, clock, signal: caller.signal },
    );
    const outcome = expect(wait).rejects.toBe(reason);
    await clock.advance(1_000);
    caller.abort(reason);
    await outcome;
  });
});

describe("runCleanup", () => {
  test("runs every step and collects the errors in order", async () => {
    const clock = new VirtualClock();
    const ran: string[] = [];
    const steps: CleanupStep[] = [
      () => {
        ran.push("a");
        throw new Error("a failed");
      },
      async () => {
        ran.push("b");
      },
      async () => {
        ran.push("c");
        throw new Error("c failed");
      },
    ];
    const errors = await clock.run(
      runCleanup(steps, { stepTimeoutMs: 1_000, clock }),
    );
    expect(ran).toEqual(["a", "b", "c"]);
    expect(errors.map((e) => (e as Error).message)).toEqual([
      "a failed",
      "c failed",
    ]);
  });

  test.each([
    { finishAt: 999, outcome: "success" },
    { finishAt: 1_000, outcome: "success" },
    { finishAt: 1_001, outcome: "success" },
    { finishAt: 999, outcome: "failure" },
    { finishAt: 1_000, outcome: "failure" },
  ])(
    "checks a step's $outcome at $finishAt ms before the timeout callback",
    async ({ finishAt, outcome }) => {
      const clock = new VirtualClock();
      const sleep = clock.sleep.bind(clock);
      rs.spyOn(clock, "sleep").mockImplementationOnce((ms, signal) =>
        sleep(ms + 2, signal),
      );
      const stepError = new Error("delete failed");
      const first = rs.fn(async (signal: AbortSignal) => {
        await sleep(finishAt, signal);
        if (outcome === "failure") throw stepError;
      });
      const next = rs.fn(async (signal: AbortSignal) => {
        expect(clock.now()).toBe(finishAt);
        expect(signal.aborted).toBe(false);
        await sleep(999, signal);
      });

      const errors = await clock.run(
        runCleanup([first, next], { stepTimeoutMs: 1_000, clock }),
      );

      const firstSignal = first.mock.calls[0]?.[0];
      if (finishAt >= 1_000) {
        expect(errors).toEqual([
          new Error("cleanup step timed out after 1000 ms"),
        ]);
        expect(firstSignal?.reason).toBe(errors[0]);
      } else if (outcome === "failure") {
        expect(errors).toHaveLength(1);
        expect(errors[0]).toBe(stepError);
      } else {
        expect(errors).toEqual([]);
      }
      expect(next).toHaveBeenCalledOnce();
      expect(next.mock.calls[0]?.[0]).not.toBe(firstSignal);
      expect(clock.now()).toBe(finishAt + 999);
    },
  );

  test("abandons a step that hangs and goes on", async () => {
    const clock = new VirtualClock();
    const ran: string[] = [];
    const errors = await clock.run(
      runCleanup(
        [
          () => new Promise<void>(() => {}),
          () => {
            ran.push("next");
          },
        ],
        { stepTimeoutMs: 1_000, clock },
      ),
    );
    expect(ran).toEqual(["next"]);
    expect(errors).toHaveLength(1);
    expect((errors[0] as Error).message).toContain("timed out after 1000 ms");
  });
});

describe("withCleanup", () => {
  test.each(["creating", "polling"])(
    "runs lifecycle cleanup when the body deadline expires while %s a snapshot",
    async (phase) => {
      const clock = new VirtualClock();
      const creation = Promise.withResolvers<{ snapshotId: string }>();
      const state = Promise.withResolvers<SnapshotStatus>();
      const get = rs.fn((_signal: AbortSignal) => state.promise);
      const create = rs.fn((_: AbortSignal) => creation.promise);
      const steps: [string, number, AbortSignal][] = [];
      const reported: unknown[] = [];
      let snapshotId = "";
      const wait = withCleanup(
        ({ signal }) =>
          waitForSnapshotReady(get, {
            signal,
            clock,
            timeoutMs: 60_000,
            pollMs: 200,
            creation: {
              request: create,
              recordId: (id) => {
                snapshotId = id;
              },
            },
          }),
        [
          (signal) => {
            if (snapshotId === "") return;
            expect(signal.aborted).toBe(false);
            steps.push([`deleteSnapshot:${snapshotId}`, clock.now(), signal]);
            return new Promise(() => {});
          },
          (signal) => {
            expect(signal.aborted).toBe(false);
            steps.push(["deleteSandbox", clock.now(), signal]);
          },
          (signal) => {
            expect(signal.aborted).toBe(false);
            steps.push(["close", clock.now(), signal]);
          },
        ],
        {
          bodyDeadline: 1_000,
          stepTimeoutMs: CLEANUP_STEP_TIMEOUT_MS,
          clock,
          onCleanupError: (error) => reported.push(error),
        },
      );
      if (phase === "polling") creation.resolve({ snapshotId: "snapshot" });
      await expect(clock.run(wait)).rejects.toThrow(
        "fixture body deadline exceeded",
      );

      const requestSignal = create.mock.calls[0]![0];
      expect(requestSignal.aborted).toBe(true);
      expect(
        new Set([requestSignal, ...steps.map(([, , signal]) => signal)]).size,
      ).toBe(steps.length + 1);
      const timing = steps.map(([step, at]) => [step, at]);
      if (phase === "polling") {
        expect(timing).toEqual([
          ["deleteSnapshot:snapshot", 1_000],
          ["deleteSandbox", 16_000],
          ["close", 16_000],
        ]);
        expect(get).toHaveBeenCalledOnce();
        expect(reported).toHaveLength(1);
        expect(reported[0]).toEqual(
          new Error("cleanup step timed out after 15000 ms"),
        );
      } else {
        expect(timing).toEqual([
          ["deleteSandbox", 1_000],
          ["close", 1_000],
        ]);
        creation.resolve({ snapshotId: "late snapshot" });
        await clock.settle();
        expect(snapshotId).toBe("");
        expect(get).not.toHaveBeenCalled();
        expect(reported).toEqual([]);
      }
    },
  );

  test("returns the body result after the steps ran", async () => {
    const clock = new VirtualClock();
    const ran: string[] = [];
    const result = await clock.run(
      withCleanup(async () => 7, [() => void ran.push("x")], {
        stepTimeoutMs: 1_000,
        clock,
      }),
    );
    expect(result).toBe(7);
    expect(ran).toEqual(["x"]);
  });

  test("keeps the body failure and still closes after a rejected delete", async () => {
    const clock = new VirtualClock();
    const ran: string[] = [];
    const reported: unknown[] = [];
    const original = new Error("original failure");
    const wait = withCleanup(
      async () => {
        throw original;
      },
      [
        () => {
          ran.push("deleteSnapshot");
          throw new Error("snapshot delete failed");
        },
        () => {
          ran.push("deleteSandbox");
          throw new Error("sandbox delete failed");
        },
        () => void ran.push("close"),
      ],
      {
        bodyDeadline: 1_000,
        stepTimeoutMs: 1_000,
        clock,
        onCleanupError: (error) => reported.push(error),
      },
    );
    await expect(clock.run(wait)).rejects.toBe(original);
    expect(ran).toEqual(["deleteSnapshot", "deleteSandbox", "close"]);
    expect(reported).toHaveLength(2);
  });

  test("preserves the body failure and reports later cleanup errors when reporting throws", async () => {
    const clock = new VirtualClock();
    const ran: string[] = [];
    const reported: unknown[] = [];
    const bodyError = new Error("body failed");
    const snapshotError = new Error("snapshot delete failed");
    const sandboxError = new Error("sandbox delete failed");
    const wait = withCleanup(
      async () => {
        throw bodyError;
      },
      [
        () => {
          ran.push("deleteSnapshot");
          throw snapshotError;
        },
        () => {
          ran.push("deleteSandbox");
          throw sandboxError;
        },
        () => void ran.push("close"),
      ],
      {
        stepTimeoutMs: 1_000,
        clock,
        onCleanupError(error) {
          reported.push(error);
          if (error === snapshotError) throw new Error("report failed");
        },
      },
    );

    await expect(clock.run(wait)).rejects.toBe(bodyError);
    expect(ran).toEqual(["deleteSnapshot", "deleteSandbox", "close"]);
    expect(reported).toEqual([snapshotError, sandboxError]);
  });

  test("throws the cleanup error when the body passes", async () => {
    const clock = new VirtualClock();
    const ran: string[] = [];
    const wait = withCleanup(
      async () => "ok",
      [
        () => {
          throw new Error("delete failed");
        },
        () => void ran.push("close"),
      ],
      { stepTimeoutMs: 1_000, clock },
    );
    await expect(clock.run(wait)).rejects.toThrow("delete failed");
    expect(ran).toEqual(["close"]);
  });

  test("aggregates several cleanup errors of a passing body", async () => {
    const clock = new VirtualClock();
    const wait = withCleanup(
      async () => "ok",
      [
        () => {
          throw new Error("one");
        },
        () => {
          throw new Error("two");
        },
      ],
      { stepTimeoutMs: 1_000, clock },
    );
    await expect(clock.run(wait)).rejects.toBeInstanceOf(AggregateError);
  });
});

describe("withBillingCleanup", () => {
  const billingUrl = "http://billing.test";

  afterEach(() => {
    rs.restoreAllMocks();
  });

  function fixture(
    restore: () => Promise<Response> = async () => new Response(),
    remove: (
      signal: AbortSignal,
      clock: VirtualClock,
    ) => Promise<void> = async () => {},
  ) {
    const clock = new VirtualClock();
    const steps: string[] = [];
    const reported: unknown[] = [];
    const restoreFetch = rs
      .spyOn(globalThis, "fetch")
      .mockImplementation(() => {
        steps.push("restore");
        return restore();
      });
    const sandbox = {
      delete: rs.fn((signal: AbortSignal) => {
        steps.push("delete");
        return remove(signal, clock);
      }),
      close: () => {
        steps.push("close");
      },
    };
    const run = (body: () => Promise<void>) =>
      clock.run(
        withBillingCleanup(body, billingUrl, sandbox, {
          stepTimeoutMs: CLEANUP_STEP_TIMEOUT_MS,
          clock,
          onCleanupError: (error) => reported.push(error),
        }),
      );
    return {
      clock,
      steps,
      reported,
      restoreFetch,
      sandbox,
      run,
      runTransition: (
        get: (signal: AbortSignal) => Promise<{ state: SandboxState }>,
        status: BillingControlStatus,
      ) => run(() => transitionBilling({ get }, billingUrl, status, { clock })),
    };
  }

  test("restores billing and deletes the sandbox when a body operation stalls", async () => {
    const cleanup = fixture(() => new Promise<Response>(() => {}));
    const operation = Promise.withResolvers<void>();
    const recover = rs.fn();
    const run = rs.fn((_signal: AbortSignal) => operation.promise);
    const wait = withBillingCleanup(
      async ({ signal, checkDeadline }) => {
        await run(signal);
        checkDeadline();
        recover();
      },
      billingUrl,
      cleanup.sandbox,
      {
        bodyDeadline: 1_000,
        stepTimeoutMs: CLEANUP_STEP_TIMEOUT_MS,
        clock: cleanup.clock,
        onCleanupError: (error) => cleanup.reported.push(error),
      },
    );

    await expect(cleanup.clock.run(wait)).rejects.toThrow(
      "fixture body deadline exceeded",
    );
    expect(cleanup.clock.now()).toBe(16_000);
    expect(cleanup.steps).toEqual(["restore", "delete", "close"]);
    const bodySignal = run.mock.calls[0]![0];
    const restoreSignal = cleanup.restoreFetch.mock.calls[0]![1]?.signal;
    const deleteSignal = cleanup.sandbox.delete.mock.calls[0]![0];
    expect(bodySignal.aborted).toBe(true);
    expect(restoreSignal?.aborted).toBe(true);
    expect(new Set([bodySignal, restoreSignal, deleteSignal]).size).toBe(3);
    expect(cleanup.reported).toHaveLength(1);
    expect(cleanup.reported[0]).toEqual(
      new Error("cleanup step timed out after 15000 ms"),
    );

    operation.resolve();
    await cleanup.clock.settle();
    expect(recover).not.toHaveBeenCalled();
  });

  test("reaches billing cleanup when the startup read stalls", async () => {
    const cleanup = fixture();
    const reply = Promise.withResolvers<{ state: SandboxState }>();
    const get = rs.fn((_signal: AbortSignal) => reply.promise);

    await expect(
      cleanup.run(() =>
        waitForSandboxStartup({ get }, { clock: cleanup.clock }),
      ),
    ).rejects.toThrow(
      "sandbox startup did not reach RUNNING within 60000 ms: last state unknown",
    );
    expect(cleanup.clock.now()).toBe(60_000);
    expect(get.mock.calls[0]?.[0].aborted).toBe(true);
    expect(cleanup.steps).toEqual(["restore", "delete", "close"]);
    reply.resolve({ state: SandboxState.RUNNING });
    await cleanup.clock.advance(200);
    expect(get).toHaveBeenCalledOnce();
  });

  describe("transitionBilling", () => {
    test.each([BillingControlStatus.Suspended, BillingControlStatus.Allowed])(
      "aborts a stalled %s POST and reaches cleanup",
      async (status) => {
        const cleanup = fixture();
        const reply = Promise.withResolvers<Response>();
        cleanup.restoreFetch.mockImplementationOnce(() => reply.promise);
        const get = rs.fn(async () => ({ state: SandboxState.RUNNING }));

        await expect(cleanup.runTransition(get, status)).rejects.toThrow(
          `billing control ${status} timed out after 60000 ms`,
        );
        expect(cleanup.clock.now()).toBe(60_000);
        const [url, post] = cleanup.restoreFetch.mock.calls[0]!;
        expect(url).toBe(`${billingUrl}/billing/${status}`);
        expect(post?.signal?.aborted).toBe(true);
        expect(cleanup.restoreFetch.mock.calls[1]?.[1]?.signal).not.toBe(
          post?.signal,
        );
        expect(cleanup.steps).toEqual(["restore", "delete", "close"]);
        expect(get).not.toHaveBeenCalled();

        reply.resolve(new Response());
        await cleanup.clock.advance(200);
        expect(get).not.toHaveBeenCalled();
        expect(cleanup.restoreFetch).toHaveBeenCalledTimes(2);
      },
    );

    test("uses separate cleanup budgets and keeps the POST timeout", async () => {
      const cleanup = fixture(
        () => new Promise<Response>(() => {}),
        () => new Promise<void>(() => {}),
      );
      cleanup.restoreFetch.mockImplementationOnce(
        () => new Promise<Response>(() => {}),
      );
      const get = rs.fn(async () => ({ state: SandboxState.PAUSED }));

      await expect(
        cleanup.runTransition(get, BillingControlStatus.Suspended),
      ).rejects.toThrow("billing control suspended timed out after 60000 ms");
      expect(cleanup.clock.now()).toBe(90_000);
      expect(cleanup.steps).toEqual(["restore", "delete", "close"]);
      expect(cleanup.reported).toEqual([
        new Error("cleanup step timed out after 15000 ms"),
        new Error("cleanup step timed out after 15000 ms"),
      ]);
      expect(get).not.toHaveBeenCalled();
    });

    test("aborts while reading a stalled HTTP error body", async () => {
      const cleanup = fixture();
      const response = new Response(null, { status: 500 });
      const text = rs
        .spyOn(response, "text")
        .mockImplementation(() => new Promise<string>(() => {}));
      cleanup.restoreFetch.mockResolvedValueOnce(response);
      const get = rs.fn(async () => ({ state: SandboxState.PAUSED }));

      await expect(
        cleanup.runTransition(get, BillingControlStatus.Suspended),
      ).rejects.toThrow("billing control suspended timed out after 60000 ms");
      expect(cleanup.clock.now()).toBe(60_000);
      expect(text).toHaveBeenCalledOnce();
      expect(cleanup.restoreFetch.mock.calls[0]?.[1]?.signal?.aborted).toBe(
        true,
      );
      expect(cleanup.steps).toEqual(["restore", "delete", "close"]);
      expect(get).not.toHaveBeenCalled();
    });

    test("preserves a timely HTTP error and its response body", async () => {
      const cleanup = fixture();
      cleanup.restoreFetch.mockResolvedValueOnce(
        new Response("link failed", { status: 500 }),
      );
      const get = rs.fn(async () => ({ state: SandboxState.PAUSED }));

      await expect(
        cleanup.runTransition(get, BillingControlStatus.Suspended),
      ).rejects.toThrow("billing control suspended: 500 link failed");
      expect(cleanup.clock.now()).toBe(0);
      expect(get).not.toHaveBeenCalled();
    });

    test("does not poll after a POST settles at the deadline before the timer fires", async () => {
      const cleanup = fixture();
      const sleep = cleanup.clock.sleep.bind(cleanup.clock);
      rs.spyOn(cleanup.clock, "sleep").mockImplementationOnce((ms, signal) =>
        sleep(ms + 1, signal),
      );
      cleanup.restoreFetch.mockImplementationOnce(async () => {
        await sleep(60_000);
        return new Response();
      });
      const get = rs.fn(async () => ({ state: SandboxState.PAUSED }));

      await expect(
        cleanup.runTransition(get, BillingControlStatus.Suspended),
      ).rejects.toThrow("billing control suspended timed out after 60000 ms");
      expect(cleanup.clock.now()).toBe(60_000);
      expect(cleanup.restoreFetch.mock.calls[0]?.[1]?.signal?.aborted).toBe(
        true,
      );
      expect(get).not.toHaveBeenCalled();
    });

    test.each([
      {
        status: BillingControlStatus.Suspended,
        initial: SandboxState.RUNNING,
        target: SandboxState.PAUSED,
      },
      {
        status: BillingControlStatus.Allowed,
        initial: SandboxState.PAUSED,
        target: SandboxState.RUNNING,
      },
    ])(
      "accepts a timely $status transition after a 40-second POST",
      async ({ status, initial, target }) => {
        const cleanup = fixture();
        cleanup.restoreFetch.mockImplementationOnce(async () => {
          await cleanup.clock.sleep(40_000);
          return new Response();
        });
        const get = rs.fn(async (_signal: AbortSignal) => ({ state: target }));
        get.mockResolvedValueOnce({ state: initial });

        await cleanup.runTransition(get, status);
        expect(cleanup.clock.now()).toBe(40_200);
        expect(get).toHaveBeenCalledTimes(2);
        expect(get.mock.calls[0]?.[0]).toBe(
          cleanup.restoreFetch.mock.calls[0]?.[1]?.signal,
        );
      },
    );

    test.each([
      { state: undefined, last: "unknown" },
      { state: SandboxState.RUNNING, last: "RUNNING" },
    ])(
      "gives polling only 20 seconds after a 40-second POST with last state $last",
      async ({ state, last }) => {
        const cleanup = fixture();
        cleanup.restoreFetch.mockImplementationOnce(async () => {
          await cleanup.clock.sleep(40_000);
          return new Response();
        });
        const reply = Promise.withResolvers<{ state: SandboxState }>();
        const get = rs.fn((_signal: AbortSignal) => reply.promise);
        if (state !== undefined) get.mockResolvedValueOnce({ state });

        await expect(
          cleanup.runTransition(get, BillingControlStatus.Suspended),
        ).rejects.toThrow(
          `sandbox did not reach PAUSED within 60000 ms: last state ${last}`,
        );
        expect(cleanup.clock.now()).toBe(60_000);
        expect(get.mock.calls.at(-1)?.[0].aborted).toBe(true);
        expect(cleanup.steps).toEqual(["restore", "delete", "close"]);
        reply.resolve({ state: SandboxState.PAUSED });
        await cleanup.clock.advance(200);
        expect(get).toHaveBeenCalledTimes(state === undefined ? 1 : 2);
      },
    );
  });

  test("attempts each step once in order when the body passes", async () => {
    const cleanup = fixture();
    await cleanup.run(async () => {});
    expect(cleanup.steps).toEqual(["restore", "delete", "close"]);
    expect(cleanup.restoreFetch).toHaveBeenCalledWith(
      `${billingUrl}/billing/allowed`,
      { method: "POST", signal: expect.any(AbortSignal) },
    );
  });

  test("keeps a failed body's error and reports both cleanup failures in order", async () => {
    const bodyError = new Error("billing body failed");
    const deleteError = new Error("delete failed");
    const cleanup = fixture(
      async () => new Response("restore failed", { status: 500 }),
      async () => {
        throw deleteError;
      },
    );
    await expect(
      cleanup.run(async () => {
        throw bodyError;
      }),
    ).rejects.toBe(bodyError);
    expect(cleanup.steps).toEqual(["restore", "delete", "close"]);
    expect(cleanup.reported).toEqual([
      new Error("billing control allowed: 500 restore failed"),
      deleteError,
    ]);
    expect(cleanup.reported[1]).toBe(deleteError);
  });

  test("aggregates cleanup failures of a passing body in step order", async () => {
    const restoreError = new Error("restore fetch failed");
    const deleteError = new Error("delete failed");
    const cleanup = fixture(
      async () => {
        throw restoreError;
      },
      async () => {
        throw deleteError;
      },
    );
    await expect(cleanup.run(async () => {})).rejects.toMatchObject({
      name: "AggregateError",
      errors: [restoreError, deleteError],
    });
    expect(cleanup.steps).toEqual(["restore", "delete", "close"]);
    expect(cleanup.reported).toEqual([]);
  });

  test.each(["restore", "delete"])(
    "continues cleanup after the %s step times out",
    async (pendingStep) => {
      let deleteStart: { time: number; aborted: boolean } | undefined;
      const cleanup = fixture(
        () =>
          pendingStep === "restore"
            ? new Promise<Response>(() => {})
            : Promise.resolve(new Response()),
        (signal, clock) => {
          deleteStart = { time: clock.now(), aborted: signal.aborted };
          return pendingStep === "delete"
            ? new Promise<void>(() => {})
            : Promise.resolve();
        },
      );

      const outcome = cleanup.run(async () => {});
      await expect(outcome).rejects.toThrow(
        "cleanup step timed out after 15000 ms",
      );
      expect(cleanup.clock.now()).toBe(15_000);
      expect(cleanup.steps).toEqual(["restore", "delete", "close"]);
      const restoreSignal = cleanup.restoreFetch.mock.calls[0]?.[1]?.signal;
      const deleteSignal = cleanup.sandbox.delete.mock.calls[0]?.[0];
      expect(restoreSignal).toBeInstanceOf(AbortSignal);
      expect(deleteSignal).toBeInstanceOf(AbortSignal);
      expect(deleteSignal).not.toBe(restoreSignal);
      expect(deleteStart).toEqual({
        time: pendingStep === "restore" ? 15_000 : 0,
        aborted: false,
      });
      expect(
        (pendingStep === "restore" ? restoreSignal : deleteSignal)?.reason,
      ).toMatchObject({ message: "cleanup step timed out after 15000 ms" });
    },
  );
});

describe("createSandboxWithinBudget", () => {
  const request = { idempotencyKey: "key-1" } as CreateSandboxRequest;
  const notFound = () => new ConnectError("no such key", Code.NotFound);
  const budgets = {
    lookupBudgetMs: CLEANUP_STEP_TIMEOUT_MS,
    deleteBudgetMs: CLEANUP_STEP_TIMEOUT_MS,
  };

  function setup(bodyDeadline = 130_000) {
    const clock = new VirtualClock();
    const reported: unknown[] = [];
    const lookup = rs.fn(
      async (_request: CreateSandboxRequest, _signal: AbortSignal) => ({
        sandboxId: "sb-1",
      }),
    );
    const remove = rs.fn(async (_id: string, _signal: AbortSignal) => {});
    const run = <S>(
      create: (
        signal: AbortSignal,
        onRequest: (request: CreateSandboxRequest) => void,
      ) => Promise<S>,
    ) =>
      createSandboxWithinBudget({
        create,
        lookup,
        remove,
        bodyDeadline,
        clock,
        ...budgets,
        onCleanupError: (error) => reported.push(error),
      });
    return { clock, reported, lookup, remove, run };
  }

  test("returns a timely create without any recovery", async () => {
    const t = setup();
    const sandbox = await t.clock.run(
      t.run(async (_signal, onRequest) => {
        onRequest(request);
        return { id: "sb-1" };
      }),
    );
    expect(sandbox).toEqual({ id: "sb-1" });
    expect(t.lookup).not.toHaveBeenCalled();
    expect(t.remove).not.toHaveBeenCalled();
  });

  test("aborts a delayed first response at the deadline and deletes the committed sandbox", async () => {
    const t = setup();
    let createSignal: AbortSignal | undefined;
    const reply = Promise.withResolvers<{ id: string }>();
    const pending = t.run((signal, onRequest) => {
      onRequest(request);
      createSignal = signal;
      return reply.promise;
    });
    await expect(t.clock.run(pending)).rejects.toThrow(
      "fixture body deadline exceeded",
    );
    expect(createSignal?.aborted).toBe(true);
    expect(t.lookup).toHaveBeenCalledWith(request, expect.anything());
    expect(t.remove).toHaveBeenCalledWith("sb-1", expect.anything());
    expect(t.reported).toEqual([]);
    // The cleanup reserve was not spent by the create.
    expect(t.clock.now()).toBe(130_000);
  });

  test("looks up and deletes a sandbox whose response was lost", async () => {
    const t = setup();
    const lost = new ConnectError("connection reset", Code.Unavailable);
    await expect(
      t.clock.run(
        t.run(async (_signal, onRequest) => {
          onRequest(request);
          throw lost;
        }),
      ),
    ).rejects.toBe(lost);
    expect(t.lookup).toHaveBeenCalledTimes(1);
    expect(t.remove).toHaveBeenCalledWith("sb-1", expect.anything());
    expect(t.reported).toEqual([]);
  });

  test("starts no delete after a lookup that rejects with undefined", async () => {
    const t = setup();
    // A rejection reason is arbitrary; `undefined` must not read as success.
    t.lookup.mockRejectedValue(undefined);
    const lost = new Error("response lost");
    await expect(
      t.clock.run(
        t.run(async (_signal, onRequest) => {
          onRequest(request);
          throw lost;
        }),
      ),
    ).rejects.toBe(lost);
    expect(t.lookup).toHaveBeenCalledTimes(1);
    expect(t.remove).not.toHaveBeenCalled();
    expect(t.reported).toEqual([undefined]);
  });

  test("retries a lookup that is not found at first", async () => {
    const t = setup();
    t.lookup.mockRejectedValueOnce(notFound());
    t.lookup.mockRejectedValueOnce(notFound());
    const lost = new Error("response lost");
    await expect(
      t.clock.run(
        t.run(async (_signal, onRequest) => {
          onRequest(request);
          throw lost;
        }),
      ),
    ).rejects.toBe(lost);
    expect(t.lookup).toHaveBeenCalledTimes(3);
    expect(t.remove).toHaveBeenCalledTimes(1);
    expect(t.reported).toEqual([]);
  });

  test("reports an unresolved allocation and keeps the deadline error", async () => {
    const t = setup();
    t.lookup.mockImplementation(async () => {
      throw notFound();
    });
    const start = t.clock.now();
    await expect(
      t.clock.run(
        t.run((_signal, onRequest) => {
          onRequest(request);
          return new Promise<never>(() => {});
        }),
      ),
    ).rejects.toThrow("fixture body deadline exceeded");
    expect(t.remove).not.toHaveBeenCalled();
    expect(t.reported).toHaveLength(1);
    expect(String(t.reported[0])).toContain("sandbox allocation unresolved");
    // The lookup ends inside its budget after the body deadline.
    expect(t.clock.now() - start).toBeLessThanOrEqual(
      130_000 + CLEANUP_STEP_TIMEOUT_MS,
    );
  });

  test("ends a stalled lookup at its allowance and starts no delete", async () => {
    const t = setup();
    let lookupSignal: AbortSignal | undefined;
    t.lookup.mockImplementation((_request, signal) => {
      lookupSignal = signal;
      return new Promise<never>(() => {});
    });
    const lost = new Error("response lost");
    await expect(
      t.clock.run(
        t.run(async (_signal, onRequest) => {
          onRequest(request);
          throw lost;
        }),
      ),
    ).rejects.toBe(lost);
    expect(t.clock.now()).toBe(CLEANUP_STEP_TIMEOUT_MS);
    expect(lookupSignal?.aborted).toBe(true);
    expect(t.remove).not.toHaveBeenCalled();
    expect(t.reported).toHaveLength(1);
    expect(String(t.reported[0])).toContain("cleanup step timed out");
  });

  test("starts no delete after a lookup that settles past its allowance", async () => {
    const t = setup();
    t.lookup.mockImplementation(async () => {
      // The lookup ignores its signal and answers 5 s late.
      await t.clock.sleep(CLEANUP_STEP_TIMEOUT_MS + 5_000);
      return { sandboxId: "sb-1" };
    });
    const lost = new Error("response lost");
    await expect(
      t.clock.run(
        t.run(async (_signal, onRequest) => {
          onRequest(request);
          throw lost;
        }),
      ),
    ).rejects.toBe(lost);
    expect(t.remove).not.toHaveBeenCalled();
    expect(t.reported).toHaveLength(1);
    expect(String(t.reported[0])).toContain("cleanup step timed out");
  });

  test("gives a confirmed sandbox its own delete allowance and signal", async () => {
    const t = setup();
    let lookupSignal: AbortSignal | undefined;
    let removeSignal: AbortSignal | undefined;
    let removeStart = 0;
    let removeAbortedAtEnd: boolean | undefined;
    t.lookup.mockImplementation(async (_request, signal) => {
      lookupSignal = signal;
      await t.clock.sleep(CLEANUP_STEP_TIMEOUT_MS - 1_000, signal);
      return { sandboxId: "sb-1" };
    });
    t.remove.mockImplementation(async (_id, signal) => {
      removeSignal = signal;
      removeStart = t.clock.now();
      // A delete that needs more than the time left of a shared allowance.
      await t.clock.sleep(CLEANUP_STEP_TIMEOUT_MS - 1_000, signal);
      removeAbortedAtEnd = signal.aborted;
    });
    const lost = new Error("response lost");
    await expect(
      t.clock.run(
        t.run(async (_signal, onRequest) => {
          onRequest(request);
          throw lost;
        }),
      ),
    ).rejects.toBe(lost);
    expect(removeStart).toBe(CLEANUP_STEP_TIMEOUT_MS - 1_000);
    expect(removeSignal).not.toBe(lookupSignal);
    expect(removeAbortedAtEnd).toBe(false);
    expect(t.reported).toEqual([]);
  });

  test("reports a delete that exceeds its allowance and keeps the create error", async () => {
    const t = setup();
    let removeSignal: AbortSignal | undefined;
    t.remove.mockImplementation((_id, signal) => {
      removeSignal = signal;
      return new Promise<never>(() => {});
    });
    const lost = new Error("response lost");
    await expect(
      t.clock.run(
        t.run(async (_signal, onRequest) => {
          onRequest(request);
          throw lost;
        }),
      ),
    ).rejects.toBe(lost);
    expect(t.clock.now()).toBe(CLEANUP_STEP_TIMEOUT_MS);
    expect(removeSignal?.aborted).toBe(true);
    expect(t.reported).toHaveLength(1);
    expect(String(t.reported[0])).toContain("cleanup step timed out");
  });

  test("does not retry the lookup or report an unresolved allocation when the delete is not found", async () => {
    const t = setup();
    const gone = notFound();
    t.remove.mockRejectedValue(gone);
    const lost = new Error("response lost");
    await expect(
      t.clock.run(
        t.run(async (_signal, onRequest) => {
          onRequest(request);
          throw lost;
        }),
      ),
    ).rejects.toBe(lost);
    expect(t.lookup).toHaveBeenCalledTimes(1);
    expect(t.remove).toHaveBeenCalledTimes(1);
    expect(t.reported).toEqual([gone]);
    expect(String(t.reported[0])).not.toContain("allocation unresolved");
  });

  test("reports a delete that ignores its abort and settles late and keeps the create error", async () => {
    const t = setup();
    t.lookup.mockImplementation(async (_request, signal) => {
      await t.clock.sleep(5_000, signal);
      return { sandboxId: "sb-1" };
    });
    let removeSignal: AbortSignal | undefined;
    t.remove.mockImplementation(async (_id, signal) => {
      removeSignal = signal;
      // Ignores the abort and ends at 20 s, after the 15 s delete budget.
      await t.clock.sleep(20_000);
    });
    const lost = new Error("response lost");
    const start = t.clock.now();
    await expect(
      t.clock.run(
        t.run(async (_signal, onRequest) => {
          onRequest(request);
          throw lost;
        }),
      ),
    ).rejects.toBe(lost);
    expect(removeSignal?.aborted).toBe(true);
    expect(t.reported).toHaveLength(1);
    expect(String(t.reported[0])).toContain(
      `cleanup step timed out after ${CLEANUP_STEP_TIMEOUT_MS} ms`,
    );
    // 5 s lookup, then the delete window of 15 s.
    expect(t.clock.now() - start).toBe(20_000);
  });

  test("runs no recovery when no request was sent or the server rejected it", async () => {
    const t = setup();
    const invalid = new Error("invalid ttl");
    await expect(
      t.clock.run(
        t.run(async () => {
          throw invalid;
        }),
      ),
    ).rejects.toBe(invalid);
    const rejected = new ConnectError("bad", Code.InvalidArgument);
    await expect(
      t.clock.run(
        t.run(async (_signal, onRequest) => {
          onRequest(request);
          throw rejected;
        }),
      ),
    ).rejects.toBe(rejected);
    expect(t.lookup).not.toHaveBeenCalled();
    expect(t.remove).not.toHaveBeenCalled();
  });
});
