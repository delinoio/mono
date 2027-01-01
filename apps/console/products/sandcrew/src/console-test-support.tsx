// SPDX-License-Identifier: Apache-2.0
import { type Transport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { Role } from "@delino/sandcrew-protos/v1/common_pb";
import {
  OrganizationSchema,
  type Organization,
} from "@delino/sandcrew-protos/v1/organization_pb";
import { type Session } from "@delino/sandcrew-protos/v1/session_pb";
import { create } from "@bufbuild/protobuf";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { Console, OrgPage } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { OrgContextProvider, OrgShell } from "./components/shell.tsx";
import { ChatSubmissionProvider } from "./chat-submission.tsx";
import { AuthMode } from "./config.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_USER,
  type MockTransportOptions,
} from "./mock/mock-api.ts";
import { NewSessionDraftProvider } from "./new-session-draft.tsx";
import { type Mount, RouterProvider, useRouter } from "./router.tsx";
import { QueryClientTracker } from "./testing/query-client-teardown.ts";

export const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

export const ACME = MOCK_IDS.acme;

export function auth(signedIn = true): Auth {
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

export const queryClients = new QueryClientTracker();

export function testQueryClient() {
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
export function isDisabled(element: Element): boolean {
  return (
    (element as HTMLInputElement).disabled ||
    element.closest("fieldset[disabled]") !== null
  );
}

/** Holds a scripted response until the test releases it. */
export function holdResponse() {
  let resolve!: () => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<void>((finish, fail) => {
    resolve = finish;
    reject = fail;
  });
  return { promise, resolve, reject };
}

/** Records the RPC names that a transport received. */
export function recording(transport: Transport) {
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

export const INCOMPLETE_REPLY_MESSAGE =
  "The service did not return the new session. Check the session list, then try again.";

/**
 * A transport whose reply to one method carries the given session (`undefined`
 * omits it), the way an incomplete reply of the service does.
 */
export function withReplySession(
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

export function renderConsole(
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
export function renderMountedPages(
  path: string,
  mount: Mount,
  transport: Transport,
) {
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
            <ChatSubmissionProvider>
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
            </ChatSubmissionProvider>
          </NewSessionDraftProvider>
        </QueryClientProvider>
      </TransportProvider>
    </AuthContextProvider>,
  );
}

/**
 * Renders organization pages under the real mounted shell, as the embed does.
 */
export function renderMountedOrganization(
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
            <ChatSubmissionProvider>
              <RouterProvider mount={mount}>
                <OrgShell organizationId={mount.organizationId}>
                  <Page />
                </OrgShell>
              </RouterProvider>
            </ChatSubmissionProvider>
          </NewSessionDraftProvider>
        </QueryClientProvider>
      </TransportProvider>
    </AuthContextProvider>,
  );
}

export async function settle(ms = 40) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

export async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

export async function type(element: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

export async function choose(combobox: HTMLElement, option: string) {
  await click(combobox);
  await click(await screen.findByRole("option", { name: option }));
}

/** Everything that the console keeps in browser storage. */
export function storedText(): string {
  return JSON.stringify({ ...window.sessionStorage, ...window.localStorage });
}

export function beforeEach() {
  window.sessionStorage.clear();
  window.localStorage.clear();
}

export async function afterEach() {
  // Unmount first, so that no observer starts a fetch or a GC timer again.
  cleanup();
  await queryClients.dispose();
}

/** A ListOrganizations response with the given rows and continuation token. */
export function organizationsPage(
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
