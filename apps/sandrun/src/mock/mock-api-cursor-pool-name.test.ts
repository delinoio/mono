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
const BLANK_REJECTION = {
  code: Code.InvalidArgument,
  rawMessage: "invalid settings.cursor.pool_name: is required",
};
const CONTROL_REJECTION = {
  code: Code.InvalidArgument,
  rawMessage:
    "invalid settings.cursor.pool_name: must not contain control characters",
};
const QUOTE_REJECTION = {
  code: Code.InvalidArgument,
  rawMessage:
    "invalid settings.cursor.pool_name: must not contain a double quote",
};
const BLANK_NAMES = [
  ["an empty name", ""],
  ["a space", " "],
  ["spaces, a tab and a newline", " \t\n "],
  ["U+0085 (NEL)", "\u0085"],
  ["an ideographic space", "\u3000"],
] as const;
// The control character is internal, leading or trailing, so trimming cannot
// remove it before validation.
const CONTROL_NAMES = [
  ["an internal U+0080", "pool\u0080name"],
  ["an internal U+009F", "pool\u009fname"],
  ["an internal U+0000", "pool\u0000name"],
  ["an internal U+001F", "pool\u001fname"],
  ["an internal U+007F", "pool\u007fname"],
  ["an internal tab", "pool\tname"],
  ["a leading newline", "\npool"],
  ["a trailing U+0085", "pool\u0085"],
] as const;
const VALID_NAMES = [
  ["an ASCII name", "pool-1"],
  ["a name with inner spaces", "my pool"],
  ["a non-ASCII name", "\u{1F680} pool \u00e9"],
  ["U+00A0 (NBSP) inside a name", "pool\u00a0name"],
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

const createRequest = (poolName: string, name = "cursor-pool-name") => ({
  organizationId,
  vendor: AgentVendor.CURSOR,
  name,
  settings: cursorSettings(poolName),
  credentials: {
    case: "cursorCredentials" as const,
    value: { serviceAccountApiKey: "synthetic-cursor-key" },
  },
});

describe("mock Cursor pool name", () => {
  beforeEach(() => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(START_TIME);
  });

  afterEach(() => {
    rs.useRealTimers();
  });

  const rejections = [
    ...BLANK_NAMES.map(([label, poolName]) => ({
      label,
      poolName,
      rejection: BLANK_REJECTION,
    })),
    ...CONTROL_NAMES.map(([label, poolName]) => ({
      label,
      poolName,
      rejection: CONTROL_REJECTION,
    })),
  ];

  test.each(rejections)(
    "rejects creation with $label and records nothing",
    async ({ poolName, rejection }) => {
      const { integrations, audit } = connectToMock();
      const listBefore = await integrations.listAgentIntegrations({
        organizationId,
      });
      const auditBefore = await audit.listAuditEvents({ organizationId });

      await expect(
        integrations.createAgentIntegration(createRequest(poolName)),
      ).rejects.toMatchObject(rejection);

      expect(
        await integrations.listAgentIntegrations({ organizationId }),
      ).toEqual(listBefore);
      expect(await audit.listAuditEvents({ organizationId })).toEqual(
        auditBefore,
      );
    },
  );

  test.each(rejections)(
    "rejects a settings update with $label and changes nothing",
    async ({ poolName, rejection }) => {
      const { integrations, audit } = connectToMock();
      const { integration } = await integrations.createAgentIntegration(
        createRequest("pool"),
      );
      const id = {
        organizationId,
        agentIntegrationId: integration!.agentIntegrationId,
      };
      const before = await integrations.getAgentIntegration(id);
      const listBefore = await integrations.listAgentIntegrations({
        organizationId,
      });
      const auditBefore = await audit.listAuditEvents({ organizationId });
      rs.setSystemTime(START_TIME + 60_000);

      await expect(
        integrations.updateAgentIntegration({
          ...id,
          updateMask: { paths: ["settings"] },
          settings: cursorSettings(poolName),
        }),
      ).rejects.toMatchObject(rejection);

      expect(await integrations.getAgentIntegration(id)).toEqual(before);
      expect(
        await integrations.listAgentIntegrations({ organizationId }),
      ).toEqual(listBefore);
      expect(await audit.listAuditEvents({ organizationId })).toEqual(
        auditBefore,
      );
    },
  );

  test("keeps the double quote rejection ahead of the new checks", async () => {
    const { integrations } = connectToMock();

    await expect(
      integrations.createAgentIntegration(createRequest('a"\u0080')),
    ).rejects.toMatchObject(QUOTE_REJECTION);
  });

  test.each(VALID_NAMES)(
    "accepts %s on creation and a settings update",
    async (_, poolName) => {
      const { integrations } = connectToMock();
      const { integration: created } =
        await integrations.createAgentIntegration(createRequest(poolName));
      expect(created?.settings.value).toMatchObject({ poolName });

      const { integration } = await integrations.createAgentIntegration(
        createRequest("pool", "cursor-pool-name-update"),
      );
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
      name: "cursor-pool-renamed",
      settings: cursorSettings(" "),
    });

    expect(updated?.settings.value).toMatchObject({ poolName: "pool" });
  });
});
