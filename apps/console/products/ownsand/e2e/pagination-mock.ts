// SPDX-License-Identifier: Apache-2.0
import { create, toJsonString } from "@bufbuild/protobuf";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  BillingAccountRole,
  BillingMeter,
  BillingPhase,
  BillingService,
  type GetBillingStatusRequest,
  type GetBillingStatusResponse,
  type GetBillingUsageResponse,
  type LinkBillingAccountRequest,
  type ListLinkableBillingAccountsResponse,
  type UnlinkBillingAccountRequest,
} from "@delino/ownsand-protos/v1/billing_pb";
import {
  MemberService,
  type AcceptInvitationResponse,
  type ListInvitationsResponse,
  type ListMembersResponse,
  type RemoveMemberRequest,
  type RevokeInvitationRequest,
} from "@delino/ownsand-protos/v1/member_pb";
import {
  DeviceLimitsSchema,
  DeviceState,
  Role,
  SandboxState,
  SnapshotExportState,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  DeviceService,
  GetAgentVersionPolicyResponseSchema,
  type GetDeviceResponse,
  type ListDevicesResponse,
  type UpdateAgentVersionPolicyRequest,
} from "@delino/ownsand-protos/v1/device_pb";
import type {
  CreateOrganizationResponse,
  GetOrganizationResponse,
} from "@delino/ownsand-protos/v1/organization_pb";
import {
  CreateSandboxRequestSchema,
  SandboxSourceSchema,
  SandboxService,
  type CreateSandboxRequest,
  type CreateSandboxResponse,
  type GetSandboxResponse,
  type ListSandboxesRequest,
  type ListSandboxesResponse,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import type {
  CreateTemplateRequest,
  ExportSnapshotResponse,
  ListSnapshotsResponse,
  ListTemplatesResponse,
  Snapshot,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  createMockTransport as createBaseMock,
  MOCK_BILLING_ACCOUNTS,
  MOCK_IDS,
  MOCK_USER,
  MockBillingState,
} from "../src/mock/mock-api.ts";
import { createApiTransport } from "../src/api.ts";
import { MAX_INT64 } from "../src/forms.ts";
import {
  apiKeyCollisionTransport,
  LONG_KEY_NAME,
  LONG_KEY_PREFIX,
} from "./api-key-collision-fixture.ts";
import { revokeCollisionTransport } from "../src/mock/revoke-collision-fixture.ts";
import {
  DEVICE_METER_FIXTURE,
  withEmptyVcpuMeter,
  withSmallNonzeroMeter,
} from "./device-meter-fixture.ts";
import { organizationUuidTransport } from "./organization-uuid-fixture.ts";
import {
  LAST_KNOWN_STATE_SWITCH_FIXTURE,
  lastKnownStateCases,
  withLastKnownState,
} from "./sandbox-last-known-state-fixture.ts";
import { sandboxDeviceFilterTransport } from "./sandbox-device-filter-fixture.ts";
import { sandboxDeviceLabelsTransport } from "./sandbox-device-labels-fixture.ts";
import {
  SANDBOX_ID_COLLISION_FIXTURE,
  sandboxIdCollisionTransport,
} from "./sandbox-id-collision-fixture.ts";
import {
  SANDBOX_DELETE_FIXTURE,
  SandboxDeleteOutcome,
  sandboxDeleteTransport,
} from "./sandbox-delete-mock.ts";
import { browserSandboxTransitionMock } from "./sandbox-transition-mock.ts";
import {
  COLLIDING_TEMPLATE_NAMES,
  FIRST_COLLIDING_SNAPSHOT_ID,
  FIRST_COLLIDING_TEMPLATE_ID,
  SECOND_COLLIDING_SNAPSHOT_ID,
  SECOND_COLLIDING_TEMPLATE_ID,
  SNAPSHOT_COLLISION_FIXTURE,
  SNAPSHOT_DELETE_STATES_FIXTURE,
  SNAPSHOT_EXPORTING_ID,
  SNAPSHOT_EXPORTED_ID,
  SNAPSHOT_EXPORT_REFRESH_FIXTURE,
  TEMPLATE_COLLISION_FIXTURE,
  TEMPLATE_ROW_LAYOUT_FIXTURE,
  TEMPLATE_ROW_LAYOUT_IDS,
  TEMPLATE_ROW_LAYOUT_NAMES,
} from "./snapshot-row-fixture.ts";
import {
  SOURCE_PICKER_REOPEN_FIXTURE,
  sourcePickerReopenTransport,
} from "./source-picker-reopen-fixture.ts";

const lists = {
  ListApiKeys: { field: "apiKeys", firstPageSize: 1 },
  ListEnrollmentTokens: { field: "tokens", firstPageSize: 1 },
  ListMembers: { field: "members", firstPageSize: 2 },
  ListOrganizations: { field: "organizations", firstPageSize: 1 },
  ListSandboxes: { field: "sandboxes", firstPageSize: 1 },
};

const CONTINUATION = "e2e-next-page";

async function failOrganizationListIfConfigured() {
  if (
    sessionStorage.getItem("ownsand-e2e-organization-list-error") === "hold"
  ) {
    await new Promise<void>((resolve) => {
      window.addEventListener(
        "ownsand-e2e-release-organization-list",
        () => resolve(),
        { once: true },
      );
    });
  }
  const code = sessionStorage.getItem("ownsand-e2e-organization-list-error");
  if (code !== null) {
    throw new ConnectError(
      "Synthetic organization list failure",
      Number(code) as Code,
    );
  }
}

async function failContinuationIfConfigured() {
  if (sessionStorage.getItem("ownsand-e2e-page-error") === "hold") {
    await new Promise<void>((resolve) => {
      window.addEventListener("ownsand-e2e-release-page", () => resolve(), {
        once: true,
      });
    });
  }
  const code = sessionStorage.getItem("ownsand-e2e-page-error");
  if (code !== null) {
    throw new ConnectError(
      "Synthetic continuation failure",
      Number(code) as Code,
    );
  }
}

function recordToken(key: string, token: string) {
  const tokens = JSON.parse(sessionStorage.getItem(key) ?? "[]") as string[];
  tokens.push(token);
  sessionStorage.setItem(key, JSON.stringify(tokens));
  return tokens.length;
}

function holdCredentialRequest(name: "create" | "list" | "refresh") {
  const key = `ownsand-e2e-credential-${name}`;
  if (sessionStorage.getItem(key) === "release") return Promise.resolve();
  return new Promise<void>((resolve) => {
    window.addEventListener(`${key}-release`, () => resolve(), { once: true });
    sessionStorage.setItem(key, "held");
  });
}

async function holdOrganizationRefreshStep(step: "list" | "mutation") {
  const key = `ownsand-e2e-organization-refresh-${step}`;
  if (sessionStorage.getItem(key) !== "hold") return;
  await new Promise<void>((resolve) => {
    window.addEventListener(`${key}-release`, () => resolve(), { once: true });
    sessionStorage.setItem(key, "held");
  });
  sessionStorage.setItem(key, "released");
}

function holdRequest(key: string) {
  return new Promise<void>((resolve) => {
    window.addEventListener(`${key}-release`, () => resolve(), { once: true });
    sessionStorage.setItem(key, "held");
  });
}

function billingLinkRefreshTransport(relink: boolean): Transport {
  const organizationId = MOCK_IDS.acme;
  const accountCollision =
    sessionStorage.getItem("ownsand-e2e-link-account-collision") === "true";
  const base = createBaseMock({
    linkableBillingAccounts: accountCollision
      ? [
          ...MOCK_BILLING_ACCOUNTS.map((account) => ({
            ...account,
            name: "Shared credits",
            role: BillingAccountRole.OWNER,
          })),
          {
            ...MOCK_BILLING_ACCOUNTS[0],
            billingAccountId: "0193a000-0000-7000-8000-0000000000e3",
            name: "Shared credits",
            role: BillingAccountRole.ADMIN,
          },
        ]
      : undefined,
    billing: {
      [organizationId]: relink
        ? MockBillingState.Suspended
        : MockBillingState.BlockedUnlinked,
    },
  });
  const otherClient = createClient(BillingService, base);
  const statusAction = "ownsand-e2e-link-status-action";
  const linkResponse = "ownsand-e2e-link-response";
  let statusReads = 0;
  return {
    ...base,
    async unary(method, ...args) {
      if (
        method.name === "GetBillingStatus" &&
        (args[3] as GetBillingStatusRequest).organizationId === organizationId
      ) {
        const action = sessionStorage.getItem(statusAction);
        if (action === "fail") {
          throw new ConnectError(
            "Synthetic billing status refresh failure",
            Code.Internal,
          );
        }
        if (action === "terminal") {
          throw new ConnectError(
            "Synthetic billing status refresh failure",
            Code.Unauthenticated,
          );
        }
        if (action === "link" || action === "unlink") {
          sessionStorage.removeItem(statusAction);
          if (action === "link") {
            await otherClient.linkBillingAccount({
              organizationId,
              billingAccountId: MOCK_IDS.labBillingAccount,
            });
          } else {
            await otherClient.unlinkBillingAccount({ organizationId });
          }
        }
        const response = await base.unary(method, ...args);
        sessionStorage.setItem(
          "ownsand-e2e-link-status-reads",
          String(++statusReads),
        );
        return response;
      }
      if (method.name === "GetOrganization") {
        const response = await base.unary(method, ...args);
        const { organization } = response.message as GetOrganizationResponse;
        if (
          organization?.organizationId === organizationId &&
          sessionStorage.getItem("ownsand-e2e-billing-role") === "admin"
        ) {
          return {
            ...response,
            message: {
              ...response.message,
              organization: { ...organization, callerRole: Role.ADMIN },
            },
          };
        }
        return response;
      }
      if (method.name === "UnlinkBillingAccount") {
        recordToken(
          "ownsand-e2e-unlink-requests",
          (args[3] as UnlinkBillingAccountRequest).expectedBillingAccountId ??
            "",
        );
      }
      if (
        relink &&
        (method.name === "GetSandbox" ||
          (method.name === "ListSandboxes" &&
            (args[3] as ListSandboxesRequest).state === SandboxState.PAUSED))
      ) {
        recordToken("ownsand-e2e-relink-sandbox-reads", method.name);
      }
      if (method.name !== "LinkBillingAccount")
        return base.unary(method, ...args);

      recordToken(
        "ownsand-e2e-link-requests",
        (args[3] as LinkBillingAccountRequest).billingAccountId,
      );
      if (relink && sessionStorage.getItem(linkResponse) === "reject") {
        throw new ConnectError("Synthetic link failure", Code.Unavailable);
      }
      const response = await base.unary(method, ...args);
      if (sessionStorage.getItem(linkResponse) === "hold") {
        // The service has applied the link, but the console has not received it.
        await new Promise<void>((resolve) => {
          window.addEventListener(`${linkResponse}-release`, () => resolve(), {
            once: true,
          });
          sessionStorage.setItem(linkResponse, "held");
        });
      }
      return response;
    },
  };
}

function billingUsageRefreshTransport(userId?: string): Transport {
  const base = createBaseMock({ userId });
  const client = createClient(BillingService, base);
  const usageResult = "ownsand-e2e-billing-usage-result";
  window.relinkBillingUsageAccount = async () => {
    await client.unlinkBillingAccount({ organizationId: MOCK_IDS.acme });
    await client.linkBillingAccount({
      organizationId: MOCK_IDS.acme,
      billingAccountId: MOCK_IDS.labBillingAccount,
    });
  };
  return {
    ...base,
    async unary(method, ...rest) {
      if (method.name === "GetBillingStatus") {
        const response = await base.unary(method, ...rest);
        const status = response.message as GetBillingStatusResponse;
        recordToken(
          "ownsand-e2e-billing-usage-status-reads",
          status.billingAccountId ?? "",
        );
        return response;
      }
      if (method.name === "UnlinkBillingAccount") {
        const request = rest[3] as UnlinkBillingAccountRequest;
        recordToken(
          "ownsand-e2e-billing-unlink-requests",
          request.expectedBillingAccountId ?? "",
        );
      }
      if (method.name !== "GetBillingUsage") return base.unary(method, ...rest);

      recordToken("ownsand-e2e-billing-usage-reads", method.name);
      if (sessionStorage.getItem(usageResult) === "hold") {
        await new Promise<void>((resolve) => {
          window.addEventListener(`${usageResult}-release`, () => resolve(), {
            once: true,
          });
          sessionStorage.setItem(usageResult, "held");
        });
      }
      if (sessionStorage.getItem(usageResult) === "fail") {
        throw new ConnectError(
          "Synthetic usage refresh failure",
          Code.Unavailable,
        );
      }
      const response = await base.unary(method, ...rest);
      const usage = response.message as unknown as GetBillingUsageResponse;
      if (usage.billingAccountId === MOCK_IDS.labBillingAccount) {
        const meter = usage.meterUsages.find(
          (row) => row.meter === BillingMeter.CLASS_A_RPC,
        )!;
        meter.quantity = 9_999n;
        meter.amountUsdMicros = 2_500_000n;
      }
      return response;
    },
  };
}

function deviceRemovalRoleTransport(): Transport {
  const base = createBaseMock({ userId: "user-admin-jun" });
  const prefix = "ownsand-e2e-device-removal";
  return {
    ...base,
    async unary(method, ...args) {
      const role = Number(sessionStorage.getItem(`${prefix}-role`)) as Role;
      if (method.name === "RemoveDevice") {
        recordToken(`${prefix}-requests`, method.name);
        if (role === Role.MEMBER) {
          throw new ConnectError(
            "Only admins can remove devices",
            Code.PermissionDenied,
          );
        }
        if (sessionStorage.getItem(`${prefix}-hold`) === "true") {
          await new Promise<void>((resolve) => {
            window.addEventListener(`${prefix}-release`, () => resolve(), {
              once: true,
            });
            sessionStorage.setItem(`${prefix}-held`, "true");
          });
        }
      }
      const response = await base.unary(method, ...args);
      if (method.name !== "GetOrganization") return response;
      const { organization } = response.message as GetOrganizationResponse;
      if (organization?.organizationId !== MOCK_IDS.acme) return response;
      return {
        ...response,
        message: {
          ...response.message,
          organization: { ...organization, callerRole: role },
        },
      };
    },
  };
}

type AgentPolicyUpdate = Partial<
  Pick<UpdateAgentVersionPolicyRequest, "mode" | "pinnedVersion">
>;

declare global {
  interface Window {
    relinkBillingUsageAccount?: () => Promise<void>;
    agentPolicyFixture: {
      get(): Promise<string>;
      update(input: AgentPolicyUpdate): Promise<Code | null>;
    };
  }
}

declare global {
  interface Window {
    pauseBillingSandbox?: () => Promise<void>;
  }
}

function snapshotDeleteStatesTransport(): Transport {
  const base = createBaseMock({
    extraSnapshotIds: [SNAPSHOT_EXPORTING_ID, SNAPSHOT_EXPORTED_ID],
  });
  return {
    ...base,
    async unary(method, signal, timeout, header, input, contextValues) {
      const response = await base.unary(
        method,
        signal,
        timeout,
        header,
        input,
        contextValues,
      );
      if (method.name !== "ListSnapshots") return response;
      const page = response.message as unknown as ListSnapshotsResponse;
      return {
        ...response,
        message: {
          ...response.message,
          snapshots: page.snapshots.map((snapshot) => ({
            ...snapshot,
            exportState:
              snapshot.snapshotId === SNAPSHOT_EXPORTING_ID
                ? SnapshotExportState.EXPORTING
                : snapshot.snapshotId === SNAPSHOT_EXPORTED_ID
                  ? SnapshotExportState.EXPORTED
                  : SnapshotExportState.NOT_EXPORTED,
          })),
          nextPageToken: "",
        },
      };
    },
  };
}

export function createMockTransport(): Transport {
  if (sessionStorage.getItem(SOURCE_PICKER_REOPEN_FIXTURE) === "true") {
    return sourcePickerReopenTransport();
  }
  if (sessionStorage.getItem(SNAPSHOT_DELETE_STATES_FIXTURE) === "true") {
    return snapshotDeleteStatesTransport();
  }
  const deleteOutcome = Object.values(SandboxDeleteOutcome).find(
    (outcome) => sessionStorage.getItem(SANDBOX_DELETE_FIXTURE) === outcome,
  );
  if (deleteOutcome !== undefined) {
    return sandboxDeleteTransport(createBaseMock, deleteOutcome);
  }
  if (sessionStorage.getItem("ownsand-e2e-agent-policy") === "true") {
    const transport = createBaseMock();
    const client = createClient(DeviceService, transport);
    const organizationId = MOCK_IDS.acme;
    window.agentPolicyFixture = {
      async get() {
        return toJsonString(
          GetAgentVersionPolicyResponseSchema,
          await client.getAgentVersionPolicy({ organizationId }),
        );
      },
      async update(input) {
        try {
          await client.updateAgentVersionPolicy({ organizationId, ...input });
          return null;
        } catch (error) {
          if (error instanceof ConnectError) return error.code;
          throw error;
        }
      },
    };
    return transport;
  }
  const linkStatusFixture = sessionStorage.getItem(
    "ownsand-e2e-link-status-fixture",
  );
  if (linkStatusFixture === "true" || linkStatusFixture === "relink") {
    return billingLinkRefreshTransport(linkStatusFixture === "relink");
  }
  if (sessionStorage.getItem("ownsand-e2e-device-removal-role") !== null) {
    return deviceRemovalRoleTransport();
  }
  if (sessionStorage.getItem("ownsand-e2e-device-filter") === "true") {
    return sandboxDeviceFilterTransport();
  }
  if (sessionStorage.getItem("ownsand-e2e-device-labels") === "true") {
    return sandboxDeviceLabelsTransport();
  }
  if (sessionStorage.getItem(SANDBOX_ID_COLLISION_FIXTURE) === "true") {
    return sandboxIdCollisionTransport();
  }
  const billingUsageRole = sessionStorage.getItem(
    "ownsand-e2e-billing-usage-role",
  );
  if (billingUsageRole !== null) {
    return billingUsageRefreshTransport(
      billingUsageRole === "admin" ? "user-admin-jun" : undefined,
    );
  }
  const templateSourceKey = "ownsand-e2e-sandbox-template-lookup";
  if (sessionStorage.getItem(templateSourceKey) !== null) {
    const base = createBaseMock();
    return {
      ...base,
      async unary(method, ...args) {
        if (
          method.name === "ListTemplates" &&
          sessionStorage.getItem(templateSourceKey) === "fail"
        ) {
          throw new ConnectError(
            "Synthetic template lookup failure",
            Code.Unavailable,
          );
        }
        const response = await base.unary(method, ...args);
        if (method.name === "GetSandbox") {
          const { sandbox } = response.message as unknown as GetSandboxResponse;
          if (sandbox?.sandboxId === MOCK_IDS.runningSandbox) {
            sandbox.source = create(SandboxSourceSchema, {
              source: { case: "templateId", value: MOCK_IDS.template },
            });
          }
        }
        return response;
      },
    };
  }
  const billingSeed = sessionStorage.getItem("ownsand-e2e-billing-status-seed");
  const billingRefresh = createRouterTransport((router) => {
    router.rpc(BillingService.method.getBillingStatus, () => {
      const result = sessionStorage.getItem(
        "ownsand-e2e-billing-status-result",
      );
      recordToken("ownsand-e2e-billing-status-refreshes", result ?? "");
      if (result === "allowed") {
        return { billing: { phase: BillingPhase.ALLOWED, linked: true } };
      }
      throw new ConnectError(
        "Synthetic billing status failure",
        Number(result) as Code,
      );
    });
  });
  const revokeCollision = sessionStorage.getItem(
    "ownsand-e2e-revoke-collision",
  );
  if (revokeCollision === "same" || revokeCollision === "cross-role") {
    const { transport, requests } = revokeCollisionTransport(createBaseMock(), {
      variant: revokeCollision,
      async waitForContinuation() {
        const key = "ownsand-e2e-revoke-continuation";
        if (sessionStorage.getItem(key) === "released") return;
        await new Promise<void>((resolve) => {
          window.addEventListener(`${key}-release`, () => resolve(), {
            once: true,
          });
          sessionStorage.setItem(key, "held");
        });
      },
    });
    return {
      ...transport,
      async unary(method, ...args) {
        const response = await transport.unary(method, ...args);
        if (
          method.name === "RevokeEnrollmentToken" ||
          method.name === "RevokeInvitation"
        ) {
          sessionStorage.setItem(
            "ownsand-e2e-revoke-requests",
            JSON.stringify(requests),
          );
        }
        return response;
      },
    };
  }
  const methodName = sessionStorage.getItem("ownsand-e2e-paged-list");
  const refreshList = sessionStorage.getItem("ownsand-e2e-refresh-list");
  const pagination =
    methodName !== null && Object.hasOwn(lists, methodName)
      ? lists[methodName as keyof typeof lists]
      : undefined;
  // These lists use the base mock's control-plane page size and cursor.
  const pageDevices = methodName === "ListDevices";
  const twoRestoreDevices =
    sessionStorage.getItem("ownsand-e2e-restore-devices") === "true";
  const pageInvitations = methodName === "ListInvitations";
  const pageSources = methodName === "SnapshotSources";
  const snapshotSourceContinuation = "ownsand-e2e-snapshot-source-continuation";
  const pageCollidingSnapshots =
    pageSources &&
    sessionStorage.getItem(snapshotSourceContinuation) === "hold";
  const sourcePickerTemplatesKey = "ownsand-e2e-source-picker-templates";
  const pageSourcePickerTemplates =
    pageSources && sessionStorage.getItem(sourcePickerTemplatesKey) !== null;
  const templateSourceStateKey = "ownsand-e2e-template-source-state";
  const refreshTemplateSource =
    sessionStorage.getItem(templateSourceStateKey) !== null;
  let templateSource: Snapshot | undefined;
  const pageBilling = methodName === "ListLinkableBillingAccounts";
  const templateFirstPage = "ownsand-e2e-template-first-page";
  const holdTemplateCreate =
    sessionStorage.getItem(templateFirstPage) === "hold";
  let heldTemplateFirstPage = false;
  const credentialList = sessionStorage.getItem(
    "ownsand-e2e-credential-method",
  );
  const credentialMethods = {
    ListApiKeys: {
      create: "CreateApiKey",
      rows: "apiKeys",
      secret: "apiKeySecret",
      fixture: "osk_fixture",
    },
    ListEnrollmentTokens: {
      create: "CreateEnrollmentToken",
      rows: "tokens",
      secret: "enrollmentToken",
      fixture: "ose_fixture",
    },
    ListInvitations: {
      create: "CreateInvitation",
      rows: "invitations",
      secret: "invitationSecret",
      fixture: "osi_fixture",
    },
  };
  const credential =
    credentialMethods[credentialList as keyof typeof credentialMethods];
  const holdRefresh =
    sessionStorage.getItem("ownsand-e2e-credential-hold-refresh") === "true";
  let credentialCreated = false;
  let heldRefresh = false;
  const createResponse = sessionStorage.getItem("ownsand-e2e-create-response");
  const sandboxListHoldKey = "ownsand-e2e-hold-sandbox-list";
  const sandboxListScope = sessionStorage.getItem(sandboxListHoldKey);
  const sandboxListDeviceCalls = `${sandboxListHoldKey}-devices`;
  let heldSandboxList = false;
  const creates: { request: string; sandboxId: string }[] = [];
  // Counts every dispatched CreateSandbox call, including ones the mock
  // rejects, so tests can prove that client validation sent no request.
  let createAttempts = 0;
  const snapshotCollision =
    sessionStorage.getItem(SNAPSHOT_COLLISION_FIXTURE) === "true";
  const snapshotExportRefresh = sessionStorage.getItem(
    SNAPSHOT_EXPORT_REFRESH_FIXTURE,
  );
  let snapshotExportStarted = false;
  const templateCollision =
    sessionStorage.getItem(TEMPLATE_COLLISION_FIXTURE) === "true";
  const templateRowLayout =
    sessionStorage.getItem(TEMPLATE_ROW_LAYOUT_FIXTURE) === "true";
  // Seed enough rows to split the selected list across two pages.
  const mock = browserSandboxTransitionMock(
    createBaseMock({
      // The boundary tests of the create form send values far above the
      // seeded limits, which the mock enforces like the control plane.
      devicePlacement:
        sessionStorage.getItem("ownsand-e2e-unbounded-devices") === "true"
          ? {
              [MOCK_IDS.buildBox]: {
                limits: create(DeviceLimitsSchema, {
                  vcpuCount: 2147483647,
                  memoryMib: 9223372036854775807n,
                  diskGib: 9223372036854775807n,
                  vcpuOvercommitPercent: 100,
                }),
              },
            }
          : undefined,
      billing:
        billingSeed === null
          ? undefined
          : {
              [billingSeed === "northwind-blocked"
                ? MOCK_IDS.northwind
                : MOCK_IDS.acme]:
                billingSeed === "suspended"
                  ? MockBillingState.Suspended
                  : MockBillingState.BlockedUnlinked,
            },
      extraApiKeys: Number(methodName === "ListApiKeys"),
      extraDevices: pageDevices ? 199 : Number(twoRestoreDevices),
      extraEnrollmentTokens: Number(
        methodName === "ListEnrollmentTokens" ||
          refreshList === "ListEnrollmentTokens",
      ),
      extraInvitations: pageInvitations
        ? Number(sessionStorage.getItem("ownsand-e2e-extra-invitations") ?? 200)
        : 0,
      extraMembers: Number(
        sessionStorage.getItem("ownsand-e2e-extra-members") ?? 0,
      ),
      extraSnapshots: pageSourcePickerTemplates
        ? 1
        : pageSources && !pageCollidingSnapshots
          ? 200
          : 2 * Number(methodName === "ListSnapshots"),
      extraSnapshotIds:
        snapshotCollision || pageCollidingSnapshots
          ? [FIRST_COLLIDING_SNAPSHOT_ID, SECOND_COLLIDING_SNAPSHOT_ID]
          : undefined,
      extraTemplates: pageSourcePickerTemplates
        ? 399
        : pageSources && !pageCollidingSnapshots && !refreshTemplateSource
          ? 200
          : 0,
      templateFixtures: templateCollision
        ? [
            {
              templateId: FIRST_COLLIDING_TEMPLATE_ID,
              name: COLLIDING_TEMPLATE_NAMES[0],
            },
            {
              templateId: SECOND_COLLIDING_TEMPLATE_ID,
              name: COLLIDING_TEMPLATE_NAMES[1],
            },
          ]
        : templateRowLayout
          ? [
              {
                templateId: TEMPLATE_ROW_LAYOUT_IDS[0],
                name: TEMPLATE_ROW_LAYOUT_NAMES[0],
              },
              {
                templateId: TEMPLATE_ROW_LAYOUT_IDS[1],
                name: TEMPLATE_ROW_LAYOUT_NAMES[1],
              },
            ]
          : undefined,
      linkableBillingAccounts: pageBilling
        ? Array.from({ length: 201 }, (_, i) => {
            const index = 201 - i;
            return {
              billingAccountId: `0193a000-0000-7000-8000-${index.toString(16).padStart(12, "0")}`,
              name: `Billing fixture ${String(index).padStart(3, "0")}`,
              role: BillingAccountRole.OWNER,
              createTimeUnixMicros: BigInt(index),
              balanceUsdMicros: 1_000_000n,
              subscriptionActive: true,
            };
          })
        : undefined,
    }),
  );
  const apiKeyCollision = sessionStorage.getItem(
    "ownsand-e2e-api-key-collision",
  );
  if (apiKeyCollision === "true" || apiKeyCollision === "long") {
    const continuation = "ownsand-e2e-api-key-continuation";
    const hold = sessionStorage.getItem(continuation) === "hold";
    // Names that differ only by interior whitespace look the same in the UI.
    const spaced =
      sessionStorage.getItem("ownsand-e2e-api-key-names") === "whitespace";
    // A 100-character name and prefix wrap the confirmation title and metadata
    // so tall that its actions start below the visible panel.
    const long = apiKeyCollision === "long";
    return apiKeyCollisionTransport(mock, {
      ...(long
        ? {
            firstName: LONG_KEY_NAME,
            secondName: LONG_KEY_NAME,
            firstPrefix: LONG_KEY_PREFIX,
            secondPrefix: LONG_KEY_PREFIX,
          }
        : {}),
      ...(spaced ? { firstName: "Build Corp", secondName: "Build  Corp" } : {}),
      beforeContinuation: hold
        ? async () => {
            if (sessionStorage.getItem(continuation) !== "hold") return;
            await new Promise<void>((resolve) => {
              window.addEventListener(
                `${continuation}-release`,
                () => resolve(),
                {
                  once: true,
                },
              );
              sessionStorage.setItem(continuation, "held");
            });
          }
        : undefined,
      onRevoke({ organizationId, apiKeyId }) {
        const key = "ownsand-e2e-api-key-revokes";
        const requests = JSON.parse(sessionStorage.getItem(key) ?? "[]");
        sessionStorage.setItem(
          key,
          JSON.stringify([...requests, { organizationId, apiKeyId }]),
        );
      },
    });
  }
  const organizationMock =
    sessionStorage.getItem("ownsand-e2e-organization-uuid-case") === "true"
      ? organizationUuidTransport(mock)
      : mock;
  const lastKnownState = sessionStorage.getItem(
    "ownsand-e2e-sandbox-last-known-state",
  );
  const lastKnownStateCase = lastKnownStateCases.find(
    ({ name }) => name === lastKnownState,
  );
  const readLastKnownState = () =>
    lastKnownStateCases.find(
      ({ name }) =>
        name === sessionStorage.getItem(LAST_KNOWN_STATE_SWITCH_FIXTURE),
    )?.lastKnownState ?? lastKnownStateCase?.lastKnownState;
  const base = lastKnownStateCase
    ? withLastKnownState(organizationMock, readLastKnownState)
    : organizationMock;
  if (billingSeed === "suspended") {
    // The console hides Pause for an already paused sandbox. Simulate a
    // caller that invokes PauseSandbox directly against the same transport.
    window.pauseBillingSandbox = async () => {
      await createClient(SandboxService, base).pauseSandbox({
        organizationId: MOCK_IDS.acme,
        sandboxId: MOCK_IDS.runningSandbox,
      });
    };
  }
  const earlierAcceptance = createRouterTransport((router) => {
    router.rpc(MemberService.method.acceptInvitation, () => ({
      organization: { organizationId: MOCK_IDS.acme },
    }));
  });
  const binaryDetail = createApiTransport(
    window.location.origin,
    async () => "e2e-detail-token",
  );
  return {
    ...base,
    async unary(method, signal, timeout, header, input, contextValues) {
      const apiKeyListError = sessionStorage.getItem(
        "ownsand-e2e-api-key-list-error",
      );
      if (method.name === "ListApiKeys" && apiKeyListError !== null) {
        throw new ConnectError(apiKeyListError, Code.FailedPrecondition);
      }
      const apiKeyCreateError = sessionStorage.getItem(
        "ownsand-e2e-api-key-create-error",
      );
      if (method.name === "CreateApiKey" && apiKeyCreateError !== null) {
        throw new ConnectError(apiKeyCreateError, Code.InvalidArgument);
      }
      const meterMode = sessionStorage.getItem(DEVICE_METER_FIXTURE);
      const meterTransform =
        meterMode === "empty-vcpu"
          ? withEmptyVcpuMeter
          : meterMode === "small-nonzero"
            ? withSmallNonzeroMeter
            : undefined;
      if (
        meterTransform !== undefined &&
        (method.name === "GetDevice" || method.name === "ListDevices")
      ) {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        if (method.name === "GetDevice") {
          const { device } = response.message as GetDeviceResponse;
          if (device?.deviceId !== MOCK_IDS.buildBox) return response;
          return {
            ...response,
            message: {
              ...response.message,
              device: meterTransform(device),
            },
          } as typeof response;
        }
        const { devices } = response.message as ListDevicesResponse;
        return {
          ...response,
          message: {
            ...response.message,
            devices: devices.map((device) =>
              device.deviceId === MOCK_IDS.buildBox
                ? meterTransform(device)
                : device,
            ),
          },
        } as typeof response;
      }
      if (snapshotExportRefresh && method.name === "ExportSnapshot") {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        const { snapshot } =
          response.message as unknown as ExportSnapshotResponse;
        if (!snapshot) return response;
        snapshotExportStarted = true;
        return {
          ...response,
          message: {
            ...response.message,
            snapshot: {
              ...snapshot,
              exportState: SnapshotExportState.EXPORTING,
            },
          },
        };
      }
      if (snapshotExportStarted && method.name === "ListSnapshots") {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        const { snapshots } =
          response.message as unknown as ListSnapshotsResponse;
        if (
          snapshotExportRefresh === "hold-removal" &&
          sessionStorage.getItem(SNAPSHOT_EXPORT_REFRESH_FIXTURE) !== "released"
        ) {
          await holdRequest(SNAPSHOT_EXPORT_REFRESH_FIXTURE);
        }
        if (snapshotExportRefresh === "retain") {
          sessionStorage.setItem(SNAPSHOT_EXPORT_REFRESH_FIXTURE, "retained");
        }
        return {
          ...response,
          message: {
            ...response.message,
            snapshots:
              snapshotExportRefresh === "retain"
                ? snapshots.map((snapshot) => ({
                    ...snapshot,
                    exportState: SnapshotExportState.EXPORTING,
                  }))
                : [],
            nextPageToken: "",
          },
        };
      }
      const continuation = sessionStorage.getItem("ownsand-e2e-continuation");
      if (
        continuation !== null &&
        method.name === methodName &&
        (method.name === "ListMembers" || method.name === "ListSnapshots")
      ) {
        const request = input as typeof input & { pageToken: string };
        const tokens = ["", "page-2", "page-3", "empty"];
        const page = tokens.indexOf(request.pageToken);
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          { ...request, pageToken: "" },
          contextValues,
        );
        if (!signal?.aborted) {
          const count = recordToken(
            "ownsand-e2e-page-tokens",
            request.pageToken,
          );
          if (count > 8)
            throw new ConnectError("Too many pages", Code.InvalidArgument);
          // A stale token: the server rejects the continuation, not the list.
          if (continuation === "reject" && page === 1)
            throw new ConnectError("Invalid page token", Code.InvalidArgument);
        }
        const field = method.name === "ListMembers" ? "members" : "snapshots";
        const rows = (response.message as unknown as Record<string, unknown[]>)[
          field
        ]!;
        const repeated =
          (page === 1 && continuation === "repeat") ||
          (page === 2 && continuation === "cycle");
        return {
          ...response,
          message: {
            ...response.message,
            [field]: rows.slice(page, page + 1),
            nextPageToken: repeated ? tokens[1] : (tokens[page + 1] ?? ""),
          },
        };
      }
      if (
        snapshotCollision &&
        (method.name === "DeleteSnapshot" ||
          method.name === "ExportSnapshot" ||
          method.name === "CreateTemplate")
      ) {
        const { organizationId, snapshotId } = input as {
          organizationId: string;
          snapshotId: string;
        };
        const key = `${SNAPSHOT_COLLISION_FIXTURE}-requests`;
        const requests = JSON.parse(sessionStorage.getItem(key) ?? "[]");
        requests.push({ method: method.name, organizationId, snapshotId });
        sessionStorage.setItem(key, JSON.stringify(requests));
      }
      if (
        (method.name === "GetSandbox" || method.name === "GetDevice") &&
        sessionStorage.getItem("ownsand-e2e-empty-detail") === method.name
      ) {
        return binaryDetail.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      }
      if (sandboxListScope && method.name === "ListDevices") {
        const { organizationId, pageToken = "" } = input as {
          organizationId: string;
          pageToken?: string;
        };
        if (sandboxListScope.startsWith(`${organizationId}:`)) {
          recordToken(sandboxListDeviceCalls, pageToken);
        }
      }
      if (sandboxListScope && method.name === "ListSandboxes") {
        const {
          organizationId,
          includeEnded = false,
          pageToken = "",
        } = input as ListSandboxesRequest;
        if (
          !pageToken &&
          sandboxListScope === `${organizationId}:${includeEnded}`
        ) {
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          if (!signal?.aborted) {
            recordToken(`${sandboxListHoldKey}-requests`, pageToken);
            if (!heldSandboxList) {
              heldSandboxList = true;
              // Prepare the response now so it cannot include a later create.
              await new Promise<void>((resolve) => {
                window.addEventListener(
                  `${sandboxListHoldKey}-release`,
                  () => resolve(),
                  { once: true },
                );
                sessionStorage.setItem(`${sandboxListHoldKey}-state`, "held");
              });
              sessionStorage.setItem(
                `${sandboxListHoldKey}-state`,
                signal?.aborted ? "aborted" : "released",
              );
            }
          }
          return response;
        }
      }
      if (method.name === "ListSnapshots" || method.name === "ListTemplates") {
        const key = `ownsand-e2e-hold-initial-${method.name}`;
        const state = sessionStorage.getItem(key);
        const { organizationId, pageToken = "" } = input as {
          organizationId: string;
          pageToken?: string;
        };
        if (
          organizationId === MOCK_IDS.acme &&
          pageToken === "" &&
          (state === "hold" || state === "held")
        ) {
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          // Strict Mode may abort the first request before it can be held.
          if (!signal?.aborted && sessionStorage.getItem(key) !== "released") {
            await new Promise<void>((resolve) => {
              window.addEventListener(
                `${key}-release`,
                () => {
                  sessionStorage.setItem(key, "released");
                  resolve();
                },
                { once: true },
              );
              sessionStorage.setItem(key, "held");
            });
          }
          return response;
        }
      }
      const writeKey = `ownsand-e2e-hold-write-${method.name}`;
      if (sessionStorage.getItem(writeKey) === "hold") {
        await holdRequest(writeKey);
        if (sessionStorage.getItem(writeKey) === "denied") {
          throw new ConnectError(
            "Snapshot action denied",
            Code.PermissionDenied,
          );
        }
        sessionStorage.setItem(writeKey, "released");
      }
      const staleTemplateDelete = "ownsand-e2e-stale-template-delete";
      if (
        method.name === "DeleteTemplate" &&
        sessionStorage.getItem(staleTemplateDelete) === "true"
      ) {
        sessionStorage.removeItem(staleTemplateDelete);
        // Simulate another caller deleting the template before confirmation.
        await base.unary(method, signal, timeout, header, input, contextValues);
      }
      if (
        method.name === "ListSnapshots" &&
        sessionStorage.getItem("ownsand-e2e-snapshot-export-failed") === "true"
      ) {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        const { snapshots } =
          response.message as unknown as ListSnapshotsResponse;
        return {
          ...response,
          message: {
            ...response.message,
            snapshots: snapshots.map((snapshot) =>
              snapshot.snapshotId === MOCK_IDS.snapshot
                ? {
                    ...snapshot,
                    exportState: SnapshotExportState.EXPORT_FAILED,
                  }
                : snapshot,
            ),
          },
        };
      }
      if (
        method.name === "ListTemplates" &&
        (heldTemplateFirstPage ||
          sessionStorage.getItem(templateFirstPage) === "hold")
      ) {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        // Ignore the request React Strict Mode aborts on its test mount.
        if (signal?.aborted) return response;
        const { pageToken } = input as { pageToken: string };
        recordToken("ownsand-e2e-template-list-tokens", pageToken);
        if (heldTemplateFirstPage) return response;

        heldTemplateFirstPage = true;
        // Deliver the pre-create page even after cancellation.
        await holdRequest(templateFirstPage);
        sessionStorage.setItem(templateFirstPage, "delivered");
        return response;
      }
      if (holdTemplateCreate && method.name === "CreateTemplate") {
        await holdRequest("ownsand-e2e-template-create");
        return base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      }
      if (
        method.name === sessionStorage.getItem("ownsand-e2e-tracked-mutation")
      ) {
        recordToken("ownsand-e2e-mutation-calls", method.name);
        if (
          method.name === "CreateSandbox" ||
          method.name === "ReplaceDeviceLimits" ||
          method.name === "RemoveMember" ||
          method.name === "TransferOwnership"
        ) {
          recordToken(
            "ownsand-e2e-resource-mutation-inputs",
            toJsonString(method.input, create(method.input, input), {
              alwaysEmitImplicit: true,
            }),
          );
        }
      }
      const deviceReadback = "ownsand-e2e-device-readback";
      if (
        method.name === "GetDevice" &&
        sessionStorage.getItem(deviceReadback) === "hold"
      ) {
        await new Promise<void>((resolve) => {
          window.addEventListener(
            `${deviceReadback}-release`,
            () => resolve(),
            {
              once: true,
            },
          );
          sessionStorage.setItem(deviceReadback, "held");
        });
        sessionStorage.setItem(deviceReadback, "released");
      }
      if (method.name === "GetDevice") {
        const diskFixture = sessionStorage.getItem(
          "ownsand-e2e-device-disk-limit",
        );
        if (diskFixture !== null) {
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          const { device } = response.message as GetDeviceResponse;
          if (device?.deviceId === MOCK_IDS.buildBox) {
            return {
              ...response,
              message: {
                ...response.message,
                device: {
                  ...device,
                  name: "box",
                  state: DeviceState.ONLINE,
                  agentVersion: "0.1.0",
                  capabilities: {
                    ...device.capabilities,
                    logicalCpuCount: 8,
                    memoryMib: 4096n,
                    freeDiskBytes: 0n,
                  },
                  limits: {
                    ...device.limits,
                    vcpuCount: 8,
                    memoryMib: 4096n,
                    diskGib: diskFixture === "max" ? MAX_INT64 : 100n,
                    vcpuOvercommitPercent: 100,
                  },
                  effectiveVcpuLimitCount: 8n,
                  allocation: {
                    ...device.allocation,
                    vcpuTotalCount: 8n,
                    memoryMib: 4096n,
                    diskGib: 0n,
                  },
                },
              },
            };
          }
          return response;
        }
        const name = sessionStorage.getItem("ownsand-e2e-device-name");
        const agentVersion = sessionStorage.getItem(
          "ownsand-e2e-agent-version",
        );
        if (name !== null || agentVersion !== null) {
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          const { device } = response.message as GetDeviceResponse;
          if (device?.deviceId === MOCK_IDS.buildBox) {
            return {
              ...response,
              message: {
                ...response.message,
                device: {
                  ...device,
                  ...(name === null ? {} : { name }),
                  ...(agentVersion === null ? {} : { agentVersion }),
                },
              },
            };
          }
          return response;
        }
      }
      const isFixturePage =
        pagination !== undefined && method.name === methodName;
      if (method.name === refreshList || isFixturePage) {
        const code = sessionStorage.getItem("ownsand-e2e-refresh-error");
        const { pageToken } = input as { pageToken?: string };
        if (code !== null && pageToken === "") {
          if (isFixturePage) recordToken("ownsand-e2e-page-tokens", pageToken);
          throw new ConnectError(
            "Synthetic full refresh failure",
            Number(code) as Code,
          );
        }
      }
      if (method.name === "ListMembers" && refreshList === "ListMembers") {
        const excluded = sessionStorage.getItem("ownsand-e2e-excluded-member");
        const owner = sessionStorage.getItem("ownsand-e2e-roster-owner");
        const deferred = sessionStorage.getItem("ownsand-e2e-deferred-member");
        if (excluded !== null || owner !== null || deferred !== null) {
          const request = input as typeof input & { pageToken: string };
          const continuation = deferred !== null && request.pageToken !== "";
          if (continuation) await failContinuationIfConfigured();
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            deferred === null ? request : { ...request, pageToken: "" },
            contextValues,
          );
          const { members, nextPageToken } =
            response.message as ListMembersResponse;
          return {
            ...response,
            message: {
              ...response.message,
              members: members
                .filter(({ userId }) => userId !== excluded)
                .filter(
                  ({ userId }) =>
                    deferred === null || (userId === deferred) === continuation,
                )
                .map((member) =>
                  member.userId === owner
                    ? { ...member, role: Role.OWNER }
                    : owner !== null && member.role === Role.OWNER
                      ? { ...member, role: Role.ADMIN }
                      : member,
                ),
              nextPageToken:
                deferred === null
                  ? nextPageToken
                  : continuation
                    ? ""
                    : CONTINUATION,
            },
          };
        }
      }
      if (credential && method.name === credential.create) {
        await holdCredentialRequest("create");
        if (sessionStorage.getItem("ownsand-e2e-credential-create-fails")) {
          throw new ConnectError(
            "Synthetic create failure",
            Code.InvalidArgument,
          );
        }
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        credentialCreated = true;
        return {
          ...response,
          message: {
            ...response.message,
            [credential.secret]:
              sessionStorage.getItem("ownsand-e2e-credential-secret") ??
              credential.fixture,
          },
        };
      }
      if (credential && method.name === credentialList) {
        const afterCreate = credentialCreated;
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        // Ignore the request React Strict Mode aborts on its test mount.
        if (signal?.aborted) return response;
        const token = (input as typeof input & { pageToken: string }).pageToken;
        recordToken("ownsand-e2e-credential-tokens", token);
        if (holdRefresh) {
          if (afterCreate && !heldRefresh) {
            heldRefresh = true;
            await holdCredentialRequest("refresh");
            throw new ConnectError("Synthetic refresh failure", Code.Internal);
          }
          return response;
        }
        if (afterCreate) return response;

        // Deliver the empty pre-create page even if the client cancels it.
        await holdCredentialRequest("list");
        sessionStorage.setItem("ownsand-e2e-credential-list", "delivered");
        return {
          ...response,
          message: {
            ...response.message,
            [credential.rows]: [],
            nextPageToken: "",
          },
        };
      }
      if (
        billingSeed !== null &&
        method.name === "GetBillingStatus" &&
        sessionStorage.getItem("ownsand-e2e-billing-status-result") !== null
      ) {
        return billingRefresh.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      }
      if (
        sessionStorage.getItem("ownsand-e2e-billing-account-relinked") ===
          "true" &&
        (method.name === "GetBillingStatus" ||
          method.name === "GetBillingUsage")
      ) {
        // Simulates a relink between two reads: the first status still names
        // the earlier account, while usage and every later status name the
        // new one.
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        const reads = recordToken(
          `ownsand-e2e-billing-${method.name === "GetBillingStatus" ? "status" : "usage"}-reads`,
          "",
        );
        const relinked =
          method.name === "GetBillingUsage" || reads > 1
            ? { billingAccountId: MOCK_IDS.labBillingAccount }
            : {};
        return {
          ...response,
          message: {
            ...response.message,
            ...relinked,
            ...(method.name === "GetBillingUsage"
              ? { billingAccountName: "Research lab credits" }
              : {}),
          },
        };
      }
      if (method.name === "ListLinkableBillingAccounts") {
        const holdKey = "ownsand-e2e-billing-list-initial";
        if (sessionStorage.getItem(holdKey) === "hold") {
          await new Promise<void>((resolve) => {
            window.addEventListener(`${holdKey}-release`, () => resolve(), {
              once: true,
            });
            sessionStorage.setItem(holdKey, "held");
          });
        }
        const code = sessionStorage.getItem("ownsand-e2e-billing-list-error");
        if (code !== null) {
          throw new ConnectError(
            "Synthetic billing list failure",
            Number(code) as Code,
          );
        }
        const removeFirst =
          sessionStorage.getItem("ownsand-e2e-billing-list-remove-first") ===
          "true";
        const removeAll =
          sessionStorage.getItem("ownsand-e2e-billing-list-remove-all") ===
          "true";
        const renamed = sessionStorage.getItem(
          "ownsand-e2e-billing-list-rename-first",
        );
        if (removeAll || removeFirst || renamed !== null) {
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          const { billingAccounts } =
            response.message as unknown as ListLinkableBillingAccountsResponse;
          return {
            ...response,
            message: {
              ...response.message,
              billingAccounts: removeAll
                ? []
                : removeFirst
                  ? billingAccounts.slice(1)
                  : billingAccounts.map((account, index) =>
                      index === 0 && renamed !== null
                        ? { ...account, name: renamed }
                        : account,
                    ),
            },
          };
        }
      }
      if (method.name === "UnlinkBillingAccount") {
        const request = input as UnlinkBillingAccountRequest;
        recordToken(
          "ownsand-e2e-billing-unlink-requests",
          request.expectedBillingAccountId ?? "",
        );
      }
      if (method.name === "LinkBillingAccount") {
        const { billingAccountId } =
          input as unknown as LinkBillingAccountRequest;
        recordToken("ownsand-e2e-billing-link-requests", billingAccountId);
      }
      const leaveRole = sessionStorage.getItem("ownsand-e2e-leave-role");
      if (leaveRole !== null && method.name === "GetOrganization") {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        const { organization } = response.message as GetOrganizationResponse;
        if (organization?.organizationId !== MOCK_IDS.northwind)
          return response;
        return {
          ...response,
          message: {
            ...response.message,
            organization: {
              ...organization,
              callerRole: Number(leaveRole) as Role,
            },
          },
        };
      }
      if (leaveRole !== null && method.name === "RemoveMember") {
        const { organizationId, userId } = input as RemoveMemberRequest;
        recordToken(
          "ownsand-e2e-leave-requests",
          JSON.stringify({ organizationId, userId }),
        );
        if (
          Number(leaveRole) === Role.OWNER &&
          organizationId === MOCK_IDS.northwind &&
          userId === MOCK_USER
        ) {
          throw new ConnectError(
            "the owner must transfer ownership before leaving",
            Code.FailedPrecondition,
          );
        }
      }
      if (method.name === "ListOrganizations") {
        await failOrganizationListIfConfigured();
        const holdInitialKey = "ownsand-e2e-hold-initial-ListOrganizations";
        const holdInitialState = sessionStorage.getItem(holdInitialKey);
        if (holdInitialState === "hold" || holdInitialState === "held") {
          // Capture the rows first, then deliver them only after the test
          // releases the hold, so a test can inspect the page while the
          // organization list is still loading.
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          // Strict Mode may abort the first request before it can be held.
          if (
            !signal?.aborted &&
            sessionStorage.getItem(holdInitialKey) !== "released"
          ) {
            await new Promise<void>((resolve) => {
              window.addEventListener(
                `${holdInitialKey}-release`,
                () => {
                  sessionStorage.setItem(holdInitialKey, "released");
                  resolve();
                },
                { once: true },
              );
              sessionStorage.setItem(holdInitialKey, "held");
            });
          }
          return response;
        }
        if (
          sessionStorage.getItem("ownsand-e2e-organization-refresh") === "true"
        ) {
          const { pageToken = "" } = input as { pageToken?: string };
          // Capture the rows before holding delivery. Ignore cancellation of
          // the held response to show that its late arrival cannot win.
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          signal?.throwIfAborted();
          recordToken("ownsand-e2e-organization-refresh-tokens", pageToken);
          await holdOrganizationRefreshStep("list");
          return response;
        }
      }
      if (
        method.name === "CreateOrganization" ||
        method.name === "AcceptInvitation"
      ) {
        await holdOrganizationRefreshStep("mutation");
      }
      if (method.name === "CreateOrganization") {
        const reply = sessionStorage.getItem(
          "ownsand-e2e-organization-create-reply",
        );
        if (reply !== null) {
          const countKey = "ownsand-e2e-organization-create-count";
          sessionStorage.setItem(
            countKey,
            String(Number(sessionStorage.getItem(countKey)) + 1),
          );
          if (reply === "record") {
            sessionStorage.setItem(
              "ownsand-e2e-organization-create-name",
              (input as { name: string }).name,
            );
            return base.unary(
              method,
              signal,
              timeout,
              header,
              input,
              contextValues,
            );
          }
          if (reply === "late-missing-organization") {
            await new Promise<void>((resolve) => {
              window.addEventListener(
                "ownsand-e2e-release-organization-create",
                () => resolve(),
                {
                  once: true,
                },
              );
            });
          }
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          const { organization } =
            response.message as unknown as CreateOrganizationResponse;
          return {
            ...response,
            message: {
              ...response.message,
              organization:
                reply === "empty-id" && organization
                  ? { ...organization, organizationId: "" }
                  : undefined,
            },
          };
        }
      }
      if (
        method.name === "AcceptInvitation" &&
        sessionStorage.getItem("ownsand-e2e-acceptance") === "hold"
      ) {
        await new Promise<void>((resolve) => {
          window.addEventListener(
            "ownsand-e2e-release-acceptance",
            () => resolve(),
            {
              once: true,
            },
          );
          sessionStorage.setItem("ownsand-e2e-acceptance", "held");
        });
        return earlierAcceptance.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      }
      if (method.name === "AcceptInvitation") {
        const mode = sessionStorage.getItem("ownsand-e2e-accept-response");
        if (mode !== null) {
          const count = Number(
            sessionStorage.getItem("ownsand-e2e-accept-count"),
          );
          sessionStorage.setItem("ownsand-e2e-accept-count", String(count + 1));
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          if (mode === "hold") {
            await new Promise<void>((resolve) => {
              window.addEventListener(
                "ownsand-e2e-release-accept",
                () => resolve(),
                {
                  once: true,
                },
              );
              sessionStorage.setItem("ownsand-e2e-accept-held", "true");
            });
          }
          const { organization } =
            response.message as unknown as AcceptInvitationResponse;
          return {
            ...response,
            message: {
              ...response.message,
              organization:
                mode === "empty-id" && organization
                  ? { ...organization, organizationId: "" }
                  : undefined,
            },
          };
        }
      }
      if (
        pageInvitations &&
        method.name === "CreateInvitation" &&
        sessionStorage.getItem("ownsand-e2e-hold-invitation") === "true"
      ) {
        await new Promise<void>((resolve) => {
          window.addEventListener(
            "ownsand-e2e-release-invitation",
            () => resolve(),
            { once: true },
          );
          sessionStorage.setItem("ownsand-e2e-invitation-held", "true");
        });
      }
      if (pageInvitations && method.name === "RevokeInvitation") {
        const { organizationId, invitationId } =
          input as unknown as RevokeInvitationRequest;
        sessionStorage.setItem(
          "ownsand-e2e-revoked-invitation",
          JSON.stringify({ organizationId, invitationId }),
        );
      }
      if (pageSources && method.name === "CreateSandbox") {
        const { source } = input as unknown as CreateSandboxRequest;
        sessionStorage.setItem(
          "ownsand-e2e-created-source",
          JSON.stringify(source?.source),
        );
      }
      if (pageSources && method.name === "CreateTemplate") {
        const { snapshotId } = input as unknown as CreateTemplateRequest;
        sessionStorage.setItem(
          "ownsand-e2e-template-source-snapshot",
          snapshotId,
        );
      }
      if (createResponse !== null && method.name === "CreateSandbox") {
        createAttempts += 1;
        sessionStorage.setItem(
          "ownsand-e2e-create-attempts",
          String(createAttempts),
        );
        if (createResponse === "invalid") {
          throw new ConnectError(
            "Change the team label.",
            Code.InvalidArgument,
          );
        }
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        const { sandbox } =
          response.message as unknown as CreateSandboxResponse;
        if (!sandbox) throw new Error("The mock create returned no sandbox");
        creates.push({
          request: toJsonString(
            CreateSandboxRequestSchema,
            create(
              CreateSandboxRequestSchema,
              input as unknown as CreateSandboxRequest,
            ),
          ),
          sandboxId: sandbox.sandboxId,
        });
        sessionStorage.setItem("ownsand-e2e-creates", JSON.stringify(creates));
        if (
          (createResponse === "lost" && creates.length === 1) ||
          (createResponse === "lost-twice" && creates.length <= 2) ||
          (createResponse === "lost-unauthenticated" && creates.length === 1) ||
          (createResponse === "lost-invalid" && creates.length === 1)
        ) {
          throw new ConnectError("Response lost", Code.Unavailable);
        }
        if (createResponse === "lost-unauthenticated" && creates.length === 2) {
          // The session ended before the replay.
          throw new ConnectError("Session expired", Code.Unauthenticated);
        }
        if (createResponse === "lost-invalid" && creates.length === 2) {
          // The replay was rejected after the first delivery was lost.
          throw new ConnectError(
            "Change the team label.",
            Code.InvalidArgument,
          );
        }
        if (createResponse === "held-lost" && creates.length === 1) {
          await new Promise<void>((resolve) => {
            window.addEventListener(
              "ownsand-e2e-release-create",
              () => resolve(),
              { once: true },
            );
          });
          throw new ConnectError("Response lost", Code.Unavailable);
        }
        if (creates.length > 1 || createResponse === "valid") return response;
        if (createResponse === "held" || createResponse === "held-valid") {
          await new Promise<void>((resolve) => {
            window.addEventListener(
              "ownsand-e2e-release-create",
              () => resolve(),
              { once: true },
            );
          });
        }
        if (createResponse === "held-valid") return response;
        return {
          ...response,
          message: {
            ...response.message,
            sandbox:
              createResponse === "empty-id"
                ? { ...sandbox, sandboxId: "" }
                : undefined,
          },
        };
      }
      if (
        pageSources &&
        (method.name === "ListSnapshots" || method.name === "ListTemplates")
      ) {
        const { pageToken = "" } = input as { pageToken?: string };
        const requestCount = recordToken(
          `ownsand-e2e-${method.name}-tokens`,
          pageToken,
        );
        const exportPhase =
          method.name === "ListSnapshots"
            ? sessionStorage.getItem("ownsand-e2e-snapshot-export-phase")
            : null;
        if (
          pageToken !== "" &&
          sessionStorage.getItem("ownsand-e2e-source-fault") === method.name
        ) {
          await failContinuationIfConfigured();
        }
        const sourceState =
          refreshTemplateSource && method.name === "ListSnapshots"
            ? sessionStorage.getItem(templateSourceStateKey)
            : null;
        if (sourceState === "transient") {
          throw new ConnectError("Snapshot refresh failed", Code.Unavailable);
        }
        if (sourceState === "terminal") {
          throw new ConnectError(
            "Snapshot access removed",
            Code.PermissionDenied,
          );
        }
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          pageCollidingSnapshots && method.name === "ListSnapshots"
            ? { ...input, pageSize: 2 }
            : input,
          contextValues,
        );
        if (
          pageCollidingSnapshots &&
          method.name === "ListSnapshots" &&
          pageToken !== "" &&
          !signal?.aborted &&
          sessionStorage.getItem(snapshotSourceContinuation) === "hold"
        ) {
          await holdRequest(snapshotSourceContinuation);
          sessionStorage.setItem(snapshotSourceContinuation, "released");
        }
        if (
          pageSourcePickerTemplates &&
          method.name === "ListTemplates" &&
          pageToken !== "" &&
          !signal?.aborted &&
          sessionStorage.getItem(sourcePickerTemplatesKey) === "hold"
        ) {
          await holdRequest(sourcePickerTemplatesKey);
          sessionStorage.setItem(sourcePickerTemplatesKey, "released");
        }
        if (sourceState !== null) {
          const page = response.message as unknown as ListSnapshotsResponse;
          if (pageToken !== "") {
            if (!templateSource) throw new Error("Missing fixture snapshot");
            return {
              ...response,
              message: {
                ...response.message,
                snapshots: [templateSource],
                nextPageToken: "",
              },
            };
          }
          const [source, companion] = page.snapshots;
          if (!source || !companion)
            throw new Error("Missing fixture snapshots");
          templateSource = source;
          // A settling row makes the management page poll while the form is open.
          const pollingRow = { ...companion, state: SnapshotState.CREATING };
          const snapshots =
            sourceState === "partial"
              ? [pollingRow]
              : sourceState === "missing"
                ? []
                : sourceState === "non-ready"
                  ? [{ ...source, state: SnapshotState.FAILED }]
                  : sourceState === "ready"
                    ? [source]
                    : [source, pollingRow];
          return {
            ...response,
            message: {
              ...response.message,
              snapshots,
              nextPageToken:
                sourceState === "partial" ? page.nextPageToken : "",
            },
          };
        }
        if (pageToken === "") return response;
        if (method.name === "ListTemplates") {
          const { templates } =
            response.message as unknown as ListTemplatesResponse;
          const template = templates[0];
          if (template)
            sessionStorage.setItem(
              "ownsand-e2e-later-template",
              template.templateId,
            );
          return response;
        }
        const { snapshots } =
          response.message as unknown as ListSnapshotsResponse;
        const snapshot = snapshots[0];
        if (!snapshot) return response;
        sessionStorage.setItem(
          "ownsand-e2e-later-snapshot",
          snapshot.snapshotId,
        );
        if (exportPhase !== "exporting") {
          const completionTokenKey = "ownsand-e2e-snapshot-completion-token";
          if (
            exportPhase === "complete" &&
            snapshot.exportState === SnapshotExportState.NOT_EXPORTED &&
            !signal?.aborted &&
            sessionStorage.getItem(completionTokenKey) === null
          ) {
            sessionStorage.setItem(completionTokenKey, pageToken);
            sessionStorage.setItem(
              "ownsand-e2e-snapshot-completion-request-count",
              String(requestCount),
            );
          }
          return response;
        }
        return {
          ...response,
          message: {
            ...response.message,
            snapshots: [
              { ...snapshot, exportState: SnapshotExportState.EXPORTING },
              ...snapshots.slice(1),
            ],
          },
        };
      }
      if (
        method.name !== methodName ||
        (!pageDevices && !pageInvitations && pagination === undefined)
      ) {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        const timestampKey = "ownsand-e2e-organization-timestamps";
        if (
          (method.name === "CreateOrganization" ||
            method.name === "GetOrganization") &&
          sessionStorage.getItem(timestampKey) === "true"
        ) {
          const { organization } = response.message as
            CreateOrganizationResponse | GetOrganizationResponse;
          if (organization?.createTime !== undefined) {
            sessionStorage.setItem(
              `${timestampKey}-${method.name}-${organization.organizationId}`,
              String(timestampMs(organization.createTime)),
            );
          }
        }
        return response;
      }
      const request = input as typeof input & { pageToken?: string };
      const token = request.pageToken ?? "";
      recordToken("ownsand-e2e-page-tokens", token);
      const nextPageToken =
        sessionStorage.getItem("ownsand-e2e-paged-next-token") ?? CONTINUATION;
      if (token !== "") {
        if (pagination !== undefined && token !== nextPageToken) {
          throw new ConnectError(
            "Unexpected continuation token",
            Code.InvalidArgument,
          );
        }
        await failContinuationIfConfigured();
      } else if (
        methodName === "ListSandboxes" &&
        sessionStorage.getItem("ownsand-e2e-sandbox-first-page-error") ===
          "true"
      ) {
        throw new ConnectError("Synthetic first page failure", Code.Internal);
      }

      const invitationRefresh = "ownsand-e2e-invitation-revoke-refresh";
      if (
        pageInvitations &&
        sessionStorage.getItem(invitationRefresh) === "hold"
      ) {
        await holdRequest(invitationRefresh);
      }
      const invitationResult = pageInvitations
        ? sessionStorage.getItem(invitationRefresh)
        : null;
      if (invitationResult === "missing" || invitationResult === "defer") {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          { ...request, pageToken: "" },
          contextValues,
        );
        const { invitations } = response.message as ListInvitationsResponse;
        return {
          ...response,
          message: {
            ...response.message,
            invitations: invitations.filter(
              ({ secretPrefix }) =>
                (secretPrefix === "osi_7f3a") === (token !== ""),
            ),
            nextPageToken:
              invitationResult === "defer" && token === "" ? CONTINUATION : "",
          },
        };
      }

      if (pagination === undefined) {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        if (pageInvitations && token !== "") {
          const { invitations } =
            response.message as unknown as ListInvitationsResponse;
          const later = invitations[0];
          if (later) {
            sessionStorage.setItem(
              "ownsand-e2e-later-invitation",
              later.invitationId,
            );
          }
        }
        return response;
      }
      const { field, firstPageSize } = pagination;
      const response = await base.unary(
        method,
        signal,
        timeout,
        header,
        { ...request, pageToken: "" },
        contextValues,
      );
      if (
        methodName === "ListSandboxes" &&
        sessionStorage.getItem("ownsand-e2e-sandbox-creating") === "true"
      ) {
        const { sandboxes } = response.message as ListSandboxesResponse;
        sandboxes[0]!.state = SandboxState.CREATING;
      }
      const rows = (response.message as unknown as Record<string, unknown[]>)[
        field
      ]!;
      const message =
        token === ""
          ? {
              ...response.message,
              [field]: rows.slice(0, firstPageSize),
              nextPageToken,
            }
          : {
              ...response.message,
              [field]: rows.slice(firstPageSize),
              nextPageToken: "",
            };
      return { ...response, message };
    },
  };
}
