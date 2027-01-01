// SPDX-License-Identifier: Apache-2.0
// The five second transition poll stays on schedule while Show more loads
// later pages.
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
  within,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const at = timestampFromMs(Date.UTC(2027, 0, 1, 12, 0));
const POLL_DELAY_MS = 1_800;
const POLL_INTERVAL_MS = 5_000;
const TRANSITION_LABEL = "transition session";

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

function devSession(
  devSessionId: string,
  state: RequestState,
  label = devSessionId,
) {
  return {
    devSessionId,
    runnerProfileId: MOCK_IDS.devProfile,
    runnerProfileName: "dev-profile",
    guestOs: GuestOs.LINUX,
    ownerUserId: MOCK_USER,
    label,
    state,
    pausedAt: state === RequestState.RUNNING ? undefined : at,
    deviceState: DeviceState.ONLINE,
    queuedAt: at,
    startedAt: at,
  };
}

function page(index: number, state: RequestState) {
  const count = index === 2 ? 1 : 50;
  return Array.from({ length: count }, (_, item) => {
    const number = index * 50 + item + 1;
    const id = `session-${String(number).padStart(3, "0")}`;
    return index === 0 && item === 0
      ? devSession(id, state, TRANSITION_LABEL)
      : devSession(id, RequestState.RUNNING);
  });
}

function delayed(ms: number) {
  // Workaround: the console tsconfig lib is ES2023, which lacks Promise.withResolvers.
  return new Promise<void>((resolve) => setTimeout(resolve, ms));
}

/**
 * A team and roster from the mock control plane, and three dev session pages
 * of 50, 50 and one. Later reads of the first page return the completed state
 * after 1.8 seconds.
 */
function pagingFixture(transition: RequestState, completed: RequestState) {
  const mock = createMockTransport();
  const firstPageReads: number[] = [];
  const pageTokens: string[] = [];
  const router = createRouterTransport((routes) => {
    routes.service(DevSessionService, {
      async listDevSessions(request) {
        pageTokens.push(request.pageToken);
        if (request.pageToken === "") {
          firstPageReads.push(Date.now());
          const state = firstPageReads.length === 1 ? transition : completed;
          if (firstPageReads.length > 1) await delayed(POLL_DELAY_MS);
          return { devSessions: page(0, state), nextPageToken: "page-2" };
        }
        if (request.pageToken === "page-2") {
          return {
            devSessions: page(1, RequestState.RUNNING),
            nextPageToken: "page-3",
          };
        }
        if (request.pageToken === "page-3") {
          return {
            devSessions: page(2, RequestState.RUNNING),
            nextPageToken: "",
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
  return { transport, firstPageReads, pageTokens };
}

function renderPage(transport: Transport) {
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/dev-sessions`);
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

function devSessionRows() {
  return within(screen.getByRole("table", { name: "Dev sessions" }))
    .getAllByRole("row")
    .slice(1);
}

function transitionRow(transitionName: string) {
  return within(screen.getByRole("row", { name: new RegExp(transitionName) }));
}

/** Runs the fake clock forward and flushes the requests it starts. */
async function advance(ms: number) {
  await act(async () => {
    await rstest.advanceTimersByTimeAsync(ms);
    await new Promise((resolve) =>
      rstest.getRealTimers().setTimeout(resolve, 20),
    );
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

const CASES = [
  {
    name: "Pausing to Paused",
    transition: RequestState.PAUSING,
    completed: RequestState.PAUSED,
    transitionText: "Pausing",
    completedText: "Paused",
    transitionAction: "Resume",
  },
  {
    name: "Waiting to resume to Running",
    transition: RequestState.RESUME_QUEUED,
    completed: RequestState.RUNNING,
    transitionText: "Waiting to resume",
    completedText: "Running",
    transitionAction: "Pause",
  },
] as const;

test.each(CASES)(
  "$name stays on the five second poll schedule while Show more loads pages",
  async ({
    transition,
    completed,
    transitionText,
    completedText,
    transitionAction,
  }) => {
    rstest.useFakeTimers({
      toFake: [
        "Date",
        "setTimeout",
        "clearTimeout",
        "setInterval",
        "clearInterval",
      ],
    });
    const fixture = pagingFixture(transition, completed);
    renderPage(fixture.transport);
    await advance(20);
    const initialReadAt = fixture.firstPageReads[0]!;
    const advanceTo = async (ms: number) => {
      await advance(initialReadAt + ms - Date.now());
      await advance(1);
    };

    expect(devSessionRows()).toHaveLength(50);
    expect(
      transitionRow(TRANSITION_LABEL).getByText(transitionText),
    ).toBeTruthy();

    await advanceTo(3_300);
    await click(screen.getByRole("button", { name: "Show more" }));
    await advance(0);
    expect(devSessionRows()).toHaveLength(100);
    expect(fixture.pageTokens).toEqual(["", "page-2"]);

    // The transition poll starts at 5 seconds even after Show more loaded a
    // page at 3.3 seconds, and its delayed read is still in flight at 6.6.
    await advanceTo(6_600);
    expect(fixture.firstPageReads).toHaveLength(2);
    expect(fixture.firstPageReads[1]! - initialReadAt).toBeGreaterThanOrEqual(
      5_000,
    );
    expect(fixture.firstPageReads[1]! - initialReadAt).toBeLessThanOrEqual(
      5_100,
    );
    expect(
      transitionRow(TRANSITION_LABEL).getByText(transitionText),
    ).toBeTruthy();

    // Clicking Show more near 6.6 seconds does not postpone the poll.
    await click(screen.getByRole("button", { name: "Show more" }));

    await advanceTo(6_900);
    expect(
      transitionRow(TRANSITION_LABEL).getByText(completedText),
    ).toBeTruthy();
    expect(
      transitionRow(TRANSITION_LABEL).getByRole("button", {
        name: transitionAction,
      }),
    ).toBeTruthy();
    expect(fixture.pageTokens).toEqual(["", "page-2", "", "page-2"]);

    // Paging continues with the next token of the refreshed pages.
    await click(screen.getByRole("button", { name: "Show more" }));
    await advance(0);
    expect(devSessionRows()).toHaveLength(101);
    expect(fixture.pageTokens).toEqual(["", "page-2", "", "page-2", "page-3"]);

    // The poll stops after the completed state arrives.
    await advance(POLL_INTERVAL_MS);
    expect(fixture.firstPageReads).toHaveLength(2);
  },
);

test.each(CASES)(
  "$name completes at the same time without paging",
  async ({ transition, completed, transitionText, completedText }) => {
    rstest.useFakeTimers({
      toFake: [
        "Date",
        "setTimeout",
        "clearTimeout",
        "setInterval",
        "clearInterval",
      ],
    });
    const fixture = pagingFixture(transition, completed);
    renderPage(fixture.transport);
    await advance(20);
    const initialReadAt = fixture.firstPageReads[0]!;
    const advanceTo = async (ms: number) => {
      await advance(initialReadAt + ms - Date.now());
      await advance(1);
    };

    expect(devSessionRows()).toHaveLength(50);
    expect(
      transitionRow(TRANSITION_LABEL).getByText(transitionText),
    ).toBeTruthy();

    await advanceTo(6_600);
    expect(fixture.firstPageReads).toHaveLength(2);
    expect(fixture.firstPageReads[1]! - initialReadAt).toBeGreaterThanOrEqual(
      5_000,
    );
    expect(fixture.firstPageReads[1]! - initialReadAt).toBeLessThanOrEqual(
      5_100,
    );
    expect(
      transitionRow(TRANSITION_LABEL).getByText(transitionText),
    ).toBeTruthy();

    await advanceTo(6_900);
    expect(
      transitionRow(TRANSITION_LABEL).getByText(completedText),
    ).toBeTruthy();
    await advance(POLL_INTERVAL_MS);
    expect(fixture.firstPageReads).toHaveLength(2);
  },
);
