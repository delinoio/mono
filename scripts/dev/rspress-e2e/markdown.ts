// SPDX-License-Identifier: Apache-2.0

/** Returns the URL path of a page route such as `ko/guide/introduction`. */
export function routeUrlPath(route: string) {
  if (route === "index") return "/";
  if (route.endsWith("/index")) return `/${route.slice(0, -"index".length)}`;
  return `/${route}`;
}

/** Returns the hreflang alternates of a page as `[hreflang, href]` pairs. */
export function languageAlternates(html: string) {
  return [
    ...html.matchAll(
      /<link\b(?=[^>]*\srel="alternate")(?=[^>]*\shreflang="([^"]*)")(?=[^>]*\shref="([^"]*)")[^>]*>/g,
    ),
  ].map((match) => [match[1], match[2]]);
}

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
