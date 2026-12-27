// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";

const settings = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;

describe("billing usage at a UTC month boundary", () => {
  test("shows the new month after the boundary without a reload or a click", async ({
    app,
    browser,
    screen,
  }) => {
    // The mock API reports the UTC month of the page clock.
    await browser.clock.install({ time: Date.UTC(2026, 11, 31, 23, 59, 30) });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(
      screen.getByRole("heading", "Organizations", { level: 1 }),
    ).toBeVisible();
    await app.open(settings);

    const billing = screen.getByRole("region", "Billing");
    await expect(
      billing.getByRole("table", "Usage in December 2026 (UTC)"),
    ).toBeVisible();
    await expect(
      billing.getByText("Cost in December 2026 (UTC)"),
    ).toBeVisible();
    await app.screenshot("billing-usage-before-rollover");

    await browser.clock.runFor("01:00");

    await expect(
      billing.getByRole("table", "Usage in January 2027 (UTC)"),
    ).toBeVisible();
    await expect(billing.getByText("Cost in January 2027 (UTC)")).toBeVisible();
    await expect(billing.getByText("Cost in December 2026 (UTC)")).toBeHidden();
    await app.screenshot("billing-usage-after-rollover");
  });
});
