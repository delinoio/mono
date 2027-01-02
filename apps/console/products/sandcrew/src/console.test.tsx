// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { Role } from "@delino/sandcrew-protos/v1/common_pb";
import {
  OrganizationSchema,
  OrganizationService,
  type Organization,
} from "@delino/sandcrew-protos/v1/organization_pb";
import { SessionService } from "@delino/sandcrew-protos/v1/session_pb";
import { create } from "@bufbuild/protobuf";
import { QueryClient } from "@tanstack/react-query";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { allPagesKey } from "./api.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { Link, RouterProvider, useRouter } from "./router.tsx";
import {
  readSelectedOrganization,
  writeSelectedOrganization,
} from "./storage.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  ACME,
  click,
  holdResponse,
  organizationsPage,
  queryClients,
  recording,
  renderConsole,
  renderMountedOrganization,
  settle,
  storedText,
  testQueryClient,
} from "./console-test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("sign-in", () => {
  test("asks a signed-out user to sign in", async () => {
    renderConsole("/", { signedIn: false });
    expect(
      await screen.findByRole("button", { name: "Sign in with Delino" }),
    ).toBeTruthy();
  });
});

describe("organization picker", () => {
  test("lists the organizations with the caller's role and links to SandRun", async () => {
    renderConsole("/");
    const list = await screen.findByRole("list", { name: "Organizations" });
    expect(within(list).getByText("Acme Robotics")).toBeTruthy();
    expect(within(list).getByText("Member")).toBeTruthy();
    const sandrun = screen.getAllByRole("link", {
      name: "SandRun console",
    })[0]!;
    expect(sandrun.getAttribute("href")).toBe(
      "https://console.delino.io/products/sandrun",
    );
    expect(sandrun.getAttribute("rel")).toBe("noopener noreferrer");
  });

  test("shows an empty state that links to the SandRun console", async () => {
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === "ListOrganizations") {
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: {
              $typeName: "delino.sandcrew.v1.ListOrganizationsResponse",
              organizations: [],
              nextPageToken: "",
            },
          } as never;
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole("/", { transport });
    expect(
      await screen.findByText("You are not in an organization yet"),
    ).toBeTruthy();
    expect(
      screen.getByRole("link", { name: "Open the SandRun console" }),
    ).toBeTruthy();
  });

  test("shows an error instead of a partial list when a continuation token repeats", async () => {
    const mock = createMockTransport();
    const acme = create(OrganizationSchema, {
      organizationId: ACME,
      name: "Acme Robotics",
      callerRole: Role.MEMBER,
    });
    let reads = 0;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === "ListOrganizations") {
          reads++;
          return organizationsPage(method, [acme], "again");
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole("/", { transport });
    expect(
      await screen.findByRole("button", { name: "Try again" }),
    ).toBeTruthy();
    expect(screen.queryByRole("list", { name: "Organizations" })).toBeNull();
    expect(screen.queryByText("Acme Robotics")).toBeNull();
    expect(reads).toBe(2);
  });

  test("completes a list that follows distinct continuation tokens", async () => {
    const mock = createMockTransport();
    const rows = ["Alpha", "Beta", "Gamma"].map((name, i) =>
      create(OrganizationSchema, {
        organizationId: `0194c000-0000-7000-8000-00000000010${i}`,
        name,
        callerRole: Role.MEMBER,
      }),
    );
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === "ListOrganizations") {
          const input = rest[3] as { pageToken?: string };
          const index = input.pageToken ? Number(input.pageToken) : 0;
          return organizationsPage(
            method,
            [rows[index]!],
            index + 1 < rows.length ? String(index + 1) : "",
          );
        }
        return mock.unary(method, ...rest);
      },
    };
    renderConsole("/", { transport });
    const list = await screen.findByRole("list", { name: "Organizations" });
    for (const name of ["Alpha", "Beta", "Gamma"]) {
      expect(within(list).getByText(name)).toBeTruthy();
    }
  });

  test("shows an error with a retry", async () => {
    renderConsole("/", { mock: { failOrganizations: () => Code.Unavailable } });
    expect(
      await screen.findByText(
        "SandCrew is not available right now. Try again in a moment. (unavailable)",
      ),
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  });

  test("returns to the picker from an organization the user does not belong to", async () => {
    renderConsole("/orgs/0194c000-0000-7000-8000-0000000000ff/sessions");
    expect(
      await screen.findByText(
        "You no longer have access to that organization. Select another one.",
      ),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/");
    expect(window.location.search).toBe("");
  });
});

describe("organization route with a cached membership list", () => {
  const lossNotice =
    "You no longer have access to that organization. Select another one.";
  const MISSING = "0194c000-0000-7000-8000-0000000000ff";

  /**
   * Seeds a successful organization list that lacks the route organization
   * and keeps it inside the freshness window, so that only an explicit read
   * can challenge it. `listOrganizations` scripts the current read.
   */
  function seededCache(
    listOrganizations: (
      read: () => Promise<unknown>,
      count: number,
    ) => Promise<unknown>,
  ) {
    const mock = createMockTransport({ agentStepMs: 5 });
    let reads = 0;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name !== "ListOrganizations") {
          return mock.unary(method, ...args);
        }
        return (await listOrganizations(
          () => mock.unary(method, ...args),
          ++reads,
        )) as never;
      },
    };
    const queryClient = queryClients.track(
      new QueryClient({
        defaultOptions: {
          queries: { retry: false, staleTime: 60_000 },
          mutations: { retry: false },
        },
      }),
    );
    queryClient.setQueryData(
      allPagesKey(OrganizationService.method.listOrganizations, {}, transport),
      [
        create(OrganizationSchema, {
          organizationId: MOCK_IDS.northwind,
          name: "Northwind",
          callerRole: Role.MEMBER,
        }),
      ],
    );
    return { transport, queryClient, reads: () => reads };
  }

  test("keeps the route when a fresh list contains the organization", async () => {
    const held = holdResponse();
    const { transport, queryClient, reads } = seededCache(async (read) => {
      await held.promise;
      return read();
    });
    renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
    await waitFor(() => expect(reads()).toBe(1));
    await settle(60);
    expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
    expect(screen.queryByText(lossNotice)).toBeNull();
    await act(async () => held.resolve());
    expect(
      await screen.findByRole("navigation", { name: "Organization" }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
    expect(screen.queryByText(lossNotice)).toBeNull();
    expect(storedText()).toContain(ACME);
  });

  test("returns to the picker and clears the selection after a fresh list confirms the absence", async () => {
    const held = holdResponse();
    writeSelectedOrganization(MISSING);
    const { transport, queryClient, reads } = seededCache(async (read) => {
      await held.promise;
      return read();
    });
    renderConsole(`/orgs/${MISSING}/sessions`, { transport, queryClient });
    await waitFor(() => expect(reads()).toBe(1));
    await settle(60);
    expect(window.location.pathname).toBe(`/orgs/${MISSING}/sessions`);
    expect(screen.queryByText(lossNotice)).toBeNull();
    await act(async () => held.resolve());
    expect(await screen.findByText(lossNotice)).toBeTruthy();
    expect(window.location.pathname).toBe("/");
    expect(storedText()).not.toContain(MISSING);
  });

  test("keeps the route and the selection when the current read fails", async () => {
    writeSelectedOrganization(ACME);
    const { transport, queryClient, reads } = seededCache(
      async (read, count) => {
        if (count === 1) {
          throw new ConnectError("organizations failed", Code.Unavailable);
        }
        return read();
      },
    );
    renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
    const retry = await screen.findByRole("button", { name: "Try again" });
    await settle(60);
    expect(reads()).toBe(1);
    expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
    expect(screen.queryByText(lossNotice)).toBeNull();
    expect(storedText()).toContain(ACME);
    await click(retry);
    expect(
      await screen.findByRole("navigation", { name: "Organization" }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
  });

  test("keeps the route and the selection when the list never completes", async () => {
    writeSelectedOrganization(MISSING);
    const { transport, queryClient, reads } = seededCache(
      async (_read, count) => {
        const mock = createMockTransport();
        const response = await mock.unary(
          OrganizationService.method.listOrganizations,
          undefined,
          undefined,
          undefined,
          {},
        );
        return organizationsPage(
          OrganizationService.method.listOrganizations,
          (response.message as { organizations: Organization[] }).organizations,
          count > 0 ? "again" : "",
        );
      },
    );
    renderConsole(`/orgs/${MISSING}/sessions`, { transport, queryClient });
    expect(
      await screen.findByRole("button", { name: "Try again" }),
    ).toBeTruthy();
    await settle(60);
    expect(reads()).toBe(2);
    expect(window.location.pathname).toBe(`/orgs/${MISSING}/sessions`);
    expect(screen.queryByText(lossNotice)).toBeNull();
    expect(storedText()).toContain(MISSING);
  });
});

describe("organization loss on organization-scoped reads", () => {
  const lossNotice =
    "You no longer have access to that organization. Select another one.";

  /** Fails each named RPC with its code; everything else uses the mock. */
  function failingOn(failures: Record<string, Code>) {
    const mock = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const code = failures[method.name];
        if (code !== undefined) throw new ConnectError("failed", code);
        return mock.unary(method, ...args);
      },
    };
    return transport;
  }

  /** Fails the named RPC with NotFound; everything else uses the mock. */
  const notFoundOn = (methodName: string) =>
    failingOn({ [methodName]: Code.NotFound });

  test.each([
    ["ListRunnerProfiles", `/orgs/${ACME}/sessions/new`],
    ["ListVendorCredentials", `/orgs/${ACME}/sessions/new`],
    ["ListSessionSecrets", `/orgs/${ACME}/sessions/new`],
    ["GetAgentOptions", `/orgs/${ACME}/sessions/new`],
    ["ListSessionSecrets", `/orgs/${ACME}/settings`],
    ["ListVendorCredentials", `/orgs/${ACME}/settings`],
    ["GetOrganizationSettings", `/orgs/${ACME}/settings/organization`],
    ["ListRunnerProfiles", `/orgs/${ACME}/settings/organization`],
  ])(
    "returns to the picker when %s reports NotFound on %s",
    async (methodName, path) => {
      window.localStorage.setItem("probe", "kept");
      renderConsole(path, { transport: notFoundOn(methodName) });
      expect(await screen.findByText(lossNotice)).toBeTruthy();
      expect(window.location.pathname).toBe("/");
      expect(storedText()).not.toContain(ACME);
    },
  );

  // Northwind has no allowed runner profile, so the form, and with it the
  // credential and secret boundaries, never renders.
  test.each(["ListVendorCredentials", "ListSessionSecrets"])(
    "returns to the picker when %s reports NotFound without a selectable runner profile",
    async (methodName) => {
      renderConsole(`/orgs/${MOCK_IDS.northwind}/sessions/new`, {
        transport: notFoundOn(methodName),
      });
      expect(await screen.findByText(lossNotice)).toBeTruthy();
      expect(window.location.pathname).toBe("/");
      expect(storedText()).not.toContain(MOCK_IDS.northwind);
    },
  );

  test.each(["ListVendorCredentials", "ListSessionSecrets"])(
    "returns to the picker when %s reports NotFound and the runner profiles read fails",
    async (methodName) => {
      renderConsole(`/orgs/${ACME}/sessions/new`, {
        transport: failingOn({
          ListRunnerProfiles: Code.Unavailable,
          [methodName]: Code.NotFound,
        }),
      });
      expect(await screen.findByText(lossNotice)).toBeTruthy();
      expect(window.location.pathname).toBe("/");
      expect(storedText()).not.toContain(ACME);
    },
  );

  test("returns to the Console catalog with the loss marker from a mounted New session page", async () => {
    const mount = { organizationPath: "/orgs/acme", organizationId: ACME };
    using replace = rs
      .spyOn(window.location, "replace")
      .mockImplementation(() => {});
    renderMountedOrganization(
      "/orgs/acme/sandcrew/sessions/new",
      mount,
      notFoundOn("GetAgentOptions"),
    );
    await waitFor(() =>
      expect(replace).toHaveBeenCalledWith("/orgs/acme/?left=1"),
    );
  });

  test("stays on the new session page for other credential and secret errors without a selectable runner profile", async () => {
    const { transport, calls } = recording(
      failingOn({
        ListVendorCredentials: Code.Unavailable,
        ListSessionSecrets: Code.PermissionDenied,
      }),
    );
    renderConsole(`/orgs/${MOCK_IDS.northwind}/sessions/new`, { transport });
    expect(
      await screen.findByText(
        /Ask an organization owner or admin to allow a runner profile/,
      ),
    ).toBeTruthy();
    await settle(200);
    for (const name of ["ListVendorCredentials", "ListSessionSecrets"]) {
      expect(calls.some((call) => call.method === name)).toBe(true);
    }
    expect(screen.queryByText(lossNotice)).toBeNull();
    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.northwind}/sessions/new`,
    );
    expect(storedText()).toContain(MOCK_IDS.northwind);
  });

  test("keeps a deleted session local and the organization selected", async () => {
    renderConsole(`/orgs/${ACME}/sessions/deleted-session`, {
      transport: notFoundOn("GetSession"),
    });
    expect(
      await screen.findByText(
        "This item was not found, or you no longer have access to it. (not_found)",
      ),
    ).toBeTruthy();
    expect(screen.queryByText(lossNotice)).toBeNull();
    expect(window.location.pathname).toBe(
      `/orgs/${ACME}/sessions/deleted-session`,
    );
    expect(storedText()).toContain(ACME);
  });

  test("does not treat a user-scoped push subscription NotFound as organization loss", async () => {
    renderConsole(`/orgs/${ACME}/settings`, {
      transport: notFoundOn("ListPushSubscriptions"),
    });
    await settle(200);
    expect(screen.queryByText(lossNotice)).toBeNull();
    expect(window.location.pathname).toBe(`/orgs/${ACME}/settings`);
    expect(storedText()).toContain(ACME);
  });
});

describe("organization route with a differently cased id", () => {
  const lossNotice =
    "You no longer have access to that organization. Select another one.";
  const MEMBER_ORG = "0194ab00-0000-7000-8000-0000000000aa";
  const upper = (id: string) => id.toUpperCase();
  const mixed = (id: string) =>
    id
      .split("")
      .map((c, i) => (i % 2 === 0 ? c.toUpperCase() : c))
      .join("");

  test.each([
    ["uppercase", upper(ACME)],
    ["mixed-case", mixed(ACME)],
    ["lowercase", ACME],
  ])("opens the session list for a %s id with the API id", async (_, id) => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${id}/sessions`, { transport });
    const nav = await screen.findByRole("navigation", {
      name: "Organization",
    });
    expect(screen.queryByText(lossNotice)).toBeNull();
    await waitFor(() =>
      expect(
        calls.some(
          (c) =>
            c.method === "ListSessions" &&
            (c.input as { organizationId: string }).organizationId === ACME,
        ),
      ).toBe(true),
    );
    for (const call of calls.filter((c) => c.method === "ListSessions")) {
      expect((call.input as { organizationId: string }).organizationId).toBe(
        ACME,
      );
    }
    for (const link of within(nav).getAllByRole("link")) {
      const href = link.getAttribute("href") ?? "";
      if (href.startsWith("/")) expect(href).toContain(`/orgs/${ACME}/`);
    }
    expect(readSelectedOrganization()).toBe(ACME);
    expect(
      screen.getByRole("combobox", { name: "Organization" }).textContent,
    ).toContain("Acme Robotics");
  });

  test("still enforces the member role for a mixed-case organization settings path", async () => {
    const mock = createMockTransport({ agentStepMs: 5 });
    const member = create(OrganizationSchema, {
      organizationId: MEMBER_ORG,
      name: "Synthetic Member Org",
      callerRole: Role.MEMBER,
    });
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === "ListOrganizations") {
          return organizationsPage(method, [member], "");
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${upper(MEMBER_ORG)}/settings/organization`, {
      transport,
    });
    expect(
      await screen.findByText(
        "Only the organization's owners and admins can change its SandCrew settings.",
      ),
    ).toBeTruthy();
    expect(readSelectedOrganization()).toBe(MEMBER_ORG);
  });

  test("keeps an accessible saved selection when an unknown organization is opened", async () => {
    writeSelectedOrganization(ACME);
    renderConsole(
      `/orgs/${upper(MOCK_IDS.northwind).replace(/.$/, "F")}/sessions`,
    );
    expect(await screen.findByText(lossNotice)).toBeTruthy();
    expect(window.location.pathname).toBe("/");
    expect(readSelectedOrganization()).toBe(ACME);
  });

  test("clears the saved selection when the selected organization is confirmed lost, in any case", async () => {
    const missing = "0194c000-0000-7000-8000-0000000000ff";
    writeSelectedOrganization(upper(missing));
    renderConsole(`/orgs/${missing}/sessions`);
    expect(await screen.findByText(lossNotice)).toBeTruthy();
    expect(readSelectedOrganization()).toBeUndefined();
  });

  test("clears the saved selection on NotFound for the selected organization", async () => {
    const mock = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === "ListSessions") {
          throw new ConnectError("gone", Code.NotFound);
        }
        return mock.unary(method, ...args);
      },
    };
    writeSelectedOrganization(ACME);
    renderConsole(`/orgs/${upper(ACME)}/sessions`, { transport });
    expect(await screen.findByText(lossNotice)).toBeTruthy();
    expect(readSelectedOrganization()).toBeUndefined();
  });

  describe("with a cached NotFound on remount", () => {
    /**
     * Visits the session list once, so the query cache keeps the organization
     * list and the session list data, and unmounts the console. With
     * `notFound`, the cached session list then carries a NotFound error next
     * to its data. The remount reads that cache while the refetches of both
     * lists stay held, so only the cached state can decide the route.
     */
    async function remountWithCache(
      options: { notFound: boolean; saved: string | undefined },
      route: string,
    ) {
      const mock = createMockTransport({ agentStepMs: 5 });
      const held = holdResponse();
      let hold = false;
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (
            hold &&
            (method.name === "ListSessions" ||
              method.name === "ListOrganizations")
          ) {
            await held.promise;
          }
          return mock.unary(method, ...args);
        },
      };
      const queryClient = testQueryClient();
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      await screen.findByRole("list", { name: "Sessions" });
      cleanup();
      if (options.notFound) {
        const queries = queryClient.getQueryCache().findAll({
          queryKey: createConnectQueryKey({
            schema: SessionService.method.listSessions,
            cardinality: undefined,
          }),
        });
        expect(queries.length).toBeGreaterThan(0);
        for (const query of queries) {
          query.setState({
            ...query.state,
            status: "error",
            error: new ConnectError("gone", Code.NotFound),
            fetchStatus: "idle",
          });
        }
      }
      hold = true;
      writeSelectedOrganization(options.saved);
      renderConsole(route, { transport, queryClient });
      await settle(80);
      return held;
    }

    test("returns to the picker and leaves the stored organization cleared", async () => {
      await remountWithCache(
        { notFound: true, saved: ACME },
        `/orgs/${upper(ACME)}/sessions`,
      );
      expect(await screen.findByText(lossNotice)).toBeTruthy();
      expect(window.location.pathname).toBe("/");
      expect(readSelectedOrganization()).toBeUndefined();
    });

    test("keeps an unrelated stored selection", async () => {
      await remountWithCache(
        { notFound: true, saved: MOCK_IDS.northwind },
        `/orgs/${ACME}/sessions`,
      );
      expect(await screen.findByText(lossNotice)).toBeTruthy();
      expect(window.location.pathname).toBe("/");
      expect(readSelectedOrganization()).toBe(MOCK_IDS.northwind);
    });

    test("still saves the organization on a visit without an error", async () => {
      const held = await remountWithCache(
        { notFound: false, saved: undefined },
        `/orgs/${ACME}/sessions`,
      );
      expect(screen.getByRole("list", { name: "Sessions" })).toBeTruthy();
      await act(async () => held.resolve());
      expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
      expect(screen.queryByText(lossNotice)).toBeNull();
      expect(readSelectedOrganization()).toBe(ACME);
    });
  });
});

describe("organization shell", () => {
  test("hides the organization settings from members", async () => {
    renderConsole(`/orgs/${MOCK_IDS.northwind}/settings/organization`);
    expect(
      await screen.findByText(
        "Only the organization's owners and admins can change its SandCrew settings.",
      ),
    ).toBeTruthy();
    const nav = screen.getByRole("navigation", { name: "Organization" });
    expect(
      within(nav).queryByRole("link", { name: "Organization settings" }),
    ).toBeNull();
  });

  test("shows the organization settings to owners", async () => {
    renderConsole(`/orgs/${ACME}/sessions`);
    const nav = await screen.findByRole("navigation", { name: "Organization" });
    expect(
      within(nav).getByRole("link", { name: "Organization settings" }),
    ).toBeTruthy();
    expect(
      within(nav)
        .getByRole("link", { name: "Sessions" })
        .getAttribute("aria-current"),
    ).toBe("page");
    expect(window.localStorage.getItem("sandcrew.selected-organization")).toBe(
      ACME,
    );
  });
});

describe("focus after browser Back and Forward", () => {
  const settingsPath = `/orgs/${ACME}/settings`;
  const organizationPath = `${settingsPath}/organization`;

  const sidebar = () =>
    screen.findByRole("navigation", { name: "Organization" });
  const sidebarLink = async (name: string) =>
    within(await sidebar()).getByRole("link", { name });

  /**
   * Opens a sidebar link the way the keyboard does, which focuses it first. The
   * navigation moves the focus to the page heading, so the user then tabs back
   * to the link, which is the focus that Back or Forward has to deal with.
   */
  async function follow(name: string) {
    const link = await sidebarLink(name);
    act(() => link.focus());
    await click(link);
    act(() => (document.activeElement as HTMLElement | null)?.blur());
    act(() => link.focus());
  }

  async function traverse(direction: "back" | "forward") {
    await act(async () => {
      window.history[direction]();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
  }

  test("moves from the link that left the page to the restored page's link", async () => {
    renderConsole(organizationPath);
    await screen.findByRole("heading", { name: "Organization settings" });
    await follow("Settings");
    expect(document.activeElement).toBe(await sidebarLink("Settings"));

    await traverse("back");

    expect(window.location.pathname).toBe(organizationPath);
    expect(document.activeElement).toBe(
      await sidebarLink("Organization settings"),
    );

    await traverse("forward");

    expect(window.location.pathname).toBe(settingsPath);
    expect(document.activeElement).toBe(await sidebarLink("Settings"));
  });

  test("moves to the heading of a page that no sidebar link opens", async () => {
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.otherSession}`);
    const title = await screen.findByRole("heading", { level: 1 });
    const name = title.textContent ?? "";
    await follow("Sessions");
    await screen.findByRole("heading", { level: 1, name: "Sessions" });

    await traverse("back");

    // "Sessions" stays marked for a chat, but it would leave the chat.
    expect(document.activeElement).toBe(
      screen.getByRole("heading", { level: 1, name }),
    );
  });

  test("keeps the focus that is not on a sidebar section link", async () => {
    renderConsole(organizationPath);
    await screen.findByRole("heading", { name: "Organization settings" });
    await follow("Settings");
    const account = screen.getByRole("link", { name: "Account settings" });
    act(() => account.focus());

    await traverse("back");

    expect(document.activeElement).toBe(account);
  });

  test.each([
    {
      name: "standalone",
      mount: undefined,
      prefix: `/orgs/${ACME}`,
    },
    {
      name: "mounted",
      mount: { organizationPath: "/orgs/acme", organizationId: ACME },
      prefix: "/orgs/acme/sandcrew",
    },
  ])(
    "moves off the Settings link when Back restores a session secrets category in the $name console",
    async ({ mount, prefix }) => {
      const path = `${prefix}/sessions/new`;
      const transport = createMockTransport({
        agentStepMs: 5,
        removedSessionSecret: () => "GITHUB_TOKEN",
      });
      if (mount === undefined) renderConsole(path, { transport });
      else renderMountedOrganization(path, mount, transport);
      const secrets = await screen.findByRole("link", {
        name: "Add one in your settings",
      });
      act(() => secrets.focus());
      await click(secrets);
      expect(window.location.pathname + window.location.search).toBe(
        `${prefix}/settings?tab=secrets`,
      );
      await screen.findByRole("heading", { name: "Settings" });

      await follow("Settings");
      expect(window.location.pathname + window.location.search).toBe(
        `${prefix}/settings`,
      );
      expect(
        screen
          .getByRole("radio", { name: "Session secrets" })
          .getAttribute("aria-checked"),
      ).toBe("false");
      expect(document.activeElement).toBe(await sidebarLink("Settings"));

      await traverse("back");

      expect(window.location.pathname + window.location.search).toBe(
        `${prefix}/settings?tab=secrets`,
      );
      const heading = screen.getByRole("heading", {
        level: 1,
        name: "Settings",
      });
      expect(document.activeElement).toBe(heading);
      // Activating the focused element must not undo the history traversal.
      await click(heading);
      expect(window.location.pathname + window.location.search).toBe(
        `${prefix}/settings?tab=secrets`,
      );
      expect(
        screen
          .getByRole("radio", { name: "Session secrets" })
          .getAttribute("aria-checked"),
      ).toBe("true");
    },
  );
});

describe("focus after in-console navigation", () => {
  const sidebar = () =>
    screen.findByRole("navigation", { name: "Organization" });
  const sidebarLink = async (name: string) =>
    within(await sidebar()).getByRole("link", { name });
  const activeHeading = () => {
    const active = document.activeElement;
    return active instanceof HTMLHeadingElement && active.tagName === "H1"
      ? active.textContent
      : (active?.tagName ?? null);
  };

  test("moves the focus from the activated sidebar link to the page heading", async () => {
    renderConsole(`/orgs/${ACME}/sessions`);
    await screen.findByRole("heading", { level: 1, name: "Sessions" });
    const link = await sidebarLink("Organization settings");
    act(() => link.focus());
    expect(document.activeElement).toBe(link);

    await click(link);

    await waitFor(() => expect(activeHeading()).toBe("Organization settings"));
  });

  test("moves the focus from a link in the old page to the new page heading", async () => {
    // Globex has no session secret, so the form links to the settings.
    renderConsole(`/orgs/${MOCK_IDS.globex}/sessions/new`);
    const add = await screen.findByRole("link", {
      name: "Add one in your settings",
    });
    act(() => add.focus());

    await click(add);

    await waitFor(() => expect(activeHeading()).toBe("Settings"));
  });

  test("keeps a field that the new page focused itself", async () => {
    renderConsole(`/orgs/${ACME}/sessions`);
    await screen.findByRole("heading", { level: 1, name: "Sessions" });
    const link = await sidebarLink("New session");
    act(() => link.focus());

    await click(link);

    const message = await screen.findByLabelText(/first message/i);
    await waitFor(() => expect(document.activeElement).toBe(message));
  });

  test("keeps the first-message focus when cached profiles open the form on navigation", async () => {
    renderConsole(`/orgs/${ACME}/sessions/new`);
    const initial = await screen.findByRole("textbox", {
      name: "First message",
    });
    await waitFor(() => expect(document.activeElement).toBe(initial));

    const sessions = await sidebarLink("Sessions");
    act(() => sessions.focus());
    await click(sessions);
    await screen.findByRole("heading", { level: 1, name: "Sessions" });

    const link = await sidebarLink("New session");
    act(() => link.focus());
    await click(link);

    const message = await screen.findByRole("textbox", {
      name: "First message",
    });
    await waitFor(() => expect(document.activeElement).toBe(message));
  });

  test("does not take the focus when the page loads", async () => {
    renderConsole(`/orgs/${ACME}/sessions`);
    await screen.findByRole("heading", { level: 1, name: "Sessions" });
    await settle();
    expect(document.activeElement).toBe(document.body);
  });

  test("leaves the focus alone when the user moved it before the heading appeared", async () => {
    renderConsole(`/orgs/${ACME}/sessions`);
    await screen.findByRole("heading", { level: 1, name: "Sessions" });
    const link = await sidebarLink("Organization settings");
    act(() => link.focus());
    await click(link);
    await screen.findByRole("heading", {
      level: 1,
      name: "Organization settings",
    });
    const other = await sidebarLink("Sessions");
    act(() => other.focus());
    await settle();
    expect(document.activeElement).toBe(other);
  });
});

describe("navigation to the URL that is already shown", () => {
  const settingsPath = `/orgs/${ACME}/settings`;

  test("adds no history entry when the active sidebar link is activated again", async () => {
    renderConsole(`/orgs/${ACME}/sessions`);
    const nav = await screen.findByRole("navigation", { name: "Organization" });
    await click(within(nav).getByRole("link", { name: "Settings" }));
    await screen.findByRole("heading", { level: 1, name: "Settings" });
    const length = window.history.length;

    await click(within(nav).getByRole("link", { name: "Settings" }));
    await click(within(nav).getByRole("link", { name: "Settings" }));

    expect(window.location.pathname).toBe(settingsPath);
    expect(window.history.length).toBe(length);
    await act(async () => {
      window.history.back();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
  });

  test("still adds an entry for another path or another query", async () => {
    function Buttons() {
      const { navigate, route } = useRouter();
      return (
        <>
          <p data-testid="route">{route.id}</p>
          <button type="button" onClick={() => navigate(settingsPath)}>
            plain
          </button>
          <button
            type="button"
            onClick={() => navigate(`${settingsPath}?tab=push`)}
          >
            query
          </button>
          <button
            type="button"
            onClick={() => navigate(`${settingsPath}/organization`)}
          >
            other
          </button>
        </>
      );
    }
    window.history.replaceState(null, "", settingsPath);
    render(
      <RouterProvider>
        <Buttons />
      </RouterProvider>,
    );
    const before = window.history.length;
    await click(screen.getByRole("button", { name: "plain" }));
    expect(window.history.length).toBe(before);
    await click(screen.getByRole("button", { name: "query" }));
    expect(window.history.length).toBe(before + 1);
    expect(window.location.search).toBe("?tab=push");
    await click(screen.getByRole("button", { name: "query" }));
    expect(window.history.length).toBe(before + 1);
    await click(screen.getByRole("button", { name: "other" }));
    expect(window.history.length).toBe(before + 2);
  });

  test("a catalog link notifies the shell without replacing the document", async () => {
    const mount = { organizationPath: "/orgs/acme", organizationId: ACME };
    window.history.replaceState(null, "", "/orgs/acme/sandcrew");
    render(
      <RouterProvider mount={mount}>
        <Link to="/">Catalog</Link>
      </RouterProvider>,
    );
    using replace = rs
      .spyOn(window.location, "replace")
      .mockImplementation(() => {});
    const visit = rs.fn();
    window.addEventListener("popstate", visit, { once: true });
    await click(screen.getByRole("link", { name: "Catalog" }));
    expect(replace).not.toHaveBeenCalled();
    expect(window.location.pathname).toBe("/orgs/acme/");
    expect(visit).toHaveBeenCalledTimes(1);
  });

  test("compares the mounted form of the path in a mounted console", async () => {
    const mount = { organizationPath: "/orgs/acme", organizationId: ACME };
    function Buttons() {
      const { navigate } = useRouter();
      return (
        <button type="button" onClick={() => navigate(settingsPath)}>
          settings
        </button>
      );
    }
    window.history.replaceState(null, "", `/orgs/acme/sandcrew/settings`);
    render(
      <RouterProvider mount={mount}>
        <Buttons />
      </RouterProvider>,
    );
    const before = window.history.length;
    await click(screen.getByRole("button", { name: "settings" }));
    expect(window.location.pathname).toBe("/orgs/acme/sandcrew/settings");
    expect(window.history.length).toBe(before);
  });
});
