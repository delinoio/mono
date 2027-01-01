// SPDX-License-Identifier: Apache-2.0
import {
  createContext,
  useContext,
  useId,
  useMemo,
  type ComponentProps,
  type ReactNode,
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

const FootnoteLabelIdContext = createContext("");
const EmbeddedMarkdownContext = createContext<
  ReadonlyMap<string, ReactNode> | undefined
>(undefined);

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

/** The text of a fenced code block, without the trailing newline. */
function codeBlockText(node: ExtraProps["node"]): string | undefined {
  const code = node?.children[0];
  if (code?.type !== "element" || code.tagName !== "code") return undefined;
  const text = code.children[0];
  if (code.children.length !== 1 || text?.type !== "text") return undefined;
  return text.value.endsWith("\n") ? text.value.slice(0, -1) : text.value;
}

function CodeBlock({ node, ...props }: ComponentProps<"pre"> & ExtraProps) {
  const embedded = useContext(EmbeddedMarkdownContext);
  const token = embedded === undefined ? undefined : codeBlockText(node);
  const content = token === undefined ? undefined : embedded?.get(token);
  if (content !== undefined) return <>{content}</>;
  return <pre {...props} className="code-block" />;
}

const COMPONENTS: Components = {
  a: MessageLink,
  // `rehypeMessageHeadings` leaves no `h1` or `h2`.
  h3: FootnoteHeading,
  pre: CodeBlock,
};

/**
 * Renders a user or agent message as GitHub Flavored Markdown with
 * `react-markdown` and `remark-gfm`. Agent output is untrusted content:
 * raw HTML is dropped. Content-authored links and images keep only http,
 * https and mailto URLs. Generated footnote links stay within this message.
 *
 * A fenced code block whose only content is a key in `embedded` renders the
 * mapped element instead. Callers insert such placeholders so that one
 * message keeps a single Markdown document around non-text content blocks.
 */
export function Markdown({
  text,
  embedded,
}: {
  text: string;
  embedded?: ReadonlyMap<string, ReactNode>;
}) {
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
      <EmbeddedMarkdownContext.Provider value={embedded}>
        <FootnoteLabelIdContext.Provider value={`${footnotePrefix}label`}>
          <ReactMarkdown
            remarkPlugins={[remarkGfm, remarkUniqueFootnoteIdentifiers]}
            rehypePlugins={[
              rehypeTaskListCheckboxLabels,
              rehypeMessageHeadings,
            ]}
            remarkRehypeOptions={remarkRehypeOptions}
            skipHtml
            urlTransform={transformUrl}
            components={COMPONENTS}
          >
            {text}
          </ReactMarkdown>
        </FootnoteLabelIdContext.Provider>
      </EmbeddedMarkdownContext.Provider>
    </div>
  );
}
