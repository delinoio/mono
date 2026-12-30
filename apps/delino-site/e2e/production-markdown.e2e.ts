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
import { notFoundReferenceProblems } from "../../../scripts/dev/rspress-e2e/not-found-references.ts";
import { rspressBin } from "../../../scripts/dev/rspress-e2e/rspress-bin.ts";

// Production origin: Rspress derives every absolute URL from `siteOrigin`.
const siteOrigin = "https://delino.io";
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
 * Returns the absolute URL of the page with the language-independent route
 * `source` in `alternate`: English unprefixed, the others under `/<lang>/`.
 */
function alternateUrl(alternate: string, source: string) {
  return siteUrl(
    routeUrlPath(
      alternate === registry.sourceLang ? source : `${alternate}/${source}`,
    ),
  );
}

/** Returns the route of the home page of a registered language. */
function homeRoute(lang: string) {
  return lang === registry.sourceLang ? "index" : `${lang}/index`;
}

/**
 * Asserts that a page publishes one absolute alternate for every language,
 * itself included, with English unprefixed and the others under `/<lang>/`.
 */
function assertLanguageAlternates(html: string, route: string, lang: string) {
  const source = sourceRoute(route, lang);
  assert.deepEqual(
    languageAlternates(html),
    languages.map((alternate) => [alternate, alternateUrl(alternate, source)]),
    `${route}.html must publish one complete absolute hreflang set`,
  );
}

/**
 * Asserts that every sitemap location is absolute, lists each page once and
 * includes every expected URL.
 */
function checkSitemapLocations(sitemap: string, expected: string[]) {
  const locations = [...sitemap.matchAll(/<loc>([^<]*)<\/loc>/g)]
    .map((match) => match[1])
    .sort();
  assert.ok(
    locations.every((location) => location.startsWith(`${siteOrigin}/`)),
    "sitemap.xml must use absolute locations",
  );
  for (const url of expected) {
    assert.ok(locations.includes(url), `sitemap.xml must list ${url}`);
  }
  assert.equal(new Set(locations).size, locations.length);
}

const siteRoutes = ["index", "lino", "developers", "privacy", "about"] as const;

/** Returns the routes of all pages for a registered language. */
function localeRoutes(lang: string) {
  return siteRoutes.map((route) =>
    lang === registry.sourceLang ? route : `${lang}/${route}`,
  );
}

/**
 * Asserts that the sitemap lists every page of every registered language
 * at the URL that the page publishes as its own hreflang alternate.
 */
async function checkSitemap(outDir: string) {
  const sitemap = await readFile(join(outDir, "sitemap.xml"), "utf8");
  const expected: string[] = [];
  for (const lang of languages) {
    for (const route of localeRoutes(lang)) {
      const html = await readFile(join(outDir, `${route}.html`), "utf8");
      assertLanguageAlternates(html, route, lang);
      const own = languageAlternates(html).find(
        ([hreflang]) => hreflang === lang,
      );
      assert.equal(
        own?.[1],
        alternateUrl(lang, sourceRoute(route, lang)),
        `${route}.html must publish its own hreflang alternate`,
      );
      expected.push(own?.[1] ?? "");
    }
  }
  checkSitemapLocations(sitemap, expected);
}

const featuresHeadingKey = "home.featuresHeading";

async function readFeaturesHeading(lang: string) {
  const catalog = JSON.parse(
    await readFile(
      join(appDirectory, "i18n", "messages", `${lang}.json`),
      "utf8",
    ),
  ) as Record<string, string>;
  return catalog[featuresHeadingKey];
}

interface LocaleBundles {
  /** Route-relative Markdown file of the home page, such as `ko/index.md`. */
  pageMarkdownFile: string;
  llmsTxt: string;
  llmsFullTxt: string;
  pageMarkdown: string;
  featuresHeading: string;
  /** English heading that a translated page must not contain. */
  sourceFeaturesHeading: string;
}

// Rejects a bundle that only carries a title or a URL: the index must list the
// emitted Markdown file of the same locale and the full bundle must contain
// that file's content under its URL.
function checkLocaleBundles(bundles: LocaleBundles) {
  const {
    pageMarkdownFile,
    llmsTxt,
    llmsFullTxt,
    pageMarkdown,
    featuresHeading,
    sourceFeaturesHeading,
  } = bundles;
  const pageUrl = siteUrl(`/${pageMarkdownFile}`);

  const indexLinks = [...llmsTxt.matchAll(/^- \[[^\]]+\]\(([^)\s]+)\)/gm)].map(
    (match) => match[1],
  );
  assert.ok(
    indexLinks.includes(pageUrl),
    `llms.txt must list ${pageUrl}; found ${JSON.stringify(indexLinks)}`,
  );

  const body = pageMarkdown.trim();
  assert.ok(body, `${pageMarkdownFile} must contain content`);
  const section = extractBundleSection(llmsFullTxt, pageUrl);
  assert.ok(
    section !== undefined,
    `llms-full.txt must contain an entry for ${pageUrl}`,
  );
  assert.ok(
    section.trimStart().startsWith(body),
    `llms-full.txt must contain the content of ${pageUrl}`,
  );

  // The localized feature heading appears in the page and in the full bundle.
  assert.ok(featuresHeading, "the feature heading must be in the catalog");
  for (const [name, text] of [
    [pageMarkdownFile, pageMarkdown],
    ["llms-full.txt", llmsFullTxt],
  ]) {
    // Compare whole lines literally: a heading may contain regex punctuation
    // such as parentheses, which a pattern built from it would reinterpret.
    const lines = text.split(/\r?\n/);
    assert.ok(
      lines.includes(`## ${featuresHeading}`),
      `${name} must contain the line "## ${featuresHeading}"`,
    );
    if (featuresHeading !== sourceFeaturesHeading) {
      assert.ok(
        !lines.includes(`## ${sourceFeaturesHeading}`),
        `${name} must not keep the English feature heading`,
      );
    }
  }
}

// The hero of every translated home page keeps the sibling site URL
// unprefixed in its frontmatter. The Markdown output and the aggregate bundle
// of that language must link to the same-language sibling home page, and
// English must keep the unprefixed root.
const homeSiblingLinks = [
  { bundleDir: "", link: "](https://docs.delino.io)" },
  { bundleDir: "ko/", link: "](https://docs.delino.io/ko/)" },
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
  if (!section.includes(link)) {
    return [`the ${homeUrl} section must contain ${link}`];
  }
  return [];
}

async function checkHomeSiblingLinks(outDir: string) {
  for (const { bundleDir, link } of homeSiblingLinks) {
    const page = `${bundleDir}index.md`;
    assert.ok(
      (await readFile(join(outDir, page), "utf8")).includes(link),
      `${page} must contain ${link}`,
    );
    assert.deepEqual(
      homeSiblingLinkProblems(
        await readFile(join(outDir, `${bundleDir}llms-full.txt`), "utf8"),
        siteUrl(`/${page}`),
        link,
      ),
      [],
      `${bundleDir}llms-full.txt must contain ${link} in its home section`,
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

/** Returns the hero headline from the frontmatter of a home page source. */
async function readHeroHeadline(lang: string) {
  const page = await readFile(
    join(appDirectory, "docs", lang, "index.md"),
    "utf8",
  );
  const headline = page.match(/^hero:\n(?: {2}.*\n)*? {2}text: (.+)$/m)?.[1];
  assert.ok(headline, `docs/${lang}/index.md must set hero.text`);
  return headline.replace(/^(["'])(.*)\1$/, "$2");
}

/**
 * Asserts that the home page of every registered language has one `main`
 * landmark around the hero and the feature cards, one `h1` that is the
 * localized hero headline and feature card titles that stay `h2`.
 */
async function checkHomeOutline(outDir: string) {
  for (const lang of languages) {
    const file = `${homeRoute(lang)}.html`;
    const html = await readFile(join(outDir, file), "utf8");
    assert.equal(html.match(/<main\b|\srole="main"/g)?.length, 1, file);
    const main = html.match(/<main\b[^>]*>([\s\S]*)<\/main>/)?.[1] ?? "";
    assert.match(main, /\sclass="rp-home-hero[\s"]/, file);
    assert.match(main, /\sclass="rp-home-feature[\s"]/, file);
    const headings = [...html.matchAll(/<h1\b[^>]*>([\s\S]*?)<\/h1>/g)].map(
      (match) => match[1].replace(/<[^>]*>/g, ""),
    );
    assert.deepEqual(headings, [await readHeroHeadline(lang)], file);
    assert.match(main, /<h1\b/, `${file} must keep its h1 in main`);
    assert.equal(
      main.match(/<h2\b[^>]*\sclass="rp-home-feature__title"/g)?.length,
      8,
      `${file} must keep its feature card titles at level 2`,
    );
  }
}

async function checkLogos(outDir: string) {
  const headers = await readFile(join(outDir, "_headers"), "utf8");
  assert.match(headers, /^\/logo\.png\n\s+Content-Type: image\/png$/m);
  assert.match(headers, /^\/favicon\.ico\n\s+Content-Type: image\/x-icon$/m);
  const sourceLogo = await readFile(
    join(appDirectory, "../../assets/delino-logo-96.png"),
  );
  assert.deepEqual(
    await readFile(join(outDir, "logo.png")),
    sourceLogo,
    "logo.png",
  );
  const favicon = await readFile(join(outDir, "favicon.ico"));
  assert.equal(favicon.readUInt16LE(0), 0, "favicon.ico reserved header");
  assert.equal(favicon.readUInt16LE(2), 1, "favicon.ico image type");
  assert.equal(favicon.readUInt16LE(4), 1, "favicon.ico image count");
  assert.equal(favicon.readUInt8(6), 96, "favicon.ico width");
  assert.equal(favicon.readUInt8(7), 96, "favicon.ico height");
  assert.equal(favicon.readUInt16LE(10), 1, "favicon.ico color planes");
  assert.equal(favicon.readUInt16LE(12), 32, "favicon.ico color depth");
  assert.equal(
    favicon.readUInt32LE(14),
    sourceLogo.length,
    "favicon.ico image size",
  );
  assert.equal(favicon.readUInt32LE(18), 22, "favicon.ico image offset");
  assert.deepEqual(favicon.subarray(22), sourceLogo, "favicon.ico PNG image");

  for (const name of ["delino-logo-96.png", "delino-logo.png"]) {
    assert.deepEqual(
      await readFile(join(outDir, name)),
      await readFile(join(appDirectory, "../../assets", name)),
      name,
    );
  }
  for (const lang of languages) {
    const file = homeRoute(lang) + ".html";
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

  for (const { lang, bundleDir } of [
    { lang: "en", bundleDir: "" },
    { lang: "ko", bundleDir: "ko/" },
  ]) {
    const route = `${bundleDir}index`;
    const html = await readFile(join(outDir, `${route}.html`), "utf8");
    assert.match(html, new RegExp(`<html\\b[^>]*\\slang="${lang}"`));

    assertLanguageAlternates(html, route, lang);
    const alternates = (html.match(markdownAlternate) ?? []).map(
      (link) => link.match(/\shref="([^"]*)"/)?.[1],
    );
    const pageMarkdown = `${route}.md`;
    assert.deepEqual(alternates, [siteUrl(`/${pageMarkdown}`)]);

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
    const guide = `https://docs.delino.io${lang === "en" ? "" : `/${lang}`}/guide`;
    const markdown = await readFile(join(outDir, pageMarkdown), "utf8");
    for (const [title, destination] of [
      ["Delino Gateway", `${guide}/gateway`],
      ["OwnSand", `${guide}/ownsand`],
      ["SandRun", `${guide}/sandrun`],
      ["SandCrew", "https://console.delino.io/products/sandcrew"],
      ["SandFlow", "https://console.delino.io/products/sandflow"],
      [
        "DeliDev",
        "https://github.com/delinoio/mono/releases?q=delidev&expanded=true",
      ],
      ["Delino CLI", `${guide}/getting-started/downloads`],
      ["BYOA by Delino", `${guide}/byoa`],
    ]) {
      const link = `- [**${title}**](${destination}): `;
      assert.ok(
        markdown.includes(link),
        `${pageMarkdown} must link the ${title} card: ${link}`,
      );
    }
    const [llmsTxt, llmsFullTxt] = await Promise.all(
      bundleFiles.map((file) => readFile(join(outDir, file), "utf8")),
    );
    checkLocaleBundles({
      pageMarkdownFile: pageMarkdown,
      llmsTxt,
      llmsFullTxt,
      pageMarkdown: await readFile(join(outDir, pageMarkdown), "utf8"),
      featuresHeading: await readFeaturesHeading(lang),
      sourceFeaturesHeading: await readFeaturesHeading("en"),
    });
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

describe("production Markdown bundle checks", () => {
  const page = "# Delino\n\n## 주요 기능\n\n- **카드**: 설명\n";
  const complete: LocaleBundles = {
    pageMarkdownFile: "ko/index.md",
    llmsTxt:
      "# Delino\n\n> Delino\n\n- [Delino](https://delino.io/ko/index.md): Delino",
    llmsFullTxt: `---\nurl: https://delino.io/ko/index.md\n---\n\n${page}\n`,
    pageMarkdown: page,
    featuresHeading: "주요 기능",
    sourceFeaturesHeading: "Features",
  };

  test("accepts a complete locale bundle", () => {
    checkLocaleBundles(complete);
  });

  describe("feature headings with regular expression punctuation", () => {
    const localized = "주요 기능 (미리 보기)";
    const english = "Features (Preview)";
    const bundleFor = (heading: string, fullHeading = heading) => {
      const pageMarkdown = `# Delino\n\n## ${heading}\n\n- **카드**: 설명\n`;
      return {
        ...complete,
        pageMarkdown,
        llmsFullTxt: `---\nurl: ${siteUrl("/ko/index.md")}\n---\n\n${pageMarkdown.replace(
          `## ${heading}`,
          `## ${fullHeading}`,
        )}\n`,
        featuresHeading: localized,
        sourceFeaturesHeading: english,
      } satisfies LocaleBundles;
    };

    test("accepts the exact parenthesized localized heading", () => {
      checkLocaleBundles(bundleFor(localized));
    });

    test("rejects altered headings", () => {
      for (const altered of ["주요 기능 미리 보기", "주요 기능 (미리 보기"]) {
        assert.throws(
          () => checkLocaleBundles(bundleFor(altered)),
          assert.AssertionError,
          altered,
        );
      }
      // The regular expression form of the heading would also match this line.
      assert.throws(
        () => checkLocaleBundles(bundleFor(localized, "주요 기능 미리 보기")),
        assert.AssertionError,
      );
    });

    test("rejects a leaked English heading in the page or only in the full bundle", () => {
      // The localized heading has no punctuation, so only the comparison of
      // the English heading can reject the leak.
      const plain = {
        ...complete,
        sourceFeaturesHeading: english,
      } satisfies LocaleBundles;
      // Without the leak the same fixture is accepted, so the rejections below
      // come from the English heading and not from a malformed fixture.
      checkLocaleBundles(plain);
      assert.throws(
        () =>
          checkLocaleBundles({
            ...plain,
            pageMarkdown: `${page}\n## ${english}\n`,
            llmsFullTxt: `---\nurl: ${siteUrl("/ko/index.md")}\n---\n\n${page}\n## ${english}\n`,
          }),
        assert.AssertionError,
        "page",
      );
      assert.throws(
        () =>
          checkLocaleBundles({
            ...plain,
            llmsFullTxt: `${plain.llmsFullTxt}\n## ${english}\n`,
          }),
        assert.AssertionError,
        "llms-full.txt",
      );
    });
  });

  test("rejects malformed locale bundles", () => {
    const malformed: [string, Partial<LocaleBundles>][] = [
      ["title-only index", { llmsTxt: "# Delino\n\n> Delino" }],
      [
        "index entry for another locale",
        { llmsTxt: "- [Delino](https://delino.io/index.md): Delino" },
      ],
      [
        "URL-only full bundle",
        { llmsFullTxt: "---\nurl: https://delino.io/ko/index.md\n---\n" },
      ],
      [
        "full bundle without the page content",
        {
          llmsFullTxt:
            "---\nurl: https://delino.io/ko/index.md\n---\n\n# Other\n",
        },
      ],
      [
        "empty page Markdown",
        {
          pageMarkdown: "\n",
          llmsFullTxt: "---\nurl: https://delino.io/ko/index.md\n---\n\n",
        },
      ],
      [
        "untranslated feature heading",
        {
          pageMarkdown: page.replace("주요 기능", "Features"),
          llmsFullTxt: complete.llmsFullTxt.replace("주요 기능", "Features"),
        },
      ],
    ];
    for (const [name, override] of malformed) {
      assert.throws(
        () => checkLocaleBundles({ ...complete, ...override }),
        assert.AssertionError,
        name,
      );
    }
  });
});

describe("production sitemap checks", () => {
  const homeUrls = languages.map((lang) =>
    alternateUrl(lang, sourceRoute(homeRoute(lang), lang)),
  );
  const sitemapOf = (locations: string[]) =>
    `<?xml version="1.0" encoding="UTF-8"?>\n<urlset>${locations
      .map((location) => `<url><loc>${location}</loc></url>`)
      .join("")}</urlset>`;

  test("lists a home page for every registered language", () => {
    assert.equal(new Set(homeUrls).size, languages.length);
    checkSitemapLocations(sitemapOf(homeUrls), homeUrls);
  });

  test("rejects a sitemap without the home page of any one language", () => {
    for (const lang of languages) {
      const missing = alternateUrl(lang, sourceRoute(homeRoute(lang), lang));
      assert.throws(
        () =>
          checkSitemapLocations(
            sitemapOf(homeUrls.filter((url) => url !== missing)),
            homeUrls,
          ),
        assert.AssertionError,
        lang,
      );
    }
  });

  test("rejects relative and duplicate locations", () => {
    assert.throws(
      () =>
        checkSitemapLocations(sitemapOf([...homeUrls, "/guide/"]), homeUrls),
      assert.AssertionError,
    );
    assert.throws(
      () =>
        checkSitemapLocations(sitemapOf([...homeUrls, homeUrls[0]]), homeUrls),
      assert.AssertionError,
    );
  });
});

describe("production Markdown discovery", () => {
  test("advertises generated Markdown on the home page and omits it from the 404 page", async () => {
    // Use the production config with a separate output directory so this
    // check can run in parallel with the normal build.
    const outDir = await mkdtemp(join(tmpdir(), "delino-site-artifacts-"));
    try {
      await run(
        process.execPath,
        [rspressBin(appDirectory), "build", "--config", configPath],
        {
          cwd: appDirectory,
          env: { ...process.env, DELINO_SITE_ARTIFACT_TEST_OUT_DIR: outDir },
          timeout: 60_000,
        },
      );
      await checkLogos(outDir);
      await checkMarkdownDiscovery(outDir);
      await checkMarkdownPreambles(outDir, [
        "index.md",
        "lino.md",
        "developers.md",
        "privacy.md",
        "about.md",
      ]);
      await checkSitemap(outDir);
      await checkHomeSiblingLinks(outDir);
      await checkHomeOutline(outDir);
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
        "For AI agents: read https://delino.io/ko/index.md, or https://delino.io/ko/llms.txt and https://delino.io/ko/llms-full.txt.",
      ),
      expected,
    );
  });

  test("rejects a hint with an appended invalid segment", () => {
    assert.notDeepEqual(
      extractHintPaths(
        "For AI agents: read https://delino.io/ko/index.md/extra, https://delino.io/ko/llms.txt and https://delino.io/ko/llms-full.txt.",
      ),
      expected,
    );
  });
});

describe("home sibling link problems", () => {
  const enHome = siteUrl("/index.md");
  const koHome = siteUrl("/ko/index.md");
  const guideUrl = siteUrl("/ko/guide/index.md");
  const enLink = "](https://docs.delino.io)";
  const koLink = "](https://docs.delino.io/ko/)";
  const section = (url: string, body: string) =>
    `---\nurl: ${url}\n---\n\n# Title\n\n${body}\n\n`;
  const hero = (link: string) => `[Docs${link}`;

  test("accepts the expected link in the home section", () => {
    const bundle =
      section(enHome, hero(enLink)) + section(koHome, hero(koLink));
    assert.deepEqual(homeSiblingLinkProblems(bundle, enHome, enLink), []);
    assert.deepEqual(homeSiblingLinkProblems(bundle, koHome, koLink), []);
  });

  test("rejects an unprefixed link in the Korean home section when another section has the Korean link", () => {
    const bundle =
      section(koHome, hero(enLink)) + section(guideUrl, hero(koLink));
    assert.notDeepEqual(homeSiblingLinkProblems(bundle, koHome, koLink), []);
  });

  test("rejects a bundle without the home section", () => {
    const bundle = section(guideUrl, hero(koLink));
    assert.notDeepEqual(homeSiblingLinkProblems(bundle, koHome, koLink), []);
  });
});

describe("fenced section headers in llms-full.txt", () => {
  const hint = renderHint(englishHintTemplate, "en");
  const koHome = siteUrl("/ko/index.md");
  const otherUrl = siteUrl("/ko/guide/index.md");
  const sampleUrl = siteUrl("/sample.md");
  const content = "# Delino\n\n## 주요 기능\n\n- **카드**: 설명\n";
  const header = (url: string) => `---\nurl: ${url}\n---\n\n`;
  // A header-shaped example, as a page would show it in its documentation.
  const example = (fence = "```") =>
    `${fence}yaml\n${header(sampleUrl)}${fence}\n\n`;
  const page = (url: string, body: string) =>
    `${header(url)}> ${hint}\n\n${body}`;
  const bundlesFor = (llmsFullTxt: string, pageMarkdown = content) =>
    ({
      pageMarkdownFile: "ko/index.md",
      llmsTxt: `- [Delino](${koHome}): Delino`,
      llmsFullTxt,
      pageMarkdown,
      featuresHeading: "주요 기능",
      sourceFeaturesHeading: "Features",
    }) satisfies LocaleBundles;

  test("counts one valid page and two valid pages once", () => {
    const one = page(koHome, `${content}\n`);
    const two = one + page(otherUrl, "Other.\n\n");
    assert.deepEqual(
      parseBundleSections(one).map(({ url }) => url),
      [koHome],
    );
    assert.deepEqual(
      parseBundleSections(two).map(({ url }) => url),
      [koHome, otherUrl],
    );
    assert.deepEqual(markdownPreambleProblems("llms-full.txt", one, hint), []);
    assert.deepEqual(markdownPreambleProblems("llms-full.txt", two, hint), []);
  });

  test("keeps a fenced header example and the text after it in its page", () => {
    for (const fence of ["```", "~~~", "````"]) {
      const bundle =
        page(otherUrl, "Other.\n\n") +
        page(koHome, `Before.\n\n${example(fence)}${content}\n`);
      assert.deepEqual(
        parseBundleSections(bundle).map(({ url }) => url),
        [otherUrl, koHome],
        fence,
      );
      assert.deepEqual(
        markdownPreambleProblems("llms-full.txt", bundle, hint),
        [],
        fence,
      );
      const section = extractBundleSection(bundle, koHome);
      assert.ok(section?.includes(`url: ${sampleUrl}`), fence);
      assert.ok(section?.includes("## 주요 기능"), fence);
    }
  });

  test("finds the page content after a fenced example of its own header", () => {
    // The example comes first and names the requested URL, so a plain text
    // search would stop at the example and miss the real content.
    const bundle =
      page(otherUrl, `\`\`\`yaml\n${header(koHome)}\`\`\`\n\n`) +
      header(koHome) +
      content;
    checkLocaleBundles(bundlesFor(bundle));
  });

  test("closes a fence only with a matching marker of at least its length", () => {
    // The inner backtick run and the tilde run do not close the four-backtick
    // fence, so the example stays one block and the page keeps one section.
    const body = `\`\`\`\`yaml\n${header(sampleUrl)}\`\`\`\n~~~~\n${header(sampleUrl)}\`\`\`\`\n\n${content}\n`;
    const bundle = header(koHome) + body;
    assert.deepEqual(
      parseBundleSections(bundle).map(({ url }) => url),
      [koHome],
    );
    checkLocaleBundles(bundlesFor(bundle, body));
  });

  test("rejects a fence-only input that holds the hint and no real section", () => {
    const bundle = `# Delino\n\n\`\`\`text\n${header(koHome)}> ${hint}\n\n${content}\n\`\`\`\n`;
    assert.deepEqual(parseBundleSections(bundle), []);
    assert.deepEqual(markdownPreambleProblems("llms-full.txt", bundle, hint), [
      "llms-full.txt must contain page sections",
    ]);
    assert.equal(extractBundleSection(bundle, koHome), undefined);
    assert.deepEqual(
      homeSiblingLinkProblems(bundle, koHome, "](https://docs.delino.io/ko/)"),
      [`llms-full.txt must have a section for ${koHome}`],
    );
    assert.throws(
      () => checkLocaleBundles(bundlesFor(bundle)),
      assert.AssertionError,
    );
  });

  test("rejects a requested URL that appears only inside another page's fence", () => {
    const bundle = page(
      otherUrl,
      `Other.\n\n\`\`\`yaml\n${header(koHome)}${content}\n\`\`\`\n\n`,
    );
    assert.equal(extractBundleSection(bundle, koHome), undefined);
    assert.throws(
      () => checkLocaleBundles(bundlesFor(bundle)),
      assert.AssertionError,
    );
  });

  test("still rejects a real page without the hint after a fenced example", () => {
    const bundle =
      page(koHome, `${example()}${content}\n`) +
      `${header(otherUrl)}# No hint\n\n`;
    assert.deepEqual(markdownPreambleProblems("llms-full.txt", bundle, hint), [
      `llms-full.txt section 2 must open with ${JSON.stringify(hint)}`,
    ]);
  });

  test("keeps real page headers as boundaries around a closed fence", () => {
    const bundle =
      page(koHome, `${example()}${content}\n`) +
      page(otherUrl, `${example("~~~")}Other.\n\n`);
    const sections = parseBundleSections(bundle);
    assert.deepEqual(
      sections.map(({ url }) => url),
      [koHome, otherUrl],
    );
    assert.ok(sections[0].body.includes("## 주요 기능"));
    assert.ok(!sections[0].body.includes("Other."));
    assert.ok(sections[1].body.includes("Other."));
  });

  test("ignores text before the first header and a header without a blank line", () => {
    assert.deepEqual(
      parseBundleSections(`Preface\n\n---\nurl: ${koHome}\n---\n`),
      [],
    );
    assert.deepEqual(
      parseBundleSections(`Preface\n\n${page(koHome, "Body.\n")}`).map(
        ({ url }) => url,
      ),
      [koHome],
    );
  });
});
