// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { GitHubInstallationState } from "@delino/sandrun-protos/v1/common_pb";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import { expect, test } from "@rstest/core";
import {
  GITHUB_INSTALLATIONS_CONTINUATION_TOKEN,
  setupWithGitHubInstallations,
} from "../e2e/setup-guidance-fixture.ts";

function githubClient() {
  const unreachable = {
    unary: () => Promise.reject(new Error("unexpected mock call")),
    stream: () => Promise.reject(new Error("unexpected mock stream")),
  };
  return createClient(
    GitHubService,
    setupWithGitHubInstallations(unreachable, {
      firstState: GitHubInstallationState.SUSPENDED,
      continuation: GitHubInstallationState.ACTIVE,
    }),
  );
}

test("issues the continuation token on the first installation page", async () => {
  const page = await githubClient().listGitHubInstallations({
    organizationId: "org",
    pageToken: "",
  });

  expect(page.installations.map((item) => item.installationId)).toEqual([
    "first-installation",
  ]);
  expect(page.nextPageToken).toBe(GITHUB_INSTALLATIONS_CONTINUATION_TOKEN);
});

test("returns the continuation page only for the issued token", async () => {
  const page = await githubClient().listGitHubInstallations({
    organizationId: "org",
    pageToken: GITHUB_INSTALLATIONS_CONTINUATION_TOKEN,
  });

  expect(page.installations.map((item) => item.installationId)).toEqual([
    "second-installation",
  ]);
  expect(page.nextPageToken).toBe("");
});

test("rejects a distinct nonempty token as invalid", async () => {
  const error = await githubClient()
    .listGitHubInstallations({ organizationId: "org", pageToken: "other" })
    .then(
      () => undefined,
      (caught: unknown) => caught,
    );

  expect(error).toBeInstanceOf(ConnectError);
  expect((error as ConnectError).code).toBe(Code.InvalidArgument);
});
