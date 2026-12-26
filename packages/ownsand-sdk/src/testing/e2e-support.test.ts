// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, rs, test } from "@rstest/core";
import { OwnSandClient } from "../client.ts";
import type { Credential } from "../connection.ts";
import { OwnSandCredentialError } from "../errors.ts";
import {
  CLEANUP_STEP_TIMEOUT_MS,
  type CleanupStep,
  createSandboxWithinBudget,
  type ListedSnapshot,
  RequestCounter,
  runCleanup,
  type SnapshotStatus,
  trackSnapshotCleanup,
  waitForSnapshotReady,
  withCleanup,
} from "./e2e-support.ts";
import { BaseImage, SnapshotState } from "@delino/ownsand-protos/v1/common_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { API_KEY, type Harness, ORG, SANDBOX, setup } from "./harness.ts";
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

describe("trackSnapshotCleanup", () => {
  const SANDBOX = "sandbox";

  /** Runs the lifecycle of the fixture with a scripted create request. */
  async function runLifecycle(options: {
    request: (
      signal: AbortSignal,
      clock: VirtualClock,
    ) => Promise<{ snapshotId: string }>;
    pages: Record<
      string,
      { snapshots: ListedSnapshot[]; nextPageToken: string }
    >;
    listError?: Error;
    removeError?: (snapshotId: string) => Error | undefined;
    bodyError?: Error;
    afterBody?: () => Promise<void>;
    pollState?: SnapshotState;
  }) {
    const clock = new VirtualClock();
    const listed: string[] = [];
    const removed: string[] = [];
    const reported: unknown[] = [];
    const ran: string[] = [];
    const snapshot = trackSnapshotCleanup({
      sandboxId: SANDBOX,
      clock,
      list: async (pageToken) => {
        listed.push(pageToken);
        if (options.listError !== undefined) throw options.listError;
        return options.pages[pageToken] ?? { snapshots: [], nextPageToken: "" };
      },
      remove: async (snapshotId) => {
        removed.push(snapshotId);
        const error = options.removeError?.(snapshotId);
        if (error !== undefined) throw error;
      },
    });
    const wait = withCleanup(
      async ({ signal }) => {
        if (options.bodyError !== undefined) throw options.bodyError;
        await waitForSnapshotReady(
          async () => ({ state: options.pollState ?? SnapshotState.READY }),
          {
            clock,
            signal,
            timeoutMs: 60_000,
            pollMs: 200,
            creation: snapshot.creation((signal) =>
              options.request(signal, clock),
            ),
          },
        );
      },
      [
        snapshot.cleanup,
        () => void ran.push("deleteSandbox"),
        () => void ran.push("close"),
      ],
      {
        bodyDeadline: 1_000,
        stepTimeoutMs: CLEANUP_STEP_TIMEOUT_MS,
        clock,
        onCleanupError: (error) => reported.push(error),
      },
    );
    const outcome = await clock.run(
      wait.then(
        () => undefined,
        (error: unknown) => error,
      ),
    );
    await options.afterBody?.();
    return { outcome, listed, removed, reported, ran, snapshot };
  }

  const mine = (snapshotId: string): ListedSnapshot => ({
    snapshotId,
    sourceSandboxId: SANDBOX,
  });
  const other = (snapshotId: string): ListedSnapshot => ({
    snapshotId,
    sourceSandboxId: "other sandbox",
  });

  test("deletes the snapshot of a committed create whose reply never arrives", async () => {
    const lost = Promise.withResolvers<{ snapshotId: string }>();
    const result = await runLifecycle({
      request: () => lost.promise,
      pages: {
        "": {
          snapshots: [other("unrelated"), mine("committed")],
          nextPageToken: "",
        },
      },
      afterBody: async () => {
        // A reply that arrives after the cleanup changes nothing.
        lost.resolve({ snapshotId: "late reply" });
        await new Promise((resolve) => setTimeout(resolve, 0));
      },
    });
    expect(result.outcome).toEqual(new Error("fixture body deadline exceeded"));
    expect(result.removed).toEqual(["committed"]);
    expect(result.reported).toEqual([]);
    expect(result.ran).toEqual(["deleteSandbox", "close"]);
  });

  test("deletes the snapshot of a create that succeeds after an empty lookup", async () => {
    const result = await runLifecycle({
      // The reply ignores the abort and arrives while the cleanup step runs.
      request: async (_signal, clock) => {
        await clock.sleep(3_000);
        return { snapshotId: "late" };
      },
      pages: {},
    });
    expect(result.outcome).toEqual(new Error("fixture body deadline exceeded"));
    expect(result.listed).toEqual([""]);
    expect(result.removed).toEqual(["late"]);
    expect(result.reported).toEqual([]);
    expect(result.ran).toEqual(["deleteSandbox", "close"]);
  });

  test("deletes the snapshot of a reply that arrives between the abort and the cleanup", async () => {
    const result = await runLifecycle({
      request: (signal) =>
        new Promise((resolve) => {
          signal.addEventListener("abort", () =>
            resolve({ snapshotId: "late" }),
          );
        }),
      pages: {},
    });
    expect(result.outcome).toEqual(new Error("fixture body deadline exceeded"));
    expect(result.removed).toEqual(["late"]);
    expect(result.reported).toEqual([]);
    expect(result.ran).toEqual(["deleteSandbox", "close"]);
  });

  test("deletes the snapshots of every page of the fixture sandbox", async () => {
    const lost = Promise.withResolvers<{ snapshotId: string }>();
    const result = await runLifecycle({
      request: () => lost.promise,
      pages: {
        "": { snapshots: [mine("one")], nextPageToken: "next" },
        next: {
          snapshots: [other("unrelated"), mine("two")],
          nextPageToken: "",
        },
      },
    });
    expect(result.listed).toEqual(["", "next"]);
    expect(result.removed).toEqual(["one", "two"]);
    expect(result.reported).toEqual([]);
  });

  test("reports an unresolved snapshot when the lookup finds none", async () => {
    const lost = Promise.withResolvers<{ snapshotId: string }>();
    const result = await runLifecycle({
      request: () => lost.promise,
      pages: { "": { snapshots: [other("unrelated")], nextPageToken: "" } },
    });
    expect(result.outcome).toEqual(new Error("fixture body deadline exceeded"));
    expect(result.removed).toEqual([]);
    expect(result.reported).toHaveLength(1);
    expect((result.reported[0] as Error).message).toContain(
      "snapshot creation unresolved",
    );
    expect(result.ran).toEqual(["deleteSandbox", "close"]);
  });

  test("reports a failed lookup and keeps the body failure", async () => {
    const lost = Promise.withResolvers<{ snapshotId: string }>();
    const listError = new Error("list failed");
    const result = await runLifecycle({
      request: () => lost.promise,
      pages: {},
      listError,
    });
    expect(result.outcome).toEqual(new Error("fixture body deadline exceeded"));
    expect(result.removed).toEqual([]);
    expect(result.reported).toEqual([listError]);
    expect(result.ran).toEqual(["deleteSandbox", "close"]);
  });

  test("reports a failed delete of a listed snapshot and still deletes the others", async () => {
    const lost = Promise.withResolvers<{ snapshotId: string }>();
    const deleteError = new Error("delete failed");
    const result = await runLifecycle({
      request: () => lost.promise,
      pages: {
        "": { snapshots: [mine("one"), mine("two")], nextPageToken: "" },
      },
      removeError: (id) => (id === "one" ? deleteError : undefined),
    });
    expect(result.removed).toEqual(["one", "two"]);
    expect(result.reported).toEqual([deleteError]);
  });

  test("lists the snapshots when the create call ends with a transient code", async () => {
    const result = await runLifecycle({
      request: () =>
        Promise.reject(new ConnectError("unavailable", Code.Unavailable)),
      pages: { "": { snapshots: [mine("committed")], nextPageToken: "" } },
    });
    expect((result.outcome as ConnectError).code).toBe(Code.Unavailable);
    expect(result.removed).toEqual(["committed"]);
  });

  test("deletes only the known ID when the reply arrived before the abort", async () => {
    const result = await runLifecycle({
      // The reply carries the ID, and the deadline passes during polling.
      request: async () => ({ snapshotId: "known" }),
      pollState: SnapshotState.CREATING,
      pages: { "": { snapshots: [mine("other of mine")], nextPageToken: "" } },
    });
    expect(result.outcome).toEqual(new Error("fixture body deadline exceeded"));
    expect(result.snapshot.snapshotId()).toBe("known");
    expect(result.listed).toEqual([]);
    expect(result.removed).toEqual(["known"]);
    expect(result.reported).toEqual([]);
    expect(result.ran).toEqual(["deleteSandbox", "close"]);
  });

  test("deletes nothing after a definite rejection of the create", async () => {
    const rejection = new ConnectError("bad request", Code.InvalidArgument);
    const result = await runLifecycle({
      request: () => Promise.reject(rejection),
      pages: { "": { snapshots: [mine("unrelated")], nextPageToken: "" } },
    });
    expect(result.outcome).toBe(rejection);
    expect(result.listed).toEqual([]);
    expect(result.removed).toEqual([]);
    expect(result.reported).toEqual([]);
    expect(result.ran).toEqual(["deleteSandbox", "close"]);
  });

  test("deletes nothing when the create never started", async () => {
    const bodyError = new Error("startup failed");
    const request = rs.fn(async () => ({ snapshotId: "never" }));
    const result = await runLifecycle({
      request,
      pages: { "": { snapshots: [mine("unrelated")], nextPageToken: "" } },
      bodyError,
    });
    expect(result.outcome).toBe(bodyError);
    expect(request).not.toHaveBeenCalled();
    expect(result.listed).toEqual([]);
    expect(result.removed).toEqual([]);
    expect(result.reported).toEqual([]);
  });
});

/** Runs the fixture create of a relay-only client with the given credential. */
function fixtureCreate(h: Harness, credential: Credential) {
  const requests = new RequestCounter(h.api.fetch);
  const client = new OwnSandClient({
    origin: h.api.origin,
    fetch: requests.fetch,
    clock: h.clock,
    env: {},
    organizationId: ORG,
    webrtc: false,
    ...credential,
  });
  const lookup = rs.fn(async () => ({ sandboxId: SANDBOX }));
  const remove = rs.fn(async (_sandboxId: string) => {});
  const onRequest = rs.fn();
  const reported: unknown[] = [];
  const run = () =>
    h.clock.run(
      createSandboxWithinBudget({
        create: (signal, capture) =>
          client.createSandbox({
            source: { baseImage: BaseImage.LINUX },
            resources: { vcpuCount: 1, memoryMib: 512, diskGib: 1 },
            idleTtl: 30 * 60_000,
            signal,
            onCreateRequest: (request) => {
              onRequest(request);
              capture(request);
            },
          }),
        createSent: () =>
          requests.count(`/${SandboxService.typeName}/CreateSandbox`) > 0,
        lookup,
        remove,
        lookupBudgetMs: CLEANUP_STEP_TIMEOUT_MS,
        deleteBudgetMs: CLEANUP_STEP_TIMEOUT_MS,
        clock: h.clock,
        onCleanupError: (error) => reported.push(error),
      }).then(
        () => {
          throw new Error("the create succeeded");
        },
        (error: unknown) => error,
      ),
    );
  return { run, lookup, remove, onRequest, reported };
}

describe("createSandboxWithinBudget", () => {
  test.each<[string, Credential]>([
    [
      "a throwing access token callback",
      {
        accessToken: () => {
          throw new Error("token source unavailable");
        },
      },
    ],
    ["an API key that no bearer header holds", { apiKey: "osk\ninvalid" }],
  ])(
    "runs no recovery when %s fails the create before it is sent",
    async (_name, credential) => {
      const h = setup();
      const fixture = fixtureCreate(h, credential);

      const failure = await fixture.run();

      expect(fixture.onRequest).toHaveBeenCalledOnce();
      expect(failure).toBeInstanceOf(ConnectError);
      expect((failure as ConnectError).cause).toBeInstanceOf(
        OwnSandCredentialError,
      );
      expect(h.api.calls).toHaveLength(0);
      expect(fixture.lookup).not.toHaveBeenCalled();
      expect(fixture.remove).not.toHaveBeenCalled();
      expect(fixture.reported).toEqual([]);
    },
  );

  test("recovers a create that was sent and lost", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => {
      throw new ConnectError("lost", Code.Unavailable);
    });
    const fixture = fixtureCreate(h, { apiKey: API_KEY });

    const failure = await fixture.run();

    expect(failure).toBeInstanceOf(ConnectError);
    expect((failure as ConnectError).code).toBe(Code.Unavailable);
    expect(fixture.lookup).toHaveBeenCalledOnce();
    expect(fixture.remove).toHaveBeenCalledOnce();
    expect(fixture.remove.mock.calls[0]?.[0]).toBe(SANDBOX);
    expect(fixture.reported).toEqual([]);
  });

  test("recovers a sent create whose retry fails on the credential", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => {
      throw new ConnectError("lost", Code.Unavailable);
    });
    let calls = 0;
    const fixture = fixtureCreate(h, {
      accessToken: () => {
        if (calls++ > 0) throw new Error("token source unavailable");
        return API_KEY;
      },
    });

    const failure = await fixture.run();

    expect((failure as ConnectError).cause).toBeInstanceOf(
      OwnSandCredentialError,
    );
    expect(h.api.calls).toHaveLength(1);
    expect(fixture.lookup).toHaveBeenCalledOnce();
    expect(fixture.remove).toHaveBeenCalledOnce();
  });
});
