// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import {
  AgentActivity,
  PermissionOutcome,
  StopReason,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  CredentialScope,
  PermissionMode,
  SessionState,
  VendorCredentialKind,
} from "@delino/sandcrew-protos/v1/common_pb";
import { CredentialService } from "@delino/sandcrew-protos/v1/credential_pb";
import {
  SessionService,
  TranscriptEventSchema,
} from "@delino/sandcrew-protos/v1/session_pb";
import { expect, rs, test } from "@rstest/core";
import { uuidV7 } from "../api.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_OTHER_USER,
  MOCK_USER,
} from "./mock-api.ts";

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

test("creates one session for each client request ID", async () => {
  const client = createClient(SessionService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const create = {
    organizationId,
    runnerProfileId: MOCK_IDS.linuxProfile,
    vendor: AgentVendor.CLAUDE_CODE,
    firstMessage: "hello",
    clientRequestId: uuidV7(),
  };
  const restart = {
    organizationId,
    sessionId: MOCK_IDS.endedSession,
    firstMessage: "go on",
    clientRequestId: uuidV7(),
  };
  const count = async () =>
    (await client.listSessions({ organizationId, pageSize: 100 })).sessions
      .length;
  const before = await count();

  const created = await client.createSession(create);
  expect((await client.createSession(create)).session?.sessionId).toBe(
    created.session?.sessionId,
  );
  const restarted = await client.restartSessionFromTranscript(restart);
  expect(
    (await client.restartSessionFromTranscript(restart)).session?.sessionId,
  ).toBe(restarted.session?.sessionId);

  // A used ID never serves another request, of either kind.
  const conflict = { code: Code.InvalidArgument };
  await expect(
    client.createSession({ ...create, firstMessage: "other" }),
  ).rejects.toMatchObject(conflict);
  await expect(
    client.restartSessionFromTranscript({
      ...restart,
      clientRequestId: create.clientRequestId,
    }),
  ).rejects.toMatchObject(conflict);
  await expect(
    client.createSession({ ...create, clientRequestId: "" }),
  ).rejects.toMatchObject(conflict);
  expect(await count()).toBe(before + 2);

  // A new ID is a new action, also for the same values.
  await client.createSession({ ...create, clientRequestId: uuidV7() });
  expect(await count()).toBe(before + 3);
});

test("enforces read-only sessions before the first prompt", async () => {
  const client = createClient(
    SessionService,
    createMockTransport({ agentStepMs: 1 }),
  );
  const request = {
    organizationId: MOCK_IDS.acme,
    runnerProfileId: MOCK_IDS.linuxProfile,
    vendor: AgentVendor.CLAUDE_CODE,
    firstMessage: "request permission",
    clientRequestId: uuidV7(),
    permissionMode: PermissionMode.READ_ONLY,
  };
  await expect(
    client.createSession({ ...request, modeId: "default" }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  const { session } = await client.createSession(request);
  expect(session?.permissionMode).toBe(PermissionMode.READ_ONLY);
  await expect(
    client.createSession({
      ...request,
      permissionMode: PermissionMode.AUTO_APPROVE,
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  const target = {
    organizationId: request.organizationId,
    sessionId: session!.sessionId,
  };
  await expect(
    client.setSessionMode({
      ...target,
      clientMessageId: uuidV7(),
      mode: { case: "permissionMode", value: PermissionMode.AUTO_APPROVE },
    }),
  ).rejects.toMatchObject({ code: Code.FailedPrecondition });
  await expect(
    client.setSessionConfigOption({
      ...target,
      clientMessageId: uuidV7(),
      configOptionId: "model",
      valueId: "another",
    }),
  ).rejects.toMatchObject({ code: Code.FailedPrecondition });
  await expect
    .poll(async () => {
      const { events } = await client.listSessionEvents(target);
      return events.flatMap(({ event }) =>
        event.case === "permissionResponse" ? [event.value.outcome] : [],
      );
    })
    .toEqual([PermissionOutcome.CANCELLED]);
});

test("cancels the running first turn ahead of a message accepted before ready", async () => {
  rs.useFakeTimers();
  try {
    const client = createClient(
      SessionService,
      createMockTransport({ agentStepMs: 200 }),
    );
    // Each call needs the fake clock to move before it settles.
    const call = async <T>(response: Promise<T>) => {
      await rs.advanceTimersByTimeAsync(0);
      return response;
    };
    const { session } = await call(
      client.createSession({
        organizationId: MOCK_IDS.acme,
        runnerProfileId: MOCK_IDS.linuxProfile,
        vendor: AgentVendor.CLAUDE_CODE,
        firstMessage: "Probe first message",
        clientRequestId: uuidV7(),
      }),
    );
    const target = {
      organizationId: MOCK_IDS.acme,
      sessionId: session!.sessionId,
    };
    const send = (text: string) =>
      call(client.sendMessage({ ...target, clientMessageId: uuidV7(), text }));
    const transcript = async () => {
      const { events } = await call(client.listSessionEvents(target));
      return events.flatMap(({ event }) => {
        switch (event.case) {
          case "userMessageChunk":
          case "agentMessageChunk":
            return event.value.content?.block.case === "text"
              ? [`${event.case}:${event.value.content.block.value}`]
              : [];
          case "sessionState":
            return [`state:${AgentActivity[event.value.state]}`];
          case "turnEnded":
            return [`ended:${StopReason[event.value.stopReason]}`];
          default:
            return [];
        }
      });
    };
    const state = async () =>
      (await call(client.getSession(target))).session?.state;

    await rs.advanceTimersByTimeAsync(250);
    expect(await state()).toBe(SessionState.STARTING);
    await send("Probe second message");
    // The agent is ready at 400 ms and replies at 600 ms.
    await rs.advanceTimersByTimeAsync(250);
    await call(client.cancelTurn({ ...target, clientMessageId: uuidV7() }));
    await rs.advanceTimersByTimeAsync(500);
    const cancelled = [
      "userMessageChunk:Probe first message",
      "state:WORKING",
      "ended:CANCELLED",
      "state:IDLE",
    ];
    expect(await transcript()).toEqual(cancelled);
    expect(await state()).toBe(SessionState.WAITING_FOR_INPUT);

    await send("Probe third message");
    await rs.advanceTimersByTimeAsync(300);
    expect(await transcript()).toEqual([
      ...cancelled,
      "userMessageChunk:Probe third message",
      "state:WORKING",
      "agentMessageChunk:I read your message: Probe third message",
      "ended:END_TURN",
      "state:IDLE",
    ]);
    expect(await state()).toBe(SessionState.WAITING_FOR_INPUT);
  } finally {
    rs.useRealTimers();
  }
});

/** Reads every page of the sessions of the owner organization. */
async function listAcmeSessions(owner?: {
  case: "ownedByCaller";
  value: true;
}) {
  const client = createClient(SessionService, createMockTransport());
  const sessions = [];
  let pageToken = "";
  do {
    const page = await client.listSessions({
      organizationId: MOCK_IDS.acme,
      owner,
      pageToken,
    });
    sessions.push(...page.sessions);
    pageToken = page.nextPageToken;
  } while (pageToken !== "");
  return sessions;
}

test("seeds a running session of the caller and a session of the caller in each state", async () => {
  const mine = await listAcmeSessions({ case: "ownedByCaller", value: true });
  expect(mine.every((session) => session.ownerUserId === MOCK_USER)).toBe(true);
  expect(mine.some((session) => session.state === SessionState.RUNNING)).toBe(
    true,
  );
  const seeded = new Set(mine.map((session) => session.state));
  const allStates = Object.values(SessionState).filter(
    (state): state is SessionState =>
      typeof state === "number" && state !== SessionState.UNSPECIFIED,
  );
  expect(allStates).toHaveLength(10);
  for (const state of allStates) expect(seeded.has(state)).toBe(true);
});

test("keeps the running sessions of another member in the owner organization", async () => {
  const all = await listAcmeSessions();
  for (const sessionId of [
    MOCK_IDS.otherSession,
    MOCK_IDS.otherLongLabelSession,
  ]) {
    const session = all.find((row) => row.sessionId === sessionId);
    expect(session?.ownerUserId).toBe(MOCK_OTHER_USER);
    expect(session?.state).toBe(SessionState.RUNNING);
  }
});

test("rejects new organization Codex files after the manager check", async () => {
  const client = createClient(CredentialService, createMockTransport());
  const request = {
    organizationId: MOCK_IDS.acme,
    vendor: AgentVendor.OPENAI_CODEX,
    scope: CredentialScope.ORGANIZATION,
    kind: VendorCredentialKind.CODEX_AUTH_JSON,
    value: new TextEncoder().encode("{}"),
  };
  const codexCredential = async () =>
    (
      await client.listVendorCredentials({ organizationId: MOCK_IDS.acme })
    ).credentials.find(
      (credential) => credential.vendor === AgentVendor.OPENAI_CODEX,
    );
  const { credential: key } = await client.setVendorCredential({
    ...request,
    kind: VendorCredentialKind.API_KEY,
    value: new TextEncoder().encode("fixture-key"),
  });
  expect(key?.kind).toBe(VendorCredentialKind.API_KEY);
  await expect(client.setVendorCredential(request)).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "Codex auth.json can only be saved as a personal credential.",
  });
  expect(await codexCredential()).toEqual(key);
  await expect(
    client.setVendorCredential({
      ...request,
      organizationId: MOCK_IDS.northwind,
    }),
  ).rejects.toMatchObject({ code: Code.PermissionDenied });
});

test("requires a personal Codex credential or a shared API key", async () => {
  const transport = createMockTransport({
    agentStepMs: 1,
  });
  const credentials = createClient(CredentialService, transport);
  const sessions = createClient(SessionService, transport);
  const organizationId = MOCK_IDS.acme;
  const vendor = AgentVendor.OPENAI_CODEX;
  const start = {
    organizationId,
    vendor,
    firstMessage: "Start Codex",
    runnerProfileId: MOCK_IDS.linuxProfile,
    clientRequestId: uuidV7(),
  };
  const listCodex = async () =>
    (
      await credentials.listVendorCredentials({ organizationId })
    ).credentials.filter((credential) => credential.vendor === vendor);
  expect(await listCodex()).toEqual([]);

  await expect(
    sessions.createSession({
      ...start,
      runnerProfileId: MOCK_IDS.deletedProfile,
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  await expect(sessions.createSession(start)).rejects.toMatchObject({
    code: Code.FailedPrecondition,
  });

  const { credential: personal } = await credentials.setVendorCredential({
    organizationId,
    vendor,
    scope: CredentialScope.USER,
    kind: VendorCredentialKind.CODEX_AUTH_JSON,
    value: new TextEncoder().encode("{}"),
  });
  expect((await sessions.createSession(start)).session?.vendor).toBe(vendor);
  await credentials.deleteVendorCredential({
    organizationId,
    vendorCredentialId: personal!.vendorCredentialId,
  });
  expect(await listCodex()).toEqual([]);

  const { credential: replacement } = await credentials.setVendorCredential({
    organizationId,
    vendor,
    scope: CredentialScope.ORGANIZATION,
    kind: VendorCredentialKind.API_KEY,
    value: new TextEncoder().encode("fixture-key"),
  });
  expect(await listCodex()).toEqual([replacement]);
  expect(
    (await sessions.createSession({ ...start, clientRequestId: uuidV7() }))
      .session?.vendor,
  ).toBe(vendor);
});
