// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { AgentIntegrationService } from "@delino/sandrun-protos/v1/agent_integration_pb";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import {
  AgentVendor,
  RequestEndReason,
  RequestState,
  Role,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { expect, test } from "@rstest/core";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_INVITATION_SECRET,
  MOCK_USER,
} from "./mock-api.ts";

const settingsMask = { paths: ["max_dev_sessions_per_user"] };

test("requires an admin or owner to update organization settings", async () => {
  const transport = createMockTransport();
  const organizations = createClient(OrganizationService, transport);
  const audit = createClient(AuditService, transport);
  const memberOrg = { organizationId: MOCK_IDS.northwind };
  const memberOrgBefore = await organizations.getOrganization(memberOrg);
  const auditBefore = await audit.listAuditEvents(memberOrg);

  await expect(
    organizations.updateOrganizationSettings(memberOrg),
  ).rejects.toMatchObject({
    code: Code.PermissionDenied,
  });
  await expect(
    organizations.updateOrganizationSettings({
      ...memberOrg,
      updateMask: settingsMask,
      settings: { maxDevSessionsPerUser: 3 },
    }),
  ).rejects.toMatchObject({ code: Code.PermissionDenied });
  expect(await organizations.getOrganization(memberOrg)).toEqual(
    memberOrgBefore,
  );
  expect(await audit.listAuditEvents(memberOrg)).toEqual(auditBefore);

  const { organization } = await organizations.updateOrganizationSettings({
    organizationId: MOCK_IDS.globex,
    updateMask: settingsMask,
    settings: { maxDevSessionsPerUser: 3 },
  });
  expect(organization?.callerRole).toBe(Role.ADMIN);
  expect(organization?.settings?.maxDevSessionsPerUser).toBe(3);
});

test("removing an absent OwnSand link checks membership and role first", async () => {
  const transport = createMockTransport();
  const link = createClient(OwnSandLinkService, transport);
  const members = createClient(MemberService, transport);
  const request = { organizationId: MOCK_IDS.contoso };

  await expect(link.removeOwnSandLink(request)).rejects.toMatchObject({
    code: Code.NotFound,
    rawMessage: "organization not found",
  });

  await members.acceptInvitation({ invitationSecret: MOCK_INVITATION_SECRET });
  await expect(link.removeOwnSandLink(request)).rejects.toMatchObject({
    code: Code.PermissionDenied,
    rawMessage: "needs the admin role",
  });
});

test("checks the request ID of an active request page token", async () => {
  const work = createClient(WorkService, createMockTransport());
  const all = await work.listRequests({ organizationId: MOCK_IDS.acme });
  // End the first page at a queued request, which the caller can cancel.
  const cursor = all.requests.findIndex(
    (request) => request.state === RequestState.QUEUED,
  );
  const list = { organizationId: MOCK_IDS.acme, pageSize: cursor + 1 };
  const first = await work.listRequests(list);
  const fields = first.nextPageToken.split(":");

  for (const requestId of [
    "not-an-id",
    MOCK_IDS.queuedJob.toUpperCase(),
    ` ${MOCK_IDS.queuedJob}`,
  ]) {
    const pageToken = [...fields.slice(0, -1), requestId].join(":");
    await expect(
      work.listRequests({ ...list, pageToken }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });
  }

  // The token still resumes after its queue position when its request has left
  // the active list.
  await work.cancelRequest({
    organizationId: MOCK_IDS.acme,
    requestId: all.requests[cursor]!.requestId,
  });
  const next = await work.listRequests({
    ...list,
    pageToken: first.nextPageToken,
  });
  expect(next.requests.map((request) => request.requestId)).toEqual(
    all.requests
      .slice(cursor + 1, cursor + 1 + list.pageSize)
      .map((request) => request.requestId),
  );
  expect(next.requests).not.toHaveLength(0);
});

test("deleting a terminal dev session still requires access to the session", async () => {
  const organizationId = MOCK_IDS.northwind;
  const devSessionId = "other-ended-dev";
  const transport = createMockTransport({
    workFixtures: [
      {
        organizationId,
        devSessions: [
          {
            devSessionId,
            ownerUserId: "mock-user-ada",
            state: RequestState.ENDED,
            endReason: RequestEndReason.SESSION_DELETED,
          },
        ],
      },
    ],
  });
  const sessions = createClient(DevSessionService, transport);

  await expect(
    sessions.deleteDevSession({ organizationId, devSessionId }),
  ).rejects.toMatchObject({ code: Code.PermissionDenied });
  await expect(
    sessions.deleteDevSession({ organizationId, devSessionId: "missing-dev" }),
  ).rejects.toMatchObject({ code: Code.NotFound });
});

test("authorizes the caller before it validates the membership target", async () => {
  // The mock user is only a member of Northwind.
  const transport = createMockTransport();
  const organizationId = MOCK_IDS.northwind;
  const members = createClient(MemberService, transport);
  const organizations = createClient(OrganizationService, transport);
  for (const userId of ["", "bad\0id", "mock-user-absent"]) {
    await expect(
      members.updateMemberRole({ organizationId, userId, role: Role.MEMBER }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
    await expect(
      members.removeMember({ organizationId, userId }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
    await expect(
      organizations.transferOwnership({ organizationId, userId }),
    ).rejects.toMatchObject({ code: Code.PermissionDenied });
  }
  // A member may leave: the self-removal skips the admin check.
  await expect(
    members.removeMember({ organizationId, userId: MOCK_USER }),
  ).resolves.toMatchObject({});
});

test("rejects a transfer to the current owner and removal of the owner", async () => {
  const transport = createMockTransport();
  const organizations = createClient(OrganizationService, transport);
  await expect(
    organizations.transferOwnership({
      organizationId: MOCK_IDS.acme,
      userId: MOCK_USER,
    }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: "invalid user_id: the caller is already the owner",
  });
  await expect(
    createClient(MemberService, transport).removeMember({
      organizationId: MOCK_IDS.acme,
      userId: MOCK_USER,
    }),
  ).rejects.toMatchObject({ code: Code.FailedPrecondition });

  const globex = createClient(MemberService, createMockTransport());
  await expect(
    globex.removeMember({
      organizationId: MOCK_IDS.globex,
      userId: "mock-user-ada",
    }),
  ).rejects.toMatchObject({ code: Code.PermissionDenied });
});

test("checks a Devin outpost name for blankness as the API does", async () => {
  const transport = createMockTransport();
  const integrations = createClient(AgentIntegrationService, transport);
  const audit = createClient(AuditService, transport);
  const organizationId = MOCK_IDS.acme;
  const devin = (outpostName: string) => ({
    case: "devin" as const,
    value: { outpostName },
  });

  // Go `strings.TrimSpace` keeps U+FEFF, so the API stores this name.
  const { integration } = await integrations.createAgentIntegration({
    organizationId,
    name: "Byte order mark outpost",
    vendor: AgentVendor.DEVIN,
    settings: devin("\ufeff"),
    credentials: {
      case: "devinCredentials",
      value: { apiToken: "api-token", outpostToken: "outpost-token" },
    },
  });
  expect(integration?.settings.value).toMatchObject({ outpostName: "\ufeff" });
  const agentIntegrationId = integration!.agentIntegrationId;
  const update = (outpostName: string) =>
    integrations.updateAgentIntegration({
      organizationId,
      agentIntegrationId,
      updateMask: { paths: ["devin"] },
      settings: devin(outpostName),
    });
  await update("outpost");
  const updated = await update("\ufeff");
  expect(updated.integration?.settings.value).toMatchObject({
    outpostName: "\ufeff",
  });

  const before = await integrations.getAgentIntegration({
    organizationId,
    agentIntegrationId,
  });
  const auditBefore = await audit.listAuditEvents({ organizationId });
  for (const outpostName of ["", "   ", "\u0085", "a\u0000", "a\u009f"])
    await expect(update(outpostName)).rejects.toMatchObject({
      code: Code.InvalidArgument,
    });
  expect(
    await integrations.getAgentIntegration({
      organizationId,
      agentIntegrationId,
    }),
  ).toEqual(before);
  expect(await audit.listAuditEvents({ organizationId })).toEqual(auditBefore);
});
