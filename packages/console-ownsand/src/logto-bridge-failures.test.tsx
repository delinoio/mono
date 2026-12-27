// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  ListOrganizationsResponseSchema,
  OrganizationSchema,
  OrganizationService,
} from "@delino/ownsand-protos/v1/organization_pb";
import { LogtoProvider } from "@logto/react";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type { QueryClient } from "@tanstack/react-query";
import { Console } from "./App.tsx";
import { createQueryClient } from "./api.ts";
import { LogtoBridge } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { FakeLogtoClient } from "./logto-client.fixture.ts";
import { QueryClientTracker } from "./query-client-teardown.ts";

const ORIGIN = "https://api.test";
const originalFetch = globalThis.fetch;
// Every client of a test, including those that the fixtures create inline.
const queryClients = new QueryClientTracker();
// The clients of the running test, kept after disposal to verify it.
let usedClients: QueryClient[] = [];

const config = {
  apiOrigin: ORIGIN,
  authMode: AuthMode.Logto,
  logto: { endpoint: "https://logto.test", appId: "app", scopes: [] },
};

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  window.history.replaceState(null, "", "/");
});

afterEach(async () => {
  cleanup();
  globalThis.fetch = originalFetch;
  // Dispose of the clients after the unmount, so that no observer starts a new
  // fetch. This drops their caches and pending garbage-collection timers
  // instead of keeping them for the rest of the worker.
  const clients = usedClients;
  usedClients = [];
  await queryClients.dispose();
  for (const client of clients) {
    expect(client.getQueryCache().getAll()).toHaveLength(0);
    expect(client.getMutationCache().getAll()).toHaveLength(0);
  }
});

/** Serves `ListOrganizations` with one organization and fails anything else. */
function serveOrganizations() {
  const requests: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = input instanceof Request ? input.url : String(input);
    requests.push(url);
    if (!url.endsWith(".OrganizationService/ListOrganizations")) {
      throw new Error(`unexpected request ${url}`);
    }
    const body = toBinary(
      ListOrganizationsResponseSchema,
      create(ListOrganizationsResponseSchema, {
        organizations: [
          create(OrganizationSchema, {
            organizationId: "0190a000-0000-7000-8000-000000000001",
            name: "Acme Robotics",
          }),
        ],
      }),
    );
    return new Response(body as BodyInit, {
      status: 200,
      headers: { "content-type": "application/proto" },
    });
  }) as typeof fetch;
  return requests;
}

/**
 * A query client like the console's, without the retry delay. The `afterEach`
 * hook disposes of it.
 */
function testQueryClient(): QueryClient {
  const client = createQueryClient();
  client.setDefaultOptions({
    ...client.getDefaultOptions(),
    queries: { ...client.getDefaultOptions().queries, retryDelay: 0 },
  });
  usedClients.push(client);
  return queryClients.track(client);
}

/** The error of the organization list query, as the console's cache holds it. */
function listError(client: QueryClient): unknown {
  const [query] = client.getQueryCache().findAll({
    queryKey: createConnectQueryKey({
      schema: OrganizationService.method.listOrganizations,
      cardinality: "infinite",
    }),
  });
  return query?.state.error;
}

/** The error name and code of an SDK refresh that failed in a transient way. */
function sdkRequestError(code: string): Error {
  return Object.assign(new Error("synthetic"), {
    name: "LogtoRequestError",
    code,
  });
}

describe("token acquisition failures under the console", () => {
  /** What the next access token request of the fixture does. */
  let tokenOutcome: () => string;
  let tokenRequests: number;

  class TokenClient extends FakeLogtoClient {
    override getAccessToken = async () => {
      tokenRequests += 1;
      return tokenOutcome();
    };
  }

  function renderConsole(client: QueryClient) {
    render(
      <LogtoProvider
        config={{ endpoint: "https://logto.test", appId: "app" }}
        LogtoClientClass={TokenClient as never}
      >
        <LogtoBridge>
          <Console config={config} queryClient={client} />
        </LogtoBridge>
      </LogtoProvider>,
    );
  }

  beforeEach(() => {
    tokenRequests = 0;
    tokenOutcome = () => "token";
  });

  test("a transient refresh failure keeps the loaded data and is retryable", async () => {
    serveOrganizations();
    const client = testQueryClient();
    renderConsole(client);
    expect(await screen.findByText("Acme Robotics")).toBeTruthy();

    // The provider still reports the user as signed in; the refresh fails.
    tokenOutcome = () => {
      throw new TypeError("fetch failed");
    };
    tokenRequests = 0;
    await act(async () => {
      await client.refetchQueries({
        queryKey: createConnectQueryKey({
          schema: OrganizationService.method.listOrganizations,
          cardinality: "infinite",
        }),
      });
    });
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
    const error = listError(client);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.Unavailable);
    // The query retry policy applied: the request and its two retries.
    expect(tokenRequests).toBe(3);
    // The loaded content stays and no sign-in is offered.
    expect(screen.getByText("Acme Robotics")).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Sign in with Delino" }),
    ).toBeNull();

    tokenOutcome = () => "token";
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => {
      expect(screen.queryByText(/The last refresh failed/)).toBeNull();
    });
    expect(screen.getByText("Acme Robotics")).toBeTruthy();
  });

  test("a server error of the token endpoint is transient too", async () => {
    serveOrganizations();
    tokenOutcome = () => {
      throw sdkRequestError("http_error_503");
    };
    const client = testQueryClient();
    renderConsole(client);
    // No data was loaded, so the page offers a retry, not a sign-in.
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(screen.getByText(/OwnSand is not available right now/)).toBeTruthy();
    expect((listError(client) as ConnectError).code).toBe(Code.Unavailable);
    expect(
      screen.queryByRole("button", { name: "Sign in with Delino" }),
    ).toBeNull();
    tokenOutcome = () => "token";
    fireEvent.click(retry);
    expect(await screen.findByText("Acme Robotics")).toBeTruthy();
  });

  test("an ended session still reports unauthenticated and offers sign-in", async () => {
    serveOrganizations();
    // `@logto/client` rejects with a `LogtoClientError` when there is no
    // refresh token left, and the provider rejects `invalid_grant`.
    const ended: Array<() => never> = [
      () => {
        throw Object.assign(new Error("no refresh token"), {
          name: "LogtoClientError",
          code: "get_access_token_by_refresh_token_failed",
        });
      },
      () => {
        throw sdkRequestError("oidc.invalid_grant");
      },
    ];
    for (const end of ended) {
      cleanup();
      tokenRequests = 0;
      tokenOutcome = end;
      const client = testQueryClient();
      renderConsole(client);
      expect(
        await screen.findByRole("button", { name: "Sign in with Delino" }),
      ).toBeTruthy();
      expect((listError(client) as ConnectError).code).toBe(
        Code.Unauthenticated,
      );
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      // Unauthenticated is not retried.
      expect(tokenRequests).toBe(1);
    }
  });
});

describe("shared sign-out failure under the console", () => {
  let signOutCalls: Array<string | undefined>;
  let discoveryFails: boolean;
  let signedIn: boolean;

  /** Like `@logto/client`: tokens are cleared before the discovery request. */
  class DiscoveryClient extends FakeLogtoClient {
    override isAuthenticated = async () => signedIn;
    override signOut = async (postLogoutRedirectUri?: string) => {
      signOutCalls.push(postLogoutRedirectUri);
      signedIn = false;
      if (discoveryFails) {
        throw new TypeError("discovery failed");
      }
    };
  }

  function renderConsole() {
    serveOrganizations();
    render(
      <LogtoProvider
        config={{ endpoint: "https://logto.test", appId: "app" }}
        LogtoClientClass={DiscoveryClient as never}
      >
        <LogtoBridge>
          <Console config={config} queryClient={testQueryClient()} />
        </LogtoBridge>
      </LogtoProvider>,
    );
  }

  beforeEach(() => {
    signOutCalls = [];
    discoveryFails = false;
    signedIn = true;
  });

  test("shows the failure and a retry on the sign-in screen, and a retry starts the redirect", async () => {
    discoveryFails = true;
    renderConsole();
    expect(await screen.findByText("Acme Robotics")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Sign out" }));

    // The local session is gone, so the signed-out screen shows the failure.
    const alert = await screen.findByText(/Shared sign-out did not start/);
    expect(alert.closest('[role="alert"]')).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Sign in with Delino" }),
    ).toBeTruthy();
    expect(signOutCalls).toEqual([window.location.origin]);

    discoveryFails = false;
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Retry sign-out" }));
    });
    // The retry went to the shared redirect with the console origin.
    expect(signOutCalls).toEqual([
      window.location.origin,
      window.location.origin,
    ]);
    await waitFor(() => {
      expect(screen.queryByText(/Shared sign-out did not start/)).toBeNull();
    });
    expect(screen.queryByRole("button", { name: "Retry sign-out" })).toBeNull();
  });

  test("a failed retry keeps the failure notice", async () => {
    discoveryFails = true;
    renderConsole();
    expect(await screen.findByText("Acme Robotics")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
    await screen.findByText(/Shared sign-out did not start/);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Retry sign-out" }));
    });
    expect(signOutCalls.length).toBe(2);
    expect(screen.getByText(/Shared sign-out did not start/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Retry sign-out" })).toBeTruthy();
  });

  test("a normal sign-out returns to the console origin without a notice", async () => {
    renderConsole();
    expect(await screen.findByText("Acme Robotics")).toBeTruthy();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
    });
    expect(signOutCalls).toEqual([window.location.origin]);
    expect(screen.queryByText(/Shared sign-out did not start/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Retry sign-out" })).toBeNull();
  });
});
