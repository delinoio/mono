// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { isMessage } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import {
  ListOrganizationsResponseSchema,
  OrganizationService,
} from "@delino/sandrun-protos/v1/organization_pb";
import { QueryClient } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { MockAuthProvider } from "../src/auth.tsx";
import { AuthMode } from "../src/config.ts";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";

/**
 * The shared all-pages organizations entry that `useOrganizations` reads, as
 * the tests need to see it. `organizations` is null while the entry has no data.
 */
type OrganizationsCacheState = {
  status: string | null;
  fetchStatus: string | null;
  organizations: { organizationId: string; callerRole: Role }[] | null;
};

declare global {
  interface Window {
    githubSetupVisit: {
      linkCalls: number;
      release: (fail: boolean) => void;
      linkStatus: () => string | undefined;
      linkCacheSize: () => number;
      openIssuedCallback: () => Promise<void>;
      changeEligibility: (ineligibleId: string | null) => Promise<void>;
      listCalls: number;
      showOnlyOrganizations: (ids: string[]) => void;
      refreshOrganizations: () => Promise<void>;
      organizationsCacheState: () => OrganizationsCacheState;
      holdOrganizationList: () => void;
      releaseOrganizationList: (fail: boolean) => void;
    };
  }
}

const mock = createMockTransport();
const queryClient = new QueryClient({
  defaultOptions: { queries: { staleTime: Infinity, retry: false } },
});
let release!: (fail: boolean) => void;
const held = new Promise<boolean>((resolve) => {
  release = resolve;
});
let ineligibleOrganization: string | null = null;
// Limits the listed organizations, so that the cached list can differ from the
// list that a later request returns.
let visibleOrganizations: string[] | null = null;
let organizationListGate: Promise<boolean> | null = null;
let releaseOrganizationList: ((fail: boolean) => void) | null = null;
// The link request is a direct transport call, so no cache observes it. Record
// how the transport settled it instead.
let recordedLinkStatus: string | undefined;
const fixture = {
  linkCalls: 0,
  listCalls: 0,
  release,
  linkStatus: () => recordedLinkStatus,
  linkCacheSize: () => queryClient.getMutationCache().getAll().length,
  async openIssuedCallback() {
    const github = createClient(GitHubService, mock);
    const { url } = await github.createGitHubInstallUrl({
      organizationId: MOCK_IDS.globex,
    });
    const state = new URL(url).searchParams.get("state");
    if (!state) throw new Error("Expected issued state");
    const query = new URLSearchParams({
      installation_id: "51000001",
      code: "e2e_code",
      state,
    });
    window.history.pushState(null, "", `/github/setup?${query}`);
    window.dispatchEvent(new PopStateEvent("popstate"));
  },
  showOnlyOrganizations(ids: string[]) {
    visibleOrganizations = ids;
  },
  async refreshOrganizations() {
    // Replace the cached list now, even with the fixture's infinite stale time.
    await queryClient.refetchQueries({
      queryKey: createConnectQueryKey({
        schema: OrganizationService.method.listOrganizations,
        cardinality: undefined,
      }),
    });
  },
  organizationsCacheState(): OrganizationsCacheState {
    // Use the exact key of `useOrganizations`, including the transport scope.
    const state = queryClient.getQueryState<
      { organizationId: string; callerRole: Role }[]
    >([
      ...createConnectQueryKey({
        schema: OrganizationService.method.listOrganizations,
        cardinality: "finite",
        transport,
      }),
      "all-pages",
    ]);
    return {
      status: state?.status ?? null,
      fetchStatus: state?.fetchStatus ?? null,
      organizations:
        state?.data?.map(({ organizationId, callerRole }) => ({
          organizationId,
          callerRole,
        })) ?? null,
    };
  },
  holdOrganizationList() {
    organizationListGate = new Promise<boolean>((resolve) => {
      releaseOrganizationList = resolve;
    });
  },
  releaseOrganizationList(fail: boolean) {
    releaseOrganizationList?.(fail);
  },
  async changeEligibility(ineligibleId: string | null) {
    ineligibleOrganization = ineligibleId;
    // Tab focus should refresh the list even with the fixture's infinite stale time.
    await queryClient.invalidateQueries({
      queryKey: createConnectQueryKey({
        schema: OrganizationService.method.listOrganizations,
        cardinality: undefined,
      }),
      refetchType: "none",
    });
  },
};
window.githubSetupVisit = fixture;

const transport: Transport = {
  ...mock,
  async unary(method, ...args) {
    if (method.name === "LinkGitHubInstallation") {
      fixture.linkCalls += 1;
      if (await held) {
        recordedLinkStatus = "error";
        throw new ConnectError(
          "Previous callback failed",
          Code.FailedPrecondition,
        );
      }
    }
    if (method.name === "ListOrganizations") {
      fixture.listCalls += 1;
      const gate = organizationListGate;
      if (gate !== null && (await gate)) {
        organizationListGate = null;
        throw new ConnectError("List failed", Code.Internal);
      }
      organizationListGate = null;
    }
    const response = await mock.unary(method, ...args);
    if (method.name === "LinkGitHubInstallation") {
      recordedLinkStatus = "success";
    }
    if (isMessage(response.message, ListOrganizationsResponseSchema)) {
      if (visibleOrganizations !== null) {
        const visible = visibleOrganizations;
        response.message.organizations = response.message.organizations.filter(
          (org) => visible.includes(org.organizationId),
        );
      }
      response.message.organizations = response.message.organizations.map(
        (org) =>
          org.organizationId === ineligibleOrganization
            ? { ...org, callerRole: Role.MEMBER }
            : org,
      );
    }
    return response;
  },
};

window.history.replaceState(null, "", `/orgs/${MOCK_IDS.globex}/integrations`);
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <MockAuthProvider>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        queryClient={queryClient}
        transport={transport}
      />
    </MockAuthProvider>
  </StrictMode>,
);
