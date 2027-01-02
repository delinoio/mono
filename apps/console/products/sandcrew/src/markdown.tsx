// SPDX-License-Identifier: Apache-2.0
import {
  Component,
  createContext,
  createRef,
  useContext,
  useId,
  useMemo,
  type ComponentProps,
  type CSSProperties,
  type ReactElement,
  type ReactNode,
} from "react";
import ReactMarkdown, {
  type Components,
  type ExtraProps,
  type UrlTransform,
} from "react-markdown";
import remarkGfm from "remark-gfm";
import { footnoteIdPrefix } from "./footnote-fragment.ts";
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

/** The part of an mdast node that the message plugins read and write. */
interface MdastNode {
  type: string;
  identifier?: string;
  children?: MdastNode[];
  position?: { start: { offset?: number } };
}

type MessageBlock = string | ReactElement;
const MessageBlocksContext = createContext<readonly MessageBlock[]>([]);

function EmbeddedBlock({ node }: ExtraProps) {
  const blocks = useContext(MessageBlocksContext);
  const index = node?.properties.dataMessageBlock;
  return typeof index === "number" ? blocks[index] : null;
}

/**
 * Parse text runs separately so an unfinished code fence or HTML block cannot
 * swallow a resource. GFM only recognizes references to definitions it saw
 * during parsing. Supply the other runs' labels, then keep only real nodes in
 * source order for the single message-wide link and footnote resolution pass.
 */
function remarkMessageBlocks(
  this: { parse(text: string): MdastNode },
  blocks: readonly MessageBlock[],
) {
  return (tree: MdastNode) => {
    const labels = new Set<string>();
    const collect = (node: MdastNode) => {
      if (node.type === "footnoteDefinition") {
        labels.add(`[^${node.identifier}]: note`);
      } else if (node.type === "definition") {
        labels.add(`[${node.identifier}]: /`);
      }
      node.children?.forEach(collect);
    };
    const runs = blocks.map((block, index): MdastNode[] => {
      if (typeof block !== "string") {
        const embedded = {
          type: "messageBlock",
          data: { hName: "div", hProperties: { dataMessageBlock: index } },
        };
        return [embedded];
      }
      const root = index === 0 ? tree : this.parse(block);
      collect(root);
      return root.children ?? [];
    });
    // The rule separates the last definition from any indented source text.
    const prefix = [...labels, "***"].join("\n\n") + "\n\n";
    tree.children = runs.flatMap((nodes, index) => {
      const block = blocks[index];
      if (!labels.size || typeof block !== "string" || !block.includes("[")) {
        return nodes;
      }
      const parsed = this.parse(prefix + block);
      return (
        parsed.children?.filter(
          (node) => (node.position?.start.offset ?? 0) >= prefix.length,
        ) ?? []
      );
    });
  };
}

/**
 * Replaces each footnote identifier with a token derived only from its label
 * before the Markdown processor builds IDs from it.
 *
 * `mdast-util-to-hast` URI-normalizes the label in the `fn-` and `fnref-`
 * IDs, so distinct labels such as `a"b` and `a%22b` get the same ID. It also
 * adds `-<n>` to repeated references, which a label that ends in `-<n>` can
 * repeat. Hexadecimal UTF-16 code units avoid both collisions, and deriving
 * the token from the label keeps the IDs of existing footnotes unchanged when
 * a streamed update adds the definition of a previously unresolved label.
 * Identifiers that differ only in letter case share a token, as the processor
 * matches them that way.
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
        let token = tokens.get(key);
        if (token === undefined) {
          token = "";
          for (let index = 0; index < key.length; index += 1) {
            token += key.charCodeAt(index).toString(16).padStart(4, "0");
          }
          tokens.set(key, token);
        }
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
  div: EmbeddedBlock,
  // `rehypeMessageHeadings` leaves no `h1` or `h2`.
  h3: FootnoteHeading,
  ol: OrderedList,
  pre: CodeBlock,
};

interface MessageProps {
  text: string;
  children: ReactNode;
}

interface MessageSelection {
  prefix: string;
  start: number;
  backwards: boolean;
}

// React can replace or split text nodes as Markdown grows. Read the selection
// just before the DOM changes, while its live range still has the old offsets.
class MessageBody extends Component<MessageProps, unknown, MessageSelection> {
  private readonly body = createRef<HTMLDivElement>();

  getSnapshotBeforeUpdate(previous: MessageProps): MessageSelection | null {
    const body = this.body.current;
    if (!body || this.props.text.length <= previous.text.length) return null;
    const selection = body.ownerDocument.getSelection();
    if (
      !selection ||
      selection.isCollapsed ||
      selection.rangeCount !== 1 ||
      !body.contains(selection.anchorNode) ||
      !body.contains(selection.focusNode) ||
      !this.props.text.startsWith(previous.text)
    )
      return null;

    const range = selection.getRangeAt(0);
    const length = range.toString().length;
    if (!length) return null;
    const prefix = range.cloneRange();
    prefix.setStart(body, 0);
    const text = prefix.toString();
    return {
      prefix: text,
      start: text.length - length,
      backwards:
        selection.anchorNode === range.endContainer &&
        selection.anchorOffset === range.endOffset,
    };
  }

  componentDidUpdate(
    _previous: MessageProps,
    _state: unknown,
    snapshot?: MessageSelection | null,
  ) {
    const body = this.body.current;
    if (!body || !snapshot) return;
    const { prefix, start, backwards } = snapshot;
    const selection = body.ownerDocument.getSelection();
    // Leave an intact selection alone. A closing Markdown delimiter can
    // change earlier characters, so also check the text at the old offsets.
    if (
      selection?.rangeCount !== 1 ||
      selection.getRangeAt(0).toString() === prefix.slice(start) ||
      !body.textContent.startsWith(prefix)
    )
      return;
    const end = prefix.length;
    const walker = body.ownerDocument.createTreeWalker(
      body,
      NodeFilter.SHOW_TEXT,
    );
    let offset = 0;
    let first: [Node, number] | undefined;
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const next = offset + (node as Text).length;
      if (!first && start < next) {
        first = [node, start - offset];
      }
      if (first && end <= next) {
        const lastOffset = end - offset;
        if (backwards) {
          selection.setBaseAndExtent(node, lastOffset, ...first);
        } else {
          selection.setBaseAndExtent(...first, node, lastOffset);
        }
        return;
      }
      offset = next;
    }
  }

  render() {
    return (
      <div className="markdown" ref={this.body}>
        {this.props.children}
      </div>
    );
  }
}

/**
 * Renders a user or agent message as GitHub Flavored Markdown with
 * `react-markdown` and `remark-gfm`. Agent output is untrusted content:
 * raw HTML is dropped. Content-authored links and images keep only http,
 * https and mailto URLs. Generated footnote links stay within this message.
 *
 * `scope` names the owning transcript item. Generated footnote IDs derive from
 * it and the label, so a history fragment still resolves after the chat
 * remounts or reloads with the same transcript. Without a scope, the render
 * position keeps separate Markdown instances from sharing IDs.
 */
export function Markdown({
  text,
  scope,
}: {
  text: string | readonly MessageBlock[];
  scope?: string;
}) {
  const blocks = typeof text === "string" ? [text] : text;
  const first = blocks[0];
  const mixed = blocks.length > 1 || typeof first !== "string";
  const fallbackScope = useId();
  const footnotePrefix = footnoteIdPrefix(scope ?? fallbackScope);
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
    <MessageBody
      text={blocks.filter((block) => typeof block === "string").join("")}
    >
      <MessageBlocksContext.Provider value={blocks}>
        <FootnoteLabelIdContext.Provider value={`${footnotePrefix}label`}>
          <ReactMarkdown
            remarkPlugins={
              mixed
                ? [
                    remarkGfm,
                    [remarkMessageBlocks, blocks],
                    remarkUniqueFootnoteIdentifiers,
                  ]
                : [remarkGfm, remarkUniqueFootnoteIdentifiers]
            }
            rehypePlugins={[
              rehypeTaskListCheckboxLabels,
              rehypeMessageHeadings,
            ]}
            remarkRehypeOptions={remarkRehypeOptions}
            skipHtml
            urlTransform={transformUrl}
            components={COMPONENTS}
          >
            {typeof first === "string" ? first : ""}
          </ReactMarkdown>
        </FootnoteLabelIdContext.Provider>
      </MessageBlocksContext.Provider>
    </MessageBody>
  );
}
