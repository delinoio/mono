// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

// The control plane uses Go `strings.TrimSpace` for blank names, which keeps
// U+FEFF and removes U+0085, the reverse of JavaScript `trim()`.
const organizationId = MOCK_IDS.acme;

// Each creation call returns the stored name as the response carries it, and
// each list call returns the names as a later read sees them.
const creations = [
  [
    "CreateOrganization",
    () => {
      const client = createClient(OrganizationService, createMockTransport());
      return {
        create: async (name: string) =>
          (await client.createOrganization({ name })).organization?.name,
        names: async () =>
          (await client.listOrganizations({})).organizations.map((o) => o.name),
      };
    },
  ],
  [
    "CreateApiKey",
    () => {
      const client = createClient(ApiKeyService, createMockTransport());
      return {
        create: async (name: string) =>
          (await client.createApiKey({ organizationId, name })).apiKey?.name,
        names: async () =>
          (await client.listApiKeys({ organizationId })).apiKeys.map(
            (k) => k.name,
          ),
      };
    },
  ],
  [
    "CreateTemplate",
    () => {
      const client = createClient(SnapshotService, createMockTransport());
      return {
        create: async (name: string) =>
          (
            await client.createTemplate({
              organizationId,
              snapshotId: MOCK_IDS.snapshot,
              name,
            })
          ).template?.name,
        names: async () =>
          (await client.listTemplates({ organizationId })).templates.map(
            (t) => t.name,
          ),
      };
    },
  ],
] as const;

describe.each(creations)("mock %s display names", (_rpc, setup) => {
  test.each([
    ["a U+FEFF-only name", "\uFEFF"],
    ["a leading U+FEFF", "\uFEFFteam"],
    ["surrounding whitespace", "  team  "],
  ])("keeps %s as sent", async (_label, name) => {
    const { create, names } = setup();
    expect(await create(name)).toBe(name);
    expect(await names()).toContain(name);
  });

  test.each([
    ["empty", ""],
    ["spaces", "   "],
    ["U+0085", "\u0085"],
    ["other White_Space", "\u00a0\u2028\u3000"],
  ])("reports a blank name (%s) as missing", async (_label, name) => {
    const { create, names } = setup();
    const before = await names();
    await expect(create(name)).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: "name is required",
    });
    expect(await names()).toEqual(before);
  });

  test.each([
    ["U+0085 next to text", "a\u0085b", "must not contain control characters"],
    ["more than 100 bytes", "a".repeat(101), "must be at most 100 bytes"],
  ])("rejects %s", async (_label, name, reason) => {
    const { create, names } = setup();
    const before = await names();
    await expect(create(name)).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: `invalid name: ${reason}`,
    });
    expect(await names()).toEqual(before);
  });
});
