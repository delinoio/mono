// SPDX-License-Identifier: Apache-2.0

import { Code, createClient } from "@connectrpc/connect";
import {
  AgentCredential,
  AgentIntegrationService,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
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
    "invalid openai_codex_credentials.webhook_secret: whsec_ must be followed by a non-empty standard base64 value",
};
const MALFORMED = [
  "whsec_",
  "whsec_not base64",
  // Missing padding.
  "whsec_YWI",
  // URL-safe alphabet.
  "whsec_-_8=",
  // Non-zero trailing bits, which strict decoding rejects.
  "whsec_YWJ=",
  "whsec_YR==",
  // Data after the padding.
  "whsec_YWI=YWI=",
];
const VALID = [
  "whsec_c3ludGhldGlj",
  "whsec_YWI=",
  "whsec_YQ==",
  "whsec_+/8=",
  "synthetic-literal",
  // Only the exact lowercase prefix selects base64 decoding.
  "WHSEC_not base64",
];

const organizationId = MOCK_IDS.acme;

function connectToMock() {
  const transport = createMockTransport();
  return {
    integrations: createClient(AgentIntegrationService, transport),
    audit: createClient(AuditService, transport),
  };
}

const codexRequest = (name: string, webhookSecret: string) => ({
  organizationId,
  vendor: AgentVendor.OPENAI_CODEX,
  name,
  settings: { case: "openaiCodex" as const, value: {} },
  credentials: {
    case: "openaiCodexCredentials" as const,
    value: {
      environmentKey: "synthetic-environment-key",
      webhookSecret,
      apiKey: "synthetic-api-key",
    },
  },
});

const replaceRequest = (agentIntegrationId: string, webhookSecret: string) => ({
  organizationId,
  agentIntegrationId,
  updateMask: { paths: ["openai_codex_credentials"] },
  credentials: {
    case: "openaiCodexCredentials" as const,
    value: { webhookSecret },
  },
});

describe("mock Codex webhook secrets", () => {
  beforeEach(() => {
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(START_TIME);
  });

  afterEach(() => {
    rs.useRealTimers();
  });

  test.each(MALFORMED)(
    "rejects creation with %j and records nothing",
    async (secret) => {
      const { integrations, audit } = connectToMock();
      const listBefore = await integrations.listAgentIntegrations({
        organizationId,
      });
      const auditBefore = await audit.listAuditEvents({ organizationId });

      await expect(
        integrations.createAgentIntegration(codexRequest("codex-bad", secret)),
      ).rejects.toMatchObject(REJECTION);

      expect(
        await integrations.listAgentIntegrations({ organizationId }),
      ).toEqual(listBefore);
      expect(await audit.listAuditEvents({ organizationId })).toEqual(
        auditBefore,
      );
    },
  );

  test.each(MALFORMED)(
    "rejects a replacement with %j and changes nothing",
    async (secret) => {
      const { integrations, audit } = connectToMock();
      const { integration } = await integrations.createAgentIntegration(
        codexRequest("codex-replace", "synthetic-literal"),
      );
      const id = {
        organizationId,
        agentIntegrationId: integration!.agentIntegrationId,
      };
      const before = await integrations.getAgentIntegration(id);
      const auditBefore = await audit.listAuditEvents({ organizationId });
      rs.setSystemTime(START_TIME + 60_000);

      await expect(
        integrations.updateAgentIntegration(
          replaceRequest(id.agentIntegrationId, secret),
        ),
      ).rejects.toMatchObject(REJECTION);

      expect(await integrations.getAgentIntegration(id)).toEqual(before);
      expect(await audit.listAuditEvents({ organizationId })).toEqual(
        auditBefore,
      );
    },
  );

  test.each(VALID)("accepts %j on create and replacement", async (secret) => {
    const { integrations, audit } = connectToMock();
    const { integration } = await integrations.createAgentIntegration(
      codexRequest("codex-valid", secret),
    );
    const auditBefore = await audit.listAuditEvents({ organizationId });
    rs.setSystemTime(START_TIME + 60_000);

    const { integration: updated } = await integrations.updateAgentIntegration(
      replaceRequest(integration!.agentIntegrationId, secret),
    );

    const setAt = (of: typeof integration, credential: AgentCredential) =>
      of!.credentials.find((c) => c.credential === credential)!;
    expect(
      setAt(updated, AgentCredential.WEBHOOK_SECRET).credentialSetAt?.seconds,
    ).toBe(BigInt(START_TIME / 1000 + 60));
    // Omitted credentials keep their state and timestamp.
    for (const credential of [
      AgentCredential.ENVIRONMENT_KEY,
      AgentCredential.API_KEY,
    ]) {
      expect(setAt(updated, credential)).toEqual(
        setAt(integration, credential),
      );
    }
    const auditAfter = await audit.listAuditEvents({ organizationId });
    expect(auditAfter.events).toHaveLength(auditBefore.events.length + 1);
  });

  test("keeps the stored secret when a replacement omits it", async () => {
    const { integrations } = connectToMock();
    const { integration } = await integrations.createAgentIntegration(
      codexRequest("codex-omit", "whsec_YWI="),
    );
    rs.setSystemTime(START_TIME + 60_000);

    const { integration: updated } = await integrations.updateAgentIntegration({
      organizationId,
      agentIntegrationId: integration!.agentIntegrationId,
      updateMask: { paths: ["credentials"] },
      credentials: {
        case: "openaiCodexCredentials",
        value: { apiKey: "synthetic-api-key-2" },
      },
    });

    const webhook = (of: typeof integration) =>
      of!.credentials.find(
        (c) => c.credential === AgentCredential.WEBHOOK_SECRET,
      );
    expect(webhook(updated)).toEqual(webhook(integration));
  });
});
