// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { act, cleanup, render, screen } from "@testing-library/react";
import { TokenRefreshError } from "delino-auth";
import { type Auth, LogtoAuthProvider, useAuth } from "./auth.tsx";
import { API_RESOURCE } from "./config.ts";

/**
 * The pinned Logto SDK and the real auth bridge with a stubbed `fetch`, so each
 * token endpoint answer reaches the classifier in the error shape that the SDK
 * builds from it.
 */
const SETTINGS = { endpoint: "https://logto.test", appId: "app", scopes: [] };

/** Upper bound for waits on real SDK work; a wait ends as soon as it can. */
const SDK_WAIT_MS = 20_000;

const json = (body: object, status: number) => () =>
  Response.json(body, { status });
const text = (status: number) => () =>
  new Response("upstream unavailable", { status });
const rejects = (error: Error) => (): Response => {
  throw error;
};

const realFetch = globalThis.fetch;
let tokenEndpoint: () => Response;
let tokenRequests: number;

function base64Url(value: object): string {
  return Buffer.from(JSON.stringify(value)).toString("base64url");
}

/** Stores a signed-in session whose access token has expired. */
function restoreLogtoSession({ refreshToken = true } = {}) {
  const now = Math.floor(Date.now() / 1000);
  const claims = {
    iss: `${SETTINGS.endpoint}/oidc`,
    sub: "fixture-user",
    aud: SETTINGS.appId,
    iat: now,
    exp: now + 3600,
  };
  const key = (item: string) => `logto:${SETTINGS.appId}:${item}`;
  window.localStorage.setItem(
    key("idToken"),
    `${base64Url({ alg: "ES384" })}.${base64Url(claims)}.signature`,
  );
  window.localStorage.setItem(
    key("accessToken"),
    JSON.stringify({
      [`@${API_RESOURCE}`]: { token: "old", scope: "", expiresAt: 1 },
    }),
  );
  if (refreshToken) {
    window.localStorage.setItem(key("refreshToken"), "refresh-token");
  }
}

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  tokenRequests = 0;
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = new URL(
      typeof input === "string" || input instanceof URL ? input : input.url,
    );
    if (url.pathname === "/oidc/.well-known/openid-configuration") {
      return Response.json({
        authorization_endpoint: `${SETTINGS.endpoint}/oidc/auth`,
        token_endpoint: `${SETTINGS.endpoint}/oidc/token`,
        end_session_endpoint: `${SETTINGS.endpoint}/oidc/session/end`,
        revocation_endpoint: `${SETTINGS.endpoint}/oidc/token/revocation`,
        jwks_uri: `${SETTINGS.endpoint}/oidc/jwks`,
        issuer: `${SETTINGS.endpoint}/oidc`,
        userinfo_endpoint: `${SETTINGS.endpoint}/oidc/me`,
      });
    }
    if (url.pathname === "/oidc/token") {
      tokenRequests += 1;
      return tokenEndpoint();
    }
    return new Response("not found", { status: 404 });
  }) as typeof fetch;
});

afterEach(() => {
  cleanup();
  globalThis.fetch = realFetch;
});

/** Renders the Logto provider and waits until the SDK restored the session. */
async function restoredAuth(): Promise<Auth> {
  let auth: Auth | undefined;
  function Probe() {
    auth = useAuth();
    return (
      <p>
        {auth.isAuthenticated && !auth.isLoading ? "restored" : "restoring"}
      </p>
    );
  }
  render(
    <LogtoAuthProvider settings={SETTINGS}>
      <Probe />
    </LogtoAuthProvider>,
  );
  await screen.findByText("restored", {}, { timeout: SDK_WAIT_MS });
  return auth as Auth;
}

/** The token of one refresh, or the error that the bridge rejected with. */
async function refresh(): Promise<{ token?: string; error?: unknown }> {
  const auth = await restoredAuth();
  let result: { token?: string; error?: unknown } = {};
  await act(async () => {
    result = await auth.getAccessToken().then(
      (token) => ({ token }),
      (error: unknown) => ({ error }),
    );
  });
  return result;
}

describe("token refresh answers of the real Logto SDK", () => {
  test.each([
    { name: "a plain-text 500", answer: text(500) },
    { name: "a plain-text 503", answer: text(503) },
    { name: "a plain-text 429", answer: text(429) },
    {
      name: "a {code, message} 503",
      answer: json({ code: "server.unavailable", message: "m" }, 503),
    },
    {
      name: "a {code, message} 429",
      answer: json({ code: "rate_limit.exceeded", message: "m" }, 429),
    },
    {
      name: "an {error} 500",
      answer: json({ error: "server_error", error_description: "d" }, 500),
    },
    { name: "an {error} 429", answer: json({ error: "x" }, 429) },
    { name: "a {message} 503", answer: json({ message: "m" }, 503) },
    {
      name: "a network failure",
      answer: rejects(new TypeError("Failed to fetch")),
    },
    {
      name: "a timeout",
      answer: rejects(
        Object.assign(new Error("timed out"), { name: "TimeoutError" }),
      ),
    },
  ])("keeps the session after $name", async ({ answer }) => {
    restoreLogtoSession();
    tokenEndpoint = answer;
    const { error } = await refresh();
    expect(error).toBeInstanceOf(TokenRefreshError);
    expect(tokenRequests).toBe(1);
  });

  test.each([
    {
      name: "an {error: invalid_grant} 400",
      answer: json({ error: "invalid_grant" }, 400),
    },
    {
      name: "a {code, message} invalid_grant 400",
      answer: json({ code: "oidc.invalid_grant", message: "m" }, 400),
    },
    { name: "an {error} 401", answer: json({ error: "invalid_client" }, 401) },
    { name: "a {message} 403", answer: json({ message: "m" }, 403) },
    { name: "a plain-text 400", answer: text(400) },
  ])("ends the session after $name", async ({ answer }) => {
    restoreLogtoSession();
    tokenEndpoint = answer;
    expect(await refresh()).toEqual({ token: undefined });
    expect(tokenRequests).toBe(1);
  });

  test("ends the session without a refresh token", async () => {
    restoreLogtoSession({ refreshToken: false });
    expect(await refresh()).toEqual({ token: undefined });
    expect(tokenRequests).toBe(0);
  });
});
