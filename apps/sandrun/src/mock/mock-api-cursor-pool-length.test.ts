// SPDX-License-Identifier: Apache-2.0

import { Code, createClient } from "@connectrpc/connect";
import { AgentIntegrationService } from "@delino/sandrun-protos/v1/agent_integration_pb";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import { AgentVendor } from "@delino/sandrun-protos/v1/common_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

const START_TIME = Date.UTC(2026, 0, 1);
const REJECTION = {
  code: Code.InvalidArgument,
  rawMessage:
    "invalid settings.cursor.pool_name: must be at most 200 characters",
};
// U+1F680 is one code point and two UTF-16 code units.
const AT_LIMIT = [
  ["200 ASCII letters", "a".repeat(200)],
  ["199 ASCII letters and one emoji", `${"a".repeat(199)}\u{1F680}`],
  ["200 emoji", "\u{1F680}".repeat(200)],
] as const;
const OVER_LIMIT = [
  ["201 ASCII letters", "a".repeat(201)],
  ["199 ASCII letters and two emoji", `${"a".repeat(199)}\u{1F680}\u{1F680}`],
] as const;

const organizationId = MOCK_IDS.acme;

function connectToMock() {
  const transport = createMockTransport();
  return {
    integrations: createClient(AgentIntegrationService, transport),
    audit: createClient(AuditService, transport),
  };
}

const cursorSettings = (poolName: string) => ({
  case: "cursor" as const,
  value: { poolName },
});

const createRequest = (poolName: string) => ({
  organizationId,
  vendor: AgentVendor.CURSOR,
  name: "cursor-length",
  settings: cursorSettings(poolName),
  credentials: {
    case: "cursorCredentials" as const,
    value: { serviceAccountApiKey: "synthetic-cursor-key" },
  },
});

describe("mock Cursor pool name length", () => {
  beforeEach(() => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(START_TIME);
  });

  afterEach(() => {
    rs.useRealTimers();
  });

  test.each(OVER_LIMIT)(
    "rejects creation with %s and records nothing",
    async (_, poolName) => {
      const { integrations, audit } = connectToMock();
      const listBefore = await integrations.listAgentIntegrations({
        organizationId,
      });
      const auditBefore = await audit.listAuditEvents({ organizationId });

      await expect(
        integrations.createAgentIntegration(createRequest(poolName)),
      ).rejects.toMatchObject(REJECTION);

      expect(
        await integrations.listAgentIntegrations({ organizationId }),
      ).toEqual(listBefore);
      expect(await audit.listAuditEvents({ organizationId })).toEqual(
        auditBefore,
      );
    },
  );

  test.each(OVER_LIMIT)(
    "rejects a settings update with %s and changes nothing",
    async (_, poolName) => {
      const { integrations, audit } = connectToMock();
      const { integration } = await integrations.createAgentIntegration(
        createRequest("pool"),
      );
      const id = {
        organizationId,
        agentIntegrationId: integration!.agentIntegrationId,
      };
      const before = await integrations.getAgentIntegration(id);
      const auditBefore = await audit.listAuditEvents({ organizationId });
      rs.setSystemTime(START_TIME + 60_000);

      await expect(
        integrations.updateAgentIntegration({
          ...id,
          updateMask: { paths: ["settings"] },
          settings: cursorSettings(poolName),
        }),
      ).rejects.toMatchObject(REJECTION);

      expect(await integrations.getAgentIntegration(id)).toEqual(before);
      expect(await audit.listAuditEvents({ organizationId })).toEqual(
        auditBefore,
      );
    },
  );

  test.each(AT_LIMIT)(
    "accepts %s on creation and a settings update",
    async (_, poolName) => {
      const { integrations } = connectToMock();
      const { integration: created } =
        await integrations.createAgentIntegration(createRequest(poolName));
      expect(created?.settings.value).toMatchObject({ poolName });

      const { integration } = await integrations.createAgentIntegration({
        ...createRequest("pool"),
        name: "cursor-length-update",
      });
      const { integration: updated } =
        await integrations.updateAgentIntegration({
          organizationId,
          agentIntegrationId: integration!.agentIntegrationId,
          updateMask: { paths: ["settings"] },
          settings: cursorSettings(poolName),
        });
      expect(updated?.settings.value).toMatchObject({ poolName });
    },
  );

  test("keeps the stored pool name when an update omits settings", async () => {
    const { integrations } = connectToMock();
    const { integration } = await integrations.createAgentIntegration(
      createRequest("pool"),
    );

    const { integration: updated } = await integrations.updateAgentIntegration({
      organizationId,
      agentIntegrationId: integration!.agentIntegrationId,
      updateMask: { paths: ["name"] },
      name: "cursor-length-renamed",
      settings: cursorSettings("a".repeat(201)),
    });

    expect(updated?.settings.value).toMatchObject({ poolName: "pool" });
  });
});
