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

/**
 * Returns the first body paragraph of an introduction page source. Git can check
 * the source out with CRLF line endings, so they are read as LF first.
 */
export function introductionParagraph(
  source: string,
  sourceDir: string,
): string {
  const paragraph = source
    .replaceAll("\r\n", "\n")
    .split(/\n{2,}/)
    .map((block) => block.trim())
    .find((block) => block && !block.startsWith("#"));
  assert.ok(paragraph, `${sourceDir} introduction page must have a paragraph`);
  return paragraph;
}

// Returns the first body paragraph of a checked-in introduction page.
async function readIntroductionParagraph(sourceDir: string) {
  const source = await readFile(
    join(appDirectory, "docs", sourceDir, "guide", "introduction.md"),
    "utf8",
  );
  return introductionParagraph(source, sourceDir);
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

/** Returns whether a Markdown text has a line that ends with ` | <link>`. */
function hasSiblingLinkLine(text: string, link: string): boolean {
  return text.split("\n").some((line) => line.endsWith(` | ${link}`));
}

/**
 * Returns the problems of the sibling link of one home page in an aggregate
 * bundle: a missing section for `homeUrl`, or a section without the link. A
 * link in the section of another page does not count.
 */
export function homeSiblingLinkProblems(
  llmsFull: string,
  homeUrl: string,
  link: string,
): string[] {
  const section = extractBundleSection(llmsFull, homeUrl);
  if (section === undefined) {
    return [`llms-full.txt must have a section for ${homeUrl}`];
  }
  if (!hasSiblingLinkLine(section, link)) {
    return [`the ${homeUrl} section must link to ${link}`];
  }
  return [];
}

async function checkHomeSiblingLinks(outDir: string) {
  for (const { bundleDir, link } of homeSiblingLinks) {
    const page = `${bundleDir}index.md`;
    assert.ok(
      hasSiblingLinkLine(await readFile(join(outDir, page), "utf8"), link),
      `${page} must link to ${link}`,
    );
    assert.deepEqual(
      homeSiblingLinkProblems(
        await readFile(join(outDir, `${bundleDir}llms-full.txt`), "utf8"),
        siteUrl(`/${page}`),
        link,
      ),
      [],
      `${bundleDir}llms-full.txt must link its home section to ${link}`,
    );
  }
}

// Markdown discovery line that every Markdown output of a language opens with:
// the page-language wording of the `llms.hintText` catalog entry, with the URLs
// of the `llms.txt` and `llms-full.txt` files of that language. English and
// Korean are also pinned literally, so a catalog edit cannot silently change
// what the Markdown output publishes.
const englishHintTemplate =
  "For AI agents: the complete documentation index is available at {{llmsTxtUrl}}, the full documentation bundle is available at {{llmsFullTxtUrl}}.";
const koreanHintTemplate =
  "AI 에이전트용 안내: 전체 문서 색인: {{llmsTxtUrl}}, 전체 문서 번들: {{llmsFullTxtUrl}}.";

/** Returns the language folder prefix of a language, such as `ko/`. */
function bundleDirectory(lang: string) {
  return lang === registry.sourceLang ? "" : `${lang}/`;
}

/** Fills the URL placeholders of a discovery hint template for a language. */
export function renderHint(template: string, lang: string) {
  const directory = bundleDirectory(lang);
  return template
    .replaceAll("{{llmsTxtUrl}}", siteUrl(`/${directory}llms.txt`))
    .replaceAll("{{llmsFullTxtUrl}}", siteUrl(`/${directory}llms-full.txt`));
}

async function readHintTemplate(lang: string) {
  const catalog = JSON.parse(
    await readFile(
      join(appDirectory, "i18n", "messages", `${lang}.json`),
      "utf8",
    ),
  ) as Record<string, string>;
  return catalog["llms.hintText"];
}

/**
 * Returns the problems of one Markdown output: it must open with the exact
 * discovery line of its language, and every `url:` section of an aggregate
 * bundle must do the same. `llms.txt` indexes are not passed here.
 */
export function markdownPreambleProblems(
  name: string,
  text: string,
  hint: string,
): string[] {
  const line = `> ${hint}\n\n`;
  const problems: string[] = [];
  if (!name.endsWith("llms-full.txt")) {
    if (!text.startsWith(line)) {
      problems.push(`${name} must open with ${JSON.stringify(hint)}`);
    }
    return problems;
  }
  // `llms-full.txt` sections are `---`, `url: ...`, `---` frontmatter blocks.
  const bodies = text.split(/^---\nurl: \S+\n---\n\n/m).slice(1);
  if (bodies.length === 0) {
    problems.push(`${name} must contain page sections`);
  }
  for (const [index, body] of bodies.entries()) {
    if (!body.startsWith(line)) {
      problems.push(
        `${name} section ${index + 1} must open with ${JSON.stringify(hint)}`,
      );
    }
  }
  return problems;
}

/**
 * Asserts that every Markdown page and full bundle of every language opens
 * with its own language's discovery line, English stays unchanged and the
 * `llms.txt` indexes carry no discovery line.
 */
async function checkMarkdownPreambles(outDir: string, pageFiles: string[]) {
  const english = await readHintTemplate(registry.sourceLang);
  assert.equal(english, englishHintTemplate, "English wording must not change");
  assert.equal(await readHintTemplate("ko"), koreanHintTemplate);
  for (const lang of languages) {
    const directory = bundleDirectory(lang);
    const template = await readHintTemplate(lang);
    if (lang !== registry.sourceLang) {
      assert.notEqual(template, english, `${lang} must translate the hint`);
    }
    const hint = renderHint(template, lang);
    for (const file of [...pageFiles, "llms-full.txt"]) {
      const name = `${directory}${file}`;
      assert.deepEqual(
        markdownPreambleProblems(
          name,
          await readFile(join(outDir, name), "utf8"),
          hint,
        ),
        [],
      );
    }
    assert.doesNotMatch(
      await readFile(join(outDir, `${directory}llms.txt`), "utf8"),
      /For AI agents|llms-full\.txt\./,
      `${directory}llms.txt must not carry the discovery line`,
    );
  }
}

/**
 * Asserts that the build emits one synthetic 404 page per registered language,
 * `404.html` for English and `<lang>/404.html` for the others, each in its own
 * language with its own language home link and without Markdown discovery or
 * hreflang alternates, and that no 404 page enters a sitemap or an index.
 */
async function checkNotFoundPages(outDir: string) {
  for (const lang of languages) {
    const directory = bundleDirectory(lang);
    const file = `${directory}404.html`;
    const html = await readFile(join(outDir, file), "utf8");
    assert.match(html, new RegExp(`<html\\b[^>]*\\slang="${lang}"`), file);
    assert.match(
      html,
      new RegExp(
        `<a\\b(?=[^>]*\\shref="/${directory}")(?=[^>]*\\sclass="[^"]*\\brp-not-found__home-link\\b)[^>]*>`,
      ),
      `${file} must retain its home link to /${directory}`,
    );
    assert.deepEqual(html.match(markdownAlternate) ?? [], [], file);
    assert.deepEqual(languageAlternates(html), [], file);
    assert.doesNotMatch(html, /\brp-llms-hint\b/, file);
    assert.ok(!html.includes("/404.md"), `${file} must omit /404.md`);
  }
  for (const file of ["sitemap.xml", "llms.txt", "llms-full.txt"]) {
    assert.doesNotMatch(
      await readFile(join(outDir, file), "utf8"),
      /\/404(?:\.md|\.html)?\b/,
      `${file} must not list a 404 page`,
    );
  }
}

async function checkMarkdownDiscovery(outDir: string) {
  await checkNotFoundPages(outDir);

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
    assert.ok(
      (await readFile(join(outDir, pageMarkdown), "utf8")).startsWith(
        `> ${renderHint(await readHintTemplate(lang), lang)}\n\n`,
      ),
      `${pageMarkdown} must open with the discovery line of ${lang}`,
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
      await checkMarkdownPreambles(outDir, [
        "index.md",
        "guide/introduction.md",
        "guide/getting-started.md",
      ]);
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

describe("Markdown discovery line problems", () => {
  const hint = renderHint(koreanHintTemplate, "ko");
  const section = (body: string) =>
    `---\nurl: ${siteUrl("/ko/index.md")}\n---\n\n${body}\n\n`;

  test("accepts the page-language line in a page and in a bundle", () => {
    assert.deepEqual(
      markdownPreambleProblems("ko/index.md", `> ${hint}\n\n# T\n`, hint),
      [],
    );
    assert.deepEqual(
      markdownPreambleProblems(
        "ko/llms-full.txt",
        section(`> ${hint}\n\n# A`) + section(`> ${hint}\n\n# B`),
        hint,
      ),
      [],
    );
  });

  test("rejects the English line on a translated page", () => {
    const english = `> ${renderHint(englishHintTemplate, "ko")}\n\n# T\n`;
    assert.notDeepEqual(
      markdownPreambleProblems("ko/index.md", english, hint),
      [],
    );
  });

  test("rejects one English section inside a translated bundle", () => {
    const english = renderHint(englishHintTemplate, "ko");
    assert.notDeepEqual(
      markdownPreambleProblems(
        "ko/llms-full.txt",
        section(`> ${hint}\n\n# A`) + section(`> ${english}\n\n# B`),
        hint,
      ),
      [],
    );
  });

  test("rejects a bundle without sections", () => {
    assert.notDeepEqual(
      markdownPreambleProblems("ko/llms-full.txt", "# Delino\n", hint),
      [],
    );
  });

  test("rejects a translated hint with a wrong URL language", () => {
    const wrong = renderHint(koreanHintTemplate, "en");
    assert.notDeepEqual(
      markdownPreambleProblems("ko/index.md", `> ${wrong}\n\n# T\n`, hint),
      [],
    );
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

  test("accepts the pair with a paragraph from an LF or CRLF source", () => {
    const lines = ["# Introduction", "", enParagraph, "", "Second.", ""];
    for (const newline of ["\n", "\r\n"]) {
      const paragraph = introductionParagraph(lines.join(newline), "en");
      assert.equal(paragraph, enParagraph);
      assert.deepEqual(
        bundleContentProblems(valid.llmsTxt, valid.llmsFull, {
          ...input,
          paragraph,
        }),
        [],
      );
      assert.notDeepEqual(
        bundleContentProblems(valid.llmsTxt, section(enUrl, ""), {
          ...input,
          paragraph,
        }),
        [],
      );
    }
  });

  test("rejects a source without a body paragraph", () => {
    for (const newline of ["\n", "\r\n"]) {
      assert.throws(
        () =>
          introductionParagraph(["# Introduction", "", ""].join(newline), "en"),
        { message: "en introduction page must have a paragraph" },
      );
    }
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

describe("home sibling link problems", () => {
  const enHome = `${siteOrigin}/index.md`;
  const koHome = `${siteOrigin}/ko/index.md`;
  const enLink = "[delino.io](https://delino.io)";
  const koLink = "[delino.io](https://delino.io/ko/)";
  const guideUrl = `${siteOrigin}/ko/guide/introduction.md`;
  const section = (url: string, body: string) =>
    `---\nurl: ${url}\n---\n\n# Title\n\n${body}\n\n`;
  const heroLine = (link: string) => `Delino | ${link}`;

  test("accepts the expected link in the home section", () => {
    const bundle =
      section(enHome, heroLine(enLink)) + section(koHome, heroLine(koLink));
    assert.deepEqual(homeSiblingLinkProblems(bundle, enHome, enLink), []);
    assert.deepEqual(homeSiblingLinkProblems(bundle, koHome, koLink), []);
  });

  test("rejects an unprefixed link in the Korean home section when another section has the Korean link", () => {
    const bundle =
      section(koHome, heroLine(enLink)) + section(guideUrl, heroLine(koLink));
    assert.notDeepEqual(homeSiblingLinkProblems(bundle, koHome, koLink), []);
  });

  test("rejects a bundle without the home section", () => {
    const bundle = section(guideUrl, heroLine(koLink));
    assert.notDeepEqual(homeSiblingLinkProblems(bundle, koHome, koLink), []);
  });
});
