// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  AgentVendor,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  type ListSessionsRequest,
  SessionSchema,
  SessionService,
  type ListSessionsResponse,
} from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, expect, test } from "@rstest/core";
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
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_OTHER_USER,
  MOCK_USER,
} from "./mock/mock-api.ts";
import { SessionFilter, writeSessionFilter } from "./storage.ts";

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
  window.localStorage.clear();
  window.sessionStorage.clear();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

function renderConsole(path: string, transport: Transport) {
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

test("restores the selected session link after browser Back from metadata", async () => {
  const listPath = `/orgs/${MOCK_IDS.acme}/sessions`;
  const base = createMockTransport({ agentStepMs: 5 });
  const sessions = Array.from({ length: 50 }, (_, index) =>
    create(SessionSchema, {
      sessionId:
        index === 41 ? MOCK_IDS.otherSession : `session-row-${index + 1}`,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_OTHER_USER,
      label: `Session row ${index + 1}`,
      vendor: AgentVendor.CLAUDE_CODE,
      state: SessionState.RUNNING,
    }),
  );
  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      const response = await base.unary(method, ...args);
      if (method.name !== "ListSessions") return response;
      return {
        ...response,
        message: {
          ...(response.message as ListSessionsResponse),
          sessions,
          nextPageToken: "",
        },
      } as never;
    },
  };
  writeSessionFilter(SessionFilter.All);
  renderConsole(listPath, transport);

  const list = await screen.findByRole("list", { name: "Sessions" });
  await waitFor(() =>
    expect(within(list).getAllByRole("link")).toHaveLength(50),
  );
  const row42 = within(list).getAllByRole<HTMLAnchorElement>("link")[41]!;
  await act(async () => {
    row42.focus();
  });
  expect(document.activeElement).toBe(row42);

  // A browser sends a click when the user presses Enter on a link.
  await act(async () => {
    fireEvent.keyDown(row42, { key: "Enter" });
    fireEvent.click(row42);
  });
  await screen.findByText(
    "This session belongs to another member. Only its owner can read the chat.",
  );

  await act(async () => {
    window.history.back();
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(window.location.pathname).toBe(listPath);
  const restored = await screen.findByRole("list", { name: "Sessions" });
  await waitFor(() =>
    expect(within(restored).getAllByRole("link")).toHaveLength(50),
  );
  const restoredRow42 =
    within(restored).getAllByRole<HTMLAnchorElement>("link")[41]!;
  await waitFor(() => expect(document.activeElement).toBe(restoredRow42));

  await pressTab();
  const next = document.activeElement;
  expect(next).not.toBe(document.body);
  expect(next?.getAttribute("aria-label")).toContain("Session row 43");
});

test("moves focus into the newly loaded sessions after Show more disappears", async () => {
  const listPath = `/orgs/${MOCK_IDS.acme}/sessions`;
  const base = createMockTransport({ agentStepMs: 5 });
  const sessions = Array.from({ length: 53 }, (_, index) =>
    create(SessionSchema, {
      sessionId: `session-row-${index + 1}`,
      organizationId: MOCK_IDS.acme,
      ownerUserId: MOCK_OTHER_USER,
      label: `Session row ${index + 1}`,
      vendor: AgentVendor.CLAUDE_CODE,
      state: SessionState.RUNNING,
    }),
  );
  const firstPage = sessions.slice(0, 50);
  const lastPage = sessions.slice(50);
  // Workaround: the console tsconfig lib is ES2023, which lacks
  // Promise.withResolvers. Remove this when the lib includes ES2024.
  let releaseContinuation = () => {};
  const held = new Promise<void>((resolve) => {
    releaseContinuation = resolve;
  });
  let continuationStarted = false;
  const pageTokens: string[] = [];
  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      if (method.name !== "ListSessions") {
        return base.unary(method, ...args);
      }
      const token = (args[3] as Partial<ListSessionsRequest>).pageToken ?? "";
      if (token !== "" && token !== "cursor-1") {
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      }
      if (token === "cursor-1") {
        continuationStarted = true;
        await held;
      }
      const response = await base.unary(method, ...args);
      const page = response.message as ListSessionsResponse;
      page.sessions = token === "" ? firstPage : lastPage;
      page.nextPageToken = token === "" ? "cursor-1" : "";
      pageTokens.push(token);
      return response;
    },
  };
  const queryKey = createConnectQueryKey({
    schema: SessionService.method.listSessions,
    input: { organizationId: MOCK_IDS.acme },
    transport,
    cardinality: "infinite",
  });
  writeSessionFilter(SessionFilter.All);
  try {
    renderConsole(listPath, transport);
    const list = await screen.findByRole("list", { name: "Sessions" });
    await waitFor(() =>
      expect(within(list).getAllByRole("link")).toHaveLength(50),
    );
    // The first change stream reloads the list once; wait for it before paging.
    await waitFor(() =>
      expect(
        pageTokens.filter((token) => token === "").length,
      ).toBeGreaterThanOrEqual(2),
    );
    await waitFor(() =>
      expect(
        queryClient?.getQueryCache().find({ queryKey, exact: false })?.state
          .fetchStatus,
      ).toBe("idle"),
    );

    const showMore = screen.getByRole<HTMLButtonElement>("button", {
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
    await waitFor(() => expect(continuationStarted).toBe(true));
    const loading = screen.getByRole<HTMLButtonElement>("button", {
      name: "Show more",
    });
    expect(loading.disabled).toBe(false);
    expect(loading.getAttribute("aria-disabled")).toBe("true");
    expect(document.activeElement).toBe(loading);

    await act(async () => {
      releaseContinuation();
    });
    const rows = () =>
      within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
        "link",
      );
    await waitFor(() => expect(rows()).toHaveLength(53));
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    expect(document.activeElement).not.toBe(document.body);

    await pressTab();
    const firstAdded = document.activeElement;
    expect(firstAdded).not.toBe(document.body);
    expect(firstAdded?.getAttribute("aria-label")).toContain("Session row 51");

    await pressTab();
    const secondAdded = document.activeElement;
    expect(secondAdded).not.toBe(document.body);
    expect(secondAdded?.getAttribute("aria-label")).toContain("Session row 52");
  } finally {
    releaseContinuation();
  }
});
