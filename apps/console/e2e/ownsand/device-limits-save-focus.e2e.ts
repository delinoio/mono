// SPDX-License-Identifier: Apache-2.0
// A rejected device limits save moves keyboard focus to the invalid field, so
// the focused control stays in view at a short viewport after the inline error
// and the validation toast appear.
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { useModuleFixture } from "../mock/module.ts";

const ACME = "0193a000-0000-7000-8000-000000000001";
const BUILD_BOX = "0193a000-0000-7000-8000-0000000000d1";
const DETAIL = `/orgs/${ACME}/devices/${BUILD_BOX}`;
const DISK_ERROR =
  "Disk limit must be a whole number from 0 to 9223372036854775807.";

type FocusLayout = {
  focused: boolean;
  value: string;
  ariaInvalid: string | null;
  height: number;
  top: number;
  bottom: number;
  innerHeight: number;
  visible: boolean;
};

/** Measures the focused element against the visible viewport. */
function focusLayout(browser: Browser): Promise<FocusLayout> {
  return browser.evaluate(() => {
    const active = document.activeElement;
    if (!(active instanceof HTMLElement)) {
      return {
        focused: false,
        value: "",
        ariaInvalid: null,
        height: 0,
        top: 0,
        bottom: 0,
        innerHeight: window.innerHeight,
        visible: false,
      };
    }
    const box = active.getBoundingClientRect();
    return {
      focused: true,
      value: active instanceof HTMLInputElement ? active.value : "",
      ariaInvalid: active.getAttribute("aria-invalid"),
      height: box.height,
      top: box.top,
      bottom: box.bottom,
      innerHeight: window.innerHeight,
      visible:
        box.width > 0 &&
        box.height > 0 &&
        box.top >= -0.5 &&
        box.bottom <= window.innerHeight + 0.5 &&
        box.left >= -0.5 &&
        box.right <= window.innerWidth + 0.5,
    };
  });
}

describe("device limits save focus", () => {
  useModuleFixture("ownsand");

  for (const { width, height } of [
    { width: 320, height: 256 },
    { width: 340, height: 280 },
  ]) {
    test(`keeps the invalid disk field focused and visible at ${width}x${height}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height });
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await app.open(DETAIL);

      const disk = screen.getByLabel("Disk limit (GiB)");
      const notifications = screen.getByRole("region", "Notifications");
      await expect(disk).toHaveValue("500");
      await browser.evaluate(() => {
        sessionStorage.setItem(
          "ownsand-e2e-tracked-mutation",
          "ReplaceDeviceLimits",
        );
        return true;
      });

      await disk.fill("-1");
      await browser.keyboard.press("Tab");
      await browser.keyboard.press("Tab");
      await browser.keyboard.press("Enter");

      await expect(disk).toHaveValue("-1");
      await expect(disk).toHaveAttribute("aria-invalid", "true");
      await expect(
        screen.getByRole("region", "Limits").getByText(DISK_ERROR),
      ).toBeVisible();
      await expect(notifications.getByText(DISK_ERROR)).toBeVisible();
      await expect(notifications.getByText(DISK_ERROR)).toBeHidden({
        timeout: 10_000,
      });

      await expect(disk).toBeFocused();
      const layout = await focusLayout(browser);
      await app.screenshot(`device-limits-save-focus-${width}x${height}`);
      expect(layout, `${width}x${height} focus layout`).toMatchObject({
        focused: true,
        value: "-1",
        ariaInvalid: "true",
        visible: true,
        innerHeight: height,
      });
      expect(layout.height).toBeGreaterThan(0);
      expect(
        await browser.evaluate(
          () =>
            (
              JSON.parse(
                sessionStorage.getItem(
                  "ownsand-e2e-resource-mutation-inputs",
                ) ?? "[]",
              ) as string[]
            ).length,
        ),
      ).toBe(0);
    });
  }
});
