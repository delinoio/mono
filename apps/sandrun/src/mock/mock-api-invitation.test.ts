// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs, timestampMs } from "@bufbuild/protobuf/wkt";
import { Code, createClient } from "@connectrpc/connect";
import {
  AuditAction,
  AuditService,
  AuditTargetKind,
} from "@delino/sandrun-protos/v1/audit_pb";
import { InvitationState, Role } from "@delino/sandrun-protos/v1/common_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_INVITATION_SECRET,
  MOCK_USER,
  type MockTransportOptions,
} from "./mock-api.ts";

const START_TIME = Date.UTC(2026, 0, 1);
const CONTOSO_EXPIRY = START_TIME + 6 * 24 * 60 * 60 * 1000;

function connectToMock(options?: MockTransportOptions) {
  const transport = createMockTransport(options);
  return {
    members: createClient(MemberService, transport),
    organizations: createClient(OrganizationService, transport),
    audit: createClient(AuditService, transport),
  };
}

describe("mock invitation lifecycle", () => {
  beforeEach(() => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(START_TIME);
  });

  afterEach(() => {
    rs.useRealTimers();
  });

  test("pages only eligible invitations in order and omits secrets", async () => {
    const { members } = connectToMock();
    const organizationId = MOCK_IDS.acme;
    const invite = () =>
      members.createInvitation({ organizationId, role: Role.MEMBER });
    for (let index = 0; index < 200; index++) {
      const { invitation } = await invite();
      await members.revokeInvitation({
        organizationId,
        invitationId: invitation!.invitationId,
      });
    }
    const { invitation: expired } = await invite();
    rs.setSystemTime(timestampMs(expired!.expireTime!));
    const { invitation: first } = await invite();
    const fullPage = await members.listInvitations({
      organizationId,
      pageSize: 200,
    });
    expect(fullPage.invitations.map((i) => i.invitationId)).toEqual([
      first!.invitationId,
    ]);
    // A short page ends the list.
    expect(fullPage.nextPageToken).toBe("");

    const { invitation: second } = await invite();
    const page = await members.listInvitations({ organizationId, pageSize: 1 });
    expect(page.nextPageToken).toBe(first!.invitationId);
    const nextPage = await members.listInvitations({
      organizationId,
      pageSize: 1,
      pageToken: page.nextPageToken,
    });
    // A full page keeps the cursor, so the list ends with an empty page.
    expect(nextPage.nextPageToken).toBe(second!.invitationId);
    const terminal = await members.listInvitations({
      organizationId,
      pageSize: 1,
      pageToken: nextPage.nextPageToken,
    });
    expect(terminal).toMatchObject({ invitations: [], nextPageToken: "" });
    expect(
      [page, nextPage].map((p) => p.invitations.map((i) => i.invitationId)),
    ).toEqual([[first!.invitationId], [second!.invitationId]]);
    for (const response of [fullPage, page, nextPage]) {
      expect(response).not.toHaveProperty("invitationSecret");
      expect(response.invitations[0]).not.toHaveProperty("secret");
    }
  });

  describe("invitation page cursor", () => {
    // Fixed UUID v7 IDs with A < B, inserted in reversed order.
    const ID_A = "01900000-0000-7000-8000-00000000000a";
    const ID_B = "01900000-0000-7000-8000-00000000000b";
    const organizationId = MOCK_IDS.acme;
    const fixture = (invitationId: string) => ({
      invitationId,
      organizationId,
      role: Role.MEMBER,
      state: InvitationState.PENDING,
      createdByUserId: "00000000-0000-7000-8000-000000000999",
      expireTime: timestampFromMs(START_TIME + 1000),
      secret: `sri_secret_${invitationId}`,
    });
    const connectWithFixtures = () =>
      connectToMock({ invitationFixtures: [fixture(ID_B), fixture(ID_A)] });
    const ids = (response: { invitations: { invitationId: string }[] }) =>
      response.invitations.map((i) => i.invitationId);

    test("pages in ascending ID order regardless of insertion order", async () => {
      const { members } = connectWithFixtures();
      const first = await members.listInvitations({
        organizationId,
        pageSize: 1,
      });
      expect(ids(first)).toEqual([ID_A]);
      expect(first.nextPageToken).toBe(ID_A);
      const second = await members.listInvitations({
        organizationId,
        pageSize: 1,
        pageToken: first.nextPageToken,
      });
      expect(ids(second)).toEqual([ID_B]);
      expect(second.nextPageToken).toBe(ID_B);
      const terminal = await members.listInvitations({
        organizationId,
        pageSize: 1,
        pageToken: second.nextPageToken,
      });
      expect(terminal).toMatchObject({ invitations: [], nextPageToken: "" });
    });

    test("returns no token for a short page", async () => {
      const { members } = connectWithFixtures();
      const response = await members.listInvitations({
        organizationId,
        pageSize: 3,
      });
      expect(ids(response)).toEqual([ID_A, ID_B]);
      expect(response.nextPageToken).toBe("");
    });

    test("keeps the position when the returned invitation expires", async () => {
      const { members } = connectToMock({
        invitationFixtures: [
          fixture(ID_B),
          { ...fixture(ID_A), expireTime: timestampFromMs(START_TIME + 1) },
        ],
      });
      const first = await members.listInvitations({
        organizationId,
        pageSize: 1,
      });
      expect(ids(first)).toEqual([ID_A]);
      rs.setSystemTime(START_TIME + 1);
      const second = await members.listInvitations({
        organizationId,
        pageSize: 1,
        pageToken: first.nextPageToken,
      });
      expect(ids(second)).toEqual([ID_B]);
    });

    test("keeps the position when the returned invitation is revoked", async () => {
      const { members } = connectWithFixtures();
      const first = await members.listInvitations({
        organizationId,
        pageSize: 1,
      });
      expect(ids(first)).toEqual([ID_A]);
      await members.revokeInvitation({ organizationId, invitationId: ID_A });
      const second = await members.listInvitations({
        organizationId,
        pageSize: 1,
        pageToken: first.nextPageToken,
      });
      expect(ids(second)).toEqual([ID_B]);
      expect(second).not.toHaveProperty("invitationSecret");
      expect(second.invitations[0]).not.toHaveProperty("secret");
    });

    test("rejects an invalid token", async () => {
      const { members } = connectWithFixtures();
      for (const pageToken of ["1", "not-a-token", `${ID_A}x`]) {
        await expect(
          members.listInvitations({ organizationId, pageToken }),
        ).rejects.toMatchObject({ code: Code.InvalidArgument });
      }
    });
  });

  test("revokes a pending invitation once and preserves audit on rejected revokes", async () => {
    const { members, audit } = connectToMock();
    const organizationId = MOCK_IDS.acme;
    const invite = () =>
      members.createInvitation({ organizationId, role: Role.MEMBER });
    const { invitation, invitationSecret } = await invite();
    const { invitation: expiring } = await invite();
    const revoke = (invitationId: string) =>
      members.revokeInvitation({ organizationId, invitationId });
    const auditEvents = async () =>
      (await audit.listAuditEvents({ organizationId })).events;

    const before = await auditEvents();
    const result = await revoke(invitation!.invitationId);
    expect(result.invitation?.state).toBe(InvitationState.REVOKED);
    const after = await auditEvents();
    expect(after).toHaveLength(before.length + 1);
    expect(after[0]).toMatchObject({
      action: AuditAction.INVITATION_REVOKED,
      targetId: invitation!.invitationId,
    });
    expect(after.slice(1)).toEqual(before);

    await expect(revoke(invitation!.invitationId)).rejects.toMatchObject({
      code: Code.FailedPrecondition,
    });
    await expect(revoke("unknown")).rejects.toMatchObject({
      code: Code.NotFound,
    });
    await expect(
      members.acceptInvitation({ invitationSecret }),
    ).rejects.toMatchObject({ code: Code.NotFound });

    const expiry = timestampMs(expiring!.expireTime!);
    rs.setSystemTime(expiry - 1);
    expect(
      (await members.listInvitations({ organizationId })).invitations,
    ).toEqual([expiring]);
    rs.setSystemTime(expiry);
    expect(
      (await members.listInvitations({ organizationId })).invitations,
    ).toEqual([]);
    await expect(revoke(expiring!.invitationId)).rejects.toMatchObject({
      code: Code.FailedPrecondition,
    });
    expect(await auditEvents()).toEqual(after);
    rs.setSystemTime(expiry - 1);
    expect(
      (await members.listInvitations({ organizationId })).invitations,
    ).toEqual([expiring]);
  });

  test.each(["remove", "demote"] as const)(
    "revokes only a creator's eligible invitations when an owner chooses to %s them",
    async (action) => {
      const organizationId = MOCK_IDS.acme;
      const creator = "mock-user-ada";
      const fixture = (
        invitationId: string,
        state = InvitationState.PENDING,
        expireTime = START_TIME + 100,
      ) => ({
        organizationId,
        invitationId,
        secret: `sri_mock_${invitationId}`,
        createdByUserId: creator,
        role: Role.MEMBER,
        state,
        expireTime: timestampFromMs(expireTime),
      });
      const pending = [fixture("pending-1"), fixture("pending-2")];
      const expired = fixture(
        "expiring",
        InvitationState.PENDING,
        START_TIME + 1,
      );
      const accepted = fixture("accepted", InvitationState.ACCEPTED);
      const revoked = fixture("revoked", InvitationState.REVOKED);
      const { members, audit } = connectToMock({
        invitationFixtures: [...pending, expired, accepted, revoked],
      });
      const { invitation: otherCreator } = await members.createInvitation({
        organizationId,
        role: Role.MEMBER,
      });
      const listIds = async () =>
        (await members.listInvitations({ organizationId })).invitations.map(
          (invitation) => invitation.invitationId,
        );
      const revocationEvents = async () =>
        (await audit.listAuditEvents({ organizationId })).events.filter(
          (event) => event.action === AuditAction.INVITATION_REVOKED,
        );

      rs.setSystemTime(START_TIME + 1);
      if (action === "remove") {
        await members.removeMember({ organizationId, userId: creator });
      } else {
        await members.updateMemberRole({
          organizationId,
          userId: creator,
          role: Role.MEMBER,
        });
      }

      expect(await listIds()).toEqual([otherCreator!.invitationId]);
      const events = await revocationEvents();
      expect(events).toHaveLength(pending.length);
      for (const { invitationId, secret } of pending) {
        expect(
          events.filter((event) => event.targetId === invitationId),
        ).toMatchObject([
          {
            actorUserId: MOCK_USER,
            targetKind: AuditTargetKind.INVITATION,
            subjectUserId: "",
            createTime: timestampFromMs(START_TIME + 1),
          },
        ]);
        await expect(
          members.acceptInvitation({ invitationSecret: secret }),
        ).rejects.toMatchObject({ code: Code.NotFound });
      }

      rs.setSystemTime(START_TIME);
      // The list is in ascending ID order, not insertion order.
      expect(await listIds()).toEqual(
        [expired.invitationId, otherCreator!.invitationId].sort(),
      );
      expect(await revocationEvents()).toEqual(events);
    },
  );

  test("revokes an admin's link when they leave and accepts a link from the owner", async () => {
    const organizationId = MOCK_IDS.globex;
    const rejoin = {
      organizationId,
      invitationId: "rejoin",
      secret: "sri_mock_rejoin",
      createdByUserId: "mock-user-ada",
      role: Role.ADMIN,
      state: InvitationState.PENDING,
      expireTime: timestampFromMs(START_TIME + 100),
    };
    const { members, audit } = connectToMock({ invitationFixtures: [rejoin] });
    const own = await members.createInvitation({
      organizationId,
      role: Role.ADMIN,
    });
    const acme = await members.createInvitation({
      organizationId: MOCK_IDS.acme,
      role: Role.MEMBER,
    });

    await members.removeMember({ organizationId, userId: MOCK_USER });
    await expect(
      members.acceptInvitation({ invitationSecret: own.invitationSecret }),
    ).rejects.toMatchObject({ code: Code.NotFound });
    const joined = await members.acceptInvitation({
      invitationSecret: rejoin.secret,
    });
    expect(joined.member).toMatchObject({
      organizationId,
      userId: MOCK_USER,
      role: Role.ADMIN,
    });
    expect(
      (await members.listInvitations({ organizationId: MOCK_IDS.acme }))
        .invitations,
    ).toEqual([acme.invitation]);

    const before = await audit.listAuditEvents({ organizationId });
    expect(
      before.events.filter(
        (event) => event.action === AuditAction.INVITATION_REVOKED,
      ),
    ).toMatchObject([
      {
        actorUserId: MOCK_USER,
        targetId: own.invitation!.invitationId,
        targetKind: AuditTargetKind.INVITATION,
      },
    ]);
    await expect(
      members.revokeInvitation({
        organizationId,
        invitationId: rejoin.invitationId,
      }),
    ).rejects.toMatchObject({ code: Code.FailedPrecondition });
    expect(await audit.listAuditEvents({ organizationId })).toEqual(before);
    expect(
      (await members.listInvitations({ organizationId })).invitations,
    ).toEqual([]);
  });

  test.each([0, 1])(
    "rejects acceptance at an offset of %i ms from expiry without consuming the link",
    async (offset) => {
      const { members, organizations, audit } = connectToMock();
      const accept = (invitationSecret: string) =>
        members.acceptInvitation({ invitationSecret });
      const before = await organizations.listOrganizations({});
      const missing = {
        code: Code.NotFound,
        rawMessage: "invitation not found or no longer valid",
      };

      rs.setSystemTime(CONTOSO_EXPIRY + offset);
      await expect(accept(MOCK_INVITATION_SECRET)).rejects.toMatchObject(
        missing,
      );
      await expect(accept("unknown")).rejects.toMatchObject(missing);
      expect(await organizations.listOrganizations({})).toEqual(before);

      rs.setSystemTime(CONTOSO_EXPIRY - 1);
      const joined = await accept(MOCK_INVITATION_SECRET);
      expect(joined.organization?.organizationId).toBe(MOCK_IDS.contoso);
      expect(joined.member).toMatchObject({
        userId: MOCK_USER,
        role: Role.MEMBER,
      });
      await expect(accept(MOCK_INVITATION_SECRET)).rejects.toMatchObject(
        missing,
      );
      const { events } = await audit.listAuditEvents({
        organizationId: MOCK_IDS.contoso,
      });
      expect(events).toHaveLength(1);
      expect(events[0]).toMatchObject({
        action: AuditAction.MEMBER_JOINED,
        actorUserId: MOCK_USER,
        subjectUserId: MOCK_USER,
      });
    },
  );

  describe("sub-millisecond expiry", () => {
    // `timestampMs` rounds nanos to milliseconds, so an expiry less than a
    // millisecond after the clock must still count as eligible.
    const withNanos = (ms: number, nanos: number) => ({
      ...timestampFromMs(ms),
      nanos,
    });
    const fixture = (
      organizationId: string,
      invitationId: string,
      expireTime: ReturnType<typeof timestampFromMs>,
    ) => ({
      organizationId,
      invitationId,
      secret: `sri_mock_${invitationId}`,
      createdByUserId: "mock-user-ada",
      role: Role.MEMBER,
      state: InvitationState.PENDING,
      expireTime,
    });
    // START_TIME is a whole second, so its nanos are 0.
    const expiries = {
      atClock: timestampFromMs(START_TIME),
      beforeClock: timestampFromMs(START_TIME - 1),
      justAfterClock: withNanos(START_TIME, 100_000),
    };

    test("lists and revokes only an invitation that expires after the clock", async () => {
      const organizationId = MOCK_IDS.acme;
      const { members } = connectToMock({
        invitationFixtures: [
          fixture(organizationId, "at-clock", expiries.atClock),
          fixture(organizationId, "before-clock", expiries.beforeClock),
          fixture(organizationId, "just-after", expiries.justAfterClock),
        ],
      });
      const listIds = async () =>
        (await members.listInvitations({ organizationId })).invitations.map(
          (invitation) => invitation.invitationId,
        );

      expect(await listIds()).toEqual(["just-after"]);
      for (const invitationId of ["at-clock", "before-clock"]) {
        await expect(
          members.revokeInvitation({ organizationId, invitationId }),
        ).rejects.toMatchObject({ code: Code.FailedPrecondition });
      }
      const revoked = await members.revokeInvitation({
        organizationId,
        invitationId: "just-after",
      });
      expect(revoked.invitation?.state).toBe(InvitationState.REVOKED);
      expect(await listIds()).toEqual([]);
    });

    test("accepts only an invitation that expires after the clock", async () => {
      const organizationId = MOCK_IDS.contoso;
      const rejected = [
        fixture(organizationId, "at-clock", expiries.atClock),
        fixture(organizationId, "before-clock", expiries.beforeClock),
      ];
      const accepted = fixture(
        organizationId,
        "just-after",
        expiries.justAfterClock,
      );
      const { members } = connectToMock({
        invitationFixtures: [...rejected, accepted],
      });

      for (const { secret } of rejected) {
        await expect(
          members.acceptInvitation({ invitationSecret: secret }),
        ).rejects.toMatchObject({ code: Code.NotFound });
      }
      const joined = await members.acceptInvitation({
        invitationSecret: accepted.secret,
      });
      expect(joined.member).toMatchObject({
        organizationId,
        userId: MOCK_USER,
      });
    });
  });

  test("audits each membership under its own ID when the same user rejoins", async () => {
    const userId = "mock-invitee";
    const { members, audit } = connectToMock({
      invitationAcceptor: () => userId,
    });
    const org = { organizationId: MOCK_IDS.globex };
    const join = async () => {
      const { invitationSecret } = await members.createInvitation({
        ...org,
        role: Role.MEMBER,
      });
      const { member } = await members.acceptInvitation({ invitationSecret });
      expect(member?.userId).toBe(userId);
    };
    const membershipEvents = async () =>
      (await audit.listAuditEvents(org)).events.filter(
        (event) => event.targetKind === AuditTargetKind.MEMBERSHIP,
      );

    await join();
    const [firstJoin] = await membershipEvents();
    expect(firstJoin?.targetId).not.toBe(userId);
    expect(firstJoin?.targetId).toBeTruthy();
    await members.updateMemberRole({ ...org, userId, role: Role.ADMIN });
    await members.removeMember({ ...org, userId });
    await join();

    const [secondJoin] = await membershipEvents();
    expect(secondJoin?.targetId).not.toBe(firstJoin?.targetId);
    expect(secondJoin?.targetId).not.toBe(userId);
    expect(secondJoin?.targetId).toBeTruthy();
    expect(await membershipEvents()).toMatchObject([
      {
        action: AuditAction.MEMBER_JOINED,
        targetId: secondJoin?.targetId,
        actorUserId: userId,
        subjectUserId: userId,
      },
      {
        action: AuditAction.MEMBER_REMOVED,
        targetId: firstJoin?.targetId,
        actorUserId: MOCK_USER,
        subjectUserId: userId,
      },
      {
        action: AuditAction.MEMBER_ROLE_CHANGED,
        targetId: firstJoin?.targetId,
        actorUserId: MOCK_USER,
        subjectUserId: userId,
      },
      {
        action: AuditAction.MEMBER_JOINED,
        targetId: firstJoin?.targetId,
        actorUserId: userId,
        subjectUserId: userId,
      },
    ]);
  });

  test("an existing member cannot consume an eligible link", async () => {
    const { members, audit } = connectToMock();
    const organizationId = MOCK_IDS.acme;
    const { invitation, invitationSecret } = await members.createInvitation({
      organizationId,
      role: Role.MEMBER,
    });
    const beforeMembers = await members.listMembers({ organizationId });
    const beforeAudit = await audit.listAuditEvents({ organizationId });

    await expect(
      members.acceptInvitation({ invitationSecret }),
    ).rejects.toMatchObject({ code: Code.AlreadyExists });
    expect(
      (await members.listInvitations({ organizationId })).invitations,
    ).toEqual([invitation]);
    rs.setSystemTime(timestampMs(invitation!.expireTime!));
    await expect(
      members.acceptInvitation({ invitationSecret }),
    ).rejects.toMatchObject({ code: Code.NotFound });
    expect(await members.listMembers({ organizationId })).toEqual(
      beforeMembers,
    );
    expect(await audit.listAuditEvents({ organizationId })).toEqual(
      beforeAudit,
    );
  });
});
