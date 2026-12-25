// SPDX-License-Identifier: Apache-2.0
import { describe, expect, rs, test } from "@rstest/core";
import {
  CLEANUP_STEP_TIMEOUT_MS,
  type CleanupStep,
  runCleanup,
  type SnapshotStatus,
  waitForSnapshotReady,
  withCleanup,
} from "./e2e-support.ts";
import { VirtualClock } from "./virtual-clock.ts";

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
