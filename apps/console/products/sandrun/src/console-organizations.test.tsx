// SPDX-License-Identifier: Apache-2.0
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
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import {
  type ListMembersRequest,
  MemberService,
  type RemoveMemberRequest,
} from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { QueryClient } from "@tanstack/react-query";
import { toast } from "delino-ui/toast";
import { completeListFixture } from "../e2e/complete-list-fixture.ts";
import {
  organizationCreationFixture,
  OrganizationCreationMode,
} from "../e2e/organization-creation-fixture.ts";
import { omitOrganizationResponse } from "../e2e/organization-response-fixture.ts";
import { invalidateServices } from "./api.ts";
import { Console } from "./App.tsx";
import { loadInitialLanguage } from "./i18n.ts";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { ErrorNotice } from "./components/ui.tsx";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_INVITATION_SECRET,
  MOCK_USER,
} from "./mock/mock-api.ts";
import { organizationPages } from "./mock/organization-pages.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  trackQueryClient,
  config,
  type I18nState,
  renderConsole,
  settle,
  click,
  holdDialogExit,
  waitForDialogExit,
  type,
  refetch,
  confirmAfterRosterChange,
  confirmAfterCallerRoleChange,
  failingTransport,
  gatedTransport,
  expectOptionNames,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("organizations", () => {
  test("stops a repeated organization token and offers a retry", async () => {
    const { transport, state } = completeListFixture(
      createMockTransport(),
      true,
    );
    renderConsole("/", { transport });

    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(retry.closest('[role="alert"]')).not.toBeNull();
    expect(state.organizationTokens).toEqual(["", MOCK_IDS.northwind]);

    await click(retry);
    const list = await screen.findByRole("list", {
      name: "Your organizations",
    });
    expect(within(list).getAllByRole("listitem")).toHaveLength(3);
    expect(state.organizationTokens).toEqual([
      "",
      MOCK_IDS.northwind,
      "",
      MOCK_IDS.northwind,
      MOCK_IDS.globex,
      // A full page always ends in a continuation, here an empty last page.
      MOCK_IDS.acme,
    ]);
  });

  test("shares all pages in server order between home and the switcher", async () => {
    const { transport, listRequests } = await organizationPages({
      lastRole: Role.ADMIN,
    });
    renderConsole("/", { transport, staleTime: 10_000 });

    const list = await screen.findByRole("list", {
      name: "Your organizations",
    });
    // Use the list structure for bulk checks so the full page fixture does
    // not require computing hundreds of accessible names in happy-dom.
    const rows = list.querySelectorAll("li");
    expect(rows).toHaveLength(201);
    expect(rows[0].textContent).toContain("Acme Robotics");
    expect(rows[199].textContent).toContain("Fixture organization 200");
    expect(rows[200].textContent).toContain("Globex");
    expect(
      list.querySelectorAll(`a[href="/orgs/${MOCK_IDS.globex}"]`),
    ).toHaveLength(1);

    fireEvent.click(
      within(rows[0]).getByRole("link", { name: /Acme Robotics/ }),
    );
    fireEvent.click(
      await screen.findByRole("combobox", { name: "Organization" }),
    );
    // Read the options structurally (not by accessible name) so the full
    // page fixture stays cheap in happy-dom, and compare the whole sequence
    // with the server order across the page boundary.
    await screen.findByText("Globex", { selector: '[role="option"] *' });
    const options = Array.from(document.querySelectorAll('[role="option"]'));
    const expectedNames = [
      "Acme Robotics",
      "Northwind Labs",
      ...Array.from(
        { length: 198 },
        (_, index) => `Fixture organization ${index + 3}`,
      ),
      "Globex",
    ];
    expectOptionNames(options, expectedNames);
    fireEvent.click(within(options[200] as HTMLElement).getByText("Globex"));

    expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.globex}`);
    expect(
      listRequests.map(({ pageSize, pageToken }) => [pageSize, pageToken]),
    ).toEqual([
      [200, ""],
      [200, "after-200"],
    ]);
  });

  test("focuses the invitation field when the Organizations page shows its form", async () => {
    renderConsole("/");
    expect(
      await screen.findByRole("link", { name: /Acme Robotics/ }),
    ).toBeTruthy();
    const input = screen.getByLabelText<HTMLInputElement>(
      "Invitation link or secret",
    );
    expect(document.activeElement).toBe(input);
  });

  test("lists the caller's organizations and creates one from a focused dialog", async () => {
    renderConsole("/");
    expect(
      await screen.findByRole("link", { name: /Acme Robotics/ }),
    ).toBeTruthy();
    expect(
      screen.getByRole("link", { name: /Northwind Labs/ }).textContent,
    ).toContain("Member");
    await click(screen.getByRole("button", { name: "Create organization" }));
    await settle(60);
    const input = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Organization name",
    });
    expect(input.type).toBe("text");
    expect(document.activeElement).toBe(input);
    await type(input, "Fabrikam");
    await click(screen.getByRole("button", { name: "Create" }));
    await settle(80);
    expect(window.location.pathname).toMatch(/^\/orgs\/[0-9a-f-]+$/);
    expect(await screen.findByText("Set up SandRun")).toBeTruthy();
  });

  test("opens the created organization while the list continuation waits", async () => {
    const fixture = organizationCreationFixture(
      createMockTransport(),
      OrganizationCreationMode.HoldList,
    );
    renderConsole("/", { transport: fixture.transport, staleTime: 10_000 });
    await screen.findByRole("link", { name: /Acme Robotics/ });
    await click(screen.getByRole("button", { name: "Create organization" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Create an organization",
    });
    await type(
      within(dialog).getByRole("textbox", { name: "Organization name" }),
      "New testing org",
    );
    await click(within(dialog).getByRole("button", { name: "Create" }));

    try {
      await waitFor(() => expect(fixture.state.continuationPending).toBe(true));
      expect(fixture.state.createdId).not.toBe("");
      expect(window.location.pathname).toBe(`/orgs/${fixture.state.createdId}`);
      expect(screen.queryByRole("dialog")).toBeNull();
    } finally {
      await act(async () => fixture.releaseContinuation());
    }

    const switcher = await screen.findByRole("combobox", {
      name: "Organization",
    });
    await waitFor(() =>
      expect(switcher.textContent).toContain("New testing org"),
    );
  });

  test("masks invitations by default and re-masks after invalid submission", async () => {
    renderConsole("/");
    const input = screen.getByLabelText<HTMLInputElement>(
      "Invitation link or secret",
    );
    const toggle = screen.getByRole("button", { name: "Show invitation" });
    const error = "Paste the whole invitation link or the secret.";

    expect(input.type).toBe("password");
    expect(input.getAttribute("autocomplete")).toBe("off");
    expect(input.getAttribute("autocapitalize")).toBe("off");
    expect(input.getAttribute("autocorrect")).toBe("off");
    expect(input.getAttribute("spellcheck")).toBe("false");
    expect(document.activeElement).toBe(input);
    expect(toggle.getAttribute("type")).toBe("button");
    expect(toggle.getAttribute("aria-pressed")).toBe("false");

    await type(input, "not a valid secret");
    await click(toggle);
    expect(input.type).toBe("text");
    expect(toggle.getAttribute("aria-pressed")).toBe("true");
    await click(toggle);
    expect(input.type).toBe("password");
    expect(toggle.getAttribute("aria-pressed")).toBe("false");

    await click(toggle);
    await click(screen.getByRole("button", { name: "Continue" }));
    expect(screen.getByText(error)).toBeTruthy();
    expect(input.type).toBe("password");
    expect(toggle.getAttribute("aria-pressed")).toBe("false");
    await type(input, "editing the invitation");
    expect(screen.queryByText(error)).toBeNull();
  });

  test.each([
    [
      "link",
      `https://sandrun.delino.io/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
    ],
    ["bare secret", MOCK_INVITATION_SECRET],
  ])(
    "clears the invitation input after continuing with a %s",
    async (_, value) => {
      renderConsole("/");
      const inputLabel = "Invitation link or secret";
      const input = screen.getByLabelText<HTMLInputElement>(inputLabel);
      await type(input, value);
      await click(screen.getByRole("button", { name: "Show invitation" }));
      await click(screen.getByRole("button", { name: "Continue" }));

      await screen.findByRole("heading", { name: "Accept an invitation" });
      expect(window.location.pathname).toBe("/invitations/accept");
      expect(window.location.hash).toBe("");
      const destination = screen.getByLabelText<HTMLInputElement>(inputLabel);
      expect(destination.type).toBe("password");
      expect(destination.value).toBe(MOCK_INVITATION_SECRET);

      await click(screen.getByRole("link", { name: "SandRun" }));
      expect(screen.getByLabelText<HTMLInputElement>(inputLabel).value).toBe(
        "",
      );
    },
  );

  test("links to account settings and to the OwnSand console", async () => {
    renderConsole("/");
    await screen.findByRole("link", { name: /Acme Robotics/ });
    expect(
      screen
        .getByRole("link", { name: "Account settings" })
        .getAttribute("href"),
    ).toBe("https://accounts.delino.io");
    expect(
      screen
        .getByRole("link", { name: "OwnSand console" })
        .getAttribute("href"),
    ).toBe("https://console.delino.io/products/ownsand");
  });
});

describe("leave organization confirmation", () => {
  const leaveLabel = "Leave organization";

  function renderMembers(organizationId: string, userId: Auth["userId"]) {
    const path = `/orgs/${organizationId}/members`;
    window.history.replaceState(null, "", path);
    // These tests check the Leave action, not roster pagination. The full
    // Acme roster renders 200 rows with a role select each for the owner,
    // which took more than 5 seconds on loaded CI runners.
    const mock = createMockTransport({ fillAcmeRoster: false });
    const organizations = createClient(OrganizationService, mock);
    let role: Role | undefined;
    const organizationTransport = createRouterTransport((router) => {
      router.rpc(
        OrganizationService.method.getOrganization,
        async (request) => {
          const response = await organizations.getOrganization(request);
          if (response.organization && role !== undefined) {
            response.organization.callerRole = role;
          }
          return response;
        },
      );
    });
    const { transport, calls } = gatedTransport("RemoveMember", {
      ...mock,
      unary: (method, ...args) =>
        (method.name === "GetOrganization"
          ? organizationTransport
          : mock
        ).unary(method, ...args),
    });
    const queryClient = trackQueryClient(
      new QueryClient({
        defaultOptions: { queries: { retry: false, staleTime: Infinity } },
      }),
    );
    const invalidate = rs.spyOn(queryClient, "invalidateQueries");
    const auth: Auth = {
      isAuthenticated: true,
      isLoading: false,
      userId,
      signIn: async () => {},
      signInFailed: false,
      signOut: async () => {},
      signOutFailed: false,
      getAccessToken: async () => "token",
    };
    const view = (userId: Auth["userId"]) => (
      <AuthContextProvider value={{ ...auth, userId }}>
        <Console
          config={config}
          transport={transport}
          queryClient={queryClient}
        />
      </AuthContextProvider>
    );
    const { rerender } = render(view(userId));
    return {
      calls,
      invalidate,
      path,
      queryClient,
      setUserId: (userId: Auth["userId"]) => rerender(view(userId)),
      async refreshRole(nextRole: Role) {
        role = nextRole;
        const queryKey = createConnectQueryKey({
          schema: OrganizationService.method.getOrganization,
          input: { organizationId },
          transport,
          cardinality: "finite",
        });
        await act(async () => {
          await queryClient.refetchQueries({ queryKey, exact: true });
        });
      },
    };
  }

  test.each([
    { role: "admin", organizationId: MOCK_IDS.globex },
    { role: "member", organizationId: MOCK_IDS.northwind },
  ])(
    "keeps the $role roster readable while the caller ID is missing",
    async ({ organizationId }) => {
      const { calls, setUserId } = renderMembers(organizationId, undefined);
      const roster = await screen.findByRole("list", { name: "Members" });
      expect(within(roster).getByText("Mina Kim")).toBeTruthy();
      expect(screen.queryByRole("button", { name: leaveLabel })).toBeNull();

      setUserId("");
      expect(within(roster).getByText("Mina Kim")).toBeTruthy();
      expect(screen.queryByRole("button", { name: leaveLabel })).toBeNull();
      expect(calls).toHaveLength(0);

      setUserId(MOCK_USER);
      await click(screen.getByRole("button", { name: leaveLabel }));
      const dialog = await screen.findByRole("alertdialog");
      await click(within(dialog).getByRole("button", { name: leaveLabel }));
      expect(calls.map(({ input }) => input)).toEqual([
        expect.objectContaining({ organizationId, userId: MOCK_USER }),
      ]);
      await act(async () => calls[0].settle());
      await waitFor(() => expect(window.location.pathname).toBe("/"));
    },
  );

  test("keeps Leave unavailable to the owner with a resolved caller ID", async () => {
    const { calls } = renderMembers(MOCK_IDS.acme, MOCK_USER);
    await screen.findByRole("list", { name: "Members" });
    expect(screen.queryByRole("button", { name: leaveLabel })).toBeNull();
    expect(calls).toHaveLength(0);
  });

  test("dismisses Leave when the caller ID disappears and allows a fresh confirmation", async () => {
    const organizationId = MOCK_IDS.northwind;
    const { calls, invalidate, path, setUserId } = renderMembers(
      organizationId,
      MOCK_USER,
    );
    await click(await screen.findByRole("button", { name: leaveLabel }));
    const first = await screen.findByRole("alertdialog");
    const staleConfirm = within(first).getByRole("button", {
      name: leaveLabel,
    });
    const historyLength = window.history.length;
    const endExit = holdDialogExit(first);

    setUserId(undefined);
    await waitForDialogExit(first);
    await click(staleConfirm);

    expect(calls).toHaveLength(0);
    await endExit();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(calls).toHaveLength(0);
    expect(invalidate).not.toHaveBeenCalled();
    expect(window.location.pathname).toBe(path);
    expect(window.history.length).toBe(historyLength);

    setUserId(MOCK_USER);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    await click(screen.getByRole("button", { name: leaveLabel }));
    const fresh = await screen.findByRole("alertdialog");
    const confirm = within(fresh).getByRole<HTMLButtonElement>("button", {
      name: leaveLabel,
    });
    await click(confirm);
    await act(async () =>
      calls[0].settle(new ConnectError("Leave failed", Code.Unavailable)),
    );
    expect(
      await within(fresh).findByText(
        "SandRun is not available right now. Try again in a moment.",
      ),
    ).toBeTruthy();
    expect(confirm.disabled).toBe(false);
    expect(window.location.pathname).toBe(path);

    await click(confirm);
    expect(calls.map(({ input }) => input)).toEqual([
      expect.objectContaining({ organizationId, userId: MOCK_USER }),
      expect.objectContaining({ organizationId, userId: MOCK_USER }),
    ]);
    await act(async () => calls[1].settle());
    await waitFor(() => expect(window.location.pathname).toBe("/"));
  });

  test.each([
    { role: Role.ADMIN, organizationId: MOCK_IDS.globex },
    { role: Role.MEMBER, organizationId: MOCK_IDS.northwind },
  ])(
    "requires a fresh Leave confirmation after an owner role refresh from $role",
    async ({ role, organizationId }) => {
      const { calls, invalidate, path, refreshRole } = renderMembers(
        organizationId,
        MOCK_USER,
      );
      await click(await screen.findByRole("button", { name: leaveLabel }));
      const dialog = await screen.findByRole("alertdialog");
      const staleConfirm = within(dialog).getByRole("button", {
        name: leaveLabel,
      });
      const endExit = holdDialogExit(dialog);

      await refreshRole(Role.OWNER);
      const navigation = screen.getByRole("navigation", {
        name: "Organization",
      });
      await within(navigation).findByText("Owner");
      await waitForDialogExit(dialog);
      await click(staleConfirm);
      expect(calls).toHaveLength(0);
      await endExit();
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(screen.queryByRole("button", { name: leaveLabel })).toBeNull();
      expect(calls).toHaveLength(0);
      expect(invalidate).not.toHaveBeenCalled();
      expect(window.location.pathname).toBe(path);

      await refreshRole(role);
      const opener = await screen.findByRole("button", { name: leaveLabel });
      expect(screen.queryByRole("alertdialog")).toBeNull();
      await click(opener);
      const fresh = await screen.findByRole("alertdialog");
      await refreshRole(role);
      expect(screen.getByRole("alertdialog")).toBe(fresh);
      await click(within(fresh).getByRole("button", { name: leaveLabel }));
      expect(calls.map(({ input }) => input)).toEqual([
        expect.objectContaining({ organizationId, userId: MOCK_USER }),
      ]);
      await act(async () => calls[0].settle());
      await waitFor(() => expect(window.location.pathname).toBe("/"));
    },
  );

  test.each([
    { role: Role.ADMIN, organizationId: MOCK_IDS.globex },
    { role: Role.MEMBER, organizationId: MOCK_IDS.northwind },
  ])(
    "sends no leave request when the cached caller role of $role becomes owner before the click renders",
    async ({ organizationId }) => {
      const { calls, invalidate, path, queryClient } = renderMembers(
        organizationId,
        MOCK_USER,
      );
      await click(await screen.findByRole("button", { name: leaveLabel }));
      const dialog = await screen.findByRole("alertdialog");
      const historyLength = window.history.length;

      await confirmAfterCallerRoleChange(
        queryClient,
        Role.OWNER,
        within(dialog).getByRole("button", { name: leaveLabel }),
      );

      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      expect(calls).toHaveLength(0);
      expect(invalidate).not.toHaveBeenCalled();
      expect(window.location.pathname).toBe(path);
      expect(window.history.length).toBe(historyLength);
    },
  );

  test("sends one leave request when the cached caller role stays eligible before the click renders", async () => {
    const { calls, queryClient } = renderMembers(MOCK_IDS.globex, MOCK_USER);
    await click(await screen.findByRole("button", { name: leaveLabel }));
    const dialog = await screen.findByRole("alertdialog");

    await confirmAfterCallerRoleChange(
      queryClient,
      Role.MEMBER,
      within(dialog).getByRole("button", { name: leaveLabel }),
    );

    expect(calls.map(({ input }) => input)).toEqual([
      expect.objectContaining({
        organizationId: MOCK_IDS.globex,
        userId: MOCK_USER,
      }),
    ]);
    await act(async () => calls[0].settle());
    await waitFor(() => expect(window.location.pathname).toBe("/"));
  });
});

describe("member removal confirmation", () => {
  const organizationId = MOCK_IDS.acme;
  const target = {
    organizationId,
    userId: "fixture-target",
    displayName: "Target Member",
    role: Role.MEMBER,
  };

  async function openRemoval() {
    const mock = createMockTransport();
    const organizationApi = createClient(OrganizationService, mock);
    const fixture = {
      role: Role.ADMIN,
      members: [target],
      nextPageToken: "",
      memberReads: 0,
      organizationReads: 0,
    };
    const remove = rs.fn(async (request: RemoveMemberRequest) => {
      fixture.members = fixture.members.filter(
        (member) => member.userId !== request.userId,
      );
      return {};
    });
    const fixtureTransport = createRouterTransport((router) => {
      router.service(MemberService, {
        async listMembers({ pageToken }) {
          fixture.memberReads += 1;
          if (pageToken)
            throw new ConnectError("Continuation failed", Code.Internal);
          return {
            members: fixture.members,
            nextPageToken: fixture.nextPageToken,
          };
        },
        removeMember: (request) => remove(request),
      });
      router.service(OrganizationService, {
        async getOrganization(request) {
          fixture.organizationReads += 1;
          const { organization } =
            await organizationApi.getOrganization(request);
          if (!organization) throw new Error("Missing fixture organization");
          return {
            organization: { ...organization, callerRole: fixture.role },
          };
        },
      });
    });
    const queryClient = renderConsole(`/orgs/${organizationId}/members`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          return ["GetOrganization", "ListMembers", "RemoveMember"].includes(
            method.name,
          )
            ? fixtureTransport.unary(method, ...args)
            : mock.unary(method, ...args);
        },
      },
    });
    await click(await screen.findByRole("button", { name: "Remove" }));
    await screen.findByRole("alertdialog", {
      name: "Remove Target Member (fixture-target)?",
    });
    return { fixture, queryClient, remove };
  }

  test.each(["demotion", "absence", "promotion"] as const)(
    "dismisses the confirmation on %s until the user opens it again",
    async (change) => {
      const { fixture, queryClient, remove } = await openRemoval();
      const dialog = screen.getByRole("alertdialog");
      const oldConfirm = within(dialog).getByRole("button", {
        name: "Remove member",
      });
      const endExit = holdDialogExit(dialog);
      switch (change) {
        case "demotion":
          fixture.role = Role.MEMBER;
          break;
        case "absence":
          fixture.members = [];
          break;
        case "promotion":
          fixture.members = [{ ...target, role: Role.OWNER }];
          break;
      }
      await refetch(queryClient);
      await waitForDialogExit(dialog);
      await waitFor(() => {
        expect(
          screen.queryByRole("button", { name: "Remove", hidden: true }),
        ).toBeNull();
      });
      await click(oldConfirm);
      expect(remove).not.toHaveBeenCalled();
      await endExit();
      expect(screen.queryByRole("alertdialog")).toBeNull();

      fixture.role = Role.ADMIN;
      fixture.members = [target];
      await refetch(queryClient);
      const open = await screen.findByRole("button", { name: "Remove" });
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(remove).not.toHaveBeenCalled();
      await click(open);
      await screen.findByRole("alertdialog", {
        name: "Remove Target Member (fixture-target)?",
      });
    },
  );

  test.each([
    "terminal error",
    "absent target",
    "owner target",
    "no data",
  ] as const)(
    "sends no removal when the cached roster has a %s before the click renders",
    async (change) => {
      const { queryClient, remove } = await openRemoval();
      const dialog = screen.getByRole("alertdialog");
      await confirmAfterRosterChange(
        queryClient,
        change,
        target.userId,
        within(dialog).getByRole("button", { name: "Remove member" }),
      );
      expect(remove).not.toHaveBeenCalled();
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      expect(remove).not.toHaveBeenCalled();
    },
  );

  test.each([
    { name: "becomes member", role: Role.MEMBER, requests: 0 },
    { name: "stays admin", role: Role.ADMIN, requests: 1 },
  ])(
    "sends $requests removal requests when the cached caller role $name before the click renders",
    async ({ role, requests }) => {
      const { queryClient, remove } = await openRemoval();
      const dialog = screen.getByRole("alertdialog");

      await confirmAfterCallerRoleChange(
        queryClient,
        role,
        within(dialog).getByRole("button", { name: "Remove member" }),
      );

      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      expect(remove).toHaveBeenCalledTimes(requests);
    },
  );

  test("waits for the selected member after a partial roster and a failed continuation", async () => {
    const { fixture, queryClient, remove } = await openRemoval();
    fixture.members = [];
    fixture.nextPageToken = "next";
    await refetch(queryClient);
    await waitFor(() => {
      expect(fixture.memberReads).toBe(3);
      expect(
        screen.getByRole<HTMLButtonElement>("button", { name: "Remove member" })
          .disabled,
      ).toBe(true);
    });
    expect(screen.getByRole("alertdialog")).toBeTruthy();
    expect(remove).not.toHaveBeenCalled();

    fixture.members = [{ ...target, displayName: "Renamed Member" }];
    fixture.nextPageToken = "";
    await refetch(queryClient);
    const dialog = await screen.findByRole("alertdialog", {
      name: "Remove Renamed Member (fixture-target)?",
    });
    const confirm = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Remove member",
    });
    expect(confirm.disabled).toBe(false);
    expect(remove).not.toHaveBeenCalled();
    const { memberReads, organizationReads } = fixture;
    await click(confirm);
    await waitFor(() => {
      expect(fixture.memberReads).toBe(memberReads + 1);
      expect(fixture.organizationReads).toBe(organizationReads + 1);
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });
    expect(remove).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ organizationId, userId: target.userId }),
    );
  });
});

// The full roster renders 200 rows, which is slow when CI starves the worker.
describe("organization member pagination", () => {
  const laterMemberId = "mock-user-nora";
  const waitForRoster = { timeout: 10_000 };

  async function rosterFixture({
    failToken,
    emptyLastPage = false,
    beforeContinuation,
  }: {
    failToken?: string;
    emptyLastPage?: boolean;
    beforeContinuation?: Promise<void>;
  } = {}) {
    const mock = createMockTransport();
    const memberApi = createClient(MemberService, mock);
    const organizationApi = createClient(OrganizationService, mock);
    const { members } = await memberApi.listMembers({
      organizationId: MOCK_IDS.acme,
      pageSize: 200,
    });
    const laterMember = {
      organizationId: MOCK_IDS.acme,
      userId: laterMemberId,
      role: Role.MEMBER,
    };
    if (!emptyLastPage)
      members.push({ ...members[0]!, ...laterMember, displayName: "" });

    const lists: ListMembersRequest[] = [];
    const updateRole = rs.fn(memberApi.updateMemberRole);
    const remove = rs.fn(memberApi.removeMember);
    const transfer = rs.fn(organizationApi.transferOwnership);
    let refreshError: ConnectError | undefined;
    const roster = createRouterTransport((router) => {
      router.service(MemberService, {
        async listMembers(req) {
          lists.push(req);
          if (req.organizationId !== MOCK_IDS.acme) {
            return memberApi.listMembers(req);
          }
          if (refreshError) throw refreshError;
          if (req.pageToken === "p2") await beforeContinuation;
          if (req.pageToken === failToken) {
            failToken = undefined;
            throw new ConnectError("ListMembers failed", Code.Internal);
          }
          return req.pageToken === ""
            ? { members: members.slice(0, 200), nextPageToken: "p2" }
            : {
                // A member may repeat across pages. The first occurrence
                // determines where the row appears.
                members: members.length > 200 ? members.slice(199) : [],
              };
        },
        async updateMemberRole(req) {
          const result = await updateRole(req);
          const member = members.find((member) => member.userId === req.userId);
          if (member) member.role = req.role;
          return result;
        },
        async removeMember(req) {
          const result = await remove(req);
          const index = members.findIndex(
            (member) => member.userId === req.userId,
          );
          if (index !== -1) members.splice(index, 1);
          return result;
        },
      });
      router.service(OrganizationService, {
        transferOwnership: (req) => transfer(req),
      });
    });
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        return [
          "ListMembers",
          "UpdateMemberRole",
          "RemoveMember",
          "TransferOwnership",
        ].includes(method.name)
          ? roster.unary(method, ...args)
          : mock.unary(method, ...args);
      },
    };
    return {
      transport,
      lists,
      members,
      updateRole,
      remove,
      transfer,
      setRefreshError(error: ConnectError | undefined) {
        refreshError = error;
      },
    };
  }

  async function refreshRoster(client: QueryClient) {
    await act(async () => {
      await invalidateServices(client, MemberService);
    });
  }

  function transferConfirmation() {
    return screen.queryByRole("alertdialog", {
      name: `Make ${laterMemberId} the owner?`,
    });
  }

  async function openTransfer() {
    const picker = await screen.findByRole<HTMLButtonElement>("combobox", {
      name: "New owner",
    });
    await waitFor(() => {
      expect(picker.disabled).toBe(false);
      expect(screen.queryByText("Loading more members")).toBeNull();
    });
    await click(picker);
    await click(await screen.findByRole("option", { name: laterMemberId }));
    await click(screen.getByRole("button", { name: "Transfer" }));
    expect(transferConfirmation()).toBeTruthy();
  }

  function memberRows() {
    return within(screen.getByRole("list", { name: "Members" })).getAllByRole(
      "listitem",
    );
  }

  function tokens(lists: ListMembersRequest[]) {
    return lists.map(({ pageToken }) => pageToken);
  }

  async function openOwnerPicker() {
    await click(await screen.findByRole("combobox", { name: "New owner" }));
  }

  test.each(["role change", "removal"])(
    "loads a 201st member once and refreshes after %s",
    async (mutation) => {
      const { transport, lists, updateRole, remove } = await rosterFixture();
      const client = renderConsole(`/orgs/${MOCK_IDS.acme}/members`, {
        transport,
      });
      const reset = rs.spyOn(client, "resetQueries");
      const row = (
        await screen.findByText(laterMemberId, {}, waitForRoster)
      ).closest("li")!;
      expect(memberRows()).toHaveLength(201);
      expect(memberRows()[199]?.textContent).toContain("Roster member 199");
      expect(memberRows()[200]).toBe(row);
      expect(tokens(lists)).toEqual(["", "p2"]);
      expect(lists.every(({ pageSize }) => pageSize === 200)).toBe(true);

      const target = { organizationId: MOCK_IDS.acme, userId: laterMemberId };
      if (mutation === "role change") {
        await click(
          within(row).getByRole("combobox", {
            name: `Role of ${laterMemberId}`,
          }),
        );
        await click(await screen.findByRole("option", { name: "Admin" }));
        await waitFor(() => {
          expect(within(row).getByRole("combobox").textContent).toContain(
            "Admin",
          );
        });
        expect(updateRole).toHaveBeenCalledExactlyOnceWith(
          expect.objectContaining({ ...target, role: Role.ADMIN }),
        );
        expect(reset).not.toHaveBeenCalled();
      } else {
        await click(within(row).getByRole("button", { name: "Remove" }));
        const dialog = await screen.findByRole("alertdialog", {
          name: `Remove ${laterMemberId}?`,
        });
        await click(
          within(dialog).getByRole("button", { name: "Remove member" }),
        );
        await waitFor(() =>
          expect(screen.queryByText(laterMemberId)).toBeNull(),
        );
        expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.acme}/members`);
        expect(remove).toHaveBeenCalledExactlyOnceWith(
          expect.objectContaining(target),
        );
        expect(memberRows()).toHaveLength(200);
      }
      expect(tokens(lists)).toEqual(["", "p2", "", "p2"]);
    },
  );

  test("transfers to a later member and refreshes the former owner's permissions", async () => {
    const { transport, transfer, lists } = await rosterFixture();
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings`, { transport });
    await waitFor(() => expect(tokens(lists)).toEqual(["", "p2"]));
    await openOwnerPicker();
    expect(
      screen.queryByRole("option", { name: `Mina Kim (${MOCK_USER})` }),
    ).toBeNull();
    await click(await screen.findByRole("option", { name: laterMemberId }));
    await click(screen.getByRole("button", { name: "Transfer" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: `Make ${laterMemberId} the owner?`,
    });
    await click(
      within(dialog).getByRole("button", { name: "Transfer ownership" }),
    );

    await waitFor(() =>
      expect(
        screen.queryByRole("heading", { name: "Transfer ownership" }),
      ).toBeNull(),
    );
    expect(transfer).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        organizationId: MOCK_IDS.acme,
        userId: laterMemberId,
      }),
    );
    expect(tokens(lists)).toEqual(["", "p2", "", "p2"]);
  });

  test.each([
    "terminal error",
    "absent target",
    "owner target",
    "no data",
  ] as const)(
    "sends no ownership transfer when the cached roster has a %s before the click renders",
    async (change) => {
      const { transport, transfer } = await rosterFixture();
      const client = renderConsole(`/orgs/${MOCK_IDS.acme}/settings`, {
        transport,
      });
      await openTransfer();
      await confirmAfterRosterChange(
        client,
        change,
        laterMemberId,
        within(transferConfirmation()!).getByRole("button", {
          name: "Transfer ownership",
        }),
      );
      expect(transfer).not.toHaveBeenCalled();
      await waitFor(() => expect(transferConfirmation()).toBeNull());
      expect(transfer).not.toHaveBeenCalled();
    },
  );

  test.each(["absent", "ineligible", "permission denied"] as const)(
    "requires a new ownership confirmation after the roster recovers from %s",
    async (reason) => {
      const { transport, members, transfer, setRefreshError } =
        await rosterFixture();
      const client = renderConsole(`/orgs/${MOCK_IDS.acme}/settings`, {
        transport,
      });
      await openTransfer();

      const member = members.at(-1)!;
      switch (reason) {
        case "absent":
          members.pop();
          break;
        case "ineligible":
          member.role = Role.OWNER;
          break;
        case "permission denied":
          setRefreshError(
            new ConnectError("access revoked", Code.PermissionDenied),
          );
          break;
      }
      await refreshRoster(client);
      await waitFor(() => expect(transferConfirmation()).toBeNull());
      expect(
        screen.getByRole<HTMLButtonElement>("button", { name: "Transfer" })
          .disabled,
      ).toBe(true);

      if (reason === "absent") members.push(member);
      member.role = Role.MEMBER;
      setRefreshError(undefined);
      await refreshRoster(client);

      await waitFor(() => {
        expect(transferConfirmation()).toBeNull();
        expect(
          screen.getByRole<HTMLButtonElement>("button", { name: "Transfer" })
            .disabled,
        ).toBe(false);
      });
      expect(transfer).not.toHaveBeenCalled();

      await click(screen.getByRole("button", { name: "Transfer" }));
      await click(
        within(transferConfirmation()!).getByRole("button", {
          name: "Transfer ownership",
        }),
      );
      expect(transfer).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({
          organizationId: MOCK_IDS.acme,
          userId: laterMemberId,
        }),
      );
    },
  );

  test("keeps an ownership confirmation open across an eligible refresh until Escape", async () => {
    const { transport, lists, transfer } = await rosterFixture();
    const client = renderConsole(`/orgs/${MOCK_IDS.acme}/settings`, {
      transport,
    });
    await openTransfer();
    const dialog = transferConfirmation()!;

    await refreshRoster(client);
    expect(tokens(lists)).toEqual(["", "p2", "", "p2"]);
    expect(transferConfirmation()).toBe(dialog);

    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(transferConfirmation()).toBeNull());
    await refreshRoster(client);
    expect(tokens(lists)).toEqual(["", "p2", "", "p2", "", "p2"]);
    expect(transferConfirmation()).toBeNull();
    expect(transfer).not.toHaveBeenCalled();
  });

  test.each(["members", "settings"])(
    "shares loaded pages and retries a failed continuation from %s",
    async (retryView) => {
      let releaseContinuation!: () => void;
      const beforeContinuation = new Promise<void>((resolve) => {
        releaseContinuation = resolve;
      });
      const { transport, lists } = await rosterFixture({
        failToken: "p2",
        beforeContinuation,
      });
      renderConsole(`/orgs/${MOCK_IDS.acme}/members`, { transport });
      expect(
        await screen.findByText("Loading more members", {}, waitForRoster),
      ).toBeTruthy();
      expect(memberRows()).toHaveLength(200);
      releaseContinuation();

      expect(
        await screen.findByText(
          "Some members are not shown yet.",
          {},
          waitForRoster,
        ),
      ).toBeTruthy();
      expect(memberRows()).toHaveLength(200);
      await click(screen.getByRole("link", { name: "Settings" }));
      expect(
        await screen.findByText(
          "Some members are not shown yet.",
          {},
          waitForRoster,
        ),
      ).toBeTruthy();
      await openOwnerPicker();
      expect(
        await screen.findByRole("option", { name: "Ada Park (mock-user-ada)" }),
      ).toBeTruthy();
      expect(screen.queryByRole("option", { name: laterMemberId })).toBeNull();
      await act(async () => {
        fireEvent.keyDown(screen.getByRole("listbox"), { key: "Escape" });
      });

      if (retryView === "members") {
        await click(screen.getByRole("link", { name: "Members" }));
        expect(
          await screen.findByText(
            "Some members are not shown yet.",
            {},
            waitForRoster,
          ),
        ).toBeTruthy();
        expect(memberRows()).toHaveLength(200);
      }
      await click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() =>
        expect(
          screen.queryByText("Some members are not shown yet."),
        ).toBeNull(),
      );
      if (retryView === "members") {
        expect(
          await screen.findByText(laterMemberId, {}, waitForRoster),
        ).toBeTruthy();
      } else {
        await openOwnerPicker();
        expect(
          await screen.findAllByRole("option", { name: laterMemberId }),
        ).toHaveLength(1);
      }
      expect(tokens(lists)).toEqual(["", "p2", "p2"]);
    },
  );

  test.each(["members", "settings"])(
    "retries a first-page error in %s",
    async (section) => {
      const { transport, lists } = await rosterFixture({
        failToken: "",
        emptyLastPage: true,
      });
      renderConsole(`/orgs/${MOCK_IDS.acme}/${section}`, { transport });
      await click(await screen.findByRole("button", { name: "Try again" }));
      await waitFor(() => expect(tokens(lists)).toEqual(["", "", "p2"]));
      await waitFor(() =>
        expect(screen.queryByText("Loading more members")).toBeNull(),
      );
      if (section === "members") {
        expect(memberRows()).toHaveLength(200);
      } else {
        await openOwnerPicker();
        expect(
          await screen.findByRole("option", {
            name: "Roster member 199 (mock-user-roster-199)",
          }),
        ).toBeTruthy();
      }
    },
  );

  test("isolates the roster and transfer permissions when switching organizations", async () => {
    const { transport, lists } = await rosterFixture({ emptyLastPage: true });
    renderConsole(`/orgs/${MOCK_IDS.acme}/members`, { transport });
    await screen.findByText("Roster member 199", {}, waitForRoster);
    await waitFor(() =>
      expect(screen.queryByText("Loading more members")).toBeNull(),
    );
    await click(screen.getByRole("combobox", { name: "Organization" }));
    await click(await screen.findByRole("option", { name: "Globex" }));
    await waitFor(() => expect(memberRows()).toHaveLength(2));
    expect(screen.queryByText("Roster member 199")).toBeNull();
    expect(
      lists.map(({ organizationId, pageToken }) => [organizationId, pageToken]),
    ).toEqual([
      [MOCK_IDS.acme, ""],
      [MOCK_IDS.acme, "p2"],
      [MOCK_IDS.globex, ""],
    ]);
    await click(screen.getByRole("link", { name: "Settings" }));
    expect(
      screen.getByRole("heading", { name: "Dev sessions per user" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("heading", { name: "Transfer ownership" }),
    ).toBeNull();
    expect(lists).toHaveLength(3);
  });
});

// The Members page renders the full Acme roster of more than 200 rows, and the
// UpdateMemberRole case exceeded the 5-second default in CI.
describe("direct action failures", () => {
  const membersPath = `/orgs/${MOCK_IDS.acme}/members`;
  const integrationsPath = `/orgs/${MOCK_IDS.acme}/integrations`;
  const sessionEnded = "Your session ended. Sign in again.";
  const signInButton = { name: "Sign in with Delino" };
  const actions = [
    {
      method: "UpdateMemberRole",
      path: membersPath,
      list: "Members",
      async run() {
        await click(
          await screen.findByRole("combobox", { name: "Role of Ada Park" }),
        );
        await click(await screen.findByRole("option", { name: "Member" }));
      },
    },
    {
      method: "RevokeInvitation",
      path: membersPath,
      list: "Pending invitations",
      async run() {
        await click(await screen.findByRole("button", { name: "Revoke" }));
      },
    },
    {
      method: "CreateGitHubInstallUrl",
      path: integrationsPath,
      list: "GitHub installations",
      async run() {
        await click(
          await screen.findByRole("button", { name: "Connect GitHub" }),
        );
      },
    },
  ];

  async function mockForAction(method: string) {
    const mock = createMockTransport({
      failFirstAcmeMemberContinuation: false,
    });
    if (method === "RevokeInvitation") {
      await createClient(MemberService, mock).createInvitation({
        organizationId: MOCK_IDS.acme,
        role: Role.MEMBER,
      });
    }
    return mock;
  }

  test.each(actions)(
    "offers sign-in after $method rejects the session",
    async ({ method, path, list, run }) => {
      const signIn = rs.fn(async () => {});
      const { transport, calls } = gatedTransport(
        method,
        await mockForAction(method),
      );
      renderConsole(path, { signIn, transport });
      const originalList = await screen.findByRole("list", { name: list });

      await run();
      expect(calls).toHaveLength(1);
      await act(async () => {
        calls[0].settle(
          new ConnectError("Request failed", Code.Unauthenticated),
        );
      });

      const notice = await screen.findByText(sessionEnded, {
        selector: '[role="alert"]',
      });
      const signInAction = within(notice.parentElement!).getByRole(
        "button",
        signInButton,
      );
      expect(within(notice.parentElement!).getAllByRole("button")).toEqual([
        signInAction,
      ]);
      expect(screen.getByRole("list", { name: list })).toBe(originalList);
      expect(
        screen.getByRole("combobox", { name: "Organization" }).textContent,
      ).toContain("Acme Robotics");
      expect(window.location.pathname).toBe(path);
      expect(signIn).not.toHaveBeenCalled();

      await click(signInAction);
      expect(signIn).toHaveBeenCalledTimes(1);
      expect(calls).toHaveLength(1);
    },
  );

  test.each(actions)(
    "keeps the permission toast for $method",
    async ({ method, path, list, run }) => {
      const mock = await mockForAction(method);
      renderConsole(path, {
        transport: failingTransport(method, Code.PermissionDenied, mock),
      });
      const originalList = await screen.findByRole("list", { name: list });
      const notify = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");

      try {
        await run();
        await waitFor(() => {
          expect(notify).toHaveBeenCalledExactlyOnceWith(
            "You do not have permission to do this.",
          );
        });
        expect(screen.queryByText(sessionEnded)).toBeNull();
        expect(screen.queryByRole("button", signInButton)).toBeNull();
        expect(screen.getByRole("list", { name: list })).toBe(originalList);
      } finally {
        notify.mockRestore();
      }
    },
  );

  describe("when the language changes while the action is pending", () => {
    const koreanUnavailable =
      "현재 SandRun을 사용할 수 없습니다. 잠시 후 다시 시도하세요.";
    const koreanSessionEnded = "세션이 종료되었습니다. 다시 로그인하세요.";

    async function startPendingAction(index: number) {
      const { method, path, list, run } = actions[index]!;
      const initial = await loadInitialLanguage(["en-US"]);
      let i18n: I18nState | undefined;
      const { transport, calls } = gatedTransport(
        method,
        await mockForAction(method),
      );
      renderConsole(path, {
        transport,
        i18n: { initial, onState: (state) => (i18n = state) },
      });
      await screen.findByRole("list", { name: list });
      await run();
      expect(calls).toHaveLength(1);
      return {
        calls,
        async switchToKorean() {
          await act(async () => {
            await i18n!.setLanguage("ko");
          });
          await settle();
        },
      };
    }

    test.each([
      ["a role change", 0],
      ["an invitation revoke", 1],
    ])(
      "translates a message-less Unavailable failure of %s with the new catalog",
      async (_name, index) => {
        const notify = rs
          .spyOn(toast, "error")
          .mockReturnValue("fixture-toast");
        try {
          const { calls, switchToKorean } = await startPendingAction(index);
          await switchToKorean();
          await act(async () => {
            calls[0].settle(new ConnectError("", Code.Unavailable));
          });
          await waitFor(() => {
            expect(notify).toHaveBeenCalledExactlyOnceWith(koreanUnavailable);
          });
        } finally {
          notify.mockRestore();
        }
      },
    );

    test("keeps a supplied server message", async () => {
      const notify = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
      try {
        const { calls, switchToKorean } = await startPendingAction(0);
        await switchToKorean();
        await act(async () => {
          calls[0].settle(
            new ConnectError("Quota reached.", Code.ResourceExhausted),
          );
        });
        await waitFor(() => {
          expect(notify).toHaveBeenCalledExactlyOnceWith("Quota reached.");
        });
      } finally {
        notify.mockRestore();
      }
    });

    test("still offers sign-in after an Unauthenticated failure", async () => {
      const notify = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
      try {
        const { calls, switchToKorean } = await startPendingAction(0);
        await switchToKorean();
        await act(async () => {
          calls[0].settle(
            new ConnectError("Request failed", Code.Unauthenticated),
          );
        });
        expect(
          await screen.findByText(koreanSessionEnded, {
            selector: '[role="alert"]',
          }),
        ).toBeTruthy();
        expect(notify).not.toHaveBeenCalled();
      } finally {
        notify.mockRestore();
      }
    });
  });

  test("discards a delayed role change failure after switching organizations", async () => {
    const { transport, calls } = gatedTransport("UpdateMemberRole");
    const client = renderConsole(membersPath, { transport });
    await actions[0].run();
    expect(calls).toHaveLength(1);

    await click(screen.getByRole("combobox", { name: "Organization" }));
    await click(await screen.findByRole("option", { name: "Globex" }));
    const nextPath = `/orgs/${MOCK_IDS.globex}/members`;
    expect(window.location.pathname).toBe(nextPath);
    await act(async () => {
      calls[0].settle(new ConnectError("Request failed", Code.Unauthenticated));
    });
    await waitFor(() => {
      expect(client.getMutationCache().getAll()[0]?.state.status).toBe("error");
    });

    expect(screen.queryByText(sessionEnded)).toBeNull();
    expect(screen.queryByRole("button", signInButton)).toBeNull();
  });

  test("clears an existing notice when leaving and returning in one render", async () => {
    renderConsole(integrationsPath, {
      transport: failingTransport(
        "CreateGitHubInstallUrl",
        Code.Unauthenticated,
      ),
    });
    await actions[2].run();
    expect(await screen.findByRole("button", signInButton)).toBeTruthy();

    act(() => {
      fireEvent.click(screen.getByRole("link", { name: "Members" }));
      fireEvent.click(screen.getByRole("link", { name: "Integrations" }));
    });

    expect(window.location.pathname).toBe(integrationsPath);
    expect(screen.queryByText(sessionEnded)).toBeNull();
    expect(screen.queryByRole("button", signInButton)).toBeNull();
  });
});

describe("overlapping role changes", () => {
  const membersPath = `/orgs/${MOCK_IDS.acme}/members`;
  const adaRole = { name: "Role of Ada Park" };

  // Real toasts outlive a test and would appear in later tests.
  let success: ReturnType<typeof rs.spyOn>;
  let failure: ReturnType<typeof rs.spyOn>;
  beforeEach(() => {
    success = rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
    failure = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
  });
  afterEach(() => {
    success.mockRestore();
    failure.mockRestore();
  });

  function gatedMock() {
    return gatedTransport(
      "UpdateMemberRole",
      createMockTransport({ failFirstAcmeMemberContinuation: false }),
    );
  }

  async function chooseRole(name: string, option: string) {
    await click(await screen.findByRole("combobox", { name }));
    await click(await screen.findByRole("option", { name: option }));
  }

  test("sends one request while a role change is unsettled and keeps other rows usable", async () => {
    const { transport, calls } = gatedMock();
    renderConsole(membersPath, { transport });
    await chooseRole("Role of Ada Park", "Member");
    expect(calls).toHaveLength(1);

    const ada = screen.getByRole<HTMLButtonElement>("combobox", adaRole);
    expect(ada.disabled).toBe(true);
    await click(ada);
    expect(screen.queryByRole("option", { name: "Admin" })).toBeNull();
    expect(calls).toHaveLength(1);

    const others = screen
      .getAllByRole<HTMLButtonElement>("combobox", { name: /^Role of / })
      .filter((select) => select !== ada);
    expect(others.length).toBeGreaterThan(0);
    expect(others.every((select) => !select.disabled)).toBe(true);

    await act(async () => {
      calls[0].settle();
    });
    await waitFor(() => {
      expect(
        screen.getByRole<HTMLButtonElement>("combobox", adaRole).disabled,
      ).toBe(false);
    });
    expect(calls).toHaveLength(1);
  });

  test("persists a later change after settlement and shows the notice", async () => {
    const { transport, calls } = gatedMock();
    renderConsole(membersPath, { transport });
    await chooseRole("Role of Ada Park", "Member");
    await act(async () => {
      calls[0].settle();
    });
    await waitFor(() => {
      expect(screen.getByRole("combobox", adaRole).textContent).toContain(
        "Member",
      );
    });
    expect(
      screen.getByRole<HTMLButtonElement>("combobox", adaRole).disabled,
    ).toBe(false);
    expect(success).toHaveBeenCalledTimes(1);

    await chooseRole("Role of Ada Park", "Admin");
    expect(calls).toHaveLength(2);
    expect(calls[1].input).toEqual(
      expect.objectContaining({ role: Role.ADMIN }),
    );
    await act(async () => {
      calls[1].settle();
    });
    await waitFor(() => {
      expect(screen.getByRole("combobox", adaRole).textContent).toContain(
        "Admin",
      );
    });
    await waitFor(() => expect(success).toHaveBeenCalledTimes(2));
    expect(success).toHaveBeenLastCalledWith("Role changed.");
  });

  test("re-enables the row after a failed change", async () => {
    const { transport, calls } = gatedMock();
    renderConsole(membersPath, { transport });
    await chooseRole("Role of Ada Park", "Member");
    expect(
      screen.getByRole<HTMLButtonElement>("combobox", adaRole).disabled,
    ).toBe(true);
    await act(async () => {
      calls[0].settle(new ConnectError("Request failed", Code.Internal));
    });
    await waitFor(() => {
      expect(
        screen.getByRole<HTMLButtonElement>("combobox", adaRole).disabled,
      ).toBe(false);
    });
    expect(failure).toHaveBeenCalledTimes(1);
    expect(success).not.toHaveBeenCalled();
    expect(screen.getByRole("combobox", adaRole).textContent).toContain(
      "Admin",
    );

    await chooseRole("Role of Ada Park", "Member");
    expect(calls).toHaveLength(2);
  });
});

describe("failed requests", () => {
  test("recovers from missing organizations on load and refresh", async () => {
    let shouldOmit = true;
    const transport = omitOrganizationResponse(
      createMockTransport(),
      () => shouldOmit,
    );
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, {
      transport,
    });
    const retry = { name: "Try again" };
    const navigation = { name: "Organization" };

    expect(
      await screen.findByText("Something went wrong. Try again."),
    ).toBeTruthy();
    expect(screen.getByRole("link", { name: "SandRun" })).toBeTruthy();
    expect(await screen.findByRole("combobox", navigation)).toBeTruthy();

    shouldOmit = false;
    await click(screen.getByRole("button", retry));
    const nav = await screen.findByRole("navigation", navigation);
    const requests = await screen.findByRole("table", { name: "Requests" });
    expect(screen.queryByRole("button", retry)).toBeNull();

    shouldOmit = true;
    const queryKey = createConnectQueryKey({
      schema: OrganizationService.method.getOrganization,
      input: { organizationId: MOCK_IDS.acme },
      transport,
      cardinality: "finite",
    });
    await act(async () => {
      await queryClient.refetchQueries({ queryKey, exact: true });
    });
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
    expect(screen.getByRole("navigation", navigation)).toBe(nav);
    expect(screen.getByRole("table", { name: "Requests" })).toBe(requests);
    expect(queryClient.getQueryData(queryKey)?.organization?.name).toBe(
      "Acme Robotics",
    );

    shouldOmit = false;
    await click(screen.getByRole("button", retry));
    expect(screen.queryByText(/The last refresh failed/)).toBeNull();
    expect(screen.getByRole("table", { name: "Requests" })).toBe(requests);
  });

  test.each([
    ["/", "ListOrganizations"],
    [`/orgs/${MOCK_IDS.acme}`, "GetOrganization"],
  ])("offers sign-in when the session ends on %s", async (path, method) => {
    const signIn = rs.fn(async () => {});
    renderConsole(path, {
      signIn,
      transport: failingTransport(method, Code.Unauthenticated),
    });

    expect(
      await screen.findByText("Your session ended. Sign in again."),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(signIn).not.toHaveBeenCalled();

    const button = screen.getByRole("button", { name: "Sign in with Delino" });
    await click(button);
    expect(signIn).toHaveBeenCalledTimes(1);
    await click(button);
    expect(signIn).toHaveBeenCalledTimes(2);
  });

  test("offers retry when the API is unavailable", async () => {
    renderConsole("/", {
      transport: failingTransport("ListOrganizations", Code.Unavailable),
    });

    expect(
      await screen.findByRole("button", { name: "Try again" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Sign in with Delino" }),
    ).toBeNull();
    expect(
      screen.queryByText(
        "Sign-in did not start. Check your connection and try again.",
      ),
    ).toBeNull();
  });

  test("renders a generic notice without an auth provider", () => {
    const retry = rs.fn();
    render(<ErrorNotice error={new Error("Request failed")} onRetry={retry} />);

    expect(screen.getByText("Something went wrong. Try again.")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(retry).toHaveBeenCalledTimes(1);
  });
});

describe("roles", () => {
  test("a member does not see admin sections or actions", async () => {
    renderConsole(`/orgs/${MOCK_IDS.northwind}/profiles`);
    const nav = await screen.findByRole("navigation", { name: "Organization" });
    await screen.findByLabelText("runs-on label of mac-build");
    expect(nav.textContent).not.toContain("Settings");
    expect(
      screen.queryByRole("button", { name: "Create runner profile" }),
    ).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
  });

  test("a member who opens settings sees no settings", async () => {
    renderConsole(`/orgs/${MOCK_IDS.northwind}/settings`);
    expect(
      await screen.findByText("You do not have permission to open this page."),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Save limit" })).toBeNull();
  });
});
