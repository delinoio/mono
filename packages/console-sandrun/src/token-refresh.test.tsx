// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  ListOrganizationsResponseSchema,
  OrganizationSchema,
} from "@delino/sandrun-protos/v1/organization_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type { QueryClient } from "@tanstack/react-query";
import { createQueryClient } from "./api.ts";
import { App } from "./App.tsx";
import { API_RESOURCE, AuthMode, REQUIRED_API_SCOPE } from "./config.ts";

/**
 * The console with the pinned Logto provider and the real auth bridge and
 * API transport. Only `fetch` is replaced: it plays the identity provider
 * (discovery and the token endpoint) and the control plane API.
 */

const APP_URL = "http://localhost:3000";
const LOGTO_ENDPOINT = "https://logto.test";
const ORGANIZATION_RPC = `${API_RESOURCE}/delino.sandrun.v1.OrganizationService`;
const ORGANIZATION_NAME = "Fixture Org";
const SESSION_ENDED_TEXT = "Your session ended. Sign in again.";
const UNAVAILABLE_TEXT =
  "SandRun is not available right now. Try again in a moment.";
const SIGN_IN_NAME = "Sign in with Delino";
// The query retry policy waits one and then two seconds before it gives up.
const RETRY_WAIT = { timeout: 15_000 };
const TEST_TIMEOUT = 30_000;

const config = {
  apiOrigin: API_RESOURCE,
  authMode: AuthMode.Logto,
  logto: {
    endpoint: LOGTO_ENDPOINT,
    appId: "app",
    scopes: [REQUIRED_API_SCOPE],
  },
};

/** What the token endpoint of the fake identity provider does. */
enum TokenEndpoint {
  Success = "success",
  /** `fetch` rejects with a `TypeError`, like a network outage. */
  NetworkOutage = "network-outage",
  /** The provider answers with a server error and no OAuth error body. */
  ServerError = "server-error",
  /** The provider rejects the refresh token with an OAuth error. */
  InvalidGrant = "invalid-grant",
  /** The provider answers 503 with an OAuth error body, so the status is only on the response. */
  StructuredServerError = "structured-server-error",
  /** The provider answers 429 with an OAuth error body. */
  StructuredRateLimit = "structured-rate-limit",
  /** The provider answers 500 with an `{error}` body, which has no `code`. */
  OAuthServerError = "oauth-server-error",
}

const realFetch = globalThis.fetch;
let tokenEndpoint: TokenEndpoint;
let tokenRequests: number;
let organizationRequests: Array<{ authorization: string | null }>;
let queryClient: QueryClient;

beforeEach(() => {
  (
    window as unknown as { happyDOM: { setURL(url: string): void } }
  ).happyDOM.setURL(APP_URL);
  window.localStorage.clear();
  window.sessionStorage.clear();
  tokenEndpoint = TokenEndpoint.Success;
  tokenRequests = 0;
  organizationRequests = [];
  // A stale time of zero lets a test refetch a query that has data.
  queryClient = createQueryClient(0);
  globalThis.fetch = async (input, init) => {
    const request = input instanceof Request ? input : undefined;
    const url = request?.url ?? String(input);
    if (url === `${LOGTO_ENDPOINT}/oidc/.well-known/openid-configuration`) {
      return Response.json({
        authorization_endpoint: `${LOGTO_ENDPOINT}/oidc/auth`,
        token_endpoint: `${LOGTO_ENDPOINT}/oidc/token`,
        end_session_endpoint: `${LOGTO_ENDPOINT}/oidc/session/end`,
        revocation_endpoint: `${LOGTO_ENDPOINT}/oidc/token/revocation`,
        jwks_uri: `${LOGTO_ENDPOINT}/oidc/jwks`,
        issuer: `${LOGTO_ENDPOINT}/oidc`,
        userinfo_endpoint: `${LOGTO_ENDPOINT}/oidc/me`,
      });
    }
    if (url === `${LOGTO_ENDPOINT}/oidc/token`) {
      tokenRequests += 1;
      switch (tokenEndpoint) {
        case TokenEndpoint.Success:
          // The SDK rounds the request time to whole seconds, so a lifetime
          // of zero can still count as fresh. A negative one makes every
          // request refresh the token.
          return Response.json({
            access_token: "fresh-access-token",
            token_type: "Bearer",
            expires_in: -10,
            scope: REQUIRED_API_SCOPE,
          });
        case TokenEndpoint.NetworkOutage:
          throw new TypeError("Failed to fetch");
        case TokenEndpoint.ServerError:
          return new Response("upstream unavailable", { status: 503 });
        case TokenEndpoint.StructuredServerError:
          return Response.json(
            { code: "server.unavailable", message: "try again later" },
            { status: 503 },
          );
        case TokenEndpoint.StructuredRateLimit:
          return Response.json(
            { code: "rate_limit.exceeded", message: "slow down" },
            { status: 429 },
          );
        case TokenEndpoint.OAuthServerError:
          return Response.json(
            { error: "server_error", error_description: "try again later" },
            { status: 500 },
          );
        case TokenEndpoint.InvalidGrant:
          return Response.json(
            { code: "oidc.invalid_grant", message: "grant request is invalid" },
            { status: 400 },
          );
      }
    }
    if (url === `${ORGANIZATION_RPC}/ListOrganizations`) {
      organizationRequests.push({
        authorization:
          request?.headers.get("authorization") ??
          new Headers(init?.headers).get("authorization"),
      });
      return new Response(
        toBinary(
          ListOrganizationsResponseSchema,
          create(ListOrganizationsResponseSchema, {
            organizations: [
              create(OrganizationSchema, {
                organizationId: "0193b00c-0000-7000-8000-000000000001",
                name: ORGANIZATION_NAME,
              }),
            ],
          }),
        ),
        { headers: { "content-type": "application/proto" } },
      );
    }
    throw new Error(`Unexpected request: ${url}`);
  };
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  globalThis.fetch = realFetch;
});

/** Stores a session whose access token has expired. */
function restoreLogtoSession({ refreshToken = true } = {}) {
  const now = Math.floor(Date.now() / 1000);
  const claims = {
    iss: `${LOGTO_ENDPOINT}/oidc`,
    sub: "fixture-user",
    aud: config.logto.appId,
    iat: now,
    exp: now + 3600,
  };
  window.localStorage.setItem(
    "logto:app:idToken",
    `header.${Buffer.from(JSON.stringify(claims)).toString("base64url")}.signature`,
  );
  window.localStorage.setItem(
    "logto:app:accessToken",
    JSON.stringify({
      [`@${API_RESOURCE}`]: {
        token: "expired-access-token",
        scope: REQUIRED_API_SCOPE,
        expiresAt: now - 10,
      },
    }),
  );
  if (refreshToken) {
    window.localStorage.setItem("logto:app:refreshToken", "fixture-refresh");
  }
}

function renderConsole() {
  window.history.replaceState(null, "", "/");
  render(<App config={config} mockQueryClient={queryClient} />);
}

function expectSessionContinues() {
  expect(screen.queryByText(SESSION_ENDED_TEXT)).toBeNull();
  expect(screen.queryByRole("button", { name: SIGN_IN_NAME })).toBeNull();
}

describe("access token refresh failures", () => {
  test("loads the page when the refresh succeeds", async () => {
    restoreLogtoSession();
    renderConsole();

    await screen.findByText(ORGANIZATION_NAME, {}, RETRY_WAIT);
    expectSessionContinues();
    expect(screen.queryByText(UNAVAILABLE_TEXT)).toBeNull();
    expect(tokenRequests).toBe(1);
    expect(organizationRequests).toEqual([
      { authorization: "Bearer fresh-access-token" },
    ]);
  });

  test.each([
    { name: "a network outage", outage: TokenEndpoint.NetworkOutage },
    { name: "a provider server error", outage: TokenEndpoint.ServerError },
    {
      name: "a structured provider server error",
      outage: TokenEndpoint.StructuredServerError,
    },
    {
      name: "a structured provider rate limit",
      outage: TokenEndpoint.StructuredRateLimit,
    },
    {
      name: "an OAuth-style provider server error",
      outage: TokenEndpoint.OAuthServerError,
    },
  ])(
    "retries $name as a transient failure and recovers without a sign-in",
    async ({ outage }) => {
      restoreLogtoSession();
      tokenEndpoint = outage;
      renderConsole();

      // The query is retried through the normal retry policy (one try and
      // two retries) before the error shows. No API request is sent.
      await screen.findByText(UNAVAILABLE_TEXT, {}, RETRY_WAIT);
      expect(tokenRequests).toBe(3);
      expect(organizationRequests).toEqual([]);
      expectSessionContinues();

      tokenEndpoint = TokenEndpoint.Success;
      fireEvent.click(screen.getByRole("button", { name: "Try again" }));

      await screen.findByText(ORGANIZATION_NAME, {}, RETRY_WAIT);
      expect(screen.queryByText(UNAVAILABLE_TEXT)).toBeNull();
      expectSessionContinues();
      expect(organizationRequests).toEqual([
        { authorization: "Bearer fresh-access-token" },
      ]);
    },
    TEST_TIMEOUT,
  );

  test.each([
    { name: "a network outage", outage: TokenEndpoint.NetworkOutage },
    {
      name: "an OAuth-style provider server error",
      outage: TokenEndpoint.OAuthServerError,
    },
  ])(
    "keeps the loaded page and offers a retry after $name in a later refresh",
    async ({ outage }) => {
      restoreLogtoSession();
      renderConsole();
      await screen.findByText(ORGANIZATION_NAME, {}, RETRY_WAIT);

      tokenEndpoint = outage;
      void queryClient.refetchQueries();

      const notice = await screen.findByText(
        new RegExp(`The last refresh failed.*${UNAVAILABLE_TEXT}`),
        {},
        RETRY_WAIT,
      );
      expect(notice.closest('[role="alert"]')).not.toBeNull();
      // The cached data stays visible and the session is not reported ended.
      expect(screen.getByText(ORGANIZATION_NAME)).toBeTruthy();
      expectSessionContinues();

      tokenEndpoint = TokenEndpoint.Success;
      fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(
        () => expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
        RETRY_WAIT,
      );
      expect(screen.getByText(ORGANIZATION_NAME)).toBeTruthy();
      expectSessionContinues();
    },
    TEST_TIMEOUT,
  );

  test("reports an ended session without a refresh token", async () => {
    restoreLogtoSession({ refreshToken: false });
    renderConsole();

    await screen.findByText(SESSION_ENDED_TEXT, {}, RETRY_WAIT);
    expect(screen.getByRole("button", { name: SIGN_IN_NAME })).toBeTruthy();
    expect(screen.queryByText(UNAVAILABLE_TEXT)).toBeNull();
    // Unauthenticated is terminal: no retry, no token request, no API call.
    expect(tokenRequests).toBe(0);
    expect(organizationRequests).toEqual([]);
  });

  test("reports an ended session when the provider rejects the refresh token", async () => {
    restoreLogtoSession();
    tokenEndpoint = TokenEndpoint.InvalidGrant;
    renderConsole();

    await screen.findByText(SESSION_ENDED_TEXT, {}, RETRY_WAIT);
    expect(screen.getByRole("button", { name: SIGN_IN_NAME })).toBeTruthy();
    expect(screen.queryByText(UNAVAILABLE_TEXT)).toBeNull();
    expect(tokenRequests).toBe(1);
    expect(organizationRequests).toEqual([]);
  });
});
