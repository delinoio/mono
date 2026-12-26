// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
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
  test("billing recovery controls share the attempt and can retry after failure", async ({
    app,
    browser,
    screen,
  }) => {
    const accountId = "0193a1b2-0000-7000-8000-000000000001";
    await seedFixtureSession(browser, app.baseUrl);
    await browser.route(`${API_ORIGIN}/**`, async (route) => {
      const headers = {
        "access-control-allow-origin": "*",
        "access-control-allow-methods": "POST",
        "access-control-allow-headers": "*",
      };
      const method = new URL(route.request.url).pathname.split("/").pop();
      if (route.request.method === "OPTIONS") {
        await route.fulfill({ status: 204, headers });
      } else if (method === "GetBillingAccount") {
        await route.fulfill({
          contentType: "application/proto",
          headers,
          body: toBinary(
            GetBillingAccountResponseSchema,
            create(GetBillingAccountResponseSchema, {
              billingAccount: {
                billingAccountId: accountId,
                name: "Accounts test",
                callerRole: BillingAccountRole.ADMIN,
              },
            }),
          ),
        });
      } else if (method === "GetBalance" || method === "GetSubscription") {
        await route.fulfill({
          status: 401,
          headers,
          json: { code: "unauthenticated" },
        });
      } else {
        await route.fulfill({ status: 404, headers });
      }
    });

    let releaseFirstAttempt!: () => void;
    const firstAttempt = new Promise<void>((resolve) => {
      releaseFirstAttempt = resolve;
    });
    // Counts OIDC discovery requests only: the Logto SDK shares one pending
    // discovery across overlapping sign-ins, so this does not prove the
    // `activeSignIn` guard. src/sign-in-boundary.test.tsx counts at the boundary.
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

    await app.open(`/billing/${accountId}`);
    const balance = screen.getByRole("region", "Balance", { exact: true });
    const subscription = screen.getByRole("region", "Subscription", {
      exact: true,
    });
    const balanceRecovery = balance.getByRole("button", "Sign in with Delino");
    const subscriptionRecovery = subscription.getByRole(
      "button",
      "Sign in with Delino",
    );
    await expect(subscriptionRecovery).toBeEnabled();
    try {
      await balanceRecovery.click();
      await expect.poll(() => attempts).toBe(1);
      const bounds = await subscriptionRecovery.boundingBox();
      if (!bounds)
        throw new Error("Subscription recovery button has no bounds");
      await screen.doubleTapAt({
        x: bounds.x + bounds.width / 2,
        y: bounds.y + bounds.height / 2,
      });
      await expect(balanceRecovery).toHaveAttribute("aria-busy", "true");
      await expect(subscriptionRecovery).toHaveAttribute("aria-busy", "true");
      expect(attempts).toBe(1);
      await app.screenshot("billing-sign-in-shared-pending");
    } finally {
      releaseFirstAttempt();
    }

    await expect(balance.getByText(SIGN_IN_FAILURE)).toBeVisible();
    await expect(balanceRecovery).toBeEnabled();
    await expect(subscriptionRecovery).toBeEnabled();
    await app.screenshot("billing-sign-in-retry-ready");
    await subscriptionRecovery.click();
    await expect.poll(() => attempts).toBe(2);
    await expect(subscription.getByText(SIGN_IN_FAILURE)).toBeVisible();
  });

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
      // Counts OIDC discovery requests only: the Logto SDK shares one pending
      // discovery across overlapping sign-ins, so this does not prove the
      // `activeSignIn` guard. src/sign-in-boundary.test.tsx counts at the boundary.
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
