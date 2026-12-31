// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  DeviceState,
  GuestOs,
  RequestState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, expect, rstest, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

const at = timestampFromMs(Date.UTC(2026, 11, 28, 12, 0));

let queryClient: QueryClient | undefined;

afterEach(async () => {
  cleanup();
  rstest.restoreAllMocks();
  window.sessionStorage.clear();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

function mockMobileLayout(matches: boolean) {
  rstest.spyOn(window, "matchMedia").mockImplementation(
    (query) =>
      ({
        matches: query === MOBILE_TABLE_QUERY ? matches : false,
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

function renderPage(path: string, transport: Transport) {
  window.history.replaceState(null, "", path);
  const auth: Auth = {
    isLoading: false,
    isAuthenticated: true,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  queryClient = client;
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

async function clickShowMoreUntilGone() {
  for (let attempt = 0; attempt < 2; attempt += 1) {
    const showMore = screen.queryByRole("button", { name: "Show more" });
    if (showMore === null) return;
    await click(showMore);
    // The click starts the continuation without waiting for it. Let the page
    // settle before the next attempt reads the control state.
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "Show more" })).not.toBe(
        showMore,
      );
    });
  }
}

async function expectRecoveryNotice(restart: () => Promise<void>) {
  const message = await screen.findByText(/repeated a page cursor/);
  const notice = message.closest('[role="alert"]') as HTMLElement;
  expect(notice).not.toBeNull();
  await restart();
  expect(
    within(notice).getByRole("button", { name: "Start over" }),
  ).toBeTruthy();
}

const runner = (runnerId: string, state: RunnerState) => ({
  runnerId,
  runnerProfileId: MOCK_IDS.linuxProfile,
  kind: WorkloadKind.GITHUB_JOB,
  guestOs: GuestOs.LINUX,
  state,
  createdAt: at,
});

function runnerFixture() {
  const mock = createMockTransport();
  const pageTokens: string[] = [];
  let healthy = false;
  const router = createRouterTransport((routes) => {
    routes.service(WorkService, {
      listRunners(request) {
        pageTokens.push(request.pageToken);
        if (request.pageToken === "") {
          return healthy
            ? { runners: [runner("runner-warm", RunnerState.WARM)] }
            : {
                runners: [
                  runner("runner-busy-1", RunnerState.BUSY),
                  runner("runner-busy-2", RunnerState.BUSY),
                ],
                nextPageToken: "cursor-1",
              };
        }
        if (request.pageToken === "cursor-1") {
          return {
            runners: [runner("runner-busy-1", RunnerState.BUSY)],
            nextPageToken: "cursor-1",
          };
        }
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      },
    });
  });
  const transport: Transport = {
    ...mock,
    unary: (method, ...args) =>
      (method.name === WorkService.method.listRunners.name
        ? router
        : mock
      ).unary(method, ...args),
  };
  return {
    transport,
    pageTokens,
    recover() {
      healthy = true;
    },
  };
}

const devSession = (devSessionId: string) => ({
  devSessionId,
  runnerProfileId: MOCK_IDS.devProfile,
  runnerProfileName: "dev-profile",
  guestOs: GuestOs.LINUX,
  ownerUserId: MOCK_USER,
  state: RequestState.RUNNING,
  deviceState: DeviceState.ONLINE,
  queuedAt: at,
  startedAt: at,
});

function devSessionFixture() {
  const mock = createMockTransport();
  const pageTokens: string[] = [];
  let healthy = false;
  const router = createRouterTransport((routes) => {
    routes.service(DevSessionService, {
      listDevSessions(request) {
        pageTokens.push(request.pageToken);
        if (request.pageToken === "") {
          return healthy
            ? {
                devSessions: [devSession("session-healthy")],
                nextPageToken: "",
              }
            : {
                devSessions: [devSession("session-1"), devSession("session-2")],
                nextPageToken: "cursor-1",
              };
        }
        if (request.pageToken === "cursor-1") {
          return {
            devSessions: [devSession("session-1")],
            nextPageToken: "cursor-1",
          };
        }
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      },
    });
  });
  const transport: Transport = {
    ...mock,
    unary: (method, ...args) =>
      (method.name === DevSessionService.method.listDevSessions.name
        ? router
        : mock
      ).unary(method, ...args),
  };
  return {
    transport,
    pageTokens,
    recover() {
      healthy = true;
    },
  };
}

test.each([
  { layout: "table", mobile: false },
  { layout: "cards", mobile: true },
] as const)(
  "stops a repeated runner cursor and counts each runner once in $layout layout",
  async ({ mobile }) => {
    mockMobileLayout(mobile);
    const fixture = runnerFixture();
    renderPage(`/orgs/${MOCK_IDS.acme}/runners`, fixture.transport);

    const rows = () =>
      mobile
        ? within(screen.getByRole("list", { name: "Runners" })).getAllByRole(
            "listitem",
          )
        : within(screen.getByRole("table", { name: "Runners" }))
            .getAllByRole("row")
            .slice(1);
    const summary = (label: string) =>
      screen.getByText(label).closest(".dui-stat-card")?.textContent;

    await waitFor(() => expect(rows()).toHaveLength(2));
    expect(summary("Busy runners")).toBe("Busy runners2Loaded runners only");

    await clickShowMoreUntilGone();

    expect(fixture.pageTokens).toEqual(["", "cursor-1"]);
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    expect(rows()).toHaveLength(2);
    expect(summary("Busy runners")).toBe("Busy runners2Loaded runners only");
    expect(summary("Warm runners")).toBe("Warm runners0Loaded runners only");

    fixture.recover();
    await expectRecoveryNotice(async () => {
      await click(screen.getByRole("button", { name: "Start over" }));
      await waitFor(() => expect(rows()).toHaveLength(1));
    });
    expect(fixture.pageTokens).toEqual(["", "cursor-1", ""]);
    expect(summary("Busy runners")).toBe("Busy runners0");
    expect(summary("Warm runners")).toBe("Warm runners1");
    expect(screen.queryByText(/repeated a page cursor/)).toBeNull();
  },
);

test.each([
  { layout: "table", mobile: false },
  { layout: "cards", mobile: true },
] as const)(
  "stops a repeated session cursor and shows each dev session once in $layout layout",
  async ({ mobile }) => {
    mockMobileLayout(mobile);
    const fixture = devSessionFixture();
    renderPage(`/orgs/${MOCK_IDS.acme}/dev-sessions`, fixture.transport);

    const rows = () =>
      mobile
        ? within(
            screen.getByRole("list", { name: "Dev sessions" }),
          ).getAllByRole("listitem")
        : within(screen.getByRole("table", { name: "Dev sessions" }))
            .getAllByRole("row")
            .slice(1);

    await waitFor(() => expect(rows()).toHaveLength(2));

    await clickShowMoreUntilGone();

    expect(fixture.pageTokens).toEqual(["", "cursor-1"]);
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    expect(rows()).toHaveLength(2);

    fixture.recover();
    await expectRecoveryNotice(async () => {
      await click(screen.getByRole("button", { name: "Start over" }));
      await waitFor(() => expect(rows()).toHaveLength(1));
    });
    expect(fixture.pageTokens).toEqual(["", "cursor-1", ""]);
    expect(screen.queryByText(/repeated a page cursor/)).toBeNull();
  },
);
