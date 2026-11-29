// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { StopReason } from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import { NotificationService } from "@delino/sandcrew-protos/v1/notification_pb";
import { SessionService } from "@delino/sandcrew-protos/v1/session_pb";
import { expect, rs, test } from "@rstest/core";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

test("lists mock sessions newest first across continuation pages", async () => {
  rs.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout"] });
  try {
    const second = Date.UTC(2026, 0, 1);
    rs.setSystemTime(second);
    const client = createClient(SessionService, createMockTransport());
    const organizationId = MOCK_IDS.acme;
    const filters = {
      organizationId,
      owner: { case: "ownedByCaller", value: true } as const,
      vendors: [AgentVendor.CLAUDE_CODE],
      states: [SessionState.QUEUED],
    };

    const sessionIds: string[] = [];
    for (const offset of [1, 999, 999, 1000]) {
      rs.setSystemTime(second + offset);
      const { session } = await client.createSession({
        organizationId,
        vendor: AgentVendor.CLAUDE_CODE,
        runnerProfileId: MOCK_IDS.linuxProfile,
        firstMessage: "Check session order",
      });
      if (!session) throw new Error("Expected a created session");
      sessionIds.push(session.sessionId);
    }
    const [older, newer, tied, nextSecond] = sessionIds;
    const expected = [nextSecond, newer, tied, older];

    const list = await client.listSessions(filters);
    expect(list.sessions.map((session) => session.sessionId)).toEqual(expected);
    expect(list.nextPageToken).toBe("");

    const otherVendor = await client.listSessions({
      ...filters,
      vendors: [AgentVendor.OPENAI_CODEX],
    });
    expect(otherVendor.sessions).toEqual([]);

    let pageToken = "";
    for (const [index, sessionId] of expected.entries()) {
      const page = await client.listSessions({
        ...filters,
        pageSize: 1,
        pageToken,
      });
      expect(page.sessions.map((session) => session.sessionId)).toEqual([
        sessionId,
      ]);
      pageToken = page.nextPageToken;
      expect(pageToken).toBe(
        index + 1 === expected.length ? "" : String(index + 1),
      );
    }
  } finally {
    rs.useRealTimers();
  }
});

test("replays a paused send with the first session snapshot after resume", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const request = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.pausedSession,
      clientMessageId: "send-retry",
      text: "Check the build tool version",
    };
    const first = await client.sendMessage(request);
    expect(first.session?.state).toBe(SessionState.RESUMING);

    await rs.advanceTimersByTimeAsync(60);
    const latest = await client.getSession(request);
    expect(latest.session?.state).toBe(SessionState.WAITING_FOR_INPUT);
    expect(await client.sendMessage(request)).toEqual(first);

    const userMessages = async () =>
      (await client.listSessionEvents(request)).events.filter(
        ({ event }) => event.case === "userMessageChunk",
      );
    expect(await userMessages()).toHaveLength(2); // Seed message and first send.
    await client.sendMessage({ ...request, clientMessageId: "another-send" });
    expect(await userMessages()).toHaveLength(3);

    const anotherSession = await client.sendMessage({
      ...request,
      sessionId: MOCK_IDS.activeSession,
    });
    expect(anotherSession.session?.sessionId).toBe(MOCK_IDS.activeSession);
    expect(anotherSession.session?.state).toBe(SessionState.RUNNING);

    await client.deleteSession(request);
    await expect(client.sendMessage(request)).rejects.toMatchObject({
      code: Code.NotFound,
    });
  } finally {
    rs.useRealTimers();
  }
});

test("replays control inputs without repeating their transcript events", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const session = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    const mode = {
      ...session,
      clientMessageId: "mode",
      mode: { case: "modeId", value: "plan" } as const,
    };
    const config = {
      ...session,
      clientMessageId: "config",
      configOptionId: "model",
      valueId: "opus",
    };
    const cancel = { ...session, clientMessageId: "cancel" };
    const before = (await client.listSessionEvents(session)).events.length;

    const firstMode = await client.setSessionMode(mode);
    const firstConfig = await client.setSessionConfigOption(config);
    const [firstCancel, concurrentCancel] = await Promise.all([
      client.cancelTurn(cancel),
      client.cancelTurn(cancel),
    ]);
    await rs.advanceTimersByTimeAsync(20);

    expect(concurrentCancel).toEqual(firstCancel);
    expect(await client.cancelTurn(cancel)).toEqual(firstCancel);
    expect(await client.setSessionMode(mode)).toEqual(firstMode);
    expect(await client.setSessionConfigOption(config)).toEqual(firstConfig);
    expect((await client.cancelTurn(mode)).session).toEqual(firstMode.session);

    await client.setSessionMode({
      ...mode,
      clientMessageId: "new-mode",
      mode: { case: "modeId", value: "default" },
    });
    await client.setSessionConfigOption({
      ...config,
      clientMessageId: "new-config",
      valueId: "sonnet",
    });
    await client.cancelTurn({ ...cancel, clientMessageId: "new-cancel" });
    await rs.advanceTimersByTimeAsync(20);

    const events = (await client.listSessionEvents(session)).events
      .slice(before)
      .map(({ event }) => event);
    expect(events.filter((e) => e.case === "modeChanged")).toHaveLength(2);
    expect(events.filter((e) => e.case === "configOptions")).toHaveLength(2);
    expect(
      events.filter(
        (e) =>
          e.case === "turnEnded" && e.value.stopReason === StopReason.CANCELLED,
      ),
    ).toHaveLength(2);
  } finally {
    rs.useRealTimers();
  }
});

test("keeps authorization, validation, and the 24-hour replay window", async () => {
  rs.useFakeTimers({ toFake: ["Date"] });
  try {
    const time = Date.UTC(2026, 0, 1);
    rs.setSystemTime(time);
    const client = createClient(SessionService, createMockTransport());
    const request = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
      clientMessageId: "mode-retry",
      mode: { case: "modeId", value: "plan" } as const,
    };
    await expect(
      client.setSessionMode({
        ...request,
        mode: { case: "modeId", value: "unknown" },
      }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });

    const first = await client.setSessionMode(request);
    expect(first.session?.agent?.currentModeId).toBe("plan");

    await expect(
      client.setSessionMode({ ...request, organizationId: MOCK_IDS.globex }),
    ).rejects.toMatchObject({ code: Code.NotFound });
    await expect(
      client.setSessionMode({ ...request, sessionId: MOCK_IDS.otherSession }),
    ).rejects.toMatchObject({ code: Code.NotFound });
    await expect(
      client.setSessionMode({ ...request, sessionId: MOCK_IDS.pausedSession }),
    ).rejects.toMatchObject({ code: Code.FailedPrecondition });

    const changed = {
      ...request,
      mode: { case: "modeId", value: "default" } as const,
    };
    const dayMs = 24 * 3600_000;
    rs.setSystemTime(time + dayMs - 1);
    expect(await client.setSessionMode(changed)).toEqual(first);
    rs.setSystemTime(time + dayMs);
    expect(
      (await client.setSessionMode(changed)).session?.agent?.currentModeId,
    ).toBe("default");

    await client.setSessionMode({ ...request, clientMessageId: "" });
    expect(
      (await client.setSessionMode({ ...changed, clientMessageId: "" })).session
        ?.agent?.currentModeId,
    ).toBe("default");
  } finally {
    rs.useRealTimers();
  }
});

test("registers each mock push endpoint once and deletes it by ID", async () => {
  const client = createClient(NotificationService, createMockTransport());
  const request = {
    endpoint: "https://push.example.com/send/first",
    p256dhKey: "browser-key",
    authKey: "auth-key",
    label: "Browser",
  };
  const { subscription: first } =
    await client.registerPushSubscription(request);
  const { subscription: repeated } =
    await client.registerPushSubscription(request);
  expect(repeated).toEqual(first);
  expect((await client.listPushSubscriptions({})).subscriptions).toEqual([
    first,
  ]);

  const { subscription: second } = await client.registerPushSubscription({
    ...request,
    endpoint: "https://push.example.com/send/second",
  });
  if (!first || !second) throw new Error("Expected registered subscriptions");
  expect(second.pushSubscriptionId).not.toBe(first.pushSubscriptionId);
  expect(first.endpointOrigin).toBe("https://push.example.com");
  expect(second.endpointOrigin).toBe(first.endpointOrigin);
  expect(first).not.toHaveProperty("endpoint");
  expect(first).not.toHaveProperty("p256dhKey");
  expect(first).not.toHaveProperty("authKey");
  expect((await client.listPushSubscriptions({})).subscriptions).toEqual([
    first,
    second,
  ]);

  await client.deletePushSubscription({
    pushSubscriptionId: first.pushSubscriptionId,
  });
  expect((await client.listPushSubscriptions({})).subscriptions).toEqual([
    second,
  ]);
  await expect(
    client.deletePushSubscription({
      pushSubscriptionId: first.pushSubscriptionId,
    }),
  ).rejects.toMatchObject({ code: Code.NotFound });

  const { subscription: registeredAgain } =
    await client.registerPushSubscription(request);
  expect(registeredAgain?.pushSubscriptionId).toBeDefined();
  expect(registeredAgain?.pushSubscriptionId).not.toBe(
    first.pushSubscriptionId,
  );
  expect((await client.listPushSubscriptions({})).subscriptions).toEqual([
    second,
    registeredAgain,
  ]);
});
