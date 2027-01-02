// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { create as createMessage, isMessage } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { type ReactNode, StrictMode } from "react";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  BaseImage,
  type DeviceLimitsInput,
  type Resources,
  Role,
  SandboxState,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import {
  BillingService,
  type LinkBillingAccountRequest,
} from "@delino/ownsand-protos/v1/billing_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import type { RemoveMemberRequest } from "@delino/ownsand-protos/v1/member_pb";
import type {
  CreateSandboxRequest,
  Sandbox,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  type GetOrganizationResponse,
  type ListOrganizationsResponse,
  ListOrganizationsResponseSchema,
  OrganizationService,
} from "@delino/ownsand-protos/v1/organization_pb";
import {
  ListSnapshotsResponseSchema,
  SnapshotSchema,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  focusManager,
  type InfiniteData,
  QueryClient,
} from "@tanstack/react-query";
import { toast } from "delino-ui/toast";
import { Console } from "./App.tsx";
import { createQueryClient, invalidateServices } from "./api.ts";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode, type ConsoleConfig } from "./config.ts";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { shortIdText } from "./components/ui.tsx";
import { pendingInvitation } from "./invitation.ts";
import { QueryClientTracker } from "./query-client-teardown.ts";
import { RouteId, RouterProvider, useRouter } from "./router.tsx";
import {
  createMockTransport,
  MOCK_BILLING_ACCOUNTS,
  MOCK_IDS,
  MOCK_INVITATION_SECRET,
  MOCK_USER,
  MockBillingState,
} from "./mock/mock-api.ts";
import {
  fullListRefresh,
  type HeldCall,
  holdingTransport as holdMockTransport,
  USAGE_TABLE_NAME,
} from "./test-support.tsx";
import {
  FIRST_KEY_ID,
  KEY_PREFIX,
  OTHER_KEY_PREFIX,
  SECOND_KEY_ID,
  apiKeyCollisionTransport,
} from "../e2e/api-key-collision-fixture.ts";
import {
  FIXTURE_ORGANIZATION_ID,
  FIXTURE_ORGANIZATION_NAME,
  MIXED_CASE_ORGANIZATION_ID,
  organizationUuidTransport,
} from "../e2e/organization-uuid-fixture.ts";
import {
  lastKnownStateCases,
  withLastKnownState,
} from "../e2e/sandbox-last-known-state-fixture.ts";
import {
  mockSandboxTransition,
  SandboxTransitionOutcome,
} from "../e2e/sandbox-transition-mock.ts";

/** The seeded Acme invitation, which the mock user cannot accept: already a member. */
const MOCK_ACME_INVITATION_SECRET = "osi_7f3a_unused";

/**
 * The timeout of a test that renders a list of more than one page. The
 * 5-second default is too short for such a list in happy-dom on a busy CI
 * runner; paged-lists.test.tsx uses the same value.
 */
const LONG_LIST_TEST_TIMEOUT_MS = 60_000;

/** Waits for a row of such a list longer than the 1-second findBy default. */
const LONG_LIST_WAIT = { timeout: 20_000 };

const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

/** The query clients of the running test; afterEach disposes of them. */
const queryClients = new QueryClientTracker();

function renderConsole(
  path: string,
  options: {
    signedIn?: boolean;
    mount?: { organizationPath: string; organizationId: string };
    transport?: Transport;
    config?: ConsoleConfig;
    queryClient?: QueryClient;
    /** The signed-in user; the mock user by default. */
    userId?: string;
    strict?: boolean;
    /** Reports a sign-in that failed before the redirect. */
    signInFailed?: boolean;
    /** Wraps the console, for example in a language provider. */
    wrap?: (console: ReactNode) => ReactNode;
  } = {},
) {
  window.history.replaceState(null, "", path);
  const signIns: number[] = [];
  const signedIn = options.signedIn ?? true;
  const auth: Auth = {
    isLoading: false,
    isAuthenticated: signedIn,
    userId: signedIn ? (options.userId ?? MOCK_USER) : undefined,
    signIn: async () => {
      signIns.push(1);
    },
    signInFailed: options.signInFailed ?? false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  // Track the client, created or injected, so that afterEach disposes of it.
  const queryClient = queryClients.track(
    options.queryClient ??
      new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      }),
  );
  const tree = (
    <AuthContextProvider value={auth}>
      <Console
        config={options.config ?? config}
        mount={options.mount}
        transport={options.transport ?? createMockTransport()}
        queryClient={queryClient}
      />
    </AuthContextProvider>
  );
  const content = options.wrap ? options.wrap(tree) : tree;
  render(options.strict ? <StrictMode>{content}</StrictMode> : content);
  return { signIns };
}

test("the organization error link returns to the catalog in the current document", async () => {
  renderConsole("/orgs/acme/ownsand", {
    mount: {
      organizationPath: "/orgs/acme",
      organizationId: "0193a000-0000-7000-8000-000000000099",
    },
  });
  const link = await screen.findByRole("link", {
    name: "Go to your organizations",
  });
  using assign = rs
    .spyOn(window.location, "assign")
    .mockImplementation(() => {});
  const visit = rs.fn();
  window.addEventListener("popstate", visit, { once: true });
  fireEvent.click(link);
  expect(assign).not.toHaveBeenCalled();
  expect(window.location.pathname).toBe("/orgs/acme/");
  expect(visit).toHaveBeenCalledTimes(1);
});

test("a missing mounted product path keeps local navigation", async () => {
  renderConsole("/orgs/acme/ownsand/not-here", {
    mount: { organizationPath: "/orgs/acme", organizationId: MOCK_IDS.acme },
  });

  expect(
    await screen.findByRole("heading", { name: "Page not found" }),
  ).toBeTruthy();
  expect(screen.getByRole("main")).toBeTruthy();
  expect(
    within(screen.getByRole("main"))
      .getByRole("link", { name: "Sandboxes" })
      .getAttribute("href"),
  ).toBe("/orgs/acme/ownsand");
});

async function settle(ms = 30) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  // Dispose of the clients after the unmount, so that no observer starts a
  // new fetch. This drops their caches and pending garbage-collection timers
  // instead of keeping them for the rest of the worker.
  await queryClients.dispose();
  // The toaster and its screen reader announcers are module state outside
  // the rendered tree: a toast or an announcement of one test must not
  // appear in the document of the next one. The UI SDK writes an
  // announcement 100 ms after the toast, so a test that ends sooner leaves a
  // pending write. Remove the live regions instead of clearing them: that
  // write then goes to a detached region, and the next announcement creates
  // a new one.
  toast.dismiss();
  for (const announcer of document.querySelectorAll(
    "[data-ui-sdk-announcer]",
  )) {
    announcer.remove();
  }
});

describe("organizations", () => {
  test("lists the caller's organizations with the caller's role", async () => {
    renderConsole("/");
    expect(
      await screen.findByRole("link", { name: /Acme Robotics/ }),
    ).toBeTruthy();
    expect(
      screen.getByRole("link", { name: /Northwind Labs/ }).textContent,
    ).toContain("Member");
  });

  /**
   * A mock control plane that holds 50 organizations besides the seeded
   * ones, and the page sizes of the ListOrganizations requests that reach it.
   * The mock returns 50 organizations per page by default, so only the
   * requested page size tells a request for 200 from one for 50.
   */
  async function manyOrganizations() {
    const mock = createMockTransport();
    const client = createClient(OrganizationService, mock);
    for (let i = 0; i < 50; i++) {
      await client.createOrganization({ name: `Extra ${i}` });
    }
    const pageSizes: number[] = [];
    const transport: Transport = {
      ...mock,
      unary: (method, ...rest) => {
        if (method.name === "ListOrganizations") {
          pageSizes.push((rest[3] as { pageSize: number }).pageSize);
        }
        return mock.unary(method, ...rest);
      },
    };
    return { transport, pageSizes };
  }

  test("requests pages of 200 organizations on the organizations page", async () => {
    const { transport, pageSizes } = await manyOrganizations();
    renderConsole("/", { transport });
    expect(await screen.findByRole("link", { name: /Extra 49/ })).toBeTruthy();
    expect(pageSizes.length).toBeGreaterThan(0);
    expect(pageSizes.every((size) => size === 200)).toBe(true);
  });

  // The organizations page mounts the top bar without an organization, so it
  // never renders the switcher: this case opens an organization route, where
  // the switcher is the only consumer that the test can observe.
  test("requests pages of 200 organizations in the switcher", async () => {
    const { transport, pageSizes } = await manyOrganizations();
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("combobox", { name: "Organization" }),
      );
    });
    expect(
      await screen.findByRole("option", { name: "Extra 49" }),
    ).toBeTruthy();
    expect(pageSizes.length).toBeGreaterThan(0);
    expect(pageSizes.every((size) => size === 200)).toBe(true);
  });

  /**
   * A control plane whose ListOrganizations returns the seeded organizations
   * of the mock one page each, with the token `page-<n>` that leads to page
   * n. `pages[i]` lists the organization IDs of page i + 1. `failPage` is
   * the 1-based page that fails with `unavailable` while it is set.
   */
  async function pagedOrganizations(
    pages: string[][],
    mock = createMockTransport(),
  ) {
    const real = await createClient(
      OrganizationService,
      mock,
    ).listOrganizations({ pageSize: 200 });
    const state = {
      tokens: [] as string[],
      failPage: undefined as number | undefined,
    };
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name !== "ListOrganizations") {
          return mock.unary(method, ...rest);
        }
        const token = (rest[3] as { pageToken: string }).pageToken;
        state.tokens.push(token);
        const page = token === "" ? 1 : Number(token.slice("page-".length));
        if (state.failPage === page) {
          throw new ConnectError("the page failed", Code.Unavailable);
        }
        // Only the envelope of the response matters; the rows come from `real`.
        const res = await mock.unary(
          method,
          rest[0],
          rest[1],
          rest[2],
          { pageSize: 200 } as never,
          rest[4],
        );
        return {
          ...res,
          message: createMessage(ListOrganizationsResponseSchema, {
            organizations: real.organizations.filter((o) =>
              pages[page - 1]!.includes(o.organizationId),
            ),
            nextPageToken: page < pages.length ? `page-${page + 1}` : "",
          }),
        } as unknown as typeof res;
      },
    };
    return { transport, state };
  }

  test.each([
    FIXTURE_ORGANIZATION_ID,
    FIXTURE_ORGANIZATION_ID.toUpperCase(),
    MIXED_CASE_ORGANIZATION_ID,
  ])("shows the listed organization for route UUID %s", async (id) => {
    const path = `/orgs/${id}/sandboxes`;
    renderConsole(path, {
      transport: organizationUuidTransport(createMockTransport()),
    });
    await screen.findByRole("heading", { name: "Sandboxes" });
    const switcher = await screen.findByRole("combobox", {
      name: "Organization",
    });
    expect(switcher.textContent).toBe(FIXTURE_ORGANIZATION_NAME);
    expect(window.location.pathname).toBe(path);
  });

  test("shows the placeholder for an inaccessible organization after the list completes", async () => {
    renderConsole(`/orgs/${MOCK_IDS.contoso}/sandboxes`, {
      transport: organizationUuidTransport(createMockTransport()),
    });
    await screen.findByText(
      "This item was not found, or you no longer have access to it.",
    );
    const switcher = await screen.findByRole("combobox", {
      name: "Organization",
    });
    expect(switcher.textContent).toBe("Choose an organization");
  });

  test.each([true, false])(
    "selects an uppercase route organization when its page loads (on first page: %s)",
    async (firstPage) => {
      const id = FIXTURE_ORGANIZATION_ID.toUpperCase();
      const pages = [[FIXTURE_ORGANIZATION_ID], [MOCK_IDS.northwind]];
      if (!firstPage) pages.reverse();
      const { transport } = await pagedOrganizations(
        pages,
        organizationUuidTransport(createMockTransport()),
      );
      const { transport: heldTransport, calls } = holdMockTransport(
        ["ListOrganizations"],
        undefined,
        transport,
      );
      renderConsole(`/orgs/${id}/sandboxes`, { transport: heldTransport });
      await waitFor(() => expect(calls.ListOrganizations).toHaveLength(1));
      await act(async () => calls.ListOrganizations![0]!.settle());
      const switcher = await screen.findByRole("combobox", {
        name: "Organization",
      });
      await waitFor(() => expect(calls.ListOrganizations).toHaveLength(2));
      expect(switcher.textContent).toBe(
        firstPage ? FIXTURE_ORGANIZATION_NAME : id,
      );
      await act(async () => calls.ListOrganizations![1]!.settle());
      await waitFor(() =>
        expect(switcher.textContent).toBe(FIXTURE_ORGANIZATION_NAME),
      );

      await act(async () => fireEvent.click(switcher));
      await act(async () =>
        fireEvent.click(screen.getByRole("option", { name: "Northwind Labs" })),
      );
      expect(window.location.pathname).toBe(
        `/orgs/${MOCK_IDS.northwind}/sandboxes`,
      );
      await screen.findByRole("heading", { name: "Sandboxes" });
    },
  );

  test("follows the continuation token and lists a later-page organization with its role", async () => {
    const { transport, state } = await pagedOrganizations([
      [MOCK_IDS.acme],
      [MOCK_IDS.northwind],
    ]);
    renderConsole("/", { transport });
    const later = await screen.findByRole("link", { name: /Northwind Labs/ });
    expect(later.textContent).toContain("Member");
    expect(
      screen.getByRole("link", { name: /Acme Robotics/ }).textContent,
    ).toContain("Owner");
    // The first request has no token, the second one sends the token of the
    // first response, and the page and the switcher share both requests.
    expect(state.tokens).toEqual(["", "page-2"]);
    expect(screen.queryByText("Loading more organizations")).toBeNull();
  });

  test("offers a later-page organization in the switcher", async () => {
    const { transport, state } = await pagedOrganizations([
      [MOCK_IDS.acme],
      [MOCK_IDS.northwind],
    ]);
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("combobox", { name: "Organization" }),
      );
    });
    expect(
      await screen.findByRole("option", { name: "Northwind Labs" }),
    ).toBeTruthy();
    expect(state.tokens).toEqual(["", "page-2"]);
    await act(async () => {
      fireEvent.click(screen.getByRole("option", { name: "Northwind Labs" }));
    });
    await settle(60);
    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.northwind}/sandboxes`,
    );
    // The member of Northwind does not see the admin sections.
    const nav = await screen.findByRole("navigation", { name: "Organization" });
    expect(nav.textContent).not.toContain("API keys");
  });

  test(
    "stops at a final empty page after a full page",
    async () => {
      // The 2 seeded organizations and 198 created ones make a full page of
      // 200 distinct organizations, which the terminal page follows empty.
      const mock = createMockTransport();
      const client = createClient(OrganizationService, mock);
      for (let i = 0; i < 198; i++) {
        await client.createOrganization({ name: `Extra ${i}` });
      }
      const all = await client.listOrganizations({ pageSize: 200 });
      expect(all.organizations).toHaveLength(200);
      const ids = all.organizations.map((o) => o.organizationId);
      expect(new Set(ids).size).toBe(200);
      const { transport, state } = await pagedOrganizations([ids, []], mock);
      renderConsole("/", { transport });
      expect(
        await screen.findByRole("link", { name: /Extra 197/ }, LONG_LIST_WAIT),
      ).toBeTruthy();
      await waitFor(
        () => expect(state.tokens).toEqual(["", "page-2"]),
        LONG_LIST_WAIT,
      );
      await settle(60);
      expect(state.tokens).toEqual(["", "page-2"]);
      // The console keeps every row of the full page and stops.
      const hrefs = screen
        .getAllByRole("link")
        .map((link) => link.getAttribute("href"))
        .filter((href) => href?.startsWith("/orgs/"));
      expect(hrefs).toHaveLength(200);
      expect(new Set(hrefs).size).toBe(200);
      expect(screen.queryByText("Loading more organizations")).toBeNull();
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );

  test("requests no second page when the first response has no token", async () => {
    const { transport, state } = await pagedOrganizations([
      [MOCK_IDS.acme, MOCK_IDS.northwind],
    ]);
    renderConsole("/", { transport });
    await screen.findByRole("link", { name: /Northwind Labs/ });
    await settle(60);
    expect(state.tokens).toEqual([""]);
  });

  test("shows an incomplete list with a retry when a later page fails", async () => {
    const { transport, state } = await pagedOrganizations([
      [MOCK_IDS.acme],
      [MOCK_IDS.northwind],
    ]);
    state.failPage = 2;
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
    const switcher = await screen.findByRole("combobox", {
      name: "Organization",
    });
    const retryName = /Some organizations did not load/;
    await act(async () => fireEvent.click(switcher));
    await screen.findByRole("option", { name: retryName });
    expect(screen.queryByRole("option", { name: "Northwind Labs" })).toBeNull();
    await act(async () => {
      fireEvent.keyDown(document.activeElement ?? document.body, {
        key: "Escape",
      });
    });
    expect(switcher.getAttribute("aria-expanded")).toBe("false");
    await settle(60);
    expect(state.tokens).toEqual(["", "page-2"]);

    state.failPage = undefined;
    await act(async () => fireEvent.click(switcher));
    const retryOption = await screen.findByRole("option", { name: retryName });
    expect(switcher.getAttribute("aria-expanded")).toBe("true");
    expect(state.tokens).toEqual(["", "page-2"]);
    await act(async () => fireEvent.click(retryOption));
    await waitFor(() => expect(state.tokens).toEqual(["", "page-2", "page-2"]));

    await act(async () => fireEvent.click(switcher));
    expect(
      await screen.findByRole("option", { name: "Northwind Labs" }),
    ).toBeTruthy();
    expect(screen.queryByRole("option", { name: retryName })).toBeNull();
    expect(state.tokens).toEqual(["", "page-2", "page-2"]);
  });

  test("hides loaded organizations in the switcher and list after a terminal continuation error", async () => {
    const paged = await pagedOrganizations([
      [MOCK_IDS.acme],
      [MOCK_IDS.northwind],
    ]);
    const { transport, calls } = holdMockTransport(
      ["ListOrganizations"],
      () => true,
      paged.transport,
    );
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
    await waitFor(() => expect(calls.ListOrganizations).toHaveLength(1));
    await act(async () => calls.ListOrganizations![0]!.settle());
    const switcher = await screen.findByRole("combobox", {
      name: "Organization",
    });
    await act(async () => fireEvent.click(switcher));
    expect(
      await screen.findByRole("option", { name: "Acme Robotics" }),
    ).toBeTruthy();

    await act(async () =>
      calls.ListOrganizations![1]!.settle(
        new ConnectError("the page failed", Code.Unauthenticated),
      ),
    );
    await waitFor(() => expect(switcher.isConnected).toBe(false));
    expect(screen.queryByRole("option", { name: "Acme Robotics" })).toBeNull();
    expect(
      screen.queryByRole("option", { name: /Some organizations did not load/ }),
    ).toBeNull();
    expect(
      screen.getByRole("navigation", { name: "Organization" }),
    ).toBeTruthy();

    await act(async () =>
      fireEvent.click(screen.getByRole("link", { name: "OwnSand" })),
    );
    expect(
      await screen.findByText("Your session ended. Sign in again."),
    ).toBeTruthy();
    expect(
      screen.queryByRole("list", { name: "Your organizations" }),
    ).toBeNull();
    expect(
      screen.queryByText("Some organizations are not shown yet."),
    ).toBeNull();
    expect(
      screen.getByRole("button", { name: "Sign in with Delino" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Create organization" }),
    ).toBeTruthy();
    expect(calls.ListOrganizations).toHaveLength(2);
  });

  test("keeps the loaded organizations and offers Try again on the list when a later page fails", async () => {
    const { transport, state } = await pagedOrganizations([
      [MOCK_IDS.acme],
      [MOCK_IDS.northwind],
    ]);
    state.failPage = 2;
    renderConsole("/", { transport });
    expect(
      await screen.findByText("Some organizations are not shown yet."),
    ).toBeTruthy();
    expect(screen.queryByText(/The last refresh failed/)).toBeNull();
    expect(screen.getByRole("link", { name: /Acme Robotics/ })).toBeTruthy();
    expect(screen.queryByRole("link", { name: /Northwind Labs/ })).toBeNull();
    state.failPage = undefined;
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    });
    expect(
      await screen.findByRole("link", { name: /Northwind Labs/ }),
    ).toBeTruthy();
    expect(
      screen.queryByText("Some organizations are not shown yet."),
    ).toBeNull();
    expect(state.tokens).toEqual(["", "page-2", "page-2"]);
  });

  /**
   * Moves the focus away from the window and back, as a user does when they
   * switch to another tab and return. React Query refetches a stale entry
   * that has an observer when the focus returns.
   */
  async function refocusWindow() {
    try {
      await act(async () => {
        focusManager.setFocused(false);
        focusManager.setFocused(true);
      });
      await settle(60);
    } finally {
      focusManager.setFocused(undefined);
    }
  }

  test("does not request the failed page again when the window regains focus", async () => {
    const { transport, state } = await pagedOrganizations([
      [MOCK_IDS.acme],
      [MOCK_IDS.northwind],
    ]);
    state.failPage = 2;
    // The test client keeps no data fresh, so the focus refetches the entry
    // unless the hook pauses it.
    renderConsole("/", { transport });
    expect(
      await screen.findByText("Some organizations are not shown yet."),
    ).toBeTruthy();
    // The control plane would answer page 2 now, so a request that the
    // console sends on its own would show Northwind Labs.
    state.failPage = undefined;
    await refocusWindow();
    expect(state.tokens).toEqual(["", "page-2"]);
    expect(screen.getByRole("link", { name: /Acme Robotics/ })).toBeTruthy();
    expect(screen.queryByRole("link", { name: /Northwind Labs/ })).toBeNull();
    expect(
      screen.getByText("Some organizations are not shown yet."),
    ).toBeTruthy();
    // Only the explicit retry requests the page, and it continues from the
    // last loaded page.
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    });
    expect(
      await screen.findByRole("link", { name: /Northwind Labs/ }),
    ).toBeTruthy();
    expect(state.tokens).toEqual(["", "page-2", "page-2"]);
  });

  test("retries the failed page from the switcher after the window regained focus", async () => {
    const { transport, state } = await pagedOrganizations([
      [MOCK_IDS.acme],
      [MOCK_IDS.northwind],
    ]);
    state.failPage = 2;
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("combobox", { name: "Organization" }),
      );
    });
    const retryOption = await screen.findByRole("option", {
      name: /Some organizations did not load/,
    });
    state.failPage = undefined;
    await refocusWindow();
    expect(state.tokens).toEqual(["", "page-2"]);
    expect(
      screen.getByRole("option", { name: /Some organizations did not load/ }),
    ).toBeTruthy();
    await act(async () => {
      fireEvent.click(retryOption);
    });
    await settle(60);
    expect(state.tokens).toEqual(["", "page-2", "page-2"]);
    await act(async () => {
      fireEvent.click(screen.getByRole("combobox", { name: "Organization" }));
    });
    expect(
      await screen.findByRole("option", { name: "Northwind Labs" }),
    ).toBeTruthy();
  });

  test("refreshes the organizations from the first page after an invalidation that follows a failed page", async () => {
    const { transport, state } = await pagedOrganizations([
      [MOCK_IDS.acme],
      [MOCK_IDS.northwind],
    ]);
    state.failPage = 2;
    const queryClient = new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    });
    renderConsole("/", { transport, queryClient });
    await screen.findByText("Some organizations are not shown yet.");
    state.failPage = undefined;
    await refocusWindow();
    expect(state.tokens).toEqual(["", "page-2"]);
    // A mutation of the OrganizationService invalidates the entry; the
    // refetch starts at the first page and then follows the token.
    await act(async () => {
      await invalidateServices(queryClient, OrganizationService);
    });
    expect(
      await screen.findByRole("link", { name: /Northwind Labs/ }),
    ).toBeTruthy();
    expect(state.tokens).toEqual(["", "page-2", "", "page-2"]);
    expect(
      screen.queryByText("Some organizations are not shown yet."),
    ).toBeNull();
  });

  test("opens an organization's sandboxes and hides ended sandboxes by default", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`);
    expect(
      await screen.findByRole("heading", { name: "Sandboxes", level: 1 }),
    ).toBeTruthy();
    await screen.findByText("Running");
    expect(screen.queryByText("Deleted")).toBeNull();
    expect(screen.getByText(/Unreachable \(last running\)/)).toBeTruthy();
  });
});

describe("last-known sandbox states", () => {
  for (const { name, lastKnownState, label } of lastKnownStateCases) {
    test(`shows the sandbox with a ${name} last-known state on both routes`, async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport: withLastKnownState(createMockTransport(), lastKnownState),
      });

      const sandbox = await screen.findByRole("link", {
        name: shortIdText(MOCK_IDS.unreachableSandbox),
      });
      const runningSandbox = screen.getByRole("link", {
        name: shortIdText(MOCK_IDS.runningSandbox),
      });
      expect(
        within(runningSandbox.closest("tr")!).getByText("Running"),
      ).toBeTruthy();
      expect(
        within(sandbox.closest("tr")!)
          .getByText(label)
          .getAttribute("data-variant"),
      ).toBe("danger-subtle");

      fireEvent.click(sandbox);
      await screen.findByRole("heading", { name: "Sandbox", level: 1 });
      expect(
        (await screen.findByText(label)).getAttribute("data-variant"),
      ).toBe("danger-subtle");
      expect(
        await screen.findByRole("link", { name: "studio-mac" }),
      ).toBeTruthy();
    });
  }
});

describe("roles", () => {
  test("a member does not see admin sections", async () => {
    renderConsole(`/orgs/${MOCK_IDS.northwind}/sandboxes`);
    const nav = await screen.findByRole("navigation", { name: "Organization" });
    await screen.findByRole("link", { name: "Sandboxes" });
    expect(nav.textContent).not.toContain("API keys");
    expect(nav.textContent).not.toContain("Enrollment tokens");
  });

  test("a member who opens an admin section sees no admin actions", async () => {
    renderConsole(`/orgs/${MOCK_IDS.northwind}/api-keys`);
    expect(
      await screen.findByText("You do not have permission to open this page."),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Create API key" })).toBeNull();
    expect(screen.getByRole("link", { name: "Go to sandboxes" })).toBeTruthy();
  });

  test("an owner sees every section", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`);
    await screen.findByRole("link", { name: "API keys" });
    expect(
      screen.getByRole("link", { name: "Enrollment tokens" }),
    ).toBeTruthy();
  });
});

describe("API keys", () => {
  test("a shared member can list, create and revoke only personal keys", async () => {
    renderConsole("/orgs/studio/ownsand/api-keys", {
      mount: {
        organizationPath: "/orgs/studio",
        organizationId: MOCK_IDS.northwind,
      },
    });
    await screen.findByText("No API keys");
    expect(screen.getByRole("link", { name: "API keys" })).toBeTruthy();
    expect(
      screen.getByRole("heading", { name: "Personal API keys" }),
    ).toBeTruthy();
    expect(screen.queryByRole("radio", { name: "Organization" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
    fireEvent.input(await screen.findByRole("textbox", { name: "Name" }), {
      target: { value: "my-runner" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create key" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Your new API key",
    });
    fireEvent.keyDown(dialog, { key: "Escape" });
    fireEvent.click(
      await screen.findByRole("button", { name: /Revoke API key my-runner/ }),
    );
    fireEvent.click(await screen.findByRole("button", { name: "Revoke key" }));
    await screen.findByText("Revoked");
    expect(screen.queryByRole("button", { name: /Revoke API key/ })).toBeNull();
  });

  test("a dismissed personal key creation refreshes the list after leaving and returning", async () => {
    const mock = createMockTransport();
    const staleReads: Array<() => void> = [];
    const { transport, calls, seen } = holdMockTransport(
      ["CreateApiKey"],
      undefined,
      {
        ...mock,
        async unary(method, ...args) {
          const response = await mock.unary(method, ...args);
          // Both visits start without cached data. Hold the empty responses
          // even after cancellation so they arrive after the fresh list.
          if (method.name === "ListApiKeys" && staleReads.length < 2) {
            await new Promise<void>((resolve) => staleReads.push(resolve));
          }
          return response;
        },
      },
    );
    renderConsole("/orgs/studio/ownsand/api-keys", {
      mount: {
        organizationPath: "/orgs/studio",
        organizationId: MOCK_IDS.northwind,
      },
      transport,
    });
    await waitFor(() => expect(staleReads).toHaveLength(1));
    fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
    fireEvent.input(await screen.findByRole("textbox", { name: "Name" }), {
      target: { value: "my-runner" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create key" }));
    await waitFor(() => expect(calls.CreateApiKey).toHaveLength(1));
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    fireEvent.click(screen.getByRole("link", { name: "Sandboxes" }));
    await screen.findByRole("heading", { name: "Sandboxes" });
    fireEvent.click(screen.getByRole("link", { name: "API keys" }));
    await waitFor(() => expect(staleReads).toHaveLength(2));

    await act(async () => calls.CreateApiKey![0]!.settle());
    const revoke = { name: /Revoke API key my-runner/ };
    expect(await screen.findByRole("button", revoke)).toBeTruthy();
    expect(seen.ListApiKeys).toBe(3);
    expect(screen.queryByRole("dialog")).toBeNull();
    await act(async () => staleReads.forEach((release) => release()));
    expect(screen.getByText("my-runner")).toBeTruthy();
    expect(screen.getByRole("button", revoke)).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.body.textContent).not.toMatch(/osk_[0-9a-f]{32}/);
  });

  test("an owner switches scopes without reusing the other key list", async () => {
    const transport = createMockTransport();
    const organizationId = MOCK_IDS.acme;
    await createClient(ApiKeyService, transport).createApiKey(
      { organizationId, name: "my-runner" },
      { headers: { "Delino-Key-Scope": "personal" } },
    );
    renderConsole("/orgs/studio/ownsand/api-keys", {
      mount: { organizationPath: "/orgs/studio", organizationId },
      transport,
    });
    await screen.findByText("ci-runner");
    expect(screen.queryByText("my-runner")).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: "Personal API keys" }));
    expect(screen.queryByText("ci-runner")).toBeNull();
    await screen.findByText("my-runner");
    fireEvent.click(screen.getByRole("radio", { name: "Organization" }));
    expect(screen.queryByText("my-runner")).toBeNull();
    await screen.findByText("ci-runner");
  });

  test("focuses the name, shows the new key once and closes with Escape", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`);
    await screen.findByText(/ci-runner/);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
    });
    await settle(60);
    const input = screen.getByRole("textbox", { name: "Name" });
    expect(document.activeElement).toBe(input);
    await act(async () => {
      fireEvent.input(input, { target: { value: "deploy-bot" } });
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create key" }));
    });
    await settle(60);
    const dialog = await screen.findByRole("dialog", {
      name: "Your new API key",
    });
    const value = (dialog.querySelector("textarea") as HTMLTextAreaElement)
      .value;
    expect(value).toMatch(/^osk_[0-9a-f]{32}$/);
    expect(dialog.textContent).toContain("shown only once");
    // The secret never reaches browser storage.
    const stored = JSON.stringify({
      ...window.sessionStorage,
      ...window.localStorage,
    });
    expect(stored).not.toContain(value);
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByText(value)).toBeNull();
    expect(await screen.findByText(/deploy-bot/)).toBeTruthy();
  });
});

describe("dialog focus return", () => {
  // A dialog with an autofocused input records its opener only after React
  // autofocus has moved focus, so it used to leave focus on the page body.
  // These tests press the opener with real focus first, as a keyboard user does.
  async function press(opener: HTMLElement) {
    await act(async () => {
      opener.focus();
      fireEvent.click(opener);
    });
    await settle(60);
  }

  async function escape() {
    await act(async () => {
      fireEvent.keyDown(document.activeElement as Element, { key: "Escape" });
    });
    await settle(60);
  }

  async function cancel(dialog: HTMLElement) {
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    });
    await settle(60);
  }

  test("Create organization returns focus to its button after Escape and Cancel", async () => {
    renderConsole("/");
    await screen.findByRole("link", { name: /Acme Robotics/ });
    const opener = screen.getByRole("button", { name: "Create organization" });

    await press(opener);
    const dialog = screen.getByRole("dialog", {
      name: "Create an organization",
    });
    expect(document.activeElement).toBe(
      within(dialog).getByRole("textbox", { name: "Organization name" }),
    );
    await escape();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(opener);

    await press(opener);
    await cancel(
      screen.getByRole("dialog", { name: "Create an organization" }),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(opener);
  });

  test("Create API key returns focus to its button after Escape and Cancel", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`);
    await screen.findByText(/ci-runner/);
    const opener = screen.getByRole("button", { name: "Create API key" });

    await press(opener);
    const dialog = screen.getByRole("dialog", { name: "Create an API key" });
    expect(document.activeElement).toBe(
      within(dialog).getByRole("textbox", { name: "Name" }),
    );
    await escape();
    expect(document.activeElement).toBe(opener);

    await press(opener);
    await cancel(screen.getByRole("dialog", { name: "Create an API key" }));
    expect(document.activeElement).toBe(opener);
  });

  test("the one-time API key dialog returns focus to Create API key after Done and Escape", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`);
    await screen.findByText(/ci-runner/);
    const opener = screen.getByRole("button", { name: "Create API key" });

    for (const close of ["Done", "Escape"]) {
      await press(opener);
      const form = screen.getByRole("dialog", { name: "Create an API key" });
      await act(async () => {
        fireEvent.input(within(form).getByRole("textbox", { name: "Name" }), {
          target: { value: `key-${close}` },
        });
      });
      await act(async () => {
        fireEvent.click(
          within(form).getByRole("button", { name: "Create key" }),
        );
      });
      await settle(60);
      const shown = await screen.findByRole("dialog", {
        name: "Your new API key",
      });
      if (close === "Done") {
        await act(async () => {
          fireEvent.click(within(shown).getByRole("button", { name: "Done" }));
        });
        await settle(60);
      } else {
        await escape();
      }
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(document.activeElement).toBe(opener);
    }
  });

  test("Make template returns focus to its button after Escape and Cancel", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`);
    const opener = (
      await screen.findAllByRole("button", { name: /^Make template/ })
    )[0]!;

    await press(opener);
    const dialog = screen.getByRole("dialog", { name: "Make a template" });
    expect(document.activeElement).toBe(
      within(dialog).getByRole("textbox", { name: "Template name" }),
    );
    await escape();
    expect(document.activeElement).toBe(opener);

    await press(opener);
    await cancel(screen.getByRole("dialog", { name: "Make a template" }));
    expect(document.activeElement).toBe(opener);
  });

  test("Invite someone, a dialog without an autofocused input, still returns focus to its button", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/members`);
    const opener = await screen.findByRole("button", {
      name: "Invite someone",
    });

    await press(opener);
    screen.getByRole("dialog", { name: "Invite someone" });
    await escape();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(opener);
  });
});

describe("API key revoke identity", () => {
  const baseLabel = `Revoke API key ci-key (${KEY_PREFIX})`;
  const collidingLabel = (id: string) => `${baseLabel}, key ID ${id}`;

  function renderKeys(options?: {
    secondPrefix?: string;
    beforeContinuation?: () => Promise<void>;
  }) {
    const requests: { organizationId: string; apiKeyId: string }[] = [];
    const transport = apiKeyCollisionTransport(createMockTransport(), {
      ...options,
      onRevoke: ({ organizationId, apiKeyId }) =>
        requests.push({ organizationId, apiKeyId }),
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    return requests;
  }

  async function open(button: HTMLElement) {
    await act(async () => {
      fireEvent.click(button);
    });
    return screen.getByRole("alertdialog", { name: "Revoke ci-key?" });
  }

  async function choose(dialog: HTMLElement, name: "Cancel" | "Revoke key") {
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name }));
    });
  }

  test("identifies same-name, same-prefix keys by full ID and revokes only the confirmed key", async () => {
    const requests = renderKeys();
    const first = await screen.findByRole("button", {
      name: collidingLabel(FIRST_KEY_ID),
    });
    const second = screen.getByRole("button", {
      name: collidingLabel(SECOND_KEY_ID),
    });
    expect(first.textContent).toBe("Revoke");
    expect(second.textContent).toBe("Revoke");
    expect(first.closest("li")?.textContent).toContain(FIRST_KEY_ID);
    expect(second.closest("li")?.textContent).toContain(SECOND_KEY_ID);

    const firstDialog = await open(first);
    expect(within(firstDialog).getByText(FIRST_KEY_ID)).toBeTruthy();
    expect(within(firstDialog).queryByText(SECOND_KEY_ID)).toBeNull();
    await choose(firstDialog, "Cancel");
    expect(requests).toEqual([]);

    const secondDialog = await open(second);
    expect(within(secondDialog).getByText(SECOND_KEY_ID)).toBeTruthy();
    expect(within(secondDialog).queryByText(FIRST_KEY_ID)).toBeNull();
    await choose(secondDialog, "Revoke key");
    await screen.findByText("Revoked");
    expect(requests).toEqual([
      { organizationId: MOCK_IDS.acme, apiKeyId: SECOND_KEY_ID },
    ]);
    expect(second.closest("li")).toBeNull();
    expect(first.closest("li")?.textContent).toContain("Active");
    expect(screen.getByRole("button", { name: baseLabel })).toBe(first);
  });

  test("updates the open confirmation when a continuation introduces a collision", async () => {
    let releaseContinuation!: () => void;
    const continuation = new Promise<void>((resolve) => {
      releaseContinuation = resolve;
    });
    const requests = renderKeys({ beforeContinuation: () => continuation });
    const first = await screen.findByRole("button", { name: baseLabel });
    const dialog = await open(first);
    expect(within(dialog).getByText(KEY_PREFIX)).toBeTruthy();
    expect(within(dialog).queryByText(FIRST_KEY_ID)).toBeNull();

    await act(async () => releaseContinuation());
    expect(await within(dialog).findByText(FIRST_KEY_ID)).toBeTruthy();
    expect(within(dialog).queryByText(SECOND_KEY_ID)).toBeNull();
    const buttons = screen.getAllByRole("button", { hidden: true });
    expect(buttons.map((button) => button.getAttribute("aria-label"))).toEqual(
      expect.arrayContaining([
        collidingLabel(FIRST_KEY_ID),
        collidingLabel(SECOND_KEY_ID),
      ]),
    );

    await choose(dialog, "Revoke key");
    await screen.findByText("Revoked");
    expect(requests).toEqual([
      { organizationId: MOCK_IDS.acme, apiKeyId: FIRST_KEY_ID },
    ]);
  });

  test("shows each prefix when names match and prefixes differ", async () => {
    renderKeys({ secondPrefix: OTHER_KEY_PREFIX });
    const first = await screen.findByRole("button", { name: baseLabel });
    const second = screen.getByRole("button", {
      name: `Revoke API key ci-key (${OTHER_KEY_PREFIX})`,
    });
    expect(first.closest("li")?.textContent).not.toContain(FIRST_KEY_ID);
    expect(second.closest("li")?.textContent).not.toContain(SECOND_KEY_ID);

    const firstDialog = await open(first);
    expect(within(firstDialog).getByText(KEY_PREFIX)).toBeTruthy();
    expect(within(firstDialog).queryByText(OTHER_KEY_PREFIX)).toBeNull();
    expect(within(firstDialog).queryByText(FIRST_KEY_ID)).toBeNull();
    await choose(firstDialog, "Cancel");

    const secondDialog = await open(second);
    expect(within(secondDialog).getByText(OTHER_KEY_PREFIX)).toBeTruthy();
    expect(within(secondDialog).queryByText(KEY_PREFIX)).toBeNull();
    expect(within(secondDialog).queryByText(SECOND_KEY_ID)).toBeNull();
  });
});

async function seededApiKeyId(transport: Transport) {
  const { apiKeys } = await createClient(ApiKeyService, transport).listApiKeys({
    organizationId: MOCK_IDS.acme,
  });
  const [key] = apiKeys;
  expect(key?.name).toBe("ci-runner");
  return key.apiKeyId;
}

async function waitForPendingApiKeyCall(
  queryClient: QueryClient,
  calls: Record<string, HeldCall[]>,
  method: string,
  variables: { organizationId: string } & (
    { apiKeyId: string } | { name: string }
  ),
) {
  await waitFor(() => expect(calls[method] ?? []).toHaveLength(1));
  const [call] = calls[method];
  expect(call.input).toMatchObject(variables);

  const mutations = queryClient.getMutationCache().getAll();
  expect(mutations).toHaveLength(1);
  const [mutation] = mutations;
  expect(mutation.state).toMatchObject({ status: "pending", variables });

  return async (error: ConnectError) => {
    await act(async () => {
      call.settle(error);
    });
    await waitFor(() => {
      expect(mutation.state.status).toBe("error");
      expect(mutation.state.error).toBe(error);
    });
  };
}

describe("confirmation dialog errors", () => {
  /** A transport whose RevokeApiKey fails for the first `failures` calls. */
  function revokeTransport(failures: number) {
    const mock = createMockTransport();
    const state = { calls: 0 };
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === "RevokeApiKey") {
          state.calls += 1;
          if (state.calls <= failures) {
            throw new ConnectError("revoke failed", Code.Unavailable);
          }
        }
        return mock.unary(method, ...rest);
      },
    };
    return { transport, state };
  }

  /** The error notice inside a dialog; the live-region announcer also has the alert role. */
  const noticeIn = (dialog: HTMLElement) =>
    dialog.querySelector(".notice-error");

  async function openRevoke() {
    await act(async () => {
      fireEvent.click(screen.getAllByRole("button", { name: /Revoke/ })[0]);
    });
    await settle();
    return screen.findByRole("alertdialog");
  }

  async function confirmRevoke() {
    const dialog = await screen.findByRole("alertdialog");
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Revoke key" }),
      );
    });
    await settle(60);
  }

  test("a notice does not survive Cancel and reopening", async () => {
    const { transport } = revokeTransport(1);
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    await screen.findByText(/ci-runner/);
    await openRevoke();
    await confirmRevoke();
    expect(noticeIn(screen.getByRole("alertdialog"))).toBeTruthy();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    });
    await settle(60);
    await screen.findByText(/ci-runner/);
    const dialog = await openRevoke();
    expect(noticeIn(dialog)).toBeNull();
  });

  test("a failure that arrives after Escape does not show on the next opening", async () => {
    const queryClient = createQueryClient();
    const { transport, calls } = holdMockTransport(["RevokeApiKey"]);
    const apiKeyId = await seededApiKeyId(transport);
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, {
      transport,
      queryClient,
    });
    await screen.findByText(/ci-runner/);
    const dialog = await openRevoke();
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Revoke key" }),
      );
    });
    const reject = await waitForPendingApiKeyCall(
      queryClient,
      calls,
      "RevokeApiKey",
      {
        organizationId: MOCK_IDS.acme,
        apiKeyId,
      },
    );
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    await reject(new ConnectError("revoke failed", Code.Unavailable));
    const reopened = await openRevoke();
    expect(calls.RevokeApiKey).toHaveLength(1);
    expect(noticeIn(reopened)).toBeNull();
  });
});

describe("confirmation dialog requests", () => {
  /** One RevokeApiKey request that waits until the test settles it. */
  interface RevokeCall {
    apiKeyId: string;
    /** Fails the request when `error` is set and lets it succeed otherwise. */
    settle(error?: ConnectError): void;
  }

  /** A transport that holds every RevokeApiKey request until the test settles it. */
  function gatedRevokeTransport() {
    const mock = createMockTransport();
    const calls: RevokeCall[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === "RevokeApiKey") {
          const input = rest[3] as { apiKeyId: string };
          const error = await new Promise<ConnectError | undefined>(
            (resolve) => {
              calls.push({ apiKeyId: input.apiKeyId, settle: resolve });
            },
          );
          if (error !== undefined) throw error;
        }
        return mock.unary(method, ...rest);
      },
    };
    return { transport, calls };
  }

  /** The error notice inside a dialog; the live-region announcer also has the alert role. */
  const noticeIn = (dialog: HTMLElement) =>
    dialog.querySelector(".notice-error");

  /** Renders the API keys page with the seeded ci-runner key and a newer deploy-bot key. */
  async function renderKeys(transport: Transport, queryClient?: QueryClient) {
    const { apiKey } = await createClient(
      ApiKeyService,
      transport,
    ).createApiKey({
      organizationId: MOCK_IDS.acme,
      name: "deploy-bot",
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, {
      transport,
      queryClient,
    });
    await screen.findByText(/ci-runner/);
    return apiKey;
  }

  async function openRevokeOf(name: string) {
    const row = screen
      .getByText(name, { selector: ".list-title *" })
      .closest("li")!;
    await act(async () => {
      fireEvent.click(within(row).getByRole("button", { name: /^Revoke/ }));
    });
    await settle();
    return screen.findByRole("alertdialog", { name: `Revoke ${name}?` });
  }

  const confirmButton = (dialog: HTMLElement) =>
    within(dialog).getByRole("button", {
      name: "Revoke key",
    }) as HTMLButtonElement;

  async function press(button: HTMLElement) {
    await act(async () => {
      fireEvent.click(button);
    });
    await settle();
  }

  async function settleCall(
    call: RevokeCall | undefined,
    error?: ConnectError,
  ) {
    await act(async () => {
      call?.settle(error);
    });
    await settle(60);
  }

  async function pressEscape(dialog: HTMLElement) {
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
  }

  test("two clicks before the request settles send it once and the button shows unavailable", async () => {
    const { transport, calls } = gatedRevokeTransport();
    await renderKeys(transport);
    const dialog = await openRevokeOf("ci-runner");
    const button = confirmButton(dialog);
    await press(button);
    await press(button);
    expect(calls.length).toBe(1);
    // The pending button keeps keyboard focus through aria-disabled instead
    // of a native disabled attribute.
    expect(button.disabled).toBe(false);
    expect(button.getAttribute("aria-disabled")).toBe("true");
    await settleCall(calls[0]);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(calls.length).toBe(1);
  });

  test("after a failure the button is enabled again, shows the error and sends a new request", async () => {
    const { transport, calls } = gatedRevokeTransport();
    await renderKeys(transport);
    const dialog = await openRevokeOf("ci-runner");
    await press(confirmButton(dialog));
    await settleCall(
      calls[0],
      new ConnectError("revoke failed", Code.Unavailable),
    );
    expect(noticeIn(dialog)).toBeTruthy();
    expect(confirmButton(dialog).disabled).toBe(false);
    await press(confirmButton(dialog));
    expect(calls.length).toBe(2);
    // The retry removes the notice while it runs.
    expect(noticeIn(dialog)).toBeNull();
    await settleCall(calls[1]);
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  test("a late success of a dismissed confirmation leaves the next confirmation open", async () => {
    const { transport, calls } = gatedRevokeTransport();
    await renderKeys(transport);
    const first = await openRevokeOf("ci-runner");
    await press(confirmButton(first));
    await pressEscape(first);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    const second = await openRevokeOf("deploy-bot");
    expect(confirmButton(second).disabled).toBe(false);
    await settleCall(calls[0]);
    const open = screen.getByRole("alertdialog");
    expect(open.textContent).toContain("Revoke deploy-bot?");
    expect(confirmButton(open).disabled).toBe(false);
    // The next confirmation still works for its own target.
    await press(confirmButton(open));
    expect(calls.length).toBe(2);
    expect(calls[1].apiKeyId).not.toBe(calls[0].apiKeyId);
    await settleCall(calls[1]);
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  test("a late failure of a dismissed confirmation does not show on the next opening, also for the same target", async () => {
    const queryClient = createQueryClient();
    const { transport, calls } = holdMockTransport(["RevokeApiKey"]);
    const apiKeyId = await seededApiKeyId(transport);
    await renderKeys(transport, queryClient);
    const first = await openRevokeOf("ci-runner");
    await press(confirmButton(first));
    const reject = await waitForPendingApiKeyCall(
      queryClient,
      calls,
      "RevokeApiKey",
      {
        organizationId: MOCK_IDS.acme,
        apiKeyId,
      },
    );
    await press(within(first).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    const reopened = await openRevokeOf("ci-runner");
    await reject(new ConnectError("revoke failed", Code.Unavailable));
    expect(calls.RevokeApiKey).toHaveLength(1);
    expect(screen.getByRole("alertdialog", { name: "Revoke ci-runner?" })).toBe(
      reopened,
    );
    expect(noticeIn(reopened)).toBeNull();
    expect(confirmButton(reopened).disabled).toBe(false);
  });

  test("Escape and Cancel still dismiss a confirmation that is pending", async () => {
    const queryClient = createQueryClient();
    const { transport, calls } = gatedRevokeTransport();
    const ciRunnerId = await seededApiKeyId(transport);
    const deployBot = await renderKeys(transport, queryClient);
    const mutationCache = queryClient.getMutationCache();
    const statusOf = (apiKeyId: string) =>
      mutationCache.find({
        predicate: ({ state }) =>
          (state.variables as { apiKeyId?: string } | undefined)?.apiKeyId ===
          apiKeyId,
      })?.state.status;

    try {
      const first = await openRevokeOf("ci-runner");
      await press(confirmButton(first));
      await waitFor(() => {
        expect(calls[0]?.apiKeyId).toBe(ciRunnerId);
        expect(statusOf(calls[0].apiKeyId)).toBe("pending");
      });
      await pressEscape(first);
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(statusOf(calls[0].apiKeyId)).toBe("pending");

      const second = await openRevokeOf("deploy-bot");
      await press(confirmButton(second));
      await waitFor(() => {
        expect(calls).toHaveLength(2);
        expect(calls[1].apiKeyId).toBe(deployBot?.apiKeyId);
        expect(statusOf(calls[1].apiKeyId)).toBe("pending");
      });
      await press(within(second).getByRole("button", { name: "Cancel" }));
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(statusOf(calls[1].apiKeyId)).toBe("pending");
    } finally {
      await act(async () => {
        for (const call of calls) call.settle();
      });
      await waitFor(() => {
        const mutations = mutationCache.getAll();
        expect(mutations).toHaveLength(calls.length);
        for (const mutation of mutations) {
          expect(mutation.state.status).toBe("success");
        }
      });
    }
    expect(calls.map(({ apiKeyId }) => apiKeyId)).toEqual([
      ciRunnerId,
      deployBot?.apiKeyId,
    ]);
  });
});

describe("form dialog errors", () => {
  /** A transport whose CreateApiKey fails for the first `failures` calls. */
  function createKeyTransport(failures: number) {
    const mock = createMockTransport();
    const state = { calls: 0 };
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === "CreateApiKey") {
          state.calls += 1;
          if (state.calls <= failures) {
            throw new ConnectError("create failed", Code.Unavailable);
          }
        }
        return mock.unary(method, ...rest);
      },
    };
    return { transport, state };
  }

  /** The error notice inside a dialog; the live-region announcer also has the alert role. */
  const noticeIn = (dialog: HTMLElement) =>
    dialog.querySelector(".notice-error");

  async function openCreate() {
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
    });
    await settle(60);
    return screen.findByRole("dialog", { name: "Create an API key" });
  }

  async function submitCreate(dialog: HTMLElement, name = "deploy-bot") {
    await act(async () => {
      fireEvent.input(within(dialog).getByRole("textbox", { name: "Name" }), {
        target: { value: name },
      });
    });
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Create key" }),
      );
    });
  }

  test("a notice does not survive Cancel and reopening", async () => {
    const { transport } = createKeyTransport(1);
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    await screen.findByText(/ci-runner/);
    const dialog = await openCreate();
    await submitCreate(dialog);
    await settle(60);
    expect(noticeIn(dialog)).toBeTruthy();
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    });
    await settle(60);
    expect(
      screen.queryByRole("dialog", { name: "Create an API key" }),
    ).toBeNull();
    const reopened = await openCreate();
    expect(noticeIn(reopened)).toBeNull();
  });

  test("a failure that arrives after Escape does not show on the next opening", async () => {
    const queryClient = createQueryClient();
    const { transport, calls } = holdMockTransport(["CreateApiKey"]);
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, {
      transport,
      queryClient,
    });
    await screen.findByText(/ci-runner/);
    const dialog = await openCreate();
    await submitCreate(dialog);
    const reject = await waitForPendingApiKeyCall(
      queryClient,
      calls,
      "CreateApiKey",
      {
        organizationId: MOCK_IDS.acme,
        name: "deploy-bot",
      },
    );
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
    expect(
      screen.queryByRole("dialog", { name: "Create an API key" }),
    ).toBeNull();
    await reject(new ConnectError("create failed", Code.Unavailable));
    const reopened = await openCreate();
    expect(calls.CreateApiKey).toHaveLength(1);
    expect(noticeIn(reopened)).toBeNull();
  });
});

describe("devices", () => {
  test("shows the overcommitted and effective vCPU limit", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices`);
    expect(await screen.findByText("10 of 24 (16 × 1.5)")).toBeTruthy();
  });

  test.each([
    ["an admin", "user-admin-jun"],
    ["an owner", MOCK_USER],
  ])(
    "the device page shows the effective vCPU limit for %s",
    async (_label, userId) => {
      // The same user must sit in the auth context and the mock transport so
      // the role the page sees is the role under test, not the seeded owner.
      renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
        userId,
        transport: createMockTransport({ userId }),
      });
      const effective = await screen.findByRole("status", {
        name: "Effective vCPU limit",
      });
      await settle();
      expect(effective.textContent).toContain("24");
      expect(screen.getByRole("button", { name: "Save limits" })).toBeTruthy();
      expect(
        screen.getByRole("button", { name: "Remove device" }),
      ).toBeTruthy();
    },
  );

  test("shows an effective vCPU limit above the int32 range exactly", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`);
    const vcpu = await screen.findByLabelText("vCPU limit");
    await settle();
    await act(async () => {
      fireEvent.input(vcpu, { target: { value: "2000000000" } });
      fireEvent.blur(vcpu);
    });
    await settle();
    // 2000000000 vCPUs at the existing 150 percent exceed the int32 range.
    const effective = screen.getByRole("status", {
      name: "Effective vCPU limit",
    });
    expect(effective.textContent).toContain("3000000000");
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Save limits" }));
    });
    await settle(60);
    await act(async () => {
      fireEvent.click(screen.getByRole("link", { name: "Devices" }));
    });
    expect(
      await screen.findByText("10 of 3000000000 (2000000000 × 1.5)"),
    ).toBeTruthy();
  });

  test("a removed device disappears from the device list", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`);
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Remove device" }),
      );
    });
    const dialog = await screen.findByRole("alertdialog");
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Remove device" }),
      );
    });
    await settle(100);
    expect(await screen.findByText("studio-mac")).toBeTruthy();
    expect(screen.queryByText("build-box-1")).toBeNull();
  });
});

describe("cached lists after a mutation that changes another service", () => {
  /** The console with the production query client, whose staleTime is 10 s. */
  function renderCounting(
    path: string,
    mock: Transport = createMockTransport(),
  ) {
    const counted = countingTransport(mock);
    renderConsole(path, {
      transport: counted.transport,
      queryClient: createQueryClient(),
    });
    return counted;
  }

  const open = async (name: string | RegExp) => {
    await act(async () => {
      fireEvent.click(await screen.findByRole("link", { name }));
    });
    await settle(60);
  };

  const confirmRemoveDevice = async () => {
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Remove device" }),
      );
    });
    const dialog = await screen.findByRole("alertdialog");
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Remove device" }),
      );
    });
    await settle(100);
  };

  test("a removed device's sandboxes, snapshots and templates leave the fresh cached lists", async () => {
    const { calls } = renderCounting(
      `/orgs/${MOCK_IDS.acme}/snapshots?tab=templates`,
    );
    expect(await screen.findByText("node-24-toolchain")).toBeTruthy();
    // A rendered row proves a successful ListSandboxes response, so the list
    // is cached and fresh when the removal invalidates it.
    await open("Sandboxes");
    expect(
      (await screen.findAllByText("Running", undefined, { timeout: 5_000 }))
        .length,
    ).toBeGreaterThan(0);
    const before = { ...calls };
    await open("Devices");
    await open("build-box-1");
    await confirmRemoveDevice();
    // The device list is the page that the removal returns to.
    expect(await screen.findByText("studio-mac")).toBeTruthy();
    // The cached lists are inactive here and refetch when a page shows them
    // again, although their 10 s staleTime has not passed.
    await open("Snapshots");
    expect(await screen.findByText("No snapshots")).toBeTruthy();
    expect(screen.queryByText("node-24-toolchain")).toBeNull();
    expect(calls.ListSnapshots).toBeGreaterThan(before.ListSnapshots ?? 0);
    expect(calls.ListTemplates).toBeGreaterThan(before.ListTemplates ?? 0);
    await open("Sandboxes");
    await waitFor(
      () => {
        expect(calls.ListSandboxes).toBeGreaterThan(before.ListSandboxes ?? 0);
        expect(screen.queryByText("Running")).toBeNull();
      },
      { timeout: 5_000 },
    );
  }, 30_000);

  test("a created sandbox invalidates the device queries", async () => {
    const { calls } = renderCounting(`/orgs/${MOCK_IDS.acme}/sandboxes`);
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Create sandbox" }),
      );
    });
    await settle(60);
    const dialog = await screen.findByRole("dialog", {
      name: "Create a sandbox",
    });
    const before = calls.ListDevices ?? 0;
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
    });
    await settle(100);
    expect(calls.CreateSandbox).toBe(1);
    expect(calls.ListDevices).toBeGreaterThan(before);
  });

  test("a deleted sandbox invalidates the device queries", async () => {
    const { calls } = renderCounting(
      `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
    );
    await act(async () => {
      fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    });
    const dialog = await screen.findByRole("alertdialog");
    await settle(60);
    const before = calls.GetDevice ?? 0;
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Delete sandbox" }),
      );
    });
    await settle(100);
    expect(calls.DeleteSandbox).toBe(1);
    expect(calls.GetDevice).toBeGreaterThan(before);
  });

  test("a sandbox that is still deleting invalidates the device queries once its state settles", async () => {
    const mock = createMockTransport();
    let polls = 0;
    // Holds every read after the DELETING one, so that the settled state
    // reaches the page only when the test releases it.
    let releaseSettled = () => {};
    const settledGate = new Promise<void>((resolve) => {
      releaseSettled = resolve;
    });
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        const response = await mock.unary(method, ...rest);
        // DeleteSandbox and the first read after it report DELETING, as the
        // control plane does when the agent has not finished. The response
        // is a copy, so the mock's own state stays DELETED.
        const { sandbox } = response.message as { sandbox?: Sandbox };
        const poll = method.name === "GetSandbox" ? polls++ : undefined;
        if ((method.name === "DeleteSandbox" || poll === 1) && sandbox) {
          sandbox.state = SandboxState.DELETING;
        }
        if (poll !== undefined && poll > 1) await settledGate;
        return response;
      },
    };
    const { calls } = renderCounting(
      `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
      transport,
    );
    await act(async () => {
      fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    });
    const dialog = await screen.findByRole("alertdialog");
    // The device is loaded, so a later GetDevice call is a refresh.
    await screen.findByRole(
      "link",
      { name: "build-box-1" },
      { timeout: 5_000 },
    );
    const beforeDelete = calls.GetDevice ?? 0;
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Delete sandbox" }),
      );
    });
    // The refresh that the successful deletion starts.
    await waitFor(
      () => {
        expect(calls.GetDevice).toBeGreaterThan(beforeDelete);
        expect(screen.getByText("Deleting")).toBeTruthy();
      },
      { timeout: 5_000 },
    );
    const afterDelete = calls.GetDevice ?? 0;
    await act(async () => {
      releaseSettled();
    });
    // The page polls every 3 s while the sandbox is DELETING, and the settled
    // poll must refresh the device again.
    await waitFor(() => expect(calls.GetDevice).toBeGreaterThan(afterDelete), {
      timeout: 10_000,
    });
  }, 30_000);

  test("pause, resume and snapshot do not refetch the device queries", async () => {
    const { calls } = renderCounting(
      `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
    );
    const press = async (name: string) => {
      await act(async () => {
        fireEvent.click(await screen.findByRole("button", { name }));
      });
      await settle(100);
    };
    await screen.findByRole("button", { name: "Pause" });
    await settle(60);
    const before = calls.GetDevice;
    await press("Pause");
    await press("Resume");
    await press("Take snapshot");
    expect(calls.PauseSandbox).toBe(1);
    expect(calls.ResumeSandbox).toBe(1);
    expect(calls.CreateSnapshot).toBe(1);
    expect(calls.GetDevice).toBe(before);
  });

  describe("Take snapshot while a request is pending", () => {
    /** A transport that holds each CreateSnapshot response until released. */
    function holdingSnapshots() {
      const mock = createMockTransport();
      const held: Array<{ release(error?: ConnectError): void }> = [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name !== "CreateSnapshot") {
            return mock.unary(method, ...rest);
          }
          await new Promise<void>((resolve, reject) => {
            held.push({
              release: (error) => (error ? reject(error) : resolve()),
            });
          });
          return mock.unary(method, ...rest);
        },
      };
      return { transport, held };
    }

    const take = async () => {
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("button", { name: "Take snapshot" }),
        );
      });
    };

    for (const outcome of ["succeeds", "fails"] as const) {
      test(`sends one request for repeated activations and accepts a new one after the first ${outcome}`, async () => {
        const { transport, held } = holdingSnapshots();
        const { calls } = renderCounting(
          `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
          transport,
        );
        const button = await screen.findByRole("button", {
          name: "Take snapshot",
        });
        await act(async () => {
          // Mouse activations, then keyboard activations: a click event is
          // what Enter and Space produce on a native button.
          fireEvent.click(button);
          fireEvent.click(button);
          fireEvent.keyDown(button, { key: "Enter" });
          fireEvent.click(button);
          fireEvent.keyUp(button, { key: " " });
          fireEvent.click(button);
        });
        await settle(100);
        await take();
        await settle(100);
        expect(calls.CreateSnapshot).toBe(1);
        expect(held).toHaveLength(1);

        await act(async () => {
          held[0]!.release(
            outcome === "fails"
              ? new ConnectError("the snapshot failed", Code.Unavailable)
              : undefined,
          );
        });
        await settle(100);
        expect(calls.CreateSnapshot).toBe(1);

        // The button accepts a new submission once the first one settled.
        await take();
        await settle(100);
        expect(calls.CreateSnapshot).toBe(2);
        await act(async () => {
          held[1]!.release();
        });
        await settle(100);
      });
    }
  });
});

describe("sandbox transition notices", () => {
  function expectToast(type: "info" | "success" | "error", message: string) {
    return waitFor(() => {
      expect(
        document.querySelector(`.dui-toast[data-type="${type}"]`)?.textContent,
      ).toContain(message);
    });
  }

  for (const {
    action,
    nextAction,
    sandboxId,
    initialState,
    finalState,
    completion,
  } of [
    {
      action: "Pause",
      nextAction: "Resume",
      sandboxId: MOCK_IDS.runningSandbox,
      initialState: "Running",
      finalState: "Paused",
      completion: "Sandbox paused.",
    },
    {
      action: "Resume",
      nextAction: "Pause",
      sandboxId: MOCK_IDS.pausedSandbox,
      initialState: "Paused",
      finalState: "Running",
      completion: "Sandbox is running.",
    },
  ]) {
    const path = `/orgs/${MOCK_IDS.acme}/sandboxes/${sandboxId}`;
    const method = `${action}Sandbox`;
    const requested = `${action} requested. Check the sandbox status.`;

    test(`reports ${action} completion when the mutation confirms the transition`, async () => {
      renderConsole(path);
      fireEvent.click(await screen.findByRole("button", { name: action }));
      await expectToast("success", completion);
      expect(screen.queryByText(requested)).toBeNull();
      expect(screen.getByText(finalState)).toBeTruthy();
      expect(screen.getByRole("button", { name: nextAction })).toBeTruthy();
    });

    for (const outcome of [
      SandboxTransitionOutcome.Pending,
      SandboxTransitionOutcome.Missing,
    ]) {
      test(`reports ${action} as requested with a ${outcome} transition response`, async () => {
        const mock = mockSandboxTransition(createMockTransport(), outcome);
        const { transport, calls } = countingTransport(mock);
        renderConsole(path, { transport });

        fireEvent.click(await screen.findByRole("button", { name: action }));

        await expectToast("info", requested);
        expect(screen.queryByText(completion)).toBeNull();
        expect(calls.GetSandbox).toBe(2);
        expect(screen.getByText(initialState)).toBeTruthy();
        expect(screen.getByRole("button", { name: action })).toBeTruthy();
      });
    }

    test(`keeps the existing error when ${action} is rejected`, async () => {
      const mock = mockSandboxTransition(
        createMockTransport(),
        SandboxTransitionOutcome.Rejected,
      );
      const { transport, calls } = countingTransport(mock);
      renderConsole(path, { transport });

      const button = await screen.findByRole("button", { name: action });
      fireEvent.click(button);

      await expectToast(
        "error",
        "OwnSand is not available right now. Try again in a moment.",
      );
      expect(screen.queryByText(completion)).toBeNull();
      expect(screen.queryByText(requested)).toBeNull();
      // The rejection is `unavailable`, so the page reads the sandbox once more
      // to check the state; the read shows the old state, so the action stays.
      expect(calls.GetSandbox).toBe(2);
      expect(screen.getByText(initialState)).toBeTruthy();
      expect(button.hasAttribute("data-pending")).toBe(false);
    });

    test(`sends one ${action} through the mutation and refresh`, async () => {
      const mock = mockSandboxTransition(
        createMockTransport(),
        SandboxTransitionOutcome.Pending,
      );
      let holdRefresh = false;
      const { transport, calls, seen } = holdMockTransport(
        [method, "GetSandbox"],
        (name) => name === method || holdRefresh,
        mock,
      );
      renderConsole(path, { transport });
      const button = await screen.findByRole("button", { name: action });

      fireEvent.click(button);
      fireEvent.click(button);
      await waitFor(() => expect(calls[method]).toHaveLength(1));
      expect(button.getAttribute("aria-busy")).toBe("true");

      holdRefresh = true;
      await act(async () => calls[method]![0]!.settle());
      await waitFor(() => expect(calls.GetSandbox).toHaveLength(1));
      expect(button.getAttribute("aria-busy")).toBe("true");
      expect(screen.queryByText(requested)).toBeNull();
      fireEvent.click(button);

      await act(async () => calls.GetSandbox![0]!.settle());
      await expectToast("info", requested);
      expect(button.hasAttribute("data-pending")).toBe(false);
      expect(seen[method]).toBe(1);
    });
  }
});

/**
 * A transport that holds the responses of chosen calls until the test
 * releases them, and counts the calls of every method. `hold` receives the
 * method name and its 1-based call number.
 */
function holdingTransport(hold: (method: string, call: number) => boolean) {
  const mock = createMockTransport();
  const calls: Record<string, number> = {};
  const held: Record<
    string,
    Array<{ release(error?: ConnectError): void }>
  > = {};
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      calls[method.name] = (calls[method.name] ?? 0) + 1;
      if (hold(method.name, calls[method.name]!)) {
        await new Promise<void>((resolve, reject) => {
          (held[method.name] ??= []).push({
            release: (error) => (error ? reject(error) : resolve()),
          });
        });
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, calls, held };
}

describe("device limits", () => {
  test("saves an explicit zero with the strict RPC", async () => {
    const { transport, replaced } = await recordingTransport({
      vcpuCount: 16,
      memoryMib: 65536n,
      diskGib: 500n,
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
      transport,
    });
    const disk = await screen.findByLabelText("Disk limit (GiB)");
    await settle();
    expect((disk as HTMLInputElement).value).toBe("500");
    await commit(disk, "0");
    await save();
    expect(replaced).toHaveLength(1);
    expect(replaced[0]?.diskGib).toBe(0n);
    expect(
      (await screen.findAllByText("Device limits saved.")).length,
    ).toBeGreaterThan(0);
    expect(
      (screen.getByLabelText("Disk limit (GiB)") as HTMLInputElement).value,
    ).toBe("0");
    const detailDisk = screen.getByText("80 of 0 GiB");
    const detailDiskMeter =
      detailDisk.parentElement?.querySelector(".meter-bar-fill");
    expect(detailDiskMeter?.getAttribute("data-tone")).toBe("danger");
    expect((detailDiskMeter as HTMLElement).style.width).toBe("100%");

    await act(async () => {
      fireEvent.click(screen.getByRole("link", { name: "Devices" }));
    });
    const deviceRow = (
      await screen.findByRole("link", {
        name: "build-box-1",
      })
    ).closest("tr");
    const listDisk = within(deviceRow as HTMLElement).getByText("80 of 0 GiB");
    const listDiskMeter =
      listDisk.parentElement?.querySelector(".meter-bar-fill");
    expect(listDiskMeter?.getAttribute("data-tone")).toBe("danger");
    expect((listDiskMeter as HTMLElement).style.width).toBe("100%");
  });

  /**
   * A mock transport whose build box has the given limits and that records
   * the ReplaceDeviceLimits requests.
   */
  async function recordingTransport(limits: {
    vcpuCount: number;
    memoryMib: bigint;
    diskGib: bigint;
  }) {
    const mock = createMockTransport();
    await createClient(DeviceService, mock).replaceDeviceLimits({
      organizationId: MOCK_IDS.acme,
      deviceId: MOCK_IDS.buildBox,
      limits: { ...limits, vcpuOvercommitPercent: 150 },
    });
    const replaced: DeviceLimitsInput[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...rest) {
        if (method.name === "ReplaceDeviceLimits") {
          replaced.push((rest[3] as { limits: DeviceLimitsInput }).limits);
        }
        return mock.unary(method, ...rest);
      },
    };
    return { transport, replaced };
  }

  const commit = async (input: HTMLElement, value: string) => {
    await act(async () => {
      fireEvent.input(input, { target: { value } });
      fireEvent.blur(input);
    });
    await settle();
  };

  const save = async () => {
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Save limits" }));
    });
    await settle(60);
  };

  test("changing only the vCPU limit keeps memory and disk above 2^53 exact", async () => {
    const { transport, replaced } = await recordingTransport({
      vcpuCount: 16,
      memoryMib: 9223372036854775807n,
      diskGib: 9007199254740993n,
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
      transport,
    });
    const vcpu = await screen.findByLabelText("vCPU limit");
    await settle();
    expect(
      (screen.getByLabelText("Memory limit (MiB)") as HTMLInputElement).value,
    ).toBe("9223372036854775807");
    expect(
      (screen.getByLabelText("Disk limit (GiB)") as HTMLInputElement).value,
    ).toBe("9007199254740993");
    await commit(vcpu, "8");
    await save();
    expect(replaced).toHaveLength(1);
    expect(replaced[0]?.vcpuCount).toBe(8);
    expect(replaced[0]?.memoryMib).toBe(9223372036854775807n);
    expect(replaced[0]?.diskGib).toBe(9007199254740993n);
    expect(replaced[0]?.vcpuOvercommitPercent).toBe(150);
  });

  test("an explicitly edited limit keeps its exact precision", async () => {
    const { transport, replaced } = await recordingTransport({
      vcpuCount: 16,
      memoryMib: 65536n,
      diskGib: 500n,
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
      transport,
    });
    const disk = await screen.findByLabelText("Disk limit (GiB)");
    await settle();
    await commit(disk, "9007199254740993");
    await save();
    expect(replaced[0]?.diskGib).toBe(9007199254740993n);
    expect(replaced[0]?.memoryMib).toBe(65536n);
  });

  test("keeps an off-grid memory limit and sends 1000 as typed", async () => {
    const { transport, replaced } = await recordingTransport({
      vcpuCount: 16,
      memoryMib: 1000n,
      diskGib: 500n,
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
      transport,
    });
    const disk = await screen.findByLabelText("Disk limit (GiB)");
    await settle();
    // Saving a different limit keeps the off-grid memory value.
    await commit(disk, "600");
    await save();
    expect(replaced[0]?.memoryMib).toBe(1000n);
    const memory = screen.getByLabelText("Memory limit (MiB)");
    await commit(memory, "1500");
    await commit(memory, "1000");
    expect((memory as HTMLInputElement).value).toBe("1000");
    await save();
    expect(replaced[1]?.memoryMib).toBe(1000n);
    expect(replaced[1]?.diskGib).toBe(600n);
  });

  test("shows a validation error for an out-of-range limit and sends nothing", async () => {
    const { transport, replaced } = await recordingTransport({
      vcpuCount: 16,
      memoryMib: 65536n,
      diskGib: 500n,
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
      transport,
    });
    const memory = await screen.findByLabelText("Memory limit (MiB)");
    await settle();
    const message =
      "Memory limit must be a whole number from 0 to 9223372036854775807.";
    for (const value of ["9223372036854775808", "-1", "1.5"]) {
      await commit(memory, value);
      await save();
      expect(memory.getAttribute("aria-invalid")).toBe("true");
      expect(screen.getAllByText(message).length).toBeGreaterThan(0);
    }
    expect(replaced).toHaveLength(0);
    // Editing the field clears its error; the maximum is a valid value.
    await commit(memory, "9223372036854775807");
    expect(memory.getAttribute("aria-invalid")).not.toBe("true");
    await save();
    expect(replaced[0]?.memoryMib).toBe(9223372036854775807n);
  });

  test("a blank limit asks for the value and zero is a value", async () => {
    const { transport, replaced } = await recordingTransport({
      vcpuCount: 16,
      memoryMib: 65536n,
      diskGib: 500n,
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
      transport,
    });
    const memory = await screen.findByLabelText("Memory limit (MiB)");
    await settle();
    await commit(memory, "");
    await save();
    expect(
      screen.getAllByText("Memory limit is required. Enter 0 to allow none.")
        .length,
    ).toBeGreaterThan(0);
    expect(replaced).toHaveLength(0);
    await commit(memory, "0");
    await save();
    expect(replaced[0]?.memoryMib).toBe(0n);
    expect(replaced[0]?.vcpuCount).toBe(16);
    expect(replaced[0]?.diskGib).toBe(500n);
  });

  describe("the confirmation after a language change", () => {
    const KOREAN_SAVED = "기기 한도를 저장했습니다.";
    const ENGLISH_SAVED = "Device limits saved.";

    // The spy on the toast outlives its test unless it is restored.
    afterEach(() => {
      rs.restoreAllMocks();
    });

    /** The device page in a console that can switch to Korean. */
    async function renderSwitchable(transport: Transport) {
      const initial = await loadInitialLanguage(["en"]);
      renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
        transport,
        wrap: (console) => (
          <I18nProvider initial={initial}>{console}</I18nProvider>
        ),
      });
    }

    /** Picks Korean in the language menu. */
    async function pickKorean() {
      await act(async () => {
        fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
      });
      const option = await screen.findByRole("option", { name: "한국어" });
      await act(async () => {
        fireEvent.click(option);
      });
    }

    /** Picks Korean and waits for the device page catalog. */
    async function chooseKorean() {
      await pickKorean();
      await screen.findByRole(
        "button",
        { name: "한도 저장" },
        { timeout: 10_000 },
      );
    }

    const HOLDS = [
      {
        name: "the ReplaceDeviceLimits response",
        hold: (method: string) => method === "ReplaceDeviceLimits",
        // The held calls, by method, that the test releases.
        held: "ReplaceDeviceLimits",
      },
      {
        name: "the readback after the save",
        // The first GetDevice call loads the page; the next one is the
        // refetch that follows the save.
        hold: (method: string, call: number) =>
          method === "GetDevice" && call > 1,
        held: "GetDevice",
      },
    ] as const;

    for (const { name, hold, held: heldMethod } of HOLDS) {
      test(`shows one Korean confirmation when the language changes while ${name} is held`, async () => {
        const success = rs.spyOn(toast, "success");
        const { transport, held } = holdingTransport(hold);
        await renderSwitchable(transport);
        const disk = await screen.findByLabelText("Disk limit (GiB)");
        await settle();
        await commit(disk, "123");
        await act(async () => {
          fireEvent.click(screen.getByRole("button", { name: "Save limits" }));
        });
        await settle(100);
        expect(held[heldMethod]).toHaveLength(1);

        await chooseKorean();
        expect(held[heldMethod]).toHaveLength(1);
        expect(success).not.toHaveBeenCalled();
        await act(async () => {
          held[heldMethod]![0]!.release();
        });
        await settle(100);

        expect(success).toHaveBeenCalledTimes(1);
        expect(success.mock.calls[0]?.[0]).toBe(KOREAN_SAVED);
        expect(
          (await screen.findAllByText(KOREAN_SAVED)).length,
        ).toBeGreaterThan(0);
        expect(screen.queryByText(ENGLISH_SAVED)).toBeNull();
        const field = screen.getByLabelText(
          "디스크 한도(GiB)",
        ) as HTMLInputElement;
        expect(field.value).toBe("123");
        expect(field.disabled).toBe(false);
        expect(
          (
            screen.getByRole("button", {
              name: "한도 저장",
            }) as HTMLButtonElement
          ).disabled,
        ).toBe(false);
      });

      test(`keeps the English confirmation when the language stays fixed while ${name} is held`, async () => {
        const success = rs.spyOn(toast, "success");
        const { transport, held } = holdingTransport(hold);
        await renderSwitchable(transport);
        const disk = await screen.findByLabelText("Disk limit (GiB)");
        await settle();
        await commit(disk, "123");
        await act(async () => {
          fireEvent.click(screen.getByRole("button", { name: "Save limits" }));
        });
        await settle(100);
        expect(held[heldMethod]).toHaveLength(1);
        await act(async () => {
          held[heldMethod]![0]!.release();
        });
        await settle(100);

        expect(success).toHaveBeenCalledTimes(1);
        expect(success.mock.calls[0]?.[0]).toBe(ENGLISH_SAVED);
        expect((disk as HTMLInputElement).value).toBe("123");
        expect((disk as HTMLInputElement).disabled).toBe(false);
      });
    }

    test("shows the Korean confirmation after leaving the device page during the save", async () => {
      const success = rs.spyOn(toast, "success");
      const { transport, held } = holdingTransport(
        (method) => method === "ReplaceDeviceLimits",
      );
      await renderSwitchable(transport);
      const memory = await screen.findByLabelText("Memory limit (MiB)");
      await settle();
      await commit(memory, "32768");
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Save limits" }));
      });
      await settle(100);
      expect(held.ReplaceDeviceLimits).toHaveLength(1);
      expect(
        (
          screen.getByRole("button", {
            name: "Save limits",
          }) as HTMLButtonElement
        ).disabled,
      ).toBe(true);

      // Leave the device page while the save is pending, then switch the
      // language on another page.
      await act(async () => {
        fireEvent.click(await screen.findByRole("link", { name: "Snapshots" }));
      });
      await screen.findByRole(
        "heading",
        { name: "Snapshots" },
        { timeout: 10_000 },
      );
      await pickKorean();
      await screen.findByRole(
        "heading",
        { name: "스냅샷" },
        { timeout: 10_000 },
      );
      expect(held.ReplaceDeviceLimits).toHaveLength(1);
      expect(success).not.toHaveBeenCalled();

      await act(async () => {
        held.ReplaceDeviceLimits![0]!.release();
      });
      await settle(100);

      expect(success).toHaveBeenCalledTimes(1);
      expect(success.mock.calls[0]?.[0]).toBe(KOREAN_SAVED);
      expect((await screen.findAllByText(KOREAN_SAVED)).length).toBeGreaterThan(
        0,
      );
      expect(screen.queryByText(ENGLISH_SAVED)).toBeNull();
    });
  });

  describe("while a save is pending", () => {
    const click = async () => {
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Save limits" }));
      });
    };
    const LIMIT_FIELDS = [
      "vCPU limit",
      "Memory limit (MiB)",
      "Disk limit (GiB)",
    ];

    for (const outcome of ["succeeds", "fails"] as const) {
      test(`sends one request for repeated submissions and accepts a new one after the first ${outcome}`, async () => {
        const { transport, calls, held } = holdingTransport(
          (method) => method === "ReplaceDeviceLimits",
        );
        renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
          transport,
        });
        const disk = await screen.findByLabelText("Disk limit (GiB)");
        await settle();
        await commit(disk, "123");
        const button = screen.getByRole("button", { name: "Save limits" });
        await act(async () => {
          // Two submissions in the same tick, before React renders the
          // disabled button, then more activations while it is disabled.
          fireEvent.click(button);
          fireEvent.click(button);
          fireEvent.submit(button.closest("form")!);
        });
        await click();
        await settle(60);
        expect(calls.ReplaceDeviceLimits).toBe(1);
        expect(held.ReplaceDeviceLimits).toHaveLength(1);
        expect(
          (
            screen.getByRole("button", {
              name: "Save limits",
            }) as HTMLButtonElement
          ).disabled,
        ).toBe(true);
        for (const label of LIMIT_FIELDS) {
          expect(
            (screen.getByLabelText(label) as HTMLInputElement).disabled,
          ).toBe(true);
        }

        await act(async () => {
          held.ReplaceDeviceLimits![0]!.release(
            outcome === "fails"
              ? new ConnectError("the save failed", Code.Unavailable)
              : undefined,
          );
        });
        await settle(100);
        expect(calls.ReplaceDeviceLimits).toBe(1);
        // The form is usable again and shows the draft (a failure) or the
        // saved value (a success).
        for (const label of LIMIT_FIELDS) {
          expect(
            (screen.getByLabelText(label) as HTMLInputElement).disabled,
          ).toBe(false);
        }
        expect(
          (screen.getByLabelText("Disk limit (GiB)") as HTMLInputElement).value,
        ).toBe("123");
        await click();
        await settle(60);
        expect(calls.ReplaceDeviceLimits).toBe(2);
        await act(async () => {
          held.ReplaceDeviceLimits![1]!.release();
        });
        await settle(100);
      });
    }

    test("keeps the form disabled until the refetch after the save has settled", async () => {
      // The first GetDevice call loads the page; the next one is the refetch
      // that follows the save.
      const { transport, calls, held } = holdingTransport(
        (method, call) => method === "GetDevice" && call > 1,
      );
      renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
        transport,
      });
      const disk = await screen.findByLabelText("Disk limit (GiB)");
      await settle();
      await commit(disk, "123");
      await click();
      await settle(100);
      expect(calls.ReplaceDeviceLimits).toBe(1);
      expect(held.GetDevice).toHaveLength(1);
      // The save is done and its readback is still running: the form stays
      // disabled, so no edit can be made that the readback would overwrite.
      const button = screen.getByRole("button", {
        name: "Save limits",
      }) as HTMLButtonElement;
      expect(button.disabled).toBe(true);
      expect((disk as HTMLInputElement).disabled).toBe(true);
      expect((disk as HTMLInputElement).value).toBe("123");
      await click();
      await settle(60);
      expect(calls.ReplaceDeviceLimits).toBe(1);

      await act(async () => {
        held.GetDevice![0]!.release();
      });
      await settle(100);
      expect(button.disabled).toBe(false);
      expect((disk as HTMLInputElement).disabled).toBe(false);
      expect((disk as HTMLInputElement).value).toBe("123");
    });
  });
});

describe("agent version policy while a save is pending", () => {
  const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings`;
  const save = async () => {
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Save policy" }));
    });
  };
  const pin = async (version: string) => {
    await act(async () => {
      fireEvent.click(screen.getByText("Pin a version"));
    });
    const field = await screen.findByLabelText("Pinned version");
    await act(async () => {
      fireEvent.input(field, { target: { value: version } });
      fireEvent.blur(field);
    });
    return field as HTMLInputElement;
  };

  for (const outcome of ["succeeds", "fails"] as const) {
    test(`sends one request for repeated submissions and accepts a new one after the first ${outcome}`, async () => {
      const { transport, calls, held } = holdingTransport(
        (method) => method === "UpdateAgentVersionPolicy",
      );
      renderConsole(SETTINGS, { transport });
      await screen.findByRole("heading", { name: "Agent version policy" });
      await settle(60);
      const field = await pin("1.4.2");
      const button = screen.getByRole("button", { name: "Save policy" });
      await act(async () => {
        // Two submissions in the same tick, before React renders the
        // disabled button, then another one while it is disabled.
        fireEvent.click(button);
        fireEvent.click(button);
        fireEvent.submit(button.closest("form")!);
      });
      await save();
      await settle(60);
      expect(calls.UpdateAgentVersionPolicy).toBe(1);
      expect((button as HTMLButtonElement).disabled).toBe(true);
      expect(field.disabled).toBe(true);

      await act(async () => {
        held.UpdateAgentVersionPolicy![0]!.release(
          outcome === "fails"
            ? new ConnectError("the save failed", Code.Unavailable)
            : undefined,
        );
      });
      await settle(100);
      expect(calls.UpdateAgentVersionPolicy).toBe(1);
      // The form is usable again and keeps the version in both outcomes: the
      // draft after a failure, the saved policy after a success.
      expect((button as HTMLButtonElement).disabled).toBe(false);
      expect(field.disabled).toBe(false);
      expect(field.value).toBe("1.4.2");
      await save();
      await settle(60);
      expect(calls.UpdateAgentVersionPolicy).toBe(2);
      await act(async () => {
        held.UpdateAgentVersionPolicy![1]!.release();
      });
      await settle(100);
    });
  }

  test("keeps the form disabled until the refetch after the save has settled", async () => {
    // The first call loads the page; the next one is the refetch that
    // follows the save.
    const { transport, calls, held } = holdingTransport(
      (method, call) => method === "GetAgentVersionPolicy" && call > 1,
    );
    renderConsole(SETTINGS, { transport });
    await screen.findByRole("heading", { name: "Agent version policy" });
    await settle(60);
    const field = await pin("1.4.2");
    await save();
    await settle(100);
    expect(calls.UpdateAgentVersionPolicy).toBe(1);
    expect(held.GetAgentVersionPolicy).toHaveLength(1);
    const button = screen.getByRole("button", {
      name: "Save policy",
    }) as HTMLButtonElement;
    expect(button.disabled).toBe(true);
    expect(field.disabled).toBe(true);
    expect(field.value).toBe("1.4.2");
    await save();
    await settle(60);
    expect(calls.UpdateAgentVersionPolicy).toBe(1);

    await act(async () => {
      held.GetAgentVersionPolicy![0]!.release();
    });
    await settle(100);
    expect(button.disabled).toBe(false);
    expect(field.disabled).toBe(false);
    expect(field.value).toBe("1.4.2");
  });
});

describe("sandbox create form resources", () => {
  /** A mock transport that records the resources of every CreateSandbox. */
  function recordingTransport(mock: Transport = createMockTransport()) {
    const created: Resources[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...rest) {
        if (method.name === "CreateSandbox") {
          created.push((rest[3] as { resources: Resources }).resources);
        }
        return mock.unary(method, ...rest);
      },
    };
    return { transport, created };
  }

  async function openForm(transport: Transport) {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Create sandbox" }),
      );
    });
    await settle(60);
    return screen.findByRole("dialog", { name: "Create a sandbox" });
  }

  const commit = async (input: HTMLElement, value: string) => {
    await act(async () => {
      fireEvent.input(input, { target: { value } });
      fireEvent.blur(input);
    });
    await settle();
  };

  const create = async (dialog: HTMLElement) => {
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
    });
    await settle(60);
  };

  test.each([
    ["1", 256n],
    ["255", 256n],
    ["1000", 1000n],
    ["1000000000000257", 1000000000000257n],
    ["9007199254740991", 9007199254740991n],
  ])("commits memory of %s and sends %s", async (draft, expected) => {
    const { transport, created } = recordingTransport();
    const dialog = await openForm(transport);
    const memory = within(dialog).getByLabelText(
      "Memory (MiB)",
    ) as HTMLInputElement;
    await commit(memory, draft);
    expect(memory.value).toBe(expected.toLocaleString("en-US"));
    await create(dialog);
    expect(created).toHaveLength(1);
    expect(created[0]?.memoryMib).toBe(expected);
  });

  test("rejects fractional memory below the control minimum or beyond number precision", async () => {
    const { transport, created } = recordingTransport();
    const dialog = await openForm(transport);
    const memory = within(dialog).getByLabelText(
      "Memory (MiB)",
    ) as HTMLInputElement;
    for (const value of ["255.5", "1000.00000000000000001"]) {
      await commit(memory, value);
      await create(dialog);
      expect(created).toHaveLength(0);
      expect(dialog.textContent, value).toContain(
        "Enter a whole number of MiB from 1 to 9,007,199,254,740,991.",
      );
      expect(memory.value).toBe(value);
      expect(memory.getAttribute("aria-invalid")).toBe("true");
    }
    await commit(memory, "1000");
    await create(dialog);
    expect(created).toHaveLength(1);
    expect(created[0]?.memoryMib).toBe(1000n);
  });

  test.each(["-300", "-1", "0"])(
    "keeps the memory draft %s for validation and sends no request",
    async (draft) => {
      const { transport, created } = recordingTransport();
      const dialog = await openForm(transport);
      const memory = within(dialog).getByLabelText(
        "Memory (MiB)",
      ) as HTMLInputElement;
      await commit(memory, draft);
      expect(memory.value).toBe(draft);
      await create(dialog);
      expect(created).toHaveLength(0);
      expect(memory.getAttribute("aria-invalid")).toBe("true");
      expect(dialog.textContent).toContain(
        "Enter a positive memory value. The minimum allocation is 256 MiB.",
      );
      await commit(memory, "100");
      expect(memory.value).toBe("256");
      await create(dialog);
      expect(created).toHaveLength(1);
      expect(created[0]?.memoryMib).toBe(256n);
    },
  );

  test("rejects a vCPU count above the int32 range without a request", async () => {
    const { transport, created } = recordingTransport();
    const dialog = await openForm(transport);
    const vcpu = within(dialog).getByLabelText("vCPUs");
    for (const value of ["2147483648", "3000000000"]) {
      await commit(vcpu, value);
      await create(dialog);
      expect(vcpu.getAttribute("aria-invalid")).toBe("true");
      expect(dialog.textContent).toContain(
        "Enter a whole number of vCPUs from 1 to 2,147,483,647.",
      );
      expect(dialog.querySelector(".notice-error")).toBeNull();
      expect(created).toHaveLength(0);
    }
    expect(
      screen.queryByRole("dialog", { name: "Create a sandbox" }),
    ).not.toBeNull();
  });

  test.each(["9007199254740992", "9".repeat(310)])(
    "rejects oversized memory draft %# and sends the corrected value",
    async (draft) => {
      const { transport, created } = recordingTransport();
      const dialog = await openForm(transport);
      const memory = within(dialog).getByLabelText(
        "Memory (MiB)",
      ) as HTMLInputElement;
      await commit(memory, "512");
      await commit(memory, draft);
      await create(dialog);
      expect(memory.value).toBe(draft);
      expect(memory.getAttribute("aria-invalid")).toBe("true");
      expect(dialog.textContent).toContain(
        "MiB from 1 to 9,007,199,254,740,991",
      );
      expect(dialog.querySelector(".notice-error")).toBeNull();
      expect(created).toHaveLength(0);
      expect(screen.getByRole("dialog", { name: "Create a sandbox" })).toBe(
        dialog,
      );

      await commit(memory, "1024");
      await create(dialog);
      expect(created).toHaveLength(1);
      expect(created[0]?.memoryMib).toBe(1024n);
    },
  );

  test("rejects disk above the control-plane limit and sends the corrected value", async () => {
    const { transport, created } = recordingTransport();
    const dialog = await openForm(transport);
    const disk = within(dialog).getByLabelText("Disk (GiB)");
    await commit(disk, "8589934592");
    await create(dialog);
    expect(disk.getAttribute("aria-invalid")).toBe("true");
    expect(dialog.textContent).toContain(
      "Enter a whole number of GiB from 1 to 8,589,934,591.",
    );
    expect(dialog.querySelector(".notice-error")).toBeNull();
    expect(created).toHaveLength(0);
    expect(screen.getByRole("dialog", { name: "Create a sandbox" })).toBe(
      dialog,
    );

    await commit(disk, "8589934591");
    await create(dialog);
    expect(created).toHaveLength(1);
    expect(created[0]?.diskGib).toBe(8589934591n);
  });

  test("creates with the largest vCPU count of the int32 range", async () => {
    const mock = createMockTransport();
    await createClient(DeviceService, mock).replaceDeviceLimits({
      organizationId: MOCK_IDS.acme,
      deviceId: MOCK_IDS.buildBox,
      limits: {
        vcpuCount: 2147483647,
        memoryMib: 65536n,
        diskGib: 500n,
        vcpuOvercommitPercent: 150,
      },
    });
    const { transport, created } = recordingTransport(mock);
    const dialog = await openForm(transport);
    await commit(within(dialog).getByLabelText("vCPUs"), "2147483647");
    await create(dialog);
    expect(created).toHaveLength(1);
    expect(created[0]?.vcpuCount).toBe(2147483647);
    expect(
      screen.queryByRole("dialog", { name: "Create a sandbox" }),
    ).toBeNull();
  });

  test.each([
    "0194993a-5800-7000-8000-00000000abcd",
    "0194993a-5800-7001-8000-00000000abcd",
  ])("shows distinct labels and submits snapshot %s", async (selectedId) => {
    const createdAt = new Date("2025-01-24T16:52:05.248Z");
    const createTime = timestampFromDate(createdAt);
    const snapshotIds = [
      "0194993a-5800-7000-8000-00000000abcd",
      "0194993a-5800-7001-8000-00000000abcd",
      "0194993a-5800-7002-8000-000000005678",
    ];
    const snapshots = snapshotIds.map((snapshotId) =>
      createMessage(SnapshotSchema, {
        snapshotId,
        organizationId: MOCK_IDS.acme,
        state: SnapshotState.READY,
        createTime,
      }),
    );
    const mock = createMockTransport();
    const sources: unknown[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === "CreateSandbox") {
          sources.push((rest[3] as CreateSandboxRequest).source?.source);
        }
        const response = await mock.unary(method, ...rest);
        if (
          method.name === "ListSnapshots" &&
          isMessage(response.message, ListSnapshotsResponseSchema)
        ) {
          response.message.snapshots.push(...snapshots);
        }
        return response;
      },
    };

    const dialog = await openForm(transport);
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("combobox", { name: "Source" }));
    });
    const offset = new Intl.DateTimeFormat("en", {
      timeZoneName: "shortOffset",
    })
      .formatToParts(createdAt)
      .find((part) => part.type === "timeZoneName")?.value;
    const time = `${createdAt.toLocaleString("en", {
      dateStyle: "medium",
      timeStyle: "short",
    })} ${offset}`;
    const snapshotLabel = (id: string) => `Snapshot ${id} · ${time}`;
    for (const id of [...snapshotIds.slice(0, 2), "0194993a…5678"]) {
      const name = snapshotLabel(id);
      const option = await screen.findByRole("option", { name });
      expect(option.textContent).toBe(name);
    }
    await act(async () => {
      fireEvent.click(
        screen.getByRole("option", { name: snapshotLabel(selectedId) }),
      );
    });
    await create(dialog);
    expect(sources).toEqual([{ case: "snapshotId", value: selectedId }]);
  });

  test("creates a sandbox from the chosen snapshot option", async () => {
    const mock = createMockTransport();
    const sources: unknown[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...rest) {
        if (method.name === "CreateSandbox") {
          sources.push((rest[3] as { source: unknown }).source);
        }
        return mock.unary(method, ...rest);
      },
    };
    const dialog = await openForm(transport);
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("combobox", { name: "Source" }));
    });
    const option = (await screen.findAllByRole("option")).find((o) =>
      (o.textContent ?? "").startsWith("Snapshot "),
    )!;
    await act(async () => {
      fireEvent.click(option);
    });
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
    });
    await settle(60);
    expect(sources).toHaveLength(1);
    expect(
      JSON.stringify(sources[0], (_, v) =>
        typeof v === "bigint" ? String(v) : v,
      ),
    ).toContain(MOCK_IDS.snapshot);
  });

  test("shows the names of the sources on every open and sends the raw values", async () => {
    const mock = createMockTransport();
    const sources: unknown[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...rest) {
        if (method.name === "CreateSandbox") {
          sources.push((rest[3] as { source: unknown }).source);
        }
        return mock.unary(method, ...rest);
      },
    };
    const dialog = await openForm(transport);
    const trigger = within(dialog).getByRole("combobox", { name: "Source" });
    const expectNames = async () => {
      await act(async () => {
        fireEvent.click(trigger);
      });
      const texts = (await screen.findAllByRole("option")).map(
        (o) => o.textContent ?? "",
      );
      expect(texts).toContain("Linux base image");
      expect(texts).toContain("Template: node-24-toolchain");
      for (const text of texts) {
        expect(text).not.toMatch(/^(base|template|snapshot):/);
      }
      expect(trigger.textContent).toContain("Linux base image");
    };
    expect(trigger.textContent).toContain("Linux base image");
    await act(async () => {
      fireEvent.pointerEnter(trigger);
      fireEvent.mouseEnter(trigger);
    });
    expect(trigger.textContent).toContain("Linux base image");
    expect(trigger.textContent).not.toContain("base:");
    await expectNames();
    await act(async () => {
      fireEvent.keyDown(document.activeElement ?? trigger, { key: "Escape" });
    });
    await settle();
    await expectNames();

    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
    });
    await settle(60);
    expect(sources).toHaveLength(1);
    expect(
      JSON.stringify(sources[0], (_, v) =>
        typeof v === "bigint" ? String(v) : v,
      ),
    ).toBe(
      JSON.stringify({ source: { case: "baseImage", value: BaseImage.LINUX } }),
    );
  });

  test("keeps the minimum of 256 and steps by whole numbers", async () => {
    const { transport } = recordingTransport();
    const dialog = await openForm(transport);
    const memory = within(dialog).getByLabelText(
      "Memory (MiB)",
    ) as HTMLInputElement;
    await commit(memory, "100");
    expect(memory.value).toBe("256");
    await commit(memory, "1000");
    await act(async () => {
      fireEvent.keyDown(memory, { key: "ArrowUp" });
    });
    await settle();
    expect(memory.value).toBe("1,001");
    await commit(memory, "1000");
    await act(async () => {
      fireEvent.keyDown(memory, { key: "ArrowUp", shiftKey: true });
    });
    await settle();
    expect(memory.value).toBe("1,256");
    const plus = memory
      .closest('[data-slot="number-input-group"]')!
      .querySelector('[data-slot="number-input-increment"]')!;
    const primaryMouse = {
      button: 0,
      isPrimary: true,
      pointerId: 1,
      pointerType: "mouse",
    };
    await act(async () => {
      fireEvent.pointerDown(plus, { ...primaryMouse, buttons: 1 });
      fireEvent.pointerUp(plus, { ...primaryMouse, buttons: 0 });
    });
    // Let React apply the controlled value before the click handler reads it.
    await act(async () => {
      fireEvent.click(plus, { detail: 1 });
    });
    await settle();
    expect(memory.value).toBe("1,257");
  });
});

describe("invitations", () => {
  test("keeps the secret only for the sign-in redirect and removes it from the address", async () => {
    const { signIns } = renderConsole(
      `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
      { signedIn: false },
    );
    expect(window.location.hash).toBe("");
    expect(pendingInvitation.read()).toBeUndefined();
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Sign in to accept" }),
      );
    });
    expect(signIns).toHaveLength(1);
    expect(pendingInvitation.read()).toBe(MOCK_INVITATION_SECRET);
  });

  test("shows an alert next to Sign in to accept when the sign-in did not start", async () => {
    renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`, {
      signedIn: false,
      signInFailed: true,
    });
    expect(
      (
        await screen.findByText(
          "Sign-in did not start. Check your connection and try again.",
        )
      ).getAttribute("role"),
    ).toBe("alert");
    expect(
      (
        screen.getByRole("button", {
          name: "Sign in to accept",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(false);
  });

  test("shows the sign-in configuration notice instead of a sign-in button when Logto is not configured", async () => {
    // The default build: Logto mode without a registration, so no sign-in
    // can complete and the secret has no redirect to survive.
    const { signIns } = renderConsole(
      `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
      {
        signedIn: false,
        config: {
          apiOrigin: "https://api.test",
          authMode: AuthMode.Logto,
          logto: undefined,
        },
      },
    );
    expect(
      await screen.findByText("Sign-in is not configured for this build."),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Sign in to accept" })).toBe(
      null,
    );
    expect(signIns).toHaveLength(0);
    expect(pendingInvitation.read()).toBeUndefined();
    expect(window.sessionStorage.length).toBe(0);
    // The page still removes the secret from the address bar.
    expect(window.location.hash).toBe("");
  });

  test("accepts the pending invitation after sign-in and deletes the stored secret", async () => {
    pendingInvitation.save(MOCK_INVITATION_SECRET);
    renderConsole("/invitations/accept");
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
    });
    await settle(60);
    expect(pendingInvitation.read()).toBeUndefined();
    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.contoso}/sandboxes`,
    );
  });

  test("deletes the stored secret and shows the error with the accept button when AcceptInvitation fails", async () => {
    // The mock user already belongs to Acme, so the control plane refuses it.
    pendingInvitation.save(MOCK_ACME_INVITATION_SECRET);
    renderConsole("/invitations/accept");
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
    });
    await settle(60);
    expect(pendingInvitation.read()).toBeUndefined();
    expect(await screen.findByText("you are already a member")).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Accept invitation" }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(screen.queryByText(/need an invitation link/)).toBeNull();
  });

  test("accepts again with the same secret after a transient failure", async () => {
    const mock = createMockTransport();
    let acceptCalls = 0;
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === "AcceptInvitation") {
          acceptCalls += 1;
          if (acceptCalls === 1) {
            throw new ConnectError("down", Code.Unavailable);
          }
        }
        return mock.unary(method, ...rest);
      },
    };
    pendingInvitation.save(MOCK_INVITATION_SECRET);
    renderConsole("/invitations/accept", { transport });
    const click = async () => {
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("button", { name: "Accept invitation" }),
        );
      });
      await settle(60);
    };
    await click();
    expect(pendingInvitation.read()).toBeUndefined();
    expect(await screen.findByText(/not available right now/)).toBeTruthy();
    expect(window.location.pathname).toBe("/invitations/accept");
    await click();
    expect(acceptCalls).toBe(2);
    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.contoso}/sandboxes`,
    );
  });

  test("clears the previous error when a new invitation link opens", async () => {
    pendingInvitation.save(MOCK_ACME_INVITATION_SECRET);
    renderConsole("/invitations/accept");
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
    });
    await settle(60);
    expect(await screen.findByText("you are already a member")).toBeTruthy();
    await act(async () => {
      window.location.hash = `secret=${MOCK_INVITATION_SECRET}`;
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    await settle(30);
    expect(screen.queryByText("you are already a member")).toBeNull();
    expect(
      screen.getByRole("button", { name: "Accept invitation" }),
    ).toBeTruthy();
  });

  /** Holds AcceptInvitation until the test releases it. */
  function delayedAcceptTransport() {
    const mock = createMockTransport();
    let release = () => {};
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    const transport: Transport = {
      ...mock,
      unary(method, ...rest) {
        if (method.name !== "AcceptInvitation") {
          return mock.unary(method, ...rest);
        }
        return gate.then(() => mock.unary(method, ...rest));
      },
    };

    return { transport, release };
  }

  /** Counts ListOrganizations calls and records their page tokens. */
  function listOrganizationsProbe(mock = createMockTransport()) {
    const state = { calls: 0, tokens: [] as string[] };
    const transport: Transport = {
      ...mock,
      unary(method, ...rest) {
        if (method.name === "ListOrganizations") {
          state.calls += 1;
          state.tokens.push((rest[3] as { pageToken: string }).pageToken);
        }
        return mock.unary(method, ...rest);
      },
    };
    return { transport, state };
  }

  /** Pastes the Contoso invitation link on the organizations page and accepts it. */
  async function joinContosoFromOrganizations() {
    await screen.findByRole("link", { name: /Acme Robotics/ });
    fireEvent.input(screen.getByLabelText("Invitation link"), {
      target: {
        value: `https://console.test/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
      },
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
    });
  }

  test("lists the joined organization in the switcher while the organization list is still fresh", async () => {
    const { transport, state } = listOrganizationsProbe();
    // The production client: ListOrganizations stays fresh for 10 seconds.
    renderConsole("/", { transport, queryClient: createQueryClient() });
    await joinContosoFromOrganizations();
    await settle(100);
    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.contoso}/sandboxes`,
    );
    // The page and the switcher read the list once. Accepting refetches it.
    expect(state.calls).toBeGreaterThan(1);
    const trigger = await screen.findByRole("combobox", {
      name: "Organization",
    });
    expect(trigger.textContent).toContain("Contoso Research");
  });

  test(
    "lists organizations past the first page of the mock and refreshes them after a membership change",
    async () => {
      const mock = createMockTransport();
      const client = createClient(OrganizationService, mock);
      // 2 seeded organizations and 200 more fill the first page and leave a
      // second one.
      for (let i = 0; i < 200; i++) {
        await client.createOrganization({ name: `Extra ${i}` });
      }
      const { transport, state } = listOrganizationsProbe(mock);
      renderConsole("/", { transport, queryClient: createQueryClient() });
      expect(
        await screen.findByRole("link", { name: /Extra 199/ }, LONG_LIST_WAIT),
      ).toBeTruthy();
      expect(state.tokens).toHaveLength(2);
      expect(state.tokens[0]).toBe("");
      expect(state.tokens[1]).not.toBe("");
      // Joining Contoso refreshes the shared list from the first page.
      await joinContosoFromOrganizations();
      await settle(100);
      expect(window.location.pathname).toBe(
        `/orgs/${MOCK_IDS.contoso}/sandboxes`,
      );
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("combobox", { name: "Organization" }),
        );
      });
      expect(
        await screen.findByRole(
          "option",
          { name: "Contoso Research" },
          LONG_LIST_WAIT,
        ),
      ).toBeTruthy();
      expect(screen.getByRole("option", { name: "Extra 199" })).toBeTruthy();
      expect(state.tokens.length).toBeGreaterThan(2);
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );

  test("refreshes the organizations when an earlier accept succeeds after the user left the page", async () => {
    const { transport, release } = delayedAcceptTransport();
    pendingInvitation.save(MOCK_INVITATION_SECRET);
    renderConsole("/invitations/accept", {
      transport,
      queryClient: createQueryClient(),
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("link", { name: "Not now" }));
    });
    expect(window.location.pathname).toBe("/");
    await screen.findByRole("link", { name: /Acme Robotics/ });
    expect(screen.queryByRole("link", { name: /Contoso Research/ })).toBeNull();
    release();
    await settle(100);
    // The late success does not navigate, and the list shows the new
    // organization although it was fetched less than 10 seconds before.
    expect(window.location.pathname).toBe("/");
    expect(
      await screen.findByRole("link", { name: /Contoso Research/ }),
    ).toBeTruthy();
  });

  test("a new link drops the stored secret of an earlier link", async () => {
    pendingInvitation.save(MOCK_ACME_INVITATION_SECRET);
    renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`);
    expect(
      await screen.findByRole("button", { name: "Accept invitation" }),
    ).toBeTruthy();
    expect(window.location.hash).toBe("");
    expect(pendingInvitation.read()).toBeUndefined();
    cleanup();
    renderConsole("/invitations/accept");
    expect(await screen.findByText(/need an invitation link/)).toBeTruthy();
  });

  test("accepts the new link and not the stored secret of an earlier link", async () => {
    // The stored secret would fail with "you are already a member".
    pendingInvitation.save(MOCK_ACME_INVITATION_SECRET);
    renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`);
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
    });
    await settle(60);
    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.contoso}/sandboxes`,
    );
  });

  test("a link opened while the page is shown drops the stored secret of an earlier link", async () => {
    pendingInvitation.save(MOCK_ACME_INVITATION_SECRET);
    renderConsole("/invitations/accept");
    expect(
      await screen.findByRole("button", { name: "Accept invitation" }),
    ).toBeTruthy();
    await act(async () => {
      window.location.hash = `secret=${MOCK_INVITATION_SECRET}`;
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    await settle(30);
    expect(pendingInvitation.read()).toBeUndefined();
    expect(window.location.hash).toBe("");
    cleanup();
    renderConsole("/invitations/accept");
    expect(await screen.findByText(/need an invitation link/)).toBeTruthy();
  });

  test("keeps the stored secret for the sign-in return when the fragment is empty", async () => {
    pendingInvitation.save(MOCK_INVITATION_SECRET);
    renderConsole("/invitations/accept", { signedIn: false });
    expect(
      await screen.findByRole("button", { name: "Sign in to accept" }),
    ).toBeTruthy();
    expect(pendingInvitation.read()).toBe(MOCK_INVITATION_SECRET);
  });

  test("shows the missing-secret screen when the page opens without a secret", async () => {
    renderConsole("/invitations/accept");
    expect(await screen.findByText(/need an invitation link/)).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Accept invitation" }),
    ).toBeNull();
  });
});

describe("a page load outside the invitation flow", () => {
  test.each([
    ["the organization list", "/"],
    ["an organization page", `/orgs/${MOCK_IDS.acme}/sandboxes`],
    ["an unknown route", "/no-such-page"],
  ])("deletes the stored secret on a fresh load of %s", async (_name, path) => {
    pendingInvitation.save(MOCK_INVITATION_SECRET);
    renderConsole(path);
    await settle(60);
    expect(pendingInvitation.read()).toBeUndefined();
  });

  test("deletes the stored secret on a fresh load while signed out", async () => {
    pendingInvitation.save(MOCK_INVITATION_SECRET);
    renderConsole("/", { signedIn: false });
    await settle(60);
    expect(pendingInvitation.read()).toBeUndefined();
  });

  test("keeps the stored secret on a reload of the signed-out invitation page", async () => {
    pendingInvitation.save(MOCK_INVITATION_SECRET);
    renderConsole("/invitations/accept", { signedIn: false, strict: true });
    expect(
      await screen.findByRole("button", { name: "Sign in to accept" }),
    ).toBeTruthy();
    await settle(60);
    expect(pendingInvitation.read()).toBe(MOCK_INVITATION_SECRET);
  });

  test("keeps the stored secret on a load of the sign-in callback and returns to the invitation", async () => {
    pendingInvitation.save(MOCK_INVITATION_SECRET);
    renderConsole("/callback", { strict: true });
    expect(
      await screen.findByRole("button", { name: "Accept invitation" }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/invitations/accept");
    expect(pendingInvitation.read()).toBe(MOCK_INVITATION_SECRET);
  });

  test("a sign-in after an abandoned invitation returns to the organization list", async () => {
    pendingInvitation.save(MOCK_INVITATION_SECRET);
    // The user abandoned the sign-in and loaded the console again ...
    renderConsole("/");
    await settle(60);
    cleanup();
    // ... and later signs in, which returns to the callback route.
    renderConsole("/callback", { strict: true });
    expect(
      await screen.findByRole("link", { name: /Acme Robotics/ }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/");
  });
});

describe("history navigation out of the invitation flow", () => {
  /** jsdom fires no popstate for pushState, so the test dispatches it. */
  async function historyNavigate(path: string) {
    await act(async () => {
      window.history.pushState(null, "", path);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
  }

  test("deletes the stored secret when Back or Forward leaves the invitation flow", async () => {
    pendingInvitation.save(MOCK_INVITATION_SECRET);
    renderConsole("/invitations/accept");
    await screen.findByRole("button", { name: "Accept invitation" });
    await historyNavigate("/");
    expect(pendingInvitation.read()).toBeUndefined();
    expect(
      await screen.findByRole("link", { name: /Acme Robotics/ }),
    ).toBeTruthy();
  });

  test("keeps the stored secret when history navigation moves to the sign-in callback", async () => {
    pendingInvitation.save(MOCK_INVITATION_SECRET);
    renderConsole("/invitations/accept");
    await screen.findByRole("button", { name: "Accept invitation" });
    await historyNavigate("/callback");
    await settle(60);
    expect(pendingInvitation.read()).toBe(MOCK_INVITATION_SECRET);
  });

  test("runs the navigation listeners once per history navigation and once per link navigation", async () => {
    const calls: string[] = [];
    window.history.replaceState(null, "", "/");
    render(
      <RouterProvider
        onNavigate={(from, to) => calls.push(`${from.id}>${to.id}`)}
      >
        <Probe />
      </RouterProvider>,
    );
    await historyNavigate("/invitations/accept");
    await historyNavigate("/callback");
    expect(calls).toEqual([
      `${RouteId.Organizations}>${RouteId.Invitation}`,
      `${RouteId.Invitation}>${RouteId.Callback}`,
    ]);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "go" }));
    });
    expect(calls).toHaveLength(3);
    expect(calls[2]).toBe(`${RouteId.Callback}>${RouteId.Organizations}`);
  });
});

function Probe() {
  const { navigate } = useRouter();
  return (
    <button type="button" onClick={() => navigate("/")}>
      go
    </button>
  );
}

describe("sign-in callback", () => {
  test("shows the sign-in configuration notice when Logto is not configured", async () => {
    // The default build: Logto mode without a registration, so no Logto
    // provider exists and the Logto callback hook has nothing to complete.
    renderConsole("/callback", {
      signedIn: false,
      config: {
        apiOrigin: "https://api.test",
        authMode: AuthMode.Logto,
        logto: undefined,
      },
    });
    // The toast region has its own alert announcer, so match the text.
    expect(
      await screen.findByText("Sign-in is not configured for this build."),
    ).toBeTruthy();
  });

  test("the mock callback still returns to the organizations", async () => {
    renderConsole("/callback", { signedIn: false });
    await settle(60);
    expect(window.location.pathname).toBe("/");
  });
});

/** The seeded Acme members of each role. */
const ACME_ROLES = [
  ["owner", MOCK_USER],
  ["admin", "user-admin-jun"],
  ["member", "user-member-ada"],
] as const;

const BILLING_STATES = [
  MockBillingState.AllowedLinked,
  MockBillingState.BlockedUnlinked,
  MockBillingState.BlockedLinked,
  MockBillingState.Suspended,
] as const;

/** A mock transport that counts the calls of each method. */
function countingTransport(mock: Transport) {
  const calls: Record<string, number> = {};
  const transport: Transport = {
    ...mock,
    unary(method, ...rest) {
      calls[method.name] = (calls[method.name] ?? 0) + 1;
      return mock.unary(method, ...rest);
    },
  };
  return { transport, calls };
}

describe("billing banner", () => {
  test.each([
    [Code.NotFound, MockBillingState.BlockedUnlinked, "blocked"],
    [Code.PermissionDenied, MockBillingState.BlockedUnlinked, "blocked"],
    [Code.Unauthenticated, MockBillingState.BlockedUnlinked, "blocked"],
    [Code.NotFound, MockBillingState.Suspended, "suspended"],
  ] as const)(
    "hides cached billing after terminal status error %s from %s",
    async (code, state, phase) => {
      const mock = createMockTransport({
        billing: { [MOCK_IDS.acme]: state },
      });
      let refreshError: ConnectError | undefined;
      const { transport, calls } = countingTransport({
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "GetBillingStatus" && refreshError) {
            throw refreshError;
          }
          return mock.unary(method, ...rest);
        },
      });
      const queryClient = createQueryClient();
      const path = `/orgs/${MOCK_IDS.acme}/enrollment-tokens`;
      renderConsole(path, { transport, queryClient });
      const bannerName = `This organization is ${phase}`;
      const banner = await screen.findByRole("region", { name: bannerName });
      expect(
        within(banner).getByRole("link", {
          name: "Manage billing at accounts.delino.io",
        }),
      ).toBeTruthy();
      expect(
        within(banner).queryByRole("link", {
          name: "Link a billing account",
        }) !== null,
      ).toBe(state === MockBillingState.BlockedUnlinked);
      const heading = await screen.findByRole("heading", {
        name: "Enrollment tokens",
        level: 1,
      });
      const statusReads = calls.GetBillingStatus ?? 0;
      const organizationReads = calls.GetOrganization;

      refreshError = new ConnectError("Billing status refresh failed", code);
      fireEvent.click(screen.getByRole("button", { name: "Create token" }));
      const dialog = await screen.findByRole("dialog");
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Create token" }),
      );

      await waitFor(() =>
        expect(screen.queryByRole("region", { name: bannerName })).toBeNull(),
      );
      expect(calls.GetBillingStatus).toBe(statusReads + 1);
      expect(calls.GetOrganization).toBe(organizationReads);
      expect(window.location.pathname).toBe(path);
      expect(
        screen.getByRole("heading", { name: "Enrollment tokens", level: 1 }),
      ).toBe(heading);
    },
  );

  for (const [roleName, userId] of ACME_ROLES) {
    for (const state of BILLING_STATES) {
      test(`the ${roleName} in ${state}`, async () => {
        renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
          transport: createMockTransport({
            userId,
            billing: { [MOCK_IDS.acme]: state },
          }),
        });
        await screen.findByRole("heading", { name: "Sandboxes", level: 1 });
        await settle(60);
        const banner = screen.queryByRole("region", {
          name: /This organization is/,
        });
        if (state === MockBillingState.AllowedLinked) {
          expect(banner).toBeNull();
          return;
        }
        expect(banner).not.toBeNull();
        const text = banner!.textContent!;
        expect(text).toContain(
          "create sandboxes, snapshots, templates or enrollment tokens",
        );
        expect(text).toContain(
          "enrolling devices (even with an existing enrollment token)",
        );
        const link = within(banner!).getByRole("link", {
          name: "Manage billing at accounts.delino.io",
        });
        expect(link.getAttribute("href")).toBe("https://accounts.delino.io");
        if (state === MockBillingState.Suspended) {
          expect(text).toContain("This organization is suspended");
          expect(text).toContain("Running sandboxes are paused");
          expect(text).toContain("Suspended since");
        } else {
          expect(text).toContain("This organization is blocked");
          expect(text).toContain("You cannot create sandboxes");
          expect(text).toContain("will be suspended on");
        }
        if (state === MockBillingState.BlockedUnlinked) {
          expect(text).toContain("No billing account is linked");
          expect(
            within(banner!).queryByRole("link", {
              name: "Link a billing account",
            }) !== null,
          ).toBe(roleName === "owner");
          expect(text.includes("The organization owner must link")).toBe(
            roleName !== "owner",
          );
        }
        if (state === MockBillingState.BlockedLinked) {
          expect(text).toContain("Payment is required");
        }
      });
    }
  }

  // Every organization route, with the level-one heading that proves the
  // requested page (not a loading or error state) rendered.
  const ORGANIZATION_ROUTES = [
    { name: "sandboxes", path: "sandboxes", heading: "Sandboxes" },
    { name: "devices", path: "devices", heading: "Devices" },
    { name: "members", path: "members", heading: "Members" },
    {
      name: "enrollment tokens",
      path: "enrollment-tokens",
      heading: "Enrollment tokens",
    },
    { name: "API keys", path: "api-keys", heading: "API keys" },
    { name: "snapshots", path: "snapshots", heading: "Snapshots" },
    { name: "settings", path: "settings", heading: "Settings" },
    {
      name: "the seeded sandbox",
      path: `sandboxes/${MOCK_IDS.runningSandbox}`,
      heading: "Sandbox",
    },
    {
      name: "the seeded device",
      path: `devices/${MOCK_IDS.buildBox}`,
      heading: /build-box/,
    },
  ] as const;

  for (const route of ORGANIZATION_ROUTES) {
    test(`shows on ${route.name}`, async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/${route.path}`, {
        transport: createMockTransport({
          userId: MOCK_USER,
          billing: { [MOCK_IDS.acme]: MockBillingState.BlockedLinked },
        }),
      });
      expect(
        await screen.findByRole("heading", { name: route.heading, level: 1 }),
      ).toBeTruthy();
      expect(
        await screen.findByRole("region", {
          name: "This organization is blocked",
        }),
      ).toBeTruthy();
    });
  }
});

describe("billing errors", () => {
  test("a mutation rejected by billing shows the message and link once and refreshes the status", async () => {
    const { transport, calls } = countingTransport(
      createMockTransport({
        billing: { [MOCK_IDS.acme]: MockBillingState.BlockedLinked },
      }),
    );
    renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
      transport,
      queryClient: createQueryClient(),
    });
    await screen.findByRole("region", { name: "This organization is blocked" });
    await screen.findByText(/ose_91c2/);
    const statusReads = calls.GetBillingStatus ?? 0;
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create token" }));
    });
    const dialog = await screen.findByRole("dialog");
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Create token" }),
      );
    });
    // The alert appears after the mutation settles, including any retry delay.
    const notice = await within(dialog).findByRole(
      "alert",
      {},
      {
        timeout: 3_000,
      },
    );
    expect(notice.textContent).toContain(
      "has no active subscription or no balance",
    );
    expect(
      within(notice)
        .getByRole("link", { name: "https://accounts.delino.io" })
        .getAttribute("href"),
    ).toBe("https://accounts.delino.io");
    expect(within(notice).queryByRole("button", { name: "Try again" })).toBe(
      null,
    );
    await waitFor(() =>
      expect(calls.GetBillingStatus ?? 0).toBeGreaterThan(statusReads),
    );
    expect(calls.CreateEnrollmentToken).toBe(1);
  });
});

describe("billing settings", () => {
  for (const [roleName, userId] of ACME_ROLES) {
    for (const state of BILLING_STATES) {
      test(`the ${roleName} in ${state}`, async () => {
        const { transport, calls } = countingTransport(
          createMockTransport({ userId, billing: { [MOCK_IDS.acme]: state } }),
        );
        renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`, {
          transport,
        });
        await screen.findByRole("heading", { name: "Settings", level: 1 });
        await settle(60);
        const section = screen.queryByRole("region", { name: "Billing" });
        if (roleName === "member") {
          expect(section).toBeNull();
          expect(calls.GetBillingUsage).toBeUndefined();
          return;
        }
        expect(section).not.toBeNull();
        const owner = roleName === "owner";
        if (state === MockBillingState.BlockedUnlinked) {
          // Without a link, the section never asks for the usage.
          expect(calls.GetBillingUsage).toBeUndefined();
          expect(
            within(section!).queryByRole("button", {
              name: "Link a billing account",
            }) !== null,
          ).toBe(owner);
          expect(
            section!.textContent!.includes(
              "The organization owner must link one",
            ),
          ).toBe(!owner);
          return;
        }
        await within(section!).findByRole(
          "table",
          { name: USAGE_TABLE_NAME },
          { timeout: 5_000 },
        );
        // Read the text only now: the values render with the loaded usage.
        const text = section!.textContent!;
        const rows = within(section!)
          .getAllByRole("row")
          .slice(1)
          .map((r) => r.textContent);
        expect(rows).toEqual([
          "Relay egress12.50 GiB1,125 credits",
          "R2 snapshot storage0.986 GiB-months29.59 credits",
          "Class A RPCs1,240 calls5.58 credits",
          "Class B RPCs18,400 calls6.624 credits",
        ]);
        expect(text).toContain("1,166.794 credits");
        if (state === MockBillingState.AllowedLinked) {
          expect(text).toContain("Acme Robotics billing");
          expect(text).toContain("42,517.3 credits");
        } else {
          expect(text).toContain("Research lab credits");
          expect(text).toContain("-1,234.567 credits (debt)");
        }
        expect(
          within(section!).getByRole("link", { name: "accounts.delino.io" }),
        ).toBeTruthy();
        expect(
          within(section!).queryByRole("button", {
            name: "Unlink billing account",
          }) !== null,
        ).toBe(owner);
      });
    }
  }

  async function openLinkDialog() {
    const section = await screen.findByRole("region", { name: "Billing" });
    // Find outside act: a findBy wait inside act logs act warnings.
    const open = await within(section).findByRole("button", {
      name: "Link a billing account",
    });
    await act(async () => {
      fireEvent.click(open);
    });
    await settle(60);
    return screen.findByRole("dialog", { name: "Link a billing account" });
  }

  function renderBillingLink() {
    const queryClient = createQueryClient();
    const options = {
      billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
    };
    const mock = createMockTransport(options);
    const listMethod = BillingService.method.listLinkableBillingAccounts.name;
    const links: string[] = [];
    let listTransport = mock;
    const setAccounts = (
      linkableBillingAccounts: typeof MOCK_BILLING_ACCOUNTS,
    ) => {
      listTransport = createMockTransport({
        ...options,
        linkableBillingAccounts,
      });
    };
    const { transport, calls } = holdMockTransport([listMethod], undefined, {
      ...mock,
      unary(method, ...rest) {
        if (method.name === BillingService.method.linkBillingAccount.name) {
          links.push(
            (rest[3] as unknown as LinkBillingAccountRequest).billingAccountId,
          );
        }
        const source = method.name === listMethod ? listTransport : mock;
        return source.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`, {
      queryClient,
      transport,
    });
    return {
      links,
      listCalls: () => calls[listMethod],
      setAccounts,
      removeAcme: () => setAccounts(MOCK_BILLING_ACCOUNTS.slice(1)),
      refetch: () => {
        void queryClient.refetchQueries({
          type: "active",
          queryKey: createConnectQueryKey({
            schema: BillingService.method.listLinkableBillingAccounts,
            cardinality: undefined,
          }),
        });
      },
      async finishListRequest(index: number, error?: Error) {
        await waitFor(() => expect(calls[listMethod]?.[index]).toBeDefined());
        await act(async () => calls[listMethod]![index]!.settle(error));
      },
    };
  }

  async function submitLinkForm(dialog: HTMLElement) {
    const button = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Link",
    });
    await act(async () => {
      fireEvent.click(button);
      fireEvent.submit(button.form!);
    });
  }

  test.each([200, 201])(
    "discloses the first-page limit only when more billing accounts exist (%i eligible)",
    async (total) => {
      const fixture = renderBillingLink();
      const firstAccount = MOCK_BILLING_ACCOUNTS[0]!;
      fixture.setAccounts(
        Array.from({ length: total }, (_, index) => ({
          ...firstAccount,
          billingAccountId: `00000000-0000-7000-8000-${String(index).padStart(12, "0")}`,
          name: `Billing account ${index + 1}`,
          createTimeUnixMicros:
            firstAccount.createTimeUnixMicros + BigInt(index),
        })),
      );
      const body = within(await openLinkDialog());
      await fixture.finishListRequest(0);

      await body.findByText("Billing account 200 · Owner");
      expect(body.getAllByRole("radio")).toHaveLength(200);
      expect(body.queryByText("Billing account 201 · Owner")).toBeNull();
      expect(
        body.queryByText(
          "Only the first 200 eligible billing accounts are shown.",
        ) !== null,
      ).toBe(total > 200);
      expect(fixture.listCalls()).toEqual([
        expect.objectContaining({
          input: { organizationId: MOCK_IDS.acme, pageSize: 200 },
        }),
      ]);
    },
  );

  test("focuses the first billing account after loading and on cached reopen", async () => {
    const fixture = renderBillingLink();
    const dialog = await openLinkDialog();
    const body = within(dialog);
    expect(body.queryAllByRole("radio")).toHaveLength(0);

    await fixture.finishListRequest(0);
    const first = await body.findByRole("radio", {
      name: /Acme Robotics billing/,
    });
    await waitFor(() => expect(document.activeElement).toBe(first));
    await act(async () =>
      fireEvent.click(
        body.getByRole("radio", { name: /Research lab credits/ }),
      ),
    );
    await act(async () =>
      fireEvent.click(body.getByRole("button", { name: "Cancel" })),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    const reopened = within(await openLinkDialog());
    expect(document.activeElement).toBe(
      reopened.getByRole("radio", {
        name: /Acme Robotics billing/,
        checked: false,
      }),
    );
  });

  test.each(["Cancel", "Link", "Research lab credits"])(
    "preserves focus on %s when the billing account name changes",
    async (name) => {
      const fixture = renderBillingLink();
      const body = within(await openLinkDialog());
      await fixture.finishListRequest(0);
      const acme = await body.findByRole("radio", {
        name: /Acme Robotics billing/,
      });
      await act(async () => fireEvent.click(acme));
      const target =
        name === "Research lab credits"
          ? body.getByRole("radio", { name: /Research lab credits/ })
          : body.getByRole("button", { name });
      await act(async () => target.focus());
      expect(document.activeElement).toBe(target);

      fixture.setAccounts(
        MOCK_BILLING_ACCOUNTS.map((account) =>
          account.billingAccountId === MOCK_IDS.acmeBillingAccount
            ? { ...account, name: "Renamed billing account" }
            : account,
        ),
      );
      fixture.refetch();
      await fixture.finishListRequest(1);

      await body.findByRole("radio", {
        name: /Renamed billing account/,
        checked: true,
      });
      expect(document.activeElement).toBe(target);
    },
  );

  test.each([true, false])(
    "moves focus when the focused billing account disappears (selection retained: %s)",
    async (keepSelection) => {
      const fixture = renderBillingLink();
      const body = within(await openLinkDialog());
      await fixture.finishListRequest(0);
      const acme = await body.findByRole("radio", {
        name: /Acme Robotics billing/,
      });
      const lab = body.getByRole("radio", { name: /Research lab credits/ });
      await act(async () => {
        fireEvent.click(keepSelection ? lab : acme);
        acme.focus();
      });
      expect(document.activeElement).toBe(acme);

      fixture.setAccounts([
        {
          ...MOCK_BILLING_ACCOUNTS[0]!,
          billingAccountId: "0193a000-0000-7000-8000-0000000000e0",
          name: "Replacement account",
        },
        MOCK_BILLING_ACCOUNTS[1]!,
      ]);
      fixture.refetch();
      await fixture.finishListRequest(1);

      const first = await body.findByRole("radio", {
        name: /Replacement account/,
        checked: false,
      });
      expect(
        body.queryByRole("radio", { name: /Acme Robotics billing/ }),
      ).toBeNull();
      expect(lab.getAttribute("aria-checked")).toBe(String(keepSelection));
      await waitFor(() =>
        expect(document.activeElement).toBe(keepSelection ? lab : first),
      );
    },
  );

  test.each([
    [Code.PermissionDenied, "You do not have permission to do this.", null],
    [
      Code.NotFound,
      "This item was not found, or you no longer have access to it.",
      null,
    ],
    [
      Code.Unauthenticated,
      "Your session ended. Sign in again.",
      "Sign in with Delino",
    ],
  ] as const)(
    "blocks a billing link after terminal error %s",
    async (code, message, action) => {
      const fixture = renderBillingLink();
      const dialog = await openLinkDialog();
      const body = within(dialog);
      await fixture.finishListRequest(0);
      const account = await body.findByRole("radio", {
        name: /Acme Robotics billing/,
      });
      await act(async () => fireEvent.click(account));
      expect(account.getAttribute("aria-checked")).toBe("true");

      fixture.refetch();
      await fixture.finishListRequest(
        1,
        new ConnectError("List refresh failed", code),
      );
      expect((await body.findByRole("alert")).textContent).toContain(message);
      expect(body.queryAllByRole("radio")).toHaveLength(0);
      expect(
        body.getByRole<HTMLButtonElement>("button", { name: "Link" }).disabled,
      ).toBe(true);
      if (action === null) {
        expect(body.queryByRole("button", { name: "Try again" })).toBeNull();
      } else {
        expect(body.getByRole("button", { name: action })).toBeTruthy();
      }
      await submitLinkForm(dialog);
      expect(fixture.links).toEqual([]);
    },
  );

  test.each([true, false])(
    "recovers from a billing list error (original account available: %s)",
    async (keepAcme) => {
      const fixture = renderBillingLink();
      const dialog = await openLinkDialog();
      const body = within(dialog);
      await fixture.finishListRequest(0);
      const account = await body.findByRole("radio", {
        name: /Acme Robotics billing/,
      });
      await act(async () => fireEvent.click(account));
      fixture.refetch();
      await fixture.finishListRequest(
        1,
        new ConnectError("List refresh failed", Code.PermissionDenied),
      );
      await body.findByRole("alert");
      expect(body.queryByRole("button", { name: "Try again" })).toBeNull();

      // The dialog offers no retry; a later refetch of the list recovers it.
      if (!keepAcme) fixture.removeAcme();
      fixture.refetch();
      await fixture.finishListRequest(2);
      const lab = await body.findByRole("radio", {
        name: /Research lab credits/,
      });
      expect(body.queryByRole("alert")).toBeNull();
      const acme = body.queryByRole("radio", { name: /Acme Robotics billing/ });
      if (keepAcme) {
        expect(acme?.getAttribute("aria-checked")).toBe("true");
      } else {
        expect(acme).toBeNull();
        expect(lab.getAttribute("aria-checked")).toBe("false");
        await act(async () => fireEvent.submit(lab.closest("form")!));
        expect(await body.findByText("Choose a billing account.")).toBeTruthy();
        expect(fixture.links).toEqual([]);
        await act(async () => fireEvent.click(lab));
      }
      await act(async () =>
        fireEvent.click(body.getByRole("button", { name: "Link" })),
      );
      expect(fixture.links).toEqual([
        keepAcme ? MOCK_IDS.acmeBillingAccount : MOCK_IDS.labBillingAccount,
      ]);
    },
  );

  test("links the visible selection after a transient billing list error", async () => {
    const fixture = renderBillingLink();
    const body = within(await openLinkDialog());
    await fixture.finishListRequest(0);
    const account = await body.findByRole("radio", {
      name: /Acme Robotics billing/,
    });
    await act(async () => fireEvent.click(account));
    fixture.refetch();
    await fixture.finishListRequest(
      1,
      new ConnectError("List refresh failed", Code.Internal),
    );

    expect((await body.findByRole("alert")).textContent).toContain(
      "The last refresh failed",
    );
    expect(account.getAttribute("aria-checked")).toBe("true");
    await act(async () =>
      fireEvent.click(body.getByRole("button", { name: "Link" })),
    );
    expect(fixture.links).toEqual([MOCK_IDS.acmeBillingAccount]);
  });

  test("blocks a billing link during loading and on the first list failure", async () => {
    const fixture = renderBillingLink();
    const dialog = await openLinkDialog();
    const body = within(dialog);
    expect(
      body.getByRole<HTMLButtonElement>("button", { name: "Link" }).disabled,
    ).toBe(true);
    await submitLinkForm(dialog);

    await fixture.finishListRequest(
      0,
      new ConnectError("List failed", Code.Internal),
    );
    await body.findByRole("alert");
    expect(
      body.getByRole<HTMLButtonElement>("button", { name: "Link" }).disabled,
    ).toBe(true);
    await submitLinkForm(dialog);
    expect(fixture.links).toEqual([]);
  });

  test("the owner links a billing account and the block ends", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`, {
      transport: createMockTransport({
        billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
      }),
    });
    await screen.findByRole("region", { name: "This organization is blocked" });
    const dialog = await openLinkDialog();
    const first = within(dialog).getByRole("radio", {
      name: /Acme Robotics billing · Owner/,
    });
    expect(document.activeElement).toBe(first);
    expect(
      within(dialog).getByRole("radio", {
        name: /Research lab credits · Admin/,
      }),
    ).toBeTruthy();
    await act(async () => {
      fireEvent.click(first);
    });
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Link" }));
    });
    await settle(100);
    expect(screen.queryByRole("dialog")).toBeNull();
    const section = screen.getByRole("region", { name: "Billing" });
    expect(
      (await within(section).findByText("Acme Robotics billing")).textContent,
    ).toBe("Acme Robotics billing");
    await settle(60);
    expect(
      screen.queryByRole("region", { name: /This organization is/ }),
    ).toBeNull();
  });

  test("Escape closes the link dialog", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`, {
      transport: createMockTransport({
        billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
      }),
    });
    const dialog = await openLinkDialog();
    await within(dialog).findAllByRole("radio");
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  test("explains where to create a billing account when none can be linked", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`, {
      transport: createMockTransport({
        billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
        linkableBillingAccounts: [],
      }),
    });
    const dialog = await openLinkDialog();
    await within(dialog).findByText(/not an owner or admin of any billing/);
    expect(
      within(dialog)
        .getByRole("link", { name: "accounts.delino.io" })
        .getAttribute("href"),
    ).toBe("https://accounts.delino.io");
    expect(
      (
        within(dialog).getByRole("button", {
          name: "Link",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
  });

  test("the owner unlinks after a confirmation and the organization is blocked at once", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`);
    const section = await screen.findByRole("region", { name: "Billing" });
    const unlink = await within(section).findByRole("button", {
      name: "Unlink billing account",
    });
    await act(async () => {
      fireEvent.click(unlink);
    });
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain("will be blocked immediately");
    const buttons = within(dialog).getAllByRole("button");
    expect(buttons[0].textContent).toBe("Cancel");
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: "Unlink billing account" }),
      );
    });
    await settle(100);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(
      await screen.findByRole("region", {
        name: "This organization is blocked",
      }),
    ).toBeTruthy();
    expect(
      await within(section).findByRole("button", {
        name: "Link a billing account",
      }),
    ).toBeTruthy();
  });

  test("the ownership transfer confirmation says that it removes the billing link", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=danger`);
    await screen.findByRole("combobox", { name: "New owner" });
    await settle(60);
    await act(async () => {
      fireEvent.click(screen.getByRole("combobox", { name: "New owner" }));
    });
    const option = await screen.findByRole("option", { name: "Jun Park" });
    await act(async () => {
      fireEvent.click(option);
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Transfer" }));
    });
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain("unlinks the billing account");
  });
});

describe("leaving and deleting an organization", () => {
  const NOT_FOUND_NOTICE =
    "This item was not found, or you no longer have access to it.";

  /**
   * A transport with the latency of a real control plane: ListOrganizations
   * answers slowly, so a refetch of it is still running when the others
   * have settled.
   */
  function slowTransport(fail: string[] = [], userId?: string) {
    const mock = createMockTransport({ userId });
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        await new Promise((resolve) =>
          setTimeout(resolve, method.name === "ListOrganizations" ? 80 : 20),
        );
        if (fail.includes(method.name)) {
          throw new ConnectError("the request failed", Code.Unavailable);
        }
        return mock.unary(method, ...rest);
      },
    };
    return transport;
  }

  /** Records whether the not-found notice was ever in the document. */
  function watchNotice() {
    const seen = { notice: false };
    const check = () => {
      if (document.body.textContent?.includes(NOT_FOUND_NOTICE)) {
        seen.notice = true;
      }
    };
    const observer = new MutationObserver(check);
    observer.observe(document.body, {
      childList: true,
      subtree: true,
      characterData: true,
    });
    return { seen, stop: () => observer.disconnect() };
  }

  const confirmIn = async (label: string) => {
    const dialog = await screen.findByRole("alertdialog");
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: label }));
    });
    return dialog;
  };

  test.each([Role.MEMBER, Role.ADMIN])(
    "dismisses Leave when the caller with role %s becomes the owner",
    async (initialRole) => {
      const organizationId = MOCK_IDS.northwind;
      const path = `/orgs/${organizationId}/members`;
      const mock = createMockTransport();
      const queryClient = createQueryClient();
      let callerRole = initialRole;
      const removals: Pick<RemoveMemberRequest, "organizationId" | "userId">[] =
        [];
      const refreshPaths: string[] = [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (method.name === "RemoveMember") {
            const { organizationId, userId } = args[3] as RemoveMemberRequest;
            removals.push({ organizationId, userId });
          }
          if (method.name === "ListOrganizations" && removals.length > 0) {
            refreshPaths.push(window.location.pathname);
          }
          const response = await mock.unary(method, ...args);
          if (method.name !== "GetOrganization") return response;
          const { organization } = response.message as GetOrganizationResponse;
          if (organization?.organizationId !== organizationId) return response;
          return {
            ...response,
            message: {
              ...response.message,
              organization: { ...organization, callerRole },
            },
          };
        },
      };
      const refetchRole = async (role: Role) => {
        callerRole = role;
        await act(async () => {
          await queryClient.refetchQueries({
            queryKey: createConnectQueryKey({
              schema: OrganizationService.method.getOrganization,
              input: { organizationId },
              cardinality: "finite",
            }),
          });
        });
      };

      renderConsole(path, { transport, queryClient });
      const leave = { name: "Leave organization" };
      await act(async () => {
        fireEvent.click(await screen.findByRole("button", leave));
      });
      await screen.findByRole("alertdialog", {
        name: "Leave this organization?",
      });

      await refetchRole(Role.OWNER);
      await within(document.querySelector(".sidenav-org")!).findByText("Owner");
      await waitFor(() => {
        expect(
          screen.queryByRole("alertdialog", {
            name: "Leave this organization?",
          }),
        ).toBeNull();
        expect(screen.queryByRole("button", leave)).toBeNull();
      });
      expect(
        screen.getByRole("heading", { name: "Members", level: 1 }),
      ).toBeTruthy();
      expect(window.location.pathname).toBe(path);
      expect(removals).toEqual([]);

      await refetchRole(Role.ADMIN);
      const opener = await screen.findByRole("button", leave);
      expect(
        screen.queryByRole("alertdialog", { name: "Leave this organization?" }),
      ).toBeNull();
      await act(async () => fireEvent.click(opener));
      await confirmIn("Leave organization");

      await waitFor(() => expect(refreshPaths).toContain("/"));
      expect(refreshPaths.every((refreshPath) => refreshPath === "/")).toBe(
        true,
      );
      expect(window.location.pathname).toBe("/");
      expect(removals).toEqual([{ organizationId, userId: MOCK_USER }]);
    },
  );

  test.each([
    {
      scenario: "leaving as a member",
      path: `/orgs/${MOCK_IDS.northwind}/members`,
      action: "Leave organization",
      removedLink: { name: /Northwind Labs/ },
      survivingLink: { name: /Acme Robotics/ },
    },
    {
      scenario: "deleting as the owner",
      path: `/orgs/${MOCK_IDS.acme}/settings?tab=danger`,
      action: "Delete organization",
      removedLink: { name: /Acme Robotics/ },
      survivingLink: { name: /Northwind Labs/ },
    },
  ])(
    "$scenario never shows the not-found notice and ends at /",
    async ({ path, action, removedLink, survivingLink }) => {
      const listMethod = OrganizationService.method.listOrganizations;
      const queryKey = createConnectQueryKey({
        schema: listMethod,
        cardinality: "infinite",
      });
      const queryClient = createQueryClient();
      let holdList = true;
      const { transport, calls } = holdMockTransport(
        [listMethod.name],
        () => holdList,
      );
      const releaseList = () =>
        act(async () => {
          holdList = false;
          for (const call of calls.ListOrganizations ?? []) call.settle();
        });
      const watcher = watchNotice();

      try {
        renderConsole(path, { transport, queryClient });
        await waitFor(() => expect(calls.ListOrganizations).toHaveLength(1));
        await act(async () => calls.ListOrganizations[0]!.settle());
        await waitFor(() => {
          const cachedList = queryClient
            .getQueryCache()
            .find<InfiniteData<ListOrganizationsResponse>>({
              queryKey,
              exact: false,
            })?.state.data;
          expect(
            cachedList?.pages.flatMap((page) =>
              page.organizations.map(
                (organization) => organization.organizationId,
              ),
            ),
          ).toEqual(
            expect.arrayContaining([MOCK_IDS.acme, MOCK_IDS.northwind]),
          );
        });

        const opener = await screen.findByRole("button", { name: action });
        await act(async () => fireEvent.click(opener));
        expect(calls.ListOrganizations).toHaveLength(1);
        await confirmIn(action);

        const listRole = { name: "Your organizations" };
        // The route change can cancel and restart the refresh. Keep all
        // follow-up calls held until the destination renders the cached list.
        await waitFor(() => {
          expect(calls.ListOrganizations.length).toBeGreaterThan(1);
          expect(window.location.pathname).toBe("/");
          const list = within(screen.getByRole("list", listRole));
          expect(list.getByRole("link", removedLink)).toBeTruthy();
        });
        await releaseList();

        await waitFor(() => {
          const list = within(screen.getByRole("list", listRole));
          expect(list.getByRole("link", survivingLink)).toBeTruthy();
          expect(list.queryByRole("link", removedLink)).toBeNull();
        });
        expect(watcher.seen.notice).toBe(false);
      } finally {
        watcher.stop();
        await releaseList();
      }
    },
  );

  test("leaving as an admin never shows the not-found notice and ends at /", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/members`, {
      transport: slowTransport([], "user-admin-jun"),
      userId: "user-admin-jun",
      queryClient: createQueryClient(),
    });
    const watcher = watchNotice();
    try {
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("button", { name: "Leave organization" }),
        );
      });
      await confirmIn("Leave organization");
      await settle(400);
    } finally {
      watcher.stop();
    }
    expect(watcher.seen.notice).toBe(false);
    expect(window.location.pathname).toBe("/");
  });

  test("a failed leave shows the error in the dialog and keeps the path", async () => {
    const path = `/orgs/${MOCK_IDS.northwind}/members`;
    renderConsole(path, {
      transport: slowTransport(["RemoveMember"]),
      queryClient: createQueryClient(),
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Leave organization" }),
      );
    });
    const dialog = await confirmIn("Leave organization");
    await settle(200);
    expect(dialog.querySelector(".notice-error")).not.toBeNull();
    expect(window.location.pathname).toBe(path);
  });

  test("a failed delete shows the error in the dialog and keeps the path", async () => {
    const path = `/orgs/${MOCK_IDS.acme}/settings?tab=danger`;
    renderConsole(path, {
      transport: slowTransport(["DeleteOrganization"]),
      queryClient: createQueryClient(),
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Delete organization" }),
      );
    });
    const dialog = await confirmIn("Delete organization");
    await settle(200);
    expect(dialog.querySelector(".notice-error")).not.toBeNull();
    expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.acme}/settings`);
  });

  test("removing another member refreshes the members list", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/members`, {
      transport: slowTransport(),
      queryClient: createQueryClient(),
    });
    const row = (await screen.findByText("user-member-ada")).closest("li")!;
    await act(async () => {
      fireEvent.click(within(row).getByRole("button", { name: /^Remove/ }));
    });
    await confirmIn("Remove member");
    await settle(300);
    expect(screen.queryByText("user-member-ada")).toBeNull();
    expect(screen.getByText("Jun Park")).toBeTruthy();
    expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.acme}/members`);
  });
});

describe("ended session", () => {
  /** A transport that fails one method with the given code. */
  function failing(methodName: string, code: Code): Transport {
    const mock = createMockTransport();
    return {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === methodName) {
          throw new ConnectError("x", code);
        }
        return mock.unary(method, ...rest);
      },
    };
  }

  test("offers sign-in instead of Try again when listing organizations fails with unauthenticated", async () => {
    const { signIns } = renderConsole("/", {
      transport: failing("ListOrganizations", Code.Unauthenticated),
    });
    expect(
      await screen.findByText("Your session ended. Sign in again."),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Sign in with Delino" }),
      );
    });
    expect(signIns).toHaveLength(1);
  });

  test("offers sign-in instead of Try again when loading an organization fails with unauthenticated", async () => {
    const { signIns } = renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: failing("GetOrganization", Code.Unauthenticated),
    });
    expect(
      await screen.findByText("Your session ended. Sign in again."),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Sign in with Delino" }),
      );
    });
    expect(signIns).toHaveLength(1);
  });

  test("shows an alert and keeps the sign-in button usable when the sign-in did not start", async () => {
    const { signIns } = renderConsole("/", {
      transport: failing("ListOrganizations", Code.Unauthenticated),
      signInFailed: true,
    });
    expect(
      await screen.findByText(
        "Sign-in did not start. Check your connection and try again.",
      ),
    ).toBeTruthy();
    const signIn = screen.getByRole("button", {
      name: "Sign in with Delino",
    }) as HTMLButtonElement;
    expect(signIn.disabled).toBe(false);
    await act(async () => {
      fireEvent.click(signIn);
    });
    expect(signIns).toHaveLength(1);
  });

  test("keeps the invitation secret for a retry after the sign-in did not start", async () => {
    const { signIns } = renderConsole(
      `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
      {
        transport: failing("AcceptInvitation", Code.Unauthenticated),
        signInFailed: true,
      },
    );
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
    });
    await settle(60);
    expect(
      (
        await screen.findByText(
          "Sign-in did not start. Check your connection and try again.",
        )
      ).getAttribute("role"),
    ).toBe("alert");
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Sign in with Delino" }),
      );
    });
    expect(signIns).toHaveLength(1);
    expect(pendingInvitation.read()).toBe(MOCK_INVITATION_SECRET);
  });

  test("keeps Try again and offers no sign-in when the failure is unavailable", async () => {
    renderConsole("/", {
      transport: failing("ListOrganizations", Code.Unavailable),
    });
    expect(
      await screen.findByRole("button", { name: "Try again" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Sign in with Delino" }),
    ).toBeNull();
  });

  test("keeps the invitation secret across the sign-in after the accept request fails with unauthenticated", async () => {
    const { signIns } = renderConsole(
      `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
      { transport: failing("AcceptInvitation", Code.Unauthenticated) },
    );
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
    });
    await settle(60);
    expect(
      await screen.findByText("Your session ended. Sign in again."),
    ).toBeTruthy();
    // The accept handler deleted the stored copy.
    expect(pendingInvitation.read()).toBeUndefined();
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Sign in with Delino" }),
      );
    });
    expect(signIns).toHaveLength(1);
    expect(pendingInvitation.read()).toBe(MOCK_INVITATION_SECRET);
  });
});

describe("a failed refetch of loaded data", () => {
  const REFRESH_NOTICE = /The last refresh failed/;

  /** A transport that fails the listed methods with `code` while `failing.code` is set. */
  function switchable() {
    const mock = createMockTransport();
    const state: { code: Code | undefined; methods: string[] } = {
      code: undefined,
      methods: [],
    };
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (state.code !== undefined && state.methods.includes(method.name)) {
          throw new ConnectError("the request failed", state.code);
        }
        return mock.unary(method, ...rest);
      },
    };
    return { transport, state };
  }

  function newQueryClient() {
    return new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    });
  }

  const refetchAll = async (queryClient: QueryClient) => {
    await act(async () => {
      await queryClient.refetchQueries();
    });
    await settle(60);
  };

  test.each([
    new ConnectError("the request failed", Code.Unavailable),
    new TypeError("Failed to fetch"),
  ])(
    "keeps loaded organizations and retries a transient refresh error: %s",
    async (error) => {
      const { transport, calls } = holdMockTransport(["ListOrganizations"]);
      const queryClient = newQueryClient();
      renderConsole("/", { transport, queryClient });
      await waitFor(() => expect(calls.ListOrganizations).toHaveLength(1));
      await act(async () => calls.ListOrganizations![0]!.settle());
      const list = await screen.findByRole("list", {
        name: "Your organizations",
      });

      const refetch = queryClient.refetchQueries();
      await waitFor(() => expect(calls.ListOrganizations).toHaveLength(2));
      await act(async () => {
        calls.ListOrganizations![1]!.settle(error);
        await refetch;
      });

      const notice = await screen.findByText(REFRESH_NOTICE);
      expect(
        notice.compareDocumentPosition(list) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
      expect(
        within(list).getByRole("link", { name: /Acme Robotics/ }),
      ).toBeTruthy();
      expect(
        within(list).getByRole("link", { name: /Northwind Labs/ }),
      ).toBeTruthy();

      const retry = screen.getByRole<HTMLButtonElement>("button", {
        name: "Try again",
      });
      expect(retry.disabled).toBe(false);
      await act(async () => fireEvent.click(retry));
      await waitFor(() => expect(retry.disabled).toBe(true));
      expect(calls.ListOrganizations).toHaveLength(3);
      expect(screen.getByRole("list", { name: "Your organizations" })).toBe(
        list,
      );

      await act(async () => calls.ListOrganizations![2]!.settle());
      await waitFor(() =>
        expect(screen.queryByText(REFRESH_NOTICE)).toBeNull(),
      );
      expect(screen.getByRole("list", { name: "Your organizations" })).toBe(
        list,
      );
    },
  );

  test.each([
    [
      Code.NotFound,
      "This item was not found, or you no longer have access to it.",
    ],
    [Code.PermissionDenied, "You do not have permission to do this."],
    [Code.Unauthenticated, "Your session ended. Sign in again."],
  ] as const)(
    "replaces the loaded organization list on terminal error %s",
    async (code, message) => {
      const { transport, state } = switchable();
      const queryClient = newQueryClient();
      renderConsole("/", { transport, queryClient });
      await screen.findByRole("list", { name: "Your organizations" });

      state.code = code;
      state.methods = ["ListOrganizations"];
      await refetchAll(queryClient);

      expect(await screen.findByText(message)).toBeTruthy();
      expect(
        screen.queryByRole("list", { name: "Your organizations" }),
      ).toBeNull();
      expect(screen.queryByText(REFRESH_NOTICE)).toBeNull();
      if (code === Code.Unauthenticated) {
        expect(
          screen.getByRole("button", { name: "Sign in with Delino" }),
        ).toBeTruthy();
      }
    },
  );

  test.each([
    [Code.NotFound, false],
    [Code.PermissionDenied, false],
    [Code.Unauthenticated, false],
    [Code.Unavailable, true],
  ] as const)(
    "updates the open organization switcher after a full refresh error %s",
    async (code, keepsChoices) => {
      const mock = createMockTransport();
      const organizationMethod = OrganizationService.method.listOrganizations;
      const { transport, queryClient, refetch, failedTokens, seen } =
        fullListRefresh(organizationMethod, mock);
      const path = `/orgs/${MOCK_IDS.acme}/sandboxes`;
      renderConsole(path, { transport, queryClient });

      const switcher = await screen.findByRole("combobox", {
        name: "Organization",
      });
      await act(async () => fireEvent.click(switcher));
      expect(
        screen.getByRole("option", { name: "Acme Robotics" }),
      ).toBeTruthy();
      expect(
        screen.getByRole("option", { name: "Northwind Labs" }),
      ).toBeTruthy();
      const heading = await screen.findByRole("heading", { name: "Sandboxes" });
      const organizationReads = seen.GetOrganization;

      await refetch(code);
      expect(failedTokens).toEqual(keepsChoices ? ["", "", ""] : [""]);
      await waitFor(() =>
        expect(screen.queryByRole("combobox", { name: "Organization" })).toBe(
          keepsChoices ? switcher : null,
        ),
      );
      const options = screen.queryAllByRole("option");
      expect(options.map((option) => option.textContent)).toEqual(
        keepsChoices ? ["Acme Robotics", "Northwind Labs"] : [],
      );
      expect(screen.getByRole("link", { name: "OwnSand" })).toBeTruthy();
      expect(
        screen.getByRole("link", { name: "Account settings" }),
      ).toBeTruthy();
      expect(screen.getByRole("button", { name: "Sign out" })).toBeTruthy();
      expect(screen.getByRole("heading", { name: "Sandboxes" })).toBe(heading);
      expect(window.location.pathname).toBe(path);
      expect(seen.GetOrganization).toBe(organizationReads);

      await createClient(OrganizationService, mock).createOrganization({
        name: "Fabrikam",
      });
      await refetch();
      if (!keepsChoices) {
        await act(async () =>
          fireEvent.click(
            await screen.findByRole("combobox", { name: "Organization" }),
          ),
        );
      }
      expect(
        await screen.findByRole("option", { name: "Fabrikam" }),
      ).toBeTruthy();
      expect(screen.getAllByRole("option")).toHaveLength(3);
    },
  );

  test("shows a full error when the first organization request fails", async () => {
    const { transport, state } = switchable();
    state.code = Code.Unavailable;
    state.methods = ["ListOrganizations"];
    renderConsole("/", { transport });

    expect(
      await screen.findByText(
        "OwnSand is not available right now. Try again in a moment.",
      ),
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
    expect(
      screen.queryByRole("list", { name: "Your organizations" }),
    ).toBeNull();
    expect(screen.queryByText(REFRESH_NOTICE)).toBeNull();
  });

  test("keeps the page, the navigation and an open dialog with its typed value, and clears the notice on the next success", async () => {
    const { transport, state } = switchable();
    const queryClient = newQueryClient();
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, {
      transport,
      queryClient,
    });
    const key = await screen.findByText(/ci-runner/);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
    });
    await settle(60);
    const dialog = screen.getByRole("dialog");
    const input = within(dialog).getByRole<HTMLInputElement>("textbox", {
      name: "Name",
    });
    await act(async () => {
      fireEvent.input(input, { target: { value: "deploy-bot" } });
    });
    const nav = document.querySelector(".sidenav");
    expect(nav).not.toBeNull();

    state.code = Code.Unavailable;
    state.methods = ["GetOrganization", "ListApiKeys", "GetBillingStatus"];
    await refetchAll(queryClient);

    // The page, the sidenav, the dialog and the typed value stay mounted.
    expect((await screen.findAllByText(REFRESH_NOTICE)).length).toBeGreaterThan(
      0,
    );
    expect(document.querySelector(".sidenav")).toBe(nav);
    expect(screen.getByText(/ci-runner/)).toBe(key);
    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(screen.getByRole("textbox", { name: "Name" })).toBe(input);
    expect(input.value).toBe("deploy-bot");

    state.code = undefined;
    await refetchAll(queryClient);
    expect(screen.queryByText(REFRESH_NOTICE)).toBeNull();
    expect(document.querySelector(".sidenav")).toBe(nav);
    expect(screen.getByText(/ci-runner/)).toBe(key);
    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(screen.getByRole("textbox", { name: "Name" })).toBe(input);
    expect(input.value).toBe("deploy-bot");
  });

  test("Try again in the API keys refresh notice requests the list again", async () => {
    const method = ApiKeyService.method.listApiKeys;
    const { transport, calls } = holdMockTransport([method.name]);
    const queryClient = new QueryClient({
      defaultOptions: {
        // Keep the loaded page fresh across focus, reconnect and mount.
        queries: { retry: false, staleTime: Infinity, refetchInterval: false },
      },
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, {
      transport,
      queryClient,
    });
    await waitFor(() => expect(calls[method.name]).toHaveLength(1));
    const keyRequests = calls[method.name]!;
    await act(async () => keyRequests[0]!.settle());
    await screen.findByText(/ci-runner/);

    const refetch = queryClient.refetchQueries({
      queryKey: createConnectQueryKey({
        schema: method,
        cardinality: "infinite",
      }),
    });
    await waitFor(() => expect(keyRequests).toHaveLength(2));
    await act(async () => {
      keyRequests[1]!.settle(
        new ConnectError("the refresh failed", Code.Unavailable),
      );
      await refetch;
    });

    const main = within(screen.getByRole("main"));
    const notice = await main.findByRole("alert");
    expect(within(notice).getByText(REFRESH_NOTICE)).toBeTruthy();
    const retry = within(notice).getByRole<HTMLButtonElement>("button", {
      name: "Try again",
    });
    expect(retry.disabled).toBe(false);

    const requestsBeforeRetry = keyRequests.length;
    await act(async () => fireEvent.click(retry));
    await waitFor(() =>
      expect(keyRequests).toHaveLength(requestsBeforeRetry + 1),
    );
    expect(notice.isConnected).toBe(true);

    await act(async () => keyRequests[requestsBeforeRetry]!.settle());
    await waitFor(() => expect(main.queryByText(REFRESH_NOTICE)).toBeNull());
    expect(notice.isConnected).toBe(false);
  });

  // Each entry names content that exists only while its own query holds data,
  // so a leftover match after `not_found` means stale data stayed on screen.
  // The locators are scoped to the main region: the navigation and the page
  // chrome also contain words such as "Sandbox" and "Billing" and would match
  // whether or not the query's content was replaced.
  const roleName =
    (role: "button" | "link", name: string) =>
    (main: ReturnType<typeof within>) =>
      main.queryAllByRole(role, { name });
  // The snapshot and member rows sit in a named list; other parts of those
  // pages (for example the snapshot templates) come from other queries.
  const inList =
    (listName: string, text: string) => (main: ReturnType<typeof within>) => {
      const list = main.queryByRole("list", { name: listName });
      return list ? within(list).queryAllByText(text) : [];
    };
  const pages = [
    {
      name: "sandboxes",
      path: "sandboxes",
      method: "ListSandboxes",
      locate: (main: ReturnType<typeof within>) =>
        main.queryAllByText(shortIdText(MOCK_IDS.runningSandbox)),
    },
    {
      name: "sandbox",
      path: `sandboxes/${MOCK_IDS.runningSandbox}`,
      method: "GetSandbox",
      // The sandbox ID in the page header and the running sandbox's action.
      locate: (main: ReturnType<typeof within>) => [
        ...main.queryAllByText(shortIdText(MOCK_IDS.runningSandbox)),
        ...main.queryAllByRole("button", { name: "Pause" }),
      ],
    },
    {
      name: "snapshots",
      path: "snapshots",
      method: "ListSnapshots",
      locate: inList("Snapshots", shortIdText(MOCK_IDS.snapshot)),
    },
    {
      name: "devices",
      path: "devices",
      method: "ListDevices",
      locate: roleName("link", "build-box-1"),
    },
    {
      name: "device",
      path: `devices/${MOCK_IDS.buildBox}`,
      method: "GetDevice",
      locate: roleName("button", "Save limits"),
    },
    {
      name: "members",
      path: "members",
      method: "ListMembers",
      locate: inList("Members", "Jun Park"),
    },
    {
      name: "enrollment tokens",
      path: "enrollment-tokens",
      method: "ListEnrollmentTokens",
      // The seeded token row; the page's "Create token" button lives outside
      // the query boundary and stays on screen.
      locate: (main: ReturnType<typeof within>) =>
        main.queryAllByText(/ose_91c2/),
    },
    {
      name: "settings",
      path: "settings",
      method: "GetAgentVersionPolicy",
      locate: roleName("button", "Save policy"),
    },
    {
      name: "billing section",
      path: "settings?tab=billing",
      method: "GetBillingStatus",
      // Shown only for the owner of a linked billing account.
      locate: roleName("button", "Unlink billing account"),
    },
  ];

  for (const page of pages) {
    test(`keeps the ${page.name} page for a transient failure and replaces it for not_found`, async () => {
      const { transport, state } = switchable();
      const queryClient = newQueryClient();
      renderConsole(`/orgs/${MOCK_IDS.acme}/${page.path}`, {
        transport,
        queryClient,
      });
      const queryPageContent = () =>
        page.locate(within(screen.getByRole("main")));
      await waitFor(() => expect(queryPageContent().length).toBeGreaterThan(0));
      await settle(60);

      state.code = Code.Unavailable;
      state.methods = [page.method];
      await refetchAll(queryClient);
      expect(
        (await screen.findAllByText(REFRESH_NOTICE)).length,
      ).toBeGreaterThan(0);
      expect(queryPageContent().length).toBeGreaterThan(0);
      expect(
        screen.getByRole("navigation", { name: "Organization" }),
      ).toBeTruthy();

      // A terminal error replaces the content, with no stale data left.
      state.code = Code.NotFound;
      await refetchAll(queryClient);
      expect(
        (
          await screen.findAllByText(
            "This item was not found, or you no longer have access to it.",
          )
        ).length,
      ).toBeGreaterThan(0);
      expect(screen.queryByText(REFRESH_NOTICE)).toBeNull();
      expect(queryPageContent()).toHaveLength(0);
    });
  }

  test("hides shared organization keys if the directory refresh fails", async () => {
    const { transport, state } = switchable();
    const queryClient = newQueryClient();
    renderConsole("/orgs/studio/ownsand/api-keys", {
      mount: {
        organizationPath: "/orgs/studio",
        organizationId: MOCK_IDS.acme,
      },
      transport,
      queryClient,
    });
    await screen.findByText(/ci-runner/);
    expect(screen.queryByRole("link", { name: "Members" })).toBeNull();
    state.code = Code.Unavailable;
    state.methods = ["GetOrganization"];
    await refetchAll(queryClient);
    await screen.findByRole("button", { name: "Try again" });
    expect(screen.queryByText(/ci-runner/)).toBeNull();
  });

  test("replaces the whole layout when the organization fails with a terminal error after loading", async () => {
    for (const code of [
      Code.NotFound,
      Code.PermissionDenied,
      Code.Unauthenticated,
    ]) {
      cleanup();
      const { transport, state } = switchable();
      const queryClient = newQueryClient();
      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, {
        transport,
        queryClient,
      });
      await screen.findByText(/ci-runner/);
      state.code = code;
      state.methods = ["GetOrganization"];
      await refetchAll(queryClient);
      expect(
        screen.queryByRole("navigation", { name: "Organization" }),
      ).toBeNull();
      expect(screen.queryByText(/ci-runner/)).toBeNull();
      expect(screen.queryByText(REFRESH_NOTICE)).toBeNull();
      expect(
        (await screen.findAllByRole("alert")).some((el) =>
          el.className.includes("notice"),
        ),
      ).toBe(true);
    }
  });

  test("shows the full error, without the page, when the first load fails", async () => {
    const { transport, state } = switchable();
    state.code = Code.Unavailable;
    state.methods = ["GetOrganization"];
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    expect(
      await screen.findByText(
        "OwnSand is not available right now. Try again in a moment.",
      ),
    ).toBeTruthy();
    expect(
      screen.queryByRole("navigation", { name: "Organization" }),
    ).toBeNull();
    expect(screen.queryByText(REFRESH_NOTICE)).toBeNull();
  });

  test("shows the full list error, without a stale list, when the first list load fails", async () => {
    const { transport, state } = switchable();
    state.code = Code.Unavailable;
    state.methods = ["ListApiKeys"];
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    expect(
      await screen.findByText(
        "OwnSand is not available right now. Try again in a moment.",
      ),
    ).toBeTruthy();
    expect(
      screen.getByRole("navigation", { name: "Organization" }),
    ).toBeTruthy();
    expect(screen.queryByText(REFRESH_NOTICE)).toBeNull();
    expect(screen.queryByText(/ci-runner/)).toBeNull();
  });
});

describe("enrollment token expiry", () => {
  afterEach(() => {
    rs.useRealTimers();
  });

  test("a refreshed list shows an expired token as Expired without a Revoke button", async () => {
    const t0 = Date.UTC(2026, 0, 1, 12, 0, 0);
    // Only Date is faked: the page and its queries keep real timers. The UI
    // offers whole-hour lifetimes, so the test creates a one-second token
    // through the same transport and moves the clock past it.
    rs.useFakeTimers({ toFake: ["Date"] });
    rs.setSystemTime(t0);
    const transport = createMockTransport();
    const { token } = await createClient(
      DeviceService,
      transport,
    ).createEnrollmentToken({
      organizationId: MOCK_IDS.acme,
      ttl: { seconds: 1n },
    });
    const rowOf = async () =>
      within(await screen.findByRole("list", { name: "Enrollment tokens" }))
        .getAllByRole("listitem")
        .find((row) => row.textContent?.includes(token!.tokenPrefix));

    renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
    const pending = await rowOf();
    expect(pending?.textContent).toContain("Not used");
    expect(
      within(pending as HTMLElement).getByRole("button", {
        name: /^Revoke/,
      }),
    ).toBeTruthy();

    cleanup();
    rs.setSystemTime(t0 + 2000);
    renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
    const expired = (await rowOf()) as HTMLElement;
    expect(expired.textContent).toContain("Expired");
    expect(within(expired).queryByRole("button", { name: /^Revoke/ })).toBe(
      null,
    );
  });

  test("renders the supported ownsand-agent enroll command without --org", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`);
    const howto = await screen.findByRole("region", {
      name: "How to enroll a device",
    });
    const code = howto.querySelector("code");
    expect(code?.textContent).toBe("ownsand-agent enroll");
    expect(code?.textContent).not.toContain("--org");
  });

  test("switches Settings to Billing & Usage when clicking the billing banner link while already on Settings", async () => {
    const transport = createMockTransport({
      billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings`, { transport });
    await screen.findByRole("region", { name: "Agent version policy" });
    const bannerLink = await screen.findByRole("link", {
      name: "Link a billing account",
    });

    fireEvent.click(bannerLink);
    await screen.findByRole("region", { name: "Billing" });
    expect(window.location.search).toBe("?tab=billing");

    // Switching back to General updates the URL so a second click on the
    // banner link also reopens Billing & Usage.
    fireEvent.click(screen.getByRole("radio", { name: "General & Policy" }));
    await screen.findByRole("region", { name: "Agent version policy" });
    expect(window.location.search).toBe("");

    fireEvent.click(bannerLink);
    await screen.findByRole("region", { name: "Billing" });
    expect(window.location.search).toBe("?tab=billing");
  });

  test("synchronizes the Snapshots view with sidebar navigation and segmented control clicks", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots?tab=templates`);
    await screen.findByRole("list", { name: "Templates" });
    expect(window.location.search).toBe("?tab=templates");

    // Clicking the sidebar Snapshots link clears the query and switches back
    // to Snapshots even though SnapshotsPage stays mounted.
    const sidebarLink = screen.getByRole("link", { name: "Snapshots" });
    fireEvent.click(sidebarLink);
    await screen.findByRole("list", { name: "Snapshots" });
    expect(window.location.search).toBe("");

    // Switching via the segmented control keeps the query string in sync.
    fireEvent.click(screen.getByRole("radio", { name: /^Templates \(/ }));
    await screen.findByRole("list", { name: "Templates" });
    expect(window.location.search).toBe("?tab=templates");

    fireEvent.click(screen.getByRole("radio", { name: /^Snapshots \(/ }));
    await screen.findByRole("list", { name: "Snapshots" });
    expect(window.location.search).toBe("");
  });
});

describe("browser enrollment", () => {
  test("explains remote approval on the token page and links to setup in the same organization", async () => {
    renderConsole("/orgs/acme/ownsand/enrollment-tokens", {
      mount: { organizationId: MOCK_IDS.acme, organizationPath: "/orgs/acme" },
    });
    const guide = within(
      await screen.findByRole("region", { name: "How to enroll a device" }),
    );
    expect(guide.getByText(/no token is needed/i)).toBeTruthy();
    expect(
      guide.getByText(/phone or computer.*code.*10 minutes/i),
    ).toBeTruthy();
    expect(guide.getByText(/--browser/)).toBeTruthy();
    const setup = guide.getByRole("link", {
      name: "Agent installation instructions",
    });
    expect(setup.getAttribute("href")).toBe("/orgs/acme/ownsand/enroll");
    fireEvent.click(setup);
    expect(await screen.findByText("sudo ownsand-agent enroll")).toBeTruthy();
  });

  test("switches the agent file, commands and setup guide together", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/enroll`);
    const tabs = within(
      await screen.findByRole("tablist", { name: "Platform" }),
    );
    expect(
      tabs.getByRole("tab", { name: "Linux · amd64", selected: true }),
    ).toBeTruthy();
    for (const [name, file, guide] of [
      ["Linux · amd64", "linux-amd64", "quickstart#install-the-agent"],
      ["Linux · arm64", "linux-arm64", "quickstart#install-the-agent"],
      ["macOS · arm64", "darwin-arm64", "macos-devices"],
      ["Windows · amd64", "windows-amd64.exe", "windows-devices"],
      ["Windows · arm64", "windows-arm64.exe", "windows-devices"],
    ] as const) {
      fireEvent.click(tabs.getByRole("tab", { name }));
      const panel = await screen.findByRole("tabpanel", { name });
      const commands = panel.querySelectorAll("code");
      expect(commands).toHaveLength(2);
      expect(commands[0]?.textContent).toContain(`ownsand-agent-${file}`);
      expect(commands[1]?.textContent).toBe(
        file.endsWith(".exe")
          ? ".\\ownsand-agent.exe enroll"
          : "sudo ownsand-agent enroll",
      );
      expect(
        within(panel)
          .getByRole("link", { name: "Setup guide" })
          .getAttribute("href"),
      ).toBe(`https://docs.delino.io/guide/ownsand/${guide}`);
    }
  });

  test("opens the interactive setup and keeps unattended tokens available", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices`);
    fireEvent.click(await screen.findByRole("link", { name: "Add a device" }));
    expect(await screen.findByText("sudo ownsand-agent enroll")).toBeTruthy();
    expect(
      screen.getByRole("link", { name: "Setup guide" }).getAttribute("href"),
    ).toContain("/guide/ownsand/");
    expect(
      screen
        .getAllByRole("link", { name: "Enrollment tokens" })
        .some((link) =>
          link.getAttribute("href")?.endsWith("/enrollment-tokens"),
        ),
    ).toBe(true);
  });
  test("requires the terminal code and opens device limits only after registration", async () => {
    const linkCode = "ABCDEFGHIJKLMNOPQRSTUVWXYZ";
    const mock = createMockTransport();
    let approved = false;
    let enrolled = false;
    const queryClient = new QueryClient();
    const codes: string[] = [];
    const browser = createRouterTransport((router) =>
      router.service(DeviceService, {
        getEnrollmentSession: () => ({
          name: "SSH runner",
          approved,
          deviceId: enrolled ? MOCK_IDS.buildBox : "",
          expireTime: timestampFromDate(new Date(Date.now() + 600000)),
        }),
        approveEnrollment: (request) => {
          codes.push(request.verificationCode);
          if (request.verificationCode !== "ABCD2345")
            throw new ConnectError("wrong", Code.InvalidArgument);
          approved =
            request.organizationId === MOCK_IDS.acme &&
            request.linkCode === linkCode;
          return {};
        },
      }),
    );
    const transport: Transport = {
      ...mock,
      unary: (method, ...args) =>
        method.name === "GetEnrollmentSession" ||
        method.name === "ApproveEnrollment"
          ? browser.unary(method, ...args)
          : mock.unary(method, ...args),
    };
    renderConsole("/orgs/acme/ownsand/enroll/" + linkCode, {
      queryClient,
      transport,
      mount: { organizationId: MOCK_IDS.acme, organizationPath: "/orgs/acme" },
    });
    expect(await screen.findByText("SSH runner")).toBeTruthy();
    const input = screen.getByRole("textbox", { name: "Verification code" });
    const submit = screen.getByRole("button", { name: "Enroll device" });
    expect((submit as HTMLButtonElement).disabled).toBe(true);
    fireEvent.input(input, { target: { value: "WRONGABC" } });
    fireEvent.click(submit);
    await screen.findByText("Check the code in the terminal and try again.");
    expect(approved).toBe(false);
    fireEvent.input(input, { target: { value: "abcd-2345" } });
    fireEvent.click(submit);
    await screen.findByText(
      "Approved. Waiting for the agent to finish enrollment…",
    );
    expect(window.location.pathname).toContain("/enroll/");
    enrolled = true;
    await act(async () => {
      await queryClient.refetchQueries({ type: "active" });
    });
    await waitFor(() =>
      expect(window.location.pathname).toBe(
        "/orgs/acme/ownsand/devices/" + MOCK_IDS.buildBox,
      ),
    );
    expect(codes).toEqual(["WRONGABC", "ABCD2345"]);
  });
});
