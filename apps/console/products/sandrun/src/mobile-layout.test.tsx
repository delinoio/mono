// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { LogtoProvider } from "@logto/react";
import { afterEach, describe, expect, rstest, test } from "@rstest/core";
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
import { ListPagination, ShortId } from "./components/ui.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { LogtoCallbackPage } from "./pages/callback.tsx";
import { RouterProvider } from "./router.tsx";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

const queryClients = new Set<QueryClient>();

test("short IDs expose the full value through a focusable disclosure", () => {
  const id = "0193b000-0000-7000-8000-0000000000b1";
  render(<ShortId id={id} />);

  const disclosure = screen.getByText("0193b000…00b1").closest("summary");
  expect(disclosure).toBeTruthy();
  expect(disclosure?.getAttribute("aria-label")).toBe(id);
  disclosure?.focus();
  expect(document.activeElement).toBe(disclosure);
  expect(disclosure?.closest("details")?.open).toBe(false);
  expect(screen.queryByText(id)).toBeNull();

  fireEvent.click(disclosure!);
  expect(disclosure?.closest("details")?.open).toBe(true);
  expect(screen.getByText(id)).toBeTruthy();
});

test("short IDs that are already complete stay as plain text", () => {
  render(<ShortId id="queued-job" />);
  expect(screen.getByText("queued-job").closest("summary")).toBeNull();
});

afterEach(async () => {
  cleanup();
  rstest.restoreAllMocks();
  window.sessionStorage.clear();
  const clients = [...queryClients];
  queryClients.clear();
  for (const queryClient of clients) {
    await queryClient.cancelQueries();
    for (const mutation of queryClient.getMutationCache().getAll()) {
      mutation.destroy();
    }
    queryClient.clear();
  }
});

function installMatchMedia(initialMatches: boolean) {
  let matches = initialMatches;
  const listeners = new Set<(event: MediaQueryListEvent) => void>();
  const spy = rstest.spyOn(window, "matchMedia").mockImplementation((query) => {
    const isTarget = query === MOBILE_TABLE_QUERY;
    return {
      get matches() {
        return isTarget ? matches : false;
      },
      media: query,
      onchange: null,
      addEventListener: (
        _type: string,
        listener: EventListenerOrEventListenerObject,
      ) => {
        if (isTarget && typeof listener === "function") {
          listeners.add(listener as (event: MediaQueryListEvent) => void);
        }
      },
      removeEventListener: (
        _type: string,
        listener: EventListenerOrEventListenerObject,
      ) => {
        if (isTarget && typeof listener === "function") {
          listeners.delete(listener as (event: MediaQueryListEvent) => void);
        }
      },
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    } as MediaQueryList;
  });

  return {
    spy,
    setMatches(next: boolean) {
      matches = next;
      const event = {
        matches: next,
        media: MOBILE_TABLE_QUERY,
      } as MediaQueryListEvent;
      for (const listener of listeners) {
        listener(event);
      }
    },
  };
}

function renderConsole(
  path: string,
  transport: Transport = createMockTransport(),
) {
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
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  queryClients.add(queryClient);
  return render(
    <AuthContextProvider value={auth}>
      <Console
        config={config}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
}

describe("mobile stylesheet rules", () => {
  const css = readFileSync(
    join(dirname(fileURLToPath(import.meta.url)), "index.css"),
    "utf8",
  );

  test("isolates link color from delino-ui buttons", () => {
    expect(css).toContain("a:where(:not(.dui-button)) {");
    expect(css).not.toMatch(/(?:^|\n)a\s*\{/);
  });

  test("underlines inline links before hover", () => {
    expect(css).toContain(
      "a:where(:not(.dui-button)) {\n  color: var(--dui-color-accent-graphic);\n  text-decoration: underline;\n}",
    );
  });

  test("preserves delino-ui sidebar navigation link colors without underlines", () => {
    expect(css).toMatch(
      /\.sidenav\s+\.dui-sidebar-list\s+a\s*\{[^}]*color:\s*var\(--dui-color-text-muted\);[^}]*text-decoration:\s*none;/,
    );
    expect(css).toMatch(
      /\.sidenav\s+\.dui-sidebar-list\s+a:hover\s*\{[^}]*color:\s*var\(--dui-color-text\);[^}]*text-decoration:\s*none;/,
    );
    expect(css).toMatch(
      /\.sidenav\s+\.dui-sidebar-list\s+a\[aria-current="page"\]\s*\{[^}]*color:\s*var\(--dui-color-accent-graphic\);/,
    );
  });

  test("sets sticky topbar scroll-padding and embedded shell height", () => {
    expect(css).toContain(
      "scroll-padding-top: calc(var(--topbar-height, 56px) + 8px);",
    );
    expect(css).toContain(
      ".console-product-shell .dui-app-shell {\n  min-height: 0;\n}",
    );
  });

  test("uses safe responsive minmax tracks for ProfileDialog, profiles and details", () => {
    expect(css).toContain(
      "grid-template-columns: repeat(auto-fit, minmax(min(220px, 100%), 1fr));",
    );
    expect(css).toContain(
      "grid-template-columns: repeat(auto-fill, minmax(min(380px, 100%), 1fr));",
    );
    expect(css).toContain(
      "grid-template-columns: repeat(auto-fill, minmax(min(220px, 100%), 1fr));",
    );
  });

  test("wraps status badges inside narrow data cards", () => {
    expect(css).toMatch(
      /\.data-card-status \{[^}]*flex-shrink:\s*1;[^}]*min-width:\s*0;[^}]*max-width:\s*100%;/,
    );
    expect(css).toMatch(
      /\.data-card-status \.dui-badge \{[^}]*max-width:\s*100%;[^}]*white-space:\s*normal;[^}]*overflow-wrap:\s*anywhere;/,
    );
  });

  test("adds top spacing to ListPagination, mobile filter rules and coarse pointer targets", () => {
    expect(css).toContain(".list-pagination {\n  margin-top: 16px;\n}");
    expect(css).toContain(".topbar .notice {");
    expect(css).toContain("justify-self: start;");
    expect(css).toContain("@media (pointer: coarse)");
    expect(css).toContain("min-height: 44px;");
  });

  test("reserves room in the tabs toolbar for segment focus outlines", () => {
    expect(css).toMatch(
      /\.tabs-toolbar \.dui-segmented-control \{\s*padding:\s*5px;/,
    );
  });
});

describe("ListPagination spacing container", () => {
  test("wraps Show more and continuation errors in .list-pagination", () => {
    const fetchNextPage = rstest.fn();
    const { rerender, container } = render(
      <ListPagination
        query={{
          data: { pages: [] },
          error: null,
          isPending: false,
          isFetching: false,
          fetchStatus: "idle",
          hasNextPage: true,
          isFetchNextPageError: false,
          refetch: () => {},
          fetchNextPage,
        }}
      />,
    );

    const wrapper = container.querySelector(".list-pagination");
    expect(wrapper).toBeTruthy();
    expect(
      within(wrapper as HTMLElement).getByRole("button", { name: "Show more" }),
    ).toBeTruthy();

    rerender(
      <ListPagination
        query={{
          data: { pages: [] },
          error: new ConnectError("offline", Code.Unavailable),
          isPending: false,
          isFetching: false,
          fetchStatus: "idle",
          hasNextPage: true,
          isFetchNextPageError: true,
          refetch: () => {},
          fetchNextPage,
        }}
      />,
    );

    const errorWrapper = container.querySelector(".list-pagination");
    expect(errorWrapper).toBeTruthy();
    expect(within(errorWrapper as HTMLElement).getByRole("alert")).toBeTruthy();
  });
});

describe("CallbackError container", () => {
  test("wraps callback errors in main.content.content-narrow", async () => {
    window.sessionStorage.setItem("logto:app:signInSession", "{not json");
    window.history.replaceState(null, "", "/callback?code=x&state=y");

    await act(async () => {
      render(
        <LogtoProvider
          config={{ endpoint: "https://logto.test", appId: "app" }}
        >
          <RouterProvider>
            <LogtoCallbackPage appId="app" />
          </RouterProvider>
        </LogtoProvider>,
      );
    });

    const main = screen.getByRole("main");
    expect(main.classList.contains("content")).toBe(true);
    expect(main.classList.contains("content-narrow")).toBe(true);
    expect(within(main).getByRole("alert").textContent).toBe(
      "Something went wrong. Try again.",
    );
  });
});

describe("ProfileDialog safe field-row layout", () => {
  test("renders Warm count NumberInput inside .field-row", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    const createButton = await screen.findByRole("button", {
      name: "Create runner profile",
    });

    await act(async () => {
      fireEvent.click(createButton);
    });

    const dialog = await screen.findByRole("dialog", {
      name: "Create a runner profile",
    });
    const warmCountInput = within(dialog).getByLabelText("Warm count");
    expect(warmCountInput.closest(".field-row")).toBeTruthy();
  });
});

describe("mobile card layout for wide tables (<= 760px)", () => {
  test("OverviewPage renders queue and device cards on mobile", async () => {
    installMatchMedia(true);
    renderConsole(`/orgs/${MOCK_IDS.acme}`);

    const queueList = await screen.findByRole("list", {
      name: "Waiting requests",
    });
    expect(within(queueList).getAllByRole("listitem").length).toBeGreaterThan(
      0,
    );
    expect(
      screen.queryByRole("table", { name: "Waiting requests" }),
    ).toBeNull();

    const devicesList = await screen.findByRole("list", { name: "Devices" });
    expect(within(devicesList).getAllByRole("listitem").length).toBeGreaterThan(
      0,
    );
    expect(devicesList.querySelector(".meter-cell")).toBeTruthy();
    expect(screen.queryByRole("table", { name: "Devices" })).toBeNull();
  });

  test("RequestsPage renders cards with cancel action on mobile", async () => {
    installMatchMedia(true);
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`);

    const list = await screen.findByRole("list", { name: "Requests" });
    expect(within(list).getAllByRole("listitem").length).toBeGreaterThan(0);
    expect(screen.queryByRole("table", { name: "Requests" })).toBeNull();

    const cancelButton = within(list).getAllByRole("button", {
      name: /^Cancel request /,
    })[0]!;
    expect(cancelButton.closest(".data-card-actions")).toBeTruthy();
    await act(async () => {
      fireEvent.click(cancelButton);
    });
    expect(
      await screen.findByRole("alertdialog", { name: "Cancel this request?" }),
    ).toBeTruthy();
  });

  test("RequestsPage returns focus to the matching card action after crossing the mobile breakpoint", async () => {
    const media = installMatchMedia(false);
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`);

    const table = await screen.findByRole("table", { name: "Requests" });
    const jobRow = within(table)
      .getAllByRole("row")
      .find(
        (row) =>
          row.textContent?.includes("acme-robotics/firmware") === true &&
          within(row).queryByRole("button", { name: /^Cancel request / }) !==
            null,
      );
    expect(jobRow).toBeDefined();
    const tableCancel = within(jobRow as HTMLElement).getByRole("button", {
      name: /^Cancel request /,
    });
    await act(async () => {
      tableCancel.focus();
      fireEvent.click(tableCancel);
    });
    const dialog = await screen.findByRole("alertdialog", {
      name: "Cancel this request?",
    });
    expect(dialog.textContent).toContain(MOCK_IDS.queuedJob);

    await act(async () => {
      media.setMatches(true);
    });
    await waitFor(() =>
      expect(screen.queryByRole("table", { name: "Requests" })).toBeNull(),
    );
    const list = screen.getByRole("list", { name: "Requests" });
    const jobCard = within(list)
      .getAllByRole("listitem")
      .find(
        (card) =>
          card.textContent?.includes("acme-robotics/firmware") === true &&
          within(card).queryByRole("button", { name: /^Cancel request / }) !==
            null,
      );
    expect(jobCard).toBeDefined();
    const cardCancel = within(jobCard as HTMLElement).getByRole("button", {
      name: /^Cancel request /,
    });
    expect(cardCancel).not.toBe(tableCancel);

    await act(async () => {
      fireEvent.keyDown(screen.getByRole("alertdialog"), { key: "Escape" });
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await waitFor(() => expect(document.activeElement).toBe(cardCancel));
  });

  test("RunnersPage renders cards with delete action on mobile", async () => {
    installMatchMedia(true);
    renderConsole(`/orgs/${MOCK_IDS.acme}/runners`);

    const list = await screen.findByRole("list", { name: "Runners" });
    expect(within(list).getAllByRole("listitem").length).toBeGreaterThan(0);
    expect(screen.queryByRole("table", { name: "Runners" })).toBeNull();

    const deleteButton = within(list).getAllByRole("button", {
      name: /^Delete runner /,
    })[0]!;
    expect(deleteButton.closest(".data-card-actions")).toBeTruthy();
    await act(async () => {
      fireEvent.click(deleteButton);
    });
    expect(
      await screen.findByRole("alertdialog", { name: "Delete this runner?" }),
    ).toBeTruthy();
  });

  test("DevSessionsPage uses .table-actions on desktop and .data-card-actions on mobile", async () => {
    const media = installMatchMedia(false);
    renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`);

    const table = await screen.findByRole("table", { name: "Dev sessions" });
    const actionsWrap = table.querySelector(".table-actions");
    expect(actionsWrap).toBeTruthy();
    expect(
      within(actionsWrap as HTMLElement).getByRole("button", {
        name: "Delete",
      }),
    ).toBeTruthy();

    await act(async () => {
      media.setMatches(true);
    });

    await waitFor(() =>
      expect(screen.queryByRole("table", { name: "Dev sessions" })).toBeNull(),
    );
    const list = screen.getByRole("list", { name: "Dev sessions" });
    expect(within(list).getAllByRole("listitem").length).toBeGreaterThan(0);
    expect(list.querySelector(".data-card-actions")).toBeTruthy();
  });

  test("AuditPage wraps desktop cells and renders cards on mobile", async () => {
    const media = installMatchMedia(false);
    renderConsole(`/orgs/${MOCK_IDS.acme}/audit`);

    const table = await screen.findByRole("table", { name: "Audit events" });
    const firstRow = within(table).getAllByRole("row")[1]!;
    const wrappedCells = firstRow.querySelectorAll("td.wrap");
    expect(wrappedCells.length).toBe(4);

    await act(async () => {
      media.setMatches(true);
    });

    await waitFor(() =>
      expect(screen.queryByRole("table", { name: "Audit events" })).toBeNull(),
    );
    const list = screen.getByRole("list", { name: "Audit events" });
    const cards = within(list).getAllByRole("listitem");
    expect(cards.length).toBeGreaterThan(0);

    // The full target ID is text with its own copy button, not a hover title.
    const target = within(cards[0]!);
    expect(target.getByText(MOCK_IDS.queuedDev)).toBeTruthy();
    const writeText = rstest
      .spyOn(window.navigator.clipboard, "writeText")
      .mockResolvedValue(undefined);
    fireEvent.click(
      target.getByRole("button", {
        name: `Copy Dev session ${MOCK_IDS.queuedDev}`,
      }),
    );
    expect(writeText).toHaveBeenCalledWith(MOCK_IDS.queuedDev);
  });

  test("caps fixed-width OrgShell loading placeholders to their container width", () => {
    const pendingTransport: Transport = {
      ...createMockTransport(),
      unary: (_method, signal) =>
        new Promise((_resolve, reject) => {
          signal?.addEventListener(
            "abort",
            () => reject(new ConnectError("aborted", Code.Canceled)),
            { once: true },
          );
        }),
    };
    const { container } = renderConsole(
      `/orgs/${MOCK_IDS.acme}/members`,
      pendingTransport,
    );
    const main = container.querySelector(".dui-shell-skeleton-main");
    expect(main).not.toBeNull();
    const fixedWidthPlaceholders = [...(main?.children ?? [])].filter(
      (el): el is HTMLElement =>
        el.classList.contains("dui-skeleton") &&
        (el as HTMLElement).style.width !== "",
    );
    expect(fixedWidthPlaceholders.map((el) => el.style.width)).toEqual([
      "220px",
      "320px",
    ]);
    expect(fixedWidthPlaceholders.map((el) => el.style.maxWidth)).toEqual([
      "100%",
      "100%",
    ]);
  });
});
