// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const PAGE = "/toast-viewport-fixture.html";

// Layout sizes, so that the entry animation and the stack transforms of a
// toast do not change them.
function measureToasts() {
  const region = document.querySelector<HTMLElement>(".dui-toast-region");
  const toasts = [...document.querySelectorAll<HTMLElement>(".dui-toast")];
  const front = toasts.find((el) => el.hasAttribute("data-front"));
  const action = front?.querySelector<HTMLElement>("button");
  if (!region || !front || !action) return null;
  return {
    max: Number.parseFloat(getComputedStyle(front).maxHeight),
    height: front.offsetHeight,
    content: front.scrollHeight,
    region: region.offsetHeight,
    stack: Number.parseFloat(
      region.style.getPropertyValue("--toast-stack-height"),
    ),
    heights: toasts.reduce((sum, el) => sum + el.offsetHeight, 0),
    actionVisible:
      action.offsetTop >= front.scrollTop &&
      action.offsetTop + action.offsetHeight <=
        front.scrollTop + front.clientHeight,
    marked: front.dataset.fixtureMarker === "true",
  };
}

// The toast is as tall as its content, and the region matches it.
function fits() {
  const toast = document.querySelector<HTMLElement>(".dui-toast[data-front]");
  const region = document.querySelector<HTMLElement>(".dui-toast-region");
  if (!toast || !region) return false;
  return (
    toast.scrollHeight === toast.clientHeight &&
    region.offsetHeight === toast.offsetHeight
  );
}

describe("toast height after a viewport change", () => {
  test("remeasures an open toast when the viewport grows", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 480, height: 200 });
    await app.open(PAGE);
    await expect
      .poll(() => browser.evaluate(measureToasts))
      .toMatchObject({
        max: 168,
        height: 168,
        region: 168,
        actionVisible: false,
      });
    await browser.evaluate(() => {
      const toast = document.querySelector<HTMLElement>(".dui-toast")!;
      toast.dataset.fixtureMarker = "true";
      return true;
    });
    await app.screenshot("toast-short-viewport");

    // Only the viewport height changes. The same toast grows to its content.
    await browser.setViewport({ width: 480, height: 600 });
    await expect.poll(() => browser.evaluate(fits)).toBe(true);
    await expect
      .poll(() => browser.evaluate(measureToasts))
      .toMatchObject({ max: 568, actionVisible: true, marked: true });
    const grown = (await browser.evaluate(measureToasts))!;
    expect(grown.height).toBeGreaterThan(168);
    await app.screenshot("toast-grown-viewport");

    // A smaller viewport bounds the toast again, and it scrolls inside itself.
    await browser.setViewport({ width: 480, height: 200 });
    await expect
      .poll(() => browser.evaluate(measureToasts))
      .toMatchObject({ height: 168, region: 168, actionVisible: false });
    await browser.evaluate(() => {
      const action = document.querySelector<HTMLElement>(".dui-toast button")!;
      action.scrollIntoView({ block: "nearest" });
      return true;
    });
    await expect
      .poll(() => browser.evaluate(measureToasts))
      .toMatchObject({ actionVisible: true });

    // A width change and a content change still remeasure the toast.
    await browser.setViewport({ width: 360, height: 900 });
    await expect
      .poll(async () => (await browser.evaluate(measureToasts))!.height)
      .toBeGreaterThan(grown.height);
    await expect.poll(() => browser.evaluate(fits)).toBe(true);
    await browser.setViewport({ width: 480, height: 600 });
    await expect
      .poll(() => browser.evaluate(measureToasts))
      .toMatchObject({ height: grown.height, region: grown.height });
    await browser.evaluate(() => {
      window.dispatchEvent(new Event("shorten-toast-fixture"));
      return true;
    });
    await expect
      .poll(async () => (await browser.evaluate(measureToasts))!.height)
      .toBeLessThan(grown.height);
    await expect.poll(() => browser.evaluate(fits)).toBe(true);

    // A toast that opens in the tall viewport has the same height.
    await app.open(PAGE);
    await expect
      .poll(() => browser.evaluate(measureToasts))
      .toMatchObject({
        height: grown.height,
        region: grown.height,
        actionVisible: true,
      });
  });

  test("updates an expanded stack when the viewport grows", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 480, height: 200 });
    // Shorter toasts fit the tall viewport, but the two of them do not, so the
    // region scrolls.
    await app.open(`${PAGE}?count=2&expanded&sentences=24`);
    await expect
      .poll(() => browser.evaluate(measureToasts))
      .toMatchObject({ height: 168, heights: 336, stack: 336 });

    await browser.setViewport({ width: 480, height: 600 });
    await expect
      .poll(async () => (await browser.evaluate(measureToasts))!.height)
      .toBeGreaterThan(168);
    // Both toasts and the stack height have the new measurements.
    await expect
      .poll(async () => {
        const size = (await browser.evaluate(measureToasts))!;
        return {
          clipped: size.content - size.height,
          other: size.heights - 2 * size.height,
          stack: size.stack - size.heights,
        };
      })
      .toEqual({ clipped: 0, other: 0, stack: 0 });
  });
});
