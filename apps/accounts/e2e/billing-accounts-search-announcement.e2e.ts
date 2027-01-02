// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const NO_MATCHES = "No billing accounts match your search";
const accounts = [
  {
    billingAccountId: "0193a1b2-0000-7000-8000-000000000001",
    name: "Test one",
    callerRole: BillingAccountRole.OWNER,
  },
  {
    billingAccountId: "0193a1b2-0000-7000-8000-000000000002",
    name: "Another",
    callerRole: BillingAccountRole.OWNER,
  },
];

async function interceptBilling(browser: Browser, appOrigin: string) {
  await seedFixtureSession(browser, appOrigin);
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
    const method = new URL(route.request.url).pathname.split("/").pop() ?? "";
    const body =
      method === "ListBillingAccounts"
        ? toBinary(
            ListBillingAccountsResponseSchema,
            create(ListBillingAccountsResponseSchema, {
              billingAccounts: accounts,
            }),
          )
        : new Uint8Array();
    await route.fulfill({ contentType: "application/proto", headers, body });
  });
}

describe("billing account search announcements", () => {
  for (const width of [1280, 320]) {
    test(`announces no matches without moving focus at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await interceptBilling(browser, app.baseUrl);
      await app.open("/billing");

      const rows = screen
        .getByRole("list", "Billing accounts")
        .getByRole("listitem");
      await expect(rows).toHaveCount(2);
      const search = screen.getByRole("searchbox", "Search billing accounts");
      await search.focus();
      await expect(search).toBeFocused();
      const liveTexts = () =>
        browser.evaluate(() =>
          Array.from(
            document.querySelectorAll(
              'main [role="status"], main [role="alert"]',
            ),
          )
            .map((element) => element.textContent?.trim() ?? "")
            .filter((text) => text !== ""),
        );
      expect(await liveTexts()).toEqual([]);

      await search.fill("Missing");
      await expect(rows).toHaveCount(0);
      await expect(screen.getByText(NO_MATCHES)).toBeVisible();
      expect(await liveTexts()).toEqual([NO_MATCHES]);
      await expect(search).toBeFocused();

      await search.fill("Test");
      await expect(screen.getByRole("link", /Test one/)).toBeVisible();
      await expect(screen.getByRole("link", /Another/)).toHaveCount(0);
      expect(await liveTexts()).toEqual([]);
      await expect(search).toBeFocused();

      await search.fill("");
      await expect(rows).toHaveCount(2);
      await expect(screen.getByRole("link", /Test one/)).toBeVisible();
      await expect(screen.getByRole("link", /Another/)).toBeVisible();
      expect(await liveTexts()).toEqual([]);
      await expect(search).toBeFocused();
    });
  }
});
