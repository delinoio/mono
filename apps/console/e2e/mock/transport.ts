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
import { MOCK_IDS } from "../../products/ownsand/src/mock/mock-api.ts";
import { createMockTransport as ownsand } from "../../products/ownsand/e2e/pagination-mock.ts";
import { MOCK_IDS as sandrunIds } from "../../products/sandrun/src/mock/mock-api.ts";
import { createMockTransport as sandrun } from "../../products/sandrun/e2e/profile-integration-mock.ts";
import { browserTransport as sandcrew } from "../../products/sandcrew/src/mock/browser.ts";
import { MOCK_IDS as sandcrewIds } from "../../products/sandcrew/src/mock/mock-api.ts";
import { WorkflowService } from "../../../../protos/delino/sandflow/v1/sandflow_pb.ts";
import {
  CHAIN_KEY,
  EVENT_SPACING_KEY,
  eventSpacingFixture,
  fixtureFor,
  MEMORY_KEY,
  MEMORY_SEARCH_KEY,
  memoryFixture,
  RUN_PAGED_KEY,
  RUN_PICKER_KEY,
  runFixture,
  runPagedFixture,
  runPickerFixture,
} from "../sandflow/run-fixture.ts";

// The product seeds predate the shared directory. Give the fixtures the same
// IDs before seeding until they use one shared set of organizations.
const shared = { acme: MOCK_IDS.acme, northwind: MOCK_IDS.northwind };

function directory() {
  Object.assign(sandrunIds, shared);
  Object.assign(sandcrewIds, { ...shared, globex: sandrunIds.globex });
  const userId =
    sessionStorage.getItem("console.viewerUserId") ?? "mock-user-owner";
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
  const organizations = [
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
  ];
  return createRouterTransport((router) =>
    router.service(OrganizationService, {
      ensurePersonalOrganization: () => ({ organization: personal }),
      listOrganizationInvitations: () => ({}),
      listOrganizationMembers: ({ organizationId }) => {
        const organization = organizations.find(
          (entry) => entry.organizationId === organizationId,
        );
        if (!organization) return { members: [] };
        const members = [
          organization.membership,
          {
            membershipId: "member",
            userId: "mock-user-member",
            role: OrganizationRole.MEMBER,
          },
        ];
        const memberCount = Number(
          sessionStorage.getItem("console.memberCount") ?? "0",
        );
        for (let index = members.length + 1; index <= memberCount; index++) {
          members.push({
            membershipId: `member-${index}`,
            userId: `mock-user-${index}`,
            role: OrganizationRole.MEMBER,
          });
        }
        return { members };
      },
      listOrganizations: () => ({ organizations }),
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
    case sandflowResource: {
      const chain = runFixture(sessionStorage.getItem(CHAIN_KEY));
      const fixture = chain ? fixtureFor(chain) : null;
      const picker = sessionStorage.getItem(RUN_PICKER_KEY)
        ? runPickerFixture()
        : null;
      const paged = sessionStorage.getItem(RUN_PAGED_KEY)
        ? runPagedFixture()
        : null;
      const spacing = sessionStorage.getItem(EVENT_SPACING_KEY)
        ? eventSpacingFixture()
        : null;
      const workflow = paged?.workflow ?? picker?.workflow ?? fixture?.workflow;
      const workflows = spacing ?? (workflow ? [workflow] : []);
      const runs = spacing
        ? []
        : paged
          ? paged.pages.flat()
          : (picker?.runs ?? (fixture ? [fixture.run] : []));
      return createRouterTransport((router) =>
        router.service(WorkflowService, {
          listWorkflows: () => ({
            workflows,
          }),
          listMemory: async ({ query }) => {
            if (sessionStorage.getItem(MEMORY_KEY) === "hold") {
              await new Promise<void>((resolve) => {
                window.addEventListener(
                  `${MEMORY_KEY}-release`,
                  () => resolve(),
                  { once: true },
                );
                sessionStorage.setItem(`${MEMORY_KEY}-held`, "true");
              });
            }
            const memories =
              sessionStorage.getItem(MEMORY_KEY) === "loaded"
                ? memoryFixture()
                : [];
            if (!query) return { memories };
            if (sessionStorage.getItem(MEMORY_SEARCH_KEY) === "hold") {
              await new Promise<void>((resolve) => {
                window.addEventListener(
                  `${MEMORY_SEARCH_KEY}-release`,
                  () => resolve(),
                  { once: true },
                );
                sessionStorage.setItem(`${MEMORY_SEARCH_KEY}-held`, query);
              });
            }
            return {
              memories: memories.filter((memory) =>
                memory.markdown?.includes(query),
              ),
            };
          },
          listRunnerProfiles: () => ({ profiles: [] }),
          listRuns: ({ pageToken }) => {
            if (!paged) return { runs };
            return pageToken === "older"
              ? { runs: paged.pages[1] }
              : { runs: paged.pages[0], nextPageToken: "older" };
          },
          getRun: ({ runId }) => ({
            run: runs.find((run) => run.runId === runId),
          }),
        }),
      );
    }
    default:
      throw new Error("Missing Console fixture for " + baseUrl);
  }
}
