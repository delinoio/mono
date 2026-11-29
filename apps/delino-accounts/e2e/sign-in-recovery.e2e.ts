// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  LOGTO_APP_ID,
  LOGTO_ENDPOINT,
  seedFixtureSession,
} from "./fixture-session.ts";

const SIGN_IN_FAILURE =
  "Sign-in did not start. Check your connection and try again.";

describe("Sign-in recovery", () => {
  for (const { path, notice } of [
    { path: "/billing", notice: "Your session ended. Sign in again." },
    {
      path: "/callback",
      notice: "The sign-in could not be completed. Sign in again.",
    },
  ]) {
    test(`ignores repeat sign-in presses on ${path} until the attempt settles`, async ({
      app,
      browser,
      screen,
    }) => {
      if (path === "/billing") {
        await seedFixtureSession(browser, app.baseUrl);
        await browser.route(
          `${API_ORIGIN}/**/ListBillingAccounts`,
          async (route) => {
            const headers = {
              "access-control-allow-origin": "*",
              "access-control-allow-methods": "POST",
              "access-control-allow-headers": "*",
            };
            if (route.request.method === "OPTIONS") {
              await route.fulfill({ status: 204, headers });
              return;
            }
            await route.fulfill({
              status: 401,
              headers,
              json: { code: "unauthenticated" },
            });
          },
        );
      } else {
        await browser.addInitScript(
          ({ appOrigin, appId }) => {
            if (location.origin === appOrigin) {
              sessionStorage.setItem(`logto:${appId}:signInSession`, "{");
            }
          },
          { appOrigin: app.baseUrl, appId: LOGTO_APP_ID },
        );
      }

      let releaseFirstAttempt!: () => void;
      const firstAttempt = new Promise<void>((resolve) => {
        releaseFirstAttempt = resolve;
      });
      let attempts = 0;
      await browser.route(
        `${LOGTO_ENDPOINT}/oidc/.well-known/openid-configuration`,
        async (route) => {
          attempts++;
          if (attempts === 1) await firstAttempt;
          await route.fulfill({
            status: 503,
            headers: { "access-control-allow-origin": "*" },
          });
        },
      );

      await app.open(path);
      await expect(screen.getByText(notice)).toBeVisible();
      const recovery = screen.getByRole("button", "Sign in with Delino");

      try {
        await recovery.click();
        await expect.poll(() => attempts).toBe(1);
        const bounds = await recovery.boundingBox();
        if (!bounds) throw new Error("Recovery button has no bounds");
        await screen.doubleTapAt({
          x: bounds.x + bounds.width / 2,
          y: bounds.y + bounds.height / 2,
        });
        await expect(recovery).toHaveAttribute("aria-busy", "true");
        expect(attempts).toBe(1);
        await app.screenshot("sign-in-recovery-pending");
      } finally {
        releaseFirstAttempt();
      }

      await expect(screen.getByText(SIGN_IN_FAILURE)).toBeVisible();
      await expect(recovery).toBeEnabled();
      await app.screenshot("sign-in-recovery-retry-ready");

      await recovery.click();
      await expect.poll(() => attempts).toBe(2);
      await expect(screen.getByText(SIGN_IN_FAILURE)).toBeVisible();
    });
  }
});
