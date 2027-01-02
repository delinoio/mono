// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { RUN_PAGED_KEY } from "./run-fixture.ts";

describe("SandFlow compact run picker paging", () => {
  for (const width of [320, 820]) {
    test(`returns focus to the picker after the last run page at ${width}px`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await app.open("/");
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "true");
        return null;
      }, RUN_PAGED_KEY);
      await app.open("/orgs/acme/sandflow");
      const picker = browser.locator(".sandflow-root .run-picker select");
      const options = browser.locator(
        ".sandflow-root .run-picker select option",
      );
      await expect(picker).toBeAttached();
      await expect(options).toHaveCount(20);
      const more = browser.locator(".sandflow-root .run-picker button");
      await expect(more).toBeVisible();
      await more.focus();
      await expect(more).toBeFocused();
      await browser.keyboard.press("Enter");
      await expect(more).toHaveCount(0);
      await expect(options).toHaveCount(23);
      await expect(picker).toBeFocused();
      const status = browser.locator(
        ".sandflow-root .run-picker [role=status]",
      );
      await expect(status).toHaveText("23 runs available");
      await expect(picker).toHaveAttribute("aria-describedby", /.+/);
      await browser.keyboard.press("Tab");
      const next = await browser.evaluate(() => {
        const active = document.activeElement;
        return active
          ? { tag: active.tagName, className: active.className }
          : null;
      });
      expect(next?.tag, "Tab leaves the restored picker control").not.toBe(
        "BODY",
      );
    });
  }
});
