// SPDX-License-Identifier: Apache-2.0
import { expect } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  waitFor,
} from "@testing-library/react";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { type ListMembersResponse } from "@delino/sandrun-protos/v1/member_pb";
import { type GetOrganizationResponse } from "@delino/sandrun-protos/v1/organization_pb";
import { type InfiniteData, QueryClient } from "@tanstack/react-query";
import { editProfile } from "../e2e/work-dialog-permission-fixture.ts";
import { Console } from "./App.tsx";
import type { InitialLanguage } from "delino-i18n/react";
import { I18nProvider, useI18n } from "./i18n.ts";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import {
  createMockTransport,
  MOCK_USER,
  type MockTransportOptions,
} from "./mock/mock-api.ts";

/**
 * The query clients that the current test created. React Query keeps an
 * unused query or mutation for its `gcTime` (5 minutes by default) behind a
 * pending timer. The timer keeps the entry, its cached responses and, through
 * the query and mutation functions, the transport and its mock state
 * reachable after the render unmounts. This file runs in less time than that,
 * so without `clearQueryClients` the worker heap keeps every client of every
 * test and runs out of memory.
 */
export const queryClients = new Set<QueryClient>();

export function trackQueryClient(queryClient: QueryClient): QueryClient {
  queryClients.add(queryClient);
  return queryClient;
}

export async function clearQueryClients() {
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

export const CANCEL = /^Cancel request /;

export const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

export type I18nState = ReturnType<typeof useI18n>;

/** Reports the latest i18n state to a test. */
export function I18nProbe({
  onState,
}: {
  onState: (state: I18nState) => void;
}) {
  onState(useI18n());
  return null;
}

export function renderConsole(
  path: string,
  options: {
    signedIn?: boolean;
    mount?: { organizationPath: string; organizationId: string };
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
        mount={options.mount}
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

/**
 * Keeps a dialog mounted after it closes, as a browser does while the exit
 * animation runs. React ignores a click on a button that it already removed, so
 * a test needs this to click a button of a dismissed dialog and reach its
 * handler. Call it while the dialog is open, and call the returned function to
 * end the animation, which removes the dialog.
 */
export function holdDialogExit(dialog: HTMLElement) {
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
export async function waitForDialogExit(dialog: HTMLElement) {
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
export const UNMOUNTED_ON_DISMISSAL: ReadonlySet<string> = new Set([
  "Create a runner profile",
  editProfile.title,
  "Change the runner group for acme-robotics",
]);

export async function type(element: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

export async function refetch(queryClient: QueryClient) {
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
export type RosterChange =
  "terminal error" | "absent target" | "owner target" | "no data";

export async function confirmAfterRosterChange(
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
export async function confirmAfterCallerRoleChange(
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

export function failingTransport(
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

export function gatedTransport(
  methodName: string,
  mock = createMockTransport(),
) {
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
export function expectOptionNames(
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

export function storedText(): string {
  return JSON.stringify({ ...window.sessionStorage, ...window.localStorage });
}

export function beforeEach() {
  window.sessionStorage.clear();
  window.localStorage.clear();
}

export async function afterEach() {
  cleanup();
  await clearQueryClients();
}
