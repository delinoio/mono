// SPDX-License-Identifier: Apache-2.0
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  durationFromMs,
  DurationSchema,
  timestampFromMs,
  timestampMs,
} from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  AgentCredential,
  AgentIntegrationService,
  UpdateAgentIntegrationRequestSchema,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
import { ApiKeyService } from "@delino/sandrun-protos/v1/api_key_pb";
import {
  AuditAction,
  type AuditEvent,
  AuditService,
  AuditTargetKind,
} from "@delino/sandrun-protos/v1/audit_pb";
import {
  AgentVendor,
  ApiKeyState,
  GuestOs,
  InvitationState,
  NetworkMode,
  Priority,
  RequestEndReason,
  RequestState,
  ResourcesSchema,
  Role,
  RunnerEndReason,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  GitHubInstallOrganizationMismatchSchema,
  GitHubService,
} from "@delino/sandrun-protos/v1/github_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import {
  OwnSandLinkAlreadyExistsSchema,
  OwnSandLinkService,
} from "@delino/sandrun-protos/v1/ownsand_link_pb";
import {
  type RunnerProfile,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  type Request,
  type Runner,
  type WatchQueueResponse,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { expect, rs, test } from "@rstest/core";
import { TERMINAL_REQUEST_STATES } from "../format.ts";
import {
  createMockTransport,
  MOCK_IDS,
  WINDOWS_PROFILE_MESSAGE,
  MOCK_INVITATION_SECRET,
  MOCK_USER,
} from "./mock-api.ts";
import { getVerifiedCodexGuestOses } from "../verified-codex-guest-oses.ts";
import * as actualCodexGuestOses from "../verified-codex-guest-oses.ts" with {
  rstest: "importActual",
};

// The mock reads the verified Codex guest OSes through the same getter as the
// forms, so a test can override the list of the control plane.
rs.mock(import("../verified-codex-guest-oses.ts"), () => ({
  getVerifiedCodexGuestOses: rs.fn(
    actualCodexGuestOses.getVerifiedCodexGuestOses,
  ),
}));

const rejoinInvitation = {
  organizationId: MOCK_IDS.acme,
  invitationId: "rejoin",
  secret: "sri_mock_ada_rejoin",
  createdByUserId: "mock-user-ada",
  role: Role.ADMIN,
  state: InvitationState.PENDING,
};

function connectToAcmeWithRejoinInvitation() {
  return createMockTransport({
    invitationFixtures: [
      { ...rejoinInvitation, expireTime: timestampFromMs(Date.now() + 60_000) },
    ],
  });
}

const settingsMask = { paths: ["max_dev_sessions_per_user"] };
const unknownSettingsPath = "unknown_setting";

test("returns the same organization and caller role for either UUID case", async () => {
  const client = createClient(OrganizationService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const lower = await client.getOrganization({ organizationId });

  expect(lower.organization).toMatchObject({
    organizationId,
    callerRole: Role.OWNER,
  });
  await expect(
    client.getOrganization({ organizationId: organizationId.toUpperCase() }),
  ).resolves.toEqual(lower);
});

test.each([
  ["missing", "0193b000-0000-7000-8000-0000000000ff"],
  ["inaccessible", MOCK_IDS.contoso],
] as const)(
  "returns not found for %s organizations in either UUID case",
  async (_scenario, organizationId) => {
    const client = createClient(OrganizationService, createMockTransport());

    for (const id of [organizationId, organizationId.toUpperCase()]) {
      await expect(
        client.getOrganization({ organizationId: id }),
      ).rejects.toMatchObject({
        code: Code.NotFound,
        rawMessage: "organization not found",
      });
    }
  },
);

test.each([
  ["omitted mask", undefined, 3],
  ["empty mask", { paths: [] }, 3],
  ["unknown path", { paths: [unknownSettingsPath] }, 3],
  [
    "unknown path last",
    { paths: [...settingsMask.paths, unknownSettingsPath] },
    3,
  ],
  [
    "unknown path first",
    { paths: [unknownSettingsPath, ...settingsMask.paths] },
    3,
  ],
  ["zero limit", settingsMask, 0],
  ["negative limit", settingsMask, -1],
] as const)(
  "rejects a settings update with %s without changing settings or audit",
  async (_scenario, updateMask, maxDevSessionsPerUser) => {
    const transport = createMockTransport();
    const organizations = createClient(OrganizationService, transport);
    const audit = createClient(AuditService, transport);
    const request = { organizationId: MOCK_IDS.acme };
    const auditBefore = await audit.listAuditEvents(request);

    await expect(
      organizations.updateOrganizationSettings({
        ...request,
        updateMask: updateMask && { paths: [...updateMask.paths] },
        settings: { maxDevSessionsPerUser },
      }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });

    const { organization } = await organizations.getOrganization(request);
    expect(organization?.settings?.maxDevSessionsPerUser).toBe(2);
    expect(await audit.listAuditEvents(request)).toEqual(auditBefore);
  },
);

test("records the canonical organization ID for settings audit events requested with uppercase hex", async () => {
  const transport = createMockTransport();
  const organizations = createClient(OrganizationService, transport);
  const audit = createClient(AuditService, transport);
  const request = { organizationId: MOCK_IDS.acme.toUpperCase() };
  const update = { ...request, updateMask: settingsMask };
  const readSettingsEvents = async () =>
    (
      await audit.listAuditEvents({ organizationId: MOCK_IDS.acme })
    ).events.filter(
      (event) => event.action === AuditAction.ORGANIZATION_SETTINGS_CHANGED,
    );
  const before = await readSettingsEvents();

  const { organization } = await organizations.updateOrganizationSettings({
    ...update,
    settings: { maxDevSessionsPerUser: 4 },
  });
  expect(organization?.organizationId).toBe(MOCK_IDS.acme);
  const changed = await readSettingsEvents();
  expect(changed).toHaveLength(before.length + 1);
  expect(changed[0]).toMatchObject({
    organizationId: organization?.organizationId,
    targetKind: AuditTargetKind.ORGANIZATION,
    targetId: organization?.organizationId,
  });

  // A request that does not change the limit records no further event.
  await organizations.updateOrganizationSettings({
    ...update,
    settings: { maxDevSessionsPerUser: 4 },
  });
  expect(await readSettingsEvents()).toHaveLength(changed.length);
});

test("audits only changes to the optional organization settings limit", async () => {
  const transport = createMockTransport();
  const organizations = createClient(OrganizationService, transport);
  const audit = createClient(AuditService, transport);
  const request = { organizationId: MOCK_IDS.acme };
  const update = { ...request, updateMask: settingsMask };
  const readSettingsEvents = async () =>
    (await audit.listAuditEvents(request)).events.filter(
      (event) => event.action === AuditAction.ORGANIZATION_SETTINGS_CHANGED,
    );
  let events = await readSettingsEvents();

  // The settings revision advances only when the limit changes.
  const { organization: initial } =
    await organizations.getOrganization(request);
  expect(initial?.settingsRevision).toBe(1n);
  for (const { settings, expected, auditDelta, revision } of [
    {
      settings: { maxDevSessionsPerUser: 3 },
      expected: 3,
      auditDelta: 1,
      revision: 2n,
    },
    {
      settings: { maxDevSessionsPerUser: 3 },
      expected: 3,
      auditDelta: 0,
      revision: 2n,
    },
    { settings: undefined, expected: undefined, auditDelta: 1, revision: 3n },
    { settings: {}, expected: undefined, auditDelta: 0, revision: 3n },
  ]) {
    const { organization } = await organizations.updateOrganizationSettings({
      ...update,
      settings,
    });
    const { organization: stored } =
      await organizations.getOrganization(request);
    expect(organization?.callerRole).toBe(Role.OWNER);
    expect(organization?.settings?.maxDevSessionsPerUser).toBe(expected);
    expect(stored?.settings?.maxDevSessionsPerUser).toBe(expected);
    expect(organization?.settingsRevision).toBe(revision);
    expect(stored?.settingsRevision).toBe(revision);
    const nextEvents = await readSettingsEvents();
    expect(nextEvents).toHaveLength(events.length + auditDelta);
    expect(nextEvents.slice(auditDelta)).toEqual(events);
    if (auditDelta === 1) {
      expect(nextEvents[0]).toMatchObject({
        targetKind: AuditTargetKind.ORGANIZATION,
        targetId: request.organizationId,
      });
    }
    events = nextEvents;
  }
});

test("requires an admin or owner to update organization settings", async () => {
  const transport = createMockTransport();
  const organizations = createClient(OrganizationService, transport);
  const audit = createClient(AuditService, transport);
  const memberOrg = { organizationId: MOCK_IDS.northwind };
  const memberOrgBefore = await organizations.getOrganization(memberOrg);
  const auditBefore = await audit.listAuditEvents(memberOrg);

  await expect(
    organizations.updateOrganizationSettings(memberOrg),
  ).rejects.toMatchObject({
    code: Code.PermissionDenied,
  });
  await expect(
    organizations.updateOrganizationSettings({
      ...memberOrg,
      updateMask: settingsMask,
      settings: { maxDevSessionsPerUser: 3 },
    }),
  ).rejects.toMatchObject({ code: Code.PermissionDenied });
  expect(await organizations.getOrganization(memberOrg)).toEqual(
    memberOrgBefore,
  );
  expect(await audit.listAuditEvents(memberOrg)).toEqual(auditBefore);

  const { organization } = await organizations.updateOrganizationSettings({
    organizationId: MOCK_IDS.globex,
    updateMask: settingsMask,
    settings: { maxDevSessionsPerUser: 3 },
  });
  expect(organization?.callerRole).toBe(Role.ADMIN);
  expect(organization?.settings?.maxDevSessionsPerUser).toBe(3);
});

test("resumes mock audit pagination after the prior event when a new event arrives", async () => {
  const transport = createMockTransport();
  const audit = createClient(AuditService, transport);
  const work = createClient(WorkService, transport);
  const organizationId = MOCK_IDS.acme;
  const request = { organizationId, pageSize: 1 };
  const { events: originalEvents } = await audit.listAuditEvents({
    organizationId,
  });
  const first = await audit.listAuditEvents(request);
  expect(first.events).toEqual(originalEvents.slice(0, 1));

  await work.cancelRequest({ organizationId, requestId: MOCK_IDS.queuedJob });

  const second = await audit.listAuditEvents({
    ...request,
    pageToken: first.nextPageToken,
  });
  expect(second.events).toEqual(originalEvents.slice(1, 2));
  expect(first.nextPageToken).toBe(originalEvents[0].auditEventId);
  expect(second.nextPageToken).toBe(originalEvents[1].auditEventId);

  const last = await audit.listAuditEvents({
    ...request,
    pageToken: second.nextPageToken,
  });
  expect(last.events).toEqual(originalEvents.slice(2));
  // The last full page still returns a token; the next page is empty.
  expect(last.nextPageToken).toBe(originalEvents[2].auditEventId);
  const terminal = await audit.listAuditEvents({
    ...request,
    pageToken: last.nextPageToken,
  });
  expect(terminal).toMatchObject({ events: [], nextPageToken: "" });

  const fresh = await audit.listAuditEvents(request);
  expect(fresh.events).toEqual([
    expect.objectContaining({
      action: AuditAction.REQUEST_CANCELED,
      targetId: MOCK_IDS.queuedJob,
    }),
  ]);
});

// Follow the page token until the list ends, as a client that reads every page.
async function readAuditPages(
  audit: ReturnType<typeof createClient<typeof AuditService>>,
  organizationId: string,
  pageSize: number,
) {
  const pages: string[][] = [];
  let pageToken = "";
  do {
    const response = await audit.listAuditEvents({
      organizationId,
      pageSize,
      pageToken,
    });
    pages.push(response.events.map((event) => event.auditEventId));
    pageToken = response.nextPageToken;
  } while (pageToken !== "" && pages.length < 10);
  return pages;
}

test("returns the last event ID after every full audit page and none after a short page", async () => {
  const audit = createClient(AuditService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const { events } = await audit.listAuditEvents({ organizationId });
  const ids = events.map((event) => event.auditEventId);
  expect(ids).toHaveLength(3);

  // Page size 1: three full pages and an empty terminal page.
  expect(await readAuditPages(audit, organizationId, 1)).toEqual([
    [ids[0]],
    [ids[1]],
    [ids[2]],
    [],
  ]);
  // Page size 2: a short second page ends the list without a terminal page.
  expect(await readAuditPages(audit, organizationId, 2)).toEqual([
    [ids[0], ids[1]],
    [ids[2]],
  ]);
  // Page size 3 fills the page exactly, so one empty page follows.
  expect(await readAuditPages(audit, organizationId, 3)).toEqual([ids, []]);
  expect(
    (await audit.listAuditEvents({ organizationId, pageSize: 4 }))
      .nextPageToken,
  ).toBe("");
});

test("continues after the exact event ID when mock audit timestamps tie", async () => {
  const clock = rs.spyOn(Date, "now").mockReturnValue(Date.UTC(2026, 0, 1));
  try {
    const transport = createMockTransport();
    const audit = createClient(AuditService, transport);
    const work = createClient(WorkService, transport);
    const organizationId = MOCK_IDS.acme;
    const request = { organizationId, pageSize: 1 };
    await work.cancelRequest({ organizationId, requestId: MOCK_IDS.queuedJob });
    await work.cancelRequest({
      organizationId,
      requestId: MOCK_IDS.queuedAgent,
    });

    const first = await audit.listAuditEvents(request);
    const second = await audit.listAuditEvents({
      ...request,
      pageToken: first.nextPageToken,
    });
    expect(first.events[0].action).toBe(AuditAction.REQUEST_CANCELED);
    expect(second.events[0].action).toBe(AuditAction.REQUEST_CANCELED);
    expect(first.events[0].createTime).toEqual(second.events[0].createTime);
    expect(first.events[0].auditEventId > second.events[0].auditEventId).toBe(
      true,
    );
    expect(second.nextPageToken).toBe(second.events[0].auditEventId);
  } finally {
    clock.mockRestore();
  }
});

test("records the new organization's owner at the organization creation time", async () => {
  const clock = rs.spyOn(Date, "now").mockReturnValue(Date.UTC(2026, 0, 1));
  try {
    const transport = createMockTransport();
    const organizations = createClient(OrganizationService, transport);
    const members = createClient(MemberService, transport);
    const { organization } = await organizations.createOrganization({
      name: "Fixture Owner",
    });
    const organizationId = organization?.organizationId ?? "";
    expect(organizationId).not.toBe("");
    expect(organization?.createTime).toEqual(
      timestampFromMs(Date.UTC(2026, 0, 1)),
    );

    const { members: created } = await members.listMembers({ organizationId });
    expect(created).toHaveLength(1);
    expect(created[0].role).toBe(Role.OWNER);
    expect(created[0].joinTime).toEqual(organization?.createTime);

    // Control: a seeded owner keeps its older, fixed join time.
    const seeded = await members.listMembers({
      organizationId: MOCK_IDS.acme,
      pageSize: 200,
    });
    const seededOwner = seeded.members.find((m) => m.role === Role.OWNER);
    expect(seededOwner?.joinTime).toBeDefined();
    expect(seededOwner?.joinTime).not.toEqual(organization?.createTime);
  } finally {
    clock.mockRestore();
  }
});

test("continues the organization list by ID after deleting the cursor organization", async () => {
  const organizations = createClient(
    OrganizationService,
    createMockTransport(),
  );
  const created: string[] = [];
  for (const name of ["Fixture A", "Fixture B", "Fixture C"]) {
    const { organization } = await organizations.createOrganization({ name });
    created.push(organization?.organizationId ?? "");
  }
  const [a, b, c] = created;
  expect(created.every((id) => id !== "")).toBe(true);

  // The three seeded organizations sort before the generated IDs.
  const first = await organizations.listOrganizations({ pageSize: 4 });
  expect(first.organizations.map((o) => o.organizationId)).toEqual([
    MOCK_IDS.northwind,
    MOCK_IDS.globex,
    MOCK_IDS.acme,
    a,
  ]);
  expect(first.nextPageToken).toBe(a);

  // The cursor row is gone, yet the next page resumes right after its ID.
  await organizations.deleteOrganization({ organizationId: a });
  const second = await organizations.listOrganizations({
    pageSize: 4,
    pageToken: first.nextPageToken,
  });
  expect(second.organizations.map((o) => o.organizationId)).toEqual([b, c]);
  expect(second.nextPageToken).toBe("");

  await expect(
    organizations.listOrganizations({ pageToken: "1" }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "invalid page_token",
  });
});

test("rejects unknown and foreign mock audit event IDs as page tokens", async () => {
  const audit = createClient(AuditService, createMockTransport());
  const { events } = await audit.listAuditEvents({
    organizationId: MOCK_IDS.acme,
  });
  await expect(
    audit.listAuditEvents({ organizationId: MOCK_IDS.globex }),
  ).resolves.toMatchObject({ events: [], nextPageToken: "" });

  for (const request of [
    { organizationId: MOCK_IDS.acme, pageToken: "1" },
    { organizationId: MOCK_IDS.globex, pageToken: events[0].auditEventId },
  ]) {
    await expect(audit.listAuditEvents(request)).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "invalid page_token",
    });
  }
});

test.each([
  { fillAcmeRoster: true, firstPage: 200, hasNextPage: true },
  { fillAcmeRoster: false, firstPage: 4, hasNextPage: false },
])(
  "seeds the Acme roster with fillAcmeRoster: $fillAcmeRoster",
  async ({ fillAcmeRoster, firstPage, hasNextPage }) => {
    const members = createClient(
      MemberService,
      createMockTransport({ fillAcmeRoster }),
    );
    const page = await members.listMembers({
      organizationId: MOCK_IDS.acme,
      pageSize: 200,
    });
    expect(page.members).toHaveLength(firstPage);
    expect(page.nextPageToken !== "").toBe(hasNextPage);
    if (fillAcmeRoster) return;
    expect(page.members.map(({ userId, role }) => ({ userId, role }))).toEqual([
      { userId: MOCK_USER, role: Role.OWNER },
      { userId: "mock-user-ada", role: Role.ADMIN },
      { userId: "mock-user-lin", role: Role.MEMBER },
      { userId: "mock-user-nora", role: Role.MEMBER },
    ]);
  },
);

test("caps oversized mock roster pages and continues after every full page", async () => {
  const members = createClient(
    MemberService,
    createMockTransport({ failFirstAcmeMemberContinuation: false }),
  );
  const organizationId = MOCK_IDS.acme;
  const oversized = { organizationId, pageSize: 201 };
  const first = await members.listMembers(oversized);
  expect(first).toEqual(
    await members.listMembers({ ...oversized, pageSize: 200 }),
  );
  expect(first.members).toHaveLength(200);
  expect(first.nextPageToken).not.toBe("");

  const last = await members.listMembers({
    ...oversized,
    pageToken: first.nextPageToken,
  });
  expect(last.members).toHaveLength(1);
  expect(first.members.map(({ userId }) => userId)).not.toContain(
    last.members[0].userId,
  );
  expect(last.nextPageToken).toBe("");

  const one = await members.listMembers({ ...oversized, pageSize: 1 });
  const full = await members.listMembers({
    ...oversized,
    pageToken: one.nextPageToken,
  });
  expect(full.members).toEqual([...first.members.slice(1), ...last.members]);
  expect(full.nextPageToken).not.toBe("");
  const terminal = await members.listMembers({
    ...oversized,
    pageToken: full.nextPageToken,
  });
  expect(terminal.members).toEqual([]);
  expect(terminal.nextPageToken).toBe("");
});

test("continues the mock roster after removing seen members, including the cursor row", async () => {
  const transport = createMockTransport({
    failFirstAcmeMemberContinuation: false,
  });
  const members = createClient(MemberService, transport);
  const organizationId = MOCK_IDS.acme;
  const all = await members.listMembers({ organizationId, pageSize: 200 });
  const rest = await members.listMembers({
    organizationId,
    pageSize: 200,
    pageToken: all.nextPageToken,
  });
  const roster = [...all.members, ...rest.members];

  const first = await members.listMembers({ organizationId, pageSize: 3 });
  expect(first.members.map(({ userId }) => userId)).toEqual(
    roster.slice(0, 3).map(({ userId }) => userId),
  );
  // Remove the last seen member (the cursor row) and the first one.
  for (const { userId } of [first.members[2], first.members[1]]) {
    await members.removeMember({ organizationId, userId });
  }
  const next = await members.listMembers({
    organizationId,
    pageSize: 2,
    pageToken: first.nextPageToken,
  });
  expect(next.members.map(({ userId }) => userId)).toEqual(
    roster.slice(3, 5).map(({ userId }) => userId),
  );
  await expect(
    members.listMembers({ organizationId, pageToken: "3" }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
});

test("defaults mock roster page sizes to 50 and rejects invalid pagination", async () => {
  const members = createClient(
    MemberService,
    createMockTransport({ failFirstAcmeMemberContinuation: false }),
  );
  const organizationId = MOCK_IDS.acme;
  const first = await members.listMembers({ organizationId });
  expect(first.members).toHaveLength(50);
  expect(first.nextPageToken).not.toBe("");
  expect(await members.listMembers({ organizationId, pageSize: 0 })).toEqual(
    first,
  );

  await expect(
    members.listMembers({ organizationId, pageSize: -1 }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  await expect(
    members.listMembers({
      organizationId,
      pageSize: 201,
      pageToken: "invalid",
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
});

test("removing a member ends their started dev sessions and runners only", async () => {
  const organizationId = MOCK_IDS.acme;
  const otherUser = "mock-user-ada";
  const dev = (
    requestId: string,
    ownerUserId: string,
    state: RequestState,
  ) => ({
    requestId,
    kind: WorkloadKind.DEV_SESSION,
    state,
    ownerUserId,
    runnerId: `${requestId}-runner`,
  });
  const session = (
    devSessionId: string,
    ownerUserId: string,
    state: RequestState,
  ) => ({
    devSessionId,
    ownerUserId,
    state,
    runnerId: `${devSessionId}-runner`,
  });
  const runner = (requestId: string, state: RunnerState) => ({
    runnerId: `${requestId}-runner`,
    requestId,
    kind: WorkloadKind.DEV_SESSION,
    state,
  });
  const transport = createMockTransport({
    invitationFixtures: [
      { ...rejoinInvitation, expireTime: timestampFromMs(Date.now() + 60_000) },
    ],
    workFixtures: [
      {
        organizationId,
        requests: [
          dev("leaver-running", MOCK_USER, RequestState.RUNNING),
          dev("leaver-starting", MOCK_USER, RequestState.STARTING),
          {
            ...dev("leaver-queued", MOCK_USER, RequestState.QUEUED),
            runnerId: "",
          },
          dev("leaver-ended", MOCK_USER, RequestState.ENDED),
          dev("other-running", otherUser, RequestState.RUNNING),
        ],
        devSessions: [
          session("leaver-running", MOCK_USER, RequestState.RUNNING),
          session("leaver-starting", MOCK_USER, RequestState.STARTING),
          {
            ...session("leaver-queued", MOCK_USER, RequestState.QUEUED),
            runnerId: "",
          },
          session("leaver-ended", MOCK_USER, RequestState.ENDED),
          session("other-running", otherUser, RequestState.RUNNING),
        ],
        runners: [
          runner("leaver-running", RunnerState.BUSY),
          runner("leaver-starting", RunnerState.CREATING),
          runner("other-running", RunnerState.BUSY),
        ],
      },
    ],
  });
  const members = createClient(MemberService, transport);
  const organizations = createClient(OrganizationService, transport);
  const sessions = createClient(DevSessionService, transport);
  const work = createClient(WorkService, transport);
  await organizations.transferOwnership({ organizationId, userId: otherUser });
  const untouched = {
    session: structuredClone(
      (
        await sessions.getDevSession({
          organizationId,
          devSessionId: "other-running",
        })
      ).devSession,
    ),
    runner: structuredClone(
      (await work.listRunners({ organizationId })).runners.find(
        (x) => x.runnerId === "other-running-runner",
      ),
    ),
  };
  const endedBefore = structuredClone(
    (
      await sessions.getDevSession({
        organizationId,
        devSessionId: "leaver-ended",
      })
    ).devSession,
  );

  await members.removeMember({ organizationId, userId: MOCK_USER });
  await members.acceptInvitation({ invitationSecret: rejoinInvitation.secret });

  for (const id of ["leaver-running", "leaver-starting"]) {
    const { devSession } = await sessions.getDevSession({
      organizationId,
      devSessionId: id,
    });
    const { request } = await work.getRequest({
      organizationId,
      requestId: id,
    });
    const ended = {
      state: RequestState.ENDED,
      endReason: RequestEndReason.MEMBER_REMOVED,
    };
    expect(devSession).toMatchObject(ended);
    expect(request).toMatchObject(ended);
    expect(devSession?.endedAt).toEqual(request?.endedAt);
  }
  const queued = await sessions.getDevSession({
    organizationId,
    devSessionId: "leaver-queued",
  });
  expect(queued.devSession).toMatchObject({
    state: RequestState.CANCELED,
    endReason: RequestEndReason.MEMBER_REMOVED,
  });
  expect(
    (
      await sessions.getDevSession({
        organizationId,
        devSessionId: "leaver-ended",
      })
    ).devSession,
  ).toEqual(endedBefore);

  const runners = (
    await work.listRunners({ organizationId, includeEnded: true })
  ).runners;
  for (const id of ["leaver-running-runner", "leaver-starting-runner"]) {
    expect(runners.find((x) => x.runnerId === id)).toMatchObject({
      state: RunnerState.DELETED,
      endReason: RunnerEndReason.DELETED_BY_USER,
    });
    expect(runners.find((x) => x.runnerId === id)?.endedAt).toBeDefined();
  }
  expect(runners.find((x) => x.runnerId === "other-running-runner")).toEqual(
    untouched.runner,
  );
  expect(
    (
      await sessions.getDevSession({
        organizationId,
        devSessionId: "other-running",
      })
    ).devSession,
  ).toEqual(untouched.session);
});

test("removing a member ends their independently seeded dev sessions and runners", async () => {
  const organizationId = MOCK_IDS.acme;
  const otherUser = "mock-user-ada";
  const session = (
    devSessionId: string,
    ownerUserId: string,
    state: RequestState,
  ) => ({
    devSessionId,
    ownerUserId,
    state,
    runnerId: `${devSessionId}-runner`,
  });
  const runner = (devSessionId: string, state: RunnerState) => ({
    runnerId: `${devSessionId}-runner`,
    requestId: devSessionId,
    kind: WorkloadKind.DEV_SESSION,
    state,
  });
  const transport = createMockTransport({
    invitationFixtures: [
      { ...rejoinInvitation, expireTime: timestampFromMs(Date.now() + 60_000) },
    ],
    workFixtures: [
      {
        organizationId,
        devSessions: [
          {
            ...session("solo-queued", MOCK_USER, RequestState.QUEUED),
            runnerId: "",
          },
          session("solo-running", MOCK_USER, RequestState.RUNNING),
          session("solo-ended", MOCK_USER, RequestState.ENDED),
          session("solo-other", otherUser, RequestState.RUNNING),
        ],
        runners: [
          runner("solo-running", RunnerState.BUSY),
          runner("solo-other", RunnerState.BUSY),
        ],
      },
    ],
  });
  const members = createClient(MemberService, transport);
  const organizations = createClient(OrganizationService, transport);
  const sessions = createClient(DevSessionService, transport);
  const work = createClient(WorkService, transport);
  const getSession = async (devSessionId: string) =>
    (await sessions.getDevSession({ organizationId, devSessionId })).devSession;
  await organizations.transferOwnership({ organizationId, userId: otherUser });
  const endedBefore = structuredClone(await getSession("solo-ended"));
  const otherBefore = structuredClone(await getSession("solo-other"));
  const otherRunnerBefore = structuredClone(
    (await work.listRunners({ organizationId })).runners.find(
      (x) => x.runnerId === "solo-other-runner",
    ),
  );

  await members.removeMember({ organizationId, userId: MOCK_USER });
  await members.acceptInvitation({ invitationSecret: rejoinInvitation.secret });

  expect(await getSession("solo-queued")).toMatchObject({
    state: RequestState.CANCELED,
    endReason: RequestEndReason.MEMBER_REMOVED,
  });
  expect((await getSession("solo-queued"))?.endedAt).toBeDefined();
  expect(await getSession("solo-running")).toMatchObject({
    state: RequestState.ENDED,
    endReason: RequestEndReason.MEMBER_REMOVED,
  });
  expect((await getSession("solo-running"))?.endedAt).toBeDefined();
  expect(await getSession("solo-ended")).toEqual(endedBefore);
  expect(await getSession("solo-other")).toEqual(otherBefore);
  const runners = (
    await work.listRunners({ organizationId, includeEnded: true })
  ).runners;
  expect(
    runners.find((x) => x.runnerId === "solo-running-runner"),
  ).toMatchObject({
    state: RunnerState.DELETED,
    endReason: RunnerEndReason.DELETED_BY_USER,
  });
  expect(runners.find((x) => x.runnerId === "solo-other-runner")).toEqual(
    otherRunnerBefore,
  );
});

test("ends the departing member's queued dev session and publishes one update", async () => {
  const transport = connectToAcmeWithRejoinInvitation();
  const organizationId = MOCK_IDS.acme;
  const members = createClient(MemberService, transport);
  const organizations = createClient(OrganizationService, transport);
  const sessions = createClient(DevSessionService, transport);
  const work = createClient(WorkService, transport);
  const getSession = (devSessionId: string) =>
    sessions.getDevSession({ organizationId, devSessionId });
  const getRequest = (requestId: string) =>
    work.getRequest({ organizationId, requestId });

  await organizations.transferOwnership({
    organizationId,
    userId: "mock-user-ada",
  });
  const queuedJob = await getRequest(MOCK_IDS.queuedJob);
  expect(queuedJob.request?.state).toBe(RequestState.QUEUED);
  const endedSession = await getSession(MOCK_IDS.devSessionOther);
  expect(endedSession.devSession?.state).toBe(RequestState.ENDED);

  const watch = new AbortController();
  const stream = work
    .watchQueue({ organizationId }, { signal: watch.signal })
    [Symbol.asyncIterator]();
  try {
    const initialRequestIds: string[] = [];
    for (;;) {
      const { value, done } = await stream.next();
      if (done) throw new Error("Expected a complete snapshot");
      if (value.event.case === "snapshotComplete") break;
      if (value.event.case === "request")
        initialRequestIds.push(value.event.value.requestId);
    }
    expect(initialRequestIds).toContain(MOCK_IDS.queuedDev);

    await members.removeMember({ organizationId, userId: MOCK_USER });
    await expect(getSession(MOCK_IDS.queuedDev)).rejects.toMatchObject({
      code: Code.NotFound,
    });
    await expect(getRequest(MOCK_IDS.queuedDev)).rejects.toMatchObject({
      code: Code.NotFound,
    });
    const { member } = await members.acceptInvitation({
      invitationSecret: rejoinInvitation.secret,
    });
    expect(member).toMatchObject({ userId: MOCK_USER, role: Role.ADMIN });

    const terminal = {
      state: RequestState.CANCELED,
      endReason: RequestEndReason.MEMBER_REMOVED,
    };
    const { devSession } = await getSession(MOCK_IDS.queuedDev);
    const { request } = await getRequest(MOCK_IDS.queuedDev);
    expect(devSession).toMatchObject(terminal);
    expect(request).toMatchObject(terminal);
    expect(request?.endedAt).toBeDefined();
    expect(devSession?.endedAt).toEqual(request?.endedAt);
    expect(await getRequest(MOCK_IDS.queuedJob)).toEqual(queuedJob);
    expect(await getSession(MOCK_IDS.devSessionOther)).toEqual(endedSession);

    // The stream of the removed membership ends instead of delivering the
    // update that the removal queued, even after the member rejoined.
    await expect(stream.next()).rejects.toMatchObject({
      code: Code.NotFound,
      rawMessage: "organization not found",
    });

    // Rejoining requires a new stream. It starts from a fresh snapshot and
    // receives only later updates.
    const rejoined = work
      .watchQueue({ organizationId }, { signal: watch.signal })
      [Symbol.asyncIterator]();
    try {
      const rejoinedRequestIds: string[] = [];
      for (;;) {
        const { value, done } = await rejoined.next();
        if (done) throw new Error("Expected a complete snapshot");
        if (value.event.case === "snapshotComplete") break;
        if (value.event.case === "request")
          rejoinedRequestIds.push(value.event.value.requestId);
      }
      expect(rejoinedRequestIds).toContain(MOCK_IDS.queuedJob);
      expect(rejoinedRequestIds).not.toContain(MOCK_IDS.queuedDev);
      const { request: canceledAgent } = await work.cancelRequest({
        organizationId,
        requestId: MOCK_IDS.queuedAgent,
      });
      await expect(rejoined.next()).resolves.toMatchObject({
        done: false,
        value: { event: { case: "request", value: canceledAgent } },
      });
    } finally {
      watch.abort();
      await rejoined.return?.();
    }
  } finally {
    watch.abort();
    await stream.return?.();
  }
});

test("cancels a queued request only when the expected start attempts match", async () => {
  const work = createClient(WorkService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const requestId = MOCK_IDS.queuedJob;
  const { request } = await work.getRequest({ organizationId, requestId });
  const attempts = request!.startAttempts;
  await expect(
    work.cancelRequest({
      organizationId,
      requestId,
      expectedStartAttempts: attempts + 1,
    }),
  ).rejects.toMatchObject({ code: Code.FailedPrecondition });
  const after = await work.getRequest({ organizationId, requestId });
  expect(after.request!.state).toBe(RequestState.QUEUED);
  const canceled = await work.cancelRequest({
    organizationId,
    requestId,
    expectedStartAttempts: attempts,
  });
  expect(canceled.request!.state).toBe(RequestState.CANCELED);
});

test("delivers queue updates to a watcher opened with a mixed-case organization ID", async () => {
  const transport = createMockTransport();
  const work = createClient(WorkService, transport);
  const organizationId = MOCK_IDS.acme;
  const mixedCaseId = "0193B00c-0000-7000-8000-000000000001";
  expect(mixedCaseId).not.toBe(organizationId);
  expect(mixedCaseId).not.toBe(organizationId.toUpperCase());
  expect(mixedCaseId.toLowerCase()).toBe(organizationId);

  const watch = new AbortController();
  const stream = work
    .watchQueue({ organizationId: mixedCaseId }, { signal: watch.signal })
    [Symbol.asyncIterator]();
  try {
    await readSnapshotRunnerIds(stream);
    const { request } = await work.cancelRequest({
      organizationId,
      requestId: MOCK_IDS.queuedAgent,
    });
    await expect(stream.next()).resolves.toMatchObject({
      done: false,
      value: { event: { case: "request", value: request } },
    });
    // A request published through the mixed-case spelling reaches the same
    // watcher, so both spellings address one watcher set.
    const second = await work.cancelRequest({
      organizationId: mixedCaseId,
      requestId: MOCK_IDS.queuedJob,
    });
    await expect(stream.next()).resolves.toMatchObject({
      done: false,
      value: { event: { case: "request", value: second.request } },
    });
  } finally {
    watch.abort();
    await stream.return?.();
  }
});

test("ends a queue stream with not found when its member leaves the organization", async () => {
  const transport = createMockTransport();
  const members = createClient(MemberService, transport);
  const work = createClient(WorkService, transport);
  const organizationId = MOCK_IDS.northwind;

  const watch = new AbortController();
  const stream = work
    .watchQueue(
      { organizationId: organizationId.toUpperCase() },
      { signal: watch.signal },
    )
    [Symbol.asyncIterator]();
  // Cleared in the finally block so the guard timer never outlives the test.
  let guard: ReturnType<typeof setTimeout> | undefined;
  try {
    await readSnapshotRunnerIds(stream);
    const next = stream.next();
    // The stream waits on a ten second timer, so it has to wake on removal.
    const settled = Promise.race([
      next.then(
        () => "delivered",
        (error: unknown) => error,
      ),
      new Promise((resolve) => {
        guard = setTimeout(() => resolve("timeout"), 2_000);
      }),
    ]);
    await members.removeMember({ organizationId, userId: MOCK_USER });
    await expect(settled).resolves.toMatchObject({
      code: Code.NotFound,
      rawMessage: "organization not found",
    });
    // A finished stream stays finished.
    await expect(stream.next()).resolves.toMatchObject({ done: true });
    await expect(work.getCapacity({ organizationId })).rejects.toMatchObject({
      code: Code.NotFound,
    });
  } finally {
    clearTimeout(guard);
    watch.abort();
    await stream.return?.();
  }
});

test("ends a queue stream with not found before it delivers a queued update after its member left", async () => {
  const transport = connectToAcmeWithRejoinInvitation();
  const organizationId = MOCK_IDS.acme;
  const members = createClient(MemberService, transport);
  const organizations = createClient(OrganizationService, transport);
  const work = createClient(WorkService, transport);
  await organizations.transferOwnership({
    organizationId,
    userId: "mock-user-ada",
  });

  const watch = new AbortController();
  const stream = work
    .watchQueue({ organizationId }, { signal: watch.signal })
    [Symbol.asyncIterator]();
  try {
    await readSnapshotRunnerIds(stream);
    // Leaving cancels the queued dev session, which queues an update for the
    // stream that the removed membership opened.
    await members.removeMember({ organizationId, userId: MOCK_USER });
    await members.acceptInvitation({
      invitationSecret: rejoinInvitation.secret,
    });
    await expect(stream.next()).rejects.toMatchObject({
      code: Code.NotFound,
    });

    // The rejoined member opens a separate stream.
    const separate = work
      .watchQueue({ organizationId }, { signal: watch.signal })
      [Symbol.asyncIterator]();
    try {
      await readSnapshotRunnerIds(separate);
      const { request } = await work.cancelRequest({
        organizationId,
        requestId: MOCK_IDS.queuedAgent,
      });
      await expect(separate.next()).resolves.toMatchObject({
        done: false,
        value: { event: { case: "request", value: request } },
      });
    } finally {
      await separate.return?.();
    }
  } finally {
    watch.abort();
    await stream.return?.();
  }
});

test("delivers exactly one terminal removal event for a removed member's queued request to a still valid queue stream", async () => {
  const organizationId = MOCK_IDS.acme;
  const removedUser = "mock-user-ada";
  const requestId = "ada-queued-dev";
  const transport = createMockTransport({
    workFixtures: [
      {
        organizationId,
        requests: [
          {
            requestId,
            kind: WorkloadKind.DEV_SESSION,
            state: RequestState.QUEUED,
            ownerUserId: removedUser,
          },
        ],
        devSessions: [
          {
            devSessionId: requestId,
            ownerUserId: removedUser,
            state: RequestState.QUEUED,
          },
        ],
      },
    ],
  });
  const members = createClient(MemberService, transport);
  const sessions = createClient(DevSessionService, transport);
  const work = createClient(WorkService, transport);

  // The caller owns the organization, so its membership stays valid while the
  // member that owns the queued request leaves.
  const watch = new AbortController();
  const stream = work
    .watchQueue({ organizationId }, { signal: watch.signal })
    [Symbol.asyncIterator]();
  try {
    const snapshotRequestIds: string[] = [];
    for (;;) {
      const { value, done } = await stream.next();
      if (done) throw new Error("Expected a complete snapshot");
      if (value.event.case === "snapshotComplete") break;
      if (value.event.case === "request")
        snapshotRequestIds.push(value.event.value.requestId);
    }
    expect(snapshotRequestIds).toContain(requestId);

    await members.removeMember({ organizationId, userId: removedUser });
    // The marker cancellation proves that the stream delivered nothing else
    // between the removal event and itself, so a missing or a duplicate
    // removal event fails the test.
    const { request: marker } = await work.cancelRequest({
      organizationId,
      requestId: MOCK_IDS.queuedAgent,
    });

    const { request: removed } = await work.getRequest({
      organizationId,
      requestId,
    });
    expect(removed).toMatchObject({
      requestId,
      state: RequestState.CANCELED,
      endReason: RequestEndReason.MEMBER_REMOVED,
    });
    expect(removed?.endedAt).toBeDefined();
    const { devSession } = await sessions.getDevSession({
      organizationId,
      devSessionId: requestId,
    });
    expect(devSession).toMatchObject({
      state: RequestState.CANCELED,
      endReason: RequestEndReason.MEMBER_REMOVED,
    });
    expect(devSession?.endedAt).toEqual(removed?.endedAt);

    const removal = await stream.next();
    expect(removal).toMatchObject({
      done: false,
      value: {
        event: {
          case: "request",
          value: {
            requestId,
            state: RequestState.CANCELED,
            endReason: RequestEndReason.MEMBER_REMOVED,
          },
        },
      },
    });
    if (removal.done || removal.value.event.case !== "request")
      throw new Error("Expected the removal event");
    expect(removal.value.event.value.endedAt).toBeDefined();
    expect(removal.value.event.value).toEqual(removed);
    await expect(stream.next()).resolves.toMatchObject({
      done: false,
      value: { event: { case: "request", value: marker } },
    });
  } finally {
    watch.abort();
    await stream.return?.();
  }
});

const invalidInstallationState = {
  code: Code.InvalidArgument,
  rawMessage: "the installation state is not valid or has expired",
  details: [],
};

test("rejects undefined kind filters on runner profiles and requests", async () => {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const work = createClient(WorkService, transport);
  const organizationId = MOCK_IDS.acme;
  const unknownKind = 99 as WorkloadKind;

  await expect(
    profiles.listRunnerProfiles({ organizationId, workloadKind: unknownKind }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "invalid workload_kind: must be a defined WorkloadKind value",
  });
  await expect(
    work.listRequests({ organizationId, kind: unknownKind }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "invalid kind: must be a defined WorkloadKind value",
  });
});

test.each([
  { includeEnded: false, mixed: false },
  { includeEnded: false, mixed: true },
  { includeEnded: true, mixed: false },
  { includeEnded: true, mixed: true },
])(
  "rejects undefined state filters (includeEnded=$includeEnded, mixed=$mixed)",
  async ({ includeEnded, mixed }) => {
    const transport = createMockTransport();
    const work = createClient(WorkService, transport);
    const sessions = createClient(DevSessionService, transport);
    const request = { organizationId: MOCK_IDS.acme, includeEnded };
    const requestStates = mixed ? [RequestState.QUEUED] : [];
    requestStates.push(99 as RequestState);
    const runnerStates = mixed ? [RunnerState.BUSY] : [];
    runnerStates.push(99 as RunnerState);
    const invalidRequestState = {
      code: Code.InvalidArgument,
      rawMessage: "invalid states: must be a defined RequestState value",
    };

    await expect(
      work.listRequests({ ...request, states: requestStates }),
    ).rejects.toMatchObject(invalidRequestState);
    await expect(
      work.listRunners({ ...request, states: runnerStates }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "invalid states: must be a defined RunnerState value",
    });
    await expect(
      sessions.listDevSessions({ ...request, states: requestStates }),
    ).rejects.toMatchObject(invalidRequestState);
  },
);

test("keeps defined filters, zero values and omitted filters working", async () => {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const work = createClient(WorkService, transport);
  const sessions = createClient(DevSessionService, transport);
  const request = { organizationId: MOCK_IDS.acme };

  const allProfiles = await profiles.listRunnerProfiles(request);
  expect(allProfiles.profiles.map((profile) => profile.workloadKind)).toEqual([
    WorkloadKind.GITHUB_JOB,
    WorkloadKind.AGENT_SESSION,
    WorkloadKind.DEV_SESSION,
  ]);
  expect(
    await profiles.listRunnerProfiles({
      ...request,
      workloadKind: WorkloadKind.UNSPECIFIED,
    }),
  ).toEqual(allProfiles);
  const githubProfiles = await profiles.listRunnerProfiles({
    ...request,
    workloadKind: WorkloadKind.GITHUB_JOB,
  });
  expect(
    githubProfiles.profiles.map((profile) => profile.runnerProfileId),
  ).toEqual([MOCK_IDS.linuxProfile]);

  const githubRequests = await work.listRequests({
    ...request,
    kind: WorkloadKind.GITHUB_JOB,
    states: [RequestState.QUEUED],
  });
  expect(githubRequests.requests.map((row) => row.requestId)).toEqual([
    MOCK_IDS.queuedJob,
  ]);
  expect(
    await work.listRequests({ ...request, kind: WorkloadKind.UNSPECIFIED }),
  ).toEqual(await work.listRequests(request));
  const busyRunners = await work.listRunners({
    ...request,
    states: [RunnerState.BUSY],
  });
  expect(busyRunners.runners.map((runner) => runner.runnerId)).toEqual([
    MOCK_IDS.busyRunner,
  ]);
  const queuedSessions = await sessions.listDevSessions({
    ...request,
    states: [RequestState.QUEUED],
  });
  expect(
    queuedSessions.devSessions.map((session) => session.devSessionId),
  ).toEqual([MOCK_IDS.queuedDev]);
  expect(
    await work.listRequests({ ...request, states: [RequestState.UNSPECIFIED] }),
  ).toMatchObject({ requests: [] });
  expect(
    await work.listRunners({ ...request, states: [RunnerState.UNSPECIFIED] }),
  ).toMatchObject({ runners: [] });
  expect(
    await sessions.listDevSessions({
      ...request,
      states: [RequestState.UNSPECIFIED],
    }),
  ).toMatchObject({ devSessions: [] });
});

test("normalizes runner profile list filters and rejects malformed ones", async () => {
  const transport = createMockTransport();
  const work = createClient(WorkService, transport);
  const sessions = createClient(DevSessionService, transport);
  const request = { organizationId: MOCK_IDS.acme, includeEnded: true };
  const upper = MOCK_IDS.linuxProfile.toUpperCase();
  const upperDev = MOCK_IDS.devProfile.toUpperCase();
  expect(upper).not.toBe(MOCK_IDS.linuxProfile);
  expect(upperDev).not.toBe(MOCK_IDS.devProfile);
  const invalid = {
    code: Code.InvalidArgument,
    rawMessage: "invalid runner_profile_id: must be a UUID v7",
  };

  const expectedRequests = await work.listRequests({
    ...request,
    runnerProfileId: MOCK_IDS.linuxProfile,
  });
  expect(expectedRequests.requests).not.toEqual([]);
  expect(
    await work.listRequests({ ...request, runnerProfileId: upper }),
  ).toEqual(expectedRequests);
  const expectedRunners = await work.listRunners({
    ...request,
    runnerProfileId: MOCK_IDS.linuxProfile,
  });
  expect(expectedRunners.runners).not.toEqual([]);
  expect(
    await work.listRunners({ ...request, runnerProfileId: upper }),
  ).toEqual(expectedRunners);
  const expectedSessions = await sessions.listDevSessions({
    ...request,
    runnerProfileId: MOCK_IDS.devProfile,
  });
  expect(expectedSessions.devSessions).not.toEqual([]);
  expect(
    await sessions.listDevSessions({ ...request, runnerProfileId: upperDev }),
  ).toEqual(expectedSessions);

  for (const runnerProfileId of ["not-a-uuid", " " + upper]) {
    await expect(
      work.listRequests({ ...request, runnerProfileId }),
    ).rejects.toMatchObject(invalid);
    await expect(
      work.listRunners({ ...request, runnerProfileId }),
    ).rejects.toMatchObject(invalid);
    await expect(
      sessions.listDevSessions({ ...request, runnerProfileId }),
    ).rejects.toMatchObject(invalid);
  }
});

test("rejects an explicit empty dev session owner filter", async () => {
  const sessions = createClient(DevSessionService, createMockTransport());
  const request = { organizationId: MOCK_IDS.acme, includeEnded: true };

  await expect(
    sessions.listDevSessions({
      ...request,
      owner: { case: "ownerUserId", value: "" },
    }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "invalid owner_user_id: is empty",
  });
  await expect(
    sessions.listDevSessions({
      ...request,
      owner: { case: "ownerUserId", value: "mock\0user" },
    }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "invalid owner_user_id: must not contain NUL",
  });

  const all = await sessions.listDevSessions(request);
  expect(all.devSessions).not.toEqual([]);
  expect(
    await sessions.listDevSessions({
      ...request,
      owner: { case: undefined },
    }),
  ).toEqual(all);
  const owner = all.devSessions[0]?.ownerUserId ?? "";
  const owned = await sessions.listDevSessions({
    ...request,
    owner: { case: "ownerUserId", value: owner },
  });
  expect(owned.devSessions.length).toBeGreaterThan(0);
  expect(
    owned.devSessions.every((session) => session.ownerUserId === owner),
  ).toBe(true);
  const caller = await sessions.listDevSessions({
    ...request,
    owner: { case: "ownedByCaller", value: true },
  });
  // Assert exact membership: an `every` check alone passes for an empty list.
  expect(caller.devSessions.map((session) => session.devSessionId)).toEqual([
    MOCK_IDS.queuedDev,
  ]);
  expect(
    caller.devSessions.every((session) => session.ownerUserId === MOCK_USER),
  ).toBe(true);
});

test("paginates dev sessions in request ID order with a terminal empty page", async () => {
  const sessions = createClient(DevSessionService, createMockTransport());
  const request = {
    organizationId: MOCK_IDS.acme,
    includeEnded: true,
    pageSize: 1,
  };
  // The seeds are inserted with the queued session first, but the request ID
  // order puts the other (ended) session first, as the production API does.
  const first = await sessions.listDevSessions(request);
  expect(first.devSessions.map((s) => s.devSessionId)).toEqual([
    MOCK_IDS.devSessionOther,
  ]);
  expect(first.nextPageToken).toBe(MOCK_IDS.devSessionOther);
  const second = await sessions.listDevSessions({
    ...request,
    pageToken: first.nextPageToken,
  });
  expect(second.devSessions.map((s) => s.devSessionId)).toEqual([
    MOCK_IDS.queuedDev,
  ]);
  expect(second.nextPageToken).toBe(MOCK_IDS.queuedDev);
  const last = await sessions.listDevSessions({
    ...request,
    pageToken: second.nextPageToken,
  });
  expect(last).toMatchObject({ devSessions: [], nextPageToken: "" });

  const short = await sessions.listDevSessions({ ...request, pageSize: 3 });
  expect(short.devSessions.map((s) => s.devSessionId)).toEqual([
    MOCK_IDS.devSessionOther,
    MOCK_IDS.queuedDev,
  ]);
  expect(short.nextPageToken).toBe("");
});

test("continues the dev session list after deleting a listed session, including the cursor row", async () => {
  const organizationId = MOCK_IDS.acme;
  const ids = [1, 2, 3].map((n) => `0193b000-0000-7000-8000-00000000100${n}`);
  const transport = createMockTransport({
    workFixtures: [
      {
        organizationId,
        devSessions: ids.map((devSessionId) => ({
          devSessionId,
          ownerUserId: MOCK_USER,
          state: RequestState.QUEUED,
        })),
      },
    ],
  });
  const sessions = createClient(DevSessionService, transport);
  // The seeded sessions sort after the built-in queued session.
  const request = {
    organizationId,
    states: [RequestState.QUEUED],
    pageSize: 1,
  };
  const first = await sessions.listDevSessions(request);
  expect(first.devSessions.map((s) => s.devSessionId)).toEqual([
    MOCK_IDS.queuedDev,
  ]);
  expect(first.nextPageToken).toBe(MOCK_IDS.queuedDev);

  // Deleting the cursor row removes it from the QUEUED filter; an offset page
  // token would skip ids[0] here.
  await sessions.deleteDevSession({
    organizationId,
    devSessionId: MOCK_IDS.queuedDev,
  });
  const second = await sessions.listDevSessions({
    ...request,
    pageToken: first.nextPageToken,
  });
  expect(second.devSessions.map((s) => s.devSessionId)).toEqual([ids[0]]);
  expect(second.nextPageToken).toBe(ids[0]);

  // Deleting an earlier-listed row that is not the cursor must not skip ids[1].
  await sessions.deleteDevSession({ organizationId, devSessionId: ids[0] });
  const third = await sessions.listDevSessions({
    ...request,
    pageSize: 2,
    pageToken: second.nextPageToken,
  });
  expect(third.devSessions.map((s) => s.devSessionId)).toEqual([
    ids[1],
    ids[2],
  ]);
  // A full last page is followed by an empty terminal page.
  expect(third.nextPageToken).toBe(ids[2]);
  const terminal = await sessions.listDevSessions({
    ...request,
    pageSize: 2,
    pageToken: third.nextPageToken,
  });
  expect(terminal).toMatchObject({ devSessions: [], nextPageToken: "" });
  await expect(
    sessions.listDevSessions({ ...request, pageToken: "1" }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
});

test("paginates runner profiles in profile ID order with a terminal empty page", async () => {
  const profiles = createClient(RunnerProfileService, createMockTransport());
  const request = { organizationId: MOCK_IDS.acme, pageSize: 1 };
  const first = await profiles.listRunnerProfiles(request);
  expect(first.profiles.map((p) => p.runnerProfileId)).toEqual([
    MOCK_IDS.linuxProfile,
  ]);
  expect(first.nextPageToken).toBe(MOCK_IDS.linuxProfile);
  const second = await profiles.listRunnerProfiles({
    ...request,
    pageToken: first.nextPageToken,
  });
  expect(second.profiles.map((p) => p.runnerProfileId)).toEqual([
    MOCK_IDS.codexProfile,
  ]);
  const third = await profiles.listRunnerProfiles({
    ...request,
    pageToken: second.nextPageToken,
  });
  expect(third.profiles.map((p) => p.runnerProfileId)).toEqual([
    MOCK_IDS.devProfile,
  ]);
  // A full last page is followed by an empty terminal page.
  expect(third.nextPageToken).toBe(MOCK_IDS.devProfile);
  expect(
    await profiles.listRunnerProfiles({
      ...request,
      pageToken: third.nextPageToken,
    }),
  ).toMatchObject({ profiles: [], nextPageToken: "" });
  const short = await profiles.listRunnerProfiles({ ...request, pageSize: 4 });
  expect(short.profiles).toHaveLength(3);
  expect(short.nextPageToken).toBe("");
  for (const pageToken of ["1", "not-a-token"]) {
    await expect(
      profiles.listRunnerProfiles({ ...request, pageToken }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
  }
});

test.each([
  ["without a filter", WorkloadKind.UNSPECIFIED],
  ["with a workload filter", WorkloadKind.GITHUB_JOB],
] as const)(
  "continues the runner profile list after deleting a listed profile %s",
  async (_name, workloadKind) => {
    const organizationId = MOCK_IDS.acme;
    const profiles = createClient(
      RunnerProfileService,
      createMockTransport({ runnerProfileCount: 8 }),
    );
    const request = { organizationId, workloadKind, pageSize: 2 };
    const ids = async (pageToken: string, pageSize = 2) =>
      (
        await profiles.listRunnerProfiles({ ...request, pageSize, pageToken })
      ).profiles.map((p) => p.runnerProfileId);
    const all = (
      await profiles.listRunnerProfiles({ ...request, pageSize: 200 })
    ).profiles.map((p) => p.runnerProfileId);
    expect(all).toHaveLength(workloadKind === WorkloadKind.UNSPECIFIED ? 8 : 6);

    const first = await profiles.listRunnerProfiles(request);
    expect(first.profiles.map((p) => p.runnerProfileId)).toEqual(
      all.slice(0, 2),
    );
    expect(first.nextPageToken).toBe(all[1]);

    // Deleting the cursor row keeps the ascending ID boundary; an offset page
    // token would skip all[2] here.
    await profiles.deleteRunnerProfile({
      organizationId,
      runnerProfileId: all[1]!,
    });
    const second = await profiles.listRunnerProfiles({
      ...request,
      pageToken: first.nextPageToken,
    });
    expect(second.profiles.map((p) => p.runnerProfileId)).toEqual(
      all.slice(2, 4),
    );

    // Deleting an earlier row that is not the cursor must not skip all[4].
    await profiles.deleteRunnerProfile({
      organizationId,
      runnerProfileId: all[2]!,
    });
    expect(await ids(second.nextPageToken)).toEqual(all.slice(4, 6));
    expect(await ids(second.nextPageToken, 1)).toEqual([all[4]]);
  },
);

test("pages 201 runner profiles at the console page size after deleting the cursor row", async () => {
  const organizationId = MOCK_IDS.acme;
  const profiles = createClient(
    RunnerProfileService,
    createMockTransport({ runnerProfileCount: 201 }),
  );
  const request = { organizationId, pageSize: 200 };
  const first = await profiles.listRunnerProfiles(request);
  expect(first.profiles).toHaveLength(200);
  expect(first.nextPageToken).toBe(first.profiles[199]!.runnerProfileId);
  expect(first.profiles[0]!.runnerProfileId).toBe(MOCK_IDS.linuxProfile);

  await profiles.deleteRunnerProfile({
    organizationId,
    runnerProfileId: first.nextPageToken,
  });
  const second = await profiles.listRunnerProfiles({
    ...request,
    pageToken: first.nextPageToken,
  });
  expect(second.profiles.map((p) => p.runnerProfileId)).toEqual([
    MOCK_IDS.lastProfile,
  ]);
  expect(second.nextPageToken).toBe("");
});

test("paginates filtered requests in queue order before ended requests", async () => {
  const work = createClient(WorkService, createMockTransport());
  const request = {
    organizationId: MOCK_IDS.acme,
    kind: WorkloadKind.GITHUB_JOB,
    includeEnded: true,
    pageSize: 2,
  };
  const first = await work.listRequests(request);
  expect(first.requests.map((row) => row.requestId)).toEqual([
    MOCK_IDS.runningJob,
    MOCK_IDS.queuedJob,
  ]);
  expect(first.nextPageToken).toBe(
    `m1:o:${first.requests[1].priority}:${first.requests[1].queuedAt?.seconds}:${first.requests[1].queuedAt?.nanos}:${MOCK_IDS.queuedJob}`,
  );

  const last = await work.listRequests({
    ...request,
    pageToken: first.nextPageToken,
  });
  expect(last.requests.map((row) => row.requestId)).toEqual([
    MOCK_IDS.endedJob,
  ]);
  expect(last.nextPageToken).toBe("");
});

test("keeps the unreturned open request after a returned one ends", async () => {
  const work = createClient(WorkService, createMockTransport());
  const request = { organizationId: MOCK_IDS.acme, includeEnded: true };
  const before = await work.listRequests({ ...request, pageSize: 200 });
  const open = before.requests.filter(
    (row) => !TERMINAL_REQUEST_STATES.has(row.state),
  );
  const queued = open.find((row) => row.state === RequestState.QUEUED)!;
  // The page ends at the last row before the open request that it omits.
  const pageSize = open.length - 1;
  const first = await work.listRequests({ ...request, pageSize });
  expect(first.requests.map((row) => row.requestId)).toContain(
    queued.requestId,
  );

  await work.cancelRequest({
    organizationId: MOCK_IDS.acme,
    requestId: queued.requestId,
  });

  const rest: string[] = [];
  let pageToken = first.nextPageToken;
  while (pageToken !== "") {
    const next = await work.listRequests({ ...request, pageSize, pageToken });
    rest.push(...next.requests.map((row) => row.requestId));
    pageToken = next.nextPageToken;
  }
  const ended = before.requests.slice(open.length).map((row) => row.requestId);
  expect(rest).toEqual([open[pageSize].requestId, queued.requestId, ...ended]);
});

test("pages ended-only requests by offset", async () => {
  const work = createClient(WorkService, createMockTransport());
  // The seed has one ended request, so end a second one.
  await work.cancelRequest({
    organizationId: MOCK_IDS.acme,
    requestId: MOCK_IDS.queuedJob,
  });
  const first = await work.listRequests({
    organizationId: MOCK_IDS.acme,
    states: [RequestState.ENDED, RequestState.CANCELED, RequestState.FAILED],
    pageSize: 1,
  });
  expect(first.nextPageToken).toBe("1");
});

test.each([" ", "0x1", "1e0", "1.0", "1\n", "+1", "-0", "9007199254740992"])(
  "rejects malformed page token %j",
  async (pageToken) => {
    const work = createClient(WorkService, createMockTransport());
    const page = { organizationId: MOCK_IDS.acme, pageSize: 1, pageToken };
    await Promise.all(
      [
        work.listRequests({ ...page, includeEnded: true }),
        work.listRequests(page),
        work.listRunners(page),
      ].map((response) =>
        expect(response).rejects.toMatchObject({
          code: Code.InvalidArgument,
          rawMessage: "invalid page_token",
        }),
      ),
    );
  },
);

test.each([
  ["q1", "253402300800"],
  ["q1", "-62135596801"],
  ["m1:o", "253402300800"],
  ["m1:o", "-62135596801"],
])(
  "rejects the %s request page token with seconds %s outside the timestamp range",
  async (kind, seconds) => {
    const work = createClient(WorkService, createMockTransport());
    const position = `${Priority.NORMAL}:${seconds}:0:${MOCK_IDS.queuedJob}`;
    const pageToken = kind === "q1" ? `q1:${position}` : `${kind}:${position}`;
    const page = { organizationId: MOCK_IDS.acme, pageToken };
    await expect(
      work.listRequests({ ...page, includeEnded: kind === "m1:o" }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "invalid page_token",
    });
  },
);

test.each(["253402300800", "-62135596801"])(
  "rejects the ended request page token with seconds %s outside the timestamp range",
  async (seconds) => {
    const work = createClient(WorkService, createMockTransport());
    await expect(
      work.listRequests({
        organizationId: MOCK_IDS.acme,
        includeEnded: true,
        pageToken: `m1:e:${seconds}:0:${MOCK_IDS.endedJob}`,
      }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "invalid page_token",
    });
  },
);

test.each([
  ["253402300799", []],
  ["-62135596800", [MOCK_IDS.queuedAgent, MOCK_IDS.queuedDev]],
])(
  "accepts the active request page token with the boundary seconds %s",
  async (seconds, expected) => {
    const work = createClient(WorkService, createMockTransport());
    const page = await work.listRequests({
      organizationId: MOCK_IDS.acme,
      pageToken: `q1:${Priority.NORMAL}:${seconds}:0:${MOCK_IDS.queuedJob}`,
    });
    // The boundary is a normal priority request at the end or the start of
    // time: the seeded normal requests queued before it are skipped.
    expect(page.requests.map((row) => row.requestId)).toEqual(expected);
  },
);

test("resumes the active request page from a first page token in queue order", async () => {
  const work = createClient(WorkService, createMockTransport());
  const org = { organizationId: MOCK_IDS.acme };
  const all = await work.listRequests({ ...org, pageSize: 200 });
  expect(all.requests.length).toBeGreaterThan(1);
  const ids: string[] = [];
  let pageToken = "";
  do {
    const next = await work.listRequests({ ...org, pageSize: 1, pageToken });
    ids.push(...next.requests.map((row) => row.requestId));
    pageToken = next.nextPageToken;
  } while (pageToken !== "" && ids.length < 20);
  expect(ids).toEqual(all.requests.map((row) => row.requestId));
});

test("resumes the active request page after the last request is canceled", async () => {
  const work = createClient(WorkService, createMockTransport());
  const org = { organizationId: MOCK_IDS.acme };
  const page = {
    ...org,
    includeEnded: true,
    states: [RequestState.QUEUED],
    pageSize: 1,
  };
  const first = await work.listRequests({ ...page, pageToken: "" });
  expect(first.requests.map((request) => request.requestId)).toEqual([
    MOCK_IDS.queuedJob,
  ]);
  expect(first.nextPageToken).not.toBe("");

  const resume = { ...page, pageToken: first.nextPageToken };
  const control = await work.listRequests(resume);
  expect(control.requests.map((request) => request.requestId)).toEqual([
    MOCK_IDS.queuedAgent,
  ]);

  await work.cancelRequest({ ...org, requestId: MOCK_IDS.queuedJob });
  expect(await work.listRequests(resume)).toEqual(control);
  expect(
    await work.listRequests({ ...org, states: [RequestState.CANCELED] }),
  ).toMatchObject({ requests: [{ requestId: MOCK_IDS.queuedJob }] });
  await expect(
    work.listRequests({
      ...resume,
      states: [RequestState.QUEUED, RequestState.CANCELED],
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  await expect(
    work.listRunners({ ...org, pageToken: first.nextPageToken }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
});

test("uses priority, nanosecond queue time and request ID as the active request boundary", async () => {
  const organizationId = MOCK_IDS.globex;
  const requests = [
    { requestId: "a-later", priority: Priority.NORMAL, nanos: 2 },
    { requestId: "z-tied", priority: Priority.NORMAL, nanos: 1 },
    { requestId: "b-high", priority: Priority.HIGH, nanos: 3 },
    { requestId: "m-earlier", priority: Priority.NORMAL, nanos: 1 },
  ].map(({ nanos, ...request }) => ({
    ...request,
    queuedAt: { seconds: 1n, nanos },
    state: RequestState.QUEUED,
  }));
  const work = createClient(
    WorkService,
    createMockTransport({ workFixtures: [{ organizationId, requests }] }),
  );
  const page = { organizationId, pageSize: 1 };
  let pageToken = "";
  for (const requestId of ["b-high", "m-earlier", "z-tied", "a-later"]) {
    const response = await work.listRequests({ ...page, pageToken });
    expect(response.requests.map((request) => request.requestId)).toEqual([
      requestId,
    ]);
    pageToken = response.nextPageToken;
  }
  expect(pageToken).toBe("");
});

test("resumes active runners in runner ID order after earlier runners end", async () => {
  const org = { organizationId: MOCK_IDS.acme };
  const runnerProfileId = MOCK_IDS.linuxProfile;
  const firstRunnerId = "0193b000-0000-7000-8000-0000000000f0";
  const work = createClient(
    WorkService,
    createMockTransport({
      workFixtures: [
        {
          ...org,
          runners: [
            {
              runnerId: firstRunnerId,
              runnerProfileId,
              state: RunnerState.WARM,
            },
          ],
        },
      ],
    }),
  );
  const page = { ...org, runnerProfileId, pageSize: 2 };
  const first = await work.listRunners(page);
  expect(first.runners.map((runner) => runner.runnerId)).toEqual([
    firstRunnerId,
    MOCK_IDS.busyRunner,
  ]);
  expect(first.nextPageToken).not.toBe("");

  const resume = { ...page, pageToken: first.nextPageToken };
  const control = await work.listRunners(resume);
  expect(control.runners.map((runner) => runner.runnerId)).toEqual([
    MOCK_IDS.warmRunner,
  ]);

  await work.deleteRunner({ ...org, runnerId: firstRunnerId });
  await work.deleteRunner({ ...org, runnerId: MOCK_IDS.busyRunner });
  expect(await work.listRunners(resume)).toEqual(control);
  await expect(
    work.listRequests({ ...org, pageToken: first.nextPageToken }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
});

async function runnerProfileFixture() {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const audit = createClient(AuditService, transport);
  const organizationId = MOCK_IDS.acme;
  const seededRequest = {
    organizationId,
    runnerProfileId: MOCK_IDS.linuxProfile,
  };
  const { profile: seeded } = await profiles.getRunnerProfile(seededRequest);
  if (!seeded?.resources)
    throw new Error("Expected a seeded profile with resources");
  const state = async () => ({
    profiles: await profiles.listRunnerProfiles({
      organizationId,
      pageSize: 200,
    }),
    audit: await audit.listAuditEvents({ organizationId, pageSize: 200 }),
  });
  return {
    profiles,
    organizationId,
    seededRequest,
    seeded,
    resources: seeded.resources,
    state,
  };
}

test.each([
  [{ vcpuCount: 1025 }, "vcpu_count", 1024],
  [{ memoryMib: 16_777_217n }, "memory_mib", 16_777_216],
  [{ diskGib: 1_048_577n }, "disk_gib", 1_048_576],
] as const)(
  "rejects over-limit resources %s on runner profile create and update",
  async (overLimit, field, limit) => {
    const {
      profiles,
      organizationId,
      seededRequest,
      seeded,
      resources,
      state,
    } = await runnerProfileFixture();
    const invalidResources = { ...resources, ...overLimit };
    const error = {
      code: Code.InvalidArgument,
      rawMessage: `invalid resources.${field}: must be at most ${limit}`,
    };
    const before = await state();

    await expect(
      profiles.createRunnerProfile({
        organizationId,
        profile: {
          ...seeded,
          name: "over-resource-limit",
          resources: invalidResources,
        },
      }),
    ).rejects.toMatchObject(error);
    expect(await state()).toEqual(before);

    await expect(
      profiles.updateRunnerProfile({
        ...seededRequest,
        profile: { resources: invalidResources },
        updateMask: { paths: ["resources"] },
      }),
    ).rejects.toMatchObject(error);
    expect(await state()).toEqual(before);
  },
);

const invalidIdleTtl = {
  code: Code.InvalidArgument,
  rawMessage: "invalid ttl: invalid idle_ttl: must not be greater than max_ttl",
};

test("rejects a runner profile with idle TTL one millisecond above maximum TTL", async () => {
  const { profiles, organizationId, seeded, state } =
    await runnerProfileFixture();
  const before = await state();

  await expect(
    profiles.createRunnerProfile({
      organizationId,
      profile: {
        ...seeded,
        name: "over-idle-ttl-limit",
        idleTtl: durationFromMs(60_001),
        maxTtl: durationFromMs(60_000),
      },
    }),
  ).rejects.toMatchObject(invalidIdleTtl);
  expect(await state()).toEqual(before);
});

test.each([
  ["idle_ttl", { idleTtl: durationFromMs(60_001) }],
  ["max_ttl", { maxTtl: durationFromMs(59_999) }],
] as const)(
  "validates a runner profile's resulting TTLs when updating only %s",
  async (path, profile) => {
    const { profiles, seededRequest, state } = await runnerProfileFixture();
    const ttl = durationFromMs(60_000);
    await profiles.updateRunnerProfile({
      ...seededRequest,
      profile: { idleTtl: ttl, maxTtl: ttl },
      updateMask: { paths: ["idle_ttl", "max_ttl"] },
    });
    const before = await state();

    await expect(
      profiles.updateRunnerProfile({
        ...seededRequest,
        profile,
        updateMask: { paths: [path] },
      }),
    ).rejects.toMatchObject(invalidIdleTtl);
    expect(await state()).toEqual(before);
  },
);

test("creates and updates runner profiles at the resource limits with equal positive TTLs", async () => {
  const { profiles, organizationId, seededRequest, seeded } =
    await runnerProfileFixture();
  const ttl = durationFromMs(1);
  const limits = {
    resources: create(ResourcesSchema, {
      vcpuCount: 1024,
      memoryMib: 16_777_216n,
      diskGib: 1_048_576n,
    }),
    idleTtl: ttl,
    maxTtl: ttl,
  };
  const { profile: created } = await profiles.createRunnerProfile({
    organizationId,
    profile: { ...seeded, ...limits, name: "resource-limits" },
  });
  if (!created) throw new Error("Expected the created profile");
  await profiles.updateRunnerProfile({
    ...seededRequest,
    profile: limits,
    updateMask: { paths: ["resources", "idle_ttl", "max_ttl"] },
  });

  for (const runnerProfileId of [
    created.runnerProfileId,
    seededRequest.runnerProfileId,
  ]) {
    const { profile } = await profiles.getRunnerProfile({
      organizationId,
      runnerProfileId,
    });
    expect(profile).toMatchObject(limits);
  }
});

test.each([
  {
    name: "a 500 ms idle TTL",
    values: { idleTtl: create(DurationSchema, { nanos: 500_000_000 }) },
    paths: ["idle_ttl"],
  },
  {
    name: "subsecond idle and maximum TTLs",
    values: {
      idleTtl: create(DurationSchema, { nanos: 1_000_000 }),
      maxTtl: create(DurationSchema, { nanos: 500_000_000 }),
    },
    paths: ["idle_ttl", "max_ttl"],
  },
  {
    name: "a 1 ms queue wait",
    values: { maxQueueWait: create(DurationSchema, { nanos: 1_000_000 }) },
    paths: ["max_queue_wait"],
  },
  {
    name: "the exact maximum TTL and queue wait caps",
    values: {
      maxTtl: create(DurationSchema, { seconds: 604_800n }),
      maxQueueWait: create(DurationSchema, { seconds: 86_400n }),
    },
    paths: ["max_ttl", "max_queue_wait"],
  },
])(
  "preserves $name on runner profile create and update",
  async ({ values, paths }) => {
    const { profiles, organizationId, seededRequest, seeded } =
      await runnerProfileFixture();
    const { profile: created } = await profiles.createRunnerProfile({
      organizationId,
      profile: { ...seeded, ...values, name: "precise-durations" },
    });
    if (!created) throw new Error("Expected the created profile");
    expect(created).toMatchObject(values);
    expect(
      (
        await profiles.getRunnerProfile({
          organizationId,
          runnerProfileId: created.runnerProfileId,
        })
      ).profile,
    ).toMatchObject(values);

    const { profile: updated } = await profiles.updateRunnerProfile({
      ...seededRequest,
      profile: values,
      updateMask: { paths },
    });
    expect(updated).toMatchObject(values);
    expect(
      (await profiles.getRunnerProfile(seededRequest)).profile,
    ).toMatchObject(values);
  },
);

const durationFields = [
  ["idleTtl", "idle_ttl"],
  ["maxTtl", "max_ttl"],
  ["maxQueueWait", "max_queue_wait"],
] as const;

test.each(
  durationFields
    .flatMap(([field, path]) => [
      { field, path, name: "missing", components: undefined },
      { field, path, name: "zero", components: { seconds: 0n } },
      {
        field,
        path,
        name: "negative",
        components: { seconds: -1n },
      },
      {
        field,
        path,
        name: "above the protobuf seconds bound",
        components: { seconds: 315_576_000_001n },
      },
      ...[1, -1, -1_000_000, 1_000_000_000].map((nanos) => ({
        field,
        path,
        name: `${nanos} invalid nanos`,
        components: { nanos },
      })),
    ])
    .concat([
      {
        field: "maxTtl",
        path: "max_ttl",
        name: "1 ms above 7 days",
        components: { seconds: 604_800n, nanos: 1_000_000 },
      },
      {
        field: "maxQueueWait",
        path: "max_queue_wait",
        name: "1 ms above 24 hours",
        components: { seconds: 86_400n, nanos: 1_000_000 },
      },
    ]),
)(
  "rejects $path with $name without changing profiles or audits",
  async ({ field, path, components }) => {
    const { profiles, organizationId, seededRequest, seeded, state } =
      await runnerProfileFixture();
    const duration =
      components === undefined
        ? undefined
        : create(DurationSchema, {
            seconds: seeded[field]?.seconds ?? 0n,
            ...components,
          });
    const before = await state();
    const error = { code: Code.InvalidArgument };
    await expect(
      profiles.createRunnerProfile({
        organizationId,
        profile: { ...seeded, name: "invalid-duration", [field]: duration },
      }),
    ).rejects.toMatchObject(error);
    expect(await state()).toEqual(before);

    await expect(
      profiles.updateRunnerProfile({
        ...seededRequest,
        profile: { [field]: duration },
        updateMask: { paths: [path] },
      }),
    ).rejects.toMatchObject(error);
    expect(await state()).toEqual(before);
  },
);

test("request states override includeEnded before pagination", async () => {
  const work = createClient(WorkService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const terminalStates = [RequestState.ENDED];
  const mixedStates = [RequestState.RUNNING, RequestState.ENDED];
  const activeIds = [
    MOCK_IDS.runningJob,
    MOCK_IDS.queuedJob,
    MOCK_IDS.queuedAgent,
    MOCK_IDS.queuedDev,
  ];

  for (const includeEnded of [undefined, false, true]) {
    const terminal = await work.listRequests({
      organizationId,
      includeEnded,
      states: terminalStates,
    });
    expect(terminal.requests.map((request) => request.requestId)).toEqual([
      MOCK_IDS.endedJob,
    ]);
    const mixed = await work.listRequests({
      organizationId,
      includeEnded,
      states: mixedStates,
    });
    expect(mixed.requests.map((request) => request.requestId)).toEqual([
      MOCK_IDS.runningJob,
      MOCK_IDS.endedJob,
    ]);
    const defaults = await work.listRequests({ organizationId, includeEnded });
    expect(defaults.requests.map((request) => request.requestId)).toEqual(
      includeEnded ? [...activeIds, MOCK_IDS.endedJob] : activeIds,
    );
  }

  for (const filter of [
    { runnerProfileId: MOCK_IDS.devProfile },
    { kind: WorkloadKind.DEV_SESSION },
  ]) {
    const result = await work.listRequests({
      organizationId,
      states: terminalStates,
      ...filter,
    });
    expect(result.requests).toEqual([]);
  }

  const page = { organizationId, states: mixedStates, pageSize: 1 };
  const first = await work.listRequests(page);
  expect(first.requests.map((request) => request.requestId)).toEqual([
    MOCK_IDS.runningJob,
  ]);
  expect(first.nextPageToken).not.toBe("");
  const last = await work.listRequests({
    ...page,
    pageToken: first.nextPageToken,
  });
  expect(last.requests.map((request) => request.requestId)).toEqual([
    MOCK_IDS.endedJob,
  ]);
  expect(last.nextPageToken).toBe("");
});

test("runner states override includeEnded and respect the profile filter", async () => {
  const work = createClient(WorkService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const terminalStates = [RunnerState.DELETED];
  const activeIds = [MOCK_IDS.busyRunner, MOCK_IDS.warmRunner];

  for (const includeEnded of [undefined, false, true]) {
    const terminal = await work.listRunners({
      organizationId,
      includeEnded,
      states: terminalStates,
    });
    expect(terminal.runners.map((runner) => runner.runnerId)).toEqual([
      MOCK_IDS.deletedRunner,
    ]);
    const mixed = await work.listRunners({
      organizationId,
      includeEnded,
      states: [RunnerState.BUSY, RunnerState.DELETED],
    });
    expect(mixed.runners.map((runner) => runner.runnerId)).toEqual([
      MOCK_IDS.busyRunner,
      MOCK_IDS.deletedRunner,
    ]);
    const defaults = await work.listRunners({ organizationId, includeEnded });
    expect(defaults.runners.map((runner) => runner.runnerId)).toEqual(
      includeEnded ? [...activeIds, MOCK_IDS.deletedRunner] : activeIds,
    );
  }

  const otherProfile = await work.listRunners({
    organizationId,
    states: terminalStates,
    runnerProfileId: MOCK_IDS.devProfile,
  });
  expect(otherProfile.runners).toEqual([]);
});

test("dev session states override includeEnded and respect owner and profile filters", async () => {
  const sessions = createClient(DevSessionService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const terminalStates = [RequestState.ENDED];
  // Dev sessions are listed in ascending ID order, as in the production API.
  const mixedIds = [MOCK_IDS.devSessionOther, MOCK_IDS.queuedDev];

  for (const includeEnded of [undefined, false, true]) {
    const terminal = await sessions.listDevSessions({
      organizationId,
      includeEnded,
      states: terminalStates,
    });
    expect(terminal.devSessions.map((session) => session.devSessionId)).toEqual(
      [MOCK_IDS.devSessionOther],
    );
    const mixed = await sessions.listDevSessions({
      organizationId,
      includeEnded,
      states: [RequestState.QUEUED, RequestState.ENDED],
    });
    expect(mixed.devSessions.map((session) => session.devSessionId)).toEqual(
      mixedIds,
    );
    const defaults = await sessions.listDevSessions({
      organizationId,
      includeEnded,
    });
    expect(defaults.devSessions.map((session) => session.devSessionId)).toEqual(
      includeEnded ? mixedIds : [MOCK_IDS.queuedDev],
    );
  }

  const filters = {
    organizationId,
    states: terminalStates,
    includeEnded: false,
  };
  const { devSession } = await sessions.getDevSession({
    organizationId,
    devSessionId: MOCK_IDS.devSessionOther,
  });
  if (!devSession) throw new Error("Expected the seeded ended dev session");
  const matchingOwner = await sessions.listDevSessions({
    ...filters,
    owner: { case: "ownerUserId", value: devSession.ownerUserId },
  });
  expect(
    matchingOwner.devSessions.map((session) => session.devSessionId),
  ).toEqual([MOCK_IDS.devSessionOther]);
  const caller = await sessions.listDevSessions({
    ...filters,
    owner: { case: "ownedByCaller", value: true },
  });
  expect(caller.devSessions).toEqual([]);
  const otherProfile = await sessions.listDevSessions({
    ...filters,
    runnerProfileId: MOCK_IDS.linuxProfile,
  });
  expect(otherProfile.devSessions).toEqual([]);
});

test("dev sessions use the current name of their runner profile", async () => {
  const organizationId = MOCK_IDS.acme;
  const transport = createMockTransport({
    workFixtures: [
      {
        organizationId,
        devSessions: [
          {
            devSessionId: "different-profile-session",
            runnerProfileId: MOCK_IDS.linuxProfile,
            runnerProfileName: "linux-build",
            state: RequestState.ENDED,
          },
          {
            devSessionId: "missing-profile-session",
            runnerProfileId: "missing-profile",
            runnerProfileName: "former-profile",
            state: RequestState.ENDED,
          },
        ],
      },
    ],
  });
  const profiles = createClient(RunnerProfileService, transport);
  const sessions = createClient(DevSessionService, transport);

  // The seeded profile is a legacy Windows profile, which the API accepts
  // only when the update also moves it to a supported guest OS.
  await profiles.updateRunnerProfile({
    organizationId,
    runnerProfileId: MOCK_IDS.devProfile,
    profile: {
      name: "windows-dev-renamed",
      guestOs: GuestOs.LINUX,
      workspacePath: "/work",
      source: { case: "baseImage", value: GuestOs.LINUX },
    },
    updateMask: {
      paths: ["name", "guest_os", "workspace_path", "base_image"],
    },
  });

  const { devSessions } = await sessions.listDevSessions({
    organizationId,
    includeEnded: true,
  });
  expect(
    Object.fromEntries(
      devSessions.map((session) => [
        session.devSessionId,
        session.runnerProfileName,
      ]),
    ),
  ).toEqual({
    [MOCK_IDS.queuedDev]: "windows-dev-renamed",
    [MOCK_IDS.devSessionOther]: "windows-dev-renamed",
    "different-profile-session": "linux-build",
    "missing-profile-session": "former-profile",
  });
  const { devSession } = await sessions.getDevSession({
    organizationId,
    devSessionId: MOCK_IDS.queuedDev,
  });
  expect(devSession?.runnerProfileName).toBe("windows-dev-renamed");

  const deleted = await sessions.deleteDevSession({
    organizationId,
    devSessionId: MOCK_IDS.queuedDev,
  });
  expect(deleted.devSession?.runnerProfileName).toBe("windows-dev-renamed");
});

test("listing personal API keys reports expiry at the current time", async () => {
  const issuedAt = Date.UTC(2026, 0, 1);
  const expiresAt = timestampFromMs(issuedAt + 2_250);
  const clock = rs.spyOn(Date, "now").mockReturnValue(issuedAt);
  try {
    const apiKeys = createClient(ApiKeyService, createMockTransport());
    const organizationId = MOCK_IDS.acme;
    const { apiKey: expiring } = await apiKeys.createApiKey({
      organizationId,
      name: "expiring",
      expiresAt,
    });
    const { apiKey: permanent } = await apiKeys.createApiKey({
      organizationId,
      name: "permanent",
    });
    const { apiKey: revocable } = await apiKeys.createApiKey({
      organizationId,
      name: "revocable",
      expiresAt,
    });
    if (!revocable) throw new Error("Expected a key to revoke");
    const { apiKey: revoked } = await apiKeys.revokeApiKey({
      organizationId,
      apiKeyId: revocable.apiKeyId,
    });

    const firstPage = await apiKeys.listApiKeys({
      organizationId,
      pageSize: 1,
    });
    expect(firstPage.apiKeys.map((key) => key.apiKeyId)).toEqual([
      MOCK_IDS.apiKey,
    ]);
    expect(firstPage.nextPageToken).toBe("1");

    for (const [offsetMs, state] of [
      [-1, ApiKeyState.ACTIVE],
      [0, ApiKeyState.EXPIRED],
      [1, ApiKeyState.EXPIRED],
    ] as const) {
      clock.mockReturnValue(timestampMs(expiresAt) + offsetMs);
      const page = await apiKeys.listApiKeys({
        organizationId,
        pageToken: firstPage.nextPageToken,
        pageSize: 1,
      });
      expect(page.apiKeys).toEqual([{ ...expiring, expiresAt, state }]);
      expect(page.nextPageToken).toBe("2");
    }

    const lastPage = await apiKeys.listApiKeys({
      organizationId,
      pageToken: "2",
      pageSize: 2,
    });
    expect(lastPage.apiKeys).toEqual([
      { ...permanent, state: ApiKeyState.ACTIVE },
      { ...revoked, expiresAt, state: ApiKeyState.REVOKED },
    ]);
    expect(lastPage.nextPageToken).toBe("");
  } finally {
    clock.mockRestore();
  }
});

test("repeating an API key revocation preserves its timestamp and audit event", async () => {
  const revokedAt = Date.UTC(2026, 0, 1);
  const clock = rs.spyOn(Date, "now").mockReturnValue(revokedAt);
  try {
    const transport = createMockTransport();
    const apiKeys = createClient(ApiKeyService, transport);
    const audit = createClient(AuditService, transport);
    const organizationId = MOCK_IDS.acme;
    const { apiKey } = await apiKeys.createApiKey({
      organizationId,
      name: "repeat-revoke",
    });
    if (!apiKey) throw new Error("Expected a key to revoke");
    const { apiKeyId } = apiKey;
    const input = { organizationId, apiKeyId };

    const first = await apiKeys.revokeApiKey(input);
    expect(first.apiKey).toEqual({
      ...apiKey,
      state: ApiKeyState.REVOKED,
      revokedAt: timestampFromMs(revokedAt),
    });
    const afterFirst = await audit.listAuditEvents({ organizationId });
    const revocations = afterFirst.events.filter(
      (event) =>
        event.action === AuditAction.API_KEY_REVOKED &&
        event.targetId === apiKeyId,
    );
    expect(revocations).toHaveLength(1);
    expect(revocations[0]).toMatchObject({
      targetKind: AuditTargetKind.API_KEY,
      subjectUserId: MOCK_USER,
      createTime: timestampFromMs(revokedAt),
    });

    clock.mockReturnValue(revokedAt + 1000);
    expect(await apiKeys.revokeApiKey(input)).toEqual(first);
    const { apiKeys: listed } = await apiKeys.listApiKeys({ organizationId });
    expect(listed.find((key) => key.apiKeyId === apiKeyId)).toEqual(
      first.apiKey,
    );
    expect(await audit.listAuditEvents({ organizationId })).toEqual(afterFirst);

    await expect(
      apiKeys.revokeApiKey({ ...input, apiKeyId: "unknown-key" }),
    ).rejects.toMatchObject({ code: Code.NotFound });
    await expect(
      apiKeys.revokeApiKey({ ...input, organizationId: MOCK_IDS.contoso }),
    ).rejects.toMatchObject({
      code: Code.NotFound,
      rawMessage: "organization not found",
    });
    expect(await audit.listAuditEvents({ organizationId })).toEqual(afterFirst);
  } finally {
    clock.mockRestore();
  }
});

test("leaving an organization audits each newly revoked personal key once", async () => {
  const transport = connectToAcmeWithRejoinInvitation();
  const { acme: organizationId } = MOCK_IDS;
  const org = { organizationId };
  const keys = createClient(ApiKeyService, transport);
  const audit = createClient(AuditService, transport);
  const members = createClient(MemberService, transport);
  const organizations = createClient(OrganizationService, transport);

  const { apiKey: activeKey } = await keys.createApiKey({
    ...org,
    name: "active before leaving",
  });
  const { apiKey: previousKey } = await keys.createApiKey({
    ...org,
    name: "revoked before leaving",
  });
  if (!activeKey || !previousKey) throw new Error("Expected personal keys");
  const previousRevocation = await keys.revokeApiKey({
    ...org,
    apiKeyId: previousKey.apiKeyId,
  });
  const auditBefore = await audit.listAuditEvents(org);

  await organizations.transferOwnership({ ...org, userId: "mock-user-ada" });
  await members.removeMember({ ...org, userId: MOCK_USER });
  await expect(audit.listAuditEvents(org)).rejects.toMatchObject({
    code: Code.NotFound,
  });
  await members.acceptInvitation({ invitationSecret: rejoinInvitation.secret });

  const { events } = await audit.listAuditEvents(org);
  const revocations = events.filter(
    (event) => event.action === AuditAction.API_KEY_REVOKED,
  );
  expect(revocations).toHaveLength(3);
  const { apiKeys } = await keys.listApiKeys(org);
  for (const keyId of [MOCK_IDS.apiKey, activeKey.apiKeyId]) {
    const key = apiKeys.find((key) => key.apiKeyId === keyId);
    expect(key).toMatchObject({ state: ApiKeyState.REVOKED });
    expect(key?.revokedAt).toBeDefined();
    expect(revocations.filter((event) => event.targetId === keyId)).toEqual([
      expect.objectContaining({
        actorUserId: MOCK_USER,
        targetKind: AuditTargetKind.API_KEY,
        subjectUserId: MOCK_USER,
        createTime: key?.revokedAt,
      }),
    ]);
  }
  expect(apiKeys.find((key) => key.apiKeyId === previousKey.apiKeyId)).toEqual(
    previousRevocation.apiKey,
  );
  expect(
    revocations.find((event) => event.targetId === previousKey.apiKeyId),
  ).toEqual(
    auditBefore.events.find(
      (event) => event.action === AuditAction.API_KEY_REVOKED,
    ),
  );
  expect(
    events.filter((event) => event.action === AuditAction.MEMBER_REMOVED),
  ).toEqual([
    expect.objectContaining({
      actorUserId: MOCK_USER,
      targetKind: AuditTargetKind.MEMBERSHIP,
      subjectUserId: MOCK_USER,
    }),
  ]);
});

const apiKeyClock = Date.UTC(2026, 0, 1) + 250;
const apiKeyClockTimestamp = timestampFromMs(apiKeyClock);

const linuxProfile = {
  organizationId: MOCK_IDS.acme,
  runnerProfileId: MOCK_IDS.linuxProfile,
};
test.each([
  { label: "an omitted update mask", mask: {} },
  {
    label: "an update mask with zero paths",
    mask: { updateMask: { paths: [] } },
  },
])(
  "rejects $label without changing the profile or its audit history",
  async ({ mask }) => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const audit = createClient(AuditService, transport);
    const auditRequest = { organizationId: linuxProfile.organizationId };
    const before = structuredClone(
      await profiles.getRunnerProfile(linuxProfile),
    );
    const auditsBefore = structuredClone(
      await audit.listAuditEvents(auditRequest),
    );

    await expect(
      profiles.updateRunnerProfile({
        ...linuxProfile,
        profile: { name: "linux-build-new" },
        ...mask,
      }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "invalid update_mask: must name at least one path",
    });

    expect(await profiles.getRunnerProfile(linuxProfile)).toEqual(before);
    expect(await audit.listAuditEvents(auditRequest)).toEqual(auditsBefore);
  },
);

test("updates the runner profile name and label and adds one audit event", async () => {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const audit = createClient(AuditService, transport);
  const auditRequest = { organizationId: linuxProfile.organizationId };
  const auditsBefore = structuredClone(
    await audit.listAuditEvents(auditRequest),
  );

  const updated = await profiles.updateRunnerProfile({
    ...linuxProfile,
    profile: { name: "linux-build-new" },
    updateMask: { paths: ["name"] },
  });

  expect(updated.profile).toMatchObject({
    name: "linux-build-new",
    githubLabel: "sandrun-linux-build-new",
  });
  expect((await profiles.getRunnerProfile(linuxProfile)).profile).toEqual(
    updated.profile,
  );
  const auditAfter = await audit.listAuditEvents(auditRequest);
  const [event, ...events] = auditAfter.events;
  expect(event).toMatchObject({
    action: AuditAction.RUNNER_PROFILE_UPDATED,
    targetKind: AuditTargetKind.RUNNER_PROFILE,
    targetId: linuxProfile.runnerProfileId,
  });
  expect({ ...auditAfter, events }).toEqual(auditsBefore);
});

const seededResources = { vcpuCount: 4, memoryMib: 8192n, diskGib: 64n };

test.each([
  {
    paths: ["resources.vcpu_count"],
    resources: { vcpuCount: 8 },
  },
  {
    paths: ["resources.memory_mib"],
    resources: { memoryMib: 12288n },
  },
  {
    paths: ["resources.disk_gib"],
    resources: { diskGib: 96n },
  },
  {
    paths: ["resources.memory_mib", "resources.disk_gib"],
    resources: { memoryMib: 12288n, diskGib: 96n },
  },
  {
    paths: ["resources"],
    resources: { vcpuCount: 8, memoryMib: 12288n, diskGib: 96n },
  },
])(
  "updates the runner profile with mask $paths",
  async ({ paths, resources }) => {
    const profiles = createClient(RunnerProfileService, createMockTransport());

    const { profile } = await profiles.updateRunnerProfile({
      ...linuxProfile,
      profile: { resources },
      updateMask: { paths },
    });

    const expected = { ...seededResources, ...resources };
    expect(profile?.resources).toMatchObject(expected);
    expect((await profiles.getRunnerProfile(linuxProfile)).profile).toEqual(
      profile,
    );
  },
);

test.each([
  {
    label: "a zero masked value",
    paths: ["resources.memory_mib"],
    resources: { memoryMib: 0n },
    rawMessage: "resources must be greater than zero",
  },
  {
    label: "a missing resources message",
    paths: ["resources.memory_mib"],
    resources: undefined,
    rawMessage: "resources must be greater than zero",
  },
  {
    label: "an omitted value after a valid masked value",
    paths: ["resources.memory_mib", "resources.disk_gib"],
    resources: { memoryMib: 12288n },
    rawMessage: "resources must be greater than zero",
  },
  {
    label: "an unknown path after a valid masked value",
    paths: ["resources.memory_mib", "resources.unsupported"],
    resources: { memoryMib: 12288n },
    rawMessage: "unknown mask path resources.unsupported",
  },
])(
  "rejects a resource mask with $label without changing the profile or its audit history",
  async ({ paths, resources, rawMessage }) => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const audit = createClient(AuditService, transport);
    const auditRequest = { organizationId: linuxProfile.organizationId };
    const before = structuredClone(
      await profiles.getRunnerProfile(linuxProfile),
    );
    const auditsBefore = structuredClone(
      await audit.listAuditEvents(auditRequest),
    );

    await expect(
      profiles.updateRunnerProfile({
        ...linuxProfile,
        profile: { resources },
        updateMask: { paths },
      }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument, rawMessage });

    expect(await profiles.getRunnerProfile(linuxProfile)).toEqual(before);
    expect(await audit.listAuditEvents(auditRequest)).toEqual(auditsBefore);
  },
);

const profileOrganization = { organizationId: MOCK_IDS.acme };
const validProfileInput = {
  name: "new-profile",
  guestOs: GuestOs.LINUX,
  source: { case: "baseImage", value: GuestOs.LINUX },
  resources: seededResources,
  networkMode: NetworkMode.OUTBOUND,
  idleTtl: durationFromMs(60_000),
  maxTtl: durationFromMs(600_000),
  maxQueueWait: durationFromMs(60_000),
} as const;

const templateSource = {
  case: "ownsandTemplateId",
  value: "0193a000-0000-7000-8000-0000000000ca",
} as const;

/** `/System/Volumes/Data/private/tmp`, four 228-byte parents and the leaf. */
function macosSyncWorkspacePath(leaf: string): string {
  return (
    "/System/Volumes/Data/private/tmp" +
    ["a", "b", "c", "d"].map((c) => "/" + c.repeat(228)).join("") +
    "/" +
    leaf
  );
}

test.each([
  { guestOs: GuestOs.LINUX, valid: "/work", next: "/next", invalid: "work" },
  { guestOs: GuestOs.MACOS, valid: "/work", next: "/next", invalid: "work" },
  // A macOS parent component over the 255 UTF-16 code unit file name limit
  // fails `mkdir -p` after dispatch. The limit counts code units, not bytes.
  {
    guestOs: GuestOs.MACOS,
    valid: `/${"a".repeat(255)}/work`,
    next: "/next",
    invalid: `/${"a".repeat(256)}/work`,
  },
  {
    guestOs: GuestOs.MACOS,
    valid: `/${"é".repeat(255)}/work`,
    next: "/next",
    invalid: `/${"\u{1F600}".repeat(128)}/work`,
  },
  // A Linux parent component over the 255 UTF-8 byte file name limit of ext4
  // fails `mkdir -p` after dispatch. The limit counts bytes, not characters.
  {
    guestOs: GuestOs.LINUX,
    valid: `/${"a".repeat(255)}/work`,
    next: "/next",
    invalid: `/${"a".repeat(256)}/work`,
  },
  {
    guestOs: GuestOs.LINUX,
    valid: `/${"é".repeat(127)}a/work`,
    next: "/next",
    invalid: `/${"é".repeat(150)}/work`,
  },
  // The final segment leaves no room for the sync file names.
  {
    guestOs: GuestOs.LINUX,
    valid: "/work",
    next: "/next",
    invalid: `/home/${"a".repeat(250)}`,
  },
  // The macOS guest looks a path up in 1,024 bytes including the NUL, and sync
  // adds up to 64 bytes, so a macOS workspace has at most 959 UTF-8 bytes. The
  // leaf of the 959-byte path has 10 bytes; nine ASCII bytes and "é" make 960
  // bytes but only 959 UTF-16 code units.
  {
    guestOs: GuestOs.MACOS,
    valid: macosSyncWorkspacePath("l".repeat(10)),
    next: "/next",
    invalid: macosSyncWorkspacePath("l".repeat(11)),
  },
  {
    guestOs: GuestOs.MACOS,
    valid: macosSyncWorkspacePath("l".repeat(10)),
    next: "/next",
    invalid: macosSyncWorkspacePath("l".repeat(9) + "é"),
  },
  // Linux keeps 1,024 bytes.
  {
    guestOs: GuestOs.LINUX,
    valid: macosSyncWorkspacePath("l".repeat(75)),
    next: "/next",
    invalid: macosSyncWorkspacePath("l".repeat(76)),
  },
])(
  "rejects workspace $invalid on create and update for guest OS $guestOs",
  async ({ guestOs, valid, next, invalid }) => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const audit = createClient(AuditService, transport);
    const input = {
      ...validProfileInput,
      workloadKind: WorkloadKind.DEV_SESSION,
      guestOs,
      source: { case: "baseImage", value: guestOs } as const,
    };
    const before = structuredClone(
      await profiles.listRunnerProfiles(profileOrganization),
    );
    const auditBefore = structuredClone(
      await audit.listAuditEvents(profileOrganization),
    );

    await expect(
      profiles.createRunnerProfile({
        ...profileOrganization,
        profile: { ...input, workspacePath: invalid },
      }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
    expect(await profiles.listRunnerProfiles(profileOrganization)).toEqual(
      before,
    );
    expect(await audit.listAuditEvents(profileOrganization)).toEqual(
      auditBefore,
    );

    const { profile } = await profiles.createRunnerProfile({
      ...profileOrganization,
      profile: { ...input, workspacePath: valid },
    });
    expect(profile?.workspacePath).toBe(valid);

    const id = {
      ...profileOrganization,
      runnerProfileId: profile!.runnerProfileId,
    };
    const stored = structuredClone(await profiles.getRunnerProfile(id));
    const auditAfterCreate = structuredClone(
      await audit.listAuditEvents(profileOrganization),
    );
    const update = { ...id, updateMask: { paths: ["workspace_path"] } };

    await expect(
      profiles.updateRunnerProfile({
        ...update,
        profile: { workspacePath: invalid },
      }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
    expect(await profiles.getRunnerProfile(id)).toEqual(stored);
    expect(await audit.listAuditEvents(profileOrganization)).toEqual(
      auditAfterCreate,
    );

    await profiles.updateRunnerProfile({
      ...update,
      profile: { workspacePath: next },
    });
    expect((await profiles.getRunnerProfile(id)).profile?.workspacePath).toBe(
      next,
    );
  },
);

test("names the 959 byte limit of a macOS workspace and repairs a saved over-limit path in one update", async () => {
  // A 1,008 byte workspace passed the 1,024 byte limit that applied before the
  // macOS limit existed. Keep it as the saved path of the seeded profile.
  const saved = `/${["a", "b", "c", "d"].map((c) => c.repeat(249)).join("/")}/project`;
  expect(new TextEncoder().encode(saved)).toHaveLength(1008);
  const transport = createMockTransport({ acmeDevWorkspacePath: saved });
  const profiles = createClient(RunnerProfileService, transport);
  const saved959 = macosSyncWorkspacePath("l".repeat(10));
  const input = {
    ...validProfileInput,
    workloadKind: WorkloadKind.DEV_SESSION,
    guestOs: GuestOs.MACOS,
    source: { case: "baseImage", value: GuestOs.MACOS } as const,
  };

  await expect(
    profiles.createRunnerProfile({
      ...profileOrganization,
      profile: { ...input, workspacePath: saved },
    }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: expect.stringMatching(
      /^invalid workspace_path: .* 959 UTF-8 bytes in total on MACOS$/,
    ),
  });
  await expect(
    profiles.createRunnerProfile({
      ...profileOrganization,
      profile: {
        ...input,
        workspacePath: macosSyncWorkspacePath("l".repeat(9) + "é"),
      },
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });

  // The saved profile stays visible, and one update replaces its path.
  const legacy = {
    organizationId: MOCK_IDS.acme,
    runnerProfileId: MOCK_IDS.devProfile,
  };
  expect((await profiles.getRunnerProfile(legacy)).profile?.workspacePath).toBe(
    saved,
  );
  const repaired = await profiles.updateRunnerProfile({
    ...legacy,
    profile: {
      guestOs: GuestOs.MACOS,
      workspacePath: saved959,
      source: { case: "baseImage", value: GuestOs.MACOS },
    },
    updateMask: { paths: ["guest_os", "workspace_path", "base_image"] },
  });
  expect(repaired.profile?.workspacePath).toBe(saved959);
  expect((await profiles.getRunnerProfile(legacy)).profile?.workspacePath).toBe(
    saved959,
  );
});

const windowsSources = [
  ["base image", { case: "baseImage", value: GuestOs.WINDOWS }],
  ["template", templateSource],
] as const;

test.each(windowsSources)(
  "rejects a Windows %s on create and keeps the supported sources",
  async (_, windowsSource) => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const audit = createClient(AuditService, transport);
    const before = structuredClone(
      await profiles.listRunnerProfiles(profileOrganization),
    );
    const auditBefore = structuredClone(
      await audit.listAuditEvents(profileOrganization),
    );

    for (const workloadKind of [
      WorkloadKind.GITHUB_JOB,
      WorkloadKind.DEV_SESSION,
    ]) {
      await expect(
        profiles.createRunnerProfile({
          ...profileOrganization,
          profile: {
            ...validProfileInput,
            workloadKind,
            workspacePath:
              workloadKind === WorkloadKind.DEV_SESSION ? "C:\\work" : "",
            name: "windows-new",
            guestOs: GuestOs.WINDOWS,
            source: windowsSource,
          },
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: WINDOWS_PROFILE_MESSAGE,
      });
    }
    expect(await profiles.listRunnerProfiles(profileOrganization)).toEqual(
      before,
    );
    expect(await audit.listAuditEvents(profileOrganization)).toEqual(
      auditBefore,
    );

    for (const [name, guestOs, source] of [
      [
        "linux-base",
        GuestOs.LINUX,
        { case: "baseImage", value: GuestOs.LINUX },
      ],
      [
        "macos-base",
        GuestOs.MACOS,
        { case: "baseImage", value: GuestOs.MACOS },
      ],
    ] as const) {
      const { profile } = await profiles.createRunnerProfile({
        ...profileOrganization,
        profile: {
          ...validProfileInput,
          workloadKind: WorkloadKind.GITHUB_JOB,
          name,
          guestOs,
          source,
        },
      });
      expect(profile?.guestOs).toBe(guestOs);
    }
  },
);

test.each([
  { paths: ["guest_os", "source"], source: windowsSources[0][1] },
  { paths: ["guest_os", "base_image"], source: windowsSources[0][1] },
  { paths: ["guest_os", "source"], source: windowsSources[1][1] },
])(
  "rejects updating a profile into Windows with mask $paths and source $source.case",
  async ({ paths, source }) => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const audit = createClient(AuditService, transport);
    const auditRequest = { organizationId: linuxProfile.organizationId };
    const before = structuredClone(
      await profiles.getRunnerProfile(linuxProfile),
    );
    const auditsBefore = structuredClone(
      await audit.listAuditEvents(auditRequest),
    );

    await expect(
      profiles.updateRunnerProfile({
        ...linuxProfile,
        profile: { guestOs: GuestOs.WINDOWS, source },
        updateMask: { paths },
      }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: WINDOWS_PROFILE_MESSAGE,
    });

    expect(await profiles.getRunnerProfile(linuxProfile)).toEqual(before);
    expect(await audit.listAuditEvents(auditRequest)).toEqual(auditsBefore);
  },
);

/** The profile list and the audit log, to prove that a rejection changes neither. */
async function snapshotProfiles(
  transport: ReturnType<typeof createMockTransport>,
) {
  const profiles = createClient(RunnerProfileService, transport);
  const audit = createClient(AuditService, transport);
  return {
    list: structuredClone(
      await profiles.listRunnerProfiles(profileOrganization),
    ),
    audit: structuredClone(await audit.listAuditEvents(profileOrganization)),
  };
}

const windowsProfileRejection = {
  code: Code.InvalidArgument,
  rawMessage: WINDOWS_PROFILE_MESSAGE,
};

test.each([
  { label: "an invalid name", override: { name: "Bad Name" } },
  {
    label: "an unspecified workload kind",
    override: { workloadKind: WorkloadKind.UNSPECIFIED },
  },
  {
    label: "a DEV_SESSION without a workspace path",
    override: { workloadKind: WorkloadKind.DEV_SESSION },
  },
  {
    label: "an agent integration on a GITHUB_JOB",
    override: { agentIntegrationId: MOCK_IDS.claudeIntegration },
  },
])(
  "reports the Windows rejection before $label on create",
  async ({ override }) => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const before = await snapshotProfiles(transport);

    await expect(
      profiles.createRunnerProfile({
        ...profileOrganization,
        profile: {
          ...validProfileInput,
          workloadKind: WorkloadKind.GITHUB_JOB,
          guestOs: GuestOs.WINDOWS,
          source: { case: "baseImage", value: GuestOs.WINDOWS },
          ...override,
        },
      }),
    ).rejects.toMatchObject(windowsProfileRejection);
    expect(await snapshotProfiles(transport)).toEqual(before);
  },
);

test.each([
  { paths: ["name"], profile: { name: "Bad Name" } },
  {
    paths: ["workload_kind"],
    profile: { workloadKind: WorkloadKind.GITHUB_JOB },
  },
  { paths: ["not_a_field"], profile: {} },
  { paths: ["base_image"], profile: {} },
])(
  "reports the Windows rejection before the error of mask $paths on a legacy profile",
  async ({ paths, profile }) => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const before = await snapshotProfiles(transport);

    await expect(
      profiles.updateRunnerProfile({
        organizationId: MOCK_IDS.acme,
        runnerProfileId: MOCK_IDS.devProfile,
        profile,
        updateMask: { paths },
      }),
    ).rejects.toMatchObject(windowsProfileRejection);
    expect(await snapshotProfiles(transport)).toEqual(before);
  },
);

test("reports the Windows rejection before a name error on an update into Windows", async () => {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const before = await snapshotProfiles(transport);

  await expect(
    profiles.updateRunnerProfile({
      ...linuxProfile,
      profile: { name: "Bad Name", guestOs: GuestOs.WINDOWS },
      updateMask: { paths: ["name", "guest_os"] },
    }),
  ).rejects.toMatchObject(windowsProfileRejection);
  expect(await snapshotProfiles(transport)).toEqual(before);
});

test("keeps the name error for a LINUX profile", async () => {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const before = await snapshotProfiles(transport);

  await expect(
    profiles.createRunnerProfile({
      ...profileOrganization,
      profile: {
        ...validProfileInput,
        workloadKind: WorkloadKind.GITHUB_JOB,
        name: "Bad Name",
      },
    }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "name must be lowercase kebab-case with 1 to 40 characters",
  });
  expect(await snapshotProfiles(transport)).toEqual(before);
});

test.each([
  {
    label: "workload kind 999",
    override: { workloadKind: 999 as WorkloadKind },
    message:
      "invalid workload_kind: must be GITHUB_JOB, AGENT_SESSION or DEV_SESSION",
  },
  {
    label: "guest OS 999",
    override: { guestOs: 999 as GuestOs },
    message: "invalid guest_os: must be LINUX, MACOS or WINDOWS",
  },
  {
    label: "guest OS 999 on a dev session",
    override: {
      workloadKind: WorkloadKind.DEV_SESSION,
      workspacePath: "/work",
      guestOs: 999 as GuestOs,
    },
    message: "invalid guest_os: must be LINUX, MACOS or WINDOWS",
  },
  {
    label: "unspecified workload kind",
    override: { workloadKind: WorkloadKind.UNSPECIFIED },
    message: "workload_kind is required",
  },
  {
    label: "unspecified guest OS",
    override: { guestOs: GuestOs.UNSPECIFIED },
    message: "guest_os is required",
  },
])(
  "rejects $label on create without storing or auditing it",
  async ({ override, message }) => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const before = await snapshotProfiles(transport);

    await expect(
      profiles.createRunnerProfile({
        ...profileOrganization,
        profile: {
          ...validProfileInput,
          workloadKind: WorkloadKind.GITHUB_JOB,
          ...override,
        },
      }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: message,
    });

    expect(await snapshotProfiles(transport)).toEqual(before);
  },
);

test("rejects updating a profile into guest OS 999 and keeps the profile and audit log", async () => {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const stored = structuredClone(await profiles.getRunnerProfile(linuxProfile));
  const before = await snapshotProfiles(transport);

  await expect(
    profiles.updateRunnerProfile({
      ...linuxProfile,
      profile: { guestOs: 999 as GuestOs },
      updateMask: { paths: ["guest_os"] },
    }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "invalid guest_os: must be LINUX, MACOS or WINDOWS",
  });

  expect(await profiles.getRunnerProfile(linuxProfile)).toEqual(stored);
  expect(await snapshotProfiles(transport)).toEqual(before);
});

const agentProfile = (agentIntegrationId: string, guestOs: GuestOs) => ({
  ...validProfileInput,
  name: "agent-new",
  workloadKind: WorkloadKind.AGENT_SESSION,
  agentIntegrationId,
  guestOs,
  source: { case: "baseImage", value: guestOs } as const,
});

test.each([
  {
    integration: MOCK_IDS.claudeIntegration,
    vendor: "Claude Code",
    guestOs: GuestOs.LINUX,
  },
  {
    integration: MOCK_IDS.claudeIntegration,
    vendor: "Claude Code",
    guestOs: GuestOs.MACOS,
  },
])(
  "creates an AGENT_SESSION profile of $vendor with the supported guest OS $guestOs",
  async ({ integration, guestOs }) => {
    const profiles = createClient(RunnerProfileService, createMockTransport());

    const { profile } = await profiles.createRunnerProfile({
      ...profileOrganization,
      profile: agentProfile(integration, guestOs),
    });

    expect(profile?.guestOs).toBe(guestOs);
  },
);

test("rejects an AGENT_SESSION profile of every Codex guest OS while none is verified", async () => {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const before = await snapshotProfiles(transport);

  for (const guestOs of [GuestOs.LINUX, GuestOs.MACOS]) {
    await expect(
      profiles.createRunnerProfile({
        ...profileOrganization,
        profile: agentProfile(MOCK_IDS.codexIntegration, guestOs),
      }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage:
        "invalid guest_os: no guest OS is verified for OPENAI_CODEX yet",
    });
  }

  expect(await snapshotProfiles(transport)).toEqual(before);
});

test("accepts only the verified Codex guest OSes and names the rejected one", async () => {
  await rs.mocked(getVerifiedCodexGuestOses).withImplementation(
    () => [GuestOs.LINUX],
    async () => {
      const transport = createMockTransport();
      const profiles = createClient(RunnerProfileService, transport);
      const before = await snapshotProfiles(transport);

      await expect(
        profiles.createRunnerProfile({
          ...profileOrganization,
          profile: agentProfile(MOCK_IDS.codexIntegration, GuestOs.MACOS),
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage:
          "invalid guest_os: GUEST_OS_MACOS is not verified for OPENAI_CODEX",
      });
      expect(await snapshotProfiles(transport)).toEqual(before);

      const { profile } = await profiles.createRunnerProfile({
        ...profileOrganization,
        profile: agentProfile(MOCK_IDS.codexIntegration, GuestOs.LINUX),
      });
      expect(profile?.guestOs).toBe(GuestOs.LINUX);
    },
  );
});

test("creates an AGENT_SESSION profile of Cursor on Linux", async () => {
  const transport = createMockTransport();
  const integrations = createClient(AgentIntegrationService, transport);
  const profiles = createClient(RunnerProfileService, transport);
  const { integration } = await integrations.createAgentIntegration({
    ...profileOrganization,
    vendor: AgentVendor.CURSOR,
    name: "cursor-linux",
    settings: { case: "cursor", value: { poolName: "valid-pool" } },
    credentials: {
      case: "cursorCredentials",
      value: { serviceAccountApiKey: "synthetic-cursor-key" },
    },
  });

  const { profile } = await profiles.createRunnerProfile({
    ...profileOrganization,
    profile: agentProfile(integration!.agentIntegrationId, GuestOs.LINUX),
  });

  expect(profile?.guestOs).toBe(GuestOs.LINUX);
});

test("updates an AGENT_SESSION profile of Claude Code between its supported guest OSes", async () => {
  const profiles = createClient(RunnerProfileService, createMockTransport());
  const { profile } = await profiles.createRunnerProfile({
    ...profileOrganization,
    profile: agentProfile(MOCK_IDS.claudeIntegration, GuestOs.LINUX),
  });

  const updated = await profiles.updateRunnerProfile({
    ...profileOrganization,
    runnerProfileId: profile!.runnerProfileId,
    profile: {
      guestOs: GuestOs.MACOS,
      source: { case: "baseImage", value: GuestOs.MACOS },
    },
    updateMask: { paths: ["guest_os", "base_image"] },
  });

  expect(updated.profile?.guestOs).toBe(GuestOs.MACOS);
});

test("keeps the vendor guest OS rules for an edit that changes only another field", async () => {
  await rs.mocked(getVerifiedCodexGuestOses).withImplementation(
    () => [GuestOs.LINUX],
    async () => {
      const transport = createMockTransport();
      const profiles = createClient(RunnerProfileService, transport);
      const { profile } = await profiles.createRunnerProfile({
        ...profileOrganization,
        profile: agentProfile(MOCK_IDS.codexIntegration, GuestOs.LINUX),
      });
      const id = {
        ...profileOrganization,
        runnerProfileId: profile!.runnerProfileId,
      };

      // The verified list shrinks, so the stored guest OS is no longer valid.
      await rs.mocked(getVerifiedCodexGuestOses).withImplementation(
        () => [],
        async () => {
          const before = await snapshotProfiles(transport);
          await expect(
            profiles.updateRunnerProfile({
              ...id,
              profile: { warmCount: 1 },
              updateMask: { paths: ["warm_count"] },
            }),
          ).rejects.toMatchObject({
            code: Code.InvalidArgument,
            rawMessage:
              "invalid guest_os: no guest OS is verified for OPENAI_CODEX yet",
          });
          expect(await snapshotProfiles(transport)).toEqual(before);
        },
      );
    },
  );
});

test("limits the queue wait of an OPENAI_CODEX profile to 5 minutes on create and update", async () => {
  await rs.mocked(getVerifiedCodexGuestOses).withImplementation(
    () => [GuestOs.LINUX],
    async () => {
      const transport = createMockTransport();
      const profiles = createClient(RunnerProfileService, transport);
      const codexInput = (seconds: number) => ({
        ...agentProfile(MOCK_IDS.codexIntegration, GuestOs.LINUX),
        maxQueueWait: durationFromMs(seconds * 1_000),
      });
      const before = await snapshotProfiles(transport);

      await expect(
        profiles.createRunnerProfile({
          ...profileOrganization,
          profile: codexInput(301),
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: "max_queue_wait must be at most 5 minutes",
      });
      expect(await snapshotProfiles(transport)).toEqual(before);

      const { profile } = await profiles.createRunnerProfile({
        ...profileOrganization,
        profile: codexInput(300),
      });
      expect(profile?.maxQueueWait?.seconds).toBe(300n);

      const id = {
        ...profileOrganization,
        runnerProfileId: profile!.runnerProfileId,
      };
      const stored = await snapshotProfiles(transport);
      await expect(
        profiles.updateRunnerProfile({
          ...id,
          profile: { maxQueueWait: durationFromMs(301_000) },
          updateMask: { paths: ["max_queue_wait"] },
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: "max_queue_wait must be at most 5 minutes",
      });
      expect(await snapshotProfiles(transport)).toEqual(stored);

      const updated = await profiles.updateRunnerProfile({
        ...id,
        profile: { maxQueueWait: durationFromMs(120_000) },
        updateMask: { paths: ["max_queue_wait"] },
      });
      expect(updated.profile?.maxQueueWait?.seconds).toBe(120n);
    },
  );
});

test("keeps the general 24 hour queue wait ceiling for a profile of another vendor or kind", async () => {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const longWait = durationFromMs(301_000);

  const claude = await profiles.createRunnerProfile({
    ...profileOrganization,
    profile: {
      ...agentProfile(MOCK_IDS.claudeIntegration, GuestOs.LINUX),
      maxQueueWait: longWait,
    },
  });
  expect(claude.profile?.maxQueueWait?.seconds).toBe(301n);

  const github = await profiles.createRunnerProfile({
    ...profileOrganization,
    profile: {
      ...validProfileInput,
      name: "github-long-wait",
      workloadKind: WorkloadKind.GITHUB_JOB,
      maxQueueWait: longWait,
    },
  });
  expect(github.profile?.maxQueueWait?.seconds).toBe(301n);
});

test.each([
  {
    kind: WorkloadKind.GITHUB_JOB,
    kindName: "WORKLOAD_KIND_GITHUB_JOB",
    extra: {},
  },
  {
    kind: WorkloadKind.DEV_SESSION,
    kindName: "WORKLOAD_KIND_DEV_SESSION",
    extra: { workspacePath: "/work" },
  },
])(
  "rejects an agent integration ID on a $kindName profile without changing profiles or audits",
  async ({ kind, kindName, extra }) => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const before = await snapshotProfiles(transport);
    const rejected = {
      code: Code.InvalidArgument,
      rawMessage: `invalid agent_integration_id: must be absent for ${kindName}`,
    };

    await expect(
      profiles.createRunnerProfile({
        ...profileOrganization,
        profile: {
          ...validProfileInput,
          ...extra,
          name: "kind-with-integration",
          workloadKind: kind,
          agentIntegrationId: MOCK_IDS.claudeIntegration,
        },
      }),
    ).rejects.toMatchObject(rejected);
    expect(await snapshotProfiles(transport)).toEqual(before);

    // Control: the same profile without the integration is accepted.
    const { profile } = await profiles.createRunnerProfile({
      ...profileOrganization,
      profile: {
        ...validProfileInput,
        ...extra,
        name: "kind-without-integration",
        workloadKind: kind,
      },
    });
    expect(profile?.agentIntegrationId).toBe("");
  },
);

test("keeps a legacy Windows profile visible, repairable and deletable", async () => {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const legacy = {
    organizationId: MOCK_IDS.acme,
    runnerProfileId: MOCK_IDS.devProfile,
  };

  const { profile } = await profiles.getRunnerProfile(legacy);
  expect(profile?.guestOs).toBe(GuestOs.WINDOWS);
  const { profiles: listed } = await profiles.listRunnerProfiles({
    organizationId: MOCK_IDS.acme,
  });
  expect(listed.map((p) => p.runnerProfileId)).toContain(MOCK_IDS.devProfile);

  // An edit that keeps the Windows guest is rejected like a create.
  await expect(
    profiles.updateRunnerProfile({
      ...legacy,
      profile: { warmCount: 1 },
      updateMask: { paths: ["warm_count"] },
    }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: WINDOWS_PROFILE_MESSAGE,
  });

  const repaired = await profiles.updateRunnerProfile({
    ...legacy,
    profile: {
      guestOs: GuestOs.MACOS,
      workspacePath: "/work",
      source: { case: "baseImage", value: GuestOs.MACOS },
    },
    updateMask: { paths: ["guest_os", "workspace_path", "base_image"] },
  });
  expect(repaired.profile?.guestOs).toBe(GuestOs.MACOS);
  // Read the stored row: the update response alone does not prove the repair
  // was saved.
  expect((await profiles.getRunnerProfile(legacy)).profile).toMatchObject({
    guestOs: GuestOs.MACOS,
    workspacePath: "/work",
    source: { case: "baseImage", value: GuestOs.MACOS },
  });

  await profiles.deleteRunnerProfile(legacy);
  await expect(profiles.getRunnerProfile(legacy)).rejects.toMatchObject({
    code: Code.NotFound,
  });
});

test("deleting a runner profile completes its already-deleting runners and keeps the rest", async () => {
  const organizationId = MOCK_IDS.acme;
  const target = MOCK_IDS.codexProfile;
  const other = MOCK_IDS.linuxProfile;
  const boundRequestId = "request-on-deleting-runner";
  const transport = createMockTransport({
    watchQueueEndsAfterMs: 500,
    workFixtures: [
      {
        organizationId,
        requests: [
          {
            requestId: boundRequestId,
            kind: WorkloadKind.AGENT_SESSION,
            state: RequestState.RUNNING,
            runnerId: "deleting-bound",
          },
        ],
        runners: [
          {
            runnerId: "deleting-bound",
            runnerProfileId: target,
            requestId: boundRequestId,
            state: RunnerState.DELETING,
            endReason: RunnerEndReason.DELETED_BY_USER,
          },
          {
            runnerId: "deleting-unbound",
            runnerProfileId: target,
            state: RunnerState.DELETING,
            endReason: RunnerEndReason.DELETED_BY_USER,
          },
          {
            runnerId: "warm",
            runnerProfileId: target,
            state: RunnerState.WARM,
          },
          {
            runnerId: "busy",
            runnerProfileId: target,
            requestId: "request-on-busy-runner",
            state: RunnerState.BUSY,
          },
          {
            runnerId: "other-deleting",
            runnerProfileId: other,
            state: RunnerState.DELETING,
          },
        ],
      },
    ],
  });
  const profiles = createClient(RunnerProfileService, transport);
  const work = createClient(WorkService, transport);
  const stateOf = async (runnerId: string) =>
    (
      await work.listRunners({ organizationId, includeEnded: true })
    ).runners.find((runner) => runner.runnerId === runnerId);
  const request = (
    await work.getRequest({ organizationId, requestId: boundRequestId })
  ).request;

  const live = new AbortController();
  try {
    const watch = work
      .watchQueue({ organizationId }, { signal: live.signal, timeoutMs: 5_000 })
      [Symbol.asyncIterator]();
    for (;;) {
      const next = await watch.next();
      if (next.done) throw new Error("Expected a complete queue snapshot");
      if (next.value.event.case === "snapshotComplete") break;
    }

    await profiles.deleteRunnerProfile({
      organizationId,
      runnerProfileId: target,
    });

    const updates = new Map<string, Runner>();
    for (let next = await watch.next(); !next.done; next = await watch.next()) {
      if (next.value.event.case === "runner")
        updates.set(next.value.event.value.runnerId, next.value.event.value);
      if (
        next.value.event.case === "request" &&
        next.value.event.value.requestId === boundRequestId
      )
        throw new Error("Expected no update for the bound request");
    }
    for (const runnerId of ["deleting-bound", "deleting-unbound", "warm"]) {
      expect(updates.get(runnerId)).toMatchObject({
        state: RunnerState.DELETED,
      });
    }
    expect(updates.get("deleting-bound")?.endReason).toBe(
      RunnerEndReason.DELETED_BY_USER,
    );
    expect(updates.get("deleting-unbound")?.endReason).toBe(
      RunnerEndReason.DELETED_BY_USER,
    );
    expect(updates.get("warm")?.endReason).toBe(RunnerEndReason.CLEAN_UP);
    expect([...updates.keys()].sort()).toEqual([
      "deleting-bound",
      "deleting-unbound",
      "warm",
    ]);
  } finally {
    live.abort();
  }

  await expect(
    profiles.getRunnerProfile({ organizationId, runnerProfileId: target }),
  ).rejects.toMatchObject({ code: Code.NotFound });
  for (const runnerId of ["deleting-bound", "deleting-unbound", "warm"]) {
    expect(await stateOf(runnerId)).toMatchObject({
      state: RunnerState.DELETED,
      endedAt: expect.anything(),
    });
  }
  expect((await stateOf("deleting-bound"))?.endReason).toBe(
    RunnerEndReason.DELETED_BY_USER,
  );
  expect((await stateOf("busy"))?.state).toBe(RunnerState.BUSY);
  expect((await stateOf("other-deleting"))?.state).toBe(RunnerState.DELETING);
  const defaults = (await work.listRunners({ organizationId })).runners.map(
    (runner) => runner.runnerId,
  );
  expect(defaults).toEqual(expect.arrayContaining(["busy", "other-deleting"]));
  expect(defaults).not.toEqual(expect.arrayContaining(["deleting-bound"]));
  expect(defaults).not.toContain("deleting-unbound");
  expect(defaults).not.toContain("warm");
  // A request bound to an already-deleting runner is not changed.
  expect(
    (await work.getRequest({ organizationId, requestId: boundRequestId }))
      .request,
  ).toEqual(request);
});

test.each([
  { workloadKind: WorkloadKind.GITHUB_JOB, expected: Priority.HIGH },
  { workloadKind: WorkloadKind.DEV_SESSION, expected: Priority.NORMAL },
  { workloadKind: WorkloadKind.AGENT_SESSION, expected: Priority.NORMAL },
])(
  "defaults priority on create for workload $workloadKind",
  async ({ workloadKind, expected }) => {
    const profiles = createClient(RunnerProfileService, createMockTransport());
    for (const priority of [undefined, Priority.UNSPECIFIED]) {
      const { profile } = await profiles.createRunnerProfile({
        ...profileOrganization,
        profile: {
          ...validProfileInput,
          name:
            priority === undefined
              ? "omitted-priority"
              : "unspecified-priority",
          workloadKind,
          workspacePath:
            workloadKind === WorkloadKind.DEV_SESSION ? "/work" : "",
          agentIntegrationId:
            workloadKind === WorkloadKind.AGENT_SESSION
              ? MOCK_IDS.claudeIntegration
              : "",
          priority,
        },
      });
      expect(profile?.priority).toBe(expected);
    }
  },
);

test.each([Priority.HIGH, Priority.NORMAL, Priority.LOW])(
  "saves explicit priority %s on create and update",
  async (priority) => {
    const profiles = createClient(RunnerProfileService, createMockTransport());
    const { profile } = await profiles.createRunnerProfile({
      ...profileOrganization,
      profile: {
        ...validProfileInput,
        workloadKind: WorkloadKind.GITHUB_JOB,
        priority,
      },
    });
    expect(profile?.priority).toBe(priority);

    await profiles.updateRunnerProfile({
      ...linuxProfile,
      profile: { priority },
      updateMask: { paths: ["priority"] },
    });
    expect(
      (await profiles.getRunnerProfile(linuxProfile)).profile?.priority,
    ).toBe(priority);
  },
);

test("rejects unsupported priorities without saving or auditing", async () => {
  const transport = createMockTransport();
  const profiles = createClient(RunnerProfileService, transport);
  const audit = createClient(AuditService, transport);
  const before = structuredClone(
    await profiles.listRunnerProfiles(profileOrganization),
  );
  const auditBefore = structuredClone(
    await audit.listAuditEvents(profileOrganization),
  );
  const unsupportedPriority = 99 as Priority;
  const error = {
    code: Code.InvalidArgument,
    rawMessage: "invalid priority: must be HIGH, NORMAL or LOW",
  };
  await expect(
    profiles.createRunnerProfile({
      ...profileOrganization,
      profile: {
        ...validProfileInput,
        workloadKind: WorkloadKind.GITHUB_JOB,
        priority: unsupportedPriority,
      },
    }),
  ).rejects.toMatchObject(error);
  for (const priority of [unsupportedPriority, Priority.UNSPECIFIED]) {
    await expect(
      profiles.updateRunnerProfile({
        ...linuxProfile,
        profile: { priority },
        updateMask: { paths: ["priority"] },
      }),
    ).rejects.toMatchObject(error);
  }
  expect(await profiles.listRunnerProfiles(profileOrganization)).toEqual(
    before,
  );
  expect(await audit.listAuditEvents(profileOrganization)).toEqual(auditBefore);
});

const macBaseImage = { case: "baseImage", value: GuestOs.MACOS } as const;
test.each([
  { paths: ["base_image"], source: macBaseImage },
  { paths: ["ownsand_template_id"], source: templateSource },
  { paths: ["source"], source: macBaseImage },
  { paths: ["source"], source: templateSource },
  { paths: ["source", "base_image"], source: macBaseImage },
  { paths: ["ownsand_template_id", "source"], source: templateSource },
  { paths: ["base_image", "ownsand_template_id"], source: templateSource },
])(
  "applies source $source.case once with paths $paths",
  async ({ paths, source }) => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const audit = createClient(AuditService, transport);
    const { profile: before } = structuredClone(
      await profiles.getRunnerProfile(linuxProfile),
    );
    const auditBefore = structuredClone(
      await audit.listAuditEvents(profileOrganization),
    );

    const { profile } = await profiles.updateRunnerProfile({
      ...linuxProfile,
      profile: { source, guestOs: GuestOs.MACOS },
      updateMask: { paths: ["guest_os", ...paths] },
    });

    expect(profile).toEqual({
      ...before,
      guestOs: GuestOs.MACOS,
      source,
      updateTime: profile?.updateTime,
    });
    expect((await profiles.getRunnerProfile(linuxProfile)).profile).toEqual(
      profile,
    );
    const after = await audit.listAuditEvents(profileOrganization);
    const [updated, ...events] = after.events;
    expect(updated).toMatchObject({
      action: AuditAction.RUNNER_PROFILE_UPDATED,
      targetId: linuxProfile.runnerProfileId,
    });
    expect({ ...after, events }).toEqual(auditBefore);
  },
);

test.each<{ paths: string[]; source?: RunnerProfile["source"] }>([
  { paths: ["base_image"], source: templateSource },
  { paths: ["ownsand_template_id"], source: macBaseImage },
  { paths: ["base_image", "source"], source: templateSource },
  { paths: ["source", "ownsand_template_id"], source: macBaseImage },
  { paths: ["base_image"] },
  { paths: ["source", "ownsand_template_id"] },
])(
  "rejects source $source for paths $paths without saving or auditing",
  async ({ paths, source }) => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const audit = createClient(AuditService, transport);
    const before = structuredClone(
      await profiles.getRunnerProfile(linuxProfile),
    );
    const auditBefore = structuredClone(
      await audit.listAuditEvents(profileOrganization),
    );

    await expect(
      profiles.updateRunnerProfile({
        ...linuxProfile,
        profile: { source, name: "new-name", guestOs: GuestOs.MACOS },
        updateMask: { paths: ["name", "guest_os", ...paths] },
      }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage:
        "invalid update_mask: source must select a named oneof member",
    });
    expect(await profiles.getRunnerProfile(linuxProfile)).toEqual(before);
    expect(await audit.listAuditEvents(profileOrganization)).toEqual(
      auditBefore,
    );
  },
);

test.each([
  {
    label: "one microsecond in the future",
    expiresAt: { ...apiKeyClockTimestamp, nanos: 250_001_000 },
  },
  {
    label: "later in the same second",
    expiresAt: { ...apiKeyClockTimestamp, nanos: 750_000_000 },
  },
  {
    label: "in the next second",
    expiresAt: timestampFromMs(Date.UTC(2026, 0, 1) + 1000),
  },
  { label: "omitted", expiresAt: undefined },
])("creates an API key with expiry $label", async ({ expiresAt }) => {
  const clock = rs.spyOn(Date, "now").mockReturnValue(apiKeyClock);
  try {
    const apiKeys = createClient(ApiKeyService, createMockTransport());
    const organizationId = MOCK_IDS.acme;
    const name = "new fixture key";
    const { apiKey } = await apiKeys.createApiKey({
      organizationId,
      name,
      expiresAt,
    });
    expect(apiKey?.name).toBe(name);
    expect(apiKey?.expiresAt).toEqual(expiresAt);

    const listed = await apiKeys.listApiKeys({ organizationId });
    expect(listed.apiKeys.find((key) => key.name === name)).toEqual(apiKey);
  } finally {
    clock.mockRestore();
  }
});

test("truncates an API key expiry to whole microseconds before storing it", async () => {
  const clock = rs.spyOn(Date, "now").mockReturnValue(apiKeyClock);
  try {
    const apiKeys = createClient(ApiKeyService, createMockTransport());
    const organizationId = MOCK_IDS.acme;
    const name = "truncated fixture key";
    const { apiKey } = await apiKeys.createApiKey({
      organizationId,
      name,
      expiresAt: { ...apiKeyClockTimestamp, nanos: 250_001_001 },
    });
    expect(apiKey?.expiresAt?.seconds).toBe(apiKeyClockTimestamp.seconds);
    expect(apiKey?.expiresAt?.nanos).toBe(250_001_000);

    const listed = await apiKeys.listApiKeys({ organizationId });
    expect(
      listed.apiKeys.find((key) => key.name === name)?.expiresAt?.nanos,
    ).toBe(250_001_000);
  } finally {
    clock.mockRestore();
  }
});

test.each([
  { label: "at the current time", nanos: 250_000_000 },
  { label: "one nanosecond in the past", nanos: 249_999_999 },
  { label: "one nanosecond in the future", nanos: 250_000_001 },
  { label: "999 nanoseconds in the future", nanos: 250_000_999 },
])(
  "rejects an API key expiry $label without creating it",
  async ({ nanos }) => {
    const clock = rs.spyOn(Date, "now").mockReturnValue(apiKeyClock);
    try {
      const apiKeys = createClient(ApiKeyService, createMockTransport());
      const organizationId = MOCK_IDS.acme;
      const before = await apiKeys.listApiKeys({ organizationId });

      await expect(
        apiKeys.createApiKey({
          organizationId,
          name: "rejected fixture key",
          expiresAt: { ...apiKeyClockTimestamp, nanos },
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: "expires_at must be in the future",
      });
      expect(await apiKeys.listApiKeys({ organizationId })).toEqual(before);
    } finally {
      clock.mockRestore();
    }
  },
);

test("returns the same 12-character display prefix from create and list", async () => {
  const apiKeys = createClient(
    ApiKeyService,
    createMockTransport({
      createCredentialSecret: () => "sandrun_abcd1234efgh5678",
    }),
  );
  const organizationId = MOCK_IDS.acme;
  const name = "prefix fixture key";
  const { apiKey, secret } = await apiKeys.createApiKey({
    organizationId,
    name,
  });
  expect(secret).toBe("sandrun_abcd1234efgh5678");
  expect(apiKey?.displayPrefix).toBe("sandrun_abcd");
  const listed = await apiKeys.listApiKeys({ organizationId });
  expect(listed.apiKeys.find((key) => key.name === name)?.displayPrefix).toBe(
    "sandrun_abcd",
  );
});

test.each([
  { label: "seconds before 0001-01-01", seconds: -62_135_596_801n, nanos: 0 },
  { label: "seconds after 9999-12-31", seconds: 253_402_300_800n, nanos: 0 },
  { label: "negative nanos", seconds: apiKeyClockTimestamp.seconds, nanos: -1 },
  {
    label: "nanos of one second",
    seconds: apiKeyClockTimestamp.seconds,
    nanos: 1_000_000_000,
  },
])(
  "rejects an invalid API key expiry with $label without creating it",
  async ({ seconds, nanos }) => {
    const clock = rs.spyOn(Date, "now").mockReturnValue(apiKeyClock);
    try {
      const apiKeys = createClient(ApiKeyService, createMockTransport());
      const organizationId = MOCK_IDS.acme;
      const before = await apiKeys.listApiKeys({ organizationId });

      await expect(
        apiKeys.createApiKey({
          organizationId,
          name: "invalid expiry fixture key",
          expiresAt: { ...apiKeyClockTimestamp, seconds, nanos },
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage: "invalid expires_at: timestamp is not valid",
      });
      expect(await apiKeys.listApiKeys({ organizationId })).toEqual(before);
    } finally {
      clock.mockRestore();
    }
  },
);

test("accepts an API key expiry at the latest valid protobuf timestamp", async () => {
  const clock = rs.spyOn(Date, "now").mockReturnValue(apiKeyClock);
  try {
    const apiKeys = createClient(ApiKeyService, createMockTransport());
    const { apiKey } = await apiKeys.createApiKey({
      organizationId: MOCK_IDS.acme,
      name: "far future fixture key",
      expiresAt: {
        ...apiKeyClockTimestamp,
        seconds: 253_402_300_799n,
        nanos: 999_999_999,
      },
    });
    expect(apiKey?.expiresAt?.seconds).toBe(253_402_300_799n);
    expect(apiKey?.expiresAt?.nanos).toBe(999_999_000);
  } finally {
    clock.mockRestore();
  }
});

test("capacity refreshes device counts after a runner is deleted", async () => {
  const organizationId = MOCK_IDS.acme;
  const work = createClient(WorkService, createMockTransport());
  const { devices: before } = await work.getCapacity({ organizationId });
  expect(
    before.map(({ ownsandDeviceId, runners }) => [
      ownsandDeviceId,
      Object.fromEntries(runners.map(({ state, count }) => [state, count])),
    ]),
  ).toEqual([
    [MOCK_IDS.linuxDevice, { [RunnerState.WARM]: 1, [RunnerState.BUSY]: 1 }],
    [MOCK_IDS.macDevice, {}],
    [MOCK_IDS.windowsDevice, {}],
  ]);

  const { runner } = await work.deleteRunner({
    organizationId,
    runnerId: MOCK_IDS.warmRunner,
  });
  expect(runner?.state).toBe(RunnerState.DELETED);

  const { devices: after } = await work.getCapacity({ organizationId });
  expect(after).toEqual(
    before.map((device) =>
      device.ownsandDeviceId === MOCK_IDS.linuxDevice
        ? {
            ...device,
            runners: device.runners.filter(
              (count) => count.state === RunnerState.BUSY,
            ),
          }
        : device,
    ),
  );
});

test("capacity groups only open runners assigned to devices in the organization", async () => {
  const organizationId = MOCK_IDS.acme;
  const ownsandDeviceId = MOCK_IDS.macDevice;
  const work = createClient(
    WorkService,
    createMockTransport({
      workFixtures: [
        {
          organizationId,
          runners: [
            ...[
              RunnerState.DELETING,
              RunnerState.BUSY,
              RunnerState.WAITING_FOR_WORK,
              RunnerState.WARM,
              RunnerState.WARM,
              RunnerState.PREPARING,
              RunnerState.CREATING,
              RunnerState.FAILED,
              RunnerState.UNSPECIFIED,
            ].map((state, index) => ({
              runnerId: `mac-runner-${index}`,
              ownsandDeviceId,
              state,
            })),
            { runnerId: "unassigned", state: RunnerState.WARM },
          ],
        },
        {
          organizationId: MOCK_IDS.globex,
          runners: [
            { runnerId: "other-org", ownsandDeviceId, state: RunnerState.WARM },
          ],
        },
      ],
    }),
  );
  const { devices } = await work.getCapacity({ organizationId });
  expect(
    devices.find((device) => device.ownsandDeviceId === ownsandDeviceId)
      ?.runners,
  ).toEqual([
    expect.objectContaining({ state: RunnerState.CREATING, count: 1 }),
    expect.objectContaining({ state: RunnerState.PREPARING, count: 1 }),
    expect.objectContaining({ state: RunnerState.WARM, count: 2 }),
    expect.objectContaining({ state: RunnerState.WAITING_FOR_WORK, count: 1 }),
    expect.objectContaining({ state: RunnerState.BUSY, count: 1 }),
    expect.objectContaining({ state: RunnerState.DELETING, count: 1 }),
  ]);
});

test("capacity follows the OwnSand organization after relinking", async () => {
  const transport = createMockTransport();
  const work = createClient(WorkService, transport);
  const links = createClient(OwnSandLinkService, transport);
  const organization = { organizationId: MOCK_IDS.acme };
  const ownsandOrganizationId = "0193a000-0000-7000-8000-00000000f036";

  const { devices } = await work.getCapacity(organization);
  expect(devices.map(({ name }) => name)).toEqual([
    "build-box",
    "studio-mac",
    "win-desk",
  ]);

  await links.removeOwnSandLink(organization);
  await expect(work.getCapacity(organization)).rejects.toMatchObject({
    code: Code.FailedPrecondition,
  });

  await links.setOwnSandLink({
    ...organization,
    ownsandOrganizationId,
    ownsandApiKey: "osk_fixture",
  });
  const { link } = await links.getOwnSandLink(organization);
  expect(link?.ownsandOrganizationId).toBe(ownsandOrganizationId);
  expect((await work.getCapacity(organization)).devices).toEqual([]);
});

test("capacity and link checks treat an uppercase OwnSand organization ID as the lowercase one", async () => {
  const transport = createMockTransport();
  const work = createClient(WorkService, transport);
  const links = createClient(OwnSandLinkService, transport);
  const organization = { organizationId: MOCK_IDS.acme };
  const upper = MOCK_IDS.ownsandAcme.toUpperCase();
  const { devices: control } = await work.getCapacity(organization);
  expect(control.length).toBeGreaterThan(0);

  await links.removeOwnSandLink(organization);
  const { link } = await links.setOwnSandLink({
    ...organization,
    ownsandOrganizationId: upper,
    ownsandApiKey: "osk_fixture",
  });
  expect(link?.ownsandOrganizationId).toBe(MOCK_IDS.ownsandAcme);
  // Removing the link cleans up runners, so compare the selected devices only.
  expect(
    (await work.getCapacity(organization)).devices.map(
      ({ ownsandDeviceId }) => ownsandDeviceId,
    ),
  ).toEqual(control.map(({ ownsandDeviceId }) => ownsandDeviceId));

  // Re-linking the same organization in the other case replaces the key.
  await links.setOwnSandLink({
    ...organization,
    ownsandOrganizationId: MOCK_IDS.ownsandAcme,
    ownsandApiKey: "osk_rotated",
  });

  // Another SandRun organization cannot link it in either case.
  await expect(
    links.setOwnSandLink({
      organizationId: MOCK_IDS.globex,
      ownsandOrganizationId: upper,
      ownsandApiKey: "osk_fixture",
    }),
  ).rejects.toMatchObject({ code: Code.AlreadyExists });
});

test("OwnSand link audit targets follow key rotation, unlink, and relink", async () => {
  const transport = createMockTransport();
  const links = createClient(OwnSandLinkService, transport);
  const audit = createClient(AuditService, transport);
  const organization = { organizationId: MOCK_IDS.acme };
  const input = {
    ...organization,
    ownsandOrganizationId: MOCK_IDS.ownsandAcme,
  };
  const { link: seeded } = await links.getOwnSandLink(organization);
  const { link: rotated } = await links.setOwnSandLink({
    ...input,
    ownsandApiKey: "osk_rotated",
  });
  expect(rotated?.ownsandLinkId).toBe(seeded?.ownsandLinkId);

  await links.removeOwnSandLink(organization);
  const { link: replacement } = await links.setOwnSandLink({
    ...input,
    ownsandApiKey: "osk_replacement",
  });
  expect(replacement?.ownsandLinkId).toBeTruthy();
  expect(replacement?.ownsandLinkId).not.toBe(seeded?.ownsandLinkId);

  const { events } = await audit.listAuditEvents(organization);
  expect(
    events
      .filter((event) => event.targetKind === AuditTargetKind.OWNSAND_LINK)
      .map(({ action, targetId, actorUserId, subjectUserId }) => ({
        action,
        targetId,
        actorUserId,
        subjectUserId,
      })),
  ).toEqual([
    {
      action: AuditAction.OWNSAND_LINK_SET,
      targetId: replacement?.ownsandLinkId,
      actorUserId: MOCK_USER,
      subjectUserId: "",
    },
    {
      action: AuditAction.OWNSAND_LINK_REMOVED,
      targetId: seeded?.ownsandLinkId,
      actorUserId: MOCK_USER,
      subjectUserId: "",
    },
    {
      action: AuditAction.OWNSAND_LINK_SET,
      targetId: seeded?.ownsandLinkId,
      actorUserId: MOCK_USER,
      subjectUserId: "",
    },
    {
      action: AuditAction.OWNSAND_LINK_SET,
      targetId: seeded?.ownsandLinkId,
      actorUserId: MOCK_USER,
      subjectUserId: "",
    },
  ]);
});

test("a stale unlink preserves the link recreated for the same destination", async () => {
  const links = createClient(OwnSandLinkService, createMockTransport());
  const organization = { organizationId: MOCK_IDS.acme };

  await links.removeOwnSandLink(organization);
  const { link: replacement } = await links.setOwnSandLink({
    ...organization,
    ownsandOrganizationId: MOCK_IDS.ownsandAcme,
    ownsandApiKey: "osk_fixture",
  });
  expect(replacement?.ownsandLinkId).not.toBe(MOCK_IDS.ownsandAcmeLink);
  await expect(
    links.removeOwnSandLink({
      ...organization,
      expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
    }),
  ).rejects.toMatchObject({ code: Code.FailedPrecondition });
  expect((await links.getOwnSandLink(organization)).link).toEqual(replacement);

  await links.removeOwnSandLink({
    ...organization,
    expectedOwnsandLinkId: replacement!.ownsandLinkId,
  });
  expect((await links.getOwnSandLink(organization)).link).toBeUndefined();
});

test("a create-only link request leaves a competing link and its audit unchanged", async () => {
  const transport = createMockTransport();
  const links = createClient(OwnSandLinkService, transport);
  const audit = createClient(AuditService, transport);
  const organization = { organizationId: MOCK_IDS.acme };
  const key = { ownsandOrganizationId: MOCK_IDS.ownsandAcme };
  const linkBefore = (await links.getOwnSandLink(organization)).link;
  const auditBefore = await audit.listAuditEvents(organization);

  const failure = await links
    .setOwnSandLink({
      ...organization,
      ...key,
      ownsandApiKey: "osk_stale_create",
      createOnly: true,
    })
    .then(
      () => undefined,
      (error: unknown) => ConnectError.from(error),
    );
  expect(failure?.code).toBe(Code.FailedPrecondition);
  expect(failure?.findDetails(OwnSandLinkAlreadyExistsSchema)).toHaveLength(1);
  expect((await links.getOwnSandLink(organization)).link).toEqual(linkBefore);
  expect(await audit.listAuditEvents(organization)).toEqual(auditBefore);

  // The combination with an expected ID is invalid.
  await expect(
    links.setOwnSandLink({
      ...organization,
      ...key,
      ownsandApiKey: "osk_stale_create",
      createOnly: true,
      expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });

  // The default request and the selected-link replacement keep replacing the key.
  await links.setOwnSandLink({
    ...organization,
    ...key,
    ownsandApiKey: "osk_default_upsert",
  });
  await links.setOwnSandLink({
    ...organization,
    ...key,
    ownsandApiKey: "osk_explicit_replacement",
    expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
  });
  expect((await links.getOwnSandLink(organization)).link?.ownsandLinkId).toBe(
    MOCK_IDS.ownsandAcmeLink,
  );

  // Without a link, create-only links the organization; another SandRun
  // organization that links the same OwnSand organization still collides.
  await links.removeOwnSandLink(organization);
  await links.setOwnSandLink({
    ...organization,
    ...key,
    ownsandApiKey: "osk_first_link",
    createOnly: true,
  });
  await expect(
    links.setOwnSandLink({
      organizationId: MOCK_IDS.globex,
      ...key,
      ownsandApiKey: "osk_other_org",
      createOnly: true,
    }),
  ).rejects.toMatchObject({ code: Code.AlreadyExists });
});

test("capacity retains the device pool after a key replacement", async () => {
  const transport = createMockTransport();
  const work = createClient(WorkService, transport);
  const links = createClient(OwnSandLinkService, transport);
  const organization = { organizationId: MOCK_IDS.acme };
  const before = await work.getCapacity(organization);
  expect(before.devices.map(({ name }) => name)).toEqual([
    "build-box",
    "studio-mac",
    "win-desk",
  ]);

  await links.setOwnSandLink({
    ...organization,
    ownsandOrganizationId: MOCK_IDS.ownsandAcme,
    ownsandApiKey: "osk_fixture_replacement",
  });

  expect(await work.getCapacity(organization)).toEqual(before);
});

test.each([
  [MOCK_IDS.globex, "the organization has no OwnSand link"],
  [
    MOCK_IDS.northwind,
    "the OwnSand link is invalid; an admin must set a new OwnSand API key",
  ],
])(
  "capacity rejects an inactive OwnSand link in %s",
  async (organizationId, rawMessage) => {
    const work = createClient(WorkService, createMockTransport());
    await expect(work.getCapacity({ organizationId })).rejects.toMatchObject({
      code: Code.FailedPrecondition,
      rawMessage,
    });
  },
);

const missingOwnSandLink = {
  code: Code.NotFound,
  rawMessage: "OwnSand link not found",
};

test("removing an absent OwnSand link leaves work and audit history unchanged", async () => {
  const request = { organizationId: MOCK_IDS.globex };
  const listWork = { ...request, includeEnded: true };
  const transport = createMockTransport({
    workFixtures: [
      {
        ...request,
        requests: [{ requestId: "queued-job", state: RequestState.QUEUED }],
        runners: [{ runnerId: "warm-runner", state: RunnerState.WARM }],
      },
    ],
  });
  const link = createClient(OwnSandLinkService, transport);
  const work = createClient(WorkService, transport);
  const audit = createClient(AuditService, transport);
  const requests = structuredClone(await work.listRequests(listWork));
  const runners = structuredClone(await work.listRunners(listWork));
  const events = structuredClone(await audit.listAuditEvents(request));

  await expect(link.removeOwnSandLink(request)).rejects.toMatchObject(
    missingOwnSandLink,
  );

  expect(await work.listRequests(listWork)).toEqual(requests);
  expect(await work.listRunners(listWork)).toEqual(runners);
  expect(await audit.listAuditEvents(request)).toEqual(events);
  expect((await link.getOwnSandLink(request)).link).toBeUndefined();
});

test("removing an absent OwnSand link checks membership and role first", async () => {
  const transport = createMockTransport();
  const link = createClient(OwnSandLinkService, transport);
  const members = createClient(MemberService, transport);
  const request = { organizationId: MOCK_IDS.contoso };

  await expect(link.removeOwnSandLink(request)).rejects.toMatchObject({
    code: Code.NotFound,
    rawMessage: "organization not found",
  });

  await members.acceptInvitation({ invitationSecret: MOCK_INVITATION_SECRET });
  await expect(link.removeOwnSandLink(request)).rejects.toMatchObject({
    code: Code.PermissionDenied,
    rawMessage: "needs the admin role",
  });
});

test("removing OwnSand ends each active request and publishes its terminal outcome once", async () => {
  const organizationId = MOCK_IDS.acme;
  const otherOrgId = MOCK_IDS.globex;
  const devSessionId = "running-dev";
  const agentSessionId = "running-agent";
  const unboundId = "starting-without-runner";
  const deletingAgentId = "agent-with-deleting-runner";
  const transport = createMockTransport({
    watchQueueEndsAfterMs: 500,
    workFixtures: [
      {
        organizationId,
        requests: [
          {
            requestId: devSessionId,
            kind: WorkloadKind.DEV_SESSION,
            state: RequestState.RUNNING,
            runnerId: "dev-runner",
            ownerUserId: MOCK_USER,
          },
          {
            requestId: agentSessionId,
            kind: WorkloadKind.AGENT_SESSION,
            state: RequestState.RUNNING,
            runnerId: "agent-runner",
          },
          {
            requestId: unboundId,
            kind: WorkloadKind.AGENT_SESSION,
            state: RequestState.STARTING,
          },
          {
            requestId: deletingAgentId,
            kind: WorkloadKind.AGENT_SESSION,
            state: RequestState.RUNNING,
            runnerId: "deleting-runner",
          },
        ],
        runners: [
          {
            runnerId: "dev-runner",
            requestId: devSessionId,
            kind: WorkloadKind.DEV_SESSION,
            state: RunnerState.BUSY,
          },
          {
            runnerId: "agent-runner",
            requestId: agentSessionId,
            kind: WorkloadKind.AGENT_SESSION,
            state: RunnerState.BUSY,
          },
          {
            runnerId: "deleting-runner",
            requestId: deletingAgentId,
            kind: WorkloadKind.AGENT_SESSION,
            state: RunnerState.DELETING,
            endReason: RunnerEndReason.DELETED_BY_USER,
          },
        ],
        devSessions: [
          {
            devSessionId,
            ownerUserId: MOCK_USER,
            runnerId: "dev-runner",
            state: RequestState.RUNNING,
          },
        ],
      },
      {
        organizationId: otherOrgId,
        requests: [
          {
            requestId: "other-org-job",
            kind: WorkloadKind.GITHUB_JOB,
            state: RequestState.RUNNING,
          },
        ],
      },
    ],
  });
  const link = createClient(OwnSandLinkService, transport);
  const work = createClient(WorkService, transport);
  const sessions = createClient(DevSessionService, transport);
  const audit = createClient(AuditService, transport);
  const endedJob = structuredClone(
    (await work.getRequest({ organizationId, requestId: MOCK_IDS.endedJob }))
      .request,
  );
  const otherOrgRequests = { organizationId: otherOrgId, includeEnded: true };
  const otherHistory = structuredClone(
    await work.listRequests(otherOrgRequests),
  );
  expect(otherHistory.requests).toHaveLength(1);
  expect((await link.getOwnSandLink({ organizationId })).link).toBeDefined();
  const live = new AbortController();
  const fresh = new AbortController();
  try {
    const watch = work
      .watchQueue({ organizationId }, { signal: live.signal, timeoutMs: 5_000 })
      [Symbol.asyncIterator]();
    const initialRequests: Request[] = [];
    for (;;) {
      const next = await watch.next();
      if (next.done) throw new Error("Expected a complete queue snapshot");
      const event = next.value.event;
      if (event.case === "snapshotComplete") break;
      if (event.case === "request") initialRequests.push(event.value);
    }
    expect(initialRequests).toContainEqual(
      expect.objectContaining({
        requestId: MOCK_IDS.runningJob,
        state: RequestState.RUNNING,
      }),
    );

    const removalStartedAt = Date.now();
    await link.removeOwnSandLink({ organizationId });
    const removalFinishedAt = Date.now();

    const updates: Request[] = [];
    const runnerUpdates: Runner[] = [];
    for (let next = await watch.next(); !next.done; next = await watch.next()) {
      if (next.value.event.case === "request")
        updates.push(next.value.event.value);
      if (next.value.event.case === "runner")
        runnerUpdates.push(next.value.event.value);
    }
    const history = (
      await work.listRequests({ organizationId, includeEnded: true })
    ).requests;
    const byId = new Map(
      history.map((request) => [request.requestId, request]),
    );
    expect(updates.map((request) => request.requestId).sort()).toEqual(
      initialRequests.map((request) => request.requestId).sort(),
    );
    expect(updates).toHaveLength(8);
    for (const request of updates) {
      expect(request).toEqual(byId.get(request.requestId));
      expect(request.endedAt).toBeDefined();
      const endedAt = timestampMs(request.endedAt!);
      expect(endedAt).toBeGreaterThanOrEqual(removalStartedAt);
      expect(endedAt).toBeLessThanOrEqual(removalFinishedAt);
    }
    for (const requestId of [
      MOCK_IDS.queuedJob,
      MOCK_IDS.queuedAgent,
      MOCK_IDS.queuedDev,
    ]) {
      expect(byId.get(requestId)).toMatchObject({
        state: RequestState.CANCELED,
        endReason: RequestEndReason.INTEGRATION_REMOVED,
      });
    }
    for (const requestId of [MOCK_IDS.runningJob, unboundId, deletingAgentId]) {
      expect(byId.get(requestId)).toMatchObject({
        state: RequestState.FAILED,
        endReason: RequestEndReason.INTEGRATION_REMOVED,
      });
    }
    expect(byId.get(devSessionId)).toMatchObject({
      state: RequestState.ENDED,
      endReason: RequestEndReason.SESSION_DELETED,
    });
    expect(byId.get(agentSessionId)).toMatchObject({
      state: RequestState.FAILED,
      endReason: RequestEndReason.RUNNER_LOST,
    });
    for (const id of [MOCK_IDS.queuedDev, devSessionId]) {
      const request = byId.get(id)!;
      const { devSession } = await sessions.getDevSession({
        organizationId,
        devSessionId: id,
      });
      expect(devSession).toMatchObject({
        state: request.state,
        endReason: request.endReason,
        endedAt: request.endedAt,
      });
    }
    expect(byId.get(MOCK_IDS.endedJob)).toEqual(endedJob);
    expect(await work.listRequests(otherOrgRequests)).toEqual(otherHistory);
    expect((await work.listRequests({ organizationId })).requests).toEqual([]);
    expect(
      (await link.getOwnSandLink({ organizationId })).link,
    ).toBeUndefined();
    for (const [runnerId, endReason] of [
      ["deleting-runner", RunnerEndReason.DELETED_BY_USER],
      [MOCK_IDS.busyRunner, RunnerEndReason.CLEAN_UP],
    ] as const) {
      const { runner } = await work.getRunner({ organizationId, runnerId });
      expect(runner).toMatchObject({ state: RunnerState.DELETED, endReason });
      expect(
        runnerUpdates.filter((update) => update.runnerId === runnerId),
      ).toEqual([runner]);
    }
    const events = (await audit.listAuditEvents({ organizationId })).events;
    expect(
      events.filter(
        (event) => event.action === AuditAction.OWNSAND_LINK_REMOVED,
      ),
    ).toMatchObject([
      {
        action: AuditAction.OWNSAND_LINK_REMOVED,
        targetKind: AuditTargetKind.OWNSAND_LINK,
        targetId: MOCK_IDS.ownsandAcmeLink,
      },
    ]);
    await expect(
      link.removeOwnSandLink({ organizationId }),
    ).rejects.toMatchObject(missingOwnSandLink);
    expect((await audit.listAuditEvents({ organizationId })).events).toEqual(
      events,
    );

    const snapshot = work
      .watchQueue(
        { organizationId },
        { signal: fresh.signal, timeoutMs: 5_000 },
      )
      [Symbol.asyncIterator]();
    await expect(snapshot.next()).resolves.toMatchObject({
      done: false,
      value: { event: { case: "snapshotComplete" } },
    });
    await snapshot.return?.();
  } finally {
    live.abort();
    fresh.abort();
  }
});

test.each([
  [MOCK_IDS.northwind, MOCK_IDS.deletedRunner, Code.PermissionDenied],
  [MOCK_IDS.acme, MOCK_IDS.queuedJob, Code.NotFound],
])(
  "delete runner in %s returns the existing error code",
  async (organizationId, runnerId, code) => {
    const work = createClient(WorkService, createMockTransport());
    await expect(
      work.deleteRunner({ organizationId, runnerId }),
    ).rejects.toMatchObject({
      code,
    });
  },
);

test("GitHub installation state is scoped to its organization and can be used once before expiry", async () => {
  const issuedAt = Date.UTC(2026, 0, 1) + 123;
  const clock = rs.spyOn(Date, "now").mockReturnValue(issuedAt);
  try {
    const github = createClient(GitHubService, createMockTransport());
    const organizationId = MOCK_IDS.globex;
    const { url, expireTime } = await github.createGitHubInstallUrl({
      organizationId,
    });
    const state = new URL(url).searchParams.get("state");
    if (!state || !expireTime) throw new Error("Expected state and expiry");
    expect(timestampMs(expireTime)).toBe(issuedAt + 600_000);
    clock.mockReturnValue(timestampMs(expireTime) - 1);

    const callback = {
      organizationId,
      githubInstallationId: 51_000_002n,
      code: "fixture-code",
      state,
    };
    const mismatch = await github
      .linkGitHubInstallation({ ...callback, organizationId: MOCK_IDS.acme })
      .catch(ConnectError.from);
    expect(mismatch).toBeInstanceOf(ConnectError);
    if (!(mismatch instanceof ConnectError))
      throw new Error("Expected a mismatch");
    expect(mismatch.code).toBe(Code.InvalidArgument);
    expect(
      mismatch.findDetails(GitHubInstallOrganizationMismatchSchema),
    ).toEqual([create(GitHubInstallOrganizationMismatchSchema)]);
    await expect(
      github.linkGitHubInstallation({ ...callback, state: "unknown-state" }),
    ).rejects.toMatchObject(invalidInstallationState);
    await expect(
      github.linkGitHubInstallation(callback),
    ).resolves.toMatchObject({
      installation: {
        organizationId,
        githubInstallationId: callback.githubInstallationId,
      },
    });
    await expect(
      github.linkGitHubInstallation({
        ...callback,
        githubInstallationId: 51_000_003n,
      }),
    ).rejects.toMatchObject(invalidInstallationState);
  } finally {
    clock.mockRestore();
  }
});

test.each([
  {
    name: "a zero installation ID",
    override: { githubInstallationId: 0n },
    message: "invalid github_installation_id: must be positive",
  },
  {
    name: "a negative installation ID",
    override: { githubInstallationId: -1n },
    message: "invalid github_installation_id: must be positive",
  },
  {
    name: "a code over 512 UTF-8 bytes",
    override: { code: "c".repeat(513) },
    message: "invalid code: must be the code of the GitHub callback",
  },
  {
    // 171 three-byte characters are 513 bytes but only 171 characters.
    name: "a multibyte code over 512 UTF-8 bytes",
    override: { code: "\u20ac".repeat(171) },
    message: "invalid code: must be the code of the GitHub callback",
  },
])(
  "GitHub installation link rejects $name before it consumes the issued state",
  async ({ override, message }) => {
    const transport = createMockTransport();
    const github = createClient(GitHubService, transport);
    const audit = createClient(AuditService, transport);
    const organizationId = MOCK_IDS.globex;
    const { url } = await github.createGitHubInstallUrl({ organizationId });
    const state = new URL(url).searchParams.get("state");
    if (!state) throw new Error("Expected an issued installation state");
    const callback = {
      organizationId,
      githubInstallationId: 51_000_002n,
      code: "fixture-code",
      state,
    };
    const { events } = await audit.listAuditEvents({ organizationId });

    await expect(
      github.linkGitHubInstallation({ ...callback, ...override }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: message,
    });
    expect(
      (await github.listGitHubInstallations({ organizationId })).installations,
    ).toEqual([]);
    expect((await audit.listAuditEvents({ organizationId })).events).toEqual(
      events,
    );
    // The rejected request left the state unconsumed, so a valid retry links.
    await expect(
      github.linkGitHubInstallation(callback),
    ).resolves.toMatchObject({
      installation: { organizationId, githubInstallationId: 51_000_002n },
    });
  },
);

test("GitHub installation link accepts a code of exactly 512 UTF-8 bytes", async () => {
  const github = createClient(GitHubService, createMockTransport());
  const organizationId = MOCK_IDS.globex;
  const { url } = await github.createGitHubInstallUrl({ organizationId });
  const state = new URL(url).searchParams.get("state");
  if (!state) throw new Error("Expected an issued installation state");
  await expect(
    github.linkGitHubInstallation({
      organizationId,
      githubInstallationId: 51_000_002n,
      code: "c".repeat(512),
      state,
    }),
  ).resolves.toMatchObject({ installation: { organizationId } });
});

test("GitHub installation state gives no mismatch detail after the caller leaves its issuing organization", async () => {
  const transport = createMockTransport();
  const github = createClient(GitHubService, transport);
  const members = createClient(MemberService, transport);
  const { url } = await github.createGitHubInstallUrl({
    organizationId: MOCK_IDS.globex,
  });
  const state = new URL(url).searchParams.get("state");
  if (!state) throw new Error("Expected an issued installation state");

  await members.removeMember({
    organizationId: MOCK_IDS.globex,
    userId: MOCK_USER,
  });
  await expect(
    github.linkGitHubInstallation({
      organizationId: MOCK_IDS.acme,
      githubInstallationId: 51_000_002n,
      code: "fixture-code",
      state,
    }),
  ).rejects.toMatchObject(invalidInstallationState);
});

test.each([0, 1])(
  "GitHub installation state is rejected %i ms after its expiry without creating an installation or audit event",
  async (offsetMs) => {
    const clock = rs
      .spyOn(Date, "now")
      .mockReturnValue(Date.UTC(2026, 0, 1) + 123);
    try {
      const transport = createMockTransport();
      const github = createClient(GitHubService, transport);
      const audit = createClient(AuditService, transport);
      const organizationId = MOCK_IDS.globex;
      const { url, expireTime } = await github.createGitHubInstallUrl({
        organizationId,
      });
      const state = new URL(url).searchParams.get("state");
      if (!state || !expireTime) throw new Error("Expected state and expiry");
      const { events } = await audit.listAuditEvents({ organizationId });
      clock.mockReturnValue(timestampMs(expireTime) + offsetMs);

      await expect(
        github.linkGitHubInstallation({
          organizationId,
          githubInstallationId: 51_000_002n,
          code: "fixture-code",
          state,
        }),
      ).rejects.toMatchObject(invalidInstallationState);
      expect(
        (await github.listGitHubInstallations({ organizationId }))
          .installations,
      ).toEqual([]);
      expect((await audit.listAuditEvents({ organizationId })).events).toEqual(
        events,
      );
    } finally {
      clock.mockRestore();
    }
  },
);

test("a cross-organization GitHub installation conflict consumes its issued state without changing either organization", async () => {
  const transport = createMockTransport();
  const github = createClient(GitHubService, transport);
  const audit = createClient(AuditService, transport);
  const source = { organizationId: MOCK_IDS.acme };
  const destination = { organizationId: MOCK_IDS.globex };
  const original = await github.listGitHubInstallations(source);
  expect(original.installations[0]).toMatchObject({
    githubInstallationId: 41_000_001n,
  });
  const auditBefore = await audit.listAuditEvents(destination);
  const { url } = await github.createGitHubInstallUrl(destination);
  const state = new URL(url).searchParams.get("state");
  if (!state) throw new Error("Expected an issued installation state");
  const callback = { ...destination, code: "fixture-code", state };

  await expect(
    github.linkGitHubInstallation({
      ...callback,
      githubInstallationId: 41_000_001n,
    }),
  ).rejects.toMatchObject({ code: Code.AlreadyExists });
  await expect(
    github.linkGitHubInstallation({
      ...callback,
      githubInstallationId: 51_000_002n,
    }),
  ).rejects.toMatchObject(invalidInstallationState);
  expect(
    (await github.listGitHubInstallations(destination)).installations,
  ).toEqual([]);
  expect(await github.listGitHubInstallations(source)).toEqual(original);
  expect(await audit.listAuditEvents(destination)).toEqual(auditBefore);
});

test("a GitHub installation linked in the mock can move to another organization after unlink", async () => {
  const transport = createMockTransport();
  const github = createClient(GitHubService, transport);
  const audit = createClient(AuditService, transport);
  const githubInstallationId = 51_000_002n;
  const link = async (organizationId: string) => {
    const { url } = await github.createGitHubInstallUrl({ organizationId });
    const state = new URL(url).searchParams.get("state");
    if (!state) throw new Error("Expected an issued installation state");
    return github.linkGitHubInstallation({
      organizationId,
      githubInstallationId,
      code: "fixture-code",
      state,
    });
  };
  const { installation } = await link(MOCK_IDS.acme);
  if (!installation) throw new Error("Expected the linked installation");

  for (const organizationId of [MOCK_IDS.acme, MOCK_IDS.globex]) {
    const request = { organizationId };
    const installationsBefore = await github.listGitHubInstallations(request);
    const auditBefore = await audit.listAuditEvents(request);
    await expect(link(organizationId)).rejects.toMatchObject({
      code: Code.AlreadyExists,
    });
    expect(await github.listGitHubInstallations(request)).toEqual(
      installationsBefore,
    );
    expect(await audit.listAuditEvents(request)).toEqual(auditBefore);
  }

  await github.unlinkGitHubInstallation({
    organizationId: MOCK_IDS.acme,
    installationId: installation.installationId,
  });
  await expect(link(MOCK_IDS.globex)).resolves.toMatchObject({
    installation: { organizationId: MOCK_IDS.globex, githubInstallationId },
  });
  await expect(
    github.linkGitHubInstallation({
      organizationId: MOCK_IDS.acme,
      githubInstallationId: 51_000_003n,
      code: "fixture-code",
      state: "mock-state",
    }),
  ).resolves.toMatchObject({
    installation: {
      organizationId: MOCK_IDS.acme,
      githubInstallationId: 51_000_003n,
    },
  });
});

test("linking the largest int64 GitHub installation ID derives an in-range account ID that lists back", async () => {
  const int64Max = 9_223_372_036_854_775_807n;
  const transport = createMockTransport();
  const github = createClient(GitHubService, transport);
  const organizationId = MOCK_IDS.acme;
  const { url } = await github.createGitHubInstallUrl({ organizationId });
  const state = new URL(url).searchParams.get("state");
  if (!state) throw new Error("Expected an issued installation state");

  const { installation } = await github.linkGitHubInstallation({
    organizationId,
    githubInstallationId: int64Max,
    code: "fixture-code",
    state,
  });
  if (!installation) throw new Error("Expected the linked installation");

  expect(installation.githubInstallationId).toBe(int64Max);
  expect(installation.githubAccountId).toBeGreaterThan(0n);
  expect(installation.githubAccountId).toBeLessThanOrEqual(int64Max);
  // The seeded organization has more installations than one page holds.
  let pageToken = "";
  let listed: typeof installation | undefined;
  do {
    const response = await github.listGitHubInstallations({
      organizationId,
      pageSize: 200,
      pageToken,
    });
    listed ??= response.installations.find(
      (row) => row.installationId === installation.installationId,
    );
    pageToken = response.nextPageToken;
  } while (pageToken);
  expect(listed?.githubAccountId).toBe(installation.githubAccountId);
});

test("unlinking GitHub ends the installation's warm runner and keeps its history", async () => {
  const transport = createMockTransport();
  const github = createClient(GitHubService, transport);
  const work = createClient(WorkService, transport);
  const audit = createClient(AuditService, transport);
  const org = { organizationId: MOCK_IDS.acme };
  const history = { ...org, includeEnded: true };
  const before = structuredClone((await work.listRunners(history)).runners);

  expect((await work.listRunners(org)).runners).toContainEqual(
    expect.objectContaining({
      runnerId: MOCK_IDS.warmRunner,
      state: RunnerState.WARM,
    }),
  );
  await github.unlinkGitHubInstallation({
    ...org,
    installationId: MOCK_IDS.installation,
  });

  const preserved = before.filter((r) => r.runnerId !== MOCK_IDS.warmRunner);
  expect((await work.listRunners(org)).runners).toEqual(
    preserved.filter((r) => r.runnerId === MOCK_IDS.busyRunner),
  );
  const { runners } = await work.listRunners(history);
  expect(runners.filter((r) => r.runnerId !== MOCK_IDS.warmRunner)).toEqual(
    preserved,
  );
  expect(runners.find((r) => r.runnerId === MOCK_IDS.warmRunner)).toMatchObject(
    {
      state: RunnerState.DELETED,
      endReason: RunnerEndReason.CLEAN_UP,
      endedAt: expect.any(Object),
    },
  );
  expect(
    (await github.listGitHubInstallations(org)).installations,
  ).not.toContainEqual(
    expect.objectContaining({ installationId: MOCK_IDS.installation }),
  );
  expect(
    (await work.getRequest({ ...org, requestId: MOCK_IDS.queuedJob })).request,
  ).toMatchObject({
    state: RequestState.CANCELED,
    endReason: RequestEndReason.INTEGRATION_REMOVED,
  });
  expect((await audit.listAuditEvents(org)).events).toContainEqual(
    expect.objectContaining({
      action: AuditAction.GITHUB_INSTALLATION_UNLINKED,
      targetKind: AuditTargetKind.GITHUB_INSTALLATION,
      targetId: MOCK_IDS.installation,
    }),
  );
});

test("GitHub unlink ends only the installation's active requests in the queue", async () => {
  const org = { organizationId: MOCK_IDS.acme };
  const startingJob = "starting-github-job";
  const unrelatedJob = "unrelated-github-job";
  const transport = createMockTransport({
    workFixtures: [
      {
        ...org,
        requests: [
          {
            requestId: startingJob,
            kind: WorkloadKind.GITHUB_JOB,
            state: RequestState.STARTING,
            githubJob: { githubInstallationId: 41_000_001n },
          },
          {
            requestId: unrelatedJob,
            kind: WorkloadKind.GITHUB_JOB,
            state: RequestState.RUNNING,
            githubJob: { githubInstallationId: 51_000_099n },
          },
        ],
      },
    ],
  });
  const github = createClient(GitHubService, transport);
  const work = createClient(WorkService, transport);
  const getRequest = async (requestId: string) =>
    (await work.getRequest({ ...org, requestId })).request;
  const readSnapshot = async (stream: AsyncIterator<WatchQueueResponse>) => {
    const requests = new Map<string, Request>();
    for (;;) {
      const { done, value } = await stream.next();
      if (done) throw new Error("Expected a complete queue snapshot");
      if (value.event.case === "snapshotComplete") return requests;
      if (value.event.case === "request")
        requests.set(value.event.value.requestId, value.event.value);
    }
  };
  const transitions = [
    [startingJob, RequestState.STARTING, RequestState.ENDED],
    [MOCK_IDS.runningJob, RequestState.RUNNING, RequestState.ENDED],
    [MOCK_IDS.queuedJob, RequestState.QUEUED, RequestState.CANCELED],
  ] as const;
  const endedBefore = await getRequest(MOCK_IDS.endedJob);
  const live = work
    .watchQueue(org, { timeoutMs: 5_000 })
    [Symbol.asyncIterator]();
  try {
    const initial = await readSnapshot(live);
    for (const [requestId, state] of transitions)
      expect(initial.get(requestId)?.state).toBe(state);

    await github.unlinkGitHubInstallation({
      ...org,
      installationId: MOCK_IDS.installation,
    });

    const ended = new Map<string, Request>();
    for (const [requestId, , state] of transitions) {
      const request = await getRequest(requestId);
      if (!request) throw new Error(`Expected request ${requestId}`);
      expect(request).toMatchObject({
        state,
        endReason: RequestEndReason.INTEGRATION_REMOVED,
        endedAt: expect.any(Object),
      });
      ended.set(requestId, request);
    }
    expect(await getRequest(MOCK_IDS.endedJob)).toEqual(endedBefore);
    expect(await getRequest(unrelatedJob)).toEqual(initial.get(unrelatedJob));

    // A later action marks the end of the unlink's updates, so that a trailing
    // request update cannot go unread. The busy runner's request is already
    // terminal, so deleting the runner publishes only a runner event.
    await work.deleteRunner({ ...org, runnerId: MOCK_IDS.busyRunner });
    const updates: Request[] = [];
    const runnerIds: string[] = [];
    while (!runnerIds.includes(MOCK_IDS.busyRunner)) {
      const { done, value } = await live.next();
      if (done) throw new Error("Expected queue updates after GitHub unlink");
      if (value.event.case === "request") updates.push(value.event.value);
      if (value.event.case === "runner")
        runnerIds.push(value.event.value.runnerId);
    }
    expect(runnerIds).toEqual([MOCK_IDS.warmRunner, MOCK_IDS.busyRunner]);
    expect(updates).toHaveLength(ended.size);
    for (const update of updates) {
      expect(update).toEqual(ended.get(update.requestId));
      ended.delete(update.requestId);
    }

    const fresh = work
      .watchQueue(org, { timeoutMs: 5_000 })
      [Symbol.asyncIterator]();
    try {
      for (const [requestId] of transitions) initial.delete(requestId);
      expect(await readSnapshot(fresh)).toEqual(initial);
    } finally {
      await fresh.return?.();
    }
  } finally {
    await live.return?.();
  }
});

test("unlinking a second GitHub installation leaves the original warm runner active", async () => {
  const transport = createMockTransport();
  const github = createClient(GitHubService, transport);
  const work = createClient(WorkService, transport);
  const org = { organizationId: MOCK_IDS.acme };
  const { installation } = await github.linkGitHubInstallation({
    ...org,
    githubInstallationId: 51_000_099n,
    code: "fixture-code",
    state: "mock-state",
  });
  if (!installation) throw new Error("Expected the second installation");

  await github.unlinkGitHubInstallation({
    ...org,
    installationId: installation.installationId,
  });

  expect((await work.listRunners(org)).runners).toContainEqual(
    expect.objectContaining({
      runnerId: MOCK_IDS.warmRunner,
      state: RunnerState.WARM,
    }),
  );
});

async function readSnapshotRunnerIds(
  stream: AsyncIterator<WatchQueueResponse, unknown>,
) {
  const ids = new Set<string>();
  for (;;) {
    const { done, value: message } = await stream.next();
    if (done) throw new Error("Expected a complete queue snapshot");
    if (message.event.case === "snapshotComplete") return ids;
    if (message.event.case === "runner") ids.add(message.event.value.runnerId);
  }
}

function expectOneDevSessionDeletion(
  events: AuditEvent[],
  devSessionId: string,
) {
  expect(
    events.filter(
      (event) =>
        event.action === AuditAction.DEV_SESSION_DELETED &&
        event.targetId === devSessionId,
    ),
  ).toHaveLength(1);
}

test.each([
  { state: RequestState.STARTING, runnerState: RunnerState.PREPARING },
  { state: RequestState.RUNNING, runnerState: RunnerState.BUSY },
])(
  "replaying a started dev session deletion ends its paired runner once ($runnerState)",
  async ({ state, runnerState }) => {
    const organizationId = MOCK_IDS.acme;
    const devSessionId = "active-dev";
    const runnerId = "dev-runner";
    const ownsandDeviceId = MOCK_IDS.macDevice;
    const transport = createMockTransport({
      workFixtures: [
        {
          organizationId,
          devSessions: [
            {
              devSessionId,
              ownerUserId: MOCK_USER,
              state,
              runnerId: state === RequestState.RUNNING ? runnerId : "",
            },
          ],
          requests: [
            {
              requestId: devSessionId,
              kind: WorkloadKind.DEV_SESSION,
              state,
              runnerId: state === RequestState.STARTING ? runnerId : "",
            },
          ],
          runners: [
            {
              runnerId,
              requestId: devSessionId,
              kind: WorkloadKind.DEV_SESSION,
              state: runnerState,
              ownsandDeviceId,
            },
          ],
        },
      ],
    });
    const work = createClient(WorkService, transport);
    const sessions = createClient(DevSessionService, transport);
    const audit = createClient(AuditService, transport);
    const org = { organizationId };
    const capacity = async () =>
      (await work.getCapacity(org)).devices.find(
        (device) => device.ownsandDeviceId === ownsandDeviceId,
      )?.runners;
    expect(await capacity()).toMatchObject([{ state: runnerState, count: 1 }]);
    expect((await work.listRunners(org)).runners).toContainEqual(
      expect.objectContaining({ runnerId, state: runnerState }),
    );

    const stream = work
      .watchQueue(org, { timeoutMs: 2000 })
      [Symbol.asyncIterator]();
    try {
      expect(await readSnapshotRunnerIds(stream)).toContain(runnerId);
      const deletion = { ...org, devSessionId };
      const firstResponse = structuredClone(
        await sessions.deleteDevSession(deletion),
      );
      const { devSession } = firstResponse;
      const { request } = await work.getRequest({
        ...org,
        requestId: devSessionId,
      });
      const terminal = {
        state: RequestState.ENDED,
        endReason: RequestEndReason.SESSION_DELETED,
        endedAt: expect.any(Object),
      };
      expect(devSession).toMatchObject(terminal);
      expect(request).toMatchObject(terminal);
      expect(devSession?.endedAt).toEqual(request?.endedAt);

      const { runner } = await work.getRunner({ ...org, runnerId });
      expect(runner).toMatchObject({
        state: RunnerState.DELETED,
        endReason: RunnerEndReason.DELETED_BY_USER,
        endedAt: expect.any(Object),
      });
      expect(
        (await work.listRunners(org)).runners.map((r) => r.runnerId),
      ).not.toContain(runnerId);
      expect(
        (await work.listRunners({ ...org, includeEnded: true })).runners,
      ).toContainEqual(runner);
      expect(await capacity()).toEqual([]);
      const firstRunner = structuredClone(runner);
      const firstAudit = await audit.listAuditEvents(org);
      expectOneDevSessionDeletion(firstAudit.events, devSessionId);

      await expect(sessions.deleteDevSession(deletion)).resolves.toEqual(
        firstResponse,
      );
      expect(await audit.listAuditEvents(org)).toEqual(firstAudit);
      expect((await work.getRunner({ ...org, runnerId })).runner).toEqual(
        firstRunner,
      );

      const { request: nextRequest } = await work.cancelRequest({
        ...org,
        requestId: MOCK_IDS.queuedAgent,
      });
      await expect(stream.next()).resolves.toMatchObject({
        done: false,
        value: { event: { case: "request", value: request } },
      });
      await expect(stream.next()).resolves.toMatchObject({
        done: false,
        value: { event: { case: "runner", value: runner } },
      });
      await expect(stream.next()).resolves.toMatchObject({
        done: false,
        value: { event: { case: "request", value: nextRequest } },
      });
    } finally {
      await stream.return?.();
    }
  },
);

test("replaying a queued dev session deletion preserves the canceled request", async () => {
  const transport = createMockTransport();
  const sessions = createClient(DevSessionService, transport);
  const work = createClient(WorkService, transport);
  const audit = createClient(AuditService, transport);
  const org = { organizationId: MOCK_IDS.acme };
  const deletion = { ...org, devSessionId: MOCK_IDS.queuedDev };
  const runnerList = { ...org, includeEnded: true };
  const runnersBefore = await work.listRunners(runnerList);
  const capacityBefore = await work.getCapacity(org);

  const stream = work
    .watchQueue(org, { timeoutMs: 2000 })
    [Symbol.asyncIterator]();
  try {
    await readSnapshotRunnerIds(stream);
    const firstResponse = structuredClone(
      await sessions.deleteDevSession(deletion),
    );
    const firstAudit = await audit.listAuditEvents(org);
    expectOneDevSessionDeletion(firstAudit.events, deletion.devSessionId);
    await expect(sessions.deleteDevSession(deletion)).resolves.toEqual(
      firstResponse,
    );
    expect(await audit.listAuditEvents(org)).toEqual(firstAudit);

    const { request } = await work.getRequest({
      ...org,
      requestId: deletion.devSessionId,
    });
    const canceled = {
      state: RequestState.CANCELED,
      endReason: RequestEndReason.CANCELED_BY_USER,
      endedAt: expect.any(Object),
    };
    expect(firstResponse.devSession).toMatchObject(canceled);
    expect(request).toMatchObject(canceled);
    expect(firstResponse.devSession?.endedAt).toEqual(request?.endedAt);
    expect(await work.listRunners(runnerList)).toEqual(runnersBefore);
    expect(await work.getCapacity(org)).toEqual(capacityBefore);

    // A known update must follow the first deletion without an extra event.
    const { request: nextRequest } = await work.cancelRequest({
      ...org,
      requestId: MOCK_IDS.queuedAgent,
    });
    for (const update of [request, nextRequest]) {
      await expect(stream.next()).resolves.toMatchObject({
        done: false,
        value: { event: { case: "request", value: update } },
      });
    }
  } finally {
    await stream.return?.();
  }
});

test("deleting a terminal dev session still requires access to the session", async () => {
  const organizationId = MOCK_IDS.northwind;
  const devSessionId = "other-ended-dev";
  const transport = createMockTransport({
    workFixtures: [
      {
        organizationId,
        devSessions: [
          {
            devSessionId,
            ownerUserId: "mock-user-ada",
            state: RequestState.ENDED,
            endReason: RequestEndReason.SESSION_DELETED,
          },
        ],
      },
    ],
  });
  const sessions = createClient(DevSessionService, transport);

  await expect(
    sessions.deleteDevSession({ organizationId, devSessionId }),
  ).rejects.toMatchObject({ code: Code.PermissionDenied });
  await expect(
    sessions.deleteDevSession({ organizationId, devSessionId: "missing-dev" }),
  ).rejects.toMatchObject({ code: Code.NotFound });
});

test("GitHub unlink sends a terminal runner event and omits the runner from fresh queue snapshots", async () => {
  const transport = createMockTransport();
  const github = createClient(GitHubService, transport);
  const work = createClient(WorkService, transport);
  const org = { organizationId: MOCK_IDS.acme };
  const stream: AsyncIterator<WatchQueueResponse, unknown> = work
    .watchQueue(org, { timeoutMs: 2000 })
    [Symbol.asyncIterator]();
  try {
    expect(await readSnapshotRunnerIds(stream)).toContain(MOCK_IDS.warmRunner);
    await github.unlinkGitHubInstallation({
      ...org,
      installationId: MOCK_IDS.installation,
    });
    for (;;) {
      const { done, value: message } = await stream.next();
      if (done) throw new Error("Expected a runner event after GitHub unlink");
      if (
        message.event.case === "runner" &&
        message.event.value.runnerId === MOCK_IDS.warmRunner
      ) {
        expect(message.event.value).toMatchObject({
          state: RunnerState.DELETED,
          endReason: RunnerEndReason.CLEAN_UP,
          endedAt: expect.any(Object),
        });
        break;
      }
    }
  } finally {
    await stream.return?.();
  }

  const fresh = work
    .watchQueue(org, { timeoutMs: 2000 })
    [Symbol.asyncIterator]();
  try {
    expect(await readSnapshotRunnerIds(fresh)).toEqual(
      new Set([MOCK_IDS.busyRunner]),
    );
  } finally {
    await fresh.return?.();
  }
});

test.each([0x1f, 0x7f, 0x85, 0x9f])(
  "mock display name writes reject control code point %i without changing records or audit history",
  async (control) => {
    const transport = createMockTransport();
    const organizations = createClient(OrganizationService, transport);
    const keys = createClient(ApiKeyService, transport);
    const integrations = createClient(AgentIntegrationService, transport);
    const audit = createClient(AuditService, transport);
    const organization = { organizationId: MOCK_IDS.acme };
    const integration = {
      ...organization,
      agentIntegrationId: MOCK_IDS.claudeIntegration,
    };
    const snapshot = async () =>
      structuredClone({
        organizations: await organizations.listOrganizations({}),
        keys: await keys.listApiKeys(organization),
        integrations: await integrations.listAgentIntegrations(organization),
        integration: await integrations.getAgentIntegration(integration),
        audit: await audit.listAuditEvents(organization),
      });
    const before = await snapshot();
    const name = ` Demo${String.fromCodePoint(control)}Team `;
    const invalid = {
      code: Code.InvalidArgument,
      rawMessage: "invalid name: must not contain control characters",
    };

    await expect(
      organizations.createOrganization({ name }),
    ).rejects.toMatchObject(invalid);
    await expect(
      keys.createApiKey({ ...organization, name }),
    ).rejects.toMatchObject(invalid);
    await expect(
      integrations.createAgentIntegration({
        ...organization,
        name,
        vendor: AgentVendor.CLAUDE_CODE,
        settings: { case: "claudeCode", value: {} },
        credentials: {
          case: "claudeCodeCredentials",
          value: { environmentKey: "synthetic-agent-key" },
        },
      }),
    ).rejects.toMatchObject(invalid);
    await expect(
      integrations.updateAgentIntegration({
        ...integration,
        name,
        updateMask: { paths: ["name"] },
      }),
    ).rejects.toMatchObject(invalid);

    expect(await snapshot()).toEqual(before);
  },
);

test("an agent integration name conflict preserves the integration list and audit history", async () => {
  const transport = createMockTransport();
  const integrations = createClient(AgentIntegrationService, transport);
  const audit = createClient(AuditService, transport);
  const organizationId = MOCK_IDS.acme;
  const id = { organizationId, agentIntegrationId: MOCK_IDS.claudeIntegration };
  const listBefore = structuredClone(
    await integrations.listAgentIntegrations({ organizationId }),
  );
  const integrationBefore = structuredClone(
    await integrations.getAgentIntegration(id),
  );
  const auditBefore = structuredClone(
    await audit.listAuditEvents({ organizationId }),
  );
  const conflict = {
    code: Code.AlreadyExists,
    rawMessage: "an agent integration with this name exists",
  };

  await expect(
    integrations.updateAgentIntegration({
      ...id,
      name: " codex-prod ",
      updateMask: { paths: ["name"] },
    }),
  ).rejects.toMatchObject(conflict);
  await expect(
    integrations.createAgentIntegration({
      organizationId,
      vendor: AgentVendor.CLAUDE_CODE,
      name: "codex-prod",
      settings: { case: "claudeCode", value: {} },
    }),
  ).rejects.toMatchObject(conflict);

  expect(await integrations.getAgentIntegration(id)).toEqual(integrationBefore);
  expect(await integrations.listAgentIntegrations({ organizationId })).toEqual(
    listBefore,
  );
  expect(await audit.listAuditEvents({ organizationId })).toEqual(auditBefore);
});

test.each([
  {
    title: "absent settings",
    vendor: AgentVendor.CLAUDE_CODE,
    settings: undefined,
    message: "invalid settings: must be the settings of CLAUDE_CODE",
  },
  {
    title: "settings of another vendor",
    vendor: AgentVendor.CURSOR,
    settings: { case: "devin" as const, value: { outpostName: "pool" } },
    message: "invalid settings: must be the settings of CURSOR",
  },
])(
  "creating an integration with $title preserves the integration list and audit history",
  async ({ vendor, settings, message }) => {
    const transport = createMockTransport();
    const integrations = createClient(AgentIntegrationService, transport);
    const audit = createClient(AuditService, transport);
    const organizationId = MOCK_IDS.acme;
    const listBefore = structuredClone(
      await integrations.listAgentIntegrations({ organizationId }),
    );
    const auditBefore = structuredClone(
      await audit.listAuditEvents({ organizationId }),
    );

    await expect(
      integrations.createAgentIntegration({
        organizationId,
        vendor,
        name: "settings-mismatch",
        settings,
        credentials: {
          case: "cursorCredentials",
          value: { serviceAccountApiKey: "synthetic-cursor-key" },
        },
      }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: message,
    });
    expect(
      await integrations.listAgentIntegrations({ organizationId }),
    ).toEqual(listBefore);
    expect(await audit.listAuditEvents({ organizationId })).toEqual(
      auditBefore,
    );
  },
);

test("a Cursor pool name with a double quote is rejected on create and update without changes", async () => {
  const transport = createMockTransport();
  const integrations = createClient(AgentIntegrationService, transport);
  const audit = createClient(AuditService, transport);
  const organizationId = MOCK_IDS.acme;
  const { integration } = await integrations.createAgentIntegration({
    organizationId,
    vendor: AgentVendor.CURSOR,
    name: "cursor-quote",
    settings: { case: "cursor", value: { poolName: "valid-pool" } },
    credentials: {
      case: "cursorCredentials",
      value: { serviceAccountApiKey: "synthetic-cursor-key" },
    },
  });
  const id = {
    organizationId,
    agentIntegrationId: integration?.agentIntegrationId ?? "",
  };
  const listBefore = structuredClone(
    await integrations.listAgentIntegrations({ organizationId }),
  );
  const auditBefore = structuredClone(
    await audit.listAuditEvents({ organizationId }),
  );
  const invalid = {
    code: Code.InvalidArgument,
    rawMessage:
      "invalid settings.cursor.pool_name: must not contain a double quote",
  };
  const settings = { case: "cursor" as const, value: { poolName: 'a"b' } };

  await expect(
    integrations.createAgentIntegration({
      organizationId,
      vendor: AgentVendor.CURSOR,
      name: "cursor-quote-new",
      settings,
      credentials: {
        case: "cursorCredentials",
        value: { serviceAccountApiKey: "synthetic-cursor-key" },
      },
    }),
  ).rejects.toMatchObject(invalid);
  await expect(
    integrations.updateAgentIntegration({
      ...id,
      settings,
      updateMask: { paths: ["settings"] },
    }),
  ).rejects.toMatchObject(invalid);
  await expect(
    integrations.updateAgentIntegration({
      ...id,
      settings,
      updateMask: { paths: ["cursor"] },
    }),
  ).rejects.toMatchObject(invalid);

  expect(await integrations.listAgentIntegrations({ organizationId })).toEqual(
    listBefore,
  );
  expect(await audit.listAuditEvents({ organizationId })).toEqual(auditBefore);

  const updated = await integrations.updateAgentIntegration({
    ...id,
    settings: { case: "cursor", value: { poolName: "other-pool" } },
    updateMask: { paths: ["settings"] },
  });
  expect(updated.integration?.settings).toMatchObject({
    case: "cursor",
    value: { poolName: "other-pool" },
  });
});

const invalidDevinOutpostNames = [
  {
    label: "empty",
    outpostName: "",
    rawMessage: "invalid settings.devin.outpost_name: is required",
  },
  {
    label: "whitespace-only",
    outpostName: " ",
    rawMessage: "invalid settings.devin.outpost_name: is required",
  },
  {
    label: "an inner control character",
    outpostName: "fixture\toutpost",
    rawMessage:
      "invalid settings.devin.outpost_name: must not contain control characters",
  },
  {
    label: "a trailing control character",
    outpostName: "fixture-outpost\t",
    rawMessage:
      "invalid settings.devin.outpost_name: must not contain control characters",
  },
];

const devinCredentials = {
  case: "devinCredentials" as const,
  value: {
    apiToken: "synthetic-devin-api",
    outpostToken: "synthetic-devin-outpost",
  },
};

test.each(invalidDevinOutpostNames)(
  "a Devin outpost name that is $label is rejected on create without changes",
  async ({ outpostName, rawMessage }) => {
    const createdAt = Date.UTC(2026, 0, 1);
    const clock = rs.spyOn(Date, "now").mockReturnValue(createdAt);
    try {
      const transport = createMockTransport();
      const integrations = createClient(AgentIntegrationService, transport);
      const audit = createClient(AuditService, transport);
      const organizationId = MOCK_IDS.acme;
      const listBefore = structuredClone(
        await integrations.listAgentIntegrations({ organizationId }),
      );
      const auditBefore = structuredClone(
        await audit.listAuditEvents({ organizationId }),
      );

      await expect(
        integrations.createAgentIntegration({
          organizationId,
          vendor: AgentVendor.DEVIN,
          name: "devin-invalid-create",
          settings: { case: "devin", value: { outpostName } },
          credentials: devinCredentials,
        }),
      ).rejects.toMatchObject({ code: Code.InvalidArgument, rawMessage });

      expect(
        await integrations.listAgentIntegrations({ organizationId }),
      ).toEqual(listBefore);
      expect(await audit.listAuditEvents({ organizationId })).toEqual(
        auditBefore,
      );
    } finally {
      clock.mockRestore();
    }
  },
);

test.each(
  invalidDevinOutpostNames.flatMap((invalid) =>
    ["devin", "settings"].map((path) => ({ ...invalid, path })),
  ),
)(
  "a Devin outpost name that is $label is rejected on an update with the $path mask without changes",
  async ({ outpostName, rawMessage, path }) => {
    const createdAt = Date.UTC(2026, 0, 1);
    const updatedAt = Date.UTC(2026, 0, 2);
    const clock = rs.spyOn(Date, "now").mockReturnValue(createdAt);
    try {
      const transport = createMockTransport();
      const integrations = createClient(AgentIntegrationService, transport);
      const audit = createClient(AuditService, transport);
      const organizationId = MOCK_IDS.acme;
      const { integration } = await integrations.createAgentIntegration({
        organizationId,
        vendor: AgentVendor.DEVIN,
        name: "devin-invalid-update",
        settings: { case: "devin", value: { outpostName: "original-outpost" } },
        credentials: devinCredentials,
      });
      if (integration === undefined) throw new Error("Expected an integration");
      const id = {
        organizationId,
        agentIntegrationId: integration.agentIntegrationId,
      };
      const before = structuredClone(
        await integrations.getAgentIntegration(id),
      );
      const auditBefore = structuredClone(
        await audit.listAuditEvents({ organizationId }),
      );

      clock.mockReturnValue(updatedAt);
      await expect(
        integrations.updateAgentIntegration({
          ...id,
          settings: { case: "devin", value: { outpostName } },
          updateMask: { paths: [path] },
        }),
      ).rejects.toMatchObject({ code: Code.InvalidArgument, rawMessage });

      expect(await integrations.getAgentIntegration(id)).toEqual(before);
      expect(await audit.listAuditEvents({ organizationId })).toEqual(
        auditBefore,
      );
    } finally {
      clock.mockRestore();
    }
  },
);

test("a valid Devin outpost name is saved on create and on update with either mask and name-only updates keep it", async () => {
  const transport = createMockTransport();
  const integrations = createClient(AgentIntegrationService, transport);
  const audit = createClient(AuditService, transport);
  const organizationId = MOCK_IDS.acme;
  const { integration } = await integrations.createAgentIntegration({
    organizationId,
    vendor: AgentVendor.DEVIN,
    name: "devin-valid",
    settings: { case: "devin", value: { outpostName: "fixture-outpost" } },
    credentials: devinCredentials,
  });
  if (integration === undefined) throw new Error("Expected an integration");
  const id = {
    organizationId,
    agentIntegrationId: integration.agentIntegrationId,
  };
  const eventsFor = async (action: AuditAction) =>
    (await audit.listAuditEvents({ organizationId })).events.filter(
      (event) =>
        event.action === action && event.targetId === id.agentIntegrationId,
    );

  expect(integration.settings).toMatchObject({
    case: "devin",
    value: { outpostName: "fixture-outpost" },
  });
  expect(await eventsFor(AuditAction.AGENT_INTEGRATION_CREATED)).toHaveLength(
    1,
  );

  let updates = 0;
  for (const path of ["devin", "settings"]) {
    const outpostName = `fixture-outpost-${path}`;
    const updated = await integrations.updateAgentIntegration({
      ...id,
      settings: { case: "devin", value: { outpostName } },
      updateMask: { paths: [path] },
    });
    updates += 1;
    expect(updated.integration?.settings).toMatchObject({
      case: "devin",
      value: { outpostName },
    });
    expect(
      (await integrations.getAgentIntegration(id)).integration?.settings,
    ).toMatchObject({ case: "devin", value: { outpostName } });
    expect(await eventsFor(AuditAction.AGENT_INTEGRATION_UPDATED)).toHaveLength(
      updates,
    );
  }

  const renamed = await integrations.updateAgentIntegration({
    ...id,
    name: "devin-valid-renamed",
    updateMask: { paths: ["name"] },
  });
  expect(renamed.integration?.name).toBe("devin-valid-renamed");
  expect(renamed.integration?.settings).toMatchObject({
    case: "devin",
    value: { outpostName: "fixture-outpost-settings" },
  });
});

test("creating an integration with explicit empty Claude Code settings succeeds with one audit event", async () => {
  const transport = createMockTransport();
  const integrations = createClient(AgentIntegrationService, transport);
  const audit = createClient(AuditService, transport);
  const organizationId = MOCK_IDS.acme;
  const auditBefore = await audit.listAuditEvents({ organizationId });

  const { integration } = await integrations.createAgentIntegration({
    organizationId,
    vendor: AgentVendor.CLAUDE_CODE,
    name: "claude-empty-settings",
    settings: { case: "claudeCode", value: {} },
    credentials: {
      case: "claudeCodeCredentials",
      value: { environmentKey: "synthetic-claude-key" },
    },
  });

  expect(integration?.settings.case).toBe("claudeCode");
  const after = await audit.listAuditEvents({ organizationId });
  const created = after.events.filter(
    (e) => e.action === AuditAction.AGENT_INTEGRATION_CREATED,
  );
  const createdBefore = auditBefore.events.filter(
    (e) => e.action === AuditAction.AGENT_INTEGRATION_CREATED,
  );
  expect(created.length).toBe(createdBefore.length + 1);
});

test("creating an integration without credentials preserves the integration list and audit history", async () => {
  const transport = createMockTransport();
  const integrations = createClient(AgentIntegrationService, transport);
  const audit = createClient(AuditService, transport);
  const organizationId = MOCK_IDS.acme;
  const listBefore = structuredClone(
    await integrations.listAgentIntegrations({ organizationId }),
  );
  const auditBefore = structuredClone(
    await audit.listAuditEvents({ organizationId }),
  );

  await expect(
    integrations.createAgentIntegration({
      organizationId,
      vendor: AgentVendor.CLAUDE_CODE,
      name: "claude-without-credentials",
      settings: { case: "claudeCode", value: {} },
    }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "credentials are required",
  });
  expect(await integrations.listAgentIntegrations({ organizationId })).toEqual(
    listBefore,
  );
  expect(await audit.listAuditEvents({ organizationId })).toEqual(auditBefore);
});

test.each(["claude-team", "claude-renamed"])(
  "an integration can update its name to %s",
  async (name) => {
    const transport = createMockTransport();
    const integrations = createClient(AgentIntegrationService, transport);
    const audit = createClient(AuditService, transport);
    const organizationId = MOCK_IDS.acme;
    const id = {
      organizationId,
      agentIntegrationId: MOCK_IDS.claudeIntegration,
    };
    const before = structuredClone(await integrations.getAgentIntegration(id));
    const auditBefore = structuredClone(
      await audit.listAuditEvents({ organizationId }),
    );
    const { integration } = await integrations.updateAgentIntegration({
      ...id,
      name,
      updateMask: { paths: ["name"] },
    });

    expect(integration).toMatchObject({
      name,
      credentials: before.integration?.credentials,
    });
    expect((await integrations.getAgentIntegration(id)).integration).toEqual(
      integration,
    );
    const {
      events: [updated, ...previousEvents],
    } = await audit.listAuditEvents({ organizationId });
    expect(updated).toMatchObject({
      action: AuditAction.AGENT_INTEGRATION_UPDATED,
      targetId: id.agentIntegrationId,
    });
    expect(previousEvents).toEqual(auditBefore.events);
  },
);

test("a rejected combined update preserves the integration and its audit history", async () => {
  const createdAt = Date.UTC(2026, 0, 1);
  const updatedAt = Date.UTC(2026, 0, 2);
  const clock = rs.spyOn(Date, "now").mockReturnValue(createdAt);
  try {
    const transport = createMockTransport();
    const integrations = createClient(AgentIntegrationService, transport);
    const audit = createClient(AuditService, transport);
    const organizationId = MOCK_IDS.acme;
    const { integration } = await integrations.createAgentIntegration({
      organizationId,
      vendor: AgentVendor.CURSOR,
      name: "cursor-before",
      settings: { case: "cursor", value: { poolName: "pool-before" } },
      credentials: {
        case: "cursorCredentials",
        value: { serviceAccountApiKey: "synthetic-cursor-before" },
      },
    });
    if (integration === undefined) throw new Error("Expected an integration");
    const id = {
      organizationId,
      agentIntegrationId: integration.agentIntegrationId,
    };
    const before = structuredClone(await integrations.getAgentIntegration(id));
    const auditBefore = structuredClone(
      await audit.listAuditEvents({ organizationId }),
    );
    const update = {
      ...id,
      name: " cursor-after ",
      settings: { case: "cursor" as const, value: { poolName: "pool-after" } },
      updateMask: { paths: ["name", "settings", "credentials"] },
    };

    clock.mockReturnValue(updatedAt);
    await expect(
      integrations.updateAgentIntegration(update),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "credentials are required",
    });
    expect(await integrations.getAgentIntegration(id)).toEqual(before);
    expect(await audit.listAuditEvents({ organizationId })).toEqual(
      auditBefore,
    );

    await expect(
      integrations.updateAgentIntegration({
        ...update,
        credentials: {
          case: "claudeCodeCredentials",
          value: { environmentKey: "synthetic-claude" },
        },
      }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "credentials do not match the vendor",
    });
    expect(await integrations.getAgentIntegration(id)).toEqual(before);
    expect(await audit.listAuditEvents({ organizationId })).toEqual(
      auditBefore,
    );

    for (const edit of [
      update,
      { ...id, updateMask: { paths: ["credentials"] } },
    ]) {
      await expect(
        integrations.updateAgentIntegration({
          ...edit,
          credentials: { case: "cursorCredentials", value: {} },
        }),
      ).rejects.toMatchObject({
        code: Code.InvalidArgument,
        rawMessage:
          "invalid credentials: set at least one credential to replace",
      });
      expect(await integrations.getAgentIntegration(id)).toEqual(before);
      expect(await audit.listAuditEvents({ organizationId })).toEqual(
        auditBefore,
      );
    }

    const saved = await integrations.updateAgentIntegration({
      ...update,
      updateMask: {
        paths: [
          "name",
          "settings",
          "cursor",
          "credentials",
          "cursor_credentials",
          "cursor_credentials",
        ],
      },
      credentials: {
        case: "cursorCredentials",
        value: { serviceAccountApiKey: "synthetic-cursor-after" },
      },
    });
    const updateTime = timestampFromMs(updatedAt);
    expect(saved.integration).toMatchObject({
      name: "cursor-after",
      settings: update.settings,
      credentials: [
        {
          credential: AgentCredential.SERVICE_ACCOUNT_API_KEY,
          credentialSet: true,
          credentialSetAt: updateTime,
        },
      ],
      updateTime,
    });
    expect((await integrations.getAgentIntegration(id)).integration).toEqual(
      saved.integration,
    );
    const { events } = await audit.listAuditEvents({ organizationId });
    const [updated, replaced, ...previousEvents] = events;
    const event = {
      targetKind: AuditTargetKind.AGENT_INTEGRATION,
      targetId: id.agentIntegrationId,
      createTime: updateTime,
    };
    expect(updated).toMatchObject({
      ...event,
      action: AuditAction.AGENT_INTEGRATION_UPDATED,
    });
    expect(replaced).toMatchObject({
      ...event,
      action: AuditAction.AGENT_INTEGRATION_CREDENTIALS_REPLACED,
    });
    expect(previousEvents).toEqual(auditBefore.events);
  } finally {
    clock.mockRestore();
  }
});

test("credential-only and settings-only edits add one audit event each", async () => {
  const clock = rs.spyOn(Date, "now").mockReturnValue(Date.UTC(2026, 0, 1));
  try {
    const transport = createMockTransport();
    const integrations = createClient(AgentIntegrationService, transport);
    const audit = createClient(AuditService, transport);
    const organizationId = MOCK_IDS.acme;
    const { integration: created } = await integrations.createAgentIntegration({
      organizationId,
      vendor: AgentVendor.CURSOR,
      name: "cursor-team",
      settings: { case: "cursor", value: { poolName: "pool-before" } },
      credentials: {
        case: "cursorCredentials",
        value: { serviceAccountApiKey: "synthetic-cursor-before" },
      },
    });
    if (created === undefined) throw new Error("Expected an integration");
    const id = {
      organizationId,
      agentIntegrationId: created.agentIntegrationId,
    };
    const before = structuredClone(created);
    const { events: priorEvents } = structuredClone(
      await audit.listAuditEvents({ organizationId }),
    );

    const replacementAt = Date.UTC(2026, 0, 2);
    const replacementTime = timestampFromMs(replacementAt);
    clock.mockReturnValue(replacementAt);
    const { integration: replaced } = await integrations.updateAgentIntegration(
      {
        ...id,
        name: "Ignored\u0085name",
        updateMask: { paths: ["credentials"] },
        credentials: {
          case: "cursorCredentials",
          value: { serviceAccountApiKey: "synthetic-cursor-after" },
        },
      },
    );
    const afterReplacement = {
      ...before,
      updateTime: replacementTime,
      credentials: before.credentials.map((state) => ({
        ...state,
        credentialSetAt: replacementTime,
      })),
    };
    expect(replaced).toEqual(afterReplacement);
    expect((await integrations.getAgentIntegration(id)).integration).toEqual(
      afterReplacement,
    );

    const { events: replacementEvents } = structuredClone(
      await audit.listAuditEvents({ organizationId }),
    );
    const target = {
      targetKind: AuditTargetKind.AGENT_INTEGRATION,
      targetId: id.agentIntegrationId,
    };
    expect(replacementEvents).toEqual([
      expect.objectContaining({
        ...target,
        action: AuditAction.AGENT_INTEGRATION_CREDENTIALS_REPLACED,
        createTime: replacementTime,
      }),
      ...priorEvents,
    ]);

    const settingsAt = Date.UTC(2026, 0, 3);
    const settingsTime = timestampFromMs(settingsAt);
    clock.mockReturnValue(settingsAt);
    const settings = {
      case: "cursor" as const,
      value: { poolName: "pool-after" },
    };
    const { integration: updated } = await integrations.updateAgentIntegration({
      ...id,
      updateMask: { paths: ["settings"] },
      settings,
    });
    expect(updated).toMatchObject({
      ...afterReplacement,
      settings,
      updateTime: settingsTime,
    });
    expect((await audit.listAuditEvents({ organizationId })).events).toEqual([
      expect.objectContaining({
        ...target,
        action: AuditAction.AGENT_INTEGRATION_UPDATED,
        createTime: settingsTime,
      }),
      ...replacementEvents,
    ]);
  } finally {
    clock.mockRestore();
  }
});

type IntegrationUpdate = MessageInitShape<
  typeof UpdateAgentIntegrationRequestSchema
>;

const concreteIntegrationMasks: Array<
  Required<Pick<IntegrationUpdate, "settings" | "credentials">> & {
    vendor: AgentVendor;
    settingsPath: string;
    credentialsPath: string;
  }
> = [
  {
    settingsPath: "claude_code",
    credentialsPath: "claude_code_credentials",
    vendor: AgentVendor.CLAUDE_CODE,
    settings: { case: "claudeCode", value: {} },
    credentials: {
      case: "claudeCodeCredentials",
      value: { environmentKey: "synthetic-claude" },
    },
  },
  {
    settingsPath: "cursor",
    credentialsPath: "cursor_credentials",
    vendor: AgentVendor.CURSOR,
    settings: { case: "cursor", value: { poolName: "new-pool" } },
    credentials: {
      case: "cursorCredentials",
      value: { serviceAccountApiKey: "synthetic-cursor" },
    },
  },
  {
    settingsPath: "openai_codex",
    credentialsPath: "openai_codex_credentials",
    vendor: AgentVendor.OPENAI_CODEX,
    settings: { case: "openaiCodex", value: {} },
    credentials: {
      case: "openaiCodexCredentials",
      value: {
        environmentKey: "synthetic-codex-environment",
        webhookSecret: "synthetic-codex-webhook",
        apiKey: "synthetic-codex-api",
      },
    },
  },
  {
    settingsPath: "devin",
    credentialsPath: "devin_credentials",
    vendor: AgentVendor.DEVIN,
    settings: { case: "devin", value: { outpostName: "new-outpost" } },
    credentials: {
      case: "devinCredentials",
      value: {
        apiToken: "synthetic-devin-api",
        outpostToken: "synthetic-devin-outpost",
      },
    },
  },
];

test.each(concreteIntegrationMasks)(
  "applies the concrete $settingsPath settings and credential masks independently",
  async ({ vendor, settingsPath, credentialsPath, settings, credentials }) => {
    const clock = rs.spyOn(Date, "now").mockReturnValue(Date.UTC(2026, 0, 1));
    try {
      const transport = createMockTransport();
      const integrations = createClient(AgentIntegrationService, transport);
      const audit = createClient(AuditService, transport);
      const organizationId = MOCK_IDS.acme;
      const { integration } = await integrations.createAgentIntegration({
        organizationId,
        vendor,
        name: "mask-fixture",
        settings,
        credentials,
      });
      if (integration === undefined) throw new Error("Expected an integration");
      const before = structuredClone(integration);
      const auditBefore = structuredClone(
        await audit.listAuditEvents({ organizationId }),
      );
      const id = {
        organizationId,
        agentIntegrationId: before.agentIntegrationId,
      };

      const settingsAt = Date.UTC(2026, 0, 2);
      clock.mockReturnValue(settingsAt);
      const afterSettings = await integrations.updateAgentIntegration({
        ...id,
        settings,
        updateMask: { paths: [settingsPath] },
      });
      expect(afterSettings.integration).toEqual({
        ...before,
        settings: create(UpdateAgentIntegrationRequestSchema, { settings })
          .settings,
        updateTime: timestampFromMs(settingsAt),
      });
      const settingsSaved = structuredClone(afterSettings.integration);

      const replacementAt = Date.UTC(2026, 0, 3);
      const replacementTime = timestampFromMs(replacementAt);
      clock.mockReturnValue(replacementAt);
      const afterCredentials = await integrations.updateAgentIntegration({
        ...id,
        credentials,
        updateMask: { paths: [credentialsPath] },
      });
      expect(afterCredentials.integration).toEqual({
        ...settingsSaved,
        credentials: before.credentials.map((state) => ({
          ...state,
          credentialSetAt: replacementTime,
        })),
        updateTime: replacementTime,
      });
      expect((await integrations.getAgentIntegration(id)).integration).toEqual(
        afterCredentials.integration,
      );
      const target = {
        targetKind: AuditTargetKind.AGENT_INTEGRATION,
        targetId: id.agentIntegrationId,
      };
      expect((await audit.listAuditEvents({ organizationId })).events).toEqual([
        expect.objectContaining({
          ...target,
          action: AuditAction.AGENT_INTEGRATION_CREDENTIALS_REPLACED,
          createTime: replacementTime,
        }),
        expect.objectContaining({
          ...target,
          action: AuditAction.AGENT_INTEGRATION_UPDATED,
          createTime: timestampFromMs(settingsAt),
        }),
        ...auditBefore.events,
      ]);
    } finally {
      clock.mockRestore();
    }
  },
);

test("rejects invalid integration masks before changing fields, timestamps or audit history", async () => {
  const clock = rs.spyOn(Date, "now").mockReturnValue(Date.UTC(2026, 0, 1));
  try {
    const transport = createMockTransport();
    const integrations = createClient(AgentIntegrationService, transport);
    const audit = createClient(AuditService, transport);
    const organizationId = MOCK_IDS.acme;
    const id = {
      organizationId,
      agentIntegrationId: MOCK_IDS.claudeIntegration,
    };
    const before = structuredClone(await integrations.getAgentIntegration(id));
    const auditBefore = structuredClone(
      await audit.listAuditEvents({ organizationId }),
    );

    const claudeSettings = { case: "claudeCode", value: {} } as const;
    const cursorSettings = {
      case: "cursor",
      value: { poolName: "other-pool" },
    } as const;
    const claudeCredentials = {
      case: "claudeCodeCredentials",
      value: { environmentKey: "synthetic-claude" },
    } as const;
    const cursorCredentials = {
      case: "cursorCredentials",
      value: { serviceAccountApiKey: "synthetic-cursor" },
    } as const;

    const invalidUpdates: IntegrationUpdate[] = [
      {},
      { updateMask: { paths: [] } },
      { updateMask: { paths: ["name", "vendor"] } },
      {
        updateMask: {
          paths: ["name", "claude_code_credentials.environment_key"],
        },
        credentials: claudeCredentials,
      },
      { updateMask: { paths: ["name", "claude_code"] } },
      { updateMask: { paths: ["name", "claude_code_credentials"] } },
      { updateMask: { paths: ["name", "settings"] } },
      {
        updateMask: { paths: ["name", "settings", "cursor"] },
        settings: claudeSettings,
      },
      {
        updateMask: { paths: ["name", "credentials", "cursor_credentials"] },
        credentials: claudeCredentials,
      },
      {
        updateMask: { paths: ["name", "cursor"] },
        settings: cursorSettings,
      },
      {
        updateMask: { paths: ["name", "settings"] },
        settings: cursorSettings,
      },
      {
        updateMask: { paths: ["name", "claude_code", "cursor_credentials"] },
        settings: claudeSettings,
        credentials: cursorCredentials,
      },
    ];

    clock.mockReturnValue(Date.UTC(2026, 0, 2));
    for (const update of invalidUpdates) {
      await expect(
        integrations.updateAgentIntegration({
          ...id,
          name: "changed",
          ...update,
        }),
      ).rejects.toMatchObject({ code: Code.InvalidArgument });
      expect(await integrations.getAgentIntegration(id)).toEqual(before);
      expect(await audit.listAuditEvents({ organizationId })).toEqual(
        auditBefore,
      );
    }
  } finally {
    clock.mockRestore();
  }
});

test("a partial credential replacement preserves omitted credential metadata", async () => {
  const createdAt = Date.UTC(2026, 0, 1);
  const replacementAt = Date.UTC(2026, 0, 2, 0, 0, 0, 123);
  const clock = rs.spyOn(Date, "now").mockReturnValue(createdAt);
  try {
    const transport = createMockTransport();
    const integrations = createClient(AgentIntegrationService, transport);
    const audit = createClient(AuditService, transport);
    const organizationId = MOCK_IDS.acme;
    const id = {
      organizationId,
      agentIntegrationId: MOCK_IDS.codexIntegration,
    };
    const { integration: before } = structuredClone(
      await integrations.getAgentIntegration(id),
    );
    if (before === undefined) throw new Error("Expected an integration");

    clock.mockReturnValue(replacementAt);
    const { integration } = await integrations.updateAgentIntegration({
      ...id,
      credentials: {
        case: "openaiCodexCredentials",
        value: { apiKey: "synthetic-codex-replacement" },
      },
      updateMask: { paths: ["credentials"] },
    });

    const replacementTime = timestampFromMs(replacementAt);
    expect(integration).toEqual({
      ...before,
      updateTime: replacementTime,
      credentials: before.credentials.map((state) =>
        state.credential === AgentCredential.API_KEY
          ? { ...state, credentialSetAt: replacementTime }
          : state,
      ),
    });
    expect((await integrations.getAgentIntegration(id)).integration).toEqual(
      integration,
    );
    const { events } = await audit.listAuditEvents({ organizationId });
    const replacements = events.filter(
      (event) =>
        event.action === AuditAction.AGENT_INTEGRATION_CREDENTIALS_REPLACED,
    );
    expect(replacements).toEqual([
      expect.objectContaining({
        targetId: id.agentIntegrationId,
        createTime: replacementTime,
      }),
    ]);
  } finally {
    clock.mockRestore();
  }
});

test("invitation expiry is exactly seven days after its creation time", async () => {
  const createdAt = Date.UTC(2026, 0, 1);
  const sevenDaysMs = 7 * 86_400_000;
  // The clock advances 1 ms on every read, so any second read inside
  // createInvitation would skew expireTime relative to createTime.
  let tick = 0;
  const clock = rs
    .spyOn(Date, "now")
    .mockImplementation(() => createdAt + tick++);
  try {
    const transport = createMockTransport();
    const members = createClient(MemberService, transport);
    const { organizationId } = { organizationId: MOCK_IDS.acme };
    const { invitation, invitationSecret } = await members.createInvitation({
      organizationId,
      role: Role.MEMBER,
    });
    if (!invitation?.createTime || !invitation.expireTime)
      throw new Error("Expected invitation timestamps");
    const expireMs = timestampMs(invitation.expireTime);
    expect(expireMs - timestampMs(invitation.createTime)).toBe(sevenDaysMs);

    // One ms before expiry: eligible for listing.
    clock.mockImplementation(() => expireMs - 1);
    const listed = await members.listInvitations({ organizationId });
    expect(listed.invitations.map((i) => i.invitationId)).toContain(
      invitation.invitationId,
    );

    // Exactly at expiry: ineligible for listing and acceptance.
    clock.mockImplementation(() => expireMs);
    const expired = await members.listInvitations({ organizationId });
    expect(expired.invitations.map((i) => i.invitationId)).not.toContain(
      invitation.invitationId,
    );
    await expect(
      members.acceptInvitation({ invitationSecret }),
    ).rejects.toMatchObject({
      code: Code.NotFound,
    });
  } finally {
    clock.mockRestore();
  }
});

test("mock create and update trim U+0085 at the name edges and reject it inside", async () => {
  const transport = createMockTransport();
  const organizations = createClient(OrganizationService, transport);
  const apiKeys = createClient(ApiKeyService, transport);
  const integrations = createClient(AgentIntegrationService, transport);
  const organizationId = MOCK_IDS.globex;

  const { organization } = await organizations.createOrganization({
    name: "\u0085 Edge Org\u0085",
  });
  expect(organization?.name).toBe("Edge Org");
  await expect(
    organizations.createOrganization({ name: "Edge\u0085Org" }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  await expect(
    organizations.createOrganization({ name: "\u0085 \u0085" }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });

  const { apiKey } = await apiKeys.createApiKey({
    organizationId,
    name: "\u0085 edge key\u0085",
  });
  expect(apiKey?.name).toBe("edge key");
  await expect(
    apiKeys.createApiKey({ organizationId, name: "edge\u0085key" }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });

  const { integration } = await integrations.createAgentIntegration({
    organizationId,
    vendor: AgentVendor.CURSOR,
    name: "\u0085 edge integration\u0085",
    settings: { case: "cursor", value: { poolName: "edge-pool" } },
    credentials: {
      case: "cursorCredentials",
      value: { serviceAccountApiKey: "synthetic-cursor-key" },
    },
  });
  expect(integration?.name).toBe("edge integration");
  const id = {
    organizationId,
    agentIntegrationId: integration!.agentIntegrationId,
  };
  const { integration: renamed } = await integrations.updateAgentIntegration({
    ...id,
    name: "\u0085 renamed\u0085",
    updateMask: { paths: ["name"] },
  });
  expect(renamed?.name).toBe("renamed");
  await expect(
    integrations.updateAgentIntegration({
      ...id,
      name: "re\u0085named",
      updateMask: { paths: ["name"] },
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  expect((await integrations.getAgentIntegration(id)).integration?.name).toBe(
    "renamed",
  );
});

const membershipTargetCalls = [
  [
    "updateMemberRole",
    (transport: ReturnType<typeof createMockTransport>, userId: string) =>
      createClient(MemberService, transport).updateMemberRole({
        organizationId: MOCK_IDS.acme,
        userId,
        role: Role.MEMBER,
      }),
  ],
  [
    "removeMember",
    (transport: ReturnType<typeof createMockTransport>, userId: string) =>
      createClient(MemberService, transport).removeMember({
        organizationId: MOCK_IDS.acme,
        userId,
      }),
  ],
  [
    "transferOwnership",
    (transport: ReturnType<typeof createMockTransport>, userId: string) =>
      createClient(OrganizationService, transport).transferOwnership({
        organizationId: MOCK_IDS.acme,
        userId,
      }),
  ],
] as const;

test.each(membershipTargetCalls)(
  "%s validates the target user ID exactly and keeps the roster and audit log on rejection",
  async (_name, call) => {
    const transport = createMockTransport();
    const members = createClient(MemberService, transport);
    const audit = createClient(AuditService, transport);
    const rosterBefore = structuredClone(
      await members.listMembers({ organizationId: MOCK_IDS.acme }),
    );
    const auditBefore = structuredClone(
      await audit.listAuditEvents({ organizationId: MOCK_IDS.acme }),
    );

    await expect(call(transport, "")).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "invalid user_id: is required",
    });
    await expect(call(transport, "mock-user-lin\0")).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "invalid user_id: must not contain NUL",
    });
    for (const userId of ["mock-user-absent", "MOCK-USER-LIN"]) {
      await expect(call(transport, userId)).rejects.toMatchObject({
        code: Code.NotFound,
      });
    }
    expect(
      await members.listMembers({ organizationId: MOCK_IDS.acme }),
    ).toEqual(rosterBefore);
    expect(
      await audit.listAuditEvents({ organizationId: MOCK_IDS.acme }),
    ).toEqual(auditBefore);
  },
);

test("updateMemberRole audits only a real role change", async () => {
  const transport = createMockTransport();
  const members = createClient(MemberService, transport);
  const audit = createClient(AuditService, transport);
  const roleEvents = async () =>
    (
      await audit.listAuditEvents({ organizationId: MOCK_IDS.acme })
    ).events.filter(
      (event) => event.action === AuditAction.MEMBER_ROLE_CHANGED,
    );
  const before = (await roleEvents()).length;
  const userId = "mock-user-lin";
  const current = (
    await members.listMembers({ organizationId: MOCK_IDS.acme })
  ).members.find((member) => member.userId === userId);
  expect(current?.role).toBe(Role.MEMBER);

  // An unchanged role returns the member and writes no audit event.
  const same = await members.updateMemberRole({
    organizationId: MOCK_IDS.acme,
    userId,
    role: Role.MEMBER,
  });
  expect(same.member).toEqual(current);
  expect(await roleEvents()).toHaveLength(before);

  // A real change writes exactly one event, and a repeat writes none.
  const promoted = await members.updateMemberRole({
    organizationId: MOCK_IDS.acme,
    userId,
    role: Role.ADMIN,
  });
  expect(promoted.member?.role).toBe(Role.ADMIN);
  expect(await roleEvents()).toHaveLength(before + 1);
  await members.updateMemberRole({
    organizationId: MOCK_IDS.acme,
    userId,
    role: Role.ADMIN,
  });
  expect(await roleEvents()).toHaveLength(before + 1);
});

test("authorizes the caller before it validates the membership target", async () => {
  // The mock user is only a member of Northwind.
  const transport = createMockTransport();
  const organizationId = MOCK_IDS.northwind;
  const members = createClient(MemberService, transport);
  const organizations = createClient(OrganizationService, transport);
  for (const userId of ["", "bad\0id", "mock-user-absent"]) {
    await expect(
      members.updateMemberRole({ organizationId, userId, role: Role.MEMBER }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
    await expect(
      members.removeMember({ organizationId, userId }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
    await expect(
      organizations.transferOwnership({ organizationId, userId }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
  }
  // A member may leave: the self-removal skips the admin check.
  await expect(
    members.removeMember({ organizationId, userId: MOCK_USER }),
  ).resolves.toMatchObject({});
});

test("rejects a transfer to the current owner and removal of the owner", async () => {
  const transport = createMockTransport();
  const organizations = createClient(OrganizationService, transport);
  await expect(
    organizations.transferOwnership({
      organizationId: MOCK_IDS.acme,
      userId: MOCK_USER,
    }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "invalid user_id: the caller is already the owner",
  });
  await expect(
    createClient(MemberService, transport).removeMember({
      organizationId: MOCK_IDS.acme,
      userId: MOCK_USER,
    }),
  ).rejects.toMatchObject({ code: Code.FailedPrecondition });

  const globex = createClient(MemberService, createMockTransport());
  await expect(
    globex.removeMember({
      organizationId: MOCK_IDS.globex,
      userId: "mock-user-ada",
    }),
  ).rejects.toMatchObject({ code: Code.PermissionDenied });
});

test("audits a transfer on the new owner's membership ID with that user as subject", async () => {
  const transport = createMockTransport();
  const organizationId = MOCK_IDS.acme;
  const audit = createClient(AuditService, transport);
  const organizations = createClient(OrganizationService, transport);
  const members = createClient(MemberService, transport);
  const before = (await audit.listAuditEvents({ organizationId })).events;

  await organizations.transferOwnership({
    organizationId,
    userId: "mock-user-ada",
  });

  const { events } = await audit.listAuditEvents({ organizationId });
  const added = events.filter(
    (event) =>
      event.action === AuditAction.OWNERSHIP_TRANSFERRED &&
      !before.some((old) => old.auditEventId === event.auditEventId),
  );
  expect(added).toHaveLength(1);
  expect(added[0]).toMatchObject({
    actorUserId: MOCK_USER,
    targetKind: AuditTargetKind.MEMBERSHIP,
    subjectUserId: "mock-user-ada",
  });
  expect(added[0].targetId).not.toBe(organizationId);
  expect(added[0].targetId).not.toBe("");
  const roles = new Map(
    (await members.listMembers({ organizationId, pageSize: 100 })).members.map(
      (m) => [m.userId, m.role],
    ),
  );
  expect(roles.get("mock-user-ada")).toBe(Role.OWNER);
  expect(roles.get(MOCK_USER)).toBe(Role.ADMIN);
});

test("GitHub installation state issued for an uppercase organization ID links with the lowercase one", async () => {
  const github = createClient(GitHubService, createMockTransport());
  const organizationId = MOCK_IDS.globex;
  const upper = organizationId.toUpperCase();
  expect(upper).not.toBe(organizationId);
  const { url } = await github.createGitHubInstallUrl({
    organizationId: upper,
  });
  const state = new URL(url).searchParams.get("state");
  if (!state) throw new Error("Expected an issued installation state");

  const callback = {
    organizationId,
    githubInstallationId: 51_000_002n,
    code: "fixture-code",
    state,
  };
  const { installation } = await github.linkGitHubInstallation(callback);
  expect(installation).toMatchObject({
    organizationId,
    githubInstallationId: callback.githubInstallationId,
  });
  // A consumed state cannot be reused in either spelling.
  for (const id of [organizationId, upper]) {
    await expect(
      github.linkGitHubInstallation({
        ...callback,
        organizationId: id,
        githubInstallationId: 51_000_003n,
      }),
    ).rejects.toMatchObject(invalidInstallationState);
  }
});

test("GitHub installation state issued for the lowercase organization ID links with an uppercase one", async () => {
  const github = createClient(GitHubService, createMockTransport());
  const organizationId = MOCK_IDS.globex;
  const upper = organizationId.toUpperCase();
  const { url } = await github.createGitHubInstallUrl({ organizationId });
  const state = new URL(url).searchParams.get("state");
  if (!state) throw new Error("Expected an issued installation state");

  const { installation } = await github.linkGitHubInstallation({
    organizationId: upper,
    githubInstallationId: 51_000_002n,
    code: "fixture-code",
    state,
  });
  expect(installation?.organizationId).toBe(organizationId);
  const { installations } = await github.listGitHubInstallations({
    organizationId,
  });
  expect(installations.map((i) => i.organizationId)).toEqual([organizationId]);
});

test("GitHub installation state issued for an uppercase organization ID still rejects another organization", async () => {
  const github = createClient(GitHubService, createMockTransport());
  const { url } = await github.createGitHubInstallUrl({
    organizationId: MOCK_IDS.globex.toUpperCase(),
  });
  const state = new URL(url).searchParams.get("state");
  if (!state) throw new Error("Expected an issued installation state");

  for (const organizationId of [MOCK_IDS.acme, MOCK_IDS.acme.toUpperCase()]) {
    const mismatch = await github
      .linkGitHubInstallation({
        organizationId,
        githubInstallationId: 51_000_002n,
        code: "fixture-code",
        state,
      })
      .catch(ConnectError.from);
    expect(mismatch).toBeInstanceOf(ConnectError);
    if (!(mismatch instanceof ConnectError))
      throw new Error("Expected a mismatch");
    expect(mismatch.code).toBe(Code.InvalidArgument);
    expect(
      mismatch.findDetails(GitHubInstallOrganizationMismatchSchema),
    ).toEqual([create(GitHubInstallOrganizationMismatchSchema)]);
  }
  // The rejected attempts keep the state usable by the issuing organization.
  await expect(
    github.linkGitHubInstallation({
      organizationId: MOCK_IDS.globex,
      githubInstallationId: 51_000_002n,
      code: "fixture-code",
      state,
    }),
  ).resolves.toMatchObject({
    installation: { organizationId: MOCK_IDS.globex },
  });
});

test("records created with an uppercase organization ID carry the canonical lowercase ID", async () => {
  const transport = createMockTransport();
  const organizationId = MOCK_IDS.acme;
  const upper = organizationId.toUpperCase();
  expect(upper).not.toBe(organizationId);
  const request = { organizationId: upper };

  const members = createClient(MemberService, transport);
  const { invitation } = await members.createInvitation({
    ...request,
    role: Role.MEMBER,
  });
  expect(invitation?.organizationId).toBe(organizationId);

  const links = createClient(OwnSandLinkService, transport);
  const { link } = await links.setOwnSandLink({
    ...request,
    ownsandOrganizationId: MOCK_IDS.ownsandAcme,
    ownsandApiKey: "osk_fixture",
  });
  expect(link?.organizationId).toBe(organizationId);
  expect((await links.getOwnSandLink({ organizationId })).link).toEqual(link);

  const github = createClient(GitHubService, transport);
  const { installation } = await github.linkGitHubInstallation({
    ...request,
    githubInstallationId: 51_000_002n,
    code: "fixture-code",
    state: "mock-state",
  });
  expect(installation?.organizationId).toBe(organizationId);

  const integrations = createClient(AgentIntegrationService, transport);
  const { integration } = await integrations.createAgentIntegration({
    ...request,
    vendor: AgentVendor.CLAUDE_CODE,
    name: "uppercase-created",
    settings: { case: "claudeCode", value: {} },
    credentials: {
      case: "claudeCodeCredentials",
      value: { environmentKey: "synthetic-claude-key" },
    },
  });
  expect(integration?.organizationId).toBe(organizationId);

  const profiles = createClient(RunnerProfileService, transport);
  const { profile } = await profiles.createRunnerProfile({
    ...request,
    profile: {
      ...validProfileInput,
      name: "uppercase-created",
      workloadKind: WorkloadKind.GITHUB_JOB,
    },
  });
  expect(profile?.organizationId).toBe(organizationId);

  const apiKeys = createClient(ApiKeyService, transport);
  const { apiKey } = await apiKeys.createApiKey({
    ...request,
    name: "uppercase-created",
  });
  expect(apiKey?.organizationId).toBe(organizationId);

  // Reads in the canonical spelling return the same records.
  expect(
    (await members.listInvitations({ organizationId })).invitations.find(
      (i) => i.invitationId === invitation?.invitationId,
    )?.organizationId,
  ).toBe(organizationId);
  expect(
    (
      await github.listGitHubInstallations({ organizationId })
    ).installations.map((i) => i.organizationId),
  ).toContain(organizationId);
  expect(
    (await integrations.listAgentIntegrations({ organizationId })).integrations
      .filter((i) => i.name === "uppercase-created")
      .map((i) => i.organizationId),
  ).toEqual([organizationId]);
  expect(
    (await profiles.listRunnerProfiles({ organizationId })).profiles
      .filter((p) => p.name === "uppercase-created")
      .map((p) => p.organizationId),
  ).toEqual([organizationId]);
  expect(
    (await apiKeys.listApiKeys({ organizationId })).apiKeys
      .filter((k) => k.name === "uppercase-created")
      .map((k) => k.organizationId),
  ).toEqual([organizationId]);
});
