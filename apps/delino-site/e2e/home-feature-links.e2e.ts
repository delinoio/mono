// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { cp, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { expect } from "e2e";
import { resolvePagesRequest } from "./pages-fallback";
import { rspressBin } from "./rspress-bin";

// The sibling site whose links keep the language of the current page.
const siblingOrigin = "https://docs.delino.io";
const run = promisify(execFile);
const appDirectory = fileURLToPath(new URL("..", import.meta.url));
const configPath = fileURLToPath(
  new URL("./rspress-home-feature.config.ts", import.meta.url),
);

/** One feature card of the fixture and what each language must do with it. */
interface Card {
  title: string;
  /** Frontmatter `link`; `undefined` is an unlinked card. */
  link: string | undefined;
  /** Markdown destination in English and in Korean; `undefined` is unlinked. */
  destination: { en: string | undefined; ko: string | undefined };
}

// The hero and the first card carry the same unprefixed sibling URL. The other
// cards must keep their destinations in every language.
const cards: Card[] = [
  {
    title: "Card",
    link: siblingOrigin,
    destination: { en: siblingOrigin, ko: `${siblingOrigin}/ko/` },
  },
  {
    title: "Explicit",
    link: `${siblingOrigin}/ko/`,
    destination: { en: `${siblingOrigin}/ko/`, ko: `${siblingOrigin}/ko/` },
  },
  {
    title: "External",
    link: "https://github.com/delinoio",
    destination: {
      en: "https://github.com/delinoio",
      ko: "https://github.com/delinoio",
    },
  },
  {
    title: "Relative",
    link: "/relative",
    destination: { en: "/relative", ko: "/relative" },
  },
  {
    title: "Unlinked",
    link: undefined,
    destination: { en: undefined, ko: undefined },
  },
];

type Language = "en" | "ko";
const languages: Language[] = ["en", "ko"];

/** Returns the home page source of the fixture, frontmatter only. */
function homePage() {
  const features = cards
    .map(
      ({ title, link }) =>
        `  - title: ${title}\n    details: Details\n${link ? `    link: ${link}\n` : ""}`,
    )
    .join("");
  return `---
pageType: home

hero:
  name: Delino
  text: Fixture
  tagline: Fixture
  actions:
    - theme: brand
      text: Hero
      link: ${siblingOrigin}
features:
${features}---
`;
}

/** Returns the Markdown line that a language must print for a card. */
export function expectedCardLine(card: Card, lang: Language) {
  const destination = card.destination[lang];
  return destination === undefined
    ? `- **${card.title}**: Details`
    : `- [**${card.title}**](${destination}): Details`;
}

/** Returns the Markdown hero action line that a language must print. */
export function expectedHeroLine(lang: Language) {
  return `[Hero](${lang === "ko" ? `${siblingOrigin}/ko/` : siblingOrigin})`;
}

/** Returns the Markdown pathname of a language's home page. */
function markdownFile(lang: Language) {
  return lang === "en" ? "index.md" : `${lang}/index.md`;
}

/** Returns the `llms-full.txt` file of a language. */
function bundleFile(lang: Language) {
  return lang === "en" ? "llms-full.txt" : `${lang}/llms-full.txt`;
}

/**
 * Asserts that a page and the aggregate bundle of its language print the
 * localized hero line and every card line, and no card line of the other
 * language's destination.
 */
async function checkMarkdown(outDir: string, lang: Language) {
  for (const file of [markdownFile(lang), bundleFile(lang)]) {
    const lines = (await readFile(join(outDir, file), "utf8")).split(/\r?\n/);
    assert.ok(
      lines.includes(expectedHeroLine(lang)),
      `${file} must contain the line ${expectedHeroLine(lang)}`,
    );
    for (const card of cards) {
      const line = expectedCardLine(card, lang);
      assert.ok(lines.includes(line), `${file} must contain the line ${line}`);
    }
    // An unlinked card stays plain text and no link has an empty destination.
    assert.ok(!lines.some((line) => line.includes("]()")), file);
  }
}

/**
 * Runs in the page. Returns true when React can deliver a click to the
 * feature card at `cardIndex`: its `onClick` prop is attached and its fiber is
 * committed.
 *
 * Rspress hydrates inside `startTransition`, so React slices the hydration
 * render and yields to the browser between slices. A card that the render has
 * reached already carries its `onClick` prop and its fiber, but the fiber
 * keeps the `Hydrating` flag until the commit. React ignores a click on such a
 * node (`getNearestMountedFiber` does not return the card's fiber) and does
 * not replay it, so a click in that window is lost for good. The prop alone
 * does not prove that the click is delivered, so this repeats the check of
 * `getNearestMountedFiber`. The flags are the `Placement` (2) and `Hydrating`
 * (4096) fiber flags, which are the same in React 18 and 19. The function must
 * not use values of the test module: the runner serializes it into the page.
 */
function isCardHydrated(cardIndex: number) {
  interface Fiber {
    alternate: Fiber | null;
    flags: number;
    return: Fiber | null;
  }
  const element = document.querySelectorAll(".rp-home-feature__card")[
    cardIndex
  ] as unknown as Record<string, unknown> | undefined;
  if (!element) return false;
  const propsKey = Object.keys(element).find((key) =>
    key.startsWith("__reactProps$"),
  );
  const fiberKey = Object.keys(element).find((key) =>
    key.startsWith("__reactFiber$"),
  );
  if (propsKey === undefined || fiberKey === undefined) return false;
  const props = element[propsKey] as { onClick?: unknown };
  if (typeof props.onClick !== "function") return false;
  // A fiber with an alternate has committed at least once; a fiber without
  // one must not carry a flag that marks it as not committed.
  let fiber = element[fiberKey] as Fiber | null;
  while (fiber && !fiber.alternate) {
    if ((fiber.flags & (2 | 4096)) !== 0) return false;
    fiber = fiber.return;
  }
  return true;
}

// How often a click on a linked card is repeated, and how long each attempt
// waits for proof that the card handler ran.
const clickAttempts = 3;
const handledTimeoutMs = 3000;

/** Resolves to whether `predicate` became true within `timeoutMs`. */
async function becomesTrue(
  predicate: () => boolean | Promise<boolean>,
  timeoutMs: number,
) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (await predicate()) {
      return true;
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  return false;
}

/**
 * Clicks a feature card whose link navigates, and repeats the click when the
 * card handler visibly did not run.
 *
 * Workaround: a stock Rspress card navigates from a React `onClick` on an
 * `article`, not from an anchor, so a click that arrives while React is still
 * settling the page (hydration commit, replayed events) is dropped and leaves
 * the page on its URL. A run lost one click this way even after
 * `isCardHydrated` reported a committed handler, and no run reproduced it
 * locally. The handler ran when the page left `startUrl` or when a request for
 * an external destination reached the route handlers that fill `navigations`.
 * A user whose click is dropped clicks again, so a repeated click is a
 * faithful retry. The final `toHaveURL` of the caller still decides the
 * result, so a card that never navigates still fails. Remove this helper when
 * the card is a real link or when the click loss is traced to a settled-state
 * signal that `isCardHydrated` can wait for.
 */
async function clickLinkedCard(
  browser: WebFixtures["browser"],
  item: ReturnType<WebFixtures["browser"]["locator"]>,
  startUrl: string,
  navigations: readonly string[],
) {
  for (let attempt = 1; attempt <= clickAttempts; attempt += 1) {
    await item.click();
    const handled = await becomesTrue(
      async () => navigations.length > 0 || (await browser.url()) !== startUrl,
      handledTimeoutMs,
    );
    if (handled) {
      return;
    }
  }
}

describe("home feature card links", () => {
  test("keep the selected language in Markdown and in the click destination", async ({
    browser,
  }) => {
    const root = await mkdtemp(join(tmpdir(), "delino-site-home-feature-"));
    try {
      // Build the production config over a copy of the documentation tree
      // whose home pages carry the fixture frontmatter.
      const docsRoot = join(root, "docs");
      const outDir = join(root, "out");
      await cp(join(appDirectory, "docs"), docsRoot, { recursive: true });
      for (const lang of languages) {
        await writeFile(join(docsRoot, lang, "index.md"), homePage());
      }
      await run(
        process.execPath,
        [rspressBin(), "build", "--config", configPath],
        {
          cwd: appDirectory,
          env: {
            ...process.env,
            DELINO_SITE_HOME_FEATURE_ROOT: docsRoot,
            DELINO_SITE_HOME_FEATURE_OUT_DIR: outDir,
          },
          timeout: 120_000,
        },
      );
      for (const lang of languages) {
        await checkMarkdown(outDir, lang);
      }

      // Serve the build output on the origin of the app, answer the sibling
      // site with a blank page and record every navigation to a card
      // destination, so the click needs no network.
      await browser.route(/^http:\/\/127\.0\.0\.1:\d+\//, async (route) => {
        const { pathname } = new URL(route.request.url);
        const answer = await resolvePagesRequest(outDir, pathname);
        if (!answer) {
          await route.fulfill({ status: 404, body: "Not found" });
          return;
        }
        await route.fulfill({
          status: answer.status,
          contentType: answer.contentType,
          body: await readFile(answer.file),
        });
      });
      const navigations: string[] = [];
      for (const pattern of [siblingOrigin, "https://github.com"]) {
        await browser.route(`${pattern}/**`, async (route) => {
          if (route.request.url) navigations.push(route.request.url);
          await route.fulfill({
            status: 200,
            contentType: "text/html",
            body: "<!doctype html><title>external</title>",
          });
        });
      }
      for (const lang of languages) {
        for (const [index, card] of cards.entries()) {
          const path = lang === "en" ? "/" : `/${lang}/`;
          await browser.goto(path, { waitUntil: "networkidle" });
          // Rspress renders the cards in frontmatter order.
          const item = browser.locator(".rp-home-feature__card").nth(index);
          await expect(item).toBeVisible();
          // The stock card navigates from a React `onClick` on the card, not
          // from an anchor, so a click that React does not deliver does
          // nothing. Neither the visible card nor `networkidle` implies that
          // React can deliver it; wait for the committed handler.
          await expect
            .poll(() => browser.evaluate(isCardHydrated, index))
            .toBe(true);
          navigations.length = 0;
          const destination = card.destination[lang];
          if (destination === undefined) {
            await item.click();
          } else {
            await clickLinkedCard(
              browser,
              item,
              await browser.url(),
              navigations,
            );
          }
          if (destination === undefined || destination.startsWith("/")) {
            // An unlinked card does not navigate; a relative link stays on the
            // site and keeps its path.
            const stay = destination === undefined ? path : destination;
            await expect(browser).toHaveURL(
              new RegExp(`^http://127\\.0\\.0\\.1:\\d+${stay}$`),
            );
            assert.deepEqual(navigations, [], `${lang} ${card.title}`);
          } else {
            await expect(browser).toHaveURL(new URL(destination).toString());
          }
        }
      }
    } finally {
      await rm(root, { recursive: true, force: true });
    }
  });
});
