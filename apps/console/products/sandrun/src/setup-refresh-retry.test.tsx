// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  GitHubInstallationState,
  OwnSandLinkState,
} from "@delino/sandrun-protos/v1/common_pb";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { afterEach, beforeEach, expect, rstest, test } from "@rstest/core";
import { act, screen, waitFor, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  renderConsole,
  settle,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(async () => {
  await afterEachConsoleTest();
  rstest.useRealTimers();
});

const ACTIVE_INSTALLATION = {
  organizationId: MOCK_IDS.acme,
  installationId: "active-installation",
  state: GitHubInstallationState.ACTIVE,
};

const ONE_PROFILE = {
  runnerProfileId: MOCK_IDS.linuxProfile,
  name: "linux-build",
};

function setupRefreshTransport() {
  let installations: (typeof ACTIVE_INSTALLATION)[] = [ACTIVE_INSTALLATION];
  let profiles: (typeof ONE_PROFILE)[] = [];
  let installationError: Code | undefined;
  let profileError: Code | undefined;
  const scans = { installations: 0, profiles: 0 };
  const router = createRouterTransport((routes) => {
    routes.service(OwnSandLinkService, {
      getOwnSandLink: ({ organizationId }) => ({
        link: {
          organizationId,
          ownsandOrganizationId: MOCK_IDS.ownsandAcme,
          state: OwnSandLinkState.ACTIVE,
        },
      }),
    });
    routes.service(GitHubService, {
      listGitHubInstallations() {
        scans.installations++;
        if (installationError !== undefined) {
          throw new ConnectError("GitHub setup scan failed", installationError);
        }
        return { installations, nextPageToken: "" };
      },
    });
    routes.service(RunnerProfileService, {
      listRunnerProfiles() {
        scans.profiles++;
        if (profileError !== undefined) {
          throw new ConnectError("Runner profile lookup failed", profileError);
        }
        return { profiles, nextPageToken: "" };
      },
    });
  });
  const mock = createMockTransport();
  const handled = new Set([
    OwnSandLinkService.method.getOwnSandLink.name,
    GitHubService.method.listGitHubInstallations.name,
    RunnerProfileService.method.listRunnerProfiles.name,
  ]);
  const transport: Transport = {
    ...mock,
    unary: (method, ...args) =>
      (handled.has(method.name) ? router : mock).unary(method, ...args),
  };
  return {
    transport,
    scans,
    failInstallations(code: Code | undefined) {
      installationError = code;
    },
    failProfiles(code: Code | undefined) {
      profileError = code;
    },
    setInstallations(next: (typeof ACTIVE_INSTALLATION)[]) {
      installations = next;
    },
    setProfiles(next: (typeof ONE_PROFILE)[]) {
      profiles = next;
    },
  };
}

/** Ages the cache past the stale time and triggers a tab-focus refresh. */
async function refreshAfterAge() {
  const now = Date.now();
  rstest.useFakeTimers({ toFake: ["Date"] });
  rstest.setSystemTime(now + 15_000);
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await settle();
}

test("shows the standard retry for a failed GitHub setup refresh", async () => {
  const fixture = setupRefreshTransport();
  renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport: fixture.transport });
  const checklist = await screen.findByRole("region", {
    name: "Set up SandRun",
  });
  expect(
    within(checklist).getByRole("link", { name: "Create a runner profile" }),
  ).toBeTruthy();

  fixture.failInstallations(Code.Internal);
  await refreshAfterAge();

  expect(
    await within(checklist).findByText(/The last refresh failed/),
  ).toBeTruthy();
  expect(screen.getAllByText(/The last refresh failed/)).toHaveLength(1);
  const retry = within(checklist).getByRole<HTMLButtonElement>("button", {
    name: "Try again",
  });
  expect(retry.disabled).toBe(false);
  expect(
    within(checklist).getByRole("link", { name: "Create a runner profile" }),
  ).toBeTruthy();
  expect(
    within(checklist).queryByRole("link", {
      name: "Connect GitHub for Actions",
    }),
  ).toBeNull();

  const scansBeforeRetry = fixture.scans.installations;
  fixture.failInstallations(undefined);
  fixture.setInstallations([]);
  await click(retry);

  await waitFor(() =>
    expect(within(checklist).queryByText(/The last refresh failed/)).toBeNull(),
  );
  expect(fixture.scans.installations).toBe(scansBeforeRetry + 1);
  expect(
    within(checklist)
      .getByRole("link", { name: "Connect GitHub for Actions" })
      .getAttribute("href"),
  ).toBe(`/orgs/${MOCK_IDS.acme}/integrations`);
  expect(
    within(checklist).queryByRole("link", { name: "Create a runner profile" }),
  ).toBeNull();
});

test("keeps the checklist and shows the standard retry when the profile lookup fails to refresh", async () => {
  const fixture = setupRefreshTransport();
  renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport: fixture.transport });
  const checklist = await screen.findByRole("region", {
    name: "Set up SandRun",
  });
  expect(
    within(checklist).getByRole("link", { name: "Create a runner profile" }),
  ).toBeTruthy();

  fixture.failProfiles(Code.Internal);
  await refreshAfterAge();

  expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
  expect(screen.getAllByText(/The last refresh failed/)).toHaveLength(1);
  const retry = screen.getByRole<HTMLButtonElement>("button", {
    name: "Try again",
  });
  expect(retry.disabled).toBe(false);
  expect(
    within(checklist).getByRole("link", { name: "Create a runner profile" }),
  ).toBeTruthy();

  const scansBeforeRetry = fixture.scans.profiles;
  fixture.failProfiles(undefined);
  fixture.setProfiles([ONE_PROFILE]);
  await click(retry);

  await waitFor(() =>
    expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
  );
  expect(fixture.scans.profiles).toBe(scansBeforeRetry + 1);
  await waitFor(() =>
    expect(screen.queryByRole("region", { name: "Set up SandRun" })).toBeNull(),
  );
});
