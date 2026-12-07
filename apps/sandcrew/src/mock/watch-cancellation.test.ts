// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  Code,
  createClient,
  createHandlerContext,
  createRouterTransport,
  type ServiceImpl,
} from "@connectrpc/connect";
import * as actualConnect from "@connectrpc/connect" with {
  rstest: "importActual",
};
import {
  AgentVendor,
  PermissionMode,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  ListSessionsRequestSchema,
  ResumeSessionRequestSchema,
  SessionService,
  WatchSessionRequestSchema,
  WatchSessionsRequestSchema,
} from "@delino/sandcrew-protos/v1/session_pb";
import { expect, rs, test } from "@rstest/core";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

rs.mock(import("@connectrpc/connect"), () => ({
  ...actualConnect,
  createRouterTransport: rs.fn(actualConnect.createRouterTransport),
}));

const organization = { organizationId: MOCK_IDS.acme };
const session = { ...organization, sessionId: MOCK_IDS.activeSession };
// These tests change the permission mode only to produce transcript events and
// session updates. They stay on ASK: a switch to AUTO_APPROVE would also
// answer the seeded open permission request and add its events to the stream.
type WatchMethod = "watchSession" | "watchSessions";

function createSessionFixture(
  agentStepMs?: number,
  options: Parameters<typeof createMockTransport>[0] = {},
) {
  const client = createClient(
    SessionService,
    createMockTransport({ agentStepMs, ...options }),
  );
  const register = rs.mocked(createRouterTransport).mock.lastCall?.[0];
  if (!register) throw new Error("Expected mock route registration");
  const router = actualConnect.createConnectRouter();
  const registerService = rs.spyOn(router, "service");
  register(router);
  const service = registerService.mock.calls.find(
    ([desc]) => desc === SessionService,
  )?.[1] as ServiceImpl<typeof SessionService> | undefined;
  if (!service) throw new Error("Expected the mock session service");
  // The seeded waiting session already holds its idle pause timer. A test that
  // counts timers to prove that a watch released its own compares against it.
  const seededTimers = rs.isFakeTimers() ? rs.getTimerCount() : 0;
  return { client, service, seededTimers };
}

async function tailSequence(
  client: ReturnType<typeof createSessionFixture>["client"],
) {
  const { events } = await client.listSessionEvents(session);
  return events.at(-1)?.sequence ?? 0n;
}

function openWatch(
  method: WatchMethod,
  afterSequence = 0n,
  { client, service } = createSessionFixture(),
  target = session,
) {
  // Read the handler directly so transport shutdown cannot mask a leak.
  const context = createHandlerContext({
    service: SessionService,
    method: SessionService.method[method],
    protocolName: "connect",
    requestMethod: "POST",
    url: "https://in-memory",
  });
  const add = rs.spyOn(context.signal, "addEventListener");
  const remove = rs.spyOn(context.signal, "removeEventListener");
  const stream = (
    method === "watchSession"
      ? service.watchSession(
          create(WatchSessionRequestSchema, { ...target, afterSequence }),
          context,
        )
      : service.watchSessions(
          create(WatchSessionsRequestSchema, organization),
          context,
        )
  )[Symbol.asyncIterator]();

  return {
    stream,
    client,
    context,
    pendingAbortListeners: () =>
      add.mock.calls.filter(
        ([type, listener]) =>
          type === "abort" &&
          !remove.mock.calls.some(
            ([removedType, removed]) =>
              removedType === type && removed === listener,
          ),
      ).length,
  };
}

function startWatch(
  stream: ReturnType<typeof openWatch>["stream"],
  method: WatchMethod,
) {
  const subscriberName = method === "watchSession" ? "push" : "listener";
  let subscriberSet: Set<unknown> | undefined;
  const addToSet = Set.prototype.add;
  const add = rs.spyOn(Set.prototype, "add").mockImplementation(function (
    this: Set<unknown>,
    value: unknown,
  ) {
    if (typeof value === "function" && value.name === subscriberName) {
      subscriberSet = this;
    }
    return addToSet.call(this, value);
  });
  const initial = stream.next();
  add.mockRestore();
  expect(subscriberSet?.size).toBe(1);
  return { initial, subscriberSet };
}

test.each(["watchSession", "watchSessions"] as const)(
  "%s removes its subscriber and wait listener on idle abort",
  async (method) => {
    const { client, stream, context, pendingAbortListeners } =
      openWatch(method);
    const { events } = await client.listSessionEvents(session);
    const { initial, subscriberSet } = startWatch(stream, method);

    let marker = await initial;
    if (method === "watchSession") {
      for (const event of events) {
        expect(marker).toMatchObject({
          done: false,
          value: { event: { case: "transcriptEvent", value: event } },
        });
        marker = await stream.next();
      }
    }
    expect(marker.value?.event?.case).toBe(
      method === "watchSession" ? "caughtUp" : "keepalive",
    );

    const idle = stream.next();
    expect(pendingAbortListeners()).toBe(1);
    context.abort();
    await expect(idle).resolves.toMatchObject({ done: true });
    expect(pendingAbortListeners()).toBe(0);
    expect(subscriberSet?.size).toBe(0);
  },
);

test.each(["watchSession", "watchSessions"] as const)(
  "%s releases ordinary waits and stops between live deliveries",
  async (method) => {
    const fixture = createSessionFixture();
    const { client, stream, context, pendingAbortListeners } = openWatch(
      method,
      await tailSequence(fixture.client),
      fixture,
    );
    const { initial, subscriberSet } = startWatch(stream, method);
    await initial;

    for (const permissionMode of [PermissionMode.ASK, PermissionMode.ASK]) {
      const next = stream.next();
      expect(pendingAbortListeners()).toBe(1);
      const { session: changedSession } = await client.setSessionMode({
        ...session,
        mode: { case: "permissionMode", value: permissionMode },
      });
      if (method === "watchSession") {
        await expect(next).resolves.toMatchObject({
          done: false,
          value: {
            event: {
              case: "transcriptEvent",
              value: {
                event: { case: "modeChanged", value: { permissionMode } },
              },
            },
          },
        });
      }
      await expect(
        method === "watchSession" ? stream.next() : next,
      ).resolves.toMatchObject({
        done: false,
        value: { event: { case: "session", value: changedSession } },
      });
      expect(pendingAbortListeners()).toBe(0);
    }

    context.abort();
    await expect(stream.next()).resolves.toMatchObject({ done: true });
    expect(pendingAbortListeners()).toBe(0);
    expect(subscriberSet?.size).toBe(0);
  },
);

test.each(["watchSession", "watchSessions"] as const)(
  "%s stops with live events still buffered",
  async (method) => {
    const fixture = createSessionFixture();
    const { client, stream, context } = openWatch(
      method,
      await tailSequence(fixture.client),
      fixture,
    );
    await stream.next();
    for (const value of [PermissionMode.ASK, PermissionMode.ASK]) {
      await client.setSessionMode({
        ...session,
        mode: { case: "permissionMode", value },
      });
    }
    await expect(stream.next()).resolves.toMatchObject({
      done: false,
      value: {
        event: {
          case: method === "watchSession" ? "transcriptEvent" : "session",
        },
      },
    });

    context.abort();
    await expect(stream.next()).resolves.toMatchObject({ done: true });
  },
);

test("watchSession stops during transcript replay", async () => {
  const { stream, context } = openWatch("watchSession");
  await expect(stream.next()).resolves.toMatchObject({
    done: false,
    value: { event: { case: "transcriptEvent" } },
  });

  context.abort();
  await expect(stream.next()).resolves.toMatchObject({ done: true });
});

const releaseWatchEvent = "sandcrew:release-session-watch";

async function until(condition: () => boolean) {
  for (let attempt = 0; attempt < 200 && !condition(); attempt++) {
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
  expect(condition()).toBe(true);
}

test("watchSessions stops while waiting for the first list snapshot", async () => {
  const fixture = createSessionFixture(undefined, {
    sessionRefreshFixture: () => "snapshot-first",
  });
  const { stream, context, pendingAbortListeners } = openWatch(
    "watchSessions",
    0n,
    fixture,
  );
  const pending = stream.next();
  // The snapshot wait and the pre-registered release wait share the one
  // client-abort link of the rotation-aware wait signal.
  await until(() => pendingAbortListeners() === 1);

  context.abort();
  await expect(pending).resolves.toMatchObject({ done: true });
  expect(pendingAbortListeners()).toBe(0);
});

test("watchSessions removes the snapshot-first release listener on abort", async () => {
  const fixture = createSessionFixture(undefined, {
    sessionRefreshFixture: () => "snapshot-first",
  });
  const added = rs.spyOn(window, "addEventListener");
  const removed = rs.spyOn(window, "removeEventListener");
  const releaseCalls = (spy: typeof added) =>
    spy.mock.calls.filter(([type]) => String(type) === releaseWatchEvent);
  try {
    const { stream, context, pendingAbortListeners } = openWatch(
      "watchSessions",
      0n,
      fixture,
    );
    const pending = stream.next();
    const list = fixture.client.listSessions(organization);
    await until(() => releaseCalls(added).length === 1);
    expect(releaseCalls(removed)).toHaveLength(0);

    // The handler waits for the release event; abort without dispatching it.
    context.abort();
    await expect(pending).resolves.toMatchObject({ done: true });
    expect(releaseCalls(removed)).toHaveLength(1);
    expect(pendingAbortListeners()).toBe(0);
    void list.catch(() => {});
  } finally {
    added.mockRestore();
    removed.mockRestore();
  }
});

test.each(["snapshot-first", "watch-first", "creation-during-first-list"])(
  "watchSessions rotates at its deadline during the %s fixture wait",
  async (name) => {
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const added = rs.spyOn(window, "addEventListener");
    const removed = rs.spyOn(window, "removeEventListener");
    const releaseCalls = (spy: typeof added) =>
      spy.mock.calls.filter(([type]) => String(type) === releaseWatchEvent);
    try {
      const fixture = createSessionFixture(undefined, {
        sessionRefreshFixture: () => name,
        watchKeepaliveMs: keepaliveMs,
        watchRotationMs: rotationMs,
      });
      const { stream, context, pendingAbortListeners } = openWatch(
        "watchSessions",
        0n,
        fixture,
      );
      // No list snapshot ever arrives, so the fixture wait holds the watch.
      let settled: IteratorResult<unknown> | undefined;
      void stream.next().then((result) => {
        settled = result;
      });
      await rs.advanceTimersByTimeAsync(rotationMs - 1);
      expect(settled).toBeUndefined();

      // The deadline ends the watch without a late first frame.
      await rs.advanceTimersByTimeAsync(1);
      expect(settled).toMatchObject({ done: true });
      await expect(stream.next()).resolves.toMatchObject({ done: true });
      // Only the seeded session's 10-minute idle pause timer remains: the
      // 350 ms deadline falls long before it, so the watch's own timers are
      // gone while the seed's timer is still armed.
      expect(rs.getTimerCount()).toBe(fixture.seededTimers);
      expect(pendingAbortListeners()).toBe(0);
      // The release listener is gone although the client never aborted.
      expect(releaseCalls(removed)).toHaveLength(releaseCalls(added).length);
      context.abort();
    } finally {
      added.mockRestore();
      removed.mockRestore();
      rs.useRealTimers();
    }
  },
);

test("watchSessions keeps its original rotation deadline after a fixture wait is released", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    const fixture = createSessionFixture(undefined, {
      sessionRefreshFixture: () => "watch-first",
      // No keepalive falls before the deadline, so only rotation ends it.
      watchKeepaliveMs: rotationMs * 10,
      watchRotationMs: rotationMs,
    });
    const { stream, context } = openWatch("watchSessions", 0n, fixture);
    const first = stream.next();
    await rs.advanceTimersByTimeAsync(100);
    // Release the fixture wait well before the deadline.
    const list = fixture.client.listSessions(organization);
    await expect(first).resolves.toMatchObject({
      done: false,
      value: { event: { case: "keepalive" } },
    });
    let settled: IteratorResult<unknown> | undefined;
    void stream.next().then((result) => {
      settled = result;
    });
    // The deadline counts from the watch entry, not from the release.
    await rs.advanceTimersByTimeAsync(rotationMs - 100 - 1);
    expect(settled).toBeUndefined();
    await rs.advanceTimersByTimeAsync(1);
    expect(settled).toMatchObject({ done: true });
    expect(rs.getTimerCount()).toBe(0);

    window.dispatchEvent(new Event("sandcrew:release-session-snapshot"));
    await list;
    context.abort();
  } finally {
    rs.useRealTimers();
  }
});

test.each(["snapshot-first", "watch-first"])(
  "watchSessions still continues after the %s fixture signals arrive",
  async (name) => {
    const fixture = createSessionFixture(undefined, {
      sessionRefreshFixture: () => name,
    });
    const { stream, context } = openWatch("watchSessions", 0n, fixture);
    const pending = stream.next();
    const list = fixture.client.listSessions(organization);
    // Let both handlers reach their fixture waits before releasing them.
    await new Promise((resolve) => setTimeout(resolve, 50));
    window.dispatchEvent(
      new Event(
        name === "watch-first"
          ? "sandcrew:release-session-snapshot"
          : releaseWatchEvent,
      ),
    );
    await list;
    await expect(pending).resolves.toMatchObject({
      done: false,
      value: { event: { case: "keepalive" } },
    });
    context.abort();
  },
);

test.each(["snapshot-first", "watch-first"])(
  "only one concurrent watchSessions claims the %s fixture",
  async (name) => {
    const fixture = createSessionFixture(undefined, {
      sessionRefreshFixture: () => name,
    });
    const first = openWatch("watchSessions", 0n, fixture);
    const second = openWatch("watchSessions", 0n, fixture);
    const pendingFirst = first.stream.next();
    const pendingSecond = second.stream.next();
    const list = fixture.client.listSessions(organization);
    // Let both handlers reach their snapshot waits before releasing them.
    await new Promise((resolve) => setTimeout(resolve, 50));
    window.dispatchEvent(
      new Event(
        name === "watch-first"
          ? "sandcrew:release-session-snapshot"
          : releaseWatchEvent,
      ),
    );
    await list;
    // The second watcher used to throw NotFound after the first claimed the
    // fixture and removed the active session.
    await expect(pendingFirst).resolves.toMatchObject({
      done: false,
      value: { event: { case: "keepalive" } },
    });
    await expect(pendingSecond).resolves.toMatchObject({
      done: false,
      value: { event: { case: "keepalive" } },
    });
    first.context.abort();
    second.context.abort();
  },
);

test("an aborted watchSessions leaves the fixture to the next watcher", async () => {
  const fixture = createSessionFixture(undefined, {
    sessionRefreshFixture: () => "watch-first",
  });
  const aborted = openWatch("watchSessions", 0n, fixture);
  const survivor = openWatch("watchSessions", 0n, fixture);
  const pendingAborted = aborted.stream.next();
  const pendingSurvivor = survivor.stream.next();
  // Both handlers wait for the list snapshot; abort one before it exists.
  await new Promise((resolve) => setTimeout(resolve, 50));
  aborted.context.abort();
  await expect(pendingAborted).resolves.toMatchObject({ done: true });
  const list = fixture.client.listSessions(organization);
  // Let the list handler register its release wait before releasing it.
  await new Promise((resolve) => setTimeout(resolve, 50));
  window.dispatchEvent(new Event("sandcrew:release-session-snapshot"));
  await list;
  await expect(pendingSurvivor).resolves.toMatchObject({
    done: false,
    value: { event: { case: "keepalive" } },
  });
  // The survivor claimed the fixture, so the active session is gone.
  const { sessions } = await fixture.client.listSessions(organization);
  expect(
    sessions.some((item) => item.sessionId === MOCK_IDS.activeSession),
  ).toBe(false);
  survivor.context.abort();
});

const agentStepMs = 400;
const startupRequest = {
  ...organization,
  runnerProfileId: MOCK_IDS.linuxProfile,
  vendor: AgentVendor.CLAUDE_CODE,
  firstMessage: "Check startup",
};

test.each(["queued", "starting", "explicit resume", "message resume"] as const)(
  "stops mock activity when deleting during %s",
  async (phase) => {
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const fixture = createSessionFixture(agentStepMs);
    const { client } = fixture;
    const list = openWatch("watchSessions", 0n, fixture);
    let chat: ReturnType<typeof openWatch> | undefined;
    try {
      expect((await list.stream.next()).value?.event.case).toBe("keepalive");
      let target = { ...organization, sessionId: MOCK_IDS.pausedSession };
      let state = SessionState.RESUMING;
      if (phase === "queued" || phase === "starting") {
        const { session: created } = await client.createSession(startupRequest);
        if (!created) throw new Error("Expected a created session");
        target = { ...organization, sessionId: created.sessionId };
        state = SessionState.QUEUED;
        expect((await list.stream.next()).value?.event).toMatchObject({
          case: "session",
          value: { sessionId: target.sessionId, state },
        });
        if (phase === "starting") {
          await rs.advanceTimersByTimeAsync(agentStepMs);
          state = SessionState.STARTING;
        }
      } else if (phase === "explicit resume") {
        await client.resumeSession(target);
      } else {
        await client.sendMessage({ ...target, text: "Check resume" });
      }

      if (phase !== "queued") {
        expect((await list.stream.next()).value?.event).toMatchObject({
          case: "session",
          value: { sessionId: target.sessionId, state },
        });
      }
      const { events } = await client.listSessionEvents(target);
      chat = openWatch(
        "watchSession",
        events.at(-1)?.sequence ?? 0n,
        fixture,
        target,
      );
      expect((await chat.stream.next()).value?.event.case).toBe("caughtUp");

      await client.deleteSession(target);
      expect((await list.stream.next()).value?.event).toEqual({
        case: "sessionDeleted",
        value: expect.objectContaining({ sessionId: target.sessionId }),
      });
      const nextList = list.stream.next();
      // The deleted session's chat ends with the deleted-session result. The
      // organization list stays open and only sends its quiet-period keepalive.
      const chatEnded = expect(chat.stream.next()).rejects.toMatchObject({
        code: Code.NotFound,
      });
      await rs.runAllTimersAsync();
      await chatEnded;
      await expect(nextList).resolves.toMatchObject({
        done: false,
        value: { event: { case: "keepalive" } },
      });
      list.context.abort();
      chat.context.abort();
      await expect(list.stream.next()).resolves.toMatchObject({ done: true });
      await expect(chat.stream.next()).resolves.toMatchObject({ done: true });

      await expect(client.getSession(target)).rejects.toMatchObject({
        code: Code.NotFound,
      });
      await expect(client.listSessionEvents(target)).rejects.toMatchObject({
        code: Code.NotFound,
      });
      await expect(client.deleteSession(target)).rejects.toMatchObject({
        code: Code.NotFound,
      });
      const result = await client.listSessions(organization);
      expect(result.sessions.map(({ sessionId }) => sessionId)).not.toContain(
        target.sessionId,
      );
    } finally {
      list.context.abort();
      chat?.context.abort();
      rs.useRealTimers();
    }
  },
);

test("completes mock startup and both resume paths for retained sessions", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    const { client } = createSessionFixture(agentStepMs);
    const paused = { ...organization, sessionId: MOCK_IDS.pausedSession };
    const { session: created } = await client.createSession(startupRequest);
    if (!created) throw new Error("Expected a created session");
    const started = { ...organization, sessionId: created.sessionId };
    await client.resumeSession(paused);
    // Advance only past the agent steps; running every timer would also fire
    // the idle pause timer.
    await rs.advanceTimersByTimeAsync(agentStepMs * 10);

    for (const target of [paused, started]) {
      expect((await client.getSession(target)).session?.state).toBe(
        SessionState.WAITING_FOR_INPUT,
      );
    }
    const startup = await client.listSessionEvents(started);
    expect(startup.events.map(({ event }) => event.case)).toEqual(
      expect.arrayContaining([
        "hello",
        "userMessageChunk",
        "agentMessageChunk",
        "turnEnded",
      ]),
    );

    const { client: promptClient } = createSessionFixture(agentStepMs);
    const { session: resuming } = await promptClient.sendMessage({
      ...paused,
      text: "Check resume",
    });
    expect(resuming?.state).toBe(SessionState.RESUMING);
    // Advance only past the agent steps; running every timer would also fire
    // the idle pause timer.
    await rs.advanceTimersByTimeAsync(agentStepMs * 10);
    expect((await promptClient.getSession(paused)).session?.state).toBe(
      SessionState.WAITING_FOR_INPUT,
    );
    const transcript = await promptClient.listSessionEvents(paused);
    expect(transcript.events.at(-3)?.event).toMatchObject({
      case: "agentMessageChunk",
      value: {
        content: {
          block: { case: "text", value: "I read your message: Check resume" },
        },
      },
    });
  } finally {
    rs.useRealTimers();
  }
});

test("watchSession drops live transcript events at or below the cursor", async () => {
  const fixture = createSessionFixture();
  const tail = await tailSequence(fixture.client);
  const { client, stream, context } = openWatch("watchSession", tail, fixture);
  try {
    expect((await stream.next()).value?.event.case).toBe("caughtUp");
    // Each mode change appends one transcript event and publishes the session.
    // The cursor sits at the tail, so the new event is above it and delivered.
    await client.setSessionMode({
      ...session,
      mode: { case: "permissionMode", value: PermissionMode.ASK },
    });
    const delivered = await stream.next();
    expect(delivered.value?.event).toMatchObject({
      case: "transcriptEvent",
      value: { sequence: tail + 1n },
    });
    expect((await stream.next()).value?.event.case).toBe("session");
  } finally {
    context.abort();
  }

  // A cursor at the new tail suppresses that event but keeps metadata.
  const second = openWatch("watchSession", tail + 1n, fixture);
  try {
    expect((await second.stream.next()).value?.event.case).toBe("caughtUp");
    await client.setSessionMode({
      ...session,
      mode: { case: "permissionMode", value: PermissionMode.ASK },
    });
    // The new event is at tail + 2, above the cursor.
    expect((await second.stream.next()).value?.event).toMatchObject({
      case: "transcriptEvent",
      value: { sequence: tail + 2n },
    });
  } finally {
    second.context.abort();
  }

  // A cursor above every live event drops transcript events, keeps sessions.
  const third = openWatch("watchSession", tail + 1000n, fixture);
  try {
    expect((await third.stream.next()).value?.event.case).toBe("caughtUp");
    await client.setSessionMode({
      ...session,
      mode: { case: "permissionMode", value: PermissionMode.ASK },
    });
    expect((await third.stream.next()).value?.event.case).toBe("session");
  } finally {
    third.context.abort();
  }
});

const keepaliveMs = 100;
const rotationMs = 350;

test.each(["watchSession", "watchSessions"] as const)(
  "%s sends keepalives while idle and rotates at its lifetime bound",
  async (method) => {
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const fixture = createSessionFixture(undefined, {
        watchKeepaliveMs: keepaliveMs,
        watchRotationMs: rotationMs,
      });
      const { stream, client, context } = openWatch(
        method,
        await tailSequence(fixture.client),
        fixture,
      );
      await stream.next(); // caughtUp for watchSession, keepalive otherwise.

      for (let quiet = 0; quiet < 2; quiet++) {
        const idle = stream.next();
        await rs.advanceTimersByTimeAsync(keepaliveMs);
        await expect(idle).resolves.toMatchObject({
          done: false,
          value: { event: { case: "keepalive" } },
        });
      }

      // Updates that arrive during a quiet period keep their order.
      const queued = stream.next();
      await client.setSessionMode({
        ...session,
        mode: { case: "permissionMode", value: PermissionMode.ASK },
      });
      const delivered = [(await queued).value?.event.case];
      if (method === "watchSession") {
        delivered.push((await stream.next()).value?.event.case);
      }
      expect(delivered).toEqual(
        method === "watchSession"
          ? ["transcriptEvent", "session"]
          : ["session"],
      );

      // The stream ends gracefully once the rotation bound passes.
      // A keepalive can still fall before the bound; the stream then ends.
      const ended = stream.next();
      await rs.advanceTimersByTimeAsync(rotationMs);
      let result = await ended;
      if (!result.done) {
        expect(result.value.event?.case).toBe("keepalive");
        result = await stream.next();
      }
      expect(result.done).toBe(true);
      expect(rs.getTimerCount()).toBe(fixture.seededTimers);
      context.abort();
    } finally {
      rs.useRealTimers();
    }
  },
);

test.each(["watchSession", "watchSessions"] as const)(
  "%s releases its keepalive and rotation timers on abort",
  async (method) => {
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const fixture = createSessionFixture(undefined, {
        watchKeepaliveMs: keepaliveMs,
        watchRotationMs: rotationMs,
      });
      const { stream, context } = openWatch(
        method,
        await tailSequence(fixture.client),
        fixture,
      );
      await stream.next();
      const idle = stream.next();
      await rs.advanceTimersByTimeAsync(keepaliveMs);
      await idle;
      const waiting = stream.next();
      context.abort();
      await expect(waiting).resolves.toMatchObject({ done: true });
      expect(rs.getTimerCount()).toBe(fixture.seededTimers);
      await rs.advanceTimersByTimeAsync(rotationMs * 2);
      await expect(stream.next()).resolves.toMatchObject({ done: true });
    } finally {
      rs.useRealTimers();
    }
  },
);

test("watchSession rotation deadline covers a replay that is still running", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    const fixture = createSessionFixture(undefined, {
      watchKeepaliveMs: keepaliveMs,
      watchRotationMs: rotationMs,
    });
    const { stream, context, pendingAbortListeners } = openWatch(
      "watchSession",
      0n,
      fixture,
    );
    const stored = (await fixture.client.listSessionEvents(session)).events;
    expect(stored.length).toBeGreaterThan(1);
    expect((await stream.next()).value?.event.case).toBe("transcriptEvent");

    // The client stays slow in the middle of the replay until the deadline.
    await rs.advanceTimersByTimeAsync(rotationMs);
    await expect(stream.next()).resolves.toMatchObject({ done: true });
    expect(rs.getTimerCount()).toBe(fixture.seededTimers);
    expect(pendingAbortListeners()).toBe(0);
    context.abort();
  } finally {
    rs.useRealTimers();
  }
});

test("watchSession rotation deadline stops before caughtUp", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    const fixture = createSessionFixture(undefined, {
      watchKeepaliveMs: keepaliveMs,
      watchRotationMs: rotationMs,
    });
    const { stream, context } = openWatch("watchSession", 0n, fixture);
    const stored = (await fixture.client.listSessionEvents(session)).events;
    for (let index = 0; index < stored.length; index++) {
      expect((await stream.next()).value?.event.case).toBe("transcriptEvent");
    }

    // Only caughtUp is left; the deadline passes before it is read.
    await rs.advanceTimersByTimeAsync(rotationMs);
    await expect(stream.next()).resolves.toMatchObject({ done: true });
    expect(rs.getTimerCount()).toBe(fixture.seededTimers);
    context.abort();
  } finally {
    rs.useRealTimers();
  }
});

test("watchSession keeps replay, caughtUp and live order before the deadline", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    const fixture = createSessionFixture(undefined, {
      watchKeepaliveMs: keepaliveMs,
      watchRotationMs: rotationMs,
    });
    const { stream, client, context } = openWatch("watchSession", 0n, fixture);
    const stored = (await client.listSessionEvents(session)).events;
    const cases: (string | undefined)[] = [];
    for (let index = 0; index <= stored.length; index++) {
      cases.push((await stream.next()).value?.event.case);
    }
    expect(cases).toEqual([...stored.map(() => "transcriptEvent"), "caughtUp"]);
    await client.setSessionMode({
      ...session,
      mode: { case: "permissionMode", value: PermissionMode.ASK },
    });
    expect((await stream.next()).value?.event.case).toBe("transcriptEvent");
    expect((await stream.next()).value?.event.case).toBe("session");
    context.abort();
  } finally {
    rs.useRealTimers();
  }
});

test.each(["watchSession", "watchSessions"] as const)(
  "%s drops frames after the rotation deadline and drains earlier ones in order",
  async (method) => {
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const fixture = createSessionFixture(undefined, {
        watchKeepaliveMs: keepaliveMs,
        watchRotationMs: rotationMs,
      });
      const { stream, client, context, pendingAbortListeners } = openWatch(
        method,
        await tailSequence(fixture.client),
        fixture,
      );
      await stream.next(); // caughtUp for watchSession, keepalive otherwise.

      // Frames queued before the deadline, while the client does not read.
      await client.setSessionMode({
        ...session,
        mode: { case: "permissionMode", value: PermissionMode.ASK },
      });
      await rs.advanceTimersByTimeAsync(rotationMs);
      // Frames after the deadline must not reach the old stream.
      await client.setSessionMode({
        ...session,
        mode: { case: "permissionMode", value: PermissionMode.ASK },
      });

      const cases: (string | undefined)[] = [];
      for (;;) {
        const result = await stream.next();
        if (result.done) break;
        cases.push(result.value.event?.case);
        expect(cases.length).toBeLessThan(10);
      }
      expect(cases).toEqual(
        method === "watchSession"
          ? ["transcriptEvent", "session"]
          : ["session"],
      );
      expect(rs.getTimerCount()).toBe(fixture.seededTimers);
      expect(pendingAbortListeners()).toBe(0);
      context.abort();
    } finally {
      rs.useRealTimers();
    }
  },
);

test("watchSessions rotation deadline starts at watch entry, before the first read", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    const fixture = createSessionFixture(undefined, {
      watchKeepaliveMs: keepaliveMs,
      watchRotationMs: rotationMs,
    });
    const { stream, context } = openWatch("watchSessions", 0n, fixture);
    // The first keepalive is yielded, then the client stalls past the deadline.
    expect((await stream.next()).value?.event.case).toBe("keepalive");
    await rs.advanceTimersByTimeAsync(rotationMs);
    await expect(stream.next()).resolves.toMatchObject({ done: true });
    expect(rs.getTimerCount()).toBe(fixture.seededTimers);
    context.abort();
  } finally {
    rs.useRealTimers();
  }
});

test("watchSession stops replaying after its session is deleted", async () => {
  const fixture = createSessionFixture();
  const replayed = await fixture.client.listSessionEvents(session);
  expect(replayed.events.length).toBeGreaterThan(1);
  const pausedTarget = { ...organization, sessionId: MOCK_IDS.pausedSession };
  const other = openWatch(
    "watchSession",
    (await fixture.client.listSessionEvents(pausedTarget)).events.at(-1)
      ?.sequence ?? 0n,
    fixture,
    pausedTarget,
  );
  const { stream, context } = openWatch("watchSession", 0n, fixture);
  try {
    expect((await other.stream.next()).value?.event.case).toBe("caughtUp");
    expect((await stream.next()).value?.event.case).toBe("transcriptEvent");

    await fixture.client.deleteSession(session);
    await expect(stream.next()).rejects.toMatchObject({
      code: Code.NotFound,
    });
    await expect(stream.next()).resolves.toMatchObject({ done: true });

    // The unrelated chat keeps streaming its own updates.
    const next = other.stream.next();
    await fixture.client.resumeSession(pausedTarget);
    expect((await next).done).toBe(false);
  } finally {
    context.abort();
    other.context.abort();
  }
});

test("watchSession releases a caught-up watch when its session is deleted", async () => {
  const fixture = createSessionFixture();
  const { stream, context, pendingAbortListeners } = openWatch(
    "watchSession",
    await tailSequence(fixture.client),
    fixture,
  );
  const { initial, subscriberSet } = startWatch(stream, "watchSession");
  try {
    expect((await initial).value?.event.case).toBe("caughtUp");
    const waiting = stream.next();
    expect(pendingAbortListeners()).toBe(1);

    await fixture.client.deleteSession(session);
    await expect(waiting).rejects.toMatchObject({ code: Code.NotFound });
    expect(pendingAbortListeners()).toBe(0);
    expect(subscriberSet?.size).toBe(0);
    await expect(stream.next()).resolves.toMatchObject({ done: true });
  } finally {
    context.abort();
  }
});

// Call a unary handler directly so the test owns its abort signal.
function unaryContext(
  method: "getSession" | "listSessions" | "answerPermission" | "resumeSession",
) {
  return createHandlerContext({
    service: SessionService,
    method: SessionService.method[method],
    protocolName: "connect",
    requestMethod: "POST",
    url: "https://in-memory",
  });
}

test.each([
  {
    method: "listSessions" as const,
    event: "sandcrew:release-session-snapshot",
    fixture: { sessionRefreshFixture: () => "watch-first" },
    request: create(ListSessionsRequestSchema, organization),
  },
  {
    method: "answerPermission" as const,
    event: "sandcrew:release-chat-action",
    fixture: { chatActionFixture: () => "hold-permission-denied" },
    request: { ...session, permissionRequestId: "p1", optionId: "allow" },
  },
])(
  "$method settles and removes its release listener when aborted before release",
  async ({ method, event, fixture, request }) => {
    const { service } = createSessionFixture(0, fixture);
    const context = unaryContext(method);
    const added = rs.spyOn(window, "addEventListener");
    const removed = rs.spyOn(window, "removeEventListener");
    const calls = (spy: typeof added) =>
      spy.mock.calls.filter(([type]) => String(type) === event);
    try {
      const handler = service[method] as (
        req: unknown,
        ctx: typeof context,
      ) => Promise<unknown>;
      const pending = handler(request, context).catch(
        (error: unknown) => error,
      );
      await until(() => calls(added).length === 1);
      expect(calls(removed)).toHaveLength(0);

      // Abort without dispatching the release event.
      context.abort();
      await pending;
      expect(calls(removed)).toHaveLength(1);
      // A late release event has no listener left to run.
      window.dispatchEvent(new Event(event));
    } finally {
      added.mockRestore();
      removed.mockRestore();
    }
  },
);

test.each([
  {
    kind: "session-list",
    method: "listSessions" as const,
    refresh: "watch-first",
    request: create(ListSessionsRequestSchema, organization),
  },
  {
    kind: "session",
    method: "getSession" as const,
    refresh: "chat",
    request: session,
  },
])(
  "$method records a canceled held snapshot but not a released one",
  async ({ kind, method, refresh, request }) => {
    const countOf = () =>
      (
        (Reflect.get(window, "sandcrewCanceledSnapshots") ?? {}) as Record<
          string,
          number | undefined
        >
      )[kind] ?? 0;
    const events: unknown[] = [];
    const onCanceled = (event: Event) =>
      events.push((event as CustomEvent).detail);
    window.addEventListener("sandcrew:session-snapshot-canceled", onCanceled);
    // Hold one snapshot request and settle it by release or by abort.
    const hold = async (settle: "release" | "abort") => {
      const fixture = createSessionFixture(0, {
        sessionRefreshFixture: () => refresh,
      });
      // The chat fixture holds only while a transcript watch is registered.
      const watch =
        method === "getSession"
          ? openWatch("watchSession", 0n, fixture)
          : undefined;
      const pendingWatch = watch?.stream.next();
      await new Promise((resolve) => setTimeout(resolve, 50));
      const context = unaryContext(method);
      const handler = fixture.service[method] as (
        req: unknown,
        ctx: typeof context,
      ) => Promise<unknown>;
      const pending = handler(request, context).catch(
        (error: unknown) => error,
      );
      await new Promise((resolve) => setTimeout(resolve, 50));
      if (settle === "release") {
        window.dispatchEvent(new Event("sandcrew:release-session-snapshot"));
      } else {
        context.abort();
      }
      await pending;
      watch?.context.abort();
      void pendingWatch?.catch(() => {});
    };
    try {
      const before = countOf();
      await hold("release");
      expect(countOf()).toBe(before);
      expect(events).toHaveLength(0);

      await hold("abort");
      expect(countOf()).toBe(before + 1);
      expect(events).toEqual([kind]);
    } finally {
      window.removeEventListener(
        "sandcrew:session-snapshot-canceled",
        onCanceled,
      );
    }
  },
);

test("a held resume canceled before the paused chat is watched leaves it paused", async () => {
  const fixture = createSessionFixture(0, {
    chatActionFixture: () => "hold-resume",
  });
  const pausedTarget = { ...organization, sessionId: MOCK_IDS.pausedSession };
  const context = unaryContext("resumeSession");
  const pending = Promise.resolve(
    fixture.service.resumeSession(
      create(ResumeSessionRequestSchema, pausedTarget),
      context,
    ),
  ).catch((error: unknown) => error);
  // Abort while the held resume still waits for the chat to be watched.
  context.abort();
  expect(await pending).toMatchObject({ code: Code.Canceled });

  // Watching the chat afterwards must not release a resume that was canceled.
  const { stream, context: watchContext } = openWatch(
    "watchSession",
    0n,
    fixture,
    pausedTarget,
  );
  try {
    let caughtUp = false;
    while (!caughtUp) {
      const next = await stream.next();
      if (next.done) break;
      caughtUp = next.value?.event?.case === "caughtUp";
    }
    expect(caughtUp).toBe(true);
    await new Promise((resolve) => setTimeout(resolve, 20));
    const { session: current } = await fixture.client.getSession(pausedTarget);
    expect(current?.state).toBe(SessionState.PAUSED);
  } finally {
    watchContext.abort();
  }
});

// The snapshot-first list waits for a watcher to remove the session, not for a
// browser event, so it needs its own cancellation coverage.
function snapshotFirstList() {
  const { service } = createSessionFixture(0, {
    sessionRefreshFixture: () => "snapshot-first",
  });
  const context = unaryContext("listSessions");
  const add = rs.spyOn(context.signal, "addEventListener");
  const remove = rs.spyOn(context.signal, "removeEventListener");
  const pendingAbortListeners = () =>
    add.mock.calls.filter(
      ([type, listener]) =>
        type === "abort" &&
        !remove.mock.calls.some(
          ([removedType, removed]) =>
            removedType === type && removed === listener,
        ),
    ).length;
  const request = create(ListSessionsRequestSchema, organization);
  const pending = Promise.resolve(service.listSessions(request, context)).catch(
    (error: unknown) => error,
  );
  return { service, context, pending, pendingAbortListeners };
}

test("listSessions settles when aborted while waiting for the snapshot-first deletion", async () => {
  const { context, pending, pendingAbortListeners } = snapshotFirstList();
  await until(() => pendingAbortListeners() === 1);

  // No watcher ran, so nothing releases the wait except the abort.
  context.abort();
  await pending;
  expect(pendingAbortListeners()).toBe(0);
});

test("listSessions settles without waiting when already aborted before the snapshot-first wait", async () => {
  const { service } = createSessionFixture(0, {
    sessionRefreshFixture: () => "snapshot-first",
  });
  const context = unaryContext("listSessions");
  context.abort();
  await Promise.resolve(
    service.listSessions(
      create(ListSessionsRequestSchema, organization),
      context,
    ),
  );
});

test("listSessions still waits for the snapshot-first deletion until a watcher claims the fixture", async () => {
  const fixture = createSessionFixture(undefined, {
    sessionRefreshFixture: () => "snapshot-first",
  });
  let settled = false;
  const list = fixture.client.listSessions(organization).then((response) => {
    settled = true;
    return response;
  });
  // Without a watcher or an abort, the list stays pending.
  await new Promise((resolve) => setTimeout(resolve, 50));
  expect(settled).toBe(false);

  const { stream, context } = openWatch("watchSessions", 0n, fixture);
  const pending = stream.next();
  await list;
  expect(settled).toBe(true);
  context.abort();
  await pending;
});
