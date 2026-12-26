// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { describe, test } from "@e2e-dev/web";
import registry from "../i18n/locales.json" with { type: "json" };
import { resolvePagesRequest } from "./pages-fallback";
import { PRODUCTION_BUILD_TEST_TIMEOUT } from "./production-build-timeout";
import { rspressBin } from "./rspress-bin";

const run = promisify(execFile);
const appDirectory = fileURLToPath(new URL("..", import.meta.url));
const configPath = fileURLToPath(
  new URL("./rspress-artifact.config.ts", import.meta.url),
);

const languages = registry.locales.map(({ lang }) => lang);

/** Returns the URL prefix of a language: `` for English, `/ko` for Korean. */
function prefix(lang: string) {
  return lang === registry.sourceLang ? "" : `/${lang}`;
}

/** Reads the 404 texts of a language catalog. */
async function readNotFoundTexts(lang: string) {
  const catalog = JSON.parse(
    await readFile(
      join(appDirectory, "i18n", "messages", `${lang}.json`),
      "utf8",
    ),
  ) as Record<string, string>;
  return {
    title: catalog["theme.notFoundText"],
    home: catalog["theme.takeMeHomeText"],
  };
}

/**
 * Returns the language that the 404 page of a missing URL path must use: the
 * registered language of the leading route segment, otherwise English. A
 * language name in a later segment does not count.
 */
export function expectedNotFoundLanguage(urlPath: string) {
  const [leading] = urlPath.split("/").filter(Boolean);
  return languages.includes(leading) ? leading : registry.sourceLang;
}

// Missing URL paths: a missing page under each language prefix, a path without
// a language prefix, and paths with a language name in a later segment.
const missingPaths = [
  ...languages.map((lang) => `${prefix(lang)}/guide/does-not-exist`),
  "/does-not-exist",
  "/guide/ko",
  "/guide/ko/does-not-exist",
  "/ko/ja/does-not-exist",
];

describe("closest-file 404 fallback emulation", () => {
  test("picks the language of the leading route segment only", () => {
    assert.equal(expectedNotFoundLanguage("/ko/guide/x"), "ko");
    assert.equal(expectedNotFoundLanguage("/zh-Hans/x"), "zh-Hans");
    assert.equal(expectedNotFoundLanguage("/pt-BR/"), "pt-BR");
    assert.equal(expectedNotFoundLanguage("/guide/ko"), "en");
    assert.equal(expectedNotFoundLanguage("/guide/ko/x"), "en");
    assert.equal(expectedNotFoundLanguage("/ko/ja/x"), "ko");
    assert.equal(expectedNotFoundLanguage("/"), "en");
  });
});

describe("production 404 pages", () => {
  test("serve the page of the missing URL's language through the closest-file fallback", async ({
    browser,
  }) => {
    test.setTimeout(PRODUCTION_BUILD_TEST_TIMEOUT);
    const outDir = await mkdtemp(join(tmpdir(), "delino-docs-404-"));
    try {
      await run(
        process.execPath,
        [rspressBin(), "build", "--config", configPath],
        {
          cwd: appDirectory,
          env: { ...process.env, DELINO_DOCS_ARTIFACT_TEST_OUT_DIR: outDir },
          timeout: 240_000,
        },
      );

      // The emulated host picks the closest `404.html` of the missing URL.
      const closestFiles: Record<string, string> = {
        "/does-not-exist": "404.html",
        "/guide/ko": "404.html",
        "/guide/ko/does-not-exist": "404.html",
        "/ko/ja/does-not-exist": "ko/404.html",
        "/zh-Hans/guide/does-not-exist": "zh-Hans/404.html",
        "/pt-BR/guide/does-not-exist": "pt-BR/404.html",
      };
      for (const [urlPath, file] of Object.entries(closestFiles)) {
        const answer = await resolvePagesRequest(outDir, urlPath);
        assert.equal(answer?.status, 404, urlPath);
        assert.equal(answer?.file, join(outDir, file), urlPath);
      }
      for (const urlPath of ["/", "/ko/", "/ko/index.html"]) {
        assert.equal(
          (await resolvePagesRequest(outDir, urlPath))?.status,
          200,
          urlPath,
        );
      }
      assert.equal(
        (await resolvePagesRequest(outDir, "/../etc/passwd")) ?? "none",
        "none",
      );

      // Without JavaScript: the served HTML alone shows the language, the
      // texts and the language home link, and it has no Markdown discovery.
      for (const urlPath of missingPaths) {
        const lang = expectedNotFoundLanguage(urlPath);
        const answer = await resolvePagesRequest(outDir, urlPath);
        assert.ok(answer, `${urlPath} must have a 404 page`);
        assert.equal(answer.status, 404, urlPath);
        const html = await readFile(answer.file, "utf8");
        assert.match(html, new RegExp(`<html\\b[^>]*\\slang="${lang}"`));
        const texts = await readNotFoundTexts(lang);
        assert.ok(
          html.includes(`>${texts.title}</h1>`),
          `${urlPath} must show ${JSON.stringify(texts.title)}`,
        );
        assert.match(
          html,
          new RegExp(
            `<a\\b(?=[^>]*\\shref="${prefix(lang) || ""}/")(?=[^>]*\\sclass="[^"]*\\brp-not-found__home-link\\b)[^>]*>${texts.home}</a>`,
          ),
          `${urlPath} must link to the ${lang} home page`,
        );
        assert.doesNotMatch(html, /\brp-llms-hint\b|text\/markdown|404\.md/);
      }

      // With JavaScript: serve every request from the build output through the
      // same fallback, and read what the hydrated page shows and reports.
      const statuses: number[] = [];
      await browser.route(/^http:\/\/127\.0\.0\.1:\d+\//, async (route) => {
        const { pathname } = new URL(route.request.url);
        const answer = await resolvePagesRequest(outDir, pathname);
        if (!answer) {
          await route.fulfill({ status: 404, body: "Not found" });
          return;
        }
        if (answer.contentType.startsWith("text/html")) {
          statuses.push(answer.status);
        }
        await route.fulfill({
          status: answer.status,
          contentType: answer.contentType,
          body: await readFile(answer.file),
        });
      });
      await browser.addInitScript(() => {
        const errors: string[] = [];
        (window as unknown as { __pageErrors: string[] }).__pageErrors = errors;
        window.addEventListener("error", (event) => {
          errors.push(String(event.message));
        });
        const original = console.error.bind(console);
        console.error = (...args: unknown[]) => {
          errors.push(args.map(String).join(" "));
          original(...args);
        };
      });

      for (const urlPath of missingPaths) {
        const lang = expectedNotFoundLanguage(urlPath);
        const texts = await readNotFoundTexts(lang);
        statuses.length = 0;
        await browser.goto(urlPath, { waitUntil: "networkidle" });
        assert.deepEqual(statuses, [404], `${urlPath} must answer 404`);
        const page = await browser.evaluate(() => {
          const root = document.querySelector(".rp-not-found");
          const home = document.querySelector(".rp-not-found__home-link");
          const hydrated = root
            ? Object.keys(root).some((key) => key.startsWith("__reactFiber"))
            : false;
          return {
            lang: document.documentElement.lang,
            pathname: location.pathname,
            title:
              document.querySelector(".rp-not-found__title")?.textContent ?? "",
            home: home?.textContent ?? "",
            homeHref: home?.getAttribute("href") ?? "",
            hydrated,
            errors: (window as unknown as { __pageErrors: string[] })
              .__pageErrors,
          };
        });
        assert.deepEqual(
          page,
          {
            lang,
            pathname: urlPath,
            title: texts.title,
            home: texts.home,
            homeHref: `${prefix(lang)}/`,
            hydrated: true,
            errors: [],
          },
          `${urlPath} must hydrate its ${lang} 404 page without errors`,
        );
      }
    } finally {
      await rm(outDir, { recursive: true, force: true });
    }
  });
});
