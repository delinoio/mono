// SPDX-License-Identifier: Apache-2.0
import {
  Tabs as TabsRoot,
  TabsList as TabsListPart,
  TabsPanel as TabsPanelPart,
  TabsTab as TabsTabPart,
} from "@ui-sdk/react/tabs";
import * as React from "react";
import { mergeClassName } from "./class-name.ts";

/**
 * Props of `Tabs`. The type parameters are the UI SDK ones: `Value` is the tab
 * value type of `value`, `defaultValue` and `onValueChange`, and `Controller`
 * is the controller type.
 */
export type TabsProps<
  Value extends string = string,
  Controller = unknown,
> = React.ComponentProps<typeof TabsRoot<Value, Controller>>;

/** What `Tabs` reads from its children, and the children to render. */
type ScannedChildren = {
  /** The `value` of every panel in the tree. */
  declaredPanels: string[];
  /** The `value` of every panel that stays in the page while unselected. */
  keptPanels: string[];
  /**
   * The children to render. Iterables are arrays, so that the scan and the
   * render read the same items.
   */
  children: React.ReactNode;
};

/**
 * Reads the panels that `children` declares, to let a tab name its panel in
 * the server markup. A tab renders before its panels, so the UI SDK cannot
 * know them yet; it names a panel in the browser once the panel mounts.
 *
 * Workaround: the scan only enters host elements and fragments. A component
 * can render its children, drop them or give them another context, so a panel
 * behind a component (including a nested `Tabs`) or inside a panel is not
 * found, and its tab gets its reference after hydration, as before. A
 * one-shot iterable (an iterator, such as a generator object) yields its items
 * once, so the scan turns each iterable it enters into an array and returns
 * the result for rendering. Remove this scan and the private `declaredPanels`
 * and `keptPanels` options of the UI SDK patch when UI SDK `Tabs` lets a tab
 * know its panel at render.
 */
function scanChildren(
  children: React.ReactNode | ((...args: never[]) => unknown),
  hiddenUntilFound: boolean,
): ScannedChildren {
  const declaredPanels = new Set<string>();
  const keptPanels = new Set<string>();
  const scan = (node: React.ReactNode): React.ReactNode => {
    if (Array.isArray(node)) {
      let changed = false;
      const items = node.map((child) => {
        const next = scan(child);
        changed ||= next !== child;
        return next;
      });
      return changed ? items : node;
    }
    if (
      React.isValidElement<TabsPanelProps & { children?: React.ReactNode }>(
        node,
      )
    ) {
      if (node.type === TabsPanel || node.type === TabsPanelPart) {
        const {
          value,
          keepMounted,
          hiddenUntilFound: panelFindable,
        } = node.props;
        if (typeof value === "string") {
          declaredPanels.add(value);
          if (keepMounted || (panelFindable ?? hiddenUntilFound)) {
            keptPanels.add(value);
          }
        }
        return node;
      }
      if (typeof node.type !== "string" && node.type !== React.Fragment) {
        return node;
      }
      const next = scan(node.props.children);
      return next === node.props.children
        ? node
        : React.cloneElement(node, { children: next });
    }
    if (
      typeof node === "object" &&
      node !== null &&
      typeof (node as Iterable<React.ReactNode>)[Symbol.iterator] === "function"
    ) {
      return scan(Array.from(node as Iterable<React.ReactNode>));
    }
    return node;
  };
  // Children that are a function of the state have no elements to read.
  const scanned = typeof children === "function" ? children : scan(children);
  return {
    declaredPanels: [...declaredPanels],
    keptPanels: [...keptPanels],
    children: scanned as React.ReactNode,
  };
}

/**
 * Sections of content with one shown at a time, built from UI SDK `Tabs`.
 * Give each `TabsTab` and its `TabsPanel` the same `value`. In the server
 * markup, a tab has `aria-controls` for each panel that is in the page and
 * that this element tree declares directly, in host elements and fragments.
 */
export function Tabs<Value extends string = string, Controller = unknown>({
  className,
  ...props
}: TabsProps<Value, Controller>) {
  // The options are private to the Delino UI patch of UI SDK, so the types of
  // UI SDK do not list them. The scan also returns the children to render.
  const scanned = scanChildren(props.children, props.hiddenUntilFound === true);
  return (
    <TabsRoot<Value, Controller>
      className={mergeClassName("dui-tabs", className)}
      {...props}
      {...(scanned as object)}
    />
  );
}

export type TabsListProps = React.ComponentProps<typeof TabsListPart>;

/**
 * The list of tabs: a row, or a column when `orientation` is `vertical`. Give
 * it an accessible name with `aria-label`. Arrow keys move between tabs.
 */
export function TabsList({ className, ...props }: TabsListProps) {
  return (
    <TabsListPart
      className={mergeClassName("dui-tabs-list", className)}
      {...props}
    />
  );
}

export type TabsTabProps = React.ComponentProps<typeof TabsTabPart>;

/** A tab that shows the panel with the same `value`. */
export function TabsTab({ className, ...props }: TabsTabProps) {
  return (
    <TabsTabPart
      className={mergeClassName("dui-tabs-tab", className)}
      {...props}
    />
  );
}

export type TabsPanelProps = React.ComponentProps<typeof TabsPanelPart>;

/** The content shown while the tab with the same `value` is selected. */
export function TabsPanel({ className, render, ...props }: TabsPanelProps) {
  return (
    <TabsPanelPart
      className={mergeClassName("dui-tabs-panel", className)}
      // React serializes `hidden` as a boolean on built-in elements and drops
      // its `until-found` value. Scope this custom host to TabsPanel so SSR
      // preserves findability and hydration/client selection keep one element.
      // Remove it when React preserves string-valued `hidden` on a div in SSR.
      render={
        render ??
        ((elementProps) =>
          React.createElement("delino-ui-tabs-panel", elementProps))
      }
      {...props}
    />
  );
}
