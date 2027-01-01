// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  GetBillingAccountRequestSchema,
  GetBillingAccountResponseSchema,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  captureFixtureRequestBytes,
  fixtureRequestBytes,
  seedFixtureSession,
} from "./fixture-session.ts";

const ACCOUNT_COUNT = 40;
const VIEWPORT_HEIGHT = 450;

const accounts = Array.from({ length: ACCOUNT_COUNT }, (_, index) => ({
  billingAccountId: `0193a1b2-0000-7000-8000-${String(index + 1).padStart(12, "0")}`,
  name: `Account ${String(index + 1).padStart(2, "0")}`,
}));

async function interceptBilling(browser: Browser, appOrigin: string) {
  await seedFixtureSession(browser, appOrigin);
  await captureFixtureRequestBytes(browser, appOrigin, ["GetBillingAccount"]);
  const byId = new Map(
    accounts.map((account) => [account.billingAccountId, account]),
  );
  await browser.route(`${API_ORIGIN}/**`, async (route) => {
    const headers = {
      "access-control-allow-origin": "*",
      "access-control-allow-methods": "POST",
      "access-control-allow-headers": "*",
    };
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers });
      return;
    }
    const url = route.request.url;
    if (url.endsWith("/ListBillingAccounts")) {
      const response = create(ListBillingAccountsResponseSchema, {
        billingAccounts: accounts.map((account) => ({
          ...account,
          callerRole: BillingAccountRole.OWNER,
        })),
      });
      await route.fulfill({
        contentType: "application/proto",
        headers,
        body: toBinary(ListBillingAccountsResponseSchema, response),
      });
      return;
    }
    if (url.endsWith("/GetBillingAccount")) {
      const request = fromBinary(
        GetBillingAccountRequestSchema,
        fixtureRequestBytes(route.request),
      );
      const account = byId.get(request.billingAccountId);
      if (!account) {
        await route.fulfill({
          status: 404,
          contentType: "application/json",
          headers,
          body: JSON.stringify({
            code: "not_found",
            message: "Unknown account",
          }),
        });
        return;
      }
      const response = create(GetBillingAccountResponseSchema, {
        billingAccount: {
          ...account,
          callerRole: BillingAccountRole.OWNER,
        },
      });
      await route.fulfill({
        contentType: "application/proto",
        headers,
        body: toBinary(GetBillingAccountResponseSchema, response),
      });
      return;
    }
    // Every billing section is empty for the fixture accounts.
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body: new Uint8Array(),
    });
  });
}

function activeElementLayout(browser: Browser) {
  return browser.evaluate(() => {
    const active = document.activeElement;
    if (!(active instanceof HTMLElement) || active === document.body) {
      return null;
    }
    const rect = active.getBoundingClientRect();
    return {
      isHeading: active.matches('main h1[tabindex="-1"]'),
      text: active.textContent?.trim() ?? "",
      top: rect.top,
      bottom: rect.bottom,
      viewportHeight: window.innerHeight,
      scrollY: window.scrollY,
    };
  });
}

describe("billing list Back heading focus", () => {
  for (const width of [320, 1000]) {
    test(`keeps the focused heading visible after Back at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await interceptBilling(browser, app.baseUrl);
      await browser.setViewport({ width, height: VIEWPORT_HEIGHT });
      await app.open("/billing");

      const rows = screen
        .getByRole("list", "Billing accounts")
        .getByRole("listitem");
      await expect(rows).toHaveCount(ACCOUNT_COUNT);
      const last = accounts.at(-1)!;
      const lastLink = rows.last().getByRole("link", `${last.name} Owner`);
      await lastLink.focus();
      await browser.keyboard.press("Enter");
      await expect(
        screen.getByRole("heading", last.name, { level: 1 }),
      ).toBeVisible();

      await browser.back();
      await expect
        .poll(async () => {
          const layout = await activeElementLayout(browser);
          return (
            layout !== null &&
            layout.isHeading &&
            layout.text === "Billing accounts" &&
            layout.top >= 0 &&
            layout.bottom <= layout.viewportHeight
          );
        })
        .toBe(true);

      const scrollBeforeTab = await browser.evaluate(() => window.scrollY);
      await browser.keyboard.press("Tab");
      await expect
        .poll(async () => {
          const layout = await activeElementLayout(browser);
          return (
            layout !== null &&
            !layout.isHeading &&
            layout.top >= 0 &&
            layout.bottom <= layout.viewportHeight
          );
        })
        .toBe(true);
      expect(await browser.evaluate(() => window.scrollY)).toBe(
        scrollBeforeTab,
      );
    });
  }
});
