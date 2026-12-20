// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  LOGTO_APP_ID,
  LOGTO_ENDPOINT,
  seedFixtureSession,
} from "./fixture-session.ts";

const SIGN_OUT_FAILURE =
  "Shared sign-out did not start. Your Delino session may still be active.";
const END_SESSION = `${LOGTO_ENDPOINT}/oidc/session/end`;

describe("Shared sign-out", () => {
  test("leaves Accounts signed out after discovery fails and offers a retry", async ({
    app,
    browser,
    screen,
  }) => {
    await seedFixtureSession(browser, app.baseUrl, { once: true });
    let attempts = 0;
    await browser.route(
      `${LOGTO_ENDPOINT}/oidc/.well-known/openid-configuration`,
      async (route) => {
        const headers = { "access-control-allow-origin": "*" };
        attempts++;
        if (attempts === 1) {
          await route.fulfill({ status: 503, headers });
          return;
        }
        await route.fulfill({
          headers,
          json: {
            authorization_endpoint: `${LOGTO_ENDPOINT}/oidc/auth`,
            token_endpoint: `${LOGTO_ENDPOINT}/oidc/token`,
            userinfo_endpoint: `${LOGTO_ENDPOINT}/oidc/me`,
            end_session_endpoint: END_SESSION,
            revocation_endpoint: `${LOGTO_ENDPOINT}/oidc/token/revocation`,
            jwks_uri: `${LOGTO_ENDPOINT}/oidc/jwks`,
            issuer: `${LOGTO_ENDPOINT}/oidc`,
          },
        });
      },
    );
    const endSessionRequests: URL[] = [];
    await browser.route(`${END_SESSION}**`, async (route) => {
      const url = new URL(route.request.url);
      endSessionRequests.push(url);
      await route.fulfill({ status: 302, headers: { location: app.baseUrl } });
    });

    await app.open("/");
    const signOut = screen.getByRole("button", "Sign out", { exact: true });
    await signOut.click();
    const failure = screen.getByRole("alert").getByText(SIGN_OUT_FAILURE);
    await expect(failure).toBeVisible();
    await expect(signOut).toHaveCount(0);
    expect(
      await browser.evaluate((appId) => {
        const prefix = `logto:${appId}`;
        return ["idToken", "accessToken"].every(
          (key) => localStorage.getItem(`${prefix}:${key}`) === null,
        );
      }, LOGTO_APP_ID),
    ).toBe(true);
    expect(endSessionRequests).toHaveLength(0);
    await app.screenshot("shared-sign-out-failed");

    await screen.getByRole("link", "Billing", { exact: true }).click();
    await expect(
      screen.getByRole("button", "Sign in with Delino"),
    ).toBeVisible();
    await expect(failure).toBeVisible();
    await screen.getByRole("button", "Retry sign-out").click();
    await expect.poll(() => endSessionRequests.length).toBe(1);
    expect(endSessionRequests[0]!.searchParams.get("client_id")).toBe(
      LOGTO_APP_ID,
    );
    expect(
      endSessionRequests[0]!.searchParams.get("post_logout_redirect_uri"),
    ).toBe(new URL(app.baseUrl).origin);
    await expect
      .poll(() => browser.evaluate(() => location.href))
      .toBe(new URL("/", app.baseUrl).href);
    await expect(
      screen.getByRole("button", "Sign in with Delino"),
    ).toBeVisible();
    expect(attempts).toBe(2);
    await expect(failure).toHaveCount(0);
    await expect(signOut).toHaveCount(0);
  });
});
