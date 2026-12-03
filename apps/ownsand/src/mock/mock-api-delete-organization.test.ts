// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

function clients(userId?: string) {
  const transport = createMockTransport(userId ? { userId } : {});
  return {
    organizations: createClient(OrganizationService, transport),
    members: createClient(MemberService, transport),
  };
}

describe("mock organization deletion by spelling", () => {
  test.each([
    ["lowercase", MOCK_IDS.acme],
    ["uppercase", MOCK_IDS.acme.toUpperCase()],
  ])(
    "an owner deleting with the %s ID removes the organization",
    async (_label, id) => {
      const { organizations, members } = clients();
      await organizations.deleteOrganization({ organizationId: id });
      const { organizations: remaining } =
        await organizations.listOrganizations({});
      expect(remaining.map((o) => o.organizationId)).toEqual([
        MOCK_IDS.northwind,
      ]);
      for (const spelling of [MOCK_IDS.acme, MOCK_IDS.acme.toUpperCase()]) {
        await expect(
          organizations.getOrganization({ organizationId: spelling }),
        ).rejects.toMatchObject({ code: Code.NotFound });
        await expect(
          members.listMembers({ organizationId: spelling }),
        ).rejects.toMatchObject({ code: Code.NotFound });
      }
    },
  );

  test("a non-owner is denied and the organization stays", async () => {
    const { organizations } = clients("user-admin-jun");
    await expect(
      organizations.deleteOrganization({
        organizationId: MOCK_IDS.acme.toUpperCase(),
      }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
    await expect(
      organizations.getOrganization({ organizationId: MOCK_IDS.acme }),
    ).resolves.toBeDefined();
  });

  test("an unknown organization is not found", async () => {
    const { organizations } = clients();
    await expect(
      organizations.deleteOrganization({
        organizationId: "0193a000-0000-7000-8000-0000000000ff",
      }),
    ).rejects.toMatchObject({ code: Code.NotFound });
  });
});
