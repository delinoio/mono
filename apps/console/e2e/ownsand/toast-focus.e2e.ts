// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect, type Screen } from "e2e";

// The fixture mounts the shared `ToastRegion` with three persistent toasts, see
// toast-focus-fixture.tsx. In this viewport the expanded stack is taller than
// the region, so the newest toast starts below the visible scrollport.
const VIEWPORT = { width: 480, height: 260 };
const NEWEST = "Notice 3";

type ToastView = {
  // The newest toast root has focus.
  focused: boolean;
  // The whole box of the newest toast is inside both the region's scrollport
  // and the viewport.
  visible: boolean;
  expanded: boolean;
  regionScrollTop: number;
  pageScrollY: number;
};

/**
 * Waits until the region stopped moving (no CSS transition is left, for two
 * frames in a row) and reports where the newest toast is. Evaluated in the
 * page, so it cannot capture local variables.
 */
async function settledView(title: string): Promise<ToastView> {
  const frame = () => new Promise((resolve) => requestAnimationFrame(resolve));
  const region = document.querySelector(".dui-toast-region") as HTMLElement;
  const toast = Array.from(region.querySelectorAll(".dui-toast")).find(
    (el) => el.querySelector(".dui-toast-title")?.textContent === title,
  ) as HTMLElement;
  for (let still = 0; still < 2;) {
    await frame();
    const moving = region
      .getAnimations({ subtree: true })
      .some((animation) => animation.playState !== "finished");
    still = moving ? 0 : still + 1;
  }
  const box = toast.getBoundingClientRect();
  const port = region.getBoundingClientRect();
  return {
    focused: document.activeElement === toast,
    visible:
      box.top >= Math.max(port.top, 0) - 0.5 &&
      box.bottom <= Math.min(port.bottom, window.innerHeight) + 0.5 &&
      box.left >= Math.max(port.left, 0) - 0.5 &&
      box.right <= Math.min(port.right, window.innerWidth) + 0.5,
    expanded: region.hasAttribute("data-expanded"),
    regionScrollTop: region.scrollTop,
    pageScrollY: window.scrollY,
  };
}

function view(browser: Browser) {
  return browser.evaluate(settledView, NEWEST);
}

async function openFixture(
  app: { open(path: string): Promise<void> },
  browser: Browser,
  screen: Screen,
  query: string,
) {
  await browser.setViewport(VIEWPORT);
  await app.open(`/toast-focus.html${query}`);
  await expect(screen.getByText(NEWEST)).toBeAttached();
}

// Focuses the outside button, without moving the pointer over the region.
async function focusOutside(browser: Browser) {
  await browser.evaluate(() => {
    document.querySelector("button")?.focus();
    return null;
  });
}

function focusedText(browser: Browser) {
  return browser.evaluate(() => document.activeElement?.textContent ?? "");
}

// The expanded region's 32px shadow-bleed padding can cover the Outside
// button. A stationary pointer there keeps the region hovered, so move it to
// a corner outside the region before checking that focus leaving collapses it.
async function movePointerOutsideRegion(browser: Browser) {
  const point = await browser.evaluate(() => {
    const region = document.querySelector(".dui-toast-region");
    if (!region) return null;
    const box = region.getBoundingClientRect();
    for (const x of [1, window.innerWidth - 1]) {
      for (const y of [1, window.innerHeight - 1]) {
        if (
          x < box.left - 0.5 ||
          x > box.right + 0.5 ||
          y < box.top - 0.5 ||
          y > box.bottom + 0.5
        ) {
          return { x, y };
        }
      }
    }
    return null;
  });
  expect(point, "pointer position outside the expanded region").not.toBeNull();
  await browser.mouse.move(point!.x, point!.y);
}

describe("notification shortcut in a short viewport", () => {
  test("reveals the focused toast in an expanded region", async ({
    app,
    screen,
    browser,
  }) => {
    await openFixture(app, browser, screen, "?expanded");
    await focusOutside(browser);
    // A scrolled page shows whether revealing the toast moves the document.
    await browser.evaluate(() => {
      window.scrollTo(0, 40);
      return null;
    });
    const before = await view(browser);
    expect(before.pageScrollY).toBe(40);
    expect(before.visible).toBe(false);
    expect(before.regionScrollTop).toBe(0);
    await app.screenshot("toast-expanded-before-shortcut");

    await browser.keyboard.press("F6");
    const after = await view(browser);
    await app.screenshot("toast-expanded-after-shortcut");
    expect(after).toEqual({
      focused: true,
      visible: true,
      expanded: true,
      regionScrollTop: after.regionScrollTop,
      pageScrollY: before.pageScrollY,
    });
    expect(after.regionScrollTop).toBeGreaterThan(0);

    // The toast's action is still reachable and runs from the keyboard.
    await browser.keyboard.press("Tab");
    expect(await focusedText(browser)).toBe("Action 3");
    await browser.keyboard.press("Enter");
    await expect
      .poll(() =>
        browser.evaluate(
          () => document.documentElement.dataset.actionRan ?? "",
        ),
      )
      .toBe("3");
  });

  test("reveals the focused toast after the collapsed region expands", async ({
    app,
    screen,
    browser,
  }) => {
    await openFixture(app, browser, screen, "");
    // Focus moved by a mouse press is not visibly focused, which must not
    // carry over to the shortcut.
    await screen.getByRole("button", "Outside").tap();
    const before = await view(browser);
    expect(before.expanded).toBe(false);
    await app.screenshot("toast-collapsed-before-shortcut");

    await browser.keyboard.press("F6");
    const after = await view(browser);
    await app.screenshot("toast-collapsed-after-shortcut");
    expect(after).toEqual({
      focused: true,
      visible: true,
      expanded: true,
      regionScrollTop: after.regionScrollTop,
      pageScrollY: before.pageScrollY,
    });
    // The caller's focus handler still runs.
    expect(
      await browser.evaluate(
        () => document.documentElement.dataset.regionFocusCount ?? "",
      ),
    ).toBe("1");

    await movePointerOutsideRegion(browser);
    expect((await view(browser)).expanded).toBe(true);

    await browser.keyboard.press("F6");
    expect(await focusedText(browser)).toBe("Outside");
    await expect.poll(async () => (await view(browser)).expanded).toBe(false);
  });

  test("does not move the region when the toast is already visible", async ({
    app,
    screen,
    browser,
  }) => {
    await openFixture(app, browser, screen, "?expanded");
    await focusOutside(browser);
    await browser.evaluate(() => {
      const region = document.querySelector(".dui-toast-region");
      if (region) region.scrollTop = region.scrollHeight;
      return null;
    });
    const before = await view(browser);
    expect(before.visible).toBe(true);

    await browser.keyboard.press("F6");
    const after = await view(browser);
    expect(after).toEqual({ ...before, focused: true });
  });

  test("does not scroll the region for pointer focus", async ({
    app,
    screen,
    browser,
  }) => {
    await openFixture(app, browser, screen, "?expanded");
    const before = await view(browser);
    // Press inside the part of a toast that the short viewport shows.
    const point = await browser.evaluate(() => {
      for (const toast of document.querySelectorAll(".dui-toast")) {
        const box = toast.getBoundingClientRect();
        if (box.top < window.innerHeight - 20 && box.bottom > 0) {
          return {
            x: box.left + 20,
            y: (Math.max(box.top, 0) + Math.min(box.bottom, innerHeight)) / 2,
          };
        }
      }
      return { x: 0, y: 0 };
    });
    await browser.mouse.move(point.x, point.y);
    await browser.mouse.down();
    await browser.mouse.up();
    expect(
      await browser.evaluate(
        () => document.activeElement?.classList.contains("dui-toast") ?? false,
      ),
    ).toBe(true);
    const after = await view(browser);
    expect(after.regionScrollTop).toBe(before.regionScrollTop);
  });
});
