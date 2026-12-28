// SPDX-License-Identifier: Apache-2.0
import {
  createContext,
  useContext,
  useId,
  useMemo,
  type ComponentProps,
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

/** The part of a hast node that the heading plugin reads and writes. */
interface HastNode {
  tagName?: string;
  properties?: Record<string, unknown>;
  children?: HastNode[];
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
        while (open.length > 0 && open[open.length - 1] >= Number(source)) {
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
          remarkRehypeOptions={remarkRehypeOptions}
          rehypePlugins={[rehypeMessageHeadings]}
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
