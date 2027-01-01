// SPDX-License-Identifier: Apache-2.0
// Two GitHub jobs from different workflow runs can share a repository and job
// name. Both rows showed the same Source text; each colliding row now includes
// its GitHub job ID, and dev sessions keep showing their owner instead of a
// dash.
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import {
  Priority,
  RequestState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rstest,
  test,
} from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

const JOB_A = "0193b000-0000-7000-8000-0000000000c1";
const JOB_B = "0193b000-0000-7000-8000-0000000000c2";
const DEV_A = "0193b000-0000-7000-8000-0000000000c3";
const DEV_B = "0193b000-0000-7000-8000-0000000000c4";
const OWNER_A = MOCK_USER;
const OWNER_B = "mock-user-nora";
const JOB_ID_A = "31000101";
const JOB_ID_B = "31000102";
const at = timestampFromMs(Date.UTC(2026, 11, 24, 9, 30));

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  rstest.restoreAllMocks();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

function sharedSourceTransport(): Transport {
  const job = {
    runnerProfileId: MOCK_IDS.linuxProfile,
    kind: WorkloadKind.GITHUB_JOB,
    state: RequestState.QUEUED,
    priority: Priority.NORMAL,
    queuedAt: at,
  };
  const devSession = {
    runnerProfileId: MOCK_IDS.devProfile,
    kind: WorkloadKind.DEV_SESSION,
    state: RequestState.QUEUED,
    priority: Priority.NORMAL,
    queuedAt: at,
  };
  return createMockTransport({
    workFixtures: [
      {
        organizationId: MOCK_IDS.acme,
        requests: [
          {
            ...job,
            requestId: JOB_A,
            sourceKey: JOB_ID_A,
            githubJob: {
              githubInstallationId: 41_000_001n,
              repositoryFullName: "acme-robotics/firmware",
              githubWorkflowRunId: 77_101n,
              jobName: "Build",
              githubJobId: 31_000_101n,
            },
          },
          {
            ...job,
            requestId: JOB_B,
            sourceKey: JOB_ID_B,
            githubJob: {
              githubInstallationId: 41_000_001n,
              repositoryFullName: "acme-robotics/firmware",
              githubWorkflowRunId: 77_102n,
              jobName: "Build",
              githubJobId: 31_000_102n,
            },
          },
          {
            ...devSession,
            requestId: DEV_A,
            sourceKey: "",
            ownerUserId: OWNER_A,
          },
          {
            ...devSession,
            requestId: DEV_B,
            sourceKey: "",
            ownerUserId: OWNER_B,
          },
        ],
      },
    ],
  });
}

function renderRequests() {
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/requests`);
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClient = client;
  const auth: Auth = {
    isAuthenticated: true,
    isLoading: false,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={sharedSourceTransport()}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
}

function installMobileLayout() {
  rstest.spyOn(window, "matchMedia").mockImplementation(
    (query) =>
      ({
        matches: query === MOBILE_TABLE_QUERY,
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList,
  );
}

function sourceCell(table: HTMLElement, row: HTMLElement): string | undefined {
  const headers = within(table)
    .getAllByRole("columnheader")
    .map((header) => header.textContent);
  const index = headers.indexOf("Source");
  expect(index).toBeGreaterThanOrEqual(0);
  return within(row).getAllByRole("cell")[index]?.textContent;
}

const EXPECTED_SOURCES = {
  [JOB_A]: "acme-robotics/firmware · Build · 31000101",
  [JOB_B]: "acme-robotics/firmware · Build · 31000102",
  [DEV_A]: OWNER_A,
  [DEV_B]: OWNER_B,
} as const;

describe("request source when GitHub job names coincide", () => {
  test("shows the job reference in the table and keeps dev session owners", async () => {
    renderRequests();
    const table = await screen.findByRole("table", { name: "Requests" });
    const jobA = await screen.findByRole("row", { name: /0193b000…00c1/ });
    const jobB = screen.getByRole("row", { name: /0193b000…00c2/ });
    const devA = screen.getByRole("row", { name: /0193b000…00c3/ });
    const devB = screen.getByRole("row", { name: /0193b000…00c4/ });

    expect(sourceCell(table, jobA)).toBe(EXPECTED_SOURCES[JOB_A]);
    expect(sourceCell(table, jobB)).toBe(EXPECTED_SOURCES[JOB_B]);
    expect(sourceCell(table, jobA)).not.toBe(sourceCell(table, jobB));
    expect(sourceCell(table, devA)).toBe(OWNER_A);
    expect(sourceCell(table, devB)).toBe(OWNER_B);
  });

  test("shows the job reference and dev session owners in the compact cards", async () => {
    installMobileLayout();
    renderRequests();
    const list = await screen.findByRole("list", { name: "Requests" });
    const items = await within(list).findAllByRole("listitem");

    for (const [requestId, expected] of Object.entries(EXPECTED_SOURCES)) {
      const shortId = `0193b000…${requestId.slice(-4)}`;
      const item = items.find((el) => el.textContent?.includes(shortId));
      expect(item).toBeDefined();
      const field = within(item!).getByText("Source").nextElementSibling;
      expect(field?.textContent).toBe(expected);
    }
  });
});
