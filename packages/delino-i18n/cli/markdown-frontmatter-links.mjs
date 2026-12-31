// SPDX-License-Identifier: Apache-2.0
import yaml from "js-yaml";

// How a route candidate is written, which decides how its route identity is
// read: a Markdown destination has backslash escapes and character
// references, a single-quoted YAML scalar escapes its quote by doubling it, a
// double-quoted YAML scalar carries YAML escapes (`\/`, `\x2f`, `\u002f`) that
// the scanner decodes with the YAML parser, and every other YAML spelling is
// taken as written.
export const DestinationSyntax = Object.freeze({
  Markdown: "markdown",
  YamlSingleQuoted: "yaml-single-quoted",
  YamlDoubleQuoted: "yaml-double-quoted",
  YamlLiteral: "yaml-literal",
});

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

// The offset of the last character before `from` that is not whitespace or
// part of a comment. `comments` maps the end of each comment before `from` to
// its start.
function skipBackOverSpace(yamlText, from, comments) {
  let cursor = from;
  while (cursor >= 0) {
    if (comments.has(cursor)) cursor = comments.get(cursor) - 1;
    else if (/\s/u.test(yamlText[cursor])) cursor--;
    else break;
  }
  return cursor;
}

// The start of the node property (an anchor `&a`, or a tag `!t`, `!!str`,
// `!e!t` or `!<uri>`) that ends at `end`, or -1 when none does. A property
// ends at whitespace or a flow indicator, and only whitespace separates it from
// its node.
function nodePropertyStart(yamlText, end) {
  let start = end;
  while (start >= 0 && !/[\s[\]{}]/u.test(yamlText[start])) start--;
  const token = yamlText.slice(start + 1, end + 1);
  const verbatim = /![<][^\s>]*>$/u.exec(token);
  if (verbatim) return end + 1 - verbatim[0].length;
  // A comma ends the previous entry, so it never belongs to a property.
  const piece = token.slice(token.lastIndexOf(",") + 1);
  return /^(?:&[^\s,]+|![^\s,]*)$/u.test(piece) ? end + 1 - piece.length : -1;
}

// The offset of the last character before the node that starts at `index`,
// without whitespace, comments and the anchors and tags of that node. A
// property needs whitespace between it and its node, so `x"a"` has none. In a
// flow collection this is the character that tells where an entry or a
// value starts (`[`, `{`, `,`, `?` or `:`).
function skipBackOverProperties(yamlText, index, comments) {
  let cursor = skipBackOverSpace(yamlText, index - 1, comments);
  while (cursor < index - 1) {
    const start = nodePropertyStart(yamlText, cursor);
    if (start === -1) break;
    cursor = skipBackOverSpace(yamlText, start - 1, comments);
  }
  return cursor;
}

// Whether a flow entry starts at `index`: after `[`, `{`, `,` or `?`, with only
// whitespace, comments and the anchors and tags of the entry between them. A
// line start is not enough, because a plain scalar of a flow collection can
// continue on the next line. `comments` maps the end of each comment before
// `index` to its start.
function startsFlowEntry(yamlText, index, comments) {
  const cursor = skipBackOverProperties(yamlText, index, comments);
  return /[[{,?]/u.test(yamlText[cursor] ?? "");
}

// The text before a block-context scalar on its line: indentation, any
// sequence or explicit-key markers (`- `, `? `), the marker of an explicit
// value (`: `), an optional mapping key (plain or quoted) with its colon, and
// any anchors or tags. A quote that follows exactly this prefix opens a quoted
// scalar; a quote anywhere else on the line is literal text of a plain scalar
// (`description: it is a ' mark`). A mapping can start on the line of an
// explicit value (`: actions: [a]`).
const YAML_BLOCK_SCALAR_PREFIX =
  /^[ \t]*(?:[-?:][ \t]+)*(?:(?:"(?:[^"\\\n]|\\.)*"|'(?:[^'\n]|'')*'|(?:[^\s:#'"[\]{},&*!|>%@`-]|[-?:](?=\S))(?:[^:\n#]|:(?=\S)|(?<=\S)#)*?)[ \t]*:[ \t]+)?(?:[!&]\S*[ \t]+)*$/u;

// Whether the quote at `index` opens a quoted YAML scalar. A quote opens one
// only where a scalar value or key starts: at the start of a line, after a
// block marker or a mapping key, or (in flow context) after `[`, `{`, `,` or a
// mapping colon. Elsewhere it is literal text inside a plain scalar, and the
// scanner must not skip to a matching quote that may be far away, because that
// would hide every later `link` field from localization and route checks.
function yamlQuoteStartsScalar(yamlText, index, inFlow, comments) {
  const lineStart = yamlText.lastIndexOf("\n", index - 1) + 1;
  const prefix = yamlText.slice(lineStart, index);
  if (YAML_BLOCK_SCALAR_PREFIX.test(prefix)) return true;
  if (!inFlow) return false;
  // A tag or an anchor can come between the delimiter and the quote.
  const cursor = skipBackOverProperties(yamlText, index, comments);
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
//
// `yamlText` has its code spans masked, so that text inside a span is never read
// as a key, a quote or a delimiter. `written` is the same slice before masking;
// the value is read from it, because a code span in a `link` value is part of
// the route.
const FRONTMATTER_LINK_KEY = /(?:"link"|'link'|link)[ \t]*:/uy;

export function* frontmatterLinkValues(yamlText, written) {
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
      const destination = written.slice(start, end);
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
      yamlQuoteStartsScalar(yamlText, index, flowDepth > 0, comments)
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
