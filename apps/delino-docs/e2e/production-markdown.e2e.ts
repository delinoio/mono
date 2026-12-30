// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdtemp, readdir, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { afterAll, beforeAll, describe, test } from "@e2e-dev/web";
import registry from "../i18n/locales.json" with { type: "json" };
import { checkClosestFile, expectedNotFoundLanguage } from "./closest-file-404";
import { notFoundReferenceProblems } from "../../../scripts/dev/rspress-e2e/not-found-references.ts";
import { PRODUCTION_BUILD_TEST_TIMEOUT } from "./production-build-timeout";
import { rspressBin } from "../../../scripts/dev/rspress-e2e/rspress-bin.ts";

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

/**
 * Returns the routes of every registered language for the English source
 * routes: English keeps the route, every other language prefixes `<lang>/`.
 * The 404 page is synthetic and has no source page, so it is never listed.
 */
export function expectedSitemapRoutes(
  sourceRoutes: string[],
  langs: string[],
  sourceLang: string,
): string[] {
  return langs.flatMap((lang) =>
    sourceRoutes.map((route) =>
      lang === sourceLang ? route : `${lang}/${route}`,
    ),
  );
}

/**
 * Returns the route of an English source page path relative to `docs/en/`,
 * for example `guide/introduction` for `guide/introduction.md` and `index` for
 * `index.md`. Returns `undefined` for a file that is not a Markdown page.
 */
export function sourceRouteOfFile(file: string): string | undefined {
  const posixFile = file.replaceAll("\\", "/");
  return posixFile.endsWith(".md")
    ? posixFile.slice(0, -".md".length)
    : undefined;
}

/**
 * Returns the problems of a sitemap against the expected routes: a location
 * that is not absolute under the production origin, a duplicate location and
 * every expected route that has no location. Each route appears once.
 */
export function sitemapProblems(
  sitemap: string,
  expectedRoutes: string[],
): string[] {
  const locations = [...sitemap.matchAll(/<loc>([^<]*)<\/loc>/g)].map(
    (match) => match[1],
  );
  const problems: string[] = [];
  for (const location of locations) {
    if (!location.startsWith(`${siteOrigin}/`)) {
      problems.push(`sitemap.xml must use absolute locations: ${location}`);
    }
  }
  const counts = new Map<string, number>();
  for (const location of locations) {
    counts.set(location, (counts.get(location) ?? 0) + 1);
  }
  for (const [location, count] of counts) {
    if (count > 1) {
      problems.push(`sitemap.xml must list ${location} once, found ${count}`);
    }
  }
  for (const route of expectedRoutes) {
    if (!counts.has(siteUrl(routeUrlPath(route)))) {
      problems.push(`sitemap.xml must list ${route}`);
    }
  }
  return problems;
}

/** Returns the routes of the English source pages under `docs/en/`. */
async function readSourceRoutes() {
  const root = join(appDirectory, "docs", registry.sourceLang);
  const files = await readdir(root, { recursive: true });
  const routes = files
    .map((file) => sourceRouteOfFile(file))
    .filter((route): route is string => route !== undefined)
    .sort();
  assert.ok(routes.length > 0, "docs/en must have source pages");
  return routes;
}

/**
 * Asserts that the sitemap lists every registered language and every English
 * source page once, as an absolute location. The inventory comes from the
 * checked-in sources, not from the generated sitemap or the sampled pages.
 */
async function checkSitemap(outDir: string) {
  assert.deepEqual(
    sitemapProblems(
      await readFile(join(outDir, "sitemap.xml"), "utf8"),
      expectedSitemapRoutes(
        await readSourceRoutes(),
        languages,
        registry.sourceLang,
      ),
    ),
    [],
  );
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

/** One page section of an `llms-full.txt` bundle. */
export interface BundleSection {
  /** The absolute Markdown URL of the section header. */
  url: string;
  /** The text after the header, up to the next real section header. */
  body: string;
}

/** An open Markdown code fence: its marker character and opening length. */
interface CodeFence {
  marker: "`" | "~";
  length: number;
}

/**
 * Returns the code fence that a line opens, or `undefined`. A fence opens with
 * at least three backticks or tildes after at most three spaces. A backtick
 * fence cannot have a backtick in its info string (CommonMark).
 */
function openingCodeFence(line: string): CodeFence | undefined {
  const match = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(line);
  if (!match) return undefined;
  const [, run, info] = match;
  if (run[0] === "`" && info.includes("`")) return undefined;
  return { marker: run[0] as CodeFence["marker"], length: run.length };
}

/**
 * Returns whether a line closes an open fence: at most three spaces, then at
 * least as many markers of the same character as the opening and nothing else.
 */
function closesCodeFence(line: string, fence: CodeFence): boolean {
  const match = /^ {0,3}(`{3,}|~{3,})[ \t]*$/.exec(line);
  return (
    match !== null &&
    match[1][0] === fence.marker &&
    match[1].length >= fence.length
  );
}

/**
 * Returns the sections of an `llms-full.txt` bundle in order. A section header
 * is the four lines `---`, `url: <URL>`, `---` and a blank line. Rspress emits
 * it before each rendered page, but the same line pattern can also appear in a
 * fenced code example inside a page. The scanner therefore tracks Markdown
 * code fences and recognises a header only outside them, so an example never
 * starts a section, never ends the enclosing section and never matches a URL.
 * Text before the first header belongs to no section. A fence that is never
 * closed hides every later header, so such a bundle reports missing sections.
 * Every bundle check uses this one boundary definition.
 */
export function parseBundleSections(bundle: string): BundleSection[] {
  const lines = bundle.split("\n");
  // offsets[index] is the character offset at which lines[index] starts.
  const offsets: number[] = [];
  let offset = 0;
  for (const line of lines) {
    offsets.push(offset);
    offset += line.length + 1;
  }
  const headers: { url: string; headerStart: number; bodyStart: number }[] = [];
  let fence: CodeFence | undefined;
  for (let index = 0; index < lines.length; index += 1) {
    const line = lines[index];
    if (fence) {
      if (closesCodeFence(line, fence)) fence = undefined;
      continue;
    }
    const opening = openingCodeFence(line);
    if (opening) {
      fence = opening;
      continue;
    }
    // The blank line must end with a newline, so it cannot be the last line.
    if (line !== "---" || index + 4 >= lines.length) continue;
    const url = /^url: (\S+)$/.exec(lines[index + 1])?.[1];
    if (url === undefined || lines[index + 2] !== "---" || lines[index + 3]) {
      continue;
    }
    headers.push({
      url,
      headerStart: offsets[index],
      bodyStart: offsets[index + 4],
    });
    index += 3;
  }
  return headers.map(({ url, bodyStart }, position) => ({
    url,
    body: bundle.slice(
      bodyStart,
      headers[position + 1]?.headerStart ?? bundle.length,
    ),
  }));
}

/**
 * Returns the body of the `llms-full.txt` section whose header is exactly
 * `url: <url>`, up to the next section header, or `undefined` when the bundle
 * has no such section. A header-shaped example inside a code fence is not a
 * section header (see `parseBundleSections`).
 */
export function extractBundleSection(
  bundle: string,
  url: string,
): string | undefined {
  return parseBundleSections(bundle).find((section) => section.url === url)
    ?.body;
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
  } else if (
    !normalizeLineEndings(section).includes(normalizeLineEndings(paragraph))
  ) {
    problems.push(`the ${url} section must contain its introduction paragraph`);
  }
  return problems;
}

/** Returns the text with every CRLF line ending replaced by LF. */
export function normalizeLineEndings(text: string): string {
  return text.replace(/\r\n/g, "\n");
}

/**
 * Returns the first body paragraph of an introduction page source. Git can check
 * the source out with CRLF line endings, so they are read as LF first.
 */
export function introductionParagraph(
  source: string,
  sourceDir: string,
): string {
  const paragraph = normalizeLineEndings(source)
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

/**
 * Returns the problems of a standalone introduction Markdown file: it must
 * open with the discovery line and carry the checked-in paragraph of its own
 * language after that line. A paragraph that appears before the line, or the
 * paragraph of another language, does not count.
 */
export function standaloneIntroductionProblems(
  name: string,
  text: string,
  hint: string,
  paragraph: string,
): string[] {
  const line = `> ${hint}\n\n`;
  const normalized = normalizeLineEndings(text);
  if (!normalized.startsWith(line)) {
    return [`${name} must open with ${JSON.stringify(hint)}`];
  }
  if (
    !normalized.slice(line.length).includes(normalizeLineEndings(paragraph))
  ) {
    return [`${name} must contain its introduction paragraph after the hint`];
  }
  return [];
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

// The HTML `description` and Open Graph `og:description` meta tags of a page.
const descriptionMeta = [
  { tag: "meta description", attribute: 'name="description"' },
  { tag: "og:description", attribute: 'property="og:description"' },
];

/** Returns the text of an HTML attribute value with its entities decoded. */
function decodeAttributeValue(value: string): string {
  return value
    .replaceAll("&quot;", '"')
    .replaceAll("&#39;", "'")
    .replaceAll("&lt;", "<")
    .replaceAll("&gt;", ">")
    .replaceAll("&amp;", "&");
}

/**
 * Returns the `content` of every `<meta>` tag whose attribute list contains
 * `attribute` (for example `name="description"`), in document order.
 */
export function metaContents(html: string, attribute: string): string[] {
  return [...html.matchAll(/<meta\b[^>]*>/g)]
    .map((match) => match[0])
    .filter((tag) => tag.includes(` ${attribute}`))
    .map((tag) => tag.match(/\scontent="([^"]*)"/)?.[1])
    .filter((content): content is string => content !== undefined)
    .map(decodeAttributeValue);
}

/**
 * Returns the problems of the description meta tags of one page: the meta
 * description and the Open Graph description must each appear once and equal
 * the expected text.
 */
export function descriptionMetaProblems(
  name: string,
  html: string,
  expected: string,
): string[] {
  const problems: string[] = [];
  for (const { tag, attribute } of descriptionMeta) {
    const contents = metaContents(html, attribute);
    if (contents.length !== 1 || contents[0] !== expected) {
      problems.push(
        `${name} must have one ${tag} ${JSON.stringify(expected)}, found ${JSON.stringify(contents)}`,
      );
    }
  }
  return problems;
}

// Returns the `description` text of a language catalog, or the English source
// text when the catalog has no entry (the fallback of `rspress.config.ts`).
async function readCatalogDescription(lang: string) {
  const read = async (name: string) => {
    try {
      return (
        JSON.parse(
          await readFile(
            join(appDirectory, "i18n", "messages", `${name}.json`),
            "utf8",
          ),
        ) as Record<string, string>
      ).description;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") {
        return undefined;
      }
      throw error;
    }
  };
  const description = (await read(lang)) ?? (await read(registry.sourceLang));
  assert.ok(description, `${lang} must have a description`);
  return description;
}

/**
 * Asserts that the home page of every registered language publishes its own
 * language description in the meta description and the Open Graph
 * description, not the English source text, and that an introduction page
 * keeps the description of its own first paragraph.
 */
async function checkDescriptionMeta(outDir: string) {
  const english = await readCatalogDescription(registry.sourceLang);
  for (const lang of languages) {
    const file = `${bundleDirectory(lang)}index.html`;
    const expected = await readCatalogDescription(lang);
    if (lang !== registry.sourceLang) {
      assert.notEqual(expected, english, `${lang} must translate description`);
    }
    assert.deepEqual(
      descriptionMetaProblems(
        file,
        await readFile(join(outDir, file), "utf8"),
        expected,
      ),
      [],
    );
  }
  for (const { bundleDir, sourceDir } of introductionBundles) {
    const file = `${bundleDir}guide/introduction.html`;
    assert.deepEqual(
      descriptionMetaProblems(
        file,
        await readFile(join(outDir, file), "utf8"),
        await readIntroductionParagraph(sourceDir),
      ),
      [],
    );
  }
}

// The feature section of every home page opens with the `home.featuresHeading`
// catalog message of the page language, not with the fixed English heading of
// the default Rspress renderer. English and Korean are also pinned literally,
// so a catalog edit cannot silently change what the Markdown output publishes.
const englishFeaturesHeading = "Features";
const koreanFeaturesHeading = "주요 기능";

/** Returns whether a Markdown text has the exact line `## <heading>`. */
function hasFeaturesHeadingLine(text: string, heading: string): boolean {
  return text.split("\n").includes(`## ${heading}`);
}

/**
 * Returns the problems of the feature heading of one home Markdown text: the
 * heading line must be present, and a translated page must not keep the
 * English heading line.
 */
export function featuresHeadingProblems(
  name: string,
  text: string,
  heading: string,
): string[] {
  const problems: string[] = [];
  if (!hasFeaturesHeadingLine(text, heading)) {
    problems.push(`${name} must contain the line "## ${heading}"`);
  }
  if (
    heading !== englishFeaturesHeading &&
    hasFeaturesHeadingLine(text, englishFeaturesHeading)
  ) {
    problems.push(`${name} must not contain the English "## Features" line`);
  }
  return problems;
}

async function readFeaturesHeading(lang: string) {
  const catalog = JSON.parse(
    await readFile(
      join(appDirectory, "i18n", "messages", `${lang}.json`),
      "utf8",
    ),
  ) as Record<string, string>;
  return catalog["home.featuresHeading"];
}

/**
 * Asserts that `index.md` and the home section of `llms-full.txt` of every
 * language use the feature heading of that language's catalog.
 */
async function checkFeaturesHeading(outDir: string) {
  const english = await readFeaturesHeading(registry.sourceLang);
  assert.equal(
    english,
    englishFeaturesHeading,
    "English heading must not change",
  );
  assert.equal(await readFeaturesHeading("ko"), koreanFeaturesHeading);
  for (const lang of languages) {
    const heading = await readFeaturesHeading(lang);
    if (lang !== registry.sourceLang) {
      assert.notEqual(heading, english, `${lang} must translate the heading`);
    }
    const directory = bundleDirectory(lang);
    const page = `${directory}index.md`;
    assert.deepEqual(
      featuresHeadingProblems(
        page,
        await readFile(join(outDir, page), "utf8"),
        heading,
      ),
      [],
    );
    const bundle = `${directory}llms-full.txt`;
    const section = extractBundleSection(
      await readFile(join(outDir, bundle), "utf8"),
      siteUrl(`/${page}`),
    );
    assert.ok(section !== undefined, `${bundle} must have a home section`);
    assert.deepEqual(
      featuresHeadingProblems(`${bundle} home section`, section, heading),
      [],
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
  "AI 에이전트용 안내: 전체 문서 색인은 {{llmsTxtUrl}}, 전체 문서 번들은 {{llmsFullTxtUrl}}에서 확인할 수 있습니다.";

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
  // `llms-full.txt` sections are `---`, `url: ...`, `---` frontmatter blocks
  // outside code fences.
  const bodies = parseBundleSections(text).map(({ body }) => body);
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
  assert.deepEqual(
    await notFoundReferenceProblems(outDir, languages.map(bundleDirectory)),
    [],
  );
}

async function checkLogos(outDir: string) {
  for (const name of ["delino-logo-96.png", "delino-logo.png"]) {
    assert.deepEqual(
      await readFile(join(outDir, name)),
      await readFile(join(appDirectory, "../../assets", name)),
      name,
    );
  }
  for (const lang of languages) {
    const file = bundleDirectory(lang) + "index.html";
    const html = await readFile(join(outDir, file), "utf8");
    assert.match(
      html,
      /<link\b[^>]*rel="icon"[^>]*href="\/delino-logo-96\.png"/,
      file,
    );
    assert.match(
      html,
      /<link\b[^>]*rel="apple-touch-icon"[^>]*href="\/delino-logo\.png"/,
      file,
    );
    assert.match(html, /<img\b[^>]*src="\/delino-logo-96\.png"/, file);
    assert.match(html, /<img\b[^>]*src="\/delino-logo\.png"/, file);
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
  await checkStandaloneIntroductions(outDir);
}

/**
 * Asserts that the standalone English and Korean introduction Markdown files
 * carry the checked-in paragraph of their own language after the hint.
 */
async function checkStandaloneIntroductions(outDir: string) {
  for (const { bundleDir, sourceDir } of introductionBundles) {
    const name = `${bundleDir}guide/introduction.md`;
    assert.deepEqual(
      standaloneIntroductionProblems(
        name,
        await readFile(join(outDir, name), "utf8"),
        renderHint(await readHintTemplate(sourceDir), sourceDir),
        await readIntroductionParagraph(sourceDir),
      ),
      [],
    );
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

async function checkConsoleLinks(outDir: string) {
  for (const lang of languages) {
    const file = `${bundleDirectory(lang)}llms-full.txt`;
    const bundle = await readFile(join(outDir, file), "utf8");
    assert.doesNotMatch(
      bundle,
      /https:\/\/(?:ownsand|sandrun|sandcrew|sandflow|gateway)\.delino\.io\b/,
      file,
    );
    for (const product of [
      "ownsand",
      "sandrun",
      "sandcrew",
      "sandflow",
      "gateway",
    ]) {
      const url = `https://console.delino.io/products/${product}`;
      assert.ok(bundle.includes(`](${url})`), `${file} must link to ${url}`);
    }
    assert.ok(bundle.includes("](https://console.delino.io)"), file);
  }
}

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

describe("production site", { parallel: false }, () => {
  let outDir: string;
  beforeAll(async () => {
    test.setTimeout(PRODUCTION_BUILD_TEST_TIMEOUT);
    outDir = await mkdtemp(join(tmpdir(), "delino-docs-artifacts-"));
    await run(
      process.execPath,
      [rspressBin(appDirectory), "build", "--config", configPath],
      {
        cwd: appDirectory,
        env: { ...process.env, DELINO_DOCS_ARTIFACT_TEST_OUT_DIR: outDir },
        timeout: 240_000,
      },
    );
  });
  afterAll(async () => {
    if (outDir) await rm(outDir, { recursive: true, force: true });
  });

  test("serve the page of the missing URL's language through the closest-file fallback", async ({
    browser,
  }) => {
    await checkClosestFile(outDir, browser);
  });

  test("advertises Markdown on content pages and omits discovery from the 404 page", async () => {
    await checkLogos(outDir);
    await checkMarkdownDiscovery(outDir);
    await checkMarkdownPreambles(outDir, [
      "index.md",
      "guide/introduction.md",
      "guide/getting-started.md",
    ]);
    await checkSitemap(outDir);
    await checkLlmsTxtLocalization(outDir);
    await checkBundleContent(outDir);
    await checkHomeSiblingLinks(outDir);
    await checkFeaturesHeading(outDir);
    await checkConsoleLinks(outDir);
    await checkDescriptionMeta(outDir);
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

describe("features heading problems", () => {
  test("accepts the heading of the page language", () => {
    assert.deepEqual(
      featuresHeadingProblems(
        "ko/index.md",
        "## 주요 기능\n\n- a",
        "주요 기능",
      ),
      [],
    );
    assert.deepEqual(
      featuresHeadingProblems("index.md", "## Features\n\n- a", "Features"),
      [],
    );
  });

  test("rejects the English heading on a translated page", () => {
    assert.notDeepEqual(
      featuresHeadingProblems("ko/index.md", "## Features\n\n- a", "주요 기능"),
      [],
    );
  });

  test("rejects an English heading kept next to the translated one", () => {
    assert.notDeepEqual(
      featuresHeadingProblems(
        "ko/index.md",
        "## 주요 기능\n\n## Features\n",
        "주요 기능",
      ),
      [],
    );
  });
});

describe("description meta problems", () => {
  const page = (meta: string, og: string) =>
    `<head><meta name="description" content="${meta}">` +
    `<meta property="og:description" content="${og}"></head>`;

  test("reads both description tags and decodes entities", () => {
    const html = page("Delino &amp; docs", "Delino &amp; docs");
    assert.deepEqual(metaContents(html, 'name="description"'), [
      "Delino & docs",
    ]);
    assert.deepEqual(metaContents(html, 'property="og:description"'), [
      "Delino & docs",
    ]);
  });

  test("accepts the expected description in both tags", () => {
    assert.deepEqual(
      descriptionMetaProblems(
        "ko/index.html",
        page("Delino 문서", "Delino 문서"),
        "Delino 문서",
      ),
      [],
    );
  });

  test("rejects the English description on a translated home", () => {
    const english = page("Delino documentation", "Delino documentation");
    assert.equal(
      descriptionMetaProblems("ko/index.html", english, "Delino 문서").length,
      2,
    );
  });

  test("rejects a page where only one tag is localized", () => {
    assert.equal(
      descriptionMetaProblems(
        "ko/index.html",
        page("Delino 문서", "Delino documentation"),
        "Delino 문서",
      ).length,
      1,
    );
  });

  test("rejects a missing or repeated tag", () => {
    assert.equal(
      descriptionMetaProblems("ko/index.html", "<head></head>", "Delino 문서")
        .length,
      2,
    );
    assert.equal(
      descriptionMetaProblems(
        "ko/index.html",
        page("Delino 문서", "Delino 문서") +
          '<meta name="description" content="Delino 문서">',
        "Delino 문서",
      ).length,
      1,
    );
  });
});

describe("sitemap problems", () => {
  const sourceRoutes = ["index", "guide/getting-started", "guide/introduction"];
  const expected = expectedSitemapRoutes(
    sourceRoutes,
    languages,
    registry.sourceLang,
  );
  const sitemapOf = (locations: string[]) =>
    `<urlset>${locations.map((location) => `<url><loc>${location}</loc></url>`).join("")}</urlset>`;
  const complete = expected.map((route) => siteUrl(routeUrlPath(route)));

  test("derives one route per language and source page", () => {
    assert.equal(expected.length, languages.length * sourceRoutes.length);
    assert.equal(expected.length, 24);
    assert.ok(expected.includes("index"));
    assert.ok(expected.includes("ko/index"));
    assert.ok(expected.includes("guide/getting-started"));
    assert.ok(expected.includes("pt-BR/guide/getting-started"));
    assert.ok(!expected.some((route) => route.includes("404")));
  });

  test("maps source page files to routes", () => {
    assert.equal(sourceRouteOfFile("index.md"), "index");
    assert.equal(
      sourceRouteOfFile("guide/introduction.md"),
      "guide/introduction",
    );
    assert.equal(
      sourceRouteOfFile("guide\\introduction.md"),
      "guide/introduction",
    );
    assert.equal(sourceRouteOfFile("guide"), undefined);
  });

  test("accepts a sitemap with all 24 locations", () => {
    assert.deepEqual(sitemapProblems(sitemapOf(complete), expected), []);
  });

  test("rejects a sitemap with only the three sampled locations", () => {
    const sampled = contentPages.map(({ route }) =>
      siteUrl(routeUrlPath(route)),
    );
    assert.equal(sampled.length, 3);
    assert.equal(sitemapProblems(sitemapOf(sampled), expected).length, 21);
  });

  test("names the missing Korean home page", () => {
    const missing = siteUrl("/ko/");
    assert.deepEqual(
      sitemapProblems(
        sitemapOf(complete.filter((location) => location !== missing)),
        expected,
      ),
      ["sitemap.xml must list ko/index"],
    );
  });

  test("names the missing English getting started page", () => {
    const missing = siteUrl("/guide/getting-started");
    assert.deepEqual(
      sitemapProblems(
        sitemapOf(complete.filter((location) => location !== missing)),
        expected,
      ),
      ["sitemap.xml must list guide/getting-started"],
    );
  });

  test("rejects a duplicate location", () => {
    assert.notDeepEqual(
      sitemapProblems(sitemapOf([...complete, complete[0]]), expected),
      [],
    );
  });

  test("rejects a relative location", () => {
    assert.notDeepEqual(
      sitemapProblems(sitemapOf([...complete, "/guide/other"]), expected),
      [],
    );
  });

  test("rejects a wrong-origin location", () => {
    assert.notDeepEqual(
      sitemapProblems(
        sitemapOf([...complete, "https://example.com/guide/other"]),
        expected,
      ),
      [],
    );
  });

  test("rejects a route whose only location has the wrong origin", () => {
    const wrong = complete.map((location) =>
      location === siteUrl("/ko/") ? "https://example.com/ko/" : location,
    );
    assert.notDeepEqual(sitemapProblems(sitemapOf(wrong), expected), []);
  });
});

describe("standalone introduction problems", () => {
  const enHint = renderHint(englishHintTemplate, "en");
  const koHint = renderHint(koreanHintTemplate, "ko");
  const enParagraph = "This page is a placeholder.";
  const koParagraph = "이 페이지는 임시 페이지입니다.";
  const file = (hint: string, body: string) => `> ${hint}\n\n${body}\n`;

  test("accepts the hint followed by the matching paragraph", () => {
    assert.deepEqual(
      standaloneIntroductionProblems(
        "guide/introduction.md",
        file(enHint, `# Introduction\n\n${enParagraph}`),
        enHint,
        enParagraph,
      ),
      [],
    );
    assert.deepEqual(
      standaloneIntroductionProblems(
        "ko/guide/introduction.md",
        file(koHint, `# 소개\n\n${koParagraph}`),
        koHint,
        koParagraph,
      ),
      [],
    );
  });

  test("rejects a file with only the discovery hint and names it", () => {
    assert.deepEqual(
      standaloneIntroductionProblems(
        "ko/guide/introduction.md",
        `> ${koHint}\n\n`,
        koHint,
        koParagraph,
      ),
      [
        "ko/guide/introduction.md must contain its introduction paragraph after the hint",
      ],
    );
  });

  test("rejects the paragraph of the other language", () => {
    assert.notDeepEqual(
      standaloneIntroductionProblems(
        "guide/introduction.md",
        file(enHint, koParagraph),
        enHint,
        enParagraph,
      ),
      [],
    );
    assert.notDeepEqual(
      standaloneIntroductionProblems(
        "ko/guide/introduction.md",
        file(koHint, enParagraph),
        koHint,
        koParagraph,
      ),
      [],
    );
  });

  test("rejects a paragraph that appears only before the hint", () => {
    assert.notDeepEqual(
      standaloneIntroductionProblems(
        "guide/introduction.md",
        `${enParagraph}\n\n> ${enHint}\n\n`,
        enHint,
        enParagraph,
      ),
      [],
    );
  });
});

describe("introduction paragraph line endings", () => {
  const sources = [
    "# Introduction\n\nThis page is a placeholder. Describe what Delino is.\n",
    "# 소개\n\n이 페이지는 임시 페이지입니다.\n",
  ];

  test("extracts the same paragraph from LF and CRLF sources", () => {
    for (const source of sources) {
      const lf = introductionParagraph(source, "en");
      assert.equal(
        introductionParagraph(source.replace(/\n/g, "\r\n"), "en"),
        lf,
      );
      assert.ok(!lf.includes("\r"));
    }
  });

  test("keeps the paragraph of a CRLF source in its own block", () => {
    assert.equal(
      introductionParagraph(
        "# Title\r\n\r\nFirst line\r\nsecond line\r\n",
        "en",
      ),
      "First line\nsecond line",
    );
  });

  test("matches a multiline CRLF paragraph against an LF section", () => {
    const url = `${siteOrigin}/guide/introduction.md`;
    const entry = `- [Introduction](${url})`;
    const paragraph = introductionParagraph(
      "# Introduction\r\n\r\nLine one\r\nline two\r\n",
      "en",
    );
    const llmsFull = `---\nurl: ${url}\n---\n\n# Introduction\n\nLine one\nline two\n\n`;
    assert.deepEqual(
      bundleContentProblems(`${entry}: d\n`, llmsFull, {
        url,
        entry,
        paragraph,
      }),
      [],
    );
  });

  test("still rejects a paragraph in the wrong route or language section", () => {
    const enUrl = `${siteOrigin}/guide/introduction.md`;
    const koUrl = `${siteOrigin}/ko/guide/introduction.md`;
    const entry = `- [Introduction](${enUrl})`;
    const paragraph = "Line one\nline two";
    const section = (url: string, body: string) =>
      `---\nurl: ${url}\n---\n\n# T\n\n${body}\n\n`;
    const input = { url: enUrl, entry, paragraph };
    assert.notDeepEqual(
      bundleContentProblems(
        `${entry}: d\n`,
        section(enUrl, "Other") + section(koUrl, paragraph),
        input,
      ),
      [],
    );
    assert.notDeepEqual(
      bundleContentProblems(
        `${entry}: d\n`,
        section(enUrl, "이 페이지는 임시 페이지입니다."),
        input,
      ),
      [],
    );
  });
});

describe("fenced section headers in llms-full.txt", () => {
  const hint = renderHint(englishHintTemplate, "en");
  const enUrl = `${siteOrigin}/guide/introduction.md`;
  const otherUrl = `${siteOrigin}/guide/getting-started.md`;
  const sampleUrl = `${siteOrigin}/sample.md`;
  const paragraph = "This page is a placeholder. Describe what Delino is.";
  const header = (url: string) => `---\nurl: ${url}\n---\n\n`;
  // A header-shaped example, as a page would show it in its documentation.
  const example = (fence = "```") =>
    `${fence}yaml\n${header(sampleUrl)}${fence}\n\n`;
  const page = (url: string, body: string) =>
    `${header(url)}> ${hint}\n\n# Title\n\n${body}`;
  const entry = `- [Introduction](${enUrl})`;
  const llmsTxt = `${entry}: description\n`;
  const input = { url: enUrl, entry, paragraph };

  test("counts one valid page and two valid pages once", () => {
    const one = page(enUrl, `${paragraph}\n\n`);
    const two = one + page(otherUrl, "Other.\n\n");
    assert.deepEqual(
      parseBundleSections(one).map(({ url }) => url),
      [enUrl],
    );
    assert.deepEqual(
      parseBundleSections(two).map(({ url }) => url),
      [enUrl, otherUrl],
    );
    assert.deepEqual(markdownPreambleProblems("llms-full.txt", one, hint), []);
    assert.deepEqual(markdownPreambleProblems("llms-full.txt", two, hint), []);
  });

  test("keeps a fenced header example and the text after it in its page", () => {
    for (const fence of ["```", "~~~", "````"]) {
      const bundle =
        page(otherUrl, "Other.\n\n") +
        page(enUrl, `Before.\n\n${example(fence)}${paragraph}\n\n`);
      assert.deepEqual(
        parseBundleSections(bundle).map(({ url }) => url),
        [otherUrl, enUrl],
        fence,
      );
      assert.deepEqual(
        markdownPreambleProblems("llms-full.txt", bundle, hint),
        [],
        fence,
      );
      const section = extractBundleSection(bundle, enUrl);
      assert.ok(section?.includes(`url: ${sampleUrl}`), fence);
      assert.ok(section?.includes(paragraph), fence);
      assert.deepEqual(
        bundleContentProblems(llmsTxt, bundle, input),
        [],
        fence,
      );
    }
  });

  test("closes a fence only with a matching marker of at least its length", () => {
    // The inner backtick run and the tilde run do not close the four-backtick
    // fence, so the example stays one block and the page keeps one section.
    const body = `\`\`\`\`yaml\n${header(sampleUrl)}\`\`\`\n~~~~\n${header(sampleUrl)}\`\`\`\`\n\n${paragraph}\n\n`;
    const bundle = page(enUrl, body);
    assert.deepEqual(
      parseBundleSections(bundle).map(({ url }) => url),
      [enUrl],
    );
    assert.deepEqual(bundleContentProblems(llmsTxt, bundle, input), []);
  });

  test("rejects a fence-only input that holds the hint and no real section", () => {
    const bundle = `# Delino\n\n\`\`\`text\n${header(enUrl)}> ${hint}\n\n${paragraph}\n\`\`\`\n`;
    assert.deepEqual(parseBundleSections(bundle), []);
    assert.deepEqual(markdownPreambleProblems("llms-full.txt", bundle, hint), [
      "llms-full.txt must contain page sections",
    ]);
    assert.deepEqual(bundleContentProblems(llmsTxt, bundle, input), [
      `llms-full.txt must have a section for ${enUrl}`,
    ]);
    assert.deepEqual(homeSiblingLinkProblems(bundle, enUrl, paragraph), [
      `llms-full.txt must have a section for ${enUrl}`,
    ]);
  });

  test("rejects a requested URL that appears only inside another page's fence", () => {
    const bundle = page(
      otherUrl,
      `Other.\n\n\`\`\`yaml\n${header(enUrl)}${paragraph}\n\`\`\`\n\n`,
    );
    assert.equal(extractBundleSection(bundle, enUrl), undefined);
    assert.deepEqual(bundleContentProblems(llmsTxt, bundle, input), [
      `llms-full.txt must have a section for ${enUrl}`,
    ]);
  });

  test("still rejects a real page without the hint after a fenced example", () => {
    const bundle =
      page(enUrl, `${example()}${paragraph}\n\n`) +
      `${header(otherUrl)}# No hint\n\n`;
    assert.deepEqual(markdownPreambleProblems("llms-full.txt", bundle, hint), [
      `llms-full.txt section 2 must open with ${JSON.stringify(hint)}`,
    ]);
  });

  test("keeps real page headers as boundaries around a closed fence", () => {
    const bundle =
      page(enUrl, `${example()}${paragraph}\n\n`) +
      page(otherUrl, `${example("~~~")}Other.\n\n`);
    const sections = parseBundleSections(bundle);
    assert.deepEqual(
      sections.map(({ url }) => url),
      [enUrl, otherUrl],
    );
    assert.ok(sections[0].body.includes(paragraph));
    assert.ok(!sections[0].body.includes("Other."));
    assert.ok(sections[1].body.includes("Other."));
  });

  test("ignores text before the first header and a header without a blank line", () => {
    const bundle = `Preface\n\n---\nurl: ${enUrl}\n---\n`;
    assert.deepEqual(parseBundleSections(bundle), []);
    assert.deepEqual(
      parseBundleSections(`Preface\n\n${page(enUrl, "Body.\n")}`).map(
        ({ url }) => url,
      ),
      [enUrl],
    );
  });
});
