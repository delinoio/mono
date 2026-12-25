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
  OUTSIDER,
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
  const invitations = () =>
    api.accounts
      .get(ACCOUNT_ID)!
      .invitations.map(({ invitationId, email, role }) => ({
        invitationId,
        email,
        role,
      }));
  const invite = (role: BillingAccountRole) =>
    client.createInvitation({
      billingAccountId: ACCOUNT_ID,
      email: "new@example.com",
      role,
    });
  return { invitations, invite };
}

const UNGRANTABLE_ROLES = [
  { roleName: "OWNER", role: BillingAccountRole.OWNER },
  { roleName: "UNSPECIFIED", role: BillingAccountRole.UNSPECIFIED },
  { roleName: "an unsupported value", role: 99 as BillingAccountRole },
];

describe("fake CreateInvitation validation order", () => {
  // Like the production service, the fake validates the requested role before
  // it checks the membership and the role of the caller.
  describe.each([
    { callerName: "viewer", caller: VIEWER },
    { callerName: "non-member", caller: OUTSIDER },
    { callerName: "admin", caller: ADMIN },
    { callerName: "owner", caller: OWNER },
  ])("for a caller: $callerName", ({ caller }) => {
    test.each(UNGRANTABLE_ROLES)(
      "rejects $roleName as an invalid argument and creates no invitation",
      async ({ role }) => {
        const { invitations, invite } = setup(caller);
        const before = invitations();

        const error = await rejection(invite(role));

        expect(error.code).toBe(Code.InvalidArgument);
        expect(error.rawMessage).toBe("role must be ADMIN or VIEWER");
        expect(invitations()).toEqual(before);
      },
    );
  });

  test.each([
    { callerName: "viewer", caller: VIEWER, code: Code.PermissionDenied },
    { callerName: "non-member", caller: OUTSIDER, code: Code.NotFound },
  ])(
    "keeps the access error of a $callerName for a grantable role",
    async ({ caller, code }) => {
      for (const role of [
        BillingAccountRole.ADMIN,
        BillingAccountRole.VIEWER,
      ]) {
        const { invitations, invite } = setup(caller);
        const before = invitations();

        const error = await rejection(invite(role));

        expect(error.code).toBe(code);
        expect(invitations()).toEqual(before);
      }
    },
  );
});

describe("fake UpdateMemberRole validation order", () => {
  function setupUpdate(caller: string) {
    const api = createFakeApi();
    api.userId = caller;
    const client = createClient(BillingAccountService, api.transport);
    const roles = () =>
      api.accounts
        .get(ACCOUNT_ID)!
        .members.map(({ userId, role }) => ({ userId, role }));
    const update = (role: BillingAccountRole) =>
      client.updateMemberRole({
        billingAccountId: ACCOUNT_ID,
        userId: VIEWER,
        role,
      });
    return { roles, update };
  }

  // Like the production service, the fake validates the requested role before
  // it checks the membership and the role of the caller.
  describe.each([
    { callerName: "viewer", caller: VIEWER },
    { callerName: "non-member", caller: OUTSIDER },
    { callerName: "admin", caller: ADMIN },
    { callerName: "owner", caller: OWNER },
  ])("for a caller: $callerName", ({ caller }) => {
    test.each(UNGRANTABLE_ROLES)(
      "rejects $roleName as an invalid argument and changes no role",
      async ({ role }) => {
        const { roles, update } = setupUpdate(caller);
        const before = roles();

        const error = await rejection(update(role));

        expect(error.code).toBe(Code.InvalidArgument);
        expect(error.rawMessage).toBe("role must be ADMIN or VIEWER");
        expect(roles()).toEqual(before);
      },
    );
  });

  test.each([
    { callerName: "viewer", caller: VIEWER, code: Code.PermissionDenied },
    { callerName: "non-member", caller: OUTSIDER, code: Code.NotFound },
  ])(
    "keeps the access error of a $callerName for a grantable role",
    async ({ caller, code }) => {
      for (const role of [
        BillingAccountRole.ADMIN,
        BillingAccountRole.VIEWER,
      ]) {
        const { roles, update } = setupUpdate(caller);
        const before = roles();

        const error = await rejection(update(role));

        expect(error.code).toBe(code);
        expect(roles()).toEqual(before);
      }
    },
  );

  test("still lets an admin grant a grantable role", async () => {
    const { roles, update } = setupUpdate(ADMIN);

    const response = await update(BillingAccountRole.ADMIN);

    expect(response.member?.role).toBe(BillingAccountRole.ADMIN);
    expect(roles()).toContainEqual({
      userId: VIEWER,
      role: BillingAccountRole.ADMIN,
    });
  });
});
