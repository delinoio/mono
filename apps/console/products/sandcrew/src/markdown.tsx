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

/** Returns the label of a top-level GFM footnote definition line. */
function footnoteDefinitionLabel(line: string): string | undefined {
  let index = 0;
  while (index < 3 && line[index] === " ") index += 1;
  if (line[index] !== "[" || line[index + 1] !== "^") return undefined;
  index += 2;
  let label = "";
  let data = false;
  while (index < line.length) {
    const char = line[index]!;
    if (char === "]") {
      return data && line[index + 1] === ":" ? label : undefined;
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

/**
 * Returns the Markdown source of each top-level footnote definition in
 * `text`, keyed by its case-insensitive label. A text block of a message
 * reuses these definitions to resolve references in its sibling blocks.
 * Lines inside fenced code blocks and HTML blocks are ignored.
 */
export function footnoteDefinitions(text: string): Map<string, string> {
  const definitions = new Map<string, string>();
  const lines = text.split("\n");
  let fence: Fence | undefined;
  let html: HtmlBlock | undefined;
  let index = 0;
  while (index < lines.length) {
    const raw = lines[index]!;
    const line = raw.endsWith("\r") ? raw.slice(0, -1) : raw;
    if (fence !== undefined) {
      if (closesFence(line, fence)) fence = undefined;
      index += 1;
      continue;
    }
    if (html !== undefined) {
      if (html.close(line) || (html.blankEnds && line.trim() === "")) {
        html = undefined;
      }
      index += 1;
      continue;
    }
    const openedFence = openFence(line);
    if (openedFence !== undefined) {
      fence = openedFence;
      index += 1;
      continue;
    }
    const openedHtml = openHtmlBlock(line);
    if (openedHtml !== undefined) {
      if (!openedHtml.close(line)) html = openedHtml;
      index += 1;
      continue;
    }
    const label = footnoteDefinitionLabel(line);
    if (label === undefined) {
      index += 1;
      continue;
    }
    const source = [line];
    index += 1;
    while (index < lines.length) {
      const nextRaw = lines[index]!;
      const next = nextRaw.endsWith("\r") ? nextRaw.slice(0, -1) : nextRaw;
      if (next.trim() === "" || /^(?: {4}|\t)/.test(next)) {
        source.push(next);
        index += 1;
        continue;
      }
      // A blank line before an unindented line ends the definition. Otherwise
      // a lazy paragraph continuation line stays in the definition unless it
      // starts a new block.
      if (source.at(-1)!.trim() === "" || startsBlock(next)) {
        break;
      }
      source.push(next);
      index += 1;
    }
    while (source.length > 0 && source.at(-1)!.trim() === "") source.pop();
    const key = label.toUpperCase();
    if (!definitions.has(key)) definitions.set(key, source.join("\n"));
  }
  return definitions;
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
