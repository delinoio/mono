// SPDX-License-Identifier: Apache-2.0
import type { WebFixtures } from "@e2e-dev/web";
import { expect } from "e2e";

type ShortcutProbe = typeof window & { searchShortcutHandled?: boolean };

// Press the search shortcut once Rspress has installed its listener.
//
// Rspress registers the shortcut listener only after hydration, which
// finishes after the load event that `app.open` waits for. The server
// rendered trigger is visible before then, and a key press that arrives
// earlier is lost. The listener cancels the press it handles, so repeat the
// press until a bubbling listener on window sees a canceled event. Counting
// only handled presses keeps the shortcut from toggling the dialog open and
// closed.
export async function pressSearchShortcut(browser: WebFixtures["browser"]) {
  await browser.evaluate(() => {
    const probe = window as ShortcutProbe;
    probe.searchShortcutHandled = false;
    window.addEventListener("keydown", (event) => {
      if (event.code === "KeyK" && event.defaultPrevented) {
        probe.searchShortcutHandled = true;
      }
    });
    return true;
  });
  await expect
    .poll(async () => {
      await browser.keyboard.press("ControlOrMeta+k");
      return browser.evaluate(
        () => (window as ShortcutProbe).searchShortcutHandled ?? false,
      );
    })
    .toBe(true);
}
