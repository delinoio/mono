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
// A name without break opportunities after its prefix.
const LONG_NAME = `Billing QA Café – ${"N".repeat(80)}`;

async function intercept(browser: Browser, appOrigin: string) {
  await seedFixtureSession(browser, appOrigin);
  const responses: Record<string, Uint8Array> = {
    GetBillingAccount: toBinary(
      GetBillingAccountResponseSchema,
      create(GetBillingAccountResponseSchema, {
        billingAccount: {
          billingAccountId: ACCOUNT_ID,
          name: LONG_NAME,
          callerRole: BillingAccountRole.OWNER,
        },
      }),
    ),
  };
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
    const method = new URL(route.request.url).pathname.split("/").pop()!;
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body: responses[method] ?? new Uint8Array(),
    });
  });
}

const pageOverflow = (browser: Browser) =>
  browser.evaluate(
    () =>
      document.documentElement.scrollWidth -
      document.documentElement.clientWidth,
  );

describe("narrow account layouts", () => {
  for (const section of [
    "usage",
    "organizations",
    "members",
    "invoices",
    "settings",
  ]) {
    test(`wraps a long billing account name in the ${section} breadcrumb`, async ({
      app,
      browser,
    }) => {
      await intercept(browser, app.baseUrl);
      await browser.setViewport({ width: 320, height: 640 });
      await app.open(`${ACCOUNT_PATH}/${section}`);
      await expect(browser.locator("p.breadcrumb a")).toHaveText(LONG_NAME);
      await expect.poll(() => pageOverflow(browser)).toBe(0);
      await app.screenshot(`breadcrumb-${section}-320px`);
    });
  }
});
