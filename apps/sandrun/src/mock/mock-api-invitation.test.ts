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
    expect(fullPage.nextPageToken).toBe("");

    const { invitation: second } = await invite();
    const page = await members.listInvitations({ organizationId, pageSize: 1 });
    expect(page.nextPageToken).not.toBe("");
    const nextPage = await members.listInvitations({
      organizationId,
      pageSize: 1,
      pageToken: page.nextPageToken,
    });
    expect(nextPage.nextPageToken).toBe("");
    expect(
      [page, nextPage].map((p) => p.invitations.map((i) => i.invitationId)),
    ).toEqual([[first!.invitationId], [second!.invitationId]]);
    for (const response of [fullPage, page, nextPage]) {
      expect(response).not.toHaveProperty("invitationSecret");
      expect(response.invitations[0]).not.toHaveProperty("secret");
    }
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
      expect(await listIds()).toEqual([
        expired.invitationId,
        otherCreator!.invitationId,
      ]);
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
