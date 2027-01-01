// SPDX-License-Identifier: Apache-2.0
import {
  describe,
  expect,
  rs,
  test,
  beforeEach,
  afterEach,
} from "@rstest/core";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import { type Transport } from "@connectrpc/connect";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { StrictMode } from "react";
import { createQueryClient } from "./api.ts";
import { Console } from "./App.tsx";
import { AuthContextProvider } from "./auth.tsx";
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
  renderConsole,
  settle,
  click,
  gatedTransport,
  storedText,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

test("the shared organization manages devices without a manual OwnSand key", async () => {
  renderConsole("/orgs/studio/sandrun/integrations", {
    mount: { organizationPath: "/orgs/studio", organizationId: MOCK_IDS.acme },
  });
  const link = await screen.findByRole("link", {
    name: "Manage devices in OwnSand",
  });
  expect(link.getAttribute("href")).toBe("/orgs/studio/ownsand/devices");
  expect(screen.queryByText("Replace API key")).toBeNull();
  expect(screen.queryByText("Link OwnSand")).toBeNull();
  expect(screen.queryByRole("link", { name: "Members" })).toBeNull();

  const visit = rs.fn();
  window.addEventListener("popstate", visit, { once: true });
  await click(link);
  expect(window.location.pathname).toBe("/orgs/studio/ownsand/devices");
  expect(visit).toHaveBeenCalledTimes(1);
});

test("a missing mounted product path keeps local navigation", async () => {
  renderConsole("/orgs/acme/sandrun/none", {
    mount: { organizationPath: "/orgs/acme", organizationId: MOCK_IDS.acme },
  });

  expect(
    await screen.findByRole("heading", { name: "Page not found" }),
  ).toBeTruthy();
  expect(screen.getByRole("main")).toBeTruthy();
  expect(
    within(screen.getByRole("main"))
      .getByRole("link", { name: "Overview" })
      .getAttribute("href"),
  ).toBe("/orgs/acme/sandrun");
});

test("changing the embedded Integrations category replaces the history entry", async () => {
  const path = "/orgs/studio/sandrun/integrations";
  renderConsole(`${path}?tab=github&from=overview#details`, {
    mount: { organizationPath: "/orgs/studio", organizationId: MOCK_IDS.acme },
  });
  const category = within(
    await screen.findByRole("radiogroup", { name: "Integration category" }),
  );
  const entries = window.history.length;

  await click(category.getByRole("radio", { name: "Device pool" }));

  expect(window.location.pathname).toBe(path);
  expect(window.location.search).toBe("?tab=ownsand&from=overview");
  expect(window.location.hash).toBe("#details");
  expect(window.history.length).toBe(entries);
});

test("selecting the active sidebar link again adds no history entry", async () => {
  const profiles = `/orgs/${MOCK_IDS.acme}/profiles`;
  renderConsole(`/orgs/${MOCK_IDS.acme}`);
  const nav = await screen.findByRole("navigation", { name: "Organization" });
  await click(within(nav).getByRole("link", { name: "Runner profiles" }));
  await screen.findByRole("heading", { level: 1, name: "Runner profiles" });
  const entries = window.history.length;

  await click(within(nav).getByRole("link", { name: "Runner profiles" }));
  await click(within(nav).getByRole("link", { name: "Runner profiles" }));

  expect(window.location.pathname).toBe(profiles);
  expect(window.history.length).toBe(entries);
  await act(async () => {
    window.history.back();
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.acme}`);
});

test("selecting the active mounted Requests sidebar link keeps Back on the previous page", async () => {
  const overview = "/orgs/acme/sandrun";
  const requests = `${overview}/requests`;
  renderConsole(overview, {
    mount: {
      organizationPath: "/orgs/acme",
      organizationId: MOCK_IDS.acme,
    },
  });
  const nav = await screen.findByRole("navigation", { name: "Organization" });
  await click(within(nav).getByRole("link", { name: "Requests" }));
  await screen.findByRole("heading", { level: 1, name: "Requests" });
  const entries = window.history.length;

  await click(within(nav).getByRole("link", { name: "Requests" }));
  await click(within(nav).getByRole("link", { name: "Requests" }));

  expect(window.location.pathname).toBe(requests);
  expect(window.history.length).toBe(entries);
  await act(async () => {
    window.history.back();
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(window.location.pathname).toBe(overview);
});

describe("entry URLs during session restoration", () => {
  const invitationPath = "/invitations/accept?source=fixture";
  const setupPath = "/github/setup#return";
  const invitationUrl = `${invitationPath}#secret=${MOCK_INVITATION_SECRET}`;
  const setupUrl =
    "/github/setup?installation_id=51000001&code=gh_code&state=mock-state#return";
  const invitationNotice = "Sign in, then open the invitation link again.";
  const setupNotice = /Sign in, then start the GitHub installation again/;

  function openEntry(url: string, transport: Transport, isLoading = true) {
    window.history.replaceState(null, "", url);
    const historyLength = window.history.length;
    // The app's own client defaults, created here so that the test can clear it.
    const queryClient = trackQueryClient(createQueryClient());
    const tree = (isLoading: boolean, isAuthenticated: boolean) => (
      <StrictMode>
        <AuthContextProvider
          value={{
            isLoading,
            isAuthenticated,
            userId: isAuthenticated ? MOCK_USER : undefined,
            signIn: async () => {},
            signInFailed: false,
            signOut: async () => {},
            signOutFailed: false,
            getAccessToken: async () => "token",
          }}
        >
          <Console
            config={config}
            transport={transport}
            queryClient={queryClient}
          />
        </AuthContextProvider>
      </StrictMode>
    );
    const view = render(tree(isLoading, false));
    return {
      resolveAuth: (signedIn: boolean) => view.rerender(tree(false, signedIn)),
      expectScrubbed(path: string) {
        const { pathname, search, hash } = window.location;
        expect(pathname + search + hash).toBe(path);
        expect(window.history.length).toBe(historyLength);
        expect(window.history.state).toBeNull();
        expect(storedText()).toBe("{}");
      },
    };
  }

  const entryCases = [
    {
      url: invitationUrl,
      cleanPath: invitationPath,
      notice: invitationNotice,
      method: MemberService.method.acceptInvitation.name,
      expectEmptyEntry() {
        const input = screen.getByLabelText<HTMLInputElement>(
          "Invitation link or secret",
        );
        expect(input.value).toBe("");
      },
    },
    {
      url: setupUrl,
      cleanPath: setupPath,
      notice: setupNotice,
      method: GitHubService.method.linkGitHubInstallation.name,
      expectEmptyEntry() {
        expect(
          screen.getByText(/has no GitHub installation details/),
        ).toBeTruthy();
      },
    },
  ];

  test.each(entryCases)(
    "scrubs $cleanPath when already signed out",
    (entry) => {
      const { transport, calls } = gatedTransport(entry.method);
      const visit = openEntry(entry.url, transport, false);

      expect(screen.getByText(entry.notice)).toBeTruthy();
      visit.expectScrubbed(entry.cleanPath);
      expect(calls).toHaveLength(0);
    },
  );

  test.each(entryCases)(
    "discards $cleanPath input when restoration resolves signed out",
    async (entry) => {
      const { transport, calls } = gatedTransport(entry.method);
      const visit = openEntry(entry.url, transport);

      visit.expectScrubbed(entry.cleanPath);
      expect(screen.queryByText(entry.notice)).toBeNull();
      expect(calls).toHaveLength(0);

      visit.resolveAuth(false);
      expect(screen.getByText(entry.notice)).toBeTruthy();
      visit.resolveAuth(true);

      entry.expectEmptyEntry();
      await settle();
      visit.expectScrubbed(entry.cleanPath);
      expect(calls).toHaveLength(0);
    },
  );

  test("discards replacement invitation fragments while signed out", async () => {
    const { transport, calls } = gatedTransport(
      MemberService.method.acceptInvitation.name,
    );
    const visit = openEntry(invitationUrl, transport, false);
    expect(screen.getByText(invitationNotice)).toBeTruthy();

    await act(async () => {
      window.history.replaceState(null, "", "#secret=sri_replacement_fixture");
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });

    visit.expectScrubbed(invitationPath);
    expect(screen.getByText(invitationNotice)).toBeTruthy();
    expect(calls).toHaveLength(0);

    visit.resolveAuth(true);

    expect(
      screen.getByLabelText<HTMLInputElement>("Invitation link or secret")
        .value,
    ).toBe("");
    visit.expectScrubbed(invitationPath);
    expect(calls).toHaveLength(0);
  });

  test("preserves fragments after the address leaves the signed-out invitation route", async () => {
    const visit = openEntry(invitationUrl, createMockTransport(), false);
    expect(screen.getByText(invitationNotice)).toBeTruthy();

    await act(async () => {
      // Change the address before the router has rendered the new route.
      window.history.replaceState(null, "", "/?source=fixture#other-route");
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    visit.expectScrubbed("/?source=fixture#other-route");

    await act(async () => {
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(screen.queryByText(invitationNotice)).toBeNull();
  });

  test("fills the invitation form after sign-in and accepts only on submit", async () => {
    const { transport, calls } = gatedTransport(
      MemberService.method.acceptInvitation.name,
    );
    const visit = openEntry(invitationUrl, transport);

    visit.expectScrubbed(invitationPath);
    expect(calls).toHaveLength(0);
    visit.resolveAuth(true);

    const input = screen.getByLabelText<HTMLInputElement>(
      "Invitation link or secret",
    );
    expect(input.value).toBe(MOCK_INVITATION_SECRET);
    expect(calls).toHaveLength(0);
    await click(screen.getByRole("button", { name: "Join organization" }));
    expect(calls.map(({ input }) => input)).toEqual([
      expect.objectContaining({ invitationSecret: MOCK_INVITATION_SECRET }),
    ]);
    await act(async () => calls[0]!.settle());
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.contoso}`),
    );

    await act(async () => {
      window.history.pushState(null, "", invitationPath);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(
      screen.getByLabelText<HTMLInputElement>("Invitation link or secret")
        .value,
    ).toBe("");
    expect(calls).toHaveLength(1);
  });

  test("links the captured GitHub installation once after sign-in", async () => {
    const { transport, linkRequests } = await organizationPages({
      lastRole: Role.ADMIN,
    });
    const visit = openEntry(setupUrl, transport);

    visit.expectScrubbed(setupPath);
    expect(linkRequests).toHaveLength(0);
    visit.resolveAuth(true);

    await waitFor(() =>
      expect(window.location.pathname).toBe(
        `/orgs/${MOCK_IDS.globex}/integrations`,
      ),
    );
    expect(linkRequests).toMatchObject([
      {
        organizationId: MOCK_IDS.globex,
        githubInstallationId: 51000001n,
        code: "gh_code",
        state: "mock-state",
      },
    ]);
  });
});

describe("loading status during session restoration", () => {
  const loadingStatus = { name: "Loading" };
  const signInName = { name: "Sign in with Delino" };

  /** Renders the console with the auth result held, then lets a test release it. */
  function renderHeld(url: string) {
    window.history.replaceState(null, "", url);
    const queryClient = trackQueryClient(createQueryClient());
    const tree = (isLoading: boolean, isAuthenticated: boolean) => (
      <AuthContextProvider
        value={{
          isLoading,
          isAuthenticated,
          userId: isAuthenticated ? MOCK_USER : undefined,
          signIn: async () => {},
          signInFailed: false,
          signOut: async () => {},
          signOutFailed: false,
          getAccessToken: async () => "token",
        }}
      >
        <Console
          config={config}
          transport={createMockTransport()}
          queryClient={queryClient}
        />
      </AuthContextProvider>
    );
    const view = render(tree(true, false));
    return {
      release: (signedIn: boolean) => view.rerender(tree(false, signedIn)),
    };
  }

  const routes = [
    {
      name: "home",
      url: "/",
      signedIn: () => screen.findByRole("list", { name: "Your organizations" }),
    },
    {
      name: "an organization deep link",
      url: `/orgs/${MOCK_IDS.acme}/members`,
      signedIn: () =>
        screen.findByRole("heading", { name: "Members", level: 1 }),
    },
    {
      name: "the invitation page",
      url: "/invitations/accept#secret=" + MOCK_INVITATION_SECRET,
      signedIn: () =>
        screen.findByRole("heading", { name: "Accept an invitation" }),
    },
    {
      name: "the GitHub setup page",
      url: "/github/setup?installation_id=51000001&code=gh_code&state=mock-state",
      signedIn: () =>
        screen.findByRole("heading", { name: /GitHub/, level: 1 }),
    },
  ];

  test.each(routes)(
    "shows the loading status on $name, then the signed-in page",
    async (route) => {
      const held = renderHeld(route.url);
      expect(screen.getByRole("status", loadingStatus)).toBeTruthy();
      expect(screen.queryByRole("button", signInName)).toBeNull();

      held.release(true);
      expect(await route.signedIn()).toBeTruthy();
      expect(screen.queryByRole("status", loadingStatus)).toBeNull();
    },
  );

  test.each(routes)(
    "shows the loading status on $name, then the signed-out page",
    async (route) => {
      const held = renderHeld(route.url);
      expect(screen.getByRole("status", loadingStatus)).toBeTruthy();

      held.release(false);
      expect(await screen.findByRole("button", signInName)).toBeTruthy();
      expect(screen.queryByRole("status", loadingStatus)).toBeNull();
    },
  );
});
