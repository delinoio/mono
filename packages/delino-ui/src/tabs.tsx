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

/** The tab panels that a `Tabs` element tree declares. */
type DeclaredPanels = {
  /** The `value` of every panel in the tree. */
  declaredPanels: string[];
  /** The `value` of every panel that stays in the page while unselected. */
  keptPanels: string[];
};

/**
 * Reads the panels that `children` declares, to let a tab name its panel in
 * the server markup. A tab renders before its panels, so the UI SDK cannot
 * know them yet; it names a panel in the browser once the panel mounts.
 *
 * Workaround: the walk only finds panels that appear as elements in the tree.
 * A panel that a component or a function child renders is not found, and its tab gets its
 * reference after hydration, as before. A nested `Tabs` owns its own panels
 * and a panel owns its content, so the walk enters neither. Remove this
 * walk and the private `declaredPanels` and `keptPanels` options of the UI SDK
 * patch when UI SDK `Tabs` lets a tab know its panel at render.
 */
function declarePanels(
  children: React.ReactNode | ((...args: never[]) => unknown),
  hiddenUntilFound: boolean,
): DeclaredPanels {
  const declaredPanels = new Set<string>();
  const keptPanels = new Set<string>();
  const walk = (nodes: React.ReactNode) => {
    React.Children.forEach(nodes, (node) => {
      if (
        !React.isValidElement<TabsPanelProps & { children?: React.ReactNode }>(
          node,
        )
      ) {
        return;
      }
      if (node.type === Tabs || node.type === TabsRoot) {
        return;
      }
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
        return;
      }
      walk(node.props.children);
    });
  };
  // Children that are a function of the state have no elements to read.
  if (typeof children !== "function") {
    walk(children);
  }
  return { declaredPanels: [...declaredPanels], keptPanels: [...keptPanels] };
}

/**
 * Sections of content with one shown at a time, built from UI SDK `Tabs`.
 * Give each `TabsTab` and its `TabsPanel` the same `value`. In the server
 * markup, a tab has `aria-controls` for each panel that is in the page and
 * that this element tree declares directly.
 */
export function Tabs<Value extends string = string, Controller = unknown>({
  className,
  ...props
}: TabsProps<Value, Controller>) {
  // The options are private to the Delino UI patch of UI SDK, so the types of
  // UI SDK do not list them.
  const panels = declarePanels(props.children, props.hiddenUntilFound === true);
  return (
    <TabsRoot<Value, Controller>
      className={mergeClassName("dui-tabs", className)}
      {...props}
      {...(panels as object)}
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
export function TabsPanel({ className, ...props }: TabsPanelProps) {
  return (
    <TabsPanelPart
      className={mergeClassName("dui-tabs-panel", className)}
      {...props}
    />
  );
}
