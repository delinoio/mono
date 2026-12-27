// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;

async function interceptAccount(browser: Browser, appOrigin: string) {
  await seedFixtureSession(browser, appOrigin);
  const accountResponse = toBinary(
    GetBillingAccountResponseSchema,
    create(GetBillingAccountResponseSchema, {
      billingAccount: {
        billingAccountId: ACCOUNT_ID,
        name: "Acme Robotics",
        callerRole: BillingAccountRole.OWNER,
      },
    }),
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
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body: route.request.url.endsWith("/GetBillingAccount")
        ? accountResponse
        : new Uint8Array(),
    });
  });
}

describe("phone navigation strip", () => {
  for (const [label, path] of [
    ["Settings", `${ACCOUNT_PATH}/settings`],
    ["Overview", ACCOUNT_PATH],
    ["Preferences", "/account/preferences"],
  ] as const) {
    test(`shows the selected ${label} item on a page load`, async ({
      app,
      browser,
    }) => {
      await interceptAccount(browser, app.baseUrl);
      await browser.setViewport({ width: 320, height: 640 });
      await app.open(path);
      await expect(
        browser.locator('.dui-sidebar a[aria-current="page"]'),
      ).toContainText(label);
      await expect
        .poll(() =>
          browser.evaluate(() => {
            const link = document.querySelector(
              '.dui-sidebar a[aria-current="page"]',
            );
            const bounds = link?.getBoundingClientRect();
            return bounds !== undefined
              ? bounds.left >= 0 && bounds.right <= window.innerWidth
              : false;
          }),
        )
        .toBe(true);
      expect(await browser.evaluate(() => window.scrollY)).toBe(0);
      await app.screenshot(`phone-navigation-${label.toLowerCase()}`);
    });
  }
});
