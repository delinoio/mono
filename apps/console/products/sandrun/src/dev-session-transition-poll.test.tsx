// SPDX-License-Identifier: Apache-2.0
// Transition polling keeps a failed continuation retry until the page loads.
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
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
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

const at = timestampFromMs(Date.UTC(2027, 0, 1, 12, 0));
const POLL_INTERVAL_MS = 5_000;

let queryClient: QueryClient | undefined;

afterEach(async () => {
  cleanup();
  rstest.restoreAllMocks();
  rstest.useRealTimers();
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

function devSession(devSessionId: string, state = RequestState.RUNNING) {
  return {
    devSessionId,
    runnerProfileId: MOCK_IDS.devProfile,
    runnerProfileName: "dev-profile",
    guestOs: GuestOs.LINUX,
    ownerUserId: MOCK_USER,
    state,
    deviceState: DeviceState.ONLINE,
    queuedAt: at,
    startedAt: at,
  };
}

/** A pausing row on the first page and a continuation that fails once. */
function transitionPaginationFixture() {
  const mock = createMockTransport();
  const firstPage = Array.from({ length: 50 }, (_, index) =>
    devSession(
      `session-${String(index + 1).padStart(3, "0")}`,
      index === 0 ? RequestState.PAUSING : RequestState.RUNNING,
    ),
  );
  const lastPage = Array.from({ length: 49 }, (_, index) =>
    devSession(`session-${String(index + 51).padStart(3, "0")}`),
  );
  const pageTokens: string[] = [];
  let continuationFails = true;
  const router = createRouterTransport((routes) => {
    routes.service(DevSessionService, {
      async listDevSessions(request) {
        pageTokens.push(request.pageToken);
        if (request.pageToken === "") {
          return { devSessions: firstPage, nextPageToken: "cursor-1" };
        }
        if (request.pageToken === "cursor-1") {
          if (continuationFails) {
            throw new ConnectError("Continuation failed", Code.Unavailable);
          }
          return { devSessions: lastPage };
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
    allowContinuation() {
      continuationFails = false;
    },
  };
}

function devSessionRows() {
  return within(screen.getByRole("table", { name: "Dev sessions" }))
    .getAllByRole("row")
    .slice(1);
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

test("keeps a failed continuation retry through transition polling", async () => {
  // Only the poll interval is faked; the fake clock follows the real one so
  // rendering and the Testing Library queries keep their normal timers.
  rstest.useFakeTimers({
    toFake: ["setInterval", "clearInterval"],
    shouldAdvanceTime: true,
  });
  mockMobileLayout(false);
  const fixture = transitionPaginationFixture();
  renderPage(`/orgs/${MOCK_IDS.acme}/dev-sessions`, fixture.transport);

  await waitFor(() => expect(devSessionRows()).toHaveLength(50));
  await click(screen.getByRole("button", { name: "Show more" }));
  const retry = await screen.findByRole("button", { name: "Try again" });
  expect(fixture.pageTokens).toEqual(["", "cursor-1"]);
  expect(devSessionRows()).toHaveLength(50);

  await act(async () => {
    await rstest.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
  });

  expect(fixture.pageTokens).toEqual(["", "cursor-1"]);
  expect(devSessionRows()).toHaveLength(50);
  expect(screen.getByRole("button", { name: "Try again" })).toBe(retry);
  expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();

  // The same retry loads the missing page once the server accepts it.
  fixture.allowContinuation();
  await click(retry);
  await waitFor(() => expect(devSessionRows()).toHaveLength(99));
  expect(fixture.pageTokens).toEqual(["", "cursor-1", "cursor-1"]);
  expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();

  // The transition poll continues after the continuation recovers.
  await act(async () => {
    await rstest.advanceTimersByTimeAsync(POLL_INTERVAL_MS);
  });
  await waitFor(() =>
    expect(fixture.pageTokens).toEqual([
      "",
      "cursor-1",
      "cursor-1",
      "",
      "cursor-1",
    ]),
  );
  expect(devSessionRows()).toHaveLength(99);
});
