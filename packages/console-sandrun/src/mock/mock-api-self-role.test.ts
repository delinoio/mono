// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import {
  AuditAction,
  AuditService,
  AuditTargetKind,
} from "@delino/sandrun-protos/v1/audit_pb";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { expect, test } from "@rstest/core";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock-api.ts";

// The mock user is an admin of Globex, which another user owns.
const organizationId = MOCK_IDS.globex;

function connectToMock() {
  const transport = createMockTransport();
  const members = createClient(MemberService, transport);
  const audit = createClient(AuditService, transport);
  const self = async () =>
    (await members.listMembers({ organizationId })).members.find(
      (member) => member.userId === MOCK_USER,
    );
  const events = async () =>
    (await audit.listAuditEvents({ organizationId })).events;
  return { members, self, events };
}

test("an admin keeps their own admin role without an audit event", async () => {
  const { members, self, events } = connectToMock();
  const current = await self();
  expect(current?.role).toBe(Role.ADMIN);
  const before = await events();

  const response = await members.updateMemberRole({
    organizationId,
    userId: MOCK_USER,
    role: Role.ADMIN,
  });

  expect(response.member).toEqual(current);
  expect(await events()).toEqual(before);
});

test("an admin demotes themselves and loses member management", async () => {
  const { members, self, events } = connectToMock();
  const { invitation } = await members.createInvitation({
    organizationId,
    role: Role.MEMBER,
  });
  const before = await events();
  const added = async (action: AuditAction) => {
    const known = new Set(before.map((event) => event.auditEventId));
    return (await events()).filter(
      (event) => !known.has(event.auditEventId) && event.action === action,
    );
  };

  const response = await members.updateMemberRole({
    organizationId,
    userId: MOCK_USER,
    role: Role.MEMBER,
  });

  expect(response.member?.role).toBe(Role.MEMBER);
  expect(await self()).toEqual(response.member);
  expect(await added(AuditAction.MEMBER_ROLE_CHANGED)).toMatchObject([
    {
      actorUserId: MOCK_USER,
      targetKind: AuditTargetKind.MEMBERSHIP,
      subjectUserId: MOCK_USER,
    },
  ]);
  expect(await added(AuditAction.INVITATION_REVOKED)).toMatchObject([
    { actorUserId: MOCK_USER, targetId: invitation!.invitationId },
  ]);

  const after = await events();
  await expect(
    members.updateMemberRole({
      organizationId,
      userId: MOCK_USER,
      role: Role.ADMIN,
    }),
  ).rejects.toMatchObject({ code: Code.PermissionDenied });
  await expect(
    members.listInvitations({ organizationId }),
  ).rejects.toMatchObject({ code: Code.PermissionDenied });
  await expect(
    members.createInvitation({ organizationId, role: Role.MEMBER }),
  ).rejects.toMatchObject({ code: Code.PermissionDenied });
  expect((await self())?.role).toBe(Role.MEMBER);
  expect(await events()).toEqual(after);
});

test("an admin cannot change the owner's role", async () => {
  const { members, events } = connectToMock();
  const roster = await members.listMembers({ organizationId });
  const owner = roster.members.find((member) => member.role === Role.OWNER);
  const before = await events();

  await expect(
    members.updateMemberRole({
      organizationId,
      userId: owner!.userId,
      role: Role.MEMBER,
    }),
  ).rejects.toMatchObject({ code: Code.PermissionDenied });

  expect(await members.listMembers({ organizationId })).toEqual(roster);
  expect(await events()).toEqual(before);
});
