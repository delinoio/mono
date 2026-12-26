// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("in-app browser", () => {
  test("marks the localized LINE guide link only once", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "Android Line/14.0",
      });
    });
    await app.open("/ko/guide/introduction?tab=usage#start");

    await expect(browser).toHaveURL(
      "/ko/guide/introduction?tab=usage&openExternalBrowser=1#start",
    );
    await expect(screen.getByRole("main")).toBeVisible();
    await expect(screen.getByRole("dialog")).toHaveCount(0);
  });
});
