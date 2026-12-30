// SPDX-License-Identifier: Apache-2.0
import { createConnectTransport as realTransport } from "console-real-connect";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import {
  OrganizationKind,
  OrganizationRole,
  OrganizationService,
} from "@delino/accounts-protos/v1/organization_pb";
import {
  resource,
  ownsandResource,
  sandrunResource,
  sandcrewResource,
  sandflowResource,
} from "../../src/config.ts";
import { MOCK_IDS } from "../../../../packages/console-ownsand/src/mock/mock-api.ts";
import { createMockTransport as ownsand } from "../../../../packages/console-ownsand/e2e/pagination-mock.ts";
import { MOCK_IDS as sandrunIds } from "../../../../packages/console-sandrun/src/mock/mock-api.ts";
import { createMockTransport as sandrun } from "../../../../packages/console-sandrun/e2e/profile-integration-mock.ts";
import { browserTransport as sandcrew } from "../../../../packages/console-sandcrew/src/mock/browser.ts";
import { MOCK_IDS as sandcrewIds } from "../../../../packages/console-sandcrew/src/mock/mock-api.ts";
import { WorkflowService } from "../../../../protos/delino/sandflow/v1/sandflow_pb.ts";

// The product seeds predate the shared directory. Give the fixtures the same
// IDs before seeding until they use one shared set of organizations.
const shared = { acme: MOCK_IDS.acme, northwind: MOCK_IDS.northwind };

function directory() {
  Object.assign(sandrunIds, shared);
  Object.assign(sandcrewIds, { ...shared, globex: sandrunIds.globex });
  const userId = "mock-user-owner";
  const membership = {
    membershipId: "owner",
    userId,
    role: OrganizationRole.OWNER,
  };
  const personal = {
    organizationId: "0193a000-0000-7000-8000-000000000010",
    slug: "personal",
    name: "Personal",
    kind: OrganizationKind.PERSONAL,
    membership,
  };
  const acme = {
    organizationId: shared.acme,
    slug: "acme",
    // Tests replace the name to check how pages lay it out.
    name: sessionStorage.getItem("console.organizationName") ?? "Acme Robotics",
    kind: OrganizationKind.TEAM,
    membership: {
      ...membership,
      membershipId: "team",
      role: sessionStorage.getItem("console.revoked")
        ? OrganizationRole.MEMBER
        : OrganizationRole.OWNER,
    },
  };
  const northwind = {
    ...acme,
    organizationId: shared.northwind,
    slug: "northwind",
    name: "Northwind Labs",
    membership: { ...membership, membershipId: "northwind" },
  };
  return createRouterTransport((router) =>
    router.service(OrganizationService, {
      ensurePersonalOrganization: () => ({ organization: personal }),
      listOrganizationInvitations: () => ({}),
      listOrganizationMembers: () => ({
        members: [
          membership,
          {
            membershipId: "member",
            userId: "mock-user-member",
            role: OrganizationRole.MEMBER,
          },
        ],
      }),
      listOrganizations: () => ({
        organizations: [
          personal,
          acme,
          northwind,
          {
            ...acme,
            organizationId: sandrunIds.globex,
            slug: "globex",
            name: "Globex",
            membership: { ...membership, membershipId: "globex" },
          },
        ],
      }),
    }),
  );
}

// Strict Mode may construct the transport twice. Keep one mock backend per
// origin for the lifetime of the document, including its request recorders.
const backends = new Map<string, Transport>();

export function createConnectTransport(
  options: Parameters<typeof realTransport>[0],
): Transport {
  const { baseUrl } = options;
  if (
    window.moduleFixture ||
    baseUrl === location.origin ||
    location.pathname.endsWith(".html")
  )
    return realTransport(options);
  let transport = backends.get(baseUrl);
  if (!transport) {
    transport = createBackend(baseUrl);
    backends.set(baseUrl, transport);
  }
  return transport;
}

function createBackend(baseUrl: string) {
  switch (baseUrl) {
    case resource:
      return directory();
    case ownsandResource:
      return ownsand();
    case sandrunResource:
      return sandrun({ runnerProfileCount: 201 });
    case sandcrewResource:
      return sandcrew();
    case sandflowResource:
      return createRouterTransport((router) =>
        router.service(WorkflowService, {
          listWorkflows: () => ({ workflows: [] }),
          listRunnerProfiles: () => ({ organizations: [] }),
        }),
      );
    default:
      throw new Error("Missing Console fixture for " + baseUrl);
  }
}
