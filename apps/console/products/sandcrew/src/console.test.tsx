// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  createConnectQueryKey,
  TransportProvider,
} from "@connectrpc/connect-query";
import {
  AgentActivity,
  ConfigOptionCategory,
  ConfigOptionSchema,
  ConfigOptionValueSchema,
  type ConfigOption,
  InputRejectionReason,
  PermissionOptionKind,
  PermissionResponseSchema,
  PermissionOptionSchema,
  PermissionOutcome,
  SessionModeSchema,
  StopReason,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import {
  AgentVendor,
  CredentialScope,
  GuestOs,
  PermissionMode,
  Role,
  SessionEndReason,
  SessionState,
  VendorCredentialKind,
} from "@delino/sandcrew-protos/v1/common_pb";
import {
  CredentialService,
  ListSessionSecretsResponseSchema,
  ListVendorCredentialsResponseSchema,
  SessionSecretSchema,
  VendorCredentialSchema,
} from "@delino/sandcrew-protos/v1/credential_pb";
import {
  DeletePushSubscriptionResponseSchema,
  ListPushSubscriptionsResponseSchema,
  NotificationService,
  PushSubscriptionSchema,
} from "@delino/sandcrew-protos/v1/notification_pb";
import {
  GetOrganizationSettingsResponseSchema,
  ListRunnerProfilesResponseSchema,
  OrganizationSchema,
  OrganizationService,
  RunnerProfileSchema,
  UpdateOrganizationSettingsResponseSchema,
  type GetOrganizationSettingsResponse,
  type Organization,
} from "@delino/sandcrew-protos/v1/organization_pb";
import {
  GetAgentOptionsResponseSchema,
  ListSessionEventsResponseSchema,
  SessionSchema,
  SessionService,
  TranscriptEventSchema,
  WatchSessionResponseSchema,
  WatchSessionsResponseSchema,
  type GetSessionResponse,
  type ListSessionEventsResponse,
  type ListSessionsRequest,
  type ListSessionsResponse,
  type Session,
  type TranscriptEvent,
  type WatchSessionResponse,
  type WatchSessionsResponse,
} from "@delino/sandcrew-protos/v1/session_pb";
import { create, isMessage } from "@bufbuild/protobuf";
import { TimestampSchema } from "@bufbuild/protobuf/wkt";
import { shortIdText } from "delino-ui/short-id";
import {
  focusManager,
  onlineManager,
  QueryClient,
  QueryClientProvider,
} from "@tanstack/react-query";
import { useLayoutEffect } from "react";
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
  allPagesKey,
  createQueryClient,
  invalidateServices,
  uuidV7,
} from "./api.ts";
import { QUERY_STALE_TIME_MS } from "../../../src/shared/query-client.ts";
import { Console, OrgPage } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { ChatItemView } from "./components/chat-items.tsx";
import { MAX_AUTH_JSON_BYTES } from "./components/credentials.tsx";
import { OrgContextProvider, OrgShell } from "./components/shell.tsx";
import { AuthMode } from "./config.ts";
import { formatTime } from "./format.ts";
import { ChatItemKind, type PermissionItem } from "./transcript.ts";
import {
  createMockTransport,
  LONG_UNKNOWN_UPDATE_JSON,
  MOCK_IDS,
  MOCK_OTHER_USER,
  MOCK_USER,
  type MockTransportOptions,
  SESSION_LIMIT_MESSAGE,
} from "./mock/mock-api.ts";
import { NewSessionDraftProvider } from "./new-session-draft.tsx";
import { TranscriptView } from "./pages/session-chat.tsx";
import { UserSettingsPage } from "./pages/settings-user.tsx";
import {
  Link,
  type Mount,
  RouterProvider,
  sessionPath,
  useRouter,
} from "./router.tsx";
import {
  readSelectedOrganization,
  writeSelectedOrganization,
} from "./storage.ts";
import { STREAM_IDLE_TIMEOUT_MS, usePageVisible } from "./streams.ts";
import { QueryClientTracker } from "./testing/query-client-teardown.ts";
import { buildTranscript } from "./transcript.ts";
import { bytesToBase64Url, type PushEnvironment } from "./web-push.ts";

const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

const ACME = MOCK_IDS.acme;

function auth(signedIn = true): Auth {
  return {
    isLoading: false,
    isAuthenticated: signedIn,
    userId: signedIn ? MOCK_USER : undefined,
    signIn: async () => {},
    signInFailed: false,
    signOutFailed: false,
    signOut: async () => {},
    getAccessToken: async () => "token",
  };
}

const queryClients = new QueryClientTracker();

function testQueryClient() {
  return queryClients.track(
    new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    }),
  );
}

/**
 * Whether a field is blocked by its own `disabled` attribute or by a disabled
 * ancestor fieldset. happy-dom does not apply the fieldset rule to `:disabled`,
 * so the helper reads the attributes that a browser applies the rule to.
 */
function isDisabled(element: Element): boolean {
  return (
    (element as HTMLInputElement).disabled ||
    element.closest("fieldset[disabled]") !== null
  );
}

/** Holds a scripted response until the test releases it. */
function holdResponse() {
  let resolve!: () => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<void>((finish, fail) => {
    resolve = finish;
    reject = fail;
  });
  return { promise, resolve, reject };
}

/** Records the RPC names that a transport received. */
function recording(transport: Transport) {
  const calls: { method: string; input: unknown }[] = [];
  const recorded: Transport = {
    ...transport,
    async unary(method, signal, timeout, header, input, contextValues) {
      calls.push({ method: method.name, input });
      return transport.unary(
        method,
        signal,
        timeout,
        header,
        input,
        contextValues,
      );
    },
  };
  return { transport: recorded, calls };
}

const INCOMPLETE_REPLY_MESSAGE =
  "The service did not return the new session. Check the session list, then try again.";

/**
 * A transport whose reply to one method carries the given session (`undefined`
 * omits it), the way an incomplete reply of the service does.
 */
function withReplySession(
  base: Transport,
  methodName: string,
  session: Session | undefined,
): Transport {
  return {
    ...base,
    async unary(method, ...rest) {
      const response = await base.unary(method, ...rest);
      if (method.name !== methodName) return response;
      return {
        ...response,
        message: { ...(response.message as object), session },
      } as never;
    },
  };
}

function renderConsole(
  path: string,
  options: {
    mock?: MockTransportOptions;
    queryClient?: QueryClient;
    transport?: Transport;
    signedIn?: boolean;
  } = {},
) {
  window.history.replaceState(null, "", path);
  const transport =
    options.transport ??
    createMockTransport({ agentStepMs: 5, ...options.mock });
  const queryClient = queryClients.track(
    options.queryClient ?? testQueryClient(),
  );
  render(
    <AuthContextProvider value={auth(options.signedIn)}>
      <Console
        config={config}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
  return transport;
}

/**
 * Renders the organization pages under a Console mount, as the embed does,
 * without the shell.
 */
function renderMountedPages(path: string, mount: Mount, transport: Transport) {
  window.history.replaceState(null, "", path);
  const organization = create(OrganizationSchema, {
    organizationId: mount.organizationId,
    name: "Acme Robotics",
    callerRole: Role.OWNER,
  });
  function Page() {
    const { route } = useRouter();
    return "organizationId" in route ? <OrgPage route={route} /> : null;
  }
  render(
    <AuthContextProvider value={auth()}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={testQueryClient()}>
          <NewSessionDraftProvider>
            <RouterProvider mount={mount}>
              <OrgContextProvider
                value={{
                  organizationId: mount.organizationId,
                  organization,
                  role: Role.OWNER,
                  userId: MOCK_USER,
                  leaveOnNotFound: () => false,
                }}
              >
                <Page />
              </OrgContextProvider>
            </RouterProvider>
          </NewSessionDraftProvider>
        </QueryClientProvider>
      </TransportProvider>
    </AuthContextProvider>,
  );
}

/**
 * Renders organization pages under the real mounted shell, as the embed does.
 */
function renderMountedOrganization(
  path: string,
  mount: Mount,
  transport: Transport,
) {
  window.history.replaceState(null, "", path);
  function Page() {
    const { route } = useRouter();
    return "organizationId" in route ? <OrgPage route={route} /> : null;
  }
  render(
    <AuthContextProvider value={auth()}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={testQueryClient()}>
          <NewSessionDraftProvider>
            <RouterProvider mount={mount}>
              <OrgShell organizationId={mount.organizationId}>
                <Page />
              </OrgShell>
            </RouterProvider>
          </NewSessionDraftProvider>
        </QueryClientProvider>
      </TransportProvider>
    </AuthContextProvider>,
  );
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

async function type(element: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

async function choose(combobox: HTMLElement, option: string) {
  await click(combobox);
  await click(await screen.findByRole("option", { name: option }));
}

/** Everything that the console keeps in browser storage. */
function storedText(): string {
  return JSON.stringify({ ...window.sessionStorage, ...window.localStorage });
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  // Unmount first, so that no observer starts a fetch or a GC timer again.
  cleanup();
  await queryClients.dispose();
});

/** A ListOrganizations response with the given rows and continuation token. */
function organizationsPage(
  method: { parent: unknown },
  organizations: Organization[],
  nextPageToken: string,
) {
  return {
    method,
    header: new Headers(),
    trailer: new Headers(),
    stream: false,
    service: method.parent,
    message: {
      $typeName: "delino.sandcrew.v1.ListOrganizationsResponse",
      organizations,
      nextPageToken,
    },
  } as never;
}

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

describe("session list", () => {
  test("lists the caller's sessions with states and end reasons", async () => {
    renderConsole(`/orgs/${ACME}/sessions`);
    const list = await screen.findByRole("list", { name: "Sessions" });
    expect(within(list).getByText("Fix the flaky upload test")).toBeTruthy();
    expect(within(list).getByText("Waiting for input")).toBeTruthy();
    expect(within(list).getByText("Paused")).toBeTruthy();
    expect(within(list).getByText("Ended: The agent exited")).toBeTruthy();
    expect(within(list).getByText("Disconnected")).toBeTruthy();
    expect(
      within(list).getByText(
        /^The sandbox will be deleted on .* unless the session resumes\./,
      ),
    ).toBeTruthy();
    expect(within(list).queryByText("Refactor the billing module")).toBeNull();
  });

  test("shows other members' sessions with All sessions and remembers the filter", async () => {
    renderConsole(`/orgs/${ACME}/sessions`);
    await screen.findByRole("list", { name: "Sessions" });
    await click(screen.getByRole("radio", { name: "All sessions" }));
    const list = await screen.findByRole("list", { name: "Sessions" });
    await waitFor(() =>
      expect(
        within(list).getByText("Refactor the billing module"),
      ).toBeTruthy(),
    );
    expect(
      within(list).getAllByText(new RegExp(MOCK_OTHER_USER)).length,
    ).toBeGreaterThan(0);
    expect(window.localStorage.getItem("sandcrew.session-filter")).toBe("all");
  });

  test("shows each other session owner's id with All sessions", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const sessions = [
      create(SessionSchema, {
        sessionId: "teammate-a-session",
        organizationId: ACME,
        ownerUserId: "teammate-a",
        label: "Teammate A session",
        vendor: AgentVendor.CLAUDE_CODE,
        state: SessionState.DISCONNECTED,
      }),
      create(SessionSchema, {
        sessionId: "teammate-b-session",
        organizationId: ACME,
        ownerUserId: "teammate-b",
        label: "Teammate B session",
        vendor: AgentVendor.OPENAI_CODEX,
        state: SessionState.ENDED,
      }),
    ];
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

    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("list", { name: "Sessions" });
    await click(screen.getByRole("radio", { name: "All sessions" }));
    const list = await screen.findByRole("list", { name: "Sessions" });

    expect(within(list).getByText(/teammate-a/)).toBeTruthy();
    expect(within(list).getByText(/teammate-b/)).toBeTruthy();
  });

  test("gives untitled session links their date and short ID with All sessions", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const entries = [
      {
        sessionId: "untitled-session-a",
        createdAt: create(TimestampSchema, { seconds: 1798535700n }),
      },
      {
        sessionId: "untitled-session-b",
        createdAt: create(TimestampSchema, { seconds: 1798626600n }),
      },
    ];
    const sessions = entries.map(({ sessionId, createdAt }) =>
      create(SessionSchema, {
        sessionId,
        organizationId: ACME,
        ownerUserId: MOCK_OTHER_USER,
        label: "",
        vendor: AgentVendor.CLAUDE_CODE,
        state: SessionState.DISCONNECTED,
        createdAt,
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

    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("list", { name: "Sessions" });
    await click(screen.getByRole("radio", { name: "All sessions" }));
    const list = await screen.findByRole("list", { name: "Sessions" });
    await waitFor(() =>
      expect(
        within(list).getAllByRole("link", { name: /^Untitled session/ }),
      ).toHaveLength(2),
    );

    const links = within(list).getAllByRole("link", {
      name: /^Untitled session/,
    });
    for (const { sessionId, createdAt } of entries) {
      const label = links
        .map((link) => link.getAttribute("aria-label") ?? "")
        .find((value) => value.includes(shortIdText(sessionId)));
      expect(label).toContain("Untitled session");
      expect(label).toContain(formatTime(createdAt, "en"));
      expect(label).toContain(MOCK_OTHER_USER);
    }
    expect(
      new Set(links.map((link) => link.getAttribute("aria-label"))).size,
    ).toBe(2);
  });

  test("shows changes missed before the list stream reconnects", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let watches = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "ListSessions" && watches > 1) {
          const { sessions } = response.message as ListSessionsResponse;
          const first = sessions[0]!;
          sessions[0] = { ...first, label: "Updated before reconnect" };
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSessions" || ++watches > 1) return response;
        // The first stream fails after its first response.
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              throw new ConnectError("connection reset", Code.Unavailable);
            }
          })(),
        };
      },
    };
    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("list", { name: "Sessions" });
    expect(
      await screen.findByText(
        "Updated before reconnect",
        {},
        {
          timeout: 3000,
        },
      ),
    ).toBeTruthy();
  });

  test.each([
    "missing",
    "listed",
    "another owner",
    "deleted",
    "cached",
    "failed",
  ] as const)(
    "reconciles a %s session received during the first list fetch",
    async (scenario) => {
      const base = createMockTransport();
      const initialSnapshot = holdResponse();
      const releaseSnapshot = holdResponse();
      const publishChanges = holdResponse();
      const changesDelivered = holdResponse();
      const queryClient = testQueryClient();
      const created = create(SessionSchema, {
        sessionId: "new-session",
        organizationId: ACME,
        ownerUserId: scenario === "another owner" ? "another-user" : MOCK_USER,
        label: "Created during the first fetch",
        vendor: AgentVendor.CLAUDE_CODE,
        state: SessionState.QUEUED,
      });
      let listRequests = 0;
      const transport: Transport = {
        ...base,
        async unary(method, ...args) {
          if (method.name !== "ListSessions")
            return base.unary(method, ...args);
          const request = ++listRequests;
          const response = await base.unary(method, ...args);
          const page = response.message as ListSessionsResponse;
          if (request === 1) initialSnapshot.resolve();
          if (request <= 2) await releaseSnapshot.promise;
          if (request === 2 && scenario === "failed") {
            throw new ConnectError(
              "sessions are unavailable",
              Code.Unavailable,
            );
          }
          if (request > 2 || (request === 2 && scenario === "listed")) {
            page.sessions.unshift(
              request === 2 ? { ...created, label: "Stale title" } : created,
            );
          }
          return response;
        },
        async stream(method, ...args) {
          const response = await base.stream(method, ...args);
          if (method.name !== "WatchSessions") return response;
          return {
            ...response,
            message: (async function* () {
              await initialSnapshot.promise;
              for await (const keepalive of response.message) {
                yield keepalive;
                await publishChanges.promise;
                yield create(WatchSessionsResponseSchema, {
                  event: { case: "session", value: created },
                }) as unknown as typeof keepalive;
                if (scenario === "deleted") {
                  yield create(WatchSessionsResponseSchema, {
                    event: {
                      case: "sessionDeleted",
                      value: { sessionId: created.sessionId },
                    },
                  }) as unknown as typeof keepalive;
                }
                changesDelivered.resolve();
              }
            })(),
          };
        },
      };
      const queryKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport,
        cardinality: "infinite",
      });
      const waitForIdle = () =>
        waitFor(() =>
          expect(
            queryClient.getQueryCache().find({ queryKey, exact: false })?.state
              .fetchStatus,
          ).toBe("idle"),
        );
      try {
        renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
        await waitFor(() => expect(listRequests).toBe(2));
        if (scenario === "cached") {
          await act(async () => releaseSnapshot.resolve());
          await screen.findByRole("list", { name: "Sessions" });
          await waitForIdle();
        }
        await act(async () => {
          publishChanges.resolve();
          await changesDelivered.promise;
        });
        expect(listRequests).toBe(scenario === "cached" ? 3 : 2);
        await act(async () => releaseSnapshot.resolve());
        if (scenario === "failed") {
          const retry = await screen.findByRole("button", {
            name: "Try again",
          });
          expect(listRequests).toBe(2);
          await click(retry);
        }
        const list = await screen.findByRole("list", { name: "Sessions" });
        await waitForIdle();

        const needsAnotherRequest =
          scenario === "missing" ||
          scenario === "cached" ||
          scenario === "failed";
        expect(listRequests).toBe(needsAnotherRequest ? 3 : 2);
        if (needsAnotherRequest || scenario === "listed") {
          expect(within(list).getAllByRole("link")[0]?.textContent).toBe(
            created.label,
          );
        } else {
          expect(
            within(list).queryByRole("link", { name: created.label }),
          ).toBeNull();
        }
      } finally {
        initialSnapshot.resolve();
        releaseSnapshot.resolve();
        publishChanges.resolve();
      }
    },
  );

  test("reconciles the selected list when only another filter caches the live session", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    // Pick the row by id: the mock lists sessions newest first by a creation
    // time that is read from the clock per seeded session, so the first row
    // changes (and can have an empty label) when the clock ticks mid-seed.
    const row = (
      await createClient(SessionService, base).listSessions({
        organizationId: ACME,
        pageSize: 50,
      })
    ).sessions.find((s) => s.sessionId === MOCK_IDS.activeSession);
    expect(row?.label).toBeTruthy();
    const target = create(SessionSchema, { ...row!, ownerUserId: MOCK_USER });
    // My sessions omits the row while a refresh fails, as after a transient error.
    let hideFromMine = true;
    const publish = holdResponse();
    let mineRequests = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...args) {
        const response = await base.unary(method, ...args);
        if (method.name !== "ListSessions") return response;
        const input = args[3] as Partial<ListSessionsRequest>;
        if (input.owner?.case === "ownedByCaller") {
          mineRequests++;
          if (hideFromMine) {
            const page = response.message as ListSessionsResponse;
            page.sessions = page.sessions.filter(
              (s) => s.sessionId !== target.sessionId,
            );
          }
        }
        return response;
      },
      async stream(method, ...args) {
        const response = await base.stream(method, ...args);
        if (method.name !== "WatchSessions") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const keepalive of response.message) {
              yield keepalive;
              await publish.promise;
              yield create(WatchSessionsResponseSchema, {
                event: { case: "session", value: target },
              }) as unknown as typeof keepalive;
            }
          })(),
        };
      },
    };
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport });
      await screen.findByRole("list", { name: "Sessions" });
      await click(screen.getByRole("radio", { name: "All sessions" }));
      await waitFor(() =>
        expect(
          screen.getByRole("list", { name: "Sessions" }).textContent,
        ).toContain(target.label),
      );
      await click(screen.getByRole("radio", { name: "My sessions" }));
      await waitFor(() =>
        expect(
          screen.getByRole("list", { name: "Sessions" }).textContent,
        ).not.toContain(target.label),
      );
      await new Promise((resolve) => setTimeout(resolve, 100));
      const before = mineRequests;
      hideFromMine = false;
      await act(async () => publish.resolve());
      await waitFor(() => expect(mineRequests).toBeGreaterThan(before));
      await waitFor(() =>
        expect(
          screen.getByRole("list", { name: "Sessions" }).textContent,
        ).toContain(target.label),
      );
    } finally {
      publish.resolve();
    }
  });

  test("keeps a streamed deletion from the first page while loading another page", async () => {
    const base = createMockTransport({ singleRowListPages: true });
    const client = createClient(SessionService, base);
    const queryClient = testQueryClient();
    let releaseContinuation = () => {};
    const held = new Promise<void>((resolve) => {
      releaseContinuation = resolve;
    });
    let continuationStarted = false;
    let firstSessionId = "";
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "ListSessions") {
          const input = rest[3] as Partial<ListSessionsRequest>;
          if (!input.pageToken) {
            firstSessionId = (response.message as ListSessionsResponse)
              .sessions[0]!.sessionId;
          } else {
            continuationStarted = true;
            await held;
          }
        }
        return response;
      },
    };
    const queryKey = createConnectQueryKey({
      schema: SessionService.method.listSessions,
      input: { organizationId: ACME },
      transport,
      cardinality: "infinite",
    });
    const fetchStatus = () =>
      queryClient.getQueryCache().find({ queryKey, exact: false })?.state
        .fetchStatus;
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      const list = await screen.findByRole("list", { name: "Sessions" });
      const title = within(list).getByRole("link").textContent!;
      await waitFor(() => expect(fetchStatus()).toBe("idle"));

      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(continuationStarted).toBe(true));
      await act(async () => {
        await client.deleteSession({
          organizationId: ACME,
          sessionId: firstSessionId,
        });
      });
      await waitFor(() =>
        expect(screen.queryByRole("link", { name: title })).toBeNull(),
      );
      expect(fetchStatus()).toBe("fetching");

      await act(async () => releaseContinuation());
      await screen.findByRole("list", { name: "Sessions" });
      await waitFor(() => expect(fetchStatus()).toBe("idle"));
      expect(screen.queryByRole("link", { name: title })).toBeNull();

      // Following every remaining continuation after the deletion loads each
      // remaining session once.
      for (let pages = 0; pages < 20; pages++) {
        const more = screen.queryByRole("button", { name: "Show more" });
        if (more === null) break;
        await click(more);
        await waitFor(() => expect(fetchStatus()).toBe("idle"));
      }
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      const loaded = within(
        screen.getByRole("list", { name: "Sessions" }),
      ).getAllByRole("link");
      const remaining: string[] = [];
      let token = "";
      do {
        const page = await client.listSessions({
          organizationId: ACME,
          owner: { case: "ownedByCaller", value: true },
          pageToken: token,
        });
        remaining.push(...page.sessions.map((row) => row.sessionId));
        token = page.nextPageToken;
      } while (token !== "");
      expect(remaining).not.toContain(firstSessionId);
      expect(loaded.map((link) => link.getAttribute("href")).sort()).toEqual(
        remaining.map((id) => sessionPath(ACME, id)).sort(),
      );
    } finally {
      releaseContinuation();
    }
  });

  test("keeps a held continuation when a matching uncached change arrives", async () => {
    const base = createMockTransport({ singleRowListPages: true });
    const client = createClient(SessionService, base);
    const queryClient = testQueryClient();
    const held = holdResponse();
    const watchEvent = holdResponse();
    let continuationStarted = false;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "ListSessions") {
          const input = rest[3] as Partial<ListSessionsRequest>;
          if (input.pageToken) {
            continuationStarted = true;
            await held.promise;
          }
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSessions") return response;
        // Only the first response arrives before the test releases the rest.
        return {
          ...response,
          message: (async function* () {
            let delivered = 0;
            for await (const message of response.message) {
              if (delivered++ > 0) await watchEvent.promise;
              yield message;
            }
          })(),
        };
      },
    };
    const queryKey = createConnectQueryKey({
      schema: SessionService.method.listSessions,
      input: { organizationId: ACME },
      transport,
      cardinality: "infinite",
    });
    const listState = () =>
      queryClient.getQueryCache().find({ queryKey, exact: false })?.state;
    const fetchStatus = () => listState()?.fetchStatus;
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      const list = await screen.findByRole("list", { name: "Sessions" });
      await waitFor(() => expect(fetchStatus()).toBe("idle"));
      expect(within(list).getAllByRole("link")).toHaveLength(1);

      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(continuationStarted).toBe(true));
      // A new session is not in the cached pages, so the list reconciles.
      await act(async () => {
        await client.createSession({
          organizationId: ACME,
          runnerProfileId: MOCK_IDS.linuxProfile,
          label: "Held continuation",
          firstMessage: "hello",
          vendor: AgentVendor.CLAUDE_CODE,
          clientRequestId: uuidV7(),
        });
      });
      // Control: the change is not delivered yet, so nothing reconciled.
      await settle();
      expect(listState()).toMatchObject({
        isInvalidated: false,
        fetchStatus: "fetching",
      });
      await act(async () => watchEvent.resolve());
      // The reconciliation met the continuation while it was still held.
      await waitFor(() =>
        expect(listState()).toMatchObject({
          isInvalidated: true,
          fetchStatus: "fetching",
        }),
      );
      await act(async () => held.resolve());
      await waitFor(() => expect(fetchStatus()).toBe("idle"));
      await waitFor(() =>
        expect(
          screen.getByRole("list", { name: "Sessions" }).textContent,
        ).toContain("Held continuation"),
      );
      // The continuation page stays: the click was not discarded.
      expect(
        within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
          "link",
        ),
      ).toHaveLength(2);
    } finally {
      watchEvent.resolve();
      held.resolve();
    }
  });

  test.each(["healthy", "failed"] as const)(
    "reconciles a live session after a held continuation settles %s",
    async (outcome) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const queryClient = testQueryClient();
      const makeSession = (sessionId: string, label: string) =>
        create(SessionSchema, {
          sessionId,
          organizationId: ACME,
          ownerUserId: MOCK_USER,
          label,
          vendor: AgentVendor.CLAUDE_CODE,
          state: SessionState.ENDED,
        });
      const sessions = Array.from({ length: 51 }, (_, index) =>
        makeSession(`seed-${index}`, `Seed session ${index}`),
      );
      const arrived = makeSession("live-arrival", "New live session");
      const held = holdResponse();
      const publish = holdResponse();
      const state = {
        failContinuation: outcome === "failed",
        firstPages: 0,
        continuations: [] as string[],
      };
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          const response = await base.unary(method, ...rest);
          if (method.name !== "ListSessions") return response;
          const input = rest[3] as Partial<ListSessionsRequest>;
          const token = input.pageToken ?? "";
          const page = response.message as ListSessionsResponse;
          const pageSize = input.pageSize || 50;
          let start = 0;
          if (token !== "") {
            const last = sessions.findIndex((row) => row.sessionId === token);
            start = last === -1 ? sessions.length : last + 1;
          }
          const rows = sessions.slice(start, start + pageSize);
          page.sessions = rows;
          page.nextPageToken =
            start + rows.length < sessions.length
              ? rows[rows.length - 1]!.sessionId
              : "";
          if (token === "") {
            state.firstPages++;
            return response;
          }
          state.continuations.push(token);
          await held.promise;
          if (state.failContinuation) {
            throw new ConnectError("continuation failed", Code.Internal);
          }
          return response;
        },
        async stream(method, ...rest) {
          const response = await base.stream(method, ...rest);
          if (method.name !== "WatchSessions") return response;
          return {
            ...response,
            message: (async function* () {
              let sent = false;
              for await (const keepalive of response.message) {
                yield keepalive;
                await publish.promise;
                if (sent) continue;
                sent = true;
                yield create(WatchSessionsResponseSchema, {
                  event: { case: "session", value: arrived },
                }) as unknown as typeof keepalive;
              }
            })(),
          };
        },
      };
      const queryKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport,
        cardinality: "infinite",
      });
      const listQuery = () =>
        queryClient.getQueryCache().find({ queryKey, exact: false });
      const listText = () =>
        screen.getByRole("list", { name: "Sessions" }).textContent;
      const rows = () =>
        within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
          "link",
        );
      try {
        renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
        await screen.findByRole("list", { name: "Sessions" });
        expect(rows()).toHaveLength(50);
        // The first change stream reconciles the initial first page.
        await waitFor(() => expect(state.firstPages).toBeGreaterThan(1));
        await waitFor(() =>
          expect(listQuery()?.state.fetchStatus).toBe("idle"),
        );
        const firstPagesBefore = state.firstPages;

        await click(screen.getByRole("button", { name: "Show more" }));
        await waitFor(() => expect(state.continuations).toEqual(["seed-49"]));
        // The live session joins the first page while the continuation waits.
        sessions.unshift(arrived);
        await act(async () => publish.resolve());
        await waitFor(() =>
          expect(listQuery()?.state).toMatchObject({
            isInvalidated: true,
            fetchStatus: "fetching",
          }),
        );

        await act(async () => held.resolve());
        if (outcome === "healthy") {
          await waitFor(() => expect(rows()).toHaveLength(52));
          expect(
            screen.queryByRole("button", { name: "Try again" }),
          ).toBeNull();
        } else {
          await waitFor(() => {
            expect(rows()).toHaveLength(50);
            expect(listText()).toContain("New live session");
            expect(
              screen.getByRole("button", { name: "Try again" }),
            ).toBeTruthy();
          });
          expect(
            screen.queryByRole("button", { name: "Show more" }),
          ).toBeNull();
          expect(state.continuations).toEqual(["seed-49"]);
          state.failContinuation = false;
          await click(screen.getByRole("button", { name: "Try again" }));
        }
        await waitFor(() => expect(rows()).toHaveLength(52));
        await waitFor(() =>
          expect(listQuery()?.state.fetchStatus).toBe("idle"),
        );
        expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
        expect(state.firstPages).toBe(firstPagesBefore + 1);
        expect(state.continuations).toEqual(["seed-49", "seed-48"]);
        const hrefs = rows().map((link) => link.getAttribute("href"));
        expect(new Set(hrefs).size).toBe(52);
        expect(hrefs.sort()).toEqual(
          sessions.map((row) => sessionPath(ACME, row.sessionId)).sort(),
        );
      } finally {
        held.resolve();
        publish.resolve();
      }
    },
  );

  test("keeps a held continuation when a replacement watch reconciles the list", async () => {
    const base = createMockTransport({ singleRowListPages: true });
    const queryClient = testQueryClient();
    const held = holdResponse();
    const watchResponse = holdResponse();
    let continuationStarted = false;
    let watches = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "ListSessions") {
          const input = rest[3] as Partial<ListSessionsRequest>;
          if (input.pageToken) {
            continuationStarted = true;
            await held.promise;
          }
        }
        return response;
      },
      async stream(method, ...rest) {
        if (method.name === "WatchSessions") {
          watches++;
          // The first stream fails at once, so a replacement opens later.
          if (watches === 1)
            throw new ConnectError("unavailable", Code.Unavailable);
        }
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSessions") return response;
        // The replacement responds only when the test releases it.
        return {
          ...response,
          message: (async function* () {
            await watchResponse.promise;
            yield* response.message;
          })(),
        };
      },
    };
    const queryKey = createConnectQueryKey({
      schema: SessionService.method.listSessions,
      input: { organizationId: ACME },
      transport,
      cardinality: "infinite",
    });
    const listState = () =>
      queryClient.getQueryCache().find({ queryKey, exact: false })?.state;
    const fetchStatus = () => listState()?.fetchStatus;
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      const list = await screen.findByRole("list", { name: "Sessions" });
      await waitFor(() => expect(fetchStatus()).toBe("idle"));
      expect(within(list).getAllByRole("link")).toHaveLength(1);

      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(continuationStarted).toBe(true));
      await waitFor(() => expect(watches).toBeGreaterThan(1), {
        timeout: 5_000,
      });
      // Control: the replacement has not responded, so nothing reconciled.
      await settle();
      expect(listState()).toMatchObject({
        isInvalidated: false,
        fetchStatus: "fetching",
      });
      // The replacement stream confirms its subscription while the page loads.
      await act(async () => watchResponse.resolve());
      await waitFor(() =>
        expect(listState()).toMatchObject({
          isInvalidated: true,
          fetchStatus: "fetching",
        }),
      );
      await act(async () => held.resolve());
      await waitFor(() => expect(fetchStatus()).toBe("idle"));
      await waitFor(() =>
        expect(
          within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
            "link",
          ),
        ).toHaveLength(2),
      );
    } finally {
      watchResponse.resolve();
      held.resolve();
    }
  });

  test("keeps an offline-paused continuation when a change reconciles the list", async () => {
    const base = createMockTransport({ singleRowListPages: true });
    const client = createClient(SessionService, base);
    const queryClient = testQueryClient();
    const pageTokens: string[] = [];
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessions") {
          const input = rest[3] as Partial<ListSessionsRequest>;
          if (input.pageToken) pageTokens.push(input.pageToken);
        }
        return base.unary(method, ...rest);
      },
    };
    const queryKey = createConnectQueryKey({
      schema: SessionService.method.listSessions,
      input: { organizationId: ACME },
      transport,
      cardinality: "infinite",
    });
    const listQuery = () =>
      queryClient.getQueryCache().find({ queryKey, exact: false });
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      const list = await screen.findByRole("list", { name: "Sessions" });
      await waitFor(() => expect(listQuery()?.state.fetchStatus).toBe("idle"));
      expect(within(list).getAllByRole("link")).toHaveLength(1);

      // The browser goes offline: the click pauses the continuation fetch.
      await act(async () => onlineManager.setOnline(false));
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() =>
        expect(listQuery()?.state.fetchStatus).toBe("paused"),
      );
      expect(pageTokens).toHaveLength(0);
      // A new session is not in the cached pages, so the list reconciles.
      await act(async () => {
        await client.createSession({
          organizationId: ACME,
          runnerProfileId: MOCK_IDS.linuxProfile,
          label: "Offline continuation",
          firstMessage: "hello",
          vendor: AgentVendor.CLAUDE_CODE,
          clientRequestId: uuidV7(),
        });
      });
      await new Promise((resolve) => setTimeout(resolve, 50));
      // The reconciliation did not cancel the paused continuation.
      expect(listQuery()?.state.fetchStatus).toBe("paused");
      expect(listQuery()?.state.fetchMeta).toMatchObject({
        fetchMore: { direction: "forward" },
      });

      await act(async () => onlineManager.setOnline(true));
      await waitFor(() => expect(listQuery()?.state.fetchStatus).toBe("idle"));
      // The continuation used the held next token ...
      expect(pageTokens.length).toBeGreaterThan(0);
      // ... and the list was refreshed after the page settled.
      await waitFor(() =>
        expect(
          screen.getByRole("list", { name: "Sessions" }).textContent,
        ).toContain("Offline continuation"),
      );
      expect(
        within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
          "link",
        ),
      ).toHaveLength(2);
    } finally {
      onlineManager.setOnline(true);
    }
  });

  test("reloads the list when its first change stream starts", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    const lists = () => calls.filter((c) => c.method === "ListSessions").length;
    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("list", { name: "Sessions" });
    // A fresh cached list from an earlier visit is not loaded again, and
    // WatchSessions does not replay the changes that it missed.
    await waitFor(() => expect(lists()).toBe(2));
  });

  test("backs off while its change stream fails before a response", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let watches = 0;
    const transport: Transport = {
      ...base,
      async stream(method, ...rest) {
        if (method.name !== "WatchSessions")
          return base.stream(method, ...rest);
        watches++;
        throw new ConnectError("unavailable", Code.Unavailable);
      },
    };
    const advance = (ms: number) =>
      act(async () => {
        await rs.advanceTimersByTimeAsync(ms);
      });

    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        renderConsole(`/orgs/${ACME}/sessions`, { transport });
      });
      await advance(0);
      expect(watches).toBe(1);

      await advance(999);
      expect(watches).toBe(1);
      await advance(1);
      expect(watches).toBe(2);

      await advance(1_999);
      expect(watches).toBe(2);
      await advance(1);
      expect(watches).toBe(3);
    } finally {
      cleanup();
      rs.useRealTimers();
    }
  });

  test("reconnects a change stream that stops delivering frames", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let watches = 0;
    const transport: Transport = {
      ...base,
      async stream(method, signal, ...rest) {
        const response = await base.stream(method, signal, ...rest);
        if (method.name !== "WatchSessions") return response;
        if (++watches > 1) return response;
        // The first stream confirms the subscription and then goes silent.
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              await new Promise<void>((resolve) =>
                signal?.addEventListener("abort", () => resolve(), {
                  once: true,
                }),
              );
              return;
            }
          })(),
        };
      },
    };
    const advance = (ms: number) =>
      act(async () => {
        await rs.advanceTimersByTimeAsync(ms);
      });
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        renderConsole(`/orgs/${ACME}/sessions`, { transport });
      });
      await advance(100);
      expect(watches).toBe(1);
      expect(screen.queryByText("Reconnecting to live updates…")).toBeNull();

      await advance(STREAM_IDLE_TIMEOUT_MS - 100);
      expect(screen.getByText("Reconnecting to live updates…")).toBeTruthy();
      expect(watches).toBe(1);

      await advance(1_000);
      expect(watches).toBe(2);
    } finally {
      cleanup();
      rs.useRealTimers();
    }
  });

  test("withholds the Live indicator until a replacement change stream sends a frame", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport: recorded, calls } = recording(base);
    const lists = () =>
      calls.filter((call) => call.method === "ListSessions").length;
    const endFirstWatch = holdResponse();
    const replacementFrame = holdResponse();
    let watches = 0;
    const transport: Transport = {
      ...recorded,
      async stream(method, signal, ...rest) {
        const response = await recorded.stream(method, signal, ...rest);
        if (method.name !== "WatchSessions") return response;
        const watch = ++watches;
        return {
          ...response,
          message: (async function* () {
            if (watch === 1) {
              for await (const message of response.message) {
                yield message;
                await endFirstWatch.promise;
                return;
              }
              return;
            }
            await replacementFrame.promise;
            for await (const message of response.message) {
              yield message;
              await new Promise<void>((resolve) => {
                if (signal?.aborted) resolve();
                else
                  signal?.addEventListener("abort", () => resolve(), {
                    once: true,
                  });
              });
              return;
            }
          })(),
        };
      },
    };
    const advance = (ms: number) =>
      act(async () => {
        await rs.advanceTimersByTimeAsync(ms);
      });
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        renderConsole(`/orgs/${ACME}/sessions`, { transport });
      });
      await advance(100);
      expect(watches).toBe(1);
      expect(screen.getByText("Live")).toBeTruthy();
      expect(lists()).toBe(2);

      // The first watch ends cleanly; its replacement stays silent.
      await act(async () => endFirstWatch.resolve());
      await advance(1_250);
      expect(watches).toBe(2);
      expect(screen.queryByText("Live")).toBeNull();
      expect(lists()).toBe(2);

      await advance(1_250);
      expect(screen.queryByText("Live")).toBeNull();
      expect(lists()).toBe(2);

      // The first frame confirms the replacement and reconciles the list.
      await act(async () => replacementFrame.resolve());
      await advance(100);
      expect(screen.getByText("Live")).toBeTruthy();
      expect(lists()).toBe(3);
    } finally {
      endFirstWatch.resolve();
      replacementFrame.resolve();
      cleanup();
      rs.useRealTimers();
    }
  });

  test("shows a stopped change stream with the sign-in action", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async stream(method, ...rest) {
        if (method.name !== "WatchSessions")
          return base.stream(method, ...rest);
        throw new ConnectError("expired", Code.Unauthenticated);
      },
    };
    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("list", { name: "Sessions" });
    expect(
      await screen.findByRole("button", { name: "Sign in with Delino" }),
    ).toBeTruthy();
  });

  test("keeps a failed first load recoverable", async () => {
    const base = createMockTransport({ failFirstSessionList: true });
    let releaseWatch = () => {};
    const held = new Promise<void>((resolve) => {
      releaseWatch = resolve;
    });
    let registered = false;
    const { transport, calls } = recording({
      ...base,
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSessions") return response;
        return {
          ...response,
          message: (async function* () {
            await held;
            for await (const message of response.message) {
              yield message;
              yield create(WatchSessionsResponseSchema, {
                event: {
                  case: "session",
                  value: {
                    sessionId: "unseen-session",
                    organizationId: ACME,
                    ownerUserId: MOCK_USER,
                  },
                },
              }) as never;
              registered = true;
            }
          })(),
        };
      },
    });
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport });
      const retry = await screen.findByRole("button", { name: "Try again" });
      await act(async () => releaseWatch());
      await waitFor(() => expect(registered).toBe(true));
      expect(
        calls.filter((call) => call.method === "ListSessions"),
      ).toHaveLength(1);
      await click(retry);
      expect(
        await screen.findByRole("list", { name: "Sessions" }),
      ).toBeTruthy();
    } finally {
      releaseWatch();
    }
  });

  describe("live row changes keep list failures", () => {
    /**
     * A transport that fails the Show more request or a refresh on demand and
     * publishes one watch change for the first row once released.
     */
    function failingSessionList(change: "update" | "delete") {
      const base = createMockTransport({ singleRowListPages: true });
      const publish = holdResponse();
      const state = {
        failContinuation: false,
        failRefresh: false,
        firstRow: undefined as Session | undefined,
        firstPages: 0,
        tokens: [] as string[],
      };
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          const response = await base.unary(method, ...rest);
          if (method.name !== "ListSessions") return response;
          const token =
            (rest[3] as Partial<ListSessionsRequest>).pageToken ?? "";
          if (token) {
            state.tokens.push(token);
            if (state.failContinuation) {
              throw new ConnectError("continuation failed", Code.Unavailable);
            }
          } else {
            state.firstPages++;
            if (state.failRefresh) {
              throw new ConnectError("refresh failed", Code.Unavailable);
            }
            state.firstRow ??= (
              response.message as ListSessionsResponse
            ).sessions[0];
          }
          return response;
        },
        async stream(method, ...args) {
          const response = await base.stream(method, ...args);
          if (method.name !== "WatchSessions") return response;
          return {
            ...response,
            message: (async function* () {
              let delivered = false;
              for await (const keepalive of response.message) {
                yield keepalive;
                await publish.promise;
                if (delivered) continue;
                delivered = true;
                const row = state.firstRow!;
                yield create(WatchSessionsResponseSchema, {
                  event:
                    change === "update"
                      ? {
                          case: "session",
                          value: create(SessionSchema, {
                            ...row,
                            label: "Live renamed row",
                          }),
                        }
                      : {
                          case: "sessionDeleted",
                          value: { sessionId: row.sessionId },
                        },
                }) as unknown as typeof keepalive;
              }
            })(),
          };
        },
      };
      return { transport, publish, state };
    }

    async function openFailingList(change: "update" | "delete") {
      const script = failingSessionList(change);
      const queryClient = testQueryClient();
      const queryKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport: script.transport,
        cardinality: "infinite",
      });
      renderConsole(`/orgs/${ACME}/sessions`, {
        transport: script.transport,
        queryClient,
      });
      await screen.findByRole("list", { name: "Sessions" });
      // The first change stream reloads the list once; wait for that.
      await waitFor(() => expect(script.state.firstPages).toBeGreaterThan(1));
      const idle = () =>
        queryClient.getQueryCache().find({ queryKey, exact: false })!.state
          .fetchStatus === "idle";
      await waitFor(() => expect(idle()).toBe(true));
      return { ...script, queryClient, queryKey, idle };
    }

    const listText = () =>
      screen.getByRole("list", { name: "Sessions" }).textContent;

    test.each(["update", "delete"] as const)(
      "keeps a failed Show more and its retry after a watched row %s",
      async (change) => {
        const { state, publish, idle } = await openFailingList(change);
        const rowLabel = state.firstRow!.label;
        // Load a second page first, so that deleting the first row leaves rows.
        await click(screen.getByRole("button", { name: "Show more" }));
        await waitFor(() => expect(state.tokens).toHaveLength(1));
        await waitFor(() => expect(idle()).toBe(true));
        state.failContinuation = true;
        await click(screen.getByRole("button", { name: "Show more" }));
        await screen.findByRole("button", { name: "Try again" });
        expect(state.tokens).toHaveLength(2);
        const rowsBefore = within(
          screen.getByRole("list", { name: "Sessions" }),
        ).getAllByRole("link").length;
        const requestsBefore = state.firstPages + state.tokens.length;

        await act(async () => publish.resolve());
        if (change === "update") {
          await waitFor(() => expect(listText()).toContain("Live renamed row"));
        } else {
          await waitFor(() => expect(listText()).not.toContain(rowLabel));
        }
        expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
        expect(state.firstPages + state.tokens.length).toBe(requestsBefore);

        state.failContinuation = false;
        await click(screen.getByRole("button", { name: "Try again" }));
        await waitFor(() => expect(idle()).toBe(true));
        // The retry asked for the page that failed and appended it.
        expect(state.tokens).toHaveLength(3);
        expect(state.tokens[2]).toBe(state.tokens[1]);
        expect(state.tokens[1]).not.toBe(state.tokens[0]);
        await waitFor(() =>
          expect(
            within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
              "link",
            ),
          ).toHaveLength(change === "update" ? rowsBefore + 1 : rowsBefore),
        );
        expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      },
    );

    test("keeps a failed background refresh and its retry after a watched row update", async () => {
      const { state, publish, queryClient, queryKey, idle } =
        await openFailingList("update");
      state.failRefresh = true;
      await act(async () => {
        await queryClient.refetchQueries({ queryKey });
      });
      await screen.findByText(/refresh failed/i);
      const requestsBefore = state.firstPages;

      await act(async () => publish.resolve());
      await waitFor(() => expect(listText()).toContain("Live renamed row"));
      expect(screen.getByText(/refresh failed/i)).toBeTruthy();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(state.firstPages).toBe(requestsBefore);

      state.failRefresh = false;
      await click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(idle()).toBe(true));
      expect(state.firstPages).toBe(requestsBefore + 1);
      await waitFor(() =>
        expect(screen.queryByText(/refresh failed/i)).toBeNull(),
      );
    });

    test("clears no failure of a healthy list after a watched row update", async () => {
      const { state, publish } = await openFailingList("update");
      const requestsBefore = state.firstPages;
      await act(async () => publish.resolve());
      await waitFor(() => expect(listText()).toContain("Live renamed row"));
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      expect(screen.getByRole("button", { name: "Show more" })).toBeTruthy();
      expect(state.firstPages).toBe(requestsBefore);
    });
    /**
     * A transport whose All sessions first page holds two rows and a next
     * token, with a local WatchSessions stream that the test publishes to.
     */
    function repeatedSnapshotSessionList() {
      const base = createMockTransport({ agentStepMs: 5 });
      const state = {
        failContinuation: false,
        failRefresh: false,
        firstPages: 0,
        tokens: [] as string[],
        rows: [] as Session[],
        delivered: 0,
      };
      const pending: Session[] = [];
      let wake: (() => void) | undefined;
      const publish = (session: Session) => {
        pending.push(session);
        const resolve = wake;
        wake = undefined;
        resolve?.();
      };
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name !== "ListSessions") {
            return base.unary(method, ...rest);
          }
          const token =
            (rest[3] as Partial<ListSessionsRequest>).pageToken ?? "";
          if (token) {
            state.tokens.push(token);
            if (state.failContinuation) {
              throw new ConnectError("continuation failed", Code.Unavailable);
            }
          } else {
            state.firstPages++;
            if (state.failRefresh) {
              throw new ConnectError("refresh failed", Code.Unavailable);
            }
          }
          const response = await base.unary(method, ...rest);
          if (token) return response;
          const rows = (
            response.message as ListSessionsResponse
          ).sessions.slice(0, 2);
          state.rows = rows;
          return {
            ...response,
            message: {
              ...(response.message as ListSessionsResponse),
              sessions: rows,
              nextPageToken: "next-page",
            },
          } as never;
        },
        async stream(method, ...rest) {
          const response = await base.stream(method, ...rest);
          if (method.name !== "WatchSessions") return response;
          const signal = rest[0] as AbortSignal;
          const wakeOnAbort = () => {
            const resolve = wake;
            wake = undefined;
            resolve?.();
          };
          signal.addEventListener("abort", wakeOnAbort, { once: true });
          const message = (async function* () {
            try {
              yield create(WatchSessionsResponseSchema, {
                event: { case: "keepalive", value: {} },
              });
              for (;;) {
                if (signal.aborted) return;
                if (pending.length === 0) {
                  await new Promise<void>((resolve) => {
                    wake = resolve;
                  });
                  continue;
                }
                const session = pending.shift()!;
                yield create(WatchSessionsResponseSchema, {
                  event: { case: "session", value: session },
                });
                // The consumer pulls again only after it applies the event.
                state.delivered++;
              }
            } finally {
              signal.removeEventListener("abort", wakeOnAbort);
            }
          })();
          return {
            ...response,
            message: message as unknown as typeof response.message,
          };
        },
      };
      return { transport, state, publish };
    }

    async function openRepeatedSnapshotList() {
      window.localStorage.setItem("sandcrew.session-filter", "all");
      const script = repeatedSnapshotSessionList();
      const queryClient = testQueryClient();
      const queryKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport: script.transport,
        cardinality: "infinite",
      });
      renderConsole(`/orgs/${ACME}/sessions`, {
        transport: script.transport,
        queryClient,
      });
      const list = await screen.findByRole("list", { name: "Sessions" });
      expect(within(list).getAllByRole("link")).toHaveLength(2);
      // The first change stream reloads the list once; wait for that.
      await waitFor(() => expect(script.state.firstPages).toBeGreaterThan(1));
      const idle = () =>
        queryClient.getQueryCache().find({ queryKey, exact: false })!.state
          .fetchStatus === "idle";
      await waitFor(() => expect(idle()).toBe(true));
      return { ...script, queryClient, queryKey, idle };
    }

    test("keeps a failed Show more when a watched row snapshot repeats unchanged", async () => {
      const { state, publish } = await openRepeatedSnapshotList();
      const secondRow = state.rows[1]!;
      const updated = create(SessionSchema, {
        ...secondRow,
        label: "Live renamed second row",
      });
      state.failContinuation = true;
      await click(screen.getByRole("button", { name: "Show more" }));
      await screen.findByRole("button", { name: "Try again" });
      expect(state.tokens).toHaveLength(1);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      const requestsBefore = state.firstPages + state.tokens.length;

      publish(updated);
      await waitFor(() =>
        expect(listText()).toContain("Live renamed second row"),
      );
      await waitFor(() => expect(state.delivered).toBe(1));
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(state.firstPages + state.tokens.length).toBe(requestsBefore);

      publish(create(SessionSchema, { ...updated }));
      await waitFor(() => expect(state.delivered).toBe(2));
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(state.firstPages + state.tokens.length).toBe(requestsBefore);
    });

    test("keeps a failed background refresh when a watched row snapshot repeats unchanged", async () => {
      const { state, publish, queryClient, queryKey } =
        await openRepeatedSnapshotList();
      const secondRow = state.rows[1]!;
      const updated = create(SessionSchema, {
        ...secondRow,
        label: "Live renamed second row",
      });
      state.failRefresh = true;
      await act(async () => {
        await queryClient.refetchQueries({ queryKey });
      });
      await screen.findByText(/refresh failed/i);
      const requestsBefore = state.firstPages + state.tokens.length;

      publish(updated);
      await waitFor(() =>
        expect(listText()).toContain("Live renamed second row"),
      );
      await waitFor(() => expect(state.delivered).toBe(1));
      expect(screen.getByText(/refresh failed/i)).toBeTruthy();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(state.firstPages + state.tokens.length).toBe(requestsBefore);

      publish(create(SessionSchema, { ...updated }));
      await waitFor(() => expect(state.delivered).toBe(2));
      expect(screen.getByText(/refresh failed/i)).toBeTruthy();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(state.firstPages + state.tokens.length).toBe(requestsBefore);
    });

    /** Fails the Show more request of an opened list and waits for the retry. */
    async function failContinuation() {
      const opened = await openFailingList("update");
      opened.state.failContinuation = true;
      await click(screen.getByRole("button", { name: "Show more" }));
      await screen.findByRole("button", { name: "Try again" });
      expect(opened.state.tokens).toHaveLength(1);
      return opened;
    }

    /** Retries the failed continuation and checks that it asks for the same token. */
    async function expectRetryFetchesFailedPage(
      opened: Awaited<ReturnType<typeof failContinuation>>,
    ) {
      const { state, idle } = opened;
      const rowsBefore = within(
        screen.getByRole("list", { name: "Sessions" }),
      ).getAllByRole("link").length;
      state.failContinuation = false;
      await click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(idle()).toBe(true));
      expect(state.tokens).toHaveLength(2);
      expect(state.tokens[1]).toBe(state.tokens[0]);
      await waitFor(() =>
        expect(
          within(screen.getByRole("list", { name: "Sessions" })).getAllByRole(
            "link",
          ),
        ).toHaveLength(rowsBefore + 1),
      );
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    }

    test("keeps a failed Show more and its retry when the tab regains focus", async () => {
      const opened = await failContinuation();
      const { state } = opened;
      const requestsBefore = state.firstPages;

      await act(async () => {
        focusManager.setFocused(false);
        focusManager.setFocused(true);
      });
      await settle();
      // The first page is not loaded again, so the failure stays.
      expect(state.firstPages).toBe(requestsBefore);
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();

      await expectRetryFetchesFailedPage(opened);
    });

    test("keeps a failed Show more and its retry when a resumed watch refreshes the list", async () => {
      const opened = await failContinuation();
      const { state, idle } = opened;
      const requestsBefore = state.firstPages;
      let visibility = "visible";
      const original = Object.getOwnPropertyDescriptor(
        document,
        "visibilityState",
      );
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        get: () => visibility,
      });
      const setVisibility = (next: string) =>
        act(async () => {
          visibility = next;
          document.dispatchEvent(new Event("visibilitychange"));
        });
      try {
        // The page hides and returns: a new stream reloads the loaded pages.
        await setVisibility("hidden");
        await setVisibility("visible");
        await waitFor(() => expect(state.firstPages).toBe(requestsBefore + 1));
        await waitFor(() => expect(idle()).toBe(true));
        await settle();
        expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
        expect(state.firstPages).toBe(requestsBefore + 1);

        await expectRetryFetchesFailedPage(opened);
      } finally {
        if (original) {
          Object.defineProperty(document, "visibilityState", original);
        } else {
          delete (document as { visibilityState?: string }).visibilityState;
        }
      }
    });

    test("keeps a failed Show more and its retry after switching filters", async () => {
      window.localStorage.setItem("sandcrew.session-filter", "all");
      const base = createMockTransport({ singleRowListPages: true });
      const queryClient = testQueryClient();
      const state = {
        firstPages: { all: 0, mine: 0 },
        continuations: [] as string[],
      };
      interface ControlledWatch {
        keepalive: () => void;
        end: () => void;
      }
      const watches: ControlledWatch[] = [];
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name !== "ListSessions")
            return base.unary(method, ...rest);
          const input = rest[3] as Partial<ListSessionsRequest>;
          if (input.pageToken) {
            state.continuations.push(input.pageToken);
            throw new ConnectError("continuation failed", Code.Unavailable);
          }
          const response = await base.unary(method, ...rest);
          const page = response.message as ListSessionsResponse;
          expect(page.sessions.length).toBeGreaterThan(0);
          state.firstPages[
            input.owner?.case === "ownedByCaller" ? "mine" : "all"
          ]++;
          page.nextPageToken = "next-page";
          return response;
        },
        async stream(method, ...rest) {
          const response = await base.stream(method, ...rest);
          if (method.name !== "WatchSessions") return response;
          const signal = rest[0] as AbortSignal;
          const frames: WatchSessionsResponse[] = [];
          let wake: (() => void) | undefined;
          let ended = false;
          const wakeGenerator = () => {
            const next = wake;
            wake = undefined;
            next?.();
          };
          const abort = () => {
            ended = true;
            wakeGenerator();
          };
          signal.addEventListener("abort", abort, { once: true });
          watches.push({
            keepalive() {
              frames.push(
                create(WatchSessionsResponseSchema, {
                  event: { case: "keepalive", value: {} },
                }),
              );
              wakeGenerator();
            },
            end() {
              ended = true;
              wakeGenerator();
            },
          });
          const message = (async function* () {
            try {
              while (!signal.aborted) {
                const frame = frames.shift();
                if (frame !== undefined) {
                  yield frame;
                  continue;
                }
                if (ended) return;
                const gate = holdResponse();
                wake = gate.resolve;
                await gate.promise;
              }
            } finally {
              signal.removeEventListener("abort", abort);
            }
          })();
          return {
            ...response,
            message: message as unknown as typeof response.message,
          };
        },
      };
      const allKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport,
        cardinality: "infinite",
      });
      const activeWatch = () => {
        const watch = watches.at(-1);
        if (watch === undefined) throw new Error("no watch stream is open");
        return watch;
      };
      const idle = () =>
        waitFor(() => {
          const queries = queryClient
            .getQueryCache()
            .findAll({ queryKey: allKey });
          expect(queries.length).toBeGreaterThan(0);
          expect(
            queries.every((query) => query.state.fetchStatus === "idle"),
          ).toBe(true);
        });

      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      await screen.findByRole("button", { name: "Show more" });
      await waitFor(() => expect(watches).toHaveLength(1));
      await idle();

      // The first keepalive reconciles the healthy first page.
      const reconciledBefore = state.firstPages.all;
      await act(async () => activeWatch().keepalive());
      await waitFor(() =>
        expect(state.firstPages.all).toBe(reconciledBefore + 1),
      );
      await idle();

      await click(screen.getByRole("button", { name: "Show more" }));
      await screen.findByRole("button", { name: "Try again" });
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(state.continuations).toEqual(["next-page"]);

      // A clean server rotation reconciles the failed list and keeps the retry.
      await act(async () => activeWatch().end());
      await waitFor(() => expect(watches).toHaveLength(2), { timeout: 3_000 });
      const rotatedBefore = state.firstPages.all;
      await act(async () => activeWatch().keepalive());
      await waitFor(() => expect(state.firstPages.all).toBe(rotatedBefore + 1));
      await idle();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(state.continuations).toEqual(["next-page"]);

      // Switching filters and back keeps the failure while the page is missing.
      await click(screen.getByRole("radio", { name: "My sessions" }));
      await waitFor(() => expect(watches).toHaveLength(3));
      await act(async () => activeWatch().keepalive());
      await waitFor(() => expect(state.firstPages.mine).toBeGreaterThan(0));
      await idle();

      await click(screen.getByRole("radio", { name: "All sessions" }));
      await waitFor(() => expect(watches).toHaveLength(4));
      await act(async () => activeWatch().keepalive());
      await waitFor(() => expect(state.firstPages.all).toBeGreaterThan(0));
      await idle();
      await settle();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(state.continuations).toEqual(["next-page"]);
    });

    test("refreshes a healthy list when the tab regains focus", async () => {
      const { state, idle } = await openFailingList("update");
      const requestsBefore = state.firstPages;
      await act(async () => {
        focusManager.setFocused(false);
        focusManager.setFocused(true);
      });
      await waitFor(() => expect(state.firstPages).toBe(requestsBefore + 1));
      await waitFor(() => expect(idle()).toBe(true));
      expect(screen.getByRole("button", { name: "Show more" })).toBeTruthy();
    });
  });

  test.each([
    ["a disconnected session", SessionState.DISCONNECTED, "Disconnected"],
    ["an unknown session", 99 as SessionState, "Unknown"],
  ])("does not count %s as active", async (_case, state, badge) => {
    const base = createMockTransport({ agentStepMs: 5 });
    const sessions = [
      create(SessionSchema, {
        sessionId: "non-active-session",
        organizationId: ACME,
        ownerUserId: MOCK_USER,
        label: "Non-active session",
        vendor: AgentVendor.CLAUDE_CODE,
        state,
      }),
    ];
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

    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    const list = await screen.findByRole("list", { name: "Sessions" });
    expect(within(list).getByText(badge)).toBeTruthy();
    expect(
      screen.getByText("Active sessions").closest(".dui-stat-card")
        ?.textContent,
    ).toBe("Active sessions0");
  });

  test("marks KPI summary cards as loaded sessions only while more pages exist", async () => {
    const transport = createMockTransport({ singleRowListPages: true });
    renderConsole(`/orgs/${ACME}/sessions`, { transport });
    await screen.findByRole("button", { name: "Show more" });
    expect(screen.getAllByText("Loaded sessions only")).toHaveLength(4);

    while (screen.queryByRole("button", { name: "Show more" }) !== null) {
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() =>
        expect(
          screen
            .queryByRole("button", { name: "Show more" })
            ?.hasAttribute("disabled"),
        ).not.toBe(true),
      );
    }

    await waitFor(() =>
      expect(screen.queryByText("Loaded sessions only")).toBeNull(),
    );
  });

  describe("continuation tokens", () => {
    /**
     * Serves ListSessions from a token script: each page holds one row named
     * after its request token and returns the scripted next token.
     */
    function scriptedSessionPages(next: Record<string, string>) {
      const base = createMockTransport({ singleRowListPages: true });
      const requests: string[] = [];
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          const response = await base.unary(method, ...rest);
          if (method.name !== "ListSessions") return response;
          const token = (rest[3] as Partial<ListSessionsRequest>).pageToken;
          const page = response.message as ListSessionsResponse;
          requests.push(token ?? "");
          const row = page.sessions[0]!;
          page.sessions = [
            create(SessionSchema, {
              ...row,
              sessionId: `page-${token || "first"}`,
              label: `Page ${token || "first"}`,
            }),
          ];
          page.nextPageToken = next[token ?? ""] ?? "";
          return response;
        },
      };
      return { transport, next, requests };
    }

    async function openList(
      script: ReturnType<typeof scriptedSessionPages>,
    ): Promise<{
      queryClient: QueryClient;
      state: () => {
        status: string;
        fetchStatus: string;
        pages: string[];
        error: unknown;
      };
    }> {
      const { transport } = script;
      const queryClient = testQueryClient();
      const queryKey = createConnectQueryKey({
        schema: SessionService.method.listSessions,
        input: { organizationId: ACME },
        transport,
        cardinality: "infinite",
      });
      const query = () =>
        queryClient.getQueryCache().find({ queryKey, exact: false })!;
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      await screen.findByRole("list", { name: "Sessions" });
      // The first change stream reloads the list once; wait for that.
      await waitFor(() => expect(script.requests.length).toBeGreaterThan(1));
      await waitFor(() => expect(query().state.fetchStatus).toBe("idle"));
      return {
        queryClient,
        state: () => ({
          status: query().state.status,
          fetchStatus: query().state.fetchStatus,
          pages: (
            (query().state.data as { pages: ListSessionsResponse[] }).pages ??
            []
          ).flatMap((page) => page.sessions.map((s) => s.sessionId)),
          error: query().state.error,
        }),
      };
    }

    const rows = () =>
      within(screen.getByRole("list", { name: "Sessions" }))
        .getAllByRole("link")
        .map((link) => link.textContent);

    test("rejects a token that the same page repeats and keeps the accepted pages", async () => {
      const script = scriptedSessionPages({ "": "A", A: "A" });
      const list = await openList(script);
      expect(list.state().pages).toEqual(["page-first"]);

      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().fetchStatus).toBe("idle"));
      const error = list.state().error as ConnectError;
      expect(error).toBeInstanceOf(ConnectError);
      expect(error.code).toBe(Code.Internal);
      expect(list.state().pages).toEqual(["page-first"]);
      expect(rows()).toHaveLength(1);

      // The retry loads the page again once the server recovers.
      script.next.A = "";
      await click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(2));
      expect(list.state().error).toBeNull();
      expect(rows()).toHaveLength(2);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    });

    test("rejects a token cycle back to an earlier page", async () => {
      const script = scriptedSessionPages({ "": "A", A: "B", B: "A" });
      const list = await openList(script);
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(2));
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().fetchStatus).toBe("idle"));
      expect((list.state().error as ConnectError).code).toBe(Code.Internal);
      expect(list.state().pages).toEqual(["page-first", "page-A"]);
      expect(rows()).toHaveLength(2);
    });

    test("keeps the previous pages when a refresh repeats a token", async () => {
      const script = scriptedSessionPages({ "": "A", A: "B", B: "" });
      const list = await openList(script);
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(2));
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(3));
      const before = rows();

      script.next.B = "A";
      await act(async () => {
        await list.queryClient.invalidateQueries();
      });
      await waitFor(() => expect(list.state().fetchStatus).toBe("idle"));
      expect((list.state().error as ConnectError).code).toBe(Code.Internal);
      expect(list.state().pages).toEqual(["page-first", "page-A", "page-B"]);
      expect(rows()).toEqual(before);
    });

    test("lets a healthy reload reuse the tokens of the earlier traversal", async () => {
      const script = scriptedSessionPages({ "": "A", A: "B", B: "" });
      const list = await openList(script);
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(2));
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(list.state().pages).toHaveLength(3));

      const before = script.requests.length;
      await act(async () => {
        await list.queryClient.invalidateQueries();
      });
      await waitFor(() => expect(list.state().fetchStatus).toBe("idle"));
      expect(script.requests.length).toBeGreaterThanOrEqual(before + 3);
      expect(list.state().error).toBeNull();
      expect(list.state().pages).toEqual(["page-first", "page-A", "page-B"]);
      expect(rows()).toHaveLength(3);
      // The empty token ends the list.
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    });
  });

  test("shows an empty state", async () => {
    renderConsole(`/orgs/${MOCK_IDS.northwind}/sessions`);
    expect(await screen.findByText("You have no sessions yet")).toBeTruthy();
  });

  test("keeps Show more and avoids the organization-empty message when watched deletions clear a loaded page", async () => {
    window.localStorage.setItem("sandcrew.session-filter", "all");
    const base = createMockTransport();
    const queryClient = testQueryClient();
    const session = (sessionId: string, label: string) =>
      create(SessionSchema, {
        sessionId,
        organizationId: ACME,
        ownerUserId: MOCK_USER,
        label,
        vendor: AgentVendor.CLAUDE_CODE,
        state: SessionState.ENDED,
      });
    const loaded = Array.from({ length: 50 }, (_, index) =>
      session(`loaded-${index}`, `Loaded session ${index}`),
    );
    const older = session("older-session", "Older session");
    const deleted = holdResponse();
    let firstPageRequests = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name !== "ListSessions") return response;
        const input = rest[3] as Partial<ListSessionsRequest>;
        const page = response.message as ListSessionsResponse;
        if (input.pageToken === "older") {
          page.sessions = [older];
          page.nextPageToken = "";
        } else {
          firstPageRequests++;
          page.sessions = loaded;
          page.nextPageToken = "older";
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSessions") return response;
        return {
          ...response,
          message: (async function* () {
            let sent = false;
            for await (const message of response.message) {
              yield message;
              if (sent) continue;
              await deleted.promise;
              sent = true;
              for (const row of loaded) {
                yield create(WatchSessionsResponseSchema, {
                  event: {
                    case: "sessionDeleted",
                    value: { sessionId: row.sessionId },
                  },
                }) as unknown as typeof message;
              }
            }
          })(),
        };
      },
    };
    try {
      renderConsole(`/orgs/${ACME}/sessions`, { transport, queryClient });
      const list = await screen.findByRole("list", { name: "Sessions" });
      expect(within(list).getAllByRole("link")).toHaveLength(50);
      // Wait for the first watch response to reload the list.
      await waitFor(() => expect(firstPageRequests).toBeGreaterThan(1));
      const showMore = screen.getByRole("button", { name: "Show more" });
      await waitFor(() =>
        expect(showMore.hasAttribute("disabled")).toBe(false),
      );

      await act(async () => deleted.resolve());
      await waitFor(() =>
        expect(screen.queryByRole("list", { name: "Sessions" })).toBeNull(),
      );
      expect(
        await screen.findByText("No sessions among those loaded so far"),
      ).toBeTruthy();
      expect(
        screen.queryByText("The organization has no sessions yet"),
      ).toBeNull();
      expect(screen.getByRole("button", { name: "Show more" })).toBeTruthy();

      await click(screen.getByRole("button", { name: "Show more" }));
      const olderList = await screen.findByRole("list", {
        name: "Sessions",
      });
      expect(within(olderList).getByText("Older session")).toBeTruthy();
      expect(
        screen.queryByText("No sessions among those loaded so far"),
      ).toBeNull();
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    } finally {
      deleted.resolve();
    }
  });
});

describe("session list after a pending first read", () => {
  // The first list read starts before the session mutation replies, so its
  // snapshot lacks the new session. The watch is unavailable, so only the
  // invalidation after the mutation can reload the list.
  test.each(["create", "restart"] as const)(
    "reloads an uncached list whose first read began before a %s reply",
    async (scenario) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const mutationName =
        scenario === "create"
          ? "CreateSession"
          : "RestartSessionFromTranscript";
      const mutationGate = holdResponse();
      const listGate = holdResponse();
      const listSnapshotTaken = holdResponse();
      const mutationDone = holdResponse();
      let listRequests = 0;
      let firstRowCount = -1;
      const transport: Transport = {
        ...base,
        async unary(method, ...args) {
          if (method.name === mutationName) {
            await mutationGate.promise;
            const response = await base.unary(method, ...args);
            mutationDone.resolve();
            return response;
          }
          if (method.name !== "ListSessions")
            return base.unary(method, ...args);
          const request = ++listRequests;
          const response = await base.unary(method, ...args);
          if (request === 1) {
            firstRowCount = (response.message as ListSessionsResponse).sessions
              .length;
            listSnapshotTaken.resolve();
            await listGate.promise;
          }
          return response;
        },
        async stream(method, ...args) {
          if (method.name === "WatchSessions") {
            throw new ConnectError("watch is unavailable", Code.Unavailable);
          }
          return base.stream(method, ...args);
        },
      };
      try {
        if (scenario === "create") {
          renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
          await type(
            await screen.findByRole("textbox", { name: "First message" }),
            "Clone the repository",
          );
          await click(screen.getByRole("button", { name: "Start session" }));
        } else {
          renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`, {
            transport,
          });
          const ended = await screen.findByRole("region", {
            name: "Session ended",
          });
          await type(
            within(ended).getByRole("textbox", {
              name: "First message of the new session",
            }),
            "Continue",
          );
          await click(
            within(ended).getByRole("button", {
              name: "Start new session from transcript",
            }),
          );
        }
        const nav = await screen.findByRole("navigation", {
          name: "Organization",
        });
        await click(within(nav).getByRole("link", { name: "Sessions" }));
        await listSnapshotTaken.promise;
        expect(listRequests).toBe(1);

        await act(async () => mutationGate.resolve());
        await mutationDone.promise;
        await settle();
        await act(async () => listGate.resolve());

        const list = await screen.findByRole("list", { name: "Sessions" });
        await waitFor(() =>
          expect(within(list).getAllByRole("link")).toHaveLength(
            firstRowCount + 1,
          ),
        );
        expect(listRequests).toBe(2);
      } finally {
        mutationGate.resolve();
        listGate.resolve();
      }
    },
  );
});

describe("new-session form", () => {
  test("stays on another page when a session starts after the user left", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let release: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") await held;
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Clone the repository",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    await click(screen.getByRole("link", { name: "Settings" }));
    const settingsPath = window.location.pathname;
    expect(settingsPath).toBe(`/orgs/${ACME}/settings`);
    await act(async () => release());
    await waitFor(() =>
      expect(calls.some((c) => c.method === "CreateSession")).toBe(true),
    );
    await settle();
    expect(window.location.pathname).toBe(settingsPath);
  });

  test("names credential and secret read failures and recovers each read with its own retry", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const failures = new Set(["ListVendorCredentials", "ListSessionSecrets"]);
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (failures.delete(method.name)) {
          throw new ConnectError("unavailable", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await screen.findByRole("textbox", { name: "First message" });
    expect(
      await screen.findByText(/Could not load vendor credentials/),
    ).toBeTruthy();
    expect(
      await screen.findByText(/Could not load session secrets/),
    ).toBeTruthy();
    const start = screen.getByRole("button", {
      name: "Start session",
    }) as HTMLButtonElement;
    expect(start.disabled).toBe(true);

    await click(
      screen.getByRole("button", {
        name: "Try loading vendor credentials again",
      }),
    );
    await waitFor(() =>
      expect(
        screen.queryByText(/Could not load vendor credentials/),
      ).toBeNull(),
    );
    expect(screen.getByText(/Could not load session secrets/)).toBeTruthy();

    await click(
      screen.getByRole("button", {
        name: "Try loading session secrets again",
      }),
    );
    await waitFor(() =>
      expect(screen.queryByText(/Could not load session secrets/)).toBeNull(),
    );
    await type(
      screen.getByRole("textbox", { name: "First message" }),
      "Clone the repository",
    );
    expect(start.disabled).toBe(false);
  });

  test("retries the current vendor and clears the error for an empty reply", async () => {
    let failOptions = true;
    const { transport, calls } = recording(
      createMockTransport({ failAgentOptions: () => failOptions }),
    );
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await screen.findByText(/Could not load agent options/);

    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );
    const retry = await screen.findByRole("button", { name: "Try again" });
    failOptions = false;
    await click(retry);

    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull(),
    );
    expect(
      calls
        .filter((call) => call.method === "GetAgentOptions")
        .map((call) => call.input),
    ).toEqual([
      expect.objectContaining({ vendor: AgentVendor.CLAUDE_CODE }),
      expect.objectContaining({ vendor: AgentVendor.OPENAI_CODEX }),
      expect.objectContaining({ vendor: AgentVendor.OPENAI_CODEX }),
    ]);
    expect(
      screen.queryByRole("status", { name: "Loading agent options" }),
    ).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Model" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Mode" })).toBeNull();
  });

  test.each([
    {
      scenario: "mode",
      removed: "mode",
      mode: "Agent default",
      model: "Opus",
      modeId: "",
      modelId: "opus",
    },
    {
      scenario: "model value",
      removed: "model value",
      mode: "Plan",
      model: "Agent default",
      modeId: "plan",
      modelId: "",
    },
    {
      scenario: "model option",
      removed: "model option",
      mode: "Plan",
      model: null,
      modeId: "plan",
      modelId: "",
    },
    {
      scenario: "all options",
      removed: "all options",
      mode: null,
      model: null,
      modeId: "",
      modelId: "",
    },
    {
      scenario: "all options and then brings them back",
      removed: "all options",
      mode: null,
      model: null,
      modeId: "",
      modelId: "",
      restore: true,
    },
  ])(
    "reconciles agent choices when a refresh removes $scenario",
    async ({ removed, mode, model, modeId, modelId, restore }) => {
      const mock = createMockTransport({ agentStepMs: 5 });
      let changed = false;
      const { transport, calls } = recording({
        ...mock,
        async unary(method, ...rest) {
          const response = await mock.unary(method, ...rest);
          if (
            changed &&
            isMessage(response.message, GetAgentOptionsResponseSchema)
          ) {
            const options = response.message;
            if (removed === "mode") {
              options.availableModes = options.availableModes.filter(
                (mode) => mode.modeId !== "plan",
              );
            }
            if (removed === "model value") {
              for (const option of options.configOptions) {
                option.values = option.values.filter(
                  (value) => value.valueId !== "opus",
                );
              }
            }
            if (removed === "model option" || removed === "all options") {
              options.configOptions = [];
            }
            if (removed === "all options") options.availableModes = [];
          }
          return response;
        },
      });
      const queryClient = testQueryClient();
      renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
      const message = await screen.findByRole("textbox", {
        name: "First message",
      });
      const label = screen.getByRole("textbox", { name: "Label (optional)" });
      await type(message, "Keep this message");
      await type(label, "Keep this label");
      await choose(
        await screen.findByRole("combobox", { name: "Mode" }),
        "Plan",
      );
      await choose(screen.getByRole("combobox", { name: "Model" }), "Opus");

      changed = true;
      await act(() => invalidateServices(queryClient, SessionService));
      await waitFor(() => {
        for (const [name, expected] of [
          ["Mode", mode],
          ["Model", model],
        ] as const) {
          const picker = screen.queryByRole("combobox", { name });
          if (expected === null) {
            expect(picker).toBeNull();
          } else {
            expect(picker?.textContent).toBe(expected);
          }
        }
      });

      if (restore) {
        changed = false;
        await act(() => invalidateServices(queryClient, SessionService));
        for (const name of ["Mode", "Model"]) {
          const picker = await screen.findByRole("combobox", { name });
          expect(picker.textContent).toBe("Agent default");
        }
      }

      await click(screen.getByRole("button", { name: "Start session" }));
      expect(calls.filter((call) => call.method === "CreateSession")).toEqual([
        {
          method: "CreateSession",
          input: expect.objectContaining({
            vendor: AgentVendor.CLAUDE_CODE,
            modeId,
            configOptions:
              modelId === ""
                ? []
                : [
                    expect.objectContaining({
                      configOptionId: "model",
                      valueId: modelId,
                    }),
                  ],
            firstMessage: "Keep this message",
            label: "Keep this label",
          }),
        },
      ]);
    },
  );

  test("focuses the first message and starts a session with the selected secret", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    const message = await screen.findByRole("textbox", {
      name: "First message",
    });
    await waitFor(() => expect(document.activeElement).toBe(message));
    expect(screen.queryByText(/There is no Claude Code credential/)).toBeNull();
    await type(message, "Clone the repository");
    await type(
      screen.getByRole("textbox", { name: "Label (optional)" }),
      "Clone",
    );
    const secret = await screen.findByRole("checkbox", {
      name: "GITHUB_TOKEN",
    });
    expect(secret.getAttribute("aria-checked")).toBe("false");
    await click(secret);
    await choose(screen.getByRole("combobox", { name: "Model" }), "Opus");
    await click(screen.getByRole("button", { name: "Start session" }));

    await waitFor(() =>
      expect(window.location.pathname).toMatch(
        new RegExp(`^/orgs/${ACME}/sessions/[0-9a-f-]{36}$`),
      ),
    );
    const create = calls.find((c) => c.method === "CreateSession")!.input as {
      firstMessage: string;
      label: string;
      runnerProfileId: string;
      sessionSecretIds: string[];
      configOptions: { configOptionId: string; valueId: string }[];
    };
    expect(create.firstMessage).toBe("Clone the repository");
    expect(create.label).toBe("Clone");
    expect(create.runnerProfileId).toBe(MOCK_IDS.linuxProfile);
    expect(create.sessionSecretIds).toHaveLength(1);
    expect(create.configOptions).toEqual([
      expect.objectContaining({ configOptionId: "model", valueId: "opus" }),
    ]);
    expect(
      await screen.findByText("I read your message: Clone the repository"),
    ).toBeTruthy();
  });

  test.each([
    {
      change: "missing",
      selectedId: MOCK_IDS.macosProfile,
      selectedName: "macOS 4 vCPU",
      replacementId: MOCK_IDS.linuxProfile,
      replacementName: "Linux 4 vCPU",
    },
    {
      change: "disallowed",
      selectedId: MOCK_IDS.linuxProfile,
      selectedName: "Linux 4 vCPU",
      replacementId: MOCK_IDS.macosProfile,
      replacementName: "macOS 4 vCPU",
    },
    {
      change: "unselectable",
      selectedId: MOCK_IDS.macosProfile,
      selectedName: "macOS 4 vCPU",
      replacementId: MOCK_IDS.linuxProfile,
      replacementName: "Linux 4 vCPU",
    },
  ])(
    "requires a replacement when an explicit profile becomes $change",
    async ({
      change,
      selectedId,
      selectedName,
      replacementId,
      replacementName,
    }) => {
      const mock = createMockTransport({ agentStepMs: 5 });
      const otherAdmin = createClient(OrganizationService, mock);
      let reorder = false;
      let changed = false;
      const { transport, calls } = recording({
        ...mock,
        async unary(method, ...rest) {
          const response = await mock.unary(method, ...rest);
          if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
            const profiles = response.message.profiles;
            if (reorder) profiles.reverse();
            if (changed && change === "missing") {
              response.message.profiles = profiles.filter(
                (profile) => profile.runnerProfileId !== selectedId,
              );
            }
            if (changed && change === "unselectable") {
              const profile = profiles.find(
                (profile) => profile.runnerProfileId === selectedId,
              );
              if (profile) profile.selectable = false;
            }
          }
          return response;
        },
      });
      const queryClient = testQueryClient();
      const refresh = () =>
        act(() => invalidateServices(queryClient, OrganizationService));
      renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
      const message = await screen.findByRole<HTMLTextAreaElement>("textbox", {
        name: "First message",
      });
      const label = screen.getByRole<HTMLInputElement>("textbox", {
        name: "Label (optional)",
      });
      const picker = screen.getByRole("combobox", { name: "Runner profile" });
      await type(message, "Keep this message");
      await type(label, "Keep this label");
      expect(picker.textContent).toContain("Linux 4 vCPU");
      await choose(picker, selectedName);

      reorder = true;
      await refresh();
      expect(picker.textContent).toContain(selectedName);

      changed = true;
      if (change === "disallowed") {
        await otherAdmin.updateOrganizationSettings({
          organizationId: ACME,
          settings: { allowedRunnerProfileIds: [replacementId] },
          updateMask: { paths: ["allowed_runner_profile_ids"] },
        });
      }
      await refresh();

      const start = screen.getByRole("button", { name: "Start session" });
      expect(
        await screen.findByText(
          "The runner profile is no longer available. Choose another profile.",
        ),
      ).toBeTruthy();
      expect(picker.textContent).toBe("");
      expect(start).toHaveProperty("disabled", true);
      expect(message.value).toBe("Keep this message");
      expect(label.value).toBe("Keep this label");
      await act(async () => fireEvent.submit(start.closest("form")!));
      expect(calls.filter((call) => call.method === "CreateSession")).toEqual(
        [],
      );

      await choose(picker, replacementName);
      await click(start);
      expect(calls.filter((call) => call.method === "CreateSession")).toEqual([
        {
          method: "CreateSession",
          input: expect.objectContaining({
            runnerProfileId: replacementId,
            firstMessage: "Keep this message",
            label: "Keep this label",
          }),
        },
      ]);
    },
  );

  test("shows the owner guidance when a refresh leaves no eligible profiles", async () => {
    const transport = createMockTransport();
    const organization = createClient(OrganizationService, transport);
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
    await screen.findByRole("button", { name: "Start session" });
    await organization.updateOrganizationSettings({
      organizationId: ACME,
      settings: { allowedRunnerProfileIds: [] },
      updateMask: { paths: ["allowed_runner_profile_ids"] },
    });
    await act(() => invalidateServices(queryClient, OrganizationService));

    expect(
      await screen.findByRole("link", {
        name: "Go to the organization settings",
      }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Start session" })).toBeNull();
  });

  test("submits only the selected secrets that remain after a refresh", async () => {
    const mock = createMockTransport({ agentStepMs: 5 });
    const credentials = createClient(CredentialService, mock);
    const {
      secrets: [removed],
    } = await credentials.listSessionSecrets({
      organizationId: ACME,
    });
    const { secret: kept } = await credentials.setSessionSecret({
      organizationId: ACME,
      name: "BUILD_TOKEN",
      value: "fixture-value",
    });
    const { transport, calls } = recording(mock);
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Build",
    );
    await click(await screen.findByRole("checkbox", { name: removed!.name }));
    await click(screen.getByRole("checkbox", { name: kept!.name }));

    await credentials.deleteSessionSecret({
      organizationId: ACME,
      sessionSecretId: removed!.sessionSecretId,
    });
    await act(() => invalidateServices(queryClient, CredentialService));
    await waitFor(() =>
      expect(
        screen.queryByRole("checkbox", { name: removed!.name }),
      ).toBeNull(),
    );
    expect(
      screen
        .getByRole("checkbox", { name: kept!.name })
        .getAttribute("aria-checked"),
    ).toBe("true");

    await click(screen.getByRole("button", { name: "Start session" }));
    expect(
      calls.find((call) => call.method === "CreateSession")?.input,
    ).toEqual(
      expect.objectContaining({ sessionSecretIds: [kept!.sessionSecretId] }),
    );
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
    "opens the session secrets settings from the $name form without secrets",
    async ({ mount, prefix }) => {
      const transport = createMockTransport({ agentStepMs: 5 });
      const credentials = createClient(CredentialService, transport);
      const { secrets } = await credentials.listSessionSecrets({
        organizationId: ACME,
      });
      for (const { sessionSecretId } of secrets) {
        await credentials.deleteSessionSecret({
          organizationId: ACME,
          sessionSecretId,
        });
      }
      if (mount === undefined) {
        renderConsole(`${prefix}/sessions/new`, { transport });
      } else {
        renderMountedPages(`${prefix}/sessions/new`, mount, transport);
      }

      const link = await screen.findByRole("link", {
        name: "Add one in your settings",
      });
      expect(link.getAttribute("href")).toBe(`${prefix}/settings?tab=secrets`);
      await click(link);

      expect(window.location.pathname + window.location.search).toBe(
        `${prefix}/settings?tab=secrets`,
      );
      expect(
        screen
          .getByRole("radio", { name: "Session secrets" })
          .getAttribute("aria-checked"),
      ).toBe("true");
      expect(
        screen.getByRole("heading", { name: "Session secrets" }),
      ).toBeTruthy();
      expect(
        screen.queryByRole("heading", { name: "Your vendor credentials" }),
      ).toBeNull();
    },
  );

  test("explains a missing vendor credential", async () => {
    renderConsole(`/orgs/${ACME}/sessions/new`);
    await choose(
      await screen.findByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );
    expect(
      await screen.findByText(/There is no OpenAI Codex credential/),
    ).toBeTruthy();
    expect(
      screen.getByRole("link", { name: "Add a credential in your settings" }),
    ).toBeTruthy();
    expect(
      (
        screen.getByRole("button", {
          name: "Start session",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
  });

  test("asks members to contact an administrator without an allowed profile", async () => {
    renderConsole(`/orgs/${MOCK_IDS.northwind}/sessions/new`);
    expect(
      await screen.findByText(
        /Ask an organization owner or admin to allow a runner profile/,
      ),
    ).toBeTruthy();
    expect(
      screen.queryByRole("link", { name: "Go to the organization settings" }),
    ).toBeNull();
  });

  test("shows the mode and model controls for an organization with a session that advertised options", async () => {
    // The seeded active Claude session of Acme advertised modes and models.
    renderConsole(`/orgs/${ACME}/sessions/new`);
    expect(await screen.findByRole("combobox", { name: "Mode" })).toBeTruthy();
    expect(screen.getByRole("combobox", { name: "Model" })).toBeTruthy();
  });

  test("disambiguates advertised modes and model values that share a display name", async () => {
    const mock = createMockTransport({ agentStepMs: 5 });
    const { transport, calls } = recording({
      ...mock,
      async unary(method, ...rest) {
        const response = await mock.unary(method, ...rest);
        if (
          method.name === "GetAgentOptions" &&
          isMessage(response.message, GetAgentOptionsResponseSchema)
        ) {
          response.message.availableModes = [
            create(SessionModeSchema, {
              modeId: "mode-fast",
              name: "Plan",
              description: "Fast plan",
            }),
            create(SessionModeSchema, {
              modeId: "mode-deep",
              name: "Plan",
              description: "Deep plan",
            }),
          ];
          response.message.configOptions = [
            create(ConfigOptionSchema, {
              configOptionId: "model",
              name: "Model",
              category: ConfigOptionCategory.MODEL,
              values: [
                create(ConfigOptionValueSchema, {
                  valueId: "model-a",
                  name: "Opus",
                  description: "Fast replies",
                }),
                create(ConfigOptionValueSchema, {
                  valueId: "model-b",
                  name: "Opus",
                  description: "Deep reasoning",
                }),
              ],
            }),
          ];
        }
        return response;
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Clone the repository",
    );

    const mode = await screen.findByRole("combobox", { name: "Mode" });
    await click(mode);
    expect(
      screen.getByRole("option", { name: "Plan (Fast plan)" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("option", { name: "Plan (Deep plan)" }),
    ).toBeTruthy();
    await click(screen.getByRole("option", { name: "Plan (Deep plan)" }));
    expect(mode.textContent).toBe("Plan (Deep plan)");

    const model = screen.getByRole("combobox", { name: "Model" });
    await click(model);
    expect(
      screen.getByRole("option", { name: "Opus (Fast replies)" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("option", { name: "Opus (Deep reasoning)" }),
    ).toBeTruthy();
    await click(screen.getByRole("option", { name: "Opus (Deep reasoning)" }));
    expect(model.textContent).toBe("Opus (Deep reasoning)");

    await click(screen.getByRole("button", { name: "Start session" }));
    expect(calls.filter((call) => call.method === "CreateSession")).toEqual([
      {
        method: "CreateSession",
        input: expect.objectContaining({
          modeId: "mode-deep",
          configOptions: [
            expect.objectContaining({
              configOptionId: "model",
              valueId: "model-b",
            }),
          ],
        }),
      },
    ]);
  });

  test("hides the mode and model controls for an organization without a session that advertised options", async () => {
    // Globex has a Claude credential and an allowed profile, but no session.
    const transport = renderConsole(`/orgs/${MOCK_IDS.globex}/sessions/new`);
    await screen.findByRole("textbox", { name: "First message" });
    const options = await createClient(
      SessionService,
      transport,
    ).getAgentOptions({
      organizationId: MOCK_IDS.globex,
      vendor: AgentVendor.CLAUDE_CODE,
    });
    expect(options.availableModes).toEqual([]);
    expect(options.configOptions).toEqual([]);
    await settle();
    expect(screen.queryByRole("combobox", { name: "Mode" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Model" })).toBeNull();
  });

  test("shows the SandRun session limit message", async () => {
    renderConsole(`/orgs/${MOCK_IDS.globex}/sessions/new`);
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Hello",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    expect(
      await screen.findByText(`${SESSION_LIMIT_MESSAGE} (resource_exhausted)`),
    ).toBeTruthy();
  });

  test("clears a rejected creation error when the agent changes", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") {
          throw new ConnectError(SESSION_LIMIT_MESSAGE, Code.ResourceExhausted);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Hello",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    const rejected = await screen.findByText(
      `${SESSION_LIMIT_MESSAGE} (resource_exhausted)`,
    );
    expect(rejected).toBeTruthy();

    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );

    expect(
      screen.queryByText(`${SESSION_LIMIT_MESSAGE} (resource_exhausted)`),
    ).toBeNull();
    expect(
      await screen.findByText(/There is no OpenAI Codex credential/),
    ).toBeTruthy();
    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "Claude Code",
    );
    expect(
      screen.queryByText(`${SESSION_LIMIT_MESSAGE} (resource_exhausted)`),
    ).toBeNull();
  });

  test("clears an incomplete creation reply notice when the agent changes", async () => {
    const transport = withReplySession(
      createMockTransport({ agentStepMs: 5 }),
      "CreateSession",
      undefined,
    );
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Build",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    expect(await screen.findByText(INCOMPLETE_REPLY_MESSAGE)).toBeTruthy();

    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );

    expect(screen.queryByText(INCOMPLETE_REPLY_MESSAGE)).toBeNull();
  });

  test("hides a creation error that settles after the agent changes", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Hello",
    );
    await click(screen.getByRole("button", { name: "Start session" }));
    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );

    await act(async () =>
      held.reject(
        new ConnectError(SESSION_LIMIT_MESSAGE, Code.ResourceExhausted),
      ),
    );
    await settle();

    expect(
      screen.queryByText(`${SESSION_LIMIT_MESSAGE} (resource_exhausted)`),
    ).toBeNull();
    expect(
      await screen.findByText(/There is no OpenAI Codex credential/),
    ).toBeTruthy();
  });

  test("requires the first message", async () => {
    renderConsole(`/orgs/${ACME}/sessions/new`);
    await screen.findByRole("textbox", { name: "First message" });
    await click(screen.getByRole("button", { name: "Start session" }));
    expect(await screen.findByText("Enter the first message.")).toBeTruthy();
  });

  test("rejects a pasted tab in the label before creating a session", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Build the feature",
    );
    const label = screen.getByRole("textbox", { name: "Label (optional)" });
    await type(label, "QA\tDemo");

    await click(screen.getByRole("button", { name: "Start session" }));

    expect(
      await screen.findByText(
        "Enter at most 100 characters and no control characters.",
      ),
    ).toBeTruthy();
    await waitFor(() => expect(document.activeElement).toBe(label));
    expect(calls.some((call) => call.method === "CreateSession")).toBe(false);
  });

  test("scrolls to the first invalid field at 375x540", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    const originalMatchMedia = window.matchMedia;
    window.matchMedia = ((query: string) =>
      ({
        matches: query.includes("max-width: 760px"),
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList) as typeof window.matchMedia;
    const originalScrollIntoView = Element.prototype.scrollIntoView;
    const scrolled: Element[] = [];
    Element.prototype.scrollIntoView = function () {
      scrolled.push(this);
    };
    try {
      renderConsole(`/orgs/${ACME}/sessions/new`, { transport });
      const message = await screen.findByRole("textbox", {
        name: "First message",
      });
      const label = screen.getByRole("textbox", { name: "Label (optional)" });
      await click(screen.getByRole("button", { name: "Start session" }));
      await screen.findByText("Enter the first message.");
      await waitFor(() => expect(scrolled.at(-1)).toBe(message));

      await type(message, "Build the feature");
      await type(label, "x".repeat(101));
      await click(screen.getByRole("button", { name: "Start session" }));
      await screen.findByText(
        "Enter at most 100 characters and no control characters.",
      );
      await waitFor(() => expect(scrolled.at(-1)).toBe(label));
      expect(calls.some((call) => call.method === "CreateSession")).toBe(false);
    } finally {
      Element.prototype.scrollIntoView = originalScrollIntoView;
      window.matchMedia = originalMatchMedia;
    }
  });

  test.each([
    ["omits the session", undefined],
    ["has an empty session id", create(SessionSchema, { sessionId: "" })],
  ])(
    "shows an error and keeps the draft when the reply %s",
    async (_, session) => {
      const transport = withReplySession(
        createMockTransport({ agentStepMs: 5 }),
        "CreateSession",
        session,
      );
      const newSessionPath = `/orgs/${ACME}/sessions/new`;
      renderConsole(newSessionPath, { transport });
      await type(
        await screen.findByRole("textbox", { name: "First message" }),
        "Build",
      );
      await click(screen.getByRole("button", { name: "Start session" }));
      const notice = await screen.findByText(INCOMPLETE_REPLY_MESSAGE);
      expect(notice.closest('[role="alert"]')).not.toBeNull();
      expect(window.location.pathname).toBe(newSessionPath);
      expect(
        (
          screen.getByRole("textbox", {
            name: "First message",
          }) as HTMLInputElement
        ).value,
      ).toBe("Build");
      expect(
        (
          screen.getByRole("button", {
            name: "Start session",
          }) as HTMLButtonElement
        ).disabled,
      ).toBe(false);
    },
  );
});

describe("new-session draft", () => {
  const newSessionPath = `/orgs/${ACME}/sessions/new`;
  const messageField = () =>
    screen.findByRole("textbox", { name: "First message" });
  const value = (element: HTMLElement) => (element as HTMLInputElement).value;
  const startButton = () =>
    screen.getByRole("button", { name: "Start session" }) as HTMLButtonElement;

  /** Changes the route the way the browser history does. */
  async function visit(path: string) {
    await act(async () => {
      window.history.pushState(null, "", path);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await settle();
  }

  async function back() {
    await act(async () => {
      window.history.back();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    await settle();
  }

  test("keeps the draft across the credential setup link", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(newSessionPath, { transport });
    await type(await messageField(), "Clone the repository");
    await type(
      screen.getByRole("textbox", { name: "Label (optional)" }),
      "Fix",
    );
    await click(screen.getByRole("checkbox", { name: "GITHUB_TOKEN" }));
    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );
    await click(
      await screen.findByRole("link", {
        name: "Add a credential in your settings",
      }),
    );
    expect(window.location.pathname).toBe(`/orgs/${ACME}/settings`);
    await back();

    expect(window.location.pathname).toBe(newSessionPath);
    expect(value(await messageField())).toBe("Clone the repository");
    expect(
      value(screen.getByRole("textbox", { name: "Label (optional)" })),
    ).toBe("Fix");
    expect(
      screen.getByRole("combobox", { name: "Agent" }).textContent,
    ).toContain("OpenAI Codex");
    expect(
      screen
        .getByRole("checkbox", { name: "GITHUB_TOKEN" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(calls.some((call) => call.method === "CreateSession")).toBe(false);
    expect(storedText()).not.toContain("Clone the repository");
  });

  test("keeps the draft across the secret setup link", async () => {
    // Globex has no session secret, so the form links to the settings.
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    const path = `/orgs/${MOCK_IDS.globex}/sessions/new`;
    renderConsole(path, { transport });
    await type(await messageField(), "Clone the repository");
    await click(
      await screen.findByRole("link", { name: "Add one in your settings" }),
    );
    await back();

    expect(window.location.pathname).toBe(path);
    expect(value(await messageField())).toBe("Clone the repository");
    expect(calls.some((call) => call.method === "CreateSession")).toBe(false);
  });

  test("keeps the runner profile, mode and model", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(newSessionPath, { transport });
    await type(await messageField(), "Build");
    const chosen: string[] = [];
    for (const name of ["Runner profile", "Mode", "Model"]) {
      await click(await screen.findByRole("combobox", { name }));
      const options = await screen.findAllByRole("option");
      const last = options[options.length - 1]!;
      chosen.push(last.textContent ?? "");
      await click(last);
    }
    await click(screen.getByRole("link", { name: "Settings" }));
    await visit(newSessionPath);

    expect(value(await messageField())).toBe("Build");
    for (const [index, name] of ["Runner profile", "Mode", "Model"].entries()) {
      expect(
        (await screen.findByRole("combobox", { name })).textContent,
      ).toContain(chosen[index]);
    }
    await click(startButton());
    await waitFor(() =>
      expect(window.location.pathname).not.toBe(newSessionPath),
    );
    const request = calls.find((call) => call.method === "CreateSession")!
      .input as { modeId: string; configOptions: unknown[] };
    expect(request.modeId).not.toBe("");
    expect(request.configOptions).toHaveLength(1);
  });

  test("keeps a separate draft for each organization", async () => {
    const globexPath = `/orgs/${MOCK_IDS.globex}/sessions/new`;
    renderConsole(newSessionPath);
    await type(await messageField(), "Only for Acme");
    await visit(globexPath);
    expect(value(await messageField())).toBe("");
    await type(await messageField(), "Only for Globex");
    await visit(newSessionPath);
    expect(value(await messageField())).toBe("Only for Acme");
    await visit(globexPath);
    expect(value(await messageField())).toBe("Only for Globex");
  });

  test.each([
    ["another user signs in", { ...auth(), userId: "another-user" }],
    ["the user signs out", auth(false)],
  ])("does not show the draft after %s", async (_, next) => {
    window.history.replaceState(null, "", newSessionPath);
    const transport = createMockTransport({ agentStepMs: 5 });
    const queryClient = testQueryClient();
    const tree = (value: Auth) => (
      <AuthContextProvider value={value}>
        <Console
          config={config}
          transport={transport}
          queryClient={queryClient}
        />
      </AuthContextProvider>
    );
    const view = render(tree(auth()));
    await type(await messageField(), "Private prompt");
    await act(async () => view.rerender(tree(next)));
    await settle();
    if (!next.isAuthenticated) {
      await act(async () => view.rerender(tree(auth())));
    }
    expect(value(await messageField())).toBe("");
  });

  test("starts empty after the draft started a session", async () => {
    renderConsole(newSessionPath);
    await type(await messageField(), "Build");
    await click(startButton());
    await waitFor(() =>
      expect(window.location.pathname).not.toBe(newSessionPath),
    );
    await visit(newSessionPath);
    expect(value(await messageField())).toBe("");
  });

  test.each(["succeeds", "fails"])(
    "does not offer a sent draft again while its creation runs, and after it %s",
    async (outcome) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const held = holdResponse();
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name === "CreateSession") await held.promise;
          return base.unary(method, ...rest);
        },
      };
      renderConsole(newSessionPath, { transport });
      await type(await messageField(), "Build");
      await click(startButton());
      await click(screen.getByRole("link", { name: "Settings" }));
      await visit(newSessionPath);
      expect(value(await messageField())).toBe("");

      await act(async () => {
        if (outcome === "succeeds") held.resolve();
        else held.reject(new ConnectError("unavailable", Code.Unavailable));
      });
      await settle();
      await click(screen.getByRole("link", { name: "Settings" }));
      await visit(newSessionPath);
      expect(value(await messageField())).toBe(
        outcome === "succeeds" ? "" : "Build",
      );
    },
  );

  test.each(["fails", "returns without a session"])(
    "restores the submitted draft in the reopened untouched form when the request %s",
    async (outcome) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const held = holdResponse();
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name === "ListSessionSecrets") {
            return {
              ...(await base.unary(method, ...rest)),
              message: create(ListSessionSecretsResponseSchema, {
                secrets: [],
              }),
            } as never;
          }
          if (method.name === "CreateSession") {
            await held.promise;
            if (outcome === "fails") {
              throw new ConnectError("invalid_argument", Code.InvalidArgument);
            }
            const response = await base.unary(method, ...rest);
            return {
              ...response,
              message: { ...(response.message as object), session: undefined },
            } as never;
          }
          return base.unary(method, ...rest);
        },
      };
      renderConsole(newSessionPath, { transport });
      await type(await messageField(), "Build");
      await choose(
        await screen.findByRole("combobox", { name: "Mode" }),
        "Plan",
      );
      await click(startButton());
      await click(
        await screen.findByRole("link", {
          name: "Add one in your settings",
        }),
      );
      expect(window.location.pathname).toBe(`/orgs/${ACME}/settings`);
      await back();
      expect(window.location.pathname).toBe(newSessionPath);
      expect(value(await messageField())).toBe("");

      await act(async () => {
        if (outcome === "fails") {
          held.reject(
            new ConnectError("invalid_argument", Code.InvalidArgument),
          );
        } else {
          held.resolve();
        }
      });
      await settle();
      expect(value(await messageField())).toBe("Build");
      expect(
        screen.getByRole("combobox", { name: "Mode" }).textContent,
      ).toContain("Plan");
    },
  );

  test("keeps a newer draft when an earlier creation fails", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    renderConsole(newSessionPath, { transport });
    await type(await messageField(), "Sent");
    await click(startButton());
    await type(await messageField(), "Typed later");
    await click(screen.getByRole("link", { name: "Settings" }));
    await act(async () =>
      held.reject(new ConnectError("unavailable", Code.Unavailable)),
    );
    await settle();
    await visit(newSessionPath);
    expect(value(await messageField())).toBe("Typed later");
  });

  test.each([
    ["older first", 0, 1],
    ["newer first", 1, 0],
  ])(
    "restores the newest failed submission when failures settle %s",
    async (_, firstFailure, secondFailure) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const held = [holdResponse(), holdResponse()];
      let attempts = 0;
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name === "CreateSession") {
            const reply = held[attempts++];
            if (reply === undefined) {
              throw new Error("unexpected CreateSession");
            }
            await reply.promise;
          }
          return base.unary(method, ...rest);
        },
      };
      const labelField = () =>
        screen.getByRole("textbox", { name: "Label (optional)" });
      renderConsole(newSessionPath, { transport });

      await type(await messageField(), "First prompt");
      await type(labelField(), "First label");
      await choose(
        await screen.findByRole("combobox", { name: "Mode" }),
        "Plan",
      );
      await click(startButton());
      await click(screen.getByRole("link", { name: "Settings" }));
      await back();

      expect(value(await messageField())).toBe("");
      await type(await messageField(), "Second prompt");
      await type(labelField(), "Second label");
      await choose(
        await screen.findByRole("combobox", { name: "Mode" }),
        "Default",
      );
      await click(startButton());
      await click(screen.getByRole("link", { name: "Settings" }));
      await back();
      expect(value(await messageField())).toBe("");

      const invalid = new ConnectError(
        "invalid_argument",
        Code.InvalidArgument,
      );
      await act(async () => held[firstFailure]!.reject(invalid));
      await settle();
      await act(async () => held[secondFailure]!.reject(invalid));
      await settle();

      await click(screen.getByRole("link", { name: "Settings" }));
      await back();
      expect(value(await messageField())).toBe("Second prompt");
      expect(value(labelField())).toBe("Second label");
      expect(
        (await screen.findByRole("combobox", { name: "Mode" })).textContent,
      ).toContain("Default");
    },
  );

  /** A console whose `CreateSession` reply waits for the test. */
  function renderHeldCreation() {
    const base = createMockTransport({ agentStepMs: 5 });
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    renderConsole(newSessionPath, { transport });
    return held;
  }

  test("keeps a newer draft with the sent text when an earlier creation succeeds", async () => {
    const held = renderHeldCreation();
    await type(await messageField(), "Build");
    await click(startButton());
    await click(screen.getByRole("link", { name: "Settings" }));
    await visit(newSessionPath);
    await type(await messageField(), "Build");
    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );

    await act(async () => held.resolve());
    await settle();
    await click(screen.getByRole("link", { name: "Settings" }));
    await visit(newSessionPath);
    expect(value(await messageField())).toBe("Build");
    expect(
      screen.getByRole("combobox", { name: "Agent" }).textContent,
    ).toContain("OpenAI Codex");
  });

  test("drops the sent text that the submitting form stored again", async () => {
    const held = renderHeldCreation();
    await type(await messageField(), "Build");
    await click(startButton());
    await choose(
      screen.getByRole("combobox", { name: "Agent" }),
      "OpenAI Codex",
    );
    await click(screen.getByRole("link", { name: "Settings" }));

    await act(async () => held.resolve());
    await settle();
    await visit(newSessionPath);
    expect(value(await messageField())).toBe("");
  });

  test("waits for the secrets before it starts a restored selection", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let held: ReturnType<typeof holdResponse> | undefined;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets") await held?.promise;
        return base.unary(method, ...rest);
      },
    });
    const queryClient = testQueryClient();
    renderConsole(newSessionPath, { transport, queryClient });
    await type(await messageField(), "Build");
    await click(screen.getByRole("checkbox", { name: "GITHUB_TOKEN" }));
    await click(screen.getByRole("link", { name: "Settings" }));
    // A long visit of the settings can drop the cached list.
    held = holdResponse();
    await act(async () => {
      queryClient.removeQueries();
    });
    await visit(newSessionPath);
    await messageField();
    await settle();
    expect(startButton().disabled).toBe(true);

    await act(async () => held!.resolve());
    await waitFor(() => expect(startButton().disabled).toBe(false));
    await click(startButton());
    await waitFor(() =>
      expect(window.location.pathname).not.toBe(newSessionPath),
    );
    const request = calls.find((call) => call.method === "CreateSession")!
      .input as { sessionSecretIds: string[] };
    expect(request.sessionSecretIds).toHaveLength(1);
  });

  test("waits for a pending agent option check before it starts a restored selection", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const held = holdResponse();
    let holdingOptions = false;
    let interceptCreation = true;
    const optionsResponse = (selected: boolean) =>
      create(GetAgentOptionsResponseSchema, {
        availableModes: [
          create(SessionModeSchema, {
            modeId: selected ? "view" : "default",
            name: selected ? "View" : "Default",
            description: selected ? "View the workspace" : "Ask before edits",
          }),
        ],
        configOptions: [
          create(ConfigOptionSchema, {
            configOptionId: "model",
            name: "Model",
            category: ConfigOptionCategory.MODEL,
            values: [
              create(ConfigOptionValueSchema, {
                valueId: selected ? "a" : "b",
                name: selected ? "Option A" : "Option B",
              }),
            ],
          }),
        ],
      });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets") {
          return {
            ...(await base.unary(method, ...rest)),
            message: create(ListSessionSecretsResponseSchema, {
              secrets: [],
            }),
          } as never;
        }
        if (method.name === "GetAgentOptions") {
          if (holdingOptions) await held.promise;
          return {
            ...(await base.unary(method, ...rest)),
            message: optionsResponse(!holdingOptions),
          } as never;
        }
        if (method.name === "CreateSession" && interceptCreation) {
          throw new ConnectError(
            "unexpected early start",
            Code.FailedPrecondition,
          );
        }
        return base.unary(method, ...rest);
      },
    });
    let now = 1_700_000_000_000;
    using _now = rs.spyOn(Date, "now").mockImplementation(() => now);
    renderConsole(newSessionPath, {
      transport,
      queryClient: createQueryClient(),
    });
    await type(await messageField(), "Build");
    await choose(await screen.findByRole("combobox", { name: "Mode" }), "View");
    await choose(screen.getByRole("combobox", { name: "Model" }), "Option A");
    await click(
      await screen.findByRole("link", { name: "Add one in your settings" }),
    );
    now += QUERY_STALE_TIME_MS + 1;
    holdingOptions = true;
    await back();

    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "GetAgentOptions"),
      ).toHaveLength(2),
    );
    expect(screen.getByRole("combobox", { name: "Mode" }).textContent).toBe(
      "View",
    );
    expect(screen.getByRole("combobox", { name: "Model" }).textContent).toBe(
      "Option A",
    );
    expect(startButton().disabled).toBe(true);
    await click(startButton());
    await act(async () => {
      fireEvent.submit(startButton().closest("form")!);
    });
    expect(calls.some((call) => call.method === "CreateSession")).toBe(false);

    await act(async () => held.resolve());
    await waitFor(() => expect(startButton().disabled).toBe(false));
    expect(screen.getByRole("combobox", { name: "Mode" }).textContent).toBe(
      "Agent default",
    );
    expect(screen.getByRole("combobox", { name: "Model" }).textContent).toBe(
      "Agent default",
    );

    interceptCreation = false;
    await click(startButton());
    await waitFor(() =>
      expect(calls.some((call) => call.method === "CreateSession")).toBe(true),
    );
    expect(
      calls.find((call) => call.method === "CreateSession")!.input,
    ).toEqual(expect.objectContaining({ modeId: "", configOptions: [] }));
  });
});

describe("session creation retry identity", () => {
  const UUID_V7 =
    /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
  const forms = [
    {
      form: "new-session",
      path: `/orgs/${ACME}/sessions/new`,
      method: "CreateSession",
      field: "First message",
      button: "Start session",
    },
    {
      form: "restart",
      path: `/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`,
      method: "RestartSessionFromTranscript",
      field: "First message of the new session",
      button: "Start new session from transcript",
    },
  ];

  test.each(
    forms.flatMap((form) => [
      { ...form, failure: "is unavailable" },
      { ...form, failure: "lacks the session" },
    ]),
  )(
    "the $form form keeps the request ID while the reply $failure",
    async ({ path, method, field, button, failure }) => {
      const base = createMockTransport({ agentStepMs: 5 });
      let failing = true;
      const failingTransport: Transport =
        failure === "is unavailable"
          ? {
              ...base,
              async unary(descriptor, ...rest) {
                if (descriptor.name === method && failing) {
                  throw new ConnectError("unavailable", Code.Unavailable);
                }
                return base.unary(descriptor, ...rest);
              },
            }
          : {
              ...base,
              async unary(descriptor, ...rest) {
                const response = await base.unary(descriptor, ...rest);
                if (descriptor.name !== method || !failing) return response;
                return {
                  ...response,
                  message: {
                    ...(response.message as object),
                    session: undefined,
                  },
                } as never;
              },
            };
      const { transport, calls } = recording(failingTransport);
      const requests = () =>
        calls
          .filter((call) => call.method === method)
          .map((call) => call.input as { clientRequestId: string });
      const submit = async (message: string) => {
        const sent = requests().length;
        const textbox = await screen.findByRole("textbox", { name: field });
        await type(textbox, message);
        const start = screen.getByRole("button", {
          name: button,
        }) as HTMLButtonElement;
        await waitFor(() => expect(start.disabled).toBe(false));
        await click(start);
        await waitFor(() => expect(requests()).toHaveLength(sent + 1));
        await settle();
      };

      renderConsole(path, { transport });
      await submit("Continue");
      await submit("Continue");
      // A changed draft is another action; the first draft keeps its ID.
      await submit("Continue with the tests");
      await submit("Continue");
      // A newly opened form is a new action, even with the same values.
      cleanup();
      failing = false;
      renderConsole(path, { transport });
      await submit("Continue");
      await waitFor(() => expect(window.location.pathname).not.toBe(path));

      const ids = requests().map((request) => request.clientRequestId);
      expect(ids).toHaveLength(5);
      for (const id of ids) expect(id).toMatch(UUID_V7);
      const [first, retry, changed, reverted, fresh] = ids;
      expect(retry).toBe(first);
      expect(changed).not.toBe(first);
      expect(reverted).toBe(first);
      expect(fresh).not.toBe(first);
      expect(fresh).not.toBe(changed);
    },
  );

  test("keeps the request ID when refreshed agent options arrive in a different order", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let reversed = false;
    const transported: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSession") {
          throw new ConnectError("local failure", Code.Internal);
        }
        const response = await base.unary(method, ...rest);
        if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
          return {
            ...response,
            message: create(ListRunnerProfilesResponseSchema, {
              profiles: [
                create(RunnerProfileSchema, {
                  runnerProfileId: MOCK_IDS.linuxProfile,
                  name: "Linux 4 vCPU",
                  guestOs: GuestOs.LINUX,
                  vcpuCount: 4,
                  memoryMib: 8192n,
                  diskGib: 64n,
                  allowed: true,
                  selectable: true,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListVendorCredentialsResponseSchema)) {
          return {
            ...response,
            message: create(ListVendorCredentialsResponseSchema, {
              credentials: [
                create(VendorCredentialSchema, {
                  vendorCredentialId: "credential-1",
                  scope: CredentialScope.ORGANIZATION,
                  vendor: AgentVendor.CLAUDE_CODE,
                  kind: VendorCredentialKind.API_KEY,
                }),
              ],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, ListSessionSecretsResponseSchema)) {
          return {
            ...response,
            message: create(ListSessionSecretsResponseSchema, {
              secrets: [],
              nextPageToken: "",
            }),
          } as never;
        }
        if (isMessage(response.message, GetAgentOptionsResponseSchema)) {
          const options = [
            create(ConfigOptionSchema, {
              configOptionId: "main",
              name: "Main model",
              category: ConfigOptionCategory.MODEL,
              values: [
                create(ConfigOptionValueSchema, {
                  valueId: "small",
                  name: "Small",
                }),
                create(ConfigOptionValueSchema, {
                  valueId: "large",
                  name: "Large",
                }),
              ],
            }),
            create(ConfigOptionSchema, {
              configOptionId: "review",
              name: "Review model",
              category: ConfigOptionCategory.MODEL,
              values: [
                create(ConfigOptionValueSchema, {
                  valueId: "small",
                  name: "Small",
                }),
                create(ConfigOptionValueSchema, {
                  valueId: "large",
                  name: "Large",
                }),
              ],
            }),
          ];
          return {
            ...response,
            message: create(GetAgentOptionsResponseSchema, {
              availableModes: [],
              configOptions: reversed ? options.reverse() : options,
            }),
          } as never;
        }
        return response;
      },
    };
    const { transport, calls } = recording(transported);
    const requests = () =>
      calls
        .filter((call) => call.method === "CreateSession")
        .map(
          (call) =>
            call.input as {
              clientRequestId: string;
              configOptions: { configOptionId: string; valueId: string }[];
            },
        );
    let now = 1_700_000_000_000;
    using _now = rs.spyOn(Date, "now").mockImplementation(() => now);
    const queryClient = createQueryClient();
    renderConsole(`/orgs/${ACME}/sessions/new`, { transport, queryClient });
    await type(
      await screen.findByRole("textbox", { name: "First message" }),
      "Continue",
    );
    await choose(
      await screen.findByRole("combobox", { name: "Main model" }),
      "Small",
    );
    await choose(
      screen.getByRole("combobox", { name: "Review model" }),
      "Large",
    );
    const submit = async () => {
      const sent = requests().length;
      const start = screen.getByRole<HTMLButtonElement>("button", {
        name: "Start session",
      });
      await waitFor(() => expect(start.disabled).toBe(false));
      await click(start);
      await waitFor(() => expect(requests()).toHaveLength(sent + 1));
      await settle();
    };
    await submit();
    await submit();

    now += QUERY_STALE_TIME_MS + 1;
    reversed = true;
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() =>
      expect(
        calls.filter((call) => call.method === "GetAgentOptions"),
      ).toHaveLength(2),
    );
    await waitFor(() => {
      const main = screen.getByText("Main model");
      const review = screen.getByText("Review model");
      expect(
        review.compareDocumentPosition(main) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    });
    await settle();
    await submit();

    expect(requests()).toHaveLength(3);
    for (const request of requests()) {
      expect(request.clientRequestId).toMatch(UUID_V7);
      expect(
        request.configOptions.map(({ configOptionId, valueId }) => [
          configOptionId,
          valueId,
        ]),
      ).toEqual([
        ["main", "small"],
        ["review", "large"],
      ]);
    }
    const [first, retry, afterRefresh] = requests();
    expect(retry.clientRequestId).toBe(first.clientRequestId);
    expect(afterRefresh.clientRequestId).toBe(first.clientRequestId);
  });
});

describe("chat view", () => {
  const chatPath = `/orgs/${ACME}/sessions/${MOCK_IDS.activeSession}`;

  function withConfigOptions(
    base: Transport,
    options: ConfigOption[],
  ): Transport {
    const rewrite = (event: TranscriptEvent): TranscriptEvent =>
      event.event.case === "configOptions"
        ? {
            ...event,
            event: {
              ...event.event,
              value: { ...event.event.value, options },
            },
          }
        : event;
    return {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          const { session } = response.message as GetSessionResponse;
          if (session?.agent) session.agent.configOptions = options;
        }
        if (method.name === "ListSessionEvents") {
          const { events } = response.message as ListSessionEventsResponse;
          return {
            ...response,
            message: { ...response.message, events: events.map(rewrite) },
          } as never;
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              const { event } = message as WatchSessionResponse;
              yield event.case === "transcriptEvent"
                ? {
                    ...message,
                    event: { ...event, value: rewrite(event.value) },
                  }
                : message;
            }
          })(),
        } as never;
      },
    };
  }

  test("shows a session change missed before the chat stream reconnects", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let watches = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession" && watches > 1) {
          const metadata = response.message as GetSessionResponse;
          metadata.session = {
            ...metadata.session!,
            state: SessionState.ENDED,
            endReason: SessionEndReason.AGENT_EXITED,
          };
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession" || ++watches > 1) return response;
        // The first stream fails after it caught up.
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              if ((message as WatchSessionResponse).event.case === "caughtUp") {
                throw new ConnectError("connection reset", Code.Unavailable);
              }
            }
          })(),
        };
      },
    };
    renderConsole(chatPath, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    const messages = () =>
      within(transcript)
        .getAllByRole("article", { name: "Your message" })
        .map((element) => element.textContent);
    const before = messages();
    expect(
      await screen.findByRole(
        "region",
        { name: "Session ended" },
        {
          timeout: 3000,
        },
      ),
    ).toBeTruthy();
    expect(messages()).toEqual(before);
    expect(screen.queryByRole("textbox", { name: "Message" })).toBeNull();
  });

  test("reconnects a chat stream that stops delivering frames and resumes after the last sequence", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const requested: bigint[] = [];
    let stalledEvents = 0;
    const transport: Transport = {
      ...base,
      async stream(method, signal, timeout, header, input, contextValues) {
        // The request is the first item of the input stream.
        const seen = (async function* () {
          for await (const request of input) {
            if (method.name === "WatchSession") {
              requested.push(
                (request as { afterSequence: bigint }).afterSequence,
              );
            }
            yield request;
          }
        })();
        const response = await base.stream(
          method,
          signal,
          timeout,
          header,
          seen as typeof input,
          contextValues,
        );
        if (method.name !== "WatchSession") return response;
        if (requested.length > 1) return response;
        // The first stream catches up and then goes silent without ending.
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              if ((message as WatchSessionResponse).event.case === "caughtUp") {
                stalledEvents++;
                await new Promise<void>((resolve) =>
                  signal?.addEventListener("abort", () => resolve(), {
                    once: true,
                  }),
                );
                return;
              }
            }
          })(),
        };
      },
    };
    const advance = (ms: number) =>
      act(async () => {
        await rs.advanceTimersByTimeAsync(ms);
      });
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        renderConsole(chatPath, { transport });
      });
      await advance(100);
      expect(stalledEvents).toBe(1);
      expect(requested).toHaveLength(1);
      expect(screen.queryByText("Reconnecting to the session…")).toBeNull();

      await advance(STREAM_IDLE_TIMEOUT_MS);
      expect(screen.getByText("Reconnecting to the session…")).toBeTruthy();
      expect(requested).toHaveLength(1);

      await advance(1_000);
      expect(requested).toHaveLength(2);
      // The loaded transcript sets the cursor. The new stream resumes there
      // and does not replay the transcript from the start.
      expect(requested[0]).toBeGreaterThan(0n);
      expect(requested[1]).toBe(requested[0]);
    } finally {
      cleanup();
      rs.useRealTimers();
    }
  });

  test("reloads the session after the first stream catches up", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport: recorded, calls } = recording(base);
    let caughtUp = false;
    const transport: Transport = {
      ...recorded,
      async stream(method, ...rest) {
        const response = await recorded.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              if ((message as WatchSessionResponse).event.case === "caughtUp") {
                caughtUp = true;
              }
              yield message;
            }
          })(),
        };
      },
    };
    const gets = () => calls.filter((c) => c.method === "GetSession").length;
    renderConsole(chatPath, { transport });
    await screen.findByRole("region", { name: "Transcript" });
    await waitFor(() => expect(caughtUp).toBe(true));
    // The session can change between its load and the subscription, and
    // the stream does not replay session changes.
    await waitFor(() => expect(gets()).toBeGreaterThan(1));
  });

  test("shows a stopped chat stream inside the transcript, before its end", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        // The stream ends with a terminal error after it caught up.
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              if ((message as WatchSessionResponse).event.case === "caughtUp") {
                throw new ConnectError("gone", Code.NotFound);
              }
            }
          })(),
        };
      },
    };
    renderConsole(chatPath, { transport });
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    const notice = await within(transcript).findByRole("alert");
    expect(notice.textContent).toContain("Live updates stopped.");
    // A reader who follows the end of a long chat sees the notice there, so
    // it follows the last message and precedes the end marker. A second
    // notice above the transcript would be out of view.
    expect(
      screen
        .getAllByRole("alert")
        .filter((alert) => alert.textContent?.includes("Live updates stopped")),
    ).toEqual([notice]);
    const last = transcript.lastElementChild!;
    expect(notice.nextElementSibling).toBe(last);
    expect(last.childElementCount).toBe(0);
    expect(
      within(transcript)
        .getAllByRole("article")
        .at(-1)!
        .compareDocumentPosition(notice) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      within(notice).getByRole("button", { name: "Try again" }),
    ).toBeTruthy();
  });

  test("surfaces reconnect and paused-session recovery at the end of a followed long chat", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const target = {
      organizationId: ACME,
      sessionId: MOCK_IDS.pausedSession,
    };
    const { session: paused } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const running: Session = {
      ...paused!,
      state: SessionState.RUNNING,
      pausedAt: undefined,
      resumeWaitExpired: false,
      scheduledDeletionTime: undefined,
    };
    const events = Array.from({ length: 65 }, (_, index) => [
      create(TranscriptEventSchema, {
        sequence: BigInt(index * 2 + 1),
        event: {
          case: "userMessageChunk",
          value: {
            content: {
              block: { case: "text", value: `Question ${index + 1}` },
            },
          },
        },
      }),
      create(TranscriptEventSchema, {
        sequence: BigInt(index * 2 + 2),
        event: {
          case: "agentMessageChunk",
          value: {
            content: {
              block: { case: "text", value: `Paragraph ${index + 1}` },
            },
          },
        },
      }),
    ]).flat();
    events.push(
      create(TranscriptEventSchema, {
        sequence: 131n,
        event: {
          case: "sessionState",
          value: { state: AgentActivity.WORKING },
        },
      }),
    );
    let watches = 0;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          return {
            ...response,
            message: { ...(response.message as object), session: running },
          } as never;
        }
        if (method.name !== "ListSessionEvents") return response;
        return {
          ...response,
          message: create(ListSessionEventsResponseSchema, {
            events,
            nextSequence: 0n,
          }),
        } as never;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        watches++;
        if (watches === 1) {
          // The first watch catches up and then goes silent without ending.
          return {
            ...response,
            message: (async function* () {
              yield create(WatchSessionResponseSchema, {
                event: { case: "caughtUp", value: {} },
              });
              await new Promise<void>((resolve) => {
                if (rest[0]?.aborted) resolve();
                else {
                  rest[0]?.addEventListener("abort", () => resolve(), {
                    once: true,
                  });
                }
              });
            })(),
          } as never;
        }
        // The reopened watch delivers the paused snapshot, then stops with a
        // terminal stream error.
        return {
          ...response,
          message: (async function* () {
            yield create(WatchSessionResponseSchema, {
              event: { case: "session", value: paused! },
            });
            throw new ConnectError("permission denied", Code.PermissionDenied);
          })(),
        } as never;
      },
    };
    const advance = (ms: number) =>
      act(async () => {
        await rs.advanceTimersByTimeAsync(ms);
      });
    const scrolls: Element[] = [];
    const originalScrollIntoView = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function () {
      scrolls.push(this);
    };
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        renderConsole(`/orgs/${ACME}/sessions/${target.sessionId}`, {
          transport,
        });
      });
      await advance(100);
      const transcript = screen.getByRole("region", {
        name: "Transcript",
      });
      expect(within(transcript).getByText("Paragraph 65")).toBeTruthy();
      expect(watches).toBe(1);
      expect(screen.queryByText("Reconnecting to the session…")).toBeNull();

      // Remove the scrolls from the initial load so the assertions below
      // check that the notices themselves keep the followed end in view.
      scrolls.length = 0;
      await advance(STREAM_IDLE_TIMEOUT_MS);
      const reconnecting = within(transcript).getByText(
        "Reconnecting to the session…",
      );
      expect(transcript.lastElementChild!.previousElementSibling).toBe(
        reconnecting,
      );
      expect(scrolls.at(-1)).toBe(transcript.lastElementChild);

      scrolls.length = 0;
      await advance(1_000);
      await advance(100);
      expect(watches).toBe(2);
      const stopped = within(transcript).getByRole("alert");
      expect(stopped.textContent).toContain("Live updates stopped.");
      const stateBanner = within(transcript).getByRole("status", {
        name: "Session state",
      });
      expect(stateBanner.textContent).toContain(
        "The wait to resume it exceeded the runner profile's limit",
      );
      const resumeAgain = within(stateBanner).getByRole("button", {
        name: "Resume again",
      });
      expect(resumeAgain).toBeTruthy();
      expect(
        within(stopped).getByRole("button", { name: "Try again" }),
      ).toBeTruthy();
      expect(screen.getAllByRole("status", { name: "Session state" })).toEqual([
        stateBanner,
      ]);
      expect(
        within(transcript)
          .getAllByRole("article")
          .at(-1)!
          .compareDocumentPosition(stateBanner) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
      expect(
        stateBanner.compareDocumentPosition(stopped) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
      const end = transcript.lastElementChild!;
      expect(end.childElementCount).toBe(0);
      expect(
        stopped.compareDocumentPosition(end) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
      expect(scrolls.at(-1)).toBe(end);
    } finally {
      cleanup();
      Element.prototype.scrollIntoView = originalScrollIntoView;
      rs.useRealTimers();
    }
  });

  test("replaces the chat with the not-found notice when the stream reports a missing session", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let caughtUp = false;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        // The session is gone once the stream reported it: a metadata read
        // after that fails like the server does for a deleted session.
        if (method.name === "GetSession" && caughtUp) {
          throw new ConnectError("gone", Code.NotFound);
        }
        return base.unary(method, ...rest);
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              yield message;
              if ((message as WatchSessionResponse).event.case === "caughtUp") {
                caughtUp = true;
                throw new ConnectError("gone", Code.NotFound);
              }
            }
          })(),
        };
      },
    };
    renderConsole(chatPath, { transport });
    expect(
      await screen.findByText(
        "This item was not found, or you no longer have access to it. (not_found)",
      ),
    ).toBeTruthy();
    // No permission, Stop, Send or option action stays on the missing session.
    expect(screen.queryByRole("button", { name: "Allow once" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Send" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Options" })).toBeNull();
  });

  test("shows every kind of transcript event", async () => {
    renderConsole(chatPath);
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    const firstMessage = within(transcript).getAllByRole("article", {
      name: "Your message",
    })[0]!;
    expect(firstMessage.textContent).toContain(
      "Clone https://github.com/example/uploader",
    );
    // GitHub Flavored Markdown links a bare URL.
    expect(
      within(firstMessage)
        .getByRole("link", { name: "https://github.com/example/uploader" })
        .getAttribute("rel"),
    ).toBe("noopener noreferrer");
    // Thoughts start collapsed.
    expect(
      within(transcript)
        .getByRole("button", { name: "Thought" })
        .getAttribute("aria-expanded"),
    ).toBe("false");
    expect(
      within(transcript).getByRole("article", { name: "Plan" }),
    ).toBeTruthy();
    expect(within(transcript).getByText("fixed").tagName).toBe("STRONG");
    const link = within(transcript).getByRole("link", { name: "the docs" });
    expect(link.getAttribute("rel")).toBe("noopener noreferrer");
    expect(link.getAttribute("target")).toBe("_blank");
    const diff = within(transcript).getByLabelText(
      "Changes in uploader/upload_test.go",
    );
    expect(diff.tabIndex).toBe(0);
    expect(diff.querySelector('[data-line="added"]')?.textContent).toContain(
      "+ \twaitForRetry(t)",
    );
    expect(within(transcript).getByText("Auto-approved")).toBeTruthy();
    expect(
      within(transcript).getByText(/The agent rejected an option/),
    ).toBeTruthy();
    expect(
      within(transcript).getByRole("button", {
        name: "Agent update: usage_update",
      }),
    ).toBeTruthy();
    expect(within(transcript).getByText("Turn ended")).toBeTruthy();
    // The seeded input rejection and agent exit render as notices, and the
    // chat stays live with its pending permission.
    expect(
      within(transcript).getByText(
        "The agent did not accept an input: no active turn",
      ),
    ).toBeTruthy();
    expect(
      within(transcript).getByText("The agent exited with code 0."),
    ).toBeTruthy();
    expect(within(transcript).getByText(/Ask before tools run/)).toBeTruthy();
    const tool = within(transcript).getByRole("article", {
      name: "Tool call: go test ./...",
    });
    expect(within(tool).getByText("Pending")).toBeTruthy();
  });

  test("heads the transcript so that message headings skip no level", async () => {
    renderConsole(chatPath);
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    expect(
      within(transcript).getByRole("heading", { level: 2 }).textContent,
    ).toBe("Transcript");
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
  });

  test("shows raw agent JSON as text inside a collapsed section", async () => {
    renderConsole(chatPath);
    const transcript = await screen.findByRole("region", {
      name: "Transcript",
    });
    const toggle = within(transcript).getByRole("button", {
      name: "Agent update: usage_update",
    });
    await click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(within(transcript).getByText(LONG_UNKNOWN_UPDATE_JSON)).toBeTruthy();
  });

  test("labels unnamed permission choices and answers by their original IDs", async () => {
    const options = [
      create(PermissionOptionSchema, {
        optionId: "allow-original-id",
        name: "",
        kind: PermissionOptionKind.ALLOW_ONCE,
      }),
      create(PermissionOptionSchema, {
        optionId: "named-original-id",
        name: "Keep this label",
        kind: PermissionOptionKind.ALLOW_ALWAYS,
      }),
      create(PermissionOptionSchema, {
        optionId: "reject-original-id",
        name: "   ",
        kind: PermissionOptionKind.REJECT_ALWAYS,
      }),
    ];
    const item: PermissionItem = {
      kind: ChatItemKind.Permission,
      key: "synthetic-permission",
      permissionRequestId: "synthetic-request-id",
      toolCallId: "synthetic-tool-call-id",
      toolTitle: "synthetic command",
      options,
      response: undefined,
    };
    let answered: [string, string] | undefined;
    const pending = render(
      <ChatItemView
        item={item}
        actions={{
          answer: async (requestId, optionId) => {
            answered = [requestId, optionId];
          },
        }}
      />,
    );
    expect(
      screen.getAllByRole("button").map((button) => button.textContent),
    ).toEqual(["Allow once", "Keep this label", "Always reject"]);
    await click(screen.getByRole("button", { name: "Allow once" }));
    expect(answered).toEqual(["synthetic-request-id", "allow-original-id"]);
    pending.unmount();

    render(
      <ChatItemView
        item={item}
        actions={{
          answer: async () => undefined,
          acceptedOption: () => "reject-original-id",
        }}
      />,
    );
    expect(screen.getByText("Answer: Always reject")).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
    cleanup();

    render(
      <ChatItemView
        item={{
          ...item,
          response: create(PermissionResponseSchema, {
            outcome: PermissionOutcome.SELECTED,
            optionId: "reject-original-id",
          }),
        }}
        actions={{}}
      />,
    );
    expect(screen.getByText("Answer: Always reject")).toBeTruthy();
  });

  test("answers a permission request with one button per option", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    expect(
      within(request)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual(["Allow once", "Always allow", "Reject"]);
    expect(
      within(request)
        .getAllByRole("button")
        .map((button) => button.getAttribute("data-kind")),
    ).toEqual(["allow-once", "allow-always", "reject-once"]);
    await click(within(request).getByRole("button", { name: "Allow once" }));
    expect(
      calls.find((c) => c.method === "AnswerPermission")?.input,
    ).toMatchObject({
      permissionRequestId: "perm-2",
      optionId: "allow",
    });
    await waitFor(() =>
      expect(
        within(request).queryByRole("button", { name: "Allow once" }),
      ).toBeNull(),
    );
    expect(await screen.findByText("The command finished.")).toBeTruthy();
  });

  test("marks an unanswered permission request interrupted in an ended session", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name !== "GetSession") return response;
        const { session } = response.message as GetSessionResponse;
        return {
          ...response,
          message: {
            ...response.message,
            session: {
              ...session!,
              state: SessionState.ENDED,
              endReason: SessionEndReason.DEVICE_LOST,
              endedAt: session!.createdAt,
            },
          },
        } as never;
      },
    };
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    expect(
      await screen.findByRole("region", { name: "Session ended" }),
    ).toBeTruthy();
    expect(within(request).queryByText("Waiting for an answer.")).toBeNull();
    expect(
      within(request).getByText(
        "The request was interrupted because the session ended.",
      ),
    ).toBeTruthy();
    expect(request.className).not.toContain("chat-permission-pending");
    expect(within(request).queryByRole("button")).toBeNull();
  });

  test("shows the accepted answer of an ended session without the pending highlight", () => {
    const item: PermissionItem = {
      kind: ChatItemKind.Permission,
      key: "synthetic-ended-permission",
      permissionRequestId: "synthetic-request-id",
      toolCallId: "synthetic-tool-call-id",
      toolTitle: "synthetic command",
      options: [
        create(PermissionOptionSchema, {
          optionId: "reject-original-id",
          name: "Reject",
          kind: PermissionOptionKind.REJECT_ONCE,
        }),
      ],
      response: undefined,
    };
    render(
      <ChatItemView
        item={item}
        actions={{ ended: true, acceptedOption: () => "reject-original-id" }}
      />,
    );
    const article = screen.getByRole("article", {
      name: "Permission request for synthetic command",
    });
    expect(within(article).getByText("Answer: Reject")).toBeTruthy();
    expect(within(article).queryByText("Waiting for an answer.")).toBeNull();
    expect(article.className).not.toContain("chat-permission-pending");
  });

  test("offers only the permission options that the API accepts", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    // The control plane keeps the first 100 option IDs that are nonempty and
    // at most 500 bytes, and rejects every other answer.
    const options = [
      { optionId: "", name: "Empty ID" },
      { optionId: "x".repeat(501), name: "Long ID" },
      { optionId: "y".repeat(500), name: "Longest ID" },
      ...Array.from({ length: 101 }, (_, i) => ({
        optionId: `option-${i}`,
        name: `Choice ${i}`,
      })),
    ].map((option) =>
      create(PermissionOptionSchema, {
        ...option,
        kind: PermissionOptionKind.ALLOW_ONCE,
      }),
    );
    const widen = (event: TranscriptEvent): TranscriptEvent =>
      event.event.case === "permissionRequest"
        ? {
            ...event,
            event: {
              ...event.event,
              value: { ...event.event.value, options },
            },
          }
        : event;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name !== "ListSessionEvents") return response;
        const { events } = response.message as ListSessionEventsResponse;
        return {
          ...response,
          message: { ...response.message, events: events.map(widen) },
        } as never;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              const { event } = message as WatchSessionResponse;
              yield event.case === "transcriptEvent"
                ? { ...message, event: { ...event, value: widen(event.value) } }
                : message;
            }
          })(),
        } as never;
      },
    });
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    const names = within(request)
      .getAllByRole("button")
      .map((button) => button.textContent);
    // The empty ID and the 501-byte ID are not offered; the 100 accepted
    // options end with the 98th choice, so the last two choices are dropped.
    expect(names).toHaveLength(100);
    expect(names[0]).toBe("Longest ID");
    expect(names.at(-1)).toBe("Choice 98");
    await click(within(request).getByRole("button", { name: "Choice 98" }));
    expect(
      calls.find((c) => c.method === "AnswerPermission")?.input,
    ).toMatchObject({ optionId: "option-98" });
  });

  test("offers no second choice for a permission answer that the API accepted", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    // The agent has not continued yet: the request stays pending in the
    // transcript although the API accepted its answer.
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "ListSessionEvents") {
          const { events } = response.message as ListSessionEventsResponse;
          return {
            ...response,
            message: {
              ...response.message,
              events: events.filter(
                (e) => e.event.case !== "permissionResponse",
              ),
            },
          } as never;
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              const { event } = message as WatchSessionResponse;
              if (
                event.case === "transcriptEvent" &&
                event.value.event.case === "permissionResponse"
              ) {
                continue;
              }
              yield message;
            }
          })(),
        };
      },
    });
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    await click(within(request).getByRole("button", { name: "Allow once" }));
    await waitFor(() =>
      expect(within(request).queryByRole("button")).toBeNull(),
    );
    expect(within(request).getByText("Answer: Allow once")).toBeTruthy();
    await settle();
    expect(calls.filter((c) => c.method === "AnswerPermission")).toHaveLength(
      1,
    );
  });

  test("retries a permission answer under the same client message ID", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let dropReply = true;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "AnswerPermission" && dropReply) {
          // The first attempt fails, so its buttons stay for a retry. The
          // mock covers the dedup of an accepted answer whose reply was lost.
          dropReply = false;
          throw new ConnectError("answer reply was lost", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    await click(within(request).getByRole("button", { name: "Allow once" }));
    await waitFor(() =>
      expect(calls.filter((c) => c.method === "AnswerPermission")).toHaveLength(
        1,
      ),
    );
    await click(within(request).getByRole("button", { name: "Allow once" }));
    expect(await screen.findByText("The command finished.")).toBeTruthy();

    const answers = calls
      .filter((c) => c.method === "AnswerPermission")
      .map((c) => c.input as { clientMessageId: string; optionId: string });
    expect(answers).toHaveLength(2);
    expect(answers[0].clientMessageId).not.toBe("");
    expect(answers[1]).toMatchObject({
      clientMessageId: answers[0].clientMessageId,
      optionId: "allow",
    });
  });

  describe("permission answer retry after leaving the chat", () => {
    interface AnswerInput {
      clientMessageId: string;
      optionId: string;
    }

    /**
     * A transport that loses the reply of the first `AnswerPermission` call.
     * With `reachApi` the mock accepts that answer before the reply is lost;
     * without it the call fails before the API. While `hide.on` is set, the
     * transcript history and stream omit permission responses, so the request
     * stays visible after the console returns to the chat.
     */
    function lostReply({ reachApi }: { reachApi: boolean }) {
      const base = createMockTransport({ agentStepMs: 5 });
      const hide = { on: true };
      const accepted: unknown[] = [];
      let first = true;
      const { transport, calls } = recording({
        ...base,
        async unary(method, ...rest) {
          if (method.name === "AnswerPermission" && first) {
            first = false;
            if (reachApi) await base.unary(method, ...rest);
            throw new ConnectError("answer reply was lost", Code.Unavailable);
          }
          const response = await base.unary(method, ...rest);
          if (method.name === "AnswerPermission") {
            accepted.push(response.message);
          }
          if (method.name === "ListSessionEvents" && hide.on) {
            const { events } = response.message as ListSessionEventsResponse;
            return {
              ...response,
              message: {
                ...response.message,
                events: events.filter(
                  (e) => e.event.case !== "permissionResponse",
                ),
              },
            } as never;
          }
          return response;
        },
        async stream(method, ...rest) {
          const response = await base.stream(method, ...rest);
          if (method.name !== "WatchSession") return response;
          return {
            ...response,
            message: (async function* () {
              for await (const message of response.message) {
                const { event } = message as WatchSessionResponse;
                if (
                  hide.on &&
                  event.case === "transcriptEvent" &&
                  event.value.event.case === "permissionResponse"
                ) {
                  continue;
                }
                yield message;
              }
            })(),
          };
        },
      });
      const answers = () =>
        calls
          .filter((c) => c.method === "AnswerPermission")
          .map((c) => c.input as AnswerInput);
      return { transport, hide, answers, accepted };
    }

    async function answerAndLeave(
      transport: Transport,
      answers: () => AnswerInput[],
      option: string,
    ) {
      renderConsole(chatPath, { transport });
      const request = await screen.findByRole("article", {
        name: "Permission request for go test ./...",
      });
      await click(within(request).getByRole("button", { name: option }));
      await waitFor(() => expect(answers()).toHaveLength(1));
      await click(screen.getByRole("link", { name: "Settings" }));
      expect(window.location.pathname).toBe(`/orgs/${ACME}/settings`);
      await act(async () => {
        window.history.back();
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      expect(window.location.pathname).toBe(chatPath);
      return screen.findByRole("article", {
        name: "Permission request for go test ./...",
      });
    }

    test("replays an accepted answer under its original ID", async () => {
      const { transport, hide, answers, accepted } = lostReply({
        reachApi: true,
      });
      const request = await answerAndLeave(transport, answers, "Allow once");
      hide.on = false;
      await click(within(request).getByRole("button", { name: "Allow once" }));
      await waitFor(() => expect(answers()).toHaveLength(2));
      expect(answers()[1]).toMatchObject({
        clientMessageId: answers()[0].clientMessageId,
        optionId: "allow",
      });
      // The replay returned the recorded result instead of failing with
      // `failed_precondition`, which an answer under a new ID would.
      await waitFor(() => expect(accepted).toHaveLength(1));
      expect(await screen.findByText("The command finished.")).toBeTruthy();
    });

    test("reuses the ID of an answer that did not reach the API", async () => {
      const { transport, hide, answers } = lostReply({ reachApi: false });
      const request = await answerAndLeave(transport, answers, "Allow once");
      hide.on = false;
      await click(within(request).getByRole("button", { name: "Allow once" }));
      expect(await screen.findByText("The command finished.")).toBeTruthy();
      expect(answers()).toHaveLength(2);
      expect(answers()[1].clientMessageId).toBe(answers()[0].clientMessageId);
    });

    test("starts a new answer for a different option", async () => {
      const { transport, hide, answers } = lostReply({ reachApi: false });
      const request = await answerAndLeave(transport, answers, "Allow once");
      hide.on = false;
      await click(within(request).getByRole("button", { name: "Reject" }));
      await waitFor(() => expect(answers()).toHaveLength(2));
      expect(answers()[1].optionId).toBe("reject");
      expect(answers()[1].clientMessageId).not.toBe(
        answers()[0].clientMessageId,
      );
    });
  });

  test("disables the other options while one answer is pending and re-enables them after a failure", async () => {
    const held = holdResponse();
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "AnswerPermission") {
          const first =
            calls.filter((c) => c.method === "AnswerPermission").length === 1;
          if (first) await held.promise;
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    const answers = () =>
      calls
        .filter((c) => c.method === "AnswerPermission")
        .map((c) => c.input as { clientMessageId: string; optionId: string });
    const button = (name: string) =>
      within(request).getByRole("button", { name });
    await click(button("Allow once"));
    await waitFor(() => expect(answers()).toHaveLength(1));
    await waitFor(() =>
      expect(button("Reject").hasAttribute("disabled")).toBe(true),
    );
    expect(button("Always allow").hasAttribute("disabled")).toBe(true);
    await click(button("Reject"));
    await click(button("Always allow"));
    expect(answers()).toHaveLength(1);

    await act(async () => {
      held.reject(new ConnectError("answer reply was lost", Code.Unavailable));
    });
    await waitFor(() =>
      expect(button("Reject").hasAttribute("disabled")).toBe(false),
    );
    expect(button("Always allow").hasAttribute("disabled")).toBe(false);

    await click(button("Allow once"));
    expect(await screen.findByText("The command finished.")).toBeTruthy();
    expect(answers()).toHaveLength(2);
    expect(answers()[1].clientMessageId).toBe(answers()[0].clientMessageId);
  });

  test("keeps an outstanding permission answer locked after reopening the chat", async () => {
    const originalMatchMedia = window.matchMedia;
    window.matchMedia = ((query: string) =>
      ({
        matches: query.includes("max-width: 760px"),
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList) as typeof window.matchMedia;
    const held = holdResponse();
    const base = createMockTransport({
      agentStepMs: 5,
      failWatchSessions: () => Code.Unavailable,
    });
    const calls: { method: string; input: unknown }[] = [];
    let firstAttemptStarted = false;
    let firstAttemptPending = false;
    const transport: Transport = {
      ...base,
      async unary(method, signal, timeout, header, input, contextValues) {
        calls.push({ method: method.name, input });
        if (method.name === "ListSessionEvents") {
          const response = await base.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          const { events } = response.message as ListSessionEventsResponse;
          const last = events.reduce(
            (max, event) => (event.sequence > max ? event.sequence : max),
            0n,
          );
          return {
            ...response,
            message: {
              ...(response.message as object),
              events: [
                ...events,
                create(TranscriptEventSchema, {
                  sequence: last + 1n,
                  event: {
                    case: "permissionRequest",
                    value: {
                      permissionRequestId: "perm-other",
                      toolCallId: "tool-other",
                      options: [
                        {
                          optionId: "allow",
                          name: "Allow once",
                          kind: PermissionOptionKind.ALLOW_ONCE,
                        },
                        {
                          optionId: "deny",
                          name: "Deny",
                          kind: PermissionOptionKind.REJECT_ONCE,
                        },
                      ],
                    },
                  },
                }),
              ],
            },
          } as never;
        }
        if (method.name === "AnswerPermission") {
          const answer = input as {
            permissionRequestId: string;
            optionId: string;
            clientMessageId: string;
          };
          if (
            answer.permissionRequestId === "perm-2" &&
            answer.optionId === "allow" &&
            !firstAttemptStarted
          ) {
            firstAttemptStarted = true;
            firstAttemptPending = true;
            try {
              await held.promise;
            } finally {
              firstAttemptPending = false;
            }
            throw new ConnectError("answer reply was lost", Code.Unavailable);
          }
          if (answer.permissionRequestId === "perm-2" && firstAttemptPending) {
            throw new ConnectError(
              "the permission request is not pending",
              Code.FailedPrecondition,
            );
          }
        }
        return base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      },
      async stream(method, signal, timeout, header, input, contextValues) {
        const response = await base.stream(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const _ of response.message) {
              // Keep the watch open without delivering live updates.
            }
          })(),
        };
      },
    };
    const answers = () =>
      calls
        .filter((call) => call.method === "AnswerPermission")
        .map(
          (call) => call.input as { clientMessageId: string; optionId: string },
        );
    try {
      renderConsole(chatPath, { transport });
      const first = () =>
        screen.findByRole("article", {
          name: "Permission request for go test ./...",
        });
      const other = () =>
        screen.findByRole("article", {
          name: "Permission request for a tool call",
        });
      const firstRequest = await first();
      const otherRequest = await other();
      const button = (request: HTMLElement, name: string) =>
        within(request).getByRole("button", { name });
      expect(button(firstRequest, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );
      expect(button(firstRequest, "Reject").hasAttribute("disabled")).toBe(
        false,
      );
      expect(button(otherRequest, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );
      expect(button(otherRequest, "Deny").hasAttribute("disabled")).toBe(false);

      await click(button(firstRequest, "Allow once"));
      await waitFor(() => expect(answers()).toHaveLength(1));
      await waitFor(() =>
        expect(button(firstRequest, "Reject").hasAttribute("disabled")).toBe(
          true,
        ),
      );
      expect(button(firstRequest, "Allow once").hasAttribute("disabled")).toBe(
        true,
      );
      expect(button(otherRequest, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );
      expect(button(otherRequest, "Deny").hasAttribute("disabled")).toBe(false);

      await click(screen.getByRole("link", { name: "Back to the sessions" }));
      expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`);
      await act(async () => {
        window.history.back();
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      expect(window.location.pathname).toBe(chatPath);
      const reopenedFirst = await first();
      const reopenedOther = await other();
      expect(button(reopenedFirst, "Allow once").hasAttribute("disabled")).toBe(
        true,
      );
      expect(button(reopenedFirst, "Reject").hasAttribute("disabled")).toBe(
        true,
      );
      expect(button(reopenedOther, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );
      expect(button(reopenedOther, "Deny").hasAttribute("disabled")).toBe(
        false,
      );

      await click(button(reopenedFirst, "Reject"));
      expect(answers()).toHaveLength(1);

      await act(async () => {
        held.reject(
          new ConnectError("answer reply was lost", Code.Unavailable),
        );
      });
      await settle();
      await waitFor(() =>
        expect(button(reopenedFirst, "Reject").hasAttribute("disabled")).toBe(
          false,
        ),
      );
      expect(button(reopenedFirst, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );

      await click(button(reopenedFirst, "Allow once"));
      await waitFor(() => expect(answers()).toHaveLength(2));
      expect(answers()[1]).toMatchObject({
        clientMessageId: answers()[0].clientMessageId,
        optionId: "allow",
      });
      await waitFor(() =>
        expect(within(reopenedFirst).queryByRole("button")).toBeNull(),
      );
      expect(button(reopenedOther, "Allow once").hasAttribute("disabled")).toBe(
        false,
      );
    } finally {
      window.matchMedia = originalMatchMedia;
    }
  });

  test("offers sign-in when a permission answer is unauthenticated", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "AnswerPermission") {
          throw new ConnectError("expired", Code.Unauthenticated);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    await click(within(request).getByRole("button", { name: "Allow once" }));
    expect(
      await screen.findByRole("button", { name: "Sign in with Delino" }),
    ).toBeTruthy();
  });

  test.each([true, false])(
    "keeps the sign-in outcome from the newer attempt when it fails: %s",
    async (newerFails) => {
      const older = holdResponse();
      const newer = holdResponse();
      const base = createMockTransport();
      const actions = createRouterTransport((router) =>
        router.service(SessionService, {
          async answerPermission() {
            await older.promise;
            return {};
          },
          async cancelTurn() {
            await newer.promise;
            return {};
          },
        }),
      );
      const { transport, calls } = recording({
        ...base,
        unary(method, ...args) {
          return method.name === "AnswerPermission" ||
            method.name === "CancelTurn"
            ? actions.unary(method, ...args)
            : base.unary(method, ...args);
        },
      });
      renderConsole(chatPath, { transport });
      const transcript = await screen.findByRole("region", {
        name: "Transcript",
      });
      await click(
        within(transcript).getByRole("button", { name: "Allow once" }),
      );
      const stop = screen.getByRole("button", { name: "Stop" });
      await click(stop);
      expect(calls.map(({ method }) => method)).toEqual(
        expect.arrayContaining(["AnswerPermission", "CancelTurn"]),
      );

      const expired = new ConnectError("expired", Code.Unauthenticated);
      const signIn = () =>
        screen.queryByRole("button", { name: "Sign in with Delino" });
      const allow = within(transcript).getByRole("button", {
        name: "Allow once",
      });
      await act(async () => {
        if (newerFails) newer.reject(expired);
        else newer.resolve();
      });
      await waitFor(() => expect(stop.hasAttribute("disabled")).toBe(false));
      expect(signIn() !== null).toBe(newerFails);

      await act(async () => {
        if (newerFails) older.resolve();
        else older.reject(expired);
      });
      if (newerFails) {
        // The accepted answer replaces the choices of its request.
        await waitFor(() => expect(allow.isConnected).toBe(false));
        expect(within(transcript).getByText("Answer: Allow once")).toBeTruthy();
      } else {
        await waitFor(() => expect(allow.getAttribute("aria-busy")).toBeNull());
      }
      expect(signIn() !== null).toBe(newerFails);
      expect(screen.getByRole("region", { name: "Transcript" })).toBe(
        transcript,
      );
    },
  );

  test("sends a message, shows the reply and stops a running turn", async () => {
    // The held turn stays running until Stop, so the Stop button cannot
    // disappear before the test finds and clicks it on a slow machine.
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5, holdTurns: true }),
    );
    renderConsole(chatPath, { transport });
    const message = await screen.findByRole("textbox", { name: "Message" });
    await type(message, "Explain the fix");
    await click(screen.getByRole("button", { name: "Send" }));
    expect(calls.find((c) => c.method === "SendMessage")?.input).toMatchObject({
      text: "Explain the fix",
    });
    expect(
      await screen.findByText("I read your message: Explain the fix"),
    ).toBeTruthy();
    const stop = await screen.findByRole("button", { name: "Stop" });
    await click(stop);
    expect(calls.some((c) => c.method === "CancelTurn")).toBe(true);
    expect(await screen.findByText("Turn stopped")).toBeTruthy();
  });

  test.each([
    { prompt: "Delayed reply", elapsed: 0, beforeStop: [] },
    { prompt: "Delayed permission", elapsed: 0, beforeStop: [] },
    {
      prompt: "Reply before stop",
      elapsed: 100,
      beforeStop: ["agentMessageChunk"],
    },
    {
      prompt: "permission",
      elapsed: 100,
      beforeStop: ["toolCall", "permissionRequest"],
    },
  ])(
    "cancels outstanding work for $prompt",
    async ({ prompt, elapsed, beforeStop }) => {
      rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        const client = createClient(
          SessionService,
          createMockTransport({ agentStepMs: 100 }),
        );
        const session = {
          organizationId: ACME,
          sessionId: MOCK_IDS.activeSession,
        };
        const baseline = await client.listSessionEvents(session);
        const afterSequence = baseline.events.at(-1)?.sequence;
        const events = async () =>
          (
            await client.listSessionEvents({ ...session, afterSequence })
          ).events.map(({ event }) => event);

        const sent = await client.sendMessage({
          ...session,
          clientMessageId: "send-first",
          text: prompt,
        });
        await rs.advanceTimersByTimeAsync(elapsed);
        await client.cancelTurn({ ...session, clientMessageId: "stop" });
        await client.cancelTurn({ ...session, clientMessageId: "stop-again" });
        const rejected = (await events()).find(
          ({ case: kind }) => kind === "inputRejected",
        );
        expect(rejected).toMatchObject({
          value: {
            inputId: expect.any(String),
            reason: InputRejectionReason.NO_ACTIVE_TURN,
          },
        });
        // A replay of the idle cancel must not reject the input twice.
        await client.cancelTurn({ ...session, clientMessageId: "stop-again" });
        await rs.advanceTimersByTimeAsync(200);

        const stopped = await events();
        const waitingForPermission = beforeStop.includes("permissionRequest");
        expect(stopped.map(({ case: kind }) => kind)).toEqual([
          "inputAccepted",
          "userMessageChunk",
          "sessionState",
          ...beforeStop,
          ...(waitingForPermission ? ["sessionState"] : []),
          "inputAccepted",
          ...(waitingForPermission ? ["permissionResponse"] : []),
          "turnEnded",
          "sessionState",
          "inputRejected",
        ]);
        expect(stopped[0]).toMatchObject({ value: { inputId: sent.inputId } });
        expect(stopped[1]).toMatchObject({
          value: { promptInputId: sent.inputId },
        });
        expect(
          stopped.filter(({ case: kind }) => kind === "inputRejected"),
        ).toEqual([rejected]);
        expect(
          stopped.filter(({ case: kind }) => kind === "turnEnded"),
        ).toEqual([
          {
            case: "turnEnded",
            value: expect.objectContaining({
              stopReason: StopReason.CANCELLED,
            }),
          },
        ]);
        const request = stopped.find(
          (event) => event.case === "permissionRequest",
        );
        if (request) {
          expect(
            stopped.find(({ case: kind }) => kind === "permissionResponse"),
          ).toMatchObject({
            value: {
              permissionRequestId: request.value.permissionRequestId,
              outcome: PermissionOutcome.CANCELLED,
            },
          });
          await expect(
            client.answerPermission({
              ...session,
              permissionRequestId: request.value.permissionRequestId,
              optionId: "allow",
            }),
          ).rejects.toMatchObject({ code: Code.FailedPrecondition });
        }

        await client.sendMessage({
          ...session,
          clientMessageId: "send-next",
          text: "Next prompt",
        });
        await rs.advanceTimersByTimeAsync(200);
        const next = (await events()).slice(stopped.length);
        expect(next.map(({ case: kind }) => kind)).toEqual([
          "inputAccepted",
          "userMessageChunk",
          "sessionState",
          "agentMessageChunk",
          "turnEnded",
          "sessionState",
        ]);
        expect(next[3]).toMatchObject({
          value: {
            content: { block: { value: "I read your message: Next prompt" } },
          },
        });
        expect(next[4]).toMatchObject({
          value: { stopReason: StopReason.END_TURN },
        });
      } finally {
        rs.useRealTimers();
      }
    },
  );

  test("stops permission work after the answer and leaves the next turn running", async () => {
    rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const client = createClient(
        SessionService,
        createMockTransport({ agentStepMs: 100 }),
      );
      const session = {
        organizationId: ACME,
        sessionId: MOCK_IDS.activeSession,
      };
      const { events } = await client.listSessionEvents(session);
      const afterSequence = events.at(-1)?.sequence;

      await client.answerPermission({
        ...session,
        permissionRequestId: "perm-2",
        optionId: "allow",
      });
      await client.cancelTurn({ ...session, clientMessageId: "stop" });
      await client.sendMessage({
        ...session,
        clientMessageId: "send-next",
        text: "Next prompt",
      });
      await rs.advanceTimersByTimeAsync(50);
      expect((await client.getSession(session)).session?.state).toBe(
        SessionState.RUNNING,
      );
      await rs.advanceTimersByTimeAsync(150);

      const { events: result } = await client.listSessionEvents({
        ...session,
        afterSequence,
      });
      expect(result.map(({ event }) => event.case)).toEqual([
        "permissionResponse",
        "sessionState",
        "inputAccepted",
        "turnEnded",
        "sessionState",
        "inputAccepted",
        "userMessageChunk",
        "sessionState",
        "agentMessageChunk",
        "turnEnded",
        "sessionState",
      ]);
      expect(
        result
          .map(({ event }) => event)
          .filter((event) => event.case === "turnEnded")
          .map((event) => event.value.stopReason),
      ).toEqual([StopReason.CANCELLED, StopReason.END_TURN]);
    } finally {
      rs.useRealTimers();
    }
  });

  test("clears a send error when the draft is replaced", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let rejectSend = true;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SendMessage" && rejectSend) {
          rejectSend = false;
          throw new ConnectError("Message rejected", Code.InvalidArgument);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(chatPath, { transport });
    const message = await screen.findByRole("textbox", { name: "Message" });
    await type(message, "Rejected message");
    await click(screen.getByRole("button", { name: "Send" }));
    expect(
      await screen.findByText("Message rejected (invalid_argument)"),
    ).toBeTruthy();
    expect((message as HTMLTextAreaElement).value).toBe("Rejected message");

    await type(message, "Adjusted.");

    expect(
      screen.queryByText("Message rejected (invalid_argument)"),
    ).toBeNull();
    expect((message as HTMLTextAreaElement).value).toBe("Adjusted.");
  });

  test("reuses the message ID when a failed send is retried", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const sent: { clientMessageId: string; text: string }[] = [];
    let loseResponse = true;
    const transport: Transport = {
      ...base,
      async unary(method, signal, timeout, header, input, contextValues) {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        if (method.name === "SendMessage") {
          sent.push(input as { clientMessageId: string; text: string });
          // The server accepted the first message, but its response is lost.
          if (loseResponse) {
            loseResponse = false;
            throw new ConnectError("connection reset", Code.Unavailable);
          }
        }
        return response;
      },
    };
    renderConsole(chatPath, { transport });
    const message = await screen.findByRole("textbox", { name: "Message" });
    await type(message, "Explain the fix");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect((message as HTMLTextAreaElement).value).toBe("Explain the fix");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]!.clientMessageId).toBe(sent[0]!.clientMessageId);
    await waitFor(() =>
      expect((message as HTMLTextAreaElement).value).toBe(""),
    );
    await type(message, "Explain the fix");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(3));
    expect(sent[2]!.clientMessageId).not.toBe(sent[0]!.clientMessageId);
  });

  test("reuses the ID of an earlier failed send after another send fails", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const sent: { clientMessageId: string; text: string }[] = [];
    // The first two sends reach the server, but their responses are lost.
    let lost = 2;
    const transport: Transport = {
      ...base,
      async unary(method, signal, timeout, header, input, contextValues) {
        const response = await base.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
        if (method.name === "SendMessage") {
          sent.push(input as { clientMessageId: string; text: string });
          if (lost > 0) {
            lost -= 1;
            throw new ConnectError("connection reset", Code.Unavailable);
          }
        }
        return response;
      },
    };
    renderConsole(chatPath, { transport });
    const message = await screen.findByRole("textbox", { name: "Message" });
    await type(message, "Prompt A");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    await type(message, "Prompt B");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]!.clientMessageId).not.toBe(sent[0]!.clientMessageId);
    await type(message, "Prompt A");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toHaveLength(3));
    expect(sent[2]!.text).toBe("Prompt A");
    expect(sent[2]!.clientMessageId).toBe(sent[0]!.clientMessageId);
  });

  test("keeps a draft typed while a message is sending", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let release: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SendMessage") await held;
        return base.unary(method, ...rest);
      },
    };
    renderConsole(chatPath, { transport });
    const message = await screen.findByRole("textbox", { name: "Message" });
    await type(message, "Explain the fix");
    await click(screen.getByRole("button", { name: "Send" }));
    await type(message, "And add a test");
    await act(async () => release());
    await settle();
    expect((message as HTMLTextAreaElement).value).toBe("And add a test");
  });

  test("stops a turn that waits for a permission answer", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(chatPath, { transport });
    await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    await click(await screen.findByRole("button", { name: "Stop" }));
    expect(calls.some((c) => c.method === "CancelTurn")).toBe(true);
    expect(await screen.findByText("Turn stopped")).toBeTruthy();
  });

  test("shows a read-only policy without mode controls or permission choices", async () => {
    const base = createMockTransport();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          const { session } = response.message as GetSessionResponse;
          if (session) session.permissionMode = PermissionMode.READ_ONLY;
        }
        return response;
      },
    };
    renderConsole(chatPath, { transport });
    const request = await screen.findByRole("article", {
      name: "Permission request for go test ./...",
    });
    expect(screen.getByText("Claude Code · Read-only")).toBeTruthy();
    expect(screen.getByText("Mode: Default · Read-only")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Mode and model" })).toBeNull();
    expect(
      within(request).queryByRole("button", { name: "Allow once" }),
    ).toBeNull();
    expect(screen.getByRole("button", { name: "Stop" })).toBeTruthy();
    expect(screen.getByRole("textbox", { name: "Message" })).toBeTruthy();
  });

  test("switches between auto-approve and ask in the mode menu, selects a model and Esc closes it", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const permissions = () =>
      within(dialog).getByRole("combobox", { name: "Permissions" });
    const permissionModes = () =>
      calls
        .filter((c) => c.method === "SetSessionMode")
        .map(
          (c) =>
            (c.input as { mode?: { case?: string; value?: unknown } }).mode,
        );
    await choose(permissions(), "Auto-approve");
    await waitFor(() =>
      expect(permissions().textContent).toContain("Auto-approve"),
    );
    expect(permissionModes()).toEqual([
      { case: "permissionMode", value: PermissionMode.AUTO_APPROVE },
    ]);
    await choose(permissions(), "Ask before tools run");
    await waitFor(() =>
      expect(permissions().textContent).toContain("Ask before tools run"),
    );
    expect(permissionModes()).toEqual([
      { case: "permissionMode", value: PermissionMode.AUTO_APPROVE },
      { case: "permissionMode", value: PermissionMode.ASK },
    ]);
    await choose(
      within(dialog).getByRole("combobox", { name: "Model" }),
      "Opus",
    );
    expect(
      calls.find((c) => c.method === "SetSessionConfigOption")?.input,
    ).toMatchObject({
      configOptionId: "model",
      valueId: "opus",
    });
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  test("marks a configuration option with no choices as unavailable", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const emptyModel = create(ConfigOptionSchema, {
      configOptionId: "model",
      name: "Model",
      category: ConfigOptionCategory.MODEL,
      currentValueId: "",
      values: [],
    });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          const { session } = response.message as GetSessionResponse;
          if (session?.agent) session.agent.configOptions = [emptyModel];
        }
        if (method.name === "ListSessionEvents") {
          const message = response.message as ListSessionEventsResponse;
          for (const event of message.events) {
            if (event.event?.case === "configOptions") {
              event.event.value.options = [emptyModel];
            }
          }
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            const iterator = response.message[Symbol.asyncIterator]();
            try {
              for (;;) {
                const next = await iterator.next();
                if (next.done) return;
                const value = next.value;
                const watched = value as WatchSessionResponse;
                if (
                  watched.event.case === "transcriptEvent" &&
                  watched.event.value.event?.case === "configOptions"
                ) {
                  watched.event.value.event.value.options = [emptyModel];
                }
                if (
                  watched.event.case === "session" &&
                  watched.event.value.agent
                ) {
                  watched.event.value.agent.configOptions = [emptyModel];
                }
                yield value;
              }
            } finally {
              await iterator.return?.();
            }
          })(),
        };
      },
    };
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const model = within(dialog).getByRole("combobox", { name: "Model" });
    expect(isDisabled(model)).toBe(true);
    expect(
      within(dialog).getByText(
        "The agent supplied no choices for this setting.",
      ),
    ).toBeTruthy();
  });

  test("labels configuration options that have no name", async () => {
    const options = [
      create(ConfigOptionSchema, {
        configOptionId: "synthetic-speed",
        name: "",
        description: "Speed",
        category: ConfigOptionCategory.SPEED,
        currentValueId: "fast",
        values: [{ valueId: "fast", name: "Fast" }],
      }),
      create(ConfigOptionSchema, {
        configOptionId: "synthetic-config",
        name: "   ",
        description: "  ",
        category: ConfigOptionCategory.MODEL_CONFIG,
        currentValueId: "alpha",
        values: [{ valueId: "alpha", name: "Alpha" }],
      }),
      create(ConfigOptionSchema, {
        configOptionId: "synthetic-other",
        name: "",
        description: "",
        category: ConfigOptionCategory.OTHER,
        currentValueId: "one",
        values: [{ valueId: "one", name: "One" }],
      }),
    ];
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name !== "ListSessionEvents") return response;
        const message = response.message as ListSessionEventsResponse;
        return {
          ...response,
          message: {
            ...message,
            events: message.events.map((event) =>
              event.event?.case === "configOptions"
                ? create(TranscriptEventSchema, {
                    sequence: event.sequence,
                    event: {
                      case: "configOptions",
                      value: { options },
                    },
                  })
                : event,
            ),
          },
        } as never;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message as AsyncIterable<WatchSessionResponse>) {
              const event = message.event;
              if (
                event.case === "transcriptEvent" &&
                event.value.event?.case === "configOptions"
              ) {
                yield create(WatchSessionResponseSchema, {
                  event: {
                    case: "transcriptEvent",
                    value: {
                      sequence: event.value.sequence,
                      event: {
                        case: "configOptions",
                        value: { options },
                      },
                    },
                  },
                });
                continue;
              }
              yield message;
            }
          })(),
        } as never;
      },
    };
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    expect(
      await within(dialog).findByRole("combobox", { name: "Speed" }),
    ).toBeTruthy();
    expect(
      within(dialog).getByRole("combobox", { name: "Model configuration" }),
    ).toBeTruthy();
    expect(
      within(dialog).getByRole("combobox", { name: "Configuration option" }),
    ).toBeTruthy();
  });

  test("offers only the mode and configuration choices that the API accepts", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const longId = "x".repeat(201);
    const modes = [
      create(SessionModeSchema, { modeId: "", name: "Empty mode" }),
      create(SessionModeSchema, { modeId: longId, name: "Long mode" }),
      create(SessionModeSchema, { modeId: "default", name: "Default" }),
      create(SessionModeSchema, { modeId: "plan", name: "Plan" }),
    ];
    const configOptions = [
      create(ConfigOptionSchema, {
        configOptionId: "model",
        name: "Model",
        currentValueId: "opus",
        values: [
          { valueId: "opus", name: "Opus" },
          { valueId: "sonnet", name: "Sonnet" },
          { valueId: "y".repeat(200), name: "Longest" },
          { valueId: "", name: "Auto" },
          { valueId: longId, name: "Too long" },
          { valueId: "bad\nvalue", name: "Control" },
        ],
      }),
      create(ConfigOptionSchema, {
        configOptionId: "effort",
        name: "Effort",
        currentValueId: "high",
        values: [
          { valueId: "high", name: "High" },
          { valueId: "", name: "Auto" },
        ],
      }),
      create(ConfigOptionSchema, {
        configOptionId: "empty",
        name: "Empty option",
        currentValueId: "",
        values: [{ valueId: "", name: "Auto" }],
      }),
      create(ConfigOptionSchema, {
        configOptionId: longId,
        name: "Long option",
        values: [{ valueId: "a", name: "A" }],
      }),
    ];
    const replace = (event: TranscriptEvent): TranscriptEvent => {
      if (event.event.case === "configOptions") {
        return {
          ...event,
          event: {
            ...event.event,
            value: { ...event.event.value, options: configOptions },
          },
        };
      }
      if (event.event.case === "modeChanged") {
        return {
          ...event,
          event: {
            ...event.event,
            value: { ...event.event.value, availableModes: modes },
          },
        };
      }
      return event;
    };
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          const { session } = response.message as GetSessionResponse;
          if (session?.agent) {
            session.agent.availableModes = modes;
            session.agent.configOptions = configOptions;
          }
          return response;
        }
        if (method.name !== "ListSessionEvents") return response;
        const { events } = response.message as ListSessionEventsResponse;
        return {
          ...response,
          message: { ...response.message, events: events.map(replace) },
        } as never;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            for await (const message of response.message) {
              const { event } = message as WatchSessionResponse;
              yield event.case === "transcriptEvent"
                ? {
                    ...message,
                    event: { ...event, value: replace(event.value) },
                  }
                : message;
            }
          })(),
        } as never;
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(chatPath, { transport: recorded });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const empty = within(dialog).getByRole("combobox", {
      name: "Empty option",
    });
    expect(isDisabled(empty)).toBe(true);
    expect(
      within(dialog).getByText(
        "The agent supplied no choices for this setting.",
      ),
    ).toBeTruthy();
    expect(
      within(dialog).queryByRole("combobox", { name: "Long option" }),
    ).toBeNull();
    const mode = within(dialog).getByRole("combobox", { name: "Mode" });
    await click(mode);
    expect(screen.queryByRole("option", { name: "Empty mode" })).toBeNull();
    expect(screen.queryByRole("option", { name: "Long mode" })).toBeNull();
    await click(await screen.findByRole("option", { name: "Plan" }));
    await waitFor(() =>
      expect(
        calls.find((c) => c.method === "SetSessionMode")?.input,
      ).toMatchObject({ mode: { case: "modeId", value: "plan" } }),
    );
    const model = within(dialog).getByRole("combobox", { name: "Model" });
    await click(model);
    expect(screen.queryByRole("option", { name: "Auto" })).toBeNull();
    expect(screen.queryByRole("option", { name: "Too long" })).toBeNull();
    expect(screen.queryByRole("option", { name: "Control" })).toBeNull();
    expect(await screen.findByRole("option", { name: "Longest" })).toBeTruthy();
    await click(await screen.findByRole("option", { name: "Sonnet" }));
    await waitFor(() =>
      expect(
        calls.find((c) => c.method === "SetSessionConfigOption")?.input,
      ).toMatchObject({ configOptionId: "model", valueId: "sonnet" }),
    );
  });

  test("distinguishes model choices with the same display name", async () => {
    const options = [
      create(ConfigOptionSchema, {
        configOptionId: "model",
        name: "Model",
        currentValueId: "fast-a",
        values: [
          {
            valueId: "fast-a",
            name: "Fast",
            description: "Fast answers",
          },
          {
            valueId: "fast-b",
            name: "Fast",
            description: "Fast with deeper reasoning",
          },
        ],
      }),
    ];
    const base = createMockTransport({ agentStepMs: 5 });
    const { transport, calls } = recording(withConfigOptions(base, options));
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    await click(within(dialog).getByRole("combobox", { name: "Model" }));
    const choices = await screen.findAllByRole("option");
    expect(choices.map((choice) => choice.textContent)).toEqual([
      "Fast (Fast answers)",
      "Fast (Fast with deeper reasoning)",
    ]);
    await click(
      screen.getByRole("option", { name: "Fast (Fast with deeper reasoning)" }),
    );
    expect(
      calls.find((c) => c.method === "SetSessionConfigOption")?.input,
    ).toMatchObject({ configOptionId: "model", valueId: "fast-b" });
  });

  test("falls back to value IDs when model choices lack descriptions", async () => {
    const options = [
      create(ConfigOptionSchema, {
        configOptionId: "model",
        name: "Model",
        currentValueId: "fast-a",
        values: [
          { valueId: "fast-a", name: "Fast" },
          { valueId: "fast-b", name: "Fast" },
        ],
      }),
    ];
    const base = createMockTransport({ agentStepMs: 5 });
    renderConsole(chatPath, {
      transport: withConfigOptions(base, options),
    });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    await click(within(dialog).getByRole("combobox", { name: "Model" }));
    const choices = await screen.findAllByRole("option");
    expect(choices.map((choice) => choice.textContent)).toEqual([
      "Fast (fast-a)",
      "Fast (fast-b)",
    ]);
  });

  test("clears the session options after an empty transcript update", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const clearGate = holdResponse();
    const updateGate = holdResponse();
    const optionsEvent = (sequence: bigint, ids: string[]) =>
      create(WatchSessionResponseSchema, {
        event: {
          case: "transcriptEvent",
          value: {
            sequence,
            event: {
              case: "configOptions",
              value: {
                options: ids.map((id) => ({
                  configOptionId: id,
                  name: id,
                  currentValueId: "high",
                  values: [
                    { valueId: "low", name: "Low" },
                    { valueId: "high", name: "High" },
                  ],
                })),
              },
            },
          },
        },
      });
    // The seeded transcript advertises the model option. Drop that event so
    // that the older session metadata is the only source until the updates.
    const transport: Transport = {
      ...base,
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            // The base stream stays open, so race its next message against
            // the gates that publish the injected updates.
            const iterator = response.message[Symbol.asyncIterator]();
            const injected = [
              { gate: clearGate, event: optionsEvent(100_000n, []) },
              { gate: updateGate, event: optionsEvent(100_001n, ["effort"]) },
            ];
            let next = iterator.next();
            let published = 0;
            try {
              for (;;) {
                const gated = injected[published];
                const winner = await Promise.race([
                  next,
                  ...(gated ? [gated.gate.promise.then(() => null)] : []),
                ]);
                if (winner === null) {
                  published++;
                  yield gated!.event as never;
                  continue;
                }
                if (winner.done) return;
                next = iterator.next();
                const { event } = winner.value as WatchSessionResponse;
                if (
                  event.case === "transcriptEvent" &&
                  event.value.event?.case === "configOptions"
                ) {
                  continue;
                }
                yield winner.value;
              }
            } finally {
              await iterator.return?.();
            }
          })(),
        };
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(chatPath, { transport: recorded });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    // Before the first update, the metadata supplies the options.
    expect(
      within(dialog).getByRole("combobox", { name: "Model" }),
    ).toBeTruthy();

    // An empty update is an explicit clear, not a missing update.
    await act(async () => clearGate.resolve());
    await waitFor(() =>
      expect(within(dialog).queryByRole("combobox", { name: "Model" })).toBe(
        null,
      ),
    );

    // A later nonempty update shows its own controls.
    await act(async () => updateGate.resolve());
    const effort = await within(dialog).findByRole("combobox", {
      name: "effort",
    });
    expect(within(dialog).queryByRole("combobox", { name: "Model" })).toBe(
      null,
    );
    await choose(effort, "Low");
    expect(
      calls.find((c) => c.method === "SetSessionConfigOption")?.input,
    ).toMatchObject({ configOptionId: "effort", valueId: "low" });
  });

  test("clears the session modes after an empty mode snapshot", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const clearGate = holdResponse();
    const updateGate = holdResponse();
    const modeEvent = (
      sequence: bigint,
      currentModeId: string,
      modeIds: string[],
    ) =>
      create(WatchSessionResponseSchema, {
        event: {
          case: "transcriptEvent",
          value: {
            sequence,
            event: {
              case: "modeChanged",
              value: {
                currentModeId,
                availableModes: modeIds.map((id) => ({
                  modeId: id,
                  name: `Mode ${id}`,
                })),
              },
            },
          },
        },
      });
    // The seeded transcript advertises the modes. Drop that event so that
    // the older session metadata is the only source until the updates.
    const transport: Transport = {
      ...base,
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            // The base stream stays open, so race its next message against
            // the gates that publish the injected updates.
            const iterator = response.message[Symbol.asyncIterator]();
            const injected = [
              { gate: clearGate, event: modeEvent(100_000n, "", []) },
              {
                gate: updateGate,
                event: modeEvent(100_001n, "review", ["review", "build"]),
              },
            ];
            let next = iterator.next();
            let published = 0;
            try {
              for (;;) {
                const gated = injected[published];
                const winner = await Promise.race([
                  next,
                  ...(gated ? [gated.gate.promise.then(() => null)] : []),
                ]);
                if (winner === null) {
                  published++;
                  yield gated!.event as never;
                  continue;
                }
                if (winner.done) return;
                next = iterator.next();
                const { event } = winner.value as WatchSessionResponse;
                if (
                  event.case === "transcriptEvent" &&
                  event.value.event?.case === "modeChanged"
                ) {
                  continue;
                }
                yield winner.value;
              }
            } finally {
              await iterator.return?.();
            }
          })(),
        };
      },
    };
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    // Before the first snapshot, the metadata supplies the modes.
    expect(within(dialog).getByRole("combobox", { name: "Mode" })).toBeTruthy();

    // An empty snapshot is an explicit clear, not a missing update. The
    // permissions control stays.
    await act(async () => clearGate.resolve());
    await waitFor(() =>
      expect(within(dialog).queryByRole("combobox", { name: "Mode" })).toBe(
        null,
      ),
    );
    expect(
      within(dialog).getByRole("combobox", { name: "Permissions" }),
    ).toBeTruthy();

    // A later nonempty snapshot shows its own modes and selection.
    await act(async () => updateGate.resolve());
    const mode = await within(dialog).findByRole("combobox", { name: "Mode" });
    await waitFor(() => expect(mode.textContent).toContain("Mode review"));
  });

  test("clears the previous permission selection on an empty mode snapshot", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const approveGate = holdResponse();
    const sessionGate = holdResponse();
    const clearGate = holdResponse();
    const target = { organizationId: ACME, sessionId: MOCK_IDS.activeSession };
    const { session: seeded } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const running: Session = {
      ...seeded!,
      state: SessionState.RUNNING,
      permissionMode: PermissionMode.ASK,
    };
    const autoApproved: Session = {
      ...running,
      permissionMode: PermissionMode.AUTO_APPROVE,
    };
    const modeEvent = (
      sequence: bigint,
      currentModeId: string,
      modeIds: string[],
      permissionMode?: PermissionMode,
    ) =>
      create(WatchSessionResponseSchema, {
        event: {
          case: "transcriptEvent",
          value: {
            sequence,
            event: {
              case: "modeChanged",
              value: {
                currentModeId,
                availableModes: modeIds.map((id) => ({
                  modeId: id,
                  name: `Mode ${id}`,
                })),
                ...(permissionMode === undefined ? {} : { permissionMode }),
              },
            },
          },
        },
      });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "GetSession") {
          return {
            ...response,
            message: { ...response.message, session: running },
          } as never;
        }
        if (method.name === "ListSessionEvents") {
          return {
            ...response,
            message: create(ListSessionEventsResponseSchema, {
              events: [
                create(TranscriptEventSchema, {
                  sequence: 100n,
                  event: {
                    case: "modeChanged",
                    value: {
                      currentModeId: "default",
                      availableModes: [{ modeId: "default", name: "Default" }],
                      permissionMode: PermissionMode.ASK,
                    },
                  },
                }),
              ],
              nextSequence: 0n,
            }),
          } as never;
        }
        return response;
      },
      async stream(method, ...rest) {
        const response = await base.stream(method, ...rest);
        if (method.name !== "WatchSession") return response;
        return {
          ...response,
          message: (async function* () {
            // The base stream stays open, so race its next message against
            // the gates that publish the injected updates.
            const iterator = response.message[Symbol.asyncIterator]();
            const injected = [
              {
                gate: approveGate,
                event: modeEvent(
                  100_000n,
                  "default",
                  ["default"],
                  PermissionMode.AUTO_APPROVE,
                ),
              },
              {
                gate: sessionGate,
                event: create(WatchSessionResponseSchema, {
                  event: { case: "session", value: autoApproved },
                }),
              },
              { gate: clearGate, event: modeEvent(100_001n, "", []) },
            ];
            let next = iterator.next();
            let published = 0;
            try {
              for (;;) {
                const gated = injected[published];
                const winner = await Promise.race([
                  next,
                  ...(gated ? [gated.gate.promise.then(() => null)] : []),
                ]);
                if (winner === null) {
                  published++;
                  yield gated!.event as never;
                  continue;
                }
                if (winner.done) return;
                next = iterator.next();
                const { event } = winner.value as WatchSessionResponse;
                if (event.case === "transcriptEvent") continue;
                yield winner.value;
              }
            } finally {
              await iterator.return?.();
            }
          })(),
        } as never;
      },
    };
    renderConsole(chatPath, { transport });
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    let dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const permissions = () =>
      within(dialog).getByRole("combobox", { name: "Permissions" });
    expect(permissions().textContent).toContain("Ask before tools run");

    // The running session reports AUTO_APPROVE in both the transcript and
    // the session snapshot.
    await act(async () => approveGate.resolve());
    await waitFor(() =>
      expect(permissions().textContent).toContain("Auto-approve"),
    );
    await act(async () => sessionGate.resolve());
    await settle();
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    // An explicit empty mode snapshot clears the permission selection instead
    // of keeping the previous or the session metadata value.
    await act(async () => clearGate.resolve());
    await waitFor(() =>
      expect(screen.getByText("Claude Code · Unknown")).toBeTruthy(),
    );
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    expect(within(dialog).queryByRole("combobox", { name: "Mode" })).toBeNull();
    expect(permissions().textContent).toContain("Unknown");
    expect(permissions().textContent).not.toContain("Auto-approve");
  });

  test.each([
    { name: "a page read that fails", outcome: "failed" as const },
    { name: "a page read that is still pending", outcome: "pending" as const },
  ])(
    "keeps the session metadata options while the history has $name",
    async ({ outcome }) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const secondPage = holdResponse();
      // The sequences lie beyond the seeded transcript, so the live watch
      // replays nothing over them. The first page ends with older snapshots than the session metadata:
      // other modes and options, and the other permission mode.
      const staleEvents = [
        create(TranscriptEventSchema, {
          sequence: 100_000n,
          event: {
            case: "modeChanged",
            value: {
              currentModeId: "stale",
              availableModes: [{ modeId: "stale", name: "Stale mode" }],
              permissionMode: PermissionMode.AUTO_APPROVE,
            },
          },
        }),
        create(TranscriptEventSchema, {
          sequence: 100_001n,
          event: {
            case: "configOptions",
            value: {
              options: [
                {
                  configOptionId: "stale",
                  name: "Stale option",
                  currentValueId: "a",
                  values: [{ valueId: "a", name: "A" }],
                },
              ],
            },
          },
        }),
      ];
      let pages = 0;
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name !== "ListSessionEvents") {
            return base.unary(method, ...rest);
          }
          pages++;
          if (pages === 1) {
            const response = await base.unary(method, ...rest);
            return {
              ...response,
              message: create(ListSessionEventsResponseSchema, {
                events: staleEvents,
                nextSequence: 100_001n,
              }),
            } as never;
          }
          await secondPage.promise;
          const response = await base.unary(method, ...rest);
          return {
            ...response,
            message: create(ListSessionEventsResponseSchema, {
              events: [],
              nextSequence: 0n,
            }),
          } as never;
        },
      };
      renderConsole(chatPath, { transport });
      await click(
        await screen.findByRole("button", { name: "Mode and model" }),
      );
      const dialog = await screen.findByRole("dialog", {
        name: "Mode and model",
      });
      await waitFor(() => expect(pages).toBe(2));
      if (outcome === "failed") {
        secondPage.reject(new ConnectError("unavailable", Code.Unavailable));
      }
      if (outcome === "failed") {
        await screen.findByRole("button", { name: "Try again" });
      }
      // The metadata supplies the controls, and the prefix does not.
      const mode = within(dialog).getByRole("combobox", { name: "Mode" });
      expect(mode.textContent).not.toContain("Stale mode");
      expect(
        within(dialog).getByRole("combobox", { name: "Model" }),
      ).toBeTruthy();
      expect(
        within(dialog).queryByRole("combobox", { name: "Stale option" }),
      ).toBeNull();
      expect(
        within(dialog).getByRole("combobox", { name: "Permissions" })
          .textContent,
      ).toContain("Ask before tools run");

      if (outcome === "pending") {
        // A complete history makes the transcript snapshots current.
        await act(async () => secondPage.resolve());
        await waitFor(() =>
          expect(
            within(dialog).getByRole("combobox", { name: "Stale option" }),
          ).toBeTruthy(),
        );
        expect(
          within(dialog).queryByRole("combobox", { name: "Model" }),
        ).toBeNull();
        expect(
          within(dialog).getByRole("combobox", { name: "Mode" }).textContent,
        ).toContain("Stale mode");
        expect(
          within(dialog).getByRole("combobox", { name: "Permissions" })
            .textContent,
        ).toContain("Auto-approve");
      }
    },
  );

  test("offers Resume again after a resume waited too long", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.pausedSession}`, {
      transport,
    });
    const banner = await screen.findByRole("status", { name: "Session state" });
    expect(
      within(banner).getByText(/The sandbox will be deleted on/),
    ).toBeTruthy();
    await click(within(banner).getByRole("button", { name: "Resume again" }));
    expect(calls.some((c) => c.method === "ResumeSession")).toBe(true);
    await waitFor(() =>
      expect(
        screen.queryByRole("status", { name: "Session state" }),
      ).toBeNull(),
    );
  });

  test.each([
    {
      replyState: SessionState.RESUME_QUEUED,
      watchState: SessionState.RUNNING,
      late: false,
    },
    {
      replyState: SessionState.RESUME_QUEUED,
      watchState: SessionState.RUNNING,
      late: true,
    },
    {
      replyState: SessionState.RESUMING,
      watchState: SessionState.RUNNING,
      late: true,
    },
    {
      replyState: SessionState.RESUME_QUEUED,
      watchState: SessionState.ENDED,
      late: true,
    },
  ])(
    "preserves session metadata for resume state $replyState and watch state $watchState with a late reply: $late",
    async ({ replyState, watchState, late }) => {
      const base = createMockTransport();
      const reply = holdResponse();
      const watchUpdate = holdResponse();
      const watchTimeout = holdResponse();
      const lookup = holdResponse();
      const target = {
        organizationId: ACME,
        sessionId: MOCK_IDS.pausedSession,
      };
      const path = `/orgs/${ACME}/sessions/${target.sessionId}`;
      const { session: paused } = await createClient(
        SessionService,
        base,
      ).getSession(target);
      const resumed = {
        ...paused!,
        resumeWaitExpired: false,
        scheduledDeletionTime: undefined,
      };
      const fresh: Session =
        watchState === SessionState.ENDED
          ? {
              ...resumed,
              state: watchState,
              endReason: SessionEndReason.AGENT_EXITED,
            }
          : { ...resumed, state: watchState };
      let reads = 0;
      let lookupStarted = false;
      const fixture = createRouterTransport((router) =>
        router.service(SessionService, {
          async getSession() {
            if (++reads <= 2) return { session: paused };
            lookupStarted = true;
            await lookup.promise;
            return { session: fresh };
          },
          async resumeSession() {
            await reply.promise;
            return { session: { ...resumed, state: replyState } };
          },
          async *watchSession(_request, { signal }) {
            yield create(WatchSessionResponseSchema, {
              event: { case: "caughtUp", value: {} },
            });
            await watchUpdate.promise;
            if (signal.aborted) return;
            yield create(WatchSessionResponseSchema, {
              event: { case: "session", value: fresh },
            });
            if (watchState === SessionState.RUNNING) {
              yield create(WatchSessionResponseSchema, {
                event: {
                  case: "transcriptEvent",
                  value: {
                    sequence: 1000n,
                    event: {
                      case: "sessionState",
                      value: { state: AgentActivity.WORKING },
                    },
                  },
                },
              });
              if (late) {
                await watchTimeout.promise;
                if (signal.aborted) return;
                yield create(WatchSessionResponseSchema, {
                  event: { case: "session", value: paused! },
                });
              }
            }
            if (!signal.aborted) {
              await new Promise<void>((resolve) =>
                signal.addEventListener("abort", () => resolve(), {
                  once: true,
                }),
              );
            }
          },
        }),
      );
      const queryClient = testQueryClient();
      const transport: Transport = {
        unary(method, ...args) {
          return method.name === "ResumeSession" || method.name === "GetSession"
            ? fixture.unary(method, ...args)
            : base.unary(method, ...args);
        },
        stream(method, ...args) {
          return method.name === "WatchSession"
            ? fixture.stream(method, ...args)
            : base.stream(method, ...args);
        },
      };
      const key = createConnectQueryKey({
        schema: SessionService.method.getSession,
        input: target,
        transport,
        cardinality: "finite",
      });
      const state = () =>
        queryClient.getQueryData<GetSessionResponse>(key)?.session?.state;
      const banner = () =>
        screen.queryByRole("status", { name: "Session state" });
      const expectWatchedState = async () => {
        if (watchState === SessionState.RUNNING) {
          await screen.findByRole("button", { name: "Stop" });
        } else {
          await screen.findByRole("region", { name: "Session ended" });
        }
        expect(state()).toBe(watchState);
        expect(banner()).toBeNull();
      };

      try {
        renderConsole(path, { transport, queryClient });
        const resume = await screen.findByRole("button", {
          name: "Resume again",
        });
        await waitFor(() => {
          expect(reads).toBe(2);
          expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle");
        });
        await click(resume);
        if (!late) {
          await act(async () => reply.resolve());
          await screen.findByText(/waiting in the SandRun queue to resume/);
          expect(state()).toBe(replyState);
        }
        await act(async () => watchUpdate.resolve());
        await expectWatchedState();
        if (late) {
          await act(async () => reply.resolve());
          await waitFor(() => expect(lookupStarted).toBe(true));
          await expectWatchedState();
          if (watchState === SessionState.RUNNING) {
            await act(async () => watchTimeout.resolve());
            await screen.findByRole("button", { name: "Resume again" });
            await act(async () => lookup.resolve());
            await waitFor(() =>
              expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle"),
            );
            expect(state()).toBe(SessionState.PAUSED);
            expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
          } else {
            await act(async () => lookup.resolve());
            await waitFor(() =>
              expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle"),
            );
            await expectWatchedState();
          }
        } else {
          expect(lookupStarted).toBe(false);
        }
      } finally {
        reply.resolve();
        watchUpdate.resolve();
        watchTimeout.resolve();
        lookup.resolve();
      }
    },
  );

  test.each([{ refetchBeforeReply: true }, { refetchBeforeReply: false }])(
    "keeps a session refetched while an action waits only when $refetchBeforeReply",
    async ({ refetchBeforeReply }) => {
      const base = createMockTransport();
      const reply = holdResponse();
      const reconnect = holdResponse();
      const target = {
        organizationId: ACME,
        sessionId: MOCK_IDS.pausedSession,
      };
      const { session: paused } = await createClient(
        SessionService,
        base,
      ).getSession(target);
      const ended: Session = {
        ...paused!,
        state: SessionState.ENDED,
        endReason: SessionEndReason.AGENT_EXITED,
      };
      const resumed: Session = {
        ...paused!,
        state: SessionState.RESUME_QUEUED,
        resumeWaitExpired: false,
        scheduledDeletionTime: undefined,
      };
      let reads = 0;
      const fixture = createRouterTransport((router) =>
        router.service(SessionService, {
          async getSession() {
            // The first read is the chat load; later ones follow a reconnect.
            return { session: ++reads === 1 ? paused : ended };
          },
          async resumeSession() {
            await reply.promise;
            return { session: resumed };
          },
          async *watchSession(_request, { signal }) {
            // Emit only caughtUp, as a reconnect does: the stream replays
            // transcript events but not session changes.
            await reconnect.promise;
            if (signal.aborted) return;
            yield create(WatchSessionResponseSchema, {
              event: { case: "caughtUp", value: {} },
            });
            if (!signal.aborted) {
              await new Promise<void>((resolve) =>
                signal.addEventListener("abort", () => resolve(), {
                  once: true,
                }),
              );
            }
          },
        }),
      );
      const queryClient = testQueryClient();
      const transport: Transport = {
        unary(method, ...args) {
          return method.name === "ResumeSession" || method.name === "GetSession"
            ? fixture.unary(method, ...args)
            : base.unary(method, ...args);
        },
        stream(method, ...args) {
          return method.name === "WatchSession"
            ? fixture.stream(method, ...args)
            : base.stream(method, ...args);
        },
      };
      const key = createConnectQueryKey({
        schema: SessionService.method.getSession,
        input: target,
        transport,
        cardinality: "finite",
      });
      const state = () =>
        queryClient.getQueryData<GetSessionResponse>(key)?.session?.state;
      const settled = () =>
        waitFor(() =>
          expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle"),
        );

      try {
        renderConsole(`/orgs/${ACME}/sessions/${target.sessionId}`, {
          transport,
          queryClient,
        });
        await click(
          await screen.findByRole("button", { name: "Resume again" }),
        );
        await settled();
        if (refetchBeforeReply) {
          await act(async () => reconnect.resolve());
          await screen.findByRole("region", { name: "Session ended" });
          await settled();
          expect(reads).toBe(2);
        }
        await act(async () => reply.resolve());
        if (refetchBeforeReply) {
          // The stale reply keeps the newer snapshot and asks for a fresh read.
          await waitFor(() => expect(reads).toBe(3));
          await settled();
          expect(state()).toBe(SessionState.ENDED);
          expect(
            screen.getByRole("region", { name: "Session ended" }),
          ).toBeTruthy();
          expect(screen.queryByRole("textbox", { name: "Message" })).toBeNull();
        } else {
          // Nothing wrote to the cache meanwhile: the reply applies at once.
          await waitFor(() => expect(state()).toBe(SessionState.RESUME_QUEUED));
          await screen.findByText(/waiting in the SandRun queue to resume/);
          expect(reads).toBe(1);
        }
      } finally {
        reply.resolve();
        reconnect.resolve();
      }
    },
  );

  test.each([{ streamUpdate: false }, { streamUpdate: true }])(
    "keeps the resume reply over a stale session lookup in flight (stream update: $streamUpdate)",
    async ({ streamUpdate }) => {
      const base = createMockTransport();
      const reply = holdResponse();
      const catchUp = holdResponse();
      const watchUpdate = holdResponse();
      // The catch-up lookup and the lookup after the late resume reply.
      const catchUpLookup = holdResponse();
      const nextLookup = holdResponse();
      const target = {
        organizationId: ACME,
        sessionId: MOCK_IDS.pausedSession,
      };
      const { session: paused } = await createClient(
        SessionService,
        base,
      ).getSession(target);
      const resumed: Session = {
        ...paused!,
        state: SessionState.RESUME_QUEUED,
        resumeWaitExpired: false,
        scheduledDeletionTime: undefined,
      };
      const running: Session = {
        ...resumed,
        state: SessionState.RUNNING,
      };
      let reads = 0;
      // The state that each held lookup answered, by read number.
      const answers = new Map<number, SessionState>();
      const fixture = createRouterTransport((router) =>
        router.service(SessionService, {
          async getSession() {
            // The first read is the chat load. The test holds every later
            // read. The request fixes its answer on arrival, so the catch-up
            // lookup stays older than a lookup that starts after it.
            const read = ++reads;
            if (read === 1) return { session: paused };
            const session = streamUpdate && read > 2 ? running : paused!;
            await (read === 2 ? catchUpLookup : nextLookup).promise;
            answers.set(read, session.state);
            return { session };
          },
          async resumeSession() {
            await reply.promise;
            return { session: resumed };
          },
          async *watchSession(_request, { signal }) {
            await catchUp.promise;
            if (signal.aborted) return;
            // The first stream after the load starts the catch-up lookup.
            yield create(WatchSessionResponseSchema, {
              event: { case: "caughtUp", value: {} },
            });
            if (streamUpdate) {
              await watchUpdate.promise;
              if (signal.aborted) return;
              yield create(WatchSessionResponseSchema, {
                event: { case: "session", value: running },
              });
            }
            if (!signal.aborted) {
              await new Promise<void>((resolve) =>
                signal.addEventListener("abort", () => resolve(), {
                  once: true,
                }),
              );
            }
          },
        }),
      );
      const queryClient = testQueryClient();
      const transport: Transport = {
        unary(method, ...args) {
          return method.name === "ResumeSession" || method.name === "GetSession"
            ? fixture.unary(method, ...args)
            : base.unary(method, ...args);
        },
        stream(method, ...args) {
          return method.name === "WatchSession"
            ? fixture.stream(method, ...args)
            : base.stream(method, ...args);
        },
      };
      const key = createConnectQueryKey({
        schema: SessionService.method.getSession,
        input: target,
        transport,
        cardinality: "finite",
      });
      const state = () =>
        queryClient.getQueryData<GetSessionResponse>(key)?.session?.state;
      const settled = () =>
        waitFor(() =>
          expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle"),
        );

      try {
        renderConsole(`/orgs/${ACME}/sessions/${target.sessionId}`, {
          transport,
          queryClient,
        });
        await click(
          await screen.findByRole("button", { name: "Resume again" }),
        );
        // The catch-up lookup starts while the resume action is pending.
        await act(async () => catchUp.resolve());
        await waitFor(() => expect(reads).toBe(2));
        expect(queryClient.getQueryState(key)?.fetchStatus).toBe("fetching");
        if (streamUpdate) {
          await act(async () => watchUpdate.resolve());
          await waitFor(() => expect(state()).toBe(SessionState.RUNNING));
        }
        await act(async () => reply.resolve());
        if (streamUpdate) {
          // The older reply keeps the stream snapshot and asks for a lookup.
          await waitFor(() => expect(reads).toBe(3));
        } else {
          // The reply is newer than the lookup in flight: it cancels it.
          await screen.findByText(/waiting in the SandRun queue to resume/);
          expect(state()).toBe(SessionState.RESUME_QUEUED);
        }
        if (streamUpdate) {
          await act(async () => nextLookup.resolve());
          await settled();
          expect(state()).toBe(SessionState.RUNNING);
        }
        // The older lookup completes last, so it could overwrite the rest.
        await act(async () => catchUpLookup.resolve());
        await waitFor(() => expect(answers.has(2)).toBe(true));
        await settled();
        await settle();
        expect(reads).toBe(streamUpdate ? 3 : 2);
        expect(answers).toEqual(
          new Map(
            streamUpdate
              ? [
                  [2, SessionState.PAUSED],
                  [3, SessionState.RUNNING],
                ]
              : [[2, SessionState.PAUSED]],
          ),
        );
        if (streamUpdate) {
          expect(state()).toBe(SessionState.RUNNING);
          expect(
            screen.queryByRole("button", { name: "Resume again" }),
          ).toBeNull();
        } else {
          // The stale lookup did not overwrite the reply.
          expect(state()).toBe(SessionState.RESUME_QUEUED);
          expect(
            screen.getByText(/waiting in the SandRun queue to resume/),
          ).toBeTruthy();
        }
      } finally {
        reply.resolve();
        catchUp.resolve();
        watchUpdate.resolve();
        catchUpLookup.resolve();
        nextLookup.resolve();
      }
    },
  );

  test("keeps a newer session update when a send retry replays the first result", async () => {
    const base = createMockTransport();
    const watchUpdate = holdResponse();
    const target = {
      organizationId: ACME,
      sessionId: MOCK_IDS.pausedSession,
    };
    const { session: paused } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const resumed: Session = {
      ...paused!,
      state: SessionState.RESUME_QUEUED,
      resumeWaitExpired: false,
      scheduledDeletionTime: undefined,
    };
    const running: Session = { ...resumed, state: SessionState.RUNNING };
    let current: Session = paused!;
    const sent: { clientMessageId: string }[] = [];
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        async getSession() {
          return { session: current };
        },
        async sendMessage(request) {
          sent.push(request);
          // The first attempt reaches the server, but its reply is lost. The
          // retry gets the stored first result, as the API replays it.
          if (sent.length === 1) {
            throw new ConnectError("connection reset", Code.Unavailable);
          }
          return { session: resumed };
        },
        async *watchSession(_request, { signal }) {
          await watchUpdate.promise;
          if (signal.aborted) return;
          current = running;
          yield create(WatchSessionResponseSchema, {
            event: { case: "session", value: running },
          });
          if (!signal.aborted) {
            await new Promise<void>((resolve) =>
              signal.addEventListener("abort", () => resolve(), {
                once: true,
              }),
            );
          }
        },
      }),
    );
    const queryClient = testQueryClient();
    const transport: Transport = {
      unary(method, ...args) {
        return method.name === "SendMessage" || method.name === "GetSession"
          ? fixture.unary(method, ...args)
          : base.unary(method, ...args);
      },
      stream(method, ...args) {
        return method.name === "WatchSession"
          ? fixture.stream(method, ...args)
          : base.stream(method, ...args);
      },
    };
    const key = createConnectQueryKey({
      schema: SessionService.method.getSession,
      input: target,
      transport,
      cardinality: "finite",
    });
    const state = () =>
      queryClient.getQueryData<GetSessionResponse>(key)?.session?.state;

    try {
      renderConsole(`/orgs/${ACME}/sessions/${target.sessionId}`, {
        transport,
        queryClient,
      });
      const message = await screen.findByRole("textbox", { name: "Message" });
      await type(message, "Continue");
      await click(screen.getByRole("button", { name: "Send and resume" }));
      await waitFor(() => expect(sent).toHaveLength(1));
      // A stream update marks the session running before the retry.
      await act(async () => watchUpdate.resolve());
      await waitFor(() => expect(state()).toBe(SessionState.RUNNING));
      await click(screen.getByRole("button", { name: "Send" }));
      await waitFor(() => expect(sent).toHaveLength(2));
      expect(sent[1]!.clientMessageId).toBe(sent[0]!.clientMessageId);
      await settle();
      // The replayed first result does not revert the newer state.
      expect(state()).toBe(SessionState.RUNNING);
      expect(
        screen.queryByText(/waiting in the SandRun queue to resume/),
      ).toBeNull();
    } finally {
      watchUpdate.resolve();
    }
  });

  test.each([
    { kind: "mode", intervening: true },
    { kind: "option", intervening: true },
    { kind: "mode", intervening: false },
    { kind: "option", intervening: false },
  ] as const)(
    "applies a late $kind reply only without a newer session update (newer update: $intervening)",
    async ({ kind, intervening }) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const reply = holdResponse();
      const watchUpdate = holdResponse();
      const target = {
        organizationId: ACME,
        sessionId: MOCK_IDS.activeSession,
      };
      const { session: running } = await createClient(
        SessionService,
        base,
      ).getSession(target);
      const nextPermission =
        running!.permissionMode === PermissionMode.ASK
          ? PermissionMode.AUTO_APPROVE
          : PermissionMode.ASK;
      const changed: Session = { ...running!, label: "Changed by the reply" };
      const ended: Session = {
        ...running!,
        state: SessionState.ENDED,
        endReason: SessionEndReason.AGENT_EXITED,
      };
      let reads = 0;
      let watchedEnd = false;
      const fixture = createRouterTransport((router) =>
        router.service(SessionService, {
          async getSession() {
            reads++;
            return { session: watchedEnd ? ended : running };
          },
          async setSessionMode() {
            await reply.promise;
            return { session: { ...changed, permissionMode: nextPermission } };
          },
          async setSessionConfigOption() {
            await reply.promise;
            return { session: changed };
          },
          async *watchSession(_request, { signal }) {
            yield create(WatchSessionResponseSchema, {
              event: { case: "caughtUp", value: {} },
            });
            await watchUpdate.promise;
            if (signal.aborted) return;
            watchedEnd = true;
            yield create(WatchSessionResponseSchema, {
              event: { case: "session", value: ended },
            });
            if (!signal.aborted) {
              await new Promise<void>((resolve) =>
                signal.addEventListener("abort", () => resolve(), {
                  once: true,
                }),
              );
            }
          },
        }),
      );
      const queryClient = testQueryClient();
      const fixtureMethods = [
        "GetSession",
        "SetSessionMode",
        "SetSessionConfigOption",
      ];
      const transport: Transport = {
        unary(method, ...args) {
          return fixtureMethods.includes(method.name)
            ? fixture.unary(method, ...args)
            : base.unary(method, ...args);
        },
        stream(method, ...args) {
          return method.name === "WatchSession"
            ? fixture.stream(method, ...args)
            : base.stream(method, ...args);
        },
      };
      const key = createConnectQueryKey({
        schema: SessionService.method.getSession,
        input: target,
        transport,
        cardinality: "finite",
      });
      const cached = () =>
        queryClient.getQueryData<GetSessionResponse>(key)?.session;
      const settled = () =>
        waitFor(() =>
          expect(queryClient.getQueryState(key)?.fetchStatus).toBe("idle"),
        );

      try {
        renderConsole(
          `/orgs/${target.organizationId}/sessions/${target.sessionId}`,
          {
            transport,
            queryClient,
          },
        );
        await click(
          await screen.findByRole("button", { name: "Mode and model" }),
        );
        const dialog = await screen.findByRole("dialog", {
          name: "Mode and model",
        });
        await settled();
        const readsBeforeReply = reads;
        if (kind === "mode") {
          await choose(
            within(dialog).getByRole("combobox", { name: "Permissions" }),
            nextPermission === PermissionMode.ASK
              ? "Ask before tools run"
              : "Auto-approve",
          );
        } else {
          await choose(
            within(dialog).getByRole("combobox", { name: "Model" }),
            "Opus",
          );
        }
        if (intervening) {
          await act(async () => watchUpdate.resolve());
          await screen.findByRole("region", { name: "Session ended" });
        }
        await act(async () => reply.resolve());
        if (intervening) {
          // The older reply keeps the ended snapshot and asks for a lookup.
          await waitFor(() => expect(reads).toBe(readsBeforeReply + 1));
          await settled();
          await settle();
          expect(cached()?.state).toBe(SessionState.ENDED);
          expect(cached()?.label).toBe(running!.label);
          expect(
            screen.getByRole("region", { name: "Session ended" }),
          ).toBeTruthy();
          expect(screen.queryByRole("textbox", { name: "Message" })).toBeNull();
        } else {
          // Nothing wrote to the cache meanwhile: the reply applies at once.
          await waitFor(() =>
            expect(cached()?.label).toBe("Changed by the reply"),
          );
          expect(cached()?.state).toBe(running!.state);
          expect(reads).toBe(readsBeforeReply);
        }
      } finally {
        reply.resolve();
        watchUpdate.resolve();
      }
    },
  );

  test("shows only the feedback of the latest mode or option change in the options dialog", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const target = {
      organizationId: ACME,
      sessionId: MOCK_IDS.activeSession,
    };
    const { session: running } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const nextPermission =
      running!.permissionMode === PermissionMode.ASK
        ? "Auto-approve"
        : "Ask before tools run";
    let modeFails = true;
    let optionFails = true;
    // The fixture never changes the session, so the same controls stay
    // selectable for every attempt.
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        async setSessionMode() {
          if (modeFails) {
            throw new ConnectError(
              "mode change rejected",
              Code.FailedPrecondition,
            );
          }
          return { session: running };
        },
        async setSessionConfigOption() {
          if (optionFails) {
            throw new ConnectError(
              "model change rejected",
              Code.InvalidArgument,
            );
          }
          return { session: running };
        },
      }),
    );
    const transport: Transport = {
      unary(method, ...args) {
        return ["SetSessionMode", "SetSessionConfigOption"].includes(
          method.name,
        )
          ? fixture.unary(method, ...args)
          : base.unary(method, ...args);
      },
      stream: (...args) => base.stream(...args),
    };
    const modeError = "mode change rejected (failed_precondition)";
    const optionError = "model change rejected (invalid_argument)";

    renderConsole(
      `/orgs/${target.organizationId}/sessions/${target.sessionId}`,
      {
        transport,
      },
    );
    await click(await screen.findByRole("button", { name: "Mode and model" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    const changePermission = () =>
      choose(
        within(dialog).getByRole("combobox", { name: "Permissions" }),
        nextPermission,
      );
    const changeModel = () =>
      choose(within(dialog).getByRole("combobox", { name: "Model" }), "Opus");

    // A failed mode change shows its own message and code.
    await changePermission();
    expect(await within(dialog).findByText(modeError)).toBeTruthy();

    // A later failed option change replaces it, not the other way around.
    await changeModel();
    expect(await within(dialog).findByText(optionError)).toBeTruthy();
    expect(within(dialog).queryByText(modeError)).toBeNull();

    // A later failed mode change replaces the option failure in turn.
    await changePermission();
    expect(await within(dialog).findByText(modeError)).toBeTruthy();
    expect(within(dialog).queryByText(optionError)).toBeNull();

    // A later success clears the failure of the other change.
    optionFails = false;
    await changeModel();
    await waitFor(() =>
      expect(within(dialog).queryByText(modeError)).toBeNull(),
    );
    expect(within(dialog).queryByRole("alert")).toBeNull();

    // A later success of the same kind clears its own failure.
    await changePermission();
    expect(await within(dialog).findByText(modeError)).toBeTruthy();
    modeFails = false;
    await changePermission();
    await waitFor(() =>
      expect(within(dialog).queryByText(modeError)).toBeNull(),
    );

    // Closing and reopening the dialog starts clean.
    modeFails = true;
    await changePermission();
    expect(await within(dialog).findByText(modeError)).toBeTruthy();
    await click(within(dialog).getByRole("button", { name: "Done" }));
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: "Mode and model" }),
      ).toBeNull(),
    );
    await click(screen.getByRole("button", { name: "Mode and model" }));
    const reopened = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    expect(within(reopened).queryByRole("alert")).toBeNull();
    expect(within(reopened).queryByText(modeError)).toBeNull();
  });

  test("shows the device-offline banner", async () => {
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.disconnectedSession}`);
    expect(
      await screen.findByText(/The session's device is offline/),
    ).toBeTruthy();
  });

  test("tells the user that a message can be sent while the session is pausing", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const target = {
      organizationId: ACME,
      sessionId: MOCK_IDS.pausedSession,
    };
    const { session: paused } = await createClient(
      SessionService,
      base,
    ).getSession(target);
    const pausing: Session = {
      ...paused!,
      state: SessionState.PAUSING,
      resumeWaitExpired: false,
      scheduledDeletionTime: undefined,
    };
    // The session stays PAUSING: the fixture never sends a later state.
    const fixture = createRouterTransport((router) =>
      router.service(SessionService, {
        getSession: () => ({ session: pausing }),
        async *watchSession(_request, { signal }) {
          yield create(WatchSessionResponseSchema, {
            event: { case: "caughtUp", value: {} },
          });
          if (!signal.aborted) {
            await new Promise<void>((resolve) =>
              signal.addEventListener("abort", () => resolve(), {
                once: true,
              }),
            );
          }
        },
      }),
    );
    const transport: Transport = {
      unary(method, ...args) {
        return method.name === "GetSession"
          ? fixture.unary(method, ...args)
          : base.unary(method, ...args);
      },
      stream(method, ...args) {
        return method.name === "WatchSession"
          ? fixture.stream(method, ...args)
          : base.stream(method, ...args);
      },
    };
    renderConsole(`/orgs/${ACME}/sessions/${target.sessionId}`, { transport });
    const banner = await screen.findByRole("status", { name: "Session state" });
    expect(banner.textContent).toBe(
      "The session is pausing. If you send a message now, the session resumes after the pause completes.",
    );
    // The composer stays usable and keeps the plain label: only PAUSED says
    // "Send and resume".
    expect(
      (screen.getByRole("textbox", { name: "Message" }) as HTMLTextAreaElement)
        .disabled,
    ).toBe(false);
    expect(screen.getByRole("button", { name: "Send" })).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Send and resume" }),
    ).toBeNull();
  });

  test("replaces the composer of an ended session with a restart from the transcript", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let restartedId: string | undefined;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name === "RestartSessionFromTranscript") {
          restartedId = (response.message as { session?: Session }).session
            ?.sessionId;
        }
        return response;
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`, {
      transport,
    });
    const ended = await screen.findByRole("region", { name: "Session ended" });
    expect(within(ended).getByText("The agent exited.")).toBeTruthy();
    expect(document.activeElement).toBe(
      within(ended).getByRole("textbox", {
        name: "First message of the new session",
      }),
    );
    expect(screen.queryByRole("textbox", { name: "Message" })).toBeNull();
    expect(await screen.findByText("The notes are in NOTES.md.")).toBeTruthy();
    await type(
      within(ended).getByRole("textbox", {
        name: "First message of the new session",
      }),
      "Continue",
    );
    await click(
      within(ended).getByRole("button", {
        name: "Start new session from transcript",
      }),
    );
    expect(
      calls.find((c) => c.method === "RestartSessionFromTranscript")?.input,
    ).toMatchObject({
      sessionId: MOCK_IDS.endedSession,
      firstMessage: "Continue",
    });
    await waitFor(() => expect(restartedId).toBeTruthy());
    expect(restartedId).not.toBe(MOCK_IDS.endedSession);
    await waitFor(() =>
      expect(window.location.pathname).toBe(sessionPath(ACME, restartedId!)),
    );
  });

  /** Delivers an ENDED state to the open chat of the active session. */
  async function endOpenChat(base: Transport = createMockTransport()) {
    const queryClient = testQueryClient();
    const { transport, calls } = recording(base);
    renderConsole(chatPath, { queryClient, transport });
    await screen.findByRole("textbox", { name: "Message" });
    const sessionKey = createConnectQueryKey({
      schema: SessionService.method.getSession,
      input: { organizationId: ACME, sessionId: MOCK_IDS.activeSession },
      transport,
      cardinality: "finite",
    });
    await waitFor(() => {
      expect(calls.filter((call) => call.method === "GetSession")).toHaveLength(
        2,
      );
      expect(queryClient.getQueryState(sessionKey)?.fetchStatus).toBe("idle");
    });
    const response = queryClient.getQueryData<GetSessionResponse>(sessionKey)!;
    return async () => {
      await act(async () => {
        queryClient.setQueryData<GetSessionResponse>(sessionKey, {
          ...response,
          session: {
            ...response.session!,
            state: SessionState.ENDED,
            endReason: SessionEndReason.AGENT_EXITED,
          },
        });
      });
    };
  }

  test("focuses the restart message when the composer that held the focus unmounts at the end of an open chat", async () => {
    const deliverEnded = await endOpenChat();
    const composer = screen.getByRole("textbox", { name: "Message" });
    composer.focus();
    expect(document.activeElement).toBe(composer);
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const restartMessage = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    });
    expect(document.activeElement).toBe(restartMessage);

    const restart = within(ended).getByRole("button", {
      name: "Start new session from transcript",
    });
    restart.focus();
    await click(restart);
    expect(
      within(ended).getByText("Enter the first message of the new session."),
    ).toBeTruthy();
    expect(document.activeElement).toBe(restart);
  });

  test("keeps the unsent composer text as the restart message when an open chat ends", async () => {
    const deliverEnded = await endOpenChat();
    await type(
      screen.getByRole("textbox", { name: "Message" }),
      "Draft that nobody sent",
    );
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const restartMessage = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    }) as HTMLTextAreaElement;
    expect(restartMessage.value).toBe("Draft that nobody sent");
  });

  test("starts the restart message empty when the composer text was sent", async () => {
    const deliverEnded = await endOpenChat();
    await type(screen.getByRole("textbox", { name: "Message" }), "Sent text");
    await click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() =>
      expect(
        (
          screen.getByRole("textbox", {
            name: "Message",
          }) as HTMLTextAreaElement
        ).value,
      ).toBe(""),
    );
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    expect(
      (
        within(ended).getByRole("textbox", {
          name: "First message of the new session",
        }) as HTMLTextAreaElement
      ).value,
    ).toBe("");
  });

  test("starts the restart message empty when a send finishes after the chat ended", async () => {
    const reply = holdResponse();
    const base = createMockTransport();
    const deliverEnded = await endOpenChat({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SendMessage") await reply.promise;
        return base.unary(method, ...rest);
      },
    });
    await type(screen.getByRole("textbox", { name: "Message" }), "Late text");
    await click(screen.getByRole("button", { name: "Send" }));
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const restartMessage = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    }) as HTMLTextAreaElement;
    expect(restartMessage.value).toBe("Late text");
    await act(async () => reply.resolve());
    await waitFor(() => expect(restartMessage.value).toBe(""));
  });

  test("keeps an edited restart message when a send finishes after the chat ended", async () => {
    const reply = holdResponse();
    const base = createMockTransport();
    const deliverEnded = await endOpenChat({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SendMessage") await reply.promise;
        return base.unary(method, ...rest);
      },
    });
    await type(screen.getByRole("textbox", { name: "Message" }), "Late text");
    await click(screen.getByRole("button", { name: "Send" }));
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const restartMessage = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    }) as HTMLTextAreaElement;
    await type(restartMessage, "Late text and more");
    await act(async () => reply.resolve());
    await settle(60);
    expect(restartMessage.value).toBe("Late text and more");
  });

  test("keeps a restart message that the user entered again when a send finishes after the chat ended", async () => {
    const reply = holdResponse();
    const base = createMockTransport();
    const deliverEnded = await endOpenChat({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SendMessage") await reply.promise;
        return base.unary(method, ...rest);
      },
    });
    await type(screen.getByRole("textbox", { name: "Message" }), "Late text");
    await click(screen.getByRole("button", { name: "Send" }));
    await deliverEnded();
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const restartMessage = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    }) as HTMLTextAreaElement;
    await type(restartMessage, "");
    await type(restartMessage, "Late text");
    await act(async () => reply.resolve());
    await settle(60);
    expect(restartMessage.value).toBe("Late text");
  });

  test("keeps the transcript focus and scroll position when an open chat ends", async () => {
    const deliverEnded = await endOpenChat();
    const control = document.querySelector<HTMLElement>(
      ".chat button, .chat a[href]",
    );
    expect(control).not.toBeNull();
    control!.focus();
    expect(document.activeElement).toBe(control);
    // The user scrolled up: the end of the transcript is far below the window.
    const scrolledUp = 480;
    Object.defineProperty(window, "scrollY", {
      configurable: true,
      value: scrolledUp,
    });
    const focused: Element[] = [];
    const originalFocus = HTMLElement.prototype.focus;
    HTMLElement.prototype.focus = function (...args) {
      focused.push(this);
      return originalFocus.apply(this, args);
    };
    try {
      await deliverEnded();
      const ended = await screen.findByRole("region", {
        name: "Session ended",
      });
      const restartMessage = within(ended).getByRole("textbox", {
        name: "First message of the new session",
      });
      expect(document.activeElement).toBe(control);
      expect(focused).not.toContain(restartMessage);
      expect(window.scrollY).toBe(scrolledUp);
    } finally {
      HTMLElement.prototype.focus = originalFocus;
      Reflect.deleteProperty(window, "scrollY");
    }
  });

  test("locks the first message while a restart is pending and unlocks it after a failure", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let fail: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      fail = resolve;
    });
    const { transport } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "RestartSessionFromTranscript") {
          await held;
          throw new ConnectError("unavailable", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`, {
      transport,
    });
    const ended = await screen.findByRole("region", { name: "Session ended" });
    const field = within(ended).getByRole("textbox", {
      name: "First message of the new session",
    }) as HTMLTextAreaElement;
    await type(field, "Continue");
    await click(
      within(ended).getByRole("button", {
        name: "Start new session from transcript",
      }),
    );
    expect(field.readOnly).toBe(true);
    await act(async () => fail());
    await waitFor(() => expect(field.readOnly).toBe(false));
    expect(field.value).toBe("Continue");
  });

  test("keeps the restart panel in view when an ended chat follows the end of the transcript", async () => {
    const panelHeight = 240;
    const original = Element.prototype.getBoundingClientRect;
    Element.prototype.getBoundingClientRect = function () {
      const rect = original.call(this);
      return this.classList.contains("ended")
        ? ({ ...rect.toJSON(), height: panelHeight } as DOMRect)
        : rect;
    };
    try {
      renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`);
      const transcript = await screen.findByRole("region", {
        name: "Transcript",
      });
      // The panel sits below the end marker. The marker keeps the panel's
      // height clear of the viewport bottom, as the composer's height for a
      // running chat, so the focused restart field is not scrolled away.
      const marker = transcript.lastElementChild as HTMLElement;
      await waitFor(() =>
        expect(marker.style.scrollMarginBlockEnd).toBe(`${panelHeight}px`),
      );
    } finally {
      Element.prototype.getBoundingClientRect = original;
    }
  });

  test("stays on another page when a restart finishes after the user left", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let release: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name === "RestartSessionFromTranscript") await held;
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`, {
      transport,
    });
    const ended = await screen.findByRole("region", { name: "Session ended" });
    await type(
      within(ended).getByRole("textbox", {
        name: "First message of the new session",
      }),
      "Continue",
    );
    await click(
      within(ended).getByRole("button", {
        name: "Start new session from transcript",
      }),
    );
    await click(screen.getByRole("link", { name: "Settings" }));
    const settingsPath = window.location.pathname;
    expect(settingsPath).toBe(`/orgs/${ACME}/settings`);
    await act(async () => release());
    await waitFor(() =>
      expect(
        calls.some((c) => c.method === "RestartSessionFromTranscript"),
      ).toBe(true),
    );
    await settle();
    expect(window.location.pathname).toBe(settingsPath);
  });

  test.each([
    ["omits the session", undefined],
    ["has an empty session id", create(SessionSchema, { sessionId: "" })],
  ])(
    "shows an error and keeps the draft when the restart reply %s",
    async (_, session) => {
      const endedPath = `/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`;
      renderConsole(endedPath, {
        transport: withReplySession(
          createMockTransport({ agentStepMs: 5 }),
          "RestartSessionFromTranscript",
          session,
        ),
      });
      const ended = await screen.findByRole("region", {
        name: "Session ended",
      });
      await type(
        within(ended).getByRole("textbox", {
          name: "First message of the new session",
        }),
        "Continue",
      );
      await click(
        within(ended).getByRole("button", {
          name: "Start new session from transcript",
        }),
      );
      const notice = await within(ended).findByText(INCOMPLETE_REPLY_MESSAGE);
      expect(notice.closest('[role="alert"]')).not.toBeNull();
      expect(window.location.pathname).toBe(endedPath);
      expect(
        (
          within(ended).getByRole("textbox", {
            name: "First message of the new session",
          }) as HTMLTextAreaElement
        ).value,
      ).toBe("Continue");
    },
  );

  test("explains an agent installation failure", async () => {
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.installFailedSession}`);
    expect(
      await screen.findByText(
        /The agent could not be installed in the sandbox/,
      ),
    ).toBeTruthy();
  });

  test("shows only metadata of another member's session", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.otherSession}`, {
      transport,
    });
    expect(
      await screen.findByText(
        "This session belongs to another member. Only its owner can read the chat.",
      ),
    ).toBeTruthy();
    expect(screen.queryByRole("region", { name: "Transcript" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete session" })).toBeNull();
    expect(calls.some((c) => c.method === "ListSessionEvents")).toBe(false);
  });

  test("deletes a session after a confirmation", async () => {
    renderConsole(chatPath);
    await click(await screen.findByRole("button", { name: "Delete session" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByText(
        /permanently deletes the session's sandbox and transcript/,
      ),
    ).toBeTruthy();
    await click(within(dialog).getByRole("button", { name: "Delete session" }));
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`),
    );
    const list = await screen.findByRole("list", { name: "Sessions" });
    expect(within(list).queryByText("Fix the flaky upload test")).toBeNull();
  });

  test("keeps a reopened delete confirmation disabled while the first request is pending", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const first = holdResponse();
    let firstSettled = false;
    let deleteCalls = 0;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        if (method.name !== "DeleteSession") {
          return base.unary(method, ...rest);
        }
        deleteCalls += 1;
        if (deleteCalls === 1) {
          try {
            await first.promise;
          } finally {
            firstSettled = true;
          }
        }
        if (!firstSettled) {
          throw new ConnectError("item was not found", Code.NotFound);
        }
        return base.unary(method, ...rest);
      },
    });
    renderConsole(`/orgs/${ACME}/sessions/${MOCK_IDS.endedSession}`, {
      transport,
    });
    await screen.findByRole("region", { name: "Session ended" });
    await click(await screen.findByRole("button", { name: "Delete session" }));
    const dialog = await screen.findByRole("alertdialog");
    await click(within(dialog).getByRole("button", { name: "Delete session" }));
    const confirmButton = () =>
      within(screen.getByRole("alertdialog")).getByRole("button", {
        name: "Delete session",
      }) as HTMLButtonElement;
    try {
      await act(async () => {
        fireEvent.keyDown(dialog, { key: "Escape" });
      });
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      await click(
        await screen.findByRole("button", { name: "Delete session" }),
      );
      await screen.findByRole("alertdialog");
      expect(confirmButton().disabled).toBe(true);
      await click(confirmButton());
      expect(deleteCalls).toBe(1);
      expect(
        calls.filter((call) => call.method === "DeleteSession"),
      ).toHaveLength(1);
      expect(screen.queryByText(/not_found/)).toBeNull();
      await act(async () => {
        first.reject(new ConnectError("delete failed", Code.Unavailable));
      });
      await settle();
      expect(confirmButton().disabled).toBe(false);
      await click(confirmButton());
      await waitFor(() =>
        expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`),
      );
      expect(
        calls.filter((call) => call.method === "DeleteSession"),
      ).toHaveLength(2);
    } finally {
      if (!firstSettled) {
        first.reject(new ConnectError("delete failed", Code.Unavailable));
      }
    }
  });

  describe("a delete whose reply is held after the session is gone", () => {
    // The mock removes the session, then holds the reply. A metadata read in
    // between reports not_found and unmounts the chat view.
    async function startHeldDelete({
      dismissBeforeRemoval = false,
    }: { dismissBeforeRemoval?: boolean } = {}) {
      const base = createMockTransport({ agentStepMs: 5 });
      // The live stream reports not_found as soon as the mock removes the
      // session, which unmounts the chat like the metadata read below. A test
      // that needs the open dialog after the removal dismisses it before.
      let openRemoval: () => void = () => {};
      const removalAllowed = new Promise<void>((resolve) => {
        openRemoval = resolve;
      });
      let release: () => void = () => {};
      const held = new Promise<void>((resolve) => {
        release = resolve;
      });
      let removed: () => void = () => {};
      const removedOnServer = new Promise<void>((resolve) => {
        removed = resolve;
      });
      const { transport, calls } = recording({
        ...base,
        async unary(method, ...rest) {
          if (method.name !== "DeleteSession") {
            return base.unary(method, ...rest);
          }
          await removalAllowed;
          const response = await base.unary(method, ...rest);
          removed();
          await held;
          return response;
        },
      });
      const queryClient = testQueryClient();
      renderConsole(chatPath, { queryClient, transport });
      const sessionKey = createConnectQueryKey({
        schema: SessionService.method.getSession,
        input: { organizationId: ACME, sessionId: MOCK_IDS.activeSession },
        transport,
        cardinality: "finite",
      });
      await click(
        await screen.findByRole("button", { name: "Delete session" }),
      );
      const dialog = await screen.findByRole("alertdialog");
      await click(
        within(dialog).getByRole("button", { name: "Delete session" }),
      );
      if (dismissBeforeRemoval) {
        const open = screen.getByRole("alertdialog");
        await act(async () => fireEvent.keyDown(open, { key: "Escape" }));
        await waitFor(() =>
          expect(screen.queryByRole("alertdialog")).toBeNull(),
        );
      }
      openRemoval();
      await removedOnServer;
      return { calls, queryClient, sessionKey, release };
    }

    async function failMetadataRead(
      queryClient: QueryClient,
      sessionKey: ReturnType<typeof createConnectQueryKey>,
    ) {
      await act(async () => {
        await queryClient.invalidateQueries({ queryKey: sessionKey });
      });
      expect(
        await screen.findByText(
          "This item was not found, or you no longer have access to it. (not_found)",
        ),
      ).toBeTruthy();
    }

    test("opens the session list after the chat view unmounted", async () => {
      const { calls, queryClient, sessionKey, release } =
        await startHeldDelete();
      await failMetadataRead(queryClient, sessionKey);
      expect(window.location.pathname).toBe(chatPath);
      await act(async () => release());
      await waitFor(() =>
        expect(window.location.pathname).toBe(`/orgs/${ACME}/sessions`),
      );
      expect(calls.filter((c) => c.method === "DeleteSession")).toHaveLength(1);
    });

    test("keeps the route when the confirmation was dismissed", async () => {
      const { queryClient, sessionKey, release } = await startHeldDelete({
        dismissBeforeRemoval: true,
      });
      await act(async () => release());
      await settle();
      await failMetadataRead(queryClient, sessionKey);
      await settle();
      expect(window.location.pathname).toBe(chatPath);
    });

    test("keeps the other route when the user left and came back", async () => {
      const { queryClient, sessionKey, release } = await startHeldDelete();
      await failMetadataRead(queryClient, sessionKey);
      await click(screen.getByRole("link", { name: "Settings" }));
      expect(window.location.pathname).toBe(`/orgs/${ACME}/settings`);
      await act(async () => {
        window.history.back();
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      expect(window.location.pathname).toBe(chatPath);
      await act(async () => release());
      await settle();
      expect(window.location.pathname).toBe(chatPath);
    });
  });

  test("shows a not-found notice for a deleted session", async () => {
    renderConsole(
      `/orgs/${ACME}/sessions/0194c200-0000-7000-8000-0000000000ff`,
    );
    expect(
      await screen.findByText(
        "This item was not found, or you no longer have access to it. (not_found)",
      ),
    ).toBeTruthy();
  });
});

describe("settings: credential deletion while the list fails", () => {
  const surfaces = [
    {
      name: "organization settings for an owner",
      path: `/orgs/${ACME}/settings/organization`,
      deleteLabel: "Delete the Claude Code credential",
    },
    {
      name: "personal settings for a member",
      path: `/orgs/${MOCK_IDS.northwind}/settings`,
      deleteLabel: "Delete the OpenAI Codex credential",
    },
  ];

  /** A transport whose credential list fails on demand with a code. */
  function failingList() {
    const { transport: recorded, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    const state: { code: Code | undefined } = { code: undefined };
    const transport: Transport = {
      ...recorded,
      async unary(method, ...rest) {
        if (method.name === "ListVendorCredentials" && state.code != null) {
          calls.push({ method: "ListVendorCredentials(failed)", input: {} });
          throw new ConnectError("list failed", state.code);
        }
        return recorded.unary(method, ...rest);
      },
    };
    return { transport, calls, state, queryClient: testQueryClient() };
  }

  const deletes = (calls: { method: string }[]) =>
    calls.filter((c) => c.method === "DeleteVendorCredential");

  describe.each(surfaces)("$name", ({ path, deleteLabel }) => {
    test("closes the confirmation on PermissionDenied and needs a fresh click after recovery", async () => {
      const { transport, calls, state, queryClient } = failingList();
      renderConsole(path, { transport, queryClient });
      await click(await screen.findByRole("button", { name: deleteLabel }));
      expect(await screen.findByRole("alertdialog")).toBeTruthy();

      state.code = Code.PermissionDenied;
      await act(async () => {
        await invalidateServices(queryClient, CredentialService);
      });
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      expect(
        await screen.findByRole("button", { name: "Try again" }),
      ).toBeTruthy();

      // A successful refetch shows the list but does not reopen the dialog.
      state.code = undefined;
      await click(screen.getByRole("button", { name: "Try again" }));
      await screen.findByRole("button", { name: deleteLabel });
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(deletes(calls)).toHaveLength(0);

      // A fresh click opens the ordinary confirmation, which deletes.
      await click(screen.getByRole("button", { name: deleteLabel }));
      const dialog = await screen.findByRole("alertdialog");
      await click(
        within(dialog).getByRole("button", { name: "Delete credential" }),
      );
      await waitFor(() => expect(deletes(calls)).toHaveLength(1));
    });

    // These codes also make the shell leave the page (sign-in or the
    // organization list), so no retry button exists to assert on.
    test.each([Code.Unauthenticated, Code.NotFound] as const)(
      "closes the confirmation and sends no delete when the list fails with code %s",
      async (code) => {
        const { transport, calls, state, queryClient } = failingList();
        renderConsole(path, { transport, queryClient });
        await click(await screen.findByRole("button", { name: deleteLabel }));
        expect(await screen.findByRole("alertdialog")).toBeTruthy();

        state.code = code;
        await act(async () => {
          await invalidateServices(queryClient, CredentialService);
        });
        await settle();
        await waitFor(() =>
          expect(screen.queryByRole("alertdialog")).toBeNull(),
        );
        expect(deletes(calls)).toHaveLength(0);
      },
    );

    test("keeps the confirmation usable after a transient Unavailable error with cached data", async () => {
      const { transport, calls, state, queryClient } = failingList();
      renderConsole(path, { transport, queryClient });
      await click(await screen.findByRole("button", { name: deleteLabel }));
      await screen.findByRole("alertdialog");

      state.code = Code.Unavailable;
      await act(async () => {
        await invalidateServices(queryClient, CredentialService);
      });
      await settle();
      const dialog = screen.getByRole("alertdialog");
      state.code = undefined;
      await click(
        within(dialog).getByRole("button", { name: "Delete credential" }),
      );
      await waitFor(() => expect(deletes(calls)).toHaveLength(1));
    });
  });
});

describe("settings", () => {
  test("synchronizes user settings tabs on in-app navigation and popstate", async () => {
    const transport = createMockTransport({ agentStepMs: 5 });
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    await screen.findByRole("heading", { name: "Your vendor credentials" });
    expect(
      screen.getByRole("heading", { name: "Session secrets" }),
    ).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Notifications" })).toBeTruthy();

    const tabs = screen.getByRole("radiogroup", { name: "Settings category" });
    await click(within(tabs).getByRole("radio", { name: "Session secrets" }));
    expect(window.location.search).toBe("?tab=secrets");
    expect(
      screen.queryByRole("heading", { name: "Your vendor credentials" }),
    ).toBeNull();
    expect(
      screen.getByRole("heading", { name: "Session secrets" }),
    ).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "Notifications" })).toBeNull();

    // Clicking the sidebar Settings link navigates in-app to the query-free path.
    const nav = screen.getByRole("navigation", { name: "Organization" });
    await click(within(nav).getByRole("link", { name: "Settings" }));
    expect(window.location.search).toBe("");
    expect(
      screen.getByRole("heading", { name: "Your vendor credentials" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("heading", { name: "Session secrets" }),
    ).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Notifications" })).toBeTruthy();

    // Browser history traversal updates the selected tab as well.
    window.history.replaceState(
      null,
      "",
      `/orgs/${ACME}/settings?tab=notifications`,
    );
    await act(async () => {
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(
      screen.queryByRole("heading", { name: "Your vendor credentials" }),
    ).toBeNull();
    expect(
      screen.queryByRole("heading", { name: "Session secrets" }),
    ).toBeNull();
    expect(screen.getByRole("heading", { name: "Notifications" })).toBeTruthy();
  });

  test("saves a vendor credential without showing or storing its value", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    await click(
      await screen.findByRole("button", {
        name: "Set the Claude Code credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    await choose(
      within(dialog).getByRole("combobox", { name: "Kind" }),
      "Claude Code token",
    );
    const input = within(dialog).getByLabelText(
      "Claude Code token",
    ) as HTMLInputElement;
    expect(input.type).toBe("password");
    await type(input, "sk-ant-oat-secret-value");
    await click(
      within(dialog).getByRole("button", { name: "Save credential" }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const list = screen.getByRole("list", { name: "Your vendor credentials" });
    await waitFor(() =>
      expect(within(list).getByText(/Claude Code token · set/)).toBeTruthy(),
    );
    const set = calls.find((c) => c.method === "SetVendorCredential")!
      .input as {
      value: Uint8Array;
    };
    expect(new TextDecoder().decode(set.value)).toBe("sk-ant-oat-secret-value");
    expect(document.body.textContent).not.toContain("sk-ant-oat-secret-value");
    expect(storedText()).not.toContain("sk-ant-oat-secret-value");
  });

  test("keeps a new credential draft when an earlier dismissed save finishes", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let release = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetVendorCredential") await held;
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    const open = async () => {
      await click(
        await screen.findByRole("button", {
          name: "Set the Claude Code credential",
        }),
      );
      const dialog = await screen.findByRole("dialog");
      await choose(
        within(dialog).getByRole("combobox", { name: "Kind" }),
        "Claude Code token",
      );
      return dialog;
    };
    let dialog = await open();
    await type(within(dialog).getByLabelText("Claude Code token"), "first");
    await click(
      within(dialog).getByRole("button", { name: "Save credential" }),
    );
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    dialog = await open();
    const input = within(dialog).getByLabelText(
      "Claude Code token",
    ) as HTMLInputElement;
    await type(input, "second");
    await act(async () => release());
    await settle();
    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(input.value).toBe("second");
  });

  test.each([
    ["personal", "API key", `/orgs/${ACME}/settings`],
    ["personal", "auth.json", `/orgs/${ACME}/settings`],
    ["organization", "API key", `/orgs/${ACME}/settings/organization`],
  ] as const)(
    "blocks %s credential %s edits while the save is pending and clears the saved value",
    async (scope, flow, path) => {
      const base = createMockTransport({ agentStepMs: 5 });
      const held = holdResponse();
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name === "SetVendorCredential") await held.promise;
          return base.unary(method, ...rest);
        },
      };
      const { transport: recorded, calls } = recording(transport);
      renderConsole(path, { transport: recorded });
      const open = async () => {
        await click(
          // The button reads "Replace" once the credential is saved.
          await screen.findByRole("button", {
            name: /^(Set|Replace) the OpenAI Codex credential$/,
          }),
        );
        return screen.findByRole("dialog");
      };
      let dialog = await open();
      let form = within(dialog);
      const kind = form.queryByRole("combobox", { name: "Kind" });
      let field: HTMLInputElement;
      if (flow === "auth.json") {
        await choose(kind!, "Codex auth.json");
        field = form.getByLabelText("auth.json file") as HTMLInputElement;
        const file = new File(['{"OPENAI_API_KEY":"first"}'], "auth.json", {
          type: "application/json",
        });
        await act(async () =>
          fireEvent.change(field, { target: { files: [file] } }),
        );
        await waitFor(() =>
          expect(form.getByText("Selected: auth.json")).toBeTruthy(),
        );
      } else {
        field = form.getByLabelText("API key") as HTMLInputElement;
        await type(field, "first-value");
      }
      await click(form.getByRole("button", { name: "Save credential" }));
      // The request is held: the kind and value fields are disabled, so no
      // newer draft is accepted, and Cancel still works.
      if (scope === "organization") {
        expect(kind).toBeNull();
      } else {
        expect(isDisabled(kind!)).toBe(true);
      }
      expect(isDisabled(field)).toBe(true);
      expect(isDisabled(form.getByRole("button", { name: "Cancel" }))).toBe(
        false,
      );
      if (flow === "API key") expect(field.value).toBe("first-value");
      await act(async () => held.resolve());
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      const writes = calls.filter((c) => c.method === "SetVendorCredential");
      expect(writes).toHaveLength(1);
      const sent = new TextDecoder().decode(
        (writes[0]!.input as { value: Uint8Array }).value,
      );
      expect(sent).toBe(
        flow === "API key" ? "first-value" : '{"OPENAI_API_KEY":"first"}',
      );
      // The saved value is gone: the next opening starts empty and editable.
      dialog = await open();
      form = within(dialog);
      const reopened = form.getByLabelText("API key") as HTMLInputElement;
      expect(reopened.value).toBe("");
      expect(isDisabled(reopened)).toBe(false);
      expect(form.queryByText("Selected: auth.json")).toBeNull();
    },
  );

  test("moves focus to the credential field of the selected kind in personal settings", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    const opener = await screen.findByRole("button", {
      name: "Set the OpenAI Codex credential",
    });
    // A synthetic click does not focus its target. A user's click does, and
    // the dialog returns focus to the element that had focus at opening.
    act(() => opener.focus());
    await click(opener);
    const dialog = await screen.findByRole("dialog");
    const form = within(dialog);
    const kind = form.getByRole("combobox", { name: "Kind" });
    await waitFor(() =>
      expect(document.activeElement).toBe(form.getByLabelText("API key")),
    );
    await choose(kind, "Codex auth.json");
    await waitFor(() =>
      expect(document.activeElement).toBe(
        form.getByLabelText("auth.json file"),
      ),
    );
    await choose(kind, "API key");
    await waitFor(() =>
      expect(document.activeElement).toBe(form.getByLabelText("API key")),
    );
    await choose(kind, "Codex auth.json");
    await act(async () =>
      fireEvent.keyDown(document.activeElement as Element, { key: "Escape" }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() =>
      expect(document.activeElement).toBe(
        screen.getByRole("button", {
          name: "Set the OpenAI Codex credential",
        }),
      ),
    );
    expect(opener.isConnected).toBe(true);
  });

  test("rejects an auth.json file that is not a JSON object", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    await choose(
      within(dialog).getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = within(dialog).getByLabelText(
      "auth.json file",
    ) as HTMLInputElement;
    const file = new File(["[1]"], "auth.json", { type: "application/json" });
    await act(async () => {
      fireEvent.change(input, { target: { files: [file] } });
    });
    await settle();
    await click(
      within(dialog).getByRole("button", { name: "Save credential" }),
    );
    expect(
      await within(dialog).findByText("The file is not a JSON object."),
    ).toBeTruthy();
  });

  test("rejects an auth.json file that starts with a UTF-8 byte order mark", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    await choose(
      within(dialog).getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = within(dialog).getByLabelText(
      "auth.json file",
    ) as HTMLInputElement;
    const file = new File(["\uFEFF{}"], "auth.json", {
      type: "application/json",
    });
    await act(async () => {
      fireEvent.change(input, { target: { files: [file] } });
    });
    await settle();
    await click(
      within(dialog).getByRole("button", { name: "Save credential" }),
    );
    expect(
      await within(dialog).findByText("The file is not valid JSON."),
    ).toBeTruthy();
  });

  test.each([
    ["personal", `/orgs/${ACME}/settings`, "Your Claude Code credential"],
    [
      "organization",
      `/orgs/${ACME}/settings/organization`,
      "Organization Claude Code credential",
    ],
  ])(
    "names the %s scope in the credential dialog",
    async (_scope, path, title) => {
      renderConsole(path);
      await click(
        await screen.findByRole("button", {
          // The mock seeds an organization credential and no personal one.
          name: /^(Set|Replace) the Claude Code credential$/,
        }),
      );
      expect(await screen.findByRole("dialog", { name: title })).toBeTruthy();
    },
  );

  test("ties the file error to the auth.json input while it shows", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    const form = within(dialog);
    await choose(
      form.getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = form.getByLabelText("auth.json file");
    expect(input.getAttribute("aria-invalid")).toBeNull();
    expect(input.getAttribute("aria-describedby")).toBeNull();

    await click(form.getByRole("button", { name: "Save credential" }));
    expect(input.getAttribute("aria-invalid")).toBe("true");
    const error = document.getElementById(
      input.getAttribute("aria-describedby") ?? "",
    );
    expect(error?.textContent).toBe("Choose the auth.json file.");

    const file = new File(["{}"], "auth.json", { type: "application/json" });
    await act(async () =>
      fireEvent.change(input, { target: { files: [file] } }),
    );
    expect(await form.findByText("Selected: auth.json")).toBeTruthy();
    expect(input.getAttribute("aria-invalid")).toBeNull();
    expect(input.getAttribute("aria-describedby")).toBeNull();
  });

  test("drops a credential file read that ends after the dialog closes", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    const open = async () => {
      await click(
        await screen.findByRole("button", {
          name: "Set the OpenAI Codex credential",
        }),
      );
      const dialog = await screen.findByRole("dialog");
      await choose(
        within(dialog).getByRole("combobox", { name: "Kind" }),
        "Codex auth.json",
      );
      return dialog;
    };
    let dialog = await open();
    const file = new File(['{"OPENAI_API_KEY":"k"}'], "auth.json", {
      type: "application/json",
    });
    let release: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const read = file.arrayBuffer.bind(file);
    file.arrayBuffer = async () => {
      await held;
      return read();
    };
    await act(async () => {
      fireEvent.change(within(dialog).getByLabelText("auth.json file"), {
        target: { files: [file] },
      });
    });
    await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    dialog = await open();
    await act(async () => release());
    await settle();
    expect(within(dialog).queryByText("Selected: auth.json")).toBeNull();
  });

  test("preserves file errors until a readable, valid selection replaces them", async () => {
    const { transport, calls } = recording(createMockTransport());
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    const form = within(dialog);
    await choose(
      form.getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = form.getByLabelText("auth.json file");
    const save = form.getByRole("button", { name: "Save credential" });
    const credentialWrites = () =>
      calls.filter((c) => c.method === "SetVendorCredential");

    const oversized = new File(
      [new Uint8Array(MAX_AUTH_JSON_BYTES + 1)],
      "oversized.json",
    );
    let reads = 0;
    oversized.arrayBuffer = async () => {
      reads++;
      return new ArrayBuffer(0);
    };
    await act(async () =>
      fireEvent.change(input, { target: { files: [oversized] } }),
    );
    expect(form.getByRole("alert").textContent).toBe(
      "The file is larger than 64 KiB.",
    );
    expect(form.queryByText("Selected: oversized.json")).toBeNull();
    await click(save);
    expect(form.getByRole("alert").textContent).toBe(
      "The file is larger than 64 KiB.",
    );
    expect(reads).toBe(0);
    expect(credentialWrites()).toHaveLength(0);

    const unreadable = new File(["{}"], "unreadable.json");
    unreadable.arrayBuffer = async () => {
      throw new DOMException("Synthetic read failure", "NotReadableError");
    };
    await act(async () =>
      fireEvent.change(input, { target: { files: [unreadable] } }),
    );
    expect(form.getByRole("alert").textContent).toBe(
      "Could not read the file.",
    );
    await click(save);
    expect(form.getByRole("alert").textContent).toBe(
      "Could not read the file.",
    );
    expect(credentialWrites()).toHaveLength(0);

    const malformed = new File(
      ['{"account":"', new Uint8Array([0xff]), '"}'],
      "malformed.json",
    );
    await act(async () =>
      fireEvent.change(input, { target: { files: [malformed] } }),
    );
    expect(await form.findByText("Selected: malformed.json")).toBeTruthy();
    await click(save);
    expect(form.getByRole("alert").textContent).toBe(
      "The file is not valid JSON.",
    );
    expect(credentialWrites()).toHaveLength(0);

    const json = new TextEncoder().encode('{"account":"café"}');
    const validBytes = new Uint8Array(MAX_AUTH_JSON_BYTES).fill(0x20);
    validBytes.set(json);
    const valid = new File([validBytes], "valid.json");
    await act(async () =>
      fireEvent.change(input, { target: { files: [valid] } }),
    );
    expect(await form.findByText("Selected: valid.json")).toBeTruthy();
    expect(form.queryByRole("alert")).toBeNull();
    await click(save);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(credentialWrites()).toHaveLength(1);
    const inputBytes = (credentialWrites()[0]!.input as { value: Uint8Array })
      .value;
    expect(inputBytes).toEqual(validBytes);
  });

  test("clears an early Save prompt and submits only the current file", async () => {
    const { transport, calls } = recording(createMockTransport());
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    await click(
      await screen.findByRole("button", {
        name: "Set the OpenAI Codex credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    const form = within(dialog);
    await choose(
      form.getByRole("combobox", { name: "Kind" }),
      "Codex auth.json",
    );
    const input = form.getByLabelText("auth.json file");
    const first = new File(['{"account":"previous"}'], "previous.json");
    await act(async () =>
      fireEvent.change(input, { target: { files: [first] } }),
    );
    expect(await form.findByText("Selected: previous.json")).toBeTruthy();

    const second = new File(['{"account":"current"}'], "current.json");
    const read = second.arrayBuffer.bind(second);
    let release = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    second.arrayBuffer = async () => {
      await held;
      return read();
    };
    await act(async () =>
      fireEvent.change(input, { target: { files: [second] } }),
    );
    await click(form.getByRole("button", { name: "Save credential" }));
    expect(form.queryByText("Selected: previous.json")).toBeNull();
    expect(form.getByRole("alert").textContent).toBe(
      "Choose the auth.json file.",
    );
    expect(calls.some((c) => c.method === "SetVendorCredential")).toBe(false);

    await act(async () => release());
    expect(await form.findByText("Selected: current.json")).toBeTruthy();
    expect(form.queryByRole("alert")).toBeNull();
    await click(form.getByRole("button", { name: "Save credential" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const writes = calls.filter((c) => c.method === "SetVendorCredential");
    expect(writes).toHaveLength(1);
    const inputBytes = (writes[0]!.input as { value: Uint8Array }).value;
    expect(new TextDecoder().decode(inputBytes)).toBe('{"account":"current"}');
  });

  test.each(["replacement", "kind change", "dismissal"] as const)(
    "ignores a file read rejection after %s",
    async (transition) => {
      renderConsole(`/orgs/${ACME}/settings`);
      const open = async () => {
        await click(
          await screen.findByRole("button", {
            name: "Set the OpenAI Codex credential",
          }),
        );
        const dialog = await screen.findByRole("dialog");
        await choose(
          within(dialog).getByRole("combobox", { name: "Kind" }),
          "Codex auth.json",
        );
        return dialog;
      };
      const selectFile = async (dialog: HTMLElement, file: File) => {
        await act(async () =>
          fireEvent.change(within(dialog).getByLabelText("auth.json file"), {
            target: { files: [file] },
          }),
        );
      };
      let dialog = await open();
      const obsolete = new File(["{}"], "obsolete.json");
      let rejectRead = () => {};
      obsolete.arrayBuffer = () =>
        new Promise((_, reject) => {
          rejectRead = () =>
            reject(
              new DOMException("Synthetic read failure", "NotReadableError"),
            );
        });
      await selectFile(dialog, obsolete);

      if (transition === "kind change") {
        const kind = within(dialog).getByRole("combobox", { name: "Kind" });
        await choose(kind, "API key");
        await choose(kind, "Codex auth.json");
      }
      if (transition === "dismissal") {
        await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
        await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
        dialog = await open();
      }
      if (transition === "replacement") {
        await selectFile(dialog, new File(["{}"], "current.json"));
        expect(
          await within(dialog).findByText("Selected: current.json"),
        ).toBeTruthy();
      }
      await act(async () => rejectRead());
      if (transition === "replacement") {
        expect(within(dialog).getByText("Selected: current.json")).toBeTruthy();
      }
      expect(within(dialog).queryByRole("alert")).toBeNull();
    },
  );

  test("adds a session secret and shows only its name", async () => {
    const { transport, calls } = recording(createMockTransport());
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    const add = await screen.findByRole("button", { name: "Add secret" });
    await waitFor(() => expect(isDisabled(add)).toBe(false));
    await click(add);
    const dialog = await screen.findByRole("dialog");
    const name = within(dialog).getByRole("textbox", { name: "Name" });
    await waitFor(() => expect(document.activeElement).toBe(name));
    await type(within(dialog).getByLabelText("Value"), "super-secret");
    for (const reservedName of ["sAndcrew_X", "  Codex_home  "]) {
      await type(name, reservedName);
      await click(within(dialog).getByRole("button", { name: "Save secret" }));
      expect(
        await within(dialog).findByText(
          "This environment variable name is reserved. Choose a different name.",
        ),
      ).toBeTruthy();
      expect(
        calls.filter((call) => call.method === "SetSessionSecret"),
      ).toHaveLength(0);
    }
    await type(name, "NPM_TOKEN");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const list = screen.getByRole("list", { name: "Session secrets" });
    await waitFor(() =>
      expect(within(list).getByText("NPM_TOKEN")).toBeTruthy(),
    );
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(1);
    expect(document.body.textContent).not.toContain("super-secret");
    expect(storedText()).not.toContain("super-secret");
  });

  test.each([100, 99])(
    "handles Add secret with %i listed session secrets",
    async (count) => {
      const base = createMockTransport();
      const fixtureSecrets = Array.from({ length: count }, (_, index) => {
        const id = String(index + 1).padStart(3, "0");
        return create(SessionSecretSchema, {
          sessionSecretId: `synthetic-session-secret-${id}`,
          name: `SYNTHETIC_SECRET_${id}`,
          valueSetAt: create(TimestampSchema, { seconds: 1n }),
        });
      });
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          const response = await base.unary(method, ...rest);
          if (method.name === "ListSessionSecrets") {
            return {
              ...response,
              message: create(ListSessionSecretsResponseSchema, {
                secrets: fixtureSecrets,
              }),
            } as never;
          }
          return response;
        },
      };
      const { transport: recorded, calls } = recording(transport);
      renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
      const add = await screen.findByRole("button", { name: "Add secret" });
      const list = await screen.findByRole("list", { name: "Session secrets" });
      await waitFor(() =>
        expect(within(list).getAllByRole("listitem")).toHaveLength(count),
      );

      if (count === 100) {
        expect(isDisabled(add)).toBe(true);
        expect(
          screen.getByText(
            "You have reached the limit of 100 session secrets. Delete a secret before you add another one.",
          ).textContent,
        ).toBe(
          "You have reached the limit of 100 session secrets. Delete a secret before you add another one.",
        );
        await click(add);
        expect(screen.queryByRole("dialog")).toBeNull();
      } else {
        expect(isDisabled(add)).toBe(false);
        expect(
          screen.queryByText(
            "You have reached the limit of 100 session secrets. Delete a secret before you add another one.",
          ),
        ).toBeNull();
        await click(add);
        expect(await screen.findByRole("dialog")).toBeTruthy();
      }

      expect(
        calls.filter((call) => call.method === "SetSessionSecret"),
      ).toHaveLength(0);
    },
  );

  test("rejects an Add name that a listed secret already uses and keeps Replace", async () => {
    const { transport, calls } = recording(createMockTransport());
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    await click(screen.getByRole("button", { name: "Add secret" }));
    let dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      " GITHUB_TOKEN ",
    );
    await type(within(dialog).getByLabelText("Value"), "new-value");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    expect(
      await within(dialog).findByText(
        "This name is already in use. Use Replace on that secret to change its value.",
      ),
    ).toBeTruthy();
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(0);
    // The match is exact and case-sensitive, like the service.
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "github_token",
    );
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(1);
    // Replace still replaces the listed secret.
    await click(
      await screen.findByRole("button", {
        name: "Replace the value of GITHUB_TOKEN",
      }),
    );
    dialog = await screen.findByRole("dialog");
    await type(within(dialog).getByLabelText("Value"), "replaced");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(2);
  });

  test("keeps a secret that another view created after the list was read", async () => {
    const mock = createMockTransport();
    const { transport, calls } = recording(mock);
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    // Another tab adds the name. This page's list stays stale.
    const otherTab = createClient(CredentialService, mock);
    const { secret: kept } = await otherTab.setSessionSecret({
      organizationId: ACME,
      name: "NPM_TOKEN",
      value: "kept",
    });
    expect(within(list).queryByText("NPM_TOKEN")).toBeNull();
    await click(screen.getByRole("button", { name: "Add secret" }));
    const dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "NPM_TOKEN",
    );
    await type(within(dialog).getByLabelText("Value"), "new-value");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    expect(
      await within(dialog).findByText(
        "This name is already in use. Use Replace on that secret to change its value.",
      ),
    ).toBeTruthy();
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(1);
    const { secrets } = await otherTab.listSessionSecrets({
      organizationId: ACME,
    });
    expect(secrets.find((s) => s.name === "NPM_TOKEN")).toEqual(kept);
    // The list now shows the secret, so its Replace button is reachable.
    await waitFor(() =>
      expect(within(list).getByText("NPM_TOKEN")).toBeTruthy(),
    );
  });

  test("keeps Add unavailable until the first secret list is complete", async () => {
    const base = createMockTransport();
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
    const add = await screen.findByRole("button", { name: "Add secret" });
    await settle();
    expect(isDisabled(add)).toBe(true);
    await click(add);
    expect(screen.queryByRole("dialog")).toBeNull();
    await act(async () => held.resolve());
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    expect(isDisabled(add)).toBe(false);
    await click(add);
    const dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "GITHUB_TOKEN",
    );
    await type(within(dialog).getByLabelText("Value"), "new-value");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    expect(
      await within(dialog).findByText(
        "This name is already in use. Use Replace on that secret to change its value.",
      ),
    ).toBeTruthy();
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(0);
  });

  test("keeps Add unavailable after a failed first secret list until a retry succeeds", async () => {
    const base = createMockTransport();
    let failing = true;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "ListSessionSecrets" && failing) {
          throw new ConnectError("unavailable", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    };
    const { transport: recorded, calls } = recording(transport);
    renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
    const retry = await screen.findByRole("button", { name: "Try again" });
    const add = screen.getByRole("button", { name: "Add secret" });
    expect(isDisabled(add)).toBe(true);
    await click(add);
    expect(screen.queryByRole("dialog")).toBeNull();
    failing = false;
    await click(retry);
    const list = await screen.findByRole("list", { name: "Session secrets" });
    await within(list).findByText("GITHUB_TOKEN");
    expect(isDisabled(add)).toBe(false);
    expect(
      calls.filter((call) => call.method === "SetSessionSecret"),
    ).toHaveLength(0);
  });

  test.each([
    ["Add", undefined],
    ["Replace", "Replace the value of GITHUB_TOKEN"],
  ] as const)(
    "blocks %s secret edits while a save is pending and clears the saved value",
    async (_flow, replaceLabel) => {
      const base = createMockTransport();
      const held = holdResponse();
      const transport: Transport = {
        ...base,
        async unary(method, ...rest) {
          if (method.name === "SetSessionSecret") await held.promise;
          return base.unary(method, ...rest);
        },
      };
      const { transport: recorded, calls } = recording(transport);
      renderConsole(`/orgs/${ACME}/settings`, { transport: recorded });
      const list = await screen.findByRole("list", {
        name: "Session secrets",
      });
      await within(list).findByText("GITHUB_TOKEN");
      const open = async () => {
        await click(
          replaceLabel === undefined
            ? screen.getByRole("button", { name: "Add secret" })
            : screen.getByRole("button", { name: replaceLabel }),
        );
        return screen.findByRole("dialog");
      };
      let dialog = await open();
      if (replaceLabel === undefined) {
        await type(
          within(dialog).getByRole("textbox", { name: "Name" }),
          "NPM_TOKEN",
        );
      }
      const value = within(dialog).getByLabelText("Value") as HTMLInputElement;
      await type(value, "first-value");
      await click(within(dialog).getByRole("button", { name: "Save secret" }));
      // The request is held: every field is disabled, so no newer draft is
      // accepted, and Cancel still works.
      expect(isDisabled(value)).toBe(true);
      if (replaceLabel === undefined) {
        expect(
          isDisabled(within(dialog).getByRole("textbox", { name: "Name" })),
        ).toBe(true);
      }
      expect(
        isDisabled(within(dialog).getByRole("button", { name: "Cancel" })),
      ).toBe(false);
      expect(value.value).toBe("first-value");
      await act(async () => held.resolve());
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(
        calls.filter((call) => call.method === "SetSessionSecret"),
      ).toHaveLength(1);
      // The saved value is gone: the next opening starts empty and editable.
      dialog = await open();
      const reopened = within(dialog).getByLabelText(
        "Value",
      ) as HTMLInputElement;
      expect(reopened.value).toBe("");
      expect(isDisabled(reopened)).toBe(false);
    },
  );

  test("keeps the draft and enables the fields again when a secret save fails", async () => {
    const base = createMockTransport();
    const held = holdResponse();
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "SetSessionSecret") await held.promise;
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/settings`, { transport });
    const add = await screen.findByRole("button", { name: "Add secret" });
    await waitFor(() => expect(isDisabled(add)).toBe(false));
    await click(add);
    const dialog = await screen.findByRole("dialog");
    await type(
      within(dialog).getByRole("textbox", { name: "Name" }),
      "NPM_TOKEN",
    );
    const value = within(dialog).getByLabelText("Value") as HTMLInputElement;
    await type(value, "kept-value");
    await click(within(dialog).getByRole("button", { name: "Save secret" }));
    expect(isDisabled(value)).toBe(true);
    await act(async () => held.reject(new Error("unavailable")));
    await waitFor(() => expect(isDisabled(value)).toBe(false));
    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(value.value).toBe("kept-value");
  });

  test("tells a browser without Web Push support", async () => {
    renderConsole(`/orgs/${ACME}/settings`);
    expect(
      await screen.findByText("This browser does not support notifications."),
    ).toBeTruthy();
  });

  test("saves the organization settings with a field mask", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const windows = await screen.findByRole("checkbox", {
      name: "Windows 4 vCPU",
    });
    expect(
      windows.getAttribute("aria-disabled") ??
        String((windows as HTMLButtonElement).disabled),
    ).toMatch(/true/);
    expect(
      screen.getByText(/SandCrew does not support this guest OS yet/),
    ).toBeTruthy();
    // SandRun gives every DEV_SESSION profile outbound networking, so the
    // Windows fixture states only its guest OS restriction.
    expect(screen.queryByText(/network mode is not outbound/i)).toBeNull();
    expect(
      screen.getByRole("checkbox", {
        name: `Missing profile ${MOCK_IDS.deletedProfile}`,
      }),
    ).toBeTruthy();
    await click(
      screen.getByRole("checkbox", {
        name: `Missing profile ${MOCK_IDS.deletedProfile}`,
      }),
    );
    await choose(
      screen.getByRole("combobox", { name: "Paused-session retention" }),
      "Unlimited",
    );
    await click(screen.getByRole("button", { name: "Save settings" }));
    const update = calls.find((c) => c.method === "UpdateOrganizationSettings")!
      .input as {
      updateMask: { paths: string[] };
      settings: { allowedRunnerProfileIds: string[] };
    };
    expect(update.updateMask.paths).toEqual([
      "allowed_runner_profile_ids",
      "paused_session_retention",
    ]);
    expect(update.settings.allowedRunnerProfileIds).toEqual([
      MOCK_IDS.linuxProfile,
      MOCK_IDS.macosProfile,
    ]);
    expect(await screen.findByText("Settings saved")).toBeTruthy();
    await waitFor(() =>
      expect(
        screen.queryByRole("checkbox", {
          name: `Missing profile ${MOCK_IDS.deletedProfile}`,
        }),
      ).toBeNull(),
    );
  });

  test("restores a cleared missing runner profile before saving", async () => {
    const { transport, calls } = recording(
      createMockTransport({ agentStepMs: 5 }),
    );
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const name = `Missing profile ${MOCK_IDS.deletedProfile}`;
    const missing = await screen.findByRole("checkbox", { name });
    expect(missing.getAttribute("aria-checked")).toBe("true");
    await choose(
      screen.getByRole("combobox", { name: "Paused-session retention" }),
      "Unlimited",
    );
    await click(missing);
    const cleared = screen.getByRole("checkbox", { name });
    expect(cleared.getAttribute("aria-checked")).toBe("false");
    expect(
      cleared.getAttribute("aria-disabled") ??
        String((cleared as HTMLButtonElement).disabled),
    ).toBe("false");
    await click(cleared);
    expect(
      screen.getByRole("checkbox", { name }).getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      screen.getByRole("combobox", { name: "Paused-session retention" })
        .textContent,
    ).toContain("Unlimited");
    await click(screen.getByRole("button", { name: "Save settings" }));
    const update = calls.find((c) => c.method === "UpdateOrganizationSettings")!
      .input as { updateMask: { paths: string[] } };
    expect(update.updateMask.paths).toEqual(["paused_session_retention"]);
  });

  test("restores a cleared ineligible runner profile before saving", async () => {
    const { transport, calls } = recording(
      createMockTransport({
        agentStepMs: 5,
        adminAllowedRunnerProfile: () => MOCK_IDS.windowsProfile,
      }),
    );
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const windows = await screen.findByRole("checkbox", {
      name: "Windows 4 vCPU",
    });
    expect(windows.getAttribute("aria-checked")).toBe("true");
    await choose(
      screen.getByRole("combobox", { name: "Paused-session retention" }),
      "Unlimited",
    );
    await click(windows);
    const cleared = screen.getByRole("checkbox", {
      name: "Windows 4 vCPU",
    });
    expect(cleared.getAttribute("aria-checked")).toBe("false");
    expect(
      cleared.getAttribute("aria-disabled") ??
        String((cleared as HTMLButtonElement).disabled),
    ).toBe("false");
    await click(cleared);
    expect(
      screen
        .getByRole("checkbox", { name: "Windows 4 vCPU" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      screen.getByRole("combobox", { name: "Paused-session retention" })
        .textContent,
    ).toContain("Unlimited");
    await click(screen.getByRole("button", { name: "Save settings" }));
    const update = calls.find((c) => c.method === "UpdateOrganizationSettings")!
      .input as { updateMask: { paths: string[] } };
    expect(update.updateMask.paths).toEqual(["paused_session_retention"]);
  });

  test("keeps a profile that another admin allowed while the list has unsaved edits", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const otherAdmin = createClient(OrganizationService, base);
    const { transport, calls } = recording(base);
    const queryClient = testQueryClient();
    const allow = (ids: string[]) =>
      otherAdmin.updateOrganizationSettings({
        organizationId: ACME,
        settings: { allowedRunnerProfileIds: ids },
        updateMask: { paths: ["allowed_runner_profile_ids"] },
      });
    await allow([MOCK_IDS.deletedProfile]);
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    await click(await screen.findByRole("checkbox", { name: "Linux 4 vCPU" }));
    await allow([MOCK_IDS.deletedProfile, MOCK_IDS.macosProfile]);
    await act(async () => invalidateServices(queryClient, OrganizationService));
    await waitFor(() =>
      expect(
        calls.filter((c) => c.method === "GetOrganizationSettings").length,
      ).toBeGreaterThan(1),
    );
    await click(screen.getByRole("button", { name: "Save settings" }));
    const update = calls.find((c) => c.method === "UpdateOrganizationSettings")!
      .input as {
      updateMask: { paths: string[] };
      settings: { allowedRunnerProfileIds: string[] };
    };
    expect(update.updateMask.paths).toEqual(["allowed_runner_profile_ids"]);
    expect(update.settings.allowedRunnerProfileIds).toEqual([
      MOCK_IDS.deletedProfile,
      MOCK_IDS.macosProfile,
      MOCK_IDS.linuxProfile,
    ]);
  });

  test("keeps a local profile addition and applies another admin's removal on reconnect", async () => {
    const base = createMockTransport();
    const otherAdmin = createClient(OrganizationService, base);
    const { transport, calls } = recording(base);
    await otherAdmin.updateOrganizationSettings({
      organizationId: ACME,
      settings: { allowedRunnerProfileIds: [MOCK_IDS.linuxProfile] },
      updateMask: { paths: ["allowed_runner_profile_ids"] },
    });
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient: testQueryClient(),
    });

    const linux = await screen.findByRole("checkbox", { name: "Linux 4 vCPU" });
    const macos = screen.getByRole("checkbox", { name: "macOS 4 vCPU" });
    const delay = screen.getByRole("textbox", {
      name: "Pause delay in minutes",
    });
    expect(linux.getAttribute("aria-checked")).toBe("true");
    expect(macos.getAttribute("aria-checked")).toBe("false");
    expect(delay).toHaveProperty("value", "10");
    await click(macos);

    try {
      await act(async () => onlineManager.setOnline(false));
      await otherAdmin.updateOrganizationSettings({
        organizationId: ACME,
        settings: {
          allowedRunnerProfileIds: [],
          pauseDelay: { seconds: 2400n },
        },
        updateMask: { paths: ["allowed_runner_profile_ids", "pause_delay"] },
      });
    } finally {
      await act(async () => onlineManager.setOnline(true));
    }

    await waitFor(() => expect(delay).toHaveProperty("value", "40"));
    expect(linux.getAttribute("aria-checked")).toBe("false");
    expect(macos.getAttribute("aria-checked")).toBe("true");
    await click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Settings saved")).toBeTruthy();
    const updates = calls.filter(
      (c) => c.method === "UpdateOrganizationSettings",
    );
    expect(updates.map((c) => c.input)).toMatchObject([
      {
        settings: { allowedRunnerProfileIds: [MOCK_IDS.macosProfile] },
        updateMask: { paths: ["allowed_runner_profile_ids"] },
      },
    ]);
  });

  test("blocks saving a changed allowed list that keeps a profile that is no longer selectable", async () => {
    const extraId = "0194c100-0000-7000-8000-000000000006";
    const base = createMockTransport({
      agentStepMs: 5,
      adminAllowedRunnerProfile: () => MOCK_IDS.shortProfile,
    });
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (isMessage(response.message, ListRunnerProfilesResponseSchema)) {
          response.message.profiles.push(
            create(RunnerProfileSchema, {
              runnerProfileId: extraId,
              name: "Linux 8 vCPU",
              guestOs: GuestOs.LINUX,
              vcpuCount: 8,
              memoryMib: 16_384n,
              diskGib: 128n,
              selectable: true,
            }),
          );
        }
        return response;
      },
    });
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const short = await screen.findByRole("checkbox", {
      name: "Short-lived Linux",
    });
    expect(short.getAttribute("aria-checked")).toBe("true");
    const message =
      /Clear the checkbox to remove this profile before saving changes to the allowed list\./;
    expect(screen.queryByText(message)).toBeNull();
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save settings",
    });

    // A change to another field does not send the allowed list.
    const delay = screen.getByRole("textbox", {
      name: "Pause delay in minutes",
    });
    await type(delay, "20");
    await act(async () => fireEvent.blur(delay));
    expect(save.disabled).toBe(false);
    await click(save);
    expect(
      calls.find((call) => call.method === "UpdateOrganizationSettings")?.input,
    ).toMatchObject({
      settings: { pauseDelay: { seconds: 1200n } },
      updateMask: { paths: ["pause_delay"] },
    });
    await waitFor(() => expect(save.disabled).toBe(true));

    const extra = await screen.findByRole("checkbox", {
      name: "Linux 8 vCPU",
    });
    await click(extra);
    expect(save.disabled).toBe(true);
    expect(screen.getByText(message)).toBeTruthy();
    // Submitting the form directly does not send the rejected list.
    await act(async () => fireEvent.submit(save.closest("form")!));
    expect(
      calls.filter((call) => call.method === "UpdateOrganizationSettings"),
    ).toHaveLength(1);

    await click(screen.getByRole("checkbox", { name: "Short-lived Linux" }));
    expect(
      screen
        .getByRole("checkbox", { name: "Short-lived Linux" })
        .getAttribute("aria-checked"),
    ).toBe("false");
    expect(screen.queryByText(message)).toBeNull();
    expect(save.disabled).toBe(false);
    await click(save);
    const updates = calls.filter(
      (call) => call.method === "UpdateOrganizationSettings",
    );
    expect(updates).toHaveLength(2);
    expect(updates[1]?.input).toMatchObject({
      settings: {
        allowedRunnerProfileIds: [
          MOCK_IDS.linuxProfile,
          MOCK_IDS.macosProfile,
          MOCK_IDS.deletedProfile,
          extraId,
        ],
      },
      updateMask: { paths: ["allowed_runner_profile_ids"] },
    });
  });

  test.each([
    ["1", 60n],
    ["1440", 86400n],
  ])(
    "sends the pause delay boundary %s as seconds",
    async (minutes, seconds) => {
      const { transport, calls } = recording(
        createMockTransport({ agentStepMs: 5 }),
      );
      renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
      const delay = await screen.findByRole("textbox", {
        name: "Pause delay in minutes",
      });
      await type(delay, minutes);
      await act(async () => fireEvent.blur(delay));
      await click(screen.getByRole("button", { name: "Save settings" }));

      expect(
        calls.find((call) => call.method === "UpdateOrganizationSettings")
          ?.input,
      ).toMatchObject({
        settings: { pauseDelay: { seconds } },
        updateMask: { paths: ["pause_delay"] },
      });
    },
  );

  test.each([
    [
      "Pause delay in minutes",
      "1.5",
      "Enter a whole number of minutes from 1 to 1,440.",
      "7",
      "pause_delay",
      { pauseDelay: { seconds: 420n } },
    ],
    [
      "Pause delay in minutes",
      "1,2,3",
      "Enter a whole number of minutes from 1 to 1,440.",
      "7",
      "pause_delay",
      { pauseDelay: { seconds: 420n } },
    ],
    [
      "Pause delay in minutes",
      "12,5",
      "Enter a whole number of minutes from 1 to 1,440.",
      "7",
      "pause_delay",
      { pauseDelay: { seconds: 420n } },
    ],
    [
      "Retention in days",
      "366",
      "Enter a whole number of days from 1 to 365.",
      "17",
      "paused_session_retention",
      {
        pausedSessionRetention: {
          retention: { case: "duration", value: { seconds: 1_468_800n } },
        },
      },
    ],
  ] as const)(
    "rejects an invalid draft %s: %s and saves the corrected value",
    async (name, invalid, error, valid, path, settings) => {
      const { transport, calls } = recording(createMockTransport());
      renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
      const field = await screen.findByRole<HTMLInputElement>("textbox", {
        name,
      });
      const save = screen.getByRole<HTMLButtonElement>("button", {
        name: "Save settings",
      });
      const updates = () =>
        calls.filter((call) => call.method === "UpdateOrganizationSettings");

      await act(async () => field.focus());
      await type(field, invalid);
      await act(async () => field.blur());
      expect(field.value).toBe(invalid);
      expect(await screen.findByText(error)).toBeTruthy();
      await click(save);
      expect(updates()).toHaveLength(0);

      await type(field, valid);
      await act(async () => fireEvent.blur(field));
      expect(screen.queryByText(error)).toBeNull();
      await click(save);
      expect(updates()).toHaveLength(1);
      expect(updates()[0]?.input).toMatchObject({
        settings,
        updateMask: { paths: [path] },
      });
      await waitFor(() => expect(save.disabled).toBe(true));
    },
  );

  test("keeps a service-loaded fractional delay when saving another field", async () => {
    const base = createMockTransport();
    const service = createClient(OrganizationService, base);
    await service.updateOrganizationSettings({
      organizationId: ACME,
      settings: { pauseDelay: { seconds: 90n } },
      updateMask: { paths: ["pause_delay"] },
    });
    const { transport, calls } = recording(base);
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const delay = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Pause delay in minutes",
    });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save settings",
    });
    await act(async () => {
      delay.focus();
      delay.blur();
    });
    expect(delay.value).toBe("1.5");
    expect(save.disabled).toBe(true);

    const days = await screen.findByRole("textbox", {
      name: "Retention in days",
    });
    await type(days, "17");
    await click(save);
    const update = calls.find(
      (call) => call.method === "UpdateOrganizationSettings",
    );
    expect(update?.input).toMatchObject({
      updateMask: { paths: ["paused_session_retention"] },
    });
    const { settings } = await service.getOrganizationSettings({
      organizationId: ACME,
    });
    expect(settings?.pauseDelay?.seconds).toBe(90n);
    await waitFor(() => expect(days).toHaveProperty("disabled", false));
    expect(delay.value).toBe("1.5");

    // Retyping the same fraction is an edit, even if the numeric value matches.
    await act(async () => delay.focus());
    await type(delay, "1.5");
    await act(async () => delay.blur());
    expect(
      screen.getByText("Enter a whole number of minutes from 1 to 1,440."),
    ).toBeTruthy();
    // A step out of the fraction clears the error and can be saved.
    await click(screen.getByRole("button", { name: "Increase pause delay" }));
    expect(
      screen.queryByText("Enter a whole number of minutes from 1 to 1,440."),
    ).toBeNull();
    expect(Number.isInteger(Number(delay.value))).toBe(true);
  });

  test("names each organization duration stepper button with its duration", async () => {
    const { transport } = recording(createMockTransport({ agentStepMs: 5 }));
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    const days = await screen.findByRole("textbox", {
      name: "Retention in days",
    });
    const stepper = (field: HTMLElement) =>
      within(field.closest(".dui-number-input-group")!);
    expect(
      stepper(delay).getByRole("button", { name: "Decrease pause delay" }),
    ).toBeTruthy();
    expect(
      stepper(delay).getByRole("button", { name: "Increase pause delay" }),
    ).toBeTruthy();
    expect(
      stepper(days).getByRole("button", { name: "Decrease retention days" }),
    ).toBeTruthy();
    expect(
      stepper(days).getByRole("button", { name: "Increase retention days" }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Decrease" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Increase" })).toBeNull();
  });

  test.each([
    [
      "Pause delay in minutes",
      "Enter a whole number of minutes from 1 to 1,440.",
      "pause_delay",
      { pauseDelay: { seconds: 120n } },
      "Increase pause delay",
    ],
    [
      "Retention in days",
      "Enter a whole number of days from 1 to 365.",
      "paused_session_retention",
      {
        pausedSessionRetention: {
          retention: { case: "duration", value: { seconds: 172_800n } },
        },
      },
      "Increase retention days",
    ],
  ] as const)(
    "accepts the whole duration %s after a step out of a fractional draft",
    async (name, error, path, settings, increase) => {
      for (const control of ["ArrowUp", "Increase"] as const) {
        const { transport, calls } = recording(
          createMockTransport({ agentStepMs: 5 }),
        );
        renderConsole(`/orgs/${ACME}/settings/organization`, {
          transport,
        });
        const field = await screen.findByRole<HTMLInputElement>("textbox", {
          name,
        });
        const save = screen.getByRole<HTMLButtonElement>("button", {
          name: "Save settings",
        });
        const updates = () =>
          calls.filter((call) => call.method === "UpdateOrganizationSettings");

        await act(async () => field.focus());
        await type(field, "1.2");
        await act(async () => field.blur());
        expect(await screen.findByText(error)).toBeTruthy();
        expect(save.disabled).toBe(false);

        await act(async () => field.focus());
        if (control === "ArrowUp") {
          await act(async () => fireEvent.keyDown(field, { key: "ArrowUp" }));
        } else {
          await click(
            within(field.closest(".dui-number-input-group")!).getByRole(
              "button",
              { name: increase },
            ),
          );
        }
        expect(field.value).toBe("2");
        expect(screen.queryByText(error)).toBeNull();

        await act(async () => field.blur());
        expect(screen.queryByText(error)).toBeNull();
        await click(save);
        expect(updates()).toHaveLength(1);
        expect(updates()[0]?.input).toMatchObject({
          settings,
          updateMask: { paths: [path] },
        });
        cleanup();
      }
    },
  );

  test("keeps uncommitted retention text when the saved value refreshes", async () => {
    const base = createMockTransport();
    const service = createClient(OrganizationService, base);
    const { transport, calls } = recording(base);
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    const days = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Retention in days",
    });
    const save = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save settings",
    });
    const error = "Enter a whole number of days from 1 to 365.";
    await act(async () => days.focus());
    await type(days, "366");
    await act(async () => days.blur());

    await service.updateOrganizationSettings({
      organizationId: ACME,
      settings: {
        pausedSessionRetention: {
          retention: { case: "duration", value: { seconds: 40n * 86_400n } },
        },
      },
      updateMask: { paths: ["paused_session_retention"] },
    });
    await act(async () => invalidateServices(queryClient, OrganizationService));
    expect(days.value).toBe("366");
    expect(screen.getByText(error)).toBeTruthy();

    await type(days, "40");
    expect(screen.queryByText(error)).toBeNull();
    expect(save.disabled).toBe(true);
    expect(
      calls.some((call) => call.method === "UpdateOrganizationSettings"),
    ).toBe(false);
  });

  test("merges settings from another admin without losing the draft", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const otherAdmin = createClient(OrganizationService, base);
    const { transport, calls } = recording(base);
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    const save = screen.getByRole("button", { name: "Save settings" });
    const refresh = async () => {
      await act(async () =>
        invalidateServices(queryClient, OrganizationService),
      );
    };
    const changeDelay = (minutes: number) =>
      otherAdmin.updateOrganizationSettings({
        organizationId: ACME,
        settings: { pauseDelay: { seconds: BigInt(minutes * 60) } },
        updateMask: { paths: ["pause_delay"] },
      });

    await type(delay, "20");
    await act(async () => fireEvent.blur(delay));
    await otherAdmin.updateOrganizationSettings({
      organizationId: ACME,
      settings: {
        pausedSessionRetention: {
          retention: { case: "unlimited", value: true },
        },
      },
      updateMask: { paths: ["paused_session_retention"] },
    });
    await refresh();
    await waitFor(() =>
      expect(
        screen.getByRole("combobox", { name: "Paused-session retention" })
          .textContent,
      ).toContain("Unlimited"),
    );
    expect(delay).toHaveProperty("value", "20");
    expect(save).toHaveProperty("disabled", false);
    await click(save);
    expect(
      calls.find((call) => call.method === "UpdateOrganizationSettings")?.input,
    ).toMatchObject({
      updateMask: { paths: ["pause_delay"] },
    });
    const { settings } = await otherAdmin.getOrganizationSettings({
      organizationId: ACME,
    });
    expect(settings).toMatchObject({
      pauseDelay: { seconds: 1200n },
      pausedSessionRetention: { retention: { case: "unlimited", value: true } },
    });

    await type(delay, "40");
    await act(async () => fireEvent.blur(delay));
    await changeDelay(25);
    await refresh();
    expect(delay).toHaveProperty("value", "40");
    expect(save).toHaveProperty("disabled", false);
    await changeDelay(40);
    await refresh();
    await waitFor(() => expect(save).toHaveProperty("disabled", true));
    await changeDelay(50);
    await refresh();
    await waitFor(() => expect(delay).toHaveProperty("value", "50"));
    expect(save).toHaveProperty("disabled", true);

    await type(delay, "60");
    await act(async () => fireEvent.blur(delay));
    await act(async () => {
      window.history.pushState(
        null,
        "",
        `/orgs/${MOCK_IDS.globex}/settings/organization`,
      );
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await waitFor(() =>
      expect(
        screen.getByRole("textbox", { name: "Pause delay in minutes" }),
      ).toHaveProperty("value", "10"),
    );
    expect(
      screen.getByRole("button", { name: "Save settings" }),
    ).toHaveProperty("disabled", true);
  });

  test("keeps a failed save editable and adopts a successful retry before refetch", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let failSave = true;
    let failRead = false;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "UpdateOrganizationSettings") {
          if (failSave) throw new ConnectError("save failed", Code.Unavailable);
          failRead = true;
        }
        if (method.name === "GetOrganizationSettings" && failRead) {
          throw new ConnectError("read failed", Code.Unavailable);
        }
        return base.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${ACME}/settings/organization`, { transport });
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    const save = screen.getByRole("button", { name: "Save settings" });
    await type(delay, "20");
    await act(async () => fireEvent.blur(delay));
    await click(save);
    expect(
      await screen.findByText(/SandCrew is not available right now/),
    ).toBeTruthy();
    expect(delay).toHaveProperty("value", "20");
    expect(save).toHaveProperty("disabled", false);
    failSave = false;
    await click(save);
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
    expect(delay).toHaveProperty("value", "20");
    expect(delay).toHaveProperty("disabled", false);
    expect(save).toHaveProperty("disabled", true);
    await type(delay, "10");
    await act(async () => fireEvent.blur(delay));
    expect(save).toHaveProperty("disabled", false);
  });

  test("compares edits with the latest save, even within one second", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const saveSecond = 1_700_000_000n;
    let completedSaves = 0;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        const message = response.message;
        const isSave = isMessage(
          message,
          UpdateOrganizationSettingsResponseSchema,
        );
        if (isSave) completedSaves++;
        if (
          (isSave ||
            isMessage(message, GetOrganizationSettingsResponseSchema)) &&
          message.settings
        ) {
          message.settings = {
            ...message.settings,
            updateTime: create(TimestampSchema, {
              // Start in the preceding second so the first save advances the baseline.
              seconds: completedSaves === 0 ? saveSecond - 1n : saveSecond,
              nanos: completedSaves,
            }),
          };
        }
        return response;
      },
    });
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    const settingsKey = createConnectQueryKey({
      schema: OrganizationService.method.getOrganizationSettings,
      input: { organizationId: ACME },
      transport,
      cardinality: "finite",
    });
    const saves = () =>
      calls.filter((c) => c.method === "UpdateOrganizationSettings");
    const delayField = () =>
      screen.getByRole("textbox", { name: "Pause delay in minutes" });
    const saveButton = () =>
      screen.getByRole("button", { name: "Save settings" });
    const setDelay = async (minutes: string) => {
      const delay = await screen.findByRole("textbox", {
        name: "Pause delay in minutes",
      });
      await type(delay, minutes);
      await act(async () => fireEvent.blur(delay));
    };
    const save = async (count: number) => {
      expect(saveButton()).toHaveProperty("disabled", false);
      await click(saveButton());
      expect(saves()).toHaveLength(count);
      await waitFor(() => {
        const response =
          queryClient.getQueryData<GetOrganizationSettingsResponse>(
            settingsKey,
          );
        expect(response?.settings?.updateTime).toMatchObject({
          seconds: saveSecond,
          nanos: count,
        });
        expect(delayField()).toHaveProperty("disabled", false);
      });
    };
    await setDelay("20");
    await save(1);
    await setDelay("40");
    await save(2);
    // The server holds 40 minutes, so 20 minutes is a change again.
    await setDelay("20");
    await save(3);
    expect(saves()[2]!.input).toMatchObject({
      settings: { pauseDelay: { seconds: 1200n } },
      updateMask: { paths: ["pause_delay"] },
    });
    expect(saveButton()).toHaveProperty("disabled", true);
  });

  test("locks settings during a save and keeps a newer read than the save response", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    const otherAdmin = createClient(OrganizationService, base);
    let saveAccepted = false;
    let failRead = false;
    let release: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "GetOrganizationSettings" && failRead) {
          throw new ConnectError("read failed", Code.Unavailable);
        }
        const response = await base.unary(method, ...rest);
        if (method.name === "UpdateOrganizationSettings") {
          saveAccepted = true;
          await held;
        }
        return response;
      },
    };
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    await type(delay, "20");
    await act(async () => fireEvent.blur(delay));
    await click(screen.getByRole("button", { name: "Save settings" }));
    const controls = () => [
      screen.getByRole("textbox", { name: "Pause delay in minutes" }),
      screen.getByRole("combobox", { name: "Paused-session retention" }),
      ...screen.getAllByRole("checkbox"),
    ];
    await waitFor(() => expect(saveAccepted).toBe(true));
    await otherAdmin.updateOrganizationSettings({
      organizationId: ACME,
      settings: {
        pausedSessionRetention: {
          retention: { case: "unlimited", value: true },
        },
      },
      updateMask: { paths: ["paused_session_retention"] },
    });
    await act(async () => invalidateServices(queryClient, OrganizationService));
    const retention = screen.getByRole("combobox", {
      name: "Paused-session retention",
    });
    await waitFor(() => expect(retention.textContent).toContain("Unlimited"));
    for (const control of controls()) {
      expect(
        control.matches(":disabled, [aria-disabled='true'], [data-disabled]"),
      ).toBe(true);
    }
    failRead = true;
    await act(async () => release());
    await waitFor(() =>
      expect(
        (
          screen.getByRole("textbox", {
            name: "Pause delay in minutes",
          }) as HTMLInputElement
        ).disabled,
      ).toBe(false),
    );
    expect(retention.textContent).toContain("Unlimited");
    expect(delay).toHaveProperty("value", "20");
    expect(
      screen.getByRole("button", { name: "Save settings" }),
    ).toHaveProperty("disabled", true);
  });

  test("retries a settings reply without settings", async () => {
    const base = createMockTransport({ agentStepMs: 5 });
    let omit = true;
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (
          omit &&
          isMessage(response.message, GetOrganizationSettingsResponseSchema)
        ) {
          response.message.settings = undefined;
        }
        return response;
      },
    };
    const queryClient = testQueryClient();
    renderConsole(`/orgs/${ACME}/settings/organization`, {
      transport,
      queryClient,
    });
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(screen.getByText(/\(internal\)/)).toBeTruthy();
    expect(
      screen.queryByRole("textbox", { name: "Pause delay in minutes" }),
    ).toBeNull();

    omit = false;
    await click(retry);
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    expect(delay).toHaveProperty("value", "10");

    // A later reply without settings keeps the form and the unsaved edit.
    await type(delay, "20");
    await act(async () => fireEvent.blur(delay));
    omit = true;
    await act(async () => invalidateServices(queryClient, OrganizationService));
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
    expect(delay).toHaveProperty("value", "20");
  });

  test("requires a pause delay", async () => {
    renderConsole(`/orgs/${ACME}/settings/organization`);
    const delay = await screen.findByRole("textbox", {
      name: "Pause delay in minutes",
    });
    await type(delay, "");
    await act(async () => fireEvent.blur(delay));
    await click(screen.getByRole("button", { name: "Save settings" }));
    const message = "Enter a whole number of minutes from 1 to 1,440.";
    await waitFor(() => {
      expect(
        document.querySelector('[data-ui-sdk-announcer=""]')?.textContent,
      ).toBe(message);
    });
    expect(await screen.findByText(message)).toBeTruthy();
  });
});

describe("web push opt-in", () => {
  function renderSettings(
    env: PushEnvironment,
    transport = createMockTransport({ agentStepMs: 5 }),
    queryClient?: QueryClient,
  ) {
    const organization = create(OrganizationSchema, {
      organizationId: ACME,
      name: "Acme Robotics",
      callerRole: Role.OWNER,
    });
    return render(
      <AuthContextProvider value={auth()}>
        <TransportProvider transport={transport}>
          <QueryClientProvider
            client={queryClients.track(queryClient ?? testQueryClient())}
          >
            <RouterProvider>
              <OrgContextProvider
                value={{
                  organizationId: ACME,
                  organization,
                  role: Role.OWNER,
                  userId: MOCK_USER,
                  leaveOnNotFound: () => false,
                }}
              >
                <UserSettingsPage pushEnvironment={env} />
              </OrgContextProvider>
            </RouterProvider>
          </QueryClientProvider>
        </TransportProvider>
      </AuthContextProvider>,
    );
  }

  test("registers the rotated subscription and reuses it after an RPC failure", async () => {
    let vapidPublicKey = "AQ";
    let subscription: PushSubscription | null = null;
    let removals = 0;
    const base = createMockTransport({ vapidPublicKey: () => vapidPublicKey });
    let failRegistration = false;
    const { transport, calls } = recording({
      ...base,
      async unary(method, ...args) {
        if (
          method.name ===
            NotificationService.method.registerPushSubscription.name &&
          failRegistration
        ) {
          throw new ConnectError(
            "The notification service is unavailable.",
            Code.Unavailable,
          );
        }
        return base.unary(method, ...args);
      },
    });
    renderSettings(
      {
        hasPushManager: true,
        notification: {
          permission: "granted",
          requestPermission: async () => "granted",
        },
        serviceWorker: {
          register: async () =>
            ({
              active: {},
              pushManager: {
                getSubscription: async () => subscription,
                subscribe: async ({
                  applicationServerKey,
                }: PushSubscriptionOptionsInit) => {
                  const key = (applicationServerKey as Uint8Array<ArrayBuffer>)
                    .buffer;
                  if (subscription !== null) {
                    if (
                      bytesToBase64Url(
                        subscription.options.applicationServerKey,
                      ) !== bytesToBase64Url(key)
                    ) {
                      throw new DOMException(
                        "Push options conflict",
                        "InvalidStateError",
                      );
                    }
                    return subscription;
                  }
                  subscription = {
                    endpoint: `https://push.example.com/send/${removals}`,
                    options: {
                      applicationServerKey: key,
                      userVisibleOnly: true,
                    },
                    getKey: (name: PushEncryptionKeyName) =>
                      new Uint8Array([name === "auth" ? 1 : 2, removals])
                        .buffer,
                    unsubscribe: async () => {
                      subscription = null;
                      removals++;
                      return true;
                    },
                  } as PushSubscription;
                  return subscription;
                },
              },
            }) as unknown as ServiceWorkerRegistration,
        },
      },
      transport,
    );

    const button = await screen.findByRole("button", {
      name: "Turn on notifications on this browser",
    });
    await click(button);
    vapidPublicKey = "Ag";
    failRegistration = true;
    await click(button);
    expect(
      await screen.findByText(
        "SandCrew is not available right now. Try again in a moment. (unavailable)",
      ),
    ).toBeTruthy();
    expect(removals).toBe(1);

    failRegistration = false;
    await click(button);
    const requests = calls.filter(
      (call) => call.method === "RegisterPushSubscription",
    );
    expect(requests).toHaveLength(3);
    expect(requests[0]?.input).toMatchObject({
      endpoint: "https://push.example.com/send/0",
      p256dhKey: "AgA",
      authKey: "AQA",
    });
    expect(requests[1]?.input).toMatchObject({
      endpoint: "https://push.example.com/send/1",
      p256dhKey: "AgE",
      authKey: "AQE",
    });
    expect(requests[2]?.input).toEqual(requests[1]?.input);
    expect(removals).toBe(1);
  });

  test("asks for permission only after the click and lists the subscription", async () => {
    let asked = 0;
    const env: PushEnvironment = {
      hasPushManager: true,
      notification: {
        permission: "default",
        requestPermission: async () => {
          asked++;
          return "granted";
        },
      },
      serviceWorker: {
        register: async () =>
          ({
            pushManager: {
              getSubscription: async () => null,
              subscribe: async () => ({
                endpoint: "https://push.example.com/send/abc",
                getKey: () => new Uint8Array([1, 2, 3]).buffer,
              }),
            },
          }) as unknown as ServiceWorkerRegistration,
      },
    };
    renderSettings(env);
    const button = await screen.findByRole("button", {
      name: "Turn on notifications on this browser",
    });
    expect(asked).toBe(0);
    await click(button);
    expect(asked).toBe(1);
    const list = await screen.findByRole("list", {
      name: "Notification subscriptions",
    });
    expect(within(list).getByText(/https:\/\/push.example.com/)).toBeTruthy();
    await click(
      within(list).getByRole("button", { name: /Turn off notifications/ }),
    );
    const dialog = await screen.findByRole("alertdialog");
    await click(within(dialog).getByRole("button", { name: "Turn off" }));
    expect(
      await screen.findByText("No browser gets notifications"),
    ).toBeTruthy();
  });

  test("names an unlabeled subscription without claiming it is this browser", async () => {
    const transport = createMockTransport({ agentStepMs: 5 });
    const registered = await createClient(
      NotificationService,
      transport,
    ).registerPushSubscription({
      endpoint: "https://push.example.com/send/elsewhere",
      p256dhKey: "AgA",
      authKey: "AQA",
      label: "",
    });
    const shortId = shortIdText(registered.subscription!.pushSubscriptionId);
    renderSettings(
      {
        hasPushManager: false,
        notification: undefined,
        serviceWorker: undefined,
      },
      transport,
    );
    const list = await screen.findByRole("list", {
      name: "Notification subscriptions",
    });
    expect(within(list).getByText("Browser")).toBeTruthy();
    await click(
      within(list).getByRole("button", {
        name: `Turn off notifications for Browser (${shortId})`,
      }),
    );
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByText(
        `Turn off notifications for Browser (${shortId})?`,
      ),
    ).toBeTruthy();
    expect(within(dialog).queryByText(/this browser/i)).toBeNull();
    await click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(within(list).getByText("Browser")).toBeTruthy();
  });

  test("distinguishes identically labeled subscriptions when turning one off", async () => {
    const ids = [
      "0193b000-0000-7000-8000-0000000000b1",
      "0193b000-0000-7000-8000-0000000000b2",
    ];
    const createdAt = create(TimestampSchema, { seconds: 1798535700n });
    const subscriptions = ids.map((pushSubscriptionId) =>
      create(PushSubscriptionSchema, {
        pushSubscriptionId,
        label: "Chrome on Linux",
        endpointOrigin: "https://push.example.com",
        createdAt,
      }),
    );
    const base = createMockTransport({ agentStepMs: 5 });
    const listTransport: Transport = {
      ...base,
      async unary(method, ...args) {
        if (method.name === "ListPushSubscriptions") {
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: create(ListPushSubscriptionsResponseSchema, {
              subscriptions,
            }),
          } as never;
        }
        if (method.name === "DeletePushSubscription") {
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: create(DeletePushSubscriptionResponseSchema, {}),
          } as never;
        }
        return base.unary(method, ...args);
      },
    };
    const { transport, calls } = recording(listTransport);
    renderSettings(
      {
        hasPushManager: false,
        notification: undefined,
        serviceWorker: undefined,
      },
      transport,
    );
    const list = await screen.findByRole("list", {
      name: "Notification subscriptions",
    });
    const rows = within(list).getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(rows[0]?.textContent).not.toBe(rows[1]?.textContent);
    expect(within(list).getByText(shortIdText(ids[0]!))).toBeTruthy();
    expect(within(list).getByText(shortIdText(ids[1]!))).toBeTruthy();
    const name = `Chrome on Linux (${shortIdText(ids[0]!)})`;
    await click(
      within(list).getByRole("button", {
        name: `Turn off notifications for ${name}`,
      }),
    );
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByText(`Turn off notifications for ${name}?`),
    ).toBeTruthy();
    expect(dialog.textContent).toContain("https://push.example.com");
    expect(within(dialog).getByText(/Added /)).toBeTruthy();
    await click(within(dialog).getByRole("button", { name: "Turn off" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    const deletes = calls.filter(
      (call) => call.method === "DeletePushSubscription",
    );
    expect(deletes).toHaveLength(1);
    expect(deletes[0]?.input).toMatchObject({
      pushSubscriptionId: ids[0],
    });
  });

  test("moves focus to a surviving browser action after turning off notifications", async () => {
    const ids = [
      "0193b000-0000-7000-8000-0000000000c1",
      "0193b000-0000-7000-8000-0000000000c2",
      "0193b000-0000-7000-8000-0000000000c3",
      "0193b000-0000-7000-8000-0000000000c4",
    ];
    const createdAt = [1798535700n, 1798622100n, 1798708500n, 1798794900n];
    const rows = [
      { label: "Chrome on Linux", at: createdAt[0]! },
      { label: "Chrome on Linux", at: createdAt[1]! },
      { label: "", at: createdAt[2]! },
      { label: "", at: createdAt[3]! },
    ].map(({ label, at }, index) =>
      create(PushSubscriptionSchema, {
        pushSubscriptionId: ids[index]!,
        label,
        endpointOrigin: "https://push.example.com",
        createdAt: create(TimestampSchema, { seconds: at }),
      }),
    );
    let subscriptions = rows;
    const base = createMockTransport({ agentStepMs: 5 });
    const listTransport: Transport = {
      ...base,
      async unary(method, ...args) {
        if (method.name === "ListPushSubscriptions") {
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: create(ListPushSubscriptionsResponseSchema, {
              subscriptions,
            }),
          } as never;
        }
        if (method.name === "DeletePushSubscription") {
          const input = args[3] as { pushSubscriptionId?: string };
          subscriptions = subscriptions.filter(
            (subscription) =>
              subscription.pushSubscriptionId !== input.pushSubscriptionId,
          );
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: create(DeletePushSubscriptionResponseSchema, {}),
          } as never;
        }
        return base.unary(method, ...args);
      },
    };
    renderSettings(
      {
        hasPushManager: true,
        notification: {
          permission: "granted",
          requestPermission: async () => "granted",
        },
        serviceWorker: {
          register: async () => {
            throw new Error("not called");
          },
        },
      },
      listTransport,
    );
    const list = await screen.findByRole("list", {
      name: "Notification subscriptions",
    });
    const buttons = within(list).getAllByRole("button", {
      name: /^Turn off notifications for /,
    });
    expect(buttons).toHaveLength(4);
    const second = buttons[1]!;
    const third = buttons[2]!;
    act(() => second.focus());
    await act(async () => {
      fireEvent.keyDown(second, { key: "Enter" });
      fireEvent.click(second);
    });
    await settle();
    const dialog = await screen.findByRole("alertdialog");
    // Escape returns focus to the row action that opened the prompt.
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await waitFor(() => expect(document.activeElement).toBe(second));

    // A successful keyboard confirmation removes the row; focus stays in the
    // notification section on the surviving adjacent action.
    await act(async () => {
      fireEvent.keyDown(second, { key: "Enter" });
      fireEvent.click(second);
    });
    await settle();
    const opened = await screen.findByRole("alertdialog");
    const confirm = within(opened).getByRole("button", { name: "Turn off" });
    act(() => confirm.focus());
    await act(async () => {
      fireEvent.keyDown(confirm, { key: "Enter" });
      fireEvent.click(confirm);
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(within(list).queryByText(shortIdText(ids[1]!))).toBeNull();
    await waitFor(() => expect(document.activeElement).toBe(third));
  });

  test("follows the selected registration and closes the removal prompt when it disappears", async () => {
    const id = "0193b000-0000-7000-8000-0000000000d1";
    const createdAt = create(TimestampSchema, { seconds: 1798535700n });
    const registration = (label: string) =>
      create(PushSubscriptionSchema, {
        pushSubscriptionId: id,
        label,
        endpointOrigin: "https://push.example.com",
        createdAt,
      });
    const shortId = shortIdText(id);
    let subscriptions = [registration("Chrome on Linux")];
    let deleteCalls = 0;
    const base = createMockTransport({ agentStepMs: 5 });
    const listTransport: Transport = {
      ...base,
      async unary(method, ...args) {
        if (method.name === "ListPushSubscriptions") {
          return {
            method,
            header: new Headers(),
            trailer: new Headers(),
            stream: false,
            service: method.parent,
            message: create(ListPushSubscriptionsResponseSchema, {
              subscriptions,
            }),
          } as never;
        }
        if (method.name === "DeletePushSubscription") {
          deleteCalls++;
          throw new ConnectError("subscription not found", Code.NotFound);
        }
        return base.unary(method, ...args);
      },
    };
    let now = 1_700_000_000_000;
    using _now = rs.spyOn(Date, "now").mockImplementation(() => now);
    renderSettings(
      {
        hasPushManager: false,
        notification: undefined,
        serviceWorker: undefined,
      },
      listTransport,
      createQueryClient(),
    );
    const list = await screen.findByRole("list", {
      name: "Notification subscriptions",
    });
    await click(
      within(list).getByRole("button", {
        name: `Turn off notifications for Chrome on Linux (${shortId})`,
      }),
    );
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByText(
        `Turn off notifications for Chrome on Linux (${shortId})?`,
      ),
    ).toBeTruthy();

    // A background refresh relabels the registration; the open prompt shows
    // the latest list entry.
    now += QUERY_STALE_TIME_MS + 1;
    subscriptions = [registration("Firefox on Linux")];
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() =>
      expect(
        within(screen.getByRole("alertdialog")).getByText(
          `Turn off notifications for Firefox on Linux (${shortId})?`,
        ),
      ).toBeTruthy(),
    );

    // A later refresh removes the registration; the prompt closes instead of
    // offering a deletion for the removed registration.
    now += QUERY_STALE_TIME_MS + 1;
    subscriptions = [];
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(
      await screen.findByText("No browser gets notifications"),
    ).toBeTruthy();
    expect(deleteCalls).toBe(0);
  });

  test("tells the user to retry from the page after dismissing the permission prompt", async () => {
    renderSettings({
      hasPushManager: true,
      notification: {
        permission: "default",
        requestPermission: async () => "default",
      },
      serviceWorker: {
        register: async () => {
          throw new Error("not called");
        },
      },
    });
    await click(
      await screen.findByRole("button", {
        name: "Turn on notifications on this browser",
      }),
    );
    expect(
      await screen.findByText(
        /permission was not granted.*try again from this page/i,
      ),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: "Turn on notifications on this browser",
      }),
    ).toBeTruthy();
    expect(screen.queryByText(/browser settings/i)).toBeNull();
  });

  test("explains denied permission with how to allow notifications", async () => {
    renderSettings({
      hasPushManager: true,
      notification: {
        permission: "default",
        requestPermission: async () => "denied",
      },
      serviceWorker: {
        register: async () => {
          throw new Error("not called");
        },
      },
    });
    await click(
      await screen.findByRole("button", {
        name: "Turn on notifications on this browser",
      }),
    );
    expect(
      await screen.findByText(
        /Notifications are blocked for this site\..*browser settings/i,
      ),
    ).toBeTruthy();
  });

  test("tells a blocked browser how to allow notifications", async () => {
    renderSettings({
      hasPushManager: true,
      notification: {
        permission: "denied",
        requestPermission: async () => "denied",
      },
      serviceWorker: {
        register: async () => {
          throw new ConnectError("x");
        },
      },
    });
    expect(
      await screen.findByText(/Notifications are blocked for this site/),
    ).toBeTruthy();
    expect(
      screen.queryByRole("button", {
        name: "Turn on notifications on this browser",
      }),
    ).toBeNull();
  });

  function watchedEnvironment(
    permission: NotificationPermission,
    requested: NotificationPermission = "granted",
  ) {
    const listeners = new Set<() => void>();
    const calls: string[] = [];
    const notification = {
      permission,
      requestPermission: async () => {
        calls.push("requestPermission");
        return requested;
      },
    };
    const env: PushEnvironment = {
      hasPushManager: true,
      notification,
      serviceWorker: {
        register: async () => {
          calls.push("register");
          throw new Error("not called");
        },
      },
      watchPermission: (onChange) => {
        listeners.add(onChange);
        return () => listeners.delete(onChange);
      },
    };
    const change = (next: NotificationPermission) => {
      notification.permission = next;
      act(() => {
        for (const listener of [...listeners]) listener();
      });
    };
    return { env, listeners, calls, change };
  }

  const turnOnName = "Turn on notifications on this browser";

  test("shows the opt-in button after the user allows a blocked site", async () => {
    const { env, calls, change } = watchedEnvironment("denied");
    renderSettings(env);
    expect(
      await screen.findByText(/Notifications are blocked for this site/),
    ).toBeTruthy();
    // Let the subscription list settle so that no other render can help.
    expect(
      await screen.findByText("No browser gets notifications"),
    ).toBeTruthy();
    change("default");
    expect(
      await screen.findByRole("button", { name: turnOnName }),
    ).toBeTruthy();
    expect(
      screen.queryByText(/Notifications are blocked for this site/),
    ).toBeNull();
    expect(calls).toEqual([]);
  });

  test("shows the blocked notice after the user blocks the site", async () => {
    const { env, calls, change } = watchedEnvironment("default");
    renderSettings(env);
    expect(
      await screen.findByRole("button", { name: turnOnName }),
    ).toBeTruthy();
    change("denied");
    expect(
      await screen.findByText(/Notifications are blocked for this site/),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: turnOnName })).toBeNull();
    expect(calls).toEqual([]);
  });

  test("replaces a dismissed opt-in warning when the user blocks the site", async () => {
    const { env, change } = watchedEnvironment("default", "default");
    renderSettings(env);
    await click(await screen.findByRole("button", { name: turnOnName }));
    expect(
      await screen.findByText(/Notifications were not turned on/),
    ).toBeTruthy();
    change("denied");
    expect(
      await screen.findByText(/Notifications are blocked for this site/),
    ).toBeTruthy();
    expect(screen.queryByText(/Notifications were not turned on/)).toBeNull();
    expect(screen.queryByRole("button", { name: turnOnName })).toBeNull();
  });

  test("clears a dismissed opt-in warning after the user allows the site", async () => {
    const { env, change } = watchedEnvironment("default", "default");
    renderSettings(env);
    await click(await screen.findByRole("button", { name: turnOnName }));
    expect(
      await screen.findByText(/Notifications were not turned on/),
    ).toBeTruthy();
    change("granted");
    await waitFor(() => {
      expect(screen.queryByText(/Notifications were not turned on/)).toBeNull();
    });
    expect(screen.getByRole("button", { name: turnOnName })).toBeTruthy();
  });

  test("stops watching the permission when the page closes", async () => {
    const { env, listeners } = watchedEnvironment("default");
    const view = renderSettings(env);
    await screen.findByRole("button", { name: turnOnName });
    expect(listeners.size).toBe(1);
    view.unmount();
    expect(listeners.size).toBe(0);
  });

  test("does not watch the permission in an unsupported browser", async () => {
    let watched = 0;
    renderSettings({
      hasPushManager: false,
      notification: undefined,
      serviceWorker: undefined,
      watchPermission: () => {
        watched++;
        return () => {};
      },
    });
    expect(
      await screen.findByText(/does not support notifications/),
    ).toBeTruthy();
    expect(watched).toBe(0);
  });
});

describe("transcript scrolling", () => {
  const chunks = (...values: string[]) =>
    buildTranscript(
      values.map((value, index) =>
        create(TranscriptEventSchema, {
          sequence: BigInt(index + 1),
          event: {
            case: "agentMessageChunk",
            value: { content: { block: { case: "text", value } } },
          },
        }),
      ),
    );

  test("follows a streamed message that grows, until the user scrolls away", () => {
    const scrolls: unknown[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (arg) {
      scrolls.push(arg);
    };
    try {
      const view = (values: string[]) => (
        <TranscriptView
          transcript={chunks(...values)}
          loaded
          loadError={undefined}
          onRetry={() => {}}
        />
      );
      const { rerender, container } = render(view(["Hi"]));
      expect(scrolls).toHaveLength(1);
      // The chunk merges into the same message: no new item, but new output.
      rerender(view(["Hi", " there"]));
      expect(scrolls).toHaveLength(2);
      // The user scrolls up: the end of the transcript is far below the window.
      const marker = container.querySelector(".chat")!.lastElementChild!;
      marker.getBoundingClientRect = () =>
        ({ top: window.innerHeight + 2000 }) as DOMRect;
      fireEvent.scroll(window);
      rerender(view(["Hi", " there", "!"]));
      expect(scrolls).toHaveLength(2);
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });
});

describe("transcript notice", () => {
  const exchanges = (count: number) =>
    buildTranscript(
      Array.from({ length: count }, (_, index) =>
        create(TranscriptEventSchema, {
          sequence: BigInt(index + 1),
          event: {
            case: "agentMessageChunk",
            value: {
              content: { block: { case: "text", value: `Reply ${index}` } },
            },
          },
        }),
      ),
    );

  test("scrolls a notice at the end of a long chat into view with the end marker", () => {
    const scrolls: Element[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function () {
      scrolls.push(this);
    };
    try {
      const { container } = render(
        <TranscriptView
          transcript={exchanges(64)}
          loaded
          loadError={undefined}
          onRetry={() => {}}
          notice={<p role="alert">Live updates stopped.</p>}
        />,
      );
      const chat = container.querySelector(".chat")!;
      const alert = within(chat as HTMLElement).getByRole("alert");
      // The notice sits between the last message and the end marker that the
      // view scrolls to, never above the first message.
      expect(chat.lastElementChild!.previousElementSibling).toBe(alert);
      expect(scrolls.at(-1)).toBe(chat.lastElementChild);
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });

  test("keeps the notice while the transcript loads or fails to load", () => {
    const notice = <p role="alert">Live updates stopped.</p>;
    const { rerender } = render(
      <TranscriptView
        transcript={exchanges(0)}
        loaded={false}
        loadError={undefined}
        onRetry={() => {}}
        notice={notice}
      />,
    );
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    rerender(
      <TranscriptView
        transcript={exchanges(0)}
        loaded={false}
        loadError={new ConnectError("down", Code.Unavailable)}
        onRetry={() => {}}
        notice={notice}
      />,
    );
    expect(screen.getAllByRole("alert").length).toBe(2);
  });
});

describe("tool call resource links", () => {
  const LONG_NAME = "r".repeat(300);

  function renderLinks(links: { uri: string; title: string }[]) {
    const transcript = buildTranscript([
      create(TranscriptEventSchema, {
        sequence: 1n,
        event: {
          case: "toolCall",
          value: {
            toolCallId: "tool-links",
            title: "Fetch resources",
            content: links.map((link) => ({
              content: {
                case: "block" as const,
                value: {
                  block: {
                    case: "resourceLink" as const,
                    value: { name: "ignored", ...link },
                  },
                },
              },
            })),
          },
        },
      }),
    ]);
    return render(
      <TranscriptView
        transcript={transcript}
        loaded
        loadError={undefined}
        onRetry={() => {}}
      />,
    );
  }

  test("renders long and short titles for linked and unsafe URIs in full", () => {
    const { container } = renderLinks([
      { uri: "https://example.com/long", title: LONG_NAME },
      { uri: "javascript:alert(1)", title: LONG_NAME },
      { uri: "https://example.com/short", title: "Short" },
      { uri: "javascript:alert(2)", title: "Short code" },
    ]);
    fireEvent.click(screen.getByRole("button", { name: "Input and output" }));
    const blocks = Array.from(container.querySelectorAll(".resource-link"));
    expect(blocks.map((block) => block.textContent)).toEqual([
      LONG_NAME,
      LONG_NAME,
      "Short",
      "Short code",
    ]);
    const link = blocks[0]!.querySelector("a")!;
    expect(link.getAttribute("href")).toBe("https://example.com/long");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toBe("noopener noreferrer");
    expect(blocks[1]!.querySelector("a")).toBeNull();
    expect(blocks[1]!.querySelector("code")?.textContent).toBe(LONG_NAME);
  });
});

describe("page visibility subscription", () => {
  let state = "visible";
  const original = Object.getOwnPropertyDescriptor(document, "visibilityState");

  function setVisibility(next: string) {
    state = next;
    document.dispatchEvent(new Event("visibilitychange"));
  }

  beforeEach(() => {
    state = "visible";
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      get: () => state,
    });
    return () => {
      cleanup();
      if (original) {
        Object.defineProperty(document, "visibilityState", original);
      } else {
        delete (document as { visibilityState?: string }).visibilityState;
      }
    };
  });

  /** Changes visibility in a layout effect, which runs before subscribing. */
  function Probe({ during }: { during?: string }) {
    const visible = usePageVisible();
    useLayoutEffect(() => {
      if (during) {
        setVisibility(during);
      }
    }, [during]);
    return <p data-testid="visible">{String(visible)}</p>;
  }

  test("settles hidden when the page hides before the subscription", async () => {
    render(<Probe during="hidden" />);
    await settle();
    expect(screen.getByTestId("visible").textContent).toBe("false");
  });

  test("settles visible when the page shows before the subscription", async () => {
    state = "hidden";
    render(<Probe during="visible" />);
    await settle();
    expect(screen.getByTestId("visible").textContent).toBe("true");
  });

  test("follows later changes and unsubscribes on unmount", async () => {
    const { unmount } = render(<Probe />);
    expect(screen.getByTestId("visible").textContent).toBe("true");
    await act(async () => setVisibility("hidden"));
    expect(screen.getByTestId("visible").textContent).toBe("false");
    await act(async () => setVisibility("visible"));
    expect(screen.getByTestId("visible").textContent).toBe("true");

    const removed = rs.spyOn(document, "removeEventListener");
    unmount();
    expect(removed).toHaveBeenCalledWith(
      "visibilitychange",
      expect.any(Function),
    );
    removed.mockRestore();
  });
});

describe("notification click routing in the router", () => {
  const SETTINGS = `/orgs/${ACME}/settings`;
  const CHAT = `/orgs/${ACME}/sessions/s1`;
  let container: EventTarget;
  let original: PropertyDescriptor | undefined;

  beforeEach(() => {
    original = Object.getOwnPropertyDescriptor(navigator, "serviceWorker");
    container = new EventTarget();
    Object.defineProperty(navigator, "serviceWorker", {
      configurable: true,
      value: container,
    });
  });

  afterEach(() => {
    if (original) {
      Object.defineProperty(navigator, "serviceWorker", original);
    } else {
      Reflect.deleteProperty(navigator, "serviceWorker");
    }
  });

  function Probe() {
    const { route } = useRouter();
    return <p data-testid="route">{route.id}</p>;
  }

  /** Delivers an open-chat message and returns the worker's end of the port. */
  function deliver(url: string) {
    const channel = new MessageChannel();
    const events: unknown[] = [];
    channel.port1.onmessage = (event) => events.push(event.data);
    const event = new MessageEvent("message", {
      data: { type: "open-chat", url },
      ports: [channel.port2],
    });
    act(() => {
      container.dispatchEvent(event);
    });
    return { port: channel.port1, events };
  }

  const tick = () =>
    act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20));
    });

  test("answers ready without navigating and navigates only on commit", async () => {
    window.history.replaceState(null, "", SETTINGS);
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port, events } = deliver(CHAT);
    await tick();
    expect(events).toEqual([{ ready: true, protocol: 2 }]);
    expect(window.location.pathname).toBe(SETTINGS);
    expect(window.history.length).toBe(before);
    port.postMessage({ commit: true, protocol: 2 });
    await tick();
    // A claim does not navigate: only `go` does.
    expect(events).toEqual([{ ready: true, protocol: 2 }, { claimed: true }]);
    expect(window.location.pathname).toBe(SETTINGS);
    expect(window.history.length).toBe(before);
    port.postMessage({ go: true });
    await tick();
    expect(window.location.pathname).toBe(CHAT);
    expect(window.history.length).toBe(before + 1);
    // The tab confirms the navigation so the worker releases the channel.
    expect(events).toEqual([
      { ready: true, protocol: 2 },
      { claimed: true },
      { committed: true },
    ]);
  });

  test("a tab that claimed but never receives go keeps its route and history", async () => {
    window.history.replaceState(null, "", SETTINGS);
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port, events } = deliver(CHAT);
    await tick();
    port.postMessage({ commit: true, protocol: 2 });
    await tick();
    // The worker gave up on this claim and closed the channel.
    port.close();
    await tick();
    expect(events).toEqual([{ ready: true, protocol: 2 }, { claimed: true }]);
    expect(window.location.pathname).toBe(SETTINGS);
    expect(window.history.length).toBe(before);
  });

  test("a tab on the sign-in callback declines and keeps its route and history", async () => {
    window.history.replaceState(null, "", "/callback?code=abc&state=xyz");
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port, events } = deliver(CHAT);
    await tick();
    expect(events).toEqual([{ ready: false }]);
    // A late commit or go must not navigate the callback tab either.
    port.postMessage({ commit: true, protocol: 2 });
    port.postMessage({ go: true });
    await tick();
    expect(window.location.pathname).toBe("/callback");
    expect(window.location.search).toBe("?code=abc&state=xyz");
    expect(window.history.length).toBe(before);
    expect(screen.getByTestId("route").textContent).toBe("SIGN_IN_CALLBACK");
  });

  test("a stale tab whose port the worker closed keeps its route and history", async () => {
    window.history.replaceState(null, "", SETTINGS);
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port } = deliver(CHAT);
    // The worker timed out or chose another destination and closed its port.
    port.close();
    await tick();
    expect(window.location.pathname).toBe(SETTINGS);
    expect(window.history.length).toBe(before);
    expect(screen.getByTestId("route").textContent).toBe("SETTINGS_USER");
  });

  test("a committed tab that already shows the chat adds no history entry", async () => {
    window.history.replaceState(null, "", CHAT);
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port, events } = deliver(CHAT);
    await tick();
    port.postMessage({ commit: true, protocol: 2 });
    await tick();
    port.postMessage({ go: true });
    await tick();
    expect(window.location.pathname).toBe(CHAT);
    expect(window.history.length).toBe(before);
    expect(events).toEqual([
      { ready: true, protocol: 2 },
      { claimed: true },
      { committed: true },
    ]);
  });

  test("a commit without a protocol cannot navigate the tab", async () => {
    window.history.replaceState(null, "", SETTINGS);
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port, events } = deliver(CHAT);
    await tick();
    expect(window.location.pathname).toBe(SETTINGS);
    port.postMessage({ commit: true });
    port.postMessage({ go: true });
    await tick();
    expect(window.location.pathname).toBe(SETTINGS);
    expect(window.history.length).toBe(before);
    expect(events).toEqual([{ ready: true, protocol: 2 }]);
  });

  // The console embed mounts the router, so the tab shows `/orgs/{slug}/sandcrew/…`
  // while the worker still sends `/orgs/{org}/…`.
  describe("in a mounted console", () => {
    const mount = { organizationPath: "/orgs/acme", organizationId: ACME };
    const MOUNTED_CHAT = "/orgs/acme/sandcrew/sessions/s1";

    afterEach(() => {
      rs.restoreAllMocks();
    });

    function renderAt(path: string) {
      window.history.replaceState(null, "", path);
      render(
        <RouterProvider mount={mount}>
          <Probe />
        </RouterProvider>,
      );
      return {
        before: window.history.length,
        push: rs.spyOn(window.history, "pushState"),
      };
    }

    test.each([
      {
        name: "claim and go",
        messages: [{ commit: true, protocol: 2 }, { go: true }],
        answers: [{ claimed: true }, { committed: true }],
      },
      {
        name: "a commit without a protocol",
        messages: [{ commit: true }],
        answers: [],
      },
    ])(
      "a tab that already shows the chat adds no history entry after $name",
      async ({ messages, answers }) => {
        const { before, push } = renderAt(MOUNTED_CHAT);
        const { port, events } = deliver(CHAT);
        await tick();
        for (const message of messages) {
          port.postMessage(message);
          await tick();
        }
        expect(push).not.toHaveBeenCalled();
        expect(window.location.pathname).toBe(MOUNTED_CHAT);
        expect(window.history.length).toBe(before);
        expect(events).toEqual([{ ready: true, protocol: 2 }, ...answers]);
      },
    );

    test("a tab that shows another chat adds one history entry after go", async () => {
      const { before, push } = renderAt(MOUNTED_CHAT);
      const { port, events } = deliver(`/orgs/${ACME}/sessions/s2`);
      await tick();
      port.postMessage({ commit: true, protocol: 2 });
      await tick();
      // A claim does not navigate: only `go` does.
      expect(push).not.toHaveBeenCalled();
      expect(window.location.pathname).toBe(MOUNTED_CHAT);
      port.postMessage({ go: true });
      await tick();
      expect(push).toHaveBeenCalledTimes(1);
      expect(window.location.pathname).toBe("/orgs/acme/sandcrew/sessions/s2");
      expect(window.history.length).toBe(before + 1);
      expect(events).toEqual([
        { ready: true, protocol: 2 },
        { claimed: true },
        { committed: true },
      ]);
    });

    test.each([
      {
        name: "a target outside the organization's sessions",
        path: MOUNTED_CHAT,
        target: `/orgs/${ACME}/`,
      },
      {
        name: "a click on the sign-in callback",
        path: "/callback?code=abc&state=xyz",
        target: CHAT,
      },
    ])("declines $name", async ({ path, target }) => {
      const { before, push } = renderAt(path);
      const { port, events } = deliver(target);
      await tick();
      port.postMessage({ commit: true, protocol: 2 });
      port.postMessage({ go: true });
      await tick();
      expect(events).toEqual([{ ready: false }]);
      expect(push).not.toHaveBeenCalled();
      expect(window.location.pathname + window.location.search).toBe(path);
      expect(window.history.length).toBe(before);
    });
  });
});
