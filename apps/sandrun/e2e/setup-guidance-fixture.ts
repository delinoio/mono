// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createRouterTransport,
  type ServiceImpl,
  type Transport,
} from "@connectrpc/connect";
import { AgentIntegrationService } from "@delino/sandrun-protos/v1/agent_integration_pb";
import {
  GitHubInstallationState,
  OwnSandLinkState,
} from "@delino/sandrun-protos/v1/common_pb";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";

export function linkedSetupTransport(
  mock: Transport,
  empty: (
    "ListGitHubInstallations" | "ListAgentIntegrations" | "ListRunnerProfiles"
  )[],
  linkState = OwnSandLinkState.ACTIVE,
  listGitHubInstallations?: ServiceImpl<
    typeof GitHubService
  >["listGitHubInstallations"],
): Transport {
  const fixture = createRouterTransport((router) => {
    router.service(OwnSandLinkService, {
      getOwnSandLink: ({ organizationId }) => ({
        link: { organizationId, state: linkState },
      }),
    });
    router.service(GitHubService, {
      listGitHubInstallations: listGitHubInstallations ?? (() => ({})),
    });
    router.service(AgentIntegrationService, {
      listAgentIntegrations: () => ({}),
    });
    router.service(RunnerProfileService, { listRunnerProfiles: () => ({}) });
    router.service(WorkService, { listRunners: () => ({}) });
  });
  const fixtureMethods = new Set<string>([
    ...empty,
    "GetOwnSandLink",
    "ListRunners",
  ]);
  if (listGitHubInstallations) fixtureMethods.add("ListGitHubInstallations");
  return {
    ...mock,
    unary(method, ...args) {
      const transport = fixtureMethods.has(method.name) ? fixture : mock;
      return transport.unary(method, ...args);
    },
  };
}

export const SETUP_GUIDANCE_FIXTURE = "sandrun-e2e-setup-guidance";

export enum SetupGitHubRefresh {
  Empty = "refresh-empty-github",
  Active = "refresh-active-github",
  Agent = "refresh-github-with-agent",
}

/** The lookups of the setup guidance that the refresh fixture can fail. */
export type SetupRefreshMethod =
  "ListGitHubInstallations" | "ListAgentIntegrations" | "ListRunnerProfiles";

export function setupWithGitHubRefresh(
  mock: Transport,
  mode: SetupGitHubRefresh,
) {
  let failure: { method: SetupRefreshMethod; code: Code } | undefined;
  let failedScans = 0;
  const empty: Parameters<typeof linkedSetupTransport>[1] = [
    "ListRunnerProfiles",
  ];
  if (mode !== SetupGitHubRefresh.Agent) empty.push("ListAgentIntegrations");
  const fixture = linkedSetupTransport(
    mock,
    empty,
    OwnSandLinkState.ACTIVE,
    ({ organizationId }) => {
      if (failure?.method === "ListGitHubInstallations") {
        failedScans++;
        throw new ConnectError("GitHub setup scan failed", failure.code);
      }
      if (mode !== SetupGitHubRefresh.Active) return {};
      return {
        installations: [
          {
            organizationId,
            installationId: "fixture-active-installation",
            state: GitHubInstallationState.ACTIVE,
          },
        ],
      };
    },
  );
  const transport: Transport = {
    ...fixture,
    async unary(method, ...args) {
      if (
        failure !== undefined &&
        failure.method !== "ListGitHubInstallations" &&
        method.name === failure.method
      ) {
        failedScans++;
        throw new ConnectError("Setup lookup failed", failure.code);
      }
      return fixture.unary(method, ...args);
    },
  };

  return {
    transport,
    failedScans: () => failedScans,
    /**
     * Fails or restores one lookup, then ages the cache and simulates a return
     * to the tab so that React Query refreshes the loaded data.
     */
    refresh(
      shouldFail: boolean,
      code = Code.Internal,
      method: SetupRefreshMethod = "ListGitHubInstallations",
    ) {
      failure = shouldFail ? { method, code } : undefined;
      const now = Date.now;
      Date.now = () => now() + 10_001;
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        value: "hidden",
      });
      window.dispatchEvent(new Event("visibilitychange"));
      Reflect.deleteProperty(document, "visibilityState");
      window.dispatchEvent(new Event("visibilitychange"));
    },
  };
}

export function setupWithLinkRefresh(mock: Transport) {
  let linkError: Code | undefined;
  const { getOwnSandLink } = OwnSandLinkService.method;
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (
        method.parent === OwnSandLinkService &&
        method.name === getOwnSandLink.name &&
        linkError !== undefined
      ) {
        throw new ConnectError("OwnSand link lookup failed", linkError);
      }
      return mock.unary(method, ...args);
    },
  };
  return {
    transport,
    setLinkError(error?: Code) {
      linkError = error;
    },
  };
}

declare global {
  interface Window {
    sandrunSetupGitHubRefreshFixture?: Omit<
      ReturnType<typeof setupWithGitHubRefresh>,
      "transport"
    >;
    sandrunSetupLinkRefreshFixture?: Omit<
      ReturnType<typeof setupWithLinkRefresh>,
      "transport"
    >;
  }
}

// The opaque continuation token that the first installation page issues. The
// fixture accepts only this exact value, like a server that rejects tokens it
// did not issue.
export const GITHUB_INSTALLATIONS_CONTINUATION_TOKEN = "next";

export function setupWithGitHubInstallations(
  mock: Transport,
  {
    firstState = GitHubInstallationState.SUSPENDED,
    continuation,
    existingProfile,
    existingAgentIntegration,
  }: {
    firstState?: GitHubInstallationState;
    continuation?: GitHubInstallationState | "fail";
    existingProfile?: boolean;
    existingAgentIntegration?: boolean;
  } = {},
): Transport {
  const empty: Parameters<typeof linkedSetupTransport>[1] = [];
  if (!existingProfile) empty.push("ListRunnerProfiles");
  if (!existingAgentIntegration) empty.push("ListAgentIntegrations");
  return linkedSetupTransport(
    mock,
    empty,
    OwnSandLinkState.ACTIVE,
    ({ organizationId, pageToken }) => {
      const firstPage = pageToken === "";
      if (!firstPage && pageToken !== GITHUB_INSTALLATIONS_CONTINUATION_TOKEN) {
        throw new ConnectError("Invalid page token", Code.InvalidArgument);
      }
      const state = firstPage ? firstState : continuation;
      if (state === "fail") {
        throw new ConnectError("GitHub continuation failed", Code.Internal);
      }
      if (state === undefined) return {};
      const pageNumber = firstPage ? "first" : "second";
      return {
        installations: [
          {
            organizationId,
            installationId: `${pageNumber}-installation`,
            githubAccountLogin: `github-${pageNumber}-page`,
            state,
          },
        ],
        nextPageToken:
          firstPage && continuation !== undefined
            ? GITHUB_INSTALLATIONS_CONTINUATION_TOKEN
            : "",
      };
    },
  );
}
