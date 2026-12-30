// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("billing toast action", () => {
  for (const colorScheme of ["light", "dark"] as const) {
    test(`renders white text on the accent background in ${colorScheme} mode`, async ({
      app,
      screen,
      browser,
    }) => {
      await browser.emulateMedia({ colorScheme });
      await app.open("/");
      // Start with an unlinked organization and a running sandbox.
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-billing-status-seed", "blocked");
        return true;
      });
      await app.open(
        "/orgs/acme/ownsand/sandboxes/0193a000-0000-7000-8000-0000000000a1",
      );
      await screen.getByRole("button", "Take snapshot").tap();

      const action = screen.getByRole("link", "Open billing");
      await expect(action).toBeVisible();
      await expect(action).toHaveAttribute(
        "href",
        "https://accounts.delino.io",
      );

      // The unlayered global anchor rule used to give this anchor the link
      // color, which equals the button background in light mode.
      const colors = await browser.evaluate((): string => {
        const link = Array.from(document.querySelectorAll("a")).find(
          (a) => (a.textContent ?? "").trim() === "Open billing",
        );
        if (link === undefined) {
          return "missing";
        }
        const style = getComputedStyle(link);
        return `${style.color} on ${style.backgroundColor}`;
      });
      expect(colors).toBe("rgb(255, 255, 255) on rgb(27, 100, 218)");
    });
  }
});
