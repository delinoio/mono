// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

type FilterLayout = {
  focusedText: string;
  focusedChecked: string | null;
  stripLeft: number;
  stripRight: number;
  stripTop: number;
  stripBottom: number;
  scrollLeft: number;
  scrollWidth: number;
  clientWidth: number;
  ringLeft: number;
  ringRight: number;
  ringTop: number;
  ringBottom: number;
  indicatorLeft: number;
  indicatorRight: number;
  indicatorTop: number;
  indicatorBottom: number;
};

function measureFilter(browser: Browser): Promise<FilterLayout> {
  return browser.evaluate(() => {
    const strip = document.querySelector<HTMLElement>(".tabs-toolbar");
    const control = strip?.querySelector<HTMLElement>(".dui-segmented-control");
    const indicator = control?.querySelector<HTMLElement>(
      ".dui-segmented-control-indicator",
    );
    const focused = document.activeElement;
    if (!strip || !control || !indicator || !(focused instanceof HTMLElement)) {
      throw new Error("Missing focused workload filter geometry");
    }
    const stripRect = strip.getBoundingClientRect();
    const focusedRect = focused.getBoundingClientRect();
    const indicatorRect = indicator.getBoundingClientRect();
    const style = getComputedStyle(focused);
    const ring =
      (parseFloat(style.outlineWidth) || 0) +
      (parseFloat(style.outlineOffset) || 0);
    return {
      focusedText: focused.textContent ?? "",
      focusedChecked: focused.getAttribute("aria-checked"),
      stripLeft: stripRect.left,
      stripRight: stripRect.right,
      stripTop: stripRect.top,
      stripBottom: stripRect.bottom,
      scrollLeft: strip.scrollLeft,
      scrollWidth: strip.scrollWidth,
      clientWidth: strip.clientWidth,
      ringLeft: focusedRect.left - ring,
      ringRight: focusedRect.right + ring,
      ringTop: focusedRect.top - ring,
      ringBottom: focusedRect.bottom + ring,
      indicatorLeft: indicatorRect.left,
      indicatorRight: indicatorRect.right,
      indicatorTop: indicatorRect.top,
      indicatorBottom: indicatorRect.bottom,
    };
  });
}

function expectFilterRevealed(layout: FilterLayout, label: string) {
  expect(layout.focusedText).toBe(label);
  expect(layout.focusedChecked).toBe("true");
  // Sub-pixel scroll positions can leave a fraction of a pixel outside.
  const tolerance = 0.5;
  expect(layout.ringLeft).toBeGreaterThanOrEqual(layout.stripLeft - tolerance);
  expect(layout.ringRight).toBeLessThanOrEqual(layout.stripRight + tolerance);
  expect(layout.ringTop).toBeGreaterThanOrEqual(layout.stripTop - tolerance);
  expect(layout.ringBottom).toBeLessThanOrEqual(layout.stripBottom + tolerance);
  expect(layout.indicatorLeft).toBeGreaterThanOrEqual(
    layout.stripLeft - tolerance,
  );
  expect(layout.indicatorRight).toBeLessThanOrEqual(
    layout.stripRight + tolerance,
  );
  expect(layout.indicatorTop).toBeGreaterThanOrEqual(
    layout.stripTop - tolerance,
  );
  expect(layout.indicatorBottom).toBeLessThanOrEqual(
    layout.stripBottom + tolerance,
  );
}

describe("profile workload filter focus", () => {
  test("reveals the focused workload filter at both strip ends on compact Profiles", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 320, height: 844 });
    await app.open("/");
    // German labels make the workload strip wider than the 320 px content.
    await browser.evaluate(() => {
      localStorage.setItem(
        "delino.language.selection",
        JSON.stringify({ lang: "de", generation: 1 }),
      );
      return null;
    });
    await app.open("/orgs/acme/sandrun/profiles?kind=3");
    await browser.emulateMedia({ reducedMotion: "reduce" });

    const create = screen.getByRole("button", {
      name: "Runner-Profil erstellen",
    });
    await expect(create).toBeVisible();
    await create.focus();
    await expect(create).toBeFocused();

    await browser.keyboard.press("Tab");
    const session = screen.getByRole("radio", {
      name: "Entwicklungssitzung",
      exact: true,
    });
    await expect(session).toBeFocused();
    await expect(session).toBeChecked();

    const rightEnd = await measureFilter(browser);
    expect(rightEnd.scrollWidth).toBeGreaterThan(rightEnd.clientWidth);
    expectFilterRevealed(rightEnd, "Entwicklungssitzung");
    await app.screenshot("profile-workload-filter-focus-right");

    await browser.evaluate(() => {
      const strip = document.querySelector<HTMLElement>(".tabs-toolbar");
      if (!strip) throw new Error("Missing workload filter strip");
      strip.scrollLeft = strip.scrollWidth - strip.clientWidth;
      return null;
    });
    await browser.keyboard.press("ArrowLeft");
    const job = screen.getByRole("radio", {
      name: "GitHub-Job",
      exact: true,
    });
    await expect(job).toBeFocused();
    await expect(job).toBeChecked();

    await browser.keyboard.press("ArrowLeft");
    const all = screen.getByRole("radio", { name: "Alle", exact: true });
    await expect(all).toBeFocused();
    await expect(all).toBeChecked();

    const leftEnd = await measureFilter(browser);
    expect(leftEnd.scrollLeft).toBeLessThan(rightEnd.scrollLeft);
    expectFilterRevealed(leftEnd, "Alle");
    await app.screenshot("profile-workload-filter-focus-left");
  });
});
