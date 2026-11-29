// SPDX-License-Identifier: Apache-2.0
import type { Browser } from "@e2e-dev/web";
import { expect } from "e2e";

/**
 * Waits until every UI SDK modal has finished its exit.
 *
 * A closing `Dialog` or `AlertDialog` leaves the accessibility tree at once,
 * so `toBeHidden()` on the dialog passes, but its backdrop stays mounted until
 * the exit transition ends. While a modal layer exits, the UI SDK layer
 * manager consumes a press over the backdrop area and swallows the click that
 * follows. This prevents click-through, so it is intended product behavior.
 * The backdrop covers the whole page, so a tap anywhere in that window reports
 * success but does nothing: a link does not navigate and a button does not
 * open its dialog.
 *
 * Call this after a dialog closes and before the next tap outside it.
 */
export async function waitForDialogExit(browser: Browser) {
  await expect(browser.locator(".dui-dialog-backdrop")).toHaveCount(0);
}
