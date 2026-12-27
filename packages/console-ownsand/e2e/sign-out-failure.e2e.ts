// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const FAILURE =
  "Shared sign-out did not start. Your Delino session may still be active.";
const RETRY = "Retry sign-out";

describe("failed shared sign-out", () => {
  for (const [name, width] of [
    ["desktop", 1280],
    ["narrow", 360],
  ] as const) {
    test(`shows the failure and a retry on the sign-in screen (${name})`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await app.open("/sign-out-failure.html");
      await screen.getByRole("button", "Sign out").tap();

      // The SDK cleared the local session, so the sign-in screen shows.
      const html = browser.locator("html");
      await expect(screen.getByText(FAILURE)).toBeVisible();
      await expect(
        screen.getByRole("button", "Sign in with Delino"),
      ).toBeVisible();
      await expect(html).toHaveAttribute("data-sign-out-attempts", "1");
      await app.screenshot(`sign-out-failed-${name}`);

      await screen.getByRole("button", RETRY).tap();
      await expect(html).toHaveAttribute("data-sign-out-attempts", "2");
      await expect(html).toHaveAttribute(
        "data-sign-out-redirect-uri",
        app.baseUrl,
      );
      await expect(screen.getByText(FAILURE)).toHaveCount(0);
      await expect(screen.getByRole("button", RETRY)).toHaveCount(0);
    });
  }
});
