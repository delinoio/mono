// SPDX-License-Identifier: Apache-2.0
//
// Reads the links and anchors of a Markdown document for the repository rules.

// Use the same block parsing as link checks so examples in code stay literal.
export function markdownTaskLines(text) {
  const taskLines = [];
  stripLiteralBlocks(text, { taskLines });
  return taskLines;
}

// Relative Markdown link targets of a document: the destinations of inline
// links and of link reference definitions, without code spans and code blocks.
export function markdownLinks(text) {
  const paragraphs = [];
  // A setext heading must not add a second copy of its links.
  const body = stripLiteralBlocks(text, { paragraphs, setextAsAtx: false });
  // An escape keeps its backtick from opening a code span.
  const prose = body.replace(headingLiteral, (literal) =>
    literal.startsWith("\\") ? literal : "",
  );
  const targets = [...prose.matchAll(inlineLink)].map((match) => match[1]);
  // Definitions stand at the start of a paragraph, one after another.
  for (const lines of paragraphs) {
    const paragraph = lines.join("\n");
    linkDefinitionBlock.lastIndex = 0;
    let definition;
    while ((definition = linkDefinitionBlock.exec(paragraph))) {
      targets.push(definition[1]);
    }
  }
  return targets
    .map((target) => target.replace(/^<(.*)>$/, "$1"))
    .filter((target) => !/^[a-z][a-z0-9+.-]*:/i.test(target));
}

const blockquoteMarker = /^ {0,3}> ?/;
// A list marker with the spaces up to its content.
const listMarker = /^ {0,3}(?:[-+*]|(\d{1,9})[.)])(?: +|$)/;
const thematicBreak = /^ {0,3}([-*_])(?: *\1){2,} *$/;
// A backtick after three backticks makes the line a code span instead.
const fenceOpener = /^ {0,3}(`{3,}(?=[^`]*$)|~{3,})/;
const atxHeading = /^ {0,3}#{1,6}(?: |$)/;
const setextUnderline = /^ {0,3}(?:-+|=+) *$/;
// The lines that make a paragraph something else than the content of a setext
// heading: the delimiter row of a GFM table, a footnote definition and a link
// reference definition.
const tableDelimiter = /^\|?(?: *:?-+:? *(?:\||$))+$/;
const footnoteDefinition = /^\[\^[^\]\s]+\]:/;
const linkDefinition =
  /^\[(?:\\.|[^\[\]\\])+\]: *(?:<[^<>]*>|\S+)(?: +(?:"[^"]*"|'[^']*'|\([^()]*\)))?$/;
// A link reference definition at a position of a paragraph, with its
// destination as the group. The destination and the title can each start on the
// next line. A label that starts with `^` is a footnote.
const linkDefinitionBlock =
  /\[(?!\^)(?:\\.|[^\[\]\\])+\]:[ \t]*\n?[ \t]*(<[^<>\n]*>|[^\s<]\S*)(?:(?:[ \t]+|[ \t]*\n)(?:"[^"]*"|'[^']*'|\([^()]*\)))?[ \t]*(?:\n|$)/y;
// The raw HTML blocks of CommonMark with the line that ends each. Without an
// end pattern a blank line ends the block.
const htmlBlocks = [
  {
    start: /^ {0,3}<(?:pre|script|style|textarea)(?:[ >]|$)/i,
    end: /<\/(?:pre|script|style|textarea)>/i,
  },
  { start: /^ {0,3}<!--/, end: /-->/ },
  { start: /^ {0,3}<\?/, end: /\?>/ },
  { start: /^ {0,3}<![a-z]/i, end: />/ },
  { start: /^ {0,3}<!\[CDATA\[/, end: /\]\]>/ },
  {
    start:
      /^ {0,3}<\/?(?:address|article|aside|base|basefont|blockquote|body|caption|center|col|colgroup|dd|details|dialog|dir|div|dl|dt|fieldset|figcaption|figure|footer|form|frame|frameset|h[1-6]|head|header|hr|html|iframe|legend|li|link|main|menu|menuitem|nav|noframes|ol|optgroup|option|p|param|search|section|summary|table|tbody|td|tfoot|th|thead|title|tr|track|ul)(?: |\/?>|$)/i,
  },
];
// A line with one other complete tag also starts a block, but it cannot
// interrupt a paragraph.
const htmlTagLine = {
  start:
    /^ {0,3}(?:<(?!(?:pre|script|style|textarea)[ />])[a-z][a-z0-9-]*(?: +[a-z_:][\w.:-]*(?: *= *(?:[^ "'=<>`]+|'[^']*'|"[^"]*"))?)* *\/?>|<\/[a-z][a-z0-9-]* *>) *$/i,
};
// The lines that end a paragraph instead of continuing it.
const blockStarts = [
  blockquoteMarker,
  listMarker,
  thematicBreak,
  fenceOpener,
  atxHeading,
  ...htmlBlocks.map((block) => block.start),
];

// The text of a setext heading over these paragraph lines, or "" when an
// underline below them makes no heading.
function setextTitle(lines) {
  if (
    lines.some((line) => footnoteDefinition.test(line)) ||
    lines.some(
      (line, i) => i && line.includes("|") && tableDelimiter.test(line),
    )
  ) {
    return "";
  }
  let start = 0;
  while (start < lines.length && linkDefinition.test(lines[start])) start += 1;
  // GitHub drops the line breaks of a heading from its anchor.
  return lines.slice(start).join("");
}

// Removes fenced and indented code blocks, indents raw HTML lines so that they
// keep their anchors but define no heading, and adds an ATX line before each
// top-level setext heading. A closing fence repeats the
// opening character at least as often. A fenced block without one runs to the
// end of its list item or blockquote, and otherwise of the document. Only as
// much of the CommonMark block structure is tracked as decides those
// boundaries. `paragraphs` receives the lines of each paragraph without their
// container markers.
function stripLiteralBlocks(
  text,
  { paragraphs = [], setextAsAtx = true, taskLines } = {},
) {
  const kept = [];
  // The open containers, outermost first: 0 for a blockquote, otherwise the
  // content column of a list item.
  const containers = [];
  let fence = null;
  let html = null;
  let paragraph = false;
  // Whether the innermost list item has no content yet.
  let emptyItem = false;
  // The lines of the open paragraph, and where it starts in `kept`.
  let title = [];
  let titleStart = 0;
  const lines = text.split(/\r?\n/);
  // GitHub renders front matter as a table, so no line in it is underlined.
  const frontMatterEnd =
    /^--- *$/.test(lines[0]) && lines[1]?.trim()
      ? lines.findIndex((line, i) => i > 0 && /^--- *$/.test(line))
      : -1;
  for (const [index, line] of lines.entries()) {
    // Tabs advance to the next multiple of four columns.
    let rest = line.replace(/([^\t]*)\t/g, (_, before) =>
      before.padEnd(before.length + 4 - (before.length % 4)),
    );
    // Such an item ends at a blank line.
    if (emptyItem && rest.trim() === "") containers.pop();
    emptyItem = false;
    let matched = 0;
    for (const column of containers) {
      if (column === 0) {
        const marker = blockquoteMarker.exec(rest);
        if (!marker) break;
        rest = rest.slice(marker[0].length);
      } else {
        if (rest.trim() !== "" && rest.search(/\S/) < column) break;
        rest = rest.slice(column);
      }
      matched += 1;
    }
    if (matched < containers.length) {
      // A plain line continues the paragraph of a container without its
      // marker or indentation.
      if (
        paragraph &&
        rest.trim() !== "" &&
        !blockStarts.some((pattern) => pattern.test(rest))
      ) {
        title.push(rest.trim());
        kept.push(line);
        continue;
      }
      containers.length = matched;
      fence = null;
      html = null;
      paragraph = false;
    }
    if (fence) {
      const close = /^ {0,3}(`{3,}|~{3,}) *$/.exec(rest)?.[1];
      if (close?.startsWith(fence)) fence = null;
      continue;
    }
    if (html) {
      // A fence-like line in raw HTML opens nothing.
      if (html.end ? html.end.test(rest) : rest.trim() === "") html = null;
      kept.push(` ${line}`);
      continue;
    }
    let listItem = false;
    // Containers that start on this line, in any order of nesting.
    for (;;) {
      const quote = blockquoteMarker.exec(rest);
      if (quote) {
        containers.push(0);
        rest = rest.slice(quote[0].length);
      } else {
        const item = !thematicBreak.test(rest) && listMarker.exec(rest);
        if (!item) break;
        listItem = true;
        const [prefix, number] = item;
        const empty = prefix.length === rest.length;
        // Neither an empty item nor a list from another number than 1 can
        // interrupt a paragraph.
        if (paragraph && (empty || (number && Number(number) !== 1))) break;
        // After five or more spaces the content is indented code, which
        // starts one column after the marker.
        const markerEnd = prefix.trimEnd().length;
        const column =
          empty || prefix.length - markerEnd > 4
            ? markerEnd + 1
            : prefix.length;
        containers.push(column);
        rest = rest.slice(column);
        emptyItem = empty;
      }
      paragraph = false;
    }
    const opener = fenceOpener.exec(rest)?.[1];
    if (opener) {
      fence = opener;
      paragraph = false;
      continue;
    }
    if (!paragraph && /^ {4}/.test(rest) && rest.trim() !== "") continue;
    const block =
      htmlBlocks.find(({ start }) => start.test(rest)) ??
      (!paragraph && htmlTagLine.start.test(rest) ? htmlTagLine : null);
    if (block) {
      html = block.end?.test(rest) ? null : block;
      paragraph = false;
      kept.push(line);
      continue;
    }
    if (
      taskLines &&
      ((listItem && /^ {0,3}\[ \](?: |$)/.test(rest)) ||
        /^ {0,3}(?:#{1,6} +)?(?:TODOs?|FIXME)(?:\s*:|\s*$)/i.test(rest))
    ) {
      taskLines.push(index + 1);
    }
    if (!paragraph) {
      title = [];
      paragraphs.push(title);
      titleStart = kept.length;
    }
    const underline = paragraph && setextUnderline.test(rest);
    // Like the ATX headings, only headings outside lists and blockquotes count.
    if (
      setextAsAtx &&
      underline &&
      containers.length === 0 &&
      index > frontMatterEnd
    ) {
      const heading = setextTitle(title);
      // The closing `#` keeps a `#` at the end of the text.
      if (heading) kept.splice(titleStart, 0, `# ${heading} #`);
    }
    title.push(rest.trim());
    paragraph =
      rest.trim() !== "" &&
      !underline &&
      !atxHeading.test(rest) &&
      !thematicBreak.test(rest);
    // Up to three spaces can precede an ATX heading. Remove them here, where
    // the containers are known, so that a heading that is indented only as the
    // content of a list item still does not count.
    const indentedHeading =
      containers.length === 0 &&
      index > frontMatterEnd &&
      atxHeading.test(rest);
    kept.push(indentedHeading ? line.replace(/^ +/, "") : line);
  }
  return kept.join("\n");
}

// A backslash escape, a code span or a backtick run that opens none. Their
// content is never link syntax.
const headingLiteral = /\\[!-/:-@[-`{-~]|(`+)(?:.*?[^`]\1(?!`))?/g;
// One character of a bare destination, or a group in balanced parentheses, to
// the three levels of nesting that CommonMark requires at least.
let destinationPart = String.raw`(?:\\\S|[^\s()\\])`;
for (let level = 0; level < 3; level += 1) {
  destinationPart = String.raw`(?:\\\S|[^\s()\\]|\(${destinationPart}*\))`;
}
// An inline destination with an optional title, in its parentheses. The group
// is the destination, which is bare or stands in angle brackets.
const linkDestination = String.raw`\(\s*(<[^<>\n]*>|(?!<)${destinationPart}*)(?:\s+(?:"[^"]*"|'[^']*'|\([^()]*\)))?\s*\)`;
const inlineLink = new RegExp(String.raw`\]${linkDestination}`, "g");
const headingImage = new RegExp(
  String.raw`!\[(?:[^\[\]]|\[[^\[\]]*\])*\]${linkDestination}`,
  "g",
);
// Links do not nest: in `[[a](b)](c)` only the inner one is a link.
const headingLink = new RegExp(
  String.raw`\[((?:[^\[\]]|\[[^\[\]]*\](?!\())*)\]${linkDestination}`,
  "g",
);

// The source of a heading with every inline link reduced to its link text and
// every image removed, as GitHub builds the anchor from the rendered text,
// which holds no alternative text of images.
function withoutLinkSyntax(heading) {
  const literals = [];
  return heading
    .replace(headingLiteral, (literal) => `\0${literals.push(literal) - 1}\0`)
    .replace(headingImage, "")
    .replace(headingLink, "$1")
    .replace(/\0(\d+)\0/g, (_, index) => literals[index]);
}

// GitHub heading anchors plus explicit HTML anchors of a document.
export function markdownAnchors(text) {
  const anchors = new Set();
  // Every taken heading anchor, with the last number tried for it as a base.
  const counts = new Map();
  const body = stripLiteralBlocks(text);
  for (const match of body.matchAll(/^#{1,6}\s+(.*?)\s*#*\s*$/gm)) {
    const slug = withoutLinkSyntax(match[1].trim())
      .toLowerCase()
      .replace(/<[^>]+>/g, "")
      .replace(/[^\p{L}\p{N}\s_-]/gu, "")
      .replace(/\s/g, "-");
    // Number the heading until the anchor is free, as GitHub does: an earlier
    // heading can already own the slug or one of its numbered variants.
    let anchor = slug;
    while (counts.has(anchor)) {
      const count = counts.get(slug) + 1;
      counts.set(slug, count);
      anchor = `${slug}-${count}`;
    }
    counts.set(anchor, 0);
    anchors.add(anchor);
  }
  // HTML tag and attribute names ignore case, and either quote can hold the
  // value.
  for (const match of body.matchAll(
    /<a\s+(?:name|id)=(?:"([^"]+)"|'([^']+)')/gi,
  )) {
    anchors.add(match[1] ?? match[2]);
  }
  return anchors;
}
