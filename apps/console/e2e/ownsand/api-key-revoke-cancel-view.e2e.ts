// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  FIRST_KEY_ID,
  LONG_KEY_NAME,
  LONG_KEY_PREFIX,
} from "../../products/ownsand/e2e/api-key-collision-fixture.ts";

const revokeLabel = `Revoke API key ${LONG_KEY_NAME} (${LONG_KEY_PREFIX}), key ID ${FIRST_KEY_ID}`;
const dialogTitle = `Revoke ${LONG_KEY_NAME}?`;

// A type alias, not an interface, so the object is a JSON value that
// `browser.evaluate` can return.
type DialogFocusView = {
  /** The visible text of the focused control, or empty when focus is outside. */
  focused: string;
  /** The whole box of the focused control is inside the panel and viewport. */
  visible: boolean;
  /** The panel is taller than its scrollport, so its control can scroll. */
  scrollable: boolean;
  panelScrollTop: number;
};

/**
 * Waits until the dialog panel stops moving and reports where the focused
 * control sits inside it. Evaluated in the page, so it cannot capture local
 * variables.
 */
async function settledFocusView(): Promise<DialogFocusView> {
  const panel = document.querySelector<HTMLElement>(".dui-dialog-content");
  if (panel === null) {
    return {
      focused: "",
      visible: false,
      scrollable: false,
      panelScrollTop: 0,
    };
  }
  for (let still = 0; still < 2;) {
    await new Promise((resolve) => requestAnimationFrame(resolve));
    const moving = panel
      .getAnimations({ subtree: true })
      .some((animation) => animation.playState !== "finished");
    still = moving ? 0 : still + 1;
  }
  const active = document.activeElement as HTMLElement | null;
  const box = active?.getBoundingClientRect();
  const port = panel.getBoundingClientRect();
  const visible =
    active !== null &&
    box !== undefined &&
    panel.contains(active) &&
    box.top >= Math.max(port.top, 0) - 0.5 &&
    box.bottom <= Math.min(port.bottom, window.innerHeight) + 0.5 &&
    box.left >= Math.max(port.left, 0) - 0.5 &&
    box.right <= Math.min(port.right, window.innerWidth) + 0.5;
  return {
    focused: active?.textContent?.trim() ?? "",
    visible,
    scrollable: panel.scrollHeight > panel.clientHeight,
    panelScrollTop: panel.scrollTop,
  };
}

describe("API key revocation confirmation in a short viewport", () => {
  for (const viewport of [
    { width: 320, height: 320 },
    { width: 640, height: 256 },
  ]) {
    test(`keeps the focused Cancel button visible at ${viewport.width} by ${viewport.height}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-api-key-collision", "long");
        return null;
      });
      await browser.setViewport(viewport);
      await app.open("/orgs/acme/ownsand/api-keys");

      const revoke = screen.getByRole("button", revokeLabel);
      await revoke.focus();
      await browser.keyboard.press("Enter");
      const dialog = screen.getByRole("alertdialog", dialogTitle);
      const cancel = dialog.getByRole("button", "Cancel");
      await expect(cancel).toBeFocused();
      const initial = await browser.evaluate(settledFocusView);
      await app.screenshot(
        `api-key-revoke-cancel-${viewport.width}x${viewport.height}-initial`,
      );
      expect(initial.scrollable).toBe(true);
      expect(initial.panelScrollTop).toBeGreaterThan(0);
      expect(initial.focused).toBe("Cancel");
      expect(initial.visible).toBe(true);

      await browser.keyboard.press("Tab");
      await expect(dialog.getByRole("button", "Revoke key")).toBeFocused();
      await browser.keyboard.press("Shift+Tab");
      await expect(cancel).toBeFocused();
      const cycled = await browser.evaluate(settledFocusView);
      await app.screenshot(
        `api-key-revoke-cancel-${viewport.width}x${viewport.height}-cycled`,
      );
      expect(cycled.focused).toBe("Cancel");
      expect(cycled.visible).toBe(initial.visible);
    });
  }
});
