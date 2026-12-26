// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("in-app browser", () => {
  test("continues to Accounts when the user dismisses the browser prompt", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "Android Instagram",
      });
    });
    await app.open("/?test=1");

    const dialog = screen.getByRole("dialog", "Open in browser");
    await dialog.getByRole("button", "Continue here").press("Escape");

    await expect(dialog).toBeHidden();
    await expect(screen.getByRole("main")).toBeVisible();
    await expect(browser).toHaveURL("/?test=1");
  });
});
