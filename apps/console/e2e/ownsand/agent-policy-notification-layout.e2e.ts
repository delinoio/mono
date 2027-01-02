// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";

const SETTINGS = "/orgs/acme/ownsand/settings";
const VIEWPORT_HEIGHT = 730;
const EDGE_OFFSET = 16;
const PIN_ERROR = "invalid pinned_version: must not contain a NUL byte";

type NotificationLayout = {
  found: boolean;
  expanded: boolean;
  focused: boolean;
  boxSizing: string;
  toastBottomOffset: number;
  toastInViewport: boolean;
  text: string;
  textRects: number;
  textInViewport: boolean;
  textInScrollport: boolean;
};

/**
 * Waits until the toast region stopped moving and measures the error toast
 * against the viewport and the region's visible scrollport.
 */
function settledLayout(browser: Browser): Promise<NotificationLayout> {
  return browser.evaluate(async () => {
    const failed: NotificationLayout = {
      found: false,
      expanded: false,
      focused: false,
      boxSizing: "",
      toastBottomOffset: 0,
      toastInViewport: false,
      text: "",
      textRects: 0,
      textInViewport: false,
      textInScrollport: false,
    };
    const region = document.querySelector<HTMLElement>(".dui-toast-region");
    const toast = region?.querySelector<HTMLElement>(".dui-toast") ?? null;
    const title = toast?.querySelector<HTMLElement>(".dui-toast-title") ?? null;
    if (!region || !toast || !title) return failed;
    const frame = () =>
      new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
    for (let still = 0; still < 2;) {
      await frame();
      const moving = region
        .getAnimations({ subtree: true })
        .some((animation) => animation.playState !== "finished");
      still = moving ? 0 : still + 1;
    }
    const box = toast.getBoundingClientRect();
    const regionBox = region.getBoundingClientRect();
    const scrollTop = Math.max(regionBox.top + region.clientTop, 0);
    const scrollBottom = Math.min(
      scrollTop + region.clientHeight,
      window.innerHeight,
    );
    const range = document.createRange();
    range.selectNodeContents(title);
    const fragments = Array.from(range.getClientRects()).filter(
      (rect) => rect.width > 0 && rect.height > 0,
    );
    const inViewport = (rect: DOMRect) =>
      rect.top >= -0.5 &&
      rect.bottom <= window.innerHeight + 0.5 &&
      rect.left >= -0.5 &&
      rect.right <= window.innerWidth + 0.5;
    return {
      found: true,
      expanded: region.hasAttribute("data-expanded"),
      focused: document.activeElement === toast,
      boxSizing: getComputedStyle(region).boxSizing,
      toastBottomOffset: window.innerHeight - box.bottom,
      toastInViewport: inViewport(box),
      text: title.textContent?.trim() ?? "",
      textRects: fragments.length,
      textInViewport: fragments.length > 0 && fragments.every(inViewport),
      textInScrollport:
        fragments.length > 0 &&
        fragments.every(
          (rect) =>
            rect.top >= scrollTop - 0.5 && rect.bottom <= scrollBottom + 0.5,
        ),
    };
  });
}

function expectReadable(
  layout: NotificationLayout,
  context: string,
  bottomOffset = false,
) {
  expect(layout.found, context).toBe(true);
  expect(layout.text, context).toBe(PIN_ERROR);
  expect(layout.textRects, context).toBeGreaterThan(0);
  expect(layout.toastInViewport, context).toBe(true);
  expect(layout.textInViewport, context).toBe(true);
  expect(layout.textInScrollport, context).toBe(true);
  if (bottomOffset) {
    expect(
      Math.abs(layout.toastBottomOffset - EDGE_OFFSET),
      `${context} bottom offset`,
    ).toBeLessThanOrEqual(1);
  }
}

describe("agent policy error notification layout", () => {
  for (const width of [320, 390, 1280]) {
    test(`keeps the error notification readable when expanded at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: VIEWPORT_HEIGHT });
      await app.open(SETTINGS);
      await screen.getByRole("radio", "Pin a version").tap();
      const version = screen.getByRole("textbox", "Pinned version");
      // Client validation rejects blank, overlong and ASCII-whitespace pins
      // before sending. A NUL byte passes it, so the mock server rejects the
      // pin and the console shows the server error toast.
      await version.fill("1.4\u00002");
      const save = screen.getByRole("button", "Save policy");
      await save.hover();
      await save.tap();
      await expect(screen.getByText(PIN_ERROR, { exact: true })).toBeVisible();

      // The pointer that submitted the form stays where it clicked. The
      // notification must stay readable in that state too.
      const submitted = await settledLayout(browser);
      expectReadable(submitted, `${width} px after submit`);
      if (!submitted.expanded) {
        expectReadable(submitted, `${width} px collapsed`, true);
      }

      // Hovering the toast expands the region for pointer inspection.
      const toastPoint = await browser.evaluate(() => {
        const toast = document.querySelector<HTMLElement>(".dui-toast");
        if (!toast) return { x: 0, y: 0 };
        const box = toast.getBoundingClientRect();
        return {
          x: Math.max(
            1,
            Math.min(window.innerWidth - 1, box.left + box.width / 2),
          ),
          y: Math.max(
            1,
            Math.min(window.innerHeight - 1, box.top + box.height / 2),
          ),
        };
      });
      await browser.mouse.move(toastPoint.x, toastPoint.y);
      await expect
        .poll(async () => (await settledLayout(browser)).expanded, {
          timeout: 2_000,
        })
        .toBe(true);
      const hovered = await settledLayout(browser);
      expect(hovered.boxSizing, `${width} px hovered sizing`).toBe(
        "content-box",
      );
      expectReadable(hovered, `${width} px hovered`, true);

      // Moving the pointer away collapses the stack and restores the offset.
      await browser.mouse.move(1, 1);
      await expect
        .poll(async () => (await settledLayout(browser)).expanded, {
          timeout: 2_000,
        })
        .toBe(false);
      const away = await settledLayout(browser);
      expectReadable(away, `${width} px pointer away`, true);

      // F6 focuses the toast and expands it for keyboard inspection.
      await browser.keyboard.press("F6");
      await expect
        .poll(
          async () => {
            const layout = await settledLayout(browser);
            return layout.expanded && layout.focused;
          },
          { timeout: 2_000 },
        )
        .toBe(true);
      const focused = await settledLayout(browser);
      expect(focused.boxSizing, `${width} px focused sizing`).toBe(
        "content-box",
      );
      expectReadable(focused, `${width} px focused`, true);
    });
  }
});
