// SPDX-License-Identifier: Apache-2.0
import { type Code, ConnectError, createClient } from "@connectrpc/connect";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";

const transport = createMockTransport();
const organizations = createClient(OrganizationService, transport);
const apiKeys = createClient(ApiKeyService, transport);
const snapshots = createClient(SnapshotService, transport);
const organizationId = MOCK_IDS.acme;

const clients = {
  organization: {
    create: async (name: string) =>
      (await organizations.createOrganization({ name })).organization,
    list: async () => (await organizations.listOrganizations({})).organizations,
  },
  apiKey: {
    create: async (name: string) =>
      (await apiKeys.createApiKey({ organizationId, name })).apiKey,
    list: async () => (await apiKeys.listApiKeys({ organizationId })).apiKeys,
  },
  template: {
    create: async (name: string) =>
      (
        await snapshots.createTemplate({
          organizationId,
          snapshotId: MOCK_IDS.snapshot,
          name,
        })
      ).template,
    list: async () =>
      (await snapshots.listTemplates({ organizationId })).templates,
  },
};

async function create(
  target: keyof typeof clients,
  name: string,
): Promise<{ name: string } | { code: Code }> {
  try {
    const record = await clients[target].create(name);
    if (!record) throw new Error("Create RPC returned no record");
    return { name: record.name };
  } catch (error) {
    if (error instanceof ConnectError) return { code: error.code };
    throw error;
  }
}

async function list(target: keyof typeof clients) {
  return (await clients[target].list()).map(({ name }) => name);
}

declare global {
  interface Window {
    displayNameFixture: { create: typeof create; list: typeof list };
  }
}

window.displayNameFixture = { create, list };
const ready = document.createElement("p");
ready.textContent = "Display name RPC fixture ready";
document.body.append(ready);
