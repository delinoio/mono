// SPDX-License-Identifier: Apache-2.0
import type { Browser, WebRoute } from "@e2e-dev/web";
import { API_RESOURCE } from "../src/config.ts";

export const API_ORIGIN = "http://127.0.0.1:28100";
export const LOGTO_ENDPOINT = "https://logto.test";
export const LOGTO_APP_ID = "accounts-e2e";
export const FIXTURE_USER_ID = "fixture-user";

export async function seedFixtureSession(
  browser: Browser,
  appOrigin: string,
  {
    once = false,
    accountToken = false,
  }: { once?: boolean; accountToken?: boolean } = {},
) {
  // Let the real SDK read a fixture session. Its tokens are only usable with
  // the browser's intercepted responses.
  await browser.addInitScript(
    ({ appId, appOrigin, endpoint, once, resource, userId, accountToken }) => {
      if (location.origin !== appOrigin) return;
      const prefix = `logto:${appId}`;
      if (once) {
        const seeded = `${prefix}:seeded-fixture`;
        if (sessionStorage.getItem(seeded)) return;
        sessionStorage.setItem(seeded, "true");
      }
      const header = btoa(JSON.stringify({ alg: "ES384", typ: "JWT" }));
      const now = Math.floor(Date.now() / 1000);
      const claims = btoa(
        JSON.stringify({
          sub: userId,
          iss: `${endpoint}/oidc`,
          aud: appId,
          iat: now,
          exp: now + 3600,
        }),
      );
      localStorage.setItem(`${prefix}:idToken`, `${header}.${claims}.fixture`);
      const accessTokens: Record<
        string,
        { token: string; scope: string; expiresAt: number }
      > = {
        [`@${resource}`]: {
          token: "fixture-token",
          scope: "accounts:billing",
          expiresAt: now + 3600,
        },
      };
      if (accountToken) {
        accessTokens["@"] = {
          token: "fixture-account-token",
          scope: "openid profile email identities sessions",
          expiresAt: now + 3600,
        };
      }
      localStorage.setItem(
        `${prefix}:accessToken`,
        JSON.stringify(accessTokens),
      );
    },
    {
      appId: LOGTO_APP_ID,
      appOrigin,
      endpoint: LOGTO_ENDPOINT,
      once,
      resource: API_RESOURCE,
      userId: FIXTURE_USER_ID,
      accountToken,
    },
  );
}

const REQUEST_BYTES_HEADER = "x-e2e-request-bytes";

export async function captureFixtureRequestBytes(
  browser: Browser,
  appOrigin: string,
  procedures: string[],
) {
  // The route exposes the body as UTF-8 text. Copy the exact bytes to a header
  // on intercepted fixture requests and leave the Connect body intact.
  await browser.addInitScript(
    ({ appOrigin, apiOrigin, procedures, header }) => {
      if (location.origin !== appOrigin) return;
      const fetch = window.fetch.bind(window);
      window.fetch = async (input, init) => {
        const url = new URL(
          input instanceof Request ? input.url : input,
          location.href,
        );
        if (
          url.origin !== apiOrigin ||
          !procedures.some((procedure) =>
            url.pathname.endsWith(`/${procedure}`),
          )
        ) {
          return fetch(input, init);
        }
        const request = new Request(input, init);
        if (request.method === "POST" && request.body) {
          const bytes = new Uint8Array(await request.clone().arrayBuffer());
          request.headers.set(
            header,
            btoa(
              Array.from(bytes, (byte) => String.fromCharCode(byte)).join(""),
            ),
          );
        }
        return fetch(request);
      };
    },
    {
      appOrigin,
      apiOrigin: API_ORIGIN,
      procedures,
      header: REQUEST_BYTES_HEADER,
    },
  );
}

export function fixtureRequestBytes(request: WebRoute["request"]): Uint8Array {
  const encoded = request.headers[REQUEST_BYTES_HEADER];
  if (!encoded) throw new Error("Missing binary request body");
  return Uint8Array.from(atob(encoded), (byte) => byte.charCodeAt(0));
}
