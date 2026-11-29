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

declare global {
  interface Window {
    githubSetupVisit: {
      linkCalls: number;
      release: (fail: boolean) => void;
      linkStatus: () => string | undefined;
      openIssuedCallback: () => Promise<void>;
      changeEligibility: (ineligibleId: string | null) => Promise<void>;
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
const fixture = {
  linkCalls: 0,
  release,
  linkStatus: () => queryClient.getMutationCache().getAll()[0]?.state.status,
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
        throw new ConnectError(
          "Previous callback failed",
          Code.FailedPrecondition,
        );
      }
    }
    const response = await mock.unary(method, ...args);
    if (isMessage(response.message, ListOrganizationsResponseSchema)) {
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
