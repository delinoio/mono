// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN } from "./fixture-session.ts";
import { stubLogto } from "./logto-stub.ts";

const CONSOLE_ORIGIN = "https://console.test";
const CONSOLE_BILLING = `${CONSOLE_ORIGIN}/orgs/acme/ownsand/settings`;
const CONSOLE_HEADING = "Console Billing settings";
const ACCOUNTS_BILLING_LINK = "Accounts Billing";

describe("entry sign-in history", () => {
  test("returns to the Console billing settings in one Back after the first handoff", async ({
    app,
    browser,
    screen,
  }) => {
    const logto = await stubLogto(browser);
    logto.release(200);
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
        body: new Uint8Array(),
      });
    });
    await browser.route(`${CONSOLE_ORIGIN}/**`, async (route) => {
      await route.fulfill({
        contentType: "text/html",
        body: `<!doctype html><html><body><h1>${CONSOLE_HEADING}</h1><a href="${app.baseUrl}/billing">${ACCOUNTS_BILLING_LINK}</a></body></html>`,
      });
    });

    await browser.goto(CONSOLE_BILLING);
    await expect(
      screen.getByRole("heading", { name: CONSOLE_HEADING, level: 1 }),
    ).toBeVisible();
    await screen.getByRole("link", { name: ACCOUNTS_BILLING_LINK }).click();
    await expect(
      screen.getByRole("heading", { name: "Billing accounts", level: 1 }),
    ).toBeVisible();
    expect(await browser.url()).toBe(`${app.baseUrl}/billing`);

    await browser.back();
    await expect.poll(() => browser.url()).toBe(CONSOLE_BILLING);
    await expect(
      screen.getByRole("heading", { name: CONSOLE_HEADING, level: 1 }),
    ).toBeVisible();

    // A repeat visit in the same browser already has the session.
    await screen.getByRole("link", { name: ACCOUNTS_BILLING_LINK }).click();
    await expect(
      screen.getByRole("heading", { name: "Billing accounts", level: 1 }),
    ).toBeVisible();
    await browser.back();
    await expect.poll(() => browser.url()).toBe(CONSOLE_BILLING);
  });
});
