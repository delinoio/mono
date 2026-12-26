// SPDX-License-Identifier: Apache-2.0
import { createHash, randomUUID } from "node:crypto";
import {
  lstat,
  mkdir,
  open,
  readFile,
  readdir,
  realpath,
  rename,
  rm,
  stat,
  writeFile,
} from "node:fs/promises";
import { dirname, isAbsolute, join, relative, sep } from "node:path";
import { isDeepStrictEqual } from "node:util";
import yaml from "js-yaml";
import {
  ANGLE_AUTOLINK,
  HTML_TAG,
  LINK_WHITESPACE,
  definitionPrefixAt,
  readReferenceDefinition,
  scanInlineLinkDestination,
  scanMarkdown,
} from "./markdown-code.mjs";

export { scanInlineLinkDestination };

const sha256 = (text) => createHash("sha256").update(text).digest("hex");
const normalizeLineEndings = (text) => text.replace(/\r\n/gu, "\n");

export const fingerprint = (text) =>
  sha256(
    normalizeLineEndings(text)
      .replace(/^(?:[ \t]*\n)+/u, "")
      .trimEnd(),
  );

function unitFingerprint({ text, markdown }) {
  return markdown ? fingerprint(text) : sha256(text);
}

export const json = async (path) => JSON.parse(await readFile(path, "utf8"));
export async function optionalJson(path, fallback = {}) {
  try {
    return await json(path);
  } catch (error) {
    if (error.code === "ENOENT") return fallback;
    throw error;
  }
}

// Reads an optional JSON file that must hold a plain object; absent files yield {}.
async function optionalMapping(path) {
  const value = await optionalJson(path);
  if (containerKind(value) !== "mapping")
    throw new Error(`${path}: expected a JSON object.`);
  return value;
}
function assertStateEntries(path, lang, entries) {
  if (containerKind(entries) !== "mapping")
    throw new Error(`${path}: state for ${lang} must be a JSON object.`);
  for (const [id, fingerprint] of Object.entries(entries)) {
    if (typeof fingerprint !== "string")
      throw new Error(
        `${path}: fingerprint for ${lang}/${id} must be a string.`,
      );
  }
}

const STATE_FILE = "i18n/state.json";
const STATE_DIRECTORY = "i18n/state";

/**
 * Reads the fingerprints of one app. An app keeps them in `i18n/state.json`,
 * or in one `i18n/state/<lang>.json` per language when that directory exists.
 * A large catalog needs the second layout, because one file for every language
 * would exceed the repository limit for files without Git LFS.
 */
async function loadState(root) {
  const file = join(root, STATE_FILE);
  const directory = join(root, STATE_DIRECTORY);
  const exists = (path) =>
    lstat(path).then(
      () => true,
      (error) => {
        if (error.code === "ENOENT") return false;
        throw error;
      },
    );
  if (!(await exists(directory))) {
    const state = await optionalMapping(file);
    for (const [lang, entries] of Object.entries(state))
      assertStateEntries(file, lang, entries);
    return { state, splitState: false };
  }
  if (await exists(file))
    throw new Error(
      `Keep the translation state in ${STATE_FILE} or in ${STATE_DIRECTORY}/, not in both.`,
    );
  const state = {};
  for (const name of await files(directory)) {
    // Skip what an interrupted write can leave beside the state files.
    if (name.endsWith(".tmp")) continue;
    const lang = /^([^/]+)\.json$/u.exec(name)?.[1];
    if (lang === undefined)
      throw new Error(`Unexpected file in ${STATE_DIRECTORY}/: ${name}`);
    const path = join(directory, name);
    const entries = await json(path);
    assertStateEntries(path, lang, entries);
    state[lang] = entries;
  }
  return { state, splitState: true };
}

/** Saves the fingerprints after a change to those of `lang`. */
async function saveState({ root, state, splitState }, lang) {
  if (splitState)
    await writeJson(join(root, STATE_DIRECTORY, `${lang}.json`), state[lang]);
  else await writeJson(join(root, STATE_FILE), state);
}
export async function writeJson(path, data) {
  await mkdir(dirname(path), { recursive: true });
  const contents = `${JSON.stringify(data, null, 2)}\n`;
  const previous = await stat(path).catch((error) => {
    if (error.code !== "ENOENT") throw error;
  });
  const temporary = `${path}.${randomUUID()}.tmp`;
  const file = await open(temporary, "wx", previous ? 0o600 : 0o666);
  try {
    try {
      await file.writeFile(contents);
      if (previous) await file.chmod(previous.mode & 0o777);
    } finally {
      await file.close();
    }
    await rename(temporary, path);
  } finally {
    await rm(temporary, { force: true });
  }
}

export async function files(directory) {
  try {
    // readdir follows a link at the directory itself, so check the requested
    // directory too. Its descendants are checked as entries below.
    if ((await lstat(directory)).isSymbolicLink())
      throw new Error("Translation inputs must not be symbolic links.");
    const entries = await readdir(directory, { withFileTypes: true });
    const nested = await Promise.all(
      entries.map(async (entry) => {
        if (entry.isSymbolicLink())
          throw new Error("Translation inputs must not be symbolic links.");
        return entry.isDirectory()
          ? (await files(join(directory, entry.name))).map(
              (path) => `${entry.name}/${path}`,
            )
          : [entry.name];
      }),
    );
    return nested.flat().sort();
  } catch (error) {
    if (error.code === "ENOENT") return [];
    throw error;
  }
}

// The block between the delimiters may be empty (`---\n---`). The empty
// alternative comes first so that it ends at the first closing delimiter
// instead of the lazy capture reaching a later `---` line.
const FRONTMATTER = /^---\r?\n(?:---|([\s\S]*?)\r?\n---)(?:\r?\n|$)/u;

function frontmatter(text) {
  const match = text.match(FRONTMATTER);
  return {
    data: match ? (yaml.load(match[1] ?? "") ?? null) : null,
    body: match ? text.slice(match[0].length) : text,
  };
}

// Normalizes a reference label the way the CommonMark renderer matches a use
// to a definition: runs of spaces, tabs and line endings collapse to one
// space, the ends are trimmed and the label is case-folded. Lowercasing and
// then uppercasing approximates Unicode case folding (`ß`, `ẞ` and `SS` match
// each other), as micromark and commonmark.js do. Other Unicode whitespace
// stays part of the label.
//
// The dotless `ı` is the one character for which the approximation merges two
// letters that Unicode case folding keeps distinct: it uppercases to `I`, so
// it is left out of the case conversion.
function referenceLabel(label) {
  return label
    .replace(/[\t\n\r ]+/gu, " ")
    .replace(/^ | $/gu, "")
    .split("\u0131")
    .map((part) => part.toLowerCase().toUpperCase())
    .join("\u0131");
}

// `definitionStarts` holds the offsets of the lines that the block scan found
// at a definition position: paragraph lines that open a label after their
// container markers, list item indentation and leading blanks. A line in a
// fenced or indented code block is no candidate. A definition cannot
// interrupt a paragraph: a reference-like line in `continuations` (the
// offsets of paragraph continuation lines) is prose, unless the previous
// definition ends on the line before it. The result keeps original offsets.
// `start` is the line start of the definition, including its container
// markers, and `label` is normalized across the label's lines.
function scanReferenceDefinitions(
  text,
  continuations,
  rawHtml,
  definitionStarts,
) {
  const definitions = [];
  let covered = 0;
  for (const offset of definitionStarts) {
    if (offset < covered) continue;
    // Raw HTML holds no definitions.
    if (rawHtml.some(({ start, end }) => start <= offset && offset < end))
      continue;
    const prefix = definitionPrefixAt(text, offset);
    const definition = prefix && readReferenceDefinition(text, prefix);
    if (!definition) continue;
    if (
      continuations.has(prefix.index) &&
      !(
        definitions.length && /^\r?\n$/u.test(text.slice(covered, prefix.index))
      )
    )
      continue;
    const { labelText, ...span } = definition;
    covered = span.end;
    definitions.push({ label: referenceLabel(labelText), ...span });
  }
  return definitions;
}

// Tells the heading scan which written reference labels have a definition in
// `text`, with the label matching of the link scan.
const definedLabels =
  (text) =>
  ({ continuations, rawHtml, definitionStarts }) => {
    const labels = new Set(
      scanReferenceDefinitions(
        text,
        continuations,
        rawHtml,
        definitionStarts,
      ).map(({ label }) => label),
    );
    return (written) => labels.has(referenceLabel(written));
  };

// CommonMark: when a link forms, every earlier `[` opener goes inactive so
// that no link contains another link. `![` openers are unaffected.
function deactivateLinkOpeners(openers) {
  for (const opener of openers)
    if (opener.token === "[") opener.inactive = true;
}

// Walks the inline syntax once and returns every link node in document order.
// Both the protected-link comparison and the route localizer use it, so they
// agree on which brackets form a link. A `]` pairs with the nearest unclosed
// `[` or `![` opener in the same paragraph or heading; an escaped bracket, a
// `]` without an opener and an opener in an earlier block are prose. Links
// cannot contain links: once a link forms, every earlier `[` opener goes
// inactive, so its `]` closes nothing and its destination is prose, while an
// earlier `![` opener stays active (an image can contain a link). `scan`
// is the result of `scanMarkdown` for the same offsets: the continuation
// lines, the ranges of the blocks that hold inline content, the raw HTML
// ranges and the container markers (`prefixes`) that continuation lines
// consume, which an inline link skips where it continues on the next line. Text between those block ranges (for example container markers) is
// one segment per gap, so it never pairs with the blocks around it. An HTML
// block or comment is not Markdown: its text holds no links, definitions or
// autolinks, whatever it looks like. Neither does an inline HTML tag, whose
// attribute values can hold link-like text.
function markdownLinkNodes(
  text,
  { continuations, blocks, rawHtml, definitionStarts, prefixes },
) {
  const definitions = scanReferenceDefinitions(
    text,
    continuations,
    rawHtml,
    definitionStarts,
  );
  const nodes = definitions.map(({ destinationStart, destinationEnd }) => ({
    type: "definition",
    start: destinationStart,
    end: destinationEnd,
    destination: text.slice(destinationStart, destinationEnd),
  }));
  // The first definition of a label wins, as in CommonMark. The winning
  // definition node also records how its label is used, so that a definition
  // that only images use can keep its path.
  const labels = new Map();
  definitions.forEach(({ label, destinationStart, destinationEnd }, index) => {
    if (!labels.has(label))
      labels.set(label, {
        destination: text.slice(destinationStart, destinationEnd),
        node: nodes[index],
      });
  });
  const labelUses = new Map();
  const tokens = new RegExp(
    `\\\\[!-/:-@[-\`{-~]|${ANGLE_AUTOLINK.source}|<|!?\\[|\\]`,
    "gu",
  );
  // A tag can continue on a line that starts with container markers (`> `),
  // which are not part of it, so tags are matched with the markers blanked.
  const inlineText = maskRanges(
    text,
    [...prefixes].map(([start, end]) => ({ start, end })),
    " ",
  );
  const htmlTag = new RegExp(HTML_TAG.source, "uy");
  let openers = [];
  let next = 0;
  let blockIndex = 0;
  let htmlIndex = 0;
  let segment = 0;
  for (let match; (match = tokens.exec(text));) {
    while (rawHtml[htmlIndex]?.end <= match.index) htmlIndex++;
    if (rawHtml[htmlIndex]?.start <= match.index) {
      tokens.lastIndex = rawHtml[htmlIndex].end;
      continue;
    }
    while (next < definitions.length && definitions[next].end <= match.index)
      next++;
    if (definitions[next]?.start <= match.index) {
      // Definition labels, destinations and titles are not inline syntax.
      tokens.lastIndex = definitions[next].end;
      continue;
    }
    // Segments alternate between the gap before a block and the block, so a
    // new segment never inherits the openers of the previous one.
    while (blocks[blockIndex]?.end <= match.index) blockIndex++;
    const inBlock = blocks[blockIndex]?.start <= match.index;
    const current = blockIndex * 2 + (inBlock ? 1 : 0);
    if (current !== segment) {
      segment = current;
      openers = [];
    }
    const [token] = match;
    if (token === "<") {
      htmlTag.lastIndex = match.index;
      const tag = htmlTag.exec(inlineText);
      // Like a link label, a tag never spans two Markdown blocks.
      if (tag && inBlock && htmlTag.lastIndex <= blocks[blockIndex].end)
        tokens.lastIndex = htmlTag.lastIndex;
    } else if (token === "[" || token === "![") {
      openers.push({ token, start: match.index, end: tokens.lastIndex });
    } else if (token.startsWith("<")) {
      nodes.push({
        type: "autolink",
        start: match.index,
        end: tokens.lastIndex,
        destination: token,
      });
    } else if (token === "]" && openers.length) {
      const opener = openers.pop();
      const kind = opener.token === "[" ? "link" : "image";
      // An opener that a link deactivated consumes its `]` and forms nothing.
      if (opener.inactive) continue;
      const link =
        text[tokens.lastIndex] === "(" &&
        scanInlineLinkDestination(text, tokens.lastIndex + 1, prefixes);
      if (link) {
        tokens.lastIndex = link.close + 1;
        nodes.push({
          type: "inline",
          kind,
          start: link.start,
          end: link.end,
          destination: text.slice(link.start, link.end),
        });
        if (kind === "link") deactivateLinkOpeners(openers);
        continue;
      }
      // Full, collapsed and shortcut references resolve through a definition.
      const own = referenceLabel(text.slice(opener.end, match.index));
      const written = /\[((?:\\[\s\S]|[^\[\]\\])*)\]/uy;
      written.lastIndex = tokens.lastIndex;
      const named = written.exec(text);
      let identifier = own;
      if (named) {
        // A second label that names no definition is plain text, and the
        // first label is then not a shortcut reference either.
        identifier = referenceLabel(named[1]) || own;
        if (!labels.has(identifier)) continue;
        tokens.lastIndex = written.lastIndex;
      }
      if (!labels.has(identifier)) continue;
      const uses = labelUses.get(identifier) ?? new Set();
      uses.add(kind);
      labelUses.set(identifier, uses);
      nodes.push({
        type: "reference",
        kind,
        start: opener.start,
        end: opener.start,
        destination: labels.get(identifier).destination,
      });
      if (kind === "link") deactivateLinkOpeners(openers);
    }
  }
  // An image destination is an asset, not a document route. A definition that
  // images use and no link uses is image-only; an unused definition and a
  // definition that any link uses stay routes.
  for (const [identifier, uses] of labelUses)
    if (uses.size === 1 && uses.has("image"))
      labels.get(identifier).node.imageOnly = true;
  return nodes.sort((left, right) => left.start - right.start);
}

// Spans of link destinations and autolinks. Titles and labels stay prose.
function markdownLinkRanges(text, scan) {
  return markdownLinkNodes(text, scan)
    .filter(({ type }) => type !== "reference")
    .map(({ start, end }) => ({ start, end }));
}

// How a route candidate is written, which decides how its route identity is
// read: a Markdown destination has backslash escapes and character
// references, a single-quoted YAML scalar escapes its quote by doubling it, a
// double-quoted YAML scalar carries YAML escapes (`\/`, `\x2f`, `\u002f`) that
// the scanner decodes with the YAML parser, and every other YAML spelling is
// taken as written.
const DestinationSyntax = Object.freeze({
  Markdown: "markdown",
  YamlSingleQuoted: "yaml-single-quoted",
  YamlDoubleQuoted: "yaml-double-quoted",
  YamlLiteral: "yaml-literal",
});

// Absolute document routes in inline links and reference definitions. A
// definition destination is a route whether the definition is plain or
// angle-enclosed; the node scanner owns both boundaries. A definition that
// only image references use is an asset path, not a route.
function* inlineDocumentLinks(text, scan) {
  for (const {
    type,
    kind,
    imageOnly,
    start,
    end,
    destination,
  } of markdownLinkNodes(text, scan)) {
    if (
      ((type === "definition" && !imageOnly) ||
        (type === "inline" && kind === "link")) &&
      // Classify the destination that a renderer reads: the written text can
      // spell the first slash as `\/`, `&#47;` or `&sol;`, and a written `/`
      // can start a `//` URL.
      /^\/(?!\/)/u.test(markdownDestinationText(destination))
    )
      yield { start, end, destination, syntax: DestinationSyntax.Markdown };
  }
}

// A literal (`|`) or folded (`>`) block scalar header: the indicator, optional
// indentation and chomping indicators in either order, and an optional comment.
const BLOCK_SCALAR_HEADER =
  /([|>])(?:([1-9])[+-]?|[+-]([1-9])?)?[ \t]*(?:#[^\n]*)?(?=\r?\n|$)/uy;
// What can precede a block scalar indicator on its line: sequence entry
// markers, an optional `key:` and optional tags or anchors.
const BLOCK_SCALAR_PREFIX =
  /^[ \t]*(?:-[ \t]+)*(?:[^\n]*?:[ \t]+)?(?:[!&]\S*[ \t]+)*$/u;

// When a block scalar header starts at `index`, returns the offset where the
// scalar body ends: the line break that ends its last nonblank line. Returns
// -1 when no block scalar header starts there. The body is prose, because YAML
// reads `link:` and `#` inside it as text, so the caller skips it. The scalar
// belongs to the entry that owns the header line, and its text must be
// indented deeper than that entry: the key column for `key: |` and
// `- key: |`, and the dash column for `- |`.
function blockScalarEnd(yamlText, index) {
  const lineStart = yamlText.lastIndexOf("\n", index - 1) + 1;
  const prefix = yamlText.slice(lineStart, index);
  if (!BLOCK_SCALAR_PREFIX.test(prefix)) return -1;
  BLOCK_SCALAR_HEADER.lastIndex = index;
  const header = BLOCK_SCALAR_HEADER.exec(yamlText);
  if (!header) return -1;
  const entry = prefix.match(/^[ \t]*(?:-[ \t]+)*/u)[0];
  const lastDash = entry.match(/^[ \t]*(?:-[ \t]+)*(?=-[ \t]+$)/u);
  const parentIndent =
    prefix.length === entry.length && lastDash
      ? lastDash[0].length
      : entry.length;
  const explicit = Number(header[2] ?? header[3] ?? 0);
  // An explicit indentation indicator is relative to the owning entry.
  let contentIndent = explicit ? parentIndent + explicit : 0;
  let position = index + header[0].length;
  let end = position;
  while (position < yamlText.length) {
    const next = yamlText.indexOf("\n", position + 1);
    const lineEnd = next === -1 ? yamlText.length : next;
    const line = yamlText.slice(position + 1, lineEnd).replace(/\r$/u, "");
    if (line.trim()) {
      const indent = line.match(/^ */u)[0].length;
      // Without an indicator, the first nonblank line sets the indentation.
      if (!contentIndent && indent > parentIndent) contentIndent = indent;
      if (indent <= parentIndent || indent < contentIndent) break;
      end = lineEnd;
    }
    position = lineEnd;
  }
  return end;
}

// When a block `link:` key has no value on its own line (only whitespace or a
// comment follows the colon), YAML reads the value from the next non-blank,
// non-comment line if that line is indented deeper than the key. Returns the
// offset where that scalar starts when it is a quoted or plain absolute route
// candidate, and -1 otherwise. A mapping key (`link:\n  key: v`, `"key": v`), a
// sequence entry and a block scalar header never start with `/`, `"` or `'`
// followed by a plain scalar, so they stay a nested structure that the main
// loop keeps scanning. `cursor` is the offset after the key's colon and
// whitespace. Inside a flow collection (`inFlow`), the key can follow other
// entries on its line and the value can continue on any later line, because
// the delimiters, not the indentation, end the collection.
function continuedLinkValueStart(yamlText, keyIndex, cursor, inFlow) {
  const lineStart = yamlText.lastIndexOf("\n", keyIndex - 1) + 1;
  // Only a block key that owns its line, after optional sequence markers,
  // takes a value from the lines below it.
  if (
    !inFlow &&
    !/^[ \t]*(?:-[ \t]+)*$/u.test(yamlText.slice(lineStart, keyIndex))
  )
    return -1;
  const keyColumn = keyIndex - lineStart;
  let position = cursor;
  if (yamlText[position] === "#") {
    // A comment starts after whitespace; `link:#c` is a plain scalar.
    if (!/[ \t]/u.test(yamlText[position - 1] ?? "")) return -1;
    const lineEnd = yamlText.indexOf("\n", position);
    if (lineEnd === -1) return -1;
    position = lineEnd;
  } else if (yamlText[position] === "\r") position++;
  if (yamlText[position] !== "\n") return -1;
  while (position < yamlText.length) {
    const next = yamlText.indexOf("\n", position + 1);
    const lineEnd = next === -1 ? yamlText.length : next;
    // The line starts after the `\n` at `position`, whatever its line ending.
    const valueLineStart = position + 1;
    const line = yamlText.slice(valueLineStart, lineEnd).replace(/\r$/u, "");
    position = lineEnd;
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith("#")) continue;
    const indent = line.match(/^ */u)[0].length;
    if ((!inFlow && indent <= keyColumn) || !/^["'/]/u.test(trimmed)) return -1;
    return valueLineStart + indent;
  }
  return -1;
}

// The string that a double-quoted YAML scalar with this written text stands
// for, or null when the text is not a valid scalar (a stray quote or an
// unknown escape), which makes the value no route.
function decodeYamlDoubleQuoted(written) {
  try {
    const value = yaml.load(`"${written}"`);
    return typeof value === "string" ? value : null;
  } catch {
    return null;
  }
}

// Whether a flow entry starts at `index`: after `[`, `{`, `,` or `?`, with only
// whitespace and comments between them. A line start is not enough, because a
// plain scalar of a flow collection can continue on the next line. `comments`
// maps the end of each comment before `index` to its start.
function startsFlowEntry(yamlText, index, comments) {
  let cursor = index - 1;
  while (cursor >= 0) {
    if (comments.has(cursor)) cursor = comments.get(cursor) - 1;
    else if (/\s/u.test(yamlText[cursor])) cursor--;
    else break;
  }
  return /[[{,?]/u.test(yamlText[cursor] ?? "");
}

// The text before a block-context scalar on its line: indentation, any
// sequence or explicit-key markers (`- `, `? `), an optional mapping key (plain
// or quoted) with its colon, and any anchors or tags. A quote that follows
// exactly this prefix opens a quoted scalar; a quote anywhere else on the line
// is literal text of a plain scalar (`description: it is a ' mark`).
const YAML_BLOCK_SCALAR_PREFIX =
  /^[ \t]*(?:[-?][ \t]+)*(?:(?:"(?:[^"\\\n]|\\.)*"|'(?:[^'\n]|'')*'|(?:[^\s:#'"[\]{},&*!|>%@`-]|[-?:](?=\S))(?:[^:\n#]|:(?=\S)|(?<=\S)#)*?)[ \t]*:[ \t]+)?(?:[!&]\S*[ \t]+)*$/u;

// Whether the quote at `index` opens a quoted YAML scalar. A quote opens one
// only where a scalar value or key starts: at the start of a line, after a
// block marker or a mapping key, or (in flow context) after `[`, `{`, `,` or a
// mapping colon. Elsewhere it is literal text inside a plain scalar, and the
// scanner must not skip to a matching quote that may be far away, because that
// would hide every later `link` field from localization and route checks.
function yamlQuoteStartsScalar(yamlText, index, inFlow) {
  const lineStart = yamlText.lastIndexOf("\n", index - 1) + 1;
  const prefix = yamlText.slice(lineStart, index);
  if (YAML_BLOCK_SCALAR_PREFIX.test(prefix)) return true;
  if (!inFlow) return false;
  let cursor = index - 1;
  while (cursor >= 0 && /\s/u.test(yamlText[cursor])) cursor--;
  return cursor < 0 || /[[{,:]/u.test(yamlText[cursor]);
}

// Whether the `[`, `{`, `]` or `}` at `index` opens or closes a flow
// collection. Inside a flow collection each unquoted one does, because a plain
// scalar cannot hold them there, whatever precedes it (`[a]`, `['a']`). In
// block context one opens a collection only where a node starts; elsewhere it
// is literal text of a plain scalar (`description: see [x]`).
function isYamlFlowIndicator(yamlText, index, inFlow) {
  const char = yamlText[index];
  if (inFlow) return "[{]}".includes(char);
  if (char !== "[" && char !== "{") return false;
  const lineStart = yamlText.lastIndexOf("\n", index - 1) + 1;
  const prefix = yamlText.slice(lineStart, index);
  return (
    YAML_BLOCK_SCALAR_PREFIX.test(prefix) ||
    // The value line of an explicit key (`: [a]`).
    /^[ \t]*(?:[-?:][ \t]+)+$/u.test(prefix)
  );
}

// Finds absolute `link` values in the YAML frontmatter slice. It reads block
// and flow mappings, quoted keys and quoted values, and skips quoted strings,
// comments and block scalar bodies so that prose containing `link:` is not a
// field. A quoted value keeps its quotes and a plain value inside a flow
// collection stops before `,`, `]` or `}`. A value can continue on the
// next line after the key and an optional comment, in a block or flow mapping. The offsets are relative to
// the slice.
const FRONTMATTER_LINK_KEY = /(?:"link"|'link'|link)[ \t]*:/uy;

function* frontmatterLinkValues(yamlText) {
  let flowDepth = 0;
  let index = 0;
  const comments = new Map();
  while (index < yamlText.length) {
    const char = yamlText[index];
    const boundary = index === 0 || /[\s,[{]/u.test(yamlText[index - 1]);
    if (char === "#" && boundary) {
      const lineEnd = yamlText.indexOf("\n", index);
      comments.set(lineEnd, index);
      index = lineEnd === -1 ? yamlText.length : lineEnd;
      continue;
    }
    if (isYamlFlowIndicator(yamlText, index, flowDepth > 0)) {
      flowDepth += char === "[" || char === "{" ? 1 : -1;
      index++;
      continue;
    }
    // A JSON-like flow entry can join its value to the quoted key
    // (`{"a":"]"}`), and a bracket in that value closes nothing.
    const adjacentQuote =
      flowDepth > 0 &&
      (char === '"' || char === "'") &&
      /["'\]}]:$/u.test(yamlText.slice(index - 2, index));
    if (!boundary && !adjacentQuote) {
      index++;
      continue;
    }
    FRONTMATTER_LINK_KEY.lastIndex = index;
    const key = FRONTMATTER_LINK_KEY.exec(yamlText);
    const quotedKey = key?.[0].startsWith('"') || key?.[0].startsWith("'");
    const afterKey = yamlText[index + (key?.[0].length ?? 0)] ?? "";
    // YAML needs no space after the colon only behind a quoted key that starts a
    // flow entry (`{"link":/guide}`). Elsewhere `"link":/guide` is text, for
    // example inside a plain scalar that continues on the next line.
    const adjacent =
      quotedKey && flowDepth > 0 && startsFlowEntry(yamlText, index, comments);
    if (key && (adjacent || /^[ \t\r\n]?$/u.test(afterKey))) {
      let cursor = index + key[0].length;
      cursor += yamlText.slice(cursor).match(/^[ \t]*/u)[0].length;
      const valueCursor = cursor;
      const continued = continuedLinkValueStart(
        yamlText,
        index,
        cursor,
        flowDepth > 0,
      );
      if (continued !== -1) cursor = continued;
      const quote = yamlText[cursor];
      if (flowDepth === 0 && blockScalarEnd(yamlText, cursor) !== -1) {
        // A block scalar value is not a route; the loop skips its body.
        index = cursor;
        continue;
      }
      if (quote === "[" || quote === "{") {
        // A collection is not a route. The loop reads its brackets and fields.
        index = cursor;
        continue;
      }
      let start = cursor;
      let end = cursor;
      if (quote === '"' || quote === "'") {
        start++;
        end = start;
        while (end < yamlText.length && !/[\r\n]/u.test(yamlText[end])) {
          // A backslash escapes the next character of a double-quoted scalar,
          // so `\"` does not end it.
          if (
            quote === '"' &&
            yamlText[end] === "\\" &&
            !/[\r\n]/u.test(yamlText[end + 1] ?? "")
          ) {
            end += 2;
            continue;
          }
          if (yamlText[end] === quote) {
            // A doubled quote is the escaped quote of a single-quoted scalar.
            if (quote === "'" && yamlText[end + 1] === "'") {
              end += 2;
              continue;
            }
            break;
          }
          end++;
        }
        if (end > yamlText.length || yamlText[end] !== quote) end = start;
      } else {
        const stop = flowDepth > 0 ? /[\s,\]}]/u : /\s/u;
        while (end < yamlText.length && !stop.test(yamlText[end])) end++;
      }
      const destination = yamlText.slice(start, end);
      if (
        continued !== -1 &&
        // A scalar on the next line that is itself a mapping key, such as
        // `"/a": v` or `/a:`, makes the value a nested mapping, not a route.
        (quote === '"' || quote === "'"
          ? /^[ \t]*:(?:[ \t\r\n]|$)/u.test(yamlText.slice(end + 1))
          : destination.endsWith(":"))
      ) {
        index = Math.max(valueCursor, index + key[0].length);
        continue;
      }
      // A double-quoted scalar is classified by the value that its YAML
      // escapes decode to, so `"\/guide"` and `"/guide"` are the same route.
      const value =
        quote === '"' ? decodeYamlDoubleQuoted(destination) : destination;
      if (value !== null && /^\/(?!\/)/u.test(value))
        yield {
          start,
          end,
          destination,
          value,
          syntax:
            quote === "'"
              ? DestinationSyntax.YamlSingleQuoted
              : quote === '"'
                ? DestinationSyntax.YamlDoubleQuoted
                : DestinationSyntax.YamlLiteral,
        };
      // Continue after the closing quote of a quoted value, so that the loop
      // never reads it as the start of another scalar.
      const closed =
        (quote === '"' || quote === "'") && yamlText[end] === quote;
      index = Math.max(closed ? end + 1 : end, index + key[0].length);
      continue;
    }
    if (
      (char === '"' || char === "'") &&
      yamlQuoteStartsScalar(yamlText, index, flowDepth > 0)
    ) {
      let end = index + 1;
      while (end < yamlText.length) {
        if (char === '"' && yamlText[end] === "\\") end++;
        else if (yamlText[end] === char) {
          if (char === "'" && yamlText[end + 1] === "'") end++;
          else break;
        }
        end++;
      }
      index = end + 1;
      continue;
    }
    if ((char === "|" || char === ">") && flowDepth === 0) {
      const end = blockScalarEnd(yamlText, index);
      if (end !== -1) {
        index = Math.max(end, index + 1);
        continue;
      }
    }
    index++;
  }
}

// Every absolute route that the localizer rewrites and the route check
// validates, in document order. Frontmatter fields apply to the frontmatter
// slice only, so a body line that starts with `link:` is prose. Inline links
// and definitions apply to the body only: YAML strings are not Markdown, so a
// link-shaped description stays text.
function documentRoutes(text, scan) {
  const match = text.match(FRONTMATTER);
  // Blank the frontmatter instead of slicing it off, so that the scanner
  // ignores it while every offset stays valid for the full document.
  const body = match
    ? "\u0000".repeat(match[0].length) + text.slice(match[0].length)
    : text;
  const routes = [...inlineDocumentLinks(body, scan)];
  if (match) {
    const offset = text.match(/^---\r?\n/u)[0].length;
    for (const route of frontmatterLinkValues(match[1] ?? ""))
      routes.push({
        ...route,
        start: route.start + offset,
        end: route.end + offset,
      });
  }
  routes.sort((left, right) => left.start - right.start);
  // A frontmatter value that is also a Markdown destination counts once.
  return routes.filter(
    (route, index) => !index || route.start >= routes[index - 1].end,
  );
}

// The kind keeps a link from turning into an image, and the opener check
// keeps a translation from dropping the opening bracket of a link. Inline
// links, definitions and autolinks compare as a set, so a translation can
// reorder them. A reference use compares in document order and by the
// destination that its label resolves to; the label text itself can change.
function protectedMarkdownLinks(text, scan) {
  const nodes = markdownLinkNodes(text, scan);
  const entry = ({ type, kind, destination }) =>
    `${kind ?? type}:${destination}`;
  return {
    links: nodes
      .filter(({ type }) => type !== "reference")
      .map(entry)
      .sort(),
    references: nodes.filter(({ type }) => type === "reference").map(entry),
  };
}

// A bare URL that fills its whole line (a catalog value, a Markdown line or a
// frontmatter field) has no surrounding prose, so trailing punctuation belongs
// to the URL. Inside prose, sentence punctuation after a URL is not part of it.
function fillsLine(text, start, end) {
  const before = text.slice(text.lastIndexOf("\n", start - 1) + 1, start);
  const lineEnd = text.indexOf("\n", end);
  const after = text.slice(end, lineEnd === -1 ? text.length : lineEnd);
  return !before.trim() && !after.trim();
}

function bareUrls(source) {
  const urls = [];
  // A line that is one whitespace-free URL is compared whole, so Unicode
  // punctuation such as `。` inside its path or query cannot end the URL early
  // and hide a changed remainder. The candidate scan below sees these lines blanked.
  const text = source.replace(
    /^[^\S\n]*(https?:\/\/\S+)[^\S\n]*$/gmu,
    (line, url) => {
      if (!url.endsWith("://")) urls.push(url);
      return " ".repeat(line.length);
    },
  );
  const candidates =
    /(?<![\w])https?:\/\/[^\s\x00-\x1f<>"`“”‘’«»「」『』（）。，、！？；：…]+/giu;
  for (const match of text.matchAll(candidates)) {
    const candidate = match[0];
    if (fillsLine(text, match.index, match.index + candidate.length)) {
      if (!candidate.endsWith("://")) urls.push(candidate);
      continue;
    }
    // Keep balanced parentheses and brackets, including IPv6 host delimiters.
    let parentheses = 0;
    let brackets = 0;
    for (const char of candidate) {
      if (char === "(") parentheses++;
      else if (char === ")") parentheses--;
      else if (char === "[") brackets++;
      else if (char === "]") brackets--;
    }
    let end = candidate.length;
    while (end > 0) {
      const char = candidate[end - 1];
      if (char === ")" && parentheses < 0) parentheses++;
      else if (char === "]" && brackets < 0) brackets++;
      else if (!/[.,!?;:']/u.test(char)) break;
      end--;
    }
    const url = candidate.slice(0, end);
    if (!url.endsWith("://")) urls.push(url);
  }
  return urls.sort();
}

function validateBareUrls(source, target) {
  if (!isDeepStrictEqual(bareUrls(source), bareUrls(target)))
    throw new Error("Translation changed protected bare URLs.");
}

// Only strings in these Rspress frontmatter fields are translatable.
const TEXT_FIELDS = new Set([
  "title",
  "description",
  "name",
  "text",
  "tagline",
  "footer",
  "details",
  "alt",
]);

function containerKind(value) {
  if (Array.isArray(value)) return "sequence";
  if (
    value &&
    typeof value === "object" &&
    Object.getPrototypeOf(value) === Object.prototype
  )
    return "mapping";
}

function validateFrontmatter(source, target, key) {
  if (typeof source === "string" && TEXT_FIELDS.has(key)) {
    // A blank source field (an empty `alt` on a decorative image) has no text
    // to translate, so the same blank value is the only faithful translation.
    // Any other target keeps the nonempty-text check below.
    if (!source.trim() && target === source) return;
    if (typeof target !== "string" || !target.trim())
      throw new Error("Invalid translated frontmatter text.");
    validateBareUrls(source, target);
    return;
  }
  const kind = containerKind(source);
  if (kind !== containerKind(target))
    throw new Error("Translation changed protected frontmatter fields.");
  if (kind) {
    const keys = Object.keys(source);
    if (kind === "mapping") {
      // Mapping key order carries no meaning, so compare keys as a set.
      // Sequence order still matters and is checked by position below.
      const targetKeys = new Set(Object.keys(target));
      if (
        keys.length !== targetKeys.size ||
        keys.some((child) => !targetKeys.has(child))
      )
        throw new Error("Translation changed protected frontmatter fields.");
    } else if (!isDeepStrictEqual(keys, Object.keys(target))) {
      throw new Error("Translation changed protected frontmatter fields.");
    }
    for (const child of keys)
      validateFrontmatter(source[child], target[child], child);
  } else if (!isDeepStrictEqual(source, target)) {
    throw new Error("Translation changed protected frontmatter values.");
  }
}

export function validateTranslation(source, target, markdown = false) {
  if (typeof target !== "string" || !target.trim())
    throw new Error("Translation must be a nonempty string.");
  const captures = (text, expression) =>
    [...text.matchAll(expression)].map((match) => match[0]).sort();
  const same = (left, right, kind) => {
    if (JSON.stringify(left) !== JSON.stringify(right))
      throw new Error(`Translation changed protected ${kind}.`);
  };
  same(
    captures(source, /\{\{[^{}]+\}\}|\{[A-Za-z_][\w.]*\}/gu),
    captures(target, /\{\{[^{}]+\}\}|\{[A-Za-z_][\w.]*\}/gu),
    "placeholders",
  );
  if (!markdown) {
    validateBareUrls(source, target);
    return;
  }
  const original = frontmatter(source);
  const translated = frontmatter(target);
  validateFrontmatter(original.data, translated.data);
  const sourceMarkdown = scanMarkdown(
    original.body,
    0,
    definedLabels(original.body),
  );
  const targetMarkdown = scanMarkdown(
    translated.body,
    0,
    definedLabels(translated.body),
  );
  const sourceCode = sourceMarkdown.code;
  const targetCode = targetMarkdown.code;
  const codeValues = (text, ranges, block) =>
    ranges
      .filter((range) => range.block === block)
      .map(({ start, end }) => text.slice(start, end))
      .sort();
  same(
    codeValues(original.body, sourceCode, true),
    codeValues(translated.body, targetCode, true),
    "code blocks",
  );
  same(
    codeValues(original.body, sourceCode, false),
    codeValues(translated.body, targetCode, false),
    "code spans",
  );
  // Code spans are masked as well, so a literal bracket inside one cannot
  // pair with a bracket outside it. The mask keeps every offset, so the
  // paragraph context that the block scan found still applies.
  same(
    protectedMarkdownLinks(
      maskRanges(original.body, sourceCode),
      sourceMarkdown,
    ),
    protectedMarkdownLinks(
      maskRanges(translated.body, targetCode),
      targetMarkdown,
    ),
    "links",
  );
  const bareProse = (text, scan) => {
    const masked = maskRanges(text, scan.code);
    return maskRanges(masked, markdownLinkRanges(masked, scan));
  };
  validateBareUrls(
    bareProse(original.body, sourceMarkdown),
    bareProse(translated.body, targetMarkdown),
  );
  same(
    sourceMarkdown.headings.map(({ level }) => level),
    targetMarkdown.headings.map(({ level }) => level),
    "heading structure",
  );
  same(
    sourceMarkdown.headings.map(({ ids }) => ids),
    targetMarkdown.headings.map(({ ids }) => ids),
    "heading IDs",
  );
}

export function documentRoute(path) {
  return (
    `/${path}`
      .replace(/\.(?:md|html)$/u, "")
      .replace(/\/index$/u, "/")
      .replace(/\/$/u, "") || "/"
  );
}

function replaceRanges(text, ranges, replacement) {
  const parts = [];
  let from = 0;
  for (const [index, { start, end }] of ranges.entries()) {
    parts.push(text.slice(from, start), replacement(index));
    from = end;
  }
  parts.push(text.slice(from));
  return parts.join("");
}

// Replaces each range with `filler` characters (NUL by default) of the same
// length, so offsets in the result still match the input.
function maskRanges(text, ranges, filler = "\u0000") {
  return replaceRanges(text, ranges, (index) =>
    filler.repeat(ranges[index].end - ranges[index].start),
  );
}

// Runs `edit` on the text with code masked at the original offsets. The ranges
// that `edit` finds therefore apply to the unmasked text.
function editOutsideCode(text, edit) {
  const bodyStart = text.match(FRONTMATTER)?.[0].length ?? 0;
  const scan = scanMarkdown(text, bodyStart);
  return edit(maskRanges(text, scan.code), scan);
}

function maskCode(text, replace) {
  const bodyStart = text.match(FRONTMATTER)?.[0].length ?? 0;
  const { code: ranges } = scanMarkdown(text, bodyStart);
  const masked = replaceRanges(
    text,
    ranges,
    (index) => `\u0000CODE${index}\u0000`,
  );
  return replace(masked).replace(/\u0000CODE(\d+)\u0000/gu, (_token, index) => {
    const { start, end } = ranges[Number(index)];
    return text.slice(start, end);
  });
}

const SOURCE_ONLY_SECTION =
  /^<!-- i18n:source-only ([a-z][a-z0-9-]*) -->\r?\n([\s\S]*?)^<!-- i18n:end -->(?:\r?\n|$)(?:\r?\n)?/gmu;

const LIST_MARKER = /^( {0,3})([-+*]|\d{1,9}[.)])( {1,4}(?=\S)| {5,}|\t|$)/u;
const THEMATIC_BREAK =
  /^ {0,3}(?:(?:-[ \t]*){3,}|(?:\*[ \t]*){3,}|(?:_[ \t]*){3,})$/u;
// A non-blank line that cannot continue a paragraph lazily: it starts a
// quote, heading, fence or HTML block, so it closes an open list.
const LAZY_BREAK = /^ {0,3}(?:>|#{1,6}(?:\s|$)|```|~~~|<)/u;

function indentWidth(line) {
  return line.match(/^[ \t]*/u)[0].replace(/\t/gu, "    ").length;
}

// A list item marker with its list kind (the bullet character or the ordered
// delimiter) and the column where the item content starts.
function listMarker(line) {
  if (THEMATIC_BREAK.test(line)) return null;
  const match = LIST_MARKER.exec(line);
  if (!match) return null;
  const [, indent, marker, spacing] = match;
  const gap = spacing.length >= 5 || !spacing.trim() ? 1 : spacing.length || 1;
  return {
    kind: /^\d/u.test(marker) ? marker.slice(-1) : marker,
    contentIndent: indent.length + marker.length + gap,
  };
}

// The list that is still open at the end of `text`: the last item at the top
// level of the document, or null when a later block closed it.
function openList(text) {
  let list = null;
  let afterBlank = true;
  for (const line of text.split(/\r?\n/u)) {
    if (!line.trim()) {
      afterBlank = true;
      continue;
    }
    const marker = listMarker(line);
    if (list && indentWidth(line) >= list.contentIndent) {
      // Content of the current item, including a nested list.
    } else if (marker) {
      list = marker;
    } else if (!(list && !afterBlank && !LAZY_BREAK.test(line))) {
      // A lazy paragraph continuation keeps the list open; any other line ends it.
      list = null;
    }
    afterBlank = false;
  }
  return list;
}

// True when `chunk` starts (after blank lines) with a line that would join
// `list` in a projection that has no block between them: a sibling item of
// the same kind, or content that is indented enough to belong to the item.
function joinsList(list, chunk) {
  const line = chunk.split(/\r?\n/u).find((candidate) => candidate.trim());
  if (line === undefined) return false;
  if (indentWidth(line) >= list.contentIndent) return true;
  return listMarker(line)?.kind === list.kind;
}

// Removes the source-only sections from a masked document. Each section is
// a block boundary in the source: its marker comments end any paragraph
// or list around them. When both neighbours of a removed section are
// non-blank lines, plain removal would join them into one paragraph or turn a
// paragraph plus `---` into a setext heading. In that case one blank line
// replaces the section, so the shared blocks keep their roles. A section at
// the start or end of the document, or next to a blank line, is removed as
// before, so the projection (and its fingerprint) stays unchanged there.
//
// A list is the exception that a blank line does not fix: the items on both
// sides of the section would merge into one loose list, with the numbering of
// the first one. When a list is open before the section and the next kept
// block would join it, the projection holds an empty HTML comment between
// blank lines instead. That comment is a block that ends the list, as the
// section did, and it renders nothing.
function removeSourceOnlySections(masked, onSection) {
  let projected = "";
  let from = 0;
  // True while the last kept line is non-blank and a section was removed
  // directly after it, so the next kept line needs a boundary.
  let boundaryPending = false;
  // The list that was open when a section was removed after it.
  let listPending = null;
  const keep = (chunk) => {
    if (!chunk) return;
    const blank = !chunk.trim();
    const eol =
      projected.includes("\r\n") || chunk.includes("\r\n") ? "\r\n" : "\n";
    if (listPending && !blank) {
      if (joinsList(listPending, chunk)) {
        if (!/(?:^|\n)[ \t]*\r?\n$/u.test(projected)) projected += eol;
        projected += `<!-- -->${eol}${eol}`;
        chunk = chunk.replace(/^(?:[ \t]*\r?\n)+/u, "");
        boundaryPending = false;
      }
      listPending = null;
    }
    if (boundaryPending && !/^[ \t]*(?:\r?\n|$)/u.test(chunk)) {
      projected += eol;
    }
    boundaryPending = false;
    projected += chunk;
  };
  for (const match of masked.matchAll(SOURCE_ONLY_SECTION)) {
    keep(masked.slice(from, match.index));
    from = match.index + match[0].length;
    onSection(match[1], match[2]);
    const lastLine = projected
      .replace(/\r?\n$/u, "")
      .split("\n")
      .pop();
    if (projected && !boundaryPending && /\S/u.test(lastLine))
      boundaryPending = true;
    listPending = openList(projected);
  }
  keep(masked.slice(from));
  return projected;
}

function translationSource(text, sections, path) {
  const found = [];
  const projected = maskCode(text, (masked) => {
    const result = removeSourceOnlySections(masked, (id, body) => {
      if (!body.trim() || body.includes("<!-- i18n:"))
        throw new Error(`Invalid source-only section: ${path}`);
      found.push(id);
    });
    if (result.includes("<!-- i18n:") || !result.trim())
      throw new Error(`Invalid source-only sections: ${path}`);
    return result;
  });
  if (
    new Set(found).size !== found.length ||
    JSON.stringify(found.sort()) !== JSON.stringify([...sections].sort())
  )
    throw new Error(`Source-only sections do not match registry: ${path}`);
  return projected;
}

// Named character references that a destination can use for a character that
// is allowed in a path (the HTML names of ASCII punctuation and no-break
// space). A reference outside this table stays literal text, so a route that
// it names is not matched; add names here when a documentation path needs
// them.
const NAMED_CHARACTER_REFERENCES = new Map(
  Object.entries({
    excl: "!",
    quot: '"',
    QUOT: '"',
    num: "#",
    dollar: "$",
    percnt: "%",
    amp: "&",
    AMP: "&",
    apos: "'",
    lpar: "(",
    rpar: ")",
    ast: "*",
    midast: "*",
    plus: "+",
    comma: ",",
    period: ".",
    sol: "/",
    colon: ":",
    semi: ";",
    lt: "<",
    LT: "<",
    equals: "=",
    gt: ">",
    GT: ">",
    quest: "?",
    commat: "@",
    lsqb: "[",
    lbrack: "[",
    bsol: "\\",
    rsqb: "]",
    rbrack: "]",
    Hat: "^",
    lowbar: "_",
    UnderBar: "_",
    grave: "`",
    DiacriticalGrave: "`",
    lcub: "{",
    lbrace: "{",
    verbar: "|",
    vert: "|",
    VerticalLine: "|",
    rcub: "}",
    rbrace: "}",
    nbsp: "\u00a0",
  }),
);

// A backslash escape of ASCII punctuation, a numeric character reference
// (1-6 hex or 1-7 decimal digits) or a named character reference.
const MARKDOWN_ESCAPE_OR_REFERENCE =
  /\\([!-/:-@[-`{-~])|&(?:#[xX]([0-9A-Fa-f]{1,6})|#([0-9]{1,7})|([A-Za-z][A-Za-z0-9]*));/gu;

// A numeric reference to a control, surrogate, noncharacter or out-of-range
// code point reads as U+FFFD, as a CommonMark renderer reads it.
function numericCharacterReference(codePoint) {
  const lowBits = codePoint & 0xffff;
  return codePoint < 9 ||
    codePoint === 11 ||
    (codePoint > 13 && codePoint < 32) ||
    (codePoint > 126 && codePoint < 160) ||
    (codePoint > 0xd7ff && codePoint < 0xe000) ||
    (codePoint > 0xfdcf && codePoint < 0xfdf0) ||
    lowBits === 0xffff ||
    lowBits === 0xfffe ||
    codePoint > 0x10ffff
    ? "\ufffd"
    : String.fromCodePoint(codePoint);
}

// The text that a Markdown renderer makes of a written destination. One pass
// reads each escape and reference, so `\&amp;` stays the text `&amp;`.
function markdownDestinationText(destination) {
  return destination.replace(
    MARKDOWN_ESCAPE_OR_REFERENCE,
    (written, escaped, hex, decimal, name) => {
      if (escaped !== undefined) return escaped;
      if (hex !== undefined)
        return numericCharacterReference(parseInt(hex, 16));
      if (decimal !== undefined)
        return numericCharacterReference(Number(decimal));
      return NAMED_CHARACTER_REFERENCES.get(name) ?? written;
    },
  );
}

// Decodes each run of valid percent escapes. A `%` without two hex digits
// stays literal, so `100%` and `100%25` name the same path, as in a rendered
// link. A run that is not valid UTF-8 also stays literal.
function decodePercentEscapes(value) {
  return value.replace(/(?:%[0-9A-Fa-f]{2})+/gu, (run) => {
    try {
      return decodeURIComponent(run);
    } catch {
      return run;
    }
  });
}

// The route that a written destination names. The identity comes from the
// value that the destination stands for, while the output keeps the written
// spelling.
function routeFromDestination({ destination, syntax, value: decoded }) {
  let value = destination;
  if (syntax === DestinationSyntax.Markdown)
    value = markdownDestinationText(value);
  else if (syntax === DestinationSyntax.YamlSingleQuoted)
    value = value.replaceAll("''", "'");
  else if (syntax === DestinationSyntax.YamlDoubleQuoted) value = decoded;
  return documentRoute(decodePercentEscapes(value.split(/[?#]/u)[0]).slice(1));
}

export function localizeLinks(
  text,
  lang,
  sourceLang,
  preservedRoutes = new Set(),
) {
  if (lang === sourceLang) return text;
  const prefix = `/${lang}`;
  // Keep explicit locale routes and unprefixed source-only routes.
  const localizeDestination = (route) =>
    preservedRoutes.has(routeFromDestination(route))
      ? route.destination
      : prefix + route.destination;
  return editOutsideCode(text, (masked, scan) => {
    const routes = documentRoutes(masked, scan);
    return replaceRanges(text, routes, (index) =>
      localizeDestination(routes[index]),
    );
  });
}

function validateDocumentLinks(text, routes, path) {
  editOutsideCode(text, (masked, scan) => {
    for (const route of documentRoutes(masked, scan)) {
      if (!routes.has(routeFromDestination(route)))
        throw new Error(
          `Unknown document route in ${path}: ${route.destination}`,
        );
    }
  });
}

// A registry tag names catalog files, document directories and route segments,
// so it can hold only the ASCII letters, digits and hyphens of BCP 47. This is
// the path-safety check; Intl.getCanonicalLocales decides if the syntax is valid.
const PATH_SAFE_TAG = /^[A-Za-z0-9-]+$/u;

export async function loadProject(root) {
  const registry = await json(join(root, "i18n/locales.json"));
  const { sourceLang, locales, context } = registry;
  if (sourceLang !== "en")
    throw new Error("Registry source language must be en.");
  if (context !== undefined && (typeof context !== "string" || !context.trim()))
    throw new Error("Registry context must be a nonempty string.");
  if (
    !Array.isArray(locales) ||
    !locales.length ||
    !locales.some((locale) => locale.lang === sourceLang)
  )
    throw new Error("Invalid source language registry.");
  const seen = new Set();
  for (const locale of locales) {
    if (
      typeof locale.lang !== "string" ||
      !PATH_SAFE_TAG.test(locale.lang) ||
      !locale.label?.trim()
    )
      throw new Error("Invalid or duplicate language registry entry.");
    let canonical;
    try {
      [canonical] = Intl.getCanonicalLocales(locale.lang);
    } catch {
      throw new Error(`Invalid language tag in registry: ${locale.lang}`);
    }
    // Language tags are case-insensitive (BCP 47), so tags such as pt-BR and
    // pt-br select the same language. Compare canonical forms; paths and
    // language selection keep the spelling written in the registry.
    if (seen.has(canonical))
      throw new Error("Invalid or duplicate language registry entry.");
    seen.add(canonical);
  }
  const messages = await json(join(root, `i18n/messages/${sourceLang}.json`));
  if (
    !messages ||
    Array.isArray(messages) ||
    typeof messages !== "object" ||
    !Object.keys(messages).length
  )
    throw new Error("Source catalog must be a nonempty object.");
  const units = Object.entries(messages).map(([key, text]) => {
    if (
      !/^[A-Za-z][\w.]*$/u.test(key) ||
      typeof text !== "string" ||
      !text.trim()
    )
      throw new Error(
        "Source catalog must contain stable keys and nonempty string values.",
      );
    return { id: `messages/${key}`, key, text, markdown: false };
  });
  for (const { key } of units) {
    const pluralForm = /^(.+)\.(?:zero|one|two|few|many)$/u.exec(key);
    if (!pluralForm) continue;
    const [, base] = pluralForm;
    const fallback = `${base}.other`;
    if (!Object.hasOwn(messages, fallback))
      throw new Error(`Source plural group "${base}" requires "${fallback}".`);
  }
  for (const path of await files(join(root, "docs", sourceLang))) {
    if (path.endsWith(".mdx"))
      throw new Error(
        "Automated documentation translation accepts .md pages only; MDX needs an explicit translation contract.",
      );
    if (!path.endsWith(".md")) continue;
    units.push({
      id: `docs/${path}`,
      path,
      text: await readFile(join(root, "docs", sourceLang, path), "utf8"),
      markdown: true,
    });
  }
  const policy = registry.sourceOnly ?? {};
  if (
    !policy ||
    typeof policy !== "object" ||
    Array.isArray(policy) ||
    Object.keys(policy).some(
      (key) => !["pages", "messages", "sections"].includes(key),
    )
  )
    throw new Error("Invalid source-only registry.");
  for (const [kind, markdown] of [
    ["pages", true],
    ["messages", false],
  ]) {
    const entries = policy[kind] ?? [];
    if (!Array.isArray(entries) || new Set(entries).size !== entries.length)
      throw new Error(`Invalid source-only ${kind}.`);
    for (const entry of entries) {
      const unit = units.find(
        (unit) =>
          unit.markdown === markdown &&
          (markdown ? unit.path : unit.key) === entry,
      );
      if (!unit || typeof entry !== "string")
        throw new Error(`Unknown source-only ${kind}: ${entry}`);
      unit.sourceOnly = true;
    }
  }
  const sections = policy.sections ?? {};
  if (!sections || typeof sections !== "object" || Array.isArray(sections))
    throw new Error("Invalid source-only sections.");
  for (const [path, ids] of Object.entries(sections)) {
    if (
      !units.some((unit) => unit.path === path && !unit.sourceOnly) ||
      !Array.isArray(ids) ||
      !ids.length ||
      ids.some(
        (id) => typeof id !== "string" || !/^[a-z][a-z0-9-]*$/u.test(id),
      ) ||
      new Set(ids).size !== ids.length
    )
      throw new Error(`Invalid source-only sections: ${path}`);
  }
  for (const unit of units.filter((unit) => unit.markdown)) {
    if (!unit.text.trim()) throw new Error(`Empty source page: ${unit.path}`);
    unit.originalText = unit.text;
    unit.text = translationSource(
      unit.text,
      sections[unit.path] ?? [],
      unit.path,
    );
  }
  const routes = new Set();
  const preservedRoutes = new Set();
  // Source page that owns each route, to name it when a generated page collides.
  const sourcePages = new Map();
  for (const unit of units.filter((unit) => unit.markdown)) {
    const route = documentRoute(unit.path);
    if (routes.has(route))
      throw new Error(`Duplicate document route: ${route}`);
    routes.add(route);
    sourcePages.set(route, unit.path);
    if (unit.sourceOnly) preservedRoutes.add(route);
  }
  for (const locale of locales.filter(({ lang }) => lang !== sourceLang)) {
    for (const unit of units.filter(
      (unit) => unit.markdown && !unit.sourceOnly,
    )) {
      const route = documentRoute(`${locale.lang}/${unit.path}`);
      // A source page under a locale prefix (for example `ko/index.md`) would
      // otherwise merge silently with the generated page of that locale.
      if (sourcePages.has(route))
        throw new Error(
          `Duplicate document route: ${route} (source page docs/${sourceLang}/${sourcePages.get(route)}, generated page docs/${locale.lang}/${unit.path})`,
        );
      routes.add(route);
      preservedRoutes.add(route);
    }
  }
  // Validate the complete route set when opting into mixed language coverage.
  // This also rejects an explicit localized link to a source-only page.
  if (registry.sourceOnly) {
    for (const unit of units.filter((unit) => unit.markdown))
      validateDocumentLinks(unit.originalText, routes, unit.path);
  }
  const { state, splitState } = await loadState(root);
  return {
    root,
    sourceLang,
    context,
    locales,
    units,
    state,
    splitState,
    preservedRoutes,
    routes,
    validateRoutes: Boolean(registry.sourceOnly),
  };
}

async function output(project, locale) {
  const messages = await optionalMapping(
    join(project.root, `i18n/messages/${locale.lang}.json`),
  );
  const values = {};
  for (const unit of project.units) {
    if (!unit.markdown) {
      values[unit.id] = messages[unit.key];
      continue;
    }
    try {
      values[unit.id] = await readFile(
        join(project.root, "docs", locale.lang, unit.path),
        "utf8",
      );
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
  }
  return { messages, values };
}

/**
 * Reports pending and obsolete translations. An omitted `lang` inspects every
 * non-source locale. A target language reads only that locale's catalog and
 * files, so a malformed catalog of another locale cannot block a targeted run.
 * State entries for unregistered locales are always reported.
 */
export async function inspect(project, lang) {
  const obsolete = [];
  const pending = [];
  const registered = new Set(project.locales.map(({ lang }) => lang));
  for (const lang of Object.keys(project.state)) {
    if (!registered.has(lang))
      obsolete.push(
        `${lang}: obsolete translation state in ${
          project.splitState
            ? `${STATE_DIRECTORY}/${lang}.json. Remove this file`
            : `${STATE_FILE}. Remove this locale entry`
        } explicitly.`,
      );
  }
  const issues = [...obsolete];
  for (const locale of project.locales.filter(
    (locale) =>
      locale.lang !== project.sourceLang &&
      (lang === undefined || locale.lang === lang),
  )) {
    const { messages, values } = await output(project, locale);
    const known = new Set(
      project.units.filter((unit) => !unit.sourceOnly).map((unit) => unit.id),
    );
    const extra = [
      ...Object.keys(messages).map((key) => `messages/${key}`),
      ...(await files(join(project.root, "docs", locale.lang)))
        .filter((path) => /\.mdx?$/u.test(path))
        .map((path) => `docs/${path}`),
      ...Object.keys(project.state[locale.lang] ?? {}),
    ].filter((id) => !known.has(id));
    for (const id of new Set(extra)) {
      const issue = `${locale.lang}: obsolete translation ${id}; remove it and its state entry explicitly.`;
      obsolete.push(issue);
      issues.push(issue);
    }
    for (const unit of project.units.filter((unit) => !unit.sourceOnly)) {
      const value = values[unit.id];
      let invalid;
      try {
        if (
          unit.markdown &&
          project.validateRoutes &&
          typeof value === "string"
        )
          validateDocumentLinks(
            value,
            project.routes,
            `${locale.lang}/${unit.path}`,
          );
        validateTranslation(
          unit.markdown
            ? localizeLinks(
                unit.text,
                locale.lang,
                project.sourceLang,
                project.preservedRoutes,
              )
            : unit.text,
          value,
          unit.markdown,
        );
      } catch (error) {
        invalid = error.message;
      }
      if (
        invalid ||
        project.state[locale.lang]?.[unit.id] !== unitFingerprint(unit)
      ) {
        pending.push({ locale, unit });
        issues.push(
          `${locale.lang}: ${unit.id}: ${invalid ?? "source changed or translation is untracked"}`,
        );
      }
    }
  }
  return { issues, obsolete, pending };
}

/** The default and maximum number of concurrent requests per app. */
export const DEFAULT_CONCURRENCY = 2;
export const MAX_CONCURRENCY = 8;

/** Reads a request concurrency from text, for example an environment value. */
export function parseConcurrency(text) {
  if (text === undefined || text === "") return DEFAULT_CONCURRENCY;
  const value = Number(text);
  if (!Number.isInteger(value) || value < 1 || value > MAX_CONCURRENCY)
    throw new Error(
      `DELINO_TRANSLATION_CONCURRENCY must be an integer from 1 to ${MAX_CONCURRENCY}.`,
    );
  return value;
}

// A link above the locale directories, such as a linked `docs/`, passes the
// input checks. Resolve the nearest existing part of a generated output path, so
// that nothing is created or replaced outside the app. `output` names the kind
// of path in the error.
async function assertInsideApp(appRoot, path, output) {
  let existing = path;
  let resolved;
  while (resolved === undefined) {
    try {
      resolved = await realpath(existing);
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
      existing = dirname(existing);
    }
  }
  const inside = relative(appRoot, resolved);
  if (inside === ".." || inside.startsWith(`..${sep}`) || isAbsolute(inside))
    throw new Error(
      `Generated ${output} ${path} resolves outside the app, to ${resolved}. Replace the symbolic link in that path with a regular directory.`,
    );
}

export async function generate(
  project,
  translate,
  lang,
  concurrency = DEFAULT_CONCURRENCY,
) {
  // A lock inside the app protects catalogs and state while other apps translate.
  // It lives next to the files it guards, so processes with different TMPDIR,
  // TMP or TEMP values still exclude each other.
  const lock = join(await realpath(project.root), "i18n/.translation.lock");
  try {
    await mkdir(lock);
  } catch (error) {
    if (error.code === "EEXIST")
      throw new Error(
        `Translation generation is already running for this app. If it stopped unexpectedly, remove ${lock} and retry.`,
      );
    throw error;
  }
  try {
    // Reload after acquiring the lock; callers may have inspected an older state.
    return await generateProject(
      await loadProject(project.root),
      translate,
      lang,
      concurrency,
    );
  } finally {
    await rm(lock, { recursive: true, force: true });
  }
}

async function generateProject(project, translate, lang, concurrency) {
  // Only an omitted target selects every locale; null and "" are unknown languages.
  if (
    lang !== undefined &&
    !project.locales.some(
      (locale) => locale.lang === lang && lang !== project.sourceLang,
    )
  )
    throw new Error("Unknown target language.");
  const { obsolete, pending } = await inspect(project, lang);
  if (obsolete.length) throw new Error(obsolete.join("\n"));
  // Check every output before the first request and the first write.
  const appRoot = await realpath(project.root);
  // Every saved batch writes a message catalog, also a batch of pages.
  // `writeJson` renames a new file into the catalog directory, so that
  // directory decides where each catalog lands.
  if (pending.length)
    await assertInsideApp(
      appRoot,
      join(project.root, "i18n/messages"),
      "message catalog directory",
    );
  for (const { locale, unit } of pending) {
    if (unit.markdown)
      await assertInsideApp(
        appRoot,
        join(project.root, "docs", locale.lang, unit.path),
        "page",
      );
  }
  let count = 0;
  for (const locale of project.locales.filter(
    (locale) =>
      locale.lang !== project.sourceLang &&
      (lang === undefined || locale.lang === lang),
  )) {
    const needed = pending
      .filter((item) => item.locale.lang === locale.lang)
      .map((item) => item.unit);
    if (!needed.length) continue;
    const { messages } = await output(project, locale);
    // Bound each request: one message batch or one Markdown page. Resume completed batches on rerun.
    const messageUnits = needed.filter((unit) => !unit.markdown);
    const batches = [];
    for (let index = 0; index < messageUnits.length; index += 40)
      batches.push(messageUnits.slice(index, index + 40));
    batches.push(
      ...needed.filter((unit) => unit.markdown).map((unit) => [unit]),
    );
    for (let index = 0; index < batches.length; index += concurrency) {
      // Drain each bounded group before writing. Successful peers remain resumable
      // even when another request fails; do not start the next group on failure.
      const group = batches.slice(index, index + concurrency);
      const results = await Promise.allSettled(
        group.map(async (batch) => {
          const input = Object.fromEntries(
            batch.map((unit) => [unit.id, unit.text]),
          );
          const result = await translate(locale, input);
          if (
            !result ||
            Array.isArray(result) ||
            typeof result !== "object" ||
            JSON.stringify(Object.keys(result).sort()) !==
              JSON.stringify(Object.keys(input).sort())
          )
            throw new Error(
              "Translation response keys did not match the requested units.",
            );
          for (const unit of batch)
            validateTranslation(unit.text, result[unit.id], unit.markdown);
          return result;
        }),
      );
      for (const [offset, batch] of group.entries()) {
        if (results[offset].status === "rejected") continue;
        const result = results[offset].value;
        for (const unit of batch) {
          if (unit.markdown) {
            const text = localizeLinks(
              result[unit.id],
              locale.lang,
              project.sourceLang,
              project.preservedRoutes,
            );
            const path = join(project.root, "docs", locale.lang, unit.path);
            await mkdir(dirname(path), { recursive: true });
            await writeFile(path, text.endsWith("\n") ? text : `${text}\n`);
          } else {
            messages[unit.key] = result[unit.id];
          }
          project.state[locale.lang] ??= {};
          project.state[locale.lang][unit.id] = unitFingerprint(unit);
        }
        await writeJson(
          join(project.root, `i18n/messages/${locale.lang}.json`),
          messages,
        );
        await saveState(project, locale.lang);
        count += batch.length;
        console.log(
          JSON.stringify({
            event: "translations_updated",
            language: locale.lang,
            units: batch.length,
          }),
        );
      }
      const failure = results.find((result) => result.status === "rejected");
      if (failure) throw failure.reason;
    }
  }
  return count;
}
