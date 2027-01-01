// SPDX-License-Identifier: Apache-2.0

// Appearance helpers of the theme tests of the two Rspress sites, which keep
// the same appearance switch and preference handling.
//
// `browser.evaluate` serializes the function that it receives. A function that
// runs in the page therefore must not read a value of this module: pass it as
// the argument instead.
import { expect } from "e2e";
import { computedColorAlpha } from "./contrast.ts";

type Json = string | number | boolean | null | Json[] | { [key: string]: Json };

// The parts of the e2e browser fixture that the helpers use. The repository
// root, which resolves the imports of this directory, does not depend on
// `@e2e-dev/web`, so the type is not imported from there.
interface BrowserFixture {
  evaluate<T extends Json>(fn: () => T | Promise<T>): Promise<T>;
  evaluate<T extends Json, Arg extends Json>(
    fn: (arg: Arg) => T | Promise<T>,
    arg: Arg,
  ): Promise<T>;
  emulateMedia(media: {
    readonly colorScheme?: "light" | "dark" | "no-preference";
    readonly reducedMotion?: "reduce" | "no-preference";
  }): Promise<void>;
}

export function expectVisibleOutlineColor(color: string) {
  expect(computedColorAlpha(color)).toBeGreaterThan(0);
}

// Reject only the Rspress appearance key, as a full or blocked storage does.
// Other keys keep working. The browser runs this function in the page, so it
// cannot use anything from this module.
export function rejectAppearanceWrites() {
  const setItem = Storage.prototype.setItem;
  Storage.prototype.setItem = function (key: string, value: string) {
    if (key === "rspress-theme-appearance") {
      throw new DOMException("quota exceeded", "QuotaExceededError");
    }
    return setItem.call(this, key, value);
  };
}

// Check the document and every mounted toggle, the hidden ones too, so a
// stale desktop or compact control cannot pass behind the visible one.
export async function expectEveryToggle(
  browser: BrowserFixture,
  dark: boolean,
) {
  await expect
    .poll(() =>
      browser.evaluate(() => ({
        dark: document.documentElement.classList.contains("rp-dark"),
        pressed: [
          ...new Set(
            Array.from(
              document.querySelectorAll("button.rp-switch-appearance"),
              (button) => button.getAttribute("aria-pressed"),
            ),
          ),
        ],
      })),
    )
    .toEqual({ dark, pressed: [String(dark)] });
}

// Chromium reports a changed media query in a later frame. A second emulation
// can overtake the report of the first one, and the page then sees no change.
// Wait until the page has received the preference. This is for a change that
// leaves the document and the toggles as they are, so nothing else shows it.
export async function emulatePreference(
  browser: BrowserFixture,
  colorScheme: "light" | "dark",
) {
  await browser.evaluate(() => {
    window
      .matchMedia("(prefers-color-scheme: dark)")
      .addEventListener("change", (event) => {
        document.documentElement.dataset.preference = event.matches
          ? "dark"
          : "light";
      });
    return null;
  });
  await browser.emulateMedia({ colorScheme });
  await expect
    .poll(() =>
      browser.evaluate(
        () => document.documentElement.dataset.preference ?? null,
      ),
    )
    .toBe(colorScheme);
}
