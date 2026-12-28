// SPDX-License-Identifier: Apache-2.0
import { rejects, throws } from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { expect } from "e2e";
import { pressSearchShortcut } from "./search-shortcut.ts";

type Locator = ReturnType<WebFixtures["browser"]["locator"]>;

// An sRGB color with 0..255 channels and a 0..1 alpha.
type Rgba = { r: number; g: number; b: number; a: number };

// Helpers that `installColorKit` attaches to `window`. `browser.evaluate`
// serializes one function, so a test that needs color math installs the kit
// first and reads it from the page in the function that it evaluates.
interface ColorKit {
  parse(color: string): Rgba;
  resolve(name: string): Rgba;
  over(foreground: Rgba, background: Rgba): Rgba;
  stops(image: string): Rgba[];
  ratio(foreground: Rgba, background: Rgba): number;
  effectiveOpacity(element: Element): number;
  renderedRatio(
    foreground: Rgba,
    surface: Rgba,
    page: Rgba,
    opacity: number,
  ): number;
}

describe("guide", () => {
  test("explains how to retry a rate-limited share without duplicating saves", async ({
    app,
    screen,
  }) => {
    await app.open("/guide/lino/sharing");
    await expect(
      screen.getByText("sign in again and retry the save from the same draft", {
        exact: false,
      }),
    ).toBeVisible();
  });

  test("opens the introduction from the home page", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");

    await screen.getByRole("link", "Get started").tap();

    await expect(browser).toHaveURL("/guide/introduction");
    await expect(
      screen.getByRole("heading", "Introduction", { level: 1 }),
    ).toBeVisible();
  });

  test(
    "navigates to the getting started guide",
    { tags: ["agent"] },
    async ({ app, agent, browser, screen }) => {
      await app.open("/guide/introduction");

      await agent.act("open the Getting started guide");

      await expect(browser).toHaveURL("/guide/getting-started");
      await expect(
        screen.getByRole("heading", "Getting started", { level: 1 }),
      ).toBeVisible();
    },
  );
});

describe("Guide sidebar keyboard navigation", () => {
  const sidebar = ".rp-doc-layout__sidebar";
  const openSidebar = ".rp-doc-layout__sidebar--open";
  const introduction = `${sidebar} a[href="/guide/introduction"]`;
  const backdrop = ".rp-sidebar-menu__mask";
  // The introduction has headings, so the outline button of the compact page
  // bar follows Menu in the keyboard order and comes before the drawer.
  const outline = ".rp-sidebar-menu__right";

  const focusMenu = (browser: WebFixtures["browser"]) =>
    browser.evaluate(() => {
      const menu = document.querySelector<HTMLButtonElement>(
        ".rp-sidebar-menu__left",
      );
      menu?.focus();
      return menu === document.activeElement;
    });

  for (const width of [375, 768]) {
    test(`tabs into the drawer only while it is open at ${width}px`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await app.open("/guide/introduction");

      const menu = browser.locator(".rp-sidebar-menu__left");
      const firstLink = browser.locator(introduction);
      await expect(menu).toBeVisible();
      await expect(browser.locator(sidebar)).toHaveAttribute("inert", "");
      await focusMenu(browser);
      await expect(menu).toBeFocused();
      await browser.keyboard.press("Tab");
      await expect(browser.locator(outline)).toBeFocused();
      await browser.keyboard.press("Tab");
      await expect(browser.locator(outline)).not.toBeFocused();
      await expect(firstLink).not.toBeFocused();

      await browser.keyboard.press("Shift+Tab");
      await expect(browser.locator(outline)).toBeFocused();
      await browser.keyboard.press("Shift+Tab");
      await expect(menu).toBeFocused();
      await browser.keyboard.press("Enter");
      await expect(browser.locator(openSidebar)).toBeVisible();
      await browser.keyboard.press("Tab");
      await expect(browser.locator(outline)).toBeFocused();
      await browser.keyboard.press("Tab");
      await expect(firstLink).toBeFocused();
    });
  }

  for (const width of [375, 768]) {
    test(`Escape dismisses the drawer, its backdrop and the body scroll lock at ${width}px`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await app.open("/guide/introduction");

      const menu = browser.locator(".rp-sidebar-menu__left");
      await expect(menu).toBeVisible();
      await focusMenu(browser);
      await expect(menu).toBeFocused();
      await browser.keyboard.press("Enter");
      await expect(browser.locator(openSidebar)).toBeVisible();
      await expect(browser.locator(backdrop)).toBeVisible();
      const bodyOverflow = () =>
        browser.evaluate(() => document.body.style.overflow);
      await expect.poll(bodyOverflow).toBe("hidden");

      await browser.keyboard.press("Escape");

      await expect(browser.locator(openSidebar)).not.toBeVisible();
      await expect(browser.locator(backdrop)).not.toBeVisible();
      await expect.poll(bodyOverflow).toBe("");
    });
  }

  test("does not show the drawer backdrop above 768px", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 769, height: 800 });
    await app.open("/guide/introduction");

    // The Guide sidebar is not a drawer here, so Menu opens no drawer and
    // the backdrop stays hidden. The compact header keeps its own behavior.
    await expect(browser.locator(backdrop)).toHaveCount(0);
    await expect(browser.locator(sidebar)).not.toHaveAttribute("inert", "");
  });

  for (const wideWidth of [1024, 1440]) {
    test(`releases the body scroll lock when an open drawer widens to ${wideWidth}px`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width: 375, height: 800 });
      await app.open("/guide/introduction");
      const bodyOverflow = () =>
        browser.evaluate(() => document.body.style.overflow);

      await browser.locator(".rp-sidebar-menu__left").click();
      await expect(browser.locator(openSidebar)).toBeVisible();
      await expect.poll(bodyOverflow).toBe("hidden");

      // Widen without a click or navigation: the drawer no longer exists, so
      // the Guide page body must scroll again.
      await browser.setViewport({ width: wideWidth, height: 800 });
      await expect.poll(bodyOverflow).toBe("");
      await expect(browser.locator(backdrop)).toHaveCount(0);

      // Narrow again: the drawer starts closed and opens and closes normally.
      await browser.setViewport({ width: 375, height: 800 });
      await expect(browser.locator(openSidebar)).toHaveCount(0);
      await expect.poll(bodyOverflow).toBe("");
      await browser.locator(".rp-sidebar-menu__left").click();
      await expect(browser.locator(openSidebar)).toBeVisible();
      await expect.poll(bodyOverflow).toBe("hidden");
      await browser.keyboard.press("Escape");
      await expect(browser.locator(openSidebar)).not.toBeVisible();
      await expect.poll(bodyOverflow).toBe("");
    });
  }

  test("does not lock the body when Menu is activated between 768px and 1280px", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 1024, height: 800 });
    await app.open("/guide/introduction");
    const bodyOverflow = () =>
      browser.evaluate(() => document.body.style.overflow);

    const menu = browser.locator(".rp-sidebar-menu__left");
    await expect(menu).toBeVisible();
    // The wide sidebar covers the Menu button, so activate it with the
    // keyboard like a keyboard user would.
    await focusMenu(browser);
    await expect(menu).toBeFocused();
    await browser.keyboard.press("Enter");

    // Menu still marks the sidebar open, but the wide layout has no drawer to
    // lock the body for, so no backdrop shows and the page keeps scrolling.
    await expect(browser.locator(openSidebar)).toHaveCount(1);
    await expect(browser.locator(backdrop)).not.toBeVisible();
    await expect.poll(bodyOverflow).toBe("");
  });

  test("keeps the drawer and its scroll lock when the header screen closes above it", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 375, height: 400 });
    await app.open("/guide/introduction");
    await browser.locator(".rp-sidebar-menu__left").click();
    await expect(browser.locator(openSidebar)).toBeVisible();
    const bodyOverflow = () =>
      browser.evaluate(() => document.body.style.overflow);
    await expect.poll(bodyOverflow).toBe("hidden");

    // Open the compact header screen over the drawer with the keyboard.
    const headerTrigger = browser.locator("button.rp-nav-hamburger__sm");
    await browser.evaluate(() => {
      document
        .querySelector<HTMLButtonElement>("button.rp-nav-hamburger__sm")
        ?.focus();
      return null;
    });
    await expect(headerTrigger).toBeFocused();
    await browser.keyboard.press("Enter");
    await expect(headerTrigger).toHaveAttribute("aria-expanded", "true");

    await browser.keyboard.press("Escape");
    await expect(headerTrigger).toHaveAttribute("aria-expanded", "false");
    await expect(headerTrigger).toBeFocused();
    await expect(browser.locator(openSidebar)).toBeVisible();
    await expect(browser.locator(backdrop)).toBeVisible();
    await expect.poll(bodyOverflow).toBe("hidden");

    await browser.keyboard.press("Escape");
    await expect(browser.locator(openSidebar)).not.toBeVisible();
    await expect.poll(bodyOverflow).toBe("");
  });

  for (const width of [375, 768]) {
    test(`Escape from a drawer link focuses Menu at ${width}px`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await app.open("/guide/introduction");

      const menu = browser.locator(".rp-sidebar-menu__left");
      await menu.click();
      await expect(browser.locator(openSidebar)).toBeVisible();
      await browser.keyboard.press("Tab");
      await expect(browser.locator(outline)).toBeFocused();
      await browser.keyboard.press("Tab");
      await expect(browser.locator(`${sidebar} a:focus`)).toBeVisible();
      const bodyOverflow = () =>
        browser.evaluate(() => document.body.style.overflow);
      await expect.poll(bodyOverflow).toBe("hidden");

      await browser.keyboard.press("Escape");

      await expect(browser.locator(openSidebar)).not.toBeVisible();
      await expect(menu).toBeFocused();
      await expect(browser.locator(sidebar)).toHaveAttribute("inert", "");
      await expect.poll(bodyOverflow).toBe("");
    });
  }

  test("leaves an already handled Escape to the active disclosure", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 375, height: 800 });
    await app.open("/guide/introduction");
    await browser.locator(".rp-sidebar-menu__left").click();
    await expect(browser.locator(openSidebar)).toBeVisible();
    await browser.evaluate(() => {
      document.addEventListener(
        "keydown",
        (event) => {
          event.preventDefault();
        },
        { once: true },
      );
      return null;
    });

    await browser.keyboard.press("Escape");
    await expect(browser.locator(openSidebar)).toBeVisible();

    await browser.keyboard.press("Escape");
    await expect(browser.locator(openSidebar)).not.toBeVisible();
  });

  test("dismisses search before the drawer when both are open", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 375, height: 800 });
    await app.open("/guide/introduction");
    await browser.locator(".rp-sidebar-menu__left").click();
    await expect(browser.locator(openSidebar)).toBeVisible();
    await browser.keyboard.press("ControlOrMeta+k");
    const search = screen.getByRole("combobox", "Search", { exact: true });
    await expect(search).toBeFocused();

    await browser.keyboard.press("Escape");
    await expect(search).not.toBeVisible();
    await expect(browser.locator(openSidebar)).toBeVisible();

    await browser.keyboard.press("Escape");
    await expect(browser.locator(openSidebar)).not.toBeVisible();
  });

  for (const width of [375, 768]) {
    test(`keeps search and the drawer open on a composing Escape at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await app.open("/guide/introduction");
      await browser.locator(".rp-sidebar-menu__left").click();
      await expect(browser.locator(openSidebar)).toBeVisible();
      await browser.keyboard.press("ControlOrMeta+k");
      const dialog = screen.getByRole("dialog", "Search", { exact: true });
      const search = screen.getByRole("combobox", "Search", { exact: true });
      await expect(search).toBeFocused();
      await search.fill("hardware");
      await expect(
        browser.locator(".rp-suggest-item--current a"),
      ).toBeVisible();

      // Dispatch each composing Escape on the input, then a native dialog
      // cancel event in the same task, as a browser does after an Escape
      // keydown. The keydown bubbles on to the window listener of the drawer.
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
      await expect(search).toBeFocused();
      await expect(browser.locator(openSidebar)).toBeVisible();

      // Once composition ends, an ordinary Escape dismisses search only, and
      // a second one dismisses the drawer.
      await browser.keyboard.press("Escape");
      await expect(dialog).not.toBeVisible();
      await expect(browser.locator(openSidebar)).toBeVisible();

      await browser.keyboard.press("Escape");
      await expect(browser.locator(openSidebar)).not.toBeVisible();
    });
  }

  test("keeps wide sidebar links in keyboard order after resizing", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 768, height: 800 });
    await app.open("/guide/introduction");
    await expect(browser.locator(sidebar)).toHaveAttribute("inert", "");

    await browser.setViewport({ width: 1440, height: 800 });
    const firstLink = browser.locator(introduction);
    // Wait for the first sidebar link before the first Tab: the page can
    // still be laying out after the resize.
    await expect(firstLink).toBeVisible();
    for (let step = 0; step < 20; step++) {
      await browser.keyboard.press("Tab");
      if (
        await browser.evaluate(
          (selector) => document.activeElement?.matches(selector) ?? false,
          introduction,
        )
      ) {
        break;
      }
    }
    await expect(firstLink).toBeFocused();
  });
});

describe("search", () => {
  for (const { route, label, query, title } of [
    {
      route: "/",
      label: "Search",
      query: "hardware",
      title: "Introduction",
    },
    { route: "/ko/", label: "검색", query: "하드웨어", title: "소개" },
  ]) {
    test(`focuses the localized search textbox on ${route}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width: 1440, height: 900 });
      await app.open(route);

      await screen.getByRole("button", new RegExp(`^${label}`)).tap();

      const textbox = screen.getByRole("combobox", label, { exact: true });
      await expect(textbox).toBeFocused();
      await textbox.fill(query);
      await expect(screen.getByRole("option", new RegExp(title))).toBeVisible();
    });
  }
});

describe("languages", () => {
  test("uses the visible Korean name for the 404 home link", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/ko/this-route-does-not-exist");

    const homeLink = screen.getByRole("link", "홈으로 이동", { exact: true });
    await expect(homeLink).toHaveText("홈으로 이동");
    await homeLink.tap();
    await expect(browser).toHaveURL("/ko/");
  });

  test("renders the Korean home page with a language menu", async ({
    app,
    browser,
    screen,
  }) => {
    // Rspress 2.1.3 moves the language menu into the hamburger menu at 1280px
    // and narrower, so use a wider viewport to reach the navbar menu.
    await browser.setViewport({ width: 1440, height: 900 });
    await app.open("/ko/");
    // The hero image text is translated, so wait for the brand wordmark.
    await expect(browser.locator(".rp-home-hero__title-brand")).toBeVisible();

    const lang = await browser.evaluate(() => document.documentElement.lang);
    expect(lang).toBe("ko");

    // The menu shows the native label of the selected language and lists the
    // other languages as links to the same page in that language.
    const trigger = screen.getByRole("button", "한국어 · 언어", {
      exact: true,
    });
    const english = screen.getByRole("link", "English", { exact: true });
    await expect(trigger).toHaveAttribute("aria-expanded", "false");

    await trigger.hover();
    await expect(english).toHaveAttribute("href", "/");
    await browser.mouse.move(10, 200);
    await expect(english).not.toBeVisible();

    await trigger.click();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await browser.mouse.move(10, 200);
    await browser.mouse.down();
    await browser.mouse.up();
    await expect(english).not.toBeVisible();

    await trigger.click();
    await english.click();
    await expect(browser).toHaveURL("/");
  });

  test("selects English with the desktop language button", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await app.open("/ko/guide/introduction");
    const trigger = screen.getByRole("button", "한국어 · 언어", {
      exact: true,
    });
    const english = screen.getByRole("link", "English", { exact: true });
    await expect(trigger).toBeVisible();
    await expect(english).not.toBeVisible();

    for (let step = 0; step < 15; step++) {
      await browser.keyboard.press("Tab");
      if (
        await browser.evaluate(
          () =>
            document.activeElement?.matches(
              ".rp-nav-menu__languages-trigger",
            ) ?? false,
        )
      ) {
        break;
      }
    }
    await expect(trigger).toBeFocused();

    await browser.keyboard.press("Enter");
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await browser.keyboard.press("Tab");
    await expect(english).toBeFocused();

    await browser.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
    await expect(trigger).toHaveAttribute("aria-expanded", "false");
    await expect(english).not.toBeVisible();

    await browser.keyboard.press("Space");
    await browser.keyboard.press("Tab");
    await expect(english).toBeFocused();
    await browser.keyboard.press("Shift+Tab");
    await expect(trigger).toBeFocused();
    await browser.keyboard.press("Shift+Tab");
    await expect(trigger).toHaveAttribute("aria-expanded", "false");

    await browser.keyboard.press("Tab");
    await expect(trigger).toBeFocused();
    await browser.keyboard.press("Space");
    await browser.keyboard.press("Tab");
    await expect(english).toBeFocused();
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL("/guide/introduction");
    await expect(
      screen.getByRole("button", "English · Languages", { exact: true }),
    ).toHaveAttribute("aria-expanded", "false");
  });

  test("closes the hover-opened desktop language menu on the first Enter press", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await app.open("/ko/guide/introduction");
    const trigger = screen.getByRole("button", "한국어 · 언어", {
      exact: true,
    });
    const english = screen.getByRole("link", "English", { exact: true });

    // Wait for the language button before the first Tab: the dev server
    // renders the page after `app.open` returns.
    await expect(trigger).toBeVisible();
    for (let step = 0; step < 15; step++) {
      await browser.keyboard.press("Tab");
      if (
        await browser.evaluate(
          () =>
            document.activeElement?.matches(
              ".rp-nav-menu__languages-trigger",
            ) ?? false,
        )
      ) {
        break;
      }
    }
    await expect(trigger).toBeFocused();

    // Keep the pointer over the button so the menu stays hover-opened.
    await trigger.hover();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await expect(english).toBeVisible();

    await browser.keyboard.press("Enter");
    await expect(trigger).toHaveAttribute("aria-expanded", "false");
    await expect(trigger).toBeFocused();
    await expect(english).not.toBeVisible();
    await browser.keyboard.press("Tab");
    await expect(english).not.toBeVisible();
    await browser.keyboard.press("Shift+Tab");
    await expect(trigger).toBeFocused();

    await browser.keyboard.press("Enter");
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await browser.keyboard.press("Tab");
    await expect(english).toBeFocused();
  });

  test("closes the hover-opened desktop language menu on the first Space press", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await app.open("/ko/guide/introduction");
    const trigger = screen.getByRole("button", "한국어 · 언어", {
      exact: true,
    });
    const english = screen.getByRole("link", "English", { exact: true });

    // Wait for the language button before the first Tab: the dev server
    // renders the page after `app.open` returns.
    await expect(trigger).toBeVisible();
    for (let step = 0; step < 15; step++) {
      await browser.keyboard.press("Tab");
      if (
        await browser.evaluate(
          () =>
            document.activeElement?.matches(
              ".rp-nav-menu__languages-trigger",
            ) ?? false,
        )
      ) {
        break;
      }
    }
    await expect(trigger).toBeFocused();

    // Keep the pointer over the button so the menu stays hover-opened.
    await trigger.hover();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await expect(english).toBeVisible();

    await browser.keyboard.press("Space");
    await expect(trigger).toHaveAttribute("aria-expanded", "false");
    await expect(trigger).toBeFocused();
    await expect(english).not.toBeVisible();
    await browser.keyboard.press("Tab");
    await expect(english).not.toBeVisible();
    await browser.keyboard.press("Shift+Tab");
    await expect(trigger).toBeFocused();

    await browser.keyboard.press("Space");
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await browser.keyboard.press("Tab");
    await expect(english).toBeFocused();
  });

  for (const width of [768, 769]) {
    for (const { route, destination } of [
      { route: "/ko/", destination: "/" },
      { route: "/ko/guide/introduction", destination: "/guide/introduction" },
    ]) {
      test(`uses compact languages on ${route} at ${width}px`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width, height: 800 });
        await app.open(route);
        await browser.mouse.move(10, 200);

        const navigation = screen.getByRole("button", "탐색 메뉴", {
          exact: true,
        });
        const languages = screen.getByRole("button", "한국어 · 언어", {
          exact: true,
        });
        const english = screen.getByRole("link", "English", { exact: true });

        async function tabTo(selector: string, target: Locator) {
          // Wait for the control before the first Tab: the page can still be
          // rendering, or the disclosure animating, when this runs.
          await expect(target).toBeVisible();
          for (let step = 0; step < 12; step++) {
            await browser.keyboard.press("Tab");
            if (
              await browser.evaluate(
                (target) => document.activeElement?.matches(target) ?? false,
                selector,
              )
            )
              return;
          }
          throw new Error(`Tab did not reach ${selector}`);
        }

        await expect(navigation).toBeVisible();
        await tabTo(".rp-nav-hamburger", navigation);
        await expect(navigation).toBeFocused();
        await browser.keyboard.press("Enter");
        await expect(navigation).toHaveAttribute("aria-expanded", "true");

        const readScrollLock = () =>
          Boolean(document.getElementById("rp-nav-screen-body-lock-style")) &&
          getComputedStyle(document.body).overflowY === "hidden";
        expect(await browser.evaluate(readScrollLock)).toBe(width === 768);

        await tabTo(".rp-nav-screen-langs", languages);
        await expect(languages).toBeFocused();
        await expect(languages).toHaveAttribute("aria-expanded", "false");
        await expect(english).not.toBeVisible();
        await browser.keyboard.press("Tab");
        expect(
          await browser.evaluate(() =>
            Boolean(
              document.activeElement?.closest(".rp-nav-screen-langs-group"),
            ),
          ),
        ).toBe(false);
        // Tab can leave the panel when there is no item after the disclosure.
        await navigation.focus();
        const navigationIsOpen = await browser.evaluate(() =>
          Boolean(
            document.querySelector('.rp-nav-hamburger[aria-expanded="true"]'),
          ),
        );
        if (!navigationIsOpen) await browser.keyboard.press("Enter");
        await tabTo(".rp-nav-screen-langs", languages);
        await expect(languages).toBeFocused();

        for (const key of ["Enter", "Space"]) {
          await browser.keyboard.press(key);
          await expect(languages).toHaveAttribute("aria-expanded", "true");
          await expect(english).toBeVisible();
          await expect(english).toHaveAttribute("href", destination);
          await expect(english).toHaveAttribute("lang", "en");
          await expect(english).toHaveAttribute("hreflang", "en");
          await expect(english).toHaveAttribute("rel", "alternate");
          await expect(
            browser.locator('.rp-nav-screen-langs-group [aria-current="page"]'),
          ).toHaveText("한국어");
          await browser.keyboard.press("Tab");
          await expect(english).toBeFocused();
          if (key === "Enter") {
            await browser.evaluate(async () => {
              const panel = document.querySelector(
                ".rp-nav-screen-langs-group:not([inert])",
              );
              await Promise.all(
                panel?.getAnimations().map((animation) => animation.finished) ??
                  [],
              );
              return null;
            });
            await app.screenshot("compact-language-disclosure-open");
          }

          await browser.keyboard.press("Escape");
          await expect(languages).toBeFocused();
          await expect(languages).toHaveAttribute("aria-expanded", "false");
          await expect(navigation).toHaveAttribute("aria-expanded", "true");
        }
        await browser.keyboard.press("Escape");
        await expect(navigation).toBeFocused();
        await expect(navigation).toHaveAttribute("aria-expanded", "false");
        expect(await browser.evaluate(readScrollLock)).toBe(false);

        await navigation.click();
        await languages.click();
        await expect(english).toBeVisible();
        await languages.click();
        await expect(english).not.toBeVisible();

        if (width === 768) {
          await languages.click();
          await english.click();
        } else {
          await browser.keyboard.press("Space");
          await browser.keyboard.press("Tab");
          await expect(english).toBeFocused();
          await browser.keyboard.press("Enter");
        }
        await expect(browser).toHaveURL(destination);
        await expect(browser.locator("html")).toHaveAttribute("lang", "en");
      });
    }
  }

  // Focus can sit on a control other than the Languages disclosure while it is
  // expanded. The first Escape must still collapse the disclosure first.
  for (const width of [768, 769]) {
    test(`collapses expanded languages before closing compact navigation at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await app.open("/ko/");
      await browser.mouse.move(10, 200);

      const navigation = screen.getByRole("button", "탐색 메뉴", {
        exact: true,
      });
      const panel =
        width === 768 ? ".rp-nav-screen--open" : ".docs-nav-popover";
      const languages = browser.locator(`${panel} button.rp-nav-screen-langs`);
      const appearance = browser.locator(
        `${panel} button.rp-switch-appearance`,
      );
      const english = screen.getByRole("link", "English", { exact: true });

      async function tabTo(selector: string, target: Locator) {
        await expect(target).toBeVisible();
        for (let step = 0; step < 12; step++) {
          await browser.keyboard.press("Tab");
          if (
            await browser.evaluate(
              (target) => document.activeElement?.matches(target) ?? false,
              selector,
            )
          )
            return;
        }
        throw new Error(`Tab did not reach ${selector}`);
      }

      await tabTo(".rp-nav-hamburger", navigation);
      await browser.keyboard.press("Enter");
      await expect(navigation).toHaveAttribute("aria-expanded", "true");

      await tabTo(`${panel} button.rp-nav-screen-langs`, languages);
      await browser.keyboard.press("Enter");
      await expect(languages).toHaveAttribute("aria-expanded", "true");
      await expect(english).toBeVisible();

      // Move focus to a control outside the disclosure but inside the panel.
      await appearance.focus();
      await expect(appearance).toBeFocused();

      await browser.keyboard.press("Escape");
      await expect(languages).toHaveAttribute("aria-expanded", "false");
      await expect(languages).toBeFocused();
      await expect(navigation).toHaveAttribute("aria-expanded", "true");
      await expect(english).not.toBeVisible();

      await browser.keyboard.press("Escape");
      await expect(navigation).toHaveAttribute("aria-expanded", "false");
      await expect(navigation).toBeFocused();
    });
  }

  test("keeps unopened compact language navigation hidden", async ({
    app,
    browser,
    screen,
  }) => {
    for (const width of [768, 1280]) {
      await browser.setViewport({ width, height: 900 });
      await app.open("/ko/");
      await expect(browser.locator(".rp-home-hero__title-brand")).toBeVisible();
      await expect(
        screen.getByRole("button", "한국어 · 언어", { exact: true }),
      ).not.toBeVisible();
      await expect(
        screen.getByRole("link", "English", { exact: true }),
      ).not.toBeVisible();
    }
  });

  test("keeps the selected language in links to the marketing site", async ({
    app,
    browser,
  }) => {
    await app.open("/ko/");

    // The translated page keeps the English URL in its frontmatter; the theme
    // `Link` adds the language prefix. The action label is translated, so the
    // test selects the alternative action by its Rspress class name.
    await expect(
      browser.locator(".rp-home-hero__action.rp-button--alt"),
    ).toHaveAttribute("href", "https://delino.io/ko/");
  });

  // The raw query contains an encoded `?`, `#` and `%` and a URL value with
  // `//`. The literal query has a `%` that starts no escape sequence, which
  // throws when a router decodes it. The fragment has encoded `?` and `#`.
  // Switching language rewrites only the pathname, so each query and fragment
  // must reach the destination byte for byte.
  const rawQuery = "?q=a%3Fb%23c&next=https%3A%2F%2Fx.test%2F%2Fa&p=100%25";
  const literalPercentQuery = "?discount=50%";
  const rawFragment = "#a%3Fb%23c";

  for (const { suffix, suffixName } of [
    { suffix: rawQuery, suffixName: "query with encoded delimiters" },
    { suffix: literalPercentQuery, suffixName: "query with a literal percent" },
    {
      suffix: `${rawQuery}${rawFragment}`,
      suffixName: "query and fragment",
    },
  ]) {
    for (const { width, label } of [
      { width: 375, label: "small" },
      { width: 1024, label: "medium" },
      { width: 1440, label: "desktop" },
    ]) {
      test(`keeps the raw ${suffixName} when switching language in the ${label} layout`, async ({
        app,
        browser,
        screen,
      }) => {
        const errors: string[] = [];
        await browser.setViewport({ width, height: 900 });
        await app.open(`/ko/guide/introduction${suffix}`);
        await browser.evaluate(() => {
          window.addEventListener("error", (event) => {
            (window as unknown as { __langErrors: string[] }).__langErrors ??=
              [];
            (window as unknown as { __langErrors: string[] }).__langErrors.push(
              event.message,
            );
          });
          window.addEventListener("unhandledrejection", (event) => {
            (window as unknown as { __langErrors: string[] }).__langErrors ??=
              [];
            (window as unknown as { __langErrors: string[] }).__langErrors.push(
              String(event.reason),
            );
          });
          return null;
        });

        const languages = screen.getByRole("button", "한국어 · 언어", {
          exact: true,
        });
        const english = screen.getByRole("link", "English", { exact: true });
        if (width < 1281) {
          await screen
            .getByRole("button", "탐색 메뉴", { exact: true })
            .click();
        }
        await languages.click();
        await expect(english).toBeVisible();
        await expect(english).toHaveAttribute(
          "href",
          `/guide/introduction${suffix}`,
        );
        await english.click();

        await expect(browser.locator("html")).toHaveAttribute("lang", "en");
        expect(
          await browser.evaluate(
            () =>
              window.location.pathname +
              window.location.search +
              window.location.hash,
          ),
        ).toBe(`/guide/introduction${suffix}`);
        errors.push(
          ...(await browser.evaluate(
            () =>
              (window as unknown as { __langErrors?: string[] }).__langErrors ??
              [],
          )),
        );
        expect(errors).toEqual([]);
      });
    }
  }

  test("drops the query and fragment and falls back to the target locale home on a missing page", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await app.open(`/ko/this-route-does-not-exist${rawQuery}${rawFragment}`);

    await screen.getByRole("button", "한국어 · 언어", { exact: true }).click();
    await expect(
      screen.getByRole("link", "English", { exact: true }),
    ).toHaveAttribute("href", "/");
  });

  // A link activation that opens another tab leaves the current page in
  // place, so the medium popup must stay open. A same-tab click closes it.
  test("keeps the medium popup open for a modified language link click", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1024, height: 800 });
    await app.open("/ko/");
    await browser.mouse.move(10, 200);

    const navigation = screen.getByRole("button", "탐색 메뉴", {
      exact: true,
    });
    const languages = screen.getByRole("button", "한국어 · 언어", {
      exact: true,
    });
    const english = screen.getByRole("link", "English", { exact: true });

    await expect(navigation).toBeVisible();
    await navigation.click();
    await expect(navigation).toHaveAttribute("aria-expanded", "true");
    await languages.click();
    await expect(english).toBeVisible();

    // Control and Shift open the link in a new tab or window on every
    // platform. Meta does so only on macOS, where it is the platform modifier,
    // so a Linux run does not cover it. The current tab keeps its page.
    for (const modifier of ["Control", "Shift"]) {
      await browser.keyboard.down(modifier);
      await english.click();
      await browser.keyboard.up(modifier);

      await expect(navigation).toHaveAttribute("aria-expanded", "true");
      await expect(english).toBeVisible();
      await expect(browser).toHaveURL("/ko/");
    }

    await english.click();
    await expect(browser).toHaveURL("/");
    await expect(browser.locator("html")).toHaveAttribute("lang", "en");
    await expect(
      screen.getByRole("button", "Navigation menu", { exact: true }),
    ).toHaveAttribute("aria-expanded", "false");
  });
});

describe("localized header navigation", () => {
  for (const { route, headerName, sidebarName } of [
    {
      route: "/guide/introduction",
      headerName: /^Navigation menu$/,
      sidebarName: /^Menu$/,
    },
    {
      route: "/ko/guide/introduction",
      headerName: /^탐색 메뉴$/,
      sidebarName: /^메뉴$/,
    },
  ]) {
    for (const { width, panelSelector } of [
      { width: 768, panelSelector: ".rp-nav-screen--open" },
      { width: 769, panelSelector: ".rp-nav-menu__others-mobile__container" },
    ]) {
      test(`activates the named header button on ${route} at ${width}px`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width, height: 800 });
        await app.open(route);
        await browser.mouse.move(10, 200);

        const trigger = screen.getByRole("button", headerName);
        await expect(trigger).toBeVisible();
        const sidebar = screen.getByRole("button", sidebarName);
        await expect(sidebar).toBeVisible();
        await expect(browser.locator(panelSelector)).not.toBeVisible();

        for (let step = 0; step < 8; step++) {
          await browser.keyboard.press("Tab");
          if (
            await browser.evaluate(
              () =>
                document.activeElement?.matches(".rp-nav-hamburger") ?? false,
            )
          ) {
            break;
          }
        }
        await expect(trigger).toBeFocused();
        await app.screenshot("localized-header-navigation-focused");

        await browser.keyboard.press("Enter");
        await expect(browser.locator(panelSelector)).toBeVisible();
        await app.screenshot("localized-header-navigation-open");
      });
    }
  }
});

describe("small navigation screen", () => {
  test("removes the small navigation resize listener when the screen closes", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 375, height: 800 });
    await app.open("/");
    const trigger = browser.locator(".rp-nav-hamburger__sm");
    const panel = browser.locator(".rp-nav-screen--open");
    await expect(trigger).toBeVisible();
    await browser.evaluate(() => {
      // Native removal matches the callback and the effective capture flag, so
      // the spy keys entries the same way (boolean or options.capture; default false).
      const isCapture = (options?: boolean | EventListenerOptions) =>
        typeof options === "boolean" ? options : options?.capture === true;
      const track = (target: EventTarget) => {
        const entries = new Map<
          EventListenerOrEventListenerObject,
          Set<boolean>
        >();
        const add = target.addEventListener.bind(target);
        const remove = target.removeEventListener.bind(target);
        target.addEventListener = (
          type: string,
          listener: EventListenerOrEventListenerObject | null,
          options?: boolean | AddEventListenerOptions,
        ) => {
          if (type === "resize" && listener) {
            const captures = entries.get(listener) ?? new Set<boolean>();
            captures.add(isCapture(options));
            entries.set(listener, captures);
          }
          add(type, listener, options);
        };
        target.removeEventListener = (
          type: string,
          listener: EventListenerOrEventListenerObject | null,
          options?: boolean | EventListenerOptions,
        ) => {
          if (type === "resize" && listener) {
            const captures = entries.get(listener);
            captures?.delete(isCapture(options));
            if (captures?.size === 0) entries.delete(listener);
          }
          remove(type, listener, options);
        };
        return () => {
          let count = 0;
          for (const captures of entries.values()) count += captures.size;
          return count;
        };
      };

      // Self-check on a detached target: a removal with the wrong capture flag
      // must leave the entry tracked, and a matching removal must delete it.
      const probe = new EventTarget();
      const probeCount = track(probe);
      const probeListener = () => {};
      const expectCount = (expected: number, step: string) => {
        if (probeCount() !== expected) {
          throw new Error(
            `Listener tracker self-check failed at ${step}: expected ${expected}, got ${probeCount()}`,
          );
        }
      };
      probe.addEventListener("resize", probeListener, true);
      expectCount(1, "register with capture true");
      probe.removeEventListener("resize", probeListener);
      expectCount(1, "remove with default capture");
      probe.removeEventListener("resize", probeListener, false);
      expectCount(1, "remove with boolean false");
      probe.removeEventListener("resize", probeListener, { capture: false });
      expectCount(1, "remove with object capture false");
      probe.removeEventListener("resize", probeListener, true);
      expectCount(0, "remove with matching boolean capture");
      probe.addEventListener("resize", probeListener, { capture: true });
      expectCount(1, "register with object capture true");
      probe.removeEventListener("resize", probeListener, { capture: true });
      expectCount(0, "remove with matching object capture");
      probe.addEventListener("resize", probeListener);
      probe.addEventListener("resize", probeListener, true);
      expectCount(2, "register default and capture entries");
      probe.removeEventListener("resize", probeListener);
      expectCount(1, "remove only the default entry");
      probe.removeEventListener("resize", probeListener, { capture: true });
      expectCount(0, "remove the remaining capture entry");

      const count = track(window);
      Object.defineProperty(window, "navResizeListenerCount", {
        get: count,
      });
      return null;
    });

    const listeners = () =>
      browser.evaluate(() => Reflect.get(window, "navResizeListenerCount"));
    // Real viewport changes exercise the CSS breakpoint the hook mirrors.
    const resize = (width: number) =>
      browser.setViewport({ width, height: 800 });

    for (let cycle = 0; cycle < 2; cycle++) {
      await trigger.tap();
      await expect(panel).toBeVisible();
      await expect.poll(listeners).toBe(1);
      await trigger.tap();
      await expect(panel).not.toBeVisible();
      await expect.poll(listeners).toBe(0);
    }

    await trigger.tap();
    await expect.poll(listeners).toBe(1);
    await resize(767);
    await expect(panel).toBeVisible();
    await expect.poll(listeners).toBe(1);

    await resize(768);
    await expect(panel).toBeVisible();
    await expect.poll(listeners).toBe(1);

    await resize(769);
    await expect(panel).not.toBeVisible();
    await expect.poll(listeners).toBe(0);
  });
});

describe("small navigation screen links", () => {
  const trigger = ".rp-nav-hamburger__sm";
  const panel = ".rp-nav-screen--open";
  const guideLink = `${panel} a[href="/guide/introduction"]`;

  async function openScreen(browser: WebFixtures["browser"]): Promise<void> {
    await expect(browser.locator(trigger)).toBeVisible();
    await browser.locator(trigger).click();
    await expect(browser.locator(trigger)).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    await expect(browser.locator(panel)).toBeVisible();
    await expect(browser.locator(guideLink)).toBeVisible();
  }

  const bodyOverflow = (browser: WebFixtures["browser"]) => () =>
    browser.evaluate(() => document.body.style.overflow);

  for (const activation of ["Enter", "click"] as const) {
    test(`closes the small screen when ${activation} activates the current page link`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width: 375, height: 800 });
      await app.open("/guide/introduction");
      await openScreen(browser);
      await expect.poll(bodyOverflow(browser)).toBe("hidden");

      if (activation === "Enter") {
        await browser.locator(guideLink).focus();
        await browser.keyboard.press("Enter");
      } else {
        await browser.locator(guideLink).click();
      }

      await expect(browser).toHaveURL("/guide/introduction");
      await expect(browser.locator(trigger)).toHaveAttribute(
        "aria-expanded",
        "false",
      );
      await expect(browser.locator(panel)).not.toBeVisible();
      await expect.poll(bodyOverflow(browser)).toBe("");
      // The focused link leaves the document with the screen, so focus goes
      // back to the visible trigger.
      await expect(browser.locator(trigger)).toBeFocused();
    });
  }

  test("closes the small screen when a link navigates to another page", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 375, height: 800 });
    await app.open("/guide/getting-started");
    await openScreen(browser);

    await browser.locator(guideLink).click();

    await expect(browser).toHaveURL("/guide/introduction");
    await expect(browser.locator(trigger)).toHaveAttribute(
      "aria-expanded",
      "false",
    );
    await expect(browser.locator(panel)).not.toBeVisible();
    await expect.poll(bodyOverflow(browser)).toBe("");
    // Another page keeps its own focus behavior.
    await expect(browser.locator(trigger)).not.toBeFocused();
  });

  test("keeps the small screen open for a modified click on a link", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 375, height: 800 });
    await app.open("/guide/introduction");
    await openScreen(browser);

    // Cancel the default action so the check does not open a new tab; the
    // capture handler still observes the modified click.
    await browser.evaluate((selector) => {
      document.querySelector(selector)?.addEventListener("click", (event) => {
        event.preventDefault();
      });
      return null;
    }, guideLink);
    await browser.keyboard.down("Control");
    await browser.locator(guideLink).click();
    await browser.keyboard.up("Control");

    await expect(browser.locator(trigger)).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    await expect(browser.locator(panel)).toBeVisible();
    await expect.poll(bodyOverflow(browser)).toBe("hidden");
  });
});

// Returns the alpha channel of a computed CSS color. Browsers serialize computed
// colors as `rgb(r, g, b)`, `rgba(r, g, b, a)`, or the modern space-separated
// forms such as `rgb(r g b / a)` and `color(srgb r g b / a)`. A color without
// an alpha component is fully opaque; an unparseable color throws so the test
// cannot pass on a format it does not understand.
function computedColorAlpha(color: string): number {
  const normalized = color.trim().toLowerCase();
  if (normalized === "transparent") {
    return 0;
  }
  const match = /^(?:rgba?|color)\((.*)\)$/.exec(normalized);
  if (!match) {
    throw new Error(`Unrecognized computed color: ${color}`);
  }
  const body = match[1];
  const slash = body.indexOf("/");
  let alphaText: string | undefined;
  if (slash >= 0) {
    alphaText = body.slice(slash + 1).trim();
  } else if (body.includes(",")) {
    const parts = body.split(",").map((part) => part.trim());
    alphaText = parts.length === 4 ? parts[3] : undefined;
  }
  if (alphaText === undefined) {
    return 1;
  }
  const alpha = alphaText.endsWith("%")
    ? parseFloat(alphaText) / 100
    : parseFloat(alphaText);
  if (Number.isNaN(alpha)) {
    throw new Error(`Unrecognized computed color alpha: ${color}`);
  }
  return alpha;
}

function expectVisibleOutlineColor(color: string) {
  expect(computedColorAlpha(color)).toBeGreaterThan(0);
}

describe("compact navigation focus", () => {
  const smallTrigger = ".rp-nav-hamburger__sm";
  const mediumTrigger = ".rp-nav-hamburger__md";

  function readOutline(selector: string) {
    const button = document.querySelector(selector);
    if (!button) {
      throw new Error(`Missing navigation button: ${selector}`);
    }
    const style = getComputedStyle(button);
    return {
      style: style.outlineStyle,
      width: parseFloat(style.outlineWidth),
      offset: parseFloat(style.outlineOffset),
      color: style.outlineColor,
    };
  }

  for (const colorScheme of ["light", "dark"] as const) {
    for (const { width, visibleTrigger, hiddenTrigger, menu } of [
      {
        width: 768,
        visibleTrigger: smallTrigger,
        hiddenTrigger: mediumTrigger,
        menu: ".rp-nav-screen--open",
      },
      {
        width: 769,
        visibleTrigger: mediumTrigger,
        hiddenTrigger: smallTrigger,
        menu: ".rp-nav-menu__others-mobile__container",
      },
    ]) {
      test(`shows the keyboard focus outline at ${width}px in ${colorScheme} mode`, async ({
        app,
        browser,
      }) => {
        await browser.setViewport({ width, height: 800 });
        await browser.emulateMedia({ colorScheme });
        await app.open("/");
        await browser.mouse.move(10, 200);

        const trigger = browser.locator(visibleTrigger);
        const panel = browser.locator(menu);
        await expect(trigger).toBeVisible();
        await expect(browser.locator(hiddenTrigger)).not.toBeVisible();
        await expect(panel).not.toBeVisible();
        expect(
          await browser.evaluate(() =>
            document.documentElement.classList.contains("rp-dark"),
          ),
        ).toBe(colorScheme === "dark");

        for (let step = 0; step < 8; step++) {
          await browser.keyboard.press("Tab");
          if (
            await browser.evaluate(
              (selector) => document.activeElement?.matches(selector) ?? false,
              visibleTrigger,
            )
          ) {
            break;
          }
        }
        await expect(trigger).toBeFocused();
        const outline = await browser.evaluate(readOutline, visibleTrigger);
        expect(outline.style).toBe("solid");
        expect(outline.width).toBeGreaterThanOrEqual(2);
        expect(outline.offset).toBeGreaterThan(0);
        expectVisibleOutlineColor(outline.color);

        await browser.keyboard.press("Enter");
        await expect(panel).toBeVisible();

        await browser.keyboard.press("Tab");
        await expect(trigger).not.toBeFocused();
        expect(
          (await browser.evaluate(readOutline, visibleTrigger)).style,
        ).toBe("none");
      });
    }
  }

  // Negative control: the color assertion must reject a transparent outline
  // that still reports a solid style and a nonzero width.
  test("rejects a transparent keyboard focus outline", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 768, height: 800 });
    await app.open("/");
    await browser.mouse.move(10, 200);
    await browser.evaluate(() => {
      const style = document.createElement("style");
      style.textContent =
        ".rp-nav-hamburger__sm:focus-visible { outline-color: transparent !important; }";
      document.head.append(style);
      return true;
    });

    const trigger = browser.locator(smallTrigger);
    await expect(trigger).toBeVisible();
    for (let step = 0; step < 8; step++) {
      await browser.keyboard.press("Tab");
      if (
        await browser.evaluate(
          (selector) => document.activeElement?.matches(selector) ?? false,
          smallTrigger,
        )
      ) {
        break;
      }
    }
    await expect(trigger).toBeFocused();

    const outline = await browser.evaluate(readOutline, smallTrigger);
    expect(outline.style).toBe("solid");
    expect(outline.width).toBeGreaterThanOrEqual(2);
    expect(computedColorAlpha(outline.color)).toBe(0);
    throws(() => expectVisibleOutlineColor(outline.color));
  });

  for (const width of [768, 769]) {
    test(`activates the appearance and language controls at ${width}px`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await browser.emulateMedia({ colorScheme: "light" });
      await app.open("/");
      await browser.mouse.move(10, 200);

      async function tabTo(selector: string) {
        // Wait for the control before the first Tab: the page can still be
        // rendering, or the popup opening, when this runs.
        await expect(browser.locator(selector)).toBeVisible();
        for (let step = 0; step < 8; step++) {
          await browser.keyboard.press("Tab");
          if (
            await browser.evaluate(
              (target) => document.activeElement?.matches(target) ?? false,
              selector,
            )
          ) {
            break;
          }
        }
        await expect(browser.locator(selector)).toBeFocused();
      }

      const trigger = width === 768 ? smallTrigger : mediumTrigger;
      const panel =
        width === 768 ? ".rp-nav-screen--open" : ".docs-nav-popover";
      await tabTo(trigger);
      await browser.keyboard.press("Enter");
      await expect(browser.locator(trigger)).toHaveAttribute(
        "aria-expanded",
        "true",
      );

      const toggle = `${panel} button.rp-switch-appearance`;
      await tabTo(toggle);
      await expect(browser.locator(toggle)).toHaveAttribute(
        "aria-pressed",
        "false",
      );
      await browser.keyboard.press("Space");
      await expect(browser.locator(toggle)).toHaveAttribute(
        "aria-pressed",
        "true",
      );

      const languages = `${panel} button.rp-nav-screen-langs`;
      await tabTo(languages);
      await browser.keyboard.press("Enter");
      await expect(browser.locator(languages)).toHaveAttribute(
        "aria-expanded",
        "true",
      );

      await tabTo(`${panel} a[hreflang="ko"]`);
      await browser.keyboard.press("Enter");
      await browser.waitForURL(/\/ko\/$/);
    });
  }

  test("closes the medium navigation when the viewport leaves its range", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 900, height: 800 });
    await app.open("/");
    await browser.mouse.move(10, 200);

    const trigger = browser.locator(mediumTrigger);
    await expect(trigger).toBeVisible();
    for (let step = 0; step < 8; step++) {
      await browser.keyboard.press("Tab");
      if (
        await browser.evaluate(
          (selector) => document.activeElement?.matches(selector) ?? false,
          mediumTrigger,
        )
      ) {
        break;
      }
    }
    await expect(trigger).toBeFocused();
    await browser.keyboard.press("Enter");
    await expect(trigger).toHaveAttribute("aria-expanded", "true");

    // Staying inside the range keeps the navigation open.
    await browser.setViewport({ width: 1000, height: 800 });
    await expect(trigger).toHaveAttribute("aria-expanded", "true");

    for (const outside of [1300, 700]) {
      await browser.setViewport({ width: outside, height: 800 });
      // CSS can hide the trigger before the media query listener closes the menu.
      await expect(trigger).not.toBeVisible();
      await expect(trigger).toHaveAttribute("aria-expanded", "false");
      await browser.setViewport({ width: 900, height: 800 });
      await expect(trigger).toBeVisible();
      await expect(trigger).toHaveAttribute("aria-expanded", "false");
      await expect(
        browser.locator(".docs-nav-popover button.rp-nav-screen-langs"),
      ).not.toBeVisible();

      await trigger.focus();
      await browser.keyboard.press("Enter");
      await expect(trigger).toHaveAttribute("aria-expanded", "true");
    }
  });

  test("closes the hover-opened medium navigation with Escape", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 900, height: 800 });
    await app.open("/");

    const trigger = browser.locator(mediumTrigger);
    const link = browser.locator(".rp-home-hero__action").first();
    await expect(link).toBeVisible();
    await link.focus();
    await trigger.hover();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await expect(link).toBeFocused();

    await browser.keyboard.press("Escape");
    await expect(trigger).toHaveAttribute("aria-expanded", "false");
    await expect(link).toBeFocused();

    // Escape from inside the disclosure still returns focus to the button.
    await trigger.focus();
    await browser.keyboard.press("Enter");
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await browser.keyboard.press("Tab");
    await browser.keyboard.press("Escape");
    await expect(trigger).toHaveAttribute("aria-expanded", "false");
    await expect(trigger).toBeFocused();
  });

  test("toggles the medium navigation with touch taps", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 900, height: 800 });
    await app.open("/");

    const trigger = browser.locator(mediumTrigger);
    const popup = browser.locator(".docs-nav-popover > .rp-hover-group");
    await expect(trigger).toBeVisible();

    // The harness `tap()` sends mouse events, so replay the event order of a
    // Chromium touch tap: a touch pointerdown, then the emulated mouseover for
    // hover and a click whose detail is 1.
    const touchTap = () =>
      browser.evaluate((selector) => {
        const button = document.querySelector(selector);
        if (!button) throw new Error(`Missing ${selector}`);
        button.dispatchEvent(
          new PointerEvent("pointerdown", {
            bubbles: true,
            pointerType: "touch",
          }),
        );
        button.dispatchEvent(new MouseEvent("mouseover", { bubbles: true }));
        button.dispatchEvent(
          new MouseEvent("click", { bubbles: true, detail: 1 }),
        );
        return null;
      }, mediumTrigger);

    // The first tap opens the popup. Its emulated hover must not undo it.
    await touchTap();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await expect(popup).not.toHaveAttribute("inert", "");

    // The second tap closes it and makes its links inert.
    await touchTap();
    await expect(trigger).toHaveAttribute("aria-expanded", "false");
    await expect(popup).toHaveAttribute("inert", "");

    // A third tap reopens it, so the toggle does not latch.
    await touchTap();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
  });

  test("opens the medium navigation with the keyboard after a canceled touch", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 900, height: 800 });
    await app.open("/");

    const trigger = browser.locator(mediumTrigger);
    await expect(trigger).toBeVisible();

    // A canceled touch produces no click, so it must not leave state behind
    // for the next keyboard activation.
    const cancelTouch = () =>
      browser.evaluate((selector) => {
        const button = document.querySelector(selector);
        if (!button) throw new Error(`Missing ${selector}`);
        for (const type of ["pointerdown", "pointercancel"]) {
          button.dispatchEvent(
            new PointerEvent(type, { bubbles: true, pointerType: "touch" }),
          );
        }
        return null;
      }, mediumTrigger);

    for (const key of ["Enter", "Space"]) {
      await trigger.focus();
      await browser.keyboard.press("Enter");
      await expect(trigger).toHaveAttribute("aria-expanded", "true");

      await cancelTouch();
      await browser.keyboard.press("Escape");
      await expect(trigger).toHaveAttribute("aria-expanded", "false");
      await expect(trigger).toBeFocused();

      await browser.keyboard.press(key);
      await expect(trigger).toHaveAttribute("aria-expanded", "true");

      await browser.keyboard.press("Escape");
      await expect(trigger).toHaveAttribute("aria-expanded", "false");
    }
  });

  test("keeps the medium navigation open after hover and a mouse click", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 900, height: 800 });
    await app.open("/");

    const trigger = browser.locator(mediumTrigger);
    await trigger.hover();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await trigger.click();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
  });

  test("skips the compact navigation buttons at 1281px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1281, height: 800 });
    await app.open("/");

    await expect(browser.locator(smallTrigger)).not.toBeVisible();
    await expect(browser.locator(mediumTrigger)).not.toBeVisible();

    const firstHeroLink = screen.getByRole("link", "Get started");
    await expect(firstHeroLink).toBeVisible();
    for (let step = 0; step < 12; step++) {
      await browser.keyboard.press("Tab");
      const active = await browser.evaluate(() => ({
        compact: document.activeElement?.matches(".rp-nav-hamburger") ?? false,
        hero: document.activeElement?.matches(".rp-home-hero__action") ?? false,
      }));
      expect(active.compact).toBe(false);
      if (active.hero) {
        break;
      }
    }
    await expect(firstHeroLink).toBeFocused();
  });
});

// Reject only the Rspress appearance key, as a full or blocked storage does.
// Other keys keep working. The browser runs this function in the page, so it
// cannot use anything from this module.
function rejectAppearanceWrites() {
  const setItem = Storage.prototype.setItem;
  Storage.prototype.setItem = function (key: string, value: string) {
    if (key === "rspress-theme-appearance") {
      throw new DOMException("quota exceeded", "QuotaExceededError");
    }
    return setItem.call(this, key, value);
  };
}

// The queries of the `screen` fixture, whose type the web package does not
// export under its own name.
type Screen = Pick<
  ReturnType<WebFixtures["browser"]["frameLocator"]>,
  "getByRole"
>;

// Return the toggle that a visitor can operate. Compact widths have it inside
// a navigation menu, which this opens with its `menu` trigger.
async function openAppearanceToggle(
  browser: WebFixtures["browser"],
  screen: Screen,
  menu: string | null,
) {
  if (menu) {
    const trigger = browser.locator(menu);
    await trigger.click();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
  }
  const toggle = screen.getByRole("button", "Theme", { exact: true });
  await expect(toggle).toBeVisible();
  return toggle;
}

// Check the document and every mounted toggle, the hidden ones too, so a
// stale desktop or compact control cannot pass behind the visible one.
async function expectEveryToggle(
  browser: WebFixtures["browser"],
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
async function emulatePreference(
  browser: WebFixtures["browser"],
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

// The outline of the focused control. The browser runs this in the page.
function readFocusedOutline() {
  const style = getComputedStyle(document.activeElement!);
  return {
    style: style.outlineStyle,
    width: parseFloat(style.outlineWidth),
    color: style.outlineColor,
  };
}

describe("appearance switch", () => {
  const widths = [
    { width: 375, menu: ".rp-nav-hamburger__sm" },
    { width: 1024, menu: ".rp-nav-hamburger__md" },
    { width: 1281, menu: null },
  ];

  for (const { width, menu } of widths) {
    test(`keeps the appearance in sync when storage rejects writes at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await browser.emulateMedia({ colorScheme: "light" });
      await browser.addInitScript(rejectAppearanceWrites);
      await app.open("/");
      let toggle = await openAppearanceToggle(browser, screen, menu);
      await expectEveryToggle(browser, false);

      for (const dark of [true, false, true]) {
        await toggle.click();
        await expectEveryToggle(browser, dark);
      }
      expect(
        await browser.evaluate(() =>
          window.localStorage.getItem("rspress-theme-appearance"),
        ),
      ).toBeNull();

      await browser.reload();
      toggle = await openAppearanceToggle(browser, screen, menu);
      await expectEveryToggle(browser, false);
    });

    test(`follows a system preference change after two presses at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await browser.emulateMedia({ colorScheme: "light" });
      await app.open("/");
      const toggle = await openAppearanceToggle(browser, screen, menu);
      await expectEveryToggle(browser, false);

      await toggle.click();
      await expectEveryToggle(browser, true);
      await toggle.click();
      await expectEveryToggle(browser, false);

      await browser.emulateMedia({ colorScheme: "dark" });
      await expectEveryToggle(browser, true);
      await toggle.click();
      await expectEveryToggle(browser, false);
    });

    test(`drops a rejected selection when the system preference changes at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await browser.emulateMedia({ colorScheme: "light" });
      await browser.addInitScript(rejectAppearanceWrites);
      await app.open("/");
      const toggle = await openAppearanceToggle(browser, screen, menu);
      await expectEveryToggle(browser, false);

      await toggle.click();
      await expectEveryToggle(browser, true);
      await emulatePreference(browser, "dark");
      await expectEveryToggle(browser, true);
      // The preference returns to the value that the selection replaced. The
      // earlier selection must not return with it.
      await browser.emulateMedia({ colorScheme: "light" });
      await expectEveryToggle(browser, false);
      await toggle.click();
      await expectEveryToggle(browser, true);
    });
  }

  // Negative control: the color assertion must reject a transparent outline
  // on the appearance toggle too.
  test("rejects a transparent appearance focus outline", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await app.open("/");
    await browser.mouse.move(10, 200);
    await browser.evaluate(() => {
      const style = document.createElement("style");
      style.textContent =
        "button.rp-switch-appearance:focus-visible { outline-color: transparent !important; }";
      document.head.append(style);
      return true;
    });

    const toggle = screen.getByRole("button", "Theme", { exact: true });
    await expect(toggle).toBeVisible();
    for (let step = 0; step < 12; step++) {
      await browser.keyboard.press("Tab");
      if (
        await browser.evaluate(
          () =>
            document.activeElement?.matches("button.rp-switch-appearance") ??
            false,
        )
      ) {
        break;
      }
    }
    await expect(toggle).toBeFocused();

    const outline = await browser.evaluate(readFocusedOutline);
    expect(outline.style).toBe("solid");
    expect(outline.width).toBeGreaterThanOrEqual(2);
    expect(computedColorAlpha(outline.color)).toBe(0);
    throws(() => expectVisibleOutlineColor(outline.color));
  });

  test("follows the appearance that another tab selects", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1281, height: 900 });
    await browser.emulateMedia({ colorScheme: "light" });
    await app.open("/");
    const toggle = await openAppearanceToggle(browser, screen, null);
    const [first] = browser.tabs();
    await expectEveryToggle(browser, false);
    await toggle.click();
    await expectEveryToggle(browser, true);

    await browser.newTab();
    await app.open("/");
    await expectEveryToggle(browser, true);
    await toggle.click();
    await expectEveryToggle(browser, false);

    await first!.activate();
    await expectEveryToggle(browser, false);
    await toggle.click();
    await expectEveryToggle(browser, true);
  });

  for (const { width, menu } of widths) {
    for (const { route, label, colorScheme } of [
      { route: "/", label: "Theme", colorScheme: "light" },
      { route: "/ko/", label: "테마", colorScheme: "dark" },
    ] as const) {
      test(`toggles the localized appearance at ${width}px on ${route}`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width, height: 900 });
        await browser.emulateMedia({ colorScheme });
        await app.open(route);
        await browser.mouse.move(10, 200);

        async function tabTo(selector: string, target: Locator) {
          // Wait for the control before the first Tab: the page can still be
          // rendering, or the menu opening, when this runs.
          await expect(target).toBeVisible();
          for (let step = 0; step < 12; step++) {
            await browser.keyboard.press("Tab");
            if (
              await browser.evaluate(
                (target) => document.activeElement?.matches(target) ?? false,
                selector,
              )
            ) {
              break;
            }
          }
        }

        if (menu) {
          const trigger = browser.locator(menu);
          await tabTo(menu, trigger);
          await expect(trigger).toBeFocused();
          await browser.keyboard.press("Enter");
          await expect(trigger).toHaveAttribute("aria-expanded", "true");
        }

        const toggle = screen.getByRole("button", label, { exact: true });
        await tabTo("button.rp-switch-appearance", toggle);
        await expect(toggle).toBeFocused();

        async function expectAppearance(dark: boolean) {
          await expect(toggle).toHaveAttribute("aria-pressed", String(dark));
          expect(
            await browser.evaluate(() =>
              document.documentElement.classList.contains("rp-dark"),
            ),
          ).toBe(dark);
        }

        const startsDark = colorScheme === "dark";
        await expectAppearance(startsDark);
        const outline = await browser.evaluate(readFocusedOutline);
        expect(outline.style).toBe("solid");
        expect(outline.width).toBeGreaterThanOrEqual(2);
        expectVisibleOutlineColor(outline.color);

        await browser.keyboard.press("Enter");
        await expectAppearance(!startsDark);
        await browser.keyboard.press("Space");
        await expectAppearance(startsDark);
        await toggle.tap();
        await expectAppearance(!startsDark);
      });
    }
  }
});

describe("mobile search", () => {
  for (const { path, name } of [
    { path: "/", name: "Search" },
    { path: "/ko/", name: "검색" },
  ]) {
    for (const activation of [
      "Enter",
      "Space",
      "pointer",
      "shortcut",
    ] as const) {
      test(`opens the ${name} panel at 768px with ${activation}`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width: 768, height: 800 });
        await app.open(path);

        const trigger = screen.getByRole("button", name, { exact: true });
        const input = screen.getByRole("combobox", name, { exact: true });
        await expect(trigger).toBeVisible();
        await expect(input).not.toBeVisible();

        if (activation === "pointer") {
          await trigger.click();
        } else if (activation === "shortcut") {
          await pressSearchShortcut(browser);
        } else {
          for (let step = 0; step < 8; step++) {
            await browser.keyboard.press("Tab");
            if (
              await browser.evaluate(
                (label) =>
                  document.activeElement?.getAttribute("aria-label") === label,
                name,
              )
            ) {
              break;
            }
          }
          await expect(trigger).toBeFocused();
          await browser.keyboard.press(activation);
        }

        await expect(input).toBeFocused();
      });
    }
  }
});

describe("medium popup in short viewports", () => {
  const popup = ".docs-nav-popover .rp-hover-group";
  const languages = ".docs-nav-popover button.rp-nav-screen-langs";
  const choices = ".docs-nav-popover .rp-nav-screen-langs-group a[hreflang]";

  // Open the medium popup and its language disclosure from the keyboard.
  async function openLanguages(
    browser: WebFixtures["browser"],
    height: number,
  ) {
    await browser.setViewport({ width: 800, height });
    await browser.mouse.move(10, 200);
    for (const selector of [".rp-nav-hamburger__md", languages]) {
      // Wait for the control before the first Tab: the page can still be
      // rendering after `app.open`, and the popup opens on the first pass.
      await expect(browser.locator(selector)).toBeVisible();
      for (let step = 0; step < 10; step++) {
        await browser.keyboard.press("Tab");
        if (
          await browser.evaluate(
            (target) => document.activeElement?.matches(target) ?? false,
            selector,
          )
        )
          break;
      }
      await expect(browser.locator(selector)).toBeFocused();
      await browser.keyboard.press("Enter");
    }
    await expect(browser.locator(languages)).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    // Measure after the disclosure animation has finished.
    await browser.evaluate(async () => {
      const panel = document.querySelector(
        ".rp-nav-screen-langs-group:not([inert])",
      );
      await Promise.all(
        panel?.getAnimations().map((animation) => animation.finished) ?? [],
      );
      return null;
    });
  }

  // Measure the popup and the last locale choice in CSS pixels.
  const measure = (selectors: { popup: string; choices: string }) => {
    const box = document.querySelector(selectors.popup) as HTMLElement;
    const links = document.querySelectorAll(selectors.choices);
    const last = links[links.length - 1] as HTMLElement;
    const popupRect = box.getBoundingClientRect();
    const lastRect = last.getBoundingClientRect();
    return {
      count: links.length,
      lastLang: last.getAttribute("hreflang"),
      scrollable: box.scrollHeight > box.clientHeight,
      popupBottom: popupRect.bottom,
      viewportHeight: window.innerHeight,
      lastVisible:
        lastRect.top >= popupRect.top &&
        lastRect.bottom <= popupRect.bottom + 0.5 &&
        lastRect.bottom <= window.innerHeight,
    };
  };

  // Sends wheel input at the center of the popup and returns the page scroll
  // position from before the input.
  async function wheelOverPopup(browser: WebFixtures["browser"]) {
    const pointer = await browser.evaluate((selector) => {
      const rect = document.querySelector(selector)!.getBoundingClientRect();
      return {
        x: rect.left + rect.width / 2,
        y: rect.top + rect.height / 2,
        scrollY: window.scrollY,
      };
    }, popup);
    await browser.mouse.move(pointer.x, pointer.y);
    await browser.mouse.wheel(0, 400);
    return pointer.scrollY;
  }

  const readScroll = (selectors: { popup: string; choices: string }) => {
    const box = document.querySelector(selectors.popup) as HTMLElement;
    const links = document.querySelectorAll(selectors.choices);
    const last = links[links.length - 1] as HTMLElement;
    const popupRect = box.getBoundingClientRect();
    const lastRect = last.getBoundingClientRect();
    return {
      popupScrolled: box.scrollTop > 0,
      lastVisible:
        lastRect.top >= popupRect.top &&
        lastRect.bottom <= popupRect.bottom + 0.5 &&
        lastRect.bottom <= window.innerHeight,
      scrollY: window.scrollY,
    };
  };

  test("keeps every language choice reachable at 800x300", async ({
    app,
    browser,
  }) => {
    await app.open("/");
    await openLanguages(browser, 300);

    const before = await browser.evaluate(measure, { popup, choices });
    // Eight locales: the current one is not a link.
    expect(before.count).toBe(7);
    expect(before.scrollable).toBe(true);
    expect(before.popupBottom).toBeLessThanOrEqual(before.viewportHeight);

    // The last locale starts below the fold of the popup.
    expect(before.lastVisible).toBe(false);

    // Scroll with real wheel input over the popup, as a visitor would. A
    // programmatic scrollTop assignment also works when the popup has
    // `overflow-y: hidden`, so it cannot prove that the popup scrolls.
    const scrollY = await wheelOverPopup(browser);
    await expect
      .poll(() => browser.evaluate(readScroll, { popup, choices }))
      .toEqual({ popupScrolled: true, lastVisible: true, scrollY });

    const after = await browser.evaluate(measure, { popup, choices });
    expect(after.lastLang).toBe("pt-BR");
    expect(after.lastVisible).toBe(true);
    await app.screenshot("medium-popup-short-viewport-last-locale");

    await browser.locator(`${choices}[hreflang="pt-BR"]`).click();
    await expect(browser.locator("html")).toHaveAttribute("lang", "pt-BR");
  });

  // Negative control: wheel input must not move a popup that hides its
  // overflow, although a script can still scroll it.
  test("does not scroll a hidden-overflow popup with wheel input", async ({
    app,
    browser,
  }) => {
    await app.open("/");
    await openLanguages(browser, 300);
    await browser.evaluate((selector) => {
      const box = document.querySelector<HTMLElement>(selector)!;
      box.style.setProperty("overflow-y", "hidden", "important");
      return null;
    }, popup);

    await wheelOverPopup(browser);
    // Wheel scrolling is asynchronous. Give it time to apply before the read.
    await browser.evaluate(
      () => new Promise<null>((resolve) => setTimeout(resolve, 500, null)),
    );
    const wheeled = await browser.evaluate(readScroll, { popup, choices });
    expect(wheeled.popupScrolled).toBe(false);
    expect(wheeled.lastVisible).toBe(false);

    await browser.evaluate((selector) => {
      const box = document.querySelector(selector) as HTMLElement;
      box.scrollTop = box.scrollHeight;
      return null;
    }, popup);
    const scripted = await browser.evaluate(readScroll, { popup, choices });
    expect(scripted.lastVisible).toBe(true);
  });

  test("keeps focus and Escape working in a short medium popup", async ({
    app,
    browser,
  }) => {
    await app.open("/");
    await openLanguages(browser, 300);
    const trigger = browser.locator(".rp-nav-hamburger__md");

    await browser.keyboard.press("Escape");
    await expect(browser.locator(languages)).toBeFocused();
    await expect(browser.locator(languages)).toHaveAttribute(
      "aria-expanded",
      "false",
    );
    await browser.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
    await expect(trigger).toHaveAttribute("aria-expanded", "false");
  });

  test("keeps a tall medium popup unscrolled at 800x800", async ({
    app,
    browser,
  }) => {
    await app.open("/");
    await openLanguages(browser, 800);

    const metrics = await browser.evaluate(measure, { popup, choices });
    expect(metrics.count).toBe(7);
    expect(metrics.scrollable).toBe(false);
    expect(metrics.lastVisible).toBe(true);
  });
});

describe("brand colors", () => {
  // An undefined custom property would make the probe inherit the body color.
  // Fail before resolving the probe so that inherited color cannot pass a check.
  const installColorKit = () =>
    function () {
      const parse = (color: string): Rgba => {
        // `color-mix()` computes to `color(srgb r g b / a)` with 0..1 channels,
        // while `rgb()` and `rgba()` use 0..255 channels.
        if (color.startsWith("color(") && !color.startsWith("color(srgb ")) {
          throw new Error(`Unsupported color space in ${color}`);
        }
        const scale = color.startsWith("color(") ? 255 : 1;
        // Keep the sign of every component: CSS allows negative components,
        // and dropping the minus would measure a different color.
        const channels = (color.match(/-?\d*\.?\d+(?:e[-+]?\d+)?/gi) ?? []).map(
          Number,
        );
        const [r, g, b] = channels.slice(0, 3).map((value) => value * scale);
        // The contrast math covers only the sRGB gamut and does no gamut
        // mapping, so an out-of-gamut color fails instead of being guessed.
        if ([r, g, b].some((value) => value! < 0 || value! > 255)) {
          throw new Error(`Unsupported out-of-gamut color ${color}`);
        }
        return { r: r!, g: g!, b: b!, a: channels[3] ?? 1 };
      };
      const resolve = (name: string): Rgba => {
        if (
          !getComputedStyle(document.documentElement)
            .getPropertyValue(name)
            .trim()
        ) {
          throw new Error(`${name} is not defined`);
        }
        const probe = document.createElement("span");
        document.body.append(probe);
        probe.style.color = `var(${name})`;
        const color = parse(getComputedStyle(probe).color);
        probe.remove();
        return color;
      };
      // Composites a translucent foreground over an opaque background.
      const over = (foreground: Rgba, background: Rgba): Rgba => ({
        r: foreground.r * foreground.a + background.r * (1 - foreground.a),
        g: foreground.g * foreground.a + background.g * (1 - foreground.a),
        b: foreground.b * foreground.a + background.b * (1 - foreground.a),
        a: 1,
      });
      // Reads the color stops of a computed `linear-gradient(...)`. It splits
      // the gradient into its top-level arguments and returns one color per
      // color stop. It skips the optional leading direction and the bare
      // interpolation hints, and ignores the optional stop positions. It
      // throws when a stop uses a syntax that `parse` cannot read, such as
      // `oklab()`, `oklch()` or `hsl()`. A regex scan for known color
      // functions would drop such a stop and check the remaining colors only.
      const stops = (image: string): Rgba[] => {
        const prefix = "linear-gradient(";
        if (!image.startsWith(prefix) || !image.endsWith(")")) {
          throw new Error(`Expected a linear-gradient(), got ${image}`);
        }
        const args: string[] = [];
        let depth = 0;
        let start = prefix.length;
        for (let i = start; i < image.length - 1; i += 1) {
          const char = image[i];
          if (char === "(") {
            depth += 1;
          } else if (char === ")") {
            depth -= 1;
            if (depth < 0) {
              throw new Error(`Unbalanced parentheses in ${image}`);
            }
          } else if (char === "," && depth === 0) {
            args.push(image.slice(start, i).trim());
            start = i + 1;
          }
        }
        if (depth !== 0) {
          throw new Error(`Unbalanced parentheses in ${image}`);
        }
        args.push(image.slice(start, image.length - 1).trim());

        const length = "-?(?:\\d*\\.)?\\d+(?:%|[a-z]+)?";
        const direction = new RegExp(
          `^(?:to\\s|in\\s|-?(?:\\d*\\.)?\\d+(?:deg|grad|rad|turn)$)`,
        );
        const hint = new RegExp(`^${length}$`);
        const stop = new RegExp(
          `^(rgba?\\([^()]*\\)|color\\(srgb [^()]*\\))((?:\\s+${length}){0,2})$`,
        );
        const candidates = args.filter(
          (arg, index) =>
            !(index === 0 && direction.test(arg)) && !hint.test(arg),
        );
        const unsupported = candidates.filter((arg) => !stop.test(arg));
        if (unsupported.length > 0) {
          throw new Error(
            `Unsupported gradient color stop ${unsupported
              .map((arg) => `"${arg}"`)
              .join(", ")} in ${image}`,
          );
        }
        const found = candidates.map((arg) => parse(stop.exec(arg)![1]!));
        if (found.length !== candidates.length) {
          throw new Error(
            `Parsed ${found.length} of ${candidates.length} gradient color stops in ${image}`,
          );
        }
        if (found.length < 2) {
          throw new Error(`Expected a gradient with color stops, got ${image}`);
        }
        return found;
      };
      const luminance = ({ r, g, b }: Rgba) => {
        const [lr, lg, lb] = [r, g, b].map((value) => {
          const channel = value / 255;
          return channel <= 0.03928
            ? channel / 12.92
            : ((channel + 0.055) / 1.055) ** 2.4;
        });
        return 0.2126 * lr! + 0.7152 * lg! + 0.0722 * lb!;
      };
      const ratio = (foreground: Rgba, background: Rgba) => {
        const first = luminance(foreground);
        const second = luminance(background);
        return (
          (Math.max(first, second) + 0.05) / (Math.min(first, second) + 0.05)
        );
      };
      // Every element composites its whole subtree as a group, so a faded
      // ancestor fades the element even when its own opacity stays 1.
      const effectiveOpacity = (element: Element) => {
        let opacity = 1;
        for (
          let node: Element | null = element;
          node;
          node = node.parentElement
        ) {
          opacity *= Number(getComputedStyle(node).opacity);
        }
        return opacity;
      };
      // Contrast as painted: group opacity fades the foreground and the
      // surface under it toward the opaque page behind the faded group. The
      // surface must be opaque.
      const renderedRatio = (
        foreground: Rgba,
        surface: Rgba,
        page: Rgba,
        opacity: number,
      ) => {
        const fade = (color: Rgba) => over({ ...color, a: opacity }, page);
        return ratio(fade(over(foreground, surface)), fade(surface));
      };
      const kit: ColorKit = {
        parse,
        resolve,
        over,
        stops,
        ratio,
        effectiveOpacity,
        renderedRatio,
      };
      (window as unknown as { colorKit: ColorKit }).colorKit = kit;
      return true;
    };

  type BrandContrast = { token: string; surface: string; ratio: number };

  const readBrandContrast = () =>
    function (checkDarkContrast: boolean) {
      const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
      const join = ({ r, g, b }: Rgba) => [r, g, b].join(",");
      const brand = kit.resolve("--rp-c-brand");
      const brandLight = kit.resolve("--rp-c-brand-light");
      const brandLighter = kit.resolve("--rp-c-brand-lighter");
      const palette = {
        brand: join(brand),
        brandLight: join(brandLight),
        brandLighter: join(brandLighter),
        brandDark: join(kit.resolve("--rp-c-brand-dark")),
        brandDarker: join(kit.resolve("--rp-c-brand-darker")),
      };
      if (!checkDarkContrast) {
        return { ...palette, contrasts: [] };
      }

      const surfaces = [
        "--rp-c-bg",
        "--rp-c-bg-soft",
        "--rp-c-bg-mute",
        "--rp-c-bg-alt",
      ].map((surface) => {
        const background = kit.resolve(surface);
        if (background.a !== 1) {
          throw new Error(
            `${surface} must be opaque, got alpha ${background.a}`,
          );
        }
        return { surface, background };
      });
      const tokens = [
        { token: "--rp-c-brand", foreground: brand },
        { token: "--rp-c-brand-light", foreground: brandLight },
        { token: "--rp-c-brand-lighter", foreground: brandLighter },
      ];
      const contrasts: BrandContrast[] = tokens.flatMap(
        ({ token, foreground }) =>
          surfaces.map(({ surface, background }) => ({
            token,
            surface,
            ratio: kit.ratio(kit.over(foreground, background), background),
          })),
      );
      return { ...palette, contrasts };
    };

  const expectDarkBrandContrast = ({
    token,
    surface,
    ratio,
  }: BrandContrast) => {
    expect(ratio, `${token} over ${surface}`).toBeGreaterThanOrEqual(4.5);
  };

  const setBrandMode = (browser: WebFixtures["browser"], dark: boolean) =>
    browser.evaluate((dark) => {
      document.documentElement.classList.toggle("rp-dark", dark);
      return true;
    }, dark);

  const openBrandGuide = async ({
    app,
    browser,
  }: Pick<WebFixtures, "app" | "browser">) => {
    await app.open("/guide/introduction");
    await browser.evaluate(installColorKit());
  };

  // Fades the wrapper of each matched element, or restores it with an empty
  // value. The element keeps its own computed colors, so only a check that
  // applies ancestor opacity can see the change.
  const setWrapperOpacity = (
    browser: WebFixtures["browser"],
    selector: string,
    opacity: string,
  ) =>
    browser.evaluate(
      ({ selector, opacity }) => {
        const elements = document.querySelectorAll(selector);
        if (elements.length === 0) {
          throw new Error(`Nothing matches ${selector}`);
        }
        for (const element of elements) {
          element.parentElement!.style.opacity = opacity;
        }
        return true;
      },
      { selector, opacity },
    );

  for (const colorScheme of ["light", "dark"] as const) {
    for (const { platform, label, shortcut } of [
      { platform: "MacIntel", label: "⌘K", shortcut: "Meta+k" },
      { platform: "Linux x86_64", label: "CtrlK", shortcut: "Control+k" },
    ]) {
      test(`keeps the ${label} search shortcut readable in ${colorScheme} mode`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width: 1440, height: 900 });
        await browser.emulateMedia({ colorScheme });
        await browser.addInitScript((platform) => {
          Object.defineProperty(navigator, "platform", { value: platform });
        }, platform);
        await app.open("/");
        await browser.evaluate(installColorKit());

        await expect
          .poll(() =>
            browser.evaluate(() =>
              document.documentElement.classList.contains("rp-dark"),
            ),
          )
          .toBe(colorScheme === "dark");
        const selector = ".rp-search-button__hotkey";
        const hotkey = browser.locator(selector);
        await expect(hotkey).toBeVisible();
        await expect(hotkey).toHaveText(label);
        const readStyle = () =>
          browser.evaluate((selector) => {
            const element = document.querySelector(selector);
            if (!element) throw new Error("Missing search shortcut label");
            const { colorKit: kit } = window as unknown as {
              colorKit: ColorKit;
            };
            const { color, backgroundColor } = getComputedStyle(element);
            const page = kit.resolve("--rp-c-bg");
            const surface = kit.over(kit.parse(backgroundColor), page);
            const opacity = kit.effectiveOpacity(element);
            return {
              color,
              backgroundColor,
              opacity,
              contrast: kit.renderedRatio(
                kit.parse(color),
                surface,
                page,
                opacity,
              ),
            };
          }, selector);
        await expect.poll(async () => (await readStyle()).opacity).toBe(1);
        const stock = await readStyle();
        expect(
          stock.contrast,
          `${label} in ${colorScheme} mode`,
        ).toBeGreaterThanOrEqual(4.5);
        await app.screenshot(
          `search-shortcut-${label === "⌘K" ? "cmd" : "ctrl"}-${colorScheme}`,
        );

        await setWrapperOpacity(browser, selector, "0.01");
        const faded = await readStyle();
        expect(faded.color).toBe(stock.color);
        expect(faded.backgroundColor).toBe(stock.backgroundColor);
        expect(faded.contrast).toBeLessThan(4.5);
        await setWrapperOpacity(browser, selector, "");
        await expect.poll(async () => (await readStyle()).opacity).toBe(1);

        await browser.keyboard.press(shortcut);
        await expect(
          screen.getByRole("combobox", "Search", { exact: true }),
        ).toBeFocused();
      });
    }
  }

  const readSearchResults = () =>
    function () {
      const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
      return Array.from(
        document.querySelectorAll(".rp-suggest-item__title"),
        (title) => {
          const link = title.closest(".rp-suggest-item__link");
          if (!link) {
            throw new Error("The search result title has no row link");
          }
          const foreground = getComputedStyle(title).color;
          const background = getComputedStyle(link).backgroundColor;
          const page = kit.resolve("--rp-c-bg");
          const surface = kit.over(kit.parse(background), page);
          const opacity = kit.effectiveOpacity(title);
          return {
            title: title.textContent?.trim(),
            current: Boolean(link.closest(".rp-suggest-item--current")),
            foreground,
            background,
            opacity,
            contrast: kit.renderedRatio(
              kit.parse(foreground),
              surface,
              page,
              opacity,
            ),
          };
        },
      );
    };

  for (const mode of ["light", "dark"] as const) {
    test(`keeps search result titles readable in ${mode} mode`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(installColorKit());
      await browser.evaluate((dark) => {
        document.documentElement.classList.toggle("rp-dark", dark);
        return true;
      }, mode === "dark");

      await screen.getByRole("button", /^Search/).tap();
      await screen
        .getByRole("combobox", "Search", { exact: true })
        .fill("hardware");
      const readResults = () => browser.evaluate(readSearchResults());
      // The panel fades in, so wait for the results to be fully painted too.
      await expect
        .poll(async () => {
          const results = await readResults();
          const titles = results.map((result) => result.title);
          return (
            titles.includes("Introduction") &&
            titles.includes("Getting started") &&
            results.every((result) => result.opacity === 1)
          );
        })
        .toBe(true);

      const before = await readResults();
      const initialIndex = before.findIndex((result) => result.current);
      expect(initialIndex).toBeGreaterThanOrEqual(0);
      const nextIndex = (initialIndex + 1) % before.length;

      await browser.keyboard.press("ArrowDown");
      await expect
        .poll(async () =>
          (await readResults()).findIndex((result) => result.current),
        )
        .toBe(nextIndex);

      const after = await readResults();
      expect(after[initialIndex]?.current).toBe(false);
      for (const results of [before, after]) {
        const current = results.filter((result) => result.current);
        expect(current).toHaveLength(1);
        expect(current[0]?.foreground).toBe("rgb(255, 255, 255)");
        expect(current[0]?.background).toBe("rgb(59, 91, 253)");
        for (const result of results) {
          expect(result.contrast).toBeGreaterThanOrEqual(4.5);
        }
      }

      await setWrapperOpacity(browser, ".rp-suggest-item__title", "0.01");
      const faded = await readResults();
      expect(faded).toHaveLength(after.length);
      for (const [index, result] of faded.entries()) {
        expect(result.foreground).toBe(after[index]?.foreground);
        expect(result.background).toBe(after[index]?.background);
        expect(result.contrast).toBeLessThan(4.5);
      }
    });
  }

  // Adds a minimal overview group, which Rspress renders on its overview
  // pages, because neither app has such a page. It reuses the Rspress class
  // names, so the real Rspress and theme styles apply.
  const addOverviewGroup = () =>
    function () {
      const group = document.createElement("div");
      group.style.cssText =
        "position:fixed;top:80px;left:200px;right:200px;z-index:9999;padding:24px;background:var(--rp-c-bg)";
      group.innerHTML =
        '<div class="rp-overview-group"><div class="rp-overview-group__item">' +
        '<div class="rp-overview-group__item__title">' +
        '<a class="rp-overview-group__item__title__link" href="#">Overview group</a>' +
        "</div></div></div>";
      document.body.append(group);
      return true;
    };

  // Composites the hover background over each page surface, then composites
  // the hovered link text over that background.
  const readOverviewHover = () =>
    function () {
      const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
      const link = document.querySelector(
        ".rp-overview-group__item__title__link",
      );
      const title = document.querySelector(".rp-overview-group__item__title");
      if (!link || !title) {
        throw new Error("The overview group is missing");
      }
      const text = kit.parse(getComputedStyle(link).color);
      const hover = kit.parse(getComputedStyle(title).backgroundColor);
      const expected = kit.resolve("--rp-c-overview-group-bg-hover");
      const opacity = kit.effectiveOpacity(link);
      const ratioOverSurface = (surface: string) => {
        const page = kit.resolve(surface);
        return kit.renderedRatio(text, kit.over(hover, page), page, opacity);
      };
      const key = ({ r, g, b, a }: Rgba) =>
        [r, g, b, a].map((value) => value.toFixed(3)).join(",");
      return {
        // True once the title background transition reached its end value.
        settled: link.matches(":hover") && key(hover) === key(expected),
        textMatchesBrand: key(text) === key(kit.resolve("--rp-c-brand")),
        text: key(text),
        hover: key(hover),
        ratioOverBg: ratioOverSurface("--rp-c-bg"),
        ratioOverBgSoft: ratioOverSurface("--rp-c-bg-soft"),
      };
    };

  const heroButtonSelector = ".rp-home-hero__action.rp-button--brand";
  const wordmarkSelector = ".rp-home-hero__title-brand";

  const readHeroButtonContrast = async (fixtures: WebFixtures) => {
    const { stops, label, buttonLabelLowest, ...state } =
      await fixtures.browser.evaluate((selector) => {
        const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
        const button = document.querySelector(selector);
        if (!button) {
          throw new Error("The hero button is missing");
        }

        const style = getComputedStyle(button);
        const label = kit.parse(style.color);
        const stops = kit.stops(style.backgroundImage);
        const backing = stops.some((stop) => stop.a < 1)
          ? kit.parse(style.backgroundColor)
          : null;
        const effectiveOpacity = kit.effectiveOpacity(button);

        return {
          label,
          stops,
          buttonOpacity: Number(style.opacity),
          effectiveOpacity,
          buttonTransition: style.transitionProperty,
          buttonShadow: style.boxShadow,
          buttonHovered: button.matches(":hover"),
          buttonAnimating: button.getAnimations().length > 0,
          buttonLabelLowest:
            backing && backing.a !== 1
              ? null
              : Math.min(
                  ...stops.map((stop) =>
                    kit.ratio(label, backing ? kit.over(stop, backing) : stop),
                  ),
                ),
        };
      }, heroButtonSelector);

    return {
      ...state,
      label: [label.r, label.g, label.b, label.a].join(","),
      buttonStopAlphas: stops.map((stop) => stop.a),
      buttonInteriorLowest: await readHeroButtonInterior(
        fixtures,
        state.effectiveOpacity,
      ),
      buttonLabelLowest:
        buttonLabelLowest ??
        (await readHeroBackdrop(
          fixtures,
          "hero-button-backing",
          heroButtonSelector,
          {
            "background-image": "none",
            color: "transparent",
            "-webkit-text-fill-color": "transparent",
            "text-shadow": "none",
          },
          stops,
          label,
        )),
    };
  };

  // Samples the colors that the browser actually paints across the hero
  // button, label hidden, and returns the lowest contrast of the label color
  // against them. The stop list cannot see colors between stops: their
  // positions and the interpolation space (for example `in hsl longer hue`)
  // decide what is painted there.
  const readHeroButtonInterior = async (
    { app, browser }: WebFixtures,
    effectiveOpacity: number,
  ) => {
    const { originalStyles, ...sample } = await browser.evaluate(
      async ({ selector }) => {
        await document.fonts.ready;
        const element = document.querySelector<HTMLElement>(selector);
        if (!element) {
          throw new Error("The hero button is missing");
        }
        const style = getComputedStyle(element);
        // Read the label color before the label is hidden: `style` is live.
        const label = style.color;
        const rect = element.getBoundingClientRect();
        // Rounded corners paint the page behind the button. Stay inside them.
        const radius = Math.min(
          parseFloat(style.borderTopLeftRadius) || 0,
          rect.width / 2,
          rect.height / 2,
        );
        const inset = Math.ceil(radius * 0.35) + 1;
        const hiddenStyles = {
          color: "transparent",
          "-webkit-text-fill-color": "transparent",
          "text-shadow": "none",
        };
        const originalStyles = Object.entries(hiddenStyles).map(
          ([property, value]) => {
            const original = element.style.getPropertyValue(property);
            const priority = element.style.getPropertyPriority(property);
            element.style.setProperty(property, value, "important");
            return { property, original, priority };
          },
        );
        return {
          area: {
            left: rect.left + inset,
            top: rect.top + inset,
            right: rect.right - inset,
            bottom: rect.bottom - inset,
          },
          label,
          width: window.innerWidth,
          height: window.innerHeight,
          originalStyles,
        };
      },
      { selector: heroButtonSelector },
    );

    let screenshot: string;
    try {
      screenshot = await app.screenshot("hero-button-interior");
    } finally {
      await browser.evaluate(
        ({ selector, originalStyles }) => {
          const element = document.querySelector<HTMLElement>(selector);
          if (!element) {
            throw new Error("Cannot restore the hero button");
          }
          for (const { property, original, priority } of originalStyles) {
            element.style.setProperty(property, original, priority);
          }
          return true;
        },
        { selector: heroButtonSelector, originalStyles },
      );
    }

    const png = await readFile(screenshot, "base64");
    return browser.evaluate(
      async ({ png, area, label, width, height, effectiveOpacity }) => {
        const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
        const image = new Image();
        image.src = `data:image/png;base64,${png}`;
        await image.decode();
        const canvas = document.createElement("canvas");
        canvas.width = image.naturalWidth;
        canvas.height = image.naturalHeight;
        const context = canvas.getContext("2d");
        if (!context) {
          throw new Error("Cannot sample the hero button: no canvas");
        }
        context.drawImage(image, 0, 0);
        const scaleX = canvas.width / width;
        const scaleY = canvas.height / height;
        const left = Math.max(0, Math.ceil(area.left * scaleX));
        const top = Math.max(0, Math.ceil(area.top * scaleY));
        const right = Math.min(canvas.width, Math.floor(area.right * scaleX));
        const bottom = Math.min(
          canvas.height,
          Math.floor(area.bottom * scaleY),
        );
        if (right <= left || bottom <= top) {
          throw new Error("The hero button interior is not in the screenshot");
        }
        const { data } = context.getImageData(
          left,
          top,
          right - left,
          bottom - top,
        );
        // The label fades with the button and with every ancestor.
        const parsed = kit.parse(label);
        const text = { ...parsed, a: parsed.a * effectiveOpacity };
        let lowest = Infinity;
        for (let i = 0; i < data.length; i += 4) {
          if (data[i + 3] !== 255) {
            throw new Error("A hero button pixel is translucent");
          }
          const paint = { r: data[i]!, g: data[i + 1]!, b: data[i + 2]!, a: 1 };
          lowest = Math.min(lowest, kit.ratio(kit.over(text, paint), paint));
        }
        return lowest;
      },
      { png, ...sample, effectiveOpacity },
    );
  };

  // The stops alone can pass while a color between them fails, so the painted
  // interior must pass too.
  const expectReadableHeroButton = (
    state: { buttonLabelLowest: number; buttonInteriorLowest: number },
    phase: string,
  ) => {
    expect(
      state.buttonLabelLowest,
      `Hero button gradient stop contrast (${phase})`,
    ).toBeGreaterThanOrEqual(4.5);
    expect(
      state.buttonInteriorLowest,
      `Hero button interior contrast (${phase})`,
    ).toBeGreaterThanOrEqual(4.5);
  };

  const expectOpaqueHeroButtonStops = (alphas: number[], phase: string) => {
    for (const [index, alpha] of alphas.entries()) {
      expect(
        alpha,
        `Hero button gradient stop ${index + 1} opacity (${phase})`,
      ).toBe(1);
    }
  };

  const readHeroBackdrop = async (
    { app, browser }: WebFixtures,
    screenshotLabel: string,
    selector: string,
    hiddenStyles: Record<string, string>,
    stops: Rgba[],
    label?: Rgba,
  ) => {
    const { originalStyles, ...sample } = await browser.evaluate(
      async ({ selector, hiddenStyles }) => {
        await document.fonts.ready;
        const element = document.querySelector<HTMLElement>(selector);
        if (!element) {
          throw new Error(`Cannot find the hero backdrop target ${selector}`);
        }

        const text = document.createRange();
        text.selectNodeContents(element);
        // The element can be wider than the text it paints.
        const rects = Array.from(
          text.getClientRects(),
          ({ left, top, right, bottom }) => ({ left, top, right, bottom }),
        );
        const originalStyles = Object.entries(hiddenStyles).map(
          ([property, value]) => {
            const original = element.style.getPropertyValue(property);
            const priority = element.style.getPropertyPriority(property);
            element.style.setProperty(property, value, "important");
            return { property, original, priority };
          },
        );
        return {
          rects,
          width: window.innerWidth,
          height: window.innerHeight,
          originalStyles,
        };
      },
      { selector, hiddenStyles },
    );

    let screenshot: string;
    try {
      screenshot = await app.screenshot(screenshotLabel);
    } finally {
      await browser.evaluate(
        ({ selector, originalStyles }) => {
          const element = document.querySelector<HTMLElement>(selector);
          if (!element) {
            throw new Error(
              `Cannot restore the hero backdrop target ${selector}`,
            );
          }
          for (const { property, original, priority } of originalStyles) {
            element.style.setProperty(property, original, priority);
          }
          return true;
        },
        { selector, originalStyles },
      );
    }

    const png = await readFile(screenshot, "base64");
    return browser.evaluate(
      async ({ png, rects, stops, width, height, selector, label }) => {
        const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
        const image = new Image();
        image.src = `data:image/png;base64,${png}`;
        await image.decode();
        const canvas = document.createElement("canvas");
        canvas.width = image.naturalWidth;
        canvas.height = image.naturalHeight;
        const context = canvas.getContext("2d");
        if (!context) {
          throw new Error(
            `Cannot sample the hero backdrop for ${selector}: canvas is unavailable`,
          );
        }
        context.drawImage(image, 0, 0);

        // Convert viewport CSS coordinates to screenshot pixels and clip them
        // to the part of each text rectangle that the browser captured.
        const scaleX = canvas.width / width;
        const scaleY = canvas.height / height;
        let lowest = Infinity;
        for (const rect of rects) {
          const left = Math.max(0, Math.floor(rect.left * scaleX));
          const top = Math.max(0, Math.floor(rect.top * scaleY));
          const right = Math.min(canvas.width, Math.ceil(rect.right * scaleX));
          const bottom = Math.min(
            canvas.height,
            Math.ceil(rect.bottom * scaleY),
          );
          if (right <= left || bottom <= top) {
            continue;
          }
          const { data } = context.getImageData(
            left,
            top,
            right - left,
            bottom - top,
          );
          for (let i = 0; i < data.length; i += 4) {
            if (data[i + 3] !== 255) {
              throw new Error(
                `Cannot sample the hero backdrop for ${selector}: a text backing pixel is translucent`,
              );
            }
            const backdrop = {
              r: data[i]!,
              g: data[i + 1]!,
              b: data[i + 2]!,
              a: 1,
            };
            for (const stop of stops) {
              lowest = Math.min(
                lowest,
                kit.ratio(kit.over(stop, backdrop), label ?? backdrop),
              );
            }
          }
        }
        if (!Number.isFinite(lowest)) {
          throw new Error(
            `Cannot sample the hero backdrop for ${selector}: the screenshot has no visible text pixels`,
          );
        }
        return lowest;
      },
      { png, ...sample, stops, selector, label: label ?? null },
    );
  };

  const readWordmarkContrast = async (
    fixtures: WebFixtures,
    screenshotLabel: string,
  ) => {
    const { stops, renderedStops, opacity, wordmarkBackgroundLowest } =
      await fixtures.browser.evaluate((selector) => {
        const element = document.querySelector(selector);
        if (!element) {
          throw new Error("The hero wordmark is missing");
        }
        const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
        const stops = kit.stops(getComputedStyle(element).backgroundImage);
        // The rendered alpha of a gradient stop also depends on the element's
        // own opacity and on the opacity of every ancestor.
        const opacity = kit.effectiveOpacity(element);
        const renderedStops = stops.map((stop) => ({
          ...stop,
          a: stop.a * opacity,
        }));
        const background = kit.resolve("--rp-c-bg");
        if (background.a !== 1) {
          throw new Error("The hero wordmark needs an opaque --rp-c-bg");
        }
        return {
          stops,
          renderedStops,
          opacity,
          wordmarkBackgroundLowest: Math.min(
            ...renderedStops.map((stop) =>
              kit.ratio(kit.over(stop, background), background),
            ),
          ),
        };
      }, wordmarkSelector);

    return {
      stops,
      opacity,
      wordmarkBackgroundLowest,
      wordmarkGlowLowest: await readHeroBackdrop(
        fixtures,
        screenshotLabel,
        wordmarkSelector,
        { visibility: "hidden" },
        renderedStops,
      ),
    };
  };

  // Reads the hovered 404 home link and its colors against the page background.
  const readNotFoundLink = () =>
    function () {
      const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
      const link = document.querySelector(".rp-not-found__home-link");
      if (!link) {
        throw new Error("The 404 home link is missing");
      }
      const style = getComputedStyle(link);
      const background = kit.resolve("--rp-c-bg");
      if (background.a !== 1) {
        throw new Error("--rp-c-bg must be opaque");
      }
      const text = kit.parse(style.color);
      const border = kit.parse(style.borderTopColor);
      const opacity = kit.effectiveOpacity(link);
      const join = ({ r, g, b }: Rgba) => [r, g, b].join(",");
      return {
        hovered: link.matches(":hover"),
        animating: link.getAnimations().length > 0,
        color: join(text),
        borderColor: join(border),
        // A border keeps its computed color at zero width or with a `none`
        // style, so the color alone cannot prove that a border is painted.
        borderWidth: parseFloat(style.borderTopWidth),
        borderStyle: style.borderTopStyle,
        brandDark: join(kit.resolve("--rp-c-brand-dark")),
        textRatio: kit.renderedRatio(text, background, background, opacity),
        borderRatio: kit.renderedRatio(border, background, background, opacity),
      };
    };

  const readSettledNotFoundLink = async (browser: WebFixtures["browser"]) => {
    await expect
      .poll(async () => {
        const { hovered, animating } =
          await browser.evaluate(readNotFoundLink());
        return hovered && !animating;
      })
      .toBe(true);
    return browser.evaluate(readNotFoundLink());
  };

  // Expects the hovered 404 home link to paint a visible border, not only to
  // carry a border color.
  const expectNotFoundLinkBorderPainted = (link: {
    borderWidth: number;
    borderStyle: string;
  }) => {
    expect(link.borderWidth).toBeGreaterThan(0);
    expect(["none", "hidden"]).not.toContain(link.borderStyle);
  };

  const overrideNotFoundLink = (
    browser: WebFixtures["browser"],
    text: string,
    border: string,
    borderWidth = "",
  ) =>
    browser.evaluate(
      ({ text, border, borderWidth }) => {
        const link = document.querySelector<HTMLElement>(
          ".rp-not-found__home-link",
        );
        if (!link) {
          throw new Error("The 404 home link is missing");
        }
        link.style.color = text;
        link.style.borderColor = border;
        link.style.borderWidth = borderWidth;
        return true;
      },
      { text, border, borderWidth },
    );

  test("keeps brand text at 4.5:1 or more on every dark surface", async ({
    app,
    browser,
  }) => {
    await openBrandGuide({ app, browser });
    await setBrandMode(browser, true);

    const dark = await browser.evaluate(readBrandContrast(), true);

    expect(dark.brand).toBe("138,160,255");
    expect(dark.brandLight).toBe("163,180,255");
    expect(dark.brandLighter).toBe("192,204,255");
    expect(dark.contrasts).toHaveLength(12);
    for (const contrast of dark.contrasts) {
      expectDarkBrandContrast(contrast);
    }
  });

  test("keeps the light brand and the hero gradient colors unchanged", async ({
    app,
    browser,
  }) => {
    await openBrandGuide({ app, browser });
    await setBrandMode(browser, false);
    const light = await browser.evaluate(readBrandContrast(), false);
    await setBrandMode(browser, true);
    const dark = await browser.evaluate(readBrandContrast(), false);

    expect(light.brand).toBe("59,91,253");
    expect(dark.brandDark).toBe(light.brandDark);
    expect(dark.brandDarker).toBe(light.brandDarker);
  });

  const overrideBrandProperty = (
    browser: WebFixtures["browser"],
    property: string,
    value: string,
  ) =>
    browser.evaluate(
      ({ property, value }) => {
        document.documentElement.style.setProperty(property, value);
        return true;
      },
      { property, value },
    );

  for (const [token, rgb] of [
    ["--rp-c-brand", "138,160,255"],
    ["--rp-c-brand-light", "163,180,255"],
    ["--rp-c-brand-lighter", "192,204,255"],
  ] as const) {
    test(`rejects insufficient contrast for translucent ${token}`, async ({
      app,
      browser,
    }) => {
      await openBrandGuide({ app, browser });
      await setBrandMode(browser, true);
      await overrideBrandProperty(browser, token, `rgba(${rgb}, 0.01)`);

      const dark = await browser.evaluate(readBrandContrast(), true);

      const affected = dark.contrasts.filter(
        (contrast) => contrast.token === token,
      );
      expect(affected).toHaveLength(4);
      for (const contrast of affected) {
        throws(
          () => expectDarkBrandContrast(contrast),
          new RegExp(`${token} over ${contrast.surface}`),
        );
      }
    });
  }

  for (const [property, value, diagnostic] of [
    ["--rp-c-bg-soft", "initial", /--rp-c-bg-soft is not defined/],
    ["--rp-c-bg-mute", "rgb(52 58 70 / 50%)", /--rp-c-bg-mute must be opaque/],
  ] as const) {
    test(`rejects invalid dark surface ${property}`, async ({
      app,
      browser,
    }) => {
      await openBrandGuide({ app, browser });
      await setBrandMode(browser, true);
      await overrideBrandProperty(browser, property, value);

      await rejects(browser.evaluate(readBrandContrast(), true), diagnostic);
    });
  }

  describe("color component parser", () => {
    const readColor = (browser: WebFixtures["browser"], color: string) =>
      browser.evaluate((color) => {
        const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
        return kit.parse(color);
      }, color);

    test("keeps the sign of components and rejects out-of-gamut colors", async ({
      app,
      browser,
    }) => {
      await app.open("/");
      await browser.evaluate(installColorKit());

      for (const color of ["rgb(0, 204, 0)", "color(srgb 0 0.8 0)"]) {
        expect(await readColor(browser, color)).toEqual({
          r: 0,
          g: 204,
          b: 0,
          a: 1,
        });
      }
      for (const color of [
        "rgba(0, 204, 0, 0.5)",
        "color(srgb 0 8e-1 0 / 0.5)",
      ]) {
        expect(await readColor(browser, color)).toEqual({
          r: 0,
          g: 204,
          b: 0,
          a: 0.5,
        });
      }
      // None of these may be measured as the in-gamut color without the sign.
      for (const color of [
        "color(srgb 0 -0.8 0)",
        "color(srgb 0 -8e-1 0 / 0.5)",
        "rgb(0, -204, 0)",
        "color(srgb 1.2 0 0)",
      ]) {
        await rejects(
          readColor(browser, color),
          /Unsupported out-of-gamut color/,
        );
      }
      await rejects(
        browser.evaluate(() => {
          const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
          return kit.stops(
            "linear-gradient(color(srgb 0 -0.8 0), rgb(18, 18, 18))",
          );
        }),
        /Unsupported out-of-gamut color/,
      );
    });
  });

  describe("gradient stop reader", () => {
    const mixed =
      "linear-gradient(rgb(44, 71, 216), oklab(1 0 0) 50%, rgb(91, 104, 230))";
    const readStops = (browser: WebFixtures["browser"], image: string) =>
      browser.evaluate((image) => {
        const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
        return kit.stops(image);
      }, image);

    test("returns one color per stop and skips directions, positions and hints", async ({
      app,
      browser,
    }) => {
      await app.open("/");
      await browser.evaluate(installColorKit());

      expect(
        await readStops(
          browser,
          "linear-gradient(rgb(44, 71, 216), rgba(91, 104, 230, 0.5))",
        ),
      ).toEqual([
        { r: 44, g: 71, b: 216, a: 1 },
        { r: 91, g: 104, b: 230, a: 0.5 },
      ]);
      expect(
        await readStops(
          browser,
          "linear-gradient(135deg, rgb(44, 71, 216) 0%, 30%, color(srgb 0.2 0.4 0.6 / 0.5) 20% 80%, rgb(91, 104, 230) 100%)",
        ),
      ).toEqual([
        { r: 44, g: 71, b: 216, a: 1 },
        { r: 0.2 * 255, g: 0.4 * 255, b: 0.6 * 255, a: 0.5 },
        { r: 91, g: 104, b: 230, a: 1 },
      ]);
    });

    for (const [image, stop] of [
      [mixed, "oklab(1 0 0) 50%"],
      [
        "linear-gradient(to right, rgb(44, 71, 216), oklch(0.5 0.2 260))",
        "oklch(0.5 0.2 260)",
      ],
      [
        "linear-gradient(hsl(230 70% 50%), rgb(91, 104, 230))",
        "hsl(230 70% 50%)",
      ],
      [
        "linear-gradient(rgb(44, 71, 216), rgb(91, 104, 230) calc(50% + 1px))",
        "rgb(91, 104, 230) calc(50% + 1px)",
      ],
    ] as const) {
      test(`rejects the unsupported gradient stop ${stop}`, async ({
        app,
        browser,
      }) => {
        await app.open("/");
        await browser.evaluate(installColorKit());

        await rejects(
          readStops(browser, image),
          (error: Error) =>
            error.message.includes("Unsupported gradient color stop") &&
            error.message.includes(stop),
        );
      });
    }

    test("rejects a mixed-syntax hero button gradient", async ({
      app,
      browser,
    }) => {
      await app.open("/");
      // The development server renders the home page on the client, so the hero
      // button does not exist until React has mounted after the load event.
      await expect(browser.locator(heroButtonSelector)).toBeVisible();
      await browser.evaluate(installColorKit());
      await browser.evaluate(
        ({ selector, image }) => {
          const style = document.createElement("style");
          style.textContent = `${selector} { background-image: ${image} !important; }`;
          document.head.append(style);
          return true;
        },
        { selector: heroButtonSelector, image: mixed },
      );

      await rejects(
        readHeroButtonContrast({ app, browser }),
        /Unsupported gradient color stop "oklab\(/,
      );
    });

    test("rejects a mixed-syntax hero wordmark gradient", async ({
      app,
      browser,
    }) => {
      await app.open("/");
      await browser.evaluate(installColorKit());
      await expect(browser.locator(wordmarkSelector)).toBeVisible();
      await browser.evaluate(
        ({ selector, image }) => {
          const style = document.createElement("style");
          style.textContent = `${selector} { background-image: ${image} !important; }`;
          document.head.append(style);
          return true;
        },
        { selector: wordmarkSelector, image: mixed },
      );

      await rejects(
        readWordmarkContrast({ app, browser }, "wordmark-mixed-syntax"),
        /Unsupported gradient color stop "oklab\(/,
      );
    });
  });

  // Rspress uses the dark brand blue in light mode. Our dark theme uses the
  // light brand blue to keep the text and border visible on the dark page.
  for (const mode of ["light", "dark"] as const) {
    test(`keeps the 404 home link hover readable in ${mode} mode`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/this-route-does-not-exist");
      await browser.evaluate(installColorKit());
      await setBrandMode(browser, mode === "dark");

      await screen.getByRole("link", "Take me home", { exact: true }).hover();
      const stock = await readSettledNotFoundLink(browser);
      const brand = mode === "dark" ? "163,180,255" : stock.brandDark;
      expect(stock.color).toBe(brand);
      expect(stock.borderColor).toBe(brand);
      expectNotFoundLinkBorderPainted(stock);
      expect(stock.textRatio).toBeGreaterThanOrEqual(4.5);
      expect(stock.borderRatio).toBeGreaterThanOrEqual(3);

      await setWrapperOpacity(browser, ".rp-not-found__home-link", "0.01");
      const faded = await readSettledNotFoundLink(browser);
      expectNotFoundLinkBorderPainted(faded);
      expect(faded.color).toBe(brand);
      expect(faded.borderColor).toBe(brand);
      expect(faded.textRatio).toBeLessThan(4.5);
      expect(faded.borderRatio).toBeLessThan(3);
      await setWrapperOpacity(browser, ".rp-not-found__home-link", "");

      // A zero-width border keeps the stock border color and contrast, so the
      // painted-border check must reject it. The later overrides reset the
      // width, which restores the stock border.
      await overrideNotFoundLink(browser, "", "", "0");
      const zeroWidth = await readSettledNotFoundLink(browser);
      expect(zeroWidth.borderColor).toBe(brand);
      expect(zeroWidth.borderRatio).toBeGreaterThanOrEqual(3);
      throws(() => expectNotFoundLinkBorderPainted(zeroWidth));

      const translucentBrand = `rgba(${brand}, 0.01)`;
      await overrideNotFoundLink(browser, translucentBrand, "");
      const textOverride = await readSettledNotFoundLink(browser);
      expectNotFoundLinkBorderPainted(textOverride);
      expect(textOverride.color).toBe(brand);
      expect(textOverride.textRatio).toBeLessThan(4.5);
      expect(textOverride.borderRatio).toBeGreaterThanOrEqual(3);

      await overrideNotFoundLink(browser, "", translucentBrand);
      const borderOverride = await readSettledNotFoundLink(browser);
      expectNotFoundLinkBorderPainted(borderOverride);
      expect(borderOverride.borderColor).toBe(brand);
      expect(borderOverride.borderRatio).toBeLessThan(3);
      expect(borderOverride.textRatio).toBeGreaterThanOrEqual(4.5);
    });
  }

  // Rspress mixes a translucent hover background into the overview group
  // title and paints the hovered title text with `--rp-c-brand`.
  for (const mode of ["light", "dark"] as const) {
    test(`keeps the hovered overview group title at 4.5:1 in ${mode} mode`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/guide/introduction");
      await browser.evaluate(installColorKit());
      if (mode === "dark") {
        await browser.evaluate(() => {
          document.documentElement.classList.add("rp-dark");
          return true;
        });
      }
      await browser.evaluate(addOverviewGroup());

      await screen.getByRole("link", "Overview group").hover();
      await expect
        .poll(async () => (await browser.evaluate(readOverviewHover())).settled)
        .toBe(true);
      const hovered = await browser.evaluate(readOverviewHover());

      expect(hovered.textMatchesBrand).toBe(true);
      expect(hovered.ratioOverBg).toBeGreaterThanOrEqual(4.5);
      expect(hovered.ratioOverBgSoft).toBeGreaterThanOrEqual(4.5);

      const link = ".rp-overview-group__item__title__link";
      await setWrapperOpacity(browser, link, "0.01");
      const faded = await browser.evaluate(readOverviewHover());
      expect(faded.text).toBe(hovered.text);
      expect(faded.hover).toBe(hovered.hover);
      expect(faded.ratioOverBg).toBeLessThan(4.5);
      expect(faded.ratioOverBgSoft).toBeLessThan(4.5);
      await setWrapperOpacity(browser, link, "");

      await browser.evaluate(() => {
        const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
        const root = document.documentElement;
        const hoverBackground = "--rp-c-overview-group-bg-hover";
        const { r, g, b } = kit.resolve("--rp-c-brand");
        // The light theme derives the hover background from the brand token.
        // Keep that background fixed while changing the text alpha.
        root.style.setProperty(
          hoverBackground,
          getComputedStyle(root).getPropertyValue(hoverBackground),
        );
        root.style.setProperty("--rp-c-brand", `rgba(${r}, ${g}, ${b}, 0.01)`);
        return true;
      });
      await expect
        .poll(async () => {
          const { settled, textMatchesBrand } =
            await browser.evaluate(readOverviewHover());
          return settled && textMatchesBrand;
        })
        .toBe(true);
      const translucent = await browser.evaluate(readOverviewHover());

      expect(translucent.ratioOverBg).toBeLessThan(4.5);
      expect(translucent.ratioOverBgSoft).toBeLessThan(4.5);
    });
  }

  for (const mode of ["light", "dark"] as const) {
    test(`keeps the hero button label at 4.5:1 along its gradient in ${mode} mode`, async ({
      app,
      browser,
    }) => {
      await app.open("/");
      await expect(browser.locator(heroButtonSelector)).toBeVisible();
      await expect(browser.locator(".rp-home-hero__title-brand")).toBeVisible();
      await browser.evaluate(installColorKit());
      if (mode === "dark") {
        await browser.evaluate(() => {
          document.documentElement.classList.add("rp-dark");
          return true;
        });
      }

      const hero = await readHeroButtonContrast({ app, browser });

      expect(hero.label).toBe("255,255,255,1");
      expect(hero.effectiveOpacity).toBe(1);
      expectOpaqueHeroButtonStops(hero.buttonStopAlphas, "rest");
      expectReadableHeroButton(hero, "rest");
    });

    test(`keeps the hero button opaque through hover in ${mode} mode`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(installColorKit());
      await browser.evaluate((dark) => {
        document.documentElement.classList.toggle("rp-dark", dark);
        return true;
      }, mode === "dark");
      const readHero = () => readHeroButtonContrast({ app, browser });
      const action = screen.getByRole("link", "Get started");
      await expect(action).toBeVisible();
      const rest = await readHero();
      expect(rest.buttonHovered).toBe(false);

      await action.hover();
      const entering = await readHero();
      expect(entering.buttonHovered).toBe(true);

      await expect
        .poll(async () => (await readHero()).buttonAnimating)
        .toBe(false);
      const hovered = await readHero();
      expect(hovered.buttonHovered).toBe(true);

      await screen.getByRole("image", "Delino logo").hover();
      const leaving = await readHero();
      expect(leaving.buttonHovered).toBe(false);
      await expect
        .poll(async () => (await readHero()).buttonAnimating)
        .toBe(false);
      const left = await readHero();
      expect(left.buttonHovered).toBe(false);

      for (const [phase, state] of Object.entries({
        rest,
        entering,
        hovered,
        leaving,
        left,
      })) {
        expect(state.label).toBe("255,255,255,1");
        expect(state.buttonOpacity).toBe(1);
        expect(
          state.effectiveOpacity,
          `Hero button effective opacity (${phase})`,
        ).toBe(1);
        expectOpaqueHeroButtonStops(state.buttonStopAlphas, phase);
        expectReadableHeroButton(state, phase);
        expect(state.buttonTransition).toBe("box-shadow");
      }
      expect(hovered.buttonShadow).not.toBe(rest.buttonShadow);
      expect(left.buttonShadow).toBe(rest.buttonShadow);
    });

    test(`measures hero button colors between gradient stops in ${mode} mode`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      // The development server renders the home page on the client.
      await expect(browser.locator(heroButtonSelector)).toBeVisible();
      await browser.evaluate(installColorKit());
      await setBrandMode(browser, mode === "dark");
      const action = screen.getByRole("link", "Get started");
      await expect(action).toBeVisible();
      const readHero = () => readHeroButtonContrast({ app, browser });
      // Both gradients share opaque endpoints that pass 4.5:1 against the
      // white label. Their stops are not central, so a center-only sample
      // sees the solid end color.
      const endpoints = "rgb(204, 0, 0) 10%, rgb(0, 0, 204) 30%";
      const setGradient = (interpolation: string) =>
        browser.evaluate(
          ({ selector, image }) => {
            const id = "hero-button-interior-fixture";
            let style = document.getElementById(id);
            if (!style) {
              style = document.createElement("style");
              style.id = id;
              document.head.append(style);
            }
            style.textContent = `${selector} { background-image: ${image} !important; }`;
            return getComputedStyle(document.querySelector(selector)!)
              .backgroundImage;
          },
          {
            selector: heroButtonSelector,
            image: `linear-gradient(to right ${interpolation}, ${endpoints})`,
          },
        );

      for (const phase of ["rest", "hover"] as const) {
        const hovered = phase === "hover";
        if (hovered) {
          await action.hover();
        }

        // The browser must have applied the fixture, not the stock gradient.
        const hslImage = await setGradient("in hsl longer hue");
        expect(hslImage, phase).toContain("linear-gradient");
        expect(hslImage, phase).toContain("rgb(204, 0, 0) 10%");
        const hsl = await readHero();
        expect(hsl.buttonHovered).toBe(hovered);
        // Endpoint-only measurement passes, but the green interior fails.
        expect(hsl.buttonLabelLowest, phase).toBeGreaterThanOrEqual(4.5);
        expect(hsl.buttonInteriorLowest, phase).toBeLessThan(4.5);
        throws(
          () => expectReadableHeroButton(hsl, phase),
          /Hero button interior contrast/,
        );

        const srgbImage = await setGradient("in srgb");
        expect(srgbImage, phase).toContain("rgb(204, 0, 0) 10%");
        expect(srgbImage, phase).not.toBe(hslImage);
        const srgb = await readHero();
        expectReadableHeroButton(srgb, phase);
      }
    });

    test(`detects a faded ancestor of the hero button in ${mode} mode`, async ({
      app,
      browser,
    }) => {
      await app.open("/");
      await expect(browser.locator(heroButtonSelector)).toBeVisible();
      await expect(browser.locator(wordmarkSelector)).toBeVisible();
      await browser.evaluate(installColorKit());
      await browser.evaluate((dark) => {
        document.documentElement.classList.toggle("rp-dark", dark);
        return true;
      }, mode === "dark");

      const control = await readHeroButtonContrast({ app, browser });
      expect(control.buttonOpacity).toBe(1);
      expect(control.effectiveOpacity).toBe(1);

      // The button's parent is not an ancestor of the wordmark, so the
      // wordmark reader never sees this fade. Only the ancestor changes: the
      // button's own opacity and gradient stops stay at their stock values.
      const original = await browser.evaluate(
        ({ buttonSelector, wordmarkSelector }) => {
          const button = document.querySelector(buttonSelector);
          const wordmark = document.querySelector(wordmarkSelector);
          const ancestor = button?.parentElement;
          if (!(ancestor instanceof HTMLElement) || !wordmark) {
            throw new Error("The hero button ancestor is missing");
          }
          if (ancestor.contains(wordmark)) {
            throw new Error(
              "The hero button ancestor must be outside the wordmark chain",
            );
          }
          const value = ancestor.style.getPropertyValue("opacity");
          const priority = ancestor.style.getPropertyPriority("opacity");
          ancestor.style.setProperty("opacity", "0.01", "important");
          return { value, priority };
        },
        { buttonSelector: heroButtonSelector, wordmarkSelector },
      );
      try {
        const faded = await readHeroButtonContrast({ app, browser });
        expect(faded.buttonOpacity).toBe(1);
        expect(faded.buttonStopAlphas).toEqual(control.buttonStopAlphas);
        expect(faded.effectiveOpacity).toBeCloseTo(0.01, 5);
        expect(faded.effectiveOpacity).toBeLessThan(1);
      } finally {
        await browser.evaluate(
          ({ buttonSelector, value, priority }) => {
            const ancestor =
              document.querySelector(buttonSelector)?.parentElement;
            if (ancestor instanceof HTMLElement) {
              if (value) {
                ancestor.style.setProperty("opacity", value, priority);
              } else {
                ancestor.style.removeProperty("opacity");
              }
            }
            return true;
          },
          { buttonSelector: heroButtonSelector, ...original },
        );
      }

      const restored = await readHeroButtonContrast({ app, browser });
      expect(restored.effectiveOpacity).toBe(1);
    });

    test(`checks the hero wordmark gradient against the painted backdrop in ${mode} mode`, async ({
      app,
      browser,
    }) => {
      await app.open("/");
      await expect(browser.locator(wordmarkSelector)).toBeVisible();
      await browser.evaluate(installColorKit());
      await browser.evaluate((dark) => {
        document.documentElement.classList.toggle("rp-dark", dark);
        return true;
      }, mode === "dark");

      const stock = await readWordmarkContrast(
        { app, browser },
        `wordmark-${mode}-stock`,
      );
      expect(stock.wordmarkBackgroundLowest).toBeGreaterThanOrEqual(3);
      expect(stock.wordmarkGlowLowest).toBeGreaterThanOrEqual(3);

      const glowProperty = "--rp-home-background-bg";
      const originalGlow = await browser.evaluate(
        ({ property, color }) => {
          const { style } = document.documentElement;
          const value = style.getPropertyValue(property);
          const priority = style.getPropertyPriority(property);
          style.setProperty(property, color);
          return { value, priority };
        },
        {
          property: glowProperty,
          color: mode === "dark" ? "#8aa0ff" : "#5b68e6",
        },
      );
      try {
        const changed = await readWordmarkContrast(
          { app, browser },
          `wordmark-${mode}-overridden`,
        );
        expect(changed.stops).toEqual(stock.stops);
        expect(changed.wordmarkBackgroundLowest).toBe(
          stock.wordmarkBackgroundLowest,
        );
        expect(changed.wordmarkGlowLowest).toBeLessThan(3);
      } finally {
        await browser.evaluate(
          ({ property, value, priority }) => {
            document.documentElement.style.setProperty(
              property,
              value,
              priority,
            );
            return true;
          },
          { property: glowProperty, ...originalGlow },
        );
      }
      await expect(browser.locator(wordmarkSelector)).toBeVisible();
    });

    test(`detects a near-transparent hero wordmark with unchanged stops in ${mode} mode`, async ({
      app,
      browser,
    }) => {
      await app.open("/");
      await expect(browser.locator(wordmarkSelector)).toBeVisible();
      await browser.evaluate(installColorKit());
      await browser.evaluate((dark) => {
        document.documentElement.classList.toggle("rp-dark", dark);
        return true;
      }, mode === "dark");

      const control = await readWordmarkContrast(
        { app, browser },
        `wordmark-${mode}-opacity-control`,
      );
      expect(control.opacity).toBe(1);
      expect(control.wordmarkBackgroundLowest).toBeGreaterThanOrEqual(3);
      expect(control.wordmarkGlowLowest).toBeGreaterThanOrEqual(3);

      // Only the opacity changes: the gradient stops stay the stock stops, so
      // the contrast check must account for the rendered opacity by itself.
      await browser.evaluate((selector) => {
        const wordmark = document.querySelector<HTMLElement>(selector);
        if (!wordmark) {
          throw new Error("The hero wordmark is missing");
        }
        wordmark.style.setProperty("opacity", "0.01", "important");
        return true;
      }, wordmarkSelector);

      await app.screenshot(`wordmark-${mode}-low-opacity`);
      const faded = await readWordmarkContrast(
        { app, browser },
        `wordmark-${mode}-low-opacity-backing`,
      );
      expect(faded.opacity).toBeCloseTo(0.01, 5);
      expect(faded.stops).toEqual(control.stops);
      expect(faded.wordmarkBackgroundLowest).toBeLessThan(3);
      expect(faded.wordmarkGlowLowest).toBeLessThan(3);
    });

    test(`accounts for translucent hero gradient stops in ${mode} mode`, async ({
      app,
      browser,
    }) => {
      await app.open("/");
      await expect(browser.locator(heroButtonSelector)).toBeVisible();
      await expect(browser.locator(wordmarkSelector)).toBeVisible();
      await browser.evaluate(installColorKit());
      const fixtureId = "hero-contrast-fixture";
      await browser.evaluate(
        ({ fixtureId, dark }) => {
          document.documentElement.classList.toggle("rp-dark", dark);
          const style = document.createElement("style");
          style.id = fixtureId;
          document.head.append(style);
          return true;
        },
        { fixtureId, dark: mode === "dark" },
      );

      const setGradient = (alpha: number, buttonBacking: string) =>
        browser.evaluate(
          ({
            fixtureId,
            alpha,
            buttonBacking,
            heroButtonSelector,
            wordmarkSelector,
          }) => {
            document.getElementById(fixtureId)!.textContent = `
              :root { --rp-c-bg: white !important; }
              .rp-home-hero__container { background-color: rgb(231, 232, 255); }
              ${heroButtonSelector}, ${wordmarkSelector} {
                background-image: linear-gradient(rgb(44, 71, 216), rgba(91, 104, 230, ${alpha})) !important;
              }
              ${heroButtonSelector} {
                background-color: ${buttonBacking} !important;
                opacity: 1 !important;
              }
            `;
            return true;
          },
          {
            fixtureId,
            alpha,
            buttonBacking,
            heroButtonSelector,
            wordmarkSelector,
          },
        );

      try {
        await setGradient(1, "rgb(231, 232, 255)");
        const opaqueButton = await readHeroButtonContrast({ app, browser });
        const opaqueWordmark = await readWordmarkContrast(
          { app, browser },
          `wordmark-${mode}-opaque-control`,
        );
        expect(opaqueButton.buttonLabelLowest).toBeGreaterThanOrEqual(4.5);
        expect(opaqueWordmark.wordmarkBackgroundLowest).toBeGreaterThanOrEqual(
          3,
        );
        expect(opaqueWordmark.wordmarkGlowLowest).toBeGreaterThanOrEqual(3);

        await setGradient(0.01, "rgb(231, 232, 255)");
        const translucentButton = await readHeroButtonContrast({
          app,
          browser,
        });
        const translucentWordmark = await readWordmarkContrast(
          { app, browser },
          `wordmark-${mode}-translucent-control`,
        );
        expect(translucentButton.buttonOpacity).toBe(1);
        expect(translucentButton.buttonLabelLowest).toBeLessThan(4.5);
        expect(translucentWordmark.wordmarkBackgroundLowest).toBeLessThan(3);
        expect(translucentWordmark.wordmarkGlowLowest).toBeLessThan(3);

        await setGradient(0.01, "transparent");
        const sampledButton = await readHeroButtonContrast({ app, browser });
        expect(sampledButton.buttonOpacity).toBe(1);
        expect(sampledButton.buttonLabelLowest).toBe(
          translucentButton.buttonLabelLowest,
        );
      } finally {
        await browser.evaluate((id) => {
          document.getElementById(id)?.remove();
          return true;
        }, fixtureId);
      }
    });
  }
});
