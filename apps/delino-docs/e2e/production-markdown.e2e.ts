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
import { rspressBin } from "./rspress-bin";

// Production origin: Rspress derives every absolute URL from `siteOrigin`.
const siteOrigin = "https://docs.delino.io";
const run = promisify(execFile);
const appDirectory = fileURLToPath(new URL("..", import.meta.url));
const configPath = fileURLToPath(
  new URL("./rspress-artifact.config.ts", import.meta.url),
);
const markdownAlternate =
  /<link\b(?=[^>]*\srel="alternate")(?=[^>]*\stype="text\/markdown")[^>]*>/g;
const discoveryHint =
  /(<div\b[^>]*\sclass="rp-llms-hint"[^>]*>)([^<]*)<\/div>/g;

const languages = registry.locales.map(({ lang }) => lang);

/** Returns the absolute URL of a route path under the production origin. */
function siteUrl(path: string) {
  return `${siteOrigin}${path}`;
}

/** Returns the URL path of a page route such as `ko/guide/introduction`. */
function routeUrlPath(route: string) {
  if (route === "index") return "/";
  if (route.endsWith("/index")) return `/${route.slice(0, -"index".length)}`;
  return `/${route}`;
}

/**
 * Returns the language-independent route of a page, for example
 * `guide/introduction` for `ko/guide/introduction`.
 */
function sourceRoute(route: string, lang: string) {
  return lang === registry.sourceLang ? route : route.slice(`${lang}/`.length);
}

/** Returns the hreflang alternates of a page as `[hreflang, href]` pairs. */
function languageAlternates(html: string) {
  return [
    ...html.matchAll(
      /<link\b(?=[^>]*\srel="alternate")(?=[^>]*\shreflang="([^"]*)")(?=[^>]*\shref="([^"]*)")[^>]*>/g,
    ),
  ].map((match) => [match[1], match[2]]);
}

/**
 * Asserts that a page publishes one absolute alternate for every language,
 * itself included, with English unprefixed and the others under `/<lang>/`.
 */
function assertLanguageAlternates(html: string, route: string, lang: string) {
  const source = sourceRoute(route, lang);
  assert.deepEqual(
    languageAlternates(html),
    languages.map((alternate) => [
      alternate,
      siteUrl(
        routeUrlPath(
          alternate === registry.sourceLang ? source : `${alternate}/${source}`,
        ),
      ),
    ]),
    `${route}.html must publish one complete absolute hreflang set`,
  );
}

/** Asserts that every sitemap location is absolute and lists each page once. */
async function checkSitemap(outDir: string, routes: string[]) {
  const sitemap = await readFile(join(outDir, "sitemap.xml"), "utf8");
  const locations = [...sitemap.matchAll(/<loc>([^<]*)<\/loc>/g)]
    .map((match) => match[1])
    .sort();
  assert.ok(
    locations.every((location) => location.startsWith(`${siteOrigin}/`)),
    "sitemap.xml must use absolute locations",
  );
  for (const route of routes) {
    assert.ok(
      locations.includes(siteUrl(routeUrlPath(route))),
      `sitemap.xml must list ${route}`,
    );
  }
  assert.equal(new Set(locations).size, locations.length);
}

const contentPages = [
  { route: "index", bundleDir: "", lang: "en" },
  { route: "guide/introduction", bundleDir: "", lang: "en" },
  { route: "ko/guide/introduction", bundleDir: "ko/", lang: "ko" },
];

// Expected `llms.txt` preamble and one localized route entry per language. The
// descriptions come from the language catalogs, not from the English source.
const llmsTxtExpectations = [
  {
    bundle: "llms.txt",
    description: "Delino documentation",
    section: "## Guide",
    entry: `- [Introduction](${siteUrl("/guide/introduction.md")})`,
  },
  {
    bundle: "ko/llms.txt",
    description: "Delino 문서",
    section: "## 가이드",
    entry: `- [소개](${siteUrl("/ko/guide/introduction.md")})`,
  },
  {
    bundle: "ja/llms.txt",
    description: "Delino のドキュメント",
    section: "## ガイド",
    entry: `- [はじめに](${siteUrl("/ja/guide/introduction.md")})`,
  },
];

// The introduction page of each language: its exact route, the `llms.txt` entry
// line and a paragraph of the checked-in source page. The paragraph must appear
// in `llms-full.txt` inside the section that starts at that exact URL.
const introductionBundles = [
  {
    bundleDir: "",
    sourceDir: "en",
    url: siteUrl("/guide/introduction.md"),
    entry: `- [Introduction](${siteUrl("/guide/introduction.md")})`,
  },
  {
    bundleDir: "ko/",
    sourceDir: "ko",
    url: siteUrl("/ko/guide/introduction.md"),
    entry: `- [소개](${siteUrl("/ko/guide/introduction.md")})`,
  },
];

/**
 * Returns the body of the `llms-full.txt` section whose frontmatter is exactly
 * `url: <url>`, up to the next section frontmatter, or `undefined` when the
 * bundle has no such section. Sections are separated by a `---`, `url: ...`,
 * `---` frontmatter block.
 */
export function extractBundleSection(
  bundle: string,
  url: string,
): string | undefined {
  const sections = bundle.split(/^---\nurl: (\S+)\n---\n/m);
  // split() with one capture group yields [preamble, url, body, url, body, ...].
  for (let index = 1; index + 1 < sections.length; index += 2) {
    if (sections[index] === url) {
      return sections[index + 1];
    }
  }
  return undefined;
}

/**
 * Returns the problems of one language's bundle pair: a missing exact entry
 * line in `llms.txt`, a missing section for the exact URL in `llms-full.txt`,
 * or an introduction paragraph that is not inside that section.
 */
export function bundleContentProblems(
  llmsTxt: string,
  llmsFull: string,
  { url, entry, paragraph }: { url: string; entry: string; paragraph: string },
): string[] {
  const problems: string[] = [];
  if (!llmsTxt.split("\n").some((line) => line.startsWith(`${entry}:`))) {
    problems.push(`llms.txt must list ${entry}`);
  }
  const section = extractBundleSection(llmsFull, url);
  if (section === undefined) {
    problems.push(`llms-full.txt must have a section for ${url}`);
  } else if (!section.includes(paragraph)) {
    problems.push(`the ${url} section must contain its introduction paragraph`);
  }
  return problems;
}

// Returns the first body paragraph of a checked-in introduction page.
async function readIntroductionParagraph(sourceDir: string) {
  const source = await readFile(
    join(appDirectory, "docs", sourceDir, "guide", "introduction.md"),
    "utf8",
  );
  const paragraph = source
    .split(/\n{2,}/)
    .map((block) => block.trim())
    .find((block) => block && !block.startsWith("#"));
  assert.ok(paragraph, `${sourceDir} introduction page must have a paragraph`);
  return paragraph;
}

async function checkBundleContent(outDir: string) {
  for (const { bundleDir, sourceDir, url, entry } of introductionBundles) {
    const paragraph = await readIntroductionParagraph(sourceDir);
    assert.deepEqual(
      bundleContentProblems(
        await readFile(join(outDir, `${bundleDir}llms.txt`), "utf8"),
        await readFile(join(outDir, `${bundleDir}llms-full.txt`), "utf8"),
        { url, entry, paragraph },
      ),
      [],
      `${bundleDir}llms bundles must carry the ${url} introduction`,
    );
  }
}

async function checkLlmsTxtLocalization(outDir: string) {
  for (const { bundle, description, section, entry } of llmsTxtExpectations) {
    const lines = (await readFile(join(outDir, bundle), "utf8")).split("\n");
    assert.deepEqual(
      lines.slice(0, 5),
      ["# Delino Docs", "", `> ${description}`, "", section],
      `${bundle} must open with its localized preamble`,
    );
    assert.ok(
      lines.some((line) => line.startsWith(entry)),
      `${bundle} must list ${entry}`,
    );
  }
}

// The hero of every translated home page keeps the sibling site URL
// unprefixed in its frontmatter. The Markdown output and the aggregate bundle
// of that language must link to the same-language sibling home page, and
// English must keep the unprefixed root.
const homeSiblingLinks = [
  { bundleDir: "", link: "[delino.io](https://delino.io)" },
  { bundleDir: "ko/", link: "[delino.io](https://delino.io/ko/)" },
];

async function checkHomeSiblingLinks(outDir: string) {
  for (const { bundleDir, link } of homeSiblingLinks) {
    for (const file of [`${bundleDir}index.md`, `${bundleDir}llms-full.txt`]) {
      const text = await readFile(join(outDir, file), "utf8");
      assert.ok(
        text.split("\n").some((line) => line.endsWith(` | ${link}`)),
        `${file} must link to ${link}`,
      );
    }
  }
}

async function checkMarkdownDiscovery(outDir: string) {
  const notFoundHtml = await readFile(join(outDir, "404.html"), "utf8");
  assert.match(
    notFoundHtml,
    /<a\b(?=[^>]*\shref="\/")(?=[^>]*\sclass="[^"]*\brp-not-found__home-link\b)[^>]*>/,
    "404.html must retain its home link",
  );
  assert.deepEqual(notFoundHtml.match(markdownAlternate) ?? [], []);
  assert.deepEqual(languageAlternates(notFoundHtml), []);
  assert.doesNotMatch(notFoundHtml, /\brp-llms-hint\b/);
  assert.ok(!notFoundHtml.includes("/404.md"), "404.html must omit /404.md");

  for (const { route, bundleDir, lang } of contentPages) {
    const html = await readFile(join(outDir, `${route}.html`), "utf8");
    assert.match(html, new RegExp(`<html\\b[^>]*\\slang="${lang}"`));
    assertLanguageAlternates(html, route, lang);
    const alternates = (html.match(markdownAlternate) ?? []).map(
      (link) => link.match(/\shref="([^"]*)"/)?.[1],
    );
    const pageMarkdown = `${route}.md`;
    assert.deepEqual(
      alternates,
      [siteUrl(`/${pageMarkdown}`)],
      `${route}.html must advertise its Markdown file once`,
    );

    const hints = [...html.matchAll(discoveryHint)];
    assert.equal(hints.length, 1, `${route}.html must have one discovery hint`);
    const [, hintTag, hint] = hints[0];
    assert.match(hintTag, /\saria-hidden="true"/);
    assert.match(hintTag, /\sstyle="[^"]*\bclip-path:inset\(50%\)/);
    const bundleFiles = [`${bundleDir}llms.txt`, `${bundleDir}llms-full.txt`];
    assert.deepEqual(
      extractHintPaths(hint),
      [pageMarkdown, ...bundleFiles].map((file) => siteUrl(`/${file}`)).sort(),
    );
    assert.match(
      await readFile(join(outDir, pageMarkdown), "utf8"),
      /^> For AI agents:/,
    );
    for (const file of bundleFiles) {
      assert.ok(
        (await readFile(join(outDir, file), "utf8")).trim(),
        `${file} must contain content`,
      );
    }
  }
}

/**
 * Returns every whole whitespace or comma delimited token of a discovery hint
 * that starts with the site origin. Tokens are never reduced to a prefix, so
 * `<origin>/x.md/extra` is reported as is and fails the comparison against the
 * expected files. Trailing sentence punctuation is not part of a token.
 */
export function extractHintPaths(hint: string): string[] {
  return hint
    .split(/[\s,]+/)
    .map((token) => token.replace(/[.;:]+$/, ""))
    .filter((token) => token.startsWith(`${siteOrigin}/`))
    .sort();
}

describe("production Markdown discovery", () => {
  test("advertises Markdown on content pages and omits discovery from the 404 page", async () => {
    const outDir = await mkdtemp(join(tmpdir(), "delino-docs-artifacts-"));
    try {
      await run(
        process.execPath,
        [rspressBin(), "build", "--config", configPath],
        {
          cwd: appDirectory,
          env: { ...process.env, DELINO_DOCS_ARTIFACT_TEST_OUT_DIR: outDir },
          timeout: 60_000,
        },
      );
      await checkMarkdownDiscovery(outDir);
      await checkSitemap(
        outDir,
        contentPages.map(({ route }) => route),
      );
      await checkLlmsTxtLocalization(outDir);
      await checkBundleContent(outDir);
      await checkHomeSiblingLinks(outDir);
    } finally {
      await rm(outDir, { recursive: true, force: true });
    }
  });
});

describe("discovery hint path extraction", () => {
  const expected = [
    `${siteOrigin}/ko/index.md`,
    `${siteOrigin}/ko/llms-full.txt`,
    `${siteOrigin}/ko/llms.txt`,
  ];

  test("accepts a hint that lists exactly the expected files", () => {
    assert.deepEqual(
      extractHintPaths(
        "For AI agents: read https://docs.delino.io/ko/index.md, or https://docs.delino.io/ko/llms.txt and https://docs.delino.io/ko/llms-full.txt.",
      ),
      expected,
    );
  });

  test("rejects a hint with an appended invalid segment", () => {
    assert.notDeepEqual(
      extractHintPaths(
        "For AI agents: read https://docs.delino.io/ko/index.md/extra, https://docs.delino.io/ko/llms.txt and https://docs.delino.io/ko/llms-full.txt.",
      ),
      expected,
    );
  });
});

describe("bundle content problems", () => {
  const enParagraph = "This page is a placeholder. Describe what Delino is.";
  const koParagraph = "이 페이지는 임시 페이지입니다.";
  const enUrl = `${siteOrigin}/guide/introduction.md`;
  const koUrl = `${siteOrigin}/ko/guide/introduction.md`;
  const enEntry = `- [Introduction](${enUrl})`;
  const koEntry = `- [소개](${koUrl})`;
  const section = (url: string, body: string) =>
    `---\nurl: ${url}\n---\n\n# Title\n\n${body}\n\n\n\n`;
  const llmsTxt = (entry: string) => `# Delino Docs\n\n${entry}: description\n`;
  const input = { url: enUrl, entry: enEntry, paragraph: enParagraph };
  const valid = {
    llmsTxt: llmsTxt(enEntry),
    llmsFull: section(koUrl, koParagraph) + section(enUrl, enParagraph),
  };

  test("accepts a bundle pair with the entry and the paragraph in its section", () => {
    assert.deepEqual(
      bundleContentProblems(valid.llmsTxt, valid.llmsFull, input),
      [],
    );
  });

  test("rejects a title-only llms.txt", () => {
    assert.notDeepEqual(
      bundleContentProblems(
        "# Delino Docs\n\n## Guide\n",
        valid.llmsFull,
        input,
      ),
      [],
    );
  });

  test("rejects an llms-full.txt that has only the URL section", () => {
    assert.notDeepEqual(
      bundleContentProblems(valid.llmsTxt, section(enUrl, ""), input),
      [],
    );
  });

  test("rejects an llms-full.txt with a different language body", () => {
    assert.notDeepEqual(
      bundleContentProblems(valid.llmsTxt, section(enUrl, koParagraph), input),
      [],
    );
  });

  test("rejects the paragraph inside the wrong section", () => {
    assert.notDeepEqual(
      bundleContentProblems(
        valid.llmsTxt,
        section(enUrl, "Other text.") + section(koUrl, enParagraph),
        input,
      ),
      [],
    );
  });

  test("rejects a bundle without the Korean section for the Korean URL", () => {
    assert.notDeepEqual(
      bundleContentProblems(
        llmsTxt(koEntry),
        valid.llmsFull.replace(koUrl, "/x.md"),
        {
          url: koUrl,
          entry: koEntry,
          paragraph: koParagraph,
        },
      ),
      [],
    );
  });
});
