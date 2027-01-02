// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  CHAIN_KEY,
  MEMORY_DOCUMENT,
  MEMORY_KEY,
  MEMORY_SEARCH_KEY,
} from "./run-fixture.ts";

// A type alias, not an interface, so the object is a JSON value that
// `browser.evaluate` can return.
type SearchAnnouncementView = {
  /** Keyboard focus is on the memory search field. */
  focused: boolean;
  value: string;
  /** Text of the live regions in the active SandFlow view. */
  live: string[];
  /** The visible empty-result message is shown. */
  empty: boolean;
  /** Number of revision rows in the history. */
  history: number;
};

/** Reports the memory search focus and live regions. */
function searchAnnouncementView(): SearchAnnouncementView {
  const root = document.querySelector(".sandflow-root");
  const search = root?.querySelector<HTMLInputElement>('input[type="search"]');
  if (!root || !search) throw new Error("Missing SandFlow memory search field");
  const live = Array.from(
    root.querySelectorAll<HTMLElement>('[role="status"], [aria-live]'),
  )
    .filter((element) => element.closest("[hidden]") === null)
    .map((element) => element.textContent?.trim() ?? "")
    .filter((text) => text !== "");
  return {
    focused: document.activeElement === search,
    value: search.value,
    live,
    empty: Array.from(root.querySelectorAll("small")).some(
      (element) => element.textContent?.trim() === "No revisions found.",
    ),
    history: Array.from(root.querySelectorAll("details")).filter(
      (element) => element.closest("[hidden]") === null,
    ).length,
  };
}

function heldSearchQuery(browser: Browser): Promise<string | null> {
  return browser.evaluate(
    (key) => sessionStorage.getItem(`${key}-held`),
    MEMORY_SEARCH_KEY,
  );
}

function releaseSearch(browser: Browser): Promise<null> {
  return browser.evaluate((key) => {
    window.dispatchEvent(new Event(`${key}-release`));
    return null;
  }, MEMORY_SEARCH_KEY);
}

describe("SandFlow memory revision search announcements", () => {
  for (const width of [390, 1280]) {
    test(`announces empty and matching revision searches without moving focus at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await app.open("/");
      await browser.evaluate(
        ({ chainKey, memoryKey, searchKey }) => {
          sessionStorage.setItem(chainKey, "two");
          sessionStorage.setItem(memoryKey, "loaded");
          sessionStorage.setItem(searchKey, "hold");
          sessionStorage.removeItem(`${searchKey}-held`);
          return null;
        },
        {
          chainKey: CHAIN_KEY,
          memoryKey: MEMORY_KEY,
          searchKey: MEMORY_SEARCH_KEY,
        },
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
      const editor = browser.locator(".sandflow-root textarea");
      await expect(editor).toHaveValue(MEMORY_DOCUMENT);
      await expect
        .poll(async () => (await browser.evaluate(searchAnnouncementView)).live)
        .toEqual(["1 revision found"]);

      await search.focus();
      await expect(search).toBeFocused();
      await search.fill("missing");
      await browser.keyboard.press("Enter");
      await expect.poll(() => heldSearchQuery(browser)).toBe("missing");
      const loadingEmpty = await browser.evaluate(searchAnnouncementView);
      expect(loadingEmpty.focused).toBe(true);
      expect(loadingEmpty.value).toBe("missing");
      expect(loadingEmpty.live).toEqual(["Loading…"]);

      await releaseSearch(browser);
      await expect
        .poll(async () => (await browser.evaluate(searchAnnouncementView)).live)
        .toEqual(["No revisions found."]);
      const empty = await browser.evaluate(searchAnnouncementView);
      expect(empty.focused).toBe(true);
      expect(empty.value).toBe("missing");
      expect(empty.empty).toBe(true);
      expect(empty.history).toBe(0);

      await browser.evaluate((key) => {
        sessionStorage.removeItem(`${key}-held`);
        return null;
      }, MEMORY_SEARCH_KEY);
      await search.focus();
      await search.fill("notes");
      await browser.keyboard.press("Enter");
      await expect.poll(() => heldSearchQuery(browser)).toBe("notes");
      const loadingMatch = await browser.evaluate(searchAnnouncementView);
      expect(loadingMatch.focused).toBe(true);
      expect(loadingMatch.value).toBe("notes");
      expect(loadingMatch.live).toEqual(["Loading…"]);

      await releaseSearch(browser);
      await expect
        .poll(async () => (await browser.evaluate(searchAnnouncementView)).live)
        .toEqual(["1 revision found"]);
      const matched = await browser.evaluate(searchAnnouncementView);
      expect(matched.focused).toBe(true);
      expect(matched.value).toBe("notes");
      expect(matched.empty).toBe(false);
      expect(matched.history).toBe(1);
    });
  }
});
