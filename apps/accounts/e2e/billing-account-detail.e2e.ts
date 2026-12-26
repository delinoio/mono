// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForDialogExit } from "./dialog-exit.ts";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const ACCOUNT_NAME = "Acme Robotics";
const READ_ERROR = "Something went wrong. Try again.";

async function interceptAccount(
  browser: Browser,
  appOrigin: string,
  incompleteRead: number,
) {
  await seedFixtureSession(browser, appOrigin);
  let reads = 0;
  const accountResponse = toBinary(
    GetBillingAccountResponseSchema,
    create(GetBillingAccountResponseSchema, {
      billingAccount: {
        billingAccountId: ACCOUNT_ID,
        name: ACCOUNT_NAME,
        callerRole: BillingAccountRole.ADMIN,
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
    const isAccountRead = route.request.url.endsWith("/GetBillingAccount");
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body:
        isAccountRead && ++reads !== incompleteRead
          ? accountResponse
          : new Uint8Array(),
    });
  });
  return () => reads;
}

describe("billing account detail replies", () => {
  test("shows a retry and billing list link for an incomplete first read", async ({
    app,
    browser,
    screen,
  }) => {
    const reads = await interceptAccount(browser, app.baseUrl, 1);
    await app.open(ACCOUNT_PATH);
    const retry = screen.getByRole("button", "Try again");

    await expect(screen.getByText(READ_ERROR)).toBeVisible();
    await expect(
      screen.getByRole("link", "Go to your billing accounts"),
    ).toHaveAttribute("href", "/billing");
    await app.screenshot("incomplete-first-read");

    await retry.click();
    await expect(screen.getByRole("heading", ACCOUNT_NAME)).toBeVisible();
    await expect(screen.getByText(READ_ERROR)).toHaveCount(0);
    expect(reads()).toBe(2);
    await app.screenshot("first-read-recovered");
  });

  test("preserves the selected section and open dialog after an incomplete refresh", async ({
    app,
    browser,
    screen,
  }) => {
    const reads = await interceptAccount(browser, app.baseUrl, 2);
    await app.open(ACCOUNT_PATH);
    const nav = screen.getByRole("navigation", "Billing account sections");
    const members = nav.getByRole("link", "Members");
    await members.click();
    await screen.getByRole("button", "Invite by email").click();
    const dialog = screen.getByRole("dialog", "Invite by email");
    const email = dialog.getByRole("textbox", "Email");
    await email.fill("new@example.com");

    await browser.evaluate(async () => {
      const now = Date.now;
      // Make the cached account stale for the window-focus refetch.
      Date.now = () => now() + 11_000;
      try {
        window.dispatchEvent(new Event("visibilitychange"));
        await Promise.resolve();
      } finally {
        Date.now = now;
      }
      return null;
    });

    await expect(screen.getByText(READ_ERROR)).toBeVisible();
    await expect(screen.getByRole("link", ACCOUNT_NAME)).toBeVisible();
    await expect(dialog).toBeVisible();
    await expect(email).toHaveValue("new@example.com");
    await app.screenshot("incomplete-refresh-open-dialog");

    await browser.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await waitForDialogExit(browser);
    await expect(members).toHaveAttribute("aria-current", "page");
    await screen.getByRole("button", "Try again").click();
    await expect.poll(reads).toBe(3);
    await expect(screen.getByText(READ_ERROR)).toHaveCount(0);
    await expect(screen.getByRole("link", ACCOUNT_NAME)).toBeVisible();
    await expect(members).toHaveAttribute("aria-current", "page");
    await app.screenshot("refresh-recovered");
  });
});
