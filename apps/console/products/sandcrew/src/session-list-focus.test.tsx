// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  AgentVendor,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  SessionSchema,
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
