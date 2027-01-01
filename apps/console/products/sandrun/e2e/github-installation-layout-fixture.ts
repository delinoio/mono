// SPDX-License-Identifier: Apache-2.0
import {
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";

export const GITHUB_INSTALLATION_LAYOUT_FIXTURE =
  "sandrun-e2e-github-installation-layout";

/** An unbroken login that is longer than the 39 characters GitHub allows. */
export const LONG_GITHUB_LOGIN = "W".repeat(60);

/** An unbroken runner group name of 95 characters from the reported overflow case. */
export const LONG_RUNNER_GROUP_NAME = "R".repeat(95);

/**
 * Renames the first installation of the first page to a long unbroken login
 * and runner group name. The mock cannot link such a login: the setup callback
 * derives its login from the installation ID, and that login contains hyphens
 * that allow line breaks.
 */
export function githubInstallationLayoutFixture(base: Transport): Transport {
  const client = createClient(GitHubService, base);
  const fixture = createRouterTransport((router) => {
    router.service(GitHubService, {
      async listGitHubInstallations(request) {
        const response = await client.listGitHubInstallations(request);
        if (request.pageToken !== "") return response;
        return {
          ...response,
          installations: response.installations.map((installation, index) => ({
            ...installation,
            githubAccountLogin:
              index === 0 ? LONG_GITHUB_LOGIN : installation.githubAccountLogin,
            runnerGroupName:
              index === 0
                ? LONG_RUNNER_GROUP_NAME
                : installation.runnerGroupName,
          })),
        };
      },
    });
  });
  return {
    ...base,
    unary: (method, ...args) =>
      (method.name === GitHubService.method.listGitHubInstallations.name
        ? fixture
        : base
      ).unary(method, ...args),
  };
}
