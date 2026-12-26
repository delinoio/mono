// SPDX-License-Identifier: Apache-2.0
import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { expect } from "e2e";
import { pressSearchShortcut } from "./search-shortcut.ts";

type SearchGate = {
  held: boolean;
  // Handler of each held timer that was not cancelled, by timer id.
  heldTimers: Map<number, () => void>;
  release: () => void;
};
type SearchGateProbe = typeof window & { searchGate?: SearchGate };

// Rspress debounces each nonempty query by this many milliseconds before it
// starts the search. The search itself runs against an in-page index, so
// there is no request to hold. Holding the debounce timer keeps the
// replacement search pending, whatever the time between browser actions.
const SEARCH_DEBOUNCE_MS = 150;

// Hold the debounce timer of the search panel until `release` runs. The gate
// replaces `window.setTimeout` and `window.clearTimeout` for the page and lasts
// until the page closes.
async function holdSearchStart(browser: WebFixtures["browser"]) {
  await browser.evaluate((delay) => {
    const probe = window as SearchGateProbe;
    const nativeSetTimeout = window.setTimeout.bind(window);
    const nativeClearTimeout = window.clearTimeout.bind(window);
    const gate: SearchGate = {
      held: true,
      heldTimers: new Map(),
      release: () => {
        gate.held = false;
        for (const [id, run] of gate.heldTimers) {
          nativeClearTimeout(id);
          // The entry stays until the handler runs, so `clearTimeout` can
          // also cancel a released timer that has not run yet.
          nativeSetTimeout(() => {
            if (gate.heldTimers.delete(id)) run();
          }, 0);
        }
      },
    };
    window.setTimeout = ((
      handler: TimerHandler,
      timeout?: number,
      ...args: unknown[]
    ) => {
      if (!gate.held || timeout !== delay || typeof handler !== "function") {
        return nativeSetTimeout(handler, timeout, ...args);
      }
      // The largest delay never fires in the test. The native timer only
      // reserves a unique id for the held handler.
      const id = nativeSetTimeout(() => undefined, 2 ** 31 - 1);
      gate.heldTimers.set(id, () => handler(...args));
      return id;
    }) as typeof window.setTimeout;
    window.clearTimeout = ((id?: number) => {
      if (id !== undefined) gate.heldTimers.delete(id);
      nativeClearTimeout(id);
    }) as typeof window.clearTimeout;
    probe.searchGate = gate;
    return true;
  }, SEARCH_DEBOUNCE_MS);
}

async function heldSearchStarts(browser: WebFixtures["browser"]) {
  return browser.evaluate(
    () => (window as SearchGateProbe).searchGate?.heldTimers.size ?? 0,
  );
}

async function releaseSearchStart(browser: WebFixtures["browser"]) {
  await browser.evaluate(() => {
    (window as SearchGateProbe).searchGate?.release();
    return true;
  });
}

// Position of the focused element among the visible, enabled, tabbable controls
// of the search dialog, in document order. The index is -1 when the focus is on
// none of them.
async function dialogFocus(browser: WebFixtures["browser"]) {
  return browser.evaluate(() => {
    const controls = Array.from(
      document.querySelectorAll<HTMLElement>(
        "dialog a[href], dialog button, dialog input, dialog select, dialog textarea, dialog summary, dialog [tabindex]",
      ),
    ).filter(
      (element) =>
        element.tabIndex >= 0 &&
        !element.matches(":disabled") &&
        !element.closest("[inert]") &&
        element.getClientRects().length > 0 &&
        getComputedStyle(element).visibility === "visible",
    );
    return {
      index: controls.indexOf(document.activeElement as HTMLElement),
      count: controls.length,
    };
  });
}

describe("search keyboard", () => {
  test("cancels held search timers like native timers", async ({
    app,
    browser,
  }) => {
    await app.open("/");
    await holdSearchStart(browser);

    // The names record which handlers ran. The delay of 151 ms does not match
    // the debounce delay, so the gate must leave that timer native.
    const nativeWhileHeld = await browser.evaluate(
      (delay) =>
        new Promise<string[]>((resolve) => {
          const probe = window as typeof window & { ran?: string[] };
          const ran: string[] = [];
          probe.ran = ran;
          const superseded = window.setTimeout(
            () => ran.push("superseded"),
            delay,
          );
          window.clearTimeout(superseded);
          window.setTimeout(() => ran.push("replacement"), delay);
          const cancelledNative = window.setTimeout(
            () => ran.push("cancelled native"),
            delay + 1,
          );
          window.clearTimeout(cancelledNative);
          window.setTimeout(() => {
            ran.push("native");
            resolve([...ran]);
          }, delay + 1);
        }),
      SEARCH_DEBOUNCE_MS,
    );
    expect(nativeWhileHeld).toEqual(["native"]);
    expect(await heldSearchStarts(browser)).toBe(1);

    await releaseSearchStart(browser);
    const afterRelease = await browser.evaluate(
      (delay) =>
        new Promise<string[]>((resolve) => {
          const probe = window as typeof window & { ran?: string[] };
          const cancelled = window.setTimeout(
            () => probe.ran?.push("cancelled after release"),
            delay,
          );
          window.clearTimeout(cancelled);
          window.setTimeout(() => {
            probe.ran?.push("after release");
            resolve([...(probe.ran ?? [])]);
          }, delay);
        }),
      SEARCH_DEBOUNCE_MS,
    );
    expect(afterRelease).toEqual(["native", "replacement", "after release"]);
  });

  for (const width of [375, 1440]) {
    const opener =
      width === 375
        ? "button.rp-search-button--mobile"
        : "button.rp-search-button";

    test(`keeps focus in the search dialog and returns it at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await app.open("/");

      const trigger = browser.locator(opener);
      const dialog = screen.getByRole("dialog", "Search", { exact: true });
      const textbox = screen.getByRole("combobox", "Search", { exact: true });
      await expect(trigger).toBeVisible();
      for (let step = 0; step < 10; step++) {
        await browser.keyboard.press("Tab");
        if (
          await browser.evaluate(
            (selector) => document.activeElement?.matches(selector) ?? false,
            opener,
          )
        ) {
          break;
        }
      }
      await expect(trigger).toBeFocused();
      await browser.keyboard.press("Enter");
      await expect(dialog).toHaveAttribute("aria-modal", "true");
      await expect(textbox).toBeFocused();

      for (const populated of [false, true]) {
        if (populated) {
          await textbox.fill("hardware");
          await expect(
            browser.locator(".rp-suggest-item--current a"),
          ).toBeVisible();
        }
        for (const key of ["Tab", "Shift+Tab"]) {
          let wrappedBackward = false;
          for (let step = 0; step < 6; step++) {
            const before = await dialogFocus(browser);
            await browser.keyboard.press(key);
            expect(
              await browser.evaluate(
                () =>
                  document.activeElement
                    ?.closest("dialog")
                    ?.matches(":modal") ?? false,
              ),
            ).toBe(true);
            // Containment alone also passes when the key is ignored.
            if (key === "Shift+Tab" && before.count > 1) {
              expect(before.index).toBeGreaterThanOrEqual(0);
              const after = await dialogFocus(browser);
              expect(after.index).toBe(
                (before.index - 1 + before.count) % before.count,
              );
              wrappedBackward ||= before.index === 0;
            }
          }
          // A query adds controls, so the populated dialog must have an order
          // to check, including the step from the first control to the last.
          if (key === "Shift+Tab" && populated) {
            expect((await dialogFocus(browser)).count).toBeGreaterThan(1);
            expect(wrappedBackward).toBe(true);
          }
        }
      }

      await browser.keyboard.press("Escape");
      await expect(dialog).not.toBeVisible();
      await expect(trigger).toBeFocused();
      await browser.keyboard.press("Tab");
      await expect(trigger).not.toBeFocused();
      expect(
        await browser.evaluate(() => document.activeElement?.tagName ?? null),
      ).not.toBe("BODY");
    });
  }

  test("keeps search open when Escape belongs to an IME composition", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 800 });
    await app.open("/");
    const dialog = screen.getByRole("dialog", "Search", { exact: true });
    const textbox = screen.getByRole("combobox", "Search", { exact: true });
    const trigger = browser.locator("button.rp-search-button");
    await trigger.click();
    await expect(dialog).toBeVisible();
    await textbox.fill("hardware");
    await expect(browser.locator(".rp-suggest-item--current a")).toBeVisible();

    // Dispatch each composing Escape on the input, then a native dialog
    // cancel event in the same task, as a browser does after an Escape keydown.
    const outcome = await browser.evaluate(() => {
      const input = document.querySelector<HTMLInputElement>("dialog input");
      const modal = document.querySelector<HTMLDialogElement>("dialog");
      if (!input || !modal) throw new Error("Missing search dialog");
      const results: Record<string, string> = {};
      for (const [name, init] of [
        ["isComposing", { isComposing: true }],
        ["keyCode229", { keyCode: 229 }],
      ] as const) {
        const keydown = new KeyboardEvent("keydown", {
          key: "Escape",
          bubbles: true,
          cancelable: true,
          ...init,
        });
        input.dispatchEvent(keydown);
        const cancel = new Event("cancel", { cancelable: true });
        modal.dispatchEvent(cancel);
        results[name] = JSON.stringify({
          keydownPrevented: keydown.defaultPrevented,
          cancelPrevented: cancel.defaultPrevented,
          open: modal.open,
          value: input.value,
          focusInInput: document.activeElement === input,
        });
      }
      return results;
    });
    const expected = JSON.stringify({
      keydownPrevented: false,
      cancelPrevented: true,
      open: true,
      value: "hardware",
      focusInInput: true,
    });
    expect(outcome).toEqual({ isComposing: expected, keyCode229: expected });
    await expect(dialog).toBeVisible();
    await expect(textbox).toBeFocused();

    // Once composition ends, an ordinary Escape still dismisses search.
    await browser.keyboard.press("Escape");
    await expect(dialog).not.toBeVisible();
    await expect(trigger).toBeFocused();
  });

  test("keeps search open when Enter confirms an IME composition", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 800 });
    await app.open("/");
    const dialog = screen.getByRole("dialog", "Search", { exact: true });
    const textbox = screen.getByRole("combobox", "Search", { exact: true });
    await browser.locator("button.rp-search-button").click();
    await expect(dialog).toBeVisible();
    await textbox.fill("hardware");
    await expect(browser.locator(".rp-suggest-item--current a")).toBeVisible();
    await expect(textbox).toHaveAttribute("aria-expanded", "true");
    const href = await browser.evaluate(
      () =>
        document
          .querySelector(".rp-suggest-item--current a")
          ?.getAttribute("href") ?? null,
    );
    if (typeof href !== "string") throw new Error("Missing result link");

    // Results are ready for the current query. Dispatch the Enter keydown that
    // confirms a composition: Safari ends the composition first, so the event
    // has `isComposing` false and only key code 229 marks it (WebKit bugs
    // 324380 and 165004). Chromium reports `isComposing` true instead.
    const outcome = await browser.evaluate(() => {
      const input = document.querySelector<HTMLInputElement>("dialog input");
      const modal = document.querySelector<HTMLDialogElement>("dialog");
      if (!input || !modal) throw new Error("Missing search dialog");
      const results: Record<string, string> = {};
      for (const [name, init] of [
        ["safari", { keyCode: 229, isComposing: false }],
        ["isComposing", { keyCode: 229, isComposing: true }],
        ["isComposingOnly", { isComposing: true }],
      ] as const) {
        const keydown = new KeyboardEvent("keydown", {
          key: "Enter",
          bubbles: true,
          cancelable: true,
          ...init,
        });
        input.dispatchEvent(keydown);
        results[name] = JSON.stringify({
          keydownPrevented: keydown.defaultPrevented,
          open: modal.open,
          path: location.pathname,
          value: input.value,
          focusInInput: document.activeElement === input,
        });
      }
      return results;
    });
    const expected = JSON.stringify({
      keydownPrevented: false,
      open: true,
      path: "/",
      value: "hardware",
      focusInInput: true,
    });
    expect(outcome).toEqual({
      safari: expected,
      isComposing: expected,
      isComposingOnly: expected,
    });
    await expect(dialog).toBeVisible();
    await expect(textbox).toBeFocused();
    await expect(textbox).toHaveValue("hardware");
    await expect(browser).toHaveURL("/");

    // Once composition ends, a separate ordinary Enter opens the result.
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL(href);
    await expect(textbox).not.toBeVisible();
  });

  test("activates localized Clear and Cancel on mobile", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 375, height: 800 });
    await app.open("/ko/");

    const trigger = screen.getByRole("button", "검색", { exact: true });
    const dialog = screen.getByRole("dialog", "검색", { exact: true });
    const textbox = screen.getByRole("combobox", "검색", { exact: true });
    const clear = screen.getByRole("button", "검색어 지우기", { exact: true });
    const cancel = screen.getByRole("button", "취소", { exact: true });
    await trigger.click();
    await expect(dialog).toBeVisible();
    for (const key of ["Enter", "Space"]) {
      await textbox.fill("하드웨어");
      await expect(
        browser.locator(".rp-suggest-item--current a"),
      ).toBeVisible();
      await browser.keyboard.press("Tab");
      await expect(clear).toBeFocused();
      await browser.keyboard.press(key);
      await expect(textbox).toBeFocused();
      expect(
        await browser.evaluate(
          () =>
            document.querySelector<HTMLInputElement>("dialog input")?.value ??
            null,
        ),
      ).toBe("");
      await expect(dialog).toBeVisible();
    }

    await textbox.fill("하드웨어");
    await expect(browser.locator(".rp-suggest-item--current a")).toBeVisible();
    await browser.keyboard.press("Tab");
    await browser.keyboard.press("Tab");
    await expect(cancel).toBeFocused();
    await browser.keyboard.press("Enter");
    await expect(dialog).not.toBeVisible();
    await expect(trigger).toBeFocused();
    await expect(browser).toHaveURL("/ko/");
  });

  test("falls back to the visible Search button when the opener is hidden", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 800 });
    await app.open("/");
    const dialog = screen.getByRole("dialog", "Search", { exact: true });
    await browser.locator("button.rp-search-button").click();
    await expect(dialog).toBeVisible();

    await browser.setViewport({ width: 375, height: 800 });
    await browser.keyboard.press("Escape");
    await expect(dialog).not.toBeVisible();
    await expect(
      browser.locator("button.rp-search-button--mobile"),
    ).toBeFocused();
  });

  test("falls back to the visible Search button when the opener is removed", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 800 });
    await app.open("/");
    const dialog = screen.getByRole("dialog", "Search", { exact: true });
    await browser.evaluate(() => {
      const origin = document.createElement("button");
      origin.id = "removable-search-origin";
      origin.textContent = "origin";
      document.body.prepend(origin);
      origin.focus();
      return true;
    });
    await pressSearchShortcut(browser);
    await expect(dialog).toBeVisible();
    await browser.evaluate(() => {
      document.getElementById("removable-search-origin")?.remove();
      return true;
    });
    await browser.keyboard.press("Escape");
    await expect(dialog).not.toBeVisible();
    await expect(browser.locator("button.rp-search-button")).toBeFocused();
  });

  for (const width of [375, 1440]) {
    test(`focuses the visible Search button after a shortcut from an unfocused page at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await app.open("/");
      const dialog = screen.getByRole("dialog", "Search", { exact: true });
      const trigger = browser.locator(
        width === 375
          ? "button.rp-search-button--mobile"
          : "button.rp-search-button",
      );
      const activeTag = () =>
        browser.evaluate(() => document.activeElement?.tagName ?? null);

      for (const dismiss of ["Escape", "ControlOrMeta+k"]) {
        // No control has focus, so the shortcut has no control to return to.
        await browser.evaluate(() => {
          (document.activeElement as HTMLElement | null)?.blur();
          return true;
        });
        expect(await activeTag()).toBe("BODY");
        await pressSearchShortcut(browser);
        await expect(dialog).toBeVisible();
        await browser.keyboard.press(dismiss);
        await expect(dialog).not.toBeVisible();
        await expect(trigger).toBeFocused();
      }
    });
  }

  test("restores the exact control the shortcut was pressed on", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 800 });
    await app.open("/");
    const dialog = screen.getByRole("dialog", "Search", { exact: true });
    await browser.evaluate(() => {
      const origin = document.createElement("button");
      origin.id = "shortcut-search-origin";
      origin.textContent = "origin";
      document.body.prepend(origin);
      origin.focus();
      return true;
    });
    await pressSearchShortcut(browser);
    await expect(dialog).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(dialog).not.toBeVisible();
    await expect(browser.locator("#shortcut-search-origin")).toBeFocused();
  });

  for (const select of ["Enter", "click"]) {
    test(`leaves focus to navigation after selecting a result with ${select}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width: 1440, height: 800 });
      await app.open("/");
      await browser.locator("button.rp-search-button").click();
      const textbox = screen.getByRole("combobox", "Search", { exact: true });
      await textbox.fill("hardware");
      const result = browser.locator(".rp-suggest-item--current a");
      await expect(result).toBeVisible();
      const href = await browser.evaluate(
        () =>
          document
            .querySelector(".rp-suggest-item--current a")
            ?.getAttribute("href") ?? null,
      );
      if (typeof href !== "string") throw new Error("Missing result link");
      if (select === "Enter") await browser.keyboard.press("Enter");
      else await result.click();
      await expect(browser).toHaveURL(href);
      await expect(textbox).not.toBeVisible();
      await expect(
        browser.locator("button.rp-search-button"),
      ).not.toBeFocused();
    });
  }

  test("opens only a selected result for the current query", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 800 });
    await app.open("/");
    await pressSearchShortcut(browser);
    const textbox = screen.getByRole("combobox", "Search", { exact: true });
    const result = browser.locator(".rp-suggest-item--current a");
    await expect(textbox).toBeFocused();

    await textbox.fill("hardware");
    await expect(result).toBeVisible();
    await textbox.fill("");
    await browser.keyboard.press("Enter");
    await expect(textbox).toBeFocused();
    await expect(browser).toHaveURL("/");

    // Establish the previous selection, then hold the replacement search so
    // that Enter arrives while it is pending and the previous suggestions
    // are still in the panel state.
    await textbox.fill("hardware");
    await expect(result).toBeVisible();
    await holdSearchStart(browser);
    try {
      await textbox.fill("unmatched-search-keyboard-value");
      expect(await heldSearchStarts(browser)).toBeGreaterThan(0);
      await expect(
        browser.locator(".rp-search-panel__search-icon--loading"),
      ).toBeVisible();
      await expect(textbox).toHaveValue("unmatched-search-keyboard-value");
      await browser.keyboard.press("Enter");
      await expect(textbox).toBeFocused();
      await expect(browser).toHaveURL("/");
    } finally {
      await releaseSearchStart(browser);
    }
    await expect(
      browser.locator(".rp-search-panel__search-icon--loading"),
    ).not.toBeVisible();
    await browser.keyboard.press("Enter");
    await expect(textbox).toBeFocused();
    await expect(browser).toHaveURL("/");

    await textbox.fill("hardware");
    await expect(result).toBeVisible();
    await browser.keyboard.press("ArrowDown");
    const href = await browser.evaluate(
      () =>
        document
          .querySelector(".rp-suggest-item--current a")
          ?.getAttribute("href") ?? null,
    );
    if (typeof href !== "string")
      throw new Error("Missing selected result link");
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL(href);
    await expect(textbox).not.toBeVisible();
  });

  test("exposes the result Enter opens as the active descendant", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 800 });
    await app.open("/");
    await pressSearchShortcut(browser);
    const textbox = screen.getByRole("combobox", "Search", { exact: true });
    await expect(textbox).toBeFocused();
    await expect(textbox).toHaveAttribute("aria-expanded", "false");
    expect(
      await browser.evaluate(
        () =>
          document
            .querySelector("dialog input")
            ?.hasAttribute("aria-activedescendant") ?? null,
      ),
    ).toBe(false);

    const readActive = () =>
      browser.evaluate(() => {
        const input = document.querySelector("dialog input");
        const id = input?.getAttribute("aria-activedescendant") ?? null;
        const target = id ? document.getElementById(id) : null;
        const current = document.querySelector(".rp-suggest-item--current a");
        return {
          id,
          isCurrentLink: target !== null && target === current,
          href: target?.getAttribute("href") ?? null,
          tag: target?.tagName ?? null,
          resultCount: document.querySelectorAll(".rp-suggest-item a").length,
          focusInInput: document.activeElement === input,
        };
      });

    // The popup that the combobox controls, with the roles that assistive
    // technology reads between it and the active result.
    const readPopup = () =>
      browser.evaluate(() => {
        const input = document.querySelector("dialog input");
        const popupId = input?.getAttribute("aria-controls") ?? null;
        const popup = popupId ? document.getElementById(popupId) : null;
        const activeId = input?.getAttribute("aria-activedescendant") ?? null;
        const options = Array.from(
          popup?.querySelectorAll('[role="option"]') ?? [],
        );
        return {
          inputRole: input?.getAttribute("role") ?? null,
          // A combobox without aria-haspopup announces a listbox popup.
          hasPopup: input?.getAttribute("aria-haspopup") ?? null,
          controls: popupId,
          popupRole: popup?.getAttribute("role") ?? null,
          optionCount: options.length,
          selected: options
            .filter((o) => o.getAttribute("aria-selected") === "true")
            .map((o) => o.id),
          unselectedCount: options.filter(
            (o) => o.getAttribute("aria-selected") === "false",
          ).length,
          activeIsOption: options.some((o) => o.id === activeId),
          tabbableOptions: options.filter(
            (o) => (o as HTMLElement).tabIndex >= 0,
          ).length,
          listMarkupRoles: Array.from(
            popup?.querySelectorAll("ul, li") ?? [],
            (element) => element.getAttribute("role"),
          ),
        };
      });
    const listbox = screen.getByRole("listbox", "Search", { exact: true });

    const expectListboxWithSelection = async (
      id: string | null,
      resultCount: number,
    ) => {
      const popup = await readPopup();
      expect(popup.inputRole).toBe("combobox");
      expect(popup.hasPopup).toBeNull();
      expect(popup.popupRole).toBe("listbox");
      expect(popup.activeIsOption).toBe(true);
      expect(popup.optionCount).toBe(resultCount);
      expect(popup.selected).toEqual([id]);
      expect(popup.unselectedCount).toBe(resultCount - 1);
      expect(popup.tabbableOptions).toBe(0);
      expect(popup.listMarkupRoles.length).toBeGreaterThan(0);
      expect(
        popup.listMarkupRoles.filter((role) => role !== "presentation"),
      ).toEqual([]);
    };
    const expectNoPopup = async () => {
      await expect(textbox).toHaveAttribute("aria-expanded", "false");
      await expect(listbox).not.toBeVisible();
      const popup = await readPopup();
      expect(popup.controls).toBeNull();
      expect((await readActive()).id).toBeNull();
    };

    await textbox.fill("hardware");
    await expect(browser.locator(".rp-suggest-item--current a")).toBeVisible();
    await expect(textbox).toHaveAttribute("aria-expanded", "true");
    await expect(listbox).toBeVisible();
    const first = await readActive();
    expect(first.id).not.toBeNull();
    expect(first.isCurrentLink).toBe(true);
    expect(first.tag).toBe("A");
    expect(first.focusInInput).toBe(true);
    expect(first.resultCount).toBeGreaterThan(1);
    await expectListboxWithSelection(first.id, first.resultCount);

    await browser.keyboard.press("ArrowDown");
    const second = await readActive();
    expect(second.isCurrentLink).toBe(true);
    expect(second.id).not.toBe(first.id);
    expect(second.focusInInput).toBe(true);
    await expectListboxWithSelection(second.id, second.resultCount);

    await browser.keyboard.press("ArrowUp");
    expect((await readActive()).id).toBe(first.id);
    await expectListboxWithSelection(first.id, first.resultCount);

    await browser.keyboard.press("ArrowDown");
    const selected = await readActive();
    if (typeof selected.href !== "string") throw new Error("Missing href");

    await textbox.fill("unmatched-search-keyboard-value");
    await expect(browser.locator(".rp-no-search-result")).toBeVisible();
    await expectNoPopup();

    await textbox.fill("hardware");
    await expect(browser.locator(".rp-suggest-item--current a")).toBeVisible();
    await browser.keyboard.press("ArrowDown");
    await textbox.fill("");
    await expectNoPopup();

    await textbox.fill("hardware");
    await expect(listbox).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(textbox).not.toBeVisible();
    await expect(listbox).not.toBeVisible();
    await pressSearchShortcut(browser);
    await expect(textbox).toBeFocused();
    await expectNoPopup();

    await textbox.fill("hardware");
    await expect(browser.locator(".rp-suggest-item--current a")).toBeVisible();
    await browser.keyboard.press("ArrowDown");
    const enterTarget = await readActive();
    if (typeof enterTarget.href !== "string") throw new Error("Missing href");
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL(enterTarget.href);
  });
});
