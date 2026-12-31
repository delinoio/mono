// SPDX-License-Identifier: Apache-2.0
// Show more keeps the next loaded page in the keyboard order of the list.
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

const at = timestampFromMs(Date.UTC(2026, 11, 28, 12, 0));
const TABBABLE_SELECTOR = [
  "a[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "summary",
  "[tabindex]",
].join(",");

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

function devSession(devSessionId: string) {
  return {
    devSessionId,
    runnerProfileId: MOCK_IDS.devProfile,
    runnerProfileName: "dev-profile",
    guestOs: GuestOs.LINUX,
    ownerUserId: MOCK_USER,
    state: RequestState.RUNNING,
    deviceState: DeviceState.ONLINE,
    queuedAt: at,
    startedAt: at,
  };
}

function devSessionsPaginationFixture({ fail = false } = {}) {
  const mock = createMockTransport();
  const firstPage = Array.from({ length: 50 }, (_, index) =>
    devSession(`session-${String(index + 1).padStart(3, "0")}`),
  );
  const lastPage = Array.from({ length: 49 }, (_, index) =>
    devSession(`session-${String(index + 51).padStart(3, "0")}`),
  );
  const pageTokens: string[] = [];
  let releaseContinuation!: () => void;
  const continuationHeld = new Promise<void>((resolve) => {
    releaseContinuation = resolve;
  });
  const router = createRouterTransport((routes) => {
    routes.service(DevSessionService, {
      async listDevSessions(request) {
        pageTokens.push(request.pageToken);
        if (request.pageToken === "") {
          return { devSessions: firstPage, nextPageToken: "cursor-1" };
        }
        if (request.pageToken === "cursor-1") {
          await continuationHeld;
          if (fail) {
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
    lastPage,
    releaseContinuation,
  };
}

function tabbableElements(): HTMLElement[] {
  return Array.from(
    document.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
}

async function pressTab() {
  const elements = tabbableElements();
  const active = document.activeElement;
  const index = active instanceof HTMLElement ? elements.indexOf(active) : -1;
  const next = elements[(index + 1) % elements.length] ?? document.body;
  await act(async () => {
    next.focus();
  });
}

function devSessionRows(mobile: boolean) {
  return mobile
    ? within(screen.getByRole("list", { name: "Dev sessions" })).getAllByRole(
        "listitem",
      )
    : within(screen.getByRole("table", { name: "Dev sessions" }))
        .getAllByRole("row")
        .slice(1);
}

async function activateShowMore() {
  const showMore = await screen.findByRole<HTMLButtonElement>("button", {
    name: "Show more",
  });
  await act(async () => {
    showMore.focus();
  });
  expect(document.activeElement).toBe(showMore);

  // Enter on a native button sends a click; happy-dom does not synthesize it.
  await act(async () => {
    fireEvent.keyDown(showMore, { key: "Enter" });
    fireEvent.click(showMore);
  });
  return showMore;
}

test.each([
  { layout: "table", mobile: false },
  { layout: "cards", mobile: true },
] as const)(
  "Show more keeps the appended dev sessions in keyboard order in $layout layout",
  async ({ mobile }) => {
    mockMobileLayout(mobile);
    const fixture = devSessionsPaginationFixture();
    renderPage(`/orgs/${MOCK_IDS.acme}/dev-sessions`, fixture.transport);

    const rows = () => devSessionRows(mobile);

    await waitFor(() => expect(rows()).toHaveLength(50));
    await activateShowMore();
    await waitFor(() => expect(fixture.pageTokens).toEqual(["", "cursor-1"]));
    await waitFor(() => {
      const loading = screen.getByRole<HTMLButtonElement>("button", {
        name: "Show more",
      });
      expect(
        loading.disabled || loading.getAttribute("aria-disabled") === "true",
      ).toBe(true);
    });
    // A browser drops focus from a disabled button to the body.
    await act(async () => {
      const loading = screen.getByRole<HTMLButtonElement>("button", {
        name: "Show more",
      });
      if (loading.disabled) document.body.focus();
    });
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "Show more" }),
    );

    await act(async () => {
      fixture.releaseContinuation();
    });
    await waitFor(() => expect(rows()).toHaveLength(99));
    expect(document.activeElement).not.toBe(document.body);

    for (let press = 0; press < 2; press += 1) {
      await pressTab();
      const active = document.activeElement;
      expect(active).not.toBe(document.body);
      const row = active?.closest("tr, li") ?? null;
      const rowText = row?.textContent ?? "";
      expect(
        fixture.lastPage.some((session) =>
          rowText.includes(session.devSessionId),
        ),
      ).toBe(true);
    }
  },
);

test("moves focus to the retry action after a focused continuation fails", async () => {
  mockMobileLayout(false);
  const fixture = devSessionsPaginationFixture({ fail: true });
  renderPage(`/orgs/${MOCK_IDS.acme}/dev-sessions`, fixture.transport);
  const rows = () => devSessionRows(false);

  await waitFor(() => expect(rows()).toHaveLength(50));
  await activateShowMore();
  await waitFor(() => expect(fixture.pageTokens).toEqual(["", "cursor-1"]));

  await act(async () => {
    fixture.releaseContinuation();
  });
  const retry = await screen.findByRole<HTMLButtonElement>("button", {
    name: "Try again",
  });
  await waitFor(() => expect(document.activeElement).toBe(retry));
});

test("does not steal focus when a continuation completes after focus leaves pagination", async () => {
  mockMobileLayout(false);
  const fixture = devSessionsPaginationFixture();
  renderPage(`/orgs/${MOCK_IDS.acme}/dev-sessions`, fixture.transport);
  const rows = () => devSessionRows(false);

  await waitFor(() => expect(rows()).toHaveLength(50));
  await activateShowMore();
  await waitFor(() => expect(fixture.pageTokens).toEqual(["", "cursor-1"]));

  const outside = screen.getByRole<HTMLButtonElement>("button", {
    name: "Hide CLI & MCP quick start",
  });
  await act(async () => {
    outside.focus();
  });
  expect(document.activeElement).toBe(outside);

  await act(async () => {
    fixture.releaseContinuation();
  });
  await waitFor(() => expect(rows()).toHaveLength(99));
  expect(document.activeElement).toBe(outside);
});

test("does not move focus to retry when a failed continuation completes after focus leaves pagination", async () => {
  mockMobileLayout(false);
  const fixture = devSessionsPaginationFixture({ fail: true });
  renderPage(`/orgs/${MOCK_IDS.acme}/dev-sessions`, fixture.transport);
  const rows = () => devSessionRows(false);

  await waitFor(() => expect(rows()).toHaveLength(50));
  await activateShowMore();
  await waitFor(() => expect(fixture.pageTokens).toEqual(["", "cursor-1"]));

  const outside = screen.getByRole<HTMLButtonElement>("button", {
    name: "Hide CLI & MCP quick start",
  });
  await act(async () => {
    outside.focus();
  });
  expect(document.activeElement).toBe(outside);

  await act(async () => {
    fixture.releaseContinuation();
  });
  await screen.findByRole("button", { name: "Try again" });
  expect(document.activeElement).toBe(outside);
});
