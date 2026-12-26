// SPDX-License-Identifier: Apache-2.0
import { create, isMessage } from "@bufbuild/protobuf";
import {
  durationFromMs,
  timestampFromMs,
  timestampMs,
} from "@bufbuild/protobuf/wkt";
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
import type { DescMethodUnary, MessageInitShape } from "@bufbuild/protobuf";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
  createQueryOptions,
} from "@connectrpc/connect-query";
import {
  ApiKeyService,
  type ListApiKeysRequest,
  ListApiKeysResponseSchema,
} from "@delino/sandrun-protos/v1/api_key_pb";
import {
  AgentIntegrationService,
  DeleteAgentIntegrationRequestSchema,
  ListAgentIntegrationsRequestSchema,
  type ListAgentIntegrationsResponse,
  AgentIntegrationSchema,
  ListAgentIntegrationsResponseSchema,
  UpdateAgentIntegrationRequestSchema,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
import { AuditAction, AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import {
  AgentVendor,
  ApiKeyState,
  GitHubInstallationState,
  GuestOs,
  InvitationState,
  OwnSandLinkState,
  RequestEndReason,
  RequestState,
  Role,
  RunnerState,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  DevSessionService,
  type ListDevSessionsResponse,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  GitHubInstallOrganizationMismatchSchema,
  GitHubService,
} from "@delino/sandrun-protos/v1/github_pb";
import {
  AcceptInvitationResponseSchema,
  type ListInvitationsRequest,
  type ListMembersRequest,
  type ListMembersResponse,
  MemberService,
  type RemoveMemberRequest,
  type RevokeInvitationRequest,
} from "@delino/sandrun-protos/v1/member_pb";
import {
  type GetOrganizationResponse,
  GetOrganizationResponseSchema,
  ListOrganizationsResponseSchema,
  type Organization,
  OrganizationService,
} from "@delino/sandrun-protos/v1/organization_pb";
import {
  OwnSandLinkAlreadyExistsSchema,
  OwnSandLinkRemovalInProgressSchema,
  OwnSandLinkService,
  type RemoveOwnSandLinkRequest,
  type SetOwnSandLinkRequest,
} from "@delino/sandrun-protos/v1/ownsand_link_pb";
import {
  type CreateRunnerProfileRequest,
  CreateRunnerProfileRequestSchema,
  type ListRunnerProfilesRequest,
  type ListRunnerProfilesResponse,
  RunnerProfileService,
  type UpdateRunnerProfileRequest,
  UpdateRunnerProfileRequestSchema,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  type ListRequestsRequest,
  type ListRequestsResponseSchema,
  type ListRunnersRequest,
  type ListRunnersResponse,
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import {
  type InfiniteData,
  isCancelledError,
  onlineManager,
  QueryClient,
} from "@tanstack/react-query";
import { toast } from "delino-ui/toast";
import { StrictMode } from "react";
import { completeListFixture } from "../e2e/complete-list-fixture.ts";
import {
  DEV_SESSION_REFRESH_CASES,
  devSessionRefreshFixture,
} from "../e2e/dev-session-refresh-fixture.ts";
import {
  integrationOpenings,
  integrationPermissionFixture,
} from "../e2e/integration-permission-fixture.ts";
import {
  MEMBER_SESSION_LABEL,
  REMOVED_MEMBER_ID,
  memberRemovalFixture,
} from "../e2e/member-removal-fixture.ts";
import {
  organizationCreationFixture,
  OrganizationCreationMode,
} from "../e2e/organization-creation-fixture.ts";
import { omitOrganizationResponse } from "../e2e/organization-response-fixture.ts";
import { ACME_UUID_SPELLINGS } from "../e2e/organization-switcher-fixture.ts";
import { pagedProfileIntegrations } from "../e2e/profile-integration-fixture.ts";
import { requestCancellationFixture } from "../e2e/request-cancellation-fixture.ts";
import { runnerGroupFixture } from "../e2e/runner-group-transport.ts";
import {
  linkedSetupTransport,
  setupWithGitHubInstallations,
} from "../e2e/setup-guidance-fixture.ts";
import {
  editProfile,
  ownSessionDelete,
  runnerDelete,
  type WorkListMode,
  workDialogOpenings,
  workDialogPermissionFixture,
} from "../e2e/work-dialog-permission-fixture.ts";
import {
  createQueryClient,
  invalidateServices,
  MAX_PAGE_SIZE,
  PAGE_SIZE,
} from "./api.ts";
import { Console } from "./App.tsx";
import type { InitialLanguage } from "delino-i18n/react";
import { formatTime } from "./format.ts";
import { I18nProvider, loadInitialLanguage, useI18n } from "./i18n.ts";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { ErrorNotice } from "./components/ui.tsx";
import { AuthMode } from "./config.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_INVITATION_SECRET,
  MOCK_USER,
  type MockTransportOptions,
} from "./mock/mock-api.ts";
import { organizationPages } from "./mock/organization-pages.ts";
import { externalNavigation } from "./navigation.ts";
import { refreshRunnerProfiles } from "./runner-profiles.ts";
import { getVerifiedCodexGuestOses } from "./verified-codex-guest-oses.ts";
import * as actualCodexGuestOses from "./verified-codex-guest-oses.ts" with {
  rstest: "importActual",
};

rs.mock(import("./verified-codex-guest-oses.ts"), () => ({
  getVerifiedCodexGuestOses: rs.fn(
    actualCodexGuestOses.getVerifiedCodexGuestOses,
  ),
}));

/**
 * The query clients that the current test created. React Query keeps an
 * unused query or mutation for its `gcTime` (5 minutes by default) behind a
 * pending timer. The timer keeps the entry, its cached responses and, through
 * the query and mutation functions, the transport and its mock state
 * reachable after the render unmounts. This file runs in less time than that,
 * so without `clearQueryClients` the worker heap keeps every client of every
 * test and runs out of memory.
 */
const queryClients = new Set<QueryClient>();

function trackQueryClient(queryClient: QueryClient): QueryClient {
  queryClients.add(queryClient);
  return queryClient;
}

async function clearQueryClients() {
  const clients = [...queryClients];
  queryClients.clear();
  for (const queryClient of clients) {
    // A read that is still in flight (a held page, or a fixture that ended on
    // an early assertion failure) schedules a new gc timer for its query in
    // its finalizer when it settles, even after `clear` destroyed the query.
    // Cancel and settle every active read first, so that nothing settles
    // after the cache is cleared.
    await queryClient.cancelQueries();
    // `MutationCache.clear` drops mutations without cancelling their gc
    // timers, so destroy each mutation first.
    for (const mutation of queryClient.getMutationCache().getAll()) {
      mutation.destroy();
    }
    // `QueryCache.clear` destroys each query, which cancels its gc timer.
    queryClient.clear();
  }
}

const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

type I18nState = ReturnType<typeof useI18n>;

/** Reports the latest i18n state to a test. */
function I18nProbe({ onState }: { onState: (state: I18nState) => void }) {
  onState(useI18n());
  return null;
}

function renderConsole(
  path: string,
  options: {
    signedIn?: boolean;
    signIn?: Auth["signIn"];
    transport?: Transport;
    mock?: MockTransportOptions;
    staleTime?: number;
    /** Renders inside the real I18nProvider and hands out its state. */
    i18n?: { initial: InitialLanguage; onState: (state: I18nState) => void };
  } = {},
) {
  window.history.replaceState(null, "", path);
  const signedIn = options.signedIn ?? true;
  const auth: Auth = {
    isLoading: false,
    isAuthenticated: signedIn,
    userId: signedIn ? MOCK_USER : undefined,
    signIn: options.signIn ?? (async () => {}),
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  const queryClient = trackQueryClient(
    new QueryClient({
      defaultOptions: {
        queries: { retry: false, staleTime: options.staleTime },
        mutations: { retry: false },
      },
    }),
  );
  const consoleElement = (
    <AuthContextProvider value={auth}>
      <Console
        config={config}
        transport={options.transport ?? createMockTransport(options.mock)}
        queryClient={queryClient}
      />
    </AuthContextProvider>
  );
  const i18n = options.i18n;
  render(
    i18n === undefined ? (
      consoleElement
    ) : (
      <I18nProvider initial={i18n.initial}>
        <I18nProbe onState={i18n.onState} />
        {consoleElement}
      </I18nProvider>
    ),
  );
  return queryClient;
}

async function settle(ms = 40) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

/**
 * Keeps a dialog mounted after it closes, as a browser does while the exit
 * animation runs. React ignores a click on a button that it already removed, so
 * a test needs this to click a button of a dismissed dialog and reach its
 * handler. Call it while the dialog is open, and call the returned function to
 * end the animation, which removes the dialog.
 */
function holdDialogExit(dialog: HTMLElement) {
  let finish = () => {};
  const animation = {
    finished: new Promise<void>((resolve) => {
      finish = resolve;
    }),
  } as unknown as Animation;
  dialog.getAnimations = () => [animation];
  // The UI SDK also ends the exit on a timer for the longest CSS duration.
  // happy-dom computes empty durations, which would end the exit at once.
  Object.assign(dialog.style, {
    transitionDuration: "60s",
    transitionDelay: "0s",
    animationDuration: "0s",
    animationDelay: "0s",
  });
  return async () => {
    await act(async () => finish());
    await waitFor(() => expect(dialog.isConnected).toBe(false));
  };
}

/** A dismissed dialog that is still mounted, as `holdDialogExit` keeps it. */
async function waitForDialogExit(dialog: HTMLElement) {
  await waitFor(() => expect(dialog.hasAttribute("data-closed")).toBe(true));
  // Let due timers run to show that the animation still holds the dialog.
  await settle();
  expect(dialog.isConnected).toBe(true);
}

/**
 * Pages render these form dialogs only while they are open. A dismissal removes
 * such a form at once and leaves no control that could submit. The other dialogs
 * stay mounted while they exit, and their handlers still run.
 */
const UNMOUNTED_ON_DISMISSAL: ReadonlySet<string> = new Set([
  "Create a runner profile",
  editProfile.title,
  "Change the runner group",
  "Create an agent integration",
  "Edit cursor-team",
]);

async function type(element: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

async function refetch(queryClient: QueryClient) {
  await act(async () => {
    await queryClient.refetchQueries({ type: "active" });
  });
}

/**
 * Changes the cached organization roster and clicks a confirmation in one
 * synchronous step. React cannot commit the cache change before the click
 * handler runs, so the dialog still renders the former roster while the query
 * cache already holds the new one.
 */
type RosterChange =
  "terminal error" | "absent target" | "owner target" | "no data";

async function confirmAfterRosterChange(
  queryClient: QueryClient,
  change: RosterChange,
  targetUserId: string,
  confirm: HTMLElement,
) {
  const [query, ...others] = queryClient.getQueryCache().findAll({
    predicate: (candidate) =>
      (candidate.queryKey[1] as { methodName?: string } | undefined)
        ?.methodName === "ListMembers",
  });
  if (!query || others.length > 0) {
    throw new Error("expected exactly one cached roster");
  }
  await act(async () => {
    switch (change) {
      case "terminal error":
        query.setState({
          status: "error",
          error: new ConnectError("access revoked", Code.PermissionDenied),
        });
        break;
      case "no data":
        query.setState({ status: "pending", data: undefined, error: null });
        break;
      case "absent target":
      case "owner target":
        queryClient.setQueryData<InfiniteData<ListMembersResponse>>(
          query.queryKey,
          (former) =>
            former && {
              ...former,
              pages: former.pages.map((page) => ({
                ...page,
                members:
                  change === "absent target"
                    ? page.members.filter((m) => m.userId !== targetUserId)
                    : page.members.map((m) =>
                        m.userId === targetUserId
                          ? { ...m, role: Role.OWNER }
                          : m,
                      ),
              })),
            },
        );
        break;
    }
    fireEvent.click(confirm);
  });
  await settle();
}

/**
 * Changes the cached caller role and clicks a confirmation in one synchronous
 * step, so the click runs the callback of the render with the former role.
 */
async function confirmAfterCallerRoleChange(
  queryClient: QueryClient,
  role: Role,
  confirm: HTMLElement,
) {
  const [query, ...others] = queryClient.getQueryCache().findAll({
    predicate: (candidate) =>
      (candidate.queryKey[1] as { methodName?: string } | undefined)
        ?.methodName === "GetOrganization",
  });
  if (!query || others.length > 0) {
    throw new Error("expected exactly one cached organization");
  }
  await act(async () => {
    queryClient.setQueryData<GetOrganizationResponse>(
      query.queryKey,
      (former) =>
        former?.organization && {
          ...former,
          organization: { ...former.organization, callerRole: role },
        },
    );
    fireEvent.click(confirm);
  });
  await settle();
}

function failingTransport(
  methodName: string,
  code: Code,
  mock = createMockTransport(),
): Transport {
  return {
    ...mock,
    async unary(method, ...args) {
      if (method.name === methodName) {
        throw new ConnectError("Request failed", code);
      }
      return mock.unary(method, ...args);
    },
  };
}

function gatedTransport(methodName: string, mock = createMockTransport()) {
  const calls: {
    input: unknown;
    settle(error?: ConnectError): void;
  }[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === methodName) {
        const error = await new Promise<ConnectError | undefined>((settle) => {
          calls.push({ input: args[3], settle });
        });
        if (error) throw error;
      }
      return mock.unary(method, ...args);
    },
  };
  return { transport, calls, mock };
}

/** Every value that the console keeps in browser storage. */
/**
 * Compares the exact label text of every select option, in DOM order, with
 * the expected names. It reads the label slot only, so decorative content such
 * as the selection indicator is not part of the name, and a longer label such
 * as "Fixture organization 30" cannot satisfy the slot for
 * "Fixture organization 3".
 */
function expectOptionNames(
  options: readonly Element[],
  expectedNames: readonly string[],
) {
  expect(options).toHaveLength(expectedNames.length);
  expect(
    options.map(
      (option) =>
        option.querySelector('[data-slot="select-item-text"]')?.textContent ??
        `missing label slot: ${option.textContent}`,
    ),
  ).toEqual(expectedNames);
}

function storedText(): string {
  return JSON.stringify({ ...window.sessionStorage, ...window.localStorage });
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  await clearQueryClients();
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
    expect(document.activeElement).not.toBe(input);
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
    ).toBe("https://ownsand.delino.io");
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

describe("OwnSand link", () => {
  test("an INVALID link shows a banner on every organization route", async () => {
    for (const section of ["", "/requests", "/members"]) {
      renderConsole(`/orgs/${MOCK_IDS.northwind}${section}`);
      const banner = await screen.findByRole("alert", { name: "OwnSand link" });
      expect(banner.textContent).toContain("Dispatch has stopped");
      expect(
        within(banner)
          .getByRole("link", { name: "Go to integrations" })
          .getAttribute("href"),
      ).toBe(`/orgs/${MOCK_IDS.northwind}/integrations`);
      cleanup();
    }
  });

  test("links OwnSand with a password field that is cleared, then shows only when the key was set", async () => {
    renderConsole(`/orgs/${MOCK_IDS.globex}/integrations`);
    await click(await screen.findByRole("button", { name: "Link OwnSand" }));
    await settle(60);
    const dialog = screen.getByRole("dialog", { name: "Link OwnSand" });
    expect(document.activeElement).toBe(
      within(dialog).getByRole("textbox", { name: "OwnSand organization ID" }),
    );
    const key = dialog.querySelector<HTMLInputElement>(
      'input[type="password"]',
    );
    expect(key).not.toBeNull();
    await type(
      within(dialog).getByRole("textbox", { name: "OwnSand organization ID" }),
      "0193a000-0000-7000-8000-00000000aaaa",
    );
    await type(key!, "osk_secret_value_123");
    await click(within(dialog).getByRole("button", { name: "Link" }));
    await settle(80);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(await screen.findByText(/^Set at /)).toBeTruthy();
    expect(document.body.textContent).not.toContain("osk_secret_value_123");
    expect(storedText()).not.toContain("osk_secret_value_123");
    // The replace dialog opens empty and focuses its only input.
    await click(screen.getByRole("button", { name: "Replace API key" }));
    await settle(60);
    const replace = screen.getByRole("dialog", { name: "Replace the API key" });
    const input = replace.querySelector<HTMLInputElement>(
      'input[type="password"]',
    )!;
    expect(input.value).toBe("");
    expect(document.activeElement).toBe(input);
    await act(async () => {
      fireEvent.keyDown(replace, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  test.each([
    ["Replace API key", "Replace the API key", "Replace key", "SetOwnSandLink"],
    [
      "Remove link",
      "Remove the OwnSand link?",
      "Remove link",
      "RemoveOwnSandLink",
    ],
  ] as const)(
    "%s resets only this organization's capacity and discards a late response",
    async (opener, title, submit, method) => {
      const transport = createMockTransport();
      const organizationId = MOCK_IDS.acme;
      const queryClient = renderConsole(
        `/orgs/${organizationId}/integrations`,
        {
          transport,
          staleTime: 10_000,
        },
      );
      const capacity = createQueryOptions(
        WorkService.method.getCapacity,
        { organizationId },
        { transport },
      );
      const former = await queryClient.fetchQuery(capacity);
      expect(former.devices.length).toBeGreaterThan(0);
      const unaffected = [
        createQueryOptions(
          WorkService.method.getCapacity,
          { organizationId: MOCK_IDS.northwind },
          { transport },
        ),
        createQueryOptions(
          WorkService.method.getCapacity,
          { organizationId },
          { transport: createMockTransport() },
        ),
      ];
      for (const { queryKey } of unaffected) {
        queryClient.setQueryData(queryKey, former);
      }
      const runners = createQueryOptions(
        WorkService.method.listRunners,
        { organizationId },
        { transport },
      );
      const runnerList = await queryClient.fetchQuery(runners);
      let releaseFormerCapacity!: () => void;
      const formerCapacity = new Promise<typeof former>((resolve) => {
        releaseFormerCapacity = () => resolve(former);
      });
      const pending = queryClient
        .fetchQuery({
          ...capacity,
          staleTime: 0,
          queryFn: () => formerCapacity,
        })
        .catch((error: unknown) => error);
      expect(queryClient.getQueryState(capacity.queryKey)?.fetchStatus).toBe(
        "fetching",
      );

      await click(await screen.findByRole("button", { name: opener }));
      const role = method === "SetOwnSandLink" ? "dialog" : "alertdialog";
      const dialog = within(await screen.findByRole(role, { name: title }));
      if (method === "SetOwnSandLink") {
        await type(dialog.getByLabelText("OwnSand API key"), "osk_fixture");
      }
      await click(dialog.getByRole("button", { name: submit }));
      await waitFor(() =>
        expect(screen.queryByRole(role, { name: title })).toBeNull(),
      );

      expect(queryClient.getQueryData(capacity.queryKey)).toBeUndefined();
      releaseFormerCapacity();
      expect(isCancelledError(await pending)).toBe(true);
      expect(queryClient.getQueryData(capacity.queryKey)).toBeUndefined();
      for (const { queryKey } of unaffected) {
        expect(queryClient.getQueryData(queryKey)).toBe(former);
        expect(queryClient.getQueryState(queryKey)?.isInvalidated).toBe(false);
      }
      expect(queryClient.getQueryData(runners.queryKey)).toBe(runnerList);
      expect(queryClient.getQueryState(runners.queryKey)?.isInvalidated).toBe(
        false,
      );
    },
  );

  test("a rejected key replacement keeps the cached capacity", async () => {
    const transport = failingTransport("SetOwnSandLink", Code.PermissionDenied);
    const organizationId = MOCK_IDS.acme;
    const queryClient = renderConsole(`/orgs/${organizationId}/integrations`, {
      transport,
      staleTime: 10_000,
    });
    const { queryKey, ...options } = createQueryOptions(
      WorkService.method.getCapacity,
      { organizationId },
      { transport },
    );
    const former = await queryClient.fetchQuery({ queryKey, ...options });

    await click(await screen.findByRole("button", { name: "Replace API key" }));
    const dialog = within(
      await screen.findByRole("dialog", { name: "Replace the API key" }),
    );
    await type(dialog.getByLabelText("OwnSand API key"), "osk_bad_fixture");
    await click(dialog.getByRole("button", { name: "Replace key" }));

    expect(await dialog.findByRole("alert")).toBeTruthy();
    expect(queryClient.getQueryData(queryKey)).toBe(former);
    expect(queryClient.getQueryState(queryKey)?.isInvalidated).toBe(false);
  });

  function renderLinkFixture(i18n?: {
    initial: InitialLanguage;
    onState: (state: I18nState) => void;
  }) {
    const mock = createMockTransport();
    let target: string | undefined = MOCK_IDS.ownsandAcme;
    let createTime = { seconds: 1_700_000_000n, nanos: 0 };
    let linkId: string = MOCK_IDS.ownsandAcmeLink;
    const readLink = rs.fn(() => {
      if (target === undefined) return {};
      return {
        link: {
          organizationId: MOCK_IDS.acme,
          ownsandLinkId: linkId,
          ownsandOrganizationId: target,
          state: OwnSandLinkState.ACTIVE,
          credentialSet: true,
          createTime,
        },
      };
    });
    const writes: SetOwnSandLinkRequest[] = [];
    const removals: RemoveOwnSandLinkRequest[] = [];
    const linkTransport = createRouterTransport((router) => {
      router.service(OwnSandLinkService, {
        getOwnSandLink: readLink,
        setOwnSandLink(request) {
          writes.push(request);
          return {};
        },
        removeOwnSandLink(request) {
          removals.push(request);
          target = undefined;
          return {};
        },
      });
    });
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      i18n,
      transport: {
        ...mock,
        unary(method, ...args) {
          return method.parent === OwnSandLinkService
            ? linkTransport.unary(method, ...args)
            : mock.unary(method, ...args);
        },
      },
    });
    return {
      writes,
      removals,
      readLink,
      async refresh(next: string | undefined, creationNanos = 0) {
        target = next;
        createTime = { ...createTime, nanos: creationNanos };
        linkId =
          next === MOCK_IDS.ownsandAcme && creationNanos === 0
            ? MOCK_IDS.ownsandAcmeLink
            : MOCK_IDS.ownsandNorthwindLink;
        await act(() => invalidateServices(queryClient, OwnSandLinkService));
      },
    };
  }

  test("resets only this organization's work list pages after a dismissed removal succeeds", async () => {
    const mock = createMockTransport();
    const otherTransport = createMockTransport();
    let completeRemoval!: () => void;
    const removal = new Promise<void>((resolve) => {
      completeRemoval = resolve;
    });
    const removed = rs.fn();
    const link = createClient(OwnSandLinkService, mock);
    const delayedLink = createRouterTransport((router) => {
      router.rpc(
        OwnSandLinkService.method.removeOwnSandLink,
        async (request) => {
          removed();
          await removal;
          return link.removeOwnSandLink(request);
        },
      );
    });
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        return (
          method.name === OwnSandLinkService.method.removeOwnSandLink.name
            ? delayedLink
            : mock
        ).unary(method, ...args);
      },
    };
    const client = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport,
      staleTime: Infinity,
    });

    const resetKeys = [];
    const preservedKeys = [];
    const methods: DescMethodUnary[] = [
      WorkService.method.listRequests,
      WorkService.method.listRunners,
      DevSessionService.method.listDevSessions,
    ];
    for (const schema of methods) {
      for (const includeEnded of [false, true]) {
        for (const [organizationId, listTransport] of [
          [MOCK_IDS.acme, transport],
          [MOCK_IDS.northwind, transport],
          [MOCK_IDS.acme, otherTransport],
        ] as const) {
          const key = createConnectQueryKey({
            schema,
            input: { organizationId, includeEnded, pageSize: PAGE_SIZE },
            transport: listTransport,
            cardinality: "infinite",
          });
          const page = create(schema.output);
          client.setQueryData(key, {
            pages: [page, page],
            pageParams: ["", "next"],
          });
          if (organizationId === MOCK_IDS.acme && listTransport === transport) {
            resetKeys.push(key);
          } else {
            preservedKeys.push(key);
          }
        }
      }
    }
    const finiteKey = createConnectQueryKey({
      schema: WorkService.method.listRequests,
      input: { organizationId: MOCK_IDS.acme },
      transport,
      cardinality: "finite",
    });
    const finiteData = create(WorkService.method.listRequests.output);
    client.setQueryData(finiteKey, finiteData);

    await click(await screen.findByRole("button", { name: "Remove link" }));
    const dialog = screen.getByRole("alertdialog", {
      name: "Remove the OwnSand link?",
    });
    await click(within(dialog).getByRole("button", { name: "Remove link" }));
    expect(removed).toHaveBeenCalledOnce();
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    for (const key of resetKeys) {
      expect(client.getQueryData(key)?.pageParams).toEqual(["", "next"]);
    }

    completeRemoval();
    await screen.findByText("OwnSand is not linked");
    for (const key of resetKeys) {
      expect(client.getQueryData(key)).toBeUndefined();
    }
    for (const key of preservedKeys) {
      expect(client.getQueryData(key)?.pageParams).toEqual(["", "next"]);
    }
    expect(client.getQueryData(finiteKey)).toBe(finiteData);
  });

  async function openReplacement(key: string) {
    await click(await screen.findByRole("button", { name: "Replace API key" }));
    const dialog = screen.getByRole("dialog", { name: "Replace the API key" });
    const input =
      within(dialog).getByLabelText<HTMLInputElement>("OwnSand API key");
    await type(input, key);
    return {
      dialog,
      input,
      submit: within(dialog).getByRole<HTMLButtonElement>("button", {
        name: "Replace key",
      }),
    };
  }

  test.each([
    ["removed", undefined],
    ["changed", MOCK_IDS.ownsandNorthwind],
  ] as const)(
    "disables a replacement opening when the link is %s",
    async (_, next) => {
      const { writes, refresh } = renderLinkFixture();
      const { dialog, input, submit } = await openReplacement("osk_stale");

      await refresh(next);

      const notice = await within(dialog).findByRole("alert");
      expect(notice.textContent).toContain("Close this dialog and start again");
      expect(input.value).toBe("");
      expect(input.disabled).toBe(true);
      expect(submit.disabled).toBe(true);

      await refresh(MOCK_IDS.ownsandAcme);
      expect(within(dialog).getByRole("alert")).toBeTruthy();
      expect(submit.disabled).toBe(true);
      await refresh(next);

      await click(submit);
      // Simulate the form submission that Enter can trigger.
      await act(async () => fireEvent.submit(submit.form!));
      expect(writes).toHaveLength(0);

      await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

      if (next === undefined) {
        expect(
          screen.getByRole("button", { name: "Link OwnSand" }),
        ).toBeTruthy();
      } else {
        const replacement = await openReplacement("osk_fresh");
        await click(replacement.submit);
        expect(writes).toMatchObject([
          { ownsandOrganizationId: next, ownsandApiKey: "osk_fresh" },
        ]);
        await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      }
    },
  );

  test("names the Integrations page the same way in the Korean heading, navigation and stale alert", async () => {
    const initial = await loadInitialLanguage(["en-US"]);
    let i18n: I18nState | undefined;
    const { refresh } = renderLinkFixture({
      initial,
      onState: (state) => (i18n = state),
    });
    const { dialog } = await openReplacement("osk_stale");

    await act(async () => {
      await i18n!.setLanguage("ko");
    });
    await settle();
    await refresh(MOCK_IDS.ownsandNorthwind);

    const notice = await within(dialog).findByRole("alert");
    expect(notice.textContent).toContain("연동 페이지에서 다시 시작하세요.");
    expect(notice.textContent).not.toContain("통합 페이지");
    expect(screen.getByRole("heading", { name: "연동" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "연동" })).toBeTruthy();
  });

  test("replaces the key for the original organization after an unchanged refresh", async () => {
    const { writes, readLink, refresh } = renderLinkFixture();
    const { input, submit } = await openReplacement("osk_replacement");

    await refresh(MOCK_IDS.ownsandAcme);
    expect(input.value).toBe("osk_replacement");
    expect(submit.disabled).toBe(false);
    const readsBeforeSubmit = readLink.mock.calls.length;

    await click(submit);

    expect(writes).toMatchObject([
      {
        organizationId: MOCK_IDS.acme,
        ownsandOrganizationId: MOCK_IDS.ownsandAcme,
        ownsandApiKey: "osk_replacement",
        expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
      },
    ]);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(readLink.mock.calls.length).toBeGreaterThan(readsBeforeSubmit);
  });

  /**
   * A control plane whose SetOwnSandLink always fails with `failure`. After
   * the failure the link read reports the competing link, like the server.
   */
  function renderLinkConflictFixture(options: {
    linked: boolean;
    failure: ConnectError;
  }) {
    const mock = createMockTransport();
    let linked = options.linked;
    const writes: SetOwnSandLinkRequest[] = [];
    const readLink = rs.fn(() =>
      linked
        ? {
            link: {
              organizationId: MOCK_IDS.acme,
              ownsandLinkId: MOCK_IDS.ownsandAcmeLink,
              ownsandOrganizationId: MOCK_IDS.ownsandAcme,
              state: OwnSandLinkState.ACTIVE,
              credentialSet: true,
              createTime: { seconds: 1_700_000_000n, nanos: 0 },
            },
          }
        : {},
    );
    const linkTransport = createRouterTransport((router) => {
      router.service(OwnSandLinkService, {
        getOwnSandLink: readLink,
        setOwnSandLink(request) {
          writes.push(request);
          linked = true;
          throw options.failure;
        },
      });
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          return method.parent === OwnSandLinkService
            ? linkTransport.unary(method, ...args)
            : mock.unary(method, ...args);
        },
      },
    });
    return { writes, readLink };
  }

  test("explains that a removal in progress blocks a key replacement", async () => {
    const { writes, readLink } = renderLinkConflictFixture({
      linked: true,
      failure: new ConnectError(
        "the OwnSand link is being removed",
        Code.FailedPrecondition,
        undefined,
        [{ desc: OwnSandLinkRemovalInProgressSchema, value: {} }],
      ),
    });
    const { dialog, input, submit } = await openReplacement("osk_removing");
    const readsBeforeSubmit = readLink.mock.calls.length;

    await click(submit);

    const notice = await within(dialog).findByRole("alert");
    expect(notice.textContent).toContain(
      "SandRun is removing the OwnSand link",
    );
    expect(notice.textContent).not.toContain("start again");
    expect(writes).toMatchObject([
      {
        ownsandApiKey: "osk_removing",
        expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
        createOnly: false,
      },
    ]);
    expect(input.value).toBe("");
    expect(input.disabled).toBe(true);
    expect(submit.disabled).toBe(true);
    await waitFor(() =>
      expect(readLink.mock.calls.length).toBeGreaterThan(readsBeforeSubmit),
    );
    // A later refresh of the same link keeps the removal explanation.
    expect(within(dialog).getByRole("alert").textContent).toContain(
      "SandRun is removing",
    );
  });

  test("keeps the changed-link guidance for a replacement conflict without the removal detail", async () => {
    const { writes, readLink } = renderLinkConflictFixture({
      linked: true,
      failure: new ConnectError(
        "the OwnSand link changed; refresh and try again",
        Code.FailedPrecondition,
      ),
    });
    const { dialog, input, submit } = await openReplacement("osk_changed");
    const readsBeforeSubmit = readLink.mock.calls.length;

    await click(submit);

    const notice = await within(dialog).findByRole("alert");
    expect(notice.textContent).toContain("Close this dialog and start again");
    expect(notice.textContent).not.toContain("removing");
    expect(writes).toHaveLength(1);
    expect(input.value).toBe("");
    expect(input.disabled).toBe(true);
    expect(submit.disabled).toBe(true);
    await waitFor(() =>
      expect(readLink.mock.calls.length).toBeGreaterThan(readsBeforeSubmit),
    );
  });

  test("a first link request is create-only and reports a competing link without replacing it", async () => {
    const { writes, readLink } = renderLinkConflictFixture({
      linked: false,
      failure: new ConnectError(
        "the organization already has an OwnSand link; replace its key instead",
        Code.FailedPrecondition,
        undefined,
        [{ desc: OwnSandLinkAlreadyExistsSchema, value: {} }],
      ),
    });
    await click(await screen.findByRole("button", { name: "Link OwnSand" }));
    const dialog = await screen.findByRole("dialog", { name: "Link OwnSand" });
    await type(
      within(dialog).getByRole("textbox", { name: "OwnSand organization ID" }),
      MOCK_IDS.ownsandAcme,
    );
    const key =
      within(dialog).getByLabelText<HTMLInputElement>("OwnSand API key");
    await type(key, "osk_first_link");
    const submit = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Link",
    });
    const readsBeforeSubmit = readLink.mock.calls.length;

    await click(submit);

    const notice = await within(dialog).findByRole("alert");
    expect(notice.textContent).toContain("already has an OwnSand link");
    expect(notice.textContent).toContain("Replace API key");
    expect(writes).toHaveLength(1);
    expect(writes[0]).toMatchObject({
      ownsandApiKey: "osk_first_link",
      createOnly: true,
    });
    expect(writes[0].expectedOwnsandLinkId).toBeUndefined();
    expect(key.value).toBe("");
    expect(key.disabled).toBe(true);
    expect(submit.disabled).toBe(true);
    await waitFor(() =>
      expect(readLink.mock.calls.length).toBeGreaterThan(readsBeforeSubmit),
    );
    // The refresh shows the competing link, which the admin can replace.
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(
      await screen.findByRole("button", { name: "Replace API key" }),
    ).toBeTruthy();
  });

  test("a first link request keeps its form for a failed precondition without the existing-link detail", async () => {
    const { writes } = renderLinkConflictFixture({
      linked: false,
      failure: new ConnectError("Link failed", Code.FailedPrecondition),
    });
    await click(await screen.findByRole("button", { name: "Link OwnSand" }));
    const dialog = await screen.findByRole("dialog", { name: "Link OwnSand" });
    await type(
      within(dialog).getByRole("textbox", { name: "OwnSand organization ID" }),
      MOCK_IDS.ownsandAcme,
    );
    await type(within(dialog).getByLabelText("OwnSand API key"), "osk_other");
    await click(within(dialog).getByRole("button", { name: "Link" }));

    expect(await within(dialog).findByText("Link failed")).toBeTruthy();
    expect(writes).toHaveLength(1);
    expect(
      within(dialog).getByRole<HTMLButtonElement>("button", { name: "Link" })
        .disabled,
    ).toBe(false);
  });

  test("never keeps the OwnSand API key in the mutation cache", async () => {
    const mock = createMockTransport();
    const rejected = "osk_synthetic_rejected_value";
    const retried = "osk_synthetic_retried_value";
    const accepted = "osk_synthetic_accepted_value";
    const received: string[] = [];
    const linkTransport = createRouterTransport((router) => {
      router.service(OwnSandLinkService, {
        getOwnSandLink: () => ({
          link: {
            organizationId: MOCK_IDS.acme,
            ownsandLinkId: MOCK_IDS.ownsandAcmeLink,
            ownsandOrganizationId: MOCK_IDS.ownsandAcme,
            state: OwnSandLinkState.ACTIVE,
            credentialSet: true,
            createTime: { seconds: 1_700_000_000n, nanos: 0 },
          },
        }),
        setOwnSandLink(request) {
          received.push(request.ownsandApiKey);
          if (request.ownsandApiKey === rejected) {
            throw new ConnectError("Key rejected", Code.PermissionDenied);
          }
          return {};
        },
      });
    });
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          return method.parent === OwnSandLinkService
            ? linkTransport.unary(method, ...args)
            : mock.unary(method, ...args);
        },
      },
    });
    // A mutation keeps its variables after it settles, so serialize every
    // cached mutation and look for the synthetic values.
    const expectKeysAbsent = () => {
      const cached = JSON.stringify(
        queryClient
          .getMutationCache()
          .getAll()
          .map(({ options, state }) => ({
            key: options.mutationKey,
            variables: state.variables,
            context: state.context,
            data: state.data,
            error: state.error?.message,
          })),
        (_, value: unknown) =>
          typeof value === "bigint" ? value.toString() : value,
      );
      for (const key of [rejected, retried, accepted]) {
        expect(cached).not.toContain(key);
      }
    };

    const first = await openReplacement(rejected);
    await click(first.submit);
    // The rejection is shown and the dialog stays open for a retry.
    expect(await within(first.dialog).findByRole("alert")).toBeTruthy();
    expect(received).toEqual([rejected]);
    expect(first.input.value).toBe("");
    expectKeysAbsent();

    await type(first.input, retried);
    await click(first.submit);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(received).toEqual([rejected, retried]);
    expectKeysAbsent();

    const second = await openReplacement(accepted);
    await click(second.submit);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(received).toEqual([rejected, retried, accepted]);
    expectKeysAbsent();
  });

  test("removing the link needs a confirmation", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`);
    await click(await screen.findByRole("button", { name: "Remove link" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain("deletes every runner");
    await click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.getByRole("button", { name: "Remove link" })).toBeTruthy();
  });

  test.each([
    ["removed", undefined, 0],
    ["changed", MOCK_IDS.ownsandNorthwind, 0],
    ["recreated", MOCK_IDS.ownsandAcme, 1],
  ] as const)(
    "clears a removal confirmation when the link is %s",
    async (_, next, creationNanos) => {
      const { removals, refresh } = renderLinkFixture();
      await click(await screen.findByRole("button", { name: "Remove link" }));
      await screen.findByRole("alertdialog");

      await refresh(next, creationNanos);
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      expect(removals).toHaveLength(0);

      await refresh(MOCK_IDS.ownsandAcme);
      const remove = await screen.findByRole("button", { name: "Remove link" });
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(removals).toHaveLength(0);
      await click(remove);
      const fresh = await screen.findByRole("alertdialog");
      await click(within(fresh).getByRole("button", { name: "Remove link" }));
      expect(removals).toMatchObject([
        {
          organizationId: MOCK_IDS.acme,
          expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
        },
      ]);
    },
  );

  test("removes the OwnSand link once after an unchanged refresh", async () => {
    const { removals, refresh } = renderLinkFixture();
    await click(await screen.findByRole("button", { name: "Remove link" }));

    await refresh(MOCK_IDS.ownsandAcme);

    const dialog = await screen.findByRole("alertdialog");
    await click(within(dialog).getByRole("button", { name: "Remove link" }));
    expect(await screen.findByText("OwnSand is not linked")).toBeTruthy();
    expect(removals).toMatchObject([
      {
        organizationId: MOCK_IDS.acme,
        expectedOwnsandLinkId: MOCK_IDS.ownsandAcmeLink,
      },
    ]);
  });
});

describe("work management dialogs and organization role refresh", () => {
  function renderWorkDialog(
    opening: (typeof workDialogOpenings)[number],
    base = createMockTransport(),
  ) {
    const fixture = workDialogPermissionFixture(base);
    const path = `/orgs/${MOCK_IDS.acme}/${opening.page}`;
    const queryClient = renderConsole(path, { transport: fixture.transport });
    return {
      ...fixture,
      path,
      async refreshRole(role: Role) {
        const readCount = fixture.organizationReads.length;
        fixture.setRole(role);
        await act(() => invalidateServices(queryClient, OrganizationService));
        expect(fixture.organizationReads.slice(readCount)).toEqual([role]);
      },
    };
  }

  async function controls(opening: (typeof workDialogOpenings)[number]) {
    const row = await waitFor(() => {
      const match = screen
        .getAllByRole(opening.rowRole)
        .find((element) => element.textContent?.includes(opening.row));
      expect(match).toBeDefined();
      return match!;
    });
    const opener =
      opening.opener === "Create runner profile" ? screen : within(row);
    return {
      row,
      opener,
      async open() {
        await click(
          await opener.findByRole("button", {
            name: opening.opener,
          }),
        );
        return screen.findByRole(opening.role, { name: opening.title });
      },
    };
  }

  test.each(workDialogOpenings)(
    "dismisses $title when the caller loses permission",
    async (opening) => {
      const { mutations, path, refreshRole } = renderWorkDialog(opening);
      const { row, opener, open } = await controls(opening);
      const dialog = await open();
      const form = within(dialog);
      if (opening.draftDefault !== undefined) {
        await type(form.getByLabelText("Name"), "unsent-draft");
      }
      const submit = form.getByRole("button", { name: opening.action });
      const endExit = holdDialogExit(dialog);

      await refreshRole(Role.MEMBER);

      if (UNMOUNTED_ON_DISMISSAL.has(opening.title)) {
        await waitFor(() => expect(submit.isConnected).toBe(false));
      } else {
        await waitForDialogExit(dialog);
        await click(submit);
        expect(mutations).toEqual([]);
        await endExit();
      }
      expect(opener.queryByRole("button", { name: opening.opener })).toBeNull();
      expect(row.isConnected).toBe(true);
      expect(window.location.pathname).toBe(path);
      expect(mutations).toEqual([]);

      await refreshRole(Role.ADMIN);

      await opener.findByRole("button", { name: opening.opener });
      expect(
        screen.queryByRole(opening.role, { name: opening.title }),
      ).toBeNull();
      const reopened = within(await open());
      if (opening.draftDefault !== undefined) {
        expect(reopened.getByLabelText("Name")).toHaveProperty(
          "value",
          opening.draftDefault,
        );
      }
      expect(mutations).toEqual([]);
    },
  );

  test("keeps a profile draft and submits it after an admin refresh", async () => {
    const { refreshRole, mutations } = renderWorkDialog(editProfile);
    const { open } = await controls(editProfile);
    const dialog = await open();
    const form = within(dialog);
    const name = form.getByLabelText("Name");
    await type(name, "linux-build-updated");

    await refreshRole(Role.ADMIN);

    expect(screen.getByRole("dialog", { name: editProfile.title })).toBe(
      dialog,
    );
    expect(name).toHaveProperty("value", "linux-build-updated");
    await click(form.getByRole("button", { name: editProfile.action }));
    await waitFor(() => expect(mutations[0]?.result).toBeDefined());
    expect(mutations).toHaveLength(1);
    expect(mutations[0]).toMatchObject({
      method: "UpdateRunnerProfile",
      input: {
        runnerProfileId: MOCK_IDS.linuxProfile,
        profile: { name: "linux-build-updated" },
        updateMask: { paths: ["name"] },
      },
    });
    expect(mutations[0]?.error).toBeUndefined();
    expect(await screen.findByText(/linux-build-updated ·/)).toBeTruthy();
  });

  test("keeps the caller's dev session confirmation after a downgrade", async () => {
    const { refreshRole, mutations } = renderWorkDialog(ownSessionDelete);
    const { open } = await controls(ownSessionDelete);
    const dialog = await open();

    await refreshRole(Role.MEMBER);

    expect(
      screen.getByRole("alertdialog", { name: ownSessionDelete.title }),
    ).toBe(dialog);
    await click(
      within(dialog).getByRole("button", { name: ownSessionDelete.action }),
    );
    expect(mutations).toMatchObject([
      {
        method: "DeleteDevSession",
        input: { devSessionId: MOCK_IDS.queuedDev },
      },
    ]);
  });

  /**
   * Changes the selected row in the exact cached list and clicks the
   * still-connected, enabled confirmation in one synchronous step. React cannot
   * commit the cache change before the click handler runs, so this reaches the
   * submit guard that reads the fresh cache. A click on a button that the
   * browser already removed never reaches React, so it cannot do this.
   */
  async function confirmAfterListChange(
    queryClient: QueryClient,
    list: { method: "ListRunners" | "ListDevSessions"; selectedId: string },
    mode: WorkListMode,
    confirm: HTMLElement,
  ) {
    const [query, ...others] = queryClient.getQueryCache().findAll({
      predicate: (candidate) =>
        (candidate.queryKey[1] as { methodName?: string } | undefined)
          ?.methodName === list.method,
    });
    if (!query || others.length > 0) {
      throw new Error("expected exactly one cached list");
    }
    expect(confirm.isConnected).toBe(true);
    expect(confirm).toHaveProperty("disabled", false);
    await act(async () => {
      switch (mode) {
        case "active":
          break;
        case "unavailable":
          // A transient refresh failure keeps the former data behind the
          // error, as the browser fixture does.
          query.setState({
            status: "error",
            error: new ConnectError(
              "Fixture refresh failed.",
              Code.Unavailable,
            ),
          });
          break;
        default:
          if (list.method === "ListRunners") {
            queryClient.setQueryData<InfiniteData<ListRunnersResponse>>(
              query.queryKey,
              (former) =>
                former && {
                  ...former,
                  pages: former.pages.map((page) => ({
                    ...page,
                    runners:
                      mode === "missing"
                        ? page.runners.filter(
                            (runner) => runner.runnerId !== list.selectedId,
                          )
                        : page.runners.map((runner) =>
                            runner.runnerId === list.selectedId
                              ? {
                                  ...runner,
                                  state:
                                    mode === "ended"
                                      ? RunnerState.DELETED
                                      : RunnerState.DELETING,
                                }
                              : runner,
                          ),
                  })),
                },
            );
          } else {
            queryClient.setQueryData<InfiniteData<ListDevSessionsResponse>>(
              query.queryKey,
              (former) =>
                former && {
                  ...former,
                  pages: former.pages.map((page) => ({
                    ...page,
                    devSessions:
                      mode === "missing"
                        ? page.devSessions.filter(
                            (session) =>
                              session.devSessionId !== list.selectedId,
                          )
                        : page.devSessions.map((session) =>
                            session.devSessionId === list.selectedId
                              ? { ...session, state: RequestState.ENDED }
                              : session,
                          ),
                  })),
                },
            );
          }
      }
      fireEvent.click(confirm);
    });
    await settle();
  }

  for (const { opening, list, modes } of [
    {
      opening: runnerDelete,
      list: { method: "ListRunners", selectedId: MOCK_IDS.warmRunner },
      modes: ["ended", "missing", "deleting"],
    },
    {
      opening: ownSessionDelete,
      list: { method: "ListDevSessions", selectedId: MOCK_IDS.queuedDev },
      modes: ["ended", "missing"],
    },
  ] as const) {
    test.each(modes)(
      `submits no ${opening.page} deletion when the cached row is %s before the dialog closes`,
      async (mode) => {
        const { mutations, ...fixture } = workDialogPermissionFixture(
          createMockTransport(),
        );
        const queryClient = renderConsole(
          `/orgs/${MOCK_IDS.acme}/${opening.page}`,
          {
            transport: fixture.transport,
          },
        );
        const { open } = await controls(opening);
        const dialog = await open();
        const confirm = within(dialog).getByRole("button", {
          name: opening.action,
        });

        await confirmAfterListChange(queryClient, list, mode, confirm);

        expect(mutations).toEqual([]);
        await waitFor(() => expect(dialog.isConnected).toBe(false));
        expect(mutations).toEqual([]);
      },
    );

    test.each(["active", "unavailable"] as const)(
      `submits the ${opening.page} deletion when the cached row stays %s`,
      async (mode) => {
        const { mutations, ...fixture } = workDialogPermissionFixture(
          createMockTransport(),
        );
        const queryClient = renderConsole(
          `/orgs/${MOCK_IDS.acme}/${opening.page}`,
          {
            transport: fixture.transport,
          },
        );
        const { open } = await controls(opening);
        const dialog = await open();
        const confirm = within(dialog).getByRole("button", {
          name: opening.action,
        });

        await confirmAfterListChange(queryClient, list, mode, confirm);

        expect(mutations).toMatchObject([
          opening.page === "runners"
            ? { method: "DeleteRunner", input: { runnerId: list.selectedId } }
            : {
                method: "DeleteDevSession",
                input: { devSessionId: list.selectedId },
              },
        ]);
      },
    );
  }

  test("refreshes profiles when a save sent before the downgrade succeeds", async () => {
    const { transport, calls } = gatedTransport("UpdateRunnerProfile");
    const { refreshRole } = renderWorkDialog(editProfile, transport);
    const { open } = await controls(editProfile);
    const dialog = await open();
    const form = within(dialog);
    await type(form.getByLabelText("Name"), "linux-build-updated");
    await click(form.getByRole("button", { name: editProfile.action }));
    expect(calls).toHaveLength(1);

    await refreshRole(Role.MEMBER);
    await waitFor(() => expect(dialog.isConnected).toBe(false));
    await act(async () => calls[0].settle());

    expect(await screen.findByText(/linux-build-updated ·/)).toBeTruthy();
    expect(calls).toHaveLength(1);
  });
});

describe("integrations", () => {
  test.each(["success", "rejected"] as const)(
    "scopes work cache resets after GitHub unlink (%s)",
    async (result) => {
      const mock = createMockTransport();
      const { transport, calls } = gatedTransport(
        GitHubService.method.unlinkGitHubInstallation.name,
        mock,
      );
      const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
        transport,
        staleTime: Infinity,
      });
      function prime(
        schema: DescMethodUnary,
        organizationId: string,
        includeEnded: boolean,
        scopedTransport = transport,
      ) {
        const queryKey = createConnectQueryKey({
          schema,
          input: { organizationId, includeEnded, pageSize: PAGE_SIZE },
          pageParamKey: "pageToken",
          transport: scopedTransport,
          cardinality: "infinite",
        });
        const cachedPages = {
          pages: [create(schema.output), create(schema.output)],
          pageParams: ["", "next"],
        };
        queryClient.setQueryData(queryKey, cachedPages);
        return { queryKey, cachedPages };
      }

      const requests = WorkService.method.listRequests;
      const runners = WorkService.method.listRunners;
      const affected = [requests, runners].flatMap((method) => [
        prime(method, MOCK_IDS.acme, false),
        prime(method, MOCK_IDS.acme, true),
      ]);
      const unaffected = [
        prime(requests, MOCK_IDS.northwind, false),
        prime(runners, MOCK_IDS.northwind, true),
        prime(requests, MOCK_IDS.acme, true, mock),
        prime(runners, MOCK_IDS.acme, false, mock),
        prime(DevSessionService.method.listDevSessions, MOCK_IDS.acme, true),
      ];
      const installation = (
        await screen.findByText("acme-robotics · Active")
      ).closest("li")!;
      await click(within(installation).getByRole("button", { name: "Unlink" }));
      const dialog = await screen.findByRole("alertdialog", {
        name: "Unlink acme-robotics?",
      });
      const submit = within(dialog).getByRole<HTMLButtonElement>("button", {
        name: "Unlink",
      });
      await click(submit);
      expect(calls).toHaveLength(1);
      for (const { queryKey, cachedPages } of affected) {
        expect(queryClient.getQueryData(queryKey)).toBe(cachedPages);
      }

      if (result === "rejected") {
        await act(() =>
          calls[0].settle(
            new ConnectError("Unlink rejected", Code.FailedPrecondition),
          ),
        );
        expect(await within(dialog).findByText("Unlink rejected")).toBeTruthy();
        expect(submit.disabled).toBe(false);
        expect(installation.isConnected).toBe(true);
      } else {
        await act(() => calls[0].settle());
        await waitFor(() => expect(installation.isConnected).toBe(false));
      }

      for (const { queryKey, cachedPages } of affected) {
        expect(queryClient.getQueryData(queryKey)).toBe(
          result === "success" ? undefined : cachedPages,
        );
      }
      for (const { queryKey, cachedPages } of unaffected) {
        expect(queryClient.getQueryData(queryKey)).toBe(cachedPages);
      }
    },
  );

  function renderIntegrationPermissionFixture(unlinked = false) {
    const fixture = integrationPermissionFixture(
      createMockTransport(),
      unlinked,
    );
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport: fixture.transport,
    });
    return {
      ...fixture,
      async refreshRole(role: Role) {
        const readCount = fixture.organizationReads.length;
        fixture.setRole(role);
        await act(() => invalidateServices(queryClient, OrganizationService));
        expect(fixture.organizationReads.slice(readCount)).toEqual([role]);
      },
    };
  }

  async function openIntegrationDialog(
    opening: (typeof integrationOpenings)[number],
  ) {
    const scope = opening.row
      ? within((await screen.findByText(opening.row)).closest("li")!)
      : screen;
    await click(await scope.findByRole("button", { name: opening.opener }));
    return screen.findByRole(opening.role, { name: opening.title });
  }

  test.each(integrationOpenings)(
    "closes $title on loss of integration management access",
    async (opening) => {
      const { mutations, refreshRole } = renderIntegrationPermissionFixture(
        opening.opener === "Link OwnSand",
      );
      const dialog = await openIntegrationDialog(opening);
      const form = within(dialog);
      if (opening.draftField) {
        await type(form.getByLabelText(opening.draftField), "unsent-draft");
      }
      if (opening.credential) {
        await type(
          form.getByLabelText(opening.credential),
          "synthetic-unsent-key",
        );
      }
      const submit = form.getByRole("button", { name: opening.action });
      if (opening.opener === "Change runner group") {
        await form.findByRole("combobox", { name: "Runner group" });
      }
      const endExit = holdDialogExit(dialog);

      await refreshRole(Role.MEMBER);
      if (UNMOUNTED_ON_DISMISSAL.has(opening.title)) {
        await waitFor(() => expect(submit.isConnected).toBe(false));
      } else {
        await waitForDialogExit(dialog);
        await click(submit);
        expect(mutations).toEqual([]);
        await endExit();
      }
      expect(screen.queryByRole(opening.role)).toBeNull();
      expect(
        screen.getByRole("heading", { name: "Integrations" }),
      ).toBeTruthy();
      expect(
        screen.queryByRole("button", { name: "Connect GitHub" }),
      ).toBeNull();
      expect(
        screen.getByText(
          opening.opener === "Link OwnSand"
            ? "OwnSand is not linked"
            : MOCK_IDS.ownsandAcme,
        ),
      ).toBeTruthy();
      expect(screen.getByText("acme-robotics · Active")).toBeTruthy();
      expect(screen.getByText("cursor-team · Cursor")).toBeTruthy();
      expect(mutations).toEqual([]);

      await refreshRole(Role.ADMIN);
      await screen.findByRole("button", { name: "Connect GitHub" });
      expect(screen.queryByRole(opening.role)).toBeNull();
      const reopened = within(await openIntegrationDialog(opening));
      if (opening.credential) {
        expect(
          reopened.getByLabelText<HTMLInputElement>(opening.credential).value,
        ).toBe("");
      }
      if (opening.draftField) {
        expect(
          reopened.getByLabelText<HTMLInputElement>(opening.draftField).value,
        ).toBe("");
      }
      expect(mutations).toEqual([]);
    },
  );

  test("keeps a valid credential draft across an admin refresh and submits it once", async () => {
    const { mutations, refreshRole } = renderIntegrationPermissionFixture();
    const opening = integrationOpenings.find(
      ({ opener }) => opener === "Replace API key",
    )!;
    const dialog = await openIntegrationDialog(opening);
    const form = within(dialog);
    const key = form.getByLabelText<HTMLInputElement>("OwnSand API key");
    await type(key, "osk_synthetic_replacement");

    await refreshRole(Role.ADMIN);

    expect(screen.getByRole("dialog", { name: opening.title })).toBe(dialog);
    expect(key.value).toBe("osk_synthetic_replacement");
    expect(mutations).toEqual([]);
    await click(form.getByRole("button", { name: opening.action }));
    expect(mutations).toEqual(["SetOwnSandLink"]);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  test("translates visible agent integration errors when the language changes", async () => {
    const initial = await loadInitialLanguage(["en-US"]);
    let i18n: I18nState | undefined;
    const { transport, calls } = gatedTransport("CreateAgentIntegration");
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport,
      i18n: { initial, onState: (state) => (i18n = state) },
    });
    await click(
      await screen.findByRole("button", { name: "Create agent integration" }),
    );
    const form = within(
      await screen.findByRole("dialog", {
        name: "Create an agent integration",
      }),
    );
    await click(form.getByRole("combobox", { name: "Vendor" }));
    await click(await screen.findByRole("option", { name: "Cursor" }));
    // A blank name, pool name and credential: one error with a limit, one with
    // no value and one that names a credential.
    await click(form.getByRole("button", { name: "Create integration" }));
    expect(form.getByText("Enter a name of 1 to 64 characters.")).toBeTruthy();
    expect(
      form.getByText("Enter the Cursor self-hosted pool name."),
    ).toBeTruthy();
    expect(form.getByText("Enter the service account API key.")).toBeTruthy();

    await act(async () => {
      await i18n!.setLanguage("ko");
    });
    await settle();

    // The dialog stays open with its draft and shows the Korean errors.
    const korean = within(
      await screen.findByRole("dialog", { name: "에이전트 연동 만들기" }),
    );
    expect(korean.getByText("이름은 1~64자로 입력하세요.")).toBeTruthy();
    expect(
      korean.getByText("Cursor 자체 호스팅 풀 이름을 입력하세요."),
    ).toBeTruthy();
    expect(korean.getByText("서비스 계정 API 키를 입력하세요.")).toBeTruthy();
    expect(
      korean.getByRole("combobox", { name: "공급업체" }).textContent,
    ).toContain("Cursor");
    expect(
      screen.queryByText("Enter a name of 1 to 64 characters."),
    ).toBeNull();
    expect(
      screen.queryByText("Enter the Cursor self-hosted pool name."),
    ).toBeNull();
    expect(screen.queryByText("Enter the service account API key.")).toBeNull();
    expect(calls).toHaveLength(0);
  });

  describe("stale agent integration dialogs", () => {
    const stale = [
      {
        action: "Edit",
        title: "Edit cursor-team",
        role: "dialog",
        submit: "Save changes",
        mutation: "UpdateAgentIntegration",
      },
      {
        action: "Delete",
        title: "Delete cursor-team?",
        role: "alertdialog",
        submit: "Delete integration",
        mutation: "DeleteAgentIntegration",
      },
    ] as const;
    const cursorRow = "cursor-team · Cursor";

    /** Renders the integrations page over a list that tests can change. */
    function renderChangingIntegrationList(
      mockOptions: MockTransportOptions = {},
    ) {
      const mock = createMockTransport(mockOptions);
      const mutations: string[] = [];
      const hidden = new Set<string>();
      let continuationGate: Promise<void> | undefined;
      const transport: Transport = {
        ...mock,
        async unary(method, signal, timeout, header, input, context) {
          if (
            method.name === "UpdateAgentIntegration" ||
            method.name === "DeleteAgentIntegration"
          ) {
            mutations.push(method.name);
          }
          const request = create(method.input, input);
          const isContinuation =
            isMessage(request, ListAgentIntegrationsRequestSchema) &&
            request.pageToken !== "";
          if (isContinuation) await continuationGate;
          const response = await mock.unary(
            method,
            signal,
            timeout,
            header,
            input,
            context,
          );
          if (
            isMessage(response.message, ListAgentIntegrationsResponseSchema)
          ) {
            response.message.integrations =
              response.message.integrations.filter(
                ({ agentIntegrationId }) => !hidden.has(agentIntegrationId),
              );
          }
          return response;
        },
      };
      const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
        transport,
      });
      return {
        queryClient,
        mutations,
        hide: (id: string) => hidden.add(id),
        holdContinuation() {
          let release = () => {};
          continuationGate = new Promise((resolve) => {
            release = resolve;
          });
          return () => {
            release();
            continuationGate = undefined;
          };
        },
      };
    }

    function cachedIntegrationList(queryClient: QueryClient) {
      const [query, ...others] = queryClient.getQueryCache().findAll({
        predicate: (candidate) =>
          (candidate.queryKey[1] as { methodName?: string } | undefined)
            ?.methodName === "ListAgentIntegrations",
      });
      if (!query || others.length > 0) {
        throw new Error("expected exactly one cached integration list");
      }
      return query;
    }

    async function openStaleDialog(opening: (typeof stale)[number]) {
      const row = (await screen.findByText(cursorRow)).closest("li")!;
      await click(within(row).getByRole("button", { name: opening.action }));
      const dialog = await screen.findByRole(opening.role, {
        name: opening.title,
      });
      if (opening.action === "Edit") {
        await type(within(dialog).getByLabelText("Name"), "cursor-renamed");
      }
      return dialog;
    }

    test.each(stale)(
      "closes the $action dialog when a complete refresh omits the integration",
      async (opening) => {
        const { queryClient, mutations, hide } =
          renderChangingIntegrationList();
        const dialog = await openStaleDialog(opening);

        hide(MOCK_IDS.cursorIntegration);
        await refetch(queryClient);

        await waitFor(() => expect(dialog.isConnected).toBe(false));
        expect(screen.queryByRole(opening.role)).toBeNull();
        expect(screen.queryByText(cursorRow)).toBeNull();
        expect(screen.getByText("codex-prod · OpenAI Codex")).toBeTruthy();
        expect(mutations).toEqual([]);
      },
    );

    test.each(stale)(
      "sends no $action mutation when the cache omits the integration before React renders",
      async (opening) => {
        const { queryClient, mutations } = renderChangingIntegrationList();
        const dialog = await openStaleDialog(opening);
        const submit = within(dialog).getByRole("button", {
          name: opening.submit,
        });
        const query = cachedIntegrationList(queryClient);

        await act(async () => {
          queryClient.setQueryData<InfiniteData<ListAgentIntegrationsResponse>>(
            query.queryKey,
            (former) =>
              former && {
                ...former,
                pages: former.pages.map((page) => ({
                  ...page,
                  integrations: page.integrations.filter(
                    ({ agentIntegrationId }) =>
                      agentIntegrationId !== MOCK_IDS.cursorIntegration,
                  ),
                })),
              },
          );
          fireEvent.click(submit);
        });
        await settle();

        expect(mutations).toEqual([]);
        await waitFor(() => expect(dialog.isConnected).toBe(false));
      },
    );

    test.each(stale)(
      "keeps the $action dialog open and usable while a partial page cannot prove absence",
      async (opening) => {
        const { queryClient, mutations, holdContinuation } =
          renderChangingIntegrationList({ agentIntegrationPageSize: 1 });
        const dialog = await openStaleDialog(opening);
        const release = holdContinuation();
        try {
          const query = cachedIntegrationList(queryClient);
          await act(async () => {
            // Leave only the first page, which names a continuation token.
            queryClient.setQueryData<
              InfiniteData<ListAgentIntegrationsResponse>
            >(
              query.queryKey,
              (former) =>
                former && {
                  pages: former.pages.slice(0, 1),
                  pageParams: former.pageParams.slice(0, 1),
                },
            );
          });
          await settle();
          expect(screen.queryByText(cursorRow)).toBeNull();
          expect(dialog.isConnected).toBe(true);

          await click(
            within(dialog).getByRole("button", { name: opening.submit }),
          );
          expect(mutations).toEqual([opening.mutation]);
        } finally {
          await act(async () => release());
        }
      },
    );
  });

  function renderCreateIntegrationFixture({ holdFirstPage = false } = {}) {
    const { transport, calls } = gatedTransport("CreateAgentIntegration");
    const listRequested = rs.fn();
    let releaseFirstPage = () => {};
    const firstPage = new Promise<void>((resolve) => {
      releaseFirstPage = resolve;
    });
    renderConsole(`/orgs/${MOCK_IDS.globex}/integrations`, {
      staleTime: 10_000,
      transport: {
        ...transport,
        async unary(method, ...args) {
          const response = await transport.unary(method, ...args);
          const request = create(method.input, args[3]);
          if (
            isMessage(request, ListAgentIntegrationsRequestSchema) &&
            request.pageSize === MAX_PAGE_SIZE
          ) {
            listRequested(request);
            if (holdFirstPage && listRequested.mock.calls.length === 1) {
              // Hold the response after the mock has captured the empty page.
              await firstPage;
            }
          }
          return response;
        },
      },
    });
    return { calls, listRequested, releaseFirstPage };
  }

  async function submitFirstIntegration() {
    await click(
      await screen.findByRole("button", { name: "Create agent integration" }),
    );
    const form = within(
      screen.getByRole("dialog", { name: "Create an agent integration" }),
    );
    await type(
      form.getByRole("textbox", { name: "Name" }),
      "first-integration",
    );
    await type(
      form.getByLabelText("Cursor self-hosted pool name"),
      "fixture-pool",
    );
    await type(form.getByLabelText("Service account API key"), "fixture-key");
    await click(form.getByRole("button", { name: "Create integration" }));
    return form;
  }

  const firstIntegrationPage = expect.objectContaining({
    organizationId: MOCK_IDS.globex,
    pageSize: MAX_PAGE_SIZE,
    pageToken: "",
  });

  test("restarts an uncached first integration page after creating an integration", async () => {
    const { calls, listRequested, releaseFirstPage } =
      renderCreateIntegrationFixture({ holdFirstPage: true });
    try {
      await waitFor(() => expect(listRequested).toHaveBeenCalledTimes(1));
      await submitFirstIntegration();
      expect(calls).toHaveLength(1);
      await act(async () => calls[0].settle());

      await screen.findByText("first-integration · Cursor");
      expect(listRequested.mock.calls).toEqual([
        [firstIntegrationPage],
        [firstIntegrationPage],
      ]);
    } finally {
      await act(async () => releaseFirstPage());
    }
    expect(screen.getByText("first-integration · Cursor")).toBeTruthy();
    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.globex}/integrations`,
    );
  });

  test("refreshes the cached integration page shared with the profile form", async () => {
    const { calls, listRequested } = renderCreateIntegrationFixture();
    await screen.findByText("No agent integrations");
    await submitFirstIntegration();
    expect(calls).toHaveLength(1);
    await act(async () => calls[0].settle());

    await screen.findByText("first-integration · Cursor");
    expect(listRequested.mock.calls).toEqual([
      [firstIntegrationPage],
      [firstIntegrationPage],
    ]);

    await click(screen.getByRole("link", { name: "Runner profiles" }));
    await click(screen.getByRole("button", { name: "Create runner profile" }));
    const form = within(
      screen.getByRole("dialog", { name: "Create a runner profile" }),
    );
    await click(form.getByRole("combobox", { name: "Workload kind" }));
    await click(await screen.findByRole("option", { name: "Agent session" }));
    await click(form.getByRole("combobox", { name: "Agent integration" }));
    await screen.findByRole("option", {
      name: "first-integration (Cursor)",
    });
    expect(listRequested).toHaveBeenCalledTimes(2);
  });

  test("keeps the pending first integration page when creation fails", async () => {
    const { calls, listRequested, releaseFirstPage } =
      renderCreateIntegrationFixture({ holdFirstPage: true });
    try {
      await waitFor(() => expect(listRequested).toHaveBeenCalledTimes(1));
      const form = await submitFirstIntegration();
      expect(calls).toHaveLength(1);
      await act(async () =>
        calls[0].settle(
          new ConnectError("Integration rejected", Code.InvalidArgument),
        ),
      );

      await form.findByText("Integration rejected");
    } finally {
      await act(async () => releaseFirstPage());
    }
    await screen.findByText("No agent integrations");
    expect(listRequested.mock.calls).toEqual([[firstIntegrationPage]]);
  });

  test("retries the failed cursor and scopes loaded integrations to the active organization", async () => {
    const mock = createMockTransport({ agentIntegrationPageSize: 1 });
    const requests: Array<[string, number, string]> = [];
    let failContinuation = true;
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport: {
        ...mock,
        async unary(method, signal, timeout, header, input, context) {
          const request = create(method.input, input);
          if (isMessage(request, ListAgentIntegrationsRequestSchema)) {
            requests.push([
              request.organizationId,
              request.pageSize,
              request.pageToken,
            ]);
            if (request.pageToken !== "" && failContinuation) {
              failContinuation = false;
              throw new ConnectError("Continuation failed", Code.Internal);
            }
          }
          return mock.unary(method, signal, timeout, header, input, context);
        },
      },
    });

    const retry = await screen.findByRole("button", { name: "Try again" });
    const list = screen.getByRole("list", { name: "Agent integrations" });
    expect(list.children).toHaveLength(1);
    expect(screen.queryByText("cursor-team · Cursor")).toBeNull();
    await click(retry);
    expect(await screen.findByText("cursor-team · Cursor")).toBeTruthy();
    expect(list.children).toHaveLength(2);
    expect(within(list).getAllByText("codex-prod · OpenAI Codex")).toHaveLength(
      1,
    );
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();

    await click(screen.getByRole("combobox", { name: "Organization" }));
    await click(await screen.findByRole("option", { name: /Northwind Labs/ }));
    expect(await screen.findByText(`${"W".repeat(64)} · Cursor`)).toBeTruthy();
    expect(screen.queryByText("cursor-team · Cursor")).toBeNull();
    expect(requests).toEqual([
      [MOCK_IDS.acme, MAX_PAGE_SIZE, ""],
      [MOCK_IDS.acme, MAX_PAGE_SIZE, "1"],
      [MOCK_IDS.acme, MAX_PAGE_SIZE, "1"],
      [MOCK_IDS.northwind, MAX_PAGE_SIZE, ""],
    ]);
  });

  test("renders an unrecognized vendor without Edit and keeps Delete", async () => {
    const mock = createMockTransport();
    const update = rs.fn();
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport: {
        ...mock,
        async unary(method, signal, timeout, header, input, context) {
          const request = create(method.input, input);
          if (isMessage(request, UpdateAgentIntegrationRequestSchema)) {
            update(request.agentIntegrationId);
          }
          const result = await mock.unary(
            method,
            signal,
            timeout,
            header,
            input,
            context,
          );
          if (
            isMessage(result.message, ListAgentIntegrationsResponseSchema) &&
            result.message.integrations.length > 0
          ) {
            // Simulate a vendor that a newer server knows and this console does not.
            result.message.integrations[0].vendor = 5 as AgentVendor;
          }
          return result;
        },
      },
    });
    const unknown = (await screen.findByText(/ · Unknown$/)).closest("li")!;
    const row = within(unknown);
    expect(row.queryByRole("button", { name: "Edit" })).toBeNull();
    expect(row.getByRole("button", { name: "Delete" })).toBeTruthy();
    expect(update).not.toHaveBeenCalled();
  });

  test.each([Role.ADMIN, Role.MEMBER])(
    "applies the caller role %s to actions for a later-page integration",
    async (role) => {
      const mock = createMockTransport({ agentIntegrationPageSize: 1 });
      const update = rs.fn();
      const remove = rs.fn();
      renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
        transport: {
          ...mock,
          async unary(method, signal, timeout, header, input, context) {
            const request = create(method.input, input);
            if (isMessage(request, UpdateAgentIntegrationRequestSchema)) {
              update(request.organizationId, request.agentIntegrationId);
            }
            if (isMessage(request, DeleteAgentIntegrationRequestSchema)) {
              remove(request.organizationId, request.agentIntegrationId);
            }
            const result = await mock.unary(
              method,
              signal,
              timeout,
              header,
              input,
              context,
            );
            if (
              isMessage(result.message, GetOrganizationResponseSchema) &&
              result.message.organization
            ) {
              result.message.organization.callerRole = role;
            }
            return result;
          },
        },
      });
      const label = await screen.findByText("cursor-team · Cursor");
      const row = within(label.closest("li")!);
      if (role === Role.MEMBER) {
        expect(row.queryByRole("button", { name: "Edit" })).toBeNull();
        expect(row.queryByRole("button", { name: "Delete" })).toBeNull();
        expect(
          screen.queryByRole("button", { name: "Create agent integration" }),
        ).toBeNull();
        return;
      }

      await click(row.getByRole("button", { name: "Edit" }));
      const edit = within(
        await screen.findByRole("dialog", { name: "Edit cursor-team" }),
      );
      await type(
        edit.getByRole("textbox", { name: "Name" }),
        "cursor-team-renamed",
      );
      await click(edit.getByRole("button", { name: "Save changes" }));
      const renamed = await screen.findByText("cursor-team-renamed · Cursor");
      expect(update).toHaveBeenCalledExactlyOnceWith(
        MOCK_IDS.acme,
        MOCK_IDS.cursorIntegration,
      );

      await click(
        within(renamed.closest("li")!).getByRole("button", { name: "Delete" }),
      );
      const confirmation = within(
        await screen.findByRole("alertdialog", {
          name: "Delete cursor-team-renamed?",
        }),
      );
      await click(
        confirmation.getByRole("button", { name: "Delete integration" }),
      );
      expect(remove).toHaveBeenCalledExactlyOnceWith(
        MOCK_IDS.acme,
        MOCK_IDS.cursorIntegration,
      );
    },
  );

  async function editCursorIntegration() {
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`);
    const list = within(
      await screen.findByRole("list", { name: "Agent integrations" }),
    );
    const row = list.getByText("cursor-team · Cursor").closest("li")!;
    await click(within(row).getByRole("button", { name: "Edit" }));
    const dialog = screen.getByRole("dialog", { name: "Edit cursor-team" });
    const form = within(dialog);
    const name = form.getByRole("textbox", { name: "Name" });
    const save = () =>
      click(form.getByRole("button", { name: "Save changes" }));
    return { list, dialog, form, name, save };
  }

  test("keeps the edit dialog open when the name already exists", async () => {
    const { list, dialog, form, name, save } = await editCursorIntegration();
    await type(name, "codex-prod");
    await save();

    expect(
      await form.findByText("an agent integration with this name exists"),
    ).toBeTruthy();
    expect(screen.getByRole("dialog", { name: "Edit cursor-team" })).toBe(
      dialog,
    );
    expect(list.getAllByText(/^codex-prod · /)).toHaveLength(1);
    expect(list.getAllByText(/^cursor-team · /)).toHaveLength(1);
  });

  test("renames an integration to an unused name", async () => {
    const { list, name, save } = await editCursorIntegration();
    await type(name, "cursor-renamed");
    await save();

    expect(await list.findByText("cursor-renamed · Cursor")).toBeTruthy();
    expect(list.queryByText("cursor-team · Cursor")).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  test("closes the edit dialog when the integration name is unchanged", async () => {
    const { list, save } = await editCursorIntegration();
    await save();

    expect(screen.queryByRole("dialog")).toBeNull();
    expect(list.getByText("cursor-team · Cursor")).toBeTruthy();
  });

  async function openCodexIntegrationEdit() {
    const row = (await screen.findByText("codex-prod · OpenAI Codex")).closest(
      "li",
    )!;
    await click(within(row).getByRole("button", { name: "Edit" }));
    return screen.findByRole("dialog", { name: "Edit codex-prod" });
  }

  test.each([
    { scenario: "credential-only", rename: false },
    { scenario: "mixed", rename: true },
  ])(
    "requires every submitted credential again after a failed $scenario edit",
    async ({ rename }) => {
      const { transport, calls } = gatedTransport("UpdateAgentIntegration");
      renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, { transport });
      const dialog = await openCodexIntegrationEdit();
      const form = within(dialog);
      const submit = form.getByRole<HTMLButtonElement>("button", {
        name: "Save changes",
      });
      const environmentKey =
        form.getByLabelText<HTMLInputElement>("Environment key");
      const webhookSecret =
        form.getByLabelText<HTMLInputElement>("Webhook secret");
      const apiKey = form.getByLabelText<HTMLInputElement>(
        "OpenAI API key (api.agents.read)",
      );
      if (rename) {
        await type(
          form.getByRole("textbox", { name: "Name" }),
          "codex-renamed",
        );
      }
      await type(environmentKey, "synthetic-first-environment");
      await type(webhookSecret, "synthetic-first-webhook");
      await click(submit);
      expect(calls).toHaveLength(1);
      expect(environmentKey.value).toBe("");
      expect(webhookSecret.value).toBe("");
      await act(async () =>
        calls[0].settle(new ConnectError("Update failed", Code.Unavailable)),
      );
      expect(
        await form.findByText(
          "SandRun is not available right now. Try again in a moment.",
        ),
      ).toBeTruthy();
      expect(environmentKey.getAttribute("aria-invalid")).toBe("true");
      expect(webhookSecret.getAttribute("aria-invalid")).toBe("true");
      expect(apiKey.getAttribute("aria-invalid")).not.toBe("true");

      await click(submit);
      expect(calls).toHaveLength(1);
      expect(dialog.isConnected).toBe(true);
      expect(
        form.getAllByText("Enter the new value again before saving."),
      ).toHaveLength(2);

      await type(environmentKey, "synthetic-retry-environment");
      await click(submit);
      expect(calls).toHaveLength(1);
      expect(environmentKey.getAttribute("aria-invalid")).not.toBe("true");
      expect(webhookSecret.getAttribute("aria-invalid")).toBe("true");
      await type(webhookSecret, "synthetic-retry-webhook");
      await click(submit);
      expect(calls).toHaveLength(2);
      expect(calls[1].input).toMatchObject({
        name: rename ? "codex-renamed" : "codex-prod",
        updateMask: {
          paths: rename ? ["name", "credentials"] : ["credentials"],
        },
        credentials: {
          case: "openaiCodexCredentials",
          value: {
            environmentKey: "synthetic-retry-environment",
            webhookSecret: "synthetic-retry-webhook",
          },
        },
      });
      await act(async () => calls[1].settle());
      await waitFor(() => expect(dialog.isConnected).toBe(false));
    },
  );

  test("ignores a failed replacement from a dismissed integration edit", async () => {
    const { transport, calls } = gatedTransport("UpdateAgentIntegration");
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, { transport });
    const first = await openCodexIntegrationEdit();
    await type(
      within(first).getByLabelText("Environment key"),
      "synthetic-dismissed-key",
    );
    await click(within(first).getByRole("button", { name: "Save changes" }));
    expect(calls).toHaveLength(1);
    await act(async () => fireEvent.keyDown(first, { key: "Escape" }));
    await waitFor(() => expect(first.isConnected).toBe(false));

    const second = await openCodexIntegrationEdit();
    const form = within(second);
    await act(async () =>
      calls[0].settle(new ConnectError("Update failed", Code.Unavailable)),
    );
    expect(form.queryByRole("alert")).toBeNull();
    expect(
      form.queryByText("Enter the new value again before saving."),
    ).toBeNull();
    await click(form.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(second.isConnected).toBe(false));
    expect(calls).toHaveLength(1);
  });

  test("shows the OpenAI webhook URL and the credential state without values", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`);
    const url = await screen.findByLabelText("webhook URL of codex-prod");
    expect(url.textContent).toBe(
      `https://sandrun.api.delino.io/webhooks/openai/${MOCK_IDS.codexIntegration}`,
    );
    expect(screen.getAllByText(/Webhook secret: Set at/).length).toBe(1);
  });

  test("offers only deletion for a stored Claude Code integration", async () => {
    const mock = createMockTransport();
    renderConsole(`/orgs/${MOCK_IDS.globex}/integrations`, {
      transport: {
        ...mock,
        async unary(method, signal, timeout, header, input, context) {
          const response = await mock.unary(
            method,
            signal,
            timeout,
            header,
            input,
            context,
          );
          const list = response.message;
          if (isMessage(list, ListAgentIntegrationsResponseSchema)) {
            list.integrations.push(
              create(AgentIntegrationSchema, {
                agentIntegrationId: "0193b000-0000-7000-8000-0000000000c9",
                organizationId: MOCK_IDS.globex,
                vendor: AgentVendor.CLAUDE_CODE,
                name: "stored",
                settings: { case: "claudeCode", value: {} },
              }),
            );
          }
          return response;
        },
      },
    });
    const row = within(
      (await screen.findByText("stored · Claude Code")).closest("li")!,
    );
    expect(
      row.getByText(
        "SandRun no longer runs Claude Code sessions. Delete this integration.",
      ),
    ).toBeTruthy();
    expect(row.queryByRole("button", { name: "Edit" })).toBeNull();
    expect(row.getByRole("button", { name: "Delete" })).toBeTruthy();

    await click(
      screen.getByRole("button", { name: "Create agent integration" }),
    );
    await click(screen.getByRole("combobox", { name: "Vendor" }));
    await screen.findByRole("option", { name: "Cursor" });
    expect(screen.queryByRole("option", { name: "Claude Code" })).toBeNull();
  });

  test("creates a Cursor integration with a password credential field", async () => {
    const { transport, calls } = gatedTransport("CreateAgentIntegration");
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport,
    });
    await click(
      await screen.findByRole("button", { name: "Create agent integration" }),
    );
    await settle(60);
    const dialog = screen.getByRole("dialog", {
      name: "Create an agent integration",
    });
    expect(document.activeElement).toBe(
      within(dialog).getByRole("textbox", { name: "Name" }),
    );
    // Cursor is the default vendor: one service account API key.
    expect(dialog.querySelectorAll('input[type="password"]').length).toBe(1);
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "cursor-2",
    );
    await type(
      within(dialog).getByLabelText("Cursor self-hosted pool name"),
      "fixture-pool",
    );
    const credential = dialog.querySelector<HTMLInputElement>(
      'input[type="password"]',
    )!;
    const submit = within(dialog).getByRole("button", {
      name: "Create integration",
    });
    await type(credential, "fixture-create-api-key");
    await click(submit);
    expect(credential.value).toBe("");
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    await act(async () =>
      calls[0].settle(
        new ConnectError("Create failed", Code.FailedPrecondition),
      ),
    );
    expect(await within(dialog).findByText("Create failed")).toBeTruthy();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

    await type(credential, "fixture-create-api-key");
    await click(submit);
    await act(async () => calls[1].settle());
    expect(await screen.findByText(/cursor-2/)).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
  });

  test("keeps a replacement credential out of the cache through failure and retry", async () => {
    const { transport, calls } = gatedTransport("UpdateAgentIntegration");
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
      transport,
    });
    const row = (await screen.findByText("cursor-team · Cursor")).closest(
      "li",
    )!;
    await click(within(row).getByRole("button", { name: "Edit" }));
    const form = within(
      screen.getByRole("dialog", { name: "Edit cursor-team" }),
    );
    const credential = form.getByLabelText<HTMLInputElement>(
      "Service account API key",
    );
    const submit = form.getByRole("button", { name: "Save changes" });
    await type(form.getByRole("textbox", { name: "Name" }), "cursor-replaced");
    await type(credential, "fixture-replacement-api-key");
    await click(submit);
    expect(credential.value).toBe("");
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    await act(async () =>
      calls[0].settle(
        new ConnectError("Replace failed", Code.FailedPrecondition),
      ),
    );
    expect(await form.findByText("Replace failed")).toBeTruthy();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

    await type(credential, "fixture-replacement-api-key");
    await click(submit);
    await act(async () => calls[1].settle());
    expect(await screen.findByText("cursor-replaced · Cursor")).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
  });

  test.each([
    {
      fromVendor: "Cursor",
      fromLabel: "Cursor self-hosted pool name",
      toVendor: "Devin",
      toLabel: "Devin outpost name",
      vendor: AgentVendor.DEVIN,
      setting: "fixture-outpost",
      settings: { case: "devin", value: { outpostName: "fixture-outpost" } },
      credentialLabels: ["API token", "Outpost token"],
    },
    {
      fromVendor: "Devin",
      fromLabel: "Devin outpost name",
      toVendor: "Cursor",
      toLabel: "Cursor self-hosted pool name",
      vendor: AgentVendor.CURSOR,
      setting: "fixture-pool",
      settings: { case: "cursor", value: { poolName: "fixture-pool" } },
      credentialLabels: ["Service account API key"],
    },
  ])(
    "requires a new setting after switching from $fromVendor to $toVendor",
    async ({
      fromVendor,
      fromLabel,
      toVendor,
      toLabel,
      vendor,
      setting,
      settings,
      credentialLabels,
    }) => {
      const { transport, calls } = gatedTransport("CreateAgentIntegration");
      renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, { transport });
      await click(
        await screen.findByRole("button", { name: "Create agent integration" }),
      );
      const form = within(
        await screen.findByRole("dialog", {
          name: "Create an agent integration",
        }),
      );
      const name = form.getByRole<HTMLInputElement>("textbox", {
        name: "Name",
      });
      const select = form.getByRole("combobox", { name: "Vendor" });
      const submit = form.getByRole("button", { name: "Create integration" });
      await type(name, "fixture-integration");
      await click(select);
      await click(await screen.findByRole("option", { name: fromVendor }));
      await type(form.getByLabelText(fromLabel), "fixture-previous-setting");
      await click(select);
      await click(await screen.findByRole("option", { name: toVendor }));

      const settingInput = form.getByLabelText<HTMLInputElement>(toLabel);
      expect(settingInput.value).toBe("");
      expect(name.value).toBe("fixture-integration");
      for (const label of credentialLabels) {
        await type(form.getByLabelText(label), "synthetic-credential");
      }
      await click(submit);
      expect(form.getByText(`Enter the ${toLabel}.`)).toBeTruthy();
      expect(calls).toHaveLength(0);

      await type(settingInput, setting);
      await click(submit);
      expect(calls.map(({ input }) => input)).toEqual([
        expect.objectContaining({
          organizationId: MOCK_IDS.acme,
          name: "fixture-integration",
          vendor,
          settings,
        }),
      ]);
      await act(async () => calls[0].settle());
      expect(
        await screen.findByText(`fixture-integration · ${toVendor}`),
      ).toBeTruthy();
    },
  );

  test("creates a Devin integration with two masked credentials", async () => {
    const { transport, calls } = gatedTransport("CreateAgentIntegration");
    const name = "devin-fixture";
    const outpostName = "fixture-outpost";
    const apiToken = "fixture-api-token";
    const outpostToken = "fixture-outpost-token";
    renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, { transport });
    await click(
      await screen.findByRole("button", { name: "Create agent integration" }),
    );
    const form = within(
      await screen.findByRole("dialog", {
        name: "Create an agent integration",
      }),
    );
    await click(form.getByRole("combobox", { name: "Vendor" }));
    await click(await screen.findByRole("option", { name: "Devin" }));

    const apiTokenInput = form.getByLabelText<HTMLInputElement>("API token");
    const outpostTokenInput =
      form.getByLabelText<HTMLInputElement>("Outpost token");
    expect(apiTokenInput.type).toBe("password");
    expect(outpostTokenInput.type).toBe("password");
    await type(form.getByRole("textbox", { name: "Name" }), name);
    await type(
      form.getByRole("textbox", { name: "Devin outpost name" }),
      outpostName,
    );
    await type(apiTokenInput, apiToken);
    await type(outpostTokenInput, outpostToken);
    await click(form.getByRole("button", { name: "Create integration" }));
    expect(calls).toHaveLength(1);
    await act(async () => calls[0].settle());

    const list = within(
      await screen.findByRole("list", { name: "Agent integrations" }),
    );
    expect(await list.findByText(`${name} · Devin`)).toBeTruthy();
    expect(calls.map(({ input }) => input)).toEqual([
      expect.objectContaining({
        organizationId: MOCK_IDS.acme,
        vendor: AgentVendor.DEVIN,
        name,
        settings: { case: "devin", value: { outpostName } },
        credentials: {
          case: "devinCredentials",
          value: { apiToken, outpostToken },
        },
      }),
    ]);
    expect(document.body.textContent).not.toContain(apiToken);
    expect(document.body.textContent).not.toContain(outpostToken);
  });

  test("Connect GitHub opens the installation URL from the control plane", async () => {
    const assigned: string[] = [];
    const original = externalNavigation.assign;
    externalNavigation.assign = (url) => assigned.push(url);
    try {
      const { transport, calls } = gatedTransport("CreateGitHubInstallUrl");
      renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, { transport });
      await click(
        await screen.findByRole("button", { name: "Connect GitHub" }),
      );
      expect(calls).toHaveLength(1);
      expect(assigned).toHaveLength(0);
      await act(async () => calls[0].settle());
      expect(assigned.length).toBe(1);
      expect(assigned[0]).toMatch(
        /^https:\/\/github\.com\/apps\/sandrun\/installations\/new\?state=/,
      );
    } finally {
      externalNavigation.assign = original;
    }
  });

  test.each(
    [
      ["leaving Integrations", `/orgs/${MOCK_IDS.acme}/members`],
      ["switching organizations", `/orgs/${MOCK_IDS.globex}/integrations`],
      ["leaving and returning", `/orgs/${MOCK_IDS.acme}/integrations`],
      [
        "leaving and returning in one render",
        `/orgs/${MOCK_IDS.acme}/integrations`,
      ],
      ["a location change before popstate", `/orgs/${MOCK_IDS.acme}/members`],
    ].flatMap(([scenario, path]) =>
      (["success", "error"] as const).map((status) => ({
        scenario,
        path,
        status,
      })),
    ),
  )(
    "Connect GitHub discards a $status response after $scenario",
    async ({ scenario, path, status }) => {
      const assigned: string[] = [];
      const original = externalNavigation.assign;
      const notify = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
      externalNavigation.assign = (url) => assigned.push(url);
      try {
        const { transport, calls } = gatedTransport("CreateGitHubInstallUrl");
        const queryClient = renderConsole(
          `/orgs/${MOCK_IDS.acme}/integrations`,
          {
            transport,
          },
        );
        await click(
          await screen.findByRole("button", { name: "Connect GitHub" }),
        );
        expect(calls).toHaveLength(1);
        expect(calls[0].input).toMatchObject({ organizationId: MOCK_IDS.acme });
        const members = screen.getByRole("link", { name: "Members" });
        const integrations = screen.getByRole("link", { name: "Integrations" });
        switch (scenario) {
          case "leaving Integrations":
            await click(members);
            break;
          case "switching organizations":
            await click(
              await screen.findByRole("combobox", { name: "Organization" }),
            );
            await click(await screen.findByRole("option", { name: "Globex" }));
            break;
          case "leaving and returning":
            await click(members);
            await click(screen.getByRole("link", { name: "Integrations" }));
            break;
          case "leaving and returning in one render":
            act(() => {
              fireEvent.click(members);
              fireEvent.click(integrations);
            });
            break;
          case "a location change before popstate":
            window.history.pushState(null, "", path);
            break;
        }
        expect(window.location.pathname).toBe(path);

        const error =
          status === "error"
            ? new ConnectError("Request failed", Code.PermissionDenied)
            : undefined;
        await act(async () => calls[0].settle(error));

        expect(queryClient.getMutationCache().getAll()[0]?.state.status).toBe(
          status,
        );
        expect(notify).not.toHaveBeenCalled();
        expect(assigned).toHaveLength(0);
        expect(window.location.pathname).toBe(path);
      } finally {
        externalNavigation.assign = original;
        notify.mockRestore();
      }
    },
  );

  for (const empty of [false, true]) {
    test(`retries a failed GitHub continuation with ${empty ? "an empty" : "an overlapping"} final page`, async () => {
      const mock = createMockTransport();
      const gitHub = createClient(GitHubService, mock);
      const input = {
        organizationId: MOCK_IDS.acme,
        pageSize: MAX_PAGE_SIZE,
      };
      const first = await gitHub.listGitHubInstallations(input);
      const last = await gitHub.listGitHubInstallations({
        ...input,
        pageToken: first.nextPageToken,
      });
      const requests: { organizationId: string; pageToken: string }[] = [];
      const nextPageToken = "github-installations-cursor";
      const pages = createRouterTransport((router) => {
        router.service(GitHubService, {
          listGitHubInstallations(req) {
            requests.push(req);
            if (req.pageToken === "") return { ...first, nextPageToken };
            if (requests.length === 2) {
              throw new ConnectError(
                "Cannot load installations",
                Code.Internal,
              );
            }
            return {
              installations: empty
                ? []
                : [...first.installations.slice(-1), ...last.installations],
            };
          },
        });
      });
      const transport: Transport = {
        ...mock,
        unary: (method, ...rest) =>
          (method.name === "ListGitHubInstallations" ? pages : mock).unary(
            method,
            ...rest,
          ),
      };
      renderConsole(`/orgs/${MOCK_IDS.globex}/integrations`, { transport });

      const rows = () =>
        within(
          screen.getByRole("list", { name: "GitHub installations" }),
        ).getAllByRole("listitem");
      await click(await screen.findByRole("button", { name: "Show more" }));
      expect(
        await screen.findByText("Something went wrong. Try again."),
      ).toBeTruthy();
      expect(rows()).toHaveLength(200);

      await click(screen.getByRole("button", { name: "Try again" }));
      expect(screen.queryByText("Something went wrong. Try again.")).toBeNull();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      const loaded = rows();
      expect(loaded).toHaveLength(empty ? 200 : 201);
      expect(loaded[0]?.textContent).toContain("acme-robotics · Active");
      expect(loaded[199]?.textContent).toContain("acme-robotics-200 · Active");
      if (!empty) {
        const later = within(loaded[200]!);
        expect(later.getByText("acme-robotics-201 · Active")).toBeTruthy();
        expect(later.getByRole("button", { name: "Unlink" })).toBeTruthy();
        expect(
          later.getByRole("button", { name: "Change runner group" }),
        ).toBeTruthy();
      }
      expect(
        requests.map(({ organizationId, pageToken }) => [
          organizationId,
          pageToken,
        ]),
      ).toEqual([
        [MOCK_IDS.globex, ""],
        [MOCK_IDS.globex, nextPageToken],
        [MOCK_IDS.globex, nextPageToken],
      ]);
    });
  }
});

describe("GitHub setup callback", () => {
  const callbackPath =
    "/github/setup?installation_id=51000001&code=gh_code&state=mock-state&setup_action=install";
  const integrationsPath = `/orgs/${MOCK_IDS.globex}/integrations`;
  const installationName = /github-org-51000001/;

  /** The supported rejection of a callback for another organization. */
  function mismatchError() {
    return new ConnectError(
      "The installation state was issued for another organization",
      Code.InvalidArgument,
      undefined,
      [{ desc: GitHubInstallOrganizationMismatchSchema, value: {} }],
    );
  }

  function holdLinkRequest() {
    const mock = createMockTransport();
    let completeLink!: (error?: ConnectError) => void;
    const response = new Promise<ConnectError | undefined>((resolve) => {
      completeLink = resolve;
    });
    const linkRequest = rs.fn();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === GitHubService.method.linkGitHubInstallation.name) {
          linkRequest(args[3]);
          const error = await response;
          if (error !== undefined) throw error;
        }
        return mock.unary(method, ...args);
      },
    };
    return { transport, completeLink, linkRequest };
  }

  const picker = () =>
    screen.getByRole("combobox", { name: "SandRun organization" });
  const submitButton = () =>
    screen.getByRole<HTMLButtonElement>("button", {
      name: "Link installation",
    });
  const refreshNotice = /The last refresh failed/;
  const eligibilityNotice = /Only an owner or admin/;
  const restartNotice = /The installation link works only once/;

  async function chooseOrganization(name: string) {
    await screen.findByRole("combobox", { name: "SandRun organization" });
    await click(picker());
    await click(await screen.findByRole("option", { name }));
  }

  async function submitToGlobex() {
    await chooseOrganization("Globex (admin)");
    await click(submitButton());
  }

  async function setupRefreshFixture() {
    const heldLink = holdLinkRequest();
    const client = createClient(OrganizationService, heldLink.transport);
    const { organizations } = await client.listOrganizations({});
    const eligible = organizations.map((org) =>
      org.organizationId === MOCK_IDS.northwind
        ? { ...org, callerRole: Role.ADMIN }
        : org,
    );
    let list = async () => eligible;
    const listRequest = rs.fn();
    const transport: Transport = {
      ...heldLink.transport,
      async unary(method, ...args) {
        if (method.name !== "ListOrganizations") {
          return heldLink.transport.unary(method, ...args);
        }
        listRequest();
        const organizations = await list();
        const response = await heldLink.transport.unary(method, ...args);
        Object.assign(response.message, { organizations });
        return response;
      },
    };
    return {
      ...heldLink,
      transport,
      eligible,
      listRequest,
      setList(read: () => Promise<Organization[]>) {
        list = read;
      },
      holdList() {
        let resolve!: (value: Organization[]) => void;
        let reject!: (error: Error) => void;
        const response = new Promise<Organization[]>((accept, fail) => {
          resolve = accept;
          reject = fail;
        });
        list = () => response;
        return { resolve, reject };
      },
    };
  }

  // The top bar also has an organization combobox.
  const setupMain = () => within(screen.getByRole("main"));

  /**
   * Loads the organization list on the home page, so that the shared cache
   * holds `cached`, then opens the callback while the visit's own list request
   * waits on the returned controls.
   */
  async function openCallbackWithCachedList(
    cached: (typeof MOCK_IDS)[keyof typeof MOCK_IDS][],
  ) {
    const fixture = await setupRefreshFixture();
    const only = (ids: string[]) =>
      fixture.eligible.filter((org) => ids.includes(org.organizationId));
    fixture.setList(async () => only(cached));
    renderConsole("/", { transport: fixture.transport, staleTime: 10_000 });
    await screen.findByRole("heading", { name: "Organizations" });
    expect(fixture.listRequest).toHaveBeenCalledTimes(1);
    const visitList = fixture.holdList();
    await act(async () => {
      window.history.pushState(null, "", callbackPath);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    // The cached list is still fresh for the shared client, so only the
    // visit's own request can produce the second list call.
    await waitFor(() => expect(fixture.listRequest).toHaveBeenCalledTimes(2));
    return { fixture, visitList, only };
  }

  test("links only after the visit's own list refresh shows a sole eligible organization", async () => {
    const { fixture, visitList, only } = await openCallbackWithCachedList([
      MOCK_IDS.globex,
    ]);
    await settle();
    expect(fixture.linkRequest).not.toHaveBeenCalled();
    expect(setupMain().queryByRole("combobox")).toBeNull();
    expect(screen.queryByText(eligibilityNotice)).toBeNull();
    expect(
      screen.getByRole("status", { name: "Loading your organizations" }),
    ).toBeTruthy();

    await act(async () => visitList.resolve(only([MOCK_IDS.acme])));
    await waitFor(() => expect(fixture.linkRequest).toHaveBeenCalledTimes(1));
    expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ organizationId: MOCK_IDS.acme }),
    );
    await settle();
    expect(fixture.linkRequest).toHaveBeenCalledTimes(1);
  });

  test("keeps the callback with a retry notice when the visit's list refresh fails", async () => {
    const { fixture, visitList, only } = await openCallbackWithCachedList([
      MOCK_IDS.globex,
    ]);
    await act(async () =>
      visitList.reject(new ConnectError("internal", Code.Internal)),
    );
    expect(await screen.findByText(refreshNotice)).toBeTruthy();
    await settle();
    expect(fixture.linkRequest).not.toHaveBeenCalled();
    expect(setupMain().queryByRole("combobox")).toBeNull();
    expect(screen.queryByText(eligibilityNotice)).toBeNull();
    expect(window.location.pathname).toBe("/github/setup");

    fixture.setList(async () => only([MOCK_IDS.acme]));
    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(fixture.linkRequest).toHaveBeenCalledTimes(1));
    expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        organizationId: MOCK_IDS.acme,
        githubInstallationId: 51000001n,
        code: "gh_code",
        state: "mock-state",
      }),
    );
  });

  test("shows the picker only for the visit's own list and does not latch it from a cached list", async () => {
    const { fixture, visitList, only } = await openCallbackWithCachedList([
      MOCK_IDS.globex,
      MOCK_IDS.acme,
    ]);
    await settle();
    expect(setupMain().queryByRole("combobox")).toBeNull();
    expect(fixture.linkRequest).not.toHaveBeenCalled();

    // The cached list had two choices, but the visit's list has only one. The
    // cached choices must not have required a confirmation.
    await act(async () => visitList.resolve(only([MOCK_IDS.acme])));
    await waitFor(() => expect(fixture.linkRequest).toHaveBeenCalledTimes(1));
    expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ organizationId: MOCK_IDS.acme }),
    );
  });

  test("shows the picker from the visit's own list when several organizations are eligible", async () => {
    const { fixture, visitList, only } = await openCallbackWithCachedList([
      MOCK_IDS.globex,
    ]);
    await act(async () =>
      visitList.resolve(only([MOCK_IDS.globex, MOCK_IDS.acme])),
    );
    await chooseOrganization("Acme Robotics (owner)");
    expect(fixture.linkRequest).not.toHaveBeenCalled();
    await click(submitButton());
    expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ organizationId: MOCK_IDS.acme }),
    );
  });

  test("a GitHub organization mismatch requires another explicit choice with the same callback", async () => {
    const mock = createMockTransport();
    const github = createClient(GitHubService, mock);
    const { url } = await github.createGitHubInstallUrl({
      organizationId: MOCK_IDS.globex,
    });
    const state = new URL(url).searchParams.get("state");
    if (!state) throw new Error("Expected issued state");
    const linkRequest = rs.fn();
    let onlyIssuer = false;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === GitHubService.method.linkGitHubInstallation.name) {
          linkRequest(args[3]);
        }
        const response = await mock.unary(method, ...args);
        if (
          onlyIssuer &&
          method.name === OrganizationService.method.listOrganizations.name &&
          isMessage(response.message, ListOrganizationsResponseSchema)
        ) {
          Object.assign(response.message, {
            organizations: response.message.organizations.filter(
              (org) => org.organizationId === MOCK_IDS.globex,
            ),
          });
        }
        return response;
      },
    };

    const queryClient = renderConsole(
      `/github/setup?installation_id=51000001&code=gh_code&state=${encodeURIComponent(state)}`,
      { transport },
    );
    const historyLength = window.history.length;
    await chooseOrganization("Acme Robotics (owner)");
    await click(submitButton());
    expect(
      await screen.findByText(/Choose the SandRun organization/),
    ).toBeTruthy();
    expect(screen.queryByText(restartNotice)).toBeNull();
    expect(picker().textContent?.trim()).toBe("");
    expect(submitButton().disabled).toBe(true);
    expect(window.location.search).toBe("");

    onlyIssuer = true;
    await refetch(queryClient);
    expect(linkRequest).toHaveBeenCalledTimes(1);
    expect(submitButton().disabled).toBe(true);

    await submitToGlobex();
    expect(await screen.findByText(installationName)).toBeTruthy();
    expect(window.location.pathname).toBe(integrationsPath);
    expect(window.history.length).toBe(historyLength);
    expect(linkRequest.mock.calls).toEqual(
      [MOCK_IDS.acme, MOCK_IDS.globex].map((organizationId) => [
        expect.objectContaining({
          organizationId,
          githubInstallationId: 51000001n,
          code: "gh_code",
          state,
        }),
      ]),
    );
    // The mismatch and the retry in the same visit never created a mutation.
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
  });

  test("clears a choice that loses eligibility and waits for another choice", async () => {
    const fixture = await setupRefreshFixture();
    const queryClient = renderConsole(callbackPath, fixture);
    await chooseOrganization("Acme Robotics (owner)");
    const demoted = fixture.eligible.map((org) =>
      org.organizationId === MOCK_IDS.acme
        ? { ...org, callerRole: Role.MEMBER }
        : org,
    );
    fixture.setList(async () => demoted);
    await refetch(queryClient);

    await waitFor(() => expect(submitButton().disabled).toBe(true));
    expect(picker().textContent?.trim()).toBe("");
    const form = picker().closest("form")!;
    fireEvent.submit(form);
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    expect(fixture.linkRequest).not.toHaveBeenCalled();

    await click(picker());
    await screen.findByRole("option", { name: "Globex (admin)" });
    expect(screen.queryByRole("option", { name: /Acme Robotics/ })).toBeNull();
    await act(async () => fireEvent.keyDown(picker(), { key: "Escape" }));
    fixture.setList(async () => fixture.eligible);
    await refetch(queryClient);
    if (picker().getAttribute("aria-expanded") !== "true")
      await click(picker());
    await screen.findByRole("option", { name: "Acme Robotics (owner)" });
    await act(async () => fireEvent.keyDown(picker(), { key: "Escape" }));
    expect(picker().textContent?.trim()).toBe("");
    expect(submitButton().disabled).toBe(true);

    await chooseOrganization("Globex (admin)");
    await click(submitButton());
    expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        organizationId: MOCK_IDS.globex,
        githubInstallationId: 51000001n,
        code: "gh_code",
        state: "mock-state",
      }),
    );
    fixture.completeLink();
    expect(await screen.findByText(installationName)).toBeTruthy();
    expect(window.location.pathname).toBe(integrationsPath);
  });

  test.each(["issuer ineligible", "issuer selected", "no selection"] as const)(
    "requires confirmation after eligibility shrinks with %s",
    async (scenario) => {
      const fixture = await setupRefreshFixture();
      const github = createClient(GitHubService, fixture.transport);
      const { url } = await github.createGitHubInstallUrl({
        organizationId: MOCK_IDS.globex,
      });
      const state = new URL(url).searchParams.get("state");
      if (!state) throw new Error("Expected issued state");
      const organizations = fixture.eligible.filter(
        (org) => org.organizationId !== MOCK_IDS.northwind,
      );
      fixture.setList(async () => organizations);

      const query = new URLSearchParams({
        installation_id: "51000001",
        code: "gh_code",
        state,
      });
      const queryClient = renderConsole(`/github/setup?${query}`, fixture);
      const originalPicker = await screen.findByRole("combobox", {
        name: "SandRun organization",
      });
      if (scenario !== "no selection") {
        await chooseOrganization("Globex (admin)");
      }

      const issuerLostEligibility = scenario === "issuer ineligible";
      const ineligibleOrg = issuerLostEligibility
        ? MOCK_IDS.globex
        : MOCK_IDS.acme;
      fixture.setList(async () =>
        organizations.map((org) =>
          org.organizationId === ineligibleOrg
            ? { ...org, callerRole: Role.MEMBER }
            : org,
        ),
      );
      await refetch(queryClient);

      await click(picker());
      const remainingName = issuerLostEligibility
        ? "Acme Robotics (owner)"
        : "Globex (admin)";
      await waitFor(() => {
        expect(
          screen.getAllByRole("option").map((option) => option.textContent),
        ).toEqual([remainingName]);
      });
      await act(async () => fireEvent.keyDown(picker(), { key: "Escape" }));

      expect(fixture.linkRequest).not.toHaveBeenCalled();
      expect(screen.queryByText(restartNotice)).toBeNull();
      expect(picker()).toBe(originalPicker);
      const hasSelection = scenario === "issuer selected";
      expect(picker().textContent?.trim()).toBe(
        hasSelection ? "Globex (admin)" : "",
      );
      expect(submitButton().disabled).toBe(!hasSelection);

      if (issuerLostEligibility) {
        fixture.setList(async () => organizations);
        await refetch(queryClient);
        expect(picker().textContent?.trim()).toBe("");
        expect(submitButton().disabled).toBe(true);
        expect(fixture.linkRequest).not.toHaveBeenCalled();
      }
      if (!hasSelection) await chooseOrganization("Globex (admin)");
      await click(submitButton());
      fixture.completeLink();

      expect(await screen.findByText(installationName)).toBeTruthy();
      expect(window.location.pathname).toBe(integrationsPath);
      expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({
          organizationId: MOCK_IDS.globex,
          githubInstallationId: 51000001n,
          code: "gh_code",
          state,
        }),
      );
    },
  );

  test.each([
    ["unavailable", new ConnectError("offline", Code.Unavailable)],
    ["internal", new ConnectError("internal", Code.Internal)],
    ["deadline", new ConnectError("deadline", Code.DeadlineExceeded)],
    ["network", new TypeError("Failed to fetch")],
  ] as const)(
    "keeps the chosen organization through a pending refresh and %s failure",
    async (failure, error) => {
      const fixture = await setupRefreshFixture();
      const queryClient = renderConsole(callbackPath, fixture);
      await chooseOrganization("Globex (admin)");
      const originalPicker = picker();
      const originalForm = originalPicker.closest("form");
      const pending = fixture.holdList();
      const refreshing = queryClient.refetchQueries({ type: "active" });
      await waitFor(() => expect(fixture.listRequest).toHaveBeenCalledTimes(2));
      expect(
        screen.queryByRole("status", { name: "Loading your organizations" }),
      ).toBeNull();
      expect(picker()).toBe(originalPicker);
      expect(picker().textContent).toBe("Globex (admin)");
      expect(submitButton().disabled).toBe(false);

      await act(async () => {
        pending.reject(error);
        await refreshing;
      });
      const notice = await screen.findByText(refreshNotice);
      expect(picker()).toBe(originalPicker);
      expect(picker().closest("form")).toBe(originalForm);
      expect(picker().textContent).toBe("Globex (admin)");
      expect(submitButton().disabled).toBe(false);
      expect(notice.compareDocumentPosition(originalForm!)).toBe(
        Node.DOCUMENT_POSITION_FOLLOWING,
      );

      // Exercise both recovery paths: retry the list, or submit from the cache.
      if (failure === "internal") {
        fixture.setList(async () => fixture.eligible);
        await click(screen.getByRole("button", { name: "Try again" }));
        expect(screen.queryByText(refreshNotice)).toBeNull();
        expect(picker()).toBe(originalPicker);
        expect(picker().textContent).toBe("Globex (admin)");
      }
      await click(submitButton());
      expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ organizationId: MOCK_IDS.globex }),
      );
      fixture.completeLink();
      expect(await screen.findByText(installationName)).toBeTruthy();
    },
  );

  test("keeps the eligibility notice through a transient failure and retry", async () => {
    const fixture = await setupRefreshFixture();
    fixture.setList(async () => []);
    const queryClient = renderConsole(callbackPath, fixture);
    const notice = await screen.findByText(eligibilityNotice);
    fixture.setList(async () => {
      throw new ConnectError("internal", Code.Internal);
    });
    await refetch(queryClient);
    expect(await screen.findByText(refreshNotice)).toBeTruthy();
    expect(screen.getByText(eligibilityNotice)).toBe(notice);
    expect(fixture.linkRequest).not.toHaveBeenCalled();

    fixture.setList(async () => []);
    await click(screen.getByRole("button", { name: "Try again" }));
    expect(screen.queryByText(refreshNotice)).toBeNull();
    expect(screen.getByText(eligibilityNotice)).toBe(notice);
  });

  test.each([
    ["not found", Code.NotFound],
    ["permission denied", Code.PermissionDenied],
    ["unauthenticated", Code.Unauthenticated],
  ] as const)(
    "shows a full notice after a %s refresh error",
    async (_, code) => {
      const fixture = await setupRefreshFixture();
      const queryClient = renderConsole(callbackPath, fixture);
      await chooseOrganization("Globex (admin)");
      fixture.setList(async () => {
        throw new ConnectError("List failed", code);
      });
      await refetch(queryClient);

      const main = within(screen.getByRole("main"));
      expect(await main.findByRole("alert")).toBeTruthy();
      expect(main.queryByRole("combobox")).toBeNull();
      expect(main.queryByText(refreshNotice)).toBeNull();
      expect(window.location.search).toBe("");
      expect(fixture.linkRequest).not.toHaveBeenCalled();
      if (code === Code.Unauthenticated) {
        expect(
          main.getByRole("button", { name: "Sign in with Delino" }),
        ).toBeTruthy();
        expect(main.queryByRole("button", { name: "Try again" })).toBeNull();
        return;
      }

      fixture.setList(async () => fixture.eligible);
      await click(main.getByRole("button", { name: "Try again" }));
      expect(picker().textContent).toBe("Globex (admin)");
      expect(submitButton().disabled).toBe(false);
      await click(submitButton());
      expect(fixture.linkRequest).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ code: "gh_code", state: "mock-state" }),
      );
      fixture.completeLink();
      expect(await screen.findByText(installationName)).toBeTruthy();
    },
  );

  test.each(["error", "zero eligible"] as const)(
    "keeps the link operation in view after a late organization refresh returns %s",
    async (result) => {
      const fixture = await setupRefreshFixture();
      const queryClient = renderConsole(callbackPath, fixture);
      await chooseOrganization("Globex (admin)");
      const pending = fixture.holdList();
      const refreshing = queryClient.refetchQueries({ type: "active" });
      await waitFor(() => expect(fixture.listRequest).toHaveBeenCalledTimes(2));
      await click(submitButton());
      expect(fixture.linkRequest).toHaveBeenCalledTimes(1);

      const linkStatus = screen.getByRole("status", {
        name: "Linking the GitHub installation",
      });
      await act(async () => {
        if (result === "error") {
          pending.reject(new ConnectError("List failed", Code.Unauthenticated));
        } else {
          pending.resolve([]);
        }
        await refreshing;
      });
      expect(linkStatus.isConnected).toBe(true);
      expect(screen.queryByText(eligibilityNotice)).toBeNull();
      expect(
        screen.queryByRole("button", { name: "Sign in with Delino" }),
      ).toBeNull();
      await refetch(queryClient);
      expect(fixture.listRequest).toHaveBeenCalledTimes(2);

      fixture.completeLink(
        new ConnectError(
          "The installation state expired",
          Code.FailedPrecondition,
        ),
      );
      expect(await screen.findByText(restartNotice)).toBeTruthy();
      await refetch(queryClient);
      expect(screen.getByText("The installation state expired")).toBeTruthy();
      expect(screen.queryByText(eligibilityNotice)).toBeNull();
      expect(fixture.listRequest).toHaveBeenCalledTimes(2);
      expect(fixture.linkRequest).toHaveBeenCalledTimes(1);
    },
  );

  test("waits for the last page before offering every eligible organization", async () => {
    let releaseLastPage!: () => void;
    const lastPage = new Promise<void>((resolve) => {
      releaseLastPage = resolve;
    });
    const { transport, listRequests, linkRequests } = await organizationPages({
      firstRole: Role.OWNER,
      lastRole: Role.ADMIN,
      beforeLastPage: () => lastPage,
    });
    renderConsole(callbackPath, { transport });

    await waitFor(() => expect(listRequests).toHaveLength(2));
    expect(
      screen.getByRole("status", { name: "Loading your organizations" }),
    ).toBeTruthy();
    expect(linkRequests).toHaveLength(0);
    expect(window.location.search).toBe("");

    releaseLastPage();
    await click(
      await screen.findByRole("combobox", { name: "SandRun organization" }),
    );
    expect(
      screen.getAllByRole("option").map((option) => option.textContent),
    ).toEqual(["Acme Robotics (owner)", "Globex (admin)"]);
    await click(screen.getByRole("option", { name: "Globex (admin)" }));
    await click(screen.getByRole("button", { name: "Link installation" }));

    expect(await screen.findByText(installationName)).toBeTruthy();
    expect(window.location.pathname).toBe(integrationsPath);
    expect(linkRequests.map((request) => request.organizationId)).toEqual([
      MOCK_IDS.globex,
    ]);
  });

  test("retries a failed later page before linking to the sole eligible organization", async () => {
    let attempts = 0;
    const { transport, listRequests, linkRequests } = await organizationPages({
      lastRole: Role.ADMIN,
      beforeLastPage: async () => {
        if (++attempts === 1)
          throw new ConnectError("Page failed", Code.Internal);
      },
    });
    renderConsole(callbackPath, { transport });

    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(within(screen.getByRole("main")).getByRole("alert")).toBeTruthy();
    expect(window.location.search).toBe("");
    expect(linkRequests).toHaveLength(0);
    await click(retry);

    expect(await screen.findByText(installationName)).toBeTruthy();
    expect(window.location.pathname).toBe(integrationsPath);
    expect(linkRequests).toMatchObject([
      {
        organizationId: MOCK_IDS.globex,
        githubInstallationId: 51000001n,
        code: "gh_code",
        state: "mock-state",
      },
    ]);
    expect(listRequests.slice(0, 4).map(({ pageToken }) => pageToken)).toEqual([
      "",
      "after-200",
      "",
      "after-200",
    ]);
  });

  test("keeps a full first page when the terminal page is empty", async () => {
    const { transport, listRequests, linkRequests } = await organizationPages(
      {},
    );
    renderConsole(callbackPath, { transport, staleTime: 10_000 });

    expect(await screen.findByText(/Only an owner or admin/)).toBeTruthy();
    expect(listRequests.map(({ pageToken }) => pageToken)).toEqual([
      "",
      "after-200",
    ]);
    expect(linkRequests).toHaveLength(0);

    await click(screen.getByRole("link", { name: "Go to your organizations" }));
    const list = await screen.findByRole("list", {
      name: "Your organizations",
    });
    expect(within(list).getAllByRole("listitem")).toHaveLength(200);
    expect(listRequests).toHaveLength(2);
  });

  test("strips callback values and replaces the setup entry on success", async () => {
    const { transport, completeLink, linkRequest } = holdLinkRequest();
    renderConsole(callbackPath, { transport });
    await submitToGlobex();
    expect(window.location.search).toBe("");
    expect(linkRequest).toHaveBeenCalledTimes(1);
    const historyLength = window.history.length;

    completeLink();

    expect(await screen.findByText(installationName)).toBeTruthy();
    expect(window.location.pathname).toBe(integrationsPath);
    expect(window.history.length).toBe(historyLength);
    expect(linkRequest).toHaveBeenCalledTimes(1);
  });

  test.each(["SandRun link", "Back", "return to setup"] as const)(
    "preserves the current entry after leaving with %s and refreshes Integrations",
    async (navigation) => {
      const { transport, completeLink, linkRequest } = holdLinkRequest();
      window.history.replaceState({ entry: "organizations" }, "", "/");
      window.history.pushState(null, "", callbackPath);
      const queryClient = renderConsole(callbackPath, { transport });
      const installations = createQueryOptions(
        GitHubService.method.listGitHubInstallations,
        { organizationId: MOCK_IDS.globex, pageSize: MAX_PAGE_SIZE },
        { transport },
      );
      queryClient.setQueryDefaults(installations.queryKey, {
        staleTime: Infinity,
      });
      const before = await queryClient.fetchQuery(installations);
      expect(before.installations).toHaveLength(0);
      await submitToGlobex();
      expect(linkRequest).toHaveBeenCalledTimes(1);

      if (navigation === "Back") {
        await act(async () => window.history.back());
      } else {
        await click(screen.getByRole("link", { name: "SandRun" }));
      }
      expect(
        await screen.findByRole("heading", { name: "Organizations" }),
      ).toBeTruthy();
      if (navigation === "return to setup") {
        await act(async () => window.history.back());
        expect(
          await screen.findByText(/has no GitHub installation details/),
        ).toBeTruthy();
      }
      const currentPath =
        navigation === "return to setup" ? "/github/setup" : "/";
      const currentEntry = { entry: navigation };
      window.history.replaceState(currentEntry, "", currentPath);
      const historyLength = window.history.length;

      completeLink();
      // The page has unmounted, so the success refresh of the submitting
      // organization is the signal that the response arrived.
      await waitFor(() => {
        expect(
          queryClient.getQueryState(installations.queryKey)?.isInvalidated,
        ).toBe(true);
      });

      expect(window.location.pathname).toBe(currentPath);
      expect(window.history.state).toEqual(currentEntry);
      expect(window.history.length).toBe(historyLength);
      expect(
        queryClient.getQueryState(installations.queryKey)?.isInvalidated,
      ).toBe(true);
      if (navigation === "return to setup") {
        await click(
          screen.getByRole("link", { name: "Go to your organizations" }),
        );
      }
      await click(await screen.findByRole("link", { name: /Globex/ }));
      await click(await screen.findByRole("link", { name: "Integrations" }));
      expect(await screen.findByText(installationName)).toBeTruthy();
      expect(linkRequest).toHaveBeenCalledTimes(1);
    },
  );

  test.each([
    {
      outcome: "success before render",
      releaseInBatch: true,
      error: undefined,
    },
    {
      outcome: "success after render",
      releaseInBatch: false,
      error: undefined,
    },
    {
      outcome: "failure after render",
      releaseInBatch: false,
      error: new ConnectError(
        "Previous callback failed",
        Code.FailedPrecondition,
      ),
    },
    {
      outcome: "organization mismatch after render",
      releaseInBatch: false,
      error: mismatchError(),
    },
  ])(
    "preserves a batched setup return on $outcome",
    async ({ releaseInBatch, error }) => {
      const { transport, completeLink, linkRequest } = holdLinkRequest();
      const queryClient = renderConsole(callbackPath, { transport });
      const installations = createQueryOptions(
        GitHubService.method.listGitHubInstallations,
        { organizationId: MOCK_IDS.globex, pageSize: MAX_PAGE_SIZE },
        { transport },
      );
      await queryClient.fetchQuery(installations);
      await submitToGlobex();

      const currentEntry = { entry: "returned setup" };
      const returnedPath = "/github/setup#returned";
      const historyLength = window.history.length + 2;
      // The response is not observable in a shared cache, so let it and its
      // handler run before the address is checked.
      const settled = () => new Promise((resolve) => setTimeout(resolve, 50));
      await act(async () => {
        window.history.pushState(null, "", "/");
        window.dispatchEvent(new PopStateEvent("popstate"));
        window.history.pushState(currentEntry, "", returnedPath);
        window.dispatchEvent(new PopStateEvent("popstate"));
        if (releaseInBatch) {
          completeLink(error);
          await settled();
        }
      });
      if (!releaseInBatch) {
        await act(async () => {
          completeLink(error);
          await settled();
        });
      }

      expect(
        within(screen.getByRole("main")).getByRole("alert").textContent,
      ).toMatch(/has no GitHub installation details/);
      expect(window.location.pathname + window.location.hash).toBe(
        returnedPath,
      );
      expect(window.history.state).toEqual(currentEntry);
      expect(window.history.length).toBe(historyLength);
      expect(linkRequest).toHaveBeenCalledTimes(1);
      expect(
        queryClient.getQueryState(installations.queryKey)?.isInvalidated,
      ).toBe(error === undefined);
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    },
  );

  test("checks the address before the router renders a navigation", async () => {
    const { transport, completeLink, linkRequest } = holdLinkRequest();
    renderConsole(callbackPath, { transport });
    await submitToGlobex();
    expect(linkRequest).toHaveBeenCalledTimes(1);
    // Change the browser entry before the router receives its popstate event.
    window.history.pushState({ entry: "organizations" }, "", "/");
    completeLink();
    // Let the response and its success handler run before checking the
    // address.
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
    });

    expect(window.location.pathname).toBe("/");
    expect(window.history.state).toEqual({ entry: "organizations" });
  });

  test.each([
    { outcome: "success", error: undefined },
    {
      outcome: "failure",
      error: new ConnectError("State expired", Code.FailedPrecondition),
    },
    {
      outcome: "organization mismatch",
      error: mismatchError(),
    },
    { outcome: "abandoned visit", error: undefined },
  ])(
    "never puts callback values in the mutation cache on $outcome",
    async ({ outcome, error }) => {
      const { transport, completeLink, linkRequest } = holdLinkRequest();
      const queryClient = renderConsole(callbackPath, { transport });
      // The single-use code and state go through a direct transport call, so
      // no mutation exists before, during or after the request.
      const noMutations = () =>
        expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
      noMutations();
      await submitToGlobex();
      expect(linkRequest).toHaveBeenCalledTimes(1);
      noMutations();

      const settle = async () => {
        completeLink(error);
        await act(async () => {
          await new Promise((resolve) => setTimeout(resolve, 50));
        });
      };
      if (outcome !== "abandoned visit") {
        await settle();
        noMutations();
      }
      // Leaving the setup page, or its automatic navigation after a
      // success, ends the visit.
      cleanup();
      noMutations();
      if (outcome === "abandoned visit") await settle();
      noMutations();
    },
  );

  test("keeps setup open and shows restart instructions after a failure", async () => {
    const { transport, completeLink, linkRequest } = holdLinkRequest();
    renderConsole(callbackPath, { transport });
    await submitToGlobex();
    expect(linkRequest).toHaveBeenCalledTimes(1);
    const historyLength = window.history.length;

    completeLink(
      new ConnectError(
        "The installation state expired",
        Code.FailedPrecondition,
      ),
    );

    const message = await screen.findByText("The installation state expired");
    expect(message.closest('[role="alert"]')).toBeTruthy();
    expect(
      screen.getByText(
        /The installation link works only once. Start the installation again/,
      ),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/github/setup");
    expect(window.history.length).toBe(historyLength);
    expect(linkRequest).toHaveBeenCalledTimes(1);
  });

  test("an expired issued state keeps the callback on setup and shows restart guidance", async () => {
    const transport = createMockTransport();
    const github = createClient(GitHubService, transport);
    const { url, expireTime } = await github.createGitHubInstallUrl({
      organizationId: MOCK_IDS.globex,
    });
    const state = new URL(url).searchParams.get("state");
    if (!state || !expireTime) throw new Error("Expected state and expiry");
    const clock = rs
      .spyOn(Date, "now")
      .mockReturnValue(timestampMs(expireTime));
    try {
      const query = new URLSearchParams({
        installation_id: "51000002",
        code: "fixture-code",
        state,
      });
      renderConsole(`/github/setup?${query}`, { transport });
      await click(
        await screen.findByRole("combobox", { name: "SandRun organization" }),
      );
      await click(await screen.findByRole("option", { name: /Globex/ }));
      await click(screen.getByRole("button", { name: "Link installation" }));

      expect(
        await screen.findByText(
          /Start the installation again from your organization/,
        ),
      ).toBeTruthy();
      expect(window.location.pathname).toBe("/github/setup");
    } finally {
      clock.mockRestore();
    }
  });

  test("an address without the callback values explains what to do", async () => {
    renderConsole("/github/setup");
    expect(
      await screen.findByText(/has no GitHub installation details/),
    ).toBeTruthy();
  });

  test.each([
    ["one eligible organization", Role.MEMBER],
    ["two eligible organizations", Role.OWNER],
  ] as const)(
    "rejects an out-of-range installation ID with %s",
    async (_scenario, firstRole) => {
      const { transport, linkRequests } = await organizationPages({
        firstRole,
        lastRole: Role.ADMIN,
      });
      renderConsole(
        "/github/setup?installation_id=9223372036854775808&code=c&state=s",
        { transport },
      );

      const alert = await within(screen.getByRole("main")).findByRole("alert");
      expect(alert.textContent).toContain("has no GitHub installation details");
      expect(window.location.search).toBe("");
      expect(
        screen.queryByRole("combobox", { name: "SandRun organization" }),
      ).toBeNull();
      expect(linkRequests).toHaveLength(0);
    },
  );
});

describe("GitHub setup callback size limits", () => {
  test.each([
    ["a code over 512 bytes", { code: "a".repeat(513), state: "s" }],
    ["a multibyte code over 512 bytes", { code: "é".repeat(257), state: "s" }],
    ["a state over 128 bytes", { code: "c", state: "a".repeat(129) }],
    ["a multibyte state over 128 bytes", { code: "c", state: "€".repeat(43) }],
  ] as const)(
    "rejects %s without organization or link requests",
    async (_name, values) => {
      const { transport, listRequests, linkRequests } = await organizationPages(
        {
          firstRole: Role.OWNER,
          lastRole: Role.ADMIN,
        },
      );
      const query = new URLSearchParams({
        installation_id: "51000001",
        ...values,
      });
      renderConsole(`/github/setup?${query}`, { transport });

      const alert = await within(screen.getByRole("main")).findByRole("alert");
      expect(alert.textContent).toContain("has no GitHub installation details");
      expect(window.location.search).toBe("");
      expect(
        screen.queryByRole("combobox", { name: "SandRun organization" }),
      ).toBeNull();
      expect(listRequests).toHaveLength(0);
      expect(linkRequests).toHaveLength(0);
    },
  );

  test("accepts values exactly at the limits and links the one eligible organization", async () => {
    // Exactly 512 and 128 UTF-8 bytes.
    const code = "é".repeat(256);
    const state = "€".repeat(42) + "aa";
    // Globex is the only eligible organization, and it has few installations,
    // so its Integrations page shows the new one.
    const { transport, linkRequests } = await organizationPages({
      firstRole: Role.MEMBER,
      lastRole: Role.ADMIN,
      githubInstallStateFixtures: [{ organizationId: MOCK_IDS.globex, state }],
    });
    const query = new URLSearchParams({
      installation_id: "51000001",
      code,
      state,
    });
    renderConsole(`/github/setup?${query}`, { transport });

    expect(await screen.findByText(/github-org-51000001/)).toBeTruthy();
    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.globex}/integrations`,
    );
    expect(linkRequests).toHaveLength(1);
    expect(linkRequests[0]).toMatchObject({
      organizationId: MOCK_IDS.globex,
      githubInstallationId: 51000001n,
      code,
      state,
    });
  });
});

describe("runner profiles", () => {
  test("clears all work list variants only for the organization and transport that deleted the profile", async () => {
    const transport = createMockTransport();
    const otherTransport = createMockTransport();
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport,
      staleTime: 10_000,
    });
    const methods: readonly DescMethodUnary[] = [
      WorkService.method.listRequests,
      WorkService.method.listRunners,
      DevSessionService.method.listDevSessions,
    ];
    const clearedKeys = methods.flatMap((schema) =>
      [false, true].map((includeEnded) =>
        createConnectQueryKey({
          schema,
          transport,
          cardinality: "infinite",
          input: {
            organizationId: MOCK_IDS.acme,
            includeEnded,
            pageSize: PAGE_SIZE,
            pageToken: "",
          },
        }),
      ),
    );
    const retainedKeys = methods.flatMap((schema) => [
      createConnectQueryKey({
        schema,
        transport,
        cardinality: "infinite",
        input: { organizationId: MOCK_IDS.northwind, pageSize: PAGE_SIZE },
      }),
      createConnectQueryKey({
        schema,
        transport: otherTransport,
        cardinality: "infinite",
        input: { organizationId: MOCK_IDS.acme, pageSize: PAGE_SIZE },
      }),
    ]);
    const page = { $typeName: "fixture.Page" };
    const cached = { pages: [page, page], pageParams: ["", "next-page"] };
    for (const key of [...clearedKeys, ...retainedKeys]) {
      queryClient.setQueryData(key, cached);
    }
    const profile = (await screen.findByText(/^linux-build · /)).closest("li")!;
    await click(within(profile).getByRole("button", { name: "Delete" }));
    const dialog = screen.getByRole("alertdialog", {
      name: "Delete linux-build?",
    });
    await click(within(dialog).getByRole("button", { name: "Delete profile" }));
    await waitFor(() =>
      expect(screen.queryByText(/^linux-build · /)).toBeNull(),
    );

    for (const key of clearedKeys) {
      expect(queryClient.getQueryData(key)).toBeUndefined();
    }
    for (const key of retainedKeys) {
      expect(queryClient.getQueryData(key)).toBe(cached);
      expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
    }
  });

  test("refreshes cached Dev Sessions lists of the organization after renaming a profile", async () => {
    const transport = createMockTransport();
    const otherTransport = createMockTransport();
    const organizationId = MOCK_IDS.acme;
    // An infinite freshness window keeps every revisited list cached unless the
    // rename invalidates it.
    const queryClient = renderConsole(`/orgs/${organizationId}/dev-sessions`, {
      transport,
      staleTime: Infinity,
    });
    const showEnded = () =>
      screen.getByRole("checkbox", { name: "Show ended dev sessions" });
    const sessionRow = async (label: string) =>
      within(await screen.findByRole("row", { name: new RegExp(label) }));
    // A revisited list renders its cached rows until the refetch settles.
    const profileCell = (label: string, profile: string) =>
      waitFor(async () =>
        expect(
          (await sessionRow(label)).getByRole("cell", { name: profile }),
        ).toBeTruthy(),
      );

    // Load the default list and the list that includes ended sessions.
    await profileCell("msvc build", "windows-dev");
    await click(showEnded());
    await profileCell("compiler check", "windows-dev");
    await click(showEnded());
    await profileCell("msvc build", "windows-dev");

    const schema = DevSessionService.method.listDevSessions;
    const input = { pageSize: PAGE_SIZE, pageToken: "" };
    const retainedData = {
      pages: [create(schema.output)],
      pageParams: [""],
    };
    const retainedKeys = [
      createConnectQueryKey({
        schema,
        transport,
        cardinality: "infinite",
        input: { ...input, organizationId: MOCK_IDS.northwind },
      }),
      createConnectQueryKey({
        schema,
        transport: otherTransport,
        cardinality: "infinite",
        input: { ...input, organizationId },
      }),
    ];
    for (const key of retainedKeys) queryClient.setQueryData(key, retainedData);

    await click(screen.getByRole("link", { name: "Runner profiles" }));
    const dialog = await editProfile("windows-dev");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "windows-dev-renamed",
    );
    // The seeded profile is a legacy Windows profile: the API rejects any save
    // that keeps the Windows guest, so move it to Linux with a Linux path.
    await selectProfileOption(dialog, "Guest OS", "Linux");
    await type(
      within(dialog).getByRole("textbox", { name: "Workspace path" }),
      "/work",
    );
    await click(within(dialog).getByRole("button", { name: "Save changes" }));
    await screen.findByText(/^windows-dev-renamed · /);

    for (const key of retainedKeys) {
      expect(queryClient.getQueryData(key)).toBe(retainedData);
      expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
    }
    await click(screen.getByRole("link", { name: "Dev sessions" }));
    await profileCell("msvc build", "windows-dev-renamed");
    await click(showEnded());
    await profileCell("compiler check", "windows-dev-renamed");
    await profileCell("msvc build", "windows-dev-renamed");
  });

  const missingIntegration =
    "You cannot save this profile because its agent integration is missing.";

  async function selectProfileOption(
    form: HTMLElement,
    name: string,
    option: string,
  ) {
    await click(within(form).getByRole("combobox", { name }));
    await click(await screen.findByRole("option", { name: option }));
  }

  function renderPagedIntegrationProfiles(
    mode: "codex" | "cursor" | "missing",
  ) {
    const fixture = pagedProfileIntegrations(
      createMockTransport({ agentIntegrationPageSize: 1 }),
      mode,
    );
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      staleTime: 10_000,
      transport: fixture.transport,
    });
    return fixture;
  }

  async function editProfile(name: string) {
    const row = (await screen.findByText(new RegExp(`^${name} · `))).closest(
      "li",
    )!;
    await click(within(row).getByRole("button", { name: "Edit" }));
    return screen.getByRole("dialog", { name: `Edit ${name}` });
  }

  async function submitProfileForm(dialog: HTMLElement) {
    await act(async () => fireEvent.submit(dialog.querySelector("form")!));
  }

  test("blocks edits until the Codex integration loads, then enforces the queue wait", async () => {
    await rs.mocked(getVerifiedCodexGuestOses).withImplementation(
      () => [GuestOs.LINUX],
      async () => {
        const { updates, pageTokens, continuations } =
          renderPagedIntegrationProfiles("codex");
        const dialog = await editProfile("codex-linux");
        const form = within(dialog);
        const name = form.getByRole("textbox", { name: "Name" });
        const wait = form.getByLabelText("Maximum queue wait (minutes)");
        const save = form.getByRole("button", { name: "Save changes" });
        await waitFor(() => expect(pageTokens).toEqual(["", "1"]));
        await type(name, "codex-renamed");
        await type(wait, "6");
        expect(save).toHaveProperty("disabled", true);
        expect(form.queryByText(missingIntegration)).toBeNull();
        await submitProfileForm(dialog);
        expect(updates).toHaveLength(0);

        await act(async () =>
          continuations.release(continuations.active()[0]!.id),
        );
        await waitFor(() => expect(save).toHaveProperty("disabled", false));
        expect(name).toHaveProperty("value", "codex-renamed");
        expect(wait).toHaveProperty("value", "6");
        await click(save);
        expect(
          form.getByText("OpenAI waits at most 5 minutes for an executor."),
        ).toBeTruthy();
        expect(updates).toHaveLength(0);

        await type(wait, "5");
        await click(save);
        await screen.findByText("codex-renamed · Agent session · Linux");
        expect(updates).toMatchObject([
          {
            runnerProfileId: MOCK_IDS.codexProfile,
            profile: {
              name: "codex-renamed",
              maxQueueWait: durationFromMs(300_000),
            },
            updateMask: { paths: ["name"] },
          },
        ]);
      },
    );
  });

  test("retains a Cursor edit through a failed continuation and validates it after retry", async () => {
    const { updates, pageTokens, continuations } =
      renderPagedIntegrationProfiles("cursor");
    const dialog = await editProfile("cursor-linux");
    const form = within(dialog);
    const save = form.getByRole("button", { name: "Save changes" });
    await waitFor(() => expect(pageTokens).toEqual(["", "1"]));
    // An invalid name is the retained edit that validation rejects later.
    await type(form.getByRole("textbox", { name: "Name" }), "Cursor Renamed");
    expect(save).toHaveProperty("disabled", true);
    await submitProfileForm(dialog);
    expect(updates).toHaveLength(0);

    await act(async () =>
      continuations.release(continuations.active()[0]!.id, true),
    );
    const retry = await form.findByRole("button", { name: "Try again" });
    expect(save).toHaveProperty("disabled", true);
    expect(form.queryByText(missingIntegration)).toBeNull();
    await submitProfileForm(dialog);
    expect(updates).toHaveLength(0);

    await click(retry);
    await waitFor(() => expect(pageTokens).toEqual(["", "1", "1"]));
    expect(save).toHaveProperty("disabled", true);
    expect(form.queryByText(missingIntegration)).toBeNull();
    await act(async () => continuations.release(continuations.active()[0]!.id));
    await waitFor(() => expect(save).toHaveProperty("disabled", false));
    expect(
      (form.getByRole("textbox", { name: "Name" }) as HTMLInputElement).value,
    ).toBe("Cursor Renamed");
    await click(save);
    expect(form.getByText(/^Use 1 to 40 lowercase letters/)).toBeTruthy();
    expect(updates).toHaveLength(0);

    await type(form.getByRole("textbox", { name: "Name" }), "cursor-renamed");
    await click(save);
    await screen.findByText("cursor-renamed · Agent session · Linux");
    expect(updates).toHaveLength(1);
  });

  test.each(["cursor-linux", "linux-build"])(
    "saves %s while an unrelated integration page is pending",
    async (name) => {
      const { updates, pageTokens, continuations } =
        renderPagedIntegrationProfiles("codex");
      const dialog = await editProfile(name);
      const form = within(dialog);
      const edited = `${name}-renamed`;
      await waitFor(() => expect(pageTokens).toEqual(["", "1"]));
      await type(form.getByRole("textbox", { name: "Name" }), edited);
      await click(form.getByRole("button", { name: "Save changes" }));
      await screen.findByText(new RegExp(`^${edited} · `));
      expect(updates).toHaveLength(1);
      await act(async () =>
        continuations.release(continuations.active()[0]!.id),
      );
    },
  );

  test("explains a missing saved integration only after a successful final page", async () => {
    const { updates, pageTokens, continuations } =
      renderPagedIntegrationProfiles("missing");
    const dialog = await editProfile("cursor-linux");
    const form = within(dialog);
    const name = form.getByRole("textbox", { name: "Name" });
    await type(name, "cursor-renamed");
    await waitFor(() => expect(pageTokens).toEqual(["", "1"]));
    expect(form.queryByText(missingIntegration)).toBeNull();

    await act(async () => continuations.release(continuations.active()[0]!.id));
    expect(await form.findByRole("alert")).toHaveProperty(
      "textContent",
      missingIntegration,
    );
    expect(name).toHaveProperty("value", "cursor-renamed");
    expect(form.getByRole("button", { name: "Save changes" })).toHaveProperty(
      "disabled",
      true,
    );
    await submitProfileForm(dialog);
    expect(updates).toHaveLength(0);
  });

  test.each(["create", "edit"] as const)(
    "blocks the %s request when no Codex guest OS is verified",
    async (mode) => {
      const mock = createMockTransport();
      const saveProfile = rs.fn();
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
        transport: {
          ...mock,
          unary(method, ...args) {
            if (
              method.name ===
                RunnerProfileService.method.createRunnerProfile.name ||
              method.name ===
                RunnerProfileService.method.updateRunnerProfile.name
            ) {
              saveProfile();
            }
            return mock.unary(method, ...args);
          },
        },
      });
      const creating = mode === "create";
      if (creating) {
        await click(
          await screen.findByRole("button", { name: "Create runner profile" }),
        );
      } else {
        const row = (
          await screen.findByText("codex-linux · Agent session · Linux")
        ).closest("li")!;
        await click(within(row).getByRole("button", { name: "Edit" }));
      }
      const dialog = await screen.findByRole("dialog", {
        name: creating ? "Create a runner profile" : "Edit codex-linux",
      });
      const form = within(dialog);
      const name = form.getByRole("textbox", { name: "Name" });
      await type(name, "codex-check");
      if (creating) {
        await selectProfileOption(dialog, "Workload kind", "Agent session");
        await selectProfileOption(
          dialog,
          "Agent integration",
          "codex-prod (OpenAI Codex)",
        );
        const wait = form.getByLabelText("Maximum queue wait (minutes)");
        await type(wait, "5");
        fireEvent.blur(wait);
      }
      expect(
        await form.findByText(
          /SandRun has not verified a guest OS for OpenAI Codex/,
        ),
      ).toBeTruthy();
      const guestOs = form.getByRole("combobox", { name: "Guest OS" });
      expect(guestOs).toHaveProperty("disabled", true);
      await click(guestOs);
      expect(
        screen.queryAllByRole("option", { name: /^(Linux|macOS|Windows)$/ }),
      ).toHaveLength(0);
      expect(
        form.getByRole("button", {
          name: creating ? "Create profile" : "Save changes",
        }),
      ).toHaveProperty("disabled", true);
      await act(async () => {
        fireEvent.submit(name.closest("form")!);
      });
      expect(saveProfile).not.toHaveBeenCalled();
    },
  );

  test("clears a stale OS and enforces the queue wait when only Linux is verified", async () => {
    await rs.mocked(getVerifiedCodexGuestOses).withImplementation(
      () => [GuestOs.LINUX],
      async () => {
        const mock = createMockTransport();
        const createProfile = rs.fn();
        renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
          transport: {
            ...mock,
            unary(method, ...args) {
              const request = create(method.input, args[3]);
              if (isMessage(request, CreateRunnerProfileRequestSchema)) {
                createProfile(request.profile);
              }
              return mock.unary(method, ...args);
            },
          },
        });
        await click(
          await screen.findByRole("button", { name: "Create runner profile" }),
        );
        const dialog = await screen.findByRole("dialog", {
          name: "Create a runner profile",
        });
        const form = within(dialog);
        await type(
          form.getByRole("textbox", { name: "Name" }),
          "codex-verified-check",
        );
        await selectProfileOption(dialog, "Guest OS", "macOS");
        await selectProfileOption(dialog, "Workload kind", "Agent session");
        await selectProfileOption(
          dialog,
          "Agent integration",
          "codex-prod (OpenAI Codex)",
        );
        const wait = form.getByLabelText("Maximum queue wait (minutes)");
        await type(wait, "5");
        fireEvent.blur(wait);
        const submit = form.getByRole("button", { name: "Create profile" });
        await click(submit);
        expect(form.getByText("Select a guest OS.")).toBeTruthy();
        expect(createProfile).not.toHaveBeenCalled();

        const guestOs = form.getByRole("combobox", { name: "Guest OS" });
        expect(guestOs.textContent).toContain("Select a guest OS");
        await click(guestOs);
        const options = screen.getAllByRole("option", {
          name: /^(Linux|macOS|Windows)$/,
        });
        expect(options.map((option) => option.textContent)).toEqual(["Linux"]);
        await click(options[0]!);
        await type(wait, "6");
        fireEvent.blur(wait);
        await click(submit);
        expect(
          form.getByText("OpenAI waits at most 5 minutes for an executor."),
        ).toBeTruthy();
        expect(createProfile).not.toHaveBeenCalled();

        await type(wait, "5");
        fireEvent.blur(wait);
        await click(submit);
        expect(
          await screen.findByText(
            "codex-verified-check · Agent session · Linux",
          ),
        ).toBeTruthy();
        expect(createProfile).toHaveBeenCalledExactlyOnceWith(
          expect.objectContaining({
            guestOs: GuestOs.LINUX,
            source: { case: "baseImage", value: GuestOs.LINUX },
            maxQueueWait: durationFromMs(300_000),
          }),
        );
      },
    );
  });

  test("translates visible profile errors when the language changes", async () => {
    const initial = await loadInitialLanguage(["en-US"]);
    let i18n: I18nState | undefined;
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      i18n: { initial, onState: (state) => (i18n = state) },
    });
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    const form = within(
      await screen.findByRole("dialog", { name: "Create a runner profile" }),
    );
    await type(form.getByRole("spinbutton", { name: "vCPUs" }), "2000");
    await click(form.getByRole("button", { name: "Create profile" }));
    // One error with an example value and one with a limit.
    expect(
      form.getByText(
        "Use 1 to 40 lowercase letters (a–z), digits and single hyphens. The name must start and end with a letter or digit, for example linux-build.",
      ),
    ).toBeTruthy();
    expect(
      form.getByText("Enter a whole number of vCPUs from 1 to 1,024."),
    ).toBeTruthy();

    await act(async () => {
      await i18n!.setLanguage("ko");
    });
    await settle();

    // The dialog stays open with its draft and shows the Korean errors.
    const korean = within(
      await screen.findByRole("dialog", { name: "러너 프로필 만들기" }),
    );
    expect(
      korean.getByText(
        "소문자(a~z), 숫자, 연속되지 않는 하이픈으로 1~40자를 입력하세요. 첫 글자와 마지막 글자는 소문자 또는 숫자여야 합니다. 예: linux-build",
      ),
    ).toBeTruthy();
    expect(
      korean.getByText("vCPU 개수를 1~1,024 사이의 정수로 입력하세요."),
    ).toBeTruthy();
    expect(
      (korean.getByRole("spinbutton", { name: "vCPU 수" }) as HTMLInputElement)
        .value,
    ).toBe("2000");
    expect(
      screen.queryByText("Enter a whole number of vCPUs from 1 to 1,024."),
    ).toBeNull();
  });

  test("resolves a later-page integration's name, vendor and ID", async () => {
    const mock = createMockTransport({ agentIntegrationPageSize: 1 });
    const createProfile = rs.fn();
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: {
        ...mock,
        async unary(method, signal, timeout, header, input, context) {
          const request = create(method.input, input);
          if (isMessage(request, CreateRunnerProfileRequestSchema)) {
            createProfile(
              request.organizationId,
              request.profile?.agentIntegrationId,
            );
          }
          return mock.unary(method, signal, timeout, header, input, context);
        },
      },
    });
    expect(
      await screen.findByText("Integration: cursor-team (Cursor)"),
    ).toBeTruthy();
    await click(screen.getByRole("button", { name: "Create runner profile" }));
    const form = within(
      await screen.findByRole("dialog", { name: "Create a runner profile" }),
    );
    await type(form.getByRole("textbox", { name: "Name" }), "cursor-later");
    await click(form.getByRole("combobox", { name: "Workload kind" }));
    await click(await screen.findByRole("option", { name: "Agent session" }));
    await click(form.getByRole("combobox", { name: "Agent integration" }));
    await click(
      await screen.findByRole("option", { name: "cursor-team (Cursor)" }),
    );
    await click(form.getByRole("combobox", { name: "Guest OS" }));
    await click(await screen.findByRole("option", { name: "Linux" }));
    await click(form.getByRole("button", { name: "Create profile" }));
    expect(
      await screen.findByText("cursor-later · Agent session · Linux"),
    ).toBeTruthy();
    expect(createProfile).toHaveBeenCalledExactlyOnceWith(
      MOCK_IDS.acme,
      MOCK_IDS.cursorIntegration,
    );

    const profile = screen
      .getByText("cursor-later · Agent session · Linux")
      .closest("li")!;
    await click(within(profile).getByRole("button", { name: "Edit" }));
    const edit = within(
      await screen.findByRole("dialog", { name: "Edit cursor-later" }),
    );
    expect(
      edit.getByRole("combobox", { name: "Agent integration" }),
    ).toHaveProperty("disabled", true);
  });

  test("offers only Linux and macOS and explains why Windows is missing", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Create a runner profile",
    });
    const form = within(dialog);
    expect(
      form.getByText(
        "Windows is not available yet because Windows guests cannot use the outbound networking that SandRun requires.",
      ),
    ).toBeTruthy();
    await click(form.getByRole("combobox", { name: "Guest OS" }));
    expect(
      screen
        .getAllByRole("option", { name: /^(Linux|macOS|Windows)$/ })
        .map((option) => option.textContent),
    ).toEqual(["Linux", "macOS"]);
  });

  test("keeps a legacy Windows profile editable and deletable", async () => {
    const mock = createMockTransport();
    const updated: UpdateRunnerProfileRequest[] = [];
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: {
        ...mock,
        async unary(method, signal, timeout, header, input, context) {
          const request = create(method.input, input);
          if (isMessage(request, UpdateRunnerProfileRequestSchema)) {
            updated.push(request);
          }
          return mock.unary(method, signal, timeout, header, input, context);
        },
      },
    });
    const row = (await screen.findByText(/^windows-dev · /)).closest("li")!;
    expect(
      within(row).getByText(
        "Windows runner profiles are not supported yet, so this profile cannot run work. Edit it to use Linux or macOS, or delete it.",
      ),
    ).toBeTruthy();
    await click(within(row).getByRole("button", { name: "Edit" }));
    const dialog = screen.getByRole("dialog", { name: "Edit windows-dev" });
    const form = within(dialog);
    // The dialog does not offer Windows, so the saved guest OS shows no choice.
    expect(
      form.getByRole("combobox", { name: "Guest OS" }).textContent,
    ).toContain("Select a guest OS");

    await click(form.getByRole("button", { name: "Save changes" }));
    expect(
      form.getByText(
        "Windows runner profiles are not supported yet. Select Linux or macOS.",
      ),
    ).toBeTruthy();
    expect(updated).toHaveLength(0);

    await selectProfileOption(dialog, "Guest OS", "macOS");
    await type(form.getByRole("textbox", { name: "Workspace path" }), "/work");
    await click(form.getByRole("button", { name: "Save changes" }));
    await screen.findByText(/^windows-dev · Dev session · macOS/);
    expect(updated).toHaveLength(1);
    expect(updated[0]?.profile?.guestOs).toBe(GuestOs.MACOS);
    expect(updated[0]?.updateMask?.paths).toContain("guest_os");

    const repaired = (await screen.findByText(/^windows-dev · /)).closest(
      "li",
    )!;
    await click(within(repaired).getByRole("button", { name: "Delete" }));
    await click(
      within(
        screen.getByRole("alertdialog", { name: "Delete windows-dev?" }),
      ).getByRole("button", { name: "Delete profile" }),
    );
    await waitFor(() =>
      expect(screen.queryByText(/^windows-dev · /)).toBeNull(),
    );
  });

  test("deletes a legacy Windows profile without editing it", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    const row = (await screen.findByText(/^windows-dev · /)).closest("li")!;
    await click(within(row).getByRole("button", { name: "Delete" }));
    await click(
      within(
        screen.getByRole("alertdialog", { name: "Delete windows-dev?" }),
      ).getByRole("button", { name: "Delete profile" }),
    );
    await waitFor(() =>
      expect(screen.queryByText(/^windows-dev · /)).toBeNull(),
    );
  });

  test("rejects duration drafts that only round to the saved values", async () => {
    const mock = createMockTransport();
    let saves = 0;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.updateRunnerProfile.name
        ) {
          saves += 1;
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });
    const label = await screen.findByLabelText("runs-on label of linux-build");
    await click(
      within(label.closest("li")!).getByRole("button", { name: "Edit" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-build",
    });
    const form = within(dialog);
    const submit = form.getByRole("button", { name: "Save changes" });
    const name = form.getByRole("textbox", { name: "Name" });

    for (const nextName of ["linux-build", "renamed-build"]) {
      await type(name, nextName);
      for (const field of [
        "Idle TTL (minutes)",
        "Maximum TTL (hours)",
        "Maximum queue wait (minutes)",
      ]) {
        const input = form.getByLabelText<HTMLInputElement>(field);
        const saved = input.value;
        const draft = `${saved}${saved.includes(".") ? "" : "."}00000000000000000001`;
        expect(Number(draft)).toBe(Number(saved));

        await type(input, draft);
        await click(submit);

        expect(input.getAttribute("aria-invalid")).toBe("true");
        expect(
          form.getByText("Enter a duration in whole milliseconds."),
        ).toBeTruthy();
        expect(screen.getByRole("dialog")).toBe(dialog);
        expect(saves).toBe(0);
        await type(input, saved);
      }
    }
  });

  test.each(["create", "edit"] as const)(
    "keeps the %s dialog open without sending a request for invalid resources",
    async (mode) => {
      const mock = createMockTransport();
      const saves: {
        method: string;
        request: CreateRunnerProfileRequest | UpdateRunnerProfileRequest;
      }[] = [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (
            method.name ===
              RunnerProfileService.method.createRunnerProfile.name ||
            method.name === RunnerProfileService.method.updateRunnerProfile.name
          ) {
            saves.push({
              method: method.name,
              request: args[3] as
                CreateRunnerProfileRequest | UpdateRunnerProfileRequest,
            });
          }
          return mock.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

      const creating = mode === "create";
      if (creating) {
        await click(
          await screen.findByRole("button", { name: "Create runner profile" }),
        );
      } else {
        const label = await screen.findByLabelText(
          "runs-on label of linux-build",
        );
        const profile = label.closest("li")!;
        await click(within(profile).getByRole("button", { name: "Edit" }));
      }
      const dialog = await screen.findByRole("dialog", {
        name: creating ? "Create a runner profile" : "Edit linux-build",
      });
      const form = within(dialog);
      if (creating) {
        await type(form.getByRole("textbox", { name: "Name" }), "bounds-test");
      }
      const submit = form.getByRole("button", {
        name: creating ? "Create profile" : "Save changes",
      });
      const resources = [
        [
          "vCPUs",
          "1.5",
          "3000000000",
          "1024",
          "Enter at least 1 vCPU.",
          "Enter a whole number of vCPUs from 1 to 1,024.",
        ],
        [
          "Memory (MiB)",
          "4096.5",
          "10000000000000000000",
          "16777216",
          "Enter the memory in MiB.",
          "Enter a whole number of MiB from 1 to 16,777,216.",
        ],
        [
          "Disk (GiB)",
          "32.5",
          "1048577",
          "1048576",
          "Enter the disk size in GiB.",
          "Enter a whole number of GiB from 1 to 1,048,576.",
        ],
      ] as const;
      for (const [
        label,
        fraction,
        oversized,
        maximum,
        missingError,
        rangeError,
      ] of resources) {
        const input = form.getByLabelText<HTMLInputElement>(label);
        for (const [draft, message] of [
          ["0", missingError],
          [fraction, rangeError],
          ["", missingError],
          [oversized, rangeError],
        ] as const) {
          await type(input, draft);
          fireEvent.blur(input);
          await click(submit);

          expect(input.value).toBe(draft);
          expect(input.getAttribute("aria-invalid")).toBe("true");
          expect(form.getByText(message)).toBeTruthy();
          expect(screen.getByRole("dialog")).toBe(dialog);
          expect(saves).toHaveLength(0);
        }
        await type(input, creating ? maximum : "1");
      }
      await click(submit);

      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(saves).toHaveLength(1);
      expect(saves[0]).toMatchObject({
        method: creating ? "CreateRunnerProfile" : "UpdateRunnerProfile",
        request: {
          profile: {
            resources: creating
              ? { vcpuCount: 1024, memoryMib: 16777216n, diskGib: 1048576n }
              : { vcpuCount: 1, memoryMib: 1n, diskGib: 1n },
          },
          ...(!creating && {
            updateMask: {
              paths: [
                "resources.vcpu_count",
                "resources.memory_mib",
                "resources.disk_gib",
              ],
            },
          }),
        },
      });
    },
  );

  test.each(["create", "edit"] as const)(
    "validates profile durations as exact decimals in the %s dialog",
    async (mode) => {
      const mock = createMockTransport();
      const saves: {
        method: string;
        request: CreateRunnerProfileRequest | UpdateRunnerProfileRequest;
      }[] = [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (
            method.name ===
              RunnerProfileService.method.createRunnerProfile.name ||
            method.name === RunnerProfileService.method.updateRunnerProfile.name
          ) {
            saves.push({
              method: method.name,
              request: args[3] as
                CreateRunnerProfileRequest | UpdateRunnerProfileRequest,
            });
          }
          return mock.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

      const creating = mode === "create";
      if (creating) {
        await click(
          await screen.findByRole("button", { name: "Create runner profile" }),
        );
      } else {
        const label = await screen.findByLabelText(
          "runs-on label of linux-build",
        );
        const profile = label.closest("li")!;
        await click(within(profile).getByRole("button", { name: "Edit" }));
      }
      const dialog = await screen.findByRole("dialog", {
        name: creating ? "Create a runner profile" : "Edit linux-build",
      });
      const form = within(dialog);
      if (creating) {
        await type(
          form.getByRole("textbox", { name: "Name" }),
          "duration-test",
        );
      }
      const submit = form.getByRole("button", {
        name: creating ? "Create profile" : "Save changes",
      });
      // The exponents -1000 and -1001 are on either side of the exponent
      // cutoff that the draft parser once used to skip the exactness check.
      const fractions = [
        "1.0010000000000001",
        "1.00000000000000000001",
        "1.5e-1000",
        "1.5e-1001",
      ] as const;
      for (const label of [
        "Idle TTL (minutes)",
        "Maximum TTL (hours)",
        "Maximum queue wait (minutes)",
      ]) {
        const input = form.getByLabelText<HTMLInputElement>(label);
        for (const draft of fractions) {
          await type(input, draft);
          fireEvent.blur(input);
          await click(submit);

          expect(input.value).toBe(draft);
          expect(input.getAttribute("aria-invalid")).toBe("true");
          expect(
            form.getByText("Enter a duration in whole milliseconds."),
          ).toBeTruthy();
          expect(screen.getByRole("dialog")).toBe(dialog);
          expect(saves).toHaveLength(0);
        }
        await type(input, "1");
      }
      await type(form.getByLabelText("Maximum TTL (hours)"), "2");
      await type(form.getByLabelText("Idle TTL (minutes)"), "1001e-3");
      await type(form.getByLabelText("Maximum queue wait (minutes)"), "1.001");
      if (creating) {
        for (const [label, value] of [
          ["vCPUs", "1"],
          ["Memory (MiB)", "1"],
          ["Disk (GiB)", "1"],
        ] as const) {
          await type(form.getByLabelText(label), value);
        }
      }
      await click(submit);

      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(saves).toHaveLength(1);
      expect(saves[0]!.request.profile).toMatchObject({
        idleTtl: { seconds: 60n, nanos: 60_000_000 },
        maxTtl: { seconds: 7200n },
        maxQueueWait: { seconds: 60n, nanos: 60_000_000 },
      });
    },
  );

  test.each([
    ["create", 10],
    ["create", 4],
    ["edit", 0],
    ["edit", 4],
  ] as const)(
    "blocks invalid warm counts on %s and saves the corrected count %i",
    async (mode, corrected) => {
      const mock = createMockTransport();
      const saves: (CreateRunnerProfileRequest | UpdateRunnerProfileRequest)[] =
        [];
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (
            method.name ===
              RunnerProfileService.method.createRunnerProfile.name ||
            method.name === RunnerProfileService.method.updateRunnerProfile.name
          ) {
            saves.push(
              args[3] as
                CreateRunnerProfileRequest | UpdateRunnerProfileRequest,
            );
          }
          return mock.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

      const creating = mode === "create";
      if (creating) {
        await click(
          await screen.findByRole("button", { name: "Create runner profile" }),
        );
      } else {
        const row = (
          await screen.findByLabelText("runs-on label of linux-build")
        ).closest("li")!;
        await click(within(row).getByRole("button", { name: "Edit" }));
      }
      const dialog = await screen.findByRole("dialog", {
        name: creating ? "Create a runner profile" : "Edit linux-build",
      });
      const form = within(dialog);
      if (creating) {
        await type(form.getByLabelText("Name"), "warm-count-check");
      }
      const warmCount = form.getByLabelText<HTMLInputElement>("Warm count");
      const submit = form.getByRole("button", {
        name: creating ? "Create profile" : "Save changes",
      });

      for (const draft of ["1.5", "11", ""]) {
        await type(warmCount, draft);
        await act(async () => fireEvent.blur(warmCount));
        await click(submit);

        expect(warmCount.value).toBe(draft);
        expect(warmCount.getAttribute("aria-invalid")).toBe("true");
        expect(form.getByText("Enter a warm count from 0 to 10.")).toBeTruthy();
        expect(screen.getByRole("dialog")).toBe(dialog);
        expect(saves).toHaveLength(0);
      }

      await type(warmCount, String(corrected));
      await click(submit);

      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(saves).toHaveLength(1);
      expect(saves[0]).toMatchObject({
        profile: { warmCount: corrected },
        ...(!creating && { updateMask: { paths: ["warm_count"] } }),
      });
    },
  );

  test("shows a subsecond maximum queue wait in the profile row", async () => {
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name
        ) {
          const message = response.message as ListRunnerProfilesResponse;
          message.profiles = message.profiles.map((profile) =>
            profile.runnerProfileId === MOCK_IDS.linuxProfile
              ? { ...profile, maxQueueWait: durationFromMs(300) }
              : profile,
          );
        }
        return response;
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

    const row = (
      await screen.findByText("linux-build · GitHub job · Linux")
    ).closest("li")!;
    expect(row.textContent).toContain("queue wait at most 300 ms");
  });

  test.each([
    [
      "en-US",
      90_000,
      "linux-build · GitHub job · Linux",
      "queue wait at most 1 min 30 s",
    ],
    ["fr-FR", 1500, null, "1,5 s"],
  ] as const)(
    "shows the exact maximum queue wait in the profile row for %s",
    async (locale, waitMs, rowName, expected) => {
      const mock = createMockTransport();
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          const response = await mock.unary(method, ...args);
          if (
            method.name === RunnerProfileService.method.listRunnerProfiles.name
          ) {
            const message = response.message as ListRunnerProfilesResponse;
            message.profiles = message.profiles.map((profile) =>
              profile.runnerProfileId === MOCK_IDS.linuxProfile
                ? { ...profile, maxQueueWait: durationFromMs(waitMs) }
                : profile,
            );
          }
          return response;
        },
      };
      // loadInitialLanguage sets the document language. Later tests that type
      // decimal values into number inputs expect the default one.
      const documentLang = document.documentElement.lang;
      const initial = await loadInitialLanguage([locale]);
      try {
        renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
          transport,
          i18n: { initial, onState: () => {} },
        });

        const row = (
          await screen.findByText(
            rowName ?? "linux-build · Tâche GitHub · Linux",
          )
        ).closest("li")!;
        expect(row.textContent).toContain(expected);
      } finally {
        document.documentElement.lang = documentLang;
      }
    },
  );

  test("formats profile resource counts with the selected language", async () => {
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name
        ) {
          const message = response.message as ListRunnerProfilesResponse;
          message.profiles = message.profiles.map((profile) =>
            profile.runnerProfileId === MOCK_IDS.linuxProfile
              ? {
                  ...profile,
                  warmCount: 1234,
                  resources: {
                    ...profile.resources!,
                    vcpuCount: 1024,
                    // Beyond Number.MAX_SAFE_INTEGER (9007199254740991).
                    memoryMib: 9007199254740993n,
                    diskGib: 4096n,
                  },
                }
              : profile,
          );
        }
        return response;
      },
    };
    // loadInitialLanguage sets the document language. Later tests that type
    // decimal values into number inputs expect the default one.
    const documentLang = document.documentElement.lang;
    const initial = await loadInitialLanguage(["de-DE"]);
    try {
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
        transport,
        i18n: { initial, onState: () => {} },
      });

      const row = (
        await screen.findByText("linux-build · GitHub-Job · Linux")
      ).closest("li")!;
      const summary = row.querySelector(".muted")!.textContent!;
      expect(summary).toContain("1.024 vCPU");
      expect(summary).toContain("9.007.199.254.740.993 MiB");
      expect(summary).toContain("4.096 GiB");
      expect(summary).toContain("1.234 vorgewärmt");
    } finally {
      document.documentElement.lang = documentLang;
    }
  });

  test("aborts a held runner profile continuation and restarts from the first page on refresh", async () => {
    const { transport, state } = completeListFixture(createMockTransport());
    const client = renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport,
    });
    await waitFor(() =>
      expect(state.profileTokens).toEqual(["", MOCK_IDS.linuxProfile]),
    );

    await act(() => refreshRunnerProfiles(client, transport, MOCK_IDS.acme));

    expect(state.profileContinuationAborted).toBe(true);
    const list = await screen.findByRole("list", { name: "Runner profiles" });
    expect(within(list).getAllByRole("listitem").length).toBeGreaterThan(1);
    expect(state.profileTokens.slice(0, 4)).toEqual([
      "",
      MOCK_IDS.linuxProfile,
      "",
      MOCK_IDS.linuxProfile,
    ]);
  });

  test("follows the token after a full second page to an empty terminal page", async () => {
    const mock = createMockTransport({ runnerProfileCount: 400 });
    const pages: ListRunnerProfilesRequest[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name
        ) {
          pages.push(args[3] as ListRunnerProfilesRequest);
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, { transport });

    const list = await screen.findByRole("list", { name: "Runner profiles" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows).toHaveLength(400);
    expect(rows[0]?.textContent).toContain("linux-build");
    expect(rows[399]?.textContent).toContain("fixture-linux-");
    // Each full page resumes after its last profile ID.
    const [, second] = pages.map((page) => page.pageToken);
    expect(second).toMatch(/^[0-9a-f-]{36}$/);
    expect(
      pages.map(({ organizationId, pageSize, pageToken }) => [
        organizationId,
        pageSize,
        pageToken,
      ]),
    ).toEqual([
      [MOCK_IDS.acme, 200, ""],
      [MOCK_IDS.acme, 200, second],
      [MOCK_IDS.acme, 200, MOCK_IDS.lastProfile],
    ]);
  });

  test("keeps work visible after a continuation fails and retries the full list", async () => {
    const mock = createMockTransport({ runnerProfileCount: 201 });
    const pages: string[] = [];
    const selectedProfiles: string[] = [];
    let fail = true;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name === RunnerProfileService.method.listRunnerProfiles.name
        ) {
          const { pageSize, pageToken } = args[3] as ListRunnerProfilesRequest;
          if (pageSize === MAX_PAGE_SIZE) {
            pages.push(pageToken);
            if (pageToken !== "" && fail) {
              fail = false;
              throw new ConnectError("continuation failed", Code.Internal);
            }
          }
        }
        if (
          method.name === WorkService.method.listRequests.name ||
          method.name === WorkService.method.listRunners.name
        ) {
          const { runnerProfileId } = args[3] as
            ListRequestsRequest | ListRunnersRequest;
          if (runnerProfileId) selectedProfiles.push(runnerProfileId);
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, {
      transport,
      staleTime: 10_000,
    });

    const error = (
      await screen.findByText(/^Could not load runner profiles/)
    ).closest<HTMLElement>('[role="alert"]')!;
    const requests = await screen.findByRole("table", { name: "Requests" });
    const waitingJob = within(requests).getByRole("row", {
      name: /test \(ubuntu\)/,
    });
    expect(within(waitingJob).queryByText("linux-build")).toBeNull();
    const filter = screen.getByRole<HTMLButtonElement>("combobox", {
      name: "Runner profile",
    });
    expect(filter.disabled).toBe(true);

    await click(within(error).getByRole("button", { name: "Try again" }));
    expect(await within(waitingJob).findByText("linux-build")).toBeTruthy();
    expect(filter.disabled).toBe(false);
    await click(filter);
    await click(await screen.findByRole("option", { name: "linux-build" }));

    await click(screen.getByRole("link", { name: "Runners" }));
    const runners = await screen.findByRole("table", { name: "Runners" });
    expect(within(runners).getAllByText("linux-build")).toHaveLength(2);
    await click(screen.getByRole("combobox", { name: "Runner profile" }));
    await click(await screen.findByRole("option", { name: "linux-build" }));

    await click(screen.getByRole("link", { name: "Overview" }));
    const queue = await screen.findByRole("table", {
      name: "Waiting requests",
    });
    expect(within(queue).getByText("linux-build")).toBeTruthy();
    expect(pages[1]).toMatch(/^[0-9a-f-]{36}$/);
    expect(pages).toEqual(["", pages[1], "", pages[1]]);
    expect(selectedProfiles).toEqual([
      MOCK_IDS.linuxProfile,
      MOCK_IDS.linuxProfile,
    ]);
  });

  test("shows the runs-on label of GitHub job profiles", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    const label = await screen.findByLabelText("runs-on label of linux-build");
    expect(label.textContent).toBe("sandrun-linux-build");
  });

  test.each(["create", "edit"] as const)(
    "validates the Template ID before %s sends a mutation",
    async (mode) => {
      const mock = createMockTransport();
      const saves: (CreateRunnerProfileRequest | UpdateRunnerProfileRequest)[] =
        [];
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
        transport: {
          ...mock,
          unary(method, ...args) {
            if (
              method.name ===
                RunnerProfileService.method.createRunnerProfile.name ||
              method.name ===
                RunnerProfileService.method.updateRunnerProfile.name
            ) {
              saves.push(args[3] as (typeof saves)[number]);
            }
            return mock.unary(method, ...args);
          },
        },
      });

      const creating = mode === "create";
      if (creating) {
        await click(
          await screen.findByRole("button", { name: "Create runner profile" }),
        );
      } else {
        const row = (await screen.findByText(/^linux-build ·/)).closest("li")!;
        await click(within(row).getByRole("button", { name: "Edit" }));
      }
      const dialog = await screen.findByRole("dialog", {
        name: creating ? "Create a runner profile" : "Edit linux-build",
      });
      const form = within(dialog);
      if (creating) {
        await type(
          form.getByRole("textbox", { name: "Name" }),
          "template-check",
        );
      }
      await selectProfileOption(dialog, "Source", "OwnSand template");
      const template = form.getByRole("textbox", { name: "Template ID" });
      const submit = form.getByRole("button", {
        name: creating ? "Create profile" : "Save changes",
      });
      const invalid = "Enter a valid UUID v7 for the template ID.";
      for (const [value, message] of [
        ["   ", "Enter the ID of an OwnSand template for this guest OS."],
        ["not-a-uuid", invalid],
        ["0193a000-0000-4000-8000-0000000000c9", invalid],
        ["0193a000-0000-7000-4000-0000000000c9", invalid],
      ] as const) {
        await type(template, value);
        await click(submit);
        expect(form.getByText(message)).toBeTruthy();
        expect(template.getAttribute("aria-invalid")).toBe("true");
        expect(screen.getByRole("dialog")).toBe(dialog);
        expect(saves).toHaveLength(0);
      }

      // The request carries the canonical lowercase form.
      const valid = "0193A000-0000-7000-8000-0000000000CA";
      await type(template, ` ${valid} `);
      await click(submit);
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(saves).toHaveLength(1);
      expect(saves[0]?.profile?.source).toEqual({
        case: "ownsandTemplateId",
        value: valid.toLowerCase(),
      });
    },
  );

  test("rejects malformed template sources and stores valid IDs in lowercase", async () => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const audit = createClient(AuditService, transport);
    const organization = { organizationId: MOCK_IDS.acme };
    const target = { ...organization, runnerProfileId: MOCK_IDS.linuxProfile };
    const { profile } = await profiles.getRunnerProfile(target);
    const createProfile = (value: string) =>
      profiles.createRunnerProfile({
        ...organization,
        profile: {
          ...profile!,
          name: "template-check",
          source: { case: "ownsandTemplateId", value },
        },
      });
    const updateProfile = (value: string) =>
      profiles.updateRunnerProfile({
        ...target,
        profile: { source: { case: "ownsandTemplateId", value } },
        updateMask: { paths: ["source"] },
      });
    const list = () => profiles.listRunnerProfiles(organization);
    const history = () => audit.listAuditEvents(organization);
    const before = structuredClone(await list());
    const auditBefore = structuredClone(await history());
    const valid = "0193A000-0000-7000-8000-0000000000C9";

    for (const save of [createProfile, updateProfile]) {
      for (const invalid of [
        "",
        "not-a-uuid",
        "0193a000-0000-4000-8000-0000000000c9",
        "0193a000-0000-7000-4000-0000000000c9",
        ` ${valid} `,
      ]) {
        await expect(save(invalid)).rejects.toMatchObject({
          code: Code.InvalidArgument,
          rawMessage: "invalid ownsand_template_id: must be a UUID v7",
        });
        expect(await list()).toEqual(before);
        expect(await history()).toEqual(auditBefore);
      }
    }

    const { profile: created } = await createProfile(valid);
    const { profile: updated } = await updateProfile(valid);
    const source = { case: "ownsandTemplateId", value: valid.toLowerCase() };
    expect(created?.source).toEqual(source);
    expect(updated?.source).toEqual(source);
    expect((await list()).profiles).toEqual(
      expect.arrayContaining([created, updated]),
    );
    expect((await history()).events).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          action: AuditAction.RUNNER_PROFILE_CREATED,
          targetId: created?.runnerProfileId,
        }),
        expect.objectContaining({
          action: AuditAction.RUNNER_PROFILE_UPDATED,
          targetId: target.runnerProfileId,
        }),
      ]),
    );
  });

  test("keeps a saved duration and the update mask when its displayed text is retyped", async () => {
    const mock = createMockTransport();
    const profiles = createClient(RunnerProfileService, mock);
    const target = {
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxProfile,
    };
    // 1 ms, 1.5 s and 1 s have no terminating decimal in minutes or hours.
    await profiles.updateRunnerProfile({
      ...target,
      profile: {
        idleTtl: { seconds: 0n, nanos: 1_000_000 },
        maxTtl: { seconds: 1n, nanos: 500_000_000 },
        maxQueueWait: { seconds: 1n },
      },
      updateMask: { paths: ["idle_ttl", "max_ttl", "max_queue_wait"] },
    });
    const requests: UpdateRunnerProfileRequest[] = [];
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          if (
            method.name === RunnerProfileService.method.updateRunnerProfile.name
          ) {
            requests.push(args[3] as UpdateRunnerProfileRequest);
          }
          return mock.unary(method, ...args);
        },
      },
    });

    const label = await screen.findByLabelText("runs-on label of linux-build");
    await click(
      within(label.closest("li")!).getByRole("button", { name: "Edit" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-build",
    });
    const form = within(dialog);
    const submit = form.getByRole("button", { name: "Save changes" });
    const fields = [
      "Idle TTL (minutes)",
      "Maximum TTL (hours)",
      "Maximum queue wait (minutes)",
    ].map((name) => form.getByLabelText<HTMLInputElement>(name));
    const displayed = fields.map((input) => input.value);
    expect(displayed).toEqual([
      String(1 / 60_000),
      String(1500 / 3_600_000),
      String(1000 / 60_000),
    ]);

    // Replace each value, then type the displayed text again.
    for (const [index, input] of fields.entries()) {
      await type(input, "5");
      await type(input, displayed[index]!);
      fireEvent.blur(input);
      expect(input.value).toBe(displayed[index]);
      expect(input.getAttribute("aria-invalid")).not.toBe("true");
    }
    await click(submit);
    expect(
      screen.queryByText("Enter a duration in whole milliseconds."),
    ).toBeNull();
    // Nothing changed, so the dialog closes without an update request.
    await waitFor(() => expect(dialog.isConnected).toBe(false));
    expect(requests).toHaveLength(0);

    await click(
      within(label.closest("li")!).getByRole("button", { name: "Edit" }),
    );
    const reopened = within(
      await screen.findByRole("dialog", { name: "Edit linux-build" }),
    );
    await type(reopened.getByLabelText<HTMLInputElement>("vCPUs"), "3");
    for (const [index, name] of [
      "Idle TTL (minutes)",
      "Maximum TTL (hours)",
      "Maximum queue wait (minutes)",
    ].entries()) {
      await type(
        reopened.getByLabelText<HTMLInputElement>(name),
        displayed[index]!,
      );
    }
    await click(reopened.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(requests).toHaveLength(1));
    expect(requests[0]!.updateMask?.paths).toEqual(["resources.vcpu_count"]);
  });

  test("preserves a newer memory and disk save when a stale dialog edits vCPUs", async () => {
    const mock = createMockTransport();
    const profiles = createClient(RunnerProfileService, mock);
    const target = {
      organizationId: MOCK_IDS.acme,
      runnerProfileId: MOCK_IDS.linuxProfile,
    };
    const saveResources = (
      vcpuCount: number,
      memoryMib: bigint,
      diskGib: bigint,
    ) =>
      profiles.updateRunnerProfile({
        ...target,
        profile: { resources: { vcpuCount, memoryMib, diskGib } },
        updateMask: { paths: ["resources"] },
      });
    await saveResources(2, 4096n, 32n);

    const requests: UpdateRunnerProfileRequest[] = [];
    // The profile fixture supports the API's nested mask independently of the mock.
    const fixture = createRouterTransport((router) => {
      router.rpc(
        RunnerProfileService.method.updateRunnerProfile,
        async (request) => {
          requests.push(request);
          if (!request.updateMask?.paths.includes("resources.vcpu_count")) {
            return profiles.updateRunnerProfile(request);
          }
          const { profile } = await profiles.getRunnerProfile(target);
          return saveResources(
            request.profile!.resources!.vcpuCount,
            profile!.resources!.memoryMib,
            profile!.resources!.diskGib,
          );
        },
      );
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          return method.name ===
            RunnerProfileService.method.updateRunnerProfile.name
            ? fixture.unary(method, ...args)
            : mock.unary(method, ...args);
        },
      },
    });

    const label = await screen.findByLabelText("runs-on label of linux-build");
    const row = within(label.closest("li")!);
    expect(row.getByText(/2 vCPU · 4,096 MiB · 32 GiB/)).toBeTruthy();
    await click(row.getByRole("button", { name: "Edit" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-build",
    });
    const form = within(dialog);
    const vcpus = form.getByLabelText<HTMLInputElement>("vCPUs");
    expect(vcpus.value).toBe("2");
    await saveResources(2, 8192n, 64n);
    await type(vcpus, "4");
    await click(form.getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(dialog.isConnected).toBe(false));
    expect(requests.map((request) => request.updateMask?.paths)).toEqual([
      ["resources.vcpu_count"],
    ]);
    const { profile } = await profiles.getRunnerProfile(target);
    expect(profile?.resources).toMatchObject({
      vcpuCount: 4,
      memoryMib: 8192n,
      diskGib: 64n,
    });
  });

  test("rejects a duplicate rename without changing profiles or audit events", async () => {
    const transport = createMockTransport();
    const profiles = createClient(RunnerProfileService, transport);
    const audit = createClient(AuditService, transport);
    const organization = { organizationId: MOCK_IDS.acme };
    const [profilesBefore, auditBefore] = await Promise.all([
      profiles.listRunnerProfiles(organization),
      audit.listAuditEvents(organization),
    ]);

    await expect(
      profiles.updateRunnerProfile({
        ...organization,
        runnerProfileId: MOCK_IDS.linuxProfile,
        profile: { name: "codex-linux" },
        updateMask: { paths: ["name"] },
      }),
    ).rejects.toMatchObject({
      code: Code.AlreadyExists,
      rawMessage: "a runner profile with this name exists",
    });

    const [profilesAfter, auditAfter] = await Promise.all([
      profiles.listRunnerProfiles(organization),
      audit.listAuditEvents(organization),
    ]);
    expect(profilesAfter).toEqual(profilesBefore);
    expect(auditAfter).toEqual(auditBefore);
  });

  test.each(["linux-build", "linux-build-new"])(
    "accepts a name update to %s and returns the runs-on label",
    async (name) => {
      const profiles = createClient(
        RunnerProfileService,
        createMockTransport(),
      );
      const { profile } = await profiles.updateRunnerProfile({
        organizationId: MOCK_IDS.acme,
        runnerProfileId: MOCK_IDS.linuxProfile,
        profile: { name },
        updateMask: { paths: ["name"] },
      });

      expect(profile).toMatchObject({ name, githubLabel: `sandrun-${name}` });
    },
  );

  test("keeps the edit dialog open and shows the duplicate-name error", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    const profiles = await screen.findByRole("list", {
      name: "Runner profiles",
    });
    const row = within(profiles)
      .getByText(/^linux-build ·/)
      .closest("li")!;
    await click(within(row).getByRole("button", { name: "Edit" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Edit linux-build",
    });
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "codex-linux",
    );
    await click(within(dialog).getByRole("button", { name: "Save changes" }));

    expect(
      await within(dialog).findByText("a runner profile with this name exists"),
    ).toBeTruthy();
    expect(screen.getByRole("dialog", { name: "Edit linux-build" })).toBe(
      dialog,
    );
  });

  test("a new profile can use the default priority of the workload kind", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    await settle(60);
    const create = screen.getByRole("dialog", {
      name: "Create a runner profile",
    });
    await click(within(create).getByRole("combobox", { name: "Priority" }));
    expect(
      await screen.findByRole("option", {
        name: "Default of the workload kind",
      }),
    ).toBeTruthy();
  });

  test("an edit offers only a concrete priority", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`);
    await click((await screen.findAllByRole("button", { name: "Edit" }))[0]!);
    await settle(60);
    const edit = screen.getByRole("dialog", { name: "Edit linux-build" });
    await click(within(edit).getByRole("combobox", { name: "Priority" }));
    expect(await screen.findByRole("option", { name: "High" })).toBeTruthy();
    expect(
      screen.queryByRole("option", { name: "Default of the workload kind" }),
    ).toBeNull();
  });

  test("blocks missing and invalid workspace paths on create", async () => {
    const mock = createMockTransport();
    const creates: CreateRunnerProfileRequest[] = [];
    renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          if (
            method.name === RunnerProfileService.method.createRunnerProfile.name
          ) {
            creates.push(args[3] as CreateRunnerProfileRequest);
          }
          return mock.unary(method, ...args);
        },
      },
    });
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    await settle(60);
    const dialog = screen.getByRole("dialog", {
      name: "Create a runner profile",
    });
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "linux-dev",
    );
    await click(
      within(dialog).getByRole("combobox", { name: "Workload kind" }),
    );
    await click(await screen.findByRole("option", { name: "Dev session" }));
    const form = within(dialog);
    const path = form.getByRole("textbox", {
      name: "Workspace path",
    });
    const save = form.getByRole("button", { name: "Create profile" });
    await click(save);
    expect(form.getByText(/^Enter the workspace path/)).toBeTruthy();
    await type(path, "/work/");
    await click(save);
    expect(form.getByText(/with no empty, \. or \.\. components/)).toBeTruthy();
    expect(path.getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(creates).toHaveLength(0);

    // A final component of 250 bytes leaves no room for the sync file names.
    await type(path, `/home/${"a".repeat(250)}`);
    await click(save);
    expect(
      form.getByText(/^Limit the last component of the workspace path to 191/),
    ).toBeTruthy();
    expect(path.getAttribute("aria-invalid")).toBe("true");
    expect(creates).toHaveLength(0);

    await type(path, "/work");
    await click(save);
    expect(await screen.findByText(/linux-dev · Dev session/)).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(creates).toHaveLength(1);
    expect(creates[0]?.profile?.workspacePath).toBe("/work");
  });

  test.each(["entered", "legacy"] as const)(
    "replaces a %s reserved Windows workspace path while moving the profile off Windows",
    async (origin) => {
      const invalid = "C:\\work\\nUl.tar.gz";
      const mock = createMockTransport({
        acmeDevWorkspacePath: origin === "legacy" ? invalid : undefined,
      });
      const target = {
        organizationId: MOCK_IDS.acme,
        runnerProfileId: MOCK_IDS.devProfile,
      };
      const updates: UpdateRunnerProfileRequest[] = [];
      renderConsole(`/orgs/${MOCK_IDS.acme}/profiles`, {
        transport: {
          ...mock,
          unary(method, ...args) {
            if (
              method.name ===
              RunnerProfileService.method.updateRunnerProfile.name
            ) {
              updates.push(args[3] as UpdateRunnerProfileRequest);
            }
            return mock.unary(method, ...args);
          },
        },
      });
      const row = (
        await screen.findByText(/windows-dev · Dev session/)
      ).closest("li")!;
      await click(within(row).getByRole("button", { name: "Edit" }));
      const dialog = await screen.findByRole("dialog", {
        name: "Edit windows-dev",
      });
      const form = within(dialog);
      const path = form.getByRole<HTMLInputElement>("textbox", {
        name: "Workspace path",
      });
      if (origin === "entered") await type(path, invalid);
      expect(path.value).toBe(invalid);
      const save = form.getByRole("button", { name: "Save changes" });
      await click(save);
      expect(
        form.getByText(/^Replace reserved Windows device names/),
      ).toBeTruthy();
      expect(path.getAttribute("aria-invalid")).toBe("true");
      expect(screen.getByRole("dialog")).toBe(dialog);
      expect(updates).toHaveLength(0);

      // The saved guest is Windows, which the API rejects, so the edit also
      // moves the profile to a supported guest with a path of that guest.
      expect(
        form.getByText(
          "Windows runner profiles are not supported yet. Select Linux or macOS.",
        ),
      ).toBeTruthy();
      await selectProfileOption(dialog, "Guest OS", "macOS");
      // The message described the Windows draft, so the Guest OS change
      // clears it at once and leaves the draft path as it was.
      expect(
        form.queryByText(/^Replace reserved Windows device names/),
      ).toBeNull();
      expect(path.getAttribute("aria-invalid")).not.toBe("true");
      expect(path.value).toBe(invalid);
      // The next save checks the draft against the selected Guest OS.
      await click(save);
      expect(form.getByText(/^Enter an absolute path/)).toBeTruthy();
      expect(path.getAttribute("aria-invalid")).toBe("true");
      expect(screen.getByRole("dialog")).toBe(dialog);
      expect(updates).toHaveLength(0);
      await type(path, "/work");
      await click(save);
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(updates).toHaveLength(1);
      expect(updates[0]).toMatchObject({
        ...target,
        profile: { guestOs: GuestOs.MACOS, workspacePath: "/work" },
      });
      expect(updates[0]?.updateMask?.paths).toEqual(
        expect.arrayContaining(["guest_os", "workspace_path"]),
      );
    },
  );
});

/** The point at which a held `WatchQueue` stream waits for its test. */
enum QueueGate {
  /** The first stream, before its terminal error. */
  Failure,
  /** The stream that replaces it, before its snapshot. */
  Replacement,
}

type QueueStream = AsyncGenerator<
  MessageInitShape<typeof WatchQueueResponseSchema>
>;

/**
 * A `WatchQueue` transport whose streams wait until a test releases them.
 * Each wait also ends when the stream's signal aborts. The console aborts its
 * stream when it unmounts, so the file's `afterEach` hook ends the handler
 * even when a test fails before it releases the stream.
 */
function heldQueue(
  script: (
    stream: number,
    hold: (gate: QueueGate) => Promise<void>,
  ) => QueueStream,
) {
  const releases = new Map<QueueGate, () => void>();
  const released = new Map(
    [QueueGate.Failure, QueueGate.Replacement].map((gate) => [
      gate,
      new Promise<void>((resolve) => releases.set(gate, resolve)),
    ]),
  );
  const state = {
    streams: 0,
    ended: 0,
    held: [] as QueueGate[],
  };
  const router = createRouterTransport((routes) => {
    routes.service(WorkService, {
      async *watchQueue(_request, { signal }) {
        const hold = async (gate: QueueGate) => {
          state.held.push(gate);
          await Promise.race([
            released.get(gate),
            new Promise<void>((resolve) => {
              if (signal.aborted) resolve();
              signal.addEventListener("abort", () => resolve(), { once: true });
            }),
          ]);
          signal.throwIfAborted();
        };
        try {
          yield* script(++state.streams, hold);
        } finally {
          state.ended++;
        }
      },
    });
  });
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    stream: (method, ...rest) =>
      (method.name === "WatchQueue" ? router : mock).stream(method, ...rest),
  };
  return Object.assign(state, {
    transport,
    release: (gate: QueueGate) => releases.get(gate)!(),
  });
}

/** The first stream fails before its first snapshot. */
function queueFailingBeforeSnapshot(withPartialData: boolean) {
  return heldQueue(async function* (stream, hold): QueueStream {
    if (stream === 1) {
      if (withPartialData) {
        yield {
          event: {
            case: "request",
            value: { requestId: "partial", state: RequestState.QUEUED },
          },
        };
        yield {
          event: {
            case: "runner",
            value: { runnerId: "partial", state: RunnerState.WARM },
          },
        };
      }
      await hold(QueueGate.Failure);
      throw new ConnectError("internal error", Code.Internal);
    }
    await hold(QueueGate.Replacement);
    yield { event: { case: "snapshotComplete", value: {} } };
  });
}

/** The first snapshot arrives, and then the stream fails for good. */
function queueFailingAfterSnapshot(afterReconnect: boolean) {
  return heldQueue(async function* (stream, hold): QueueStream {
    if (stream === 1) {
      yield {
        event: {
          case: "request",
          value: { requestId: "queued", state: RequestState.QUEUED },
        },
      };
      yield {
        event: {
          case: "runner",
          value: { runnerId: "warm", state: RunnerState.WARM },
        },
      };
      yield { event: { case: "snapshotComplete", value: {} } };
      await hold(QueueGate.Failure);
      if (afterReconnect) {
        throw new ConnectError("retryable error", Code.Unavailable);
      }
    }
    if (stream === (afterReconnect ? 2 : 1)) {
      throw new ConnectError("internal error", Code.Internal);
    }
    await hold(QueueGate.Replacement);
    yield { event: { case: "snapshotComplete", value: {} } };
  });
}

describe("overview", () => {
  test.each([
    [MOCK_IDS.globex, "link an OwnSand organization", false],
    [MOCK_IDS.northwind, "replace the OwnSand API key", true],
  ])(
    "guides organization %s to integrations when the OwnSand link is inactive",
    async (organizationId, nextStep, hasInvalidLink) => {
      const mock = createMockTransport();
      const getCapacity = rs.fn();
      const transport: Transport = {
        ...mock,
        unary: (method, ...rest) => {
          if (method.name === "GetCapacity") getCapacity();
          return mock.unary(method, ...rest);
        },
      };
      renderConsole(`/orgs/${organizationId}`, { transport });
      const pool = within(
        await screen.findByRole("region", { name: "Device pool" }),
      );
      const integrations = await pool.findByRole("link", {
        name: "Go to integrations",
      });
      expect(integrations.getAttribute("href")).toBe(
        `/orgs/${organizationId}/integrations`,
      );
      expect(pool.getByText(new RegExp(nextStep))).toBeTruthy();
      expect(pool.queryByRole("alert")).toBeNull();
      expect(pool.queryByRole("button", { name: "Try again" })).toBeNull();
      expect(getCapacity).not.toHaveBeenCalled();
      if (hasInvalidLink) {
        const banner = screen.getByRole("alert", { name: "OwnSand link" });
        expect(within(banner).getByText("Dispatch has stopped")).toBeTruthy();
      }
    },
  );

  test("shows no devices when the active OwnSand link has an empty pool", async () => {
    const transport = createMockTransport();
    await createClient(OwnSandLinkService, transport).setOwnSandLink({
      organizationId: MOCK_IDS.globex,
      ownsandOrganizationId: "ownsand-globex-fixture",
      ownsandApiKey: "osk_fixture",
    });
    renderConsole(`/orgs/${MOCK_IDS.globex}`, { transport });
    const pool = within(
      await screen.findByRole("region", { name: "Device pool" }),
    );
    expect(await pool.findByText("No devices")).toBeTruthy();
    expect(pool.queryByRole("region", { name: "Devices table" })).toBeNull();
  });

  test("offers to retry a failed capacity request for an active link", async () => {
    const mock = createMockTransport();
    let failCapacity = true;
    const transport: Transport = {
      ...mock,
      unary: async (method, ...rest) => {
        if (method.name === "GetCapacity" && failCapacity) {
          throw new ConnectError("Capacity unavailable", Code.Unavailable);
        }
        return mock.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });
    const pool = within(
      await screen.findByRole("region", { name: "Device pool" }),
    );
    const alert = await pool.findByRole("alert");
    expect(alert.textContent).toContain("SandRun is not available right now");
    failCapacity = false;
    await click(within(alert).getByRole("button", { name: "Try again" }));
    expect(await pool.findByText("build-box")).toBeTruthy();
    expect(pool.queryByRole("alert")).toBeNull();
  });

  test("shows the key replacement guidance once a capacity rejection invalidates the link", async () => {
    const mock = createMockTransport();
    const calls = { capacity: 0, link: 0 };
    let invalid = false;
    const transport: Transport = {
      ...mock,
      unary: async (method, ...rest) => {
        if (method.name === "GetCapacity") {
          calls.capacity++;
          invalid = true;
          throw new ConnectError(
            "OwnSand rejected the API key used for this capacity request.",
            Code.FailedPrecondition,
          );
        }
        const response = await mock.unary(method, ...rest);
        if (method.name === "GetOwnSandLink") {
          calls.link++;
          const message = response.message as { link?: { state: number } };
          if (invalid && message.link !== undefined) {
            message.link = { ...message.link, state: OwnSandLinkState.INVALID };
          }
        }
        return response;
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });
    const pool = within(
      await screen.findByRole("region", { name: "Device pool" }),
    );
    expect(await pool.findByText(/replace the OwnSand API key/)).toBeTruthy();
    expect(
      pool
        .getByRole("link", { name: "Go to integrations" })
        .getAttribute("href"),
    ).toBe(`/orgs/${MOCK_IDS.acme}/integrations`);
    expect(pool.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(pool.queryByRole("alert")).toBeNull();
    expect(calls.link).toBeGreaterThanOrEqual(2);
    await settle(60);
    expect(calls.capacity).toBe(1);
  });

  test("keeps the capacity retry when a transient failure leaves the link active", async () => {
    const mock = createMockTransport();
    let capacityCalls = 0;
    let linkCalls = 0;
    const transport: Transport = {
      ...mock,
      unary: async (method, ...rest) => {
        if (method.name === "GetOwnSandLink") linkCalls++;
        if (method.name === "GetCapacity") {
          capacityCalls++;
          throw new ConnectError("Capacity unavailable", Code.Unknown);
        }
        return mock.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });
    const pool = within(
      await screen.findByRole("region", { name: "Device pool" }),
    );
    const alert = await pool.findByRole("alert");
    expect(
      within(alert).getByRole("button", { name: "Try again" }),
    ).toBeTruthy();
    await settle(60);
    expect(linkCalls).toBe(1);
    expect(capacityCalls).toBe(1);
  });

  test("shows waiting requests in queue order and the device pool", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}`);
    const table = await screen.findByRole("table", {
      name: "Waiting requests",
    });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows.map((r) => r.children[2]!.textContent)).toEqual([
      "GitHub job",
      "Agent session",
      "Dev session",
    ]);
    expect(await screen.findByText("build-box")).toBeTruthy();
    expect(
      screen
        .getByRole("link", { name: "Manage devices in OwnSand" })
        .getAttribute("href"),
    ).toBe(`https://ownsand.delino.io/orgs/${MOCK_IDS.ownsandAcme}/devices`);
  });

  test("reconnects when the WatchQueue stream ends", async () => {
    let endFirstStream!: () => void;
    const firstStreamEnd = new Promise<void>((resolve) => {
      endFirstStream = resolve;
    });
    let streams = 0;
    const queue = createRouterTransport((router) => {
      router.service(WorkService, {
        async *watchQueue(
          _request,
          { signal },
        ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
          const first = ++streams === 1;
          yield {
            event: {
              case: "request",
              value: {
                requestId: first ? "first-queue" : "second-queue",
                state: RequestState.QUEUED,
              },
            },
          };
          yield { event: { case: "snapshotComplete", value: {} } };
          if (first) {
            await firstStreamEnd;
            return;
          }
          // Keep the replacement stream open until the console unmounts.
          if (!signal.aborted) {
            await new Promise<void>((resolve) => {
              signal.addEventListener("abort", () => resolve(), { once: true });
            });
          }
        },
      });
    });
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      stream: (method, ...rest) =>
        (method.name === "WatchQueue" ? queue : mock).stream(method, ...rest),
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });

    try {
      const table = await screen.findByRole("table", {
        name: "Waiting requests",
      });
      expect(
        within(table).getByRole("cell", { name: "first-queue" }),
      ).toBeTruthy();
      expect(streams).toBe(1);
    } finally {
      endFirstStream();
    }

    await waitFor(
      () => {
        const table = screen.getByRole("table", { name: "Waiting requests" });
        expect(
          within(table).getByRole("cell", { name: "second-queue" }),
        ).toBeTruthy();
        expect(
          within(table).queryByRole("cell", { name: "first-queue" }),
        ).toBeNull();
        expect(
          screen.getByRole("status", { name: "Queue updates" }).textContent,
        ).toBe("Live");
        expect(streams).toBe(2);
      },
      { timeout: 3000 },
    );
  });

  test.each([false, true])(
    "recovers from a terminal error before the first snapshot (partial data: %s)",
    async (withPartialData) => {
      const queue = queueFailingBeforeSnapshot(withPartialData);
      renderConsole(`/orgs/${MOCK_IDS.acme}`, {
        transport: queue.transport,
      });

      const status = within(
        await screen.findByRole("status", { name: "Queue updates" }),
      );
      const queueLoading = { name: "Loading the queue" };
      const runnersLoading = { name: "Loading the runners" };
      expect(status.getByText("Connecting")).toBeTruthy();
      expect(screen.getByRole("status", queueLoading)).toBeTruthy();
      expect(screen.getByRole("status", runnersLoading)).toBeTruthy();
      expect(
        screen.queryByRole("region", { name: "Waiting requests table" }),
      ).toBeNull();

      // The first stream is still held until this release.
      expect(queue.ended).toBe(queue.streams - 1);
      await act(async () => queue.release(QueueGate.Failure));
      const disconnected = await status.findByText("Disconnected");
      expect(disconnected.getAttribute("data-variant")).toBe("neutral");
      const errorMessage = "Something went wrong. Try again.";
      expect(screen.getByText(errorMessage)).toBeTruthy();
      const retry = screen.getByRole("button", { name: "Try again" });
      expect(screen.queryByRole("status", queueLoading)).toBeNull();
      expect(screen.queryByRole("status", runnersLoading)).toBeNull();
      expect(
        screen.queryByRole("region", { name: "Waiting requests table" }),
      ).toBeNull();
      expect(screen.queryByText("No request is waiting")).toBeNull();
      expect(screen.queryByText("Warm", { selector: "dt" })).toBeNull();
      expect(queue.streams).toBe(1);

      await click(retry);
      expect(queue.streams).toBe(2);
      expect(status.getByText("Connecting")).toBeTruthy();
      expect(screen.getByRole("status", queueLoading)).toBeTruthy();
      expect(screen.getByRole("status", runnersLoading)).toBeTruthy();
      expect(screen.queryByText(errorMessage)).toBeNull();

      // The replacement stream is still held until this release.
      expect(queue.ended).toBe(queue.streams - 1);
      await act(async () => queue.release(QueueGate.Replacement));
      expect(status.getByText("Live").getAttribute("data-variant")).toBe(
        "success",
      );
      expect(screen.getByText("No request is waiting")).toBeTruthy();
      expect(
        screen.getByText("Warm", { selector: "dt" }).nextElementSibling
          ?.textContent,
      ).toBe("0");
    },
  );

  test.each([false, true])(
    "keeps the last snapshot after a terminal stream error (after an automatic reconnect: %s)",
    async (afterReconnect) => {
      const queue = queueFailingAfterSnapshot(afterReconnect);
      renderConsole(`/orgs/${MOCK_IDS.acme}`, {
        transport: queue.transport,
      });

      const status = within(
        await screen.findByRole("status", { name: "Queue updates" }),
      );
      const warmCount = () =>
        screen.getByText("Warm", { selector: "dt" }).nextElementSibling
          ?.textContent;
      const live = await status.findByText("Live");
      expect(live.getAttribute("data-variant")).toBe("success");
      expect(screen.getByText("queued")).toBeTruthy();
      expect(warmCount()).toBe("1");

      // The first stream is still held until this release.
      expect(queue.ended).toBe(queue.streams - 1);
      await act(async () => queue.release(QueueGate.Failure));
      const disconnected = await status.findByText(
        "Disconnected",
        {},
        { timeout: 3000 },
      );
      expect(disconnected.getAttribute("data-variant")).toBe("neutral");
      expect(screen.getByText("Something went wrong. Try again.")).toBeTruthy();
      const retry = screen.getByRole("button", { name: "Try again" });
      expect(screen.getByText("queued")).toBeTruthy();
      expect(warmCount()).toBe("1");
      expect(queue.streams).toBe(afterReconnect ? 2 : 1);

      await click(retry);
      expect(status.getByText("Reconnecting")).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      expect(screen.getByText("queued")).toBeTruthy();
      expect(warmCount()).toBe("1");
      expect(queue.streams).toBe(afterReconnect ? 3 : 2);

      // The replacement stream is still held until this release.
      expect(queue.ended).toBe(queue.streams - 1);
      await act(async () => queue.release(QueueGate.Replacement));
      expect(status.getByText("Live").getAttribute("data-variant")).toBe(
        "success",
      );
      expect(screen.getByText("No request is waiting")).toBeTruthy();
      expect(warmCount()).toBe("0");
    },
  );

  test.each([
    [
      "first stream before a snapshot",
      () => queueFailingBeforeSnapshot(false),
      QueueGate.Failure,
    ],
    [
      "replacement stream before a snapshot",
      () => queueFailingBeforeSnapshot(false),
      QueueGate.Replacement,
    ],
    [
      "first stream after a snapshot",
      () => queueFailingAfterSnapshot(false),
      QueueGate.Failure,
    ],
    [
      "replacement stream after a snapshot",
      () => queueFailingAfterSnapshot(false),
      QueueGate.Replacement,
    ],
  ] as const)(
    "ends the held %s when the console unmounts before its release",
    async (_stream, createQueue, gate) => {
      const queue = createQueue();
      renderConsole(`/orgs/${MOCK_IDS.acme}`, {
        transport: queue.transport,
      });
      await waitFor(() => expect(queue.held).toEqual([QueueGate.Failure]));
      if (gate === QueueGate.Replacement) {
        await act(async () => queue.release(QueueGate.Failure));
        await click(
          await screen.findByRole(
            "button",
            { name: "Try again" },
            { timeout: 3000 },
          ),
        );
        await waitFor(() => expect(queue.held.at(-1)).toBe(gate));
      }
      expect(queue.ended).toBe(queue.streams - 1);

      // The file's `afterEach` hook unmounts the console in the same way
      // when a test fails before it releases a stream.
      cleanup();
      await waitFor(() => expect(queue.ended).toBe(queue.streams));
    },
  );
});

describe("setup guidance", () => {
  const globexPath = `/orgs/${MOCK_IDS.globex}`;
  const acmePath = `/orgs/${MOCK_IDS.acme}`;
  const northwindPath = `/orgs/${MOCK_IDS.northwind}`;

  async function linkOwnSandAction(route: string) {
    if (route === "") {
      const checklist = await screen.findByRole("region", {
        name: "Set up SandRun",
      });
      return within(checklist).getByRole("link", { name: "Link OwnSand" });
    }
    await screen.findByText(/Next step: link OwnSand\./);
    return screen.getByRole("link", { name: "Link OwnSand" });
  }

  test.each(["", "/runners"])(
    "offers Link OwnSand on %s when a work-source query fails",
    async (route) => {
      renderConsole(globexPath + route, {
        transport: failingTransport("ListAgentIntegrations", Code.Unavailable),
      });
      const action = await linkOwnSandAction(route);
      expect(action.getAttribute("href")).toBe(`${globexPath}/integrations`);
    },
  );

  test.each(["", "/runners"])(
    "offers Link OwnSand on %s while profiles are pending",
    async (route) => {
      const { transport, calls } = gatedTransport("ListRunnerProfiles");
      renderConsole(globexPath + route, { transport });
      try {
        const action = await linkOwnSandAction(route);
        expect(action.getAttribute("href")).toBe(`${globexPath}/integrations`);
        expect(calls).toContainEqual(
          expect.objectContaining({
            input: expect.objectContaining({ pageSize: 1 }),
          }),
        );
      } finally {
        await act(() => {
          for (const call of calls) call.settle();
        });
      }
    },
  );

  test.each(["", "/runners"])(
    "uses the existing fallback on %s when the link lookup fails",
    async (route) => {
      const transport = failingTransport("GetOwnSandLink", Code.Unavailable);
      const client = renderConsole(globexPath + route, { transport });
      const linkOptions = createQueryOptions(
        OwnSandLinkService.method.getOwnSandLink,
        { organizationId: MOCK_IDS.globex },
        { transport },
      );
      await waitFor(() =>
        expect(client.getQueryState(linkOptions.queryKey)?.status).toBe(
          "error",
        ),
      );
      expect(
        screen.queryByRole("region", { name: "Set up SandRun" }),
      ).toBeNull();
      if (route === "/runners") {
        expect(
          await screen.findByText(/Runners start to handle waiting requests/),
        ).toBeTruthy();
        expect(screen.queryByRole("link", { name: "Link OwnSand" })).toBeNull();
      }
    },
  );

  test("asks members to contact an admin when profile creation is next", async () => {
    const transport = linkedSetupTransport(createMockTransport(), [
      "ListRunnerProfiles",
    ]);
    renderConsole(northwindPath, { transport });
    const checklist = await screen.findByRole("region", {
      name: "Set up SandRun",
    });
    const action = await within(checklist).findByRole("link", {
      name: "Create a runner profile",
    });

    await click(action);

    expect(
      await screen.findByText("Ask an admin to create a runner profile."),
    ).toBeTruthy();
    expect(screen.queryByText(/Next step: create a runner profile/)).toBeNull();
    expect(
      screen.queryByRole("link", { name: "Create a runner profile" }),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Create runner profile" }),
    ).toBeNull();
  });

  test.each([
    [
      OwnSandLinkState.INVALID,
      false,
      "Replace OwnSand API key",
      "integrations",
    ],
    [OwnSandLinkState.INVALID, true, "Replace OwnSand API key", "integrations"],
    [
      OwnSandLinkState.ACTIVE,
      false,
      "Connect GitHub or create an agent integration",
      "integrations",
    ],
    [OwnSandLinkState.ACTIVE, true, "Create a runner profile", "profiles"],
  ] as const)(
    "shows the next action with link state %s and GitHub connected: %s",
    async (linkState, hasGitHub, actionName, destination) => {
      const emptyLists: Parameters<typeof linkedSetupTransport>[1] = [
        "ListAgentIntegrations",
        "ListRunnerProfiles",
      ];
      if (!hasGitHub) emptyLists.push("ListGitHubInstallations");
      const transport = linkedSetupTransport(
        createMockTransport(),
        emptyLists,
        linkState,
      );
      const client = renderConsole(acmePath, { transport });
      const setupMethods: DescMethodUnary[] = [
        AgentIntegrationService.method.listAgentIntegrations,
        RunnerProfileService.method.listRunnerProfiles,
      ];
      for (const method of setupMethods) {
        await waitFor(() =>
          expect(
            client.getQueryState(
              createConnectQueryKey({
                schema: method,
                input: { organizationId: MOCK_IDS.acme, pageSize: 1 },
                transport,
                cardinality: "finite",
              }),
            )?.status,
          ).toBe("success"),
        );
      }

      const checklist = await screen.findByRole("region", {
        name: "Set up SandRun",
      });
      const ownSandStep = within(checklist)
        .getByText("Link OwnSand")
        .closest("li");
      expect(ownSandStep?.getAttribute("data-done")).toBe(
        String(linkState === OwnSandLinkState.ACTIVE),
      );
      const href = `${acmePath}/${destination}`;
      const action = within(checklist).getByRole("link", { name: actionName });
      expect(action.getAttribute("href")).toBe(href);

      await click(screen.getByRole("link", { name: "Runners" }));
      expect(await screen.findByText("No runners match")).toBeTruthy();
      const emptyAction = await screen.findByRole("link", { name: actionName });
      expect(emptyAction.getAttribute("href")).toBe(href);
    },
  );

  test.each([
    { firstState: GitHubInstallationState.SUSPENDED },
    { firstState: GitHubInstallationState.DELETED, existingProfile: true },
    { continuation: GitHubInstallationState.DELETED },
  ])("offers Integrations for inactive installations (%j)", async (options) => {
    const transport = setupWithGitHubInstallations(
      createMockTransport(),
      options,
    );
    renderConsole(acmePath, { transport });
    const actionName = "Connect GitHub or create an agent integration";
    const checklist = await screen.findByRole("region", {
      name: "Set up SandRun",
    });
    const action = within(checklist).getByRole("link", { name: actionName });
    expect(action.closest("li")?.getAttribute("data-done")).toBe("false");
    expect(action.getAttribute("href")).toBe(`${acmePath}/integrations`);

    await click(screen.getByRole("link", { name: "Runners" }));
    expect(await screen.findByText("No runners match")).toBeTruthy();
    const emptyAction = await screen.findByRole("link", { name: actionName });
    expect(emptyAction.getAttribute("href")).toBe(`${acmePath}/integrations`);
  });

  test("offers a runner profile when an active installation is on a later page", async () => {
    const transport = setupWithGitHubInstallations(createMockTransport(), {
      continuation: GitHubInstallationState.ACTIVE,
    });
    renderConsole(acmePath, { transport });
    const action = await screen.findByRole("link", {
      name: "Create a runner profile",
    });
    expect(action.getAttribute("href")).toBe(`${acmePath}/profiles`);
  });

  test.each([false, true])(
    "handles a failed GitHub continuation with an agent integration: %s",
    async (existingAgentIntegration) => {
      const transport = setupWithGitHubInstallations(createMockTransport(), {
        continuation: "fail",
        existingAgentIntegration,
      });
      const client = renderConsole(acmePath, { transport });
      const methodKey = createConnectQueryKey({
        schema: GitHubService.method.listGitHubInstallations,
        cardinality: undefined,
      });
      await waitFor(() => {
        const query = client
          .getQueryCache()
          .find({ queryKey: methodKey, exact: false });
        expect(query?.state.status).toBe("error");
        expect(query?.state.data).toBeUndefined();
      });

      if (existingAgentIntegration) {
        const action = await screen.findByRole("link", {
          name: "Create a runner profile",
        });
        expect(action.getAttribute("href")).toBe(`${acmePath}/profiles`);
      } else {
        expect(
          screen.queryByRole("region", { name: "Set up SandRun" }),
        ).toBeNull();
        await click(screen.getByRole("link", { name: "Runners" }));
        expect(
          await screen.findByText(/Runners start to handle waiting requests/),
        ).toBeTruthy();
      }
    },
  );

  /** Fails one method from the moment a test calls `fail`. */
  function failingAfterLoad(base: Transport, methodName: string) {
    let code: Code | undefined;
    const transport: Transport = {
      ...base,
      async unary(method, ...args) {
        if (code !== undefined && method.name === methodName) {
          throw new ConnectError("Refresh failed", code);
        }
        return base.unary(method, ...args);
      },
    };
    return {
      transport,
      fail(next: Code | undefined) {
        code = next;
      },
    };
  }

  const createProfile = "Create a runner profile";
  const connectWorkSource = "Connect GitHub or create an agent integration";

  test.each([
    {
      failed: "ListRunnerProfiles",
      options: { firstState: GitHubInstallationState.ACTIVE },
      step: createProfile,
    },
    {
      failed: "ListGitHubInstallations",
      options: { firstState: GitHubInstallationState.ACTIVE },
      step: createProfile,
    },
    {
      failed: "ListAgentIntegrations",
      options: { firstState: GitHubInstallationState.SUSPENDED },
      step: connectWorkSource,
    },
  ])(
    "hides $step after a terminal $failed refresh and restores it after recovery",
    async ({ failed, options, step }) => {
      const { transport, fail } = failingAfterLoad(
        setupWithGitHubInstallations(createMockTransport(), options),
        failed,
      );
      const client = renderConsole(acmePath, { transport });
      const checklist = await screen.findByRole("region", {
        name: "Set up SandRun",
      });
      expect(within(checklist).getByRole("link", { name: step })).toBeTruthy();

      fail(Code.PermissionDenied);
      await refetch(client);
      await waitFor(() =>
        expect(
          screen.queryByRole("region", { name: "Set up SandRun" }),
        ).toBeNull(),
      );
      await click(screen.getByRole("link", { name: "Runners" }));
      expect(
        await screen.findByText(/Runners start to handle waiting requests/),
      ).toBeTruthy();
      expect(screen.queryByRole("link", { name: step })).toBeNull();

      fail(undefined);
      await refetch(client);
      expect(await screen.findByRole("link", { name: step })).toBeTruthy();
    },
  );

  test.each([
    {
      failed: "ListRunnerProfiles",
      options: { firstState: GitHubInstallationState.ACTIVE },
    },
    {
      failed: "ListGitHubInstallations",
      options: { firstState: GitHubInstallationState.ACTIVE },
    },
    {
      failed: "ListAgentIntegrations",
      options: { firstState: GitHubInstallationState.ACTIVE },
    },
  ])(
    "keeps $failed guidance after a transient refresh error",
    async ({ failed, options }) => {
      const { transport, fail } = failingAfterLoad(
        setupWithGitHubInstallations(createMockTransport(), options),
        failed,
      );
      const client = renderConsole(acmePath, { transport });
      await screen.findByRole("region", { name: "Set up SandRun" });

      fail(Code.Unavailable);
      await refetch(client);

      const checklist = screen.getByRole("region", { name: "Set up SandRun" });
      expect(
        within(checklist).getByRole("link", { name: createProfile }),
      ).toBeTruthy();
      await click(screen.getByRole("link", { name: "Runners" }));
      expect(await screen.findByText("No runners match")).toBeTruthy();
      expect(
        (await screen.findByRole("link", { name: createProfile })).getAttribute(
          "href",
        ),
      ).toBe(`${acmePath}/profiles`);
    },
  );

  test.each(["ListGitHubInstallations", "ListAgentIntegrations"])(
    "keeps the work source that another lookup confirms after a terminal %s refresh",
    async (failed) => {
      const existingAgentIntegration = failed === "ListGitHubInstallations";
      const { transport, fail } = failingAfterLoad(
        setupWithGitHubInstallations(createMockTransport(), {
          firstState: existingAgentIntegration
            ? GitHubInstallationState.SUSPENDED
            : GitHubInstallationState.ACTIVE,
          existingAgentIntegration,
        }),
        failed,
      );
      const client = renderConsole(acmePath, { transport });
      await screen.findByRole("link", { name: createProfile });

      fail(Code.PermissionDenied);
      await refetch(client);

      const checklist = await screen.findByRole("region", {
        name: "Set up SandRun",
      });
      expect(
        within(checklist)
          .getByRole("link", { name: createProfile })
          .getAttribute("href"),
      ).toBe(`${acmePath}/profiles`);
    },
  );

  test("offers a work source when both lists are empty and profiles fail", async () => {
    const mock = linkedSetupTransport(createMockTransport(), [
      "ListGitHubInstallations",
      "ListAgentIntegrations",
    ]);
    renderConsole(acmePath, {
      transport: failingTransport("ListRunnerProfiles", Code.Unavailable, mock),
    });

    const checklist = await screen.findByRole("region", {
      name: "Set up SandRun",
    });
    const action = within(checklist).getByRole("link", {
      name: "Connect GitHub or create an agent integration",
    });
    expect(action.getAttribute("href")).toBe(`${acmePath}/integrations`);
  });

  test("offers a runner profile when GitHub is connected and agent integrations fail", async () => {
    const mock = linkedSetupTransport(createMockTransport(), [
      "ListRunnerProfiles",
    ]);
    renderConsole(acmePath, {
      transport: failingTransport(
        "ListAgentIntegrations",
        Code.Unavailable,
        mock,
      ),
    });

    const checklist = await screen.findByRole("region", {
      name: "Set up SandRun",
    });
    const action = within(checklist).getByRole("link", {
      name: "Create a runner profile",
    });
    expect(action.getAttribute("href")).toBe(`${acmePath}/profiles`);
  });
});

describe("complete list refresh with a repeated token", () => {
  test.each([
    { route: "members", method: MemberService.method.listMembers },
    {
      route: "integrations",
      method: AgentIntegrationService.method.listAgentIntegrations,
    },
  ])(
    "keeps the cached $route after a refresh cycle",
    async ({ route, method }) => {
      const organizationId = MOCK_IDS.acme;
      const pageTokens: string[] = [];
      let rowPrefix = "Cached";
      let repeatToken = false;
      const page = (pageToken: string) => {
        pageTokens.push(pageToken);
        return {
          name: `${rowPrefix} row ${pageToken || "first"}`,
          nextPageToken:
            pageToken === ""
              ? "a"
              : pageToken === "a"
                ? "b"
                : repeatToken
                  ? "a"
                  : "",
        };
      };
      const mock = createMockTransport();
      const fixture = createRouterTransport((router) => {
        router.service(MemberService, {
          listMembers({ pageToken }) {
            const { name, nextPageToken } = page(pageToken);
            return {
              members: [{ displayName: name, userId: pageToken || "first" }],
              nextPageToken,
            };
          },
        });
        router.service(AgentIntegrationService, {
          listAgentIntegrations({ pageToken }) {
            const { name, nextPageToken } = page(pageToken);
            return {
              integrations: [
                { name, agentIntegrationId: pageToken || "first" },
              ],
              nextPageToken,
            };
          },
        });
      });
      const transport: Transport = {
        ...mock,
        unary: (rpc, ...args) =>
          (rpc.name === method.name ? fixture : mock).unary(rpc, ...args),
      };
      const client = renderConsole(`/orgs/${organizationId}/${route}`, {
        transport,
      });
      await screen.findByText(/^Cached row b\b/);
      expect(pageTokens).toEqual(["", "a", "b"]);

      rowPrefix = "Fresh";
      repeatToken = true;
      await act(async () =>
        client.invalidateQueries({
          queryKey: createConnectQueryKey({
            schema: method.parent,
            cardinality: "infinite",
            transport,
          }),
        }),
      );
      expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
      expect(screen.getByText(/^Cached row first\b/)).toBeTruthy();
      expect(screen.getByText(/^Cached row b\b/)).toBeTruthy();
      expect(screen.queryAllByText(/^Fresh row/)).toHaveLength(0);
      expect(pageTokens).toEqual(["", "a", "b", "", "a", "b"]);

      repeatToken = false;
      await click(screen.getByRole("button", { name: "Try again" }));
      expect(await screen.findByText(/^Fresh row b\b/)).toBeTruthy();
      expect(screen.queryByText(/The last refresh failed/)).toBeNull();
      expect(pageTokens).toEqual(["", "a", "b", "", "a", "b", "", "a", "b"]);
    },
  );
});

describe("member names in Audit and Dev Sessions", () => {
  const laterMemberId = "member-201";
  const ownerIds = [laterMemberId, MOCK_USER, "unnamed", "departed"];
  const tables = [
    { section: "audit", name: "Audit events", column: 2 },
    { section: "dev-sessions", name: "Dev sessions", column: 1 },
  ];

  function nameFixture({ failContinuation = false } = {}) {
    let continueRoster!: () => void;
    const continuation = new Promise<void>((resolve) => {
      continueRoster = resolve;
    });
    const lists: ListMembersRequest[] = [];
    const mock = createMockTransport();
    const fixture = createRouterTransport((router) => {
      router.service(MemberService, {
        async listMembers(req) {
          lists.push(req);
          if (req.organizationId === MOCK_IDS.northwind) {
            return {
              members: [
                { userId: laterMemberId, displayName: "Northwind Name" },
              ],
            };
          }
          if (req.pageToken === "p2") {
            await continuation;
            if (failContinuation) {
              throw new ConnectError(
                "Roster continuation failed",
                Code.Internal,
              );
            }
            return {
              members: [{ userId: laterMemberId, displayName: "Later Member" }],
            };
          }
          return {
            members: [
              { userId: MOCK_USER, displayName: "First Member" },
              { userId: "unnamed" },
              ...Array.from({ length: 198 }, (_, i) => ({
                userId: `filler-${i}`,
              })),
            ],
            nextPageToken: "p2",
          };
        },
      });
      router.service(AuditService, {
        listAuditEvents: () => ({
          events: [...ownerIds, ""].map((userId, i) => ({
            auditEventId: `event-${i}`,
            actorUserId: userId,
            subjectUserId: userId,
            actorApiKeyId: i === 0 ? MOCK_IDS.apiKey : "",
          })),
        }),
      });
      router.service(DevSessionService, {
        listDevSessions: () => ({
          devSessions: ownerIds.map((ownerUserId, i) => ({
            devSessionId: `session-${i}`,
            ownerUserId,
          })),
        }),
      });
    });
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        return ["ListMembers", "ListAuditEvents", "ListDevSessions"].includes(
          method.name,
        )
          ? fixture.unary(method, ...args)
          : mock.unary(method, ...args);
      },
    };
    return { transport, lists, continueRoster };
  }

  function columnText(table: HTMLElement, column: number) {
    return within(table)
      .getAllByRole("row")
      .slice(1)
      .map((row) => within(row).getAllByRole("cell")[column]!.textContent);
  }

  test.each(tables)(
    "updates names as roster pages arrive in $name",
    async ({ section, name, column }) => {
      const { transport, lists, continueRoster } = nameFixture();
      renderConsole(`/orgs/${MOCK_IDS.acme}/${section}`, { transport });

      const table = await screen.findByRole("table", { name });
      await waitFor(() => {
        expect(lists.map(({ pageToken }) => pageToken)).toEqual(["", "p2"]);
        expect(columnText(table, column)[0]).toContain(laterMemberId);
        expect(columnText(table, column)[1]).toContain("First Member");
      });
      expect(
        lists.map(({ organizationId, pageSize }) => [organizationId, pageSize]),
      ).toEqual([
        [MOCK_IDS.acme, MAX_PAGE_SIZE],
        [MOCK_IDS.acme, MAX_PAGE_SIZE],
      ]);

      continueRoster();
      await waitFor(() =>
        expect(columnText(table, column)[0]).toContain("Later Member"),
      );
      if (section === "audit") {
        expect(columnText(table, column)).toEqual([
          expect.stringContaining("Later Member with API key "),
          "First Member",
          "unnamed",
          "departed",
          "SandRun",
        ]);
        expect(columnText(table, 4)).toEqual([
          "Later Member",
          "First Member",
          "unnamed",
          "departed",
          "—",
        ]);
      } else {
        expect(columnText(table, column)).toEqual([
          "Later Member",
          "First Member (you)",
          "unnamed",
          "departed",
        ]);
      }
      expect(lists.map(({ pageToken }) => pageToken)).toEqual(["", "p2"]);
    },
  );

  test.each(tables)(
    "keeps rows and scopes names after a failed continuation in $name",
    async ({ section, name, column }) => {
      const { transport, lists, continueRoster } = nameFixture({
        failContinuation: true,
      });
      const client = renderConsole(`/orgs/${MOCK_IDS.acme}/${section}`, {
        transport,
      });
      const table = await screen.findByRole("table", { name });
      await waitFor(() =>
        expect(lists.map(({ pageToken }) => pageToken)).toEqual(["", "p2"]),
      );
      continueRoster();
      await waitFor(() =>
        expect(
          client
            .getQueryCache()
            .getAll()
            .some(
              (query) =>
                query.state.error instanceof ConnectError &&
                query.state.error.rawMessage === "Roster continuation failed",
            ),
        ).toBe(true),
      );

      expect(columnText(table, column).slice(0, 4)).toEqual([
        expect.stringContaining(laterMemberId),
        expect.stringContaining("First Member"),
        "unnamed",
        "departed",
      ]);

      await click(screen.getByRole("combobox", { name: "Organization" }));
      await click(
        await screen.findByRole("option", { name: /Northwind Labs/ }),
      );
      const northwindTable = await screen.findByRole("table", { name });
      await waitFor(() => {
        expect(columnText(northwindTable, column)[0]).toContain(
          "Northwind Name",
        );
      });
      expect(northwindTable.textContent).not.toContain("First Member");
      expect(
        lists.map(({ organizationId, pageToken }) => [
          organizationId,
          pageToken,
        ]),
      ).toEqual([
        [MOCK_IDS.acme, ""],
        [MOCK_IDS.acme, "p2"],
        [MOCK_IDS.northwind, ""],
      ]);
    },
  );
});

describe("table scroll regions without data", () => {
  test.each([
    ["", "GetCapacity", "Loading the device pool", "Devices table"],
    ["/audit", "ListAuditEvents", "Loading audit events", "Audit events table"],
  ])(
    "omits the region while %s loads or fails",
    async (path, method, loading, name) => {
      const { transport, calls } = gatedTransport(method);
      renderConsole(`/orgs/${MOCK_IDS.acme}${path}`, { transport });

      await waitFor(() => expect(calls).toHaveLength(1));
      expect(screen.getByRole("status", { name: loading })).toBeTruthy();
      expect(screen.queryByRole("region", { name })).toBeNull();

      await act(async () =>
        calls[0]!.settle(new ConnectError("Unavailable", Code.Unavailable)),
      );
      expect(
        await screen.findByRole("button", { name: "Try again" }),
      ).toBeTruthy();
      expect(screen.queryByRole("region", { name })).toBeNull();
    },
  );
});

describe("audit", () => {
  function auditActions(table: HTMLElement) {
    return within(table)
      .getAllByRole("row")
      .slice(1)
      .map((row) => within(row).getAllByRole("cell")[1]!.textContent);
  }

  test("shows the seeded audit events newest first", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/audit`);

    const table = await screen.findByRole("table", { name: "Audit events" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(3);
    expect(auditActions(table)).toEqual([
      "Dev session created",
      "Dev session created",
      "OwnSand link set",
    ]);
    expect(within(rows[0]!).getByTitle(MOCK_IDS.queuedDev)).toBeTruthy();
    expect(within(rows[1]!).getByTitle(MOCK_IDS.devSessionOther)).toBeTruthy();
    expect(within(rows[2]!).getByTitle(MOCK_IDS.ownsandAcmeLink)).toBeTruthy();
  });

  test("shows a request cancellation before the seeded audit events", async () => {
    const transport = createMockTransport();
    await createClient(WorkService, transport).cancelRequest({
      organizationId: MOCK_IDS.acme,
      requestId: MOCK_IDS.queuedJob,
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, { transport });

    const table = await screen.findByRole("table", { name: "Audit events" });
    expect(auditActions(table)).toEqual([
      "Request canceled",
      "Dev session created",
      "Dev session created",
      "OwnSand link set",
    ]);
  });

  test("lists one audit event per page in newest-first order", async () => {
    const client = createClient(AuditService, createMockTransport());
    const organizationId = MOCK_IDS.acme;
    const all = await client.listAuditEvents({ organizationId });
    const first = await client.listAuditEvents({ organizationId, pageSize: 1 });
    expect(first.nextPageToken).not.toBe("");
    const second = await client.listAuditEvents({
      organizationId,
      pageSize: 1,
      pageToken: first.nextPageToken,
    });

    expect(first.events).toMatchObject([
      { action: AuditAction.DEV_SESSION_CREATED, targetId: MOCK_IDS.queuedDev },
    ]);
    expect(second.events).toMatchObject([
      {
        action: AuditAction.DEV_SESSION_CREATED,
        targetId: MOCK_IDS.devSessionOther,
      },
    ]);
    expect(second.nextPageToken).not.toBe("");
    const third = await client.listAuditEvents({
      organizationId,
      pageSize: 1,
      pageToken: second.nextPageToken,
    });
    expect(third.events).toMatchObject([
      {
        action: AuditAction.OWNSAND_LINK_SET,
        targetId: MOCK_IDS.ownsandAcmeLink,
      },
    ]);
    expect([...first.events, ...second.events, ...third.events]).toEqual(
      all.events,
    );
    // A full page returns the last event ID, so the list ends with an empty
    // terminal page, as in the production API.
    expect(third.nextPageToken).toBe(third.events[0].auditEventId);
    const terminal = await client.listAuditEvents({
      organizationId,
      pageSize: 1,
      pageToken: third.nextPageToken,
    });
    expect(terminal.events).toEqual([]);
    expect(terminal.nextPageToken).toBe("");
  });
});

describe("work", () => {
  test("updates queue wait from the local clock without refetching requests", async () => {
    rs.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
    try {
      const organizationId = MOCK_IDS.acme;
      const now = Date.now();
      const mock = createMockTransport({
        workFixtures: [
          {
            organizationId,
            requests: [
              {
                requestId: "canceled-before-start",
                sourceKey: "Canceled fixture",
                state: RequestState.CANCELED,
                queuedAt: timestampFromMs(now - 15 * 60_000),
                endedAt: timestampFromMs(now - 13 * 60_000),
              },
              {
                requestId: "missing-queue-timestamp",
                sourceKey: "Undated fixture",
                state: RequestState.QUEUED,
              },
            ],
          },
        ],
      });
      const calls: DescMethodUnary[] = [];
      const transport: Transport = {
        ...mock,
        unary(method, ...args) {
          calls.push(method);
          return mock.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${organizationId}/requests`, { transport });
      await screen.findByRole("table", { name: "Requests" });
      await click(
        screen.getByRole("checkbox", { name: "Show ended requests" }),
      );

      const table = within(
        await screen.findByRole("table", { name: "Requests" }),
      );
      const queueWaitColumn = table
        .getAllByRole("columnheader")
        .indexOf(table.getByRole("columnheader", { name: "Queue wait" }));
      const queueWait = (name: RegExp) =>
        within(table.getByRole("row", { name })).getAllByRole("cell")[
          queueWaitColumn
        ].textContent;
      const readWaits = () => [
        queueWait(/test \(ubuntu\)/),
        queueWait(/build \(ubuntu\)/),
        queueWait(/Canceled fixture/),
        queueWait(/Undated fixture/),
      ];
      expect(readWaits()).toEqual(["4 min", "1 min", "2 min", "—"]);
      const callsBeforeTick = calls.length;
      expect(
        calls.filter((method) => method === WorkService.method.listRequests),
      ).toHaveLength(2);

      await act(async () => rs.advanceTimersByTime(59_999));
      expect(readWaits()).toEqual(["4 min", "1 min", "2 min", "—"]);
      await act(async () => rs.advanceTimersByTime(1));
      expect(readWaits()).toEqual(["5 min", "1 min", "2 min", "—"]);
      expect(calls).toHaveLength(callsBeforeTick);

      expect(rs.getTimerCount()).toBe(1);
      cleanup();
      expect(rs.getTimerCount()).toBe(0);
    } finally {
      cleanup();
      rs.useRealTimers();
    }
  });

  test("shows active requests in queue order and can include ended requests", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`);
    const table = await screen.findByRole("table", { name: "Requests" });
    expect(
      screen.getByText(
        "Each request is one GitHub Actions job, agent session or dev session. Active requests are sorted by priority, highest first, then by queue time, oldest first. When shown, ended requests follow, most recently ended first.",
      ),
    ).toBeTruthy();
    const requestIds = (table: HTMLElement) =>
      within(table)
        .getAllByRole("row")
        .slice(1)
        .map((row) => row.querySelector("code")?.title);
    const active = [
      MOCK_IDS.runningJob,
      MOCK_IDS.queuedJob,
      MOCK_IDS.queuedAgent,
      MOCK_IDS.queuedDev,
    ];
    expect(requestIds(table)).toEqual(active);

    await click(screen.getByRole("checkbox", { name: "Show ended requests" }));

    const updatedTable = await screen.findByRole("table", {
      name: "Requests",
    });
    expect(requestIds(updatedTable)).toEqual([...active, MOCK_IDS.endedJob]);
  });

  test("reflects the selected state in Show ended requests", async () => {
    // The mock derives its rows from the states, so only the recorded
    // request shows which includeEnded value the page sent.
    const mock = createMockTransport();
    const firstPages: ListRequestsRequest[] = [];
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          if (method.name === WorkService.method.listRequests.name) {
            const input = args[3] as ListRequestsRequest;
            if (input.pageToken === "") firstPages.push(input);
          }
          return mock.unary(method, ...args);
        },
      },
    });
    await screen.findByRole("table", { name: "Requests" });
    const expectSent = (states: RequestState[], includeEnded: boolean) =>
      waitFor(() => {
        const sent = firstPages.at(-1);
        expect(sent?.states).toEqual(states);
        expect(sent?.includeEnded).toBe(includeEnded);
      });
    const showEnded = () =>
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: "Show ended requests",
      });
    const requestIds = async () =>
      within(await screen.findByRole("table", { name: "Requests" }))
        .getAllByRole("row")
        .slice(1)
        .map((row) => row.querySelector("code")?.title);
    const chooseState = async (name: string) => {
      await click(screen.getByRole("combobox", { name: "State" }));
      await click(await screen.findByRole("option", { name }));
    };
    const expectHistory = (checked: boolean, disabled: boolean) =>
      waitFor(() => {
        expect(showEnded().getAttribute("aria-checked")).toBe(String(checked));
        expect(
          showEnded().disabled || showEnded().ariaDisabled === "true",
        ).toBe(disabled);
      });

    expect(showEnded().getAttribute("aria-checked")).toBe("false");

    // An ended state is checked and disabled; All states restores the
    // unchecked preference.
    await chooseState("Ended");
    await expectHistory(true, true);
    await expectSent([RequestState.ENDED], true);
    await waitFor(async () =>
      expect(await requestIds()).toEqual([MOCK_IDS.endedJob]),
    );
    await chooseState("All states");
    await expectHistory(false, false);
    await expectSent([], false);
    await waitFor(async () =>
      expect(await requestIds()).not.toContain(MOCK_IDS.endedJob),
    );

    // An active state is unchecked and disabled; All states restores the
    // checked preference.
    await click(showEnded());
    await expectHistory(true, false);
    await chooseState("Running");
    await expectHistory(false, true);
    await expectSent([RequestState.RUNNING], false);
    await waitFor(async () =>
      expect(await requestIds()).toEqual([MOCK_IDS.runningJob]),
    );
    await chooseState("All states");
    await expectHistory(true, false);
    await expectSent([], true);
    await waitFor(async () =>
      expect(await requestIds()).toEqual(
        expect.arrayContaining([MOCK_IDS.runningJob, MOCK_IDS.endedJob]),
      ),
    );

    // A terminal state without rows still shows the checked, disabled box.
    await chooseState("Failed");
    await expectHistory(true, true);
    expect(await screen.findByText("No requests match")).toBeTruthy();
  });

  test("pages active requests before ended requests in descending end time", async () => {
    const client = createClient(WorkService, createMockTransport());
    const organizationId = MOCK_IDS.acme;
    const time = Date.now();
    const clock = rs.spyOn(Date, "now").mockReturnValue(time);
    try {
      await client.cancelRequest({
        organizationId,
        requestId: MOCK_IDS.queuedJob,
      });
      clock.mockReturnValue(time + 1);
      await client.cancelRequest({
        organizationId,
        requestId: MOCK_IDS.queuedAgent,
      });
    } finally {
      clock.mockRestore();
    }

    const expected = [
      MOCK_IDS.runningJob,
      MOCK_IDS.queuedDev,
      MOCK_IDS.queuedAgent,
      MOCK_IDS.queuedJob,
      MOCK_IDS.endedJob,
    ];
    let token = "";
    for (const [index, requestId] of expected.entries()) {
      const page = await client.listRequests({
        organizationId,
        includeEnded: true,
        pageSize: 1,
        pageToken: token,
      });
      expect(page.requests.map((request) => request.requestId)).toEqual([
        requestId,
      ]);
      token = page.nextPageToken;
      expect(token === "").toBe(index === expected.length - 1);
    }
  });

  test("canceling a request needs a confirmation", async () => {
    const { transport, calls } = gatedTransport("CancelRequest");
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, { transport });
    const table = within(
      await screen.findByRole("table", { name: "Requests" }),
    );
    const jobName = /acme-robotics\/firmware · test \(ubuntu\)/;
    const cancelJob = () =>
      within(table.getByRole("row", { name: jobName })).getByRole("button", {
        name: "Cancel",
      });
    const dialogName = "Cancel this request?";

    await click(cancelJob());
    const dialog = within(
      await screen.findByRole("alertdialog", { name: dialogName }),
    );
    expect(calls).toHaveLength(0);
    expect(cancelJob()).toBeTruthy();

    await click(dialog.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog", { name: dialogName })).toBeNull();
    expect(calls).toHaveLength(0);
    expect(cancelJob()).toBeTruthy();

    await click(cancelJob());
    const reopenedDialog = within(
      await screen.findByRole("alertdialog", { name: dialogName }),
    );
    await click(reopenedDialog.getByRole("button", { name: "Cancel request" }));
    expect(calls).toHaveLength(1);
    expect(calls[0].input).toMatchObject({
      organizationId: MOCK_IDS.acme,
      requestId: MOCK_IDS.queuedJob,
    });
    expect(cancelJob()).toBeTruthy();

    await act(async () => calls[0].settle());
    await waitFor(() =>
      expect(table.queryByRole("row", { name: jobName })).toBeNull(),
    );
    for (const name of [/sess_codex_4711/, /Dev session/]) {
      const row = table.getByRole("row", { name });
      expect(within(row).getByRole("button", { name: "Cancel" })).toBeTruthy();
    }
    expect(calls).toHaveLength(1);
  });

  describe("stale request cancellation", () => {
    const requestPage = `/orgs/${MOCK_IDS.acme}/requests`;
    const queuedJob = /acme-robotics\/firmware · test \(ubuntu\)/;
    const rejection = "The request is no longer queued.";
    const dialog = () =>
      screen.queryByRole("alertdialog", { name: "Cancel this request?" });
    const jobRow = () => screen.getByRole("row", { name: queuedJob });
    const cancelJob = () =>
      within(jobRow()).queryByRole("button", { name: "Cancel" });

    async function openCancellation(rowName: RegExp) {
      const row = await screen.findByRole("row", { name: rowName });
      await click(within(row).getByRole("button", { name: "Cancel" }));
      return within(
        await screen.findByRole("alertdialog", {
          name: "Cancel this request?",
        }),
      );
    }

    async function submitCancellation() {
      const confirmation = await openCancellation(queuedJob);
      await click(confirmation.getByRole("button", { name: "Cancel request" }));
      return confirmation;
    }

    test.each(["running", "ended", "requeued"] as const)(
      "retires the rejected queue attempt while refreshing a %s request",
      async (outcome) => {
        const fixture = requestCancellationFixture(createMockTransport);
        renderConsole(requestPage, { transport: fixture.transport });

        await submitCancellation();
        await act(async () => fixture.completeCancellation(outcome));
        const message = await screen.findByText(rejection);
        expect(message.closest('[role="alert"]')).not.toBeNull();
        await waitFor(() => expect(dialog()).toBeNull());
        expect(jobRow().textContent).toContain("Queued");
        expect(cancelJob()).toBeNull();
        expect(fixture.state.cancellations).toEqual([MOCK_IDS.queuedJob]);
        await waitFor(() => expect(fixture.state.refreshCalls).toBe(1));

        await act(async () => fixture.completeRefresh());
        if (outcome === "running") {
          await waitFor(() =>
            expect(jobRow().textContent).toContain("Running"),
          );
          expect(cancelJob()).toBeNull();
        } else if (outcome === "ended") {
          await waitFor(() => {
            expect(screen.queryByRole("row", { name: queuedJob })).toBeNull();
          });
        } else {
          await waitFor(() => expect(cancelJob()).not.toBeNull());
        }
      },
    );

    test("refetches Dev Sessions after the server rejects a cancellation", async () => {
      const fixture = requestCancellationFixture(createMockTransport);
      let devSessionReads = 0;
      const transport: Transport = {
        ...fixture.transport,
        unary(method, ...args) {
          if (method.name === "ListDevSessions") devSessionReads += 1;
          return fixture.transport.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`, {
        transport,
        staleTime: 10_000,
      });
      await screen.findByRole("table", { name: "Dev sessions" });
      const initialReads = devSessionReads;
      expect(initialReads).toBeGreaterThan(0);

      // Leaving and returning within the stale time reuses the cached list.
      await click(screen.getByRole("link", { name: "Requests" }));
      await submitCancellation();
      await act(async () => {
        fixture.completeCancellation("ended");
        fixture.completeRefresh();
      });
      await screen.findByText(rejection);
      await waitFor(() => expect(fixture.state.refreshCalls).toBe(1));

      await click(screen.getByRole("link", { name: "Dev sessions" }));
      await waitFor(() =>
        expect(devSessionReads).toBeGreaterThan(initialReads),
      );
    });

    test("keeps the stale action hidden when refresh fails, including after returning to Requests", async () => {
      const fixture = requestCancellationFixture(createMockTransport);
      renderConsole(requestPage, { transport: fixture.transport });
      await submitCancellation();
      await act(async () => {
        fixture.completeCancellation("running");
        fixture.completeRefresh(true);
      });

      const retry = await screen.findByRole("button", { name: "Try again" });
      expect(retry.hasAttribute("disabled")).toBe(false);
      expect(cancelJob()).toBeNull();
      await click(screen.getByRole("link", { name: "Runners" }));
      await click(screen.getByRole("link", { name: "Requests" }));
      expect(jobRow().textContent).toContain("Queued");
      expect(cancelJob()).toBeNull();

      fixture.completeRefresh();
      await click(await screen.findByRole("button", { name: "Try again" }));
      await waitFor(() => expect(jobRow().textContent).toContain("Running"));
      expect(fixture.state.cancellations).toEqual([MOCK_IDS.queuedJob]);
    });

    test("refreshes after a late rejection and preserves the next confirmation", async () => {
      const fixture = requestCancellationFixture(createMockTransport);
      renderConsole(requestPage, { transport: fixture.transport });
      const first = await submitCancellation();
      await click(first.getByRole("button", { name: "Cancel" }));
      const next = await openCancellation(/sess_codex_4711/);

      await act(async () => {
        fixture.completeCancellation("running");
        fixture.completeRefresh();
      });
      await waitFor(() => expect(jobRow().textContent).toContain("Running"));
      expect(dialog()).not.toBeNull();
      expect(screen.queryByText(rejection)).toBeNull();

      await click(next.getByRole("button", { name: "Cancel request" }));
      expect(fixture.state.cancellations).toEqual([
        MOCK_IDS.queuedJob,
        MOCK_IDS.queuedAgent,
      ]);
    });

    test("allows a retry after Unavailable and refreshes after success", async () => {
      const fixture = requestCancellationFixture(createMockTransport);
      renderConsole(requestPage, { transport: fixture.transport });
      const confirmation = await submitCancellation();
      await act(async () => fixture.completeCancellation("unavailable"));

      const retry = confirmation.getByRole("button", {
        name: "Cancel request",
      });
      expect((await confirmation.findByRole("alert")).textContent).toContain(
        "SandRun is not available right now.",
      );
      expect(retry.hasAttribute("disabled")).toBe(false);
      expect(fixture.state.refreshCalls).toBe(0);
      await click(retry);

      await waitFor(() => {
        expect(dialog()).toBeNull();
        expect(screen.queryByRole("row", { name: queuedJob })).toBeNull();
      });
      expect(fixture.state.cancellations).toEqual([
        MOCK_IDS.queuedJob,
        MOCK_IDS.queuedJob,
      ]);
    });
  });

  describe("request pagination", () => {
    const path = (organizationId: string) => `/orgs/${organizationId}/requests`;
    const request = (number: number, sourceKey = `request-${number}`) => ({
      requestId: `request-${number}`,
      state: RequestState.QUEUED,
      sourceKey,
    });
    const firstPage = Array.from({ length: PAGE_SIZE }, (_, i) =>
      request(i + 1),
    );

    function requestPages(
      listRequests: (
        token: string,
      ) => MessageInitShape<typeof ListRequestsResponseSchema>,
    ) {
      const mock = createMockTransport();
      const calls: ListRequestsRequest[] = [];
      const pages = createRouterTransport((router) => {
        router.service(WorkService, {
          listRequests(req) {
            calls.push(req);
            return listRequests(req.pageToken);
          },
        });
      });
      const transport: Transport = {
        ...mock,
        unary: (method, ...args) =>
          (method.name === WorkService.method.listRequests.name
            ? pages
            : mock
          ).unary(method, ...args),
      };
      return { transport, calls };
    }

    function rows() {
      return within(screen.getByRole("table", { name: "Requests" }))
        .getAllByRole("row")
        .slice(1);
    }

    const sources = () =>
      rows().map((row) => within(row).getAllByRole("cell")[3]?.textContent);

    test.each([
      { role: "admin", organizationId: MOCK_IDS.globex, overlap: true },
      { role: "admin", organizationId: MOCK_IDS.globex, overlap: false },
      { role: "member", organizationId: MOCK_IDS.northwind, overlap: true },
    ])(
      "shows unique requests in order for a $role (overlap: $overlap)",
      async ({ organizationId, role, overlap }) => {
        const later = [request(51), request(52)];
        const continuation = overlap
          ? [request(50, "changed source"), ...later]
          : later;
        const { transport, calls } = requestPages((token) =>
          token === ""
            ? { requests: firstPage, nextPageToken: "50" }
            : { requests: continuation },
        );
        renderConsole(path(organizationId), { transport });

        await click(await screen.findByRole("button", { name: "Show more" }));

        expect(sources()).toEqual(
          [...firstPage, ...later].map((row) => row.sourceKey),
        );
        const boundary = screen.getByRole("row", { name: /\brequest-50\b/ });
        expect(
          within(boundary).queryAllByRole("button", { name: "Cancel" }),
        ).toHaveLength(role === "admin" ? 1 : 0);
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
        expect(
          calls.map(({ pageSize, pageToken }) => [pageSize, pageToken]),
        ).toEqual([
          [PAGE_SIZE, ""],
          [PAGE_SIZE, "50"],
        ]);
      },
    );

    test("shows a repeated terminal request at its original position", async () => {
      const queuedAt = Date.UTC(2026, 0, 1);
      const { transport, calls } = requestPages((token) =>
        token === ""
          ? { requests: firstPage, nextPageToken: "50" }
          : {
              requests: [
                {
                  ...request(25),
                  state: RequestState.EXPIRED,
                  endReason: RequestEndReason.MAX_QUEUE_WAIT,
                  queuedAt: timestampFromMs(queuedAt),
                  endedAt: timestampFromMs(queuedAt + 2 * 60_000),
                },
              ],
            },
      );
      renderConsole(path(MOCK_IDS.globex), { transport });

      await screen.findByRole("table", { name: "Requests" });
      await click(
        screen.getByRole("checkbox", { name: "Show ended requests" }),
      );
      await click(await screen.findByRole("button", { name: "Show more" }));

      expect(sources()).toEqual(firstPage.map((row) => row.sourceKey));
      const terminal = within(
        screen.getByRole("row", { name: /\brequest-25\b/ }),
      );
      expect(terminal.getByRole("cell", { name: "Expired" })).toBeTruthy();
      expect(
        terminal.getByRole("cell", { name: "Maximum queue wait reached" }),
      ).toBeTruthy();
      expect(terminal.getByRole("cell", { name: "2 min" })).toBeTruthy();
      expect(terminal.queryByRole("button", { name: "Cancel" })).toBeNull();
      const queued = within(
        screen.getByRole("row", { name: /\brequest-49\b/ }),
      );
      expect(queued.getAllByRole("button", { name: "Cancel" })).toHaveLength(1);
      expect(
        calls.map(({ pageToken, includeEnded }) => [pageToken, includeEnded]),
      ).toEqual([
        ["", false],
        ["", true],
        ["50", true],
      ]);
    });

    test("passes the opaque continuation to load the last two requests", async () => {
      const continuation = "cTE6MiwyMDI2LTExLTI4VDAwOjAwOjAwWiw1MA";
      const { transport, calls } = requestPages((token) => {
        if (token === "") {
          return { requests: firstPage, nextPageToken: continuation };
        }
        if (token === continuation) {
          return { requests: [request(51), request(52)] };
        }
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      });
      renderConsole(path(MOCK_IDS.northwind), { transport });

      const showMore = await screen.findByRole("button", { name: "Show more" });
      expect(sources()).toEqual(firstPage.map((row) => row.sourceKey));

      await click(showMore);

      expect(calls.map(({ pageToken }) => pageToken)).toEqual([
        "",
        continuation,
      ]);
      expect(sources().slice(-2)).toEqual(["request-51", "request-52"]);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    });

    test("uses the next token after a duplicate-only page to load and retry", async () => {
      let failContinuation = true;
      const { transport, calls } = requestPages((token) => {
        switch (token) {
          case "":
            return { requests: firstPage, nextPageToken: "50" };
          case "50":
            return { requests: firstPage, nextPageToken: "100" };
          case "100":
            if (failContinuation) {
              failContinuation = false;
              throw new ConnectError(
                "Temporarily unavailable",
                Code.Unavailable,
              );
            }
            return { requests: [request(51)] };
          default:
            throw new ConnectError(
              "Unexpected page token",
              Code.InvalidArgument,
            );
        }
      });
      renderConsole(path(MOCK_IDS.globex), { transport });

      await click(await screen.findByRole("button", { name: "Show more" }));
      expect(sources()).toEqual(firstPage.map((row) => row.sourceKey));

      await click(screen.getByRole("button", { name: "Show more" }));
      expect(sources()).toEqual(firstPage.map((row) => row.sourceKey));
      await click(await screen.findByRole("button", { name: "Try again" }));
      expect(sources()).toEqual([
        ...firstPage.map((row) => row.sourceKey),
        "request-51",
      ]);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(calls.map(({ pageToken }) => pageToken)).toEqual([
        "",
        "50",
        "100",
        "100",
      ]);
    });

    test("keeps a failed continuation and its retry when the tab regains focus", async () => {
      let failContinuation = true;
      let pageOne = firstPage;
      const { transport, calls } = requestPages((token) => {
        if (token === "") return { requests: pageOne, nextPageToken: "50" };
        if (token === "50") {
          if (failContinuation) {
            failContinuation = false;
            throw new ConnectError("Temporarily unavailable", Code.Unavailable);
          }
          return { requests: [request(51)] };
        }
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      });
      renderConsole(path(MOCK_IDS.globex), { transport });

      await click(await screen.findByRole("button", { name: "Show more" }));
      await screen.findByRole("button", { name: "Try again" });
      const failed = sources();
      expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", "50"]);

      // The list is stale after the failure. Focus must not refresh page one,
      // which would replace the loaded rows and the token of the retry.
      pageOne = firstPage.map((row) => ({ ...row, sourceKey: "refreshed" }));
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await settle();

      expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", "50"]);
      expect(sources()).toEqual(failed);
      await click(screen.getByRole("button", { name: "Try again" }));
      expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", "50", "50"]);
      expect(sources().at(-1)).toBe("request-51");
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    });

    test("refreshes a stale successful list when the tab regains focus", async () => {
      let pageOne = firstPage;
      const { transport, calls } = requestPages((token) => {
        if (token === "") return { requests: pageOne, nextPageToken: "50" };
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      });
      renderConsole(path(MOCK_IDS.globex), { transport });
      await screen.findByRole("button", { name: "Show more" });
      expect(sources()[0]).toBe("request-1");

      pageOne = firstPage.map((row) => ({ ...row, sourceKey: "refreshed" }));
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await settle();

      expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", ""]);
      expect(sources()[0]).toBe("refreshed");
    });

    test("disables Show more during a paused refresh and then continues with the current token", async () => {
      let pageOne = firstPage;
      let token = "50";
      const { transport, calls } = requestPages((pageToken) => {
        if (pageToken === "") {
          return { requests: pageOne, nextPageToken: token };
        }
        if (pageToken === "60") return { requests: [request(61)] };
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      });
      renderConsole(path(MOCK_IDS.globex), { transport });
      const showMore = await screen.findByRole<HTMLButtonElement>("button", {
        name: "Show more",
      });
      expect(showMore.disabled).toBe(false);
      const loaded = sources();

      try {
        // The refresh waits for the network, so React Query reports it as
        // paused with isFetching false. A click would only join that refresh.
        await act(async () => {
          onlineManager.setOnline(false);
        });
        pageOne = firstPage.map((row) => ({ ...row, sourceKey: "refreshed" }));
        token = "60";
        await act(async () => {
          window.dispatchEvent(new Event("visibilitychange"));
        });
        await settle();

        const paused = screen.getByRole<HTMLButtonElement>("button", {
          name: "Show more",
        });
        expect(paused.disabled).toBe(true);
        await click(paused);
        expect(calls.map(({ pageToken }) => pageToken)).toEqual([""]);
        expect(sources()).toEqual(loaded);

        await act(async () => {
          onlineManager.setOnline(true);
        });
        await waitFor(() => expect(sources()[0]).toBe("refreshed"));
        expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", ""]);
        const resumed = await screen.findByRole<HTMLButtonElement>("button", {
          name: "Show more",
        });
        expect(resumed.disabled).toBe(false);

        await click(resumed);
        expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", "", "60"]);
        expect(sources().at(-1)).toBe("request-61");
      } finally {
        onlineManager.setOnline(true);
      }
    });
  });

  test("resets fresh Dev Sessions pages for the issuing organization and transport after removing a member", async () => {
    const { transport, reads, finishRemoval, finishRead } =
      memberRemovalFixture(createMockTransport, false);
    const organizationId = MOCK_IDS.acme;
    const client = renderConsole(`/orgs/${organizationId}/dev-sessions`, {
      transport,
      staleTime: 10_000,
    });
    const rowName = new RegExp(MEMBER_SESSION_LABEL);
    const initial = await screen.findByRole("row", { name: rowName });
    expect(
      within(initial).getByRole("button", { name: "Delete" }),
    ).toBeTruthy();
    expect(reads).toEqual([{ organizationId, includeEnded: false }]);

    const schema = DevSessionService.method.listDevSessions;
    const input = {
      organizationId,
      pageSize: MAX_PAGE_SIZE,
      includeEnded: true,
      owner: { case: "ownedByCaller", value: true } as const,
    };
    const affected = createConnectQueryKey({
      schema,
      input,
      transport,
      cardinality: "infinite",
    });
    // Removing a member ends that member's requests and runners too, so the
    // other work lists of the organization are reset with the Dev Sessions list.
    const alsoAffected: (readonly unknown[])[] = [
      createConnectQueryKey({
        schema: WorkService.method.listRequests,
        input: { organizationId },
        transport,
        cardinality: "infinite",
      }),
      createConnectQueryKey({
        schema: WorkService.method.listRunners,
        input: { organizationId },
        transport,
        cardinality: "infinite",
      }),
    ];
    const preserved = [
      createConnectQueryKey({
        schema,
        input: { ...input, organizationId: MOCK_IDS.northwind },
        transport,
        cardinality: "infinite",
      }),
      createConnectQueryKey({
        schema,
        input,
        transport: createRouterTransport(() => {}),
        cardinality: "infinite",
      }),
      createConnectQueryKey({
        schema,
        input,
        transport,
        cardinality: "finite",
      }),
      createConnectQueryKey({
        schema: WorkService.method.listRequests,
        input: { organizationId: MOCK_IDS.northwind },
        transport,
        cardinality: "infinite",
      }),
      createConnectQueryKey({
        schema: WorkService.method.listRequests,
        input: { organizationId },
        transport: createRouterTransport(() => {}),
        cardinality: "infinite",
      }),
    ];
    const data = {
      pages: [create(schema.output), create(schema.output)],
      pageParams: ["", "next"],
    };
    client.setQueryData(affected, data);
    for (const key of alsoAffected) client.setQueryData(key, data);
    for (const key of preserved) client.setQueryData(key, data);

    await click(screen.getByRole("link", { name: "Members" }));
    const member = await screen.findByText(REMOVED_MEMBER_ID);
    const memberRow = within(member.closest("li")!);
    await click(memberRow.getByRole("button", { name: "Remove" }));
    const dialog = within(
      screen.getByRole("alertdialog", {
        name: `Remove ${REMOVED_MEMBER_ID}?`,
      }),
    );
    await click(dialog.getByRole("button", { name: "Remove member" }));
    await act(async () => finishRemoval());
    await waitFor(() =>
      expect(screen.queryByText(REMOVED_MEMBER_ID)).toBeNull(),
    );

    expect(client.getQueryData(affected)).toBeUndefined();
    for (const key of alsoAffected) {
      expect(client.getQueryData(key)).toBeUndefined();
    }
    for (const key of preserved) expect(client.getQueryData(key)).toBe(data);
    await click(screen.getByRole("link", { name: "Dev sessions" }));
    expect(reads).toEqual([
      { organizationId, includeEnded: false },
      { organizationId, includeEnded: false },
    ]);
    expect(
      screen.getByRole("status", { name: "Loading dev sessions" }),
    ).toBeTruthy();
    expect(screen.queryByRole("row", { name: rowName })).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();

    await act(async () => finishRead(false));
    await screen.findByRole("row", { name: /msvc build/ });
    expect(screen.queryByRole("row", { name: rowName })).toBeNull();
    await click(
      screen.getByRole("checkbox", { name: "Show ended dev sessions" }),
    );
    const ended = within(await screen.findByRole("row", { name: rowName }));
    expect(ended.getByRole("cell", { name: "Canceled" })).toBeTruthy();
    expect(ended.getByRole("cell", { name: "Member removed" })).toBeTruthy();
    expect(ended.queryByRole("button", { name: "Delete" })).toBeNull();
  });

  test("omits the request of a removed member from Requests and shows it in the history after returning within the stale time", async () => {
    const { transport, finishRemoval, finishRead } = memberRemovalFixture(
      createMockTransport,
      false,
    );
    // The removal itself is not under test here, so release the held read.
    finishRead(false);
    const organizationId = MOCK_IDS.acme;
    const client = renderConsole(`/orgs/${organizationId}/requests`, {
      transport,
      staleTime: 10_000,
    });
    const rowName = /0193b000…00a3/;
    const initial = await screen.findByRole("row", { name: rowName });
    expect(
      within(initial).getByRole("button", { name: "Cancel" }),
    ).toBeTruthy();
    // Another organization's cached Requests list must survive the removal.
    const otherOrganization = createConnectQueryKey({
      schema: WorkService.method.listRequests,
      input: { organizationId: MOCK_IDS.northwind },
      transport,
      cardinality: "infinite",
    });
    const otherData = {
      pages: [create(WorkService.method.listRequests.output)],
      pageParams: [""],
    };
    client.setQueryData(otherOrganization, otherData);

    await click(screen.getByRole("link", { name: "Members" }));
    const member = await screen.findByText(REMOVED_MEMBER_ID);
    await click(
      within(member.closest("li")!).getByRole("button", { name: "Remove" }),
    );
    const dialog = within(
      screen.getByRole("alertdialog", { name: `Remove ${REMOVED_MEMBER_ID}?` }),
    );
    await click(dialog.getByRole("button", { name: "Remove member" }));
    await act(async () => finishRemoval());
    await waitFor(() =>
      expect(screen.queryByText(REMOVED_MEMBER_ID)).toBeNull(),
    );

    await click(screen.getByRole("link", { name: "Requests" }));
    await waitFor(() =>
      expect(screen.queryByRole("row", { name: rowName })).toBeNull(),
    );
    await click(screen.getByRole("checkbox", { name: "Show ended requests" }));
    const ended = within(await screen.findByRole("row", { name: rowName }));
    expect(ended.getByRole("cell", { name: "Canceled" })).toBeTruthy();
    expect(ended.getByRole("cell", { name: "Member removed" })).toBeTruthy();
    expect(ended.queryByRole("button", { name: "Cancel" })).toBeNull();
    expect(client.getQueryData(otherOrganization)).toBe(otherData);
  });

  describe("dev session refresh from work", () => {
    const endedFilter = () =>
      screen.getByRole("checkbox", { name: "Show ended dev sessions" });
    const sessionRow = (label: string) =>
      screen.queryByRole("row", { name: new RegExp(label) });
    const navigate = (name: string) =>
      click(screen.getByRole("link", { name }));

    test.each(DEV_SESSION_REFRESH_CASES)(
      "refreshes both cached session lists after a successful $page action",
      async (scenario) => {
        const { transport, reads } = devSessionRefreshFixture(
          createMockTransport,
          "success",
        );
        // An indefinitely fresh cache can only refetch on return if invalidated.
        renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`, {
          transport,
          staleTime: Infinity,
        });
        const rowName = new RegExp(scenario.session);
        const initial = await screen.findByRole("row", { name: rowName });
        expect(
          within(initial).getByRole("button", { name: "Delete" }),
        ).toBeTruthy();
        await click(endedFilter());
        await screen.findByRole("row", { name: /compiler check/ });
        expect(reads).toEqual([false, true]);

        await navigate(scenario.page);
        const workRow = new RegExp(scenario.workRow);
        const active = await screen.findByRole("row", { name: workRow });
        await click(
          within(active).getByRole("button", { name: scenario.action }),
        );
        const dialog = await screen.findByRole("alertdialog", {
          name: scenario.dialog,
        });
        await click(
          within(dialog).getByRole("button", { name: scenario.confirm }),
        );
        await waitFor(() =>
          expect(screen.queryByRole("row", { name: workRow })).toBeNull(),
        );

        await navigate("Dev sessions");
        expect(endedFilter().getAttribute("aria-checked")).toBe("false");
        await waitFor(() => expect(sessionRow(scenario.session)).toBeNull());
        expect(reads).toEqual([false, true, false]);

        await click(endedFilter());
        await waitFor(() => {
          const ended = within(screen.getByRole("row", { name: rowName }));
          expect(
            ended.getByRole("cell", { name: scenario.endedState }),
          ).toBeTruthy();
          expect(
            ended.getByRole("cell", { name: scenario.reason }),
          ).toBeTruthy();
          expect(ended.queryByRole("button", { name: "Delete" })).toBeNull();
        });
        expect(reads).toEqual([false, true, false, true]);
      },
    );

    test.each(DEV_SESSION_REFRESH_CASES)(
      "keeps the error and active session after a rejected $page action",
      async (scenario) => {
        const { transport, reads } = devSessionRefreshFixture(
          createMockTransport,
          scenario.failureMode,
        );
        const queryClient = renderConsole(
          `/orgs/${MOCK_IDS.acme}/dev-sessions`,
          {
            transport,
            staleTime: Infinity,
          },
        );
        const invalidation = rs.spyOn(queryClient, "invalidateQueries");
        const rowName = new RegExp(scenario.session);
        await screen.findByRole("row", { name: rowName });

        await navigate(scenario.page);
        const active = await screen.findByRole("row", {
          name: new RegExp(scenario.workRow),
        });
        await click(
          within(active).getByRole("button", { name: scenario.action }),
        );
        const dialog = within(
          await screen.findByRole("alertdialog", { name: scenario.dialog }),
        );
        await click(dialog.getByRole("button", { name: scenario.confirm }));
        expect(await dialog.findByText(scenario.error)).toBeTruthy();
        expect(
          dialog
            .getByRole("button", { name: scenario.confirm })
            .hasAttribute("disabled"),
        ).toBe(false);
        expect(invalidation).not.toHaveBeenCalled();

        await click(dialog.getByRole("button", { name: "Cancel" }));
        await navigate("Dev sessions");
        expect(reads).toEqual([false]);
        await refetch(queryClient);
        expect(reads).toEqual([false, false]);
        const session = within(screen.getByRole("row", { name: rowName }));
        expect(
          session.getByRole("cell", { name: scenario.activeState }),
        ).toBeTruthy();
        expect(session.getByRole("button", { name: "Delete" })).toBeTruthy();
      },
    );
  });

  test("dev sessions show only metadata and delete actions by role", async () => {
    // Commands, output and file contents have their own RPCs, so the route
    // keeps them out only while it calls no dev session RPC but the listing.
    const mock = createMockTransport();
    const devSessionCalls = new Set<string>();
    const record = (method: { name: string; parent: { typeName: string } }) => {
      if (method.parent.typeName === DevSessionService.typeName)
        devSessionCalls.add(method.name);
    };
    const transport: Transport = {
      unary(method, ...args) {
        record(method);
        return mock.unary(method, ...args);
      },
      stream(method, ...args) {
        record(method);
        return mock.stream(method, ...args);
      },
    };
    const { devSessions } = await createClient(
      DevSessionService,
      mock,
    ).listDevSessions({ organizationId: MOCK_IDS.acme });

    renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`, { transport });
    const table = await screen.findByRole("table", { name: "Dev sessions" });
    // Compare every cell of every row, so no other content fits in the table.
    const id = MOCK_IDS.queuedDev;
    await waitFor(() =>
      expect(
        within(table)
          .getAllByRole("row")
          .slice(1)
          .map((row) =>
            within(row)
              .getAllByRole("cell")
              .map((cell) => cell.textContent?.trim()),
          ),
      ).toEqual([
        [
          `msvc build ${id.slice(0, 8)}…${id.slice(-4)}`,
          "Mina Kim (you)",
          "windows-dev",
          "Windows",
          "Queued",
          "—",
          formatTime(devSessions[0]?.queuedAt, "en"),
          "Delete",
        ],
      ]),
    );
    expect(
      within(table).getAllByRole("button", { name: "Delete" }).length,
    ).toBe(1);
    expect(document.body.textContent).toContain(
      "shows no commands, output or files",
    );
    await settle();
    expect([...devSessionCalls]).toEqual([
      DevSessionService.method.listDevSessions.name,
    ]);
  });

  test("a member sees Delete only on their own active dev session, not on another member's", async () => {
    // MOCK_USER is a plain member of Northwind, so only the session they own
    // may offer Delete. The other member's session is active, so the table
    // hides nothing and only the ownership check can withhold the action.
    const ownLabel = "own dev session";
    const otherLabel = "other member dev session";
    renderConsole(`/orgs/${MOCK_IDS.northwind}/dev-sessions`, {
      mock: {
        workFixtures: [
          {
            organizationId: MOCK_IDS.northwind,
            devSessions: [
              {
                devSessionId: "0193b000-0000-7000-8000-0000000000a1",
                runnerProfileName: "linux-dev",
                ownerUserId: MOCK_USER,
                label: ownLabel,
                guestOs: GuestOs.LINUX,
                state: RequestState.QUEUED,
                queuedAt: timestampFromMs(Date.now() - 60_000),
              },
              {
                devSessionId: "0193b000-0000-7000-8000-0000000000a2",
                runnerProfileName: "linux-dev",
                ownerUserId: "mock-user-ada",
                label: otherLabel,
                guestOs: GuestOs.LINUX,
                state: RequestState.QUEUED,
                queuedAt: timestampFromMs(Date.now() - 30_000),
              },
            ],
          },
        ],
      },
    });
    const table = await screen.findByRole("table", { name: "Dev sessions" });
    const rowFor = (label: string) =>
      within(table).getByText(label).closest("tr")!;
    expect(within(table).getByText(otherLabel)).toBeTruthy();
    expect(
      within(rowFor(ownLabel)).getByRole("button", { name: "Delete" }),
    ).toBeTruthy();
    expect(
      within(rowFor(otherLabel)).queryByRole("button", { name: "Delete" }),
    ).toBeNull();
    expect(
      within(table).getAllByRole("button", { name: "Delete" }),
    ).toHaveLength(1);
  });
});

describe("personal API keys", () => {
  test("shows a new secret once with a notice and closes with Escape", async () => {
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`);
    await screen.findByText(/claude-on-laptop/);
    await click(screen.getByRole("button", { name: "Create API key" }));
    await settle(60);
    const input = screen.getByRole("textbox", { name: "Name" });
    expect(document.activeElement).toBe(input);
    await type(input, "codex-agent");
    await click(screen.getByRole("button", { name: "Create key" }));
    await settle(80);
    const dialog = await screen.findByRole("dialog", {
      name: "Your new personal API key",
    });
    const value = dialog.querySelector("code")!.textContent!;
    expect(value).toMatch(/^sandrun_[0-9a-f]{48}$/);
    expect(dialog.textContent).toContain("appears only once");
    expect(dialog.textContent).toContain("SandRun cannot show it again");
    expect(dialog.textContent).toContain("works only for dev sessions");
    expect(within(dialog).getByRole("button", { name: "Copy" })).toBeTruthy();
    expect(storedText()).not.toContain(value);
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByText(value)).toBeNull();
    expect(await screen.findByText(/codex-agent/)).toBeTruthy();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
  });

  test.each([
    ["CreateApiKey", "API key created", true],
    ["RevokeApiKey", "API key revoked", true],
    ["RevokeApiKey", "API key revoked", false],
  ] as const)(
    "refreshes only the issuing organization's cached Audit on %s (%s, success: %s)",
    async (method, action, success) => {
      const { transport, calls } = gatedTransport(method);
      const organizationId = MOCK_IDS.acme;
      const queryClient = renderConsole(`/orgs/${organizationId}/audit`, {
        transport,
        staleTime: Infinity,
      });
      const audit = within(
        await screen.findByRole("table", { name: "Audit events" }),
      );
      expect(audit.queryByText(action)).toBeNull();
      const otherAudit = createInfiniteQueryOptions(
        AuditService.method.listAuditEvents,
        { organizationId: MOCK_IDS.globex, pageSize: PAGE_SIZE, pageToken: "" },
        {
          transport,
          pageParamKey: "pageToken",
          getNextPageParam: (last) => last.nextPageToken || undefined,
        },
      );
      const otherEvents = await queryClient.fetchInfiniteQuery(otherAudit);
      const issuingAudit = createConnectQueryKey({
        schema: AuditService.method.listAuditEvents,
        input: { organizationId, pageSize: PAGE_SIZE, pageToken: "" },
        transport,
        cardinality: "infinite",
      });
      expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
        false,
      );

      await click(screen.getByRole("link", { name: "API keys" }));
      await screen.findByText("claude-on-laptop · Active");
      const creating = method === "CreateApiKey";
      await click(
        screen.getByRole("button", {
          name: creating
            ? "Create API key"
            : "Revoke claude-on-laptop (sandrun_k3Jd…)",
        }),
      );
      const dialog = within(
        screen.getByRole(creating ? "dialog" : "alertdialog"),
      );
      if (creating)
        await type(
          dialog.getByRole("textbox", { name: "Name" }),
          "audit-fixture-key",
        );
      await click(
        dialog.getByRole("button", {
          name: creating ? "Create key" : "Revoke key",
        }),
      );
      await act(async () =>
        calls[0].settle(
          success
            ? undefined
            : new ConnectError(
                "Audit fixture rejected",
                Code.FailedPrecondition,
              ),
        ),
      );
      if (creating) {
        const secret = within(
          await screen.findByRole("dialog", {
            name: "Your new personal API key",
          }),
        );
        await click(secret.getByRole("button", { name: "Done" }));
        expect(
          await screen.findByText("audit-fixture-key · Active"),
        ).toBeTruthy();
      } else if (success) {
        expect(
          await screen.findByText("claude-on-laptop · Revoked"),
        ).toBeTruthy();
        await waitFor(() =>
          expect(screen.queryByRole("alertdialog")).toBeNull(),
        );
      } else {
        expect(await dialog.findByText("Audit fixture rejected")).toBeTruthy();
        await click(dialog.getByRole("button", { name: "Cancel" }));
        expect(screen.getByText("claude-on-laptop · Active")).toBeTruthy();
      }
      expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
        success,
      );
      expect(
        queryClient.getQueryState(otherAudit.queryKey)?.isInvalidated,
      ).toBe(false);
      expect(await queryClient.fetchInfiniteQuery(otherAudit)).toBe(
        otherEvents,
      );
      await click(screen.getByRole("link", { name: "Audit events" }));
      const events = within(
        await screen.findByRole("table", { name: "Audit events" }),
      );
      if (success) expect(await events.findByText(action)).toBeTruthy();
      else expect(events.queryByText(action)).toBeNull();
    },
  );

  test.each([
    ["CreateApiKey", "API key created"],
    ["RevokeApiKey", "API key revoked"],
  ] as const)(
    "replaces a first Audit read that was pending when %s completed",
    async (method, action) => {
      const mock = createMockTransport();
      const write = gatedTransport(method, mock);
      let releaseAudit!: () => void;
      const auditReleased = new Promise<void>((resolve) => {
        releaseAudit = resolve;
      });
      let auditReads = 0;
      const transport: Transport = {
        ...write.transport,
        async unary(rpc, ...args) {
          if (rpc.name !== "ListAuditEvents") {
            return write.transport.unary(rpc, ...args);
          }
          auditReads += 1;
          if (auditReads > 1) return mock.unary(rpc, ...args);
          // The first read snapshots the events now, before the write, and
          // answers only after the write has completed.
          const beforeWrite = mock.unary(rpc, ...args);
          await auditReleased;
          return beforeWrite;
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, {
        transport,
        staleTime: Infinity,
      });
      await screen.findByText("claude-on-laptop · Active");
      const creating = method === "CreateApiKey";
      await click(
        screen.getByRole("button", {
          name: creating
            ? "Create API key"
            : "Revoke claude-on-laptop (sandrun_k3Jd…)",
        }),
      );
      const dialog = within(
        screen.getByRole(creating ? "dialog" : "alertdialog"),
      );
      if (creating)
        await type(
          dialog.getByRole("textbox", { name: "Name" }),
          "audit-fixture-key",
        );
      await click(
        dialog.getByRole("button", {
          name: creating ? "Create key" : "Revoke key",
        }),
      );
      expect(write.calls).toHaveLength(1);

      // The user opens Audit while the write is still in flight. The first
      // Audit read starts and holds the events from before the write.
      await act(async () => {
        window.history.pushState(null, "", `/orgs/${MOCK_IDS.acme}/audit`);
        window.dispatchEvent(new PopStateEvent("popstate"));
      });
      await waitFor(() => expect(auditReads).toBe(1));

      await act(async () => write.calls[0].settle());
      await settle(60);
      await act(async () => releaseAudit());
      await settle(60);
      const events = within(
        await screen.findByRole("table", { name: "Audit events" }),
      );
      expect(await events.findByText(action)).toBeTruthy();
      expect(auditReads).toBe(2);
    },
  );
});

describe("member changes refresh dependent reads", () => {
  const organizationId = MOCK_IDS.acme;
  const membersPath = `/orgs/${organizationId}/members`;
  const ADA = "mock-user-ada";
  const futureExpiry = () => timestampFromMs(Date.now() + 6 * 24 * 3600 * 1000);
  const invitationFixtures = [
    {
      organizationId,
      invitationId: "0193b000-0000-7000-8000-0000000000d1",
      secret: "sri_secret_ada",
      secretPrefix: "sri_ada",
      createdByUserId: ADA,
      role: Role.MEMBER,
      state: InvitationState.PENDING,
      expireTime: futureExpiry(),
    },
    {
      organizationId,
      invitationId: "0193b000-0000-7000-8000-0000000000d2",
      secret: "sri_secret_owner",
      secretPrefix: "sri_own",
      createdByUserId: MOCK_USER,
      role: Role.MEMBER,
      state: InvitationState.PENDING,
      expireTime: futureExpiry(),
    },
  ];
  const memberMock = () =>
    createMockTransport({
      failFirstAcmeMemberContinuation: false,
      invitationFixtures,
    });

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

  /** Opens the role select or the removal dialog of Ada Park and confirms. */
  async function changeAda(change: "role" | "remove") {
    const roleSelect = await screen.findByRole("combobox", {
      name: "Role of Ada Park",
    });
    if (change === "role") {
      await click(roleSelect);
      await click(await screen.findByRole("option", { name: "Member" }));
      return;
    }
    await click(
      within(roleSelect.closest("li")!).getByRole("button", { name: "Remove" }),
    );
    const dialog = await screen.findByRole("alertdialog", {
      name: `Remove Ada Park (${ADA})?`,
    });
    await click(within(dialog).getByRole("button", { name: "Remove member" }));
  }

  test.each([
    ["UpdateMemberRole", "role", "Member role changed", true],
    ["UpdateMemberRole", "role", "Member role changed", false],
    ["RemoveMember", "remove", "Member removed", true],
    ["RemoveMember", "remove", "Member removed", false],
  ] as const)(
    "refreshes only the changed organization's cached Audit after %s (success: %s)",
    async (method, change, action, succeeds) => {
      const { transport, calls } = gatedTransport(method, memberMock());
      const queryClient = renderConsole(`/orgs/${organizationId}/audit`, {
        transport,
        staleTime: Infinity,
      });
      const auditTable = () =>
        screen.findByRole("table", { name: "Audit events" });
      const before = within(await auditTable());
      expect(before.queryByText(action)).toBeNull();
      expect(before.queryByText("Invitation revoked")).toBeNull();
      const otherAudit = createInfiniteQueryOptions(
        AuditService.method.listAuditEvents,
        { organizationId: MOCK_IDS.globex, pageSize: PAGE_SIZE, pageToken: "" },
        {
          transport,
          pageParamKey: "pageToken",
          getNextPageParam: (last) => last.nextPageToken || undefined,
        },
      );
      const otherEvents = await queryClient.fetchInfiniteQuery(otherAudit);
      const issuingAudit = createConnectQueryKey({
        schema: AuditService.method.listAuditEvents,
        input: { organizationId, pageSize: PAGE_SIZE, pageToken: "" },
        transport,
        cardinality: "infinite",
      });
      expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
        false,
      );

      await click(screen.getByRole("link", { name: "Members" }));
      await changeAda(change);
      expect(calls).toHaveLength(1);
      expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
        false,
      );
      await act(async () =>
        calls[0].settle(
          succeeds
            ? undefined
            : new ConnectError("Member fixture rejected", Code.Internal),
        ),
      );
      if (succeeds) {
        await waitFor(() =>
          expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
            true,
          ),
        );
      } else {
        await settle();
      }
      expect(queryClient.getQueryState(issuingAudit)?.isInvalidated).toBe(
        succeeds,
      );
      expect(
        queryClient.getQueryState(otherAudit.queryKey)?.isInvalidated,
      ).toBe(false);
      expect(await queryClient.fetchInfiniteQuery(otherAudit)).toBe(
        otherEvents,
      );

      if (!succeeds && change === "remove") {
        await click(screen.getByRole("button", { name: "Cancel" }));
      }
      await click(screen.getByRole("link", { name: "Audit events" }));
      const events = within(await auditTable());
      if (succeeds) {
        expect(await events.findByText(action)).toBeTruthy();
        expect(await events.findByText("Invitation revoked")).toBeTruthy();
      } else {
        expect(events.queryByText(action)).toBeNull();
        expect(events.queryByText("Invitation revoked")).toBeNull();
      }
    },
  );

  /**
   * A transport whose ListInvitations responses reflect the server at the
   * time of the request but arrive only when the test releases them, like a
   * slow read that started before the member change.
   */
  function heldInvitationReads(mock: Transport) {
    const reads: { release(): void }[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (method.name === "ListInvitations") {
          await new Promise<void>((release) => reads.push({ release }));
        }
        return response;
      },
    };
    return { reads, transport };
  }

  test.each([
    ["UpdateMemberRole", "role"],
    ["RemoveMember", "remove"],
  ] as const)(
    "restarts the unfinished first invitation read after %s revokes the invitations of the member",
    async (method, change) => {
      const { transport: held, reads } = heldInvitationReads(memberMock());
      const { transport, calls } = gatedTransport(method, held);
      renderConsole(membersPath, { transport });
      await screen.findByRole("combobox", { name: "Role of Ada Park" });
      await waitFor(() => expect(reads).toHaveLength(1));

      await changeAda(change);
      await act(async () => calls[0].settle());
      // The stale read is cancelled and a fresh one starts.
      await waitFor(() => expect(reads).toHaveLength(2));
      await act(async () => {
        for (const read of reads) read.release();
      });

      const list = await screen.findByRole("list", {
        name: "Pending invitations",
      });
      expect(within(list).getByText("sri_own…")).toBeTruthy();
      expect(within(list).queryByText("sri_ada…")).toBeNull();
      expect(reads).toHaveLength(2);
    },
  );

  test.each([
    ["UpdateMemberRole", "role"],
    ["RemoveMember", "remove"],
  ] as const)(
    "keeps the unfinished invitation read when %s fails",
    async (method, change) => {
      const { transport: held, reads } = heldInvitationReads(memberMock());
      const { transport, calls } = gatedTransport(method, held);
      renderConsole(membersPath, { transport });
      await screen.findByRole("combobox", { name: "Role of Ada Park" });
      await waitFor(() => expect(reads).toHaveLength(1));

      await changeAda(change);
      await act(async () =>
        calls[0].settle(
          new ConnectError("Member fixture rejected", Code.Internal),
        ),
      );
      await settle();
      expect(reads).toHaveLength(1);

      await act(async () => reads[0].release());
      const list = await screen.findByRole("list", {
        name: "Pending invitations",
      });
      expect(within(list).getByText("sri_ada…")).toBeTruthy();
      expect(within(list).getByText("sri_own…")).toBeTruthy();
      expect(reads).toHaveLength(1);
    },
  );
});

describe("display name validation", () => {
  async function expectControlCharacterError(
    form: ReturnType<typeof within>,
    input: HTMLInputElement,
    submit: HTMLElement,
  ) {
    const invalid = "Demo\u0085Team";
    await type(input, invalid);
    await click(submit);
    expect(input.value).toBe(invalid);
    expect(input.getAttribute("aria-invalid")).toBe("true");
    expect(
      form.getByText("Remove control characters from the name."),
    ).toBeTruthy();
  }

  const creates = [
    {
      path: `/orgs/${MOCK_IDS.acme}/api-keys`,
      button: "Create API key",
      submit: "Create key",
      label: "Name",
      method: "CreateApiKey",
      limit: 64,
    },
    {
      path: `/orgs/${MOCK_IDS.globex}/integrations`,
      button: "Create agent integration",
      submit: "Create integration",
      label: "Name",
      method: "CreateAgentIntegration",
      limit: 64,
    },
    {
      path: "/",
      button: "Create organization",
      submit: "Create",
      label: "Organization name",
      method: "CreateOrganization",
      limit: 100,
    },
  ];

  for (const fixture of creates) {
    test.each(["a", "🧪"])(
      `${fixture.method} applies the trimmed name limit to %s`,
      async (character) => {
        const { transport, calls } = gatedTransport(fixture.method);
        renderConsole(fixture.path, { transport });
        await click(
          await screen.findByRole("button", { name: fixture.button }),
        );
        const dialog = await screen.findByRole("dialog");
        const form = within(dialog);
        const input = form.getByRole<HTMLInputElement>("textbox", {
          name: fixture.label,
        });
        const submit = form.getByRole("button", { name: fixture.submit });
        if (fixture.method === "CreateAgentIntegration") {
          await type(
            form.getByLabelText("Cursor self-hosted pool name"),
            "synthetic-pool",
          );
          await type(
            dialog.querySelector<HTMLInputElement>('input[type="password"]')!,
            "synthetic-agent-key",
          );
        }

        await expectControlCharacterError(form, input, submit);
        expect(calls).toHaveLength(0);

        const tooLong = ` ${character.repeat(fixture.limit + 1)} `;
        await type(input, tooLong);
        await click(submit);
        expect(input.value).toBe(tooLong);
        expect(input.getAttribute("aria-invalid")).toBe("true");
        expect(
          form.getByText(new RegExp(`1 to ${fixture.limit} characters`)),
        ).toBeTruthy();
        expect(calls).toHaveLength(0);

        const name = character.repeat(fixture.limit);
        await type(input, ` ${name} `);
        await click(submit);
        expect(calls.map(({ input }) => input)).toEqual([
          expect.objectContaining({ name }),
        ]);
        await act(async () => calls[0].settle());
        await waitFor(() => expect(dialog.isConnected).toBe(false));
      },
    );
  }

  for (const fixture of creates) {
    test(`${fixture.method} trims U+0085 at the name edges only`, async () => {
      const { transport, calls } = gatedTransport(fixture.method);
      renderConsole(fixture.path, { transport });
      await click(await screen.findByRole("button", { name: fixture.button }));
      const dialog = await screen.findByRole("dialog");
      const form = within(dialog);
      const input = form.getByRole<HTMLInputElement>("textbox", {
        name: fixture.label,
      });
      const submit = form.getByRole("button", { name: fixture.submit });
      if (fixture.method === "CreateAgentIntegration") {
        await type(
          form.getByLabelText("Cursor self-hosted pool name"),
          "synthetic-pool",
        );
        await type(
          dialog.querySelector<HTMLInputElement>('input[type="password"]')!,
          "synthetic-agent-key",
        );
      }

      await expectControlCharacterError(form, input, submit);
      expect(calls).toHaveLength(0);

      await type(input, "\u0085 \u0085");
      await click(submit);
      expect(input.getAttribute("aria-invalid")).toBe("true");
      expect(calls).toHaveLength(0);

      await type(input, "\u0085 Edge\u00a0Name \u0085");
      await click(submit);
      expect(calls.map(({ input }) => input)).toEqual([
        expect.objectContaining({ name: "Edge\u00a0Name" }),
      ]);
      await act(async () => calls[0].settle());
      await waitFor(() => expect(dialog.isConnected).toBe(false));
    });
  }

  test("integration edits trim U+0085 at the name edges", async () => {
    const { transport, calls } = gatedTransport("UpdateAgentIntegration");
    const organizationId = MOCK_IDS.globex;
    await createClient(
      AgentIntegrationService,
      transport,
    ).createAgentIntegration({
      organizationId,
      vendor: AgentVendor.CURSOR,
      name: "before",
      settings: { case: "cursor", value: { poolName: "before-pool" } },
      credentials: {
        case: "cursorCredentials",
        value: { serviceAccountApiKey: "synthetic-cursor-key" },
      },
    });
    renderConsole(`/orgs/${organizationId}/integrations`, { transport });
    await click(await screen.findByRole("button", { name: "Edit" }));
    const dialog = within(
      await screen.findByRole("dialog", { name: "Edit before" }),
    );
    const input = dialog.getByRole<HTMLInputElement>("textbox", {
      name: "Name",
    });
    await type(input, "\u0085 renamed\u0085");
    await click(dialog.getByRole("button", { name: "Save changes" }));
    expect(calls.map(({ input }) => input)).toEqual([
      expect.objectContaining({
        name: "renamed",
        updateMask: expect.objectContaining({ paths: ["name"] }),
      }),
    ]);
    await act(async () => calls[0].settle());
    expect(await screen.findByText("renamed · Cursor")).toBeTruthy();
  });

  test.each(["a", "🧪"])(
    "integration edits apply the trimmed name limit to %s",
    async (character) => {
      const { transport, calls } = gatedTransport("UpdateAgentIntegration");
      const organizationId = MOCK_IDS.globex;
      await createClient(
        AgentIntegrationService,
        transport,
      ).createAgentIntegration({
        organizationId,
        vendor: AgentVendor.CURSOR,
        name: "before",
        settings: { case: "cursor", value: { poolName: "before-pool" } },
        credentials: {
          case: "cursorCredentials",
          value: { serviceAccountApiKey: "synthetic-cursor-key" },
        },
      });
      renderConsole(`/orgs/${organizationId}/integrations`, { transport });
      await click(await screen.findByRole("button", { name: "Edit" }));
      const dialog = within(
        await screen.findByRole("dialog", { name: "Edit before" }),
      );
      const input = dialog.getByRole<HTMLInputElement>("textbox", {
        name: "Name",
      });
      const submit = dialog.getByRole("button", { name: "Save changes" });

      await expectControlCharacterError(dialog, input, submit);
      expect(calls).toHaveLength(0);

      const tooLong = ` ${character.repeat(65)} `;
      await type(input, tooLong);
      await click(submit);
      expect(input.value).toBe(tooLong);
      expect(input.getAttribute("aria-invalid")).toBe("true");
      expect(
        dialog.getByText("Enter a name of 1 to 64 characters."),
      ).toBeTruthy();
      expect(calls).toHaveLength(0);

      const name = character.repeat(64);
      await type(input, ` ${name} `);
      await click(submit);
      expect(calls.map(({ input }) => input)).toEqual([
        expect.objectContaining({
          name,
          updateMask: expect.objectContaining({ paths: ["name"] }),
        }),
      ]);
      await act(async () => calls[0].settle());

      const renamed = await screen.findByText(`${name} · Cursor`);
      await click(
        within(renamed.closest("li")!).getByRole("button", { name: "Edit" }),
      );
      const prefilled = within(
        await screen.findByRole("dialog", { name: `Edit ${name}` }),
      );
      expect(
        prefilled.getByRole<HTMLInputElement>("textbox", { name: "Name" })
          .value,
      ).toBe(name);
      await type(
        prefilled.getByRole("textbox", {
          name: "Cursor self-hosted pool name",
        }),
        "after-pool",
      );
      await click(prefilled.getByRole("button", { name: "Save changes" }));
      expect(calls[1]?.input).toEqual(
        expect.objectContaining({
          updateMask: expect.objectContaining({ paths: ["settings"] }),
        }),
      );
      await act(async () => calls[1].settle());
      expect(
        await screen.findByText("Cursor self-hosted pool name: after-pool"),
      ).toBeTruthy();
    },
  );
});

describe("form dialog openings", () => {
  const apiKeysPath = `/orgs/${MOCK_IDS.acme}/api-keys`;
  const secretTitle = "Your new personal API key";

  function createKeyButton(dialog: HTMLElement) {
    return within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Create key",
    });
  }

  async function openCreateKey(name: string) {
    await click(await screen.findByRole("button", { name: "Create API key" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Create a personal API key",
    });
    await type(within(dialog).getByRole("textbox", { name: "Name" }), name);
    return dialog;
  }

  async function dismiss(dialog: HTMLElement) {
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  }

  test("submits a reopened form while the first request is still pending", async () => {
    const { transport, calls } = gatedTransport("CreateApiKey");
    renderConsole(apiKeysPath, { transport });
    const first = await openCreateKey("first-key");
    await click(createKeyButton(first));
    expect(createKeyButton(first).disabled).toBe(true);
    await dismiss(first);

    const second = await openCreateKey("second-key");
    const submit = createKeyButton(second);
    expect(submit.disabled).toBe(false);
    await click(submit);
    expect(calls.map(({ input }) => input)).toEqual([
      expect.objectContaining({ name: "first-key" }),
      expect.objectContaining({ name: "second-key" }),
    ]);

    await act(async () =>
      calls[0].settle(
        new ConnectError("First request failed", Code.FailedPrecondition),
      ),
    );
    await settle();
    expect(within(second).queryByRole("alert")).toBeNull();
    expect(submit.disabled).toBe(true);

    await act(async () => calls[1].settle());
    expect(
      await screen.findByRole("dialog", { name: secretTitle }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("dialog", { name: "Create a personal API key" }),
    ).toBeNull();
  });

  test("shows a current failure and allows a retry", async () => {
    const { transport, calls } = gatedTransport("CreateApiKey");
    const queryClient = renderConsole(apiKeysPath, { transport });
    const dialog = await openCreateKey("retry-key");
    const submit = createKeyButton(dialog);
    await click(submit);
    await act(async () =>
      calls[0].settle(
        new ConnectError("Key creation failed", Code.FailedPrecondition),
      ),
    );
    expect(await within(dialog).findByRole("alert")).toHaveProperty(
      "textContent",
      "Key creation failed",
    );
    expect(submit.disabled).toBe(false);
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

    await click(submit);
    expect(calls).toHaveLength(2);
    expect(within(dialog).queryByRole("alert")).toBeNull();
    await act(async () => calls[1].settle());
    const secret = await screen.findByRole("dialog", { name: secretTitle });
    expect(within(secret).getByLabelText("API key").textContent).toMatch(
      /^sandrun_/,
    );
    await dismiss(secret);
    expect(await screen.findByText("retry-key · Active")).toBeTruthy();
  });

  test.each([true, false])(
    "refreshes the key list after a dismissed success with a reopened form: %s",
    async (reopen) => {
      const { transport, calls } = gatedTransport("CreateApiKey");
      renderConsole(apiKeysPath, { transport });
      const first = await openCreateKey("created-key");
      await click(createKeyButton(first));
      await dismiss(first);
      const second = reopen ? await openCreateKey("draft-key") : undefined;

      await act(async () => calls[0].settle());
      expect(await screen.findByText("created-key · Active")).toBeTruthy();
      expect(screen.queryByRole("dialog", { name: secretTitle })).toBeNull();
      if (second !== undefined) {
        expect(
          screen.getByRole("dialog", { name: "Create a personal API key" }),
        ).toBe(second);
        expect(
          within(second).getByRole("textbox", { name: "Name" }),
        ).toHaveProperty("value", "draft-key");
      }
    },
  );

  test("refreshes the invitation list without replacing the reopened form with a link", async () => {
    const { transport, calls } = gatedTransport("CreateInvitation");
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.globex}/members`, {
      transport,
    });
    const invite = await screen.findByRole("button", {
      name: "Invite someone",
    });
    await click(invite);
    const first = await screen.findByRole("dialog", { name: "Invite someone" });
    await click(within(first).getByRole("button", { name: "Create link" }));
    await dismiss(first);
    await click(invite);
    const second = await screen.findByRole("dialog", {
      name: "Invite someone",
    });

    await act(async () => calls[0].settle());
    expect(await screen.findByText(/Member invitation/)).toBeTruthy();
    expect(screen.getByRole("dialog", { name: "Invite someone" })).toBe(second);
    expect(
      screen.queryByRole("dialog", { name: "Your invitation link" }),
    ).toBeNull();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

    const submit = within(second).getByRole("button", { name: "Create link" });
    await click(submit);
    await act(async () =>
      calls[1].settle(
        new ConnectError("Invite failed", Code.FailedPrecondition),
      ),
    );
    expect(await within(second).findByText("Invite failed")).toBeTruthy();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

    await click(submit);
    await act(async () => calls[2].settle());
    const link = await screen.findByRole("dialog", {
      name: "Your invitation link",
    });
    expect(within(link).getByRole("button", { name: "Copy" })).toBeTruthy();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    await dismiss(link);
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
  });

  test("refreshes the organization list without navigating after dismissal", async () => {
    const { transport, calls } = gatedTransport("CreateOrganization");
    renderConsole("/", { transport });
    await click(
      await screen.findByRole("button", { name: "Create organization" }),
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Create an organization",
    });
    await type(
      within(dialog).getByRole("textbox", { name: "Organization name" }),
      "New testing org",
    );
    await click(within(dialog).getByRole("button", { name: "Create" }));
    await dismiss(dialog);

    await act(async () => calls[0].settle());
    expect(
      await screen.findByRole("link", { name: /New testing org/ }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe("/");
  });
});

describe("personal API key pages", () => {
  test("adds the key ID to an open revoke confirmation when a refresh brings a colliding key", async () => {
    const organizationId = MOCK_IDS.acme;
    // Every created key gets the same display prefix, so same-named keys collide.
    const mock = createMockTransport({
      createCredentialSecret: () => "sandrun_collide0000000000000000",
    });
    const revoked: string[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        if (method.name === "RevokeApiKey") {
          revoked.push((args[3] as { apiKeyId: string }).apiKeyId);
        }
        return mock.unary(method, ...args);
      },
    };
    const apiKeys = createClient(ApiKeyService, transport);
    const original = (
      await apiKeys.createApiKey({ organizationId, name: "twin-key" })
    ).apiKey!;
    const queryClient = renderConsole(`/orgs/${organizationId}/api-keys`, {
      transport,
    });

    await click(
      await screen.findByRole("button", {
        name: "Revoke twin-key (sandrun_coll…)",
      }),
    );
    const unique = await screen.findByRole("alertdialog", {
      name: "Revoke twin-key (sandrun_coll…)?",
    });
    expect(unique.textContent).not.toContain("Key ID");

    // A refresh now returns a second key with the same name and prefix.
    const colliding = (
      await apiKeys.createApiKey({ organizationId, name: "twin-key" })
    ).apiKey!;
    expect(colliding.apiKeyId).not.toBe(original.apiKeyId);
    await act(async () => {
      await queryClient.invalidateQueries();
    });

    const named = await screen.findByRole("alertdialog", {
      name: `Revoke twin-key (sandrun_coll… · Key ID: ${original.apiKeyId})?`,
    });
    await click(within(named).getByRole("button", { name: "Revoke key" }));
    await waitFor(() => expect(revoked).toEqual([original.apiKeyId]));
  });

  test.each([true, false])(
    "refreshes a pending, uncached first page only after a successful create: %s",
    async (succeeds) => {
      const mock = createMockTransport();
      const apiKeys = createClient(ApiKeyService, mock);
      const requests: ListApiKeysRequest[] = [];
      let releaseFirstPage!: () => void;
      const firstPage = new Promise<void>((resolve) => {
        releaseFirstPage = resolve;
      });
      let deliverFirstPage!: () => void;
      const firstPageDelivered = new Promise<void>((resolve) => {
        deliverFirstPage = resolve;
      });
      const fixture = createRouterTransport((router) => {
        router.service(ApiKeyService, {
          async listApiKeys(req, { signal }) {
            requests.push(req);
            if (requests.length === 1) {
              await firstPage;
              deliverFirstPage();
              return { apiKeys: [], nextPageToken: "" };
            }
            return apiKeys.listApiKeys(req, { signal });
          },
          createApiKey(req, { signal }) {
            if (!succeeds) {
              throw new ConnectError(
                "Key creation failed",
                Code.InvalidArgument,
              );
            }
            return apiKeys.createApiKey(req, { signal });
          },
        });
      });
      const transport: Transport = {
        ...mock,
        unary(method, ...args) {
          return (method.parent === ApiKeyService ? fixture : mock).unary(
            method,
            ...args,
          );
        },
      };
      const organizationId = MOCK_IDS.acme;
      renderConsole(`/orgs/${organizationId}/api-keys`, { transport });
      const request = expect.objectContaining({
        organizationId,
        pageSize: PAGE_SIZE,
        pageToken: "",
      });
      await waitFor(() => expect(requests).toEqual([request]));

      await click(screen.getByRole("button", { name: "Create API key" }));
      await type(screen.getByRole("textbox", { name: "Name" }), "deploy-bot");
      await click(screen.getByRole("button", { name: "Create key" }));

      const result = { name: "Your new personal API key" };
      if (succeeds) {
        expect(await screen.findByRole("dialog", result)).toBeTruthy();
        await waitFor(() => expect(requests).toEqual([request, request]));
        await click(screen.getByRole("button", { name: "Done" }));
        expect(await screen.findByText("deploy-bot · Active")).toBeTruthy();
      } else {
        const form = screen.getByRole("dialog", {
          name: "Create a personal API key",
        });
        expect(await within(form).findByRole("alert")).toHaveProperty(
          "textContent",
          "Key creation failed",
        );
        expect(
          within(form).getByRole<HTMLButtonElement>("button", {
            name: "Create key",
          }).disabled,
        ).toBe(false);
      }

      await act(async () => {
        releaseFirstPage();
        await firstPageDelivered;
      });
      expect(screen.queryByRole("dialog", result)).toBeNull();
      if (succeeds) {
        const row = screen.getByText("deploy-bot · Active").closest("li")!;
        expect(
          within(row).getByRole("button", { name: /^Revoke deploy-bot \(/ }),
        ).toBeTruthy();
        expect(requests).toEqual([request, request]);
      } else {
        expect(await screen.findByText("No personal API keys")).toBeTruthy();
        expect(requests).toEqual([request]);
      }
    },
  );

  test("shows the keys after the first page", async () => {
    const transport = createMockTransport();
    const apiKeys = createClient(ApiKeyService, transport);
    for (let i = 1; i <= PAGE_SIZE; i++) {
      await apiKeys.createApiKey({
        organizationId: MOCK_IDS.acme,
        name: `agent-${i}`,
      });
    }
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    await screen.findByText(/claude-on-laptop/);
    expect(screen.queryByText(new RegExp(`agent-${PAGE_SIZE} `))).toBeNull();
    await click(screen.getByRole("button", { name: "Show more" }));
    await settle(60);
    expect(
      await screen.findByText(new RegExp(`agent-${PAGE_SIZE} `)),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
  });
});

describe("organization switcher UUIDs", () => {
  const members = { name: "Members", level: 1 };
  const organization = { name: "Organization" };

  function openMembers(organizationId: string) {
    const path = `/orgs/${organizationId}/members`;
    renderConsole(path, { transport: createMockTransport() });
    return path;
  }

  test.each(Object.entries(ACME_UUID_SPELLINGS))(
    "selects Acme by name from the %s Members URL",
    async (_spelling, organizationId) => {
      const path = openMembers(organizationId);
      await screen.findByRole("heading", members);

      const switcher = await screen.findByRole("combobox", organization);
      await waitFor(() =>
        expect(switcher.textContent).toContain("Acme Robotics"),
      );
      await click(switcher);
      const acme = await screen.findByRole("option", {
        name: "Acme Robotics",
        selected: true,
      });
      expect(acme).toBeTruthy();
      expect(window.location.pathname).toBe(path);
    },
  );

  test("keeps Members active when switching from a mixed-case URL", async () => {
    openMembers(ACME_UUID_SPELLINGS.mixed);
    await screen.findByRole("heading", members);
    await click(await screen.findByRole("combobox", organization));
    await click(await screen.findByRole("option", { name: "Northwind Labs" }));

    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.northwind}/members`,
    );
    await screen.findByRole("heading", members);
    expect(
      (await screen.findByRole("combobox", organization)).textContent,
    ).toContain("Northwind Labs");
  });
});

describe("failed query refreshes", () => {
  const keyPath = `/orgs/${MOCK_IDS.acme}/api-keys`;
  const refreshNotice = /The last refresh failed/;
  const seededKey = /claude-on-laptop/;

  function queryFixture(
    methodName: string,
    fixtureNextPage?: string,
    mock = createMockTransport(),
  ) {
    const pageTokens: string[] = [];
    let failure: Error | undefined;
    let failContinuationOnly = false;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name !== methodName) return mock.unary(method, ...args);
        const token = (args[3] as { pageToken?: string }).pageToken ?? "";
        pageTokens.push(token);
        if (failure !== undefined && (!failContinuationOnly || token !== "")) {
          throw failure;
        }
        const response = await mock.unary(method, ...args);
        if (fixtureNextPage !== undefined && token === "") {
          Object.assign(response.message, { nextPageToken: fixtureNextPage });
        }
        return response;
      },
    };
    return {
      underlyingTransport: mock,
      transport,
      pageTokens,
      fail(error: Error | undefined, continuationOnly = false) {
        failure = error;
        failContinuationOnly = continuationOnly;
      },
    };
  }

  describe("the organization switcher", () => {
    const path = `/orgs/${MOCK_IDS.acme}/requests`;
    const orgListKey = createConnectQueryKey({
      schema: OrganizationService.method.listOrganizations,
      cardinality: undefined,
    });
    const combobox = { name: "Organization" };
    const retry = { name: "Try again" };
    const signIn = { name: "Sign in with Delino" };

    async function refreshList(client: QueryClient) {
      await act(async () => {
        await client.refetchQueries({ queryKey: orgListKey });
      });
    }

    test("offers retry after a first-load error", async () => {
      const fixture = queryFixture("ListOrganizations");
      fixture.fail(new ConnectError("offline", Code.Internal));
      renderConsole(path, fixture);
      const topBar = within(screen.getByRole("banner"));

      expect((await topBar.findByRole("alert")).textContent).toContain(
        "Something went wrong. Try again.",
      );
      expect(topBar.queryByRole("combobox", combobox)).toBeNull();
      expect(topBar.queryByText(refreshNotice)).toBeNull();
      await screen.findByRole("heading", { name: "Requests", level: 1 });

      fixture.fail(undefined);
      await click(topBar.getByRole("button", retry));
      expect(await topBar.findByRole("combobox", combobox)).toBeTruthy();
      expect(topBar.queryByRole("alert")).toBeNull();
    });

    test.each([
      [
        Code.NotFound,
        "This item was not found, or you no longer have access to it.",
        retry,
      ],
      [Code.PermissionDenied, "You do not have permission to do this.", retry],
      [Code.Unauthenticated, "Your session ended. Sign in again.", signIn],
    ] as const)(
      "closes the open switcher after %s",
      async (code, message, action) => {
        const fixture = queryFixture("ListOrganizations");
        const client = renderConsole(path, fixture);
        const topBar = within(screen.getByRole("banner"));
        await click(await topBar.findByRole("combobox", combobox));
        await screen.findByRole("option", { name: "Northwind Labs" });

        fixture.fail(new ConnectError("list unavailable", code));
        await refreshList(client);

        expect(await topBar.findByText(message)).toBeTruthy();
        expect(topBar.getByRole("button", action)).toBeTruthy();
        expect(topBar.queryByText(refreshNotice)).toBeNull();
        expect(topBar.queryByRole("combobox", combobox)).toBeNull();
        expect(screen.queryAllByRole("option")).toHaveLength(0);
        expect(topBar.getByRole("link", { name: "SandRun" })).toBeTruthy();
        expect(
          topBar.getByRole("link", { name: "Account settings" }),
        ).toBeTruthy();
        expect(topBar.getByRole("button", { name: "Sign out" })).toBeTruthy();
        expect(
          screen.getByRole("heading", { name: "Requests", level: 1 }),
        ).toBeTruthy();
        expect(window.location.pathname).toBe(path);
      },
    );

    test("keeps open options after a transient error and updates them after retry", async () => {
      const fixture = queryFixture("ListOrganizations");
      const client = renderConsole(path, fixture);
      const topBar = within(screen.getByRole("banner"));
      const selector = await topBar.findByRole("combobox", combobox);
      await click(selector);
      const northwind = await screen.findByRole("option", {
        name: "Northwind Labs",
      });

      fixture.fail(new ConnectError("offline", Code.Internal));
      await refreshList(client);

      expect(await topBar.findByText(refreshNotice)).toBeTruthy();
      expect(topBar.getByRole("combobox", combobox)).toBe(selector);
      expect(screen.getByRole("option", { name: "Northwind Labs" })).toBe(
        northwind,
      );

      const { organization } = await createClient(
        OrganizationService,
        fixture.underlyingTransport,
      ).createOrganization({ name: "Fabrikam" });
      fixture.fail(undefined);
      await click(topBar.getByRole("button", retry));
      await waitFor(() => expect(topBar.queryByText(refreshNotice)).toBeNull());
      if (selector.getAttribute("aria-expanded") !== "true")
        await click(selector);
      await click(await screen.findByRole("option", { name: "Fabrikam" }));

      expect(window.location.pathname).toBe(
        `/orgs/${organization!.organizationId}/requests`,
      );
      expect(
        await screen.findByRole("heading", { name: "Requests", level: 1 }),
      ).toBeTruthy();
    });
  });

  for (const [name, error] of [
    ["unavailable", new ConnectError("offline", Code.Unavailable)],
    ["network error", new TypeError("Failed to fetch")],
    ["internal", new ConnectError("internal", Code.Internal)],
    ["deadline", new ConnectError("deadline", Code.DeadlineExceeded)],
  ] as const) {
    test(`keeps the layout and typed form value after an organization refresh fails with ${name}`, async () => {
      const fixture = queryFixture("GetOrganization");
      const client = renderConsole(keyPath, fixture);
      await screen.findByText(seededKey);
      const nav = screen.getByRole("navigation", { name: "Organization" });
      await click(screen.getByRole("button", { name: "Create API key" }));
      const dialog = screen.getByRole("dialog");
      const input = within(dialog).getByRole<HTMLInputElement>("textbox", {
        name: "Name",
      });
      await type(input, "deploy-bot");

      fixture.fail(error);
      await refetch(client);

      const notice = await screen.findByText(refreshNotice);
      expect(nav.isConnected).toBe(true);
      expect(screen.getByText(seededKey)).toBeTruthy();
      expect(screen.getByRole("dialog")).toBe(dialog);
      expect(within(dialog).getByRole("textbox", { name: "Name" })).toBe(input);
      expect(input.value).toBe("deploy-bot");

      fixture.fail(undefined);
      await click(
        within(notice.closest('[role="alert"]') as HTMLElement).getByRole(
          "button",
          {
            name: "Try again",
            hidden: true,
          },
        ),
      );
      expect(screen.queryByText(refreshNotice)).toBeNull();
      expect(input.value).toBe("deploy-bot");
    });
  }

  test("keeps the one-time secret dialog after an organization refresh fails", async () => {
    const fixture = queryFixture("GetOrganization");
    const client = renderConsole(keyPath, fixture);
    await screen.findByText(seededKey);
    await click(screen.getByRole("button", { name: "Create API key" }));
    await type(screen.getByRole("textbox", { name: "Name" }), "deploy-bot");
    await click(screen.getByRole("button", { name: "Create key" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Your new personal API key",
    });
    const secret = dialog.querySelector("code");
    expect(secret?.textContent).toMatch(/^sandrun_/);

    fixture.fail(new ConnectError("refresh failed", Code.Internal));
    await refetch(client);

    await screen.findByText(refreshNotice);
    expect(
      screen.getByRole("dialog", { name: "Your new personal API key" }),
    ).toBe(dialog);
    expect(dialog.querySelector("code")).toBe(secret);
  });

  for (const [code, message] of [
    [
      Code.NotFound,
      "This item was not found, or you no longer have access to it.",
    ],
    [Code.PermissionDenied, "You do not have permission to do this."],
    [Code.Unauthenticated, "Your session ended. Sign in again."],
  ] as const) {
    test(`shows a full organization error for ${Code[code]} after loading`, async () => {
      const fixture = queryFixture("GetOrganization");
      const client = renderConsole(keyPath, fixture);
      await screen.findByText(seededKey);

      fixture.fail(new ConnectError("organization unavailable", code));
      await refetch(client);

      expect(await screen.findByText(message)).toBeTruthy();
      if (code === Code.Unauthenticated) {
        expect(
          screen.getByRole("button", { name: "Sign in with Delino" }),
        ).toBeTruthy();
        expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      } else {
        expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      }
      expect(
        screen.queryByRole("navigation", { name: "Organization" }),
      ).toBeNull();
      expect(screen.queryByText(seededKey)).toBeNull();
      expect(screen.queryByText(refreshNotice)).toBeNull();
    });
  }

  for (const method of ["GetOrganization", "ListApiKeys"]) {
    test(`shows a full error when the first ${method} request fails`, async () => {
      const fixture = queryFixture(method);
      fixture.fail(new ConnectError("offline", Code.Unavailable));
      renderConsole(keyPath, fixture);

      expect(
        await screen.findByText(/SandRun is not available right now/),
      ).toBeTruthy();
      expect(screen.queryByText(refreshNotice)).toBeNull();
      expect(screen.queryByText(seededKey)).toBeNull();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
    });
  }

  for (const [path, method, loadedText] of [
    ["/", "ListOrganizations", "Acme Robotics"],
    [`/orgs/${MOCK_IDS.acme}`, "GetCapacity", "build-box"],
    [
      `/orgs/${MOCK_IDS.acme}/profiles`,
      "ListRunnerProfiles",
      "sandrun-linux-build",
    ],
    [`/orgs/${MOCK_IDS.acme}/members`, "ListMembers", "Ada Park"],
    [
      `/orgs/${MOCK_IDS.acme}/members`,
      "ListInvitations",
      "No pending invitations",
    ],
    [
      `/orgs/${MOCK_IDS.acme}/integrations`,
      "GetOwnSandLink",
      "Manage devices in the OwnSand console",
    ],
    [
      `/orgs/${MOCK_IDS.acme}/integrations`,
      "ListGitHubInstallations",
      "acme-robotics · Active",
    ],
    [
      `/orgs/${MOCK_IDS.acme}/integrations`,
      "ListAgentIntegrations",
      "codex-prod · OpenAI Codex",
    ],
  ] as const) {
    test(`keeps ${method} content after a transient error and replaces it after a terminal error`, async () => {
      const fixture = queryFixture(method);
      const client = renderConsole(path, fixture);
      const content = await screen.findByText(loadedText);

      fixture.fail(new ConnectError("offline", Code.Internal));
      await refetch(client);

      await screen.findByText(refreshNotice);
      expect(screen.getByText(loadedText)).toBe(content);

      fixture.fail(new ConnectError("access revoked", Code.PermissionDenied));
      await refetch(client);

      await screen.findByText(/You do not have permission to do this\.$/);
      expect(screen.queryByText(loadedText)).toBeNull();
      expect(screen.queryByText(refreshNotice)).toBeNull();
    });
  }

  describe("runner profiles on work pages", () => {
    const orgPath = `/orgs/${MOCK_IDS.acme}`;
    const profileError = /^Could not load runner profiles\./;
    const profileShortId = "0193b000…00b1";
    const profilesKey = createConnectQueryKey({
      schema: RunnerProfileService.method.listRunnerProfiles,
      cardinality: undefined,
    });

    function profileFixture() {
      const mock = createMockTransport();
      const listFilters: string[] = [];
      let failure: ConnectError | undefined;
      let linuxProfileName: string | undefined = "linux-build";
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (method.name === "ListRequests" || method.name === "ListRunners") {
            listFilters.push(
              (args[3] as ListRequestsRequest | ListRunnersRequest)
                .runnerProfileId,
            );
          }
          if (method.name !== "ListRunnerProfiles") {
            return mock.unary(method, ...args);
          }
          if (failure) throw failure;

          const response = await mock.unary(method, ...args);
          const message = response.message as ListRunnerProfilesResponse;
          message.profiles = message.profiles.flatMap((profile) => {
            if (profile.runnerProfileId !== MOCK_IDS.linuxProfile)
              return [profile];
            return linuxProfileName === undefined
              ? []
              : [{ ...profile, name: linuxProfileName }];
          });
          return response;
        },
      };
      return {
        transport,
        listFilters,
        fail(error: ConnectError) {
          failure = error;
        },
        recover(name: string | undefined) {
          failure = undefined;
          linuxProfileName = name;
        },
      };
    }

    async function refreshProfiles(client: QueryClient) {
      await act(async () => {
        await client.refetchQueries({ queryKey: profilesKey });
      });
    }

    function profileFilter() {
      return screen.getByRole<HTMLButtonElement>("combobox", {
        name: "Runner profile",
      });
    }

    async function chooseProfile(name: string) {
      await click(profileFilter());
      await click(await screen.findByRole("option", { name }));
    }

    for (const { path, tableName, hasFilter } of [
      { path: orgPath, tableName: "Waiting requests", hasFilter: false },
      { path: `${orgPath}/requests`, tableName: "Requests", hasFilter: true },
      { path: `${orgPath}/runners`, tableName: "Runners", hasFilter: true },
    ]) {
      async function workTable() {
        return screen.findByRole("table", { name: tableName });
      }

      test(`${tableName} keeps cached profiles on a transient refresh failure`, async () => {
        const fixture = profileFixture();
        const client = renderConsole(path, fixture);
        await waitFor(async () =>
          expect(
            within(await workTable()).getAllByText("linux-build").length,
          ).toBeGreaterThan(0),
        );
        if (hasFilter) await chooseProfile("linux-build");
        const table = await workTable();

        fixture.fail(new ConnectError("offline", Code.Internal));
        await refreshProfiles(client);

        await screen.findByText(refreshNotice);
        expect(screen.queryByText(profileError)).toBeNull();
        expect(await workTable()).toBe(table);
        expect(
          within(table).getAllByText("linux-build").length,
        ).toBeGreaterThan(0);
        if (hasFilter) {
          expect(profileFilter().disabled).toBe(false);
          expect(profileFilter().textContent).toBe("linux-build");
          expect(fixture.listFilters.at(-1)).toBe(MOCK_IDS.linuxProfile);
          await chooseProfile("All profiles");
          expect(fixture.listFilters.at(-1)).toBe("");
          await chooseProfile("linux-build");
          expect(fixture.listFilters.at(-1)).toBe(MOCK_IDS.linuxProfile);
        }

        fixture.recover("linux-build-renamed");
        await click(screen.getByRole("button", { name: "Try again" }));
        await waitFor(() =>
          expect(
            within(table).getAllByText("linux-build-renamed").length,
          ).toBeGreaterThan(0),
        );
        expect(screen.queryByText(refreshNotice)).toBeNull();
        if (hasFilter) {
          expect(profileFilter().textContent).toBe("linux-build-renamed");
          expect(fixture.listFilters.at(-1)).toBe(MOCK_IDS.linuxProfile);
        }
      });

      for (const code of [
        Code.NotFound,
        Code.PermissionDenied,
        Code.Unauthenticated,
      ]) {
        test(`${tableName} falls back to IDs on ${Code[code]}`, async () => {
          const fixture = profileFixture();
          const client = renderConsole(path, fixture);
          await waitFor(async () =>
            expect(
              within(await workTable()).getAllByText("linux-build").length,
            ).toBeGreaterThan(0),
          );
          if (hasFilter) {
            await chooseProfile("linux-build");
            expect(fixture.listFilters.at(-1)).toBe(MOCK_IDS.linuxProfile);
          }

          fixture.fail(new ConnectError("profile list unavailable", code));
          await refreshProfiles(client);

          expect(screen.queryByText(refreshNotice)).toBeNull();
          const table = await workTable();
          expect(within(table).queryByText("linux-build")).toBeNull();
          expect(
            within(table).getAllByText(profileShortId).length,
          ).toBeGreaterThan(0);
          if (hasFilter) {
            expect(profileFilter().disabled).toBe(true);
            expect(profileFilter().textContent).toBe("All profiles");
            expect(fixture.listFilters.at(-1)).toBe("");
          }
          if (code === Code.Unauthenticated) {
            expect(
              screen.getByText("Your session ended. Sign in again."),
            ).toBeTruthy();
            expect(
              screen.getByRole("button", { name: "Sign in with Delino" }),
            ).toBeTruthy();
            expect(
              screen.queryByRole("button", { name: "Try again" }),
            ).toBeNull();
            return;
          }

          await screen.findByText(profileError);
          // The two retryable failures exercise recovery with and without the
          // previously selected profile.
          const recoveredName =
            code === Code.NotFound ? "linux-build-renamed" : undefined;
          const previousListCalls = fixture.listFilters.length;
          fixture.recover(recoveredName);
          await click(screen.getByRole("button", { name: "Try again" }));
          await waitFor(() =>
            expect(screen.queryByText(profileError)).toBeNull(),
          );
          if (hasFilter) {
            expect(profileFilter().disabled).toBe(false);
            expect(profileFilter().textContent).toBe(
              recoveredName ?? "All profiles",
            );
            if (recoveredName === undefined) {
              expect(fixture.listFilters).toHaveLength(previousListCalls);
            } else {
              expect(fixture.listFilters.at(-1)).toBe(MOCK_IDS.linuxProfile);
            }
          }
          const recoveredTable = await workTable();
          expect(
            within(recoveredTable).getAllByText(recoveredName ?? profileShortId)
              .length,
          ).toBeGreaterThan(0);
        });
      }

      test(`${tableName} keeps work visible when the initial profile load fails`, async () => {
        const fixture = profileFixture();
        fixture.fail(new ConnectError("offline", Code.Internal));
        renderConsole(path, fixture);

        await screen.findByText(profileError);
        const table = await workTable();
        expect(
          within(table).getAllByText(profileShortId).length,
        ).toBeGreaterThan(0);
        expect(screen.queryByText(refreshNotice)).toBeNull();
        if (hasFilter) {
          expect(profileFilter().disabled).toBe(true);
          expect(profileFilter().textContent).toBe("All profiles");
          expect(fixture.listFilters).toEqual([""]);
        }

        fixture.recover("linux-build");
        await click(screen.getByRole("button", { name: "Try again" }));
        await waitFor(() =>
          expect(
            within(table).getAllByText("linux-build").length,
          ).toBeGreaterThan(0),
        );
        expect(screen.queryByText(profileError)).toBeNull();
        if (hasFilter) expect(profileFilter().disabled).toBe(false);
      });
    }
  });

  describe("the runner group picker", () => {
    const selectedGroup = "sandrun-private · selected";
    const defaultGroup = "Default (default) · all";
    const prompt = "Choose a runner group";

    async function openGroupDialog(transport: Transport) {
      const client = renderConsole(`/orgs/${MOCK_IDS.acme}/integrations`, {
        transport,
      });
      const installation = within(
        await screen.findByRole("list", { name: "GitHub installations" }),
      ).getAllByRole("listitem")[0]!;
      await click(
        within(installation).getByRole("button", {
          name: "Change runner group",
        }),
      );
      const dialog = screen.getByRole("dialog");
      return {
        client,
        dialog,
        save: within(dialog).getByRole("button", { name: "Save" }),
        form: dialog.querySelector("form")!,
        findGroup: () =>
          within(dialog).findByRole("combobox", { name: "Runner group" }),
      };
    }

    async function choose(group: HTMLElement, name: string) {
      await click(group);
      await click(await screen.findByRole("option", { name }));
    }

    test("requires a new choice after a successful refresh removes the selected group", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      const { client, dialog, save, form, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      const group = await findGroup();
      await choose(group, selectedGroup);

      fixture.setGroups([1n]);
      await refetch(client);

      await waitFor(() => expect(group.textContent).toBe(prompt));
      expect((save as HTMLButtonElement).disabled).toBe(true);
      await click(group);
      expect(screen.queryByRole("option", { name: selectedGroup })).toBeNull();
      await act(async () => {
        fireEvent.submit(form);
      });
      expect(fixture.updates).toHaveLength(0);

      fixture.setGroups();
      await refetch(client);
      await screen.findByRole("option", { name: selectedGroup });
      expect(group.textContent).toBe(prompt);
      expect((save as HTMLButtonElement).disabled).toBe(true);

      await click(screen.getByRole("option", { name: defaultGroup }));
      await click(save);
      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(fixture.updates).toEqual([
        expect.objectContaining({
          organizationId: MOCK_IDS.acme,
          installationId: MOCK_IDS.installation,
          githubRunnerGroupId: 1n,
        }),
      ]);
    });

    test("rejects a submit that races a cached list without the selected group", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      const { client, save, form, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      const group = await findGroup();
      await choose(group, selectedGroup);
      expect((save as HTMLButtonElement).disabled).toBe(false);

      const queryKey = createConnectQueryKey({
        schema: GitHubService.method.listGitHubRunnerGroups,
        input: {
          organizationId: MOCK_IDS.acme,
          installationId: MOCK_IDS.installation,
        },
        transport: fixture.transport,
        cardinality: "finite",
      });
      // The act callback is synchronous, so React cannot commit the cache
      // change before the submit handler runs: the dialog still renders the
      // former list while the query cache already holds the new one.
      await act(async () => {
        client.setQueryData(queryKey, (former) => {
          if (former === undefined) throw new Error("group list not cached");
          return {
            ...former,
            runnerGroups: former.runnerGroups.filter(
              (g) => g.githubRunnerGroupId === 1n,
            ),
          };
        });
        fireEvent.submit(form);
      });
      await settle();

      expect(fixture.updates).toHaveLength(0);
      await waitFor(() => expect(group.textContent).toBe(prompt));
      expect((save as HTMLButtonElement).disabled).toBe(true);
    });

    for (const [scenario, ids] of [
      ["the saved group is absent", [1n]],
      ["the list is empty", []],
    ] as const) {
      test(`blocks submission when ${scenario} on first load`, async () => {
        const mock = createMockTransport();
        await createClient(GitHubService, mock).updateGitHubInstallation({
          organizationId: MOCK_IDS.acme,
          installationId: MOCK_IDS.installation,
          githubRunnerGroupId: 7n,
        });
        const fixture = runnerGroupFixture(mock);
        fixture.setGroups(ids);
        const { save, form, findGroup } = await openGroupDialog(
          fixture.transport,
        );

        expect((await findGroup()).textContent).toBe(prompt);
        expect((save as HTMLButtonElement).disabled).toBe(true);
        await act(async () => {
          fireEvent.submit(form);
        });
        expect(fixture.updates).toHaveLength(0);
      });
    }

    test("keeps a current selection through a transient failure and a successful retry", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      const { client, dialog, save, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      const group = await findGroup();
      expect(group.textContent).toBe(defaultGroup);
      await choose(group, selectedGroup);

      fixture.fail(Code.Internal);
      await refetch(client);

      await within(dialog).findByText(refreshNotice);
      expect(await findGroup()).toBe(group);
      expect(group.textContent).toBe(selectedGroup);
      expect((save as HTMLButtonElement).disabled).toBe(false);

      fixture.fail();
      await click(within(dialog).getByRole("button", { name: "Try again" }));
      expect(screen.getByRole("dialog")).toBe(dialog);
      expect(within(dialog).queryByText(refreshNotice)).toBeNull();
      expect(group.textContent).toBe(selectedGroup);
      await click(save);
      await waitFor(() => expect(dialog.isConnected).toBe(false));
      expect(fixture.updates).toEqual([
        expect.objectContaining({ githubRunnerGroupId: 7n }),
      ]);
    });

    test("blocks submission when a terminal refresh error hides a cached list", async () => {
      const fixture = runnerGroupFixture(createMockTransport());
      const { client, dialog, save, form, findGroup } = await openGroupDialog(
        fixture.transport,
      );
      await findGroup();

      fixture.fail(Code.PermissionDenied);
      await refetch(client);

      await within(dialog).findByRole("alert");
      expect(within(dialog).queryByRole("combobox")).toBeNull();
      expect((save as HTMLButtonElement).disabled).toBe(true);
      await act(async () => {
        fireEvent.submit(form);
      });
      expect(fixture.updates).toHaveLength(0);
    });
  });

  test.each([
    ["requests", "ListRequests", "Requests", "Loading requests"],
    ["runners", "ListRunners", "Runners", "Loading runners"],
    ["dev-sessions", "ListDevSessions", "Dev sessions", "Loading dev sessions"],
  ])(
    "omits the %s table region while loading and after an initial error",
    async (route, methodName, name, loading) => {
      const fixture = queryFixture(methodName);
      fixture.fail(new ConnectError("offline", Code.Internal));
      let releaseFirstPage!: () => void;
      const firstPage = new Promise<void>((resolve) => {
        releaseFirstPage = resolve;
      });
      const transport: Transport = {
        ...fixture.transport,
        async unary(method, ...args) {
          if (method.name === methodName) await firstPage;
          return fixture.transport.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/${route}`, { transport });
      const region = { name: `${name} table` };

      await screen.findByRole("status", { name: loading });
      expect(screen.queryByRole("region", region)).toBeNull();
      expect(document.querySelector('.table-wrap[tabindex="0"]')).toBeNull();

      await act(async () => releaseFirstPage());
      await screen.findByText("Something went wrong. Try again.");
      expect(screen.queryByRole("region", region)).toBeNull();
      expect(document.querySelector('.table-wrap[tabindex="0"]')).toBeNull();
    },
  );

  const infiniteLists = [
    ["api-keys", "ListApiKeys", "list", "Personal API keys"],
    ["audit", "ListAuditEvents", "table", "Audit events"],
    ["requests", "ListRequests", "table", "Requests"],
    ["runners", "ListRunners", "table", "Runners"],
    ["dev-sessions", "ListDevSessions", "table", "Dev sessions"],
  ] as const;

  for (const [route, method, role, name] of infiniteLists) {
    test(`keeps ${route} loaded when a background refresh fails`, async () => {
      const fixture = queryFixture(method);
      const client = renderConsole(`/orgs/${MOCK_IDS.acme}/${route}`, fixture);
      const list = await screen.findByRole(role, { name });

      fixture.fail(new ConnectError("offline", Code.Internal));
      await refetch(client);

      await screen.findByText(refreshNotice);
      expect(screen.getByRole(role, { name })).toBe(list);
      fixture.fail(undefined);
      await click(screen.getByRole("button", { name: "Try again" }));
      expect(screen.queryByText(refreshNotice)).toBeNull();
      expect(screen.getByRole(role, { name })).toBe(list);
    });

    test(`retries the failed ${route} continuation with its original page token`, async () => {
      const mock = createMockTransport();
      let nextPage = "50";
      if (route === "audit") {
        const { events } = await createClient(
          AuditService,
          mock,
        ).listAuditEvents({ organizationId: MOCK_IDS.acme });
        nextPage = events.at(-1)!.auditEventId;
      } else if (route === "requests" || route === "runners") {
        const work = createClient(WorkService, mock);
        const firstPage = { organizationId: MOCK_IDS.acme, pageSize: 1 };
        const response =
          route === "requests"
            ? await work.listRequests(firstPage)
            : await work.listRunners(firstPage);
        nextPage = response.nextPageToken;
      } else if (route === "dev-sessions") {
        // Dev session tokens are the last returned session ID, not an offset.
        const response = await createClient(
          DevSessionService,
          mock,
        ).listDevSessions({
          organizationId: MOCK_IDS.acme,
          pageSize: 1,
        });
        nextPage = response.nextPageToken;
      }
      expect(nextPage).not.toBe("");
      const fixture = queryFixture(method, nextPage, mock);
      renderConsole(`/orgs/${MOCK_IDS.acme}/${route}`, fixture);
      const list = await screen.findByRole(role, { name });

      fixture.fail(
        new ConnectError("continuation failed", Code.Internal),
        true,
      );
      await click(screen.getByRole("button", { name: "Show more" }));
      expect(
        await screen.findByText("Something went wrong. Try again."),
      ).toBeTruthy();
      expect(screen.queryByText(refreshNotice)).toBeNull();
      expect(screen.getByRole(role, { name })).toBe(list);

      fixture.fail(undefined);
      await click(screen.getByRole("button", { name: "Try again" }));
      expect(fixture.pageTokens).toEqual(["", nextPage, nextPage]);
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      expect(screen.getByRole(role, { name })).toBe(list);
    });
  }

  test("replaces an infinite list after a terminal continuation error", async () => {
    const fixture = queryFixture("ListApiKeys", "50");
    renderConsole(keyPath, fixture);
    await screen.findByText(seededKey);

    fixture.fail(
      new ConnectError("access revoked", Code.PermissionDenied),
      true,
    );
    await click(screen.getByRole("button", { name: "Show more" }));

    expect(
      await screen.findByText("You do not have permission to do this."),
    ).toBeTruthy();
    expect(screen.queryByText(seededKey)).toBeNull();
    expect(screen.queryByText(refreshNotice)).toBeNull();
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    fixture.fail(undefined);
    await click(screen.getByRole("button", { name: "Try again" }));
    expect(fixture.pageTokens).toEqual(["", "50", ""]);
    expect(await screen.findByText(seededKey)).toBeTruthy();
  });

  test("restarts the audit list from the first page after an invalid page token", async () => {
    const mock = createMockTransport();
    const { events } = await createClient(AuditService, mock).listAuditEvents({
      organizationId: MOCK_IDS.acme,
    });
    const nextPage = events.at(-1)!.auditEventId;
    const fixture = queryFixture("ListAuditEvents", nextPage, mock);
    renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, fixture);
    const table = await screen.findByRole("table", { name: "Audit events" });

    fixture.fail(
      new ConnectError("invalid page token", Code.InvalidArgument),
      true,
    );
    await click(screen.getByRole("button", { name: "Show more" }));

    await screen.findByRole("button", { name: "Start over" });
    // The same token can never succeed, so no plain retry is offered.
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(screen.getByRole("table", { name: "Audit events" })).toBe(table);

    fixture.fail(undefined);
    await click(screen.getByRole("button", { name: "Start over" }));

    expect(fixture.pageTokens).toEqual(["", nextPage, ""]);
    expect(screen.queryByRole("button", { name: "Start over" })).toBeNull();
    await click(await screen.findByRole("button", { name: "Show more" }));
    expect(fixture.pageTokens).toEqual(["", nextPage, "", nextPage]);
  });

  test("keeps Start over after an invalid page token on focus, remount and reconnect", async () => {
    const mock = createMockTransport();
    const { events } = await createClient(AuditService, mock).listAuditEvents({
      organizationId: MOCK_IDS.acme,
    });
    const nextPage = events.at(-1)!.auditEventId;
    const fixture = queryFixture("ListAuditEvents", nextPage, mock);
    const audit = `/orgs/${MOCK_IDS.acme}/audit`;
    const queryClient = renderConsole(audit, fixture);
    const table = await screen.findByRole("table", { name: "Audit events" });
    fixture.fail(
      new ConnectError("invalid page token", Code.InvalidArgument),
      true,
    );
    await click(screen.getByRole("button", { name: "Show more" }));
    await screen.findByRole("button", { name: "Start over" });
    const rowCount = within(table).getAllByRole("row").length;
    expect(fixture.pageTokens).toEqual(["", nextPage]);

    // Focus and reconnect would refresh page one and clear the failure.
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await act(async () => {
      onlineManager.setOnline(false);
      onlineManager.setOnline(true);
    });
    await settle();
    // Leaving and returning mounts the audit list again.
    await act(async () => {
      window.history.pushState(null, "", `/orgs/${MOCK_IDS.acme}/members`);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await screen.findByRole("list", { name: "Members" });
    await act(async () => {
      window.history.pushState(null, "", audit);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await screen.findByRole("table", { name: "Audit events" });
    await settle();

    expect(fixture.pageTokens).toEqual(["", nextPage]);
    expect(screen.getByRole("button", { name: "Start over" })).toBeTruthy();
    expect(
      within(screen.getByRole("table", { name: "Audit events" })).getAllByRole(
        "row",
      ),
    ).toHaveLength(rowCount);

    fixture.fail(undefined);
    await click(screen.getByRole("button", { name: "Start over" }));
    expect(fixture.pageTokens).toEqual(["", nextPage, ""]);
    expect(screen.queryByRole("button", { name: "Start over" })).toBeNull();
    expect(queryClient.isFetching()).toBe(0);
  });

  test("refreshes a stale successful audit list when the tab regains focus", async () => {
    const fixture = queryFixture("ListAuditEvents", "50");
    renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, fixture);
    await screen.findByRole("table", { name: "Audit events" });
    expect(fixture.pageTokens).toEqual([""]);

    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await settle();

    expect(fixture.pageTokens).toEqual(["", ""]);
  });
});

describe("confirmation dialog requests", () => {
  const seededKey = "claude-on-laptop";
  const failure = new ConnectError(
    "Revocation failed",
    Code.FailedPrecondition,
  );

  async function openRevoke(name = seededKey) {
    const row = (await screen.findByText(new RegExp(`^${name} ·`))).closest(
      "li",
    )!;
    const prefix = within(row).getByText(/^sandrun_.*…$/).textContent;
    const action = `Revoke ${name} (${prefix})`;
    await click(within(row).getByRole("button", { name: action }));
    return screen.findByRole("alertdialog", { name: `${action}?` });
  }

  function confirmButton(dialog: HTMLElement) {
    return within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Revoke key",
    });
  }

  test("sends one request for two presses and disables confirmation until success", async () => {
    const { transport, calls } = gatedTransport("RevokeApiKey");
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    const button = confirmButton(await openRevoke());
    await act(async () => {
      fireEvent.click(button);
      fireEvent.click(button);
    });
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(button.disabled).toBe(true);

    await act(async () => calls[0].settle());
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(calls).toHaveLength(1);
  });

  test("shows a current failure and lets the user retry", async () => {
    const { transport, calls } = gatedTransport("RevokeApiKey");
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    const dialog = await openRevoke();
    const button = confirmButton(dialog);
    await click(button);

    await act(async () => calls[0].settle(failure));
    expect(await within(dialog).findByText("Revocation failed")).toBeTruthy();
    expect(button.disabled).toBe(false);

    await click(button);
    expect(calls).toHaveLength(2);
    expect(button.disabled).toBe(true);
    expect(within(dialog).queryByText("Revocation failed")).toBeNull();
    await act(async () => calls[1].settle());
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  });

  test("a late success refreshes the key list and leaves the next confirmation open", async () => {
    const { transport, calls } = gatedTransport("RevokeApiKey");
    const { apiKey } = await createClient(
      ApiKeyService,
      transport,
    ).createApiKey({
      organizationId: MOCK_IDS.acme,
      name: "deploy-bot",
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    const first = await openRevoke();
    await click(confirmButton(first));
    await act(async () => fireEvent.keyDown(first, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    const second = await openRevoke("deploy-bot");

    await act(async () => calls[0].settle());
    expect(await screen.findByText(`${seededKey} · Revoked`)).toBeTruthy();
    expect(
      screen.getByRole("alertdialog", { name: /^Revoke deploy-bot \(/ }),
    ).toBe(second);
    expect(confirmButton(second).disabled).toBe(false);
    await click(confirmButton(second));
    expect(calls.map(({ input }) => input)).toEqual([
      expect.objectContaining({ apiKeyId: MOCK_IDS.apiKey }),
      expect.objectContaining({ apiKeyId: apiKey!.apiKeyId }),
    ]);
    await act(async () => calls[1].settle());
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  });

  test("a late failure stays hidden after Cancel and reopening the same target", async () => {
    const { transport, calls } = gatedTransport("RevokeApiKey");
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    const first = await openRevoke();
    await click(confirmButton(first));
    await click(within(first).getByRole("button", { name: "Cancel" }));
    const second = await openRevoke();

    await act(async () => calls[0].settle(failure));
    await settle();
    expect(within(second).queryByText("Revocation failed")).toBeNull();
    expect(confirmButton(second).disabled).toBe(false);
  });

  const organizationActions = [
    {
      organizationId: MOCK_IDS.northwind,
      path: `/orgs/${MOCK_IDS.northwind}/members`,
      label: "Leave organization",
      method: "RemoveMember",
      name: "Northwind Labs",
    },
    {
      organizationId: MOCK_IDS.acme,
      path: `/orgs/${MOCK_IDS.acme}/settings`,
      label: "Delete organization",
      method: "DeleteOrganization",
      name: "Acme Robotics",
    },
  ];

  async function submitOrganizationAction(label: string) {
    await click(await screen.findByRole("button", { name: label }));
    const dialog = await screen.findByRole("alertdialog");
    await click(within(dialog).getByRole("button", { name: label }));
    return dialog;
  }

  test.each(organizationActions)(
    "goes home before the list refresh finishes after $label",
    async ({ path, label, method, name }) => {
      const { transport, calls } = gatedTransport(method);
      let releaseList!: () => void;
      const listRefresh = new Promise<void>((resolve) => {
        releaseList = resolve;
      });
      const onListRefresh = rs.fn();
      let holdList = false;
      const heldTransport: Transport = {
        ...transport,
        async unary(method, ...args) {
          if (method.name === "ListOrganizations" && holdList) {
            onListRefresh();
            await listRefresh;
          }
          return transport.unary(method, ...args);
        },
      };
      const client = renderConsole(path, {
        transport: heldTransport,
        staleTime: Infinity,
      });
      const reset = rs.spyOn(client, "resetQueries");
      await screen.findByRole("combobox", { name: "Organization" });
      await submitOrganizationAction(label);

      try {
        holdList = true;
        await act(async () => calls[0].settle());
        await waitFor(() => expect(onListRefresh).toHaveBeenCalled());
        expect(window.location.pathname).toBe("/");
        if (method === "RemoveMember") expect(reset).toHaveBeenCalledTimes(3);
      } finally {
        await act(async () => releaseList());
      }

      const list = await screen.findByRole("list", {
        name: "Your organizations",
      });
      await waitFor(() =>
        expect(
          within(list).queryByRole("link", { name: new RegExp(name) }),
        ).toBeNull(),
      );
      expect(
        screen.queryByText(
          "This item was not found, or you no longer have access to it.",
        ),
      ).toBeNull();
    },
  );

  test.each(organizationActions)(
    "a dismissed $label confirmation refreshes the data without taking the user home",
    async ({ organizationId, path, label, method }) => {
      const { transport, calls } = gatedTransport(method);
      const listReads = rs.fn();
      const observedTransport: Transport = {
        ...transport,
        unary(method, ...args) {
          if (method.name === "ListOrganizations") listReads();
          return transport.unary(method, ...args);
        },
      };
      renderConsole(path, {
        transport: observedTransport,
        staleTime: Infinity,
      });
      await screen.findByRole("combobox", { name: "Organization" });
      const dialog = await submitOrganizationAction(label);
      await click(within(dialog).getByRole("button", { name: "Cancel" }));
      await click(screen.getByRole("link", { name: "Requests" }));
      const requestsPath = `/orgs/${organizationId}/requests`;
      const historyLength = window.history.length;
      expect(window.location.pathname).toBe(requestsPath);
      expect(listReads).toHaveBeenCalledTimes(1);

      await act(async () => calls[0].settle());
      await screen.findByText(
        "This item was not found, or you no longer have access to it.",
      );
      expect(listReads).toHaveBeenCalledTimes(2);
      expect(window.location.pathname).toBe(requestsPath);
      expect(window.history.length).toBe(historyLength);
    },
  );

  test.each(organizationActions)(
    "keeps the current route and shows the $label error in the dialog",
    async ({ path, label, method }) => {
      const { transport, calls } = gatedTransport(method);
      renderConsole(path, { transport });
      const dialog = await submitOrganizationAction(label);

      await act(async () =>
        calls[0].settle(
          new ConnectError(
            "Organization action failed",
            Code.FailedPrecondition,
          ),
        ),
      );
      expect(
        await within(dialog).findByText("Organization action failed"),
      ).toBeTruthy();
      expect(window.location.pathname).toBe(path);
    },
  );
});

describe("invitations", () => {
  function invitationFixture({
    failContinuation = false,
    beforeList,
    revokeError,
  }: {
    failContinuation?: boolean;
    beforeList?: (signal: AbortSignal) => Promise<void> | undefined;
    revokeError?: ConnectError;
  } = {}) {
    // The Members page shows invitations below the roster. These tests page
    // invitations, not members, and the full Acme roster renders 200 rows
    // with a role select each, which took more than 5 seconds on loaded CI
    // runners.
    const mock = createMockTransport({ fillAcmeRoster: false });
    const client = createClient(MemberService, mock);
    const listRequests: ListInvitationsRequest[] = [];
    const revokeRequests: RevokeInvitationRequest[] = [];
    const fixture = createRouterTransport((router) => {
      router.service(MemberService, {
        async listInvitations(req, { signal }) {
          listRequests.push(req);
          await beforeList?.(signal);
          if (failContinuation && req.pageToken !== "") {
            failContinuation = false;
            throw new ConnectError("Continuation failed", Code.Internal);
          }
          const page = await client.listInvitations(req, { signal });
          // The control plane returns a token at the end of every full page.
          if (page.invitations.length === req.pageSize && !page.nextPageToken) {
            page.nextPageToken = String(Number(req.pageToken) + req.pageSize);
          }
          return page;
        },
        revokeInvitation(req, { signal }) {
          revokeRequests.push(req);
          if (revokeError) throw revokeError;
          return client.revokeInvitation(req, { signal });
        },
      });
    });
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        const handler =
          method.name === "ListInvitations" ||
          method.name === "RevokeInvitation"
            ? fixture
            : mock;
        return handler.unary(method, ...args);
      },
    };
    return { client, listRequests, revokeRequests, transport };
  }

  test("lists and revokes a later-page invitation and refreshes after writes", async () => {
    const { client, listRequests, revokeRequests, transport } =
      invitationFixture();
    const organizationId = MOCK_IDS.globex;
    const invite = { organizationId, role: Role.MEMBER };
    const seeded = [];
    for (let i = 0; i <= MAX_PAGE_SIZE; i++) {
      seeded.push(await client.createInvitation(invite));
    }
    // The page token is the ID of the last invitation on a full page. Every
    // read has the same 200th invitation at that position.
    const pageCursor = seeded[MAX_PAGE_SIZE - 1].invitation!.invitationId;
    renderConsole(`/orgs/${organizationId}/members`, { transport });
    const list = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    expect(within(list).getAllByRole("listitem").length).toBe(201);
    expect(
      [...list.querySelectorAll("code")].map((code) => code.textContent),
    ).toEqual(seeded.map(({ invitation }) => `${invitation!.secretPrefix}…`));

    const revoke = within(list).getAllByRole("button", { name: "Revoke" });
    await click(revoke.at(-1)!);
    expect(revokeRequests).toEqual([
      expect.objectContaining({
        organizationId,
        invitationId: seeded.at(-1)!.invitation!.invitationId,
      }),
    ]);
    await waitFor(() =>
      expect(
        within(
          screen.getByRole("list", { name: "Pending invitations" }),
        ).getAllByRole("listitem"),
      ).toHaveLength(200),
    );

    await click(screen.getByRole("button", { name: "Invite someone" }));
    await click(screen.getByRole("button", { name: "Create link" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Your invitation link",
    });
    expect(dialog.querySelector("code")?.textContent).toContain(
      "/invitations/accept#secret=sri_",
    );
    await click(within(dialog).getByRole("button", { name: "Done" }));
    expect(
      screen.queryByRole("dialog", { name: "Your invitation link" }),
    ).toBeNull();
    expect(within(list).getAllByRole("listitem").length).toBe(201);
    expect(
      listRequests.map(({ organizationId, pageToken, pageSize }) => ({
        organizationId,
        pageToken,
        pageSize,
      })),
    ).toEqual(
      ["", pageCursor, "", pageCursor, "", pageCursor].map((pageToken) => ({
        organizationId,
        pageToken,
        pageSize: MAX_PAGE_SIZE,
      })),
    );
  });

  test("retries the complete list after a continuation error and stops at an empty terminal page", async () => {
    const { client, listRequests, transport } = invitationFixture({
      failContinuation: true,
    });
    const organizationId = MOCK_IDS.acme;
    let lastInvitationId = "";
    for (let i = 0; i < MAX_PAGE_SIZE; i++) {
      const { invitation } = await client.createInvitation({
        organizationId,
        role: Role.MEMBER,
      });
      lastInvitationId = invitation!.invitationId;
    }
    renderConsole(`/orgs/${organizationId}/members`, { transport });
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(screen.queryByText("No pending invitations")).toBeNull();
    expect(
      screen.queryByRole("list", { name: "Pending invitations" }),
    ).toBeNull();
    await click(retry);
    const list = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    expect(within(list).getAllByRole("listitem").length).toBe(200);
    // A full page returns the last invitation ID, then an empty terminal page.
    expect(listRequests.map(({ pageToken }) => pageToken)).toEqual([
      "",
      lastInvitationId,
      "",
      lastInvitationId,
    ]);
  });

  test("cancels the pending invitation read and refreshes only the exact list after a stale revoke", async () => {
    let holdNextList = false;
    let pendingRead: AbortSignal | undefined;
    const { client, listRequests, revokeRequests, transport } =
      invitationFixture({
        beforeList(signal) {
          if (!holdNextList) return;
          holdNextList = false;
          pendingRead = signal;
          return new Promise<void>((_, reject) => {
            signal.addEventListener("abort", () => reject(signal.reason), {
              once: true,
            });
          });
        },
      });
    const organizationId = MOCK_IDS.globex;
    const { invitation: stale } = await client.createInvitation({
      organizationId,
      role: Role.MEMBER,
    });
    await client.createInvitation({
      organizationId,
      role: Role.ADMIN,
    });
    const queryClient = renderConsole(`/orgs/${organizationId}/members`, {
      transport,
    });
    const method = MemberService.method.listInvitations;
    const input = { organizationId, pageSize: MAX_PAGE_SIZE };
    const { queryKey } = createQueryOptions(method, input, { transport });
    const unrelatedKeys = [
      createQueryOptions(
        method,
        { ...input, organizationId: MOCK_IDS.acme },
        { transport },
      ).queryKey,
      createQueryOptions(method, input, { transport: createMockTransport() })
        .queryKey,
      createQueryOptions(MemberService.method.listMembers, input, { transport })
        .queryKey,
    ];
    for (const key of unrelatedKeys) queryClient.setQueryData(key, {});

    const list = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    const staleRow = within(list)
      .getByText(/^Member invitation/)
      .closest("li")!;
    await client.revokeInvitation({
      organizationId,
      invitationId: stale!.invitationId,
    });
    holdNextList = true;
    void queryClient.refetchQueries({ queryKey, exact: true });
    await waitFor(() => expect(pendingRead).toBeDefined());

    await click(within(staleRow).getByRole("button", { name: "Revoke" }));

    await waitFor(() => expect(list.contains(staleRow)).toBe(false));
    expect(pendingRead?.aborted).toBe(true);
    expect(within(list).getByText(/^Admin invitation/)).toBeTruthy();
    expect(revokeRequests).toEqual([
      expect.objectContaining({
        organizationId,
        invitationId: stale!.invitationId,
      }),
    ]);
    expect(listRequests).toEqual(
      Array.from({ length: 3 }, () =>
        expect.objectContaining({ organizationId, pageToken: "" }),
      ),
    );
    for (const key of unrelatedKeys) {
      expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
    }
  });

  test("reports an unavailable revoke without refreshing pending invitations", async () => {
    const { client, listRequests, revokeRequests, transport } =
      invitationFixture({
        revokeError: new ConnectError("Unavailable", Code.Unavailable),
      });
    const organizationId = MOCK_IDS.globex;
    await client.createInvitation({ organizationId, role: Role.MEMBER });
    renderConsole(`/orgs/${organizationId}/members`, { transport });
    const list = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    const notify = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
    try {
      await click(within(list).getByRole("button", { name: "Revoke" }));
      expect(notify).toHaveBeenCalledExactlyOnceWith(
        "SandRun is not available right now. Try again in a moment.",
      );
      expect(revokeRequests).toHaveLength(1);
      expect(listRequests).toHaveLength(1);
      expect(within(list).getByRole("button", { name: "Revoke" })).toBeTruthy();
    } finally {
      notify.mockRestore();
    }
  });

  function holdInvitationAccept(organizationId?: string | null) {
    const mock = createMockTransport();
    let release = () => {};
    const promise = new Promise<void>((resolve) => {
      release = resolve;
    });
    let finish = () => {};
    const finished = new Promise<void>((resolve) => {
      finish = resolve;
    });
    const requested = rs.fn();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name !== MemberService.method.acceptInvitation.name) {
          return mock.unary(method, ...args);
        }
        requested();
        await promise;
        try {
          const response = await mock.unary(method, ...args);
          if (
            organizationId !== undefined &&
            isMessage(response.message, AcceptInvitationResponseSchema)
          ) {
            if (organizationId === null) {
              delete response.message.organization;
            } else if (response.message.organization) {
              response.message.organization.organizationId = organizationId;
            } else {
              throw new Error(
                "The seeded acceptance must return an organization.",
              );
            }
          }
          return response;
        } finally {
          finish();
        }
      },
    };
    return { transport, release, requested, finished };
  }

  test("accepts the secret from the link fragment and removes it from the address", async () => {
    renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`);
    await settle(20);
    expect(window.location.hash).toBe("");
    await click(
      await screen.findByRole("button", { name: "Join organization" }),
    );
    await settle(80);
    expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.contoso}`);
    expect(storedText()).not.toContain(MOCK_INVITATION_SECRET);
  });

  const invalidInvitationNotice =
    "This item was not found, or you no longer have access to it.";
  const invitationRecoveryNotice = "You may have joined the organization.";

  function invitationInput() {
    return screen.getByLabelText<HTMLInputElement>("Invitation link or secret");
  }

  async function changeInvitationHash(hash: string) {
    await act(async () => {
      window.history.replaceState(null, "", hash);
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
  }

  test.each([
    { response: "an omitted organization", organizationId: null },
    { response: "an empty organization ID", organizationId: "" },
    { response: "a whitespace-only organization ID", organizationId: "   " },
  ])(
    "offers the organization list after an acceptance with $response",
    async ({ organizationId }) => {
      const { transport, release, requested } =
        holdInvitationAccept(organizationId);
      const queryClient = renderConsole(
        `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
        { transport, staleTime: Infinity },
      );
      await click(screen.getByRole("button", { name: "Join organization" }));
      await act(async () => release());

      expect(
        (await within(screen.getByRole("main")).findByRole("alert"))
          .textContent,
      ).toBe(invitationRecoveryNotice);
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
      expect(window.location.pathname).toBe("/invitations/accept");
      expect(window.location.hash).toBe("");
      expect(screen.queryByLabelText("Invitation link or secret")).toBeNull();
      expect(
        screen.queryByRole("button", { name: "Join organization" }),
      ).toBeNull();
      expect(storedText()).not.toContain(MOCK_INVITATION_SECRET);
      expect(requested).toHaveBeenCalledTimes(1);

      await click(
        screen.getByRole("link", { name: "Go to your organizations" }),
      );
      expect(window.location.pathname).toBe("/");
      expect(await screen.findByRole("link", { name: /Contoso/ })).toBeTruthy();
    },
  );

  test("offers a refreshed organization list after a failed acceptance that joined", async () => {
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (method.name === MemberService.method.acceptInvitation.name) {
          // The server joined the caller and the reply was lost.
          throw new ConnectError("Reply lost", Code.Internal);
        }
        return response;
      },
    };
    renderConsole("/", { transport, staleTime: Infinity });
    await screen.findByRole("list", { name: "Your organizations" });
    expect(screen.queryByRole("link", { name: /Contoso/ })).toBeNull();
    await act(async () => {
      window.history.pushState(null, "", "/invitations/accept");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await type(invitationInput(), MOCK_INVITATION_SECRET);
    await click(screen.getByRole("button", { name: "Join organization" }));

    expect(
      await screen.findByText("Something went wrong. Try again."),
    ).toBeTruthy();
    expect(screen.queryByText(invitationRecoveryNotice)).toBeNull();
    expect(invitationInput().value).toBe(MOCK_INVITATION_SECRET);
    await click(screen.getByRole("link", { name: "Go to your organizations" }));
    expect(window.location.pathname).toBe("/");
    expect(await screen.findByRole("link", { name: /Contoso/ })).toBeTruthy();
  });

  test("restores the form when a replacement link opens after recovery", async () => {
    const { transport, release, requested } = holdInvitationAccept(null);
    renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`, {
      transport,
    });
    await click(screen.getByRole("button", { name: "Join organization" }));
    await act(async () => release());
    await screen.findByText(invitationRecoveryNotice);

    await changeInvitationHash("#source=fixture");
    expect(screen.getByText(invitationRecoveryNotice)).toBeTruthy();
    await changeInvitationHash("#secret=sri_follow_up_invitation");

    expect(screen.queryByText(invitationRecoveryNotice)).toBeNull();
    expect(invitationInput().value).toBe("sri_follow_up_invitation");
    expect(window.location.hash).toBe("");
    expect(
      screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      }).disabled,
    ).toBe(false);
    expect(requested).toHaveBeenCalledTimes(1);
  });

  test.each([
    { order: "after", response: "complete" },
    { order: "after", response: "incomplete" },
    { order: "after", response: "rejected" },
    { order: "before", response: "complete" },
    { order: "before", response: "incomplete" },
    { order: "before", response: "rejected" },
  ] as const)(
    "keeps one request and its result when the same link reopens and the $response response arrives $order the hash change",
    async ({ order, response }) => {
      const mock = createMockTransport();
      const requested = rs.fn();
      let settle = (_error?: ConnectError) => {};
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (method.name !== MemberService.method.acceptInvitation.name) {
            return mock.unary(method, ...args);
          }
          requested(args[3]);
          const error = await new Promise<ConnectError | undefined>(
            (resolve) => {
              settle = resolve;
            },
          );
          if (error) throw error;
          const result = await mock.unary(method, ...args);
          if (
            response === "incomplete" &&
            isMessage(result.message, AcceptInvitationResponseSchema)
          ) {
            delete result.message.organization;
          }
          return result;
        },
      };
      renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`, {
        transport,
        staleTime: Infinity,
      });
      const join = screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      });
      await click(join);
      expect(join.disabled).toBe(true);

      const fragment = `#secret=${MOCK_INVITATION_SECRET}`;
      const release = () =>
        act(async () =>
          settle(
            response === "rejected"
              ? new ConnectError("Request failed", Code.FailedPrecondition)
              : undefined,
          ),
        );
      if (order === "after") {
        await changeInvitationHash(fragment);
        expect(window.location.hash).toBe("");
        expect(join.disabled).toBe(true);
        await release();
      } else {
        // The response lands while the reopened fragment is still in the
        // address, before the hashchange listener has run.
        window.history.replaceState(null, "", fragment);
        await release();
      }

      expect(requested).toHaveBeenCalledTimes(1);
      if (response === "rejected") {
        expect(await screen.findByText("Request failed")).toBeTruthy();
        expect(join.disabled).toBe(false);
      } else if (response === "incomplete") {
        expect(await screen.findByText(invitationRecoveryNotice)).toBeTruthy();
      } else {
        await waitFor(() =>
          expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.contoso}`),
        );
      }
    },
  );

  test("consumes a replacement link in place and submits only its secret", async () => {
    const path = "/invitations/accept?source=fixture";
    const firstSecret = "sri_fixture_a";
    const mock = createMockTransport();
    const requested = rs.fn();
    renderConsole(`${path}#secret=${firstSecret}`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          if (method.name === MemberService.method.acceptInvitation.name) {
            requested(args[3]);
          }
          return mock.unary(method, ...args);
        },
      },
    });
    const input = invitationInput();
    expect(input.value).toBe(firstSecret);
    expect(window.location.hash).toBe("");

    await changeInvitationHash(`#secret=${MOCK_INVITATION_SECRET}`);

    expect(invitationInput()).toBe(input);
    expect(input.value).toBe(MOCK_INVITATION_SECRET);
    expect(window.location.pathname + window.location.search).toBe(path);
    expect(window.location.hash).toBe("");
    expect(requested).not.toHaveBeenCalled();
    expect(storedText()).not.toContain(firstSecret);
    expect(storedText()).not.toContain(MOCK_INVITATION_SECRET);

    await click(screen.getByRole("button", { name: "Join organization" }));

    await waitFor(() =>
      expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.contoso}`),
    );
    expect(requested).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ invitationSecret: MOCK_INVITATION_SECRET }),
    );
    expect(storedText()).not.toContain(firstSecret);
    expect(storedText()).not.toContain(MOCK_INVITATION_SECRET);
  });

  test("clears input and request errors and preserves the field for a fragment without a secret", async () => {
    const queryClient = renderConsole("/invitations/accept");
    const join = screen.getByRole("button", { name: "Join organization" });
    await click(join);
    expect(
      screen.getByText("Paste the invitation link or the secret."),
    ).toBeTruthy();

    await changeInvitationHash("#secret=sri_fixture_a");
    expect(
      screen.queryByText("Paste the invitation link or the secret."),
    ).toBeNull();
    await click(join);
    expect(await screen.findByText(invalidInvitationNotice)).toBeTruthy();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

    await changeInvitationHash(`#secret=${MOCK_INVITATION_SECRET}`);
    expect(screen.queryByText(invalidInvitationNotice)).toBeNull();
    await changeInvitationHash("#source=fixture");
    expect(invitationInput().value).toBe(MOCK_INVITATION_SECRET);
  });

  test.each([
    { replacement: "link", result: "success", response: "complete" },
    { replacement: "link", result: "success", response: "incomplete" },
    { replacement: "link", result: "error", response: "rejected" },
    { replacement: "edit", result: "success", response: "complete" },
    { replacement: "edit", result: "success", response: "incomplete" },
    { replacement: "edit", result: "error", response: "rejected" },
  ] as const)(
    "keeps a replacement $replacement active after a late $response accept",
    async ({ replacement, result, response }) => {
      const { transport, release, requested, finished } = holdInvitationAccept(
        response === "incomplete" ? null : undefined,
      );
      const queryClient = renderConsole("/", {
        transport,
        staleTime: Infinity,
      });
      expect(
        await screen.findByRole("link", { name: /Acme Robotics/ }),
      ).toBeTruthy();
      expect(screen.queryByRole("link", { name: /Contoso/ })).toBeNull();
      const firstSecret =
        result === "success" ? MOCK_INVITATION_SECRET : "sri_fixture_a";
      await act(async () => {
        window.history.pushState(
          null,
          "",
          `/invitations/accept#secret=${firstSecret}`,
        );
        window.dispatchEvent(new PopStateEvent("popstate"));
      });

      const join = screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      });
      await click(join);
      expect(join.disabled).toBe(true);
      const replacementSecret = "sri_follow_up_invitation";
      if (replacement === "link") {
        await changeInvitationHash(`#secret=${replacementSecret}`);
      } else {
        await type(invitationInput(), replacementSecret);
      }

      await waitFor(() => expect(join.disabled).toBe(false));
      expect(requested).toHaveBeenCalledTimes(1);
      await act(async () => {
        release();
        await finished;
      });
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
      expect(window.location.pathname).toBe("/invitations/accept");
      expect(invitationInput().value).toBe(replacementSecret);
      expect(join.disabled).toBe(false);
      expect(screen.queryByText(invalidInvitationNotice)).toBeNull();
      expect(screen.queryByText(invitationRecoveryNotice)).toBeNull();

      if (result === "success") {
        await click(screen.getByRole("link", { name: "SandRun" }));
        expect(
          await screen.findByRole("link", { name: /Contoso/ }),
        ).toBeTruthy();
      }
    },
  );

  test.each(["old", "current"] as const)(
    "keeps each invitation pending when the %s request settles first",
    async (firstResult) => {
      const { transport, calls } = gatedTransport("AcceptInvitation");
      const queryClient = renderConsole(
        `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
        { transport, staleTime: Infinity },
      );
      const join = screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      });
      await click(join);
      expect(join.disabled).toBe(true);
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

      const secondSecret = "sri_second_fixture";
      await changeInvitationHash(`#secret=${secondSecret}`);
      expect(join.disabled).toBe(false);
      await type(invitationInput(), `  ${MOCK_INVITATION_SECRET}  `);
      expect(join.disabled).toBe(true);
      await act(async () => fireEvent.submit(join.form!));
      expect(calls).toHaveLength(1);
      await changeInvitationHash(`#secret=${secondSecret}`);
      await click(join);
      expect(calls.map(({ input }) => input)).toEqual([
        expect.objectContaining({ invitationSecret: MOCK_INVITATION_SECRET }),
        expect.objectContaining({ invitationSecret: secondSecret }),
      ]);

      const settleOld = () => act(async () => calls[0].settle());
      const settleCurrent = () =>
        act(async () =>
          calls[1].settle(
            new ConnectError("B failed", Code.FailedPrecondition),
          ),
        );
      if (firstResult === "old") {
        await settleOld();
        expect(join.disabled).toBe(true);
        await settleCurrent();
      } else {
        await settleCurrent();
        expect(screen.getByText("B failed")).toBeTruthy();
        await settleOld();
      }
      expect(await screen.findByText("B failed")).toBeTruthy();
      expect(join.disabled).toBe(false);
      expect(window.location.pathname).toBe("/invitations/accept");
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
      await click(screen.getByRole("link", { name: "SandRun" }));
      expect(await screen.findByRole("link", { name: /Contoso/ })).toBeTruthy();
    },
  );

  test.each([
    { outcome: "success", error: undefined },
    {
      outcome: "failure",
      error: new ConnectError("Earlier acceptance failed", Code.NotFound),
    },
  ])(
    "mounts a fresh invitation form for a batched return when the earlier acceptance settles with $outcome",
    async ({ error }) => {
      const { transport, calls } = gatedTransport("AcceptInvitation");
      const queryClient = renderConsole(
        `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
        { transport, staleTime: Infinity },
      );
      // An inactive cached list is marked invalid by the success refresh.
      const organizations = createQueryOptions(
        OrganizationService.method.listOrganizations,
        { pageSize: MAX_PAGE_SIZE },
        { transport },
      );
      await queryClient.fetchQuery(organizations);
      const earlierJoin = screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      });
      await click(earlierJoin);
      expect(calls).toHaveLength(1);
      expect(earlierJoin.disabled).toBe(true);

      // Leave and return in one React update so that the route never renders
      // as another page. The returned link carries the same secret.
      await act(async () => {
        window.history.pushState(null, "", "/");
        window.dispatchEvent(new PopStateEvent("popstate"));
        window.history.pushState(
          null,
          "",
          `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
        );
        window.dispatchEvent(new PopStateEvent("popstate"));
      });

      // A fresh mount has none of the earlier visit's pending state. Its
      // hashchange effect consumes the returned fragment on mount.
      const join = screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      });
      expect(join).not.toBe(earlierJoin);
      expect(join.disabled).toBe(false);
      expect(invitationInput().value).toBe(MOCK_INVITATION_SECRET);
      expect(window.location.hash).toBe("");

      expect(
        queryClient.getQueryState(organizations.queryKey)?.isInvalidated,
      ).toBe(false);
      await act(async () => calls[0].settle(error));

      // The earlier acceptance neither navigates nor changes the new form.
      expect(window.location.pathname).toBe("/invitations/accept");
      expect(join.disabled).toBe(false);
      expect(invitationInput().value).toBe(MOCK_INVITATION_SECRET);
      expect(screen.queryByText("Earlier acceptance failed")).toBeNull();
      expect(screen.queryByText(invitationRecoveryNotice)).toBeNull();
      expect(calls).toHaveLength(1);
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
      // A successful acceptance still refreshes the organization list.
      expect(
        queryClient.getQueryState(organizations.queryKey)?.isInvalidated,
      ).toBe(error === undefined);
    },
  );

  test("removes the invitation hash listener when the route unmounts", async () => {
    const addListener = rs.spyOn(window, "addEventListener");
    const removeListener = rs.spyOn(window, "removeEventListener");
    try {
      renderConsole("/invitations/accept#secret=sri_fixture_a");
      const listener = addListener.mock.calls.find(
        ([event]) => event === "hashchange",
      )?.[1];
      expect(listener).toBeDefined();
      await click(screen.getByRole("link", { name: "SandRun" }));
      expect(removeListener).toHaveBeenCalledWith("hashchange", listener);
    } finally {
      addListener.mockRestore();
      removeListener.mockRestore();
    }
  });

  test("restarts the first organization page after accepting an invitation", async () => {
    const { transport, calls } = gatedTransport("AcceptInvitation");
    const listRequested = rs.fn();
    let releaseFirstPage = () => {};
    const firstPage = new Promise<void>((resolve) => {
      releaseFirstPage = resolve;
    });
    renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`, {
      transport: {
        ...transport,
        async unary(method, ...args) {
          const response = await transport.unary(method, ...args);
          if (
            method.name === OrganizationService.method.listOrganizations.name
          ) {
            listRequested(args[3]);
            if (listRequested.mock.calls.length === 1) {
              // Hold the response after the mock has captured the old list.
              await firstPage;
            }
          }
          return response;
        },
      },
      staleTime: 10_000,
    });

    await click(screen.getByRole("button", { name: "Join organization" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    await click(screen.getByRole("link", { name: "SandRun" }));
    await waitFor(() => expect(listRequested).toHaveBeenCalledTimes(1));

    try {
      await act(async () => calls[0].settle());
      await screen.findByRole("link", { name: /Contoso/ });
      expect(listRequested.mock.calls).toEqual([
        [expect.objectContaining({ pageToken: "" })],
        [expect.objectContaining({ pageToken: "" })],
      ]);
    } finally {
      await act(async () => releaseFirstPage());
    }

    expect(screen.getByRole("link", { name: /Contoso/ })).toBeTruthy();
    expect(window.location.pathname).toBe("/");
  });

  test("does not refresh organizations after a late invitation failure", async () => {
    const { transport, calls } = gatedTransport("AcceptInvitation");
    const listRequested = rs.fn();
    const queryClient = renderConsole(
      `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
      {
        transport: {
          ...transport,
          unary(method, ...args) {
            if (
              method.name === OrganizationService.method.listOrganizations.name
            ) {
              listRequested();
            }
            return transport.unary(method, ...args);
          },
        },
      },
    );

    await click(screen.getByRole("button", { name: "Join organization" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    await click(screen.getByRole("link", { name: "SandRun" }));
    await screen.findByRole("link", { name: /Acme Robotics/ });

    const failure = new ConnectError("Invitation failed", Code.NotFound);
    await act(async () => calls[0].settle(failure));

    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    expect(listRequested).toHaveBeenCalledTimes(1);
    expect(window.location.pathname).toBe("/");
  });

  test.each([
    { departure: "the SandRun link", response: "complete" },
    { departure: "the SandRun link", response: "incomplete" },
    { departure: "browser Back", response: "complete" },
    { departure: "browser Back", response: "incomplete" },
  ] as const)(
    "refreshes organizations after leaving via $departure before a $response response",
    async ({ departure, response }) => {
      const { transport, release, requested } = holdInvitationAccept(
        response === "incomplete" ? null : undefined,
      );
      renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`, {
        transport,
      });
      await click(screen.getByRole("button", { name: "Join organization" }));
      expect(requested).toHaveBeenCalledTimes(1);

      if (departure === "the SandRun link") {
        await click(screen.getByRole("link", { name: "SandRun" }));
        await click(await screen.findByRole("link", { name: /Acme Robotics/ }));
      } else {
        await act(async () => {
          window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}`);
          window.dispatchEvent(new PopStateEvent("popstate"));
        });
      }
      const switcher = await screen.findByRole("combobox", {
        name: "Organization",
      });
      await click(switcher);
      expect(screen.queryByRole("option", { name: /Contoso/ })).toBeNull();

      await act(async () => release());

      expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.acme}`);
      expect(screen.queryByText(invitationRecoveryNotice)).toBeNull();
      expect(
        await screen.findByRole("option", { name: /Contoso/ }),
      ).toBeTruthy();
    },
  );

  test("asks a signed-out user to sign in and open the link again", async () => {
    renderConsole("/invitations/accept", { signedIn: false });
    expect(
      await screen.findByText("Sign in, then open the invitation link again."),
    ).toBeTruthy();
  });
});

describe("settings", () => {
  const limitPath = "max_dev_sessions_per_user";
  const limitError =
    "Enter a whole number from 1 to 2,147,483,647, or clear the field for no limit.";

  async function openLimitForm(initial: number | null) {
    const organizationId = MOCK_IDS.globex;
    const gated = gatedTransport("UpdateOrganizationSettings");
    const { calls, mock } = gated;
    const reads = { fail: false };
    const transport: Transport = {
      ...gated.transport,
      async unary(method, ...args) {
        if (reads.fail && method.name === "GetOrganization") {
          throw new ConnectError("Request failed", Code.Unavailable);
        }
        return gated.transport.unary(method, ...args);
      },
    };
    const client = createClient(OrganizationService, mock);
    const setStoredLimit = async (value: number | null) => {
      await client.updateOrganizationSettings({
        organizationId,
        settings: value === null ? {} : { maxDevSessionsPerUser: value },
        updateMask: { paths: [limitPath] },
      });
    };
    await setStoredLimit(initial);
    const queryClient = renderConsole(`/orgs/${organizationId}/settings`, {
      transport,
    });
    const input = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Limit per user",
    });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save limit",
    });
    const queryKey = createConnectQueryKey({
      schema: OrganizationService.method.getOrganization,
      input: { organizationId },
      transport,
      cardinality: "finite",
    });

    return {
      input,
      save,
      calls,
      reads,
      cachedLimit: () =>
        queryClient.getQueryData(queryKey)?.organization?.settings
          ?.maxDevSessionsPerUser ?? null,
      async settleSave(error?: ConnectError) {
        await act(async () => calls.at(-1)!.settle(error));
        await waitFor(() => expect(queryClient.isMutating()).toBe(0));
      },
      async refetch(value: number | null) {
        await setStoredLimit(value);
        await act(async () => {
          await queryClient.refetchQueries({ queryKey, type: "active" });
        });
        await waitFor(() =>
          expect(
            queryClient.getQueryData(queryKey)?.organization?.settings
              ?.maxDevSessionsPerUser ?? null,
          ).toBe(value),
        );
      },
    };
  }

  test("organization deletion tells the owner to uninstall the GitHub App", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/settings`);
    await click(
      await screen.findByRole("button", { name: "Delete organization" }),
    );
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain("uninstall it in GitHub yourself");
  });

  test("an admin changes the dev session limit; the owner actions stay hidden", async () => {
    const organizationId = MOCK_IDS.globex;
    const mock = createMockTransport();
    const client = createClient(OrganizationService, mock);
    const { organization: before } = await client.getOrganization({
      organizationId,
    });
    expect(before?.settings?.maxDevSessionsPerUser).toBeUndefined();

    const updates: unknown[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name ===
          OrganizationService.method.updateOrganizationSettings.name
        ) {
          updates.push(args[3]);
        }
        return mock.unary(method, ...args);
      },
    };
    const queryClient = renderConsole(`/orgs/${organizationId}/settings`, {
      transport,
    });
    const input = await screen.findByRole("textbox", {
      name: "Limit per user",
    });
    expect(
      screen.queryByRole("button", { name: "Delete organization" }),
    ).toBeNull();
    await type(input, "3");
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Save limit" }));
    });
    await waitFor(() => {
      expect(updates).toMatchObject([
        {
          organizationId,
          settings: { maxDevSessionsPerUser: 3 },
          updateMask: { paths: [limitPath] },
        },
      ]);
      expect(queryClient.isMutating()).toBe(0);
    });
    const { organization: after } = await client.getOrganization({
      organizationId,
    });
    expect(after?.settings?.maxDevSessionsPerUser).toBe(3);
  });

  test.each([
    [5, 3],
    [null, 3],
    [5, null],
  ])(
    "refreshes an untouched limit from %s to %s without writing",
    async (before, after) => {
      const { input, save, calls, refetch } = await openLimitForm(before);
      expect(input.value).toBe(before === null ? "" : String(before));
      await refetch(after);
      await waitFor(() =>
        expect(input.value).toBe(after === null ? "" : String(after)),
      );
      expect(save.disabled).toBe(true);
      await click(save);
      await act(async () => fireEvent.submit(input.form!));
      expect(calls).toHaveLength(0);
    },
  );

  test("skips a draft equal to the latest stored limit", async () => {
    const { input, save, calls, refetch } = await openLimitForm(5);
    await type(input, "4");
    expect(save.disabled).toBe(false);
    await refetch(4);
    await waitFor(() => expect(save.disabled).toBe(true));
    await act(async () => fireEvent.submit(input.form!));
    expect(calls).toHaveLength(0);
  });

  test.each([
    [5, "0"],
    [5, "1.5"],
    [1, "0"],
    [5, "2147483648"],
  ])("rejects typed %s limit edits of %s", async (stored, invalid) => {
    const { input, save, calls } = await openLimitForm(stored);
    await type(input, invalid);
    expect(save.disabled).toBe(false);
    await act(async () => fireEvent.blur(input));
    expect(input.value).toBe(invalid);
    await act(async () => fireEvent.submit(input.form!));
    expect(screen.getByText(limitError)).toBeTruthy();
    expect(calls).toHaveLength(0);

    await type(input, String(stored));
    expect(screen.queryByText(limitError)).toBeNull();
    expect(save.disabled).toBe(true);
    await act(async () => fireEvent.submit(input.form!));
    expect(calls).toHaveLength(0);
  });

  test("keeps an invalid draft through a refresh and saves an exact correction", async () => {
    const { input, save, calls, refetch, settleSave } = await openLimitForm(5);
    await type(input, "0");
    await refetch(1);
    expect(input.value).toBe("0");
    await act(async () => fireEvent.submit(input.form!));
    expect(screen.getByText(limitError)).toBeTruthy();
    expect(calls).toHaveLength(0);

    await type(input, "2147483647");
    expect(screen.queryByText(limitError)).toBeNull();
    await click(save);
    expect(calls).toHaveLength(1);
    expect(calls[0].input).toMatchObject({
      settings: { maxDevSessionsPerUser: 2_147_483_647 },
      updateMask: { paths: [limitPath] },
    });
    await settleSave();
    expect(save.disabled).toBe(true);
  });

  test("saves a draft after a refresh and follows later confirmed limits", async () => {
    const { input, save, calls, refetch, settleSave } = await openLimitForm(5);
    await type(input, "4");
    await refetch(3);
    expect(input.value).toBe("4");
    await click(save);
    expect(calls).toHaveLength(1);
    expect(calls[0].input).toMatchObject({
      settings: { maxDevSessionsPerUser: 4 },
      updateMask: { paths: [limitPath] },
    });
    await settleSave();
    expect(input.value).toBe("4");
    await refetch(2);
    await waitFor(() => expect(input.value).toBe("2"));
  });

  test("keeps an explicit clear after a refresh and retries a failed save", async () => {
    const { input, save, calls, refetch, settleSave } = await openLimitForm(5);
    await type(input, "");
    await refetch(3);
    expect(input.value).toBe("");
    await click(save);
    expect(calls).toHaveLength(1);
    await settleSave(new ConnectError("write failed", Code.Internal));
    await waitFor(() => expect(save.disabled).toBe(false));
    expect(input.value).toBe("");
    await click(save);
    expect(calls).toHaveLength(2);
    for (const call of calls) {
      expect(call.input).toMatchObject({ updateMask: { paths: [limitPath] } });
      expect((call.input as { settings: object }).settings).toEqual({});
    }
    await settleSave();
    await waitFor(() => expect(save.disabled).toBe(true));
    expect(input.value).toBe("");
  });

  test("keeps a newer draft after saving an earlier edit with the same value", async () => {
    const { input, save, calls, refetch, settleSave } = await openLimitForm(5);
    await type(input, "4");
    await click(save);
    expect(calls).toHaveLength(1);
    expect(save.disabled).toBe(true);
    await type(input, "7");
    await act(async () => fireEvent.submit(input.form!));
    expect(calls).toHaveLength(1);
    await type(input, "4");
    await settleSave();
    await refetch(2);
    await waitFor(() => expect(save.disabled).toBe(false));
    expect(input.value).toBe("4");
  });

  test("applies a save that commits after a refresh read another limit", async () => {
    // The gated save commits when it is released, so it is the last write: the
    // settings revision of its reply is newer than the refreshed organization.
    // A write that commits before the save reply is covered by the overlapping
    // read tests below.
    const { input, save, calls, reads, cachedLimit, refetch, settleSave } =
      await openLimitForm(5);
    await type(input, "4");
    await click(save);
    expect(calls).toHaveLength(1);
    await refetch(2);
    reads.fail = true;
    await settleSave();
    expect(cachedLimit()).toBe(4);
    await waitFor(() => expect(input.value).toBe("4"));
    expect(save.disabled).toBe(true);
  });

  test("applies the saved limit when the follow-up read fails", async () => {
    const { input, save, calls, reads, cachedLimit, settleSave } =
      await openLimitForm(5);
    await type(input, "4");
    await click(save);
    expect(calls).toHaveLength(1);
    reads.fail = true;
    await settleSave();
    expect(cachedLimit()).toBe(4);
    expect(input.value).toBe("4");
    expect(save.disabled).toBe(true);
  });
  /**
   * Opens the limit form on a transport that answers every
   * `GetOrganization` and `UpdateOrganizationSettings` call from the control
   * plane state at the time of the call, then holds the reply until the test
   * releases it, so the replies can arrive in any order. `legacy` removes the
   * settings revision from the replies, as a control plane without one does.
   */
  async function openOverlappingLimitForm(initial: number, legacy = false) {
    const organizationId = MOCK_IDS.globex;
    const mock = createMockTransport();
    const hold = {
      reads: false,
      saves: false,
      failReads: false,
      replayStaleRead: false,
    };
    const held = { reads: [] as (() => void)[], saves: [] as (() => void)[] };
    let staleRead: Awaited<ReturnType<Transport["unary"]>> | undefined;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const isRead = method.name === "GetOrganization";
        const isSave = method.name === "UpdateOrganizationSettings";
        if (!isRead && !isSave) return mock.unary(method, ...args);
        // The call observes the control plane now, even if the reply waits.
        let response = await mock.unary(method, ...args);
        if (legacy) {
          const { organization } = response.message as unknown as {
            organization: object;
          };
          response = {
            ...response,
            message: {
              ...response.message,
              organization: { ...organization, settingsRevision: 0n },
            },
          };
        }
        if (isRead && hold.reads) staleRead = response;
        if (isRead && hold.replayStaleRead && staleRead) {
          // A read that started after the commit but answers from older state.
          response = staleRead as typeof response;
        }
        if (isRead && hold.failReads) {
          throw new ConnectError("Request failed", Code.Unavailable);
        }
        const queue = isRead && hold.reads ? held.reads : undefined;
        const saves = isSave && hold.saves ? held.saves : undefined;
        const target = queue ?? saves;
        if (target) {
          await new Promise<void>((release) => target.push(release));
        }
        // The replies of both methods are the unary reply of this call.
        return response as never;
      },
    };
    const client = createClient(OrganizationService, mock);
    const writeLimit = async (value: number) => {
      await client.updateOrganizationSettings({
        organizationId,
        settings: { maxDevSessionsPerUser: value },
        updateMask: { paths: [limitPath] },
      });
    };
    await writeLimit(initial);
    const queryClient = renderConsole(`/orgs/${organizationId}/settings`, {
      transport,
    });
    const input = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Limit per user",
    });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save limit",
    });
    const queryKey = createConnectQueryKey({
      schema: OrganizationService.method.getOrganization,
      input: { organizationId },
      transport,
      cardinality: "finite",
    });
    const cachedLimit = () =>
      queryClient.getQueryData(queryKey)?.organization?.settings
        ?.maxDevSessionsPerUser ?? null;
    const release = async (queue: (() => void)[]) => {
      await act(async () => queue.shift()!());
    };
    return {
      input,
      save,
      hold,
      held,
      writeLimit,
      cachedLimit,
      /** Starts a read of the organization and holds its reply. */
      async startHeldRead() {
        hold.reads = true;
        void queryClient.refetchQueries({ queryKey, type: "active" });
        await waitFor(() => expect(held.reads).toHaveLength(1));
        hold.reads = false;
      },
      async refetch() {
        await act(async () => {
          await queryClient.refetchQueries({ queryKey, type: "active" });
        });
      },
      releaseRead: () => release(held.reads),
      releaseSave: () => release(held.saves),
      async settled() {
        await waitFor(() => expect(queryClient.isMutating()).toBe(0));
      },
    };
  }

  test("keeps the saved limit when an earlier read arrives first and the follow-up read fails", async () => {
    const form = await openOverlappingLimitForm(5);
    // This read started before the save and still answers with 5.
    await form.startHeldRead();
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    await form.releaseRead();
    expect(form.cachedLimit()).toBe(5);
    form.hold.failReads = true;
    await form.releaseSave();
    await form.settled();
    expect(form.cachedLimit()).toBe(4);
    expect(form.input.value).toBe("4");
    expect(form.save.disabled).toBe(true);
  });

  test("keeps the saved limit when the follow-up read answers with older settings", async () => {
    const form = await openOverlappingLimitForm(5);
    await form.startHeldRead();
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    // The follow-up read of the save answers with what the earlier read saw.
    form.hold.replayStaleRead = true;
    await form.releaseSave();
    await form.settled();
    await waitFor(() => expect(form.input.value).toBe("4"));
    // The stale answer carries the name and role of the organization, but it
    // must not bring back the limit that the save replaced.
    expect(form.cachedLimit()).toBe(4);
    expect(form.save.disabled).toBe(true);
    await form.releaseRead();
    expect(form.cachedLimit()).toBe(4);
  });

  test("keeps a later confirmed write when the save reply arrives last", async () => {
    const form = await openOverlappingLimitForm(5);
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    // Another admin writes 2 after the save committed; the console reads it.
    await form.writeLimit(2);
    await form.refetch();
    expect(form.cachedLimit()).toBe(2);
    form.hold.failReads = true;
    await form.releaseSave();
    await form.settled();
    expect(form.cachedLimit()).toBe(2);
    await waitFor(() => expect(form.input.value).toBe("2"));
    expect(form.save.disabled).toBe(true);
  });

  test("keeps a newer draft when the save reply arrives", async () => {
    const form = await openOverlappingLimitForm(5);
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    await type(form.input, "7");
    form.hold.failReads = true;
    await form.releaseSave();
    await form.settled();
    expect(form.cachedLimit()).toBe(4);
    expect(form.input.value).toBe("7");
    expect(form.save.disabled).toBe(false);
  });

  test("without a settings revision, applies the saved limit when no read arrived", async () => {
    const form = await openOverlappingLimitForm(5, true);
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    form.hold.failReads = true;
    await form.releaseSave();
    await form.settled();
    expect(form.cachedLimit()).toBe(4);
    expect(form.input.value).toBe("4");
  });

  test("without a settings revision, keeps a read that arrived before the save reply", async () => {
    const form = await openOverlappingLimitForm(5, true);
    await type(form.input, "4");
    form.hold.saves = true;
    await click(form.save);
    await waitFor(() => expect(form.held.saves).toHaveLength(1));
    await form.writeLimit(2);
    await form.refetch();
    expect(form.cachedLimit()).toBe(2);
    form.hold.failReads = true;
    await form.releaseSave();
    await form.settled();
    expect(form.cachedLimit()).toBe(2);
  });
});

describe("localized copy corrections", () => {
  /** Renders the console with the document language restored afterwards. */
  async function renderInLanguage(path: string, locale: string) {
    const documentLang = document.documentElement.lang;
    const initial = await loadInitialLanguage([locale]);
    let i18n: I18nState | undefined;
    renderConsole(path, {
      i18n: { initial, onState: (state) => (i18n = state) },
    });
    return {
      i18n: () => i18n!,
      restore: () => {
        document.documentElement.lang = documentLang;
      },
    };
  }

  test("describes the one-time value neutrally in the German invitation dialog", async () => {
    const german = await renderInLanguage(
      `/orgs/${MOCK_IDS.globex}/members`,
      "en-US",
    );
    try {
      await click(
        await screen.findByRole("button", { name: "Invite someone" }),
      );
      await click(screen.getByRole("button", { name: "Create link" }));
      await screen.findByRole("dialog", { name: "Your invitation link" });
      await act(async () => {
        await german.i18n().setLanguage("de");
      });
      await settle();

      const invitation = await screen.findByRole("dialog", {
        name: "Ihr Einladungslink",
      });
      expect(invitation.textContent).toContain(
        "Dieser Wert wird nur einmal angezeigt. Kopieren Sie ihn jetzt",
      );
      expect(invitation.textContent).not.toContain("Der Schlüssel");
      expect(
        within(invitation).getByRole("button", { name: "Kopieren" }),
      ).toBeTruthy();
    } finally {
      german.restore();
    }
  });

  test("describes the one-time value neutrally in the German API key dialog", async () => {
    const apiKeys = await renderInLanguage(
      `/orgs/${MOCK_IDS.acme}/api-keys`,
      "en-US",
    );
    try {
      await click(
        await screen.findByRole("button", { name: "Create API key" }),
      );
      await type(screen.getByRole("textbox", { name: "Name" }), "deploy-bot");
      await click(screen.getByRole("button", { name: "Create key" }));
      await screen.findByRole("dialog", { name: "Your new personal API key" });
      await act(async () => {
        await apiKeys.i18n().setLanguage("de");
      });
      await settle();

      const key = await screen.findByRole("dialog", {
        name: "Ihr neuer persönlicher API-Schlüssel",
      });
      expect(key.textContent).toContain(
        "Dieser Wert wird nur einmal angezeigt. Kopieren Sie ihn jetzt",
      );
      expect(key.textContent).not.toContain("Der Schlüssel wird nur einmal");
      expect(
        within(key).getByRole("button", { name: "Kopieren" }),
      ).toBeTruthy();
    } finally {
      apiKeys.restore();
    }
  });

  test.each([
    ["es-ES", "Solicitudes en espera", "Solicitudes", "Tiempo en cola"],
    ["fr-FR", "Demandes en attente", "Demandes", "Temps d’attente"],
    [
      "pt-BR",
      "Solicitações em espera",
      "Solicitações",
      "Tempo de espera na fila",
    ],
  ] as const)(
    "labels the Overview elapsed queue time like the Requests page for %s",
    async (locale, overviewTable, requestsTable, queueWait) => {
      const overview = await renderInLanguage(`/orgs/${MOCK_IDS.acme}`, locale);
      try {
        const waiting = within(
          await screen.findByRole("table", { name: overviewTable }),
        );
        const headers = waiting.getAllByRole("columnheader");
        expect(headers[headers.length - 1]!.textContent).toBe(queueWait);
        // The queued row still shows the elapsed duration, not the status word.
        const cells = waiting.getAllByRole("row")[1]!.children;
        expect(cells[cells.length - 1]!.textContent).toMatch(/\d/);
      } finally {
        cleanup();
        overview.restore();
      }

      const requests = await renderInLanguage(
        `/orgs/${MOCK_IDS.acme}/requests`,
        locale,
      );
      try {
        const table = within(
          await screen.findByRole("table", { name: requestsTable }),
        );
        expect(
          table.getByRole("columnheader", { name: queueWait }),
        ).toBeTruthy();
      } finally {
        requests.restore();
      }
    },
  );

  test.each([
    ["en-US", "Affected user"],
    ["ko-KR", "영향받는 사용자"],
    ["ja-JP", "影響を受けるユーザー"],
    ["zh-CN", "受影响用户"],
    ["es-ES", "Usuario afectado"],
    ["fr-FR", "Utilisateur concerné"],
    ["de-DE", "Betroffener Benutzer"],
    ["pt-BR", "Usuário afetado"],
  ] as const)(
    "identifies the affected user in the audit table for %s",
    async (locale, affectedUser) => {
      const audit = await renderInLanguage(
        `/orgs/${MOCK_IDS.acme}/audit`,
        locale,
      );
      try {
        const table = within(await screen.findByRole("table"));
        const headers = table
          .getAllByRole("columnheader")
          .map((header) => header.textContent);
        // The affected user stays the fifth column, after Actor and Target.
        expect(headers[4]).toBe(affectedUser);
        expect(new Set(headers).size).toBe(5);

        const rows = table.getAllByRole("row").slice(1);
        const subject = (row: HTMLElement) =>
          within(row).getAllByRole("cell")[4]!.textContent;
        expect(subject(rows[0]!)).not.toBe("");
        expect(subject(rows[0]!)).not.toBe("—");
        // An event without an affected user still shows an em dash.
        expect(subject(rows[2]!)).toBe("—");
      } finally {
        audit.restore();
      }
    },
  );
});

describe("dev sessions quick start", () => {
  test("includes the required profile placeholder and profile selection instructions", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`);
    await screen.findByRole("heading", { name: "Dev sessions", level: 1 });
    const quickStart = screen.getByRole("region", {
      name: "CLI & MCP quick start",
    });
    expect(
      within(quickStart).getByText("sandrun session create <profile-name>"),
    ).toBeTruthy();
    expect(
      within(quickStart).getByText("sandrun session profiles"),
    ).toBeTruthy();
    const profilesLink = within(quickStart).getByRole("link", {
      name: "View runner profiles",
    });
    expect(profilesLink.getAttribute("href")).toBe(
      `/orgs/${MOCK_IDS.acme}/profiles`,
    );
  });
});

describe("integrations tab URL sync", () => {
  test("resets the selected category when in-app navigation clears ?tab=", async () => {
    renderConsole(`/orgs/${MOCK_IDS.northwind}/integrations`);
    await screen.findByRole("heading", { name: "Integrations", level: 1 });
    await screen.findByRole("heading", { name: "OwnSand link", level: 2 });

    const tabs = screen.getByRole("radiogroup", {
      name: "Integration category",
    });
    await click(within(tabs).getByRole("radio", { name: "GitHub" }));
    expect(window.location.search).toBe("?tab=github");
    expect(
      screen.queryByRole("heading", { name: "OwnSand link", level: 2 }),
    ).toBeNull();
    expect(
      screen.getByRole("heading", { name: "GitHub", level: 2 }),
    ).toBeTruthy();

    // Clicking the Integrations sidebar link pushes the base URL without ?tab=.
    const nav = screen.getByRole("navigation", { name: "Organization" });
    await click(within(nav).getByRole("link", { name: "Integrations" }));
    expect(window.location.search).toBe("");
    expect(
      screen.getByRole("heading", { name: "OwnSand link", level: 2 }),
    ).toBeTruthy();
    expect(
      screen.getByRole("heading", { name: "Agent integrations", level: 2 }),
    ).toBeTruthy();

    // Clicking the invalid-link banner's Go to integrations restores OwnSand.
    await click(within(tabs).getByRole("radio", { name: "Coding agents" }));
    expect(window.location.search).toBe("?tab=agents");
    expect(
      screen.queryByRole("heading", { name: "OwnSand link", level: 2 }),
    ).toBeNull();

    const banner = await screen.findByRole("alert", { name: "OwnSand link" });
    await click(
      within(banner).getByRole("link", { name: "Go to integrations" }),
    );
    expect(window.location.search).toBe("");
    expect(
      screen.getByRole("heading", { name: "OwnSand link", level: 2 }),
    ).toBeTruthy();

    // Browser history popstate back to ?tab=github selects GitHub again.
    await act(async () => {
      window.history.replaceState(
        null,
        "",
        `/orgs/${MOCK_IDS.northwind}/integrations?tab=github`,
      );
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(
      screen.queryByRole("heading", { name: "OwnSand link", level: 2 }),
    ).toBeNull();
    expect(
      screen.getByRole("heading", { name: "GitHub", level: 2 }),
    ).toBeTruthy();
  });
});

describe("api keys active filter pagination", () => {
  test("indicates unloaded pages before declaring no active keys exist", async () => {
    const mock = createMockTransport();
    const { apiKeys } = await createClient(ApiKeyService, mock).listApiKeys({
      organizationId: MOCK_IDS.acme,
    });
    const baseKey = apiKeys[0]!;
    const revokedKey = {
      ...baseKey,
      apiKeyId: "0193a000-0000-7000-8000-000000000801",
      name: "old-revoked-key",
      state: ApiKeyState.REVOKED,
    };
    const activeLaterKey = {
      ...baseKey,
      apiKeyId: "0193a000-0000-7000-8000-000000000802",
      name: "later-page-active-key",
      state: ApiKeyState.ACTIVE,
    };
    const transport: Transport = {
      ...mock,
      unary: async (
        method,
        signal,
        timeoutMs,
        header,
        input,
        contextValues,
      ) => {
        if (method.name === "ListApiKeys") {
          const req = input as { pageToken?: string };
          if (req.pageToken === "page-2") {
            return {
              stream: false,
              service: ApiKeyService,
              method,
              header: new Headers(),
              trailer: new Headers(),
              message: create(ListApiKeysResponseSchema, {
                apiKeys: [activeLaterKey],
                nextPageToken: "",
              }),
            } as never;
          }
          return {
            stream: false,
            service: ApiKeyService,
            method,
            header: new Headers(),
            trailer: new Headers(),
            message: create(ListApiKeysResponseSchema, {
              apiKeys: [revokedKey],
              nextPageToken: "page-2",
            }),
          } as never;
        }
        return mock.unary(
          method,
          signal,
          timeoutMs,
          header,
          input,
          contextValues,
        );
      },
    };

    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    await screen.findByText(/old-revoked-key · Revoked/);

    const filterGroup = screen.getByRole("radiogroup", {
      name: "API key state",
    });
    await click(within(filterGroup).getByRole("radio", { name: "Active" }));

    expect(screen.getByText("No active keys in the loaded pages")).toBeTruthy();
    expect(screen.queryByText("No active personal API keys")).toBeNull();

    await click(screen.getByRole("button", { name: "Show more" }));
    expect(
      await screen.findByText(/later-page-active-key · Active/),
    ).toBeTruthy();
  });

  test("declares no active keys once all pages are loaded", async () => {
    const mock = createMockTransport();
    const { apiKeys } = await createClient(ApiKeyService, mock).listApiKeys({
      organizationId: MOCK_IDS.acme,
    });
    const revokedKey = {
      ...apiKeys[0]!,
      apiKeyId: "0193a000-0000-7000-8000-000000000803",
      name: "only-revoked-key",
      state: ApiKeyState.REVOKED,
    };
    const transport: Transport = {
      ...mock,
      unary: async (
        method,
        signal,
        timeoutMs,
        header,
        input,
        contextValues,
      ) => {
        if (method.name === "ListApiKeys") {
          return {
            stream: false,
            service: ApiKeyService,
            method,
            header: new Headers(),
            trailer: new Headers(),
            message: create(ListApiKeysResponseSchema, {
              apiKeys: [revokedKey],
              nextPageToken: "",
            }),
          } as never;
        }
        return mock.unary(
          method,
          signal,
          timeoutMs,
          header,
          input,
          contextValues,
        );
      },
    };

    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
    await screen.findByText(/only-revoked-key · Revoked/);

    const filterGroup = screen.getByRole("radiogroup", {
      name: "API key state",
    });
    await click(within(filterGroup).getByRole("radio", { name: "Active" }));

    expect(screen.getByText("No active personal API keys")).toBeTruthy();
  });
});

describe("an empty organization ID segment", () => {
  test.each(["/orgs//requests", "/orgs//members"])(
    "shows the not-found page at %s and reads no organization",
    async (path) => {
      const mock = createMockTransport();
      const organizationReads: unknown[] = [];
      const transport: Transport = {
        ...mock,
        unary(method, ...args) {
          if (method.name === OrganizationService.method.getOrganization.name)
            organizationReads.push(args[3]);
          return mock.unary(method, ...args);
        },
      };
      renderConsole(path, { transport });

      expect(
        await screen.findByRole("heading", { name: "Page not found" }),
      ).toBeTruthy();
      await settle();
      expect(organizationReads).toEqual([]);
    },
  );
});
