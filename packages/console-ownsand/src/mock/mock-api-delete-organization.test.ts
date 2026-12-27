// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

function clients(userId?: string) {
  const transport = createMockTransport(userId ? { userId } : {});
  return {
    organizations: createClient(OrganizationService, transport),
  };
}

describe("mock organization deletion by spelling", () => {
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
});
