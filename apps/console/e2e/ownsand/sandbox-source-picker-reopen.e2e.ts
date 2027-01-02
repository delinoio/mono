// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { SOURCE_PICKER_REOPEN_FIXTURE } from "../../products/ownsand/e2e/source-picker-reopen-fixture.ts";

type OptionView = {
  text: string;
  focused: boolean;
  highlighted: boolean;
  inMenu: boolean;
  centerHit: boolean;
  scrollTop: number;
};

async function settledOptionView(
  browser: Browser,
  settleMs = 0,
): Promise<OptionView> {
  return browser.evaluate(async (delay) => {
    const menu = document.querySelector<HTMLElement>(".dui-select-content");
    const empty: OptionView = {
      text: "",
      focused: false,
      highlighted: false,
      inMenu: false,
      centerHit: false,
      scrollTop: 0,
    };
    if (!menu) return empty;
    for (let still = 0; still < 2;) {
      await new Promise((resolve) => requestAnimationFrame(resolve));
      const moving = menu
        .getAnimations({ subtree: true })
        .some((animation) => animation.playState !== "finished");
      still = moving ? 0 : still + 1;
    }
    if (delay > 0) {
      await new Promise((resolve) => setTimeout(resolve, delay));
    }
    const active = document.activeElement;
    if (!(active instanceof HTMLElement)) return empty;
    if (active.getAttribute("role") !== "option") return empty;
    const box = active.getBoundingClientRect();
    const menuBox = menu.getBoundingClientRect();
    const hit = document.elementFromPoint(
      box.left + box.width / 2,
      box.top + box.height / 2,
    );
    return {
      text: active.textContent?.trim() ?? "",
      focused: document.activeElement === active,
      highlighted: active.hasAttribute("data-highlighted"),
      inMenu:
        box.top >= menuBox.top - 0.5 &&
        box.bottom <= menuBox.bottom + 0.5 &&
        box.left >= menuBox.left - 0.5 &&
        box.right <= menuBox.right + 0.5,
      centerHit: hit instanceof Element && active.contains(hit),
      scrollTop: menu.scrollTop,
    };
  }, settleMs);
}

describe("source picker reopen", () => {
  for (const width of [320, 390]) {
    test(`shows the selected source when reopening the scrolled picker at ${width}x470`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 470 });
      await app.open("/");
      await browser.evaluate((fixture) => {
        sessionStorage.setItem(fixture, "true");
        return true;
      }, SOURCE_PICKER_REOPEN_FIXTURE);
      await app.open("/orgs/acme/ownsand/sandboxes");
      await screen.getByRole("button", "Create sandbox").tap();
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      const source = dialog.getByRole("combobox", "Source");
      await expect(source).toBeVisible();

      await source.focus();
      await browser.keyboard.press("Enter");
      const popup = browser.locator(".dui-select-content");
      await expect(popup).toBeVisible();
      await expect(browser.locator('[role="option"]')).toHaveCount(46);
      const first = await settledOptionView(browser);
      expect(first.text).toBe("Linux base image");
      expect(first.focused).toBe(true);
      expect(first.highlighted).toBe(true);
      expect(first.inMenu).toBe(true);
      expect(first.centerHit).toBe(true);

      await browser.keyboard.press("End");
      const last = await settledOptionView(browser);
      expect(last.text).toMatch(/^Snapshot /);
      expect(last.focused).toBe(true);
      expect(last.highlighted).toBe(true);

      await browser.keyboard.press("Escape");
      await expect(popup).toBeHidden();
      await expect(source).toHaveText("Linux base image");
      await expect(source).toBeFocused();

      await browser.keyboard.press("Enter");
      await expect(popup).toBeVisible();
      const reopened = await settledOptionView(browser, 650);
      expect(reopened.text).toBe("Linux base image");
      expect(reopened.focused).toBe(true);
      expect(reopened.highlighted).toBe(true);
      expect(reopened.inMenu, JSON.stringify(reopened)).toBe(true);
      expect(reopened.centerHit, JSON.stringify(reopened)).toBe(true);
      expect(
        await browser.evaluate(() =>
          Number(
            sessionStorage.getItem(
              "ownsand-e2e-source-picker-reopen-creates",
            ) ?? "0",
          ),
        ),
      ).toBe(0);
      await browser.keyboard.press("Escape");
      await expect(popup).toBeHidden();
      await source.tap();
      await expect(popup).toBeVisible();
      const tapped = await settledOptionView(browser, 650);
      expect(tapped.text).toBe("Linux base image");
      expect(tapped.focused).toBe(true);
      expect(tapped.highlighted).toBe(true);
      expect(tapped.inMenu, JSON.stringify(tapped)).toBe(true);
      expect(tapped.centerHit, JSON.stringify(tapped)).toBe(true);
      await app.screenshot(`source-picker-reopen-${width}`);
    });
  }
});
