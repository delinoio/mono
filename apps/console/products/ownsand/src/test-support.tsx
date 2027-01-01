// SPDX-License-Identifier: Apache-2.0
// Shared helpers for the console tests that live outside `console.test.tsx`.
// Importing this module registers an after-test hook that tears down what the
// helpers below started; see `teardownFixtures`.
import { afterEach } from "@rstest/core";
import { act, cleanup, render } from "@testing-library/react";
import type { ReactNode } from "react";
import type { DescMethodUnary } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { QueryClient } from "@tanstack/react-query";
import { toast } from "delino-ui/toast";
import { Console } from "./App.tsx";
import { createQueryClient } from "./api.ts";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode, type ConsoleConfig } from "./config.ts";
import { createMockTransport, MOCK_USER } from "./mock/mock-api.ts";
import { QueryClientTracker } from "./query-client-teardown.ts";
import type { Mount } from "./router.tsx";

/**
 * Testing Library's timeout when a query or wait has no timeout option, as
 * `testing/setup.ts` configures it.
 */
export const DEFAULT_WAIT_MS = 10_000;

/** Add this allowance for setup and actions to the longest sequence of waits. */
export const TEST_SETUP_MS = 5_000;

export const testConfig: ConsoleConfig = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

const queryClients = new QueryClientTracker();
const releases: Array<() => void> = [];

/**
 * Disposes of the client after the test. `renderConsole` does this for the
 * clients it receives; call it for a client that a test creates before the
 * first render, so that a failure in between still disposes of it.
 */
export function trackQueryClient(client: QueryClient): QueryClient {
  return queryClients.track(client);
}

/**
 * Registers how to release one thing that a fixture holds: a mock gate, a
 * captured write or a query observer. Register it before the first step that
 * can fail. The releases run after the test, newest first, whether it passed
 * or failed, so a test that passes still decides when its stale reads and
 * writes settle.
 */
export function onFixtureTeardown(release: () => void): void {
  releases.push(release);
}

/**
 * Unmounts the console, releases what the fixtures hold and disposes of every
 * query client that the test used. The after-test hook below runs it; call it
 * in a test only to check the teardown itself. A test that unmounts and
 * renders again keeps its client, because nothing is disposed before the end.
 */
export async function teardownFixtures(): Promise<void> {
  if (releases.length === 0 && queryClients.size === 0) return;
  // Unmount first, so that no observer starts a new fetch or schedules a
  // timer again. This repeats harmlessly the cleanup of a caller's hook, which
  // may run before or after this one.
  cleanup();
  try {
    if (releases.length > 0) {
      // Let the released requests finish before the caches are dropped.
      await act(async () => {
        for (const release of releases.splice(0).reverse()) release();
        await new Promise((resolve) => setTimeout(resolve, 0));
      });
      // A released write can report its failure in the toaster, which is
      // module state outside the rendered tree.
      toast.dismiss();
    }
  } finally {
    await queryClients.dispose();
  }
}

afterEach(teardownFixtures);

/** Renders the console at `path` for the signed-in mock user. */
export function renderConsole(
  path: string,
  options: {
    transport?: Transport;
    queryClient?: QueryClient;
    /** The signed-in user; the mock user by default. */
    userId?: string;
    /** Embedded console mount context, when testing embedded mode. */
    mount?: Mount;
    /** Wraps the console, for example in a language provider. */
    wrap?: (console: ReactNode) => ReactNode;
  } = {},
) {
  window.history.replaceState(null, "", path);
  const auth: Auth = {
    isLoading: false,
    isAuthenticated: true,
    userId: options.userId ?? MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  const queryClient = trackQueryClient(
    options.queryClient ??
      new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      }),
  );
  const content = (
    <AuthContextProvider value={auth}>
      <Console
        config={testConfig}
        transport={options.transport ?? createMockTransport()}
        mount={options.mount}
        queryClient={queryClient}
      />
    </AuthContextProvider>
  );
  render(options.wrap ? options.wrap(content) : content);
  return { queryClient };
}

/**
 * Matches the English accessible name of the billing usage table for any UTC
 * month. The name follows the month of the shown response, so a name that a
 * test computes from the host clock is wrong after a month boundary.
 */
export const USAGE_TABLE_NAME = /^Usage in [A-Z][a-z]+ \d{4} \(UTC\)$/;

/** Lets pending promises and timers run inside `act`. */
export async function settle(ms = 30) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

/** A request that a test holds until it decides how the request ends. */
export interface HeldCall {
  /** The request message. */
  input: unknown;
  /** Lets the request succeed, or fails it when `error` is set. */
  settle(error?: Error): void;
  /** Whether the test or the teardown has settled the request. */
  settled: boolean;
}

/** A held transport with its recorded requests and teardown release. */
export interface HeldTransport {
  transport: Transport;
  calls: Record<string, HeldCall[]>;
  seen: Record<string, number>;
  releaseAll: () => void;
}

/**
 * A transport that holds every request of the named methods that
 * `shouldHold` accepts, until the test settles it. Held requests are
 * recorded per method in `calls`; `seen` counts every request, held or not.
 * `releaseAll` fails every held request and every later one that would be
 * held, so that no request waits after the test.
 */
export function holdingTransport(
  methods: string[],
  shouldHold: (method: string) => boolean = () => true,
  mock: Transport = createMockTransport(),
): HeldTransport {
  const calls: Record<string, HeldCall[]> = {};
  const seen: Record<string, number> = {};
  let released: ConnectError | undefined;
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      const name = method.name;
      seen[name] = (seen[name] ?? 0) + 1;
      if (methods.includes(name)) {
        if (shouldHold(name)) {
          if (released !== undefined) throw released;
          const held = (calls[name] ??= []);
          const error = await new Promise<Error | undefined>((resolve) => {
            const call: HeldCall = {
              input: rest[3],
              settled: false,
              settle(failure) {
                call.settled = true;
                resolve(failure);
              },
            };
            held.push(call);
          });
          if (error !== undefined) throw error;
        }
      }
      return mock.unary(method, ...rest);
    },
  };
  const releaseAll = () => {
    released = new ConnectError("the test ended", Code.Canceled);
    for (const held of Object.values(calls)) {
      for (const call of held) {
        if (!call.settled) call.settle(released);
      }
    }
  };
  return { transport, calls, seen, releaseAll };
}

/** Refetches one list from the first page with the console's retry policy. */
export function fullListRefresh(
  method: DescMethodUnary,
  mock: Transport = createMockTransport(),
) {
  let failure: Code | undefined;
  const failedTokens: string[] = [];
  const seen: Record<string, number> = {};
  const transport: Transport = {
    ...mock,
    async unary(rpc, ...rest) {
      seen[rpc.name] = (seen[rpc.name] ?? 0) + 1;
      if (rpc.name === method.name && failure !== undefined) {
        failedTokens.push((rest[3] as { pageToken: string }).pageToken);
        throw new ConnectError("the refresh failed", failure);
      }
      return mock.unary(rpc, ...rest);
    },
  };
  const queryClient = createQueryClient();
  const defaults = queryClient.getDefaultOptions();
  queryClient.setDefaultOptions({
    ...defaults,
    queries: { ...defaults.queries, retryDelay: 0 },
  });
  const queryKey = createConnectQueryKey({
    schema: method,
    cardinality: "infinite",
  });
  const refetch = async (code?: Code) => {
    failure = code;
    await act(() => queryClient.refetchQueries({ queryKey }));
  };
  return { transport, queryClient, refetch, failedTokens, seen };
}
