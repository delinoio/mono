// SPDX-License-Identifier: Apache-2.0
import {
  createContext,
  useContext,
  useId,
  useMemo,
  type ComponentProps,
  type CSSProperties,
} from "react";
import ReactMarkdown, {
  type Components,
  type ExtraProps,
  type UrlTransform,
} from "react-markdown";
import remarkGfm from "remark-gfm";
import { useI18n } from "./i18n.ts";

const SAFE_PROTOCOLS: ReadonlySet<string> = new Set([
  "http:",
  "https:",
  "mailto:",
]);

/** Returns the URL when its protocol is allowed, otherwise undefined. */
export function safeHref(raw: string): string | undefined {
  try {
    const url = new URL(raw);
    return SAFE_PROTOCOLS.has(url.protocol) ? url.href : undefined;
  } catch {
    return undefined;
  }
}

/** The part of an mdast node that the footnote plugin reads and writes. */
interface MdastNode {
  type: string;
  identifier?: string;
  children?: MdastNode[];
}

/**
 * Replaces each footnote identifier with a decimal token before the Markdown
 * processor builds IDs from it.
 *
 * `mdast-util-to-hast` URI-normalizes the label in the `fn-` and `fnref-`
 * IDs, so distinct labels such as `a"b` and `a%22b` get the same ID. It also
 * adds `-<n>` to repeated references, which a label that ends in `-<n>` can
 * repeat. Distinct integers avoid both collisions. Identifiers that differ
 * only in letter case share a token, as the processor matches them that way.
 *
 * Workaround scope: this only compensates for the ID scheme of
 * `mdast-util-to-hast`. Remove it when that package makes the IDs unique.
 */
function remarkUniqueFootnoteIdentifiers() {
  return (tree: MdastNode) => {
    const tokens = new Map<string, string>();
    const walk = (node: MdastNode) => {
      if (
        (node.type === "footnoteDefinition" ||
          node.type === "footnoteReference") &&
        node.identifier !== undefined
      ) {
        const key = node.identifier.toUpperCase();
        const token = tokens.get(key) ?? String(tokens.size + 1);
        tokens.set(key, token);
        node.identifier = token;
      }
      for (const child of node.children ?? []) {
        walk(child);
      }
    };
    walk(tree);
  };
}

/** The part of a hast node that the task list labeler reads and writes. */
interface HastNode {
  type: string;
  tagName?: string;
  properties?: Record<string, unknown>;
  children?: HastNode[];
  value?: string;
}

function hasClass(node: HastNode, className: string): boolean {
  const value = node.properties?.className;
  return Array.isArray(value) ? value.includes(className) : value === className;
}

/** The text of a task list item, without its checkbox or nested lists. */
function taskText(node: HastNode): string {
  if (node.type === "text") {
    return node.value ?? "";
  }
  if (node.type !== "element") {
    return "";
  }
  if (
    node.tagName === "input" ||
    node.tagName === "ul" ||
    node.tagName === "ol"
  ) {
    return "";
  }
  if (node.tagName === "img") {
    return typeof node.properties?.alt === "string" ? node.properties.alt : "";
  }
  return (node.children ?? []).map(taskText).join("");
}

/** Finds the checkbox of a task list item, skipping nested task lists. */
function findTaskCheckbox(node: HastNode): HastNode | undefined {
  for (const child of node.children ?? []) {
    if (child.type !== "element") {
      continue;
    }
    if (child.tagName === "input") {
      if (child.properties?.type === "checkbox") {
        return child;
      }
      continue;
    }
    if (child.tagName === "ul" || child.tagName === "ol") {
      continue;
    }
    const nested = findTaskCheckbox(child);
    if (nested) {
      return nested;
    }
  }
  return undefined;
}

/**
 * Gives each GFM task list checkbox the accessible name of its task.
 *
 * `remark-gfm` renders the task text as a sibling of the disabled checkbox
 * without a label, so assistive technology announces the checkbox with no
 * name. The task text is the item content, excluding nested task lists.
 */
function rehypeTaskListCheckboxLabels() {
  return (tree: HastNode) => {
    const walk = (node: HastNode) => {
      if (
        node.type === "element" &&
        node.tagName === "li" &&
        hasClass(node, "task-list-item")
      ) {
        const checkbox = findTaskCheckbox(node);
        if (
          checkbox?.properties &&
          checkbox.properties.ariaLabel === undefined &&
          checkbox.properties.ariaLabelledBy === undefined
        ) {
          const label = taskText(node).replace(/\s+/g, " ").trim();
          if (label !== "") {
            checkbox.properties.ariaLabel = label;
          }
        }
      }
      for (const child of node.children ?? []) {
        walk(child);
      }
    };
    walk(tree);
  };
}

/**
 * Places the headings of one message below the `h2` heading of the transcript
 * without skipped levels. The first heading becomes `h3`, a heading that the
 * source nests under an earlier one goes one level below it, and any other
 * heading returns to the level of its source sibling or parent.
 */
function rehypeMessageHeadings() {
  return (tree: HastNode) => {
    // The source levels of the open headings, outermost first.
    const open: number[] = [];
    const walk = (node: HastNode) => {
      // The footnote section is not part of the outline of the message text.
      if (node.properties?.dataFootnotes !== undefined) {
        open.length = 0;
      }
      const source = /^h([1-6])$/.exec(node.tagName ?? "")?.[1];
      if (source !== undefined) {
        while (open.length > 0 && open[open.length - 1]! >= Number(source)) {
          open.pop();
        }
        open.push(Number(source));
        node.tagName = `h${Math.min(2 + open.length, 6)}`;
      }
      for (const child of node.children ?? []) {
        walk(child);
      }
    };
    walk(tree);
  };
}

interface Fence {
  char: "`" | "~";
  length: number;
}

interface HtmlBlock {
  close: (line: string) => boolean;
  blankEnds: boolean;
}

interface FenceState extends Fence {
  frames: readonly ContainerFrame[];
}

type ContainerFrame =
  | { readonly type: "quote" }
  | { readonly type: "list"; readonly indent: number };

// Block-level HTML tags from CommonMark's HTML block type 6.
const HTML_BLOCK_TAGS = new Set(
  "address article aside base basefont blockquote body caption center col colgroup dd details dialog dir div dl dt fieldset figcaption figure footer form frame frameset h1 h2 h3 h4 h5 h6 head header hr html iframe legend li link main menu menuitem nav noframes ol optgroup option p param search section summary table tbody td tfoot th thead title tr track ul".split(
    " ",
  ),
);

/** Returns the opening fence when a line opens a fenced code block. */
function openFence(line: string): Fence | undefined {
  const match = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(line);
  if (match === null) return undefined;
  const marker = match[1]!;
  const char = marker[0] as "`" | "~";
  if (char === "`" && match[2]!.includes("`")) return undefined;
  return { char, length: marker.length };
}

/** Whether a line closes the open fenced code block. */
function closesFence(line: string, fence: Fence): boolean {
  const match = /^ {0,3}(`{3,}|~{3,})[ \t]*$/.exec(line);
  return (
    match !== null &&
    match[1]![0] === fence.char &&
    match[1]!.length >= fence.length
  );
}

/** Returns the state when a line opens a Markdown HTML block. */
function openHtmlBlock(line: string): HtmlBlock | undefined {
  const content = line.replace(/^ {0,3}/, "");
  if (!content.startsWith("<")) return undefined;
  const lower = content.toLowerCase();
  for (const tag of ["pre", "script", "style", "textarea"]) {
    if (lower.startsWith(`<${tag}`)) {
      const rest = lower.slice(tag.length + 1);
      if (rest === "" || /^[\s>]/.test(rest)) {
        const close = `</${tag}>`;
        return {
          close: (candidate) => candidate.toLowerCase().includes(close),
          blankEnds: false,
        };
      }
    }
  }
  if (content.startsWith("<!--")) {
    return {
      close: (candidate) => candidate.includes("-->"),
      blankEnds: false,
    };
  }
  if (content.startsWith("<?")) {
    return {
      close: (candidate) => candidate.includes("?>"),
      blankEnds: false,
    };
  }
  if (content.startsWith("<![CDATA[")) {
    return {
      close: (candidate) => candidate.includes("]]>"),
      blankEnds: false,
    };
  }
  if (/^<![A-Za-z]/.test(content)) {
    return {
      close: (candidate) => candidate.includes(">"),
      blankEnds: false,
    };
  }
  const tag = /^<\/?([A-Za-z][A-Za-z0-9-]*)(?=[\s/>]|$)/.exec(content);
  if (tag !== null && HTML_BLOCK_TAGS.has(tag[1]!.toLowerCase())) {
    return { close: () => false, blankEnds: true };
  }
  // CommonMark HTML block type 7: a complete open or close tag alone on the line.
  if (/^<\/?[A-Za-z][A-Za-z0-9-]*(?:\s[^<>]*)?\/?>[ \t]*$/.test(content)) {
    return { close: () => false, blankEnds: true };
  }
  return undefined;
}

/** Returns the label and content offset of a top-level GFM footnote definition line. */
function footnoteDefinitionLabel(
  line: string,
): { label: string; contentStart: number } | undefined {
  let index = 0;
  while (index < 3 && line[index] === " ") index += 1;
  if (line[index] !== "[" || line[index + 1] !== "^") return undefined;
  index += 2;
  let label = "";
  let data = false;
  while (index < line.length) {
    const char = line[index]!;
    if (char === "]") {
      return data && line[index + 1] === ":"
        ? { label, contentStart: index + 2 }
        : undefined;
    }
    if (char === "[" || char === " " || char === "\t") return undefined;
    if (char === "\\") {
      if (index + 1 >= line.length) return undefined;
      label += char + line[index + 1]!;
      index += 2;
      data = true;
      continue;
    }
    label += char;
    index += 1;
    data = true;
    if (label.length > 999) return undefined;
  }
  return undefined;
}

/** Returns the label of a link reference definition line, after `]:`. */
function linkDefinitionLabel(
  line: string,
): { label: string; colon: number } | undefined {
  let index = 0;
  while (index < 3 && line[index] === " ") index += 1;
  if (line[index] !== "[" || line[index + 1] === "^") return undefined;
  index += 1;
  let label = "";
  let data = false;
  while (index < line.length) {
    const char = line[index]!;
    if (char === "]") {
      if (!data || label.trim() === "" || line[index + 1] !== ":") {
        return undefined;
      }
      return { label, colon: index + 1 };
    }
    if (char === "[") return undefined;
    if (char === "\\") {
      if (index + 1 >= line.length) return undefined;
      label += char + line[index + 1]!;
      index += 2;
      data = true;
      continue;
    }
    label += char;
    index += 1;
    data = true;
    if (label.length > 999) return undefined;
  }
  return undefined;
}

/**
 * Parses a link definition title that starts in `first`, possibly continuing
 * over `following` lines. Returns the number of following lines it uses, or
 * undefined when the text is not a valid title.
 */
function parseLinkTitle(
  first: string,
  following: readonly string[],
): number | undefined {
  let offset = 0;
  while (first[offset] === " " || first[offset] === "\t") offset += 1;
  const opener = first[offset];
  if (opener !== '"' && opener !== "'" && opener !== "(") return undefined;
  const closer = opener === "(" ? ")" : opener;
  offset += 1;
  let line = first;
  let used = 0;
  for (;;) {
    while (offset < line.length) {
      const char = line[offset]!;
      if (char === "\\") {
        offset += offset + 1 < line.length ? 2 : 1;
        continue;
      }
      if (opener === "(" && char === "(") return undefined;
      if (char === closer) {
        let tail = offset + 1;
        while (
          tail < line.length &&
          (line[tail] === " " || line[tail] === "\t")
        ) {
          tail += 1;
        }
        if (tail !== line.length) return undefined;
        return used;
      }
      offset += 1;
    }
    if (used >= following.length) return undefined;
    const next = following[used]!;
    if (next.trim() === "") return undefined;
    used += 1;
    line = next;
    offset = 0;
  }
}

/** Parses the destination of a link definition and returns what follows it. */
function parseLinkDestination(
  rest: string,
): { afterDestination: string } | undefined {
  let index = 0;
  while (rest[index] === " " || rest[index] === "\t") index += 1;
  if (index >= rest.length) return undefined;
  if (rest[index] === "<") {
    index += 1;
    while (index < rest.length && rest[index] !== ">") {
      if (rest[index] === "\\" && index + 1 < rest.length) {
        index += 2;
      } else if (rest[index] === "<") {
        return undefined;
      } else {
        index += 1;
      }
    }
    if (rest[index] !== ">") return undefined;
    index += 1;
  } else {
    const start = index;
    let depth = 0;
    while (index < rest.length && !/\s/.test(rest[index]!)) {
      const char = rest[index]!;
      if (char === "\\" && index + 1 < rest.length) {
        index += 2;
        continue;
      }
      if (char === "(") {
        depth += 1;
      } else if (char === ")") {
        if (depth === 0) return undefined;
        depth -= 1;
      }
      index += 1;
    }
    if (index === start || depth !== 0) return undefined;
  }
  while (rest[index] === " " || rest[index] === "\t") index += 1;
  return { afterDestination: rest.slice(index) };
}

/** Whether a line starts a block that ends a footnote definition's paragraph. */
function startsBlock(line: string): boolean {
  return (
    footnoteDefinitionLabel(line) !== undefined ||
    openFence(line) !== undefined ||
    openHtmlBlock(line) !== undefined ||
    /^ {0,3}>/.test(line) ||
    /^ {0,3}#{1,6}(?:[ \t]|$)/.test(line) ||
    /^ {0,3}(?:[-+*]|\d{1,9}[.)])(?:[ \t]|$)/.test(line) ||
    /^ {0,3}(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$/.test(line)
  );
}

/** Consumes a block quote marker at `cursor`, with up to three spaces. */
function quotePrefix(line: string, cursor: number): number | undefined {
  let index = cursor;
  let spaces = 0;
  while (index < line.length && line[index] === " " && spaces < 3) {
    index += 1;
    spaces += 1;
  }
  if (line[index] !== ">") return undefined;
  index += 1;
  if (line[index] === " " || line[index] === "\t") index += 1;
  return index;
}

/** Consumes `columns` columns of indentation at `cursor`. */
function consumeIndent(
  line: string,
  cursor: number,
  columns: number,
): number | undefined {
  let index = cursor;
  let width = 0;
  while (width < columns && index < line.length) {
    const char = line[index]!;
    if (char === " ") {
      width += 1;
    } else if (char === "\t") {
      width += 4 - (width % 4);
    } else {
      return undefined;
    }
    index += 1;
  }
  return width >= columns ? index : undefined;
}

/** Consumes a list item marker at `cursor` and returns its content frame. */
function listPrefix(
  line: string,
  cursor: number,
): { frame: ContainerFrame; next: number } | undefined {
  let index = cursor;
  let leading = 0;
  while (index < line.length && line[index] === " " && leading < 3) {
    index += 1;
    leading += 1;
  }
  const marker = /^(?:[-+*]|\d{1,9}[.)])/.exec(line.slice(index));
  if (marker === null) return undefined;
  const markerLength = marker[0].length;
  const afterMarker = index + markerLength;
  const nextChar = line[afterMarker];
  if (nextChar !== undefined && nextChar !== " " && nextChar !== "\t") {
    return undefined;
  }
  let end = afterMarker;
  let columns = 0;
  while (end < line.length && (line[end] === " " || line[end] === "\t")) {
    columns +=
      line[end] === "\t" ? 4 - ((leading + markerLength + columns) % 4) : 1;
    end += 1;
  }
  let consumed = columns;
  if (columns === 0) {
    consumed = 1;
  } else if (columns > 4) {
    consumed = 1;
    end = afterMarker + 1;
  }
  return {
    frame: { type: "list", indent: leading + markerLength + consumed },
    next: end,
  };
}

/** Removes `frames` from the start of `line` and returns the content offset. */
function matchFrames(
  line: string,
  frames: readonly ContainerFrame[],
): { matched: ContainerFrame[]; cursor: number } {
  let cursor = 0;
  const matched: ContainerFrame[] = [];
  for (const frame of frames) {
    const next =
      frame.type === "quote"
        ? quotePrefix(line, cursor)
        : consumeIndent(line, cursor, frame.indent);
    if (next === undefined) break;
    cursor = next;
    matched.push(frame);
  }
  return { matched, cursor };
}

/** Whether a line inside a footnote opens a paragraph for lazy continuation. */
function footnoteLineContinuesParagraph(line: string): boolean {
  if (/^(?: {4}|\t)/.test(line)) return false;
  let cursor = 0;
  for (;;) {
    const quote = quotePrefix(line, cursor);
    if (quote !== undefined) {
      cursor = quote;
      continue;
    }
    const list = listPrefix(line, cursor);
    if (list !== undefined) {
      cursor = list.next;
      continue;
    }
    break;
  }
  const remaining = line.slice(cursor).trimStart();
  if (remaining === "") return false;
  if (
    /^#{1,6}(?:[ \t]|$)/.test(remaining) ||
    /^(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$/.test(remaining) ||
    openFence(remaining) !== undefined ||
    openHtmlBlock(remaining) !== undefined
  ) {
    return false;
  }
  return true;
}

interface FootnoteBodyState {
  fence: Fence | undefined;
  html: HtmlBlock | undefined;
  paragraph: boolean;
}

/** Updates the block state of a footnote body with one content line. */
function updateFootnoteBody(state: FootnoteBodyState, line: string): void {
  if (state.fence !== undefined) {
    if (closesFence(line, state.fence)) {
      state.fence = undefined;
      state.paragraph = false;
    }
    return;
  }
  if (state.html !== undefined) {
    if (
      state.html.close(line) ||
      (state.html.blankEnds && line.trim() === "")
    ) {
      state.html = undefined;
    }
    state.paragraph = false;
    return;
  }
  if (line.trim() === "") {
    state.paragraph = false;
    return;
  }
  if (state.paragraph && /^ {0,3}(?:=+|-+)[ \t]*$/.test(line)) {
    state.paragraph = false;
    return;
  }
  const opening = openFence(line);
  if (opening !== undefined) {
    state.fence = opening;
    state.paragraph = false;
    return;
  }
  const openedHtml = openHtmlBlock(line);
  if (openedHtml !== undefined) {
    if (!openedHtml.close(line)) state.html = openedHtml;
    state.paragraph = false;
    return;
  }
  state.paragraph = footnoteLineContinuesParagraph(line);
}

/** Parses a Markdown bracket label starting at `open`, an opening bracket. */
function parseBracketLabel(
  source: string,
  open: number,
): { label: string; next: number } | undefined {
  let index = open + 1;
  let label = "";
  while (index < source.length) {
    const char = source[index]!;
    if (char === "\\") {
      if (index + 1 >= source.length) return undefined;
      label += char + source[index + 1]!;
      index += 2;
      continue;
    }
    if (char === "[") return undefined;
    if (char === "]") {
      if (label.length > 999) return undefined;
      return { label, next: index + 1 };
    }
    label += char;
    index += 1;
  }
  return undefined;
}

type InlineRewrite =
  | { type: "label"; start: number; end: number }
  | { type: "append"; at: number };

interface InlineReferenceToken {
  kind: "link" | "footnote";
  label: string;
  start: number;
  end: number;
  rewrite?: InlineRewrite;
}

/** Finds a closing backtick run of `length` at or after `from`. */
function findBacktickRun(text: string, from: number, length: number): number {
  let index = from;
  while (index < text.length) {
    if (text[index] !== "`") {
      index += 1;
      continue;
    }
    let run = 0;
    while (text[index + run] === "`") run += 1;
    if (run === length) return index;
    index += run;
  }
  return -1;
}

/** Returns the end index of a valid inline link destination, after `)`. */
function parseInlineLinkEnd(text: string, open: number): number | undefined {
  let index = open + 1;
  while (index < text.length && /[ \t\n\r]/.test(text[index]!)) index += 1;
  if (text[index] === ")") return index + 1;
  if (index >= text.length) return undefined;
  if (text[index] === "<") {
    index += 1;
    let closed = false;
    while (index < text.length) {
      const current = text[index]!;
      if (current === "\\") {
        index += 2;
        continue;
      }
      if (current === ">") {
        closed = true;
        index += 1;
        break;
      }
      if (current === "<" || current === "\n" || current === "\r") {
        return undefined;
      }
      index += 1;
    }
    if (!closed) return undefined;
  } else {
    const start = index;
    let depth = 0;
    while (index < text.length) {
      const current = text[index]!;
      if (current === "\\") {
        index += 2;
        continue;
      }
      if (current === "(") {
        depth += 1;
        index += 1;
        continue;
      }
      if (current === ")") {
        if (depth === 0) break;
        depth -= 1;
        index += 1;
        continue;
      }
      if (
        current === " " ||
        current === "\t" ||
        current === "\n" ||
        current === "\r"
      ) {
        break;
      }
      index += 1;
    }
    if (depth !== 0 || index === start) return undefined;
  }
  let hadSpace = false;
  while (index < text.length && /[ \t\n\r]/.test(text[index]!)) {
    index += 1;
    hadSpace = true;
  }
  if (text[index] === ")") return index + 1;
  if (!hadSpace || index >= text.length) return undefined;
  const opener = text[index]!;
  const closer =
    opener === '"'
      ? '"'
      : opener === "'"
        ? "'"
        : opener === "("
          ? ")"
          : undefined;
  if (closer === undefined) return undefined;
  index += 1;
  let closedTitle = false;
  while (index < text.length) {
    const current = text[index]!;
    if (current === "\\") {
      index += 2;
      continue;
    }
    if (current === closer) {
      closedTitle = true;
      index += 1;
      break;
    }
    if (opener === "(" && current === "(") return undefined;
    index += 1;
  }
  if (!closedTitle) return undefined;
  while (index < text.length && /[ \t\n\r]/.test(text[index]!)) index += 1;
  return text[index] === ")" ? index + 1 : undefined;
}

/**
 * Scans one inline Markdown block for link, image and footnote references.
 * A backtick run without a matching closing run is literal text, so scanner
 * continues past it instead of treating the rest of the block as code.
 */
function scanInlineReferences(text: string): InlineReferenceToken[] {
  const tokens: InlineReferenceToken[] = [];
  let index = 0;
  while (index < text.length) {
    const char = text[index]!;
    if (char === "\\") {
      index += 2;
      continue;
    }
    if (char === "`") {
      let run = 0;
      while (text[index + run] === "`") run += 1;
      const close = findBacktickRun(text, index + run, run);
      index = close === -1 ? index + run : close + run;
      continue;
    }
    if (char !== "[") {
      index += 1;
      continue;
    }
    if (text[index + 1] === "^") {
      let cursor = index + 2;
      let label = "";
      let closed = false;
      while (cursor < text.length) {
        const current = text[cursor]!;
        if (current === "\\") {
          if (cursor + 1 >= text.length) break;
          label += current + text[cursor + 1]!;
          cursor += 2;
          continue;
        }
        if (current === "]") {
          closed = true;
          cursor += 1;
          break;
        }
        if (
          current === "[" ||
          current === " " ||
          current === "\t" ||
          current === "\n" ||
          current === "\r"
        ) {
          break;
        }
        label += current;
        cursor += 1;
        if (label.length > 999) break;
      }
      if (!closed) {
        index += 2;
        continue;
      }
      if (label !== "") {
        tokens.push({
          kind: "footnote",
          label: label.toUpperCase(),
          start: index,
          end: cursor,
        });
      }
      index = cursor;
      continue;
    }
    const first = parseBracketLabel(text, index);
    if (first === undefined) {
      index += 1;
      continue;
    }
    const nextChar = text[first.next];
    if (nextChar === "(") {
      const end = parseInlineLinkEnd(text, first.next);
      if (end !== undefined) {
        index = end;
        continue;
      }
      index = first.next;
      continue;
    }
    if (nextChar === "[") {
      const second = parseBracketLabel(text, first.next);
      if (second !== undefined) {
        if (second.label.startsWith("^")) {
          index = first.next;
          continue;
        }
        const raw = second.label.trim() === "" ? first.label : second.label;
        const label = raw.trim().replace(/\s+/g, " ").toLowerCase();
        if (label !== "" && !label.startsWith("^")) {
          tokens.push({
            kind: "link",
            label,
            start: index,
            end: second.next,
            rewrite: {
              type: "label",
              start: first.next + 1,
              end: second.next - 1,
            },
          });
        }
        index = second.next;
        continue;
      }
    }
    const label = first.label.trim().replace(/\s+/g, " ").toLowerCase();
    if (label !== "" && !label.startsWith("^")) {
      tokens.push({
        kind: "link",
        label,
        start: index,
        end: first.next,
        rewrite: { type: "append", at: first.next },
      });
    }
    index = first.next;
  }
  return tokens;
}

/** Returns the link and footnote labels used by one inline Markdown block. */
function inlineReferenceSets(text: string): {
  links: Set<string>;
  footnotes: Set<string>;
} {
  const links = new Set<string>();
  const footnotes = new Set<string>();
  for (const token of scanInlineReferences(text)) {
    if (token.kind === "link") {
      links.add(token.label);
    } else {
      footnotes.add(token.label);
    }
  }
  return { links, footnotes };
}

/**
 * Rewrites link and image reference labels in one footnote definition with
 * the labels in `replacements`, preserving the rendered text of shortcut and
 * collapsed references and leaving code blocks unchanged.
 */
export function rewriteReferenceLabels(
  source: string,
  replacements: ReadonlyMap<string, string>,
): string {
  const edits: { start: number; end: number; text: string }[] = [];
  const lines = source.split("\n");
  const lineStarts: number[] = [];
  let offset = 0;
  for (const line of lines) {
    lineStarts.push(offset);
    offset += line.length + 1;
  }
  let fence: Fence | undefined;
  let html: HtmlBlock | undefined;
  let paragraphStart: number | undefined;
  let paragraphEnd = 0;
  let paragraphOpen = false;
  const flushParagraph = (): void => {
    if (paragraphStart === undefined) return;
    const base = paragraphStart;
    const text = source.slice(paragraphStart, paragraphEnd);
    for (const token of scanInlineReferences(text)) {
      if (token.kind !== "link" || token.rewrite === undefined) continue;
      const replacement = replacements.get(token.label);
      if (replacement === undefined || replacement === token.label) continue;
      if (token.rewrite.type === "label") {
        edits.push({
          start: base + token.rewrite.start,
          end: base + token.rewrite.end,
          text: replacement,
        });
        continue;
      }
      if (text[token.end] === ":") {
        const lineStart = text.lastIndexOf("\n", token.start - 1) + 1;
        if (/^ {0,3}$/.test(text.slice(lineStart, token.start))) continue;
      }
      edits.push({
        start: base + token.rewrite.at,
        end: base + token.rewrite.at,
        text: `[${replacement}]`,
      });
    }
    paragraphStart = undefined;
  };
  for (let lineIndex = 0; lineIndex < lines.length; lineIndex += 1) {
    const line = lines[lineIndex]!;
    const lineStart = lineStarts[lineIndex]!;
    const lineEnd = lineStart + line.length;
    if (lineIndex === 0) {
      const label = footnoteDefinitionLabel(line);
      if (label === undefined) {
        paragraphStart = 0;
        paragraphEnd = source.length;
        break;
      }
      const firstBody = line.slice(label.contentStart).trimStart();
      if (firstBody === "") {
        paragraphOpen = false;
        continue;
      }
      const opening = openFence(firstBody);
      if (opening !== undefined) {
        fence = { ...opening };
        paragraphOpen = false;
        continue;
      }
      const openedHtml = openHtmlBlock(firstBody);
      if (openedHtml !== undefined) {
        if (!openedHtml.close(firstBody)) html = openedHtml;
        paragraphOpen = false;
        continue;
      }
      paragraphStart = lineStart + label.contentStart;
      paragraphEnd = lineEnd;
      paragraphOpen = true;
      continue;
    }
    if (line.trim() === "") {
      flushParagraph();
      paragraphOpen = false;
      if (html !== undefined && html.blankEnds) html = undefined;
      continue;
    }
    if (html !== undefined) {
      flushParagraph();
      paragraphOpen = false;
      if (html.close(line)) html = undefined;
      continue;
    }
    const stripped = consumeIndent(line, 0, 4);
    const content = stripped === undefined ? line : line.slice(stripped);
    if (fence !== undefined) {
      flushParagraph();
      paragraphOpen = false;
      if (closesFence(content, fence)) fence = undefined;
      continue;
    }
    if (stripped !== undefined) {
      const opening = openFence(content);
      if (opening !== undefined) {
        flushParagraph();
        paragraphOpen = false;
        fence = { ...opening };
        continue;
      }
    }
    if (stripped !== undefined && !paragraphOpen) {
      if (/^(?: {4}|\t)/.test(content)) {
        flushParagraph();
        paragraphOpen = false;
        continue;
      }
      const openedHtml = openHtmlBlock(content);
      if (openedHtml !== undefined) {
        flushParagraph();
        paragraphOpen = false;
        if (!openedHtml.close(content)) html = openedHtml;
        continue;
      }
    }
    if (paragraphStart === undefined) {
      paragraphStart = lineStart;
    }
    paragraphEnd = lineEnd;
    paragraphOpen = true;
  }
  flushParagraph();
  if (edits.length === 0) return source;
  edits.sort((first, second) => second.start - first.start);
  let result = source;
  for (const edit of edits) {
    result = result.slice(0, edit.start) + edit.text + result.slice(edit.end);
  }
  return result;
}

/** A top-level footnote or link reference definition from a text block. */
export interface TextBlockDefinitions {
  footnotes: Map<string, string>;
  /** Link and image reference labels used by each footnote. */
  footnoteReferences: Map<string, readonly string[]>;
  definitions: Map<string, string>;
  /** Footnote labels referenced by the rendered text of the block. */
  footnoteUses: ReadonlySet<string>;
  /** Footnote labels referenced inside each footnote definition body. */
  footnoteDefinitionUses: ReadonlyMap<string, ReadonlySet<string>>;
}

/**
 * Returns the top-level footnote and link reference definitions of `text`.
 * A handler inserts these definitions into sibling text blocks so footnote
 * references and their link and image evidence resolve across content blocks.
 * The scan tracks Markdown containers, fenced code blocks and indented code,
 * so a definition or reference inside a code example is never shared.
 */
export function textBlockDefinitions(text: string): TextBlockDefinitions {
  const footnotes = new Map<string, string>();
  const footnoteReferences = new Map<string, readonly string[]>();
  const definitions = new Map<string, string>();
  const footnoteUses = new Set<string>();
  const footnoteDefinitionUses = new Map<string, Set<string>>();
  let inlineLines: string[] = [];
  const flushInline = (): void => {
    if (inlineLines.length === 0) return;
    const { footnotes } = inlineReferenceSets(inlineLines.join("\n"));
    for (const label of footnotes) footnoteUses.add(label);
    inlineLines = [];
  };
  const lines = text.split("\n");
  let frames: ContainerFrame[] = [];
  let fence: FenceState | undefined;
  let html: HtmlBlock | undefined;
  let paragraphOpen = false;
  let index = 0;
  while (index < lines.length) {
    const raw = lines[index]!;
    const line = raw.endsWith("\r") ? raw.slice(0, -1) : raw;
    if (line.trim() === "") {
      flushInline();
      paragraphOpen = false;
      if (html !== undefined && html.blankEnds) html = undefined;
      index += 1;
      continue;
    }
    if (html !== undefined) {
      flushInline();
      paragraphOpen = false;
      if (html.close(line)) html = undefined;
      index += 1;
      continue;
    }
    const { matched, cursor: matchedCursor } = matchFrames(line, frames);
    let cursor = matchedCursor;
    if (fence !== undefined) {
      flushInline();
      if (matched.length === fence.frames.length) {
        if (closesFence(line.slice(cursor), fence)) fence = undefined;
        paragraphOpen = false;
        index += 1;
        continue;
      }
      fence = undefined;
    }
    const nextFrames = matched.slice();
    for (;;) {
      const quote = quotePrefix(line, cursor);
      if (quote !== undefined) {
        nextFrames.push({ type: "quote" });
        cursor = quote;
        continue;
      }
      const list = listPrefix(line, cursor);
      if (list !== undefined) {
        nextFrames.push(list.frame);
        cursor = list.next;
        continue;
      }
      break;
    }
    frames = nextFrames;
    const content = line.slice(cursor);
    if (/^(?: {4}|\t)/.test(content) && !paragraphOpen) {
      flushInline();
      paragraphOpen = false;
      index += 1;
      continue;
    }
    const opening = openFence(content);
    if (opening !== undefined) {
      flushInline();
      fence = { ...opening, frames: frames.slice() };
      paragraphOpen = false;
      index += 1;
      continue;
    }
    if (frames.length === 0) {
      const openedHtml = openHtmlBlock(content);
      if (openedHtml !== undefined) {
        flushInline();
        paragraphOpen = false;
        if (!openedHtml.close(content)) html = openedHtml;
        index += 1;
        continue;
      }
      const label = footnoteDefinitionLabel(content);
      if (label !== undefined) {
        flushInline();
        const source = [content.trimStart()];
        const references = new Set<string>();
        const definitionUses = new Set<string>();
        let paragraphLines: string[] = [];
        const flushFootnoteParagraph = (): void => {
          if (paragraphLines.length === 0) return;
          const scanned = inlineReferenceSets(paragraphLines.join("\n"));
          for (const reference of scanned.links) references.add(reference);
          for (const footnote of scanned.footnotes) {
            definitionUses.add(footnote);
          }
          paragraphLines = [];
        };
        const state: FootnoteBodyState = {
          fence: undefined,
          html: undefined,
          paragraph: false,
        };
        const firstBody = content.slice(label.contentStart).trimStart();
        const firstOpenedHtml = openHtmlBlock(firstBody) !== undefined;
        const firstIsDefinition = linkDefinitionLabel(firstBody) !== undefined;
        updateFootnoteBody(state, firstBody);
        if (
          !firstOpenedHtml &&
          !firstIsDefinition &&
          state.fence === undefined &&
          state.html === undefined &&
          !/^(?: {4}|\t)/.test(firstBody)
        ) {
          paragraphLines.push(firstBody);
          if (!state.paragraph) flushFootnoteParagraph();
        }
        index += 1;
        while (index < lines.length) {
          const nextRaw = lines[index]!;
          const next = nextRaw.endsWith("\r") ? nextRaw.slice(0, -1) : nextRaw;
          if (next.trim() === "") {
            flushFootnoteParagraph();
            source.push(next);
            index += 1;
            if (state.fence === undefined) updateFootnoteBody(state, next);
            continue;
          }
          const stripped = consumeIndent(next, 0, 4);
          if (stripped === undefined) {
            // Lazy continuation only continues an open paragraph that is not
            // inside a fenced code or HTML block. A paragraph after a fenced
            // code block starts outside the footnote.
            if (
              state.fence === undefined &&
              state.html === undefined &&
              state.paragraph &&
              !startsBlock(next)
            ) {
              source.push(next);
              index += 1;
              paragraphLines.push(next);
              continue;
            }
            break;
          }
          const bodyLine = next.slice(stripped);
          const wasInBlock =
            state.fence !== undefined || state.html !== undefined;
          const wasParagraph = state.paragraph;
          const openedHtml = openHtmlBlock(bodyLine) !== undefined;
          const definitionAtStart =
            !wasInBlock &&
            !wasParagraph &&
            linkDefinitionLabel(bodyLine) !== undefined;
          source.push(next);
          index += 1;
          updateFootnoteBody(state, bodyLine);
          if (
            !wasInBlock &&
            !openedHtml &&
            !definitionAtStart &&
            state.fence === undefined &&
            state.html === undefined &&
            (!/^(?: {4}|\t)/.test(bodyLine) || wasParagraph)
          ) {
            if (!wasParagraph) flushFootnoteParagraph();
            paragraphLines.push(bodyLine);
            if (!state.paragraph) flushFootnoteParagraph();
          } else {
            flushFootnoteParagraph();
          }
        }
        flushFootnoteParagraph();
        while (source.length > 0 && source.at(-1)!.trim() === "") {
          source.pop();
        }
        const key = label.label.toUpperCase();
        if (!footnotes.has(key)) {
          footnotes.set(key, source.join("\n"));
          footnoteReferences.set(key, [...references]);
          footnoteDefinitionUses.set(key, definitionUses);
        }
        paragraphOpen = false;
        continue;
      }
      const link = linkDefinitionLabel(content);
      if (link !== undefined && !paragraphOpen) {
        const rest = content.slice(link.colon + 1);
        const source = [content.trimStart()];
        let nextIndex = index + 1;
        let afterDestination: string | undefined;
        if (rest.trim() === "") {
          const nextRaw = lines[index + 1];
          if (nextRaw !== undefined) {
            const next = nextRaw.endsWith("\r")
              ? nextRaw.slice(0, -1)
              : nextRaw;
            if (
              next.trim() !== "" &&
              !/^(?: {4}|\t)/.test(next) &&
              !startsBlock(next) &&
              linkDefinitionLabel(next) === undefined
            ) {
              const parsed = parseLinkDestination(next);
              if (parsed !== undefined) {
                source.push(next);
                afterDestination = parsed.afterDestination;
                nextIndex = index + 2;
              }
            }
          }
        } else {
          const parsed = parseLinkDestination(rest);
          if (parsed !== undefined) afterDestination = parsed.afterDestination;
        }
        if (afterDestination !== undefined) {
          let valid = true;
          if (afterDestination !== "") {
            const titleLines: string[] = [];
            for (let cursor = nextIndex; cursor < lines.length; cursor += 1) {
              const rawLine = lines[cursor]!;
              titleLines.push(
                rawLine.endsWith("\r") ? rawLine.slice(0, -1) : rawLine,
              );
            }
            const consumed = parseLinkTitle(afterDestination, titleLines);
            if (consumed === undefined) {
              valid = false;
            } else {
              for (let cursor = 0; cursor < consumed; cursor += 1) {
                source.push(titleLines[cursor]!);
              }
              nextIndex += consumed;
            }
          } else {
            const titleRaw = lines[nextIndex];
            if (titleRaw !== undefined) {
              const title = titleRaw.endsWith("\r")
                ? titleRaw.slice(0, -1)
                : titleRaw;
              const following: string[] = [];
              for (
                let cursor = nextIndex + 1;
                cursor < lines.length;
                cursor += 1
              ) {
                const rawLine = lines[cursor]!;
                following.push(
                  rawLine.endsWith("\r") ? rawLine.slice(0, -1) : rawLine,
                );
              }
              const consumed = parseLinkTitle(title, following);
              if (consumed !== undefined) {
                source.push(title);
                for (let cursor = 0; cursor < consumed; cursor += 1) {
                  source.push(following[cursor]!);
                }
                nextIndex += 1 + consumed;
              }
            }
          }
          if (valid) {
            index = nextIndex;
            const key = link.label.trim().replace(/\s+/g, " ").toLowerCase();
            if (!definitions.has(key)) definitions.set(key, source.join("\n"));
            paragraphOpen = false;
            flushInline();
            continue;
          }
        }
      }
    }
    const continuesParagraph: boolean = paragraphOpen;
    inlineLines.push(content);
    const setextHeading: boolean =
      continuesParagraph && /^ {0,3}(?:=+|-+)[ \t]*$/.test(content);
    paragraphOpen =
      !setextHeading &&
      (frames.length > 0 ||
        !(
          /^ {0,3}#{1,6}(?:[ \t]|$)/.test(content) ||
          /^ {0,3}(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$/.test(
            content,
          )
        ));
    if (!paragraphOpen) flushInline();
    index += 1;
  }
  flushInline();
  return {
    footnotes,
    footnoteReferences,
    definitions,
    footnoteUses,
    footnoteDefinitionUses,
  };
}

const FootnoteLabelIdContext = createContext("");

const transformUrl: UrlTransform = (url, key, node) => {
  // Only the Markdown processor can add these markers. Raw HTML is disabled.
  if (
    key === "href" &&
    node.tagName === "a" &&
    url.startsWith("#") &&
    (node.properties.dataFootnoteRef === true ||
      node.properties.dataFootnoteBackref === "")
  ) {
    return url;
  }
  return safeHref(url);
};

function MessageLink({ node, ...props }: ComponentProps<"a"> & ExtraProps) {
  const footnoteLabelId = useContext(FootnoteLabelIdContext);
  if (props.href?.startsWith("#")) {
    return (
      <a
        {...props}
        aria-describedby={
          node?.properties.dataFootnoteRef === true
            ? footnoteLabelId
            : undefined
        }
      />
    );
  }
  return <a {...props} target="_blank" rel="noopener noreferrer" />;
}

/** The footnote heading of a message, always the top level of its outline. */
function FootnoteHeading({
  node: _node,
  ...props
}: ComponentProps<"h3"> & { node?: unknown }) {
  // The Markdown processor gives every footnote heading the same label ID.
  const footnoteLabelId = useContext(FootnoteLabelIdContext);
  return (
    <h3
      {...props}
      id={props.id === "footnote-label" ? footnoteLabelId : props.id}
    />
  );
}

function CodeBlock({
  node: _node,
  ...props
}: ComponentProps<"pre"> & { node?: unknown }) {
  return <pre {...props} className="code-block" />;
}

function OrderedList({
  node,
  style,
  ...props
}: ComponentProps<"ol"> & ExtraProps) {
  const items =
    node?.children.filter(
      (child) => child.type === "element" && child.tagName === "li",
    ) ?? [];
  const start =
    typeof node?.properties.start === "number" ? node.properties.start : 1;
  const last = start + Math.max(items.length - 1, 0);
  // A decimal marker is digits plus a period and a space. One `ch` for each
  // digit and one for the punctuation and space gives the list enough start
  // padding for its widest marker, so the marker is never clipped by the
  // surrounding message or disclosure panel.
  const gutter = `${String(last).length + 1}ch`;
  return (
    <ol
      {...props}
      style={{ ...style, "--markdown-list-gutter": gutter } as CSSProperties}
    />
  );
}

const COMPONENTS: Components = {
  a: MessageLink,
  // `rehypeMessageHeadings` leaves no `h1` or `h2`.
  h3: FootnoteHeading,
  ol: OrderedList,
  pre: CodeBlock,
};

/**
 * Renders a user or agent message as GitHub Flavored Markdown with
 * `react-markdown` and `remark-gfm`. Agent output is untrusted content:
 * raw HTML is dropped. Content-authored links and images keep only http,
 * https and mailto URLs. Generated footnote links stay within this message.
 */
export function Markdown({ text }: { text: string }) {
  const footnotePrefix = `sandcrew-footnote-${useId()}-`;
  const { t } = useI18n();
  // `t` changes with the selected language, so rendered messages follow it.
  const remarkRehypeOptions = useMemo(
    () => ({
      clobberPrefix: footnotePrefix,
      footnoteLabel: t("chat.footnotes.label"),
      // `rereferenceIndex` is 1 for the first reference of a footnote.
      footnoteBackLabel: (referenceIndex: number, rereferenceIndex: number) =>
        rereferenceIndex > 1
          ? t("chat.footnotes.backToRepeatReference", {
              reference: referenceIndex + 1,
              occurrence: rereferenceIndex,
            })
          : t("chat.footnotes.backToReference", {
              reference: referenceIndex + 1,
            }),
    }),
    [footnotePrefix, t],
  );
  return (
    <div className="markdown">
      <FootnoteLabelIdContext.Provider value={`${footnotePrefix}label`}>
        <ReactMarkdown
          remarkPlugins={[remarkGfm, remarkUniqueFootnoteIdentifiers]}
          rehypePlugins={[rehypeTaskListCheckboxLabels, rehypeMessageHeadings]}
          remarkRehypeOptions={remarkRehypeOptions}
          skipHtml
          urlTransform={transformUrl}
          components={COMPONENTS}
        >
          {text}
        </ReactMarkdown>
      </FootnoteLabelIdContext.Provider>
    </div>
  );
}
