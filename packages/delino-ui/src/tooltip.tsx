// SPDX-License-Identifier: Apache-2.0
import {
  Tooltip as TooltipRoot,
  TooltipContent as TooltipContentPart,
  TooltipTrigger as TooltipTriggerPart,
} from "@ui-sdk/react/tooltip";
import { renderElement } from "@ui-sdk/react/primitive";
import type * as React from "react";
import { mergeClassName } from "./class-name.ts";
import { triggerUnnamedHint } from "./tooltip-trigger-name.ts";

export type TooltipProps = React.ComponentProps<typeof TooltipRoot>;

/**
 * A short plain-text hint that shows while the pointer rests on its trigger
 * or keyboard focus reaches it. It closes with the Escape key. For
 * interactive content, use a dialog instead.
 */
export function Tooltip(props: TooltipProps) {
  return <TooltipRoot {...props} />;
}

export type TooltipTriggerProps = React.ComponentProps<
  typeof TooltipTriggerPart
>;

/**
 * The element the tooltip describes. It renders a button; pass `render` to
 * use another focusable element, such as a `Button`.
 *
 * A trigger without a name of its own, such as an icon button, is named by
 * the tooltip. A trigger with a name keeps it and gets the tooltip as its
 * description.
 */
export function TooltipTrigger({
  render,
  unnamed,
  ...props
}: TooltipTriggerProps) {
  return (
    <TooltipTriggerPart
      {...props}
      // Tell the SDK what the props say about the name, so that the server
      // markup and the first client render agree on name or description.
      unnamed={unnamed ?? triggerUnnamedHint({ ...props, render })}
      render={(elementProps, state) => {
        // The hint is a part prop. Without a `Tooltip` root, the trigger is a
        // plain element and passes it on, so drop it before it reaches the DOM.
        const { unnamed: _hint, ...rest } = elementProps;
        return renderElement("button", rest, render, state);
      }}
    />
  );
}

export type TooltipContentProps<Payload = unknown> = React.ComponentProps<
  typeof TooltipContentPart<Payload>
>;

/** The hint text. It opens 8px from the trigger by default. */
export function TooltipContent<Payload = unknown>({
  className,
  sideOffset = 8,
  ...props
}: TooltipContentProps<Payload>) {
  return (
    <TooltipContentPart
      className={mergeClassName("dui-tooltip", className)}
      sideOffset={sideOffset}
      {...props}
    />
  );
}
