// SPDX-License-Identifier: Apache-2.0
import LogtoClient from "@logto/browser";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { AccountsLogtoClient } from "./logto-client.ts";
import { seedLogtoIdToken } from "./testing/logto-session.ts";

const config = { endpoint: "https://logto.test", appId: "app" };
const callback = "http://localhost/callback";

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  seedLogtoIdToken(config);
  window.localStorage.setItem("logto:app:refreshToken", "old-grant");
});

afterEach(() => {
  rs.restoreAllMocks();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

function tokenResponse(userId: string) {
  const now = Math.floor(Date.now() / 1000);
  const claims = {
    sub: userId,
    iss: `${config.endpoint}/oidc`,
    aud: config.appId,
    iat: now,
    exp: now + 3600,
  };
  const idToken = `${btoa('{"alg":"ES384"}')}.${btoa(JSON.stringify(claims)).replace(/=+$/, "")}.fixture`;
  return Response.json({
    id_token: idToken,
    refresh_token: `${userId}-grant`,
    access_token: `${userId}-access`,
    token_type: "Bearer",
    expires_in: 3600,
    scope: "openid",
  });
}

function holdRefresh() {
  let start!: () => void;
  const started = new Promise<void>((resolve) => {
    start = resolve;
  });
  let finish!: (result: Response) => void;
  const response = new Promise<Response>((resolve) => {
    finish = resolve;
  });
  rs.spyOn(LogtoClient.prototype, "jwtVerifier", "get").mockReturnValue({
    verifyIdToken: async () => {},
  });
  rs.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const request = new Request(input, init);
    const path = new URL(request.url).pathname;
    if (path.endsWith("/.well-known/openid-configuration")) {
      return Response.json({
        authorization_endpoint: `${config.endpoint}/oidc/auth`,
        token_endpoint: `${config.endpoint}/oidc/token`,
        userinfo_endpoint: `${config.endpoint}/oidc/me`,
        end_session_endpoint: `${config.endpoint}/oidc/session/end`,
        jwks_uri: `${config.endpoint}/oidc/jwks`,
        issuer: `${config.endpoint}/oidc`,
      });
    }
    expect(path).toBe("/oidc/token");
    const form = new URLSearchParams(await request.text());
    if (form.get("grant_type") === "authorization_code") {
      return tokenResponse("user-new");
    }
    expect(form.get("grant_type")).toBe("refresh_token");
    start();
    return response;
  });
  return {
    started,
    finish: () => finish(tokenResponse("user-owner")),
  };
}

test("keeps a newer sign-in when a refresh from the old session finishes", async () => {
  const refresh = holdRefresh();
  const oldTab = new AccountsLogtoClient(config);
  const oldResult = oldTab.getAccessToken().catch((error: unknown) => error);
  await refresh.started;

  const newTab = new AccountsLogtoClient(config);
  window.sessionStorage.setItem(
    "logto:app:signInSession",
    JSON.stringify({
      redirectUri: callback,
      state: "fixture-state",
      codeVerifier: "fixture-verifier",
    }),
  );
  await newTab.handleSignInCallback(
    `${callback}?state=fixture-state&code=fixture-code`,
  );
  refresh.finish();

  expect(await oldResult).toMatchObject({ code: "not_authenticated" });
  const reloadedTab = new AccountsLogtoClient(config);
  expect((await reloadedTab.getIdTokenClaims()).sub).toBe("user-new");
  expect(await reloadedTab.getAccessToken()).toBe("user-new-access");
  expect(await reloadedTab.getRefreshToken()).toBe("user-new-grant");
});

test("does not restore a cleared session when a pending refresh finishes", async () => {
  const refresh = holdRefresh();
  const oldTab = new AccountsLogtoClient(config);
  const oldResult = oldTab.getAccessToken().catch((error: unknown) => error);
  await refresh.started;
  await new AccountsLogtoClient(config).clearAllTokens();
  refresh.finish();

  expect(await oldResult).toMatchObject({ code: "not_authenticated" });
  expect(await new AccountsLogtoClient(config).isAuthenticated()).toBe(false);
});

test("restores tokens after a refresh of the active session", async () => {
  const refresh = holdRefresh();
  const result = new AccountsLogtoClient(config).getAccessToken();
  await refresh.started;
  refresh.finish();

  expect(await result).toBe("user-owner-access");
  const reloadedTab = new AccountsLogtoClient(config);
  expect(await reloadedTab.getAccessToken()).toBe("user-owner-access");
  expect(await reloadedTab.getRefreshToken()).toBe("user-owner-grant");
});
