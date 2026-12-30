// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const settings = "/orgs/acme/ownsand/settings?tab=billing";

/** Lets the status query become stale, as it is after ten seconds. */
function waitUntilStale() {
  return new Promise<boolean>((resolve) =>
    setTimeout(() => resolve(true), 10_500),
  );
}

describe("billing section", () => {
  test("hides the phase badge after a terminal status error", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-billing-status-seed", "blocked");
      sessionStorage.setItem("ownsand-e2e-billing-status-result", "allowed");
      return true;
    });
    await app.open(settings);
    const section = screen.getByRole("region", "Billing");
    await expect(section.getByText("Active")).toBeVisible();
    await app.screenshot("billing-badge-before");

    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-billing-status-result", "5");
      return true;
    });
    // Leave and re-enter the section: the mounted status query is stale then,
    // so it refetches and the mock now answers `not_found`.
    await browser.evaluate(waitUntilStale);
    await screen.getByRole("link", "Enrollment tokens").tap();
    await screen.getByRole("link", "Settings").tap();
    await screen.getByRole("radio", "Billing & Usage").tap();
    await expect(
      section.getByText(
        "This item was not found, or you no longer have access to it.",
      ),
    ).toBeVisible();
    await expect(section.getByText("Active")).toBeHidden();
    await app.screenshot("billing-badge-after");
  });

  test("recovers from an account change between reads with Try again", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-billing-account-relinked", "true");
      return true;
    });
    await app.open(settings);
    const section = screen.getByRole("region", "Billing");
    const retry = section.getByRole("button", "Try again");
    await expect(retry).toBeVisible();
    await app.screenshot("billing-mismatch-before-retry");

    await retry.tap();
    await expect(section.getByText("Research lab credits")).toBeVisible();
    await expect(retry).toBeHidden();
    await app.screenshot("billing-mismatch-after-retry");
  });

  test("underlines the Accounts link in the guidance without hover", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await app.open(settings);
    const section = screen.getByRole("region", "Billing");
    await expect(section.getByText("Active")).toBeVisible();
    const decoration = () =>
      browser.evaluate(() => {
        const link = document.querySelector(".muted .inline-link");
        if (!link) return "missing";
        return getComputedStyle(link).textDecorationLine;
      });
    expect(await decoration()).toBe("underline");
    await app.screenshot("billing-accounts-link-underline");
  });
});
