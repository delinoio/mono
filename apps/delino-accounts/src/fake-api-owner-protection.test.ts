// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  BillingAccountRole,
  BillingAccountService,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  ACCOUNT_ID,
  ADMIN,
  createFakeApi,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";

const rejection = async (promise: Promise<unknown>) => {
  try {
    await promise;
  } catch (error) {
    return ConnectError.from(error);
  }
  throw new Error("the call did not fail");
};

function setup(caller: string) {
  const api = createFakeApi();
  api.userId = caller;
  const client = createClient(BillingAccountService, api.transport);
  const members = () => api.accounts.get(ACCOUNT_ID)!.members;
  const roleOf = (userId: string) =>
    members().find((m) => m.userId === userId)?.role;
  const listMemberRoles = async () => {
    const { members } = await client.listMembers({
      billingAccountId: ACCOUNT_ID,
    });
    return members.map(({ userId, role }) => ({ userId, role }));
  };
  return { api, client, members, roleOf, listMemberRoles };
}

describe("fake owner protection", () => {
  test("rejects an admin changing the owner's role and keeps the role", async () => {
    const { client, roleOf } = setup(ADMIN);

    const error = await rejection(
      client.updateMemberRole({
        billingAccountId: ACCOUNT_ID,
        userId: OWNER,
        role: BillingAccountRole.VIEWER,
      }),
    );

    expect(error.code).toBe(Code.FailedPrecondition);
    expect(roleOf(OWNER)).toBe(BillingAccountRole.OWNER);
  });

  test("rejects an admin removing the owner and keeps the membership", async () => {
    const { client, roleOf } = setup(ADMIN);

    const error = await rejection(
      client.removeMember({ billingAccountId: ACCOUNT_ID, userId: OWNER }),
    );

    expect(error.code).toBe(Code.FailedPrecondition);
    expect(roleOf(OWNER)).toBe(BillingAccountRole.OWNER);
  });

  test("rejects the owner removing itself", async () => {
    const { client, roleOf } = setup(OWNER);

    const error = await rejection(
      client.removeMember({ billingAccountId: ACCOUNT_ID, userId: OWNER }),
    );

    expect(error.code).toBe(Code.FailedPrecondition);
    expect(roleOf(OWNER)).toBe(BillingAccountRole.OWNER);
  });

  test("rejects a transfer to the current owner and preserves membership", async () => {
    const { client, listMemberRoles } = setup(OWNER);
    const before = await listMemberRoles();

    const error = await rejection(
      client.transferOwnership({ billingAccountId: ACCOUNT_ID, userId: OWNER }),
    );

    expect(error.code).toBe(Code.InvalidArgument);
    expect(error.rawMessage).toBe("user_id must name another member");
    const after = await listMemberRoles();
    expect(after).toEqual(before);
    expect(
      after.filter(({ role }) => role === BillingAccountRole.OWNER),
    ).toEqual([{ userId: OWNER, role: BillingAccountRole.OWNER }]);
  });

  test.each([
    { name: "admin", caller: ADMIN },
    { name: "viewer", caller: VIEWER },
  ])(
    "validates a self-target before the owner role for a $name",
    async ({ caller }) => {
      const { client, listMemberRoles } = setup(caller);
      const before = await listMemberRoles();

      const error = await rejection(
        client.transferOwnership({
          billingAccountId: ACCOUNT_ID,
          userId: caller,
        }),
      );

      expect(error.code).toBe(Code.InvalidArgument);
      expect(error.rawMessage).toBe("user_id must name another member");
      expect(await listMemberRoles()).toEqual(before);
    },
  );

  test.each([
    { name: "admin", caller: ADMIN, target: OWNER },
    { name: "viewer", caller: VIEWER, target: ADMIN },
    {
      name: "admin naming an unknown member",
      caller: ADMIN,
      target: "user-missing",
    },
  ])(
    "denies a nonowner transfer to another member for a $name",
    async ({ caller, target }) => {
      const { client, listMemberRoles } = setup(caller);
      const before = await listMemberRoles();

      const error = await rejection(
        client.transferOwnership({
          billingAccountId: ACCOUNT_ID,
          userId: target,
        }),
      );

      expect(error.code).toBe(Code.PermissionDenied);
      expect(await listMemberRoles()).toEqual(before);
    },
  );

  test("rejects a transfer to an unknown member and preserves membership", async () => {
    const { client, listMemberRoles } = setup(OWNER);
    const before = await listMemberRoles();

    const error = await rejection(
      client.transferOwnership({
        billingAccountId: ACCOUNT_ID,
        userId: "user-missing",
      }),
    );

    expect(error.code).toBe(Code.NotFound);
    expect(await listMemberRoles()).toEqual(before);
  });

  test("protects the new owner after a transfer and releases the former one", async () => {
    const { api, client, roleOf } = setup(OWNER);
    await client.transferOwnership({
      billingAccountId: ACCOUNT_ID,
      userId: ADMIN,
    });
    expect(roleOf(ADMIN)).toBe(BillingAccountRole.OWNER);
    expect(roleOf(OWNER)).toBe(BillingAccountRole.ADMIN);

    // The former owner is now an ordinary admin, so it cannot touch the new
    // owner, while the new owner can change the former owner.
    const update = await rejection(
      client.updateMemberRole({
        billingAccountId: ACCOUNT_ID,
        userId: ADMIN,
        role: BillingAccountRole.VIEWER,
      }),
    );
    const remove = await rejection(
      client.removeMember({ billingAccountId: ACCOUNT_ID, userId: ADMIN }),
    );
    expect(update.code).toBe(Code.FailedPrecondition);
    expect(remove.code).toBe(Code.FailedPrecondition);
    expect(roleOf(ADMIN)).toBe(BillingAccountRole.OWNER);

    api.userId = ADMIN;
    const updated = await client.updateMemberRole({
      billingAccountId: ACCOUNT_ID,
      userId: OWNER,
      role: BillingAccountRole.VIEWER,
    });
    expect(updated.member?.role).toBe(BillingAccountRole.VIEWER);
    await client.removeMember({ billingAccountId: ACCOUNT_ID, userId: OWNER });
    expect(roleOf(OWNER)).toBeUndefined();
  });

  test("still lets an admin change and remove non-owner members", async () => {
    const { client, roleOf } = setup(ADMIN);

    const promoted = await client.updateMemberRole({
      billingAccountId: ACCOUNT_ID,
      userId: VIEWER,
      role: BillingAccountRole.ADMIN,
    });
    expect(promoted.member?.role).toBe(BillingAccountRole.ADMIN);

    await client.removeMember({ billingAccountId: ACCOUNT_ID, userId: VIEWER });
    expect(roleOf(VIEWER)).toBeUndefined();
  });

  test("keeps PermissionDenied for a viewer removing the owner", async () => {
    const { client, roleOf } = setup(VIEWER);

    const error = await rejection(
      client.removeMember({ billingAccountId: ACCOUNT_ID, userId: OWNER }),
    );

    expect(error.code).toBe(Code.PermissionDenied);
    expect(roleOf(OWNER)).toBe(BillingAccountRole.OWNER);
  });

  test("returns NotFound for a missing member like the production service", async () => {
    const { client } = setup(ADMIN);

    const error = await rejection(
      client.removeMember({
        billingAccountId: ACCOUNT_ID,
        userId: "user-missing",
      }),
    );

    expect(error.code).toBe(Code.NotFound);
  });

  test.each([
    ["OWNER", BillingAccountRole.OWNER],
    ["UNSPECIFIED", BillingAccountRole.UNSPECIFIED],
    ["an unsupported value", 99 as BillingAccountRole],
  ])(
    "rejects granting %s through updateMemberRole and keeps every role",
    async (_name, role) => {
      const { client, listMemberRoles } = setup(OWNER);
      const before = await listMemberRoles();

      const error = await rejection(
        client.updateMemberRole({
          billingAccountId: ACCOUNT_ID,
          userId: VIEWER,
          role,
        }),
      );

      expect(error.code).toBe(Code.InvalidArgument);
      expect(error.rawMessage).toBe("role must be ADMIN or VIEWER");
      expect(await listMemberRoles()).toEqual(before);
    },
  );

  test.each([
    ["OWNER", BillingAccountRole.OWNER],
    ["UNSPECIFIED", BillingAccountRole.UNSPECIFIED],
    ["an unsupported value", 99 as BillingAccountRole],
  ])(
    "rejects an invitation granting %s and creates no invitation",
    async (_name, role) => {
      const { api, client } = setup(OWNER);
      const before = api.accounts.get(ACCOUNT_ID)!.invitations.length;

      const error = await rejection(
        client.createInvitation({
          billingAccountId: ACCOUNT_ID,
          email: "new-owner@example.com",
          role,
        }),
      );

      expect(error.code).toBe(Code.InvalidArgument);
      expect(error.rawMessage).toBe("role must be ADMIN or VIEWER");
      expect(api.accounts.get(ACCOUNT_ID)!.invitations.length).toBe(before);
    },
  );

  test("still grants ADMIN and VIEWER through invitations", async () => {
    const { client } = setup(OWNER);

    for (const role of [BillingAccountRole.ADMIN, BillingAccountRole.VIEWER]) {
      // A repeat address is rejected while pending, so use one per role.
      const { invitation } = await client.createInvitation({
        billingAccountId: ACCOUNT_ID,
        email: `invitee-${BillingAccountRole[role].toLowerCase()}@example.com`,
        role,
      });
      expect(invitation?.role).toBe(role);
    }
  });
});
