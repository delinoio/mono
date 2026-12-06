// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { BillingService } from "@delino/ownsand-protos/v1/billing_pb";
import { Role } from "@delino/ownsand-protos/v1/common_pb";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock-api.ts";

const organizationId = MOCK_IDS.acme;

async function errorOf(call: Promise<unknown>) {
  const error = await call.then(
    () => undefined,
    (e: unknown) => e,
  );
  expect(error).toBeInstanceOf(ConnectError);
  return error as ConnectError;
}

const clients = () => {
  const transport = createMockTransport();
  return {
    organizations: createClient(OrganizationService, transport),
    members: createClient(MemberService, transport),
    billing: createClient(BillingService, transport),
  };
};

type Clients = ReturnType<typeof clients>;

async function snapshot({ members, billing }: Clients) {
  return {
    roster: (await members.listMembers({ organizationId })).members.map((m) => [
      m.userId,
      m.role,
    ]),
    billing: await billing.getBillingStatus({ organizationId }),
  };
}

const mutations: Record<
  string,
  (c: Clients, userId: string) => Promise<unknown>
> = {
  TransferOwnership: (c, userId) =>
    c.organizations.transferOwnership({ organizationId, userId }),
  UpdateMemberRole: (c, userId) =>
    c.members.updateMemberRole({ organizationId, userId, role: Role.MEMBER }),
  RemoveMember: (c, userId) =>
    c.members.removeMember({ organizationId, userId }),
};

describe("mock member mutation target user_id", () => {
  for (const [name, call] of Object.entries(mutations)) {
    describe(name, () => {
      test("rejects an empty target before any lookup and changes nothing", async () => {
        const c = clients();
        const before = await snapshot(c);
        const error = await errorOf(call(c, ""));
        expect(error.code).toBe(Code.InvalidArgument);
        expect(error.rawMessage).toBe("invalid user_id: is required");
        expect(await snapshot(c)).toEqual(before);
      });

      test("rejects a target with a NUL byte and changes nothing", async () => {
        const c = clients();
        const before = await snapshot(c);
        for (const userId of ["\u0000", "user\u0000x", `${MOCK_USER}\u0000`]) {
          const error = await errorOf(call(c, userId));
          expect(error.code).toBe(Code.InvalidArgument);
          expect(error.rawMessage).toBe(
            "invalid user_id: must not contain a NUL byte",
          );
        }
        expect(await snapshot(c)).toEqual(before);
      });

      test("keeps absent well-formed targets not found", async () => {
        const c = clients();
        const before = await snapshot(c);
        for (const userId of ["user-absent", "user\u0001x"]) {
          const error = await errorOf(call(c, userId));
          expect(error.code).toBe(Code.NotFound);
          expect(error.rawMessage).toBe("member not found");
        }
        expect(await snapshot(c)).toEqual(before);
      });
    });
  }

  test("still authorizes the caller before validating the target", async () => {
    const transport = createMockTransport({ userId: "user-admin-jun" });
    const organizations = createClient(OrganizationService, transport);
    const error = await errorOf(
      organizations.transferOwnership({ organizationId, userId: "" }),
    );
    expect(error.code).toBe(Code.PermissionDenied);
  });

  test("still validates the role before the target", async () => {
    const { members } = clients();
    const error = await errorOf(
      members.updateMemberRole({
        organizationId,
        userId: "",
        role: Role.OWNER,
      }),
    );
    expect(error.code).toBe(Code.InvalidArgument);
    expect(error.rawMessage).toContain("invalid role");
  });

  test("eligible targets behave as before", async () => {
    const c = clients();
    const roster = (await c.members.listMembers({ organizationId })).members;
    const admin = roster.find((m) => m.role === Role.ADMIN);
    expect(admin).toBeDefined();
    const updated = await c.members.updateMemberRole({
      organizationId,
      userId: admin?.userId ?? "",
      role: Role.MEMBER,
    });
    expect(updated.member?.role).toBe(Role.MEMBER);
    await c.members.removeMember({
      organizationId,
      userId: admin?.userId ?? "",
    });
    await c.organizations.transferOwnership({
      organizationId,
      userId: roster.find((m) => m.role === Role.MEMBER)?.userId ?? "",
    });
  });
});
