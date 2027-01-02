// SPDX-License-Identifier: Apache-2.0
import { clone, create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  GitHubInstallationState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  GitHubInstallationSchema,
  ListGitHubInstallationsResponseSchema,
} from "@delino/sandrun-protos/v1/github_pb";
import {
  type ListRunnerProfilesResponse,
  ListRunnerProfilesResponseSchema,
  RunnerProfileSchema,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  type ListRunnersResponse,
  ListRunnersResponseSchema,
  RunnerSchema,
} from "@delino/sandrun-protos/v1/work_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rstest,
  test,
} from "@rstest/core";
import { screen, waitFor, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  click,
  renderConsole,
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
} from "./test-support.tsx";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

const INSTALLATIONS = [
  {
    installationId: MOCK_IDS.installation,
    githubInstallationId: 41_000_001n,
    githubAccountLogin: "acme-robotics",
  },
  {
    installationId: "0193b000-0000-7000-8000-0000000000d2",
    githubInstallationId: 41_000_002n,
    githubAccountLogin: "beta-robotics",
  },
] as const;

const RUNNER_IDS = [
  [
    "0193b000-0000-7000-8000-000000001001",
    "0193b000-0000-7000-8000-000000001002",
  ],
  [
    "0193b000-0000-7000-8000-000000001003",
    "0193b000-0000-7000-8000-000000001004",
  ],
] as const;

const createdTime = timestampFromMs(Date.UTC(2026, 11, 1, 9, 0));

/**
 * The Acme mock with one or two ACTIVE GitHub installations, the linux-build
 * profile configured for two warm runners, and two waiting runners of that
 * profile per installation on the seeded linux device.
 */
function installationPoolTransport(
  activeInstallations: 1 | 2,
  options: { failInstallations?: boolean } = {},
) {
  const mock = createMockTransport();
  const installations = INSTALLATIONS.slice(0, activeInstallations).map(
    (installation) =>
      create(GitHubInstallationSchema, {
        ...installation,
        organizationId: MOCK_IDS.acme,
        githubAccountId: 9_000_001n,
        state: GitHubInstallationState.ACTIVE,
        githubRunnerGroupId: 1n,
        runnerGroupName: "Default",
        createTime: createdTime,
      }),
  );
  const runnerDefinitions = INSTALLATIONS.slice(0, activeInstallations).flatMap(
    (installation, index) =>
      RUNNER_IDS[index]!.map((runnerId) => ({
        runnerId,
        githubInstallationId: installation.githubInstallationId,
        githubAccountLogin: installation.githubAccountLogin,
      })),
  );
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === "ListGitHubInstallations") {
        if (options.failInstallations) {
          throw new ConnectError("installation names failed", Code.Unavailable);
        }
        const response = await mock.unary(method, ...args);
        return {
          ...response,
          message: create(ListGitHubInstallationsResponseSchema, {
            installations,
            nextPageToken: "",
          }),
        } as never;
      }
      if (method.name === "ListRunnerProfiles") {
        const response = await mock.unary(method, ...args);
        const message = response.message as ListRunnerProfilesResponse;
        return {
          ...response,
          message: create(ListRunnerProfilesResponseSchema, {
            profiles: message.profiles.map((profile) => {
              if (profile.runnerProfileId !== MOCK_IDS.linuxProfile) {
                return profile;
              }
              const updated = clone(RunnerProfileSchema, profile);
              updated.warmCount = 2;
              return updated;
            }),
            nextPageToken: message.nextPageToken,
          }),
        } as never;
      }
      if (method.name !== "ListRunners") {
        return mock.unary(method, ...args);
      }
      const response = await mock.unary(method, ...args);
      const base = (response.message as ListRunnersResponse).runners.find(
        (runner) => runner.runnerId === MOCK_IDS.warmRunner,
      );
      if (base === undefined) throw new Error("missing seeded warm runner");
      const runners = runnerDefinitions.map(
        ({ runnerId, githubInstallationId }) => {
          const runner = clone(RunnerSchema, base);
          runner.runnerId = runnerId;
          runner.runnerProfileId = MOCK_IDS.linuxProfile;
          runner.kind = WorkloadKind.GITHUB_JOB;
          runner.state = RunnerState.WAITING_FOR_WORK;
          runner.githubInstallationId = githubInstallationId;
          runner.ownsandDeviceId = MOCK_IDS.linuxDevice;
          runner.createdAt = createdTime;
          return runner;
        },
      );
      return {
        ...response,
        message: create(ListRunnersResponseSchema, {
          runners,
          nextPageToken: "",
        }),
      } as never;
    },
  };
  return { transport, installations, runnerDefinitions };
}

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);
afterEach(() => {
  rstest.restoreAllMocks();
});

describe("GitHub warm runner installation scope", () => {
  test.each([1, 2] as const)(
    "shows the per-installation warm count on Profiles with %i active installation(s)",
    async (activeInstallations) => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
        transport: installationPoolTransport(activeInstallations).transport,
      });
      const card = (
        await screen.findByLabelText("runs-on label of linux-build")
      ).closest("li")!;
      const summary = card.querySelector(".profile-spec-summary")!.textContent!;
      const summaryParts = summary.split(" · ");
      expect(summaryParts).toContain("2 warm per active GitHub installation");
      expect(summaryParts).not.toContain("2 warm");

      const devCard = (await screen.findByText(/^linux-check · /)).closest(
        "li",
      )!;
      const devSummary = devCard
        .querySelector(".profile-spec-summary")!
        .textContent!.split(" · ");
      expect(devSummary).toContain("0 warm");
      expect(devSummary.some((part) => part.includes("per active"))).toBe(
        false,
      );

      await click(
        within(card).getByRole("button", { name: "Edit linux-build" }),
      );
      expect(
        await screen.findByText(
          "Running sandboxes that wait for a request in each active GitHub installation.",
        ),
      ).toBeTruthy();
    },
  );

  test.each([1, 2] as const)(
    "lists the installation of each GitHub runner pool with %i active installation(s)",
    async (activeInstallations) => {
      const { transport, runnerDefinitions } =
        installationPoolTransport(activeInstallations);
      renderConsole(`/orgs/${MOCK_IDS.acme}/runners`, { transport });
      const table = await screen.findByRole("table", { name: "Runners" });
      expect(
        within(table).getByRole("columnheader", { name: "Installation" }),
      ).toBeTruthy();
      expect(within(table).getAllByRole("row")).toHaveLength(
        activeInstallations * 2 + 1,
      );
      for (const { runnerId, githubAccountLogin } of runnerDefinitions) {
        const row = within(table)
          .getByRole("button", { name: `Delete runner ${runnerId}` })
          .closest("tr")!;
        await waitFor(() => {
          expect(row.textContent).toContain(githubAccountLogin);
          expect(row.textContent).toContain("build-box");
          expect(row.textContent).toContain("linux-build");
          expect(row.textContent).toContain("Waiting for work");
        });
        for (const other of runnerDefinitions) {
          if (other.githubAccountLogin !== githubAccountLogin) {
            expect(row.textContent).not.toContain(other.githubAccountLogin);
          }
        }
      }
      await waitFor(() =>
        expect(
          screen.getByText("Warm runners").closest(".dui-stat-card")
            ?.textContent,
        ).toBe(`Warm runners${activeInstallations * 2}`),
      );
    },
  );

  test.each([
    [1, false],
    [2, false],
    [1, true],
    [2, true],
  ] as const)(
    "shows each pool's installation in the %s-installation %s layout",
    async (activeInstallations, mobile) => {
      rstest.spyOn(window, "matchMedia").mockImplementation(
        (query) =>
          ({
            matches: query === MOBILE_TABLE_QUERY ? mobile : false,
            media: query,
            onchange: null,
            addEventListener: () => {},
            removeEventListener: () => {},
            addListener: () => {},
            removeListener: () => {},
            dispatchEvent: () => false,
          }) as MediaQueryList,
      );
      const { transport, runnerDefinitions } =
        installationPoolTransport(activeInstallations);
      renderConsole(`/orgs/${MOCK_IDS.acme}/runners`, { transport });
      const container = mobile
        ? await screen.findByRole("list", { name: "Runners" })
        : await screen.findByRole("table", { name: "Runners" });
      const items = mobile
        ? within(container).getAllByRole("listitem")
        : within(container).getAllByRole("row").slice(1);
      expect(items).toHaveLength(activeInstallations * 2);
      for (const { runnerId, githubAccountLogin } of runnerDefinitions) {
        const row = within(container)
          .getByRole("button", { name: `Delete runner ${runnerId}` })
          .closest(mobile ? "li" : "tr")!;
        await waitFor(() =>
          expect(row.textContent).toContain(githubAccountLogin),
        );
      }
      if (mobile) {
        expect(
          within(container).getAllByText("Installation").length,
        ).toBeGreaterThan(0);
      }
    },
  );

  test.each([1, 2] as const)(
    "keeps the Integrations installation count at %i with the same Profiles and Runners data",
    async (activeInstallations) => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
        transport: installationPoolTransport(activeInstallations).transport,
      });
      await screen.findByText(/acme-robotics ·/);
      const region = screen.getByRole("region", {
        name: "Integration status",
      });
      const summary = within(region).getByRole("button", {
        name: /^GitHub\b/,
      });
      expect(summary.textContent).toContain(
        activeInstallations === 1 ? "1 installation" : "2 installations",
      );
      const list = await screen.findByRole("list", {
        name: "GitHub installations",
      });
      expect(within(list).getAllByRole("listitem")).toHaveLength(
        activeInstallations,
      );
    },
  );

  test("shows numeric installation IDs when the installation name lookup fails", async () => {
    const { transport, runnerDefinitions } = installationPoolTransport(2, {
      failInstallations: true,
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/runners`, { transport });
    const table = await screen.findByRole("table", { name: "Runners" });
    expect(
      await screen.findByText(/^Could not load GitHub installation names\./),
    ).toBeTruthy();
    for (const { runnerId, githubInstallationId } of runnerDefinitions) {
      const row = within(table)
        .getByRole("button", { name: `Delete runner ${runnerId}` })
        .closest("tr")!;
      expect(row.textContent).toContain(githubInstallationId.toString());
    }
  });
});
