// SPDX-License-Identifier: Apache-2.0
import {
  durationFromMs,
  timestampFromMs,
  timestampMs,
} from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  AgentActivity,
  BridgeErrorKind,
  InputRejectionReason,
  PermissionOutcome,
  StopReason,
  ToolCallStatus,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  CredentialScope,
  GuestOs,
  PermissionMode,
  SessionState,
  VendorCredentialKind,
} from "@delino/sandcrew-protos/v1/common_pb";
import { CredentialService } from "@delino/sandcrew-protos/v1/credential_pb";
import { NotificationService } from "@delino/sandcrew-protos/v1/notification_pb";
import { OrganizationService } from "@delino/sandcrew-protos/v1/organization_pb";
import {
  type Session,
  SessionService,
  TranscriptEventSchema,
} from "@delino/sandcrew-protos/v1/session_pb";
import { expect, rs, test } from "@rstest/core";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock-api.ts";

test.each([2, 0])(
  "watchSession keeps live updates after caughtUp with %i stored events to replay",
  async (replayCount) => {
    const client = createClient(SessionService, createMockTransport());
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    const { events } = await client.listSessionEvents(target);
    const tail = events.at(-1)!.sequence;
    const afterSequence = tail - BigInt(replayCount);
    const replay = events.filter(({ sequence }) => sequence > afterSequence);
    const abort = new AbortController();
    const responses = client.watchSession(
      { ...target, afterSequence },
      { signal: abort.signal },
    );
    const stream = responses[Symbol.asyncIterator]();
    const readEvent = async () => (await stream.next()).value?.event;

    try {
      if (replayCount === 0) {
        expect((await readEvent())?.case).toBe("caughtUp");
      } else {
        expect(await readEvent()).toEqual({
          case: "transcriptEvent",
          value: replay[0],
        });
      }

      // Keep the stream paused while both RPCs enqueue a transcript event and a
      // session update.
      // Both changes stay on ASK: a switch to AUTO_APPROVE would also resolve
      // the seeded open request and add its events to this stream.
      const modes = [PermissionMode.ASK, PermissionMode.ASK];
      const updates = [];
      for (const value of modes) {
        updates.push(
          await client.setSessionMode({
            ...target,
            mode: { case: "permissionMode", value },
          }),
        );
      }

      if (replayCount > 0) {
        expect(await readEvent()).toEqual({
          case: "transcriptEvent",
          value: replay[1],
        });
        expect((await readEvent())?.case).toBe("caughtUp");
      }

      for (const [index, { session }] of updates.entries()) {
        expect(await readEvent()).toMatchObject({
          case: "transcriptEvent",
          value: {
            sequence: tail + BigInt(index + 1),
            event: {
              case: "modeChanged",
              value: { permissionMode: modes[index] },
            },
          },
        });
        expect(await readEvent()).toEqual({ case: "session", value: session });
      }
    } finally {
      abort.abort();
      await stream.return?.();
    }
  },
);

async function expectSingleRowPages<T>(
  expected: T[],
  read: (pageToken: string) => Promise<{ items: T[]; nextPageToken: string }>,
) {
  let pageToken = "";
  for (const [index, id] of expected.entries()) {
    const page = await read(pageToken);
    expect(page.items).toEqual([id]);
    if (index < expected.length - 1) {
      expect(page.nextPageToken).not.toBe("");
      expect(page.nextPageToken).not.toBe(pageToken);
    } else {
      expect(page.nextPageToken).toBe("");
    }
    pageToken = page.nextPageToken;
  }
}

test("paginates mock organizations, runner profiles, credentials and session secrets", async () => {
  const transport = createMockTransport();
  const organizations = createClient(OrganizationService, transport);
  const credentials = createClient(CredentialService, transport);
  const organizationId = MOCK_IDS.acme;

  await expectSingleRowPages(
    [MOCK_IDS.acme, MOCK_IDS.northwind, MOCK_IDS.globex],
    async (pageToken) => {
      const page = await organizations.listOrganizations({
        pageSize: 1,
        pageToken,
      });
      return {
        items: page.organizations.map((row) => row.organizationId),
        nextPageToken: page.nextPageToken,
      };
    },
  );
  await expectSingleRowPages(
    [
      MOCK_IDS.linuxProfile,
      MOCK_IDS.macosProfile,
      MOCK_IDS.windowsProfile,
      MOCK_IDS.shortProfile,
    ],
    async (pageToken) => {
      const page = await organizations.listRunnerProfiles({
        organizationId,
        pageSize: 1,
        pageToken,
      });
      return {
        items: page.profiles.map((row) => row.runnerProfileId),
        nextPageToken: page.nextPageToken,
      };
    },
  );

  await credentials.setVendorCredential({
    organizationId,
    scope: CredentialScope.USER,
    vendor: AgentVendor.OPENAI_CODEX,
    kind: VendorCredentialKind.CODEX_AUTH_JSON,
    value: new TextEncoder().encode("{}"),
  });
  await expectSingleRowPages(
    [AgentVendor.CLAUDE_CODE, AgentVendor.OPENAI_CODEX],
    async (pageToken) => {
      const page = await credentials.listVendorCredentials({
        organizationId,
        pageSize: 1,
        pageToken,
      });
      return {
        items: page.credentials.map((row) => row.vendor),
        nextPageToken: page.nextPageToken,
      };
    },
  );

  await credentials.setSessionSecret({
    organizationId: MOCK_IDS.globex,
    name: "OTHER_ORG_TOKEN",
  });
  await credentials.setSessionSecret({ organizationId, name: "NPM_TOKEN" });
  await expectSingleRowPages(
    ["GITHUB_TOKEN", "NPM_TOKEN"],
    async (pageToken) => {
      const page = await credentials.listSessionSecrets({
        organizationId,
        pageSize: 1,
        pageToken,
      });
      return {
        items: page.secrets.map((row) => row.name),
        nextPageToken: page.nextPageToken,
      };
    },
  );
});

test("defaults to 50 rows and caps mock lists at 200 rows", async () => {
  const client = createClient(NotificationService, createMockTransport());
  const labels = Array.from({ length: 201 }, (_, index) => String(index));
  for (const label of labels) {
    await client.registerPushSubscription({
      endpoint: `https://push.example.com/send/${label}`,
      label,
      p256dhKey: "browser-key",
      authKey: "auth-key",
    });
  }

  const first = await client.listPushSubscriptions({});
  expect(first.subscriptions.map((row) => row.label)).toEqual(
    labels.slice(0, 50),
  );
  expect(first.nextPageToken).not.toBe("");
  const second = await client.listPushSubscriptions({
    pageToken: first.nextPageToken,
    pageSize: 500,
  });
  expect(second.subscriptions.map((row) => row.label)).toEqual(
    labels.slice(50),
  );
  expect(second.nextPageToken).toBe("");

  const capped = await client.listPushSubscriptions({ pageSize: 500 });
  expect(capped.subscriptions.map((row) => row.label)).toEqual(
    labels.slice(0, 200),
  );
  expect(capped.nextPageToken).not.toBe("");
  const last = await client.listPushSubscriptions({
    pageToken: capped.nextPageToken,
  });
  expect(last.subscriptions.map((row) => row.label)).toEqual(labels.slice(200));
  expect(last.nextPageToken).toBe("");
});

test("rejects negative page sizes in shared lists and the transcript pager", async () => {
  const transport = createMockTransport();
  const notifications = createClient(NotificationService, transport);
  const sessions = createClient(SessionService, transport);
  for (const label of ["a", "b"]) {
    await notifications.registerPushSubscription({
      endpoint: `https://push.example.com/send/${label}`,
      label,
      p256dhKey: "browser-key",
      authKey: "auth-key",
    });
  }
  const target = {
    organizationId: MOCK_IDS.acme,
    sessionId: MOCK_IDS.activeSession,
  };
  const { events } = await sessions.listSessionEvents(target);
  const afterSequence = events.at(-2)!.sequence;

  // A positive offset must not turn a negative size into a continuation.
  const firstPage = await notifications.listPushSubscriptions({ pageSize: 1 });
  expect(firstPage.nextPageToken).not.toBe("");
  await expect(
    notifications.listPushSubscriptions({
      pageSize: -1,
      pageToken: firstPage.nextPageToken,
    }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "page_size is negative",
  });
  // One event after the cursor: the empty-page read used to throw a TypeError.
  await expect(
    sessions.listSessionEvents({ ...target, afterSequence, pageSize: -1 }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "page_size is negative",
  });

  // Omitted and positive sizes keep their paging.
  const rest = await notifications.listPushSubscriptions({
    pageSize: 1,
    pageToken: firstPage.nextPageToken,
  });
  expect(rest.subscriptions).toHaveLength(1);
  const tail = await sessions.listSessionEvents({ ...target, afterSequence });
  expect(tail.events).toHaveLength(1);
  expect(tail.nextSequence).toBe(0n);
});

test("seeds every transcript event kind in the designated active session", async () => {
  const client = createClient(SessionService, createMockTransport());
  const target = {
    organizationId: MOCK_IDS.acme,
    sessionId: MOCK_IDS.activeSession,
  };
  // Read every page: a small page size proves the fixture does not rely on
  // the first page alone.
  const seeded: string[] = [];
  let afterSequence = 0n;
  for (;;) {
    const page = await client.listSessionEvents({
      ...target,
      afterSequence,
      pageSize: 10,
    });
    for (const { event } of page.events) seeded.push(event.case ?? "");
    if (page.nextSequence === 0n) break;
    afterSequence = page.nextSequence;
  }
  const supported = TranscriptEventSchema.oneofs
    .find((oneof) => oneof.name === "event")!
    .fields.map((field) => field.localName);
  expect(supported.length).toBeGreaterThan(0);
  expect([...new Set(seeded)].sort()).toEqual([...supported].sort());
});

test("resolves mock startup options before the first turn", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 10 }),
    );
    const request = {
      organizationId: MOCK_IDS.acme,
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      firstMessage: "Check startup options",
    };
    const advertised = await client.getAgentOptions(request);
    const plan = advertised.availableModes.find(
      (mode) => mode.modeId === "plan",
    );
    const model = advertised.configOptions.find(
      (option) => option.configOptionId === "model",
    );
    const opus = model?.values.find((value) => value.valueId === "opus");
    if (!plan || !model || !opus) throw new Error("Expected Plan and Opus");
    const startingOptions = {
      modeId: plan.modeId,
      configOptions: [
        { configOptionId: model.configOptionId, valueId: opus.valueId },
      ],
    };
    const unsupportedModel = {
      configOptionId: model.configOptionId,
      valueId: "unknown",
    };

    for (const { options, modeId, modelId, rejections } of [
      {
        options: startingOptions,
        modeId: "plan",
        modelId: "opus",
        rejections: 0,
      },
      { options: {}, modeId: "default", modelId: "sonnet", rejections: 0 },
      {
        options: {
          modeId: "unknown",
          configOptions: startingOptions.configOptions,
        },
        modeId: "default",
        modelId: "opus",
        rejections: 1,
      },
      {
        options: {
          modeId: plan.modeId,
          configOptions: [
            unsupportedModel,
            { configOptionId: "unknown", valueId: opus.valueId },
          ],
        },
        modeId: "plan",
        modelId: "sonnet",
        rejections: 2,
      },
    ]) {
      const { session } = await client.createSession({
        ...request,
        ...options,
      });
      if (!session) throw new Error("Expected a created session");
      const identity = {
        organizationId: request.organizationId,
        sessionId: session.sessionId,
      };
      await rs.advanceTimersByTimeAsync(20);
      const { session: started } = await client.getSession(identity);
      expect(started?.agent?.currentModeId).toBe(modeId);
      expect(started?.agent?.configOptions).toMatchObject([
        { configOptionId: "model", currentValueId: modelId },
      ]);

      const { events } = await client.listSessionEvents(identity);
      const firstTurn = events.findIndex(
        ({ event }) => event.case === "userMessageChunk",
      );
      expect(firstTurn).toBeGreaterThan(0);
      const startup = events.slice(0, firstTurn).map(({ event }) => event);
      expect(
        startup.find((event) => event.case === "modeChanged"),
      ).toMatchObject({
        value: { currentModeId: modeId },
      });
      expect(
        startup.find((event) => event.case === "configOptions"),
      ).toMatchObject({
        value: {
          options: [{ configOptionId: "model", currentValueId: modelId }],
        },
      });
      const errors = startup.filter((event) => event.case === "bridgeError");
      expect(errors.map(({ value }) => value.kind)).toEqual(
        Array.from(
          { length: rejections },
          () => BridgeErrorKind.OPTION_REJECTED,
        ),
      );
    }
  } finally {
    rs.useRealTimers();
  }
});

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
    // The seeded queued session is the oldest of the matching rows.
    const expected = [nextSecond, newer, tied, older, MOCK_IDS.queuedSession];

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
      expect(pageToken === "").toBe(index + 1 === expected.length);
    }

    // A malformed token yields an empty last page.
    const malformed = await client.listSessions({
      ...filters,
      pageSize: 1,
      pageToken: "not-a-token",
    });
    expect(malformed.sessions).toEqual([]);
    expect(malformed.nextPageToken).toBe("");
  } finally {
    rs.useRealTimers();
  }
});

test("keeps session list continuations stable when sessions are deleted", async () => {
  rs.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout"] });
  try {
    const start = Date.UTC(2026, 0, 1);
    rs.setSystemTime(start);
    const client = createClient(
      SessionService,
      createMockTransport({ singleRowListPages: true }),
    );
    const filters = {
      organizationId: MOCK_IDS.acme,
      owner: { case: "ownedByCaller", value: true } as const,
      vendors: [AgentVendor.CLAUDE_CODE],
      states: [SessionState.QUEUED],
    };
    const created: string[] = [];
    // The middle two sessions share a creation time.
    for (const offset of [1, 2, 2, 3]) {
      rs.setSystemTime(start + offset);
      const { session } = await client.createSession({
        organizationId: filters.organizationId,
        vendor: AgentVendor.CLAUDE_CODE,
        runnerProfileId: MOCK_IDS.linuxProfile,
        firstMessage: "Check continuation",
      });
      if (!session) throw new Error("Expected a created session");
      created.push(session.sessionId);
    }
    const [oldest, tiedFirst, tiedSecond, newest] = created as [
      string,
      string,
      string,
      string,
    ];
    const ids = (page: { sessions: { sessionId: string }[] }) =>
      page.sessions.map((s) => s.sessionId);
    const drain = async (pageToken: string) => {
      const seen: string[] = [];
      let token = pageToken;
      for (let guard = 0; guard < 10; guard++) {
        const page = await client.listSessions({
          ...filters,
          pageSize: 1,
          pageToken: token,
        });
        seen.push(...ids(page));
        token = page.nextPageToken;
        if (token === "") return seen;
      }
      throw new Error("Continuation did not end");
    };

    // Delete the row of the first page, then follow every continuation.
    const first = await client.listSessions({ ...filters, pageSize: 1 });
    expect(ids(first)).toEqual([newest]);
    await client.deleteSession({
      organizationId: filters.organizationId,
      sessionId: newest,
    });
    // The token's own row is gone; no remaining row may be skipped.
    // The seeded queued session is the oldest of the matching rows.
    expect(await drain(first.nextPageToken)).toEqual([
      tiedFirst,
      tiedSecond,
      oldest,
      MOCK_IDS.queuedSession,
    ]);

    // Deleting an earlier row after the token was captured keeps the rest.
    const second = await client.listSessions({
      ...filters,
      pageSize: 1,
      pageToken: first.nextPageToken,
    });
    expect(ids(second)).toEqual([tiedFirst]);
    await client.deleteSession({
      organizationId: filters.organizationId,
      sessionId: tiedFirst,
    });
    expect(await drain(second.nextPageToken)).toEqual([
      tiedSecond,
      oldest,
      MOCK_IDS.queuedSession,
    ]);
    expect(await drain("")).toEqual([
      tiedSecond,
      oldest,
      MOCK_IDS.queuedSession,
    ]);
  } finally {
    rs.useRealTimers();
  }
});

test("shortens or keeps paused-session deadlines in reads and watches after a retention update", async () => {
  const controller = new AbortController();
  rs.useFakeTimers();
  try {
    const now = Date.UTC(2026, 0, 1, 12, 0, 0, 123);
    rs.setSystemTime(now);
    const day = 86_400_000;
    const transport = createMockTransport();
    const organizations = createClient(OrganizationService, transport);
    const sessions = createClient(SessionService, transport);
    const organizationId = MOCK_IDS.acme;
    const request = { organizationId, sessionId: MOCK_IDS.pausedSession };
    const retentionUpdate = {
      organizationId,
      updateMask: { paths: ["paused_session_retention"] },
    };
    const days = (count: number) => ({
      pausedSessionRetention: {
        retention: {
          case: "duration" as const,
          value: durationFromMs(count * day),
        },
      },
    });
    const deadlineInDetail = async () =>
      (await sessions.getSession(request)).session?.scheduledDeletionTime;
    const deadlineInList = async () =>
      (await sessions.listSessions({ organizationId })).sessions.find(
        (session) => session.sessionId === request.sessionId,
      )?.scheduledDeletionTime;

    const originalDeadline = await deadlineInDetail();
    await organizations.updateOrganizationSettings({
      ...retentionUpdate,
      organizationId: MOCK_IDS.globex,
      settings: days(1),
    });
    await expect(deadlineInDetail()).resolves.toEqual(originalDeadline);
    await expect(
      organizations.updateOrganizationSettings({
        ...retentionUpdate,
        settings: days(1.5),
      }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
    await expect(deadlineInDetail()).resolves.toEqual(originalDeadline);

    const { events } = await sessions.listSessionEvents(request);
    const detailWatch = sessions
      .watchSession(
        { ...request, afterSequence: events.at(-1)?.sequence },
        { signal: controller.signal },
      )
      [Symbol.asyncIterator]();
    const listWatch = sessions
      .watchSessions({ organizationId }, { signal: controller.signal })
      [Symbol.asyncIterator]();
    expect((await detailWatch.next()).value?.event.case).toBe("caughtUp");
    expect((await listWatch.next()).value?.event.case).toBe("keepalive");

    await organizations.updateOrganizationSettings({
      ...retentionUpdate,
      settings: days(1),
    });
    const deadline = timestampFromMs(now - 2 * 3_600_000 + day);
    await expect(deadlineInDetail()).resolves.toEqual(deadline);
    await expect(deadlineInList()).resolves.toEqual(deadline);
    const update = {
      value: {
        event: {
          case: "session",
          value: {
            sessionId: request.sessionId,
            state: SessionState.PAUSED,
            scheduledDeletionTime: deadline,
          },
        },
      },
    };
    await expect(detailWatch.next()).resolves.toMatchObject(update);
    await expect(listWatch.next()).resolves.toMatchObject(update);

    await organizations.updateOrganizationSettings({
      ...retentionUpdate,
      settings: days(60),
    });
    await expect(deadlineInDetail()).resolves.toEqual(deadline);
    await expect(deadlineInList()).resolves.toEqual(deadline);
    await organizations.updateOrganizationSettings({
      ...retentionUpdate,
      settings: {
        pausedSessionRetention: {
          retention: { case: "unlimited", value: true },
        },
      },
    });
    await expect(deadlineInDetail()).resolves.toEqual(deadline);
    await expect(deadlineInList()).resolves.toEqual(deadline);

    // A session that first pauses under unlimited gets no deletion time.
    const { session: created } = await sessions.createSession({
      organizationId,
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      firstMessage: "Check continuation",
    });
    if (!created) throw new Error("Expected a created session");
    // Past the turn of the new session and the default pause delay.
    await rs.advanceTimersByTimeAsync(11 * 60_000);
    const { session: paused } = await sessions.getSession({
      organizationId,
      sessionId: created.sessionId,
    });
    expect(paused?.state).toBe(SessionState.PAUSED);
    expect(paused?.pausedAt).toBeDefined();
    expect(paused?.scheduledDeletionTime).toBeUndefined();
    await expect(deadlineInDetail()).resolves.toEqual(deadline);
  } finally {
    controller.abort();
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

test.each([
  {
    fixture: "seeded",
    state: SessionState.WAITING_FOR_INPUT,
    invalidOption: "unoffered",
    validOption: "always",
    toolStatus: ToolCallStatus.COMPLETED,
  },
  {
    fixture: "paused",
    state: SessionState.PAUSED,
    invalidOption: "unoffered",
    validOption: "allow",
    toolStatus: ToolCallStatus.COMPLETED,
  },
  {
    fixture: "generated",
    state: SessionState.WAITING_FOR_INPUT,
    invalidOption: "always",
    validOption: "reject",
    toolStatus: ToolCallStatus.FAILED,
  },
])(
  "validates the advertised options on the $fixture permission request",
  async ({ fixture, state, invalidOption, validOption, toolStatus }) => {
    rs.useFakeTimers();
    try {
      const client = createClient(
        SessionService,
        createMockTransport({
          agentStepMs: 20,
          pauseSeededPermission: state === SessionState.PAUSED,
        }),
      );
      const target = {
        organizationId: MOCK_IDS.acme,
        sessionId: MOCK_IDS.activeSession,
      };
      if (fixture === "generated") {
        await client.sendMessage({ ...target, text: "Request permission" });
        await rs.advanceTimersByTimeAsync(20);
      }

      const before = await client.getSession(target);
      expect(before.session?.state).toBe(state);
      const transcript = await client.listSessionEvents(target);
      const pending = transcript.events.findLast(
        ({ event }) => event.case === "permissionRequest",
      )?.event;
      if (pending?.case !== "permissionRequest") {
        throw new Error("Missing pending permission fixture");
      }
      const { permissionRequestId, toolCallId, options } = pending.value;
      expect(options.map(({ optionId }) => optionId)).toContain(validOption);
      expect(options.map(({ optionId }) => optionId)).not.toContain(
        invalidOption,
      );
      const request = { ...target, permissionRequestId };

      await expect(
        client.answerPermission({
          ...request,
          permissionRequestId: "missing",
          optionId: validOption,
        }),
      ).rejects.toMatchObject({ code: Code.FailedPrecondition });
      await expect(
        client.answerPermission({ ...request, optionId: invalidOption }),
      ).rejects.toMatchObject({ code: Code.InvalidArgument });
      expect(await client.getSession(target)).toEqual(before);
      await rs.advanceTimersByTimeAsync(60);
      expect(await client.getSession(target)).toEqual(before);
      expect(await client.listSessionEvents(target)).toEqual(transcript);

      const answered = await client.answerPermission({
        ...request,
        optionId: validOption,
      });
      if (state === SessionState.PAUSED) {
        expect(answered.session?.state).toBe(SessionState.RESUMING);
      }
      await rs.advanceTimersByTimeAsync(60);
      const { events } = await client.listSessionEvents(target);
      expect(events.slice(transcript.events.length)).toEqual(
        expect.arrayContaining([
          expect.objectContaining({
            event: {
              case: "permissionResponse",
              value: expect.objectContaining({
                permissionRequestId,
                outcome: PermissionOutcome.SELECTED,
                optionId: validOption,
              }),
            },
          }),
          expect.objectContaining({
            event: {
              case: "toolCallUpdate",
              value: expect.objectContaining({
                toolCallId,
                status: toolStatus,
              }),
            },
          }),
        ]),
      );
      await expect(
        client.answerPermission({ ...request, optionId: validOption }),
      ).rejects.toMatchObject({ code: Code.FailedPrecondition });
    } finally {
      rs.useRealTimers();
    }
  },
);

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
    await client.cancelTurn({ ...cancel, clientMessageId: "idle-cancel" });
    await client.sendMessage({
      ...session,
      clientMessageId: "new-send",
      text: "Check the build tool version",
    });
    expect(await client.cancelTurn(cancel)).toEqual(firstCancel);
    expect((await client.getSession(session)).session?.state).toBe(
      SessionState.RUNNING,
    );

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

test("rejects an unset mode and an undefined permission mode without consuming the message ID", async () => {
  const client = createClient(SessionService, createMockTransport());
  const base = {
    organizationId: MOCK_IDS.acme,
    sessionId: MOCK_IDS.activeSession,
    clientMessageId: "mode-invalid",
  };
  const invalidModes = [
    { case: undefined },
    { case: "permissionMode", value: PermissionMode.UNSPECIFIED },
    { case: "permissionMode", value: 99 as PermissionMode },
  ] as const;
  for (const mode of invalidModes) {
    await expect(
      client.setSessionMode({ ...base, mode }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
  }

  // The rejected requests neither consumed the ID nor changed the session.
  const accepted = await client.setSessionMode({
    ...base,
    mode: { case: "modeId", value: "plan" },
  });
  expect(accepted.session?.agent?.currentModeId).toBe("plan");
  expect(accepted.session?.permissionMode).not.toBe(99);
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

  await expectSingleRowPages(
    [first.pushSubscriptionId, second.pushSubscriptionId],
    async (pageToken) => {
      const page = await client.listPushSubscriptions({
        pageSize: 1,
        pageToken,
      });
      return {
        items: page.subscriptions.map((row) => row.pushSubscriptionId),
        nextPageToken: page.nextPageToken,
      };
    },
  );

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

test("rejects unparsable mock push endpoints without echoing them", async () => {
  const client = createClient(NotificationService, createMockTransport());
  const request = {
    endpoint: "https://push.example.com/send/kept",
    p256dhKey: "browser-key",
    authKey: "auth-key",
    label: "Browser",
  };
  const { subscription: kept } = await client.registerPushSubscription(request);

  const malformed = "not a url/secret-token";
  const error = await client
    .registerPushSubscription({ ...request, endpoint: malformed })
    .then(
      () => {
        throw new Error("Expected the malformed endpoint to be rejected");
      },
      (reason: unknown) => reason,
    );
  expect(error).toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "endpoint must be a valid URL",
  });
  expect((error as { message: string }).message).not.toContain("secret-token");
  expect((await client.listPushSubscriptions({})).subscriptions).toEqual([
    kept,
  ]);

  // An empty endpoint keeps the incomplete-subscription error.
  await expect(
    client.registerPushSubscription({ ...request, endpoint: "" }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "the subscription is incomplete",
  });
});

test("listSessions rejects undefined vendor and state enum values", async () => {
  const client = createClient(SessionService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const cases = [
    { field: "vendors", filter: { vendors: [999] } },
    { field: "vendors", filter: { vendors: [AgentVendor.CLAUDE_CODE, 999] } },
    { field: "states", filter: { states: [999] } },
    { field: "states", filter: { states: [SessionState.QUEUED, 999] } },
  ];
  for (const { field, filter } of cases) {
    await expect(
      client.listSessions({ organizationId, ...filter }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: `${field} contains an unknown value`,
    });
  }
  await expect(
    client.listSessions({
      organizationId,
      vendors: [AgentVendor.CLAUDE_CODE],
      states: [SessionState.QUEUED],
    }),
  ).resolves.toMatchObject({ nextPageToken: "" });
});

const KIB = 1024;

test("rejects a secret value that contains a NUL character without changing rows", async () => {
  const transport = createMockTransport();
  const credentials = createClient(CredentialService, transport);
  const organizationId = MOCK_IDS.acme;
  const listSecrets = async () =>
    (await credentials.listSessionSecrets({ organizationId, pageSize: 200 }))
      .secrets;

  const before = await listSecrets();
  // A new secret with a NUL, in the middle and at either end, is not created.
  for (const value of ["ab\u0000cd", "\u0000", "abc\u0000", "\u0000abc"]) {
    await expect(
      credentials.setSessionSecret({ organizationId, name: "WITH_NUL", value }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
  }
  expect(await listSecrets()).toEqual(before);

  // A replacement with a NUL leaves the stored row, and its value time,
  // unchanged.
  await credentials.setSessionSecret({
    organizationId,
    name: "REPLACED",
    value: "first",
  });
  const [stored] = (await listSecrets()).filter((r) => r.name === "REPLACED");
  await expect(
    credentials.setSessionSecret({
      organizationId,
      name: "REPLACED",
      value: "se\u0000cond",
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  expect((await listSecrets()).filter((r) => r.name === "REPLACED")).toEqual([
    stored,
  ]);

  // A value without a NUL is still accepted.
  await credentials.setSessionSecret({
    organizationId,
    name: "REPLACED",
    value: "second",
  });
});

test("rejects an oversized secret value and a 101st secret without changing rows", async () => {
  const transport = createMockTransport();
  const credentials = createClient(CredentialService, transport);
  const organizationId = MOCK_IDS.acme;
  const listNames = async () =>
    (await credentials.listSessionSecrets({ organizationId, pageSize: 200 }))
      .secrets;

  // 32 KiB is the limit in bytes, so a multi-byte character counts by its
  // UTF-8 length and not by its code point.
  await credentials.setSessionSecret({
    organizationId,
    name: "AT_LIMIT",
    value: "a".repeat(32 * KIB),
  });
  await expect(
    credentials.setSessionSecret({
      organizationId,
      name: "TOO_LARGE",
      value: "a".repeat(32 * KIB + 1),
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  await expect(
    credentials.setSessionSecret({
      organizationId,
      name: "TOO_LARGE_UTF8",
      value: "é".repeat(16 * KIB + 1),
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  const [atLimit] = (await listNames()).filter((r) => r.name === "AT_LIMIT");
  // An oversized replacement leaves the stored row unchanged.
  await expect(
    credentials.setSessionSecret({
      organizationId,
      name: "AT_LIMIT",
      value: "a".repeat(32 * KIB + 1),
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  expect((await listNames()).filter((r) => r.name === "AT_LIMIT")).toEqual([
    atLimit,
  ]);

  // The seeded GITHUB_TOKEN and AT_LIMIT already exist: fill up to 100.
  for (let index = (await listNames()).length; index < 100; index += 1) {
    await credentials.setSessionSecret({
      organizationId,
      name: `FILL_${index}`,
      value: "x",
    });
  }
  const full = await listNames();
  expect(full).toHaveLength(100);

  await expect(
    credentials.setSessionSecret({
      organizationId,
      name: "ONE_TOO_MANY",
      value: "x",
    }),
  ).rejects.toMatchObject({ code: Code.ResourceExhausted });
  expect(await listNames()).toEqual(full);

  // Replacing an entry of a full set is not a new entry.
  const replaced = await credentials.setSessionSecret({
    organizationId,
    name: "FILL_50",
    value: "y",
  });
  expect(replaced.secret?.name).toBe("FILL_50");
  expect(await listNames()).toHaveLength(100);

  // The limit is per organization: another organization is unaffected.
  await expect(
    credentials.setSessionSecret({
      organizationId: MOCK_IDS.globex,
      name: "OTHER_ORG",
      value: "x",
    }),
  ).resolves.toMatchObject({ secret: { name: "OTHER_ORG" } });
});

test("rejects a session whose selected secrets exceed 192 KiB before creating it", async () => {
  const transport = createMockTransport();
  const credentials = createClient(CredentialService, transport);
  const sessions = createClient(SessionService, transport);
  const organizationId = MOCK_IDS.acme;
  // Six names of 8 bytes and values of at most 32 KiB each: five full values
  // and a sixth value that makes names plus values exactly 192 KiB.
  const names = Array.from({ length: 6 }, (_, index) => `SECRET_${index}`);
  const lastAtLimit = 192 * KIB - names.length * 8 - 5 * 32 * KIB;
  const ids: string[] = [];
  for (const [index, name] of names.entries()) {
    const { secret } = await credentials.setSessionSecret({
      organizationId,
      name,
      value: "v".repeat(index === 5 ? lastAtLimit - 1 : 32 * KIB),
    });
    if (!secret) throw new Error("Expected a stored secret");
    ids.push(secret.sessionSecretId);
  }
  const countSessions = async () =>
    (await sessions.listSessions({ organizationId, pageSize: 200 })).sessions
      .length;
  const create = () =>
    sessions.createSession({
      organizationId,
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      firstMessage: "Check the environment size",
      sessionSecretIds: ids,
    });
  const before = await countSessions();

  // One byte below the limit.
  const below = await create();
  expect(below.session?.sessionId).toBeTruthy();
  expect(await countSessions()).toBe(before + 1);

  // Exactly at the limit: the replacement updates the stored size.
  await credentials.setSessionSecret({
    organizationId,
    name: names[5],
    value: "v".repeat(lastAtLimit),
  });
  const atLimit = await create();
  expect(atLimit.session?.sessionId).toBeTruthy();
  expect(await countSessions()).toBe(before + 2);

  // One byte above the limit.
  await credentials.setSessionSecret({
    organizationId,
    name: names[5],
    value: "v".repeat(lastAtLimit + 1),
  });
  await expect(create()).rejects.toMatchObject({ code: Code.InvalidArgument });
  expect(await countSessions()).toBe(before + 2);

  // A smaller selection of the same secrets still starts.
  await expect(
    sessions.createSession({
      organizationId,
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      firstMessage: "Check a smaller selection",
      sessionSecretIds: ids.slice(0, 5),
    }),
  ).resolves.toBeDefined();
  // A repeated ID counts once and unselected secrets do not count.
  await expect(
    sessions.createSession({
      organizationId,
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      firstMessage: "Check a repeated ID",
      sessionSecretIds: [ids[0], ids[0]],
    }),
  ).resolves.toBeDefined();
});

test("never returns secret values from the mock", async () => {
  const credentials = createClient(CredentialService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const { secret } = await credentials.setSessionSecret({
    organizationId,
    name: "PRIVATE_VALUE",
    value: "synthetic-private-value",
  });
  const listed = await credentials.listSessionSecrets({ organizationId });
  // Protobuf timestamps hold bigint seconds, which JSON.stringify rejects.
  const serialized = JSON.stringify([secret, listed], (_key, value) =>
    typeof value === "bigint" ? value.toString() : value,
  );
  expect(serialized).not.toContain("synthetic-private-value");
});

test.each([
  { holdTurns: true, ended: false },
  { holdTurns: false, ended: true },
])(
  "keeps a permission turn running after the reply only when holdTurns is $holdTurns",
  async ({ holdTurns, ended }) => {
    rs.useFakeTimers();
    try {
      const client = createClient(
        SessionService,
        createMockTransport({ agentStepMs: 20, holdTurns }),
      );
      const target = {
        organizationId: MOCK_IDS.acme,
        sessionId: MOCK_IDS.activeSession,
      };
      await client.sendMessage({ ...target, text: "Request permission" });
      await rs.advanceTimersByTimeAsync(20);
      const pending = (await client.listSessionEvents(target)).events.findLast(
        ({ event }) => event.case === "permissionRequest",
      )?.event;
      if (pending?.case !== "permissionRequest") {
        throw new Error("Missing pending permission fixture");
      }
      const before = (await client.listSessionEvents(target)).events.length;
      await client.answerPermission({
        ...target,
        permissionRequestId: pending.value.permissionRequestId,
        optionId: "allow",
      });
      await rs.advanceTimersByTimeAsync(100);

      const cases = async () =>
        (await client.listSessionEvents(target)).events
          .slice(before)
          .map(({ event }) => event.case);
      expect(await cases()).toEqual(
        expect.arrayContaining([
          "permissionResponse",
          "toolCallUpdate",
          "agentMessageChunk",
        ]),
      );
      expect((await cases()).includes("turnEnded")).toBe(ended);
      expect((await client.getSession(target)).session?.state).toBe(
        ended ? SessionState.WAITING_FOR_INPUT : SessionState.RUNNING,
      );

      if (!ended) {
        await client.cancelTurn({ ...target, clientMessageId: "cancel" });
        await rs.advanceTimersByTimeAsync(100);
        expect(await cases()).toContain("turnEnded");
        expect((await client.getSession(target)).session?.state).toBe(
          SessionState.WAITING_FOR_INPUT,
        );
      }
    } finally {
      rs.useRealTimers();
    }
  },
);

test("pauses an idle session after the organization pause delay", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  try {
    const stepMs = 10;
    const transport = createMockTransport({ agentStepMs: stepMs });
    const organizations = createClient(OrganizationService, transport);
    const sessions = createClient(SessionService, transport);
    const organizationId = MOCK_IDS.acme;
    const target = { organizationId, sessionId: MOCK_IDS.activeSession };
    const stateOf = async () =>
      (await sessions.getSession(target)).session?.state;
    const minute = 60_000;
    await organizations.updateOrganizationSettings({
      organizationId,
      updateMask: { paths: ["pause_delay"] },
      settings: { pauseDelay: durationFromMs(2 * minute) },
    });

    // The seeded session is idle; a turn that ends starts the idle period.
    const sent = await sessions.sendMessage({
      ...target,
      clientMessageId: "idle-1",
      text: "hello",
    });
    expect(sent.session?.state).not.toBe(SessionState.PAUSED);
    await rs.advanceTimersByTimeAsync(stepMs * 4);
    expect(await stateOf()).toBe(SessionState.WAITING_FOR_INPUT);

    // Before the delay nothing changes.
    await rs.advanceTimersByTimeAsync(2 * minute - stepMs * 6);
    expect(await stateOf()).toBe(SessionState.WAITING_FOR_INPUT);

    // A fresh turn replaces the timer, so the original deadline passes.
    await sessions.sendMessage({
      ...target,
      clientMessageId: "idle-2",
      text: "again",
    });
    await rs.advanceTimersByTimeAsync(stepMs * 4);
    expect(await stateOf()).toBe(SessionState.WAITING_FOR_INPUT);
    await rs.advanceTimersByTimeAsync(2 * minute - stepMs * 4);
    expect(await stateOf()).toBe(SessionState.WAITING_FOR_INPUT);

    // After the delay the session pauses in two steps and tells the watchers.
    const abort = new AbortController();
    const watched: SessionState[] = [];
    const watch = (async () => {
      for await (const response of sessions.watchSessions(
        { organizationId },
        { signal: abort.signal },
      )) {
        if (
          response.event.case === "session" &&
          response.event.value.sessionId === target.sessionId
        ) {
          watched.push(response.event.value.state);
        }
      }
    })().catch(() => {});
    await rs.advanceTimersByTimeAsync(stepMs * 2);
    await rs.advanceTimersByTimeAsync(stepMs * 4);
    abort.abort();
    await watch;
    expect(await stateOf()).toBe(SessionState.PAUSED);
    expect(watched).toContain(SessionState.PAUSED);
    const paused = (await sessions.getSession(target)).session;
    expect(paused?.pausedAt).toBeDefined();
    expect(paused?.scheduledDeletionTime).toBeDefined();
  } finally {
    rs.useRealTimers();
  }
});

test("does not pause a deleted session", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  try {
    const transport = createMockTransport({ agentStepMs: 10 });
    const sessions = createClient(SessionService, transport);
    const organizationId = MOCK_IDS.acme;
    const target = { organizationId, sessionId: MOCK_IDS.activeSession };
    await sessions.sendMessage({
      ...target,
      clientMessageId: "d-1",
      text: "hi",
    });
    await rs.advanceTimersByTimeAsync(100);
    expect((await sessions.getSession(target)).session?.state).toBe(
      SessionState.WAITING_FOR_INPUT,
    );
    // The fake clock counts every timer that anything creates while it is
    // installed, not only the timers of this session. An absolute count of
    // zero failed on loaded CI runners with one or two timers left, and the
    // failure did not reproduce locally. Compare with the count right before
    // the delete instead: removing the session must clear its idle pause timer
    // and nothing else changes the count. Remove this comparison only when the
    // source of the extra timers is known and gone.
    const timersBeforeDelete = rs.getTimerCount();
    expect(timersBeforeDelete).toBeGreaterThan(0);
    await sessions.deleteSession(target);
    expect(rs.getTimerCount()).toBe(timersBeforeDelete - 1);
    await rs.advanceTimersByTimeAsync(11 * 60_000);
    await expect(sessions.getSession(target)).rejects.toMatchObject({
      code: Code.NotFound,
    });
  } finally {
    rs.useRealTimers();
  }
});

test("pauses the seeded waiting session after the default pause delay without input", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  const abort = new AbortController();
  try {
    const stepMs = 10;
    const delayMs = 10 * 60_000;
    const sessions = createClient(
      SessionService,
      createMockTransport({ agentStepMs: stepMs }),
    );
    const organizationId = MOCK_IDS.acme;
    const target = { organizationId, sessionId: MOCK_IDS.activeSession };
    const stateOf = async () =>
      (await sessions.getSession(target)).session?.state;
    const listWatched: SessionState[] = [];
    const transcriptWatched: SessionState[] = [];
    const listWatch = (async () => {
      for await (const response of sessions.watchSessions(
        { organizationId },
        { signal: abort.signal },
      )) {
        if (
          response.event.case === "session" &&
          response.event.value.sessionId === target.sessionId
        ) {
          listWatched.push(response.event.value.state);
        }
      }
    })().catch(() => {});
    const transcriptWatch = (async () => {
      for await (const response of sessions.watchSession(target, {
        signal: abort.signal,
      })) {
        if (response.event.case === "session") {
          transcriptWatched.push(response.event.value.state);
        }
      }
    })().catch(() => {});

    expect(await stateOf()).toBe(SessionState.WAITING_FOR_INPUT);
    await rs.advanceTimersByTimeAsync(delayMs - 1);
    expect(await stateOf()).toBe(SessionState.WAITING_FOR_INPUT);
    await rs.advanceTimersByTimeAsync(1);
    expect(await stateOf()).toBe(SessionState.PAUSING);
    await rs.advanceTimersByTimeAsync(stepMs - 1);
    expect(await stateOf()).toBe(SessionState.PAUSING);
    await rs.advanceTimersByTimeAsync(1);
    expect(await stateOf()).toBe(SessionState.PAUSED);

    const paused = (await sessions.getSession(target)).session;
    const pausedAt = timestampMs(paused!.pausedAt!);
    expect(pausedAt).toBe(Date.now());
    expect(timestampMs(paused!.scheduledDeletionTime!)).toBe(
      pausedAt + 30 * 86_400_000,
    );
    for (const watched of [listWatched, transcriptWatched]) {
      expect(watched).toContain(SessionState.PAUSING);
      expect(watched.at(-1)).toBe(SessionState.PAUSED);
    }

    // The seeded permission is still open: answering it resumes the session
    // and settles that same request once.
    const { events } = await sessions.listSessionEvents(target);
    const permissionIds = events.flatMap(({ event }) =>
      event.case === "permissionRequest"
        ? [event.value.permissionRequestId]
        : [],
    );
    const permissionRequestId = permissionIds.at(-1)!;
    await sessions.answerPermission({
      ...target,
      permissionRequestId,
      optionId: "allow",
    });
    await rs.advanceTimersByTimeAsync(stepMs * 20);
    const answered = (await sessions.listSessionEvents(target)).events.filter(
      ({ event }) =>
        event.case === "permissionResponse" &&
        event.value.permissionRequestId === permissionRequestId,
    );
    expect(answered).toHaveLength(1);
    expect(await stateOf()).not.toBe(SessionState.PAUSED);
    abort.abort();
    await Promise.all([listWatch, transcriptWatch]);
  } finally {
    abort.abort();
    rs.useRealTimers();
  }
});

test("clears the seeded idle timer when the seeded session is deleted", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  try {
    const sessions = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 10 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    expect(rs.getTimerCount()).toBeGreaterThan(0);
    await sessions.deleteSession(target);
    expect(rs.getTimerCount()).toBe(0);
    await rs.advanceTimersByTimeAsync(11 * 60_000);
    await expect(sessions.getSession(target)).rejects.toMatchObject({
      code: Code.NotFound,
    });
  } finally {
    rs.useRealTimers();
  }
});

test("starts no idle timer for a seed that is already paused", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  const abort = new AbortController();
  try {
    const sessions = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 10, pauseSeededPermission: true }),
    );
    const organizationId = MOCK_IDS.acme;
    const target = { organizationId, sessionId: MOCK_IDS.activeSession };
    const watched: SessionState[] = [];
    const watch = (async () => {
      for await (const response of sessions.watchSessions(
        { organizationId },
        { signal: abort.signal },
      )) {
        if (
          response.event.case === "session" &&
          response.event.value.sessionId === target.sessionId
        ) {
          watched.push(response.event.value.state);
        }
      }
    })().catch(() => {});
    expect((await sessions.getSession(target)).session?.state).toBe(
      SessionState.PAUSED,
    );
    await rs.advanceTimersByTimeAsync(11 * 60_000);
    expect((await sessions.getSession(target)).session?.state).toBe(
      SessionState.PAUSED,
    );
    expect(watched).not.toContain(SessionState.PAUSING);
    abort.abort();
    await watch;
  } finally {
    abort.abort();
    rs.useRealTimers();
  }
});

test.each(["message", "permission answer"] as const)(
  "finishes the pause before it resumes for a %s accepted while pausing",
  async (input) => {
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    const abort = new AbortController();
    try {
      const stepMs = 10;
      const delayMs = 10 * 60_000;
      const sessions = createClient(
        SessionService,
        createMockTransport({ agentStepMs: stepMs }),
      );
      const organizationId = MOCK_IDS.acme;
      const target = { organizationId, sessionId: MOCK_IDS.activeSession };
      const stateOf = async () =>
        (await sessions.getSession(target)).session?.state;
      const transcript = async () =>
        (await sessions.listSessionEvents(target)).events;
      const permissionRequestId = (await transcript())
        .flatMap(({ event }) =>
          event.case === "permissionRequest"
            ? [event.value.permissionRequestId]
            : [],
        )
        .at(-1)!;
      const answer = (clientMessageId: string) =>
        sessions.answerPermission({
          ...target,
          clientMessageId,
          permissionRequestId,
          optionId: "allow",
        });
      // A message runs at once only without an open turn, so settle the
      // seeded request first and start a new idle period.
      if (input === "message") {
        await answer("settle");
        await rs.advanceTimersByTimeAsync(stepMs);
      }
      const submit = () =>
        input === "message"
          ? sessions.sendMessage({
              ...target,
              clientMessageId: "pausing",
              text: "while pausing",
            })
          : answer("pausing");
      const deliveries = async () =>
        (await transcript()).filter(({ event }) =>
          input === "message"
            ? event.case === "userMessageChunk" &&
              event.value.content?.block.case === "text" &&
              event.value.content.block.value === "while pausing"
            : event.case === "permissionResponse" &&
              event.value.permissionRequestId === permissionRequestId,
        ).length;

      const listWatched: SessionState[] = [];
      const transcriptWatched: SessionState[] = [];
      const listWatch = (async () => {
        for await (const response of sessions.watchSessions(
          { organizationId },
          { signal: abort.signal },
        )) {
          if (
            response.event.case === "session" &&
            response.event.value.sessionId === target.sessionId
          ) {
            listWatched.push(response.event.value.state);
          }
        }
      })().catch(() => {});
      const transcriptWatch = (async () => {
        for await (const response of sessions.watchSession(target, {
          signal: abort.signal,
        })) {
          if (response.event.case === "session") {
            transcriptWatched.push(response.event.value.state);
          }
        }
      })().catch(() => {});

      await rs.advanceTimersByTimeAsync(delayMs);
      expect(await stateOf()).toBe(SessionState.PAUSING);

      const accepted = await submit();
      expect(accepted.session?.state).toBe(SessionState.PAUSING);
      expect(await submit()).toEqual(accepted);
      await expect(sessions.resumeSession(target)).rejects.toMatchObject({
        code: Code.FailedPrecondition,
      });
      expect(await stateOf()).toBe(SessionState.PAUSING);
      expect(await deliveries()).toBe(0);

      await rs.advanceTimersByTimeAsync(stepMs);
      expect(await stateOf()).toBe(SessionState.RESUMING);
      expect(await deliveries()).toBe(0);

      await rs.advanceTimersByTimeAsync(stepMs * 20);
      expect(await deliveries()).toBe(1);
      expect(await submit()).toEqual(accepted);
      await rs.advanceTimersByTimeAsync(stepMs * 20);
      expect(await deliveries()).toBe(1);
      for (const watched of [listWatched, transcriptWatched]) {
        const pausing = watched.indexOf(SessionState.PAUSING);
        expect(watched.slice(pausing, pausing + 3)).toEqual([
          SessionState.PAUSING,
          SessionState.PAUSED,
          SessionState.RESUMING,
        ]);
      }

      abort.abort();
      await Promise.all([listWatch, transcriptWatch]);
    } finally {
      abort.abort();
      rs.useRealTimers();
    }
  },
);

test("keeps every accepted message pending while a paused session resumes", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.pausedSession,
    };
    const userTexts = async () =>
      (await client.listSessionEvents(target)).events.flatMap(({ event }) =>
        event.case === "userMessageChunk" &&
        event.value.content?.block.case === "text"
          ? [event.value.content.block.value]
          : [],
      );
    const seeded = await userTexts();

    const first = await client.sendMessage({
      ...target,
      clientMessageId: "first",
      text: "First prompt",
    });
    expect(first.session?.state).toBe(SessionState.RESUMING);
    // The second send arrives while the resume is still in progress.
    await rs.advanceTimersByTimeAsync(5);
    const second = await client.sendMessage({
      ...target,
      clientMessageId: "second",
      text: "Second prompt",
    });
    expect(second.session?.state).toBe(SessionState.RESUMING);
    expect(await userTexts()).toEqual(seeded);

    await rs.advanceTimersByTimeAsync(200);
    expect(await userTexts()).toEqual([
      ...seeded,
      "First prompt",
      "Second prompt",
    ]);

    // Replaying either accepted ID appends nothing.
    expect(
      await client.sendMessage({
        ...target,
        clientMessageId: "first",
        text: "First prompt",
      }),
    ).toEqual(first);
    expect(
      await client.sendMessage({
        ...target,
        clientMessageId: "second",
        text: "Second prompt",
      }),
    ).toEqual(second);
    await rs.advanceTimersByTimeAsync(200);
    expect(await userTexts()).toEqual([
      ...seeded,
      "First prompt",
      "Second prompt",
    ]);
  } finally {
    rs.useRealTimers();
  }
});

test("applies the first permission answer accepted while the session resumes", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20, pauseSeededPermission: true }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    const { events } = await client.listSessionEvents(target);
    const pending = events.findLast(
      ({ event }) => event.case === "permissionRequest",
    )?.event;
    if (pending?.case !== "permissionRequest") {
      throw new Error("Missing pending permission fixture");
    }
    const request = {
      ...target,
      permissionRequestId: pending.value.permissionRequestId,
    };
    const responses = async () =>
      (await client.listSessionEvents(target)).events.flatMap(({ event }) =>
        event.case === "permissionResponse" ? [event.value] : [],
      );

    const answered = (await responses()).length;
    const first = await client.answerPermission({
      ...request,
      clientMessageId: "answer",
      optionId: "allow",
    });
    expect(first.session?.state).toBe(SessionState.RESUMING);
    // An answer under another ID cannot overtake the first one, whatever its
    // option, and a retry under the first ID returns the first result.
    await expect(
      client.answerPermission({
        ...request,
        clientMessageId: "other-choice",
        optionId: "reject",
      }),
    ).rejects.toMatchObject({ code: Code.FailedPrecondition });
    await expect(
      client.answerPermission({
        ...request,
        clientMessageId: "other-id",
        optionId: "allow",
      }),
    ).rejects.toMatchObject({ code: Code.FailedPrecondition });
    expect(
      await client.answerPermission({
        ...request,
        clientMessageId: "answer",
        optionId: "allow",
      }),
    ).toEqual(first);
    expect(await responses()).toHaveLength(answered);

    await rs.advanceTimersByTimeAsync(100);
    expect((await responses()).slice(answered)).toMatchObject([
      { outcome: PermissionOutcome.SELECTED, optionId: "allow" },
    ]);
    await expect(
      client.answerPermission({
        ...request,
        clientMessageId: "late-choice",
        optionId: "reject",
      }),
    ).rejects.toMatchObject({ code: Code.FailedPrecondition });
  } finally {
    rs.useRealTimers();
  }
});

test("returns the first result when a permission answer is retried after its reply was lost", async () => {
  rs.useFakeTimers();
  try {
    let dropReply = true;
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    const pending = (await client.listSessionEvents(target)).events.findLast(
      ({ event }) => event.case === "permissionRequest",
    )?.event;
    if (pending?.case !== "permissionRequest") {
      throw new Error("Missing pending permission fixture");
    }
    const request = {
      ...target,
      permissionRequestId: pending.value.permissionRequestId,
      clientMessageId: "answer",
      optionId: "allow",
    };
    const responses = async () =>
      (await client.listSessionEvents(target)).events.flatMap(({ event }) =>
        event.case === "permissionResponse" ? [event.value] : [],
      );
    const before = (await responses()).length;

    // The first reply is lost after the mock accepted the answer.
    const answer = async () => {
      const reply = await client.answerPermission(request);
      if (dropReply) {
        dropReply = false;
        throw new ConnectError("answer response was lost", Code.Unavailable);
      }
      return reply;
    };
    await expect(answer()).rejects.toMatchObject({ code: Code.Unavailable });
    const retried = await answer();
    expect(retried.session).toBeDefined();
    await rs.advanceTimersByTimeAsync(100);
    expect((await responses()).slice(before)).toMatchObject([
      {
        permissionRequestId: request.permissionRequestId,
        outcome: PermissionOutcome.SELECTED,
        optionId: "allow",
      },
    ]);

    // The settled request rejects a different choice under a new ID.
    await expect(
      client.answerPermission({
        ...request,
        clientMessageId: "other-choice",
        optionId: "reject",
      }),
    ).rejects.toMatchObject({ code: Code.FailedPrecondition });
    // A replay of the accepted ID still returns the first result.
    expect(await client.answerPermission(request)).toEqual(retried);
    expect(await responses()).toHaveLength(before + 1);
  } finally {
    rs.useRealTimers();
  }
});

test("applies startup inputs in creation order after the mock hello", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const start = {
      organizationId: MOCK_IDS.acme,
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
    };
    const startSession = async (firstMessage: string) => {
      const { session } = await client.createSession({
        ...start,
        firstMessage,
      });
      if (!session) throw new Error("Expected a created session");
      return {
        organizationId: start.organizationId,
        sessionId: session.sessionId,
      };
    };
    const kinds = async (target: {
      organizationId: string;
      sessionId: string;
    }) =>
      (await client.listSessionEvents(target)).events.map(({ event }) =>
        event.case === "userMessageChunk" &&
        event.value.content?.block.case === "text"
          ? `user:${event.value.content.block.value}`
          : event.case === "modeChanged"
            ? `mode:${PermissionMode[event.value.permissionMode]}`
            : (event.case ?? ""),
      );

    const target = await startSession("First prompt");
    const followUp = await client.sendMessage({
      ...target,
      clientMessageId: "follow-up",
      text: "Follow-up prompt",
    });
    expect(followUp.session?.state).toBe(SessionState.QUEUED);
    const changed = await client.setSessionMode({
      ...target,
      clientMessageId: "ask",
      mode: { case: "permissionMode", value: PermissionMode.ASK },
    });
    expect(changed.session?.state).toBe(SessionState.QUEUED);

    // No turn and no mode change before hello.
    await rs.advanceTimersByTimeAsync(30);
    expect(await kinds(target)).toEqual([]);
    expect((await client.getSession(target)).session?.permissionMode).toBe(
      PermissionMode.AUTO_APPROVE,
    );

    await rs.advanceTimersByTimeAsync(300);
    const log = await kinds(target);
    expect(log.filter((kind) => kind.startsWith("user:"))).toEqual([
      "user:First prompt",
      "user:Follow-up prompt",
    ]);
    expect(log.indexOf("hello")).toBe(0);
    // The startup event reports the mode in effect at that time; the queued
    // change appears afterwards, in creation order.
    expect(log.filter((kind) => kind.startsWith("mode:"))).toEqual([
      "mode:AUTO_APPROVE",
      "mode:ASK",
    ]);
    expect(log.indexOf("user:Follow-up prompt")).toBeLessThan(
      log.indexOf("mode:ASK"),
    );
    expect((await client.getSession(target)).session?.permissionMode).toBe(
      PermissionMode.ASK,
    );

    // A change accepted before the follow-up governs it.
    const second = await startSession("First prompt");
    await client.setSessionMode({
      ...second,
      clientMessageId: "ask",
      mode: { case: "permissionMode", value: PermissionMode.ASK },
    });
    await client.sendMessage({
      ...second,
      clientMessageId: "permission",
      text: "Request permission",
    });
    await rs.advanceTimersByTimeAsync(300);
    const secondLog = await kinds(second);
    expect(secondLog.indexOf("mode:ASK")).toBeLessThan(
      secondLog.indexOf("user:Request permission"),
    );
    expect(secondLog).toContain("permissionRequest");
    expect(secondLog).not.toContain("permissionResponse");
    expect((await client.getSession(second)).session?.state).toBe(
      SessionState.WAITING_FOR_INPUT,
    );

    // A startup without inputs is unchanged.
    const control = await startSession("Only prompt");
    await rs.advanceTimersByTimeAsync(300);
    expect(
      (await kinds(control)).filter((kind) => kind.startsWith("user:")),
    ).toEqual(["user:Only prompt"]);
    expect((await client.getSession(control)).session?.state).toBe(
      SessionState.WAITING_FOR_INPUT,
    );
  } finally {
    rs.useRealTimers();
  }
});

test("skips the idle between the first turn and a follow-up held behind a mode change", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const startSession = async (firstMessage: string) => {
      const { session } = await client.createSession({
        organizationId: MOCK_IDS.acme,
        vendor: AgentVendor.CLAUDE_CODE,
        runnerProfileId: MOCK_IDS.linuxProfile,
        firstMessage,
      });
      if (!session) throw new Error("Expected a created session");
      return {
        organizationId: MOCK_IDS.acme,
        sessionId: session.sessionId,
      };
    };
    const setAsk = (target: { organizationId: string; sessionId: string }) =>
      client.setSessionMode({
        ...target,
        clientMessageId: "ask",
        mode: { case: "permissionMode", value: PermissionMode.ASK },
      });
    const send = (
      target: { organizationId: string; sessionId: string },
      text: string,
    ) => client.sendMessage({ ...target, clientMessageId: text, text });
    const settledState = async (target: {
      organizationId: string;
      sessionId: string;
    }) => (await client.getSession(target)).session?.state;

    // A mode change first, then a follow-up: no idle between the two turns.
    const modeThenPrompt = await startSession("First prompt");
    await setAsk(modeThenPrompt);
    await send(modeThenPrompt, "Follow-up prompt");
    await rs.advanceTimersByTimeAsync(600);
    const modeThenPromptLog = await transcriptKinds(client, modeThenPrompt);
    const firstEnd = modeThenPromptLog.indexOf("ended:END_TURN");
    const secondUser = modeThenPromptLog.indexOf("user:Follow-up prompt");
    expect(firstEnd).toBeGreaterThanOrEqual(0);
    expect(secondUser).toBeGreaterThan(firstEnd);
    expect(modeThenPromptLog.slice(firstEnd, secondUser)).not.toContain(
      "state:IDLE",
    );
    expect(modeThenPromptLog.at(-1)).toBe("state:IDLE");
    expect(await settledState(modeThenPrompt)).toBe(
      SessionState.WAITING_FOR_INPUT,
    );

    // A follow-up first, then a mode change: unchanged, still no idle between.
    const promptThenMode = await startSession("First prompt");
    await send(promptThenMode, "Follow-up prompt");
    await setAsk(promptThenMode);
    await rs.advanceTimersByTimeAsync(600);
    const promptThenModeLog = await transcriptKinds(client, promptThenMode);
    const end = promptThenModeLog.indexOf("ended:END_TURN");
    const user = promptThenModeLog.indexOf("user:Follow-up prompt");
    expect(user).toBeGreaterThan(end);
    expect(promptThenModeLog.slice(end, user)).not.toContain("state:IDLE");
    expect(await settledState(promptThenMode)).toBe(
      SessionState.WAITING_FOR_INPUT,
    );

    // A mode change alone starts no turn, so the session reports idle.
    const modeOnly = await startSession("First prompt");
    await setAsk(modeOnly);
    await rs.advanceTimersByTimeAsync(600);
    const modeOnlyLog = await transcriptKinds(client, modeOnly);
    expect(modeOnlyLog.filter((kind) => kind === "state:IDLE")).toHaveLength(1);
    expect(
      modeOnlyLog.filter((kind) => kind === "ended:END_TURN"),
    ).toHaveLength(1);
    expect(await settledState(modeOnly)).toBe(SessionState.WAITING_FOR_INPUT);
  } finally {
    rs.useRealTimers();
  }
});

test("seeded transcripts report the session guest OS in hello", async () => {
  const client = createClient(SessionService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const { sessions } = await client.listSessions({
    organizationId,
    pageSize: 200,
  });
  // Every seed listed here must have its own hello, so another transcript on
  // the same guest OS cannot hide a missing one.
  const expectedHello: string[] = [
    MOCK_IDS.activeSession,
    MOCK_IDS.pausedSession,
    MOCK_IDS.endedSession,
    MOCK_IDS.installFailedSession,
    MOCK_IDS.disconnectedSession,
  ];
  const reported = new Set<GuestOs>();
  const withHello: string[] = [];
  for (const session of sessions) {
    // Other users' transcripts are not readable through the mock.
    if (session.ownerUserId !== MOCK_USER) continue;
    const { events } = await client.listSessionEvents({
      organizationId,
      sessionId: session.sessionId,
    });
    for (const { event } of events) {
      if (event.case !== "hello") continue;
      expect(event.value.guestOs).toBe(session.guestOs);
      reported.add(event.value.guestOs);
      withHello.push(session.sessionId);
    }
  }
  expect(withHello).toEqual(expect.arrayContaining(expectedHello));
  expect(reported).toEqual(new Set([GuestOs.LINUX, GuestOs.MACOS]));
});

/** Reads every page of the sessions of the mock user in the owner organization. */
async function listAllOwnerSessions() {
  const client = createClient(SessionService, createMockTransport());
  const all: Session[] = [];
  let pageToken = "";
  do {
    const page = await client.listSessions({
      organizationId: MOCK_IDS.acme,
      pageSize: 2,
      pageToken,
    });
    all.push(...page.sessions);
    pageToken = page.nextPageToken;
  } while (pageToken !== "");
  return all;
}

test("the owner organization seeds a session in every supported state", async () => {
  const all = await listAllOwnerSessions();
  const supported = Object.values(SessionState).filter(
    (value): value is SessionState =>
      typeof value === "number" && value !== SessionState.UNSPECIFIED,
  );
  expect(supported).toHaveLength(10);
  expect(new Set(all.map((session) => session.state))).toEqual(
    new Set(supported),
  );
  // No row appears twice across the pages.
  expect(new Set(all.map((s) => s.sessionId)).size).toBe(all.length);
});

test("the earlier seeded sessions keep their states", async () => {
  const all = await listAllOwnerSessions();
  const stateOf = (sessionId: string) =>
    all.find((session) => session.sessionId === sessionId)?.state;
  expect(stateOf(MOCK_IDS.activeSession)).toBe(SessionState.WAITING_FOR_INPUT);
  expect(stateOf(MOCK_IDS.pausedSession)).toBe(SessionState.PAUSED);
  expect(stateOf(MOCK_IDS.endedSession)).toBe(SessionState.ENDED);
  expect(stateOf(MOCK_IDS.installFailedSession)).toBe(SessionState.ENDED);
  expect(stateOf(MOCK_IDS.otherSession)).toBe(SessionState.RUNNING);
  expect(stateOf(MOCK_IDS.otherLongLabelSession)).toBe(SessionState.RUNNING);
  expect(stateOf(MOCK_IDS.disconnectedSession)).toBe(SessionState.DISCONNECTED);
});

test("the seeds of the transient states are consistent with their state", async () => {
  const all = await listAllOwnerSessions();
  const client = createClient(SessionService, createMockTransport());
  const seeds = [
    [MOCK_IDS.queuedSession, SessionState.QUEUED],
    [MOCK_IDS.startingSession, SessionState.STARTING],
    [MOCK_IDS.pausingSession, SessionState.PAUSING],
    [MOCK_IDS.resumeQueuedSession, SessionState.RESUME_QUEUED],
    [MOCK_IDS.resumingSession, SessionState.RESUMING],
  ] as const;
  for (const [sessionId, state] of seeds) {
    const session = all.find((row) => row.sessionId === sessionId);
    if (!session?.createdAt) throw new Error(`Expected ${sessionId} to exist`);
    expect(session.state).toBe(state);
    expect(session.ownerUserId).toBe(MOCK_USER);
    expect(session.label).not.toBe("");
    // A queued session has not started; every later state has.
    if (state === SessionState.QUEUED) {
      expect(session.startedAt).toBeUndefined();
    } else {
      if (!session.startedAt)
        throw new Error(`Expected ${sessionId} startedAt`);
      expect(timestampMs(session.createdAt)).toBeLessThan(
        timestampMs(session.startedAt),
      );
      expect(timestampMs(session.startedAt)).toBeLessThan(Date.now());
    }
    // `pausedAt` is set from the end of the pause until the agent is ready.
    expect(session.pausedAt !== undefined).toBe(
      state === SessionState.RESUME_QUEUED || state === SessionState.RESUMING,
    );
    expect(session.scheduledDeletionTime).toBeUndefined();
    expect(session.endedAt).toBeUndefined();
    // The guest sends hello after it starts, so a queued session has none.
    const { events } = await client.listSessionEvents({
      organizationId: MOCK_IDS.acme,
      sessionId,
    });
    const hellos = events.filter(({ event }) => event.case === "hello");
    expect(hellos).toHaveLength(state === SessionState.QUEUED ? 0 : 1);
    for (const { event } of hellos) {
      if (event.case === "hello") {
        expect(event.value.guestOs).toBe(session.guestOs);
      }
    }
  }
});

test("seeded ended sessions were created and started before they ended", async () => {
  const client = createClient(SessionService, createMockTransport());
  const { sessions } = await client.listSessions({
    organizationId: MOCK_IDS.acme,
    pageSize: 200,
  });
  const lifecycle = (sessionId: string) => {
    const session = sessions.find((row) => row.sessionId === sessionId);
    if (!session?.createdAt || !session.endedAt) {
      throw new Error(`Expected ${sessionId} to have createdAt and endedAt`);
    }
    return {
      created: timestampMs(session.createdAt),
      startedAt: session.startedAt,
      ended: timestampMs(session.endedAt),
    };
  };
  const exited = lifecycle(MOCK_IDS.endedSession);
  if (!exited.startedAt) {
    throw new Error("Expected the normally ended session to have startedAt");
  }
  const started = timestampMs(exited.startedAt);
  expect(exited.created).toBeLessThan(started);
  expect(started).toBeLessThan(exited.ended);
  // A session that never started (START_FAILED) has no `startedAt`.
  const failed = lifecycle(MOCK_IDS.installFailedSession);
  expect(failed.startedAt).toBeUndefined();
  expect(failed.created).toBeLessThan(failed.ended);
});

test.each([
  [MOCK_IDS.linuxProfile, GuestOs.LINUX],
  [MOCK_IDS.macosProfile, GuestOs.MACOS],
])(
  "a new session on profile %s reports guest OS %i in hello",
  async (runnerProfileId, guestOs) => {
    rs.useFakeTimers();
    try {
      const client = createClient(
        SessionService,
        createMockTransport({ agentStepMs: 20 }),
      );
      const { session } = await client.createSession({
        organizationId: MOCK_IDS.acme,
        vendor: AgentVendor.CLAUDE_CODE,
        runnerProfileId,
        firstMessage: "Hi",
      });
      if (!session) throw new Error("Expected a created session");
      expect(session.guestOs).toBe(guestOs);
      await rs.advanceTimersByTimeAsync(300);
      const { events } = await client.listSessionEvents({
        organizationId: MOCK_IDS.acme,
        sessionId: session.sessionId,
      });
      const hello = events.find(({ event }) => event.case === "hello")?.event;
      if (hello?.case !== "hello") throw new Error("Expected a hello event");
      expect(hello.value.guestOs).toBe(guestOs);
    } finally {
      rs.useRealTimers();
    }
  },
);

test("setVendorCredential rejects invalid input and keeps the saved row", async () => {
  const client = createClient(CredentialService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const encode = (text: string) => new TextEncoder().encode(text);
  const savedRows = async () =>
    (await client.listVendorCredentials({ organizationId })).credentials;
  const codexRow = async () =>
    (await savedRows()).find((c) => c.vendor === AgentVendor.OPENAI_CODEX);

  const original = await client.setVendorCredential({
    organizationId,
    scope: CredentialScope.USER,
    vendor: AgentVendor.OPENAI_CODEX,
    kind: VendorCredentialKind.CODEX_AUTH_JSON,
    value: encode('{"tokens":{}}'),
  });
  const before = await savedRows();

  const oversized = encode(`{"pad":"${"a".repeat(64 * 1024)}"}`);
  const invalid: [string, VendorCredentialKind, Uint8Array, AgentVendor?][] = [
    ["array", VendorCredentialKind.CODEX_AUTH_JSON, encode("[]")],
    ["scalar", VendorCredentialKind.CODEX_AUTH_JSON, encode("42")],
    ["null", VendorCredentialKind.CODEX_AUTH_JSON, encode("null")],
    ["not JSON", VendorCredentialKind.CODEX_AUTH_JSON, encode("{nope")],
    [
      "invalid UTF-8",
      VendorCredentialKind.CODEX_AUTH_JSON,
      new Uint8Array([0x7b, 0xff, 0x7d]),
    ],
    [
      "leading UTF-8 byte order mark",
      VendorCredentialKind.CODEX_AUTH_JSON,
      new Uint8Array([0xef, 0xbb, 0xbf, ...encode("{}")]),
    ],
    ["oversized", VendorCredentialKind.CODEX_AUTH_JSON, oversized],
    ["mismatched kind", VendorCredentialKind.CLAUDE_OAUTH_TOKEN, encode("x")],
    ["unspecified kind", VendorCredentialKind.UNSPECIFIED, encode("x")],
    [
      "Claude with a Codex kind",
      VendorCredentialKind.CODEX_AUTH_JSON,
      encode("{}"),
      AgentVendor.CLAUDE_CODE,
    ],
  ];
  for (const [, kind, value, vendor] of invalid) {
    await expect(
      client.setVendorCredential({
        organizationId,
        scope: CredentialScope.USER,
        vendor: vendor ?? AgentVendor.OPENAI_CODEX,
        kind,
        value,
      }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
  }
  // Unspecified (zero) and unknown enum numbers for scope and vendor.
  const validValue = encode('{"tokens":{}}');
  for (const scope of [CredentialScope.UNSPECIFIED, 99]) {
    await expect(
      client.setVendorCredential({
        organizationId,
        scope,
        vendor: AgentVendor.OPENAI_CODEX,
        kind: VendorCredentialKind.CODEX_AUTH_JSON,
        value: validValue,
      }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
  }
  for (const vendor of [AgentVendor.UNSPECIFIED, 99]) {
    await expect(
      client.setVendorCredential({
        organizationId,
        scope: CredentialScope.USER,
        vendor,
        kind: VendorCredentialKind.CODEX_AUTH_JSON,
        value: validValue,
      }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
  }
  expect(await savedRows()).toEqual(before);
  expect((await codexRow())?.vendorCredentialId).toBe(
    original.credential?.vendorCredentialId,
  );

  const replaced = await client.setVendorCredential({
    organizationId,
    scope: CredentialScope.USER,
    vendor: AgentVendor.OPENAI_CODEX,
    kind: VendorCredentialKind.CODEX_AUTH_JSON,
    value: encode('{"tokens":{"refresh":"synthetic"}}'),
  });
  expect(replaced.credential?.vendorCredentialId).not.toBe(
    original.credential?.vendorCredentialId,
  );
  expect((await codexRow())?.vendorCredentialId).toBe(
    replaced.credential?.vendorCredentialId,
  );
});

test("replacing or deleting a credential removes its organization index entry", async () => {
  let index: ReadonlyMap<string, string> | undefined;
  const client = createClient(
    CredentialService,
    createMockTransport({
      credentialIndexFixture: (credentialIndex) => {
        index = credentialIndex;
      },
    }),
  );
  if (index === undefined) throw new Error("Expected the credential index");
  const liveIndex = index;
  const organizationId = MOCK_IDS.acme;
  const encode = (text: string) => new TextEncoder().encode(text);
  const save = (scope: CredentialScope, text = '{"tokens":{}}') =>
    client.setVendorCredential({
      organizationId,
      scope,
      vendor: AgentVendor.OPENAI_CODEX,
      kind: VendorCredentialKind.CODEX_AUTH_JSON,
      value: encode(text),
    });
  const idOf = (response: Awaited<ReturnType<typeof save>>) => {
    const id = response.credential?.vendorCredentialId;
    if (id === undefined) throw new Error("Expected a saved credential");
    return id;
  };
  const listedIds = async () =>
    (await client.listVendorCredentials({ organizationId })).credentials
      .filter((c) => c.vendor === AgentVendor.OPENAI_CODEX)
      .map((c) => c.vendorCredentialId);
  const seededSize = liveIndex.size;

  // Another scope in the same organization must stay untouched by the user
  // credential below.
  const organizationCredential = idOf(await save(CredentialScope.ORGANIZATION));
  expect(liveIndex.size).toBe(seededSize + 1);

  const first = idOf(await save(CredentialScope.USER));
  expect(liveIndex.get(first)).toBe(organizationId);
  expect(liveIndex.size).toBe(seededSize + 2);

  // A rejected replacement keeps the saved row and its index entry.
  await expect(
    client.setVendorCredential({
      organizationId,
      scope: CredentialScope.USER,
      vendor: AgentVendor.OPENAI_CODEX,
      kind: VendorCredentialKind.CODEX_AUTH_JSON,
      value: encode("[]"),
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  expect(liveIndex.get(first)).toBe(organizationId);
  expect(liveIndex.size).toBe(seededSize + 2);

  // Each replacement retires the old ID instead of leaving it behind.
  const second = idOf(await save(CredentialScope.USER, '{"tokens":{"a":1}}'));
  const third = idOf(await save(CredentialScope.USER, '{"tokens":{"a":2}}'));
  expect(liveIndex.has(first)).toBe(false);
  expect(liveIndex.has(second)).toBe(false);
  expect(liveIndex.get(third)).toBe(organizationId);
  expect(liveIndex.get(organizationCredential)).toBe(organizationId);
  expect(liveIndex.size).toBe(seededSize + 2);
  expect((await listedIds()).sort()).toEqual(
    [organizationCredential, third].sort(),
  );

  // Deleting removes the entry too, and a recreated row gets a fresh one.
  await client.deleteVendorCredential({
    organizationId,
    vendorCredentialId: third,
  });
  expect(liveIndex.has(third)).toBe(false);
  expect(liveIndex.size).toBe(seededSize + 1);
  await expect(
    client.deleteVendorCredential({
      organizationId,
      vendorCredentialId: third,
    }),
  ).rejects.toMatchObject({ code: Code.NotFound });
  expect(liveIndex.size).toBe(seededSize + 1);
  const recreated = idOf(await save(CredentialScope.USER));
  expect(liveIndex.get(recreated)).toBe(organizationId);
  expect(liveIndex.size).toBe(seededSize + 2);
  expect((await listedIds()).sort()).toEqual(
    [organizationCredential, recreated].sort(),
  );
});

test("registerPushSubscription accepts 100 and rejects 101 code points in the label", async () => {
  const client = createClient(NotificationService, createMockTransport());
  const register = (endpoint: string, label: string) =>
    client.registerPushSubscription({
      endpoint: `https://push.example.com/send/${endpoint}`,
      p256dhKey: "browser-key",
      authKey: "auth-key",
      label,
    });
  // An emoji is one code point and two UTF-16 units, so the limit is not the
  // string length.
  const labels = {
    ascii: "a".repeat(100),
    emoji: "\u{1F600}".repeat(100),
  };
  const accepted = [];
  for (const [name, label] of Object.entries(labels)) {
    const { subscription } = await register(name, label);
    expect(subscription?.label).toBe(label);
    accepted.push(subscription);
  }
  expect([...labels.emoji]).toHaveLength(100);
  expect(labels.emoji.length).toBe(200);

  const tooLong = {
    ascii: `${labels.ascii}a`,
    emoji: `${labels.emoji}\u{1F600}`,
    // The label of a new endpoint and the label of an endpoint that is
    // already registered both fail.
    replay: `${labels.ascii}a`,
  };
  for (const [name, label] of Object.entries(tooLong)) {
    await expect(
      register(name === "replay" ? "ascii" : `${name}-new`, label),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
  }
  expect((await client.listPushSubscriptions({})).subscriptions).toEqual(
    accepted,
  );

  // A valid replay still returns the stored row.
  const { subscription: replayed } = await register("ascii", labels.ascii);
  expect(replayed).toEqual(accepted[0]);
});

/** Reads the transcript as short labels, so a test can assert event order. */
async function transcriptKinds(
  client: ReturnType<typeof createClient<typeof SessionService>>,
  target: { organizationId: string; sessionId: string },
  afterSequence?: bigint,
) {
  const { events } = await client.listSessionEvents({
    ...target,
    afterSequence,
  });
  return events.map(({ event }) => {
    switch (event.case) {
      case "userMessageChunk":
      case "agentMessageChunk":
        return event.value.content?.block.case === "text"
          ? `${event.case === "userMessageChunk" ? "user" : "agent"}:${event.value.content.block.value}`
          : event.case;
      case "sessionState":
        return `state:${AgentActivity[event.value.state]}`;
      case "turnEnded":
        return `ended:${StopReason[event.value.stopReason]}`;
      default:
        return event.case ?? "";
    }
  });
}

async function lastSequence(
  client: ReturnType<typeof createClient<typeof SessionService>>,
  target: { organizationId: string; sessionId: string },
) {
  return (await client.listSessionEvents(target)).events.at(-1)?.sequence;
}

test("runs two prompts accepted before the first reply in order without an idle between them", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    const after = await lastSequence(client, target);

    await client.sendMessage({ ...target, clientMessageId: "a", text: "A" });
    await client.sendMessage({ ...target, clientMessageId: "b", text: "B" });
    // Prompt B waits: only A is in the transcript while A runs.
    expect(await transcriptKinds(client, target, after)).toEqual([
      "user:A",
      "state:WORKING",
    ]);

    await rs.advanceTimersByTimeAsync(200);
    expect(await transcriptKinds(client, target, after)).toEqual([
      "user:A",
      "state:WORKING",
      "agent:I read your message: A",
      "ended:END_TURN",
      "user:B",
      "state:WORKING",
      "agent:I read your message: B",
      "ended:END_TURN",
      "state:IDLE",
    ]);
    expect((await client.getSession(target)).session?.state).toBe(
      SessionState.WAITING_FOR_INPUT,
    );

    // Replaying an accepted ID adds nothing.
    await client.sendMessage({ ...target, clientMessageId: "a", text: "A" });
    await rs.advanceTimersByTimeAsync(200);
    expect(
      (await transcriptKinds(client, target, after)).filter(
        (kind) => kind === "user:A",
      ),
    ).toHaveLength(1);
  } finally {
    rs.useRealTimers();
  }
});

test("runs a single prompt as before and reports idle after it", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    const after = await lastSequence(client, target);
    await client.sendMessage({ ...target, clientMessageId: "a", text: "A" });
    await rs.advanceTimersByTimeAsync(200);
    expect(await transcriptKinds(client, target, after)).toEqual([
      "user:A",
      "state:WORKING",
      "agent:I read your message: A",
      "ended:END_TURN",
      "state:IDLE",
    ]);
  } finally {
    rs.useRealTimers();
  }
});

test("delivers a paused send and a send during the resume once each, in order", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.pausedSession,
    };
    const after = await lastSequence(client, target);
    const a = await client.sendMessage({
      ...target,
      clientMessageId: "a",
      text: "A",
    });
    expect(a.session?.state).toBe(SessionState.RESUMING);
    await rs.advanceTimersByTimeAsync(5);
    const b = await client.sendMessage({
      ...target,
      clientMessageId: "b",
      text: "B",
    });
    expect(b.session?.state).toBe(SessionState.RESUMING);
    expect(await transcriptKinds(client, target, after)).toEqual([]);

    await rs.advanceTimersByTimeAsync(300);
    const log = await transcriptKinds(client, target, after);
    expect(log).toEqual([
      "user:A",
      "state:WORKING",
      "agent:I read your message: A",
      "ended:END_TURN",
      "user:B",
      "state:WORKING",
      "agent:I read your message: B",
      "ended:END_TURN",
      "state:IDLE",
    ]);

    // A retry of either accepted ID returns the first snapshot and adds nothing.
    expect(
      await client.sendMessage({ ...target, clientMessageId: "a", text: "A" }),
    ).toEqual(a);
    expect(
      await client.sendMessage({ ...target, clientMessageId: "b", text: "B" }),
    ).toEqual(b);
    await rs.advanceTimersByTimeAsync(300);
    expect(await transcriptKinds(client, target, after)).toEqual(log);
  } finally {
    rs.useRealTimers();
  }
});

test("keeps a follow-up sent during startup behind hello and the first turn", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const { session } = await client.createSession({
      organizationId: MOCK_IDS.acme,
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      firstMessage: "First",
    });
    if (!session) throw new Error("Expected a created session");
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: session.sessionId,
    };
    const followUp = await client.sendMessage({
      ...target,
      clientMessageId: "follow-up",
      text: "Second",
    });
    expect(followUp.session?.state).toBe(SessionState.QUEUED);

    await rs.advanceTimersByTimeAsync(500);
    const log = (await transcriptKinds(client, target)).filter(
      (kind) =>
        kind === "hello" ||
        kind.startsWith("user:") ||
        kind.startsWith("ended:") ||
        kind === "state:IDLE",
    );
    expect(log).toEqual([
      "hello",
      "user:First",
      "ended:END_TURN",
      "user:Second",
      "ended:END_TURN",
      "state:IDLE",
    ]);
  } finally {
    rs.useRealTimers();
  }
});

test("drops the queued prompts when CancelTurn ends the active turn", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20, holdTurns: true }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    const after = await lastSequence(client, target);
    await client.sendMessage({ ...target, clientMessageId: "a", text: "A" });
    await client.sendMessage({ ...target, clientMessageId: "b", text: "B" });
    await client.sendMessage({ ...target, clientMessageId: "c", text: "C" });
    await rs.advanceTimersByTimeAsync(200);
    // The held turn A keeps B and C pending.
    expect(await transcriptKinds(client, target, after)).toEqual([
      "user:A",
      "state:WORKING",
      "agent:I read your message: A",
    ]);

    await client.cancelTurn({ ...target, clientMessageId: "stop-a" });
    // The turn ends as cancelled and the session goes idle: neither queued
    // prompt appears, now or later.
    const cancelled = [
      "user:A",
      "state:WORKING",
      "agent:I read your message: A",
      "ended:CANCELLED",
      "state:IDLE",
    ];
    expect(await transcriptKinds(client, target, after)).toEqual(cancelled);
    expect((await client.getSession(target)).session?.state).toBe(
      SessionState.WAITING_FOR_INPUT,
    );
    await rs.advanceTimersByTimeAsync(500);
    expect(await transcriptKinds(client, target, after)).toEqual(cancelled);

    // A prompt sent afterwards starts a new turn as usual.
    await client.sendMessage({ ...target, clientMessageId: "d", text: "D" });
    await rs.advanceTimersByTimeAsync(200);
    expect((await transcriptKinds(client, target, after)).slice(5)).toEqual([
      "user:D",
      "state:WORKING",
      "agent:I read your message: D",
    ]);
    expect((await client.getSession(target)).session?.state).toBe(
      SessionState.RUNNING,
    );
    await client.cancelTurn({ ...target, clientMessageId: "stop-d" });
    expect((await transcriptKinds(client, target, after)).slice(-2)).toEqual([
      "ended:CANCELLED",
      "state:IDLE",
    ]);
  } finally {
    rs.useRealTimers();
  }
});

test("delivers a CancelTurn accepted during startup after the first prompt and replays it", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20, holdTurns: true }),
    );
    const { session } = await client.createSession({
      organizationId: MOCK_IDS.acme,
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      firstMessage: "First",
    });
    if (!session) throw new Error("Expected a created session");
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: session.sessionId,
    };
    // The session is still QUEUED: no turn is active yet, but the cancel is
    // evaluated when the first prompt has started its held turn.
    const cancel = { ...target, clientMessageId: "stop-first" };
    const first = await client.cancelTurn(cancel);
    expect(first.session?.state).toBe(SessionState.QUEUED);
    expect(await transcriptKinds(client, target)).not.toContain(
      "inputRejected",
    );

    await rs.advanceTimersByTimeAsync(500);
    const log = (await transcriptKinds(client, target)).filter(
      (kind) =>
        kind === "hello" ||
        kind.startsWith("user:") ||
        kind.startsWith("ended:") ||
        kind === "state:IDLE" ||
        kind === "inputRejected",
    );
    expect(log).toEqual([
      "hello",
      "user:First",
      "ended:CANCELLED",
      "state:IDLE",
    ]);
    expect((await client.getSession(target)).session?.state).toBe(
      SessionState.WAITING_FOR_INPUT,
    );

    // Retrying the same clientMessageId replays the first result and does
    // not deliver the cancel again.
    expect(await client.cancelTurn(cancel)).toEqual(first);
    await rs.advanceTimersByTimeAsync(500);
    expect(
      (await transcriptKinds(client, target)).filter(
        (kind) => kind === "ended:CANCELLED" || kind === "inputRejected",
      ),
    ).toEqual(["ended:CANCELLED"]);
  } finally {
    rs.useRealTimers();
  }
});

test("keeps a prompt accepted after a startup CancelTurn behind the cancel", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20, holdTurns: true }),
    );
    const { session } = await client.createSession({
      organizationId: MOCK_IDS.acme,
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      firstMessage: "First",
    });
    if (!session) throw new Error("Expected a created session");
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: session.sessionId,
    };
    await client.sendMessage({
      ...target,
      clientMessageId: "before",
      text: "Before",
    });
    await client.cancelTurn({ ...target, clientMessageId: "stop" });
    await client.sendMessage({
      ...target,
      clientMessageId: "after",
      text: "After",
    });

    await rs.advanceTimersByTimeAsync(500);
    const log = (await transcriptKinds(client, target)).filter(
      (kind) => kind.startsWith("user:") || kind.startsWith("ended:"),
    );
    // The cancel drops the prompt that waited behind the first turn, and the
    // prompt accepted after the cancel starts a new (held) turn.
    expect(log).toEqual(["user:First", "ended:CANCELLED", "user:After"]);
  } finally {
    rs.useRealTimers();
  }
});

test("rejects a fresh CancelTurn on an idle session with NO_ACTIVE_TURN once and replays a retry", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    // The seeded turn is open: a message replaces it and ends on its own, so
    // the session is idle afterwards.
    await client.sendMessage({ ...target, clientMessageId: "m", text: "M" });
    await rs.advanceTimersByTimeAsync(300);
    expect((await client.getSession(target)).session?.state).toBe(
      SessionState.WAITING_FOR_INPUT,
    );
    const after = await lastSequence(client, target);
    const cancel = { ...target, clientMessageId: "idle-stop" };
    const first = await client.cancelTurn(cancel);
    await rs.advanceTimersByTimeAsync(100);
    const rejections = async () =>
      (
        await client.listSessionEvents({ ...target, afterSequence: after })
      ).events
        .map(({ event }) => event)
        .filter((event) => event.case === "inputRejected");
    expect(await rejections()).toHaveLength(1);
    expect((await rejections())[0].value).toMatchObject({
      inputId: "idle-stop",
      reason: InputRejectionReason.NO_ACTIVE_TURN,
    });

    expect(await client.cancelTurn(cancel)).toEqual(first);
    await rs.advanceTimersByTimeAsync(100);
    expect(await rejections()).toHaveLength(1);
  } finally {
    rs.useRealTimers();
  }
});

test("keeps CancelTurn on the newer turn after the replaced seeded turn gets its permission answer", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    const after = await lastSequence(client, target);
    // A prompt replaces the seeded turn that waits for a permission answer.
    await client.sendMessage({ ...target, clientMessageId: "a", text: "A" });
    // Answering the replaced turn must not make it the Stop target again.
    await client.answerPermission({
      ...target,
      permissionRequestId: "perm-2",
      optionId: "allow",
    });
    await client.cancelTurn({ ...target, clientMessageId: "stop-a" });
    // The cancelled turn A never reaches its delayed agent reply.
    await rs.advanceTimersByTimeAsync(300);
    const kinds = await transcriptKinds(client, target, after);
    expect(kinds).toContain("user:A");
    expect(kinds).not.toContain("agent:I read your message: A");
    expect(kinds.filter((kind) => kind === "ended:CANCELLED")).toHaveLength(1);
    expect(kinds.indexOf("ended:CANCELLED")).toBeGreaterThan(
      kinds.indexOf("user:A"),
    );
  } finally {
    rs.useRealTimers();
  }
});

test("keeps a queued prompt pending while a turn waits for a permission answer", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    await client.setSessionMode({
      ...target,
      clientMessageId: "ask",
      mode: { case: "permissionMode", value: PermissionMode.ASK },
    });
    const after = await lastSequence(client, target);
    await client.sendMessage({
      ...target,
      clientMessageId: "a",
      text: "Request permission",
    });
    await client.sendMessage({ ...target, clientMessageId: "b", text: "B" });
    await rs.advanceTimersByTimeAsync(300);
    const waiting = await transcriptKinds(client, target, after);
    expect(waiting).not.toContain("user:B");
    expect(waiting.at(-1)).toBe("state:WAITING_FOR_PERMISSION");

    const request = (
      await client.listSessionEvents({ ...target, afterSequence: after })
    ).events
      .map(({ event }) => event)
      .find((event) => event.case === "permissionRequest");
    if (request?.case !== "permissionRequest") {
      throw new Error("Missing permission request");
    }
    await client.answerPermission({
      ...target,
      permissionRequestId: request.value.permissionRequestId,
      optionId: "allow",
    });
    await rs.advanceTimersByTimeAsync(300);
    const log = await transcriptKinds(client, target, after);
    expect(log.indexOf("user:B")).toBeGreaterThan(
      log.indexOf("ended:END_TURN"),
    );
    expect(log.filter((kind) => kind === "user:B")).toHaveLength(1);
    expect(
      log.slice(log.indexOf("ended:END_TURN"), log.indexOf("user:B")),
    ).toEqual(["ended:END_TURN"]);
  } finally {
    rs.useRealTimers();
  }
});

test("resolves the open permission request once when the mode changes to auto-approve", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    const after = await lastSequence(client, target);
    expect((await client.getSession(target)).session?.state).toBe(
      SessionState.WAITING_FOR_INPUT,
    );

    await client.setSessionMode({
      ...target,
      clientMessageId: "auto",
      mode: { case: "permissionMode", value: PermissionMode.AUTO_APPROVE },
    });
    await rs.advanceTimersByTimeAsync(200);

    const events = (
      await client.listSessionEvents({ ...target, afterSequence: after })
    ).events.map(({ event }) => event);
    const responses = events.filter(
      (event) => event.case === "permissionResponse",
    );
    expect(responses).toHaveLength(1);
    expect(responses[0]?.value).toMatchObject({
      permissionRequestId: "perm-2",
      outcome: PermissionOutcome.SELECTED,
      optionId: "allow",
      autoApproved: true,
    });
    // The bridge resolves the request before it reports the new mode.
    expect(events.map(({ case: kind }) => kind)).toEqual([
      "permissionResponse",
      "sessionState",
      "modeChanged",
      "toolCallUpdate",
      "agentMessageChunk",
      "turnEnded",
      "sessionState",
    ]);
    expect(await transcriptKinds(client, target, after)).toEqual([
      "permissionResponse",
      "state:WORKING",
      "modeChanged",
      "toolCallUpdate",
      "agent:The command finished.",
      "ended:END_TURN",
      "state:IDLE",
    ]);
    const { session } = await client.getSession(target);
    expect(session?.permissionMode).toBe(PermissionMode.AUTO_APPROVE);
    expect(session?.state).toBe(SessionState.WAITING_FOR_INPUT);

    // The request is settled: another answer fails and a second switch
    // resolves nothing.
    await expect(
      client.answerPermission({
        ...target,
        clientMessageId: "late",
        permissionRequestId: "perm-2",
        optionId: "allow",
      }),
    ).rejects.toMatchObject({ code: Code.FailedPrecondition });
    const tail = await lastSequence(client, target);
    await client.setSessionMode({
      ...target,
      clientMessageId: "auto-again",
      mode: { case: "permissionMode", value: PermissionMode.AUTO_APPROVE },
    });
    await rs.advanceTimersByTimeAsync(200);
    expect(await transcriptKinds(client, target, tail)).toEqual([
      "modeChanged",
    ]);
  } finally {
    rs.useRealTimers();
  }
});

test("keeps a permission request without an allow option open when the mode changes to auto-approve", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    // Settle the seeded request so only the generated one stays open.
    await client.answerPermission({
      ...target,
      clientMessageId: "seeded",
      permissionRequestId: "perm-2",
      optionId: "reject",
    });
    await rs.advanceTimersByTimeAsync(200);
    const after = await lastSequence(client, target);
    await client.sendMessage({
      ...target,
      clientMessageId: "ask",
      text: "Request permission without allow",
    });
    await rs.advanceTimersByTimeAsync(200);
    const request = (
      await client.listSessionEvents({ ...target, afterSequence: after })
    ).events
      .map(({ event }) => event)
      .find((event) => event.case === "permissionRequest");
    if (request?.case !== "permissionRequest") {
      throw new Error("Missing permission request");
    }
    expect(request.value.options.map(({ optionId }) => optionId)).toEqual([
      "reject",
    ]);

    const beforeMode = await lastSequence(client, target);
    await client.setSessionMode({
      ...target,
      clientMessageId: "auto",
      mode: { case: "permissionMode", value: PermissionMode.AUTO_APPROVE },
    });
    await rs.advanceTimersByTimeAsync(200);
    // Only the mode change is recorded; the request is still pending.
    expect(await transcriptKinds(client, target, beforeMode)).toEqual([
      "modeChanged",
    ]);
    expect((await client.getSession(target)).session?.state).toBe(
      SessionState.WAITING_FOR_INPUT,
    );

    await client.answerPermission({
      ...target,
      clientMessageId: "reject",
      permissionRequestId: request.value.permissionRequestId,
      optionId: "reject",
    });
    await rs.advanceTimersByTimeAsync(200);
    const log = await transcriptKinds(client, target, beforeMode);
    expect(log).toContain("permissionResponse");
    expect(log).toContain("agent:I did not run the command.");
  } finally {
    rs.useRealTimers();
  }
});

test("auto-approves a new request only when it offers an allow option", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    await client.setSessionMode({
      ...target,
      clientMessageId: "auto",
      mode: { case: "permissionMode", value: PermissionMode.AUTO_APPROVE },
    });
    await rs.advanceTimersByTimeAsync(200);
    const after = await lastSequence(client, target);

    await client.sendMessage({
      ...target,
      clientMessageId: "with-allow",
      text: "Request permission",
    });
    await rs.advanceTimersByTimeAsync(200);
    expect(await transcriptKinds(client, target, after)).toContain(
      "permissionResponse",
    );

    const beforeReject = await lastSequence(client, target);
    await client.sendMessage({
      ...target,
      clientMessageId: "without-allow",
      text: "Request permission without allow",
    });
    await rs.advanceTimersByTimeAsync(200);
    const log = await transcriptKinds(client, target, beforeReject);
    expect(log).toContain("permissionRequest");
    expect(log).not.toContain("permissionResponse");
    expect(log.at(-1)).toBe("state:WAITING_FOR_PERMISSION");
  } finally {
    rs.useRealTimers();
  }
});

test("leaves an answered permission request alone when the mode changes to auto-approve", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 20 }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
    };
    const after = await lastSequence(client, target);
    await client.answerPermission({
      ...target,
      clientMessageId: "answer",
      permissionRequestId: "perm-2",
      optionId: "reject",
    });
    await client.setSessionMode({
      ...target,
      clientMessageId: "auto",
      mode: { case: "permissionMode", value: PermissionMode.AUTO_APPROVE },
    });
    await rs.advanceTimersByTimeAsync(200);

    const responses = (
      await client.listSessionEvents({ ...target, afterSequence: after })
    ).events
      .map(({ event }) => event)
      .filter((event) => event.case === "permissionResponse");
    expect(responses).toHaveLength(1);
    expect(responses[0]?.value).toMatchObject({
      optionId: "reject",
      autoApproved: false,
    });
  } finally {
    rs.useRealTimers();
  }
});

test("accepts catalog modes and config options before the agent starts", async () => {
  rs.useFakeTimers();
  try {
    const transport = createMockTransport({ agentStepMs: 20 });
    const client = createClient(SessionService, transport);
    const create = async (vendor: AgentVendor) => {
      const { session } = await client.createSession({
        organizationId: MOCK_IDS.acme,
        vendor,
        runnerProfileId: MOCK_IDS.linuxProfile,
        firstMessage: "First",
      });
      if (!session) throw new Error("Expected a created session");
      return {
        organizationId: MOCK_IDS.acme,
        sessionId: session.sessionId,
      };
    };
    const kinds = async (target: {
      organizationId: string;
      sessionId: string;
    }) =>
      (await client.listSessionEvents(target)).events.map(({ event }) =>
        event.case === "userMessageChunk" &&
        event.value.content?.block.case === "text"
          ? `user:${event.value.content.block.value}`
          : event.case === "modeChanged"
            ? `mode:${event.value.currentModeId}`
            : event.case === "configOptions"
              ? `model:${event.value.options.find((o) => o.configOptionId === "model")?.currentValueId}`
              : (event.case ?? ""),
      );
    const rejects = async (promise: Promise<unknown>) => {
      const error = await promise.then(
        () => undefined,
        (caught: unknown) => caught,
      );
      expect(ConnectError.from(error).code).toBe(Code.InvalidArgument);
    };

    // QUEUED: no agent information exists yet.
    const queued = await create(AgentVendor.CLAUDE_CODE);
    expect((await client.getSession(queued)).session?.state).toBe(
      SessionState.QUEUED,
    );
    const mode = {
      ...queued,
      clientMessageId: "plan",
      mode: { case: "modeId" as const, value: "plan" },
    };
    const first = await client.setSessionMode(mode);
    expect(first.session?.state).toBe(SessionState.QUEUED);
    await client.setSessionConfigOption({
      ...queued,
      clientMessageId: "opus",
      configOptionId: "model",
      valueId: "opus",
    });
    await client.setSessionConfigOption({
      ...queued,
      clientMessageId: "sonnet",
      configOptionId: "model",
      valueId: "sonnet",
    });
    await client.setSessionConfigOption({
      ...queued,
      clientMessageId: "opus-again",
      configOptionId: "model",
      valueId: "opus",
    });
    // A replay returns the first result and queues nothing more.
    expect(await client.setSessionMode(mode)).toEqual(first);
    // Invalid controls are still rejected.
    await rejects(
      client.setSessionMode({
        ...queued,
        clientMessageId: "bad-mode",
        mode: { case: "modeId", value: "no-such-mode" },
      }),
    );
    await rejects(
      client.setSessionConfigOption({
        ...queued,
        clientMessageId: "bad-value",
        configOptionId: "model",
        valueId: "no-such-model",
      }),
    );
    await rejects(
      client.setSessionConfigOption({
        ...queued,
        clientMessageId: "bad-option",
        configOptionId: "no-such-option",
        valueId: "opus",
      }),
    );

    // STARTING: the state changed, the agent is still not attached.
    const starting = await create(AgentVendor.CLAUDE_CODE);
    await rs.advanceTimersByTimeAsync(30);
    expect((await client.getSession(starting)).session?.state).toBe(
      SessionState.STARTING,
    );
    await client.setSessionMode({
      ...starting,
      clientMessageId: "plan",
      mode: { case: "modeId", value: "plan" },
    });
    await client.setSessionConfigOption({
      ...starting,
      clientMessageId: "opus",
      configOptionId: "model",
      valueId: "opus",
    });
    await rejects(
      client.setSessionMode({
        ...starting,
        clientMessageId: "bad-mode",
        mode: { case: "modeId", value: "no-such-mode" },
      }),
    );

    // Codex publishes no modes or options, so they stay invalid.
    await createClient(CredentialService, transport).setVendorCredential({
      organizationId: MOCK_IDS.acme,
      scope: CredentialScope.USER,
      vendor: AgentVendor.OPENAI_CODEX,
      kind: VendorCredentialKind.CODEX_AUTH_JSON,
      value: new TextEncoder().encode("{}"),
    });
    const codex = await create(AgentVendor.OPENAI_CODEX);
    await rejects(
      client.setSessionMode({
        ...codex,
        clientMessageId: "plan",
        mode: { case: "modeId", value: "plan" },
      }),
    );
    await rejects(
      client.setSessionConfigOption({
        ...codex,
        clientMessageId: "opus",
        configOptionId: "model",
        valueId: "opus",
      }),
    );

    await rs.advanceTimersByTimeAsync(400);
    for (const target of [queued, starting]) {
      const log = await kinds(target);
      expect(log[0]).toBe("hello");
      // The startup event shows the defaults, then the changes follow the
      // first turn in acceptance order.
      const turnEnd = log.indexOf("user:First");
      expect(turnEnd).toBeGreaterThan(-1);
      const afterFirst = log
        .slice(turnEnd)
        .filter(
          (kind) => kind.startsWith("mode:") || kind.startsWith("model:"),
        );
      expect(afterFirst[0]).toBe("mode:plan");
      expect(afterFirst.at(-1)).toBe("model:opus");
      expect(log.indexOf("mode:plan", turnEnd)).toBeGreaterThan(turnEnd);
    }
    expect(
      (await kinds(queued)).filter((kind) => kind.startsWith("model:")),
    ).toEqual(["model:sonnet", "model:opus", "model:sonnet", "model:opus"]);
    const queuedSession = (await client.getSession(queued)).session;
    expect(queuedSession?.agent?.currentModeId).toBe("plan");
    expect(
      queuedSession?.agent?.configOptions.find(
        (o) => o.configOptionId === "model",
      )?.currentValueId,
    ).toBe("opus");
    const startingSession = (await client.getSession(starting)).session;
    expect(startingSession?.agent?.currentModeId).toBe("plan");

    // After startup, validation is unchanged.
    await rejects(
      client.setSessionMode({
        ...queued,
        clientMessageId: "late-bad-mode",
        mode: { case: "modeId", value: "no-such-mode" },
      }),
    );
  } finally {
    rs.useRealTimers();
  }
});

test("getAgentOptions returns what the latest session of the vendor in the organization advertised", async () => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  try {
    const transport = createMockTransport({ agentStepMs: 10 });
    const sessions = createClient(SessionService, transport);
    const credentials = createClient(CredentialService, transport);
    const optionsOf = async (organizationId: string, vendor: AgentVendor) => {
      const { availableModes, configOptions } = await sessions.getAgentOptions({
        organizationId,
        vendor,
      });
      return {
        modes: availableModes.map((mode) => mode.modeId),
        modelValue: configOptions.find(
          (option) => option.configOptionId === "model",
        )?.currentValueId,
        optionCount: configOptions.length,
      };
    };
    const claude = AgentVendor.CLAUDE_CODE;
    const codex = AgentVendor.OPENAI_CODEX;
    const seeded = {
      modes: ["default", "plan"],
      modelValue: "sonnet",
      optionCount: 1,
    };
    const none = { modes: [], modelValue: undefined, optionCount: 0 };

    // Only the seeded active Claude session of Acme advertises options.
    expect(await optionsOf(MOCK_IDS.acme, claude)).toEqual(seeded);
    expect(await optionsOf(MOCK_IDS.acme, codex)).toEqual(none);
    // Other organizations have no session, whatever the credentials say.
    expect(await optionsOf(MOCK_IDS.northwind, claude)).toEqual(none);
    expect(await optionsOf(MOCK_IDS.globex, claude)).toEqual(none);
    expect(await optionsOf(MOCK_IDS.northwind, codex)).toEqual(none);

    const request = {
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxProfile,
      firstMessage: "Advertise options",
    };
    const modelOption = (valueId: string) => [
      { configOptionId: "model", valueId },
    ];

    // A session that has not started has advertised nothing yet.
    await sessions.createSession({
      ...request,
      vendor: claude,
      configOptions: modelOption("opus"),
    });
    expect(await optionsOf(MOCK_IDS.acme, claude)).toEqual(seeded);
    // Once it started, it is the latest session of the vendor.
    await rs.advanceTimersByTimeAsync(40);
    expect(await optionsOf(MOCK_IDS.acme, claude)).toEqual({
      ...seeded,
      modelValue: "opus",
    });

    // Sessions created in the same millisecond keep creation order: the later
    // one is the latest.
    await sessions.createSession({
      ...request,
      vendor: claude,
      configOptions: modelOption("sonnet"),
    });
    await sessions.createSession({
      ...request,
      vendor: claude,
      configOptions: modelOption("opus"),
    });
    await rs.advanceTimersByTimeAsync(40);
    expect((await optionsOf(MOCK_IDS.acme, claude)).modelValue).toBe("opus");
    await sessions.createSession({
      ...request,
      vendor: claude,
      configOptions: modelOption("opus"),
    });
    await sessions.createSession({
      ...request,
      vendor: claude,
      configOptions: modelOption("sonnet"),
    });
    await rs.advanceTimersByTimeAsync(40);
    expect((await optionsOf(MOCK_IDS.acme, claude)).modelValue).toBe("sonnet");

    // A newer session of another vendor, whose agent advertises nothing,
    // changes neither vendor's result.
    await credentials.setVendorCredential({
      organizationId: MOCK_IDS.acme,
      scope: CredentialScope.USER,
      vendor: codex,
      kind: VendorCredentialKind.CODEX_AUTH_JSON,
      value: new TextEncoder().encode("{}"),
    });
    await rs.advanceTimersByTimeAsync(1);
    await sessions.createSession({ ...request, vendor: codex });
    await rs.advanceTimersByTimeAsync(40);
    expect((await optionsOf(MOCK_IDS.acme, claude)).modelValue).toBe("sonnet");
    expect(await optionsOf(MOCK_IDS.acme, codex)).toEqual(none);
    // Sessions of Acme never reach other organizations.
    expect(await optionsOf(MOCK_IDS.northwind, claude)).toEqual(none);
    expect(await optionsOf(MOCK_IDS.globex, claude)).toEqual(none);
  } finally {
    rs.useRealTimers();
  }
});

test("getAgentOptions keeps its validation and fixture hooks", async () => {
  let fail = false;
  let removedMode: string | null = null;
  const client = createClient(
    SessionService,
    createMockTransport({
      failAgentOptions: () => fail,
      removedAgentMode: () => removedMode,
    }),
  );
  const request = {
    organizationId: MOCK_IDS.acme,
    vendor: AgentVendor.CLAUDE_CODE,
  };

  await expect(
    client.getAgentOptions({
      ...request,
      organizationId: "0194c000-0000-7000-8000-0000000000ff",
    }),
  ).rejects.toMatchObject({ code: Code.NotFound });

  // The vendor is required: the unspecified vendor (also by omission) and a
  // value outside the enum are invalid arguments, not empty option lists.
  for (const vendor of [AgentVendor.UNSPECIFIED, 99 as AgentVendor]) {
    await expect(
      client.getAgentOptions({ ...request, vendor }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
  }
  await expect(
    client.getAgentOptions({ organizationId: MOCK_IDS.acme }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  // The organization is checked first.
  await expect(
    client.getAgentOptions({
      organizationId: "0194c000-0000-7000-8000-0000000000ff",
      vendor: AgentVendor.UNSPECIFIED,
    }),
  ).rejects.toMatchObject({ code: Code.NotFound });

  removedMode = "plan";
  const withoutPlan = await client.getAgentOptions(request);
  expect(withoutPlan.availableModes.map((mode) => mode.modeId)).toEqual([
    "default",
  ]);
  expect(withoutPlan.configOptions).toHaveLength(1);
  // The removed mode never leaves the options of the session itself.
  const { session } = await client.getSession({
    organizationId: MOCK_IDS.acme,
    sessionId: MOCK_IDS.activeSession,
  });
  expect(session?.agent?.availableModes.map((mode) => mode.modeId)).toContain(
    "plan",
  );

  fail = true;
  await expect(client.getAgentOptions(request)).rejects.toMatchObject({
    code: Code.Unavailable,
  });
});

test("CreateSession rejects an unsupported vendor before the credential lookup", async () => {
  const transport = createMockTransport();
  const sessions = createClient(SessionService, transport);
  const credentials = createClient(CredentialService, transport);
  const organizationId = MOCK_IDS.acme;
  const request = {
    organizationId,
    runnerProfileId: MOCK_IDS.linuxProfile,
    firstMessage: "Check the vendor",
  };
  const listIds = async () =>
    (await sessions.listSessions({ organizationId, pageSize: 200 })).sessions
      .map((session) => session.sessionId)
      .sort();
  const before = await listIds();

  // The unspecified vendor and a value outside the enum fail with an invalid
  // argument that names the vendor, not with the credential failure, and
  // create no session.
  for (const vendor of [AgentVendor.UNSPECIFIED, 99 as AgentVendor]) {
    await expect(
      sessions.createSession({ ...request, vendor }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "vendor is unspecified or unknown",
    });
  }
  // The request without a vendor field is the unspecified vendor.
  await expect(sessions.createSession(request)).rejects.toMatchObject({
    code: Code.InvalidArgument,
  });
  expect(await listIds()).toEqual(before);

  // The runner profile check comes first: an organization without an allowed
  // profile keeps the profile error whatever the vendor is.
  for (const vendor of [AgentVendor.UNSPECIFIED, AgentVendor.CLAUDE_CODE]) {
    await expect(
      sessions.createSession({
        ...request,
        organizationId: MOCK_IDS.northwind,
        vendor,
      }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "the runner profile is not allowed for SandCrew sessions",
    });
  }

  // A supported vendor without a credential keeps its own failure.
  await expect(
    sessions.createSession({ ...request, vendor: AgentVendor.OPENAI_CODEX }),
  ).rejects.toMatchObject({
    code: Code.FailedPrecondition,
    rawMessage: "Add a vendor credential for this agent in your settings.",
  });
  expect(await listIds()).toEqual(before);

  // Configured vendors still create sessions.
  const claude = await sessions.createSession({
    ...request,
    vendor: AgentVendor.CLAUDE_CODE,
  });
  expect(claude.session?.vendor).toBe(AgentVendor.CLAUDE_CODE);
  await credentials.setVendorCredential({
    organizationId,
    scope: CredentialScope.USER,
    vendor: AgentVendor.OPENAI_CODEX,
    kind: VendorCredentialKind.CODEX_AUTH_JSON,
    value: new TextEncoder().encode("{}"),
  });
  const codex = await sessions.createSession({
    ...request,
    vendor: AgentVendor.OPENAI_CODEX,
  });
  expect(codex.session?.vendor).toBe(AgentVendor.OPENAI_CODEX);
});

test("RestartSessionFromTranscript keeps the vendor of an ended session", async () => {
  const sessions = createClient(SessionService, createMockTransport());
  const organizationId = MOCK_IDS.acme;

  const { session: ended } = await sessions.getSession({
    organizationId,
    sessionId: MOCK_IDS.endedSession,
  });
  if (!ended) throw new Error("Expected the ended session");
  const { session: restarted } = await sessions.restartSessionFromTranscript({
    organizationId,
    sessionId: MOCK_IDS.endedSession,
    firstMessage: "Continue",
  });
  expect(restarted).toMatchObject({
    vendor: ended.vendor,
    previousSessionId: MOCK_IDS.endedSession,
  });
  expect(ended.vendor).not.toBe(AgentVendor.UNSPECIFIED);

  // A session that has not ended is not restarted.
  await expect(
    sessions.restartSessionFromTranscript({
      organizationId,
      sessionId: MOCK_IDS.activeSession,
      firstMessage: "Continue",
    }),
  ).rejects.toMatchObject({
    code: Code.FailedPrecondition,
    rawMessage: "the session has not ended",
  });
});

test("mock bridge hello announces protocol 1.1", async () => {
  const client = createClient(SessionService, createMockTransport());
  const { events } = await client.listSessionEvents({
    organizationId: MOCK_IDS.acme,
    sessionId: MOCK_IDS.activeSession,
  });
  const hello = events.find((event) => event.event.case === "hello");
  expect(hello?.event.value).toMatchObject({
    protocolVersion: { major: 1, minor: 1 },
  });
});
