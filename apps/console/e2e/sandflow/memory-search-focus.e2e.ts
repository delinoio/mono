// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { CHAIN_KEY, MEMORY_DOCUMENT, MEMORY_KEY } from "./run-fixture.ts";

// A type alias, not an interface, so the object is a JSON value that
// `browser.evaluate` can return.
type SearchFocusView = {
  /** Keyboard focus is on the memory search field. */
  focused: boolean;
  /** The visible text of the focused control, or empty when focus is elsewhere. */
  label: string;
  value: string;
  /** The whole search box is inside the viewport. */
  visible: boolean;
  /** The search field receives a hit test at its center. */
  hit: boolean;
  editorTop: number;
  searchTop: number;
  viewport: number;
};

/** Reports where the memory search field sits in the viewport. */
function focusedSearchView(): SearchFocusView {
  const search = document.querySelector<HTMLInputElement>(
    '.sandflow-root input[type="search"]',
  );
  if (!search) throw new Error("Missing memory search field");
  const active = document.activeElement;
  const box = search.getBoundingClientRect();
  const hit = document.elementFromPoint(
    box.left + box.width / 2,
    box.top + box.height / 2,
  );
  const editor = document.querySelector<HTMLTextAreaElement>(
    ".sandflow-root textarea",
  );
  return {
    focused: active === search,
    label: search.getAttribute("aria-label") ?? "",
    value: search.value,
    visible:
      box.top >= -0.5 &&
      box.bottom <= window.innerHeight + 0.5 &&
      box.left >= -0.5 &&
      box.right <= window.innerWidth + 0.5,
    hit: hit === search,
    editorTop: editor?.getBoundingClientRect().top ?? 0,
    searchTop: box.top,
    viewport: window.innerHeight,
  };
}

const viewports = [
  { width: 320, height: 568 },
  { width: 390, height: 640 },
  { width: 520, height: 670 },
  { width: 390, height: 900 },
  { width: 960, height: 800 },
  { width: 1280, height: 800 },
] as const;

describe("SandFlow memory search focus", () => {
  for (const { width, height } of viewports) {
    test(`keeps the focused memory search visible when the editor loads at ${width} by ${height}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height });
      await app.open("/");
      await browser.evaluate(
        ({ chainKey, memoryKey }) => {
          sessionStorage.setItem(chainKey, "two");
          sessionStorage.setItem(memoryKey, "hold");
          sessionStorage.removeItem(`${memoryKey}-held`);
          return null;
        },
        { chainKey: CHAIN_KEY, memoryKey: MEMORY_KEY },
      );
      await app.open("/orgs/acme/sandflow");
      const memory = screen.getByRole("button", {
        name: "Memory",
        exact: true,
      });
      await expect(memory).toBeVisible();
      await memory.click();
      const search = browser.locator('.sandflow-root input[type="search"]');
      await expect(search).toBeAttached();
      await expect
        .poll(() =>
          browser.evaluate(
            (key) => sessionStorage.getItem(`${key}-held`),
            MEMORY_KEY,
          ),
        )
        .toBe("true");
      expect(
        await browser.evaluate(() =>
          Boolean(document.querySelector(".sandflow-root textarea")),
        ),
        "the editor is absent while the initial memory read is held",
      ).toBe(false);

      await search.focus();
      await browser.keyboard.type("first");
      const whileLoading = await browser.evaluate(focusedSearchView);
      expect(whileLoading.focused).toBe(true);
      expect(whileLoading.label).toBe("Search revisions");
      expect(whileLoading.value).toBe("first");
      expect(whileLoading.visible).toBe(true);
      expect(whileLoading.hit).toBe(true);

      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "loaded");
        window.dispatchEvent(new Event(`${key}-release`));
        return null;
      }, MEMORY_KEY);

      const editor = browser.locator(".sandflow-root textarea");
      await expect(editor).toBeVisible();
      await expect(editor).toHaveValue(MEMORY_DOCUMENT);
      await browser.evaluate(async () => {
        await new Promise(requestAnimationFrame);
        await new Promise(requestAnimationFrame);
        return null;
      });

      const after = await browser.evaluate(focusedSearchView);
      expect(after.focused, "the search keeps keyboard focus").toBe(true);
      expect(after.label).toBe("Search revisions");
      expect(after.value).toBe("first");
      expect(after.editorTop).toBeLessThan(after.searchTop);
      expect(after.viewport).toBe(height);
      expect(
        after.visible,
        "the focused search stays inside the viewport",
      ).toBe(true);
      expect(after.hit, "the focused search stays hit-testable").toBe(true);

      // Typing continues in the focused search field, not the loaded editor.
      await browser.keyboard.type(" draft");
      const typed = await browser.evaluate(focusedSearchView);
      expect(typed.value).toBe("first draft");
      expect(typed.visible).toBe(true);
      expect(typed.hit).toBe(true);
      await expect(editor).toHaveValue(MEMORY_DOCUMENT);

      // Keyboard refocusing keeps the same field in view.
      await browser.keyboard.press("Tab");
      await browser.keyboard.press("Shift+Tab");
      await expect(search).toBeFocused();
      const refocused = await browser.evaluate(focusedSearchView);
      expect(refocused.value).toBe("first draft");
      expect(refocused.visible).toBe(true);
      expect(refocused.hit).toBe(true);
    });
  }
});
