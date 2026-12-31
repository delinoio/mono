// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { AccountsLogtoClient } from "./logto-client.ts";

const realFetch = globalThis.fetch;
const originalReplace = window.location.replace;
const originalAssign = window.location.assign;
let replaced: string[] = [];
let assigned: string[] = [];

beforeEach(() => {
  replaced = [];
  assigned = [];
  window.location.replace = (url: string | URL) => {
    replaced.push(String(url));
  };
  window.location.assign = (url: string | URL) => {
    assigned.push(String(url));
  };
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = new URL(
      typeof input === "string" || input instanceof URL ? input : input.url,
    );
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
    return new Response("not found", { status: 404 });
  }) as typeof fetch;
});

afterEach(() => {
  globalThis.fetch = realFetch;
  window.location.replace = originalReplace;
  window.location.assign = originalAssign;
});

describe("sign-in redirect history", () => {
  test("replaces the current entry when starting sign-in", async () => {
    const client = new AccountsLogtoClient({
      endpoint: "https://logto.test",
      appId: "app",
    });

    await client.signIn({
      redirectUri: "http://localhost:3000/callback",
    });

    expect(replaced).toHaveLength(1);
    expect(new URL(replaced[0]!).origin + new URL(replaced[0]!).pathname).toBe(
      "https://logto.test/oidc/auth",
    );
    expect(assigned).toEqual([]);
  });
});
