// SPDX-License-Identifier: Apache-2.0
import * as React from "react";

type ElementProps = Record<string, unknown>;

/** What the rendered content of a trigger gives to its accessible name. */
enum ContentName {
  /** The content has text or an image with a description. */
  Named = "named",
  /** The content is known to give no name, such as an icon or nothing. */
  Empty = "empty",
  /** A component renders the content, so its result cannot be seen. */
  Unknown = "unknown",
}

const isNonblank = (value: unknown): boolean =>
  typeof value === "string" && value.trim() !== "";

const isHiddenFromNames = (props: ElementProps): boolean =>
  props["aria-hidden"] === true ||
  props["aria-hidden"] === "true" ||
  (props.hidden !== undefined && props.hidden !== false);

function combine(names: ContentName[]): ContentName {
  if (names.includes(ContentName.Named)) {
    return ContentName.Named;
  }
  return names.includes(ContentName.Unknown)
    ? ContentName.Unknown
    : ContentName.Empty;
}

/**
 * Reads what a React node gives to a name, the way the UI SDK reads the
 * mounted trigger: text and an image with a non-empty `alt` count unless an
 * `aria-hidden` or `hidden` element holds them or is the image itself.
 */
function contentName(node: React.ReactNode, hidden: boolean): ContentName {
  if (typeof node === "string" || typeof node === "number") {
    return !hidden && String(node).trim() !== ""
      ? ContentName.Named
      : ContentName.Empty;
  }
  if (node === null || node === undefined || typeof node === "boolean") {
    return ContentName.Empty;
  }
  if (Array.isArray(node)) {
    return combine(node.map((child) => contentName(child, hidden)));
  }
  if (!React.isValidElement<ElementProps>(node)) {
    // A function, a promise or another value that only a renderer can read.
    return ContentName.Unknown;
  }
  if (node.type === React.Fragment) {
    return contentName(node.props.children as React.ReactNode, hidden);
  }
  if (typeof node.type !== "string") {
    return ContentName.Unknown;
  }
  if (node.props.dangerouslySetInnerHTML !== undefined) {
    return ContentName.Unknown;
  }
  if (
    node.type === "img" &&
    isNonblank(node.props.alt) &&
    !hidden &&
    !isHiddenFromNames(node.props)
  ) {
    return ContentName.Named;
  }
  return contentName(
    node.props.children as React.ReactNode,
    hidden || isHiddenFromNames(node.props),
  );
}

const hasNameProps = (props: ElementProps): boolean =>
  isNonblank(props["aria-label"]) ||
  isNonblank(props["aria-labelledby"]) ||
  isNonblank(props.title);

/**
 * Tells from the props of a tooltip trigger whether it has no name of its own.
 * `true` means it is known to have none, `false` means it has one, and
 * `undefined` means the props cannot tell, because a `render` prop or a
 * component renders the trigger. The UI SDK uses this hint to pick between a
 * name and a description for the tooltip in server markup and in the first
 * client render. Then it reads the mounted trigger itself.
 *
 * Workaround: the UI SDK reads the trigger name from the page, which a server
 * render and a hydration render do not have. Remove this when the UI SDK
 * decides the relationship from the rendered props itself.
 */
export function triggerUnnamedHint(props: {
  "aria-label"?: string;
  "aria-labelledby"?: string;
  title?: string;
  children?: unknown;
  render?: unknown;
}): boolean | undefined {
  if (hasNameProps(props)) {
    return false;
  }
  const { render } = props;
  if (
    React.isValidElement<ElementProps>(render) &&
    hasNameProps(render.props)
  ) {
    return false;
  }
  if (render !== undefined && render !== null) {
    return undefined;
  }
  switch (contentName(props.children as React.ReactNode, false)) {
    case ContentName.Named:
      return false;
    case ContentName.Empty:
      return true;
    case ContentName.Unknown:
      return undefined;
  }
}

/**
 * Joins `aria-describedby` references into one value without a blank or
 * repeated reference. The caller's references come first.
 */
export function joinIdReferences(
  ...lists: (string | undefined)[]
): string | undefined {
  const ids: string[] = [];
  for (const list of lists) {
    for (const id of list?.split(/\s+/) ?? []) {
      if (id !== "" && !ids.includes(id)) {
        ids.push(id);
      }
    }
  }
  return ids.length > 0 ? ids.join(" ") : undefined;
}
