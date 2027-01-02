// SPDX-License-Identifier: Apache-2.0
import yaml from "js-yaml";

const LINK_WHITESPACE = /^[ \t]*(?:\r?\n[ \t]*)?/u;
const ANGLE_DESTINATION = /^<(?:\\[\\<>]|\\(?![\\<>])|[^\\<>\r\n])*>/u;
// A link title can continue on the next line but never holds a blank line
// (CommonMark): the paragraph ends there, so the sequence is neither a title nor
// part of a definition or inline link. A line with only block quote markers is
// blank inside its quote.
const TITLE_LINE_BREAK = String.raw`(?:\r\n|\r(?!\n)|\n)(?![ \t]*(?:>[ \t]*)*(?:[\r\n]|$))`;
const LINK_TITLE = new RegExp(
  String.raw`^(?:"(?:\\.|[^"\\\r\n]|${TITLE_LINE_BREAK})*"|'(?:\\.|[^'\\\r\n]|${TITLE_LINE_BREAK})*'|\((?:\\.|[^()\\\r\n]|${TITLE_LINE_BREAK})*\))`,
  "u",
);

// The end of the resource whitespace at `offset`: spaces and tabs, then at most
// one line break and the spaces and tabs of the next line. Inside a block
// container, the next line starts with the container markers that the block
// scan consumed (`> ` of a block quote, the indentation of a list item).
// `prefixes` maps the start of such a continuation line to the end of its
// consumed markers, and only those markers are skipped, so a `>` that no block
// consumed stays text. The map holds offsets of the full document; `base` is
// the document offset of `text[0]`.
function skipResourceWhitespace(text, offset, prefixes, base) {
  const whitespace = LINK_WHITESPACE;
  const match = text.slice(offset).match(whitespace)[0];
  if (!prefixes || !/[\r\n]/u.test(match)) return offset + match.length;
  // The line break is the first one after the leading blanks.
  const lineStart = offset + match.search(/\n/u) + 1;
  const prefixEnd = prefixes.get(base + lineStart);
  if (prefixEnd === undefined) return offset + match.length;
  const next = prefixEnd - base;
  return next + text.slice(next).match(/^[ \t]*/u)[0].length;
}

// The offset follows `](`. The destination span excludes angle delimiters
// and the title. The closing index points to the final parenthesis.
// `prefixes` and `base` are optional: see `skipResourceWhitespace`.
export function scanInlineLinkDestination(text, offset, prefixes, base = 0) {
  const start = skipResourceWhitespace(text, offset, prefixes, base);
  let end = start;
  let destinationStart = start;
  let destinationEnd;

  if (text[start] === "<") {
    const enclosed = text.slice(start).match(ANGLE_DESTINATION);
    if (!enclosed) return null;
    end += enclosed[0].length;
    destinationStart++;
    destinationEnd = end - 1;
  } else {
    let depth = 0;
    for (; end < text.length; end++) {
      const char = text[end];
      if (char === "\\" && /[()\\]/u.test(text[end + 1] ?? "")) {
        end++;
      } else if (char === "(") {
        depth++;
      } else if (char === ")") {
        if (depth === 0) break;
        depth--;
      } else if (/[\x00-\x20\x7f]/u.test(char)) {
        break;
      }
    }
    if (depth !== 0) return null;
    destinationEnd = end;
  }

  let close = skipResourceWhitespace(text, end, prefixes, base);
  if (close > end && text[close] !== ")") {
    const title = text.slice(close).match(LINK_TITLE);
    if (!title) return null;
    close += title[0].length;
    close = skipResourceWhitespace(text, close, prefixes, base);
  }
  return text[close] === ")"
    ? { start: destinationStart, end: destinationEnd, close }
    : null;
}

// The container markers and indentation in front of a reference definition's
// label. The block scan decides which lines can start a definition, so the
// prefix itself accepts any indentation: a list item's continuation lines are
// indented by the item's content offset (`10. ` is four columns wide, `1.  `
// four, a nested item adds its parent's indentation). The prefix match ends
// before the opening bracket of the label.
const DEFINITION_PREFIX =
  /(?:[ \t]*>[ \t]?|[ \t]*(?:[-+*]|[0-9]{1,9}[.)])[ \t]+)*[ \t]*(?=\[)/uy;

// The prefix match of a definition candidate that starts at `offset`, the
// start of a line that `scanMarkdown` reports in `definitionStarts`.
export function definitionPrefixAt(text, offset) {
  DEFINITION_PREFIX.lastIndex = offset;
  const prefix = DEFINITION_PREFIX.exec(text);
  if (prefix) prefix.index = offset;
  return prefix;
}

// A definition inside block quotes repeats each quote marker (or omits it, as
// a lazy continuation) on the lines that continue its label, destination and
// title. The patterns depend on the quote depth of the definition's first
// line, and each stays unanchored for a sticky or anchored use.
const definitionPatterns = new Map();
function definitionPatternsFor(depth) {
  let patterns = definitionPatterns.get(depth);
  if (!patterns) {
    // The prefix of a continuation line after its line break.
    const lineStart = `[ \\t]*(?:>[ \\t]*){0,${depth}}`;
    patterns = {
      // A label spans lines but never a blank line. The line break branch must
      // not consume the next line's prefix: the character class already takes
      // spaces, tabs and `>`, and a second way to take them makes a failed
      // match try every split, which is exponential in the number of lines.
      label: new RegExp(
        `\\[((?:\\\\[\\s\\S]|[^\\[\\]\\\\\\r\\n]|\\r?\\n(?![ \\t]*(?:>[ \\t]*)*(?:[\\r\\n]|$)))+)\\]:[ \\t]*(?:\\r?\\n${lineStart})?`,
        "uy",
      ),
      lineBreak: new RegExp(`\\r?\\n${lineStart}`, "gu"),
      gap: new RegExp(`^[ \\t]*(?:\\r?\\n${lineStart})?`, "u"),
    };
    definitionPatterns.set(depth, patterns);
  }
  return patterns;
}

// Whether the unescaped parentheses of a bare destination balance.
function hasBalancedParentheses(destination) {
  let depth = 0;
  for (let i = 0; i < destination.length; i++) {
    const char = destination[i];
    if (char === "\\" && /[()\\]/u.test(destination[i + 1] ?? "")) {
      i++;
    } else if (char === "(") {
      depth++;
    } else if (char === ")" && --depth < 0) {
      return false;
    }
  }
  return depth === 0;
}

// A GFM footnote label: `^` followed by text without whitespace.
const footnoteLabel = /^\^\S+$/u;

// Reads one link reference definition whose prefix match is `prefix` (a
// match of DEFINITION_PREFIX), bounded to `limit`, the end of the block that
// starts the definition. The result keeps original offsets: `start` is the
// line start of the definition, including its container markers, `end`
// follows the title (or the destination) and `labelText` is normalized across
// the label's lines. A label or destination on a line after the block end
// does not form a definition; a title that crosses the block end is dropped
// when it began on a later line, and the destination-only definition stays.
// Returns undefined when the text is not a definition. A GFM footnote
// definition (`[^label]: text`, a label that starts with `^` and holds no
// whitespace) is not a link reference definition: its text is paragraph
// prose, so the first word is no destination, and the inline links in its
// text are scanned as in any paragraph.
export function readReferenceDefinition(text, prefix, limit = text.length) {
  const definition = parseReferenceDefinition(text, prefix);
  return definition && boundReferenceDefinition(text, definition, limit);
}

// Parses one link reference definition against all of `text`.
// `titleOnLaterLine` records whether a title began on a line after the
// destination, so that a block boundary can drop the title and keep the
// destination-only definition.
function parseReferenceDefinition(text, prefix) {
  const depth = prefix[0].split(">").length - 1;
  const { label, lineBreak, gap: gapPattern } = definitionPatternsFor(depth);
  label.lastIndex = prefix.index + prefix[0].length;
  const match = label.exec(text);
  if (!match) return;
  const labelText = match[1].replace(lineBreak, " ");
  if (!labelText.trim() || footnoteLabel.test(labelText)) return;
  const bodyStart = label.lastIndex;
  const rest = text.slice(bodyStart);
  const enclosed = rest.match(ANGLE_DESTINATION);
  const bare = enclosed ?? rest.match(/^\S+/u);
  if (!bare) return;
  // CommonMark: a bare destination cannot start with `<` (an unclosed angle
  // destination is no destination at all), and its unescaped parentheses must
  // balance. Otherwise the line is paragraph prose and no definition.
  if (
    !enclosed &&
    (bare[0].startsWith("<") || !hasBalancedParentheses(bare[0]))
  )
    return;
  const destinationStart = bodyStart + (enclosed ? 1 : 0);
  const destinationEnd = bodyStart + bare[0].length - (enclosed ? 1 : 0);
  let end = destinationEnd + (enclosed ? 1 : 0);
  const gap = text.slice(end).match(gapPattern)[0];
  const title = gap && text.slice(end + gap.length).match(LINK_TITLE);
  const lineEnd = /^[ \t]*(?=\r?\n|$)/u;
  const trailing =
    title && text.slice(end + gap.length + title[0].length).match(lineEnd);
  let titleOnLaterLine = false;
  if (trailing) {
    titleOnLaterLine = /[\r\n]/u.test(gap);
    end += gap.length + title[0].length + trailing[0].length;
  } else {
    // A destination-only definition covers the trailing spaces and tabs of
    // its line too, so that the next definition starts on the line after
    // `end` as it does after a title.
    const destinationOnly = text.slice(end).match(lineEnd);
    // Prose after the destination, or after a title that began on the
    // destination line, means the line is a paragraph, not a definition
    // (CommonMark). A title that begins on a later line and fails to end its
    // line is dropped and the destination-only definition stays.
    if (!destinationOnly) return;
    end += destinationOnly[0].length;
  }
  return {
    labelText,
    start: prefix.index,
    end,
    destinationStart,
    destinationEnd,
    angle: Boolean(enclosed),
    titleOnLaterLine,
  };
}

const trailingHorizontalSpace = /[ \t]*/uy;

// Bounds a parsed definition to `limit`. A title that began on the
// destination line and crosses `limit` makes the line paragraph prose; a
// title that began on a later line is dropped and the destination-only
// definition stays.
function boundReferenceDefinition(text, definition, limit) {
  const { destinationStart, destinationEnd, angle } = definition;
  const bodyStart = destinationStart - (angle ? 1 : 0);
  const destinationBoundary = destinationEnd + (angle ? 1 : 0);
  if (bodyStart > limit || destinationBoundary > limit) return;
  const { titleOnLaterLine, ...bounded } = definition;
  if (bounded.end <= limit) return bounded;
  if (!titleOnLaterLine) return;
  trailingHorizontalSpace.lastIndex = destinationBoundary;
  const trailing = trailingHorizontalSpace.exec(text)[0].length;
  return {
    ...bounded,
    end: Math.min(destinationBoundary + trailing, limit),
  };
}

const quoteMarker = /^ {0,3}> ?/u;
const listMarker = /^ {0,3}([-+*]|[0-9]{1,9}[.)])(?: {1,4}(?! )| |$)/u;
const thematicBreak = /^ {0,3}(?:(?:- *){3,}|(?:\* *){3,}|(?:_ *){3,})$/u;
const atxHeading = /^ {0,3}(#{1,6})(?= |$)/u;
const setextUnderline = /^ {0,3}(=+|-+) *$/u;
const blankLine = /^ *$/u;
// A line, after its container markers and list item indentation, that opens a
// link label. The paragraph records these line starts as the places where a
// definition can begin. On the line that starts a paragraph, at most three
// columns can remain: four or more make indented code.
const definitionLine = /^ {0,3}\[/u;
// A paragraph continuation line cannot start indented code, and the parser
// drops all of its indentation. It can thus open a definition at any
// indentation, but only after another definition: the definition readers accept
// it only when the previous definition ends on the line before it.
const continuationDefinitionLine = /^ *\[/u;
const commentStart = /^ {0,3}<!--/u;
// CommonMark HTML blocks other than comments (type 2). The scan tracks them
// only to find where they end, because their lines are raw HTML: a fence
// marker, a heading or a link inside one is literal text.
//   type 1: a `pre`, `script`, `style` or `textarea` open tag, up to the line
//     that contains any of their closing tags;
//   type 3: `<?`, up to the line that contains `?>` (`<?>` ends at once);
//   type 4: `<!` and a letter, up to the line that contains `>`;
//   type 5: `<![CDATA[`, up to the line that contains `]]>`;
//   type 6: an open or closing tag of a block-level name, up to a blank line;
//   type 7: a complete open or closing tag alone on its line, up to a blank
//     line. Type 7 cannot interrupt a paragraph.
const rawHtmlEnd = /<\/(?:pre|script|style|textarea)>/iu;
const BLOCK_TAG_NAMES = [
  ...["address", "article", "aside", "base", "basefont", "blockquote", "body"],
  ...["caption", "center", "col", "colgroup", "dd", "details", "dialog", "dir"],
  ...["div", "dl", "dt", "fieldset", "figcaption", "figure", "footer", "form"],
  ...["frame", "frameset", "h1", "h2", "h3", "h4", "h5", "h6", "head"],
  ...["header", "hr", "html", "iframe", "legend", "li", "link", "main", "menu"],
  ...["menuitem", "nav", "noframes", "ol", "optgroup", "option", "p", "param"],
  ...["search", "section", "summary", "table", "tbody", "td", "tfoot", "th"],
  ...["thead", "title", "tr", "track", "ul"],
];
const HTML_BLOCK_STARTS = [
  {
    start: /^ {0,3}<(?:pre|script|style|textarea)(?:[ \t>]|$)/iu,
    end: rawHtmlEnd,
  },
  { start: /^ {0,3}<\?/u, end: /\?>/u },
  { start: /^ {0,3}<!(?=[A-Za-z])/u, end: />/u },
  { start: /^ {0,3}<!\[CDATA\[/u, end: /\]\]>/u },
  {
    start: new RegExp(
      `^ {0,3}</?(?:${BLOCK_TAG_NAMES.join("|")})(?:[ \\t]|/?>|$)`,
      "iu",
    ),
  },
];

// The HTML block that a line of `content` (after its container markers)
// starts, or undefined. The result holds the `end` pattern that a line of the
// block matches to close it (undefined: a blank line closes it); the start
// line is tested too. A paragraph is not interrupted by a type 7 block.
function htmlBlockStart(content, interruptsParagraph) {
  for (const { start, end } of HTML_BLOCK_STARTS) {
    if (start.test(content)) return { end };
  }
  if (!interruptsParagraph && HTML_BLOCK_TYPE_7.test(content)) return {};
}

const openingFence = /^ {0,3}(`{3,}|~{3,})([^\r\n]*)$/u;
const closingFence = /^ {0,3}(`{3,}|~{3,}) *$/u;

function expandTabs(line) {
  let added = 0;
  return line.replace(/\t/gu, (_tab, offset) => {
    const width = 4 - ((offset + added) % 4);
    added += width - 1;
    return " ".repeat(width);
  });
}

// The offset in `line` where the first `columns` columns of its tab-expanded
// form end. A tab that straddles the boundary is included whole: only blanks
// follow a consumed container marker, and the link scanner skips them.
function columnOffset(line, columns) {
  let column = 0;
  let offset = 0;
  while (offset < line.length && column < columns) {
    column += line[offset] === "\t" ? 4 - (column % 4) : 1;
    offset++;
  }
  return offset;
}

function openingContainer(content, inParagraph) {
  const quote = content.match(quoteMarker);
  if (quote) return { width: quote[0].length, indent: 0 };
  if (thematicBreak.test(content)) return;
  const list = content.match(listMarker);
  if (!list) return;
  const [prefix, marker] = list;
  const empty = blankLine.test(content.slice(prefix.length));
  if (
    inParagraph &&
    (empty || (/^[0-9]/u.test(marker) && !/^1[.)]$/u.test(marker)))
  )
    return;
  return {
    width: prefix.length,
    indent: empty ? prefix.trimEnd().length + 1 : prefix.length,
    empty,
  };
}

function fenceMarker(content) {
  const match = content.match(openingFence);
  if (!match) return;
  const [, marker, info] = match;
  if (marker[0] !== "`" || !info.includes("`")) return marker;
}

function* markdownBlocks(text, bodyStart) {
  const containers = [];
  let emptyItemDepth;
  let block;

  for (const { 0: rawLine, index } of text
    .slice(bodyStart)
    .matchAll(/[^\r\n]*(?:\r\n|[\r\n])|[^\r\n]+$/gu)) {
    const start = bodyStart + index;
    const line = rawLine.replace(/[\r\n]+$/u, "");
    const end = start + line.length;
    const expanded = expandTabs(line);
    let content = expanded;

    // List continuations consume their marker width. Quotes require a marker
    // on each line of a code or comment block, even on blank lines.
    let depth = 0;
    for (const indent of containers) {
      if (indent === 0) {
        const quote = content.match(quoteMarker);
        if (!quote) break;
        content = content.slice(quote[0].length);
      } else {
        if (blankLine.test(content)) {
          // A blank line after an empty list marker ends that item.
          if (depth === emptyItemDepth) break;
        } else if (!content.startsWith(" ".repeat(indent))) {
          break;
        }
        content = content.slice(indent);
      }
      depth++;
    }

    emptyItemDepth = undefined;
    const sameContainer = depth === containers.length;
    // An indented line after an underline-shaped table row (`===`) is code,
    // not one more line of the paragraph.
    if (
      sameContainer &&
      block?.kind === "paragraph" &&
      block.underlineRow === block.end &&
      content.startsWith("    ")
    ) {
      yield block;
      block = undefined;
    }
    const paragraph = block?.kind === "paragraph";
    const inParagraph = paragraph && sameContainer;
    const blank = blankLine.test(content);
    const indented = content.startsWith("    ");
    if (sameContainer && block?.kind === "fence") {
      block.end = end;
      const closing = content.match(closingFence)?.[1];
      if (
        closing?.[0] === block.marker[0] &&
        closing.length >= block.marker.length
      ) {
        yield block;
        block = undefined;
      }
      continue;
    }
    if (sameContainer && block?.kind === "comment") {
      block.end = end;
      if (content.includes("-->")) {
        yield block;
        block = undefined;
      }
      continue;
    }
    if (sameContainer && block?.kind === "rawHtml") {
      // Without an end pattern, a blank line closes the block and stays out of
      // its range.
      if (block.endPattern || !blank) block.end = end;
      if (block.endPattern ? block.endPattern.test(content) : blank) {
        yield block;
        block = undefined;
      }
      continue;
    }
    if (
      sameContainer &&
      block?.kind === "indentedCode" &&
      (blank || indented)
    ) {
      // Keep internal blank lines and leave trailing blanks outside the range.
      if (!blank) block.end = end;
      continue;
    }

    // An underline belongs to a paragraph only within the same container.
    // It takes precedence over a list marker or thematic break there.
    // A paragraph that holds only reference definitions has no text for an
    // underline to turn into a heading: the definitions are consumed as block
    // syntax, so `---` after them is a thematic break and `===` is a new
    // paragraph.
    // Table rows are no heading text either. After them, `---` is a thematic
    // break, `===` is one more row and an empty list marker opens a list item.
    const underline = inParagraph && content.match(setextUnderline);
    let afterTable = false;
    if (underline) {
      const { textStart, table } = setextText(text, block);
      if (textStart !== undefined) {
        const level = underline[1][0] === "=" ? 1 : 2;
        yield { ...block, level, textStart };
        block = undefined;
        continue;
      }
      afterTable = table;
    }

    let container = openingContainer(content, inParagraph && !afterTable);
    if (
      paragraph &&
      !blank &&
      !container &&
      !atxHeading.test(content) &&
      !fenceMarker(content) &&
      !commentStart.test(content) &&
      !htmlBlockStart(content, true) &&
      !thematicBreak.test(content)
    ) {
      // A paragraph can continue on an indented line or without all of its
      // container markers. Keep its original container for the next line.
      block.end = end;
      if (afterTable) block.underlineRow = end;
      if (continuationDefinitionLine.test(content))
        block.definitions.push(start);
      // The table scan needs to know these lines.
      if (!sameContainer) block.lazyLines.add(start);
      // A quote marker is missing, so this line left the block quote.
      if (containers.slice(depth).includes(0)) block.quoteLazyLines.add(start);
      if (indented) block.indentedLines.add(start);
      // The container markers that this line consumed: an inline link can
      // continue here, and they are not part of its text.
      block.prefixes.set(
        start,
        start + columnOffset(line, expanded.length - content.length),
      );
      continue;
    }

    if (block) yield block;
    block = undefined;
    containers.length = depth;

    // One line can introduce several containers, for example "- > ```".
    while (container) {
      if (container.empty) emptyItemDepth = containers.length;
      containers.push(container.indent);
      content = content.slice(container.width);
      container = openingContainer(content, false);
    }

    if (blankLine.test(content) || thematicBreak.test(content)) continue;
    if (content.startsWith("    ")) {
      block = { kind: "indentedCode", start, end };
      continue;
    }
    if (commentStart.test(content)) {
      // The block runs to the end of the line that holds `-->`, including any
      // text after the closing delimiter on that line.
      block = { kind: "comment", start, end };
      if (content.includes("-->")) {
        yield block;
        block = undefined;
      }
      continue;
    }
    const html = htmlBlockStart(content, false);
    if (html) {
      block = { kind: "rawHtml", endPattern: html.end, start, end };
      if (html.end?.test(content)) {
        yield block;
        block = undefined;
      }
      continue;
    }
    const marker = fenceMarker(content);
    if (marker) {
      block = { kind: "fence", marker, start, end };
      continue;
    }
    const heading = content.match(atxHeading);
    if (heading) {
      yield { kind: "heading", level: heading[1].length, start, end };
      continue;
    }
    block = {
      kind: "paragraph",
      start,
      end,
      definitions: definitionLine.test(content) ? [start] : [],
      lazyLines: new Set(),
      quoteLazyLines: new Set(),
      indentedLines: new Set(),
      prefixes: new Map(),
    };
  }
  if (block) yield block;
}

// An inline HTML open or closing tag as CommonMark defines it. Attribute
// values may be quoted and may contain backticks. Whitespace between the parts
// may include one line ending, and a paragraph never holds a blank line.
const HTML_WHITESPACE = "[ \\t\\r\\n]";
const HTML_ATTRIBUTE = [
  `${HTML_WHITESPACE}+[A-Za-z_:][A-Za-z0-9_.:-]*`,
  `(?:${HTML_WHITESPACE}*=${HTML_WHITESPACE}*`,
  `(?:[^ \\t\\r\\n"'=<>\`]+|'[^']*'|"[^"]*"))?`,
].join("");
// An inline HTML comment as CommonMark defines it: `<!-->`, `<!--->` or
// `<!--`, any text without `-->` and `-->`.
const HTML_COMMENT = /<!--(?:-?>|[\s\S]*?-->)/uy;
export const HTML_TAG = new RegExp(
  `<(?:[A-Za-z][A-Za-z0-9-]*(?:${HTML_ATTRIBUTE})*${HTML_WHITESPACE}*/?>|/[A-Za-z][A-Za-z0-9-]*${HTML_WHITESPACE}*>)`,
  "uy",
);

// HTML block type 7: a complete open or closing tag alone on its line. The
// line is a single line, so a tag that spans lines never matches.
const HTML_BLOCK_TYPE_7 = new RegExp(
  `^ {0,3}(?:${HTML_TAG.source})[ \\t]*$`,
  "u",
);

// CommonMark angle-bracket autolinks. A URI autolink is a scheme of 2 to 32
// characters (a letter, then letters, digits, `+`, `.` or `-`), a colon and
// any characters except whitespace, control characters, `<` and `>`. An email
// autolink is the HTML5 email address grammar. The scanner treats both forms
// as one protected destination whatever the scheme, so a translation cannot
// change, drop or duplicate an address or a `mailto:` or other URI target.
export const ANGLE_AUTOLINK = new RegExp(
  "<(?:" +
    "[A-Za-z][A-Za-z0-9+.-]{1,31}:[^\\s\\x00-\\x1f<>]*" +
    "|[A-Za-z0-9.!#$%&'*+/=?^_`{|}~-]+@[A-Za-z0-9]" +
    "(?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?" +
    "(?:\\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*" +
    ")>",
  "u",
);
const ANGLE_AUTOLINK_AT = new RegExp(ANGLE_AUTOLINK.source, "uy");

// Backtick runs pair as CommonMark code spans, which bind tighter than link
// syntax. Raw HTML tags and angle-bracket autolinks bind just as tightly (an
// autolink destination can hold a backtick). Between runs, an HTML tag or an
// autolink is skipped whole, and so is a `](` that closes a bracket pair and forms a valid
// inline link (its destination and title), so a backtick there never opens or
// closes a span. A run that follows a skipped region still pairs normally; a
// span that starts before such a region keeps its precedence, as in CommonMark.
// The bracket stack ignores escaped brackets and deactivates earlier `[`
// openers when a link forms (an `![` opener stays active, because an image can
// contain a link), and brackets inside spans are never scanned.
function scanInlineCode(text, start, end, ranges, prefixes) {
  const paragraph = text.slice(start, end);
  const runs = [...paragraph.matchAll(/`+/gu)];
  const nextByLength = new Map();
  const spans = new Array(runs.length);
  for (let index = runs.length - 1; index >= 0; index--) {
    const { 0: run, index: offset } = runs[index];
    let escapeStart = offset;
    while (paragraph[escapeStart - 1] === "\\") escapeStart--;
    // Outside a span, a backslash escapes just the first backtick.
    // Inside a span, the full run can close it even after a backslash.
    const escaped = (offset - escapeStart) % 2;
    const closeIndex = nextByLength.get(run.length - escaped);
    if (closeIndex !== undefined)
      spans[index] = { offset: offset + escaped, closeIndex };
    nextByLength.set(run.length, index);
  }

  let index = 0;
  let cursor = 0;
  let openers = [];
  while (index < runs.length) {
    const { 0: run, index: offset } = runs[index];
    if (offset < cursor) {
      index++;
      continue;
    }
    let skipEnd;
    for (let position = cursor; position < offset && skipEnd === undefined;) {
      const char = paragraph[position];
      if (char === "\\") {
        position += 2;
        continue;
      }
      if (char === "!" && paragraph[position + 1] === "[") {
        openers.push({ image: true, active: true });
        position += 2;
        continue;
      }
      if (char === "[") {
        openers.push({ image: false, active: true });
      } else if (char === "]") {
        const opener = openers.pop();
        if (opener?.active && paragraph[position + 1] === "(") {
          const link = scanInlineLinkDestination(
            paragraph,
            position + 2,
            prefixes,
            start,
          );
          if (link) {
            if (!opener.image)
              for (const pending of openers)
                if (!pending.image) pending.active = false;
            skipEnd = link.close + 1;
          }
        }
      } else if (char === "<") {
        HTML_COMMENT.lastIndex = position;
        HTML_TAG.lastIndex = position;
        ANGLE_AUTOLINK_AT.lastIndex = position;
        const tag =
          HTML_COMMENT.exec(paragraph) ??
          HTML_TAG.exec(paragraph) ??
          ANGLE_AUTOLINK_AT.exec(paragraph);
        if (tag) skipEnd = position + tag[0].length;
      }
      position++;
    }
    if (skipEnd !== undefined) {
      cursor = skipEnd;
      continue;
    }
    const span = spans[index];
    if (!span) {
      cursor = offset + run.length;
      index++;
      continue;
    }
    const close = runs[span.closeIndex];
    ranges.push({
      start: start + span.offset,
      end: start + close.index + close[0].length,
      block: false,
    });
    cursor = close.index + close[0].length;
    index = span.closeIndex + 1;
  }
}

// GFM tables. A table is a paragraph's header row, a delimiter row with the
// same number of cells and the rows after them. The delimiter row needs a `|`
// or a `:`, so a one-column table can have no pipe in its header row, its
// delimiter row (`:---`) or both. A table can interrupt a paragraph. A line
// indented by four or more columns is no header row, a lazy or indented line is
// no delimiter row, and the rows run to the next such line or to the end of the
// block. A code span never spans two cells or two rows, so the inline scan runs
// once per cell. The cells of a row split at each `|` that no odd run of
// backslashes escapes, also inside backticks; the outer pipes of a row are
// optional and their lines can start with block quote markers or a list item
// marker.
const tableLinePrefix =
  /(?: {0,3}>[ \t]?| {0,3}(?:[-+*]|[0-9]{1,9}[.)])[ \t]+)* */uy;

function isEscaped(text, offset) {
  let escapeStart = offset;
  while (text[escapeStart - 1] === "\\") escapeStart--;
  return (offset - escapeStart) % 2 === 1;
}

// The original offsets of each cell of the line, without the pipes.
function tableCells(text, lineStart, lineEnd) {
  tableLinePrefix.lastIndex = lineStart;
  let start = lineStart + tableLinePrefix.exec(text)[0].length;
  let end = lineEnd;
  while (end > start && /[ \t]/u.test(text[end - 1])) end--;
  if (text[start] === "|") start++;
  if (end > start && text[end - 1] === "|" && !isEscaped(text, end - 1)) end--;
  const cells = [];
  let cellStart = start;
  for (let position = start; position < end; position++) {
    if (text[position] === "|" && !isEscaped(text, position)) {
      cells.push({ start: cellStart, end: position });
      cellStart = position + 1;
    }
  }
  cells.push({ start: cellStart, end });
  return cells;
}

function isDelimiterRow(text, line, headerCellCount) {
  // Without a `|` or a `:` the line is a Setext underline or a thematic break.
  if (!/[|:]/u.test(text.slice(line.start, line.end))) return false;
  const cells = tableCells(text, line.start, line.end);
  return (
    cells.length === headerCellCount &&
    cells.every((cell) =>
      /^:?-+:?$/u.test(text.slice(cell.start, cell.end).trim()),
    )
  );
}

// The non-empty lines between two offsets.
function blockLines(text, start, end) {
  return [...text.slice(start, end).matchAll(/[^\r\n]+/gu)].map(
    ({ 0: line, index }) => ({
      start: start + index,
      end: start + index + line.length,
    }),
  );
}

// Whether two consecutive lines are the header and delimiter rows of a table.
// `block` holds the offsets of the lazy and indented lines.
function startsTable(text, header, delimiter, block) {
  return (
    !block.indentedLines?.has(header.start) &&
    !endsTable(delimiter, block) &&
    isDelimiterRow(
      text,
      delimiter,
      tableCells(text, header.start, header.end).length,
    )
  );
}

// Whether the line is lazy or indented, so it is no row of the table above it.
function endsTable(line, block) {
  return (
    block.lazyLines?.has(line.start) || block.indentedLines?.has(line.start)
  );
}

// The first table in `lines`: the indexes of its header row and of the line
// that ends it (`lines.length` when its rows run to the last line).
function findTable(text, lines, block) {
  for (let index = 0; index + 1 < lines.length; index++) {
    if (!startsTable(text, lines[index], lines[index + 1], block)) continue;
    let end = index + 2;
    while (end < lines.length && !endsTable(lines[end], block)) end++;
    return { header: index, end };
  }
}

// Scans the inline content of a paragraph or heading for code spans. The
// lines before a table form an ordinary paragraph, and so do the lines after
// its last row. `block` also holds the container markers that its continuation
// lines consume. `segments` receives the range of each unit that inline syntax
// never leaves: the lines of an ordinary paragraph or heading, or one table
// cell.
function scanBlockCode(text, start, end, ranges, block, segments) {
  const lines = blockLines(text, start, end);
  const table = findTable(text, lines, block);
  const scanSegment = (segmentStart, segmentEnd) => {
    segments.push({ start: segmentStart, end: segmentEnd });
    scanInlineCode(text, segmentStart, segmentEnd, ranges, block.prefixes);
  };
  if (!table) {
    scanSegment(start, end);
    return;
  }
  const { header, end: rest } = table;
  if (header > 0) scanSegment(start, lines[header - 1].end);
  // The delimiter row holds no backtick; the rows after it do.
  for (const row of [lines[header], ...lines.slice(header + 2, rest)])
    for (const cell of tableCells(text, row.start, row.end))
      scanSegment(cell.start, cell.end);
  if (rest < lines.length)
    scanBlockCode(text, lines[rest].start, end, ranges, block, segments);
}

// The text that a Setext underline after `block` turns into a heading.
// `textStart` is undefined when there is none: the paragraph holds only
// reference definitions, or table rows, which `table` reports. After a table,
// an indented line is code and a line that left a block quote is outside the
// underline's container, so neither is heading text.
// Every underline-shaped table row asks again, so `block.setext` keeps what was
// already read and a call reads only the lines added since the last one.
function setextText(text, block) {
  const state = (block.setext ??= { candidate: {} });
  const start = skipReferenceDefinitions(
    text,
    block.start,
    block.end,
    block.definitions,
    state.candidate,
  );
  if (start >= block.end) return {};
  // A definition that the block now holds in full moves the start of the text,
  // so the lines are read again from there.
  if (state.start !== start) {
    state.start = state.readTo = start;
    state.previous = state.textStart = undefined;
    state.inTable = state.table = false;
  }
  for (const line of blockLines(text, state.readTo, block.end)) {
    if (state.inTable) {
      if (!endsTable(line, block)) continue;
      state.inTable = false;
    }
    if (state.previous && startsTable(text, state.previous, line, block)) {
      state.inTable = state.table = true;
      state.previous = state.textStart = undefined;
      continue;
    }
    if (
      !block.indentedLines.has(line.start) &&
      !block.quoteLazyLines.has(line.start)
    )
      state.textStart ??= line.start;
    state.previous = line;
  }
  state.readTo = block.end;
  return state.table
    ? { textStart: state.textStart, table: true }
    : { textStart: start };
}

// A paragraph starts with zero or more reference definitions, each on its own
// lines. `starts` holds the offsets of the paragraph lines that can begin a
// definition. Returns the offset of the first line after the definitions, which
// is `end` when the whole block consists of definitions. `last` keeps the last
// candidate that was parsed without a block boundary: a later call for a
// longer block reuses the parse and bounds it to the current block end.
function skipReferenceDefinitions(text, start, end, starts, last = {}) {
  let position = last.position ?? start;
  while (position < end) {
    if (last.position !== position) {
      const prefix = starts.includes(position)
        ? definitionPrefixAt(text, position)
        : null;
      last.position = position;
      last.parsed = prefix && parseReferenceDefinition(text, prefix);
    }
    const definition =
      last.parsed && boundReferenceDefinition(text, last.parsed, end);
    if (!definition) break;
    position = definition.end;
    // The next definition starts on the line after this one.
    const lineBreak = text.slice(position, end).match(/^\r\n|^[\r\n]/u);
    if (!lineBreak) break;
    position += lineBreak[0].length;
  }
  return position;
}

// The spans of a heading's inline content that the renderer does not read as
// direct text: the content of emphasis, strong emphasis, GFM strikethrough,
// and link and image labels, plus the destination and title of an inline link
// or image. Rspress 2.1.3 reads a `{#id}` marker only from a direct text child
// of the heading; it flattens the text of the first group, so a marker inside
// one becomes part of the generated anchor instead, and a link resource never
// contributes heading text. `resource` marks that destination and title span:
// on a column 0 ATX heading Rspress escapes the first `{#` of the line before
// parsing, so a resource marker before a direct ID leaves that ID unescaped.
// The scan follows the CommonMark delimiter run algorithm, with a tilde run of
// one or two characters as GFM strikethrough. A full, collapsed or shortcut
// reference is a link only when `resolves` finds a definition for its label;
// otherwise it is literal direct text.
const UNICODE_WHITESPACE = /^[\s - ]$/u;
const UNICODE_PUNCTUATION = /^[\p{P}\p{S}]$/u;
const SECOND_LABEL = /\[((?:\\[\s\S]|[^\[\]\\])*)\]/uy;
function nonDirectHeadingSpans(text, start, end, code, prefixes, resolves) {
  const spans = [];
  const delimiters = [];
  const brackets = [];
  const edge = (offset) =>
    offset < start || offset >= end ? " " : text[offset];
  const tokens = /\\[!-/:-@[-`{-~]|\*+|_+|~+|!?\[|\]/gu;
  tokens.lastIndex = start;
  for (let match; (match = tokens.exec(text)) && match.index < end;) {
    const [token] = match;
    const position = match.index;
    const range = code.find(
      (item) => item.start <= position && position < item.end,
    );
    if (range) {
      tokens.lastIndex = range.end;
      continue;
    }
    if (token[0] === "\\") continue;
    if (token === "[" || token === "![") {
      brackets.push({ start: tokens.lastIndex, image: token === "![" });
    } else if (token === "]") {
      const opener = brackets.pop();
      if (!opener || opener.inactive) continue;
      const link =
        text[tokens.lastIndex] === "(" &&
        scanInlineLinkDestination(text, tokens.lastIndex + 1, prefixes);
      // A destination and title that run past the heading form no link.
      let next = link && link.close < end ? link.close + 1 : undefined;
      if (next === undefined) {
        SECOND_LABEL.lastIndex = tokens.lastIndex;
        let second = SECOND_LABEL.exec(text);
        if (second && SECOND_LABEL.lastIndex > end) second = null;
        // An empty second label (`[text][]`) names the first label.
        const named = second && /[^\t\n\r ]/u.test(second[1]);
        const labelStart = named ? tokens.lastIndex + 1 : opener.start;
        const labelEnd = named ? SECOND_LABEL.lastIndex - 1 : position;
        if (resolves(labelStart, labelEnd))
          next = second ? SECOND_LABEL.lastIndex : tokens.lastIndex;
      }
      if (next !== undefined) {
        spans.push({ start: opener.start, end: position });
        if (link)
          spans.push({
            start: position + 1,
            end: link.close + 1,
            resource: true,
          });
        // The destination, title and second label are not inline text.
        tokens.lastIndex = next;
        // A link never contains a link, so earlier `[` openers go inactive.
        if (!opener.image)
          for (const earlier of brackets)
            if (!earlier.image) earlier.inactive = true;
      }
    } else {
      const before = edge(position - 1);
      const after = edge(tokens.lastIndex);
      const beforeSpace = UNICODE_WHITESPACE.test(before);
      const afterSpace = UNICODE_WHITESPACE.test(after);
      const beforePunctuation = UNICODE_PUNCTUATION.test(before);
      const afterPunctuation = UNICODE_PUNCTUATION.test(after);
      const left =
        !afterSpace && (!afterPunctuation || beforeSpace || beforePunctuation);
      const right =
        !beforeSpace && (!beforePunctuation || afterSpace || afterPunctuation);
      const underscore = token[0] === "_";
      delimiters.push({
        char: token[0],
        length: token.length,
        from: position,
        to: tokens.lastIndex,
        alive: token[0] !== "~" || token.length <= 2,
        canOpen: underscore ? left && (!right || beforePunctuation) : left,
        canClose: underscore ? right && (!left || afterPunctuation) : right,
      });
    }
  }
  for (const [closerIndex, closer] of delimiters.entries()) {
    if (!closer.canClose || !closer.alive) continue;
    while (closer.to > closer.from) {
      const opener = delimiters
        .slice(0, closerIndex)
        .reverse()
        .find(
          (item) =>
            item.alive &&
            item.canOpen &&
            item.char === closer.char &&
            item.to > item.from &&
            (closer.char === "~"
              ? item.to - item.from === closer.to - closer.from
              : !(
                  (item.canClose || closer.canOpen) &&
                  (item.length + closer.length) % 3 === 0 &&
                  !(item.length % 3 === 0 && closer.length % 3 === 0)
                )),
        );
      if (!opener) break;
      let used = 1;
      if (closer.char === "~") used = closer.to - closer.from;
      else if (opener.to - opener.from >= 2 && closer.to - closer.from >= 2)
        used = 2;
      spans.push({ start: opener.to, end: closer.from });
      opener.to -= used;
      closer.from += used;
      // Delimiters between a matched pair can no longer match.
      for (const between of delimiters.slice(
        delimiters.indexOf(opener) + 1,
        closerIndex,
      ))
        between.alive = false;
    }
  }
  return spans;
}

// The explicit `{#id}` markers of a heading that the renderer reads as the
// heading ID: markers outside code that sit in direct text. A marker inside
// emphasis, strong emphasis, strikethrough, a link or image label, or an
// inline link destination or title is not an explicit ID. On a column 0 ATX
// heading, a resource marker before a direct ID is a conflict: Rspress escapes
// that marker instead of the direct ID, so the direct ID is not escaped.
// `isDefined` tells whether a written reference label has a definition.
// `escaped` is the offset of the `{#` that Rspress escapes on the heading
// line, or -1.
function headingIds(
  text,
  { start, end, codeIndex, prefixes, escaped, columnZeroAtx },
  code,
  isDefined,
) {
  const direct = [];
  const resources = [];
  const resolves = (from, to) =>
    isDefined(
      escaped >= from && escaped < to
        ? `${text.slice(from, escaped)}\\${text.slice(escaped, to)}`
        : text.slice(from, to),
    );
  const spans = nonDirectHeadingSpans(
    text,
    start,
    end,
    code.slice(codeIndex),
    prefixes,
    resolves,
  );
  for (const match of text.slice(start, end).matchAll(/\{#[^{}\r\n]+\}/gu)) {
    const offset = start + match.index;
    while (code[codeIndex]?.end <= offset) codeIndex++;
    if (code[codeIndex] && code[codeIndex].start < offset + match[0].length)
      continue;
    const span = spans.find(
      (span) => span.start <= offset && offset < span.end,
    );
    if (!span) direct.push({ id: match[0], offset });
    else if (span.resource) resources.push({ id: match[0], offset });
  }
  const conflicts = columnZeroAtx
    ? resources
        .filter((marker) => direct.some((item) => marker.offset < item.offset))
        .map((marker) => marker.id)
    : [];
  return { ids: direct.map((item) => item.id), conflicts };
}

// Appends the inline HTML comments of a paragraph or heading. A `<!--` inside a
// code span or an inline HTML tag (for example in a quoted attribute value) of
// the same block, or after a backslash escape, is text of that construct and
// starts no comment.
function scanInlineComments(text, start, end, code, codeIndex, rawHtml) {
  let position = start;
  while (position < end) {
    const span = code[codeIndex];
    if (span && span.start <= position) {
      position = Math.max(position, span.end);
      codeIndex++;
      continue;
    }
    if (text[position] === "\\") {
      position += 2;
      continue;
    }
    if (text[position] !== "<") {
      position++;
      continue;
    }
    HTML_COMMENT.lastIndex = position;
    HTML_TAG.lastIndex = position;
    const comment = HTML_COMMENT.exec(text);
    const match = comment ?? HTML_TAG.exec(text);
    if (!match || position + match[0].length > end) {
      position++;
      continue;
    }
    if (comment)
      rawHtml.push({ start: position, end: position + match[0].length });
    position += match[0].length;
  }
}

// The source ranges of the scalars in a frontmatter block, in document order.
// Invalid YAML has no scalars; the frontmatter check rejects such a page.
function yamlScalarRanges(frontmatter) {
  const opened = [];
  const ranges = [];
  try {
    // `loadAll` accepts the delimiters: the closing `---` starts an empty
    // second document.
    yaml.loadAll(frontmatter, null, {
      listener(event, state) {
        if (event === "open") opened.push(state.position);
        else {
          const start = opened.pop();
          if (state.kind === "scalar")
            ranges.push({ start, end: state.position });
        }
      },
    });
  } catch (error) {
    if (!(error instanceof yaml.YAMLException)) throw error;
    return [];
  }
  // A node can open before the comments that precede its value, and the parser
  // can report one scalar twice through nested nodes.
  const leading = /(?:[ \t\r\n]|#[^\r\n]*)*/uy;
  let covered = 0;
  return ranges
    .sort((left, right) => left.start - right.start)
    .filter(({ start, end }) => {
      if (start < covered) return false;
      covered = end;
      return true;
    })
    .map(({ start, end }) => {
      leading.lastIndex = start;
      return { start: start + leading.exec(frontmatter)[0].length, end };
    });
}

// Workaround: before it parses a page, Rspress escapes the first `{#` of each
// line that starts with `#` to `\{#`. A reference label that holds this marker
// is then written differently from the same text in a definition, so the
// renderer does not resolve it and the marker stays direct text. Returns the
// offset of the escaped `{#` in the ATX heading line at `start`, or -1 when
// nothing changes. Scope: reference labels in ATX headings at column 0. Remove
// it when Rspress no longer rewrites heading source
// (`escapeMarkdownHeadingIds` in `@rspress/core` 2.1.6).
function escapedHeadingMarker(text, start, end) {
  if (text[start] !== "#") return -1;
  const offset = text.slice(start, end).indexOf("{#");
  if (offset === -1 || text[start + offset - 1] === "\\") return -1;
  return start + offset;
}

// `rawHtml` holds, in document order, the ranges of the HTML blocks (comment
// blocks included) and of the inline HTML comments. Their text is not Markdown,
// so link scanning and route localization skip it. A heading ID depends on
// which reference labels have a definition, which only the whole scan can
// tell, so `definedLabels` receives that scan and returns the test for a
// written label. Without it, no reference resolves.
export function scanMarkdown(text, bodyStart = 0, definedLabels) {
  const code = [];
  const rawHtml = [];
  const headings = [];
  // Offsets of the lines that continue a paragraph. A link reference
  // definition cannot interrupt a paragraph, so such a line is never one.
  const continuations = new Set();
  // The ranges of the paragraphs and headings, in document order. Inline
  // syntax never spans two of them.
  const blocks = [];
  // The ranges inside the paragraphs and headings that inline syntax never
  // leaves, in document order: the text between two table cell separators, or
  // the lines of a paragraph or heading outside a table.
  const segments = [];
  // The offsets of the lines where a reference definition can begin, in
  // document order: the paragraph lines whose text, after the container
  // markers, list item indentation and leading blanks, opens a label. The first
  // line of a paragraph has at most three leading spaces. Indented code, fences
  // and comments hold none.
  const definitionStarts = [];
  // The end of the container markers that each paragraph continuation line
  // consumes, keyed by the offset of the line start, for the whole document. A
  // block quote's `> ` and a list item's indentation are not part of an inline
  // link that continues on the line.
  const prefixes = new Map();
  // Frontmatter keeps inline-code masking for route processing, but backticks
  // pair only within one YAML scalar. A pair across two values would hide the
  // keys between them, such as a `link` field.
  for (const { start, end } of yamlScalarRanges(text.slice(0, bodyStart)))
    scanInlineCode(text, start, end, code);
  for (const block of markdownBlocks(text, bodyStart)) {
    if (block.kind === "fence" || block.kind === "indentedCode") {
      code.push({ start: block.start, end: block.end, block: true });
      continue;
    }
    if (block.kind === "comment" || block.kind === "rawHtml") {
      rawHtml.push({ start: block.start, end: block.end });
      continue;
    }
    for (const lineBreak of text
      .slice(block.start, block.end)
      .matchAll(/\r\n|[\r\n]/gu)) {
      const next = block.start + lineBreak.index + lineBreak[0].length;
      if (next < block.end) continuations.add(next);
    }
    // Leading reference definitions are block syntax, not inline content, so
    // a backtick in a definition label, destination or title is literal and
    // never pairs with a delimiter in the text after it.
    blocks.push({ start: block.start, end: block.end });
    definitionStarts.push(...(block.definitions ?? []));
    for (const [lineStart, prefixEnd] of block.prefixes ?? [])
      prefixes.set(lineStart, prefixEnd);
    const inlineStart = skipReferenceDefinitions(
      text,
      block.start,
      block.end,
      block.definitions ?? [],
    );
    const codeIndex = code.length;
    scanBlockCode(text, inlineStart, block.end, code, block, segments);
    scanInlineComments(text, inlineStart, block.end, code, codeIndex, rawHtml);
    if (block.level) {
      headings.push({
        level: block.level,
        // An ATX heading has no Setext text start.
        start: block.textStart ?? inlineStart,
        end: block.end,
        codeIndex,
        prefixes: block.prefixes,
        escaped:
          block.textStart === undefined
            ? escapedHeadingMarker(text, block.start, block.end)
            : -1,
        columnZeroAtx:
          block.textStart === undefined && text[block.start] === "#",
      });
    }
  }
  const scan = {
    // The scanned text, unmasked. Inline HTML is matched against it, because
    // the mask of a code span can turn an invalid tag into a valid one.
    source: text,
    code,
    rawHtml,
    continuations,
    blocks,
    segments,
    definitionStarts,
    prefixes,
  };
  const isDefined = definedLabels?.(scan) ?? (() => false);
  const scanned = headings.map((heading) => ({
    level: heading.level,
    ...headingIds(text, heading, code, isDefined),
  }));
  scan.headings = scanned.map(({ level, ids }) => ({ level, ids }));
  scan.headingIdConflicts = scanned.map(({ conflicts }) => conflicts);
  return scan;
}
