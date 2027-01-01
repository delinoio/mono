// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

// A type alias, not an interface, so the object is a JSON value that
// `browser.evaluate` can return.
type FilterFocusView = {
  /** The visible text of the focused control, or empty when focus is outside. */
  label: string;
  /** The focused radio is checked. */
  checked: boolean;
  /** The whole box of the focused control is inside the viewport. */
  visible: boolean;
  top: number;
  bottom: number;
  viewport: number;
};

/** Reports where the focused control sits in the viewport. */
function focusedFilterView(): FilterFocusView {
  const active = document.activeElement;
  if (!(active instanceof HTMLElement)) {
    return {
      label: "",
      checked: false,
      visible: false,
      top: 0,
      bottom: 0,
      viewport: window.innerHeight,
    };
  }
  const box = active.getBoundingClientRect();
  return {
    label: active.textContent?.trim() ?? "",
    checked: active.getAttribute("aria-checked") === "true",
    visible:
      box.top >= -0.5 &&
      box.bottom <= window.innerHeight + 0.5 &&
      box.left >= -0.5 &&
      box.right <= window.innerWidth + 0.5,
    top: box.top,
    bottom: box.bottom,
    viewport: window.innerHeight,
  };
}

describe("session filter focus in a short viewport", () => {
  for (const width of [320, 375, 1024]) {
    test(`keeps the focused All sessions filter visible at ${width} by 470`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 470 });
      await app.open("/");
      await browser.evaluate(() => {
        sessionStorage.setItem("sandcrew.mock-empty-mine-sessions", "true");
        return null;
      });
      await app.open("/orgs/acme/sandcrew/sessions");

      const mine = screen.getByRole("radio", { name: "My sessions" });
      await expect(mine).toBeChecked();
      await expect(screen.getByText("You have no sessions yet")).toBeVisible();
      // The first watch response reconciles the empty My sessions list.
      await expect(screen.getByText("Live")).toBeVisible();
      // Later, the replacement watch changes a row when it registers.
      await browser.evaluate(() => {
        sessionStorage.setItem("sandcrew.mock-session-refresh", "cached-list");
        return null;
      });

      await mine.focus();
      await browser.keyboard.press("ArrowRight");
      const all = screen.getByRole("radio", { name: "All sessions" });
      await expect(all).toBeFocused();
      await expect(all).toBeChecked();
      await expect(screen.getByText("Active sessions")).toBeVisible();
      await expect(screen.getByRole("list", "Sessions")).toBeVisible();

      const afterRows = await browser.evaluate(focusedFilterView);
      expect(afterRows.label).toBe("All sessions");
      expect(afterRows.checked).toBe(true);
      expect(afterRows.viewport).toBe(470);
      expect(afterRows.visible).toBe(true);

      // The replacement watch's first frame reconciles the list once more.
      await expect(
        screen.getByRole("link", { name: /^Updated before registration ·/ }),
      ).toBeVisible();
      await expect(all).toBeFocused();
      const afterWatch = await browser.evaluate(focusedFilterView);
      expect(afterWatch.label).toBe("All sessions");
      expect(afterWatch.checked).toBe(true);
      expect(afterWatch.visible).toBe(true);

      await browser.keyboard.press("ArrowLeft");
      await expect(mine).toBeFocused();
      await expect(mine).toBeChecked();
      const afterReturn = await browser.evaluate(focusedFilterView);
      expect(afterReturn.label).toBe("My sessions");
      expect(afterReturn.checked).toBe(true);
      expect(afterReturn.visible).toBe(true);
    });
  }
});
