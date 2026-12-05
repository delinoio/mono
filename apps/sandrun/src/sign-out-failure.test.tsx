// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { App } from "./App.tsx";
import { API_RESOURCE, AuthMode, REQUIRED_API_SCOPE } from "./config.ts";
import { createMockTransport } from "./mock/mock-api.ts";

const APP_URL = "http://localhost:3000";
const LOGTO_ENDPOINT = "https://logto.test";
const FAILURE_TEXT =
  "Shared sign-out did not start. Your Delino session may still be active.";
const SDK_WAIT = { timeout: 10_000 };

const config = {
  apiOrigin: API_RESOURCE,
  authMode: AuthMode.Logto,
  logto: {
    endpoint: LOGTO_ENDPOINT,
    appId: "app",
    scopes: [REQUIRED_API_SCOPE],
  },
};

const realFetch = globalThis.fetch;
let requestDiscovery: () => Promise<Response>;
let discoveryRequests: number;

const DISCOVERY_DOCUMENT = {
  authorization_endpoint: `${LOGTO_ENDPOINT}/oidc/auth`,
  token_endpoint: `${LOGTO_ENDPOINT}/oidc/token`,
  end_session_endpoint: `${LOGTO_ENDPOINT}/oidc/session/end`,
  revocation_endpoint: `${LOGTO_ENDPOINT}/oidc/token/revocation`,
  jwks_uri: `${LOGTO_ENDPOINT}/oidc/jwks`,
  issuer: `${LOGTO_ENDPOINT}/oidc`,
  userinfo_endpoint: `${LOGTO_ENDPOINT}/oidc/me`,
};

beforeEach(() => {
  (
    window as unknown as { happyDOM: { setURL(url: string): void } }
  ).happyDOM.setURL(APP_URL);
  window.localStorage.clear();
  window.sessionStorage.clear();
  discoveryRequests = 0;
  // The end-session step needs the discovery document. A rejected discovery
  // request fails sign-out after the SDK cleared the local session.
  requestDiscovery = async () => {
    throw new TypeError("synthetic discovery failure");
  };
  globalThis.fetch = async (input) => {
    const url = input instanceof Request ? input.url : String(input);
    if (url === `${LOGTO_ENDPOINT}/oidc/.well-known/openid-configuration`) {
      discoveryRequests += 1;
      return requestDiscovery();
    }
    throw new Error("Unexpected request from the SDK");
  };
});

afterEach(() => {
  cleanup();
  globalThis.fetch = realFetch;
});

function restoreLogtoSession() {
  const now = Math.floor(Date.now() / 1000);
  const claims = {
    iss: `${LOGTO_ENDPOINT}/oidc`,
    sub: "mock-user-owner",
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
        token: "fixture-access-token",
        scope: REQUIRED_API_SCOPE,
        expiresAt: claims.exp,
      },
    }),
  );
}

/** The `role="alert"` notice around the failure text. */
function findNotice(text: HTMLElement) {
  const notice = text.closest<HTMLElement>('[role="alert"]');
  if (notice === null) throw new Error("The failure is not in an alert");
  return within(notice);
}

async function signOutFromTopBar() {
  window.history.replaceState(null, "", "/");
  render(<App config={config} mockTransport={createMockTransport()} />);
  fireEvent.click(
    await screen.findByRole("button", { name: "Sign out" }, SDK_WAIT),
  );
}

describe("Logto shared sign-out", () => {
  test("keeps the failure and its retry on the signed-out screen", async () => {
    restoreLogtoSession();
    await signOutFromTopBar();

    // The SDK cleared the local session before the end-session step failed,
    // so the console shows the signed-out screen without a sign-out control.
    const alert = findNotice(
      await screen.findByText(FAILURE_TEXT, {}, SDK_WAIT),
    );
    expect(
      screen.getByRole("button", { name: "Sign in with Delino" }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Sign out" })).toBeNull();
    expect(window.localStorage.getItem("logto:app:idToken")).toBeNull();
    expect(window.location.origin).toBe(APP_URL);
    expect(discoveryRequests).toBe(1);

    // A retry fails again and keeps the notice.
    await act(async () => {
      fireEvent.click(alert.getByRole("button", { name: "Retry sign-out" }));
    });
    await waitFor(() => expect(discoveryRequests).toBe(2), SDK_WAIT);
    expect(await screen.findByText(FAILURE_TEXT, {}, SDK_WAIT)).toBeTruthy();
    expect(window.location.origin).toBe(APP_URL);

    // A retry that succeeds clears the notice and redirects to the provider
    // with the console origin as the post sign-out address.
    requestDiscovery = async () => Response.json(DISCOVERY_DOCUMENT);
    fireEvent.click(
      findNotice(screen.getByText(FAILURE_TEXT)).getByRole("button", {
        name: "Retry sign-out",
      }),
    );
    await waitFor(
      () => expect(window.location.origin).toBe(LOGTO_ENDPOINT),
      SDK_WAIT,
    );
    expect(window.location.pathname).toBe("/oidc/session/end");
    expect(
      new URLSearchParams(window.location.search).get(
        "post_logout_redirect_uri",
      ),
    ).toBe(APP_URL);
    expect(screen.queryByText(FAILURE_TEXT)).toBeNull();
  }, 30_000);

  test("a successful sign-out redirects without a notice", async () => {
    restoreLogtoSession();
    requestDiscovery = async () => Response.json(DISCOVERY_DOCUMENT);
    await signOutFromTopBar();

    await waitFor(
      () => expect(window.location.origin).toBe(LOGTO_ENDPOINT),
      SDK_WAIT,
    );
    expect(window.location.pathname).toBe("/oidc/session/end");
    expect(
      new URLSearchParams(window.location.search).get(
        "post_logout_redirect_uri",
      ),
    ).toBe(APP_URL);
    expect(screen.queryByText(FAILURE_TEXT)).toBeNull();
  }, 30_000);
});
