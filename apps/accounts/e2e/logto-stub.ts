// SPDX-License-Identifier: Apache-2.0
import { generateKeyPairSync, sign } from "node:crypto";
import type { Browser } from "@e2e-dev/web";
import { LOGTO_APP_ID, LOGTO_ENDPOINT } from "./fixture-session.ts";

/** Stubs the Logto endpoints that the browser sign-in redirect and callback use. */
export async function stubLogto(browser: Browser) {
  const issuer = `${LOGTO_ENDPOINT}/oidc`;
  const { privateKey, publicKey } = generateKeyPairSync("ec", {
    namedCurve: "secp384r1",
  });
  const now = Math.floor(Date.now() / 1000);
  const header = Buffer.from(JSON.stringify({ alg: "ES384" })).toString(
    "base64url",
  );
  const claims = Buffer.from(
    JSON.stringify({
      iss: issuer,
      aud: LOGTO_APP_ID,
      sub: "invited-fixture-user",
      iat: now,
      exp: now + 3600,
    }),
  ).toString("base64url");
  const unsigned = `${header}.${claims}`;
  const signature = sign("sha384", Buffer.from(unsigned), {
    key: privateKey,
    dsaEncoding: "ieee-p1363",
  }).toString("base64url");
  const tokens = {
    id_token: `${unsigned}.${signature}`,
    access_token: "fixture-access-token",
    refresh_token: "fixture-refresh-token",
  };
  let markStarted!: () => void;
  const started = new Promise<void>((resolve) => {
    markStarted = resolve;
  });
  let release!: (status: number) => void;
  const discoveryStatus = new Promise<number>((resolve) => {
    release = resolve;
  });
  let firstDiscovery = true;

  await browser.route(`${issuer}/**`, async (route) => {
    const url = new URL(route.request.url);
    const headers = { "access-control-allow-origin": "*" };
    switch (url.pathname) {
      case "/oidc/.well-known/openid-configuration": {
        let status = 200;
        if (firstDiscovery) {
          firstDiscovery = false;
          markStarted();
          status = await discoveryStatus;
        }
        await route.fulfill({
          status,
          headers,
          json: {
            issuer,
            authorization_endpoint: `${issuer}/auth`,
            token_endpoint: `${issuer}/token`,
            jwks_uri: `${issuer}/jwks`,
          },
        });
        return;
      }
      case "/oidc/auth": {
        const callback = new URL(url.searchParams.get("redirect_uri")!);
        callback.searchParams.set("code", "fixture-code");
        callback.searchParams.set("state", url.searchParams.get("state")!);
        await route.fulfill({
          status: 302,
          headers: { location: callback.href },
        });
        return;
      }
      case "/oidc/token":
        await route.fulfill({
          headers,
          json: {
            ...tokens,
            token_type: "Bearer",
            expires_in: 3600,
            scope: "accounts:billing",
          },
        });
        return;
      case "/oidc/jwks":
        await route.fulfill({
          headers,
          contentType: "application/json",
          body: JSON.stringify({ keys: [publicKey.export({ format: "jwk" })] }),
        });
        return;
      default:
        await route.abort();
    }
  });

  return { started, release, tokens };
}
