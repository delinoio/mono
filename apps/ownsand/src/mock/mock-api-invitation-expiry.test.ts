// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  type Interceptor,
} from "@connectrpc/connect";
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { InvitationState, Role } from "@delino/ownsand-protos/v1/common_pb";
import {
  type CreateInvitationResponse,
  type Invitation,
  MemberService,
} from "@delino/ownsand-protos/v1/member_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import * as connectActual from "@connectrpc/connect" with {
  rstest: "importActual",
};
import {
  createMockTransport,
  createMockTransportFactory,
  MOCK_IDS,
  MOCK_INVITATION_SECRET,
} from "./mock-api.ts";

// The mock keeps every invitation it creates as one object in its store and
// returns that same object from CreateInvitation. A client receives only a
// decoded copy, so the public API cannot show a stored state that no list or
// accept call reveals. This partial mock of the Connect module wraps
// createRouterTransport with a read-only server interceptor that remembers the
// stored object of each CreateInvitation response. A test reads its `state` to
// check what the mock stored, for example that cleanup keeps ACCEPTED.
// Scope: this file only (Rstest mocks are per test file). Remove it when the
// mock exposes its stored invitations to tests directly.
const storedInvitations = rs.hoisted(() => new Map<string, Invitation>());

rs.mock("@connectrpc/connect", () => {
  const actual = connectActual;
  const observeCreatedInvitations: Interceptor = (next) => async (req) => {
    const res = await next(req);
    if (req.method.name === "CreateInvitation" && !res.stream) {
      const { invitation } = res.message as CreateInvitationResponse;
      if (invitation !== undefined) {
        storedInvitations.set(invitation.invitationId, invitation);
      }
    }
    return res;
  };
  return {
    ...actual,
    createRouterTransport: (
      ...[routes, options]: Parameters<typeof actual.createRouterTransport>
    ) =>
      actual.createRouterTransport(routes, {
        ...options,
        router: {
          ...options?.router,
          interceptors: [
            ...(options?.router?.interceptors ?? []),
            observeCreatedInvitations,
          ],
        },
      }),
  };
});

const T0 = Date.UTC(2026, 0, 1, 12, 0, 0);
/** The seeded Contoso invitation expires 24 hours after the transport starts. */
const SEEDED_TTL_MS = 24 * 3600 * 1000;
/** An invitation that an administrator creates expires after 7 days. */
const CREATED_TTL_MS = 7 * 24 * 3600 * 1000;

async function codeOf(call: Promise<unknown>) {
  const error = await call.then(
    () => undefined,
    (e: unknown) => e,
  );
  expect(error).toBeInstanceOf(ConnectError);
  return (error as ConnectError).code;
}

describe("mock invitation expiry", () => {
  afterEach(() => {
    rs.useRealTimers();
  });

  const start = () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(T0);
    storedInvitations.clear();
    const transportFor = createMockTransportFactory();
    const transport = transportFor();
    return {
      members: createClient(MemberService, transport),
      organizations: createClient(OrganizationService, transport),
      transportFor,
    };
  };

  test("an unexpired seeded invitation still joins with the invited role", async () => {
    const { members } = start();
    rs.setSystemTime(T0 + SEEDED_TTL_MS - 1);
    const res = await members.acceptInvitation({
      invitationSecret: MOCK_INVITATION_SECRET,
    });
    expect(res.member?.role).toBe(Role.MEMBER);
    expect(res.organization?.organizationId).toBe(MOCK_IDS.contoso);
  });

  test("an invitation at and after its expiry is not found and nothing changes", async () => {
    const { members, organizations } = start();
    const orgIds = async () =>
      (await organizations.listOrganizations({})).organizations.map(
        (o) => o.organizationId,
      );
    const before = await orgIds();
    expect(before).not.toContain(MOCK_IDS.contoso);

    rs.setSystemTime(T0 + SEEDED_TTL_MS);
    const atExpiry = await members
      .acceptInvitation({ invitationSecret: MOCK_INVITATION_SECRET })
      .catch((e: unknown) => e);
    rs.setSystemTime(T0 + SEEDED_TTL_MS + 1);
    const afterExpiry = await codeOf(
      members.acceptInvitation({ invitationSecret: MOCK_INVITATION_SECRET }),
    );
    const unknown = await members
      .acceptInvitation({ invitationSecret: "osi_unknown_secret" })
      .catch((e: unknown) => e);

    expect(atExpiry).toBeInstanceOf(ConnectError);
    expect((atExpiry as ConnectError).code).toBe(Code.NotFound);
    expect(afterExpiry).toBe(Code.NotFound);
    // The message matches an unknown secret, so an expired link reveals nothing.
    expect((atExpiry as ConnectError).rawMessage).toBe(
      (unknown as ConnectError).rawMessage,
    );
    expect(await orgIds()).toEqual(before);

    // The rejection did not change the invitation: it joins when the clock
    // is before the expiry again.
    rs.setSystemTime(T0 + SEEDED_TTL_MS - 1);
    const res = await members.acceptInvitation({
      invitationSecret: MOCK_INVITATION_SECRET,
    });
    expect(res.member?.role).toBe(Role.MEMBER);
  });

  test("derives create and expire time from one clock read even when the clock advances", async () => {
    const { members } = start();
    // Every clock read is 1 ms later than the one before, like a clock that
    // moves between two reads inside one call.
    let tick = T0;
    const spy = rs.spyOn(Date, "now").mockImplementation(() => (tick += 1));
    try {
      const { invitation } = await members.createInvitation({
        organizationId: MOCK_IDS.acme,
        role: Role.MEMBER,
      });
      expect(invitation?.createTime).toBeDefined();
      expect(invitation?.expireTime).toBeDefined();
      const ms = (t: { seconds: bigint; nanos: number }) =>
        Number(t.seconds) * 1000 + t.nanos / 1e6;
      expect(ms(invitation!.expireTime!) - ms(invitation!.createTime!)).toBe(
        CREATED_TTL_MS,
      );
    } finally {
      spy.mockRestore();
    }
  });

  test("lists a pending invitation only before expiry and keeps the record", async () => {
    const { members } = start();
    const organizationId = MOCK_IDS.acme;
    const { invitation, invitationSecret } = await members.createInvitation({
      organizationId,
      role: Role.MEMBER,
    });
    const listInvitations = async () =>
      (await members.listInvitations({ organizationId })).invitations;
    const before = await members.listMembers({ organizationId });

    // The caller owns the organization, so a valid invitation conflicts.
    const expiry = T0 + CREATED_TTL_MS;
    rs.setSystemTime(expiry - 1);
    expect(await listInvitations()).toEqual([invitation]);
    expect(invitation?.state).toBe(InvitationState.PENDING);
    expect(await codeOf(members.acceptInvitation({ invitationSecret }))).toBe(
      Code.AlreadyExists,
    );

    rs.setSystemTime(expiry);
    expect(await listInvitations()).toEqual([]);
    expect(await codeOf(members.acceptInvitation({ invitationSecret }))).toBe(
      Code.NotFound,
    );

    rs.setSystemTime(expiry + 1);
    expect(await listInvitations()).toEqual([]);
    expect(await members.listMembers({ organizationId })).toEqual(before);

    rs.setSystemTime(expiry - 1);
    expect(await listInvitations()).toEqual([invitation]);
  });

  test("revokes a pending invitation just before expiry and rejects a repeat", async () => {
    const { members } = start();
    const organizationId = MOCK_IDS.acme;
    const existing = await members.listInvitations({ organizationId });
    expect(existing.invitations).toHaveLength(1);
    const { invitation, invitationSecret } = await members.createInvitation({
      organizationId,
      role: Role.MEMBER,
    });
    const request = { organizationId, invitationId: invitation!.invitationId };
    rs.setSystemTime(T0 + CREATED_TTL_MS - 1);
    const revoked = await members.revokeInvitation(request);
    expect(revoked.invitation).toEqual({
      ...invitation,
      state: InvitationState.REVOKED,
    });

    const memberships = await members.listMembers({ organizationId });
    await expect(members.revokeInvitation(request)).rejects.toMatchObject({
      code: Code.FailedPrecondition,
      rawMessage: "only a pending invitation can be revoked",
    });
    // The seeded invitation has expired by this point. Rewind to check that
    // the revoked invitation stays hidden while the other one is still pending.
    rs.setSystemTime(T0);
    expect(await members.listInvitations({ organizationId })).toEqual(existing);
    expect(await members.listMembers({ organizationId })).toEqual(memberships);
    expect(await codeOf(members.acceptInvitation({ invitationSecret }))).toBe(
      Code.NotFound,
    );
  });

  test.each([0, 1])(
    "rejects revocation at expiry plus %i ms",
    async (offset) => {
      const { members } = start();
      const organizationId = MOCK_IDS.acme;
      const { invitation } = await members.createInvitation({
        organizationId,
        role: Role.MEMBER,
      });
      const memberships = await members.listMembers({ organizationId });
      const expiry = T0 + CREATED_TTL_MS;
      rs.setSystemTime(expiry + offset);
      await expect(
        members.revokeInvitation({
          organizationId,
          invitationId: invitation!.invitationId,
        }),
      ).rejects.toMatchObject({
        code: Code.FailedPrecondition,
        rawMessage: "only a pending invitation can be revoked",
      });
      expect(await members.listMembers({ organizationId })).toEqual(
        memberships,
      );

      rs.setSystemTime(expiry - 1);
      const { invitations } = await members.listInvitations({ organizationId });
      expect(invitations).toEqual([invitation]);
      expect(invitations[0]?.state).toBe(InvitationState.PENDING);
    },
  );

  test("rejects revocation of an accepted invitation and preserves the new membership", async () => {
    const userId = "fixture-invitee";
    const { members, transportFor } = start();
    const invitee = createClient(MemberService, transportFor(userId));
    const organizationId = MOCK_IDS.acme;
    const { invitation, invitationSecret } = await members.createInvitation({
      organizationId,
      role: Role.ADMIN,
    });
    const accepted = await invitee.acceptInvitation({ invitationSecret });
    expect(accepted.member).toMatchObject({ userId, role: Role.ADMIN });
    const memberships = await members.listMembers({ organizationId });
    // Guard the roster-equality check below: it only proves the membership is
    // preserved when the accepted invitee is actually persisted in the roster.
    expect(memberships.members).toContainEqual(
      expect.objectContaining({ userId, role: Role.ADMIN }),
    );

    await expect(
      members.revokeInvitation({
        organizationId,
        invitationId: invitation!.invitationId,
      }),
    ).rejects.toMatchObject({
      code: Code.FailedPrecondition,
      rawMessage: "only a pending invitation can be revoked",
    });
    expect(await members.listMembers({ organizationId })).toEqual(memberships);
  });

  test.each(["demotion", "removal", "self-leave"] as const)(
    "revokes only live invitations from the creator on %s",
    async (transition) => {
      const { members: owner, transportFor } = start();
      const userId = "user-admin-jun";
      const creator = createClient(MemberService, transportFor(userId));
      const invitee = createClient(
        MemberService,
        transportFor("fixture-invitee"),
      );
      const organizationId = MOCK_IDS.acme;
      const invitationRequest = { organizationId, role: Role.MEMBER };
      const memberRequest = { organizationId, userId };
      const expired = await creator.createInvitation(invitationRequest);

      rs.setSystemTime(T0 + 1);
      const live = await creator.createInvitation(invitationRequest);
      const used = await creator.createInvitation(invitationRequest);
      const revoked = await creator.createInvitation(invitationRequest);
      const control = await owner.createInvitation(invitationRequest);
      // The stored object of the `used` invitation, as the mock keeps it.
      const stored = storedInvitations.get(used.invitation!.invitationId);
      expect(stored).toBeDefined();
      expect(stored!.state).toBe(InvitationState.PENDING);
      await invitee.acceptInvitation({
        invitationSecret: used.invitationSecret,
      });
      expect(stored!.state).toBe(InvitationState.ACCEPTED);
      await owner.revokeInvitation({
        organizationId,
        invitationId: revoked.invitation!.invitationId,
      });

      rs.setSystemTime(T0 + CREATED_TTL_MS);
      const list = async () =>
        (await owner.listInvitations({ organizationId })).invitations.map(
          ({ invitationId }) => invitationId,
        );
      expect(await list()).toEqual([
        live.invitation?.invitationId,
        control.invitation?.invitationId,
      ]);

      if (transition === "demotion") {
        await owner.updateMemberRole({ ...memberRequest, role: Role.MEMBER });
      } else if (transition === "removal") {
        await owner.removeMember(memberRequest);
      } else {
        await creator.removeMember(memberRequest);
      }
      expect(await list()).toEqual([control.invitation?.invitationId]);
      // Cleanup keeps an accepted invitation accepted, even when the creator
      // leaves before its expiry.
      expect(stored!.state).toBe(InvitationState.ACCEPTED);

      rs.setSystemTime(T0 + CREATED_TTL_MS - 1);
      expect(await list()).toEqual([
        expired.invitation?.invitationId,
        control.invitation?.invitationId,
      ]);
      const newcomer = createClient(MemberService, transportFor("newcomer"));
      for (const invite of [live, used, revoked]) {
        expect(
          await codeOf(
            newcomer.acceptInvitation({
              invitationSecret: invite.invitationSecret,
            }),
          ),
        ).toBe(Code.NotFound);
      }
      const accepted = await newcomer.acceptInvitation({
        invitationSecret: control.invitationSecret,
      });
      expect(accepted.member?.role).toBe(Role.MEMBER);
    },
  );

  test("checks access before looking up the invitation ID", async () => {
    const { members } = start();
    const member = createClient(
      MemberService,
      createMockTransport({ userId: "user-member-ada" }),
    );
    const request = {
      organizationId: MOCK_IDS.acme,
      invitationId: "0193a000-0000-7000-8000-0000000000ff",
    };

    await expect(members.revokeInvitation(request)).rejects.toMatchObject({
      code: Code.NotFound,
      rawMessage: "invitation not found",
    });
    expect(await codeOf(member.revokeInvitation(request))).toBe(
      Code.PermissionDenied,
    );
    expect(
      await codeOf(
        members.revokeInvitation({
          ...request,
          organizationId: MOCK_IDS.contoso,
        }),
      ),
    ).toBe(Code.NotFound);
  });

  test("requires organization membership and an owner or admin role to list invitations", async () => {
    const { members } = start();
    expect(
      await codeOf(
        members.listInvitations({ organizationId: MOCK_IDS.contoso }),
      ),
    ).toBe(Code.NotFound);
    expect(
      await codeOf(
        members.listInvitations({ organizationId: MOCK_IDS.northwind }),
      ),
    ).toBe(Code.PermissionDenied);

    const admin = createClient(
      MemberService,
      createMockTransport({ userId: "user-admin-jun" }),
    );
    const { invitations } = await admin.listInvitations({
      organizationId: MOCK_IDS.acme,
    });
    expect(invitations).toHaveLength(1);
  });
});
