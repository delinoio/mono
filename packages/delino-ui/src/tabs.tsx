// SPDX-License-Identifier: Apache-2.0
import {
  Tabs as TabsRoot,
  TabsList as TabsListPart,
  TabsPanel as TabsPanelPart,
  TabsTab as TabsTabPart,
} from "@ui-sdk/react/tabs";
import type * as React from "react";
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

/**
 * Sections of content with one shown at a time, built from UI SDK `Tabs`.
 * Give each `TabsTab` and its `TabsPanel` the same `value`.
 */
export function Tabs<Value extends string = string, Controller = unknown>({
  className,
  ...props
}: TabsProps<Value, Controller>) {
  return (
    <TabsRoot<Value, Controller>
      className={mergeClassName("dui-tabs", className)}
      {...props}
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
