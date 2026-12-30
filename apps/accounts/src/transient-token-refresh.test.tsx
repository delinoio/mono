// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  BillingAccountRole,
  BillingAccountSchema,
  BillingAccountService,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { MutationObserver, QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { TokenRefreshError } from "delino-auth";
import { createApiTransport, createQueryClient } from "./api.ts";
import { Accounts } from "./App.tsx";
import { LogtoAuthProvider } from "./auth.tsx";
import { API_RESOURCE } from "./config.ts";
import { seedLogtoIdToken } from "./testing/logto-session.ts";
import { renderApp, settle, TEST_CONFIG } from "./testing/render.tsx";

const NOT_AVAILABLE = /Delino Accounts is not available/;
const SESSION_ENDED = "Your session ended. Sign in again.";
const API_ORIGIN = TEST_CONFIG.apiOrigin;
const SETTINGS = { endpoint: "https://logto.test", appId: "app", scopes: [] };

/** Retries at once, so a test does not wait for the default backoff. */
function fastQueryClient(): QueryClient {
  const client = createQueryClient();
  client.setDefaultOptions({
    ...client.getDefaultOptions(),
    queries: { ...client.getDefaultOptions().queries, retryDelay: 0 },
  });
  return client;
}

/** A Connect response with the one billing account of the fixture. */
function accountsResponse(): Response {
  const body = toBinary(
    ListBillingAccountsResponseSchema,
    create(ListBillingAccountsResponseSchema, {
      billingAccounts: [
        create(BillingAccountSchema, {
          billingAccountId: "01900000-0000-7000-8000-000000000001",
          name: "Acme Robotics",
          callerRole: BillingAccountRole.OWNER,
        }),
      ],
    }),
  );
  return new Response(body.slice().buffer as ArrayBuffer, {
    headers: { "content-type": "application/proto" },
  });
}

const realFetch = globalThis.fetch;
/** The API requests that reached the network, with their Authorization. */
let apiRequests: Array<string | null> = [];

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  apiRequests = [];
});

afterEach(() => {
  cleanup();
  globalThis.fetch = realFetch;
});

function installFetch(
  handle: (
    url: URL,
    init: RequestInit | undefined,
  ) => Response | Promise<Response>,
) {
  globalThis.fetch = (async (
    input: RequestInfo | URL,
    init?: RequestInit,
  ): Promise<Response> => {
    const request = input instanceof Request ? input : undefined;
    const url = new URL(
      typeof input === "string" || input instanceof URL ? input : input.url,
    );
    if (url.origin === API_ORIGIN) {
      apiRequests.push(
        new Headers(init?.headers ?? request?.headers).get("authorization"),
      );
    }
    return handle(url, init);
  }) as typeof fetch;
}

describe("transient token refresh failure through the app transport", () => {
  test("a failure that the retry policy overcomes shows the data and no sign-in", async () => {
    installFetch(() => accountsResponse());
    let attempts = 0;
    renderApp("/billing", {
      appTransport: true,
      queryClient: fastQueryClient(),
      getAccessToken: async () => {
        attempts += 1;
        if (attempts <= 2)
          throw new TokenRefreshError(new TypeError("offline"));
        return "token";
      },
    });
    expect(
      await screen.findByRole("link", { name: /Acme Robotics/ }),
    ).toBeTruthy();
    // Preferences and billing reads overlap token refresh; the billing read
    // still succeeds after its two permitted retry attempts.
    expect(attempts).toBe(4);
    expect(apiRequests).toEqual(["Bearer token", "Bearer token"]);
    expect(screen.queryByText(SESSION_ENDED)).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Sign in with Delino" }),
    ).toBeNull();
  });

  test("a persistent failure offers Try again, never the sign-in, and sends no request", async () => {
    installFetch(() => accountsResponse());
    let attempts = 0;
    let failing = true;
    const { signIns } = renderApp("/billing", {
      appTransport: true,
      queryClient: fastQueryClient(),
      getAccessToken: async () => {
        attempts += 1;
        if (failing) throw new TokenRefreshError(new TypeError("offline"));
        return "token";
      },
    });
    expect(await screen.findByText(NOT_AVAILABLE)).toBeTruthy();
    // Preferences and billing reads overlap token refresh while each retrying.
    expect(attempts).toBe(6);
    expect(apiRequests).toEqual([]);
    expect(screen.queryByText(SESSION_ENDED)).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Sign in with Delino" }),
    ).toBeNull();

    failing = false;
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    });
    expect(
      await screen.findByRole("link", { name: /Acme Robotics/ }),
    ).toBeTruthy();
    expect(apiRequests).toEqual(["Bearer token"]);
    expect(signIns).toHaveLength(0);
  });

  test("a failed refresh of loaded data keeps the rows and offers Try again", async () => {
    installFetch(() => accountsResponse());
    let failing = false;
    const { queryClient } = renderApp("/billing", {
      appTransport: true,
      queryClient: fastQueryClient(),
      getAccessToken: async () => {
        if (failing) throw new TokenRefreshError(new TypeError("offline"));
        return "token";
      },
    });
    expect(
      await screen.findByRole("link", { name: /Acme Robotics/ }),
    ).toBeTruthy();

    failing = true;
    await act(async () => {
      await queryClient.refetchQueries({ type: "active" });
    });
    await settle();
    // The loaded account stays, with a retryable notice and no sign-in.
    expect(screen.getByRole("link", { name: /Acme Robotics/ })).toBeTruthy();
    const notice = document.querySelector(".notice-error") as HTMLElement;
    expect(
      within(notice).getByRole("button", { name: "Try again" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Sign in with Delino" }),
    ).toBeNull();
    expect(screen.queryByText(SESSION_ENDED)).toBeNull();

    failing = false;
    await act(async () => {
      fireEvent.click(
        within(notice).getByRole("button", { name: "Try again" }),
      );
    });
    await settle();
    expect(document.querySelector(".notice-error")).toBeNull();
    expect(screen.getByRole("link", { name: /Acme Robotics/ })).toBeTruthy();
  });

  test("an ended session still offers the sign-in", async () => {
    installFetch(() => accountsResponse());
    renderApp("/billing", {
      appTransport: true,
      queryClient: fastQueryClient(),
      getAccessToken: async () => undefined,
    });
    expect(await screen.findByText(SESSION_ENDED)).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Sign in with Delino" }),
    ).toBeTruthy();
    expect(apiRequests).toEqual([]);
  });
});

describe("createApiTransport token failures", () => {
  test("fails a transient refresh failure as Unavailable before any request", async () => {
    installFetch(() => accountsResponse());
    const failure = new TokenRefreshError(new TypeError("offline"));
    const transport = createApiTransport(API_ORIGIN, async () => {
      throw failure;
    });
    const error = await createClient(BillingAccountService, transport)
      .listBillingAccounts({})
      .then(
        () => undefined,
        (reason: unknown) => ConnectError.from(reason),
      );
    expect(error?.code).toBe(Code.Unavailable);
    expect(error?.cause).toBe(failure);
    expect(apiRequests).toEqual([]);
  });

  test("a failed write is not replayed by the query client", async () => {
    installFetch(() => accountsResponse());
    const queryClient = createQueryClient();
    let tokenRequests = 0;
    let writes = 0;
    const transport = createApiTransport(API_ORIGIN, async () => {
      tokenRequests += 1;
      throw new TokenRefreshError(new TypeError("offline"));
    });
    const client = createClient(BillingAccountService, transport);
    const mutation = new MutationObserver(queryClient, {
      mutationFn: async () => {
        writes += 1;
        return client.createBillingAccount({ name: "Acme" });
      },
    });
    const error = await mutation.mutate().then(
      () => undefined,
      (reason: unknown) => ConnectError.from(reason),
    );
    expect(error?.code).toBe(Code.Unavailable);
    expect(writes).toBe(1);
    expect(tokenRequests).toBe(1);
    expect(apiRequests).toEqual([]);
  });
});

describe("the real Logto SDK with an unreachable token endpoint", () => {
  const key = (item: string) => `logto:${SETTINGS.appId}:${item}`;
  /** What the token endpoint does in the current test. */
  let tokenEndpoint: () => Response;

  beforeEach(() => {
    seedLogtoIdToken(SETTINGS);
    window.localStorage.setItem(key("refreshToken"), "refresh-token");
    window.localStorage.setItem(
      key("accessToken"),
      JSON.stringify({
        [`@${API_RESOURCE}`]: { token: "old", scope: "", expiresAt: 1 },
      }),
    );
    installFetch((url) => {
      if (url.pathname === "/oidc/.well-known/openid-configuration") {
        return Response.json({
          authorization_endpoint: "https://logto.test/oidc/auth",
          token_endpoint: "https://logto.test/oidc/token",
          userinfo_endpoint: "https://logto.test/oidc/me",
          end_session_endpoint: "https://logto.test/oidc/session/end",
          revocation_endpoint: "https://logto.test/oidc/token/revocation",
          jwks_uri: "https://logto.test/oidc/jwks",
          issuer: "https://logto.test/oidc",
        });
      }
      if (url.pathname === "/oidc/token") return tokenEndpoint();
      if (url.origin === API_ORIGIN) return accountsResponse();
      return new Response("not found", { status: 404 });
    });
  });

  /** Upper bound for waits on real SDK work; a wait ends as soon as it can. */
  const SDK_WAIT_MS = 20_000;

  test(
    "a network failure keeps Try again, and the retry recovers when the endpoint returns",
    async () => {
      tokenEndpoint = () => {
        throw new TypeError("Failed to fetch");
      };
      window.history.replaceState(null, "", "/billing");
      render(
        <LogtoAuthProvider settings={SETTINGS}>
          <Accounts
            config={TEST_CONFIG}
            checkout={undefined}
            queryClient={fastQueryClient()}
          />
        </LogtoAuthProvider>,
      );
      expect(
        await screen.findByText(NOT_AVAILABLE, {}, { timeout: SDK_WAIT_MS }),
      ).toBeTruthy();
      expect(screen.queryByText(SESSION_ENDED)).toBeNull();
      expect(
        screen.queryByRole("button", { name: "Sign in with Delino" }),
      ).toBeNull();
      expect(apiRequests).toEqual([]);

      tokenEndpoint = () =>
        Response.json({
          access_token: "fresh",
          token_type: "Bearer",
          expires_in: 3600,
          scope: "",
          refresh_token: "refresh-token",
        });
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      expect(
        await screen.findByRole(
          "link",
          { name: /Acme Robotics/ },
          { timeout: SDK_WAIT_MS },
        ),
      ).toBeTruthy();
      await settle();
      expect(apiRequests).toEqual(["Bearer fresh"]);
    },
    2 * SDK_WAIT_MS + 5_000,
  );

  test(
    "a server error of the token endpoint is transient too",
    async () => {
      tokenEndpoint = () => new Response("bad gateway", { status: 502 });
      window.history.replaceState(null, "", "/billing");
      render(
        <LogtoAuthProvider settings={SETTINGS}>
          <Accounts
            config={TEST_CONFIG}
            checkout={undefined}
            queryClient={fastQueryClient()}
          />
        </LogtoAuthProvider>,
      );
      expect(
        await screen.findByText(NOT_AVAILABLE, {}, { timeout: SDK_WAIT_MS }),
      ).toBeTruthy();
      expect(screen.queryByText(SESSION_ENDED)).toBeNull();
      expect(apiRequests).toEqual([]);
    },
    2 * SDK_WAIT_MS + 5_000,
  );

  test(
    "a plain-text request timeout keeps the loaded accounts until the session ends",
    async () => {
      // A negative lifetime makes each read refresh the token again.
      const issued = () =>
        Response.json({
          access_token: "fresh",
          token_type: "Bearer",
          expires_in: -10,
          scope: "",
          refresh_token: "refresh-token",
        });
      tokenEndpoint = issued;
      window.history.replaceState(null, "", "/billing");
      const queryClient = fastQueryClient();
      render(
        <LogtoAuthProvider settings={SETTINGS}>
          <Accounts
            config={TEST_CONFIG}
            checkout={undefined}
            queryClient={queryClient}
          />
        </LogtoAuthProvider>,
      );
      expect(
        await screen.findByRole(
          "link",
          { name: /Acme Robotics/ },
          { timeout: SDK_WAIT_MS },
        ),
      ).toBeTruthy();

      let refreshes = 0;
      tokenEndpoint = () => {
        refreshes += 1;
        return new Response("request timeout", { status: 408 });
      };
      const requestsBefore = apiRequests.length;
      await act(async () => {
        await queryClient.refetchQueries({ type: "active" });
      });
      await settle();
      // Preferences and billing refetch together. The read under test retries
      // while the other active query shares the token endpoint.
      expect(refreshes).toBe(5);
      expect(apiRequests).toHaveLength(requestsBefore);
      expect(screen.getByRole("link", { name: /Acme Robotics/ })).toBeTruthy();
      const notice = document.querySelector(".notice-error") as HTMLElement;
      expect(screen.queryByText(SESSION_ENDED)).toBeNull();
      expect(
        screen.queryByRole("button", { name: "Sign in with Delino" }),
      ).toBeNull();

      tokenEndpoint = issued;
      await act(async () => {
        fireEvent.click(
          within(notice).getByRole("button", { name: "Try again" }),
        );
      });
      await settle();
      expect(document.querySelector(".notice-error")).toBeNull();
      expect(screen.getByRole("link", { name: /Acme Robotics/ })).toBeTruthy();

      // A rejected refresh token still ends the session.
      tokenEndpoint = () =>
        Response.json({ error: "invalid_grant" }, { status: 400 });
      await act(async () => {
        await queryClient.refetchQueries({ type: "active" });
      });
      expect(
        await screen.findByText(SESSION_ENDED, {}, { timeout: SDK_WAIT_MS }),
      ).toBeTruthy();
      expect(
        screen.getByRole("button", { name: "Sign in with Delino" }),
      ).toBeTruthy();
    },
    2 * SDK_WAIT_MS + 5_000,
  );

  test(
    "an OAuth-style server error keeps the loaded accounts and offers Try again",
    async () => {
      // A negative lifetime makes each read refresh the token again.
      const issued = () =>
        Response.json({
          access_token: "fresh",
          token_type: "Bearer",
          expires_in: -10,
          scope: "",
          refresh_token: "refresh-token",
        });
      tokenEndpoint = issued;
      window.history.replaceState(null, "", "/billing");
      const queryClient = fastQueryClient();
      render(
        <LogtoAuthProvider settings={SETTINGS}>
          <Accounts
            config={TEST_CONFIG}
            checkout={undefined}
            queryClient={queryClient}
          />
        </LogtoAuthProvider>,
      );
      expect(
        await screen.findByRole(
          "link",
          { name: /Acme Robotics/ },
          { timeout: SDK_WAIT_MS },
        ),
      ).toBeTruthy();

      tokenEndpoint = () =>
        Response.json({ error: "server_error" }, { status: 500 });
      await act(async () => {
        await queryClient.refetchQueries({ type: "active" });
      });
      await settle();
      expect(screen.getByRole("link", { name: /Acme Robotics/ })).toBeTruthy();
      const notice = document.querySelector(".notice-error") as HTMLElement;
      expect(screen.queryByText(SESSION_ENDED)).toBeNull();
      expect(
        screen.queryByRole("button", { name: "Sign in with Delino" }),
      ).toBeNull();

      tokenEndpoint = issued;
      await act(async () => {
        fireEvent.click(
          within(notice).getByRole("button", { name: "Try again" }),
        );
      });
      await settle();
      expect(document.querySelector(".notice-error")).toBeNull();
      expect(screen.getByRole("link", { name: /Acme Robotics/ })).toBeTruthy();
    },
    2 * SDK_WAIT_MS + 5_000,
  );
});
