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
  type Options,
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

/** The part of a hast node that the footnote plugin reads and writes. */
interface HastNode {
  type: string;
  tagName?: string;
  properties?: Record<string, unknown>;
  children?: HastNode[];
}

/** Separates a footnote label from the occurrence number in a reference ID. */
const REFERENCE_OCCURRENCE_SEPARATOR = "--";

/**
 * Makes the ID of every footnote reference unambiguous.
 *
 * The Markdown processor names the first reference to a footnote
 * `fnref-<label>` and later ones `fnref-<label>-<n>`. A label that ends in
 * `-<n>` (such as `note-2`) therefore collides with the `n`th reference to
 * the label without the suffix (`note`), and the return link of one footnote
 * would jump to the reference of the other. This plugin rewrites each
 * reference ID and its return link to `fnref-<label>--<n>`. The number never
 * contains a hyphen, so the ID decodes uniquely.
 *
 * The rewrite counts references and return links by position instead of
 * parsing the generated IDs, because those IDs are the ambiguous part. The
 * processor numbers the references of one footnote in document order and
 * writes one return link per reference in the same order.
 *
 * Workaround scope: this only compensates for the ID scheme of
 * `mdast-util-to-hast`. Remove it when that package makes the IDs unique.
 */
function rehypeUniqueFootnoteReferences(options: { prefix: string }) {
  const referenceIdPrefix = `${options.prefix}fnref-`;
  const noteIdPrefix = `${options.prefix}fn-`;
  const referenceId = (label: string, occurrence: number) =>
    `${referenceIdPrefix}${label}${REFERENCE_OCCURRENCE_SEPARATOR}${occurrence}`;
  const noteLabel = (id: unknown) =>
    typeof id === "string" && id.startsWith(noteIdPrefix)
      ? id.slice(noteIdPrefix.length)
      : undefined;

  return (tree: HastNode) => {
    const referenceCounts = new Map<string, number>();
    // The footnote whose list item contains the node, with its return links
    // seen so far. Return links sit in the last paragraph of the list item,
    // so the counter is shared with every descendant.
    interface Note {
      label: string;
      returnLinks: number;
    }
    const walk = (node: HastNode, note: Note | undefined) => {
      const properties = node.properties;
      let current = note;
      if (node.tagName === "li") {
        const label = noteLabel(properties?.id);
        if (label !== undefined) {
          current = { label, returnLinks: 0 };
        }
      } else if (node.tagName === "a" && properties) {
        const href = properties.href;
        if (properties.dataFootnoteRef === true && typeof href === "string") {
          const label = noteLabel(href.slice(1));
          if (label !== undefined) {
            const occurrence = (referenceCounts.get(label) ?? 0) + 1;
            referenceCounts.set(label, occurrence);
            properties.id = referenceId(label, occurrence);
          }
        } else if (properties.dataFootnoteBackref === "" && current) {
          current.returnLinks += 1;
          properties.href = `#${referenceId(current.label, current.returnLinks)}`;
        }
      }
      for (const child of node.children ?? []) {
        walk(child, current);
      }
    };
    walk(tree, undefined);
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

/** Message headings stay below the headings of the page. */
function MessageHeading({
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

function MessageSubheading({
  node: _node,
  ...props
}: ComponentProps<"h4"> & { node?: unknown }) {
  return <h4 {...props} />;
}

function CodeBlock({
  node: _node,
  ...props
}: ComponentProps<"pre"> & { node?: unknown }) {
  return <pre {...props} className="code-block" />;
}

const COMPONENTS: Components = {
  a: MessageLink,
  h1: MessageHeading,
  h2: MessageHeading,
  h3: MessageSubheading,
  h4: MessageSubheading,
  h5: MessageSubheading,
  h6: MessageSubheading,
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
  const rehypePlugins = useMemo<Options["rehypePlugins"]>(
    () => [[rehypeUniqueFootnoteReferences, { prefix: footnotePrefix }]],
    [footnotePrefix],
  );
  return (
    <div className="markdown">
      <FootnoteLabelIdContext.Provider value={`${footnotePrefix}label`}>
        <ReactMarkdown
          remarkPlugins={[remarkGfm]}
          rehypePlugins={rehypePlugins}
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
