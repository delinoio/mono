// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_KEY_DISPLAY_FIXTURE,
  SHORT_LIVED_KEY_NAME,
  SPACED_KEY_IDS,
} from "../../../../packages/console-sandrun/e2e/api-key-display-fixture.ts";

describe("personal API key display", () => {
  test("shows the key ID of names that differ only by whitespace and expires a key in place", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, API_KEY_DISPLAY_FIXTURE);
    await app.open("/orgs/acme/sandrun/api-keys");

    const list = screen.getByRole("list", "Personal API keys");
    for (const apiKeyId of SPACED_KEY_IDS) {
      await expect(list.getByText(`Key ID: ${apiKeyId}`)).toBeVisible();
    }
    await app.screenshot("api-keys-whitespace-names-show-key-ids");

    // The short-lived key stays in the Active filter until its expiry passes,
    // then leaves it without a reload.
    await screen.getByRole("radio", "Active").tap();
    const shortLived = list
      .getByRole("listitem")
      .filter({ hasText: SHORT_LIVED_KEY_NAME });
    await expect(shortLived).toContainText(`${SHORT_LIVED_KEY_NAME} · Active`);
    await app.screenshot("api-keys-active-filter-before-expiry");
    await expect(shortLived).toHaveCount(0);
    await app.screenshot("api-keys-active-filter-after-expiry");

    await screen.getByRole("radio", "All keys").tap();
    await expect(shortLived).toContainText(`${SHORT_LIVED_KEY_NAME} · Expired`);
    await app.screenshot("api-keys-all-filter-after-expiry");
  });
});
