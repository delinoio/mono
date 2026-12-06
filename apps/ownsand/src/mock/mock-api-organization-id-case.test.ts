// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import {
  AgentVersionPolicyMode,
  Role,
} from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

// The mock stores the organization ID in canonical lowercase. A write that is
// addressed with either spelling must return the stored spelling, like the
// control plane does, and later reads must show the same value.
const organizationId = MOCK_IDS.acme;

// Every seeded ID has hex letters, so the upper-case spelling always differs.
const spellings = [
  ["lowercase", organizationId],
  ["uppercase", organizationId.toUpperCase()],
] as const;

describe.each(spellings)(
  "mock organization ID in %s write requests",
  (_label, requestId) => {
    test("a request spelling that differs from the stored one is exercised", () => {
      expect(organizationId).toBe(organizationId.toLowerCase());
      expect(requestId.toLowerCase()).toBe(organizationId);
    });

    test("createInvitation returns the stored ID and listInvitations keeps it", async () => {
      const client = createClient(MemberService, createMockTransport());
      const { invitation } = await client.createInvitation({
        organizationId: requestId,
        role: Role.MEMBER,
      });
      expect(invitation?.organizationId).toBe(organizationId);
      const { invitations } = await client.listInvitations({ organizationId });
      const listed = invitations.find(
        (i) => i.invitationId === invitation?.invitationId,
      );
      expect(listed?.organizationId).toBe(organizationId);
    });

    test("createEnrollmentToken returns the stored ID and listEnrollmentTokens keeps it", async () => {
      const client = createClient(DeviceService, createMockTransport());
      const { token } = await client.createEnrollmentToken({
        organizationId: requestId,
        ttl: { seconds: 3600n },
      });
      expect(token?.organizationId).toBe(organizationId);
      const { tokens } = await client.listEnrollmentTokens({ organizationId });
      const listed = tokens.find(
        (t) => t.enrollmentTokenId === token?.enrollmentTokenId,
      );
      expect(listed?.organizationId).toBe(organizationId);
    });

    test("updateAgentVersionPolicy returns the stored ID and getAgentVersionPolicy keeps it", async () => {
      const client = createClient(DeviceService, createMockTransport());
      const { policy } = await client.updateAgentVersionPolicy({
        organizationId: requestId,
        mode: AgentVersionPolicyMode.PIN,
        pinnedVersion: "1.4.3",
      });
      expect(policy?.organizationId).toBe(organizationId);
      const read = await client.getAgentVersionPolicy({ organizationId });
      expect(read.policy?.organizationId).toBe(organizationId);
      expect(read.policy?.pinnedVersion).toBe("1.4.3");
    });

    test("createApiKey returns the stored ID and listApiKeys keeps it", async () => {
      const client = createClient(ApiKeyService, createMockTransport());
      const { apiKey } = await client.createApiKey({
        organizationId: requestId,
        name: "ci",
      });
      expect(apiKey?.organizationId).toBe(organizationId);
      const { apiKeys } = await client.listApiKeys({ organizationId });
      const listed = apiKeys.find((k) => k.apiKeyId === apiKey?.apiKeyId);
      expect(listed?.organizationId).toBe(organizationId);
    });

    test("createTemplate keeps returning the stored ID", async () => {
      const client = createClient(SnapshotService, createMockTransport());
      const { template } = await client.createTemplate({
        organizationId: requestId,
        snapshotId: MOCK_IDS.snapshot,
        name: "case-template",
      });
      expect(template?.organizationId).toBe(organizationId);
      const { templates } = await client.listTemplates({ organizationId });
      expect(templates.every((t) => t.organizationId === organizationId)).toBe(
        true,
      );
    });
  },
);
