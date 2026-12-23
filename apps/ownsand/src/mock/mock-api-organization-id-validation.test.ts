// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import { BillingService } from "@delino/ownsand-protos/v1/billing_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

const malformed = [
  ["empty", "", "invalid organization_id: is required"],
  [
    "not a UUID",
    "not-a-uuid",
    "invalid organization_id: must be a canonical UUID v7",
  ],
  [
    "a UUID v4",
    "3f2b6c1e-9a4d-4c7e-8b21-5d0f6a7e9c10",
    "invalid organization_id: must be a canonical UUID v7",
  ],
] as const;
const unknownId = "0193a000-0000-7000-8000-00000000ffff";
const notFound = {
  code: Code.NotFound,
  rawMessage: "organization not found",
};

// One call for each organization-scoped RPC of the mock. The control plane
// validates organization_id before it authorizes the caller, so the other
// fields of these requests are never read for a malformed ID.
function organizationCalls(organizationId: string) {
  const transport = createMockTransport();
  const organizations = createClient(OrganizationService, transport);
  const members = createClient(MemberService, transport);
  const devices = createClient(DeviceService, transport);
  const apiKeys = createClient(ApiKeyService, transport);
  const sandboxes = createClient(SandboxService, transport);
  const snapshots = createClient(SnapshotService, transport);
  const billing = createClient(BillingService, transport);
  const request = { organizationId };
  return {
    getOrganization: () => organizations.getOrganization(request),
    deleteOrganization: () => organizations.deleteOrganization(request),
    transferOwnership: () => organizations.transferOwnership(request),
    createInvitation: () => members.createInvitation(request),
    listInvitations: () => members.listInvitations(request),
    revokeInvitation: () => members.revokeInvitation(request),
    listMembers: () => members.listMembers(request),
    updateMemberRole: () => members.updateMemberRole(request),
    removeMember: () => members.removeMember(request),
    createEnrollmentToken: () => devices.createEnrollmentToken(request),
    listEnrollmentTokens: () => devices.listEnrollmentTokens(request),
    revokeEnrollmentToken: () => devices.revokeEnrollmentToken(request),
    listDevices: () => devices.listDevices(request),
    getDevice: () => devices.getDevice(request),
    updateDeviceLimits: () => devices.updateDeviceLimits(request),
    replaceDeviceLimits: () => devices.replaceDeviceLimits(request),
    removeDevice: () => devices.removeDevice(request),
    getAgentVersionPolicy: () => devices.getAgentVersionPolicy(request),
    updateAgentVersionPolicy: () => devices.updateAgentVersionPolicy(request),
    createApiKey: () => apiKeys.createApiKey(request),
    listApiKeys: () => apiKeys.listApiKeys(request),
    revokeApiKey: () => apiKeys.revokeApiKey(request),
    createSandbox: () => sandboxes.createSandbox(request),
    getSandbox: () => sandboxes.getSandbox(request),
    listSandboxes: () => sandboxes.listSandboxes(request),
    deleteSandbox: () => sandboxes.deleteSandbox(request),
    pauseSandbox: () => sandboxes.pauseSandbox(request),
    resumeSandbox: () => sandboxes.resumeSandbox(request),
    createSnapshot: () => snapshots.createSnapshot(request),
    getSnapshot: () => snapshots.getSnapshot(request),
    listSnapshots: () => snapshots.listSnapshots(request),
    deleteSnapshot: () => snapshots.deleteSnapshot(request),
    exportSnapshot: () => snapshots.exportSnapshot(request),
    createTemplate: () => snapshots.createTemplate(request),
    listTemplates: () => snapshots.listTemplates(request),
    deleteTemplate: () => snapshots.deleteTemplate(request),
    getBillingStatus: () => billing.getBillingStatus(request),
    getBillingUsage: () => billing.getBillingUsage(request),
    listLinkableBillingAccounts: () =>
      billing.listLinkableBillingAccounts(request),
    linkBillingAccount: () => billing.linkBillingAccount(request),
    unlinkBillingAccount: () => billing.unlinkBillingAccount(request),
  };
}

const rpcNames = Object.keys(organizationCalls("")) as (keyof ReturnType<
  typeof organizationCalls
>)[];

describe.each(malformed)(
  "mock organization ID that is %s",
  (_label, organizationId, rawMessage) => {
    test.each(rpcNames)("%s returns invalid_argument", async (rpc) => {
      await expect(
        organizationCalls(organizationId)[rpc](),
      ).rejects.toMatchObject({ code: Code.InvalidArgument, rawMessage });
    });
  },
);

describe("mock organization ID that is a UUID v7", () => {
  test("keeps not_found for an unknown organization", async () => {
    await expect(
      organizationCalls(unknownId).getOrganization(),
    ).rejects.toMatchObject(notFound);
  });

  test.each([MOCK_IDS.acme, MOCK_IDS.acme.toUpperCase()])(
    "keeps not_found for a caller without membership of %s",
    async (organizationId) => {
      const client = createClient(
        OrganizationService,
        createMockTransport({ userId: "user-outside-acme" }),
      );
      await expect(
        client.getOrganization({ organizationId }),
      ).rejects.toMatchObject(notFound);
    },
  );

  test.each([MOCK_IDS.acme, MOCK_IDS.acme.toUpperCase()])(
    "resolves the member's organization for %s",
    async (organizationId) => {
      const client = createClient(OrganizationService, createMockTransport());
      const { organization } = await client.getOrganization({
        organizationId,
      });
      expect(organization?.organizationId).toBe(MOCK_IDS.acme);
    },
  );
});
