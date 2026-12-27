// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import type {} from "./billing-top-up-credit-poll.fixture.tsx";

describe("balance after a manual top-up", () => {
  test("shows a credit that posts after the accepted charge without interaction", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-top-up-credit-poll.html");
    const balance = screen.getByRole("region", "Balance");
    await expect(balance).toContainText("12,345.678 credits");
    const grants = screen.getByRole("list", "Credit grants");
    await expect(grants.getByRole("listitem")).toHaveCount(2);

    await balance.getByRole("button", "Top up").click();
    await screen
      .getByRole("dialog")
      .getByRole("button", "Top up", { exact: true })
      .click();
    await expect(screen.getByRole("dialog").getByRole("alert")).toBeHidden();
    // The fake webhook posts the credit 4 s after the charge, so the read at
    // acceptance returned the old balance. The 10-second interval shows it.
    await expect(balance).toContainText("12,345.678 credits");
    await app.screenshot("top-up-accepted-before-credit");
    await expect(balance).toContainText("37,345.678 credits", {
      timeout: 20_000,
    });
    await expect(grants.getByRole("listitem")).toHaveCount(3);
    await app.screenshot("top-up-credit-shown");
    expect(
      await browser.evaluate(() =>
        window.topUpCreditPollFixture.reads("CreateTopUp"),
      ),
    ).toBe(1);
  });
});
