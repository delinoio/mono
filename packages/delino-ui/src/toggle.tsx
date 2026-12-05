// SPDX-License-Identifier: Apache-2.0
import {
  Toggle as TogglePart,
  ToggleGroup as ToggleGroupPart,
} from "@ui-sdk/react/toggle";
import type * as React from "react";
import { ButtonSize } from "./button.tsx";
import { mergeClassName } from "./class-name.ts";

export type ToggleProps = React.ComponentProps<typeof TogglePart> & {
  size?: ButtonSize;
};

/**
 * A button that stays pressed until it is pressed again, such as Bold in a
 * text editor, built from UI SDK `Toggle`. It reports its state with
 * `aria-pressed`. Keep its name the same in both states.
 */
export function Toggle({
  size = ButtonSize.Medium,
  className,
  ...props
}: ToggleProps) {
  return (
    <TogglePart
      data-size={size}
      className={mergeClassName("dui-toggle", className)}
      {...props}
    />
  );
}

/**
 * Props of `ToggleGroup`. The type parameter is the UI SDK one: `T` is the
 * toggle value type of the `value` and `defaultValue` arrays, of the
 * `onValueChange` callback and of the `controller`. It defaults to `string`.
 */
export type ToggleGroupProps<T extends string = string> = React.ComponentProps<
  typeof ToggleGroupPart<T>
>;

/**
 * A set of `Toggle` buttons with one tab stop, built from UI SDK
 * `ToggleGroup`. Give each toggle a `value`; the group's value lists the
 * pressed ones. One toggle is pressed at a time unless `multiple` is set.
 * Name the group with `aria-label`.
 */
export function ToggleGroup<T extends string = string>({
  className,
  ...props
}: ToggleGroupProps<T>) {
  return (
    <ToggleGroupPart<T>
      className={mergeClassName("dui-toggle-group", className)}
      {...props}
    />
  );
}
