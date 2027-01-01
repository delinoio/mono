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
const SELECTED_LINK = '.dui-sidebar a[aria-current="page"]';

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

async function expectSelectedLinkInView(browser: Browser, label: string) {
  await expect(browser.locator(SELECTED_LINK)).toContainText(label);
  await expect
    .poll(() =>
      browser.evaluate((selector) => {
        const link = document.querySelector(selector);
        const strip = link?.closest(".dui-sidebar-groups");
        if (!link || !strip) return false;
        const item = link.getBoundingClientRect();
        const visible = strip.getBoundingClientRect();
        // Scroll offsets can round to a whole CSS pixel.
        return (
          item.left >= Math.max(0, visible.left - 1) &&
          item.right <= Math.min(window.innerWidth, visible.right + 1)
        );
      }, SELECTED_LINK),
    )
    .toBe(true);
  expect(await browser.evaluate(() => window.scrollY)).toBe(0);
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
      await expectSelectedLinkInView(browser, label);
      await app.screenshot(`phone-navigation-${label.toLowerCase()}`);
    });
  }

  test("keeps the selected Settings item visible as the sidebar collapses", async ({
    app,
    browser,
  }) => {
    await interceptAccount(browser, app.baseUrl);
    await browser.setViewport({ width: 1024, height: 640 });
    await app.open(`${ACCOUNT_PATH}/settings`);
    await expect(browser.locator(SELECTED_LINK)).toContainText("Settings");

    for (const width of [390, 320]) {
      await browser.setViewport({ width, height: 640 });
      await expectSelectedLinkInView(browser, "Settings");
    }

    await browser.reload();
    await expectSelectedLinkInView(browser, "Settings");
  });
});
