// SPDX-License-Identifier: Apache-2.0
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import {
  GitHubService,
  type LinkGitHubInstallationRequest,
} from "@delino/sandrun-protos/v1/github_pb";
import {
  type ListOrganizationsRequest,
  OrganizationSchema,
  OrganizationService,
} from "@delino/sandrun-protos/v1/organization_pb";
import {
  createMockTransport,
  MOCK_IDS,
  type MockTransportOptions,
} from "./mock-api.ts";

/** Gives the console a full first page and a configurable terminal page. */
export async function organizationPages({
  firstRole = Role.MEMBER,
  lastRole,
  beforeLastPage,
  githubInstallStateFixtures,
}: {
  firstRole?: Role;
  lastRole?: Role;
  beforeLastPage?: () => Promise<void>;
  githubInstallStateFixtures?: MockTransportOptions["githubInstallStateFixtures"];
}) {
  const mock = createMockTransport({ githubInstallStateFixtures });
  const client = createClient(OrganizationService, mock);
  // The mock lists organizations in ascending ID order, so look the seeded
  // organizations up by ID instead of by position.
  const seeded = (await client.listOrganizations({})).organizations;
  const byId = (organizationId: string) => {
    const found = seeded.find((o) => o.organizationId === organizationId);
    if (found === undefined) {
      throw new Error(`seeded organization ${organizationId} is missing`);
    }
    return found;
  };
  const acme = byId(MOCK_IDS.acme);
  const northwind = byId(MOCK_IDS.northwind);
  const globex = byId(MOCK_IDS.globex);
  const firstPage = [
    { ...acme, callerRole: firstRole },
    northwind,
    ...Array.from({ length: 198 }, (_, index) =>
      create(OrganizationSchema, {
        organizationId: `fixture-${index + 3}`,
        name: `Fixture organization ${index + 3}`,
        callerRole: Role.MEMBER,
      }),
    ),
  ];
  const listRequests: ListOrganizationsRequest[] = [];
  const linkRequests: LinkGitHubInstallationRequest[] = [];
  const listMethod = OrganizationService.method.listOrganizations;
  const linkMethod = GitHubService.method.linkGitHubInstallation;
  const pages = createRouterTransport((router) => {
    router.rpc(listMethod, async (req) => {
      listRequests.push(req);
      if (req.pageToken === "") {
        return { organizations: firstPage, nextPageToken: "after-200" };
      }
      await beforeLastPage?.();
      return {
        organizations:
          lastRole === undefined ? [] : [{ ...globex, callerRole: lastRole }],
      };
    });
  });
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === listMethod.name) return pages.unary(method, ...args);
      if (method.name === linkMethod.name) {
        linkRequests.push(
          create(
            linkMethod.input,
            args[3] as MessageInitShape<typeof linkMethod.input>,
          ),
        );
      }
      return mock.unary(method, ...args);
    },
  };
  return { transport, listRequests, linkRequests };
}
