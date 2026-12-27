// SPDX-License-Identifier: Apache-2.0
import type { Browser } from "@e2e-dev/web";
import { expect } from "e2e";

// After a resize, the desktop account controls can still widen the document
// until React handles the media query change. The account button marks the
// compact layout in every language.
export async function waitForCompactTopBar(browser: Browser) {
  await expect(
    browser.locator(".console-mobile-account-trigger"),
  ).toBeVisible();
}
