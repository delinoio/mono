// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  createClient,
  createConnectRouter,
  createHandlerContext,
  createRouterTransport,
  type ServiceImpl,
} from "@connectrpc/connect";
import * as actualConnect from "@connectrpc/connect" with {
  rstest: "importActual",
};
import {
  AuditAction,
  AuditService,
  AuditTargetKind,
} from "@delino/sandrun-protos/v1/audit_pb";
import {
  RequestEndReason,
  RequestState,
  RunnerEndReason,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  CancelRequestRequestSchema,
  GetRunnerRequestSchema,
  WatchQueueRequestSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_USER,
  type MockTransportOptions,
} from "./mock-api.ts";

rs.mock(import("@connectrpc/connect"), () => ({
  ...actualConnect,
  createRouterTransport: rs.fn(actualConnect.createRouterTransport),
}));

beforeEach(() => {
  rs.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout"] });
});

afterEach(() => {
  rs.useRealTimers();
});

function openWatch(organizationId: string, options?: MockTransportOptions) {
  const transport = createMockTransport(options);
  const register = rs.mocked(createRouterTransport).mock.lastCall?.[0];
  if (!register) throw new Error("Expected mock route registration");
  const router = createConnectRouter();
  const service = rs.spyOn(router, "service");
  register(router);
  const work = service.mock.calls.find(
    ([desc]) => desc === WorkService,
  )?.[1] as ServiceImpl<typeof WorkService> | undefined;
  if (!work) throw new Error("Expected the mock work service");

  // Read the handler directly so transport shutdown cannot mask a leak.
  const context = createHandlerContext({
    service: WorkService,
    method: WorkService.method.watchQueue,
    protocolName: "connect",
    requestMethod: "POST",
    url: "https://in-memory",
  });
  const add = rs.spyOn(context.signal, "addEventListener");
  const remove = rs.spyOn(context.signal, "removeEventListener");
  return {
    context,
    transport,
    work: createClient(WorkService, transport),
    audit: createClient(AuditService, transport),
    getStoredRunner: async (runnerId: string) => {
      const { runner } = await work.getRunner(
        create(GetRunnerRequestSchema, { organizationId, runnerId }),
        context,
      );
      if (!runner) throw new Error("Expected a stored runner");
      return runner;
    },
    stream: work
      .watchQueue(create(WatchQueueRequestSchema, { organizationId }), context)
      [Symbol.asyncIterator](),
    // Open a further stream of the same mock, with its own handler context.
    openAnother: () => {
      const another = createHandlerContext({
        service: WorkService,
        method: WorkService.method.watchQueue,
        protocolName: "connect",
        requestMethod: "POST",
        url: "https://in-memory",
      });
      return {
        context: another,
        stream: work
          .watchQueue(
            create(WatchQueueRequestSchema, { organizationId }),
            another,
          )
          [Symbol.asyncIterator](),
      };
    },
    cancelRequest: (requestId: string) =>
      work.cancelRequest(
        create(CancelRequestRequestSchema, { organizationId, requestId }),
        context,
      ),
    pendingAbortListeners: () =>
      add.mock.calls.filter(
        ([type, listener]) =>
          type === "abort" &&
          !remove.mock.calls.some(
            ([removedType, removedListener]) =>
              removedType === type && removedListener === listener,
          ),
      ).length,
  };
}

async function readSnapshot(stream: ReturnType<typeof openWatch>["stream"]) {
  const events = [];
  for (;;) {
    const { value, done } = await stream.next();
    if (done) throw new Error("Expected a complete snapshot");
    if (value.event?.case === "snapshotComplete") return events;
    events.push(value.event);
  }
}

test("captures requests and runners before yielding the initial snapshot", async () => {
  const organizationId = MOCK_IDS.acme;
  const request = { organizationId, requestId: MOCK_IDS.queuedAgent };
  const runner = { organizationId, runnerId: MOCK_IDS.warmRunner };
  const { stream, work } = openWatch(organizationId);
  const originalRequest = structuredClone(
    (await work.getRequest(request)).request,
  );
  const originalRunner = structuredClone((await work.getRunner(runner)).runner);

  try {
    await expect(stream.next()).resolves.toMatchObject({
      done: false,
      value: {
        event: {
          case: "request",
          value: { requestId: MOCK_IDS.queuedJob, state: RequestState.QUEUED },
        },
      },
    });

    await work.cancelRequest(request);
    await work.deleteRunner(runner);

    expect(await readSnapshot(stream)).toEqual([
      { case: "request", value: originalRequest },
      {
        case: "request",
        value: expect.objectContaining({ requestId: MOCK_IDS.queuedDev }),
      },
      {
        case: "request",
        value: expect.objectContaining({ requestId: MOCK_IDS.runningJob }),
      },
      {
        case: "runner",
        value: expect.objectContaining({ runnerId: MOCK_IDS.busyRunner }),
      },
      { case: "runner", value: originalRunner },
    ]);
    await expect(stream.next()).resolves.toMatchObject({
      done: false,
      value: {
        event: {
          case: "request",
          value: { requestId: request.requestId, state: RequestState.CANCELED },
        },
      },
    });
    await expect(stream.next()).resolves.toMatchObject({
      done: false,
      value: {
        event: {
          case: "runner",
          value: { runnerId: runner.runnerId, state: RunnerState.DELETED },
        },
      },
    });
  } finally {
    await stream.return?.();
  }
});

test.each([RunnerState.DELETED, RunnerState.DELETING, RunnerState.FAILED])(
  "deleting a runner in state %s preserves history and publishes no update",
  async (state) => {
    const organizationId = MOCK_IDS.acme;
    const runnerId = MOCK_IDS.deletedRunner;
    const request = { organizationId, runnerId };
    const { work, audit, stream, getStoredRunner } = openWatch(organizationId);
    if (state !== RunnerState.DELETED) {
      // Set up states that the default mock does not seed.
      const runner = await getStoredRunner(runnerId);
      runner.state = state;
    }
    const { runner: before } = await work.getRunner(request);
    expect(before).toMatchObject({
      state,
      endReason: RunnerEndReason.WORK_DONE,
      endedAt: expect.any(Object),
    });
    const history = await audit.listAuditEvents({ organizationId });
    await readSnapshot(stream);

    try {
      expect((await work.deleteRunner(request)).runner).toEqual(before);
      expect((await work.getRunner(request)).runner).toEqual(before);
      expect(await audit.listAuditEvents({ organizationId })).toEqual(history);

      const next = stream.next();
      rs.advanceTimersByTime(10_000);
      await expect(next).resolves.toMatchObject({
        value: { event: { case: "keepalive" } },
      });
    } finally {
      await stream.return?.();
    }
  },
);

const organizationId = MOCK_IDS.acme;

test("profile deletion ends unbound runners and publishes their cleanup", async () => {
  const now = Date.UTC(2026, 0, 1);
  rs.setSystemTime(now);
  const runnerProfileId = MOCK_IDS.linuxProfile;
  const requestId = "bound-profile-request";
  const boundRunnerId = "bound-preparing-runner";
  const otherRunnerId = "other-profile-runner";
  const { transport, work, stream } = openWatch(organizationId, {
    workFixtures: [
      {
        organizationId,
        requests: [
          {
            requestId,
            runnerId: boundRunnerId,
            runnerProfileId,
            state: RequestState.STARTING,
          },
        ],
        runners: [
          {
            runnerId: "creating-runner",
            runnerProfileId,
            state: RunnerState.CREATING,
          },
          {
            runnerId: "preparing-runner",
            runnerProfileId,
            state: RunnerState.PREPARING,
          },
          {
            runnerId: "waiting-runner",
            runnerProfileId,
            state: RunnerState.WAITING_FOR_WORK,
          },
          {
            runnerId: boundRunnerId,
            runnerProfileId,
            state: RunnerState.PREPARING,
            requestId,
          },
          {
            runnerId: otherRunnerId,
            runnerProfileId: MOCK_IDS.codexProfile,
            state: RunnerState.PREPARING,
          },
        ],
      },
    ],
  });
  const profiles = createClient(RunnerProfileService, transport);
  const cleanupIds = [
    MOCK_IDS.warmRunner,
    "creating-runner",
    "preparing-runner",
    "waiting-runner",
  ];
  const { runners: before } = structuredClone(
    await work.listRunners({ organizationId }),
  );
  const { request: boundBefore } = structuredClone(
    await work.getRequest({ organizationId, requestId }),
  );

  try {
    await readSnapshot(stream);
    await profiles.deleteRunnerProfile({ organizationId, runnerProfileId });

    expect((await work.listRunners({ organizationId })).runners).toEqual(
      before.filter((runner) => !cleanupIds.includes(runner.runnerId)),
    );
    expect(
      (await work.getRequest({ organizationId, requestId })).request,
    ).toEqual(boundBefore);
    const { runners } = await work.listRunners({
      organizationId,
      runnerProfileId,
      states: [RunnerState.DELETED],
    });
    const cleaned = runners.filter((runner) =>
      cleanupIds.includes(runner.runnerId),
    );
    expect(cleaned.map((runner) => runner.runnerId)).toEqual(cleanupIds);
    for (const runner of cleaned) {
      expect(runner).toMatchObject({
        endReason: RunnerEndReason.CLEAN_UP,
        endedAt: timestampFromMs(now),
      });
    }
    await expect(stream.next()).resolves.toMatchObject({
      value: {
        event: {
          case: "request",
          value: {
            requestId: MOCK_IDS.queuedJob,
            endReason: RequestEndReason.PROFILE_DELETED,
          },
        },
      },
    });
    for (const runner of cleaned) {
      await expect(stream.next()).resolves.toMatchObject({
        value: { event: { case: "runner", value: runner } },
      });
    }
    const next = stream.next();
    rs.advanceTimersByTime(10_000);
    await expect(next).resolves.toMatchObject({
      value: { event: { case: "keepalive" } },
    });
  } finally {
    await stream.return?.();
  }
});

const terminalRequestId = "terminal-agent-request";
const terminalRunnerId = "runner-with-terminal-request";
const terminalFixture: MockTransportOptions = {
  workFixtures: [
    {
      organizationId,
      requests: [
        {
          requestId: terminalRequestId,
          runnerId: terminalRunnerId,
          kind: WorkloadKind.AGENT_SESSION,
          state: RequestState.CANCELED,
          endReason: RequestEndReason.CANCELED_BY_USER,
          endedAt: timestampFromMs(Date.UTC(2025, 0, 1)),
        },
      ],
      runners: [
        {
          runnerId: terminalRunnerId,
          requestId: terminalRequestId,
          kind: WorkloadKind.AGENT_SESSION,
          state: RunnerState.BUSY,
        },
      ],
    },
  ],
};

test.each([
  { label: "a warm runner", runnerId: MOCK_IDS.warmRunner },
  {
    label: "a GitHub runner",
    runnerId: MOCK_IDS.busyRunner,
    requestId: MOCK_IDS.runningJob,
  },
  {
    label: "a runner bound to a terminal request",
    runnerId: terminalRunnerId,
    requestId: terminalRequestId,
    options: terminalFixture,
  },
])(
  "deleting $label records one runner update and one audit event across retries",
  async ({ runnerId, requestId, options }) => {
    const firstDeletionTime = Date.UTC(2026, 0, 1);
    rs.setSystemTime(firstDeletionTime);

    const request = { organizationId, runnerId };
    const { work, audit, stream } = openWatch(organizationId, options);
    const readRequest = async () =>
      requestId
        ? (await work.getRequest({ organizationId, requestId })).request
        : undefined;
    const before = structuredClone(await readRequest());
    const history = await audit.listAuditEvents({ organizationId });
    await readSnapshot(stream);

    try {
      const deleted = await work.deleteRunner(request);
      expect(deleted.runner).toMatchObject({
        runnerId,
        state: RunnerState.DELETED,
        endReason: RunnerEndReason.DELETED_BY_USER,
        endedAt: timestampFromMs(firstDeletionTime),
      });
      const update = stream.next();
      rs.advanceTimersByTime(10_000);
      await expect(update).resolves.toMatchObject({
        value: { event: { case: "runner", value: deleted.runner } },
      });

      expect(await readRequest()).toEqual(before);
      expect(await work.deleteRunner(request)).toEqual(deleted);
      expect((await work.getRunner(request)).runner).toEqual(deleted.runner);
      const { events } = await audit.listAuditEvents({ organizationId });
      expect(events[0]).toMatchObject({
        action: AuditAction.RUNNER_DELETED,
        targetKind: AuditTargetKind.RUNNER,
        targetId: runnerId,
      });
      expect(events.slice(1)).toEqual(history.events);

      const next = stream.next();
      rs.advanceTimersByTime(10_000);
      await expect(next).resolves.toMatchObject({
        value: { event: { case: "keepalive" } },
      });
    } finally {
      await stream.return?.();
    }
  },
);

test.each([
  {
    label: "running dev session",
    kind: WorkloadKind.DEV_SESSION,
    requestState: RequestState.RUNNING,
    runnerState: RunnerState.BUSY,
    endState: RequestState.ENDED,
    endReason: RequestEndReason.SESSION_DELETED,
  },
  {
    label: "starting agent session",
    kind: WorkloadKind.AGENT_SESSION,
    requestState: RequestState.STARTING,
    runnerState: RunnerState.PREPARING,
    endState: RequestState.FAILED,
    endReason: RequestEndReason.RUNNER_LOST,
  },
])(
  "deleting the runner for a $label ends the request exactly once",
  async ({ kind, requestState, runnerState, endState, endReason }) => {
    const organizationId = MOCK_IDS.acme;
    const requestId = "bound-request";
    const runnerId = "bound-runner";
    const now = Date.UTC(2026, 0, 1);
    const endedAt = timestampFromMs(now);
    rs.setSystemTime(now);
    const { transport, work, audit, stream } = openWatch(organizationId, {
      workFixtures: [
        {
          organizationId,
          requests: [{ requestId, runnerId, kind, state: requestState }],
          runners: [{ runnerId, requestId, kind, state: runnerState }],
          devSessions:
            kind === WorkloadKind.DEV_SESSION
              ? [
                  {
                    devSessionId: requestId,
                    runnerId,
                    ownerUserId: MOCK_USER,
                    state: requestState,
                  },
                ]
              : [],
        },
      ],
    });
    const deletion = { organizationId, runnerId };
    const request = { organizationId, requestId };
    const list = { organizationId };
    const history = { organizationId, includeEnded: true };
    const auditsBefore = await audit.listAuditEvents(list);
    const eventsMatch = (event: unknown) =>
      expect.objectContaining({ case: "request", value: event });
    const endedRequest = { requestId, state: endState, endReason, endedAt };

    try {
      expect(await readSnapshot(stream)).toContainEqual(
        eventsMatch(
          expect.objectContaining({ requestId, state: requestState }),
        ),
      );
      const deleted = await work.deleteRunner(deletion);
      expect(deleted.runner).toMatchObject({
        runnerId,
        state: RunnerState.DELETED,
        endReason: RunnerEndReason.DELETED_BY_USER,
      });
      const firstUpdate = await stream.next();
      const secondUpdate = stream.next();
      rs.advanceTimersByTime(10_000);
      const updates = [
        firstUpdate.value?.event,
        (await secondUpdate).value?.event,
      ];
      expect(updates).toEqual(
        expect.arrayContaining([
          eventsMatch(expect.objectContaining(endedRequest)),
          { case: "runner", value: deleted.runner },
        ]),
      );

      expect((await work.getRequest(request)).request).toMatchObject(
        endedRequest,
      );
      expect(
        (await work.listRequests(list)).requests.map((r) => r.requestId),
      ).not.toContain(requestId);
      expect((await work.listRequests(history)).requests).toContainEqual(
        expect.objectContaining(endedRequest),
      );

      if (kind === WorkloadKind.DEV_SESSION) {
        const sessions = createClient(DevSessionService, transport);
        const session = {
          devSessionId: requestId,
          state: endState,
          endReason,
          endedAt,
        };
        expect(
          (
            await sessions.getDevSession({
              organizationId,
              devSessionId: requestId,
            })
          ).devSession,
        ).toMatchObject(session);
        expect(
          (await sessions.listDevSessions(list)).devSessions.map(
            (s) => s.devSessionId,
          ),
        ).not.toContain(requestId);
        expect(
          (await sessions.listDevSessions(history)).devSessions,
        ).toContainEqual(expect.objectContaining(session));
      }

      const fresh = work.watchQueue(list)[Symbol.asyncIterator]();
      try {
        expect(await readSnapshot(fresh)).not.toContainEqual(
          eventsMatch(expect.objectContaining({ requestId })),
        );
      } finally {
        await fresh.return?.();
      }

      const auditsAfter = await audit.listAuditEvents(list);
      const [newAudit, ...olderAudits] = auditsAfter.events;
      expect(newAudit).toMatchObject({
        action: AuditAction.RUNNER_DELETED,
        targetKind: AuditTargetKind.RUNNER,
        targetId: runnerId,
      });
      expect(olderAudits).toEqual(auditsBefore.events);

      rs.setSystemTime(now + 1_000);
      expect(await work.deleteRunner(deletion)).toEqual(deleted);
      expect((await work.getRequest(request)).request).toMatchObject(
        endedRequest,
      );
      expect(await audit.listAuditEvents(list)).toEqual(auditsAfter);
      const next = stream.next();
      rs.advanceTimersByTime(10_000);
      await expect(next).resolves.toMatchObject({
        value: { event: { case: "keepalive" } },
      });
    } finally {
      await stream.return?.();
    }
  },
);

test("releases each wait after a keepalive or queue event", async () => {
  const { stream, cancelRequest, pendingAbortListeners } = openWatch(
    MOCK_IDS.acme,
  );
  const snapshot: string[] = [];
  for (;;) {
    const { value, done } = await stream.next();
    if (done) throw new Error("Expected a complete snapshot");
    if (value.event?.case === "snapshotComplete") break;
    snapshot.push(value.event?.case ?? "");
  }
  expect(snapshot).toEqual([
    "request",
    "request",
    "request",
    "request",
    "runner",
    "runner",
  ]);

  for (const requestId of [MOCK_IDS.queuedJob, MOCK_IDS.queuedAgent]) {
    const idle = stream.next();
    expect(pendingAbortListeners()).toBe(1);
    expect(rs.getTimerCount()).toBe(1);
    rs.advanceTimersByTime(10_000);
    await expect(idle).resolves.toMatchObject({
      done: false,
      value: { event: { case: "keepalive" } },
    });
    expect(pendingAbortListeners()).toBe(0);
    expect(rs.getTimerCount()).toBe(0);

    const nextEvent = stream.next();
    expect(pendingAbortListeners()).toBe(1);
    await cancelRequest(requestId);
    await expect(nextEvent).resolves.toMatchObject({
      done: false,
      value: {
        event: {
          case: "request",
          value: { requestId, state: RequestState.CANCELED },
        },
      },
    });
    expect(pendingAbortListeners()).toBe(0);
    expect(rs.getTimerCount()).toBe(0);
  }
  await stream.return?.();
});

test.each([false, true])(
  "cleans up the watcher on abort (before the idle read: %s)",
  async (abortBeforeRead) => {
    const { stream, context, pendingAbortListeners } = openWatch(
      MOCK_IDS.globex,
    );
    const registerWatchers = rs.spyOn(Map.prototype, "set");
    const snapshot = stream.next();
    const registration = registerWatchers.mock.calls.find(
      ([organizationId]) => organizationId === MOCK_IDS.globex,
    );
    registerWatchers.mockRestore();
    const watcherSet = registration?.[1] as Set<unknown> | undefined;
    await expect(snapshot).resolves.toMatchObject({
      done: false,
      value: { event: { case: "snapshotComplete" } },
    });
    expect(watcherSet?.size).toBe(1);

    if (abortBeforeRead) context.abort();
    const idle = stream.next();
    expect(pendingAbortListeners()).toBe(abortBeforeRead ? 0 : 1);
    expect(rs.getTimerCount()).toBe(abortBeforeRead ? 0 : 1);
    if (!abortBeforeRead) context.abort();

    await expect(idle).resolves.toMatchObject({ done: true });
    expect(pendingAbortListeners()).toBe(0);
    expect(rs.getTimerCount()).toBe(0);
    expect(watcherSet?.size).toBe(0);
  },
);

test("releases the last wait on a configured clean end", async () => {
  const { stream, context, pendingAbortListeners } = openWatch(
    MOCK_IDS.globex,
    {
      watchQueueEndsAfterMs: 20,
    },
  );
  await expect(stream.next()).resolves.toMatchObject({
    done: false,
    value: { event: { case: "snapshotComplete" } },
  });
  const end = stream.next();
  expect(pendingAbortListeners()).toBe(1);
  expect(rs.getTimerCount()).toBe(1);
  rs.advanceTimersByTime(20);
  await expect(end).resolves.toMatchObject({ done: true });
  expect(context.signal.aborted).toBe(false);
  expect(pendingAbortListeners()).toBe(0);
  expect(rs.getTimerCount()).toBe(0);
});

// Buffer two queue events behind the snapshot, read the first one (which
// starts the rotation clock), and report what the next read returns after
// `advanceMs` of the 20 ms rotation period.
async function readSecondBufferedEvent(advanceMs: number) {
  const { stream, cancelRequest, context, pendingAbortListeners } = openWatch(
    MOCK_IDS.acme,
    { watchQueueEndsAfterMs: 20 },
  );
  await readSnapshot(stream);
  await cancelRequest(MOCK_IDS.queuedJob);
  await cancelRequest(MOCK_IDS.queuedAgent);
  await expect(stream.next()).resolves.toMatchObject({
    done: false,
    value: {
      event: {
        case: "request",
        value: {
          requestId: MOCK_IDS.queuedJob,
          state: RequestState.CANCELED,
        },
      },
    },
  });
  rs.advanceTimersByTime(advanceMs);
  const second = await stream.next();
  expect(context.signal.aborted).toBe(false);
  expect(pendingAbortListeners()).toBe(0);
  expect(rs.getTimerCount()).toBe(0);
  return second;
}

test("delivers a buffered event that is read before the rotation deadline", async () => {
  await expect(readSecondBufferedEvent(19)).resolves.toMatchObject({
    done: false,
    value: {
      event: {
        case: "request",
        value: {
          requestId: MOCK_IDS.queuedAgent,
          state: RequestState.CANCELED,
        },
      },
    },
  });
});

test("ends cleanly at the rotation deadline without delivering a buffered event", async () => {
  await expect(readSecondBufferedEvent(20)).resolves.toMatchObject({
    done: true,
  });
});

// Capture the mock's organization-to-watchers map. The mock registers it with
// `Map.prototype.set` when a stream opens, so spy on that call and keep the
// receiver of every call that stores a Set of watchers.
function captureWatcherMaps() {
  const maps = new Set<Map<unknown, unknown>>();
  const original = Map.prototype.set;
  const spy = rs.spyOn(Map.prototype, "set").mockImplementation(function (
    this: Map<unknown, unknown>,
    key,
    value,
  ) {
    if (value instanceof Set && typeof key === "string") maps.add(this);
    return original.call(this, key, value);
  });
  return {
    maps,
    stop: () => spy.mockRestore(),
  };
}

test("releases the organization bucket when its last watcher ends", async () => {
  const { stream, context } = openWatch(MOCK_IDS.globex);
  const capture = captureWatcherMaps();
  const snapshot = stream.next();
  capture.stop();
  await expect(snapshot).resolves.toMatchObject({
    done: false,
    value: { event: { case: "snapshotComplete" } },
  });
  const [watchers] = [...capture.maps];
  expect(capture.maps.size).toBe(1);
  expect(watchers?.has(MOCK_IDS.globex)).toBe(true);

  const idle = stream.next();
  context.abort();
  await expect(idle).resolves.toMatchObject({ done: true });
  expect(watchers?.has(MOCK_IDS.globex)).toBe(false);
  expect(watchers?.size).toBe(0);
});

test("keeps the organization bucket until the last of several watchers ends", async () => {
  const organizationId = MOCK_IDS.acme;
  const first = openWatch(organizationId);
  const second = first.openAnother();
  const capture = captureWatcherMaps();
  const firstSnapshot = readSnapshot(first.stream);
  const secondSnapshot = readSnapshot(second.stream);
  capture.stop();
  await firstSnapshot;
  await secondSnapshot;
  expect(capture.maps.size).toBe(1);
  const [watchers] = [...capture.maps];
  const bucket = () => watchers?.get(organizationId) as Set<unknown>;
  expect(bucket().size).toBe(2);

  const firstEnd = first.stream.next();
  first.context.abort();
  await expect(firstEnd).resolves.toMatchObject({ done: true });
  expect(bucket().size).toBe(1);

  // The remaining watcher still receives the updates published for the
  // organization, and releases the bucket when it ends.
  const update = second.stream.next();
  await first.cancelRequest(MOCK_IDS.queuedJob);
  await expect(update).resolves.toMatchObject({
    done: false,
    value: {
      event: {
        case: "request",
        value: {
          requestId: MOCK_IDS.queuedJob,
          state: RequestState.CANCELED,
        },
      },
    },
  });
  const secondEnd = second.stream.next();
  second.context.abort();
  await expect(secondEnd).resolves.toMatchObject({ done: true });
  expect(watchers?.has(organizationId)).toBe(false);
});

test("releases the bucket of a deleted organization, whichever UUID case the watch used", async () => {
  const transport = createMockTransport();
  const organizations = createClient(OrganizationService, transport);
  const { organization } = await organizations.createOrganization({
    name: "Scratch",
  });
  const canonicalId = organization!.organizationId;
  const capture = captureWatcherMaps();
  const context = createHandlerContext({
    service: WorkService,
    method: WorkService.method.watchQueue,
    protocolName: "connect",
    requestMethod: "POST",
    url: "https://in-memory",
  });
  const work = createClient(WorkService, transport);
  const stream = work
    .watchQueue(
      create(WatchQueueRequestSchema, {
        organizationId: canonicalId.toUpperCase(),
      }),
      { signal: context.signal },
    )
    [Symbol.asyncIterator]();
  await expect(stream.next()).resolves.toMatchObject({
    done: false,
    value: { event: { case: "snapshotComplete" } },
  });
  capture.stop();
  const [watchers] = [...capture.maps];
  expect(watchers?.has(canonicalId)).toBe(true);
  expect(watchers?.has(canonicalId.toUpperCase())).toBe(false);

  const end = stream.next();
  await organizations.deleteOrganization({ organizationId: canonicalId });
  await expect(end).rejects.toMatchObject({ code: Code.NotFound });
  expect(watchers?.has(canonicalId)).toBe(false);
  expect(watchers?.size).toBe(0);
});
