// SPDX-License-Identifier: Apache-2.0
import { deepEqual, rejects, throws } from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { expect } from "e2e";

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
  // Product of the opacity of `element` and of every ancestor. Each of them
  // composites its whole subtree.
  opacityFrom(element: Element): number;
}

describe("home", () => {
  test("shows the hero logo", async ({ app, screen }) => {
    await app.open("/");

    // The Rspress home hero renders its name as text, not as a heading, so
    // the logo image is the stable hero landmark.
    await expect(screen.getByRole("image", "Delino logo")).toBeVisible();
  });

  test("serves the Logto branding aliases as image assets", async ({
    app,
    browser,
  }) => {
    await app.open("/");

    const responses = await browser.evaluate(async () =>
      Promise.all(
        ["/logo.png", "/favicon.ico"].map(async (path) => {
          const response = await fetch(path);
          const body = await response.arrayBuffer();
          return {
            path,
            status: response.status,
            contentType: response.headers.get("content-type"),
            bodyBytes: body.byteLength,
          };
        }),
      ),
    );
    deepEqual(
      responses.map(({ path, status }) => [path, status]),
      [
        ["/logo.png", 200],
        ["/favicon.ico", 200],
      ],
    );
    const logo = responses.find(({ path }) => path === "/logo.png");
    if (!logo?.contentType?.startsWith("image/")) {
      throw new Error(
        `/logo.png must have an image content type, got ${logo?.contentType}`,
      );
    }
    const favicon = responses.find(({ path }) => path === "/favicon.ico");
    if (!favicon || favicon.bodyBytes < 22) {
      throw new Error("/favicon.ico must serve a nonempty ICO image");
    }
  });

  test("links the hero actions to Lino and developer pages", async ({
    app,
    screen,
  }) => {
    await app.open("/");

    await expect(screen.getByRole("link", "Meet Lino")).toHaveAttribute(
      "href",
      "/lino",
    );
    await expect(screen.getByRole("link", "Developer tools")).toHaveAttribute(
      "href",
      "/developers",
    );
  });

  test("discloses where Lino data is stored and which vendor processes it", async ({
    app,
    screen,
  }) => {
    await app.open("/privacy");

    await expect(
      screen.getByRole(
        "cell",
        /^Originals and generated documents are kept in Delino's hosted storage/,
      ),
    ).toBeVisible();
    await expect(
      screen.getByRole(
        "cell",
        /^Assistant state is kept in Delino's hosted storage\. The model vendor you select processes Lino’s requests to the model\./,
      ),
    ).toBeVisible();
  });

  test("renders the Lino spotlight and navigates to the new marketing pages", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await expect(browser.locator(".site-spotlight__title")).toHaveText("Lino");
    await expect(screen.getByRole("link", /^Explore Lino/)).toHaveAttribute(
      "href",
      "/lino",
    );

    for (const { path, heading, visualSelector } of [
      {
        path: "/lino",
        heading: "Meet Lino",
        visualSelector: ".site-lino-window",
      },
      {
        path: "/developers",
        heading: "Run AI workloads, sandboxes, and CI on your own hardware",
        visualSelector: ".site-stack-card",
      },
      { path: "/privacy", heading: "Privacy and hardware boundaries" },
      { path: "/about", heading: "About Delino" },
    ]) {
      await app.open(path);
      await expect(
        screen.getByRole("heading", heading, { exact: true }),
      ).toBeVisible();
      if (visualSelector) {
        await expect(browser.locator(visualSelector)).toBeVisible();
      }
      await expect(browser.locator(".site-footer")).toBeVisible();
      await expect(
        browser.locator('.site-footer a[href="https://console.delino.io"]'),
      ).toHaveText("Delino Console");
    }
  });

  test("keeps the developer stack readable on narrow and wide screens", async ({
    app,
    browser,
  }) => {
    await app.open("/ko/developers");
    const diagram = browser.locator(".site-stack-card");
    for (const name of [
      "SandCrew",
      "SandFlow",
      "Delino Console",
      "DeliDev",
      "Delino CLI",
    ]) {
      await expect(diagram).toContainText(name);
    }
    for (const width of [360, 768, 1280]) {
      await browser.setViewport({ width, height: 900 });
      const fits = await browser.evaluate(() => {
        const card = document.querySelector(".site-stack-card")!;
        return (
          card.scrollWidth <= card.clientWidth &&
          card.getBoundingClientRect().right <= window.innerWidth
        );
      });
      expect(fits, `developer stack at ${width}px`).toBe(true);
    }
  });

  test("keeps search disabled on the marketing site", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await expect(screen.getByRole("image", "Delino logo")).toBeVisible();
    await browser.keyboard.press("ControlOrMeta+K");

    const hasSearch = await browser.evaluate(() =>
      Boolean(
        document.querySelector(
          ".rp-search-button, .rp-search-button--mobile, .rp-search-panel__modal",
        ),
      ),
    );
    expect(hasSearch).toBe(false);
    await app.screenshot("marketing-navbar-without-search");
  });

  test("shows one feature card with a distinct title for each product", async ({
    app,
    browser,
  }) => {
    await app.open("/");
    // The development server renders the page in the browser after
    // `app.open` returns, so wait for the cards before reading their titles.
    await expect(
      browser.locator(".rp-home-feature__title").first(),
    ).toBeVisible();

    // Rspress keys the feature cards by title, so a repeated title makes React
    // report duplicate keys in the development console and can drop a card.
    const titles = await browser.evaluate(() =>
      Array.from(document.querySelectorAll(".rp-home-feature__title")).map(
        (element) => element.textContent?.trim() ?? "",
      ),
    );

    expect(titles).toEqual([
      "Delino Gateway",
      "OwnSand",
      "SandRun",
      "SandCrew",
      "SandFlow",
      "DeliDev",
      "Delino CLI",
      "BYOA by Delino",
    ]);
    await expect(browser.locator("body")).toContainText(
      "Run GitHub Actions jobs and dev sessions from one queue.",
    );
  });

  test(
    "presents the product features",
    { tags: ["agent"] },
    async ({ app, agent, browser }) => {
      await app.open("/");
      // The development server renders the page in the browser after
      // `app.open` returns. Without this wait, the judge can observe the page
      // before the cards exist and report the assertion as inconclusive.
      await expect(
        browser.locator(".rp-home-feature__title").first(),
      ).toBeVisible();

      await agent.assert(
        "the page highlights Lino and lists eight developer product feature cards",
      );
    },
  );
});

describe("languages", () => {
  test("uses the visible Korean name for the 404 home link", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/ko/this-route-does-not-exist");

    const homeLink = screen.getByRole("link", "홈으로", { exact: true });
    await expect(homeLink).toHaveText("홈으로");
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
    await app.open("/ko/");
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
    await expect(browser).toHaveURL("/");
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
    await app.open("/ko/");
    const trigger = screen.getByRole("button", "한국어 · 언어", {
      exact: true,
    });
    const english = screen.getByRole("link", "English", { exact: true });

    // The dev server renders the page after `app.open` returns, so wait for
    // the language button before the first Tab.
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
    await app.open("/ko/");
    const trigger = screen.getByRole("button", "한국어 · 언어", {
      exact: true,
    });
    const english = screen.getByRole("link", "English", { exact: true });

    // The dev server renders the page after `app.open` returns, so wait for
    // the language button before the first Tab.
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

        if (width === 769) {
          // Closing the medium popup unmounts the focused link. Focus must
          // land on the header trigger of the destination page, and the next
          // Tab must reach the next control in the normal focus order.
          const destinationNavigation = screen.getByRole(
            "button",
            "Navigation menu",
            { exact: true },
          );
          await expect(destinationNavigation).toBeFocused();
          await expect(destinationNavigation).toHaveAttribute(
            "aria-expanded",
            "false",
          );
          await browser.keyboard.press("Tab");
          await expect(
            screen.getByRole("link", "Meet Lino", { exact: true }),
          ).toBeFocused();
        }
      });
    }
  }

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
        width === 768 ? ".rp-nav-screen--open" : ".site-nav-popover";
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

  test("keeps the selected language in links to the documentation site", async ({
    app,
    browser,
  }) => {
    await app.open("/ko/");

    // The translated page keeps the English docs URL in the footer and cards;
    // the theme `Link` adds the language prefix.
    await expect(
      browser.locator('.site-footer__links a[href^="https://docs.delino.io"]'),
    ).toHaveAttribute("href", "https://docs.delino.io/ko/");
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
        await app.open(`/ko/${suffix}`);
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
        await expect(english).toHaveAttribute("href", `/${suffix}`);
        await english.click();

        await expect(browser.locator("html")).toHaveAttribute("lang", "en");
        expect(
          await browser.evaluate(
            () =>
              window.location.pathname +
              window.location.search +
              window.location.hash,
          ),
        ).toBe(`/${suffix}`);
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
});

describe("localized header navigation", () => {
  for (const { route, headerName } of [
    { route: "/", headerName: /^Navigation menu$/ },
    { route: "/ko/", headerName: /^탐색 메뉴$/ },
  ]) {
    for (const { width, tabCount, panelSelector } of [
      { width: 768, tabCount: 2, panelSelector: ".rp-nav-screen--open" },
      {
        width: 769,
        tabCount: 8,
        panelSelector: ".site-nav-popover .rp-hover-group",
      },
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
        await expect(trigger).toHaveAttribute("aria-expanded", "false");

        for (let step = 0; step < tabCount; step++) {
          await browser.keyboard.press("Tab");
        }
        await expect(trigger).toBeFocused();
        await app.screenshot("localized-header-navigation-focused");

        await browser.keyboard.press("Enter");
        await expect(trigger).toHaveAttribute("aria-expanded", "true");
        await expect(browser.locator(panelSelector)).toBeVisible();
        await app.screenshot("localized-header-navigation-open");
      });
    }
  }
});

type Locator = ReturnType<WebFixtures["browser"]["locator"]>;

// Press Tab until the focused element matches `selector`. Await the target
// first: the dev server renders the page after `app.open` returns, so Tab
// pressed before the control exists would start from an empty page.
async function tabTo(
  browser: WebFixtures["browser"],
  selector: string,
  target: Locator,
) {
  await expect(target).toBeVisible();
  for (let step = 0; step < 10; step++) {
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

describe("small navigation screen", () => {
  for (const { route, navigationName, hreflang, destination, lang, name } of [
    {
      route: "/ko/",
      navigationName: "탐색 메뉴",
      hreflang: "en",
      destination: "/",
      lang: "en",
      name: "Navigation menu",
    },
    {
      route: "/",
      navigationName: "Navigation menu",
      hreflang: "ko",
      destination: "/ko/",
      lang: "ko",
      name: "탐색 메뉴",
    },
  ]) {
    test(`keeps keyboard focus after choosing a language with Enter on ${route}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width: 375, height: 800 });
      await app.open(route);
      const navigation = screen.getByRole("button", navigationName, {
        exact: true,
      });
      await tabTo(browser, ".rp-nav-hamburger__sm", navigation);
      await browser.keyboard.press("Enter");
      await expect(navigation).toHaveAttribute("aria-expanded", "true");
      await tabTo(
        browser,
        ".rp-nav-screen-langs",
        browser.locator(".rp-nav-screen--open .rp-nav-screen-langs"),
      );
      await browser.keyboard.press("Enter");
      const link = `.rp-nav-screen-langs-group a[hreflang="${hreflang}"]`;
      await tabTo(
        browser,
        link,
        browser.locator(`.rp-nav-screen--open ${link}`),
      );
      await browser.keyboard.press("Enter");

      await expect(browser).toHaveURL(destination);
      await expect(browser.locator("html")).toHaveAttribute("lang", lang);
      const translated = screen.getByRole("button", name, { exact: true });
      await expect(translated).toHaveAttribute("aria-expanded", "false");
      await expect(browser.locator(".rp-nav-screen")).not.toBeVisible();
      await expect(translated).toBeFocused();
    });
  }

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
  function readTriggerOutline(selector: string) {
    const trigger = document.querySelector<HTMLButtonElement>(selector);
    if (!trigger) {
      throw new Error(`Missing navigation button: ${selector}`);
    }
    const style = getComputedStyle(trigger);
    return {
      focused: document.activeElement === trigger,
      hovered: trigger.matches(":hover"),
      open: Boolean(
        document.querySelector(
          '.rp-nav-screen--open, .rp-nav-hamburger__md[aria-expanded="true"]',
        ),
      ),
      dark: document.documentElement.classList.contains("rp-dark"),
      style: style.outlineStyle,
      width: parseFloat(style.outlineWidth),
      offset: parseFloat(style.outlineOffset),
      color: style.outlineColor,
    };
  }

  for (const colorScheme of ["light", "dark"] as const) {
    for (const { width, variant, tabCount } of [
      { width: 768, variant: "sm", tabCount: 2 },
      { width: 769, variant: "md", tabCount: 8 },
    ]) {
      test(`shows a keyboard focus outline at ${width}px in ${colorScheme} mode`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width, height: 800 });
        await browser.emulateMedia({ colorScheme });
        await app.open("/");
        await browser.mouse.move(10, 200);

        const trigger = screen.getByRole("button", /^Navigation menu$/);
        await expect(trigger).toBeVisible();
        for (let step = 0; step < tabCount; step++) {
          await browser.keyboard.press("Tab");
        }
        await expect(trigger).toBeFocused();

        const selector = `.rp-nav-hamburger__${variant}`;
        const focused = await browser.evaluate(readTriggerOutline, selector);
        expect(focused.focused).toBe(true);
        expect(focused.hovered).toBe(false);
        expect(focused.open).toBe(false);
        expect(focused.dark).toBe(colorScheme === "dark");
        expect(focused.style).toBe("solid");
        expect(focused.width).toBeGreaterThanOrEqual(2);
        expect(focused.offset).toBeGreaterThan(0);
        expectVisibleOutlineColor(focused.color);

        await browser.keyboard.press("Tab");
        await expect(screen.getByRole("link", "Meet Lino")).toBeFocused();
        const blurred = await browser.evaluate(readTriggerOutline, selector);
        expect(blurred.style).toBe("none");
      });
    }
  }

  // Negative control: the color assertion must reject a transparent outline
  // that still reports a solid style and a nonzero width.
  test("rejects a transparent keyboard focus outline", async ({
    app,
    browser,
    screen,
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

    const trigger = screen.getByRole("button", /^Navigation menu$/);
    await expect(trigger).toBeVisible();
    for (let step = 0; step < 2; step++) {
      await browser.keyboard.press("Tab");
    }
    await expect(trigger).toBeFocused();

    const focused = await browser.evaluate(
      readTriggerOutline,
      ".rp-nav-hamburger__sm",
    );
    expect(focused.style).toBe("solid");
    expect(focused.width).toBeGreaterThanOrEqual(2);
    expect(computedColorAlpha(focused.color)).toBe(0);
    let rejected = false;
    try {
      expectVisibleOutlineColor(focused.color);
    } catch {
      rejected = true;
    }
    expect(rejected).toBe(true);
  });

  for (const width of [768, 769]) {
    test(`reaches the appearance and language controls at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await app.open("/");
      await browser.mouse.move(10, 200);

      const trigger = screen.getByRole("button", /^Navigation menu$/);
      const appearance = screen.getByRole("button", "Dark mode");
      const languages = screen.getByRole("button", "English · Languages", {
        exact: true,
      });
      await tabTo(browser, ".rp-nav-hamburger", trigger);
      await expect(trigger).toBeFocused();
      await browser.keyboard.press("Enter");
      await expect(trigger).toHaveAttribute("aria-expanded", "true");

      await tabTo(browser, "button.rp-switch-appearance", appearance);
      await expect(appearance).toBeFocused();
      await tabTo(browser, ".rp-nav-screen-langs", languages);
      await expect(languages).toBeFocused();
      await browser.keyboard.press("Enter");
      await expect(languages).toHaveAttribute("aria-expanded", "true");
      const korean = screen.getByRole("link", "한국어");
      await tabTo(
        browser,
        '.rp-nav-screen-langs-group a[hreflang="ko"]',
        korean,
      );
      await expect(korean).toBeFocused();
      await expect
        .poll(() =>
          browser.evaluate(() => {
            const link = document.activeElement!;
            const bounds = link.getBoundingClientRect();
            const group = link.closest(".rp-nav-screen-langs-group")!;
            return bounds.bottom <= group.getBoundingClientRect().bottom;
          }),
        )
        .toBe(true);
      await browser.keyboard.press("Enter");
      await browser.waitForURL(/\/ko\/$/);
    });
  }

  test("skips both hidden navigation buttons at 1281px", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1281, height: 800 });
    await app.open("/");

    // Poll: the e2e target is the Rsbuild dev server, which renders the page
    // after `app.open` returns. On a busy CI runner the first read found only
    // the empty #root and no button.
    await expect
      .poll(() =>
        browser.evaluate(() =>
          Array.from(
            document.querySelectorAll(".rp-nav-hamburger"),
            (button) => getComputedStyle(button).display,
          ),
        ),
      )
      .toEqual(["none", "none"]);

    const header = screen.getByRole("banner");
    // The poll above only proves the hamburgers are hidden. Wait for the
    // first header link before the first Tab.
    await expect(header.getByRole("link", "Delino")).toBeVisible();
    for (const name of [
      "Delino",
      /^Lino$/,
      /^Developers$/,
      /^Privacy$/,
      /^About$/,
      /^Docs\b/,
      /^GitHub\b/,
    ]) {
      await browser.keyboard.press("Tab");
      await expect(header.getByRole("link", name)).toBeFocused();
    }
    await browser.keyboard.press("Tab");
    await expect(
      header.getByRole("button", "English · Languages", { exact: true }),
    ).toBeFocused();
    await browser.keyboard.press("Tab");
    await expect(header.getByRole("button", "Dark mode")).toBeFocused();
    await browser.keyboard.press("Tab");
    await expect(screen.getByRole("link", "Meet Lino")).toBeFocused();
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

// Return the toggle that a visitor can operate at `width`. Compact widths
// have it inside a navigation menu, which this opens.
async function openAppearanceToggle(screen: Screen, width: number) {
  if (width < 1440) {
    const trigger = screen.getByRole("button", /^Navigation menu$/);
    await trigger.click();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
  }
  const toggle = screen.getByRole("button", "Dark mode");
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

describe("appearance switch", () => {
  for (const width of [1440, 1024, 375]) {
    test(`switches appearance with keyboard and pointer at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await browser.emulateMedia({ colorScheme: "light" });
      await app.open("/");

      const toggle = screen.getByRole("button", "Dark mode");
      async function tabToToggle() {
        if (width < 1440) {
          const trigger = screen.getByRole("button", /^Navigation menu$/);
          await tabTo(browser, ".rp-nav-hamburger", trigger);
          await expect(trigger).toBeFocused();
          await browser.keyboard.press("Enter");
          await expect(trigger).toHaveAttribute("aria-expanded", "true");
        }
        await tabTo(browser, ".rp-switch-appearance", toggle);
        await expect(toggle).toBeFocused();
      }

      async function expectDarkMode(dark: boolean) {
        await expect(toggle).toHaveAttribute("aria-pressed", String(dark));
        expect(
          await browser.evaluate(() =>
            document.documentElement.classList.contains("rp-dark"),
          ),
        ).toBe(dark);
      }

      await tabToToggle();
      await expectDarkMode(false);
      if (width === 375) {
        expect(
          await browser.evaluate(() =>
            Boolean(
              document
                .elementFromPoint(10, innerHeight - 10)
                ?.closest(".rp-nav-screen--open"),
            ),
          ),
        ).toBe(true);
      }
      const focus = await browser.evaluate(() => {
        const active = document.activeElement!;
        const style = getComputedStyle(active);
        return {
          nativeButton: active instanceof HTMLButtonElement,
          hasInteractiveAncestor: Boolean(
            active.parentElement?.closest(
              "button, a[href], input, select, textarea, summary, [tabindex], [contenteditable]",
            ),
          ),
          outlineStyle: style.outlineStyle,
          outlineWidth: parseFloat(style.outlineWidth),
          outlineColor: style.outlineColor,
        };
      });
      expect(focus.nativeButton).toBe(true);
      expect(focus.hasInteractiveAncestor).toBe(false);
      expect(focus.outlineStyle).toBe("solid");
      expect(focus.outlineWidth).toBeGreaterThanOrEqual(2);
      expectVisibleOutlineColor(focus.outlineColor);

      await browser.keyboard.press("Enter");
      await expectDarkMode(true);

      await browser.reload();
      await tabToToggle();
      await expectDarkMode(true);

      await browser.keyboard.press("Space");
      await expectDarkMode(false);

      await toggle.click();
      await expectDarkMode(true);
    });
  }

  for (const width of [1440, 1024, 375]) {
    test(`keeps the appearance in sync when storage rejects writes at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await browser.emulateMedia({ colorScheme: "light" });
      await browser.addInitScript(rejectAppearanceWrites);
      await app.open("/");

      const toggle = screen.getByRole("button", "Dark mode");
      async function tabToToggle() {
        if (width < 1440) {
          const trigger = screen.getByRole("button", /^Navigation menu$/);
          await tabTo(browser, ".rp-nav-hamburger", trigger);
          await browser.keyboard.press("Enter");
          await expect(trigger).toHaveAttribute("aria-expanded", "true");
        }
        await tabTo(browser, ".rp-switch-appearance", toggle);
        await expect(toggle).toBeFocused();
      }

      async function expectDarkMode(dark: boolean) {
        await expect(toggle).toHaveAttribute("aria-pressed", String(dark));
        expect(
          await browser.evaluate(() =>
            document.documentElement.classList.contains("rp-dark"),
          ),
        ).toBe(dark);
        expect(
          await browser.evaluate(() =>
            window.localStorage.getItem("rspress-theme-appearance"),
          ),
        ).toBeNull();
      }

      await tabToToggle();
      await expectDarkMode(false);

      await browser.keyboard.press("Enter");
      await expectDarkMode(true);

      await browser.keyboard.press("Space");
      await expectDarkMode(false);

      await toggle.click();
      await expectDarkMode(true);

      await browser.reload();
      await tabToToggle();
      await expectDarkMode(false);
    });
  }

  for (const width of [1440, 1024, 375]) {
    test(`follows a system preference change after two presses at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await browser.emulateMedia({ colorScheme: "light" });
      await app.open("/");
      const toggle = await openAppearanceToggle(screen, width);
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
      const toggle = await openAppearanceToggle(screen, width);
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

  test("follows the appearance that another tab selects", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await browser.emulateMedia({ colorScheme: "light" });
    await app.open("/");
    const toggle = await openAppearanceToggle(screen, 1440);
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

  test("follows the dark system preference with no saved choice", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await browser.emulateMedia({ colorScheme: "dark" });
    await app.open("/");
    const toggle = screen.getByRole("button", "Dark mode");
    await expect(toggle).toHaveAttribute("aria-pressed", "true");

    await browser.emulateMedia({ colorScheme: "light" });
    await expect(toggle).toHaveAttribute("aria-pressed", "false");
  });

  test("exposes a localized accessible name in Korean", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await app.open("/ko/");
    await expect(screen.getByRole("button", "다크 모드")).toBeVisible();
  });

  test("keeps the medium popup open while keyboard focus is inside", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1024, height: 900 });
    await app.open("/");
    const trigger = screen.getByRole("button", /^Navigation menu$/);
    const toggle = screen.getByRole("button", "Dark mode");

    await tabTo(browser, ".rp-nav-hamburger", trigger);
    await browser.keyboard.press("Space");
    await expect(toggle).toBeVisible();
    await browser.keyboard.press("Tab");
    await expect(toggle).toBeFocused();
    await trigger.hover();
    await browser.mouse.move(10, 200);
    await expect(trigger).toHaveAttribute("aria-expanded", "true");

    await browser.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
    await expect(trigger).toHaveAttribute("aria-expanded", "false");

    await trigger.hover();
    await expect(toggle).toBeVisible();
    await browser.mouse.move(10, 200);
    await browser.mouse.down();
    await browser.mouse.up();
    await expect(trigger).toHaveAttribute("aria-expanded", "false");
  });

  test("resets the medium popup when the viewport leaves the medium range", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 900, height: 900 });
    await app.open("/");
    const trigger = screen.getByRole("button", /^Navigation menu$/);
    const toggle = screen.getByRole("button", "Dark mode");

    await tabTo(browser, ".rp-nav-hamburger", trigger);
    await browser.keyboard.press("Space");
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await expect(toggle).toBeVisible();

    // A resize inside the range keeps the popup open.
    await browser.setViewport({ width: 1000, height: 900 });
    await expect(trigger).toHaveAttribute("aria-expanded", "true");

    for (const width of [1300, 600]) {
      // The popup is open here: from the keyboard step, then from the reopen.
      await browser.setViewport({ width, height: 900 });
      // CSS can hide the trigger before the media query listener closes the menu.
      const mediumTrigger = browser.locator(".rp-nav-hamburger__md");
      await expect(mediumTrigger).not.toBeVisible();
      await expect(mediumTrigger).toHaveAttribute("aria-expanded", "false");
      await browser.setViewport({ width: 900, height: 900 });
      await expect(trigger).toBeVisible();
      await expect(trigger).toHaveAttribute("aria-expanded", "false");
      await expect(toggle).not.toBeVisible();
      await trigger.focus();
      await browser.keyboard.press("Enter");
      await expect(trigger).toHaveAttribute("aria-expanded", "true");
    }
  });

  test("toggles the medium popup with touch taps", async ({ app, browser }) => {
    await browser.setViewport({ width: 900, height: 800 });
    await app.open("/");

    const mediumTrigger = ".rp-nav-hamburger__md";
    const trigger = browser.locator(mediumTrigger);
    const popup = browser.locator(".site-nav-popover > .rp-hover-group");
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

    const mediumTrigger = ".rp-nav-hamburger__md";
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
      // The keyboard toggle still closes it again.
      await browser.keyboard.press(key);
      await expect(trigger).toHaveAttribute("aria-expanded", "false");
    }
  });

  test("keeps the medium popup open after hover and a mouse click", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 900, height: 800 });
    await app.open("/");

    const trigger = browser.locator(".rp-nav-hamburger__md");
    await trigger.hover();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
    await trigger.click();
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
  });
});

describe("medium popup in short viewports", () => {
  const popup = ".site-nav-popover .rp-hover-group";
  const languages = ".site-nav-popover button.rp-nav-screen-langs";
  const choices = ".site-nav-popover .rp-nav-screen-langs-group a[hreflang]";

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

    await expect
      .poll(async () => {
        const state = await browser.evaluate(
          (selectors) => {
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
          },
          { popup, choices },
        );
        return state;
      })
      .toEqual({
        popupScrolled: true,
        lastVisible: true,
        scrollY: pointer.scrollY,
      });

    const after = await browser.evaluate(measure, { popup, choices });
    expect(after.lastLang).toBe("pt-BR");
    expect(after.lastVisible).toBe(true);
    await app.screenshot("medium-popup-short-viewport-last-locale");

    await browser.locator(`${choices}[hreflang="pt-BR"]`).click();
    await expect(browser.locator("html")).toHaveAttribute("lang", "pt-BR");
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

  test("closes the hover-opened medium popup with Escape", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 900, height: 800 });
    await app.open("/");

    const trigger = browser.locator(".rp-nav-hamburger__md");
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
      const opacityFrom = (element: Element) => {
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
      const kit: ColorKit = {
        parse,
        resolve,
        over,
        stops,
        ratio,
        opacityFrom,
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

  const heroButtonSelector = ".rp-home-hero__action.rp-button--brand";
  const wordmarkSelector = ".rp-home-hero__title-brand";

  const openBrandHome = async ({
    app,
    browser,
  }: Pick<WebFixtures, "app" | "browser">) => {
    await app.open("/");
    // Open returns before the home page finishes rendering. Wait for the hero
    // controls that every brand-color test reads or restyles. Otherwise a
    // slow page leaves the hero button missing when the test reads it, or
    // replaces an injected style.
    await expect(browser.locator(heroButtonSelector)).toBeVisible();
    await expect(browser.locator(wordmarkSelector)).toBeVisible();
    await browser.evaluate(installColorKit());
  };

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
  // the hovered link text over that background. The link opacity fades only the
  // text. The opacity of the title and of every ancestor fades the text and the
  // background together toward the page surface.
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
      const textOpacity = Number(getComputedStyle(link).opacity);
      const groupOpacity = kit.opacityFrom(title);
      const ratioOverSurface = (name: string) => {
        const surface = kit.resolve(name);
        const background = kit.over(hover, surface);
        const foreground = kit.over(
          { ...text, a: text.a * textOpacity },
          background,
        );
        const paint = (color: Rgba) =>
          kit.over({ ...color, a: groupOpacity }, surface);
        return kit.ratio(paint(foreground), paint(background));
      };
      const key = ({ r, g, b, a }: Rgba) =>
        [r, g, b, a].map((value) => value.toFixed(3)).join(",");
      return {
        // True once the title background transition reached its end value.
        settled: link.matches(":hover") && key(hover) === key(expected),
        textMatchesBrand: key(text) === key(kit.resolve("--rp-c-brand")),
        opacity: textOpacity * groupOpacity,
        ratioOverBg: ratioOverSurface("--rp-c-bg"),
        ratioOverBgSoft: ratioOverSurface("--rp-c-bg-soft"),
      };
    };

  const readHeroButtonContrast = async (fixtures: WebFixtures) => {
    const { stops, label, buttonLabelLowest, ...state } =
      await fixtures.browser.evaluate((selector) => {
        const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
        const button = document.querySelector(selector);
        if (!button) {
          throw new Error("The hero button is missing");
        }

        const style = getComputedStyle(button);
        // The rendered alpha of the label and of every gradient stop also
        // depends on the button's own opacity and on the opacity of every
        // ancestor, because each of them composites the whole subtree. The
        // wordmark check models it the same way.
        let effectiveOpacity = 1;
        for (
          let node: Element | null = button;
          node;
          node = node.parentElement
        ) {
          effectiveOpacity *= Number(getComputedStyle(node).opacity);
        }
        const fade = (color: Rgba) => ({
          ...color,
          a: color.a * effectiveOpacity,
        });
        const label = kit.parse(style.color);
        const renderedLabel = fade(label);
        const stops = kit.stops(style.backgroundImage).map(fade);
        const backing = stops.some((stop) => stop.a < 1)
          ? kit.parse(style.backgroundColor)
          : null;

        return {
          label,
          renderedLabel,
          stops,
          effectiveOpacity,
          buttonTransition: style.transitionProperty,
          buttonShadow: style.boxShadow,
          buttonHovered: button.matches(":hover"),
          buttonAnimating: button.getAnimations().length > 0,
          buttonLabelLowest:
            backing && backing.a !== 1
              ? null
              : Math.min(
                  ...stops.map((stop) => {
                    const background = backing ? kit.over(stop, backing) : stop;
                    return kit.ratio(
                      kit.over(renderedLabel, background),
                      background,
                    );
                  }),
                ),
        };
      }, heroButtonSelector);

    return {
      ...state,
      label: [label.r, label.g, label.b, label.a].join(","),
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
          state.renderedLabel,
        )),
    };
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
              const gradient = kit.over(stop, backdrop);
              const contrast = label
                ? kit.ratio(kit.over(label, gradient), gradient)
                : kit.ratio(gradient, backdrop);
              lowest = Math.min(lowest, contrast);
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
        // own opacity and on the opacity of every ancestor, because each of
        // them composites the whole subtree.
        let opacity = 1;
        for (
          let node: Element | null = element;
          node;
          node = node.parentElement
        ) {
          opacity *= Number(getComputedStyle(node).opacity);
        }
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
      // The link and its ancestors fade the text and the border toward the
      // page background.
      const opacity = kit.opacityFrom(link);
      const ratioOverPage = (color: Rgba) =>
        kit.ratio(
          kit.over({ ...color, a: color.a * opacity }, background),
          background,
        );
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
        opacity,
        textRatio: ratioOverPage(text),
        borderRatio: ratioOverPage(border),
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

  // Fades one ancestor of a tested element and leaves the computed properties
  // of that element unchanged. `null` removes the fixture.
  const setAncestorOpacity = (
    browser: WebFixtures["browser"],
    selector: string,
    opacity: number | null,
  ) =>
    browser.evaluate(
      ({ selector, opacity }) => {
        const id = "ancestor-opacity-fixture";
        document.getElementById(id)?.remove();
        if (opacity !== null) {
          const style = document.createElement("style");
          style.id = id;
          style.textContent = `${selector} { opacity: ${opacity} !important; }`;
          document.head.append(style);
        }
        return true;
      },
      { selector, opacity },
    );

  test("keeps brand text at 4.5:1 or more on every dark surface", async ({
    app,
    browser,
  }) => {
    await openBrandHome({ app, browser });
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
    await openBrandHome({ app, browser });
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
      await openBrandHome({ app, browser });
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
      await openBrandHome({ app, browser });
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
      await openBrandHome({ app, browser });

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
        await openBrandHome({ app, browser });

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
      await openBrandHome({ app, browser });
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
      await openBrandHome({ app, browser });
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
      await browser.evaluate((dark) => {
        document.documentElement.classList.toggle("rp-dark", dark);
        return true;
      }, mode === "dark");

      await screen.getByRole("link", "Take me home", { exact: true }).hover();
      const stock = await readSettledNotFoundLink(browser);
      const brand = mode === "dark" ? "163,180,255" : stock.brandDark;
      expect(stock.color).toBe(brand);
      expect(stock.borderColor).toBe(brand);
      expectNotFoundLinkBorderPainted(stock);
      expect(stock.textRatio).toBeGreaterThanOrEqual(4.5);
      expect(stock.borderRatio).toBeGreaterThanOrEqual(3);

      // A faded ancestor keeps the stock colors and border geometry of the
      // link, so both contrast checks must account for its opacity.
      await setAncestorOpacity(browser, ".rp-not-found__action", 0.01);
      const faded = await readSettledNotFoundLink(browser);
      expect(faded.opacity).toBeCloseTo(0.01, 5);
      expect(faded.color).toBe(brand);
      expect(faded.borderColor).toBe(brand);
      expectNotFoundLinkBorderPainted(faded);
      expect(faded.textRatio).toBeLessThan(4.5);
      expect(faded.borderRatio).toBeLessThan(3);

      await setAncestorOpacity(browser, ".rp-not-found__action", 1);
      const opaque = await readSettledNotFoundLink(browser);
      expect(opaque.textRatio).toBeGreaterThanOrEqual(4.5);
      expect(opaque.borderRatio).toBeGreaterThanOrEqual(3);
      await setAncestorOpacity(browser, ".rp-not-found__action", null);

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
      await app.open("/");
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

      // A faded ancestor keeps the computed colors of the title and the link,
      // so both surface checks must account for its opacity.
      await setAncestorOpacity(browser, ".rp-overview-group", 0.01);
      const faded = await browser.evaluate(readOverviewHover());
      expect(faded.settled).toBe(true);
      expect(faded.textMatchesBrand).toBe(true);
      expect(faded.opacity).toBeCloseTo(0.01, 5);
      expect(faded.ratioOverBg).toBeLessThan(4.5);
      expect(faded.ratioOverBgSoft).toBeLessThan(4.5);

      await setAncestorOpacity(browser, ".rp-overview-group", 1);
      const opaque = await browser.evaluate(readOverviewHover());
      expect(opaque.ratioOverBg).toBeGreaterThanOrEqual(4.5);
      expect(opaque.ratioOverBgSoft).toBeGreaterThanOrEqual(4.5);
      await setAncestorOpacity(browser, ".rp-overview-group", null);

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
      await expect(browser.locator(wordmarkSelector)).toBeVisible();
      await browser.evaluate(installColorKit());
      if (mode === "dark") {
        await browser.evaluate(() => {
          document.documentElement.classList.add("rp-dark");
          return true;
        });
      }

      const hero = await readHeroButtonContrast({ app, browser });

      expect(hero.label).toBe("255,255,255,1");
      expect(hero.buttonLabelLowest).toBeGreaterThanOrEqual(4.5);
      expect(hero.buttonInteriorLowest).toBeGreaterThanOrEqual(4.5);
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
      const action = screen.getByRole("link", "Meet Lino");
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

      for (const state of [rest, entering, hovered, leaving, left]) {
        expect(state.label).toBe("255,255,255,1");
        expect(state.effectiveOpacity).toBe(1);
        expect(state.buttonLabelLowest).toBeGreaterThanOrEqual(4.5);
        expect(state.buttonInteriorLowest).toBeGreaterThanOrEqual(4.5);
        expect(state.buttonTransition).toBe("box-shadow");
      }
      expect(hovered.buttonShadow).not.toBe(rest.buttonShadow);
      expect(left.buttonShadow).toBe(rest.buttonShadow);
    });

    test(`detects translucent hero button stops at rest and on hover in ${mode} mode`, async ({
      app,
      browser,
      screen,
    }) => {
      await openBrandHome({ app, browser });
      await setBrandMode(browser, mode === "dark");
      const action = screen.getByRole("link", "Meet Lino");
      await expect(action).toBeVisible();
      const readHero = () => readHeroButtonContrast({ app, browser });
      const setGradient = (hovered: boolean, alpha: number, backing: string) =>
        browser.evaluate(
          ({ selector, hovered, alpha, backing }) => {
            const id = "hero-button-contrast-fixture";
            let style = document.getElementById(id);
            if (!style) {
              style = document.createElement("style");
              style.id = id;
              document.head.append(style);
            }
            // Use a known backing in both modes to compare the computed
            // button color with the backing sampled through the button.
            style.textContent = `
              .rp-home-hero__actions { background-color: rgb(231, 232, 255); }
              ${selector}${hovered ? ":hover" : ":not(:hover)"} {
                background-color: ${backing} !important;
                background-image: linear-gradient(rgb(44, 71, 216), rgba(91, 104, 230, ${alpha})) !important;
              }
            `;
            return true;
          },
          { selector: heroButtonSelector, hovered, alpha, backing },
        );

      for (const phase of ["rest", "hover"] as const) {
        const hovered = phase === "hover";
        if (hovered) {
          await action.hover();
        }
        const backing = "rgb(231, 232, 255)";
        await setGradient(hovered, 1, backing);
        const control = await readHero();
        expect(control.buttonHovered).toBe(hovered);
        expect(control.buttonLabelLowest, phase).toBeGreaterThanOrEqual(4.5);

        await setGradient(hovered, 0.01, backing);
        const translucent = await readHero();
        expect(translucent.effectiveOpacity).toBe(1);
        expect(translucent.buttonLabelLowest, phase).toBeLessThan(4.5);

        await setGradient(hovered, 0.01, "transparent");
        await app.screenshot(`hero-button-${mode}-${phase}-translucent`);
        const sampled = await readHero();
        expect(sampled.buttonHovered).toBe(hovered);
        expect(sampled.buttonLabelLowest, phase).toBe(
          translucent.buttonLabelLowest,
        );
      }
    });

    test(`detects an ancestor that fades the hero button in ${mode} mode`, async ({
      app,
      browser,
      screen,
    }) => {
      await openBrandHome({ app, browser });
      await setBrandMode(browser, mode === "dark");
      const action = screen.getByRole("link", "Meet Lino");
      await expect(action).toBeVisible();
      const readHero = () => readHeroButtonContrast({ app, browser });
      const readOwnOpacity = () =>
        browser.evaluate(
          (selector) =>
            Number(getComputedStyle(document.querySelector(selector)!).opacity),
          heroButtonSelector,
        );
      const setWrapperOpacity = (opacity: number | null) =>
        browser.evaluate((opacity) => {
          const id = "hero-button-ancestor-opacity-fixture";
          document.getElementById(id)?.remove();
          if (opacity !== null) {
            // Only the wrapper changes: the button keeps its own opacity of
            // one and its stock gradient and label colors.
            const style = document.createElement("style");
            style.id = id;
            style.textContent = `.rp-home-hero__actions { opacity: ${opacity} !important; }`;
            document.head.append(style);
          }
          return true;
        }, opacity);

      for (const phase of ["rest", "hover"] as const) {
        const hovered = phase === "hover";
        if (hovered) {
          await action.hover();
        }

        await setWrapperOpacity(null);
        const control = await readHero();
        expect(control.buttonHovered, phase).toBe(hovered);
        expect(control.effectiveOpacity, phase).toBe(1);
        expect(control.buttonLabelLowest, phase).toBeGreaterThanOrEqual(4.5);
        expect(control.buttonInteriorLowest, phase).toBeGreaterThanOrEqual(4.5);

        await setWrapperOpacity(0.01);
        await app.screenshot(`hero-button-${mode}-${phase}-faded-ancestor`);
        const faded = await readHero();
        expect(faded.buttonHovered, phase).toBe(hovered);
        expect(await readOwnOpacity(), phase).toBe(1);
        expect(faded.effectiveOpacity, phase).toBeCloseTo(0.01, 5);
        expect(faded.buttonLabelLowest, phase).toBeLessThan(4.5);
        expect(faded.buttonInteriorLowest, phase).toBeLessThan(4.5);
      }
    });

    test(`measures hero button colors between gradient stops in ${mode} mode`, async ({
      app,
      browser,
      screen,
    }) => {
      await openBrandHome({ app, browser });
      await setBrandMode(browser, mode === "dark");
      const action = screen.getByRole("link", "Meet Lino");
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

        const srgbImage = await setGradient("in srgb");
        expect(srgbImage, phase).toContain("rgb(204, 0, 0) 10%");
        expect(srgbImage, phase).not.toBe(hslImage);
        const srgb = await readHero();
        expect(srgb.buttonLabelLowest, phase).toBeGreaterThanOrEqual(4.5);
        expect(srgb.buttonInteriorLowest, phase).toBeGreaterThanOrEqual(4.5);
      }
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

    test(`detects translucent hero wordmark stops in ${mode} mode`, async ({
      app,
      browser,
    }) => {
      await openBrandHome({ app, browser });
      await setBrandMode(browser, mode === "dark");
      await expect(browser.locator(wordmarkSelector)).toBeVisible();

      const control = await readWordmarkContrast(
        { app, browser },
        `wordmark-${mode}-opaque-control`,
      );
      expect(control.wordmarkBackgroundLowest).toBeGreaterThanOrEqual(3);
      expect(control.wordmarkGlowLowest).toBeGreaterThanOrEqual(3);

      await browser.evaluate((selector) => {
        const wordmark = document.querySelector<HTMLElement>(selector);
        if (!wordmark) {
          throw new Error("The hero wordmark is missing");
        }
        const { backgroundImage } = getComputedStyle(wordmark);
        wordmark.style.setProperty(
          "background-image",
          backgroundImage.replace(/rgb\(([^)]+)\)/g, "rgba($1, 0.01)"),
          "important",
        );
        return true;
      }, wordmarkSelector);

      await app.screenshot(`wordmark-${mode}-translucent`);
      const translucent = await readWordmarkContrast(
        { app, browser },
        `wordmark-${mode}-translucent-backing`,
      );
      expect(translucent.stops).toEqual(
        control.stops.map((stop) => ({ ...stop, a: 0.01 })),
      );
      expect(translucent.wordmarkBackgroundLowest).toBeLessThan(3);
      expect(translucent.wordmarkGlowLowest).toBeLessThan(3);
    });

    test(`detects a near-transparent hero wordmark with unchanged stops in ${mode} mode`, async ({
      app,
      browser,
    }) => {
      await openBrandHome({ app, browser });
      await setBrandMode(browser, mode === "dark");
      await expect(browser.locator(wordmarkSelector)).toBeVisible();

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
  }
});
