// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import type { Mount } from "./router.tsx";

const ORG = `/orgs/${MOCK_IDS.acme}`;

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 60));
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

/** Activates a control as a keyboard user does: it holds focus first. */
async function press(element: HTMLElement) {
  await act(async () => {
    element.focus();
    fireEvent.click(element);
  });
  await settle();
}

async function choose(filter: string, option: string) {
  const trigger = await screen.findByRole<HTMLButtonElement>("combobox", {
    name: filter,
  });
  // The profile filter is disabled until the profile list loads.
  await waitFor(() => expect(trigger.disabled).toBe(false));
  await click(trigger);
  await click(await screen.findByRole("option", { name: option }));
}

/** Returns the browser to an earlier history entry, as Back does. */
async function goBack(address: string) {
  await act(async () => {
    window.history.replaceState(null, "", address);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  await settle();
}

const address = () => window.location.pathname + window.location.search;

function renderConsole(path: string, mount?: Mount) {
  const mock = createMockTransport();
  const inputs: Record<string, unknown[]> = {};
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      (inputs[method.name] ??= []).push(args[3]);
      return mock.unary(method, ...args);
    },
  };
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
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
  window.history.replaceState(null, "", path);
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={queryClient}
        mount={mount}
      />
    </AuthContextProvider>,
  );
  return { inputs, last: (method: string) => inputs[method]?.at(-1) };
}

function selected(filter: string) {
  return screen.getByRole("combobox", { name: filter }).textContent;
}

function showEnded(name: string) {
  return screen.getByRole("checkbox", { name });
}

async function filterRows() {
  await screen.findByRole("combobox", { name: "Runner profile" });
  await waitFor(() =>
    expect(selected("Runner profile")).toContain("linux-build"),
  );
}

describe("list filters in the history entry", () => {
  test("Back restores the Requests filters", async () => {
    const view = renderConsole(`${ORG}/requests`);
    const entries = window.history.length;
    await choose("Kind", "GitHub job");
    await choose("Runner profile", "linux-build");
    await click(showEnded("Show ended requests"));
    await choose("State", "Failed");
    // Filter changes replace the entry, so one Back leaves the page.
    expect(window.history.length).toBe(entries);
    const filtered = address();
    const listed = view.last("ListRequests");
    expect(listed).toMatchObject({
      runnerProfileId: MOCK_IDS.linuxProfile,
      includeEnded: true,
    });

    await click(screen.getByRole("link", { name: "Runners" }));
    await goBack(filtered);

    await filterRows();
    expect(selected("Kind")).toContain("GitHub job");
    expect(selected("State")).toContain("Failed");
    expect(view.last("ListRequests")).toMatchObject({
      kind: (listed as { kind: number }).kind,
      states: (listed as { states: number[] }).states,
      runnerProfileId: MOCK_IDS.linuxProfile,
    });

    await choose("State", "All states");
    expect(showEnded("Show ended requests").getAttribute("aria-checked")).toBe(
      "true",
    );

    await click(screen.getByRole("button", { name: "Clear filters" }));
    expect(address()).toBe(`${ORG}/requests`);
    expect(selected("Kind")).toContain("All kinds");
  });

  test.each([
    { path: "requests", state: "Failed", firstFilter: "Kind" },
    { path: "runners", state: "Failed", firstFilter: "State" },
  ])(
    "Clear filters returns focus to the first filter on $path",
    async ({ path, state, firstFilter }) => {
      renderConsole(`${ORG}/${path}`);
      await screen.findByRole("combobox", { name: firstFilter });
      await choose("State", state);
      const clear = await screen.findByRole("button", {
        name: "Clear filters",
      });
      await press(clear);
      expect(address()).toBe(`${ORG}/${path}`);
      expect(
        screen.queryByRole("button", { name: "Clear filters" }),
      ).toBeNull();
      expect(document.activeElement).toBe(
        screen.getByRole("combobox", { name: firstFilter }),
      );
    },
  );

  test("Back restores the Runners filters", async () => {
    const view = renderConsole(`${ORG}/runners`);
    await choose("Runner profile", "linux-build");
    await click(showEnded("Show ended runners"));
    const ended = address();
    await click(screen.getByRole("link", { name: "Requests" }));
    await goBack(ended);
    await filterRows();
    expect(showEnded("Show ended runners").getAttribute("aria-checked")).toBe(
      "true",
    );
    expect(view.last("ListRunners")).toMatchObject({
      runnerProfileId: MOCK_IDS.linuxProfile,
      includeEnded: true,
    });

    await choose("State", "Busy");
    const busy = address();
    await click(screen.getByRole("link", { name: "Requests" }));
    await goBack(busy);
    expect(selected("State")).toContain("Busy");
  });

  test("Back restores the Runner profiles workload filter", async () => {
    renderConsole(`${ORG}/profiles`);
    await screen.findByText(/^linux-build ·/);
    await click(screen.getByRole("radio", { name: "Dev session" }));
    expect(screen.queryByText(/^linux-build ·/)).toBeNull();
    const filtered = address();

    await click(screen.getByRole("link", { name: "Runners" }));
    await goBack(filtered);

    expect(
      screen
        .getByRole("radio", { name: "Dev session" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(screen.queryByText(/^linux-build ·/)).toBeNull();
  });

  test("a navigation and unknown values open an unfiltered list", async () => {
    const view = renderConsole(
      `${ORG}/requests?kind=99&state=oops&profile=missing&ended=yes`,
    );
    await screen.findByRole("table", { name: "Requests" });
    expect(selected("Kind")).toContain("All kinds");
    expect(selected("State")).toContain("All states");
    expect(selected("Runner profile")).toContain("All");
    expect(view.last("ListRequests")).toMatchObject({
      runnerProfileId: "",
      includeEnded: false,
      states: [],
    });
    expect(screen.queryByRole("button", { name: "Clear filters" })).toBeNull();

    await choose("Kind", "GitHub job");
    await click(screen.getByRole("link", { name: "Runners" }));
    await click(screen.getByRole("link", { name: "Requests" }));
    expect(selected("Kind")).toContain("All kinds");
  });

  test("keeps the mounted path of an embedded console", async () => {
    const mount = {
      organizationPath: "/orgs/acme",
      organizationId: MOCK_IDS.acme,
    };
    renderConsole("/orgs/acme/sandrun/requests", mount);
    await screen.findByRole("table", { name: "Requests" });
    await choose("Kind", "GitHub job");
    expect(window.location.pathname).toBe("/orgs/acme/sandrun/requests");
    expect(window.location.search).toContain("kind=");
  });
});
