// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  FIRST_KEY_ID,
  KEY_PREFIX,
  SECOND_KEY_ID,
} from "../../../../packages/console-ownsand/e2e/api-key-collision-fixture.ts";

const revokeLabel = `Revoke API key Build Corp (${KEY_PREFIX})`;

describe("API key names that differ only by whitespace", () => {
  test("identify each key by ID in the rows and the confirmation", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-api-key-collision", "true");
      sessionStorage.setItem("ownsand-e2e-api-key-names", "whitespace");
      return null;
    });
    await app.open("/orgs/acme/ownsand/api-keys");
    await expect(screen.getByText(FIRST_KEY_ID)).toBeVisible();
    await expect(screen.getByText(SECOND_KEY_ID)).toBeVisible();
    await app.screenshot("api-key-whitespace-rows");

    await screen
      .getByRole("button", `${revokeLabel}, key ID ${SECOND_KEY_ID}`)
      .tap();
    const dialog = screen.getByRole("alertdialog");
    await expect(dialog.getByText(SECOND_KEY_ID)).toBeVisible();
    await expect(dialog.getByText(FIRST_KEY_ID)).toHaveCount(0);
    await app.screenshot("api-key-whitespace-confirmation");
  });
});
